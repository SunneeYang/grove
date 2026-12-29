package gitexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

var fallbackPath = defaultFallbackPath()

type pathCache struct {
	rawPATH     string
	searchPath  string
	source      string
	gitPath     string
	gitErr      error
	lfsPath     string
	lfsErr      error
	execPath    string
	templateDir string
}

const maxGitErrorStdout = 4096

type GitError struct {
	Cmd      []string
	Dir      string
	ExitCode int
	Stdout   string
	Stderr   string
	cause    error
}

func (e *GitError) Error() string {
	executable := "git"
	if len(e.Cmd) != 0 {
		executable = e.Cmd[0]
	}
	message := fmt.Sprintf("%s in %q", executable, e.Dir)
	if e.cause != nil {
		message += ": " + e.cause.Error()
	} else {
		message += fmt.Sprintf(": exit status %d", e.ExitCode)
	}
	if stderr := strings.TrimSpace(e.Stderr); stderr != "" {
		return message + ": " + stderr
	}
	if stdout := strings.TrimSpace(e.Stdout); stdout != "" {
		return message + ": " + stdout
	}
	return message
}

func (e *GitError) Unwrap() error {
	return e.cause
}

type backgroundCtxKey struct{}

// WithBackground marks ctx as a background Git operation whose concurrency is
// capped below Runner's total limit so foreground work does not starve.
func WithBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.WithValue(context.Background(), backgroundCtxKey{}, true)
	}
	if IsBackground(ctx) {
		return ctx
	}
	return context.WithValue(ctx, backgroundCtxKey{}, true)
}

// IsBackground reports whether ctx was tagged by WithBackground.
func IsBackground(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	bg, _ := ctx.Value(backgroundCtxKey{}).(bool)
	return bg
}

type askPassCtxKey struct{}

// WithAskPass binds one remote operation to its own credential bridge without
// changing the default prompt handler of shared desktop runners.
func WithAskPass(ctx context.Context, ap *AskPassServer) context.Context {
	return context.WithValue(ctx, askPassCtxKey{}, ap)
}

type noAskPassCtxKey struct{}

// WithNoAskPass disables interactive AskPass prompts and sets
// GIT_TERMINAL_PROMPT=0 for Git operations using ctx.
func WithNoAskPass(ctx context.Context) context.Context {
	if ctx == nil {
		return context.WithValue(context.Background(), noAskPassCtxKey{}, true)
	}
	if IsNoAskPass(ctx) {
		return ctx
	}
	return context.WithValue(ctx, noAskPassCtxKey{}, true)
}

// IsNoAskPass reports whether ctx was tagged by WithNoAskPass.
func IsNoAskPass(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	noAsk, _ := ctx.Value(noAskPassCtxKey{}).(bool)
	return noAsk
}

type semWaiter struct {
	ready   chan struct{}
	granted bool
}

type prioritySem struct {
	mu       sync.Mutex
	maxTotal int
	maxBG    int
	inFlight int
	fgWait   []*semWaiter
	bgWait   []*semWaiter
}

func newPrioritySem(maxConcurrent int) *prioritySem {
	maxTotal := max(1, maxConcurrent)
	maxBG := max(1, maxTotal-max(2, maxTotal/3))
	return &prioritySem{
		maxTotal: maxTotal,
		maxBG:    maxBG,
	}
}

func (s *prioritySem) acquire(ctx context.Context, bg bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if !bg {
		if s.inFlight < s.maxTotal && len(s.fgWait) == 0 {
			s.inFlight++
			s.mu.Unlock()
			return nil
		}
	} else {
		if s.inFlight < s.maxBG && len(s.fgWait) == 0 && len(s.bgWait) == 0 {
			s.inFlight++
			s.mu.Unlock()
			return nil
		}
	}
	w := &semWaiter{ready: make(chan struct{})}
	if bg {
		s.bgWait = append(s.bgWait, w)
	} else {
		s.fgWait = append(s.fgWait, w)
	}
	s.mu.Unlock()

	select {
	case <-w.ready:
		if err := ctx.Err(); err != nil {
			s.release()
			return err
		}
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		if w.granted {
			s.releaseLocked()
			s.mu.Unlock()
			return ctx.Err()
		}
		if bg {
			s.bgWait = removeSemWaiter(s.bgWait, w)
		} else {
			s.fgWait = removeSemWaiter(s.fgWait, w)
		}
		s.wakeLocked()
		s.mu.Unlock()
		return ctx.Err()
	}
}

func (s *prioritySem) release() {
	s.mu.Lock()
	s.releaseLocked()
	s.mu.Unlock()
}

func (s *prioritySem) releaseLocked() {
	s.inFlight--
	s.wakeLocked()
}

func (s *prioritySem) wakeLocked() {
	for s.inFlight < s.maxTotal && len(s.fgWait) > 0 {
		w := s.fgWait[0]
		s.fgWait[0] = nil
		s.fgWait = s.fgWait[1:]
		if len(s.fgWait) == 0 {
			s.fgWait = nil
		}
		w.granted = true
		s.inFlight++
		close(w.ready)
	}
	if len(s.fgWait) > 0 {
		return
	}
	for s.inFlight < s.maxBG && len(s.bgWait) > 0 {
		w := s.bgWait[0]
		s.bgWait[0] = nil
		s.bgWait = s.bgWait[1:]
		if len(s.bgWait) == 0 {
			s.bgWait = nil
		}
		w.granted = true
		s.inFlight++
		close(w.ready)
	}
}

func removeSemWaiter(queue []*semWaiter, target *semWaiter) []*semWaiter {
	for i, w := range queue {
		if w == target {
			copy(queue[i:], queue[i+1:])
			queue[len(queue)-1] = nil
			queue = queue[:len(queue)-1]
			break
		}
	}
	if len(queue) == 0 {
		return nil
	}
	return queue
}

// Runner limits the total number of Git and Git LFS commands in flight.
// Create one with NewRunner or NewRunnerWithOptions and share it across
// services that need the same limit and toolchain configuration.
type Runner struct {
	sem     *prioritySem
	catfile *catFilePool
	opts    RunnerOptions
	askPass atomic.Pointer[AskPassServer]
	cached  atomic.Pointer[pathCache]

	statusRefreshMu     sync.Mutex
	statusRefresh       map[string]optionalLockState
	slowStatusThreshold time.Duration
	statusRefreshClock  func() time.Time
}

func NewRunner(maxConcurrent int) *Runner {
	return NewRunnerWithOptions(maxConcurrent, RunnerOptions{})
}

func NewRunnerWithOptions(maxConcurrent int, opts RunnerOptions) *Runner {
	ap := opts.AskPass
	opts.AskPass = nil
	r := &Runner{
		sem:     newPrioritySem(maxConcurrent),
		catfile: newCatFilePool(),
		opts:    normalizeRunnerOptions(opts),
	}
	r.askPass.Store(ap)
	return r
}

// Options returns a snapshot of the runner's configuration including any
// currently attached AskPassServer.
func (r *Runner) Options() RunnerOptions {
	if r == nil {
		return RunnerOptions{}
	}
	opts := r.opts
	opts.AskPass = r.askPass.Load()
	return opts
}

// SetAskPass attaches or detaches an interactive AskPassServer safely across goroutines.
func (r *Runner) SetAskPass(ap *AskPassServer) {
	if r == nil {
		return
	}
	r.askPass.Store(ap)
}

func (r *Runner) resolvePaths() *pathCache {
	raw := os.Getenv("PATH")
	if cached := r.cached.Load(); cached != nil && cached.rawPATH == raw {
		return cached
	}
	cached := resolveRunnerPaths(r.opts, raw)
	r.cached.Store(cached)
	return cached
}

// Close shuts down any pooled persistent Git helper processes.
func (r *Runner) Close() {
	if r != nil && r.catfile != nil {
		r.catfile.closeAll()
	}
}

// Run returns stdout verbatim. Callers can set a deadline on ctx.
func (r *Runner) Run(ctx context.Context, dir string, args ...string) (string, error) {
	output, err := r.RunBytes(ctx, dir, args...)
	return string(output), err
}

func (r *Runner) RunBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return r.run(ctx, dir, "git", nil, 0, nil, nil, args)
}

// RunBytesWithEnv runs Git with extra environment variables applied after
// buildGitEnv strips inherited local Git variables.
func (r *Runner) RunBytesWithEnv(ctx context.Context, dir string, extraEnv []string, args ...string) ([]byte, error) {
	return r.run(ctx, dir, "git", nil, 0, nil, extraEnv, args)
}

// RunTo streams Git stdout directly into dst.
func (r *Runner) RunTo(ctx context.Context, dir string, dst io.Writer, args ...string) error {
	_, err := r.run(ctx, dir, "git", nil, 0, dst, nil, args)
	return err
}

// RunBytesLimited fails if Git writes more than maxBytes to stdout.
func (r *Runner) RunBytesLimited(ctx context.Context, dir string, maxBytes int64, args ...string) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("invalid Git output limit %d", maxBytes)
	}
	return r.run(ctx, dir, "git", nil, maxBytes, nil, nil, args)
}

type boundedOutput struct {
	buf   bytes.Buffer
	limit int64
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if int64(b.buf.Len())+int64(len(p)) > b.limit {
		return 0, fmt.Errorf("Git output exceeds %d bytes", b.limit)
	}
	return b.buf.Write(p)
}

func (r *Runner) RunBytesWithStdin(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, error) {
	return r.run(ctx, dir, "git", stdin, 0, nil, nil, args)
}

func (r *Runner) RunWithStdin(ctx context.Context, dir string, stdin []byte, args ...string) (string, error) {
	output, err := r.RunBytesWithStdin(ctx, dir, stdin, args...)
	return string(output), err
}

func (r *Runner) RunLines(ctx context.Context, dir string, args ...string) ([]string, error) {
	output, err := r.Run(ctx, dir, args...)
	if output == "" {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(output, "\n"), "\n"), err
}

func (r *Runner) RunLFS(ctx context.Context, dir string, args ...string) (string, error) {
	output, err := r.RunLFSBytes(ctx, dir, args...)
	return string(output), err
}

func (r *Runner) RunLFSBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return r.run(ctx, dir, "git-lfs", nil, 0, nil, nil, args)
}

func (r *Runner) HasLFS() bool {
	return r.resolvePaths().lfsErr == nil
}

// HasHelper reports whether a Git helper executable (such as
// "git-credential-osxkeychain" or "git-credential-manager") is resolvable from
// this runner's bundled exec-path or search PATH.
func (r *Runner) HasHelper(name string) bool {
	if r == nil || name == "" {
		return false
	}
	paths := r.resolvePaths()
	if paths.execPath != "" {
		if _, err := lookPath(name, paths.execPath); err == nil {
			return true
		}
	}
	_, err := lookPath(name, paths.searchPath)
	return err == nil
}

func (r *Runner) run(ctx context.Context, dir, executable string, stdin []byte, maxBytes int64, dst io.Writer, extraEnv []string, args []string) ([]byte, error) {
	output, _, err := r.runTimed(ctx, dir, executable, stdin, maxBytes, dst, extraEnv, args)
	return output, err
}

func (r *Runner) runTimed(ctx context.Context, dir, executable string, stdin []byte, maxBytes int64, dst io.Writer, extraEnv []string, args []string) ([]byte, time.Duration, error) {
	if err := r.sem.acquire(ctx, IsBackground(ctx)); err != nil {
		return nil, 0, err
	}
	defer r.sem.release()

	paths := r.resolvePaths()
	var path string
	var err error
	switch executable {
	case "git":
		path, err = paths.gitPath, paths.gitErr
	case "git-lfs":
		path, err = paths.lfsPath, paths.lfsErr
	default:
		path, err = lookPath(executable, paths.searchPath)
	}
	if err != nil {
		return nil, 0, &GitError{Cmd: append([]string{executable}, args...), Dir: dir, ExitCode: -1, cause: err}
	}
	cmd := exec.CommandContext(ctx, path, args...)
	configureCommand(cmd)
	cmd.Dir = dir
	buildGitEnv(cmd, dir, paths.searchPath)
	applyBundledGitEnv(cmd, paths)
	noAskPass := IsNoAskPass(ctx) || IsBackground(ctx)
	var askPass *AskPassServer
	if !noAskPass {
		askPass, _ = ctx.Value(askPassCtxKey{}).(*AskPassServer)
		if askPass == nil {
			askPass = r.askPass.Load()
		}
	}
	applyRunEnv(cmd, r.opts.SSHKeyPath, askPass, noAskPass)
	for _, entry := range extraEnv {
		if k, v, ok := strings.Cut(entry, "="); ok {
			cmd.Env = setEnvVar(cmd.Env, k, v)
		}
	}
	// Git subprocesses can keep the output pipes open after the parent exits.
	cmd.WaitDelay = time.Second
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	execStarted := r.now()
	var output []byte
	switch {
	case dst != nil:
		cmd.Stdout = dst
		err = cmd.Run()
	case maxBytes == 0:
		output, err = cmd.Output()
	default:
		stdout := &boundedOutput{limit: maxBytes}
		cmd.Stdout = stdout
		err = cmd.Run()
		if err == nil {
			output = stdout.buf.Bytes()
		}
	}
	elapsed := r.now().Sub(execStarted)
	if err == nil {
		return output, elapsed, nil
	}
	exitCode := -1
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = ctxErr
	}
	return output, elapsed, &GitError{
		Cmd:      append([]string{executable}, args...),
		Dir:      dir,
		ExitCode: exitCode,
		Stdout:   capGitErrorOutput(output),
		Stderr:   stderr.String(),
		cause:    err,
	}
}

func capGitErrorOutput(output []byte) string {
	if len(output) == 0 || bytes.IndexByte(output, 0) >= 0 {
		return ""
	}
	if len(output) > maxGitErrorStdout {
		output = output[:maxGitErrorStdout]
		for len(output) > 0 && !utf8.Valid(output) {
			output = output[:len(output)-1]
		}
		return strings.TrimSpace(string(output)) + "\n…(truncated)"
	}
	return string(output)
}

func lookPath(executable, searchPath string) (string, error) {
	for _, dir := range filepath.SplitList(searchPath) {
		if path, err := exec.LookPath(filepath.Join(dir, executable)); err == nil {
			return path, nil
		}
	}
	return "", &exec.Error{Name: executable, Err: exec.ErrNotFound}
}

func augmentedPath(path string) string {
	// Relative entries would resolve inside the selected repository for child commands.
	dirs := slices.DeleteFunc(filepath.SplitList(path), func(dir string) bool {
		return !filepath.IsAbs(dir)
	})
	for _, dir := range fallbackPath {
		if filepath.IsAbs(dir) && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

func buildGitEnv(cmd *exec.Cmd, dir, searchPath string) {
	env := cmd.Environ()
	replaced := false
	for i, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(key, "PATH") {
			env[i] = key + "=" + searchPath
			replaced = true
			break
		}
	}
	if !replaced {
		env = append(env, "PATH="+searchPath)
	}
	if dir != "" {
		env = slices.DeleteFunc(env, isLocalGitEnv)
	}
	cmd.Env = env
}

func applyBundledGitEnv(cmd *exec.Cmd, paths *pathCache) {
	if paths == nil || (paths.execPath == "" && paths.templateDir == "") {
		return
	}
	env := cmd.Env
	if env == nil {
		env = cmd.Environ()
	}
	if paths.execPath != "" {
		env = setEnvVar(env, "GIT_EXEC_PATH", paths.execPath)
	}
	if paths.templateDir != "" {
		env = setEnvVar(env, "GIT_TEMPLATE_DIR", paths.templateDir)
	}
	cmd.Env = env
}

func applyRunEnv(cmd *exec.Cmd, sshKeyPath string, askPass *AskPassServer, noAskPass bool) {
	env := cmd.Env
	if env == nil {
		env = cmd.Environ()
	}
	if sshCmd := FormatGITSSHCommand(sshKeyPath); sshCmd != "" {
		env = setEnvVar(env, "GIT_SSH_COMMAND", sshCmd)
	}
	if noAskPass {
		env = slices.DeleteFunc(env, isGroveAskPassEnv)
		env = setEnvVar(env, "GIT_TERMINAL_PROMPT", "0")
		env = setEnvVar(env, "GCM_INTERACTIVE", "never")
	} else if askPass != nil {
		for _, entry := range askPass.Env() {
			if k, v, ok := strings.Cut(entry, "="); ok {
				env = setEnvVar(env, k, v)
			}
		}
	}
	cmd.Env = env
}

func isGroveAskPassEnv(entry string) bool {
	key, _, _ := strings.Cut(entry, "=")
	switch strings.ToUpper(key) {
	case "GROVE_ASKPASS_MODE", "GROVE_ASKPASS_ADDR", "GROVE_ASKPASS_TOKEN":
		return true
	}
	return false
}

func setEnvVar(env []string, key, value string) []string {
	replaced := false
	out := env[:0]
	for _, entry := range env {
		k, _, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(k, key) {
			if !replaced {
				out = append(out, key+"="+value)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, key+"="+value)
	}
	return out
}

// ResolveGitDir resolves the absolute Git directory for a standard repo or
// linked worktree without spawning Git. Returns ("", false) when fallback to
// git rev-parse is needed.
func ResolveGitDir(repoPath string) (string, bool) {
	if repoPath == "" {
		return "", false
	}
	dotGit := filepath.Join(repoPath, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", false
	}
	var gitDir string
	switch {
	case info.IsDir():
		gitDir = dotGit
	case info.Mode().IsRegular():
		data, err := os.ReadFile(dotGit)
		if err != nil {
			return "", false
		}
		line, _, _ := strings.Cut(string(data), "\n")
		line = strings.TrimSuffix(line, "\r")
		target, ok := strings.CutPrefix(line, "gitdir:")
		if !ok {
			return "", false
		}
		target = strings.TrimSpace(target)
		if target == "" {
			return "", false
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(repoPath, target)
		}
		target = filepath.Clean(target)
		st, err := os.Stat(target)
		if err != nil || !st.IsDir() {
			return "", false
		}
		gitDir = target
	default:
		return "", false
	}
	if _, err := os.Stat(filepath.Join(gitDir, "HEAD")); err != nil {
		return "", false
	}
	abs, err := filepath.Abs(gitDir)
	if err != nil {
		return gitDir, true
	}
	return abs, true
}

// ResolveCommonDir resolves the absolute Git common directory for a standard
// repo or linked worktree without spawning Git. Returns ("", false) when
// fallback to git rev-parse is needed.
func ResolveCommonDir(repoPath string) (string, bool) {
	gitDir, ok := ResolveGitDir(repoPath)
	if !ok {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if errors.Is(err, os.ErrNotExist) {
		return gitDir, true
	}
	if err != nil {
		return "", false
	}
	target := strings.TrimRight(string(data), "\r\n")
	if target == "" {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(gitDir, target)
	}
	target = filepath.Clean(target)
	st, err := os.Stat(target)
	if err != nil || !st.IsDir() {
		return "", false
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return target, true
	}
	return abs, true
}

// Match git rev-parse --local-env-vars so an inherited Git context cannot
// redirect commands away from the repository chosen by the caller.
func isLocalGitEnv(entry string) bool {
	key, _, _ := strings.Cut(entry, "=")
	switch strings.ToUpper(key) {
	case "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS",
		"GIT_CONFIG_COUNT", "GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE",
		"GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_INDEX_FILE",
		"GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX",
		"GIT_SHALLOW_FILE", "GIT_COMMON_DIR":
		return true
	}
	return false
}
