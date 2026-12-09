package gitexec

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

var fallbackPath = []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"}

type pathCache struct {
	rawPATH    string
	searchPath string
	gitPath    string
	gitErr     error
	lfsPath    string
	lfsErr     error
}

var cachedPaths atomic.Pointer[pathCache]

func resolvedPaths() *pathCache {
	raw := os.Getenv("PATH")
	if cached := cachedPaths.Load(); cached != nil && cached.rawPATH == raw {
		return cached
	}
	searchPath := augmentedPath(raw)
	gitPath, gitErr := lookPath("git", searchPath)
	lfsPath, lfsErr := lookPath("git-lfs", searchPath)
	cached := &pathCache{
		rawPATH:    raw,
		searchPath: searchPath,
		gitPath:    gitPath,
		gitErr:     gitErr,
		lfsPath:    lfsPath,
		lfsErr:     lfsErr,
	}
	cachedPaths.Store(cached)
	return cached
}

type GitError struct {
	Cmd      []string
	Dir      string
	ExitCode int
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
	return message
}

func (e *GitError) Unwrap() error {
	return e.cause
}

// Runner limits the total number of Git and Git LFS commands in flight.
// Create one with NewRunner and share it across services that need the same limit.
type Runner struct {
	slots chan struct{}
}

func NewRunner(maxConcurrent int) *Runner {
	return &Runner{slots: make(chan struct{}, max(1, maxConcurrent))}
}

// Run returns stdout verbatim. Callers can set a deadline on ctx.
func (r *Runner) Run(ctx context.Context, dir string, args ...string) (string, error) {
	output, err := r.RunBytes(ctx, dir, args...)
	return string(output), err
}

func (r *Runner) RunBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return r.run(ctx, dir, "git", nil, 0, nil, args)
}

// RunTo streams Git stdout directly into dst.
func (r *Runner) RunTo(ctx context.Context, dir string, dst io.Writer, args ...string) error {
	_, err := r.run(ctx, dir, "git", nil, 0, dst, args)
	return err
}

// RunBytesLimited fails if Git writes more than maxBytes to stdout.
func (r *Runner) RunBytesLimited(ctx context.Context, dir string, maxBytes int64, args ...string) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("invalid Git output limit %d", maxBytes)
	}
	return r.run(ctx, dir, "git", nil, maxBytes, nil, args)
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

func (r *Runner) RunWithStdin(ctx context.Context, dir string, stdin []byte, args ...string) (string, error) {
	output, err := r.run(ctx, dir, "git", stdin, 0, nil, args)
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
	return r.run(ctx, dir, "git-lfs", nil, 0, nil, args)
}

func (r *Runner) HasLFS() bool {
	return resolvedPaths().lfsErr == nil
}

func (r *Runner) run(ctx context.Context, dir, executable string, stdin []byte, maxBytes int64, dst io.Writer, args []string) ([]byte, error) {
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	paths := resolvedPaths()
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
		return nil, &GitError{Cmd: append([]string{executable}, args...), Dir: dir, ExitCode: -1, cause: err}
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	env := cmd.Environ()
	replaced := false
	for i, entry := range env {
		if strings.HasPrefix(entry, "PATH=") {
			env[i] = "PATH=" + paths.searchPath
			replaced = true
			break
		}
	}
	if !replaced {
		env = append(env, "PATH="+paths.searchPath)
	}
	if dir != "" {
		env = slices.DeleteFunc(env, isLocalGitEnv)
	}
	cmd.Env = env
	// Git subprocesses can keep the output pipes open after the parent exits.
	cmd.WaitDelay = time.Second
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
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
	if err == nil {
		return output, nil
	}
	exitCode := -1
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = ctxErr
	}
	return output, &GitError{
		Cmd:      append([]string{executable}, args...),
		Dir:      dir,
		ExitCode: exitCode,
		Stderr:   stderr.String(),
		cause:    err,
	}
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

// Match git rev-parse --local-env-vars so an inherited Git context cannot
// redirect commands away from the repository chosen by the caller.
func isLocalGitEnv(entry string) bool {
	key, _, _ := strings.Cut(entry, "=")
	switch key {
	case "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS",
		"GIT_CONFIG_COUNT", "GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE",
		"GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_INDEX_FILE",
		"GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX",
		"GIT_SHALLOW_FILE", "GIT_COMMON_DIR":
		return true
	}
	return false
}
