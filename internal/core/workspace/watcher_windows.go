//go:build windows

package workspace

import (
	"maps"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

const winWatchFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
	windows.FILE_NOTIFY_CHANGE_DIR_NAME |
	windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
	windows.FILE_NOTIFY_CHANGE_SIZE

// RepoWatcher watches repository .git directories on Windows using overlapped
// ReadDirectoryChangesW without polling. Callbacks may run concurrently and
// finish before Close returns.
type RepoWatcher struct {
	debounce time.Duration
	changed  func(string)

	mu           sync.Mutex
	closed       bool
	watchedPaths map[string]struct{}
	repos        map[string]*winWatchedRepo
	wg           sync.WaitGroup
	callbacks    sync.WaitGroup
}

type winWatchedRepo struct {
	repoPath  string
	gitDir    string
	handle    windows.Handle
	stopEvent windows.Handle
	timerMu   sync.Mutex
	timer     *time.Timer
	stopped   bool
}

func NewRepoWatcher(debounce time.Duration, onRepoChanged func(string)) (*RepoWatcher, error) {
	return &RepoWatcher{
		debounce: debounce,
		changed:  onRepoChanged,
		repos:    make(map[string]*winWatchedRepo),
	}, nil
}

func (w *RepoWatcher) SetRepos(repos []model.RepoSummary) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	next := make(map[string]struct{}, len(repos))
	for _, repo := range repos {
		if repo.Path != "" {
			next[repo.Path] = struct{}{}
		}
	}
	if maps.Equal(w.watchedPaths, next) {
		w.mu.Unlock()
		return
	}
	w.watchedPaths = next

	var toStop []*winWatchedRepo
	for path, entry := range w.repos {
		if _, ok := next[path]; !ok {
			delete(w.repos, path)
			toStop = append(toStop, entry)
		}
	}
	var toStart []*winWatchedRepo
	for path := range next {
		if _, ok := w.repos[path]; ok {
			continue
		}
		entry, err := w.openRepo(path)
		if err != nil {
			continue
		}
		w.repos[path] = entry
		w.wg.Add(1)
		toStart = append(toStart, entry)
	}
	w.mu.Unlock()

	for _, entry := range toStop {
		w.stopRepo(entry)
	}
	for _, entry := range toStart {
		go w.watchRepo(entry)
	}
}

func (w *RepoWatcher) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	toStop := make([]*winWatchedRepo, 0, len(w.repos))
	for path, entry := range w.repos {
		toStop = append(toStop, entry)
		delete(w.repos, path)
	}
	w.mu.Unlock()

	for _, entry := range toStop {
		w.stopRepo(entry)
	}
	w.wg.Wait()
	w.callbacks.Wait()
}

func (w *RepoWatcher) openRepo(repoPath string) (*winWatchedRepo, error) {
	gitDir, ok := gitexec.ResolveCommonDir(repoPath)
	if !ok {
		gitDir = filepath.Join(repoPath, ".git")
	}
	dirPtr, err := windows.UTF16PtrFromString(gitDir)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(
		dirPtr,
		windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		return nil, err
	}
	stopEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(handle)
		return nil, err
	}
	return &winWatchedRepo{
		repoPath:  repoPath,
		gitDir:    gitDir,
		handle:    handle,
		stopEvent: stopEvent,
	}, nil
}

func (w *RepoWatcher) stopRepo(entry *winWatchedRepo) {
	entry.timerMu.Lock()
	entry.stopped = true
	if entry.timer != nil && entry.timer.Stop() {
		w.callbacks.Done()
	}
	entry.timer = nil
	entry.timerMu.Unlock()
	_ = windows.SetEvent(entry.stopEvent)
}

func (w *RepoWatcher) schedule(entry *winWatchedRepo) {
	if w.changed == nil {
		return
	}
	entry.timerMu.Lock()
	defer entry.timerMu.Unlock()
	if entry.stopped {
		return
	}
	if entry.timer != nil && entry.timer.Stop() {
		w.callbacks.Done()
	}
	w.callbacks.Add(1)
	entry.timer = time.AfterFunc(w.debounce, func() {
		defer w.callbacks.Done()
		w.changed(entry.repoPath)
	})
}

func (w *RepoWatcher) watchRepo(entry *winWatchedRepo) {
	defer w.wg.Done()
	defer func() {
		_ = windows.CloseHandle(entry.handle)
		_ = windows.CloseHandle(entry.stopEvent)
	}()

	ioEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(ioEvent) }()

	buf := make([]byte, 32*1024)
	handles := []windows.Handle{ioEvent, entry.stopEvent}

	for {
		_ = windows.ResetEvent(ioEvent)
		var ov windows.Overlapped
		ov.HEvent = ioEvent
		var returned uint32
		err := windows.ReadDirectoryChanges(
			entry.handle,
			&buf[0],
			uint32(len(buf)),
			true,
			winWatchFilter,
			&returned,
			&ov,
			0,
		)
		if err != nil && err != windows.ERROR_IO_PENDING {
			return
		}
		waitRes, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
		if err != nil || waitRes == windows.WAIT_OBJECT_0+1 {
			_ = windows.CancelIoEx(entry.handle, &ov)
			var ignored uint32
			_ = windows.GetOverlappedResult(entry.handle, &ov, &ignored, true)
			return
		}
		var n uint32
		if err := windows.GetOverlappedResult(entry.handle, &ov, &n, false); err != nil {
			if err == windows.ERROR_OPERATION_ABORTED {
				return
			}
			continue
		}
		if n == 0 || winBufferHasRelevantChange(buf[:n]) {
			w.schedule(entry)
		}
	}
}

func winBufferHasRelevantChange(buf []byte) bool {
	offset := 0
	for offset+int(unsafe.Sizeof(windows.FileNotifyInformation{})) <= len(buf) {
		info := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[offset]))
		nameBytes := int(info.FileNameLength)
		nameStart := offset + int(unsafe.Offsetof(info.FileName))
		if nameBytes > 0 && nameStart+nameBytes <= len(buf) {
			u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[nameStart])), nameBytes/2)
			if shouldNotifyGitRelPath(windows.UTF16ToString(u16)) {
				return true
			}
		}
		if info.NextEntryOffset == 0 {
			break
		}
		offset += int(info.NextEntryOffset)
	}
	return false
}
