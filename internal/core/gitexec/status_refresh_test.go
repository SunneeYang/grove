package gitexec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func installStatusLoggingGit(t *testing.T, logPath, hookScript string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("logging git wrapper requires POSIX sh")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "git")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nprintf '%%s\\t%%s\\n' \"$PWD\" \"$*\" >> %q\n%s\nexec %q \"$@\"\n", logPath, hookScript, realGit)
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func countStatusArgs(t *testing.T, logPath string) (readOnly, optionalLock int) {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0
	}
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		_, args, ok := strings.Cut(line, "\t")
		if !ok {
			args = line
		}
		switch {
		case strings.HasPrefix(args, "--no-optional-locks status "):
			readOnly++
		case strings.HasPrefix(args, "status "):
			optionalLock++
		}
	}
	return readOnly, optionalLock
}

func ageIndexFile(t *testing.T, repoPath string) string {
	t.Helper()
	gitDir, ok := ResolveGitDir(repoPath)
	if !ok {
		t.Fatalf("ResolveGitDir(%q) failed", repoPath)
	}
	idx := filepath.Join(gitDir, "index")
	old := time.Now().Add(-5 * time.Second)
	if err := os.Chtimes(idx, old, old); err != nil {
		t.Fatalf("chtimes %s: %v", idx, err)
	}
	return gitDir
}

func TestSummaryStatusFastNeverOmitsAndSlowArmsOnce(t *testing.T) {
	repo, git := newTestRepo(t)
	writeTestFile(t, repo, "a.txt", "hello\n")
	git("add", "a.txt")
	git("commit", "-m", "init")
	ageIndexFile(t, repo)

	dir := t.TempDir()
	logPath := filepath.Join(dir, "git.log")
	wrapper := installStatusLoggingGit(t, logPath, "")

	var (
		clockMu   sync.Mutex
		clockNow  = time.Now()
		clockStep = 10 * time.Millisecond
	)
	setStep := func(d time.Duration) {
		clockMu.Lock()
		clockStep = d
		clockMu.Unlock()
	}

	runner := NewRunnerWithOptions(2, RunnerOptions{
		GitSource:     gitSourceCustom,
		CustomGitPath: wrapper,
	})
	t.Cleanup(runner.Close)
	runner.statusRefreshClock = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		clockNow = clockNow.Add(clockStep)
		return clockNow
	}

	args := []string{"--porcelain=v2", "--branch", "-z", "--untracked-files=normal", "--ignore-submodules=none"}

	// Fast read-only scans (<=500ms default threshold) never omit --no-optional-locks.
	for range 3 {
		if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	ro, opt := countStatusArgs(t, logPath)
	if ro != 3 || opt != 0 {
		t.Fatalf("after 3 fast scans: readOnly=%d optionalLock=%d, want 3/0", ro, opt)
	}

	// One slow read-only scan (>500ms) arms the resolved gitdir for a single optional-lock run.
	setStep(600 * time.Millisecond)
	if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
		t.Fatal(err)
	}
	ro, opt = countStatusArgs(t, logPath)
	if ro != 4 || opt != 0 {
		t.Fatalf("after slow arming scan: readOnly=%d optionalLock=%d, want 4/0", ro, opt)
	}

	// Next scan omits --no-optional-locks once.
	setStep(10 * time.Millisecond)
	ageIndexFile(t, repo)
	if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
		t.Fatal(err)
	}
	ro, opt = countStatusArgs(t, logPath)
	if ro != 4 || opt != 1 {
		t.Fatalf("after one-shot optional-lock scan: readOnly=%d optionalLock=%d, want 4/1", ro, opt)
	}

	// Subsequent scans remain read-only even if slow again.
	setStep(600 * time.Millisecond)
	ageIndexFile(t, repo)
	for range 2 {
		if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	ro, opt = countStatusArgs(t, logPath)
	if ro != 6 || opt != 1 {
		t.Fatalf("after consumed subsequent scans: readOnly=%d optionalLock=%d, want 6/1", ro, opt)
	}
}

func TestSummaryStatusExcludesSemaphoreWait(t *testing.T) {
	repo, git := newTestRepo(t)
	writeTestFile(t, repo, "a.txt", "hello\n")
	git("add", "a.txt")
	git("commit", "-m", "init")
	ageIndexFile(t, repo)

	dir := t.TempDir()
	logPath := filepath.Join(dir, "git.log")
	ready := filepath.Join(dir, "ready")
	release := filepath.Join(dir, "release")
	// Only the blocker invocation waits until released; git status runs immediately once it gets the slot.
	hook := fmt.Sprintf(
		"if [ \"${1:-}\" = rev-parse ]; then : > %q; while [ ! -f %q ]; do sleep 0.01; done; fi",
		ready, release,
	)
	wrapper := installStatusLoggingGit(t, logPath, hook)

	var (
		clockMu  sync.Mutex
		clockNow = time.Now()
	)
	runner := NewRunnerWithOptions(1, RunnerOptions{
		GitSource:     gitSourceCustom,
		CustomGitPath: wrapper,
	})
	t.Cleanup(runner.Close)
	runner.statusRefreshClock = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return clockNow
	}

	blockerDone := make(chan error, 1)
	go func() {
		_, err := runner.Run(t.Context(), repo, "rev-parse", "HEAD")
		blockerDone <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	args := []string{"--porcelain=v2", "--branch", "-z"}
	statusDone := make(chan error, 1)
	go func() {
		_, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...)
		statusDone <- err
	}()
	// Wait briefly so RunSummaryStatusBytes is queued on r.sem.acquire, advance the fake
	// clock by 10s while queued (>>500ms threshold), then release the blocker.
	time.Sleep(40 * time.Millisecond)
	clockMu.Lock()
	clockNow = clockNow.Add(10 * time.Second)
	clockMu.Unlock()
	if err := os.WriteFile(release, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := <-statusDone; err != nil {
		t.Fatal(err)
	}
	if err := <-blockerDone; err != nil {
		t.Fatal(err)
	}

	// Next scan must still be read-only because semaphore wait is excluded from status duration.
	if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
		t.Fatal(err)
	}
	ro, opt := countStatusArgs(t, logPath)
	if ro != 2 || opt != 0 {
		t.Fatalf("semaphore wait wrongly armed optional-lock: readOnly=%d optionalLock=%d, want 2/0", ro, opt)
	}
}

func TestSummaryStatusPreconditionsRacyEnvLockAndConcurrentSlot(t *testing.T) {
	repo, git := newTestRepo(t)
	writeTestFile(t, repo, "tracked.txt", "v1\n")
	git("add", "tracked.txt")
	git("commit", "-m", "init")

	dir := t.TempDir()
	logPath := filepath.Join(dir, "git.log")
	slowFlag := filepath.Join(dir, "slow")
	optSlowFlag := filepath.Join(dir, "opt-slow")
	hook := fmt.Sprintf(
		"if [ -f %q ]; then sleep 0.08; fi\nif [ \"${1:-}\" = status ] && [ -f %q ]; then sleep 0.12; fi",
		slowFlag, optSlowFlag,
	)
	wrapper := installStatusLoggingGit(t, logPath, hook)

	runner := NewRunnerWithOptions(4, RunnerOptions{
		GitSource:     gitSourceCustom,
		CustomGitPath: wrapper,
	})
	t.Cleanup(runner.Close)
	runner.slowStatusThreshold = 40 * time.Millisecond
	args := []string{"--porcelain=v2", "--branch", "-z"}

	// Arm via slow read-only scan.
	if err := os.WriteFile(slowFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(slowFlag)

	gitDir := ageIndexFile(t, repo)

	// 1. Racy same-second index mtime stays read-only and preserves eligibility.
	now := time.Now()
	if err := os.Chtimes(filepath.Join(gitDir, "index"), now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
		t.Fatal(err)
	}
	ro, opt := countStatusArgs(t, logPath)
	if ro != 2 || opt != 0 {
		t.Fatalf("racy same-second index should stay read-only: readOnly=%d optionalLock=%d, want 2/0", ro, opt)
	}

	// 2. Inherited GIT_OPTIONAL_LOCKS=0 stays read-only and preserves eligibility.
	ageIndexFile(t, repo)
	t.Setenv("GIT_OPTIONAL_LOCKS", "0")
	if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
		t.Fatal(err)
	}
	ro, opt = countStatusArgs(t, logPath)
	if ro != 3 || opt != 0 {
		t.Fatalf("GIT_OPTIONAL_LOCKS=0 should stay read-only: readOnly=%d optionalLock=%d, want 3/0", ro, opt)
	}
	t.Setenv("GIT_OPTIONAL_LOCKS", "1")

	// 3. Busy index.lock + dirty working tree stays read-only, reports dirty, and preserves eligibility.
	writeTestFile(t, repo, "tracked.txt", "dirty\n")
	writeTestFile(t, repo, "untracked.txt", "new\n")
	lockPath := filepath.Join(gitDir, "index.lock")
	if err := os.WriteFile(lockPath, []byte("lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseStatusPorcelainV2(out)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.UnstagedCount != 1 || parsed.UntrackedCount != 1 {
		t.Fatalf("busy index.lock status lost dirty state: %+v", parsed)
	}
	ro, opt = countStatusArgs(t, logPath)
	if ro != 4 || opt != 0 {
		t.Fatalf("busy index.lock should stay read-only: readOnly=%d optionalLock=%d, want 4/0", ro, opt)
	}

	// 4. Remove index.lock and run two concurrent scans -> exactly 1 optional-lock reservation.
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(optSlowFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var errs [2]error
	wg.Add(2)
	for i := range 2 {
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = runner.RunSummaryStatusBytes(t.Context(), repo, args...)
		}(i)
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("concurrent scans failed: %v", errs)
	}
	ro, opt = countStatusArgs(t, logPath)
	if ro != 5 || opt != 1 {
		t.Fatalf("concurrent reservation counts: readOnly=%d optionalLock=%d, want 5/1", ro, opt)
	}
}

func TestSummaryStatusIndexLockRaceFallbackAndStagedContentUnchanged(t *testing.T) {
	repo, git := newTestRepo(t)
	writeTestFile(t, repo, "staged.txt", "base\n")
	writeTestFile(t, repo, "dirty.txt", "base\n")
	git("add", "staged.txt", "dirty.txt")
	git("commit", "-m", "init")

	writeTestFile(t, repo, "staged.txt", "staged-v2\n")
	git("add", "staged.txt")
	writeTestFile(t, repo, "dirty.txt", "dirty-worktree\n")

	dir := t.TempDir()
	logPath := filepath.Join(dir, "git.log")
	slowFlag := filepath.Join(dir, "slow")
	raceLockFlag := filepath.Join(dir, "race-lock")
	hook := fmt.Sprintf(
		"if [ -f %q ]; then sleep 0.08; fi\n"+
			"if [ \"${1:-}\" = status ] && [ -f %q ]; then\n"+
			"  printf \"fatal: Unable to create '.git/index.lock': File exists.\\n\" >&2\n"+
			"  exit 128\n"+
			"fi",
		slowFlag, raceLockFlag,
	)
	wrapper := installStatusLoggingGit(t, logPath, hook)

	runner := NewRunnerWithOptions(2, RunnerOptions{
		GitSource:     gitSourceCustom,
		CustomGitPath: wrapper,
	})
	t.Cleanup(runner.Close)
	runner.slowStatusThreshold = 40 * time.Millisecond
	args := []string{"--porcelain=v2", "--branch", "-z"}

	// Arm via slow read-only scan.
	if err := os.WriteFile(slowFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(slowFlag)
	ageIndexFile(t, repo)

	// Simulate an index.lock race on optional-lock status -> immediate read-only fallback,
	// dirty + staged state still reported accurately, eligibility stays pending.
	if err := os.WriteFile(raceLockFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...)
	if err != nil {
		t.Fatalf("fallback after index.lock contention failed: %v", err)
	}
	parsed, err := ParseStatusPorcelainV2(out)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.StagedCount != 1 || parsed.UnstagedCount != 1 {
		t.Fatalf("fallback status missed changes: %+v", parsed)
	}
	ro, opt := countStatusArgs(t, logPath)
	if ro != 2 || opt != 1 {
		t.Fatalf("after lock contention fallback: readOnly=%d optionalLock=%d, want 2/1", ro, opt)
	}

	// Next call after lock clears should retry optional-lock once and succeed.
	_ = os.Remove(raceLockFlag)
	ageIndexFile(t, repo)
	out, err = runner.RunSummaryStatusBytes(t.Context(), repo, args...)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err = ParseStatusPorcelainV2(out)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.StagedCount != 1 || parsed.UnstagedCount != 1 {
		t.Fatalf("post-fallback optional-lock status missed changes: %+v", parsed)
	}
	ro, opt = countStatusArgs(t, logPath)
	if ro != 2 || opt != 2 {
		t.Fatalf("after retry optional-lock: readOnly=%d optionalLock=%d, want 2/2", ro, opt)
	}

	// Subsequent scan returns to read-only.
	ageIndexFile(t, repo)
	if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
		t.Fatal(err)
	}
	ro, opt = countStatusArgs(t, logPath)
	if ro != 3 || opt != 2 {
		t.Fatalf("after consumed slot: readOnly=%d optionalLock=%d, want 3/2", ro, opt)
	}

	// Verify staged content remained untouched throughout.
	if got := git("show", ":staged.txt"); got != "staged-v2\n" {
		t.Fatalf("staged.txt index content changed: got %q", got)
	}
}

func TestSummaryStatusCancellationReleasesSlotWithoutFallback(t *testing.T) {
	repo, git := newTestRepo(t)
	writeTestFile(t, repo, "a.txt", "v1\n")
	git("add", "a.txt")
	git("commit", "-m", "init")

	dir := t.TempDir()
	logPath := filepath.Join(dir, "git.log")
	slowFlag := filepath.Join(dir, "slow")
	blockFlag := filepath.Join(dir, "block")
	ready := filepath.Join(dir, "ready")
	hook := fmt.Sprintf(
		"if [ -f %q ]; then sleep 0.08; fi\n"+
			"if [ \"${1:-}\" = status ] && [ -f %q ]; then : > %q; exec sleep 30; fi",
		slowFlag, blockFlag, ready,
	)
	wrapper := installStatusLoggingGit(t, logPath, hook)

	runner := NewRunnerWithOptions(2, RunnerOptions{
		GitSource:     gitSourceCustom,
		CustomGitPath: wrapper,
	})
	t.Cleanup(runner.Close)
	runner.slowStatusThreshold = 40 * time.Millisecond
	args := []string{"--porcelain=v2", "--branch", "-z"}

	// Arm via slow read-only scan.
	if err := os.WriteFile(slowFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(slowFlag)
	ageIndexFile(t, repo)

	if err := os.WriteFile(blockFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := runner.RunSummaryStatusBytes(ctx, repo, args...)
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled optional-lock status = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled optional-lock status hung")
	}

	// No fallback read-only run should have happened on cancellation.
	ro, opt := countStatusArgs(t, logPath)
	if ro != 1 || opt != 1 {
		t.Fatalf("after cancel: readOnly=%d optionalLock=%d, want 1/1", ro, opt)
	}

	// Slot was released back to pending, so next scan runs optional-lock once and consumes it.
	_ = os.Remove(blockFlag)
	ageIndexFile(t, repo)
	if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
		t.Fatal(err)
	}
	ro, opt = countStatusArgs(t, logPath)
	if ro != 1 || opt != 2 {
		t.Fatalf("after post-cancel completion: readOnly=%d optionalLock=%d, want 1/2", ro, opt)
	}
	ageIndexFile(t, repo)
	if _, err := runner.RunSummaryStatusBytes(t.Context(), repo, args...); err != nil {
		t.Fatal(err)
	}
	ro, opt = countStatusArgs(t, logPath)
	if ro != 2 || opt != 2 {
		t.Fatalf("after consumed slot: readOnly=%d optionalLock=%d, want 2/2", ro, opt)
	}
}
