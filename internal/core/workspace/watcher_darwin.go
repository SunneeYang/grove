package workspace

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"grove/internal/core/model"
)

const (
	watcherWakeID        = 1
	watcherFDHeadroom    = 256
	defaultMaxWatcherFDs = 1024
	hardMaxWatcherFDs    = 8192
	watcherVnodeFlags    = unix.NOTE_WRITE | unix.NOTE_RENAME | unix.NOTE_DELETE | unix.NOTE_EXTEND | unix.NOTE_REVOKE
)

// RepoWatcher watches repository metadata and debounces notifications by repo.
// Callbacks may run concurrently and must return before Close can finish.
type RepoWatcher struct {
	queue    int
	debounce time.Duration
	changed  func(string)
	maxFDs   int

	control      sync.Mutex
	started      bool
	watchedPaths map[string]struct{}
	sets         chan []model.RepoSummary
	applied      chan struct{}
	done         chan struct{}
	callbacks    sync.WaitGroup
}

func maxWatcherFDs() int {
	var lim unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &lim); err != nil {
		return defaultMaxWatcherFDs
	}
	if lim.Cur <= watcherFDHeadroom {
		return max(16, int(lim.Cur)/2)
	}
	limit := lim.Cur - watcherFDHeadroom
	if limit > hardMaxWatcherFDs {
		return hardMaxWatcherFDs
	}
	return int(limit)
}

func NewRepoWatcher(debounce time.Duration, onRepoChanged func(string)) (*RepoWatcher, error) {
	syscall.ForkLock.RLock()
	queue, err := unix.Kqueue()
	if err == nil {
		unix.CloseOnExec(queue)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	w := &RepoWatcher{
		queue: queue, debounce: debounce, changed: onRepoChanged, maxFDs: maxWatcherFDs(),
		sets: make(chan []model.RepoSummary, 1), applied: make(chan struct{}), done: make(chan struct{}),
	}
	if err := w.controlEvent(unix.EV_ADD|unix.EV_CLEAR, 0); err != nil {
		_ = unix.Close(queue)
		return nil, err
	}
	return w, nil
}

func (w *RepoWatcher) controlEvent(flags uint16, notes uint32) error {
	event := unix.Kevent_t{Ident: watcherWakeID, Filter: unix.EVFILT_USER, Flags: flags, Fflags: notes}
	for {
		_, err := unix.Kevent(w.queue, []unix.Kevent_t{event}, nil, nil)
		if err != unix.EINTR {
			return err
		}
	}
}

func (w *RepoWatcher) SetRepos(repos []model.RepoSummary) {
	w.control.Lock()
	defer w.control.Unlock()
	select {
	case <-w.done:
		return
	default:
	}
	next := make(map[string]struct{}, len(repos))
	for _, repo := range repos {
		if repo.Path != "" {
			next[repo.Path] = struct{}{}
		}
	}
	if maps.Equal(w.watchedPaths, next) {
		return
	}
	w.watchedPaths = next
	if !w.started {
		if len(next) == 0 {
			return
		}
		w.started = true
		go w.run()
	}
	w.sets <- repos
	_ = w.controlEvent(0, unix.NOTE_TRIGGER)
	select {
	case <-w.applied:
	case <-w.done:
	}
}

func (w *RepoWatcher) Close() {
	w.control.Lock()
	select {
	case <-w.done:
	default:
		if w.started {
			close(w.sets)
			_ = w.controlEvent(0, unix.NOTE_TRIGGER)
			<-w.done
		} else {
			_ = unix.Close(w.queue)
			close(w.done)
		}
	}
	w.control.Unlock()
	w.callbacks.Wait()
}

type watchedRepo struct {
	path  string
	files map[string]int
	timer *time.Timer
}

type watchedFile struct {
	repo       *watchedRepo
	path       string
	probe      bool
	structural bool
	isGitRoot  bool
	isLogsDir  bool
}

type watchSpec struct {
	probe      bool
	structural bool
	isGitRoot  bool
	isLogsDir  bool
}

type repoTouch struct {
	changed  bool
	needSync bool
}

func (w *RepoWatcher) run() {
	repos := make(map[string]*watchedRepo)
	files := make(map[int]watchedFile)
	defer func() {
		for _, repo := range repos {
			w.stopTimer(repo)
		}
		for fd := range files {
			_ = unix.Close(fd)
		}
		_ = unix.Close(w.queue)
		close(w.done)
	}()
	var events [64]unix.Kevent_t
	for {
		n, err := unix.Kevent(w.queue, nil, events[:], nil)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return
		}
		touched := make(map[*watchedRepo]repoTouch)
		wake := false
		for _, event := range events[:n] {
			if event.Filter == unix.EVFILT_USER {
				wake = true
				continue
			}
			fd := int(event.Ident)
			file, ok := files[fd]
			if !ok {
				continue
			}
			touch := touched[file.repo]
			touch.changed = touch.changed || !file.probe
			if event.Fflags&(unix.NOTE_RENAME|unix.NOTE_DELETE|unix.NOTE_REVOKE) != 0 {
				closeWatch(files, fd)
				touch.needSync = true
			} else if file.probe || file.structural {
				touch.needSync = true
			} else if file.isGitRoot && missingChildAppeared(file.repo, file.path, "logs", "refs", "worktrees") {
				touch.needSync = true
			} else if file.isLogsDir && missingChildAppeared(file.repo, file.path, "refs") {
				touch.needSync = true
			}
			touched[file.repo] = touch
		}
		for repo, touch := range touched {
			synced := false
			if touch.needSync {
				synced = w.syncPaths(repo, files)
			}
			if synced || touch.changed {
				w.stopTimer(repo)
				w.callbacks.Add(1)
				repo.timer = time.AfterFunc(w.debounce, func() {
					defer w.callbacks.Done()
					w.changed(repo.path)
				})
			}
		}
		if wake {
			set, ok := <-w.sets
			if !ok {
				return
			}
			w.syncRepos(set, repos, files)
			w.applied <- struct{}{}
		}
	}
}

func missingChildAppeared(repo *watchedRepo, dir string, names ...string) bool {
	for _, name := range names {
		child := filepath.Join(dir, name)
		if _, watching := repo.files[child]; watching {
			continue
		}
		if _, err := os.Lstat(child); err == nil {
			return true
		}
	}
	return false
}

func (w *RepoWatcher) stopTimer(repo *watchedRepo) {
	if repo.timer != nil && repo.timer.Stop() {
		w.callbacks.Done()
	}
}

func (w *RepoWatcher) syncRepos(set []model.RepoSummary, repos map[string]*watchedRepo, files map[int]watchedFile) {
	wanted := make(map[string]bool, len(set))
	for _, summary := range set {
		if summary.Path != "" {
			wanted[summary.Path] = true
		}
	}
	for path, repo := range repos {
		if !wanted[path] {
			w.stopTimer(repo)
			for _, fd := range repo.files {
				closeWatch(files, fd)
			}
			delete(repos, path)
		}
	}
	for path := range wanted {
		repo := repos[path]
		if repo == nil {
			repo = &watchedRepo{path: path, files: make(map[string]int)}
			repos[path] = repo
		}
		if _, watching := repo.files[filepath.Join(path, ".git")]; !watching {
			w.syncPaths(repo, files)
		}
	}
}

func closeWatch(files map[int]watchedFile, fd int) {
	file := files[fd]
	delete(file.repo.files, file.path)
	delete(files, fd)
	_ = unix.Close(fd)
}

func (w *RepoWatcher) syncPaths(repo *watchedRepo, files map[int]watchedFile) (changed bool) {
	gitDir := filepath.Join(repo.path, ".git")
	paths := metadataPaths(gitDir)
	for path, fd := range repo.files {
		if _, ok := paths[path]; !ok {
			closeWatch(files, fd)
			changed = true
		}
	}
	type pendingWatch struct {
		fd   int
		file watchedFile
	}
	var pending []pendingWatch
	openPath := func(path string, spec watchSpec) {
		if _, ok := repo.files[path]; ok {
			return
		}
		if w.maxFDs > 0 && len(files)+len(pending) >= w.maxFDs {
			return
		}
		fd, err := unix.Open(path, unix.O_EVTONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return
		}
		pending = append(pending, pendingWatch{
			fd: fd,
			file: watchedFile{
				repo:       repo,
				path:       path,
				probe:      spec.probe,
				structural: spec.structural,
				isGitRoot:  spec.isGitRoot,
				isLogsDir:  spec.isLogsDir,
			},
		})
	}
	// Open the .git root first so an FD cap cannot prevent tracking the repo root.
	if spec, ok := paths[gitDir]; ok {
		openPath(gitDir, spec)
	}
	for path, spec := range paths {
		if path == gitDir {
			continue
		}
		openPath(path, spec)
	}
	if len(pending) == 0 {
		return changed
	}
	changelist := make([]unix.Kevent_t, len(pending))
	for i, item := range pending {
		changelist[i] = unix.Kevent_t{
			Ident:  uint64(item.fd),
			Filter: unix.EVFILT_VNODE,
			Flags:  unix.EV_ADD | unix.EV_CLEAR,
			Fflags: watcherVnodeFlags,
		}
	}
	var err error
	for {
		_, err = unix.Kevent(w.queue, changelist, nil, nil)
		if err != unix.EINTR {
			break
		}
	}
	if err == nil {
		for _, item := range pending {
			repo.files[item.file.path], files[item.fd] = item.fd, item.file
		}
		return true
	}
	// Fall back to individual registration so one failed descriptor does not drop the batch.
	for i, item := range pending {
		for {
			_, err = unix.Kevent(w.queue, changelist[i:i+1], nil, nil)
			if err != unix.EINTR {
				break
			}
		}
		if err != nil {
			_ = unix.Close(item.fd)
			continue
		}
		repo.files[item.file.path], files[item.fd] = item.fd, item.file
		changed = true
	}
	return changed
}

func metadataPaths(gitDir string) map[string]watchSpec {
	paths := map[string]watchSpec{
		gitDir:                                   {isGitRoot: true},
		filepath.Join(gitDir, "logs"):            {isLogsDir: true},
		filepath.Join(gitDir, "refs/stash"):      {},
		filepath.Join(gitDir, "logs/refs/stash"): {},
		filepath.Join(gitDir, "worktrees"):       {structural: true},
		// Parent directories only detect allowed paths appearing or disappearing.
		// Writes to refs/orca and its optional reflogs never qualify on their own.
		filepath.Join(gitDir, "refs"):      {probe: true, structural: true},
		filepath.Join(gitDir, "logs/refs"): {probe: true, structural: true},
	}
	for _, name := range []string{"heads", "remotes", "tags"} {
		root := filepath.Join(gitDir, "refs", name)
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				paths[path] = watchSpec{structural: true}
			}
			return nil
		})
	}
	worktrees := filepath.Join(gitDir, "worktrees")
	entries, _ := os.ReadDir(worktrees)
	for _, entry := range entries {
		if entry.IsDir() {
			paths[filepath.Join(worktrees, entry.Name())] = watchSpec{}
		}
	}
	return paths
}
