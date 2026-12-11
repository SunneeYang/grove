//go:build linux

package workspace

import (
	"bytes"
	"encoding/binary"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

const inotifyDirMask uint32 = unix.IN_CLOSE_WRITE |
	unix.IN_MODIFY |
	unix.IN_MOVED_TO |
	unix.IN_MOVED_FROM |
	unix.IN_CREATE |
	unix.IN_DELETE |
	unix.IN_DELETE_SELF |
	unix.IN_MOVE_SELF |
	unix.IN_ONLYDIR |
	unix.IN_DONT_FOLLOW

// RepoWatcher watches repository .git metadata directories on Linux using inotify.
// Callbacks may run concurrently and must finish before Close returns.
type RepoWatcher struct {
	inotifyFd int
	wakeFd    int
	debounce  time.Duration
	changed   func(string)

	control      sync.Mutex
	started      bool
	watchedPaths map[string]struct{}
	sets         chan []model.RepoSummary
	applied      chan struct{}
	done         chan struct{}
	callbacks    sync.WaitGroup
}

func NewRepoWatcher(debounce time.Duration, onRepoChanged func(string)) (*RepoWatcher, error) {
	inotifyFd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, err
	}
	wakeFd, err := unix.Eventfd(0, unix.EFD_CLOEXEC|unix.EFD_NONBLOCK)
	if err != nil {
		_ = unix.Close(inotifyFd)
		return nil, err
	}
	return &RepoWatcher{
		inotifyFd: inotifyFd,
		wakeFd:    wakeFd,
		debounce:  debounce,
		changed:   onRepoChanged,
		sets:      make(chan []model.RepoSummary, 1),
		applied:   make(chan struct{}),
		done:      make(chan struct{}),
	}, nil
}

func (w *RepoWatcher) wake() {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], 1)
	for {
		_, err := unix.Write(w.wakeFd, buf[:])
		if err != unix.EINTR {
			return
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
	w.wake()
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
			w.wake()
			<-w.done
		} else {
			_ = unix.Close(w.wakeFd)
			_ = unix.Close(w.inotifyFd)
			close(w.done)
		}
	}
	w.control.Unlock()
	w.callbacks.Wait()
}

type linuxWatchedRepo struct {
	path   string
	gitDir string
	dirs   map[string]int // absolute dir path -> watch descriptor
	timer  *time.Timer
}

type linuxWatchEntry struct {
	path   string
	relDir string
	repos  map[*linuxWatchedRepo]struct{}
}

type linuxRepoTouch struct {
	changed  bool
	needSync bool
}

func (w *RepoWatcher) run() {
	repos := make(map[string]*linuxWatchedRepo)
	watches := make(map[int]*linuxWatchEntry)
	enospc := false

	defer func() {
		for _, repo := range repos {
			w.stopTimer(repo)
		}
		_ = unix.Close(w.wakeFd)
		_ = unix.Close(w.inotifyFd)
		close(w.done)
	}()

	buf := make([]byte, 32*1024)
	fds := []unix.PollFd{
		{Fd: int32(w.inotifyFd), Events: unix.POLLIN},
		{Fd: int32(w.wakeFd), Events: unix.POLLIN},
	}

	for {
		fds[0].Revents = 0
		fds[1].Revents = 0
		_, err := unix.Poll(fds, -1)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return
		}

		if fds[0].Revents&unix.POLLIN != 0 {
			touched := w.drainInotify(buf, repos, watches)
			for repo, touch := range touched {
				synced := false
				if touch.needSync && !enospc {
					synced, enospc = w.syncPaths(repo, watches)
				}
				if synced || touch.changed {
					w.schedule(repo)
				}
			}
		}

		if fds[1].Revents&unix.POLLIN != 0 {
			w.drainWake()
			select {
			case set, ok := <-w.sets:
				if !ok {
					return
				}
				// Reset watch-exhaustion latch when repo set changes so removals can recover watches.
				enospc = w.syncRepos(set, repos, watches)
				w.applied <- struct{}{}
			default:
			}
		}
	}
}

func (w *RepoWatcher) drainWake() {
	var buf [8]byte
	for {
		_, err := unix.Read(w.wakeFd, buf[:])
		if err == unix.EINTR {
			continue
		}
		return
	}
}

func (w *RepoWatcher) drainInotify(buf []byte, repos map[string]*linuxWatchedRepo, watches map[int]*linuxWatchEntry) map[*linuxWatchedRepo]linuxRepoTouch {
	touched := make(map[*linuxWatchedRepo]linuxRepoTouch)
	for {
		n, err := unix.Read(w.inotifyFd, buf)
		if err == unix.EINTR {
			continue
		}
		if err == unix.EAGAIN || err == unix.EWOULDBLOCK || n <= 0 {
			return touched
		}
		if err != nil {
			return touched
		}
		parseInotifyBuffer(buf[:n], repos, watches, touched, w.removeWatch)
	}
}

func parseInotifyBuffer(
	buf []byte,
	repos map[string]*linuxWatchedRepo,
	watches map[int]*linuxWatchEntry,
	touched map[*linuxWatchedRepo]linuxRepoTouch,
	removeWatch func(watches map[int]*linuxWatchEntry, wd int, kernelRemoved bool),
) {
	offset := 0
	for offset+unix.SizeofInotifyEvent <= len(buf) {
		ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[offset]))
		nameStart := offset + unix.SizeofInotifyEvent
		nameEnd := nameStart + int(ev.Len)
		if nameEnd > len(buf) {
			break
		}
		var name string
		if ev.Len > 0 {
			raw := buf[nameStart:nameEnd]
			if nul := bytes.IndexByte(raw, 0); nul >= 0 {
				raw = raw[:nul]
			}
			name = string(raw)
		}
		offset = nameEnd

		if ev.Mask&unix.IN_Q_OVERFLOW != 0 {
			for _, repo := range repos {
				t := touched[repo]
				t.changed = true
				t.needSync = true
				touched[repo] = t
			}
			continue
		}

		wd := int(ev.Wd)
		entry, ok := watches[wd]
		if !ok {
			continue
		}

		if ev.Mask&unix.IN_IGNORED != 0 {
			for repo := range entry.repos {
				t := touched[repo]
				t.needSync = true
				touched[repo] = t
			}
			removeWatch(watches, wd, true)
			continue
		}

		if ev.Mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0 {
			for repo := range entry.repos {
				t := touched[repo]
				t.needSync = true
				if entry.relDir != "refs" && entry.relDir != "logs/refs" {
					t.changed = true
				}
				touched[repo] = t
			}
			removeWatch(watches, wd, false)
			continue
		}

		relPath := name
		if entry.relDir != "" {
			if name != "" {
				relPath = entry.relDir + "/" + name
			} else {
				relPath = entry.relDir
			}
		}

		notify := shouldNotifyGitRelPath(relPath)
		needSync := ev.Mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0 &&
			ev.Mask&unix.IN_ISDIR != 0 &&
			shouldWatchGitSubdir(relPath)
		if !notify && !needSync {
			continue
		}
		for repo := range entry.repos {
			t := touched[repo]
			t.changed = t.changed || notify
			t.needSync = t.needSync || needSync
			touched[repo] = t
		}
	}
}

func shouldWatchGitSubdir(relPath string) bool {
	p := strings.ToLower(strings.TrimPrefix(relPath, "/"))
	switch p {
	case "logs", "logs/refs", "refs", "worktrees", "rebase-merge", "rebase-apply",
		"refs/heads", "refs/remotes", "refs/tags",
		"logs/refs/heads", "logs/refs/remotes", "logs/refs/tags":
		return true
	}
	return strings.HasPrefix(p, "refs/heads/") ||
		strings.HasPrefix(p, "refs/remotes/") ||
		strings.HasPrefix(p, "refs/tags/") ||
		strings.HasPrefix(p, "logs/refs/heads/") ||
		strings.HasPrefix(p, "logs/refs/remotes/") ||
		strings.HasPrefix(p, "logs/refs/tags/") ||
		strings.HasPrefix(p, "worktrees/")
}

func (w *RepoWatcher) schedule(repo *linuxWatchedRepo) {
	if w.changed == nil {
		return
	}
	w.stopTimer(repo)
	w.callbacks.Add(1)
	repo.timer = time.AfterFunc(w.debounce, func() {
		defer w.callbacks.Done()
		w.changed(repo.path)
	})
}

func (w *RepoWatcher) stopTimer(repo *linuxWatchedRepo) {
	if repo.timer != nil && repo.timer.Stop() {
		w.callbacks.Done()
	}
	repo.timer = nil
}

func (w *RepoWatcher) removeWatch(watches map[int]*linuxWatchEntry, wd int, kernelRemoved bool) {
	entry, ok := watches[wd]
	if !ok {
		return
	}
	for repo := range entry.repos {
		delete(repo.dirs, entry.path)
	}
	delete(watches, wd)
	if !kernelRemoved {
		_, _ = unix.InotifyRmWatch(w.inotifyFd, uint32(wd))
	}
}

func (w *RepoWatcher) detachRepoDir(repo *linuxWatchedRepo, dirPath string, wd int, watches map[int]*linuxWatchEntry) {
	delete(repo.dirs, dirPath)
	entry, ok := watches[wd]
	if !ok {
		return
	}
	delete(entry.repos, repo)
	if len(entry.repos) == 0 {
		delete(watches, wd)
		_, _ = unix.InotifyRmWatch(w.inotifyFd, uint32(wd))
	}
}

func (w *RepoWatcher) syncRepos(set []model.RepoSummary, repos map[string]*linuxWatchedRepo, watches map[int]*linuxWatchEntry) (enospc bool) {
	wanted := make(map[string]bool, len(set))
	for _, summary := range set {
		if summary.Path != "" {
			wanted[summary.Path] = true
		}
	}
	for path, repo := range repos {
		if !wanted[path] {
			w.stopTimer(repo)
			for dirPath, wd := range repo.dirs {
				w.detachRepoDir(repo, dirPath, wd, watches)
			}
			delete(repos, path)
		}
	}
	for path := range wanted {
		repo := repos[path]
		if repo == nil {
			gitDir, ok := gitexec.ResolveCommonDir(path)
			if !ok {
				gitDir = filepath.Join(path, ".git")
			}
			repo = &linuxWatchedRepo{
				path:   path,
				gitDir: gitDir,
				dirs:   make(map[string]int),
			}
			repos[path] = repo
		}
		if enospc {
			continue
		}
		if _, watching := repo.dirs[repo.gitDir]; !watching {
			_, hitLimit := w.syncPaths(repo, watches)
			if hitLimit {
				enospc = true
			}
		}
	}
	return enospc
}

func (w *RepoWatcher) syncPaths(repo *linuxWatchedRepo, watches map[int]*linuxWatchEntry) (changed bool, enospc bool) {
	dirs := linuxMetadataDirs(repo.gitDir)
	for dirPath, wd := range repo.dirs {
		if _, ok := dirs[dirPath]; !ok {
			w.detachRepoDir(repo, dirPath, wd, watches)
			changed = true
		}
	}
	addDir := func(dirPath, relDir string) {
		if enospc {
			return
		}
		if _, ok := repo.dirs[dirPath]; ok {
			return
		}
		wd, err := unix.InotifyAddWatch(w.inotifyFd, dirPath, inotifyDirMask)
		if err != nil {
			// Graceful fallback when fs.inotify.max_user_watches or FD limits are exhausted.
			if err == unix.ENOSPC || err == unix.EMFILE || err == unix.ENFILE {
				enospc = true
			}
			return
		}
		repo.dirs[dirPath] = wd
		entry := watches[wd]
		if entry == nil {
			entry = &linuxWatchEntry{
				path:   dirPath,
				relDir: relDir,
				repos:  make(map[*linuxWatchedRepo]struct{}),
			}
			watches[wd] = entry
		}
		entry.repos[repo] = struct{}{}
		changed = true
	}

	// Watch the .git root first so watch exhaustion cannot drop top-level HEAD/index tracking.
	if rel, ok := dirs[repo.gitDir]; ok {
		addDir(repo.gitDir, rel)
	}
	for dirPath, rel := range dirs {
		if dirPath == repo.gitDir {
			continue
		}
		addDir(dirPath, rel)
	}
	return changed, enospc
}

func linuxMetadataDirs(gitDir string) map[string]string {
	dirs := map[string]string{
		gitDir:                                "",
		filepath.Join(gitDir, "logs"):         "logs",
		filepath.Join(gitDir, "logs", "refs"): "logs/refs",
		filepath.Join(gitDir, "refs"):         "refs",
		filepath.Join(gitDir, "worktrees"):    "worktrees",
		filepath.Join(gitDir, "rebase-merge"): "rebase-merge",
		filepath.Join(gitDir, "rebase-apply"): "rebase-apply",
	}
	walkSubtree := func(root string) {
		_ = filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return nil
			}
			rel, rerr := filepath.Rel(gitDir, p)
			if rerr != nil {
				return nil
			}
			dirs[p] = filepath.ToSlash(rel)
			return nil
		})
	}
	for _, name := range []string{"heads", "remotes", "tags"} {
		walkSubtree(filepath.Join(gitDir, "refs", name))
		walkSubtree(filepath.Join(gitDir, "logs", "refs", name))
	}
	wtRoot := filepath.Join(gitDir, "worktrees")
	if entries, err := os.ReadDir(wtRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				dirs[filepath.Join(wtRoot, entry.Name())] = "worktrees/" + entry.Name()
			}
		}
	}
	return dirs
}
