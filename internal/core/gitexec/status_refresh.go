package gitexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultSlowStatusThreshold = 500 * time.Millisecond

type optionalLockState uint8

const (
	optionalLockIdle optionalLockState = iota
	optionalLockPending
	optionalLockInFlight
	optionalLockConsumed
)

func (r *Runner) now() time.Time {
	if r != nil && r.statusRefreshClock != nil {
		return r.statusRefreshClock()
	}
	return time.Now()
}

func (r *Runner) statusThreshold() time.Duration {
	if r != nil && r.slowStatusThreshold > 0 {
		return r.slowStatusThreshold
	}
	return defaultSlowStatusThreshold
}

// RunSummaryStatusBytes runs `git status` for workspace summary and linked-worktree
// dirty scans. It defaults to `--no-optional-locks`, and after a slow successful
// read-only run (>500ms excluding semaphore wait) arms at most one bounded
// optional-lock status per resolved gitdir in this process.
func (r *Runner) RunSummaryStatusBytes(ctx context.Context, dir string, statusArgs ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	gitDir, hasGitDir := resolveTrackedGitDir(dir)
	if hasGitDir && r.tryReserveOptionalLock(gitDir) {
		optArgs := make([]string, 0, 1+len(statusArgs))
		optArgs = append(optArgs, "status")
		optArgs = append(optArgs, statusArgs...)
		out, _, err := r.runTimed(ctx, dir, "git", nil, 0, nil, nil, optArgs)
		if err == nil {
			r.finishOptionalLock(gitDir, optionalLockConsumed)
			return out, nil
		}
		if ctx.Err() != nil {
			r.finishOptionalLock(gitDir, optionalLockPending)
			return out, err
		}
		if isIndexLockContention(err) {
			// Leave eligibility pending and immediately fall back to read-only status.
			r.finishOptionalLock(gitDir, optionalLockPending)
			roArgs := make([]string, 0, 2+len(statusArgs))
			roArgs = append(roArgs, "--no-optional-locks", "status")
			roArgs = append(roArgs, statusArgs...)
			return r.RunBytes(ctx, dir, roArgs...)
		}
		r.finishOptionalLock(gitDir, optionalLockConsumed)
		return out, err
	}

	roArgs := make([]string, 0, 2+len(statusArgs))
	roArgs = append(roArgs, "--no-optional-locks", "status")
	roArgs = append(roArgs, statusArgs...)
	out, elapsed, err := r.runTimed(ctx, dir, "git", nil, 0, nil, nil, roArgs)
	if err == nil && hasGitDir && elapsed > r.statusThreshold() {
		r.armOptionalLockIfIdle(gitDir)
	}
	return out, err
}

func (r *Runner) tryReserveOptionalLock(gitDir string) bool {
	if optionalLocksDisabledByEnv() {
		return false
	}
	r.statusRefreshMu.Lock()
	pending := r.statusRefresh[gitDir] == optionalLockPending
	r.statusRefreshMu.Unlock()
	if !pending {
		return false
	}
	if !optionalLockPreconditionsMet(gitDir, r.now()) {
		return false
	}
	r.statusRefreshMu.Lock()
	defer r.statusRefreshMu.Unlock()
	if r.statusRefresh[gitDir] != optionalLockPending {
		return false
	}
	r.statusRefresh[gitDir] = optionalLockInFlight
	return true
}

func (r *Runner) armOptionalLockIfIdle(gitDir string) {
	r.statusRefreshMu.Lock()
	defer r.statusRefreshMu.Unlock()
	if r.statusRefresh == nil {
		r.statusRefresh = make(map[string]optionalLockState)
	}
	if r.statusRefresh[gitDir] == optionalLockIdle {
		r.statusRefresh[gitDir] = optionalLockPending
	}
}

func (r *Runner) finishOptionalLock(gitDir string, next optionalLockState) {
	r.statusRefreshMu.Lock()
	defer r.statusRefreshMu.Unlock()
	if r.statusRefresh[gitDir] == optionalLockInFlight {
		r.statusRefresh[gitDir] = next
	}
}

func resolveTrackedGitDir(dir string) (string, bool) {
	gitDir, ok := ResolveGitDir(dir)
	if !ok {
		return "", false
	}
	if real, err := filepath.EvalSymlinks(gitDir); err == nil {
		return real, true
	}
	return gitDir, true
}

func optionalLocksDisabledByEnv() bool {
	raw, ok := os.LookupEnv("GIT_OPTIONAL_LOCKS")
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false", "no", "off":
		return true
	default:
		return false
	}
}

func optionalLockPreconditionsMet(gitDir string, now time.Time) bool {
	idxInfo, err := os.Stat(filepath.Join(gitDir, "index"))
	if err != nil || !idxInfo.Mode().IsRegular() {
		return false
	}
	// Require index mtime strictly older than current second to avoid racy-git writes.
	if idxInfo.ModTime().Unix() >= now.Unix() {
		return false
	}
	if _, err := os.Lstat(filepath.Join(gitDir, "index.lock")); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	return true
}

func isIndexLockContention(err error) bool {
	var gitErr *GitError
	if !errors.As(err, &gitErr) {
		return false
	}
	msg := strings.ToLower(gitErr.Stderr)
	if !strings.Contains(msg, "index.lock") {
		return false
	}
	return strings.Contains(msg, "file exists") ||
		strings.Contains(msg, "unable to create") ||
		strings.Contains(msg, "another git process") ||
		strings.Contains(msg, "could not lock") ||
		strings.Contains(msg, "cannot lock")
}
