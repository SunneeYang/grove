package app

import (
	"maps"
	"slices"
	"sync"
	"time"

	"grove/internal/core/model"
)

const (
	WatcherEchoWindow        = 450 * time.Millisecond
	suppressCleanupThreshold = 64
)

// RepoSetter is the minimal RepoWatcher contract needed by WatcherCoordinator.
type RepoSetter interface {
	SetRepos(repos []model.RepoSummary)
	Close()
}

// WatcherCoordinator coalesces asynchronous SetRepos updates on one worker
// goroutine, gates updates while scanning, and suppresses post-write watcher echoes.
type WatcherCoordinator struct {
	watcher    RepoSetter
	echoWindow time.Duration
	now        func() time.Time

	mu           sync.Mutex
	cond         *sync.Cond
	started      bool
	closed       bool
	paused       bool
	pending      bool
	inFlight     bool
	pendingRepos []model.RepoSummary
	syncedPaths  map[string]struct{}
	done         chan struct{}
	closeOnce    sync.Once

	suppressMu sync.Mutex
	suppressed map[string]time.Time
}

func NewWatcherCoordinator(watcher RepoSetter, echoWindow time.Duration) *WatcherCoordinator {
	if echoWindow <= 0 {
		echoWindow = WatcherEchoWindow
	}
	c := &WatcherCoordinator{
		watcher:    watcher,
		echoWindow: echoWindow,
		now:        time.Now,
		suppressed: make(map[string]time.Time),
	}
	c.cond = sync.NewCond(&c.mu)
	return c
}

// QueueRepos schedules the latest repository set for asynchronous SetRepos.
// When scanning is true, updates are held until a non-scanning QueueRepos or Resume.
func (c *WatcherCoordinator) QueueRepos(repos []model.RepoSummary, scanning bool) {
	if c == nil || c.watcher == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.paused = scanning
	if !scanning && repoPathsEqual(c.syncedPaths, repos) {
		c.pending = false
		c.pendingRepos = nil
		c.cond.Broadcast()
		return
	}
	c.pendingRepos = slices.Clone(repos)
	c.pending = true
	if !scanning {
		c.ensureWorkerLocked()
		c.cond.Broadcast()
	}
}

// Resume releases the scanning gate and asynchronously flushes any held snapshot.
func (c *WatcherCoordinator) Resume() {
	if c == nil || c.watcher == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.paused {
		return
	}
	c.paused = false
	if c.pending {
		c.ensureWorkerLocked()
		c.cond.Broadcast()
	}
}

// Suppress suppresses watcher echo notifications for repoPath for duration
// (or the coordinator's echoWindow when duration <= 0).
func (c *WatcherCoordinator) Suppress(repoPath string, duration time.Duration) {
	if c == nil || repoPath == "" {
		return
	}
	if duration <= 0 {
		duration = c.echoWindow
	}
	now := c.now()
	deadline := now.Add(duration)

	c.suppressMu.Lock()
	defer c.suppressMu.Unlock()
	if len(c.suppressed) >= suppressCleanupThreshold {
		for path, until := range c.suppressed {
			if !now.Before(until) {
				delete(c.suppressed, path)
			}
		}
	}
	if existing, ok := c.suppressed[repoPath]; !ok || deadline.After(existing) {
		c.suppressed[repoPath] = deadline
	}
}

// IsSuppressed reports whether repoPath is currently within its echo suppression window.
func (c *WatcherCoordinator) IsSuppressed(repoPath string) bool {
	if c == nil || repoPath == "" {
		return false
	}
	now := c.now()

	c.suppressMu.Lock()
	defer c.suppressMu.Unlock()
	until, ok := c.suppressed[repoPath]
	if !ok {
		return false
	}
	if now.Before(until) {
		return true
	}
	delete(c.suppressed, repoPath)
	return false
}

// HandleExternalChange routes a host-provided file-change event (e.g. from a
// non-macOS IDE FileSystemWatcher) through the coordinator's closed state and
// echo suppression window, invoking onChange only when the event is active.
func (c *WatcherCoordinator) HandleExternalChange(repoPath string, onChange func(string)) bool {
	if c == nil || repoPath == "" {
		return false
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed || c.IsSuppressed(repoPath) {
		return false
	}
	if onChange != nil {
		onChange(repoPath)
	}
	return true
}

// Flush waits for any in-flight or unpaused pending SetRepos calls to complete.
func (c *WatcherCoordinator) Flush() {
	if c == nil || c.watcher == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.inFlight || (!c.closed && c.pending && !c.paused) {
		c.cond.Wait()
	}
}

// Close closes the underlying watcher, stops the background worker, and waits
// for any in-flight SetRepos call to return. Safe to call multiple times.
func (c *WatcherCoordinator) Close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.pending = false
		c.pendingRepos = nil
		c.cond.Broadcast()
		done := c.done
		c.mu.Unlock()

		if c.watcher != nil {
			c.watcher.Close()
		}
		if done != nil {
			<-done
		}
	})
}

func (c *WatcherCoordinator) ensureWorkerLocked() {
	if c.started {
		return
	}
	c.started = true
	c.done = make(chan struct{})
	go c.run()
}

func (c *WatcherCoordinator) run() {
	defer close(c.done)
	for {
		c.mu.Lock()
		for !c.closed && (!c.pending || c.paused) {
			c.cond.Wait()
		}
		if c.closed {
			c.mu.Unlock()
			return
		}
		repos := c.pendingRepos
		c.pendingRepos = nil
		c.pending = false
		nextPaths := collectRepoPaths(repos)
		if maps.Equal(c.syncedPaths, nextPaths) {
			c.cond.Broadcast()
			c.mu.Unlock()
			continue
		}
		c.syncedPaths = nextPaths
		c.inFlight = true
		c.mu.Unlock()

		c.watcher.SetRepos(repos)

		c.mu.Lock()
		c.inFlight = false
		if !c.pending || c.paused || c.closed {
			c.cond.Broadcast()
		}
		c.mu.Unlock()
	}
}

func collectRepoPaths(repos []model.RepoSummary) map[string]struct{} {
	if len(repos) == 0 {
		return nil
	}
	paths := make(map[string]struct{}, len(repos))
	for _, repo := range repos {
		if repo.Path != "" {
			paths[repo.Path] = struct{}{}
		}
	}
	if len(paths) == 0 {
		return nil
	}
	return paths
}

func repoPathsEqual(current map[string]struct{}, repos []model.RepoSummary) bool {
	seen := 0
	for _, repo := range repos {
		if repo.Path == "" {
			continue
		}
		if _, ok := current[repo.Path]; !ok {
			return false
		}
		seen++
	}
	if len(current) <= 1 {
		return seen >= len(current)
	}
	if seen < len(current) {
		return false
	}
	return maps.Equal(current, collectRepoPaths(repos))
}
