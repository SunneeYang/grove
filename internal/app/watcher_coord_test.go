package app

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"grove/internal/core/model"
	"grove/internal/core/workspace"
)

var _ RepoSetter = (*workspace.RepoWatcher)(nil)

type fakeWatcher struct {
	mu      sync.Mutex
	calls   [][]string
	closed  int
	blockOn chan struct{} // when non-nil, SetRepos signals entered and waits on release
	entered chan struct{}
	release chan struct{}
}

func (f *fakeWatcher) SetRepos(repos []model.RepoSummary) {
	f.mu.Lock()
	paths := make([]string, 0, len(repos))
	for _, r := range repos {
		if r.Path != "" {
			paths = append(paths, r.Path)
		}
	}
	f.calls = append(f.calls, paths)
	blockOn := f.blockOn
	entered := f.entered
	release := f.release
	f.blockOn = nil // block only once unless re-armed
	f.mu.Unlock()

	if blockOn != nil {
		if entered != nil {
			close(entered)
		}
		if release != nil {
			<-release
		}
	}
}

func (f *fakeWatcher) Close() {
	f.mu.Lock()
	f.closed++
	release := f.release
	f.release = nil
	f.mu.Unlock()
	if release != nil {
		select {
		case <-release:
		default:
			close(release)
		}
	}
}

func (f *fakeWatcher) snapshotCalls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = slices.Clone(c)
	}
	return out
}

func (f *fakeWatcher) closeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func reposOf(paths ...string) []model.RepoSummary {
	out := make([]model.RepoSummary, len(paths))
	for i, p := range paths {
		out[i] = model.RepoSummary{Path: p}
	}
	return out
}

func TestWatcherCoordinatorCoalescesIntermediateSnapshots(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	fake := &fakeWatcher{
		blockOn: make(chan struct{}),
		entered: entered,
		release: release,
	}
	coord := NewWatcherCoordinator(fake, 0)
	t.Cleanup(coord.Close)

	// Start first SetRepos and block inside it.
	coord.QueueRepos(reposOf("/a"), false)
	<-entered

	// Queue multiple snapshots while first SetRepos is in flight; only the latest should run next.
	coord.QueueRepos(reposOf("/a", "/b"), false)
	coord.QueueRepos(reposOf("/a", "/b", "/c"), false)
	coord.QueueRepos(reposOf("/a", "/d"), false)

	close(release)
	coord.Flush()

	calls := fake.snapshotCalls()
	if len(calls) != 2 {
		t.Fatalf("SetRepos call count = %d (%v), want 2 (coalesced)", len(calls), calls)
	}
	if !slices.Equal(calls[0], []string{"/a"}) || !slices.Equal(calls[1], []string{"/a", "/d"}) {
		t.Fatalf("SetRepos calls = %v, want [[/a] [/a /d]]", calls)
	}

	// Redundant snapshot with same path set should be skipped.
	coord.QueueRepos(reposOf("/d", "/a"), false)
	coord.Flush()
	if got := len(fake.snapshotCalls()); got != 2 {
		t.Fatalf("redundant QueueRepos triggered SetRepos: count=%d, want 2", got)
	}
}

func TestWatcherCoordinatorScanningGate(t *testing.T) {
	fake := &fakeWatcher{}
	coord := NewWatcherCoordinator(fake, 0)
	t.Cleanup(coord.Close)

	// Hold updates while scanning is true.
	coord.QueueRepos(reposOf("/a"), true)
	coord.QueueRepos(reposOf("/a", "/b"), true)
	coord.Flush()
	if got := len(fake.snapshotCalls()); got != 0 {
		t.Fatalf("SetRepos called during scanning: %v", fake.snapshotCalls())
	}

	// Resume flushes the latest held snapshot.
	coord.Resume()
	coord.Flush()
	calls := fake.snapshotCalls()
	if len(calls) != 1 || !slices.Equal(calls[0], []string{"/a", "/b"}) {
		t.Fatalf("after Resume calls = %v, want [[/a /b]]", calls)
	}

	// Hold again, then release via a non-scanning QueueRepos.
	coord.QueueRepos(reposOf("/c"), true)
	coord.Flush()
	if got := len(fake.snapshotCalls()); got != 1 {
		t.Fatalf("SetRepos called during second scan: %v", fake.snapshotCalls())
	}
	coord.QueueRepos(reposOf("/c", "/d"), false)
	coord.Flush()
	calls = fake.snapshotCalls()
	if len(calls) != 2 || !slices.Equal(calls[1], []string{"/c", "/d"}) {
		t.Fatalf("after non-scanning QueueRepos calls = %v, want second=[/c /d]", calls)
	}
}

func TestWatcherCoordinatorEchoSuppressionAndCleanup(t *testing.T) {
	coord := NewWatcherCoordinator(nil, 0)
	if coord.echoWindow != WatcherEchoWindow {
		t.Fatalf("default echoWindow = %v, want %v", coord.echoWindow, WatcherEchoWindow)
	}

	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	coord.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	if coord.IsSuppressed("/repo/a") || coord.IsSuppressed("") {
		t.Fatal("unsuppressed repo reported as suppressed")
	}

	// Default window suppression.
	coord.Suppress("/repo/a", 0)
	if !coord.IsSuppressed("/repo/a") {
		t.Fatal("repo should be suppressed immediately after Suppress")
	}
	advance(WatcherEchoWindow - time.Millisecond)
	if !coord.IsSuppressed("/repo/a") {
		t.Fatal("repo should still be suppressed just before deadline")
	}
	advance(time.Millisecond)
	if coord.IsSuppressed("/repo/a") {
		t.Fatal("repo should not be suppressed at/after deadline")
	}

	// Shorter overlapping suppression must not shorten an existing longer window.
	coord.Suppress("/repo/b", 2*time.Second)
	coord.Suppress("/repo/b", 100*time.Millisecond)
	advance(500 * time.Millisecond)
	if !coord.IsSuppressed("/repo/b") {
		t.Fatal("shorter Suppress shortened existing longer suppression window")
	}
	advance(2 * time.Second)
	if coord.IsSuppressed("/repo/b") {
		t.Fatal("longer suppression window should have expired")
	}

	// Expired entries are cleaned when the suppression map reaches the cleanup threshold.
	for i := range suppressCleanupThreshold {
		coord.Suppress(fmt.Sprintf("/stale/%d", i), 100*time.Millisecond)
	}
	advance(200 * time.Millisecond)
	coord.Suppress("/fresh/repo", 500*time.Millisecond)

	coord.suppressMu.Lock()
	mapSize := len(coord.suppressed)
	coord.suppressMu.Unlock()
	if mapSize != 1 {
		t.Fatalf("suppressed map size after cleanup = %d, want 1", mapSize)
	}
}

func TestWatcherCoordinatorCloseIdempotentAndRaceFree(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	fake := &fakeWatcher{
		blockOn: make(chan struct{}),
		entered: entered,
		release: release,
	}
	coord := NewWatcherCoordinator(fake, 50*time.Millisecond)

	coord.QueueRepos(reposOf("/repo"), false)
	<-entered

	// Concurrent Close, QueueRepos, Flush, Suppress, IsSuppressed must all be race-free.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			coord.Close()
		})
		wg.Go(func() {
			coord.QueueRepos(reposOf("/repo", "/other"), false)
			coord.Flush()
		})
		wg.Go(func() {
			coord.Suppress("/repo", 0)
			_ = coord.IsSuppressed("/repo")
		})
	}
	wg.Wait()

	if got := fake.closeCount(); got != 1 {
		t.Fatalf("watcher.Close call count = %d, want 1", got)
	}

	// Further calls after Close are safe no-ops.
	coord.QueueRepos(reposOf("/after-close"), false)
	coord.Resume()
	coord.Flush()
	coord.Close()
	if got := fake.closeCount(); got != 1 {
		t.Fatalf("watcher.Close call count after second Close = %d, want 1", got)
	}
}

func TestWatcherCoordinatorDuplicatePathsEdgeCase(t *testing.T) {
	fake := &fakeWatcher{}
	coord := NewWatcherCoordinator(fake, 0)
	t.Cleanup(coord.Close)

	coord.QueueRepos(reposOf("/a", "/b"), false)
	coord.Flush()

	// Duplicate "/a" with missing "/b" has count 2 == len(current) but is NOT equal.
	coord.QueueRepos(reposOf("/a", "/a"), false)
	coord.Flush()

	calls := fake.snapshotCalls()
	if len(calls) != 2 {
		t.Fatalf("duplicate path set with missing repo was wrongly deduplicated: calls=%v", calls)
	}
}
