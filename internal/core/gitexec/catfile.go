package gitexec

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultCatFileMaxRepos    = 4
	defaultCatFileIdleTimeout = 30 * time.Second
	catFileCheckChunkMaxSpecs = 64
	catFileCheckChunkMaxBytes = 8 << 10
)

var (
	errCatFileMissing  = errors.New("git object not found")
	errCatFileTooLarge = errors.New("git object exceeds size limit")
)

// CatFileMeta describes a single object returned by git cat-file --batch-check.
type CatFileMeta struct {
	OID     string
	Type    string
	Size    int64
	Missing bool
}

type catFileMode uint8

const (
	catFileModeCheck catFileMode = iota
	catFileModeBatch
)

type catFileWorker struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    *bufio.Reader
	gitPath   string
	repoKey   string
	mode      catFileMode
	indexInfo fs.FileInfo

	killMu sync.Mutex
	closed bool
}

func (w *catFileWorker) abort() {
	w.killMu.Lock()
	if !w.closed && w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
	w.killMu.Unlock()
}

func (w *catFileWorker) close(kill bool) {
	if w == nil {
		return
	}
	_ = w.stdin.Close()
	w.killMu.Lock()
	if kill && !w.closed && w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
	w.closed = true
	w.killMu.Unlock()
	_ = w.cmd.Wait()
}

type catFileRepoEntry struct {
	repoKey string
	check   *catFileWorker
	batch   *catFileWorker
	timer   *time.Timer
	gen     uint64
}

type catFilePool struct {
	mu          sync.Mutex
	closed      bool
	maxRepos    int
	idleTimeout time.Duration
	entries     []*catFileRepoEntry // LRU at index 0, MRU at end
}

func newCatFilePool() *catFilePool {
	return &catFilePool{
		maxRepos:    defaultCatFileMaxRepos,
		idleTimeout: defaultCatFileIdleTimeout,
	}
}

func (p *catFilePool) take(repoKey string, mode catFileMode) *catFileWorker {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, e := range p.entries {
		if e.repoKey != repoKey {
			continue
		}
		var w *catFileWorker
		if mode == catFileModeCheck {
			w, e.check = e.check, nil
		} else {
			w, e.batch = e.batch, nil
		}
		if e.check == nil && e.batch == nil {
			if e.timer != nil {
				e.timer.Stop()
				e.timer = nil
			}
			copy(p.entries[i:], p.entries[i+1:])
			p.entries[len(p.entries)-1] = nil
			p.entries = p.entries[:len(p.entries)-1]
		} else {
			p.moveToMRULocked(i)
		}
		return w
	}
	return nil
}

func (p *catFilePool) put(w *catFileWorker) {
	if w == nil {
		return
	}
	var toClose []*catFileWorker
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		w.close(false)
		return
	}
	var entry *catFileRepoEntry
	for i, e := range p.entries {
		if e.repoKey == w.repoKey {
			entry = e
			p.moveToMRULocked(i)
			break
		}
	}
	if entry == nil {
		if len(p.entries) >= p.maxRepos {
			evicted := p.entries[0]
			copy(p.entries, p.entries[1:])
			p.entries[len(p.entries)-1] = nil
			p.entries = p.entries[:len(p.entries)-1]
			if evicted.timer != nil {
				evicted.timer.Stop()
				evicted.timer = nil
			}
			if evicted.check != nil {
				toClose = append(toClose, evicted.check)
				evicted.check = nil
			}
			if evicted.batch != nil {
				toClose = append(toClose, evicted.batch)
				evicted.batch = nil
			}
		}
		entry = &catFileRepoEntry{repoKey: w.repoKey}
		p.entries = append(p.entries, entry)
	}
	if w.mode == catFileModeCheck {
		if entry.check != nil {
			toClose = append(toClose, entry.check)
		}
		entry.check = w
	} else {
		if entry.batch != nil {
			toClose = append(toClose, entry.batch)
		}
		entry.batch = w
	}
	entry.gen++
	gen := entry.gen
	if entry.timer != nil {
		entry.timer.Stop()
	}
	entry.timer = time.AfterFunc(p.idleTimeout, func() {
		p.expire(entry, gen)
	})
	p.mu.Unlock()

	for _, old := range toClose {
		old.close(false)
	}
}

func (p *catFilePool) moveToMRULocked(idx int) {
	last := len(p.entries) - 1
	if idx == last {
		return
	}
	e := p.entries[idx]
	copy(p.entries[idx:], p.entries[idx+1:])
	p.entries[last] = e
}

func (p *catFilePool) expire(target *catFileRepoEntry, gen uint64) {
	var checkW, batchW *catFileWorker
	p.mu.Lock()
	for i, e := range p.entries {
		if e != target {
			continue
		}
		if e.gen != gen {
			p.mu.Unlock()
			return
		}
		checkW, e.check = e.check, nil
		batchW, e.batch = e.batch, nil
		e.timer = nil
		copy(p.entries[i:], p.entries[i+1:])
		p.entries[len(p.entries)-1] = nil
		p.entries = p.entries[:len(p.entries)-1]
		break
	}
	p.mu.Unlock()
	checkW.close(false)
	batchW.close(false)
}

func (p *catFilePool) evict(repoKey string) {
	var toClose []*catFileWorker
	p.mu.Lock()
	targetInfo, targetErr := os.Stat(repoKey)
	for i := len(p.entries) - 1; i >= 0; i-- {
		e := p.entries[i]
		match := e.repoKey == repoKey
		if !match && targetErr == nil {
			if info, err := os.Stat(e.repoKey); err == nil && os.SameFile(info, targetInfo) {
				match = true
			}
		}
		if !match {
			continue
		}
		if e.timer != nil {
			e.timer.Stop()
			e.timer = nil
		}
		if e.check != nil {
			toClose = append(toClose, e.check)
			e.check = nil
		}
		if e.batch != nil {
			toClose = append(toClose, e.batch)
			e.batch = nil
		}
		copy(p.entries[i:], p.entries[i+1:])
		p.entries[len(p.entries)-1] = nil
		p.entries = p.entries[:len(p.entries)-1]
	}
	p.mu.Unlock()
	for _, w := range toClose {
		w.close(false)
	}
}

func (p *catFilePool) closeAll() {
	var toClose []*catFileWorker
	p.mu.Lock()
	p.closed = true
	for _, e := range p.entries {
		if e.timer != nil {
			e.timer.Stop()
			e.timer = nil
		}
		if e.check != nil {
			toClose = append(toClose, e.check)
			e.check = nil
		}
		if e.batch != nil {
			toClose = append(toClose, e.batch)
			e.batch = nil
		}
	}
	p.entries = nil
	p.mu.Unlock()
	for _, w := range toClose {
		w.close(false)
	}
}

func startCatFileWorker(repo, repoKey string, mode catFileMode, paths *pathCache, indexInfo fs.FileInfo) (*catFileWorker, error) {
	var args []string
	if mode == catFileModeCheck {
		args = []string{"--no-optional-locks", "cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)"}
	} else {
		args = []string{"--no-optional-locks", "cat-file", "--batch"}
	}
	if paths.gitErr != nil {
		return nil, &GitError{Cmd: append([]string{"git"}, args...), Dir: repo, ExitCode: -1, cause: paths.gitErr}
	}
	cmd := exec.Command(paths.gitPath, args...)
	configureCommand(cmd)
	cmd.Dir = repo
	buildGitEnv(cmd, repo, paths.searchPath)
	applyBundledGitEnv(cmd, paths)
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, &GitError{Cmd: append([]string{"git"}, args...), Dir: repo, ExitCode: -1, cause: err}
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, &GitError{Cmd: append([]string{"git"}, args...), Dir: repo, ExitCode: -1, cause: err}
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdoutPipe.Close()
		return nil, &GitError{Cmd: append([]string{"git"}, args...), Dir: repo, ExitCode: -1, cause: err}
	}
	return &catFileWorker{
		cmd:       cmd,
		stdin:     stdin,
		stdout:    bufio.NewReaderSize(stdoutPipe, 64<<10),
		gitPath:   paths.gitPath,
		repoKey:   repoKey,
		mode:      mode,
		indexInfo: indexInfo,
	}, nil
}

// EvictCatFile closes any idle pooled cat-file workers for repo so removing a
// worktree or temporary directory on Windows is not blocked by an open CWD.
func (r *Runner) EvictCatFile(repo string) {
	if r == nil || r.catfile == nil || repo == "" {
		return
	}
	r.catfile.evict(filepath.Clean(repo))
}

// CatFileBatchCheck queries object metadata using a pooled persistent
// git cat-file --batch-check process per repository.
func (r *Runner) CatFileBatchCheck(ctx context.Context, repo string, specs []string) ([]CatFileMeta, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hasNewline := false
	hasIndex := false
	needsIndexCheck := false
	for _, spec := range specs {
		if strings.IndexByte(spec, 0) >= 0 {
			return nil, fmt.Errorf("invalid Git object spec containing NUL")
		}
		if strings.ContainsAny(spec, "\r\n") {
			hasNewline = true
		}
		if strings.HasPrefix(spec, ":") {
			hasIndex = true
			needsIndexCheck = true
		} else if !isHexOID(spec) {
			needsIndexCheck = true
		}
	}
	if hasNewline {
		return r.catFileBatchCheckOneShotZ(ctx, repo, specs)
	}
	gitDir, hasGitDir := ResolveGitDir(repo)
	if !hasGitDir && hasIndex {
		return r.catFileBatchCheckOneShot(ctx, repo, specs)
	}
	meta, err := r.catFileBatchCheckPersistent(ctx, repo, gitDir, hasGitDir, needsIndexCheck, specs)
	if err == nil || ctx.Err() != nil {
		return meta, err
	}
	return r.catFileBatchCheckOneShot(ctx, repo, specs)
}

func (r *Runner) catFileBatchCheckPersistent(ctx context.Context, repo, gitDir string, hasGitDir, needsIndexCheck bool, specs []string) ([]CatFileMeta, error) {
	if err := r.sem.acquire(ctx, IsBackground(ctx)); err != nil {
		return nil, err
	}
	defer r.sem.release()

	paths := r.resolvePaths()
	repoKey := filepath.Clean(repo)
	var curIndexInfo fs.FileInfo
	if hasGitDir && needsIndexCheck {
		curIndexInfo = statIndexFile(gitDir)
	}

	w := r.catfile.take(repoKey, catFileModeCheck)
	if w != nil {
		if w.gitPath != paths.gitPath || (needsIndexCheck && hasGitDir && !sameFileInfo(w.indexInfo, curIndexInfo)) {
			w.close(false)
			w = nil
		}
	}

	var lastErr error
	for attempt := range 2 {
		reused := w != nil
		if w == nil {
			indexInfo := curIndexInfo
			if hasGitDir && !needsIndexCheck {
				indexInfo = statIndexFile(gitDir)
			}
			var err error
			w, err = startCatFileWorker(repo, repoKey, catFileModeCheck, paths, indexInfo)
			if err != nil {
				return nil, err
			}
		}

		stop := context.AfterFunc(ctx, w.abort)
		results, err := queryCatFileCheck(w, specs)
		stopped := stop()
		if err == nil && stopped {
			if hasGitDir {
				r.catfile.put(w)
			} else {
				w.close(false)
			}
			return results, nil
		}
		w.close(true)
		w = nil
		if !stopped || ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = err
		if !reused || attempt > 0 {
			break
		}
	}
	return nil, lastErr
}

func queryCatFileCheck(w *catFileWorker, specs []string) ([]CatFileMeta, error) {
	results := make([]CatFileMeta, len(specs))
	var req bytes.Buffer
	for start := 0; start < len(specs); {
		req.Reset()
		end := start
		for end < len(specs) && end-start < catFileCheckChunkMaxSpecs && (end == start || req.Len()+len(specs[end])+1 <= catFileCheckChunkMaxBytes) {
			req.WriteString(specs[end])
			req.WriteByte('\n')
			end++
		}
		if _, err := w.stdin.Write(req.Bytes()); err != nil {
			return nil, err
		}
		for i := start; i < end; i++ {
			line, err := w.stdout.ReadString('\n')
			if err != nil {
				return nil, err
			}
			meta, err := parseCatFileMetaLine(strings.TrimSuffix(line, "\n"))
			if err != nil {
				return nil, err
			}
			results[i] = meta
		}
		start = end
	}
	return results, nil
}

func (r *Runner) catFileBatchCheckOneShot(ctx context.Context, repo string, specs []string) ([]CatFileMeta, error) {
	var stdin bytes.Buffer
	for _, spec := range specs {
		stdin.WriteString(spec)
		stdin.WriteByte('\n')
	}
	out, err := r.RunBytesWithStdin(ctx, repo, stdin.Bytes(), "--no-optional-locks", "cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
	if err != nil {
		return nil, err
	}
	return parseCatFileMetaOutput(out, '\n', len(specs))
}

func (r *Runner) catFileBatchCheckOneShotZ(ctx context.Context, repo string, specs []string) ([]CatFileMeta, error) {
	var stdin bytes.Buffer
	for _, spec := range specs {
		stdin.WriteString(spec)
		stdin.WriteByte(0)
	}
	out, err := r.RunBytesWithStdin(ctx, repo, stdin.Bytes(), "--no-optional-locks", "cat-file", "-Z", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
	if err != nil {
		return nil, err
	}
	return parseCatFileMetaOutput(out, 0, len(specs))
}

func parseCatFileMetaOutput(out []byte, delim byte, want int) ([]CatFileMeta, error) {
	results := make([]CatFileMeta, want)
	rem := out
	for i := range want {
		idx := bytes.IndexByte(rem, delim)
		if idx < 0 {
			return nil, fmt.Errorf("truncated git cat-file --batch-check output at entry %d", i)
		}
		meta, err := parseCatFileMetaLine(string(rem[:idx]))
		if err != nil {
			return nil, err
		}
		results[i] = meta
		rem = rem[idx+1:]
	}
	return results, nil
}

func parseCatFileMetaLine(line string) (CatFileMeta, error) {
	line = strings.TrimSuffix(line, "\r")
	if strings.HasSuffix(line, " missing") {
		return CatFileMeta{Missing: true}, nil
	}
	oid, rest, ok := strings.Cut(line, " ")
	if !ok || !isHexOID(oid) {
		return CatFileMeta{}, fmt.Errorf("unexpected git cat-file --batch-check line %q", line)
	}
	typ, sizeStr, ok := strings.Cut(rest, " ")
	if !ok || typ == "" {
		return CatFileMeta{}, fmt.Errorf("unexpected git cat-file --batch-check line %q", line)
	}
	size, err := strconv.ParseInt(sizeStr, 10, 64)
	if err != nil || size < 0 {
		return CatFileMeta{}, fmt.Errorf("invalid git object size in %q", line)
	}
	return CatFileMeta{OID: oid, Type: typ, Size: size}, nil
}

// CatFileBatch reads immutable Git objects by OID using a pooled persistent
// git cat-file --batch process per repository.
func (r *Runner) CatFileBatch(ctx context.Context, repo string, oids []string, maxBytes int64) ([][]byte, error) {
	if len(oids) == 0 {
		return nil, nil
	}
	if maxBytes <= 0 {
		return nil, fmt.Errorf("invalid Git output limit %d", maxBytes)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, oid := range oids {
		if oid == "" || strings.ContainsAny(oid, "\r\n\x00 \t") {
			return nil, fmt.Errorf("invalid Git object ID %q", oid)
		}
	}

	if err := r.sem.acquire(ctx, IsBackground(ctx)); err != nil {
		return nil, err
	}
	defer r.sem.release()

	paths := r.resolvePaths()
	repoKey := filepath.Clean(repo)
	w := r.catfile.take(repoKey, catFileModeBatch)
	if w != nil && w.gitPath != paths.gitPath {
		w.close(false)
		w = nil
	}

	var lastErr error
	for attempt := range 2 {
		reused := w != nil
		if w == nil {
			var err error
			w, err = startCatFileWorker(repo, repoKey, catFileModeBatch, paths, nil)
			if err != nil {
				return nil, err
			}
		}

		stop := context.AfterFunc(ctx, w.abort)
		results, err := queryCatFileBatch(w, oids, maxBytes)
		stopped := stop()
		if err == nil && stopped {
			r.catfile.put(w)
			return results, nil
		}
		w.close(true)
		w = nil
		if !stopped || ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = err
		if errors.Is(err, errCatFileTooLarge) {
			return nil, err
		}
		retryable := reused || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		if attempt == 0 && retryable {
			continue
		}
		break
	}
	return nil, lastErr
}

func queryCatFileBatch(w *catFileWorker, oids []string, maxBytes int64) ([][]byte, error) {
	results := make([][]byte, len(oids))
	var lineBuf [128]byte
	for i, oid := range oids {
		req := append(lineBuf[:0], oid...)
		req = append(req, '\n')
		if _, err := w.stdin.Write(req); err != nil {
			return nil, err
		}
		header, err := w.stdout.ReadString('\n')
		if err != nil {
			return nil, err
		}
		header = strings.TrimSuffix(strings.TrimSuffix(header, "\n"), "\r")
		if strings.HasSuffix(header, " missing") {
			return nil, fmt.Errorf("%w: %s", errCatFileMissing, oid)
		}
		gotOID, rest, ok := strings.Cut(header, " ")
		if !ok || !isHexOID(gotOID) {
			return nil, fmt.Errorf("unexpected git cat-file --batch header %q", header)
		}
		typ, sizeStr, ok := strings.Cut(rest, " ")
		if !ok || typ == "" {
			return nil, fmt.Errorf("unexpected git cat-file --batch header %q", header)
		}
		size, err := strconv.ParseInt(sizeStr, 10, 64)
		if err != nil || size < 0 {
			return nil, fmt.Errorf("invalid git cat-file --batch size in %q", header)
		}
		if size > maxBytes {
			return nil, fmt.Errorf("%w: %d > %d", errCatFileTooLarge, size, maxBytes)
		}
		data := make([]byte, size)
		if size > 0 {
			if _, err := io.ReadFull(w.stdout, data); err != nil {
				return nil, err
			}
		}
		nl, err := w.stdout.ReadByte()
		if err != nil {
			return nil, err
		}
		if nl != '\n' {
			return nil, fmt.Errorf("expected trailing newline after git object %s", oid)
		}
		results[i] = data
	}
	return results, nil
}

func statIndexFile(gitDir string) fs.FileInfo {
	info, err := os.Stat(filepath.Join(gitDir, "index"))
	if err != nil {
		return nil
	}
	return info
}

func sameFileInfo(a, b fs.FileInfo) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func isHexOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
