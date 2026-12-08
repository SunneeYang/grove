package workspace

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"grove/internal/core/model"
)

const watcherWakeID = 1

// RepoWatcher watches repository metadata and debounces notifications by repo.
// Callbacks may run concurrently and must return before Close can finish.
type RepoWatcher struct {
	queue    int
	debounce time.Duration
	changed  func(string)

	control   sync.Mutex
	started   bool
	sets      chan []model.RepoSummary
	applied   chan struct{}
	done      chan struct{}
	callbacks sync.WaitGroup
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
		queue: queue, debounce: debounce, changed: onRepoChanged,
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
	if !w.started {
		if len(repos) == 0 {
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
	repo  *watchedRepo
	path  string
	probe bool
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
		touched := make(map[*watchedRepo]bool)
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
			touched[file.repo] = touched[file.repo] || !file.probe
			if event.Fflags&(unix.NOTE_RENAME|unix.NOTE_DELETE|unix.NOTE_REVOKE) != 0 {
				closeWatch(files, fd)
			}
		}
		for repo, changed := range touched {
			if w.syncPaths(repo, files) || changed {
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
	paths := metadataPaths(filepath.Join(repo.path, ".git"))
	for path, fd := range repo.files {
		if _, ok := paths[path]; !ok {
			closeWatch(files, fd)
			changed = true
		}
	}
	for path, probe := range paths {
		if _, ok := repo.files[path]; ok {
			continue
		}
		fd, err := unix.Open(path, unix.O_EVTONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			continue
		}
		event := unix.Kevent_t{Ident: uint64(fd), Filter: unix.EVFILT_VNODE, Flags: unix.EV_ADD | unix.EV_CLEAR,
			Fflags: unix.NOTE_WRITE | unix.NOTE_RENAME | unix.NOTE_DELETE | unix.NOTE_EXTEND | unix.NOTE_ATTRIB | unix.NOTE_REVOKE}
		if _, err := unix.Kevent(w.queue, []unix.Kevent_t{event}, nil, nil); err != nil {
			_ = unix.Close(fd)
			continue
		}
		repo.files[path], files[fd] = fd, watchedFile{repo, path, probe}
		changed = true
	}
	return changed
}

func metadataPaths(gitDir string) map[string]bool {
	paths := make(map[string]bool)
	for _, name := range []string{"", "logs", "refs/stash", "logs/refs/stash", "worktrees"} {
		paths[filepath.Join(gitDir, name)] = false
	}
	// Parent directories only detect allowed paths appearing or disappearing.
	// Writes to refs/orca and its optional reflogs never qualify on their own.
	for _, name := range []string{"refs", "logs/refs"} {
		paths[filepath.Join(gitDir, name)] = true
	}
	for _, name := range []string{"heads", "remotes", "tags"} {
		root := filepath.Join(gitDir, "refs", name)
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				paths[path] = false
			}
			return nil
		})
	}
	worktrees := filepath.Join(gitDir, "worktrees")
	entries, _ := os.ReadDir(worktrees)
	for _, entry := range entries {
		if entry.IsDir() {
			paths[filepath.Join(worktrees, entry.Name())] = false
		}
	}
	return paths
}
