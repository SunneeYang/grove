package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/worktree"
)

func installCountingGitWrapper(t *testing.T, logPath string, sleepArgs string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("counting shell wrapper requires POSIX sh")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\n%s\nexec %q \"$@\"\n", logPath, sleepArgs, realGit)
	wrapper := filepath.Join(binDir, "git")
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func countStatusCalls(t *testing.T, logPath string) int {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		if strings.Contains(line, "status --porcelain") {
			count++
		}
	}
	return count
}

func newWrappedService(t *testing.T, root, cacheDir, gitPath string) *Service {
	t.Helper()
	cfg := config.Default()
	cfg.Roots = []string{root}
	cfg.ScanConcurrency = 4
	cfg.Git.Source = config.GitSourceCustom
	cfg.Git.GitPath = gitPath
	runner := gitexec.NewRunnerWithOptions(4, gitexec.RunnerOptions{
		GitSource:     config.GitSourceCustom,
		CustomGitPath: gitPath,
	})
	t.Cleanup(runner.Close)
	svc := NewService(runner, cfg, eventbus.New(), worktree.NewService(runner, cfg))
	svc.scanCacheDirOverride = cacheDir
	return svc
}

func TestSharedScanCacheDeduplicatesAcrossInstancesAndInvalidatesOnGitChange(t *testing.T) {
	f := newFixture(t)
	repo := f.init("miwu/client")
	f.commit(repo, "initial")
	linked := filepath.Join(f.parent, "client-wt1")
	f.git(repo, "worktree", "add", "-b", "wt1", "--", linked)

	cacheDir := t.TempDir()
	log1 := filepath.Join(t.TempDir(), "git1.log")
	log2 := filepath.Join(t.TempDir(), "git2.log")
	git1 := installCountingGitWrapper(t, log1, "")
	git2 := installCountingGitWrapper(t, log2, "")

	svc1 := newWrappedService(t, f.root, cacheDir, git1)
	svc2 := newWrappedService(t, f.root, cacheDir, git2)

	// 1. Instance 1 scans in background -> runs real git status (main + linked) and writes cache.
	bgCtx := WithSharedScanCache(gitexec.WithBackground(t.Context()))
	r1, err := svc1.RefreshRepo(bgCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log1); got != 2 {
		t.Fatalf("svc1 status calls = %d, want 2", got)
	}

	// 2. Instance 2 scans the same repo -> reuses Instance 1's fresh cache with 0 git status calls.
	r2, err := svc2.RefreshRepo(bgCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log2); got != 0 {
		t.Fatalf("svc2 status calls on cache hit = %d, want 0", got)
	}
	if r2.Branch != r1.Branch || r2.HeadSHA != r1.HeadSHA || r2.WorktreeCount != r1.WorktreeCount {
		t.Fatalf("cached repo mismatch: got %+v, want %+v", r2, r1)
	}

	// 3. Same instance (svc1) calling again does not reuse its own stale cache.
	if _, err := svc1.RefreshRepo(bgCtx, repo); err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log1); got != 4 {
		t.Fatalf("svc1 second scan status calls = %d, want 4", got)
	}

	// 4. Commit invalidates the .git metadata stamp immediately so svc2 rescans fresh.
	f.commit(repo, "second commit")
	r2After, err := svc2.RefreshRepo(bgCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log2); got != 2 {
		t.Fatalf("svc2 status calls after commit = %d, want 2", got)
	}
	if r2After.HeadSHA == r1.HeadSHA {
		t.Fatalf("svc2 returned stale HeadSHA %q after commit", r2After.HeadSHA)
	}

	// 5. Foreground refresh on svc1 bypasses cache and publishes fresh result for svc2.
	f.write(repo, "untracked.txt", "dirty\n")
	fgRepo, err := svc1.RefreshRepo(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if fgRepo.UntrackedCount != 1 {
		t.Fatalf("foreground refresh missed untracked file: %+v", fgRepo)
	}
	r2FromFG, err := svc2.RefreshRepo(bgCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log2); got != 2 {
		t.Fatalf("svc2 should reuse foreground-published cache, status calls = %d, want 2", got)
	}
	if r2FromFG.UntrackedCount != 1 {
		t.Fatalf("svc2 reused stale untracked count: %+v", r2FromFG)
	}
}

func TestSharedScanLockCoalescesConcurrentInstances(t *testing.T) {
	f := newFixture(t)
	repo := f.init("miwu/heavy")
	f.commit(repo, "initial")

	cacheDir := t.TempDir()
	log1 := filepath.Join(t.TempDir(), "git1.log")
	log2 := filepath.Join(t.TempDir(), "git2.log")
	// Make status take 200ms so both instances overlap on the same repo lock.
	slowStatus := `case "$*" in *"status --porcelain"*) sleep 0.2 ;; esac`
	git1 := installCountingGitWrapper(t, log1, slowStatus)
	git2 := installCountingGitWrapper(t, log2, slowStatus)

	svc1 := newWrappedService(t, f.root, cacheDir, git1)
	svc2 := newWrappedService(t, f.root, cacheDir, git2)

	bgCtx := WithSharedScanCache(gitexec.WithBackground(t.Context()))
	var wg sync.WaitGroup
	var err1, err2 error
	var r1, r2 model.RepoSummary
	wg.Add(2)
	go func() {
		defer wg.Done()
		r1, err1 = svc1.RefreshRepo(bgCtx, repo)
	}()
	go func() {
		defer wg.Done()
		// Slight head start for svc1 isn't required; either winner writes cache for the waiter.
		time.Sleep(25 * time.Millisecond)
		r2, err2 = svc2.RefreshRepo(bgCtx, repo)
	}()
	wg.Wait()
	if err1 != nil || err2 != nil {
		t.Fatalf("concurrent scans failed: err1=%v err2=%v", err1, err2)
	}
	if r1.HeadSHA == "" || r1.HeadSHA != r2.HeadSHA {
		t.Fatalf("mismatched results: r1=%+v r2=%+v", r1, r2)
	}
	totalStatus := countStatusCalls(t, log1) + countStatusCalls(t, log2)
	if totalStatus != 1 {
		t.Fatalf("expected 1 total git status across 2 overlapping instances, got %d (svc1=%d, svc2=%d)",
			totalStatus, countStatusCalls(t, log1), countStatusCalls(t, log2))
	}
}

func TestInProcessSingleFlightCoalescesAndRecoversFromLeaderCancel(t *testing.T) {
	f := newFixture(t)
	repo := f.init("miwu/sf")
	f.commit(repo, "initial")

	cacheDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "git.log")
	slowStatus := `case "$*" in *"status --porcelain"*) sleep 0.2 ;; esac`
	gitPath := installCountingGitWrapper(t, logPath, slowStatus)
	svc := newWrappedService(t, f.root, cacheDir, gitPath)

	// 1. Two concurrent background calls in the same Service coalesce into 1 git status.
	bgCtx := WithSharedScanCache(gitexec.WithBackground(t.Context()))
	var wg sync.WaitGroup
	var errs [2]error
	wg.Add(2)
	for i := range 2 {
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = svc.RefreshRepo(bgCtx, repo)
		}(i)
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("singleflight failed: %v", errs)
	}
	if got := countStatusCalls(t, logPath); got != 1 {
		t.Fatalf("in-process singleflight status calls = %d, want 1", got)
	}

	// 2. If the leader context is cancelled mid-scan, a waiting follower retries and succeeds.
	leaderCtx, cancelLeader := context.WithCancel(bgCtx)
	var followerRepo model.RepoSummary
	var leaderErr, followerErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, leaderErr = svc.RefreshRepo(leaderCtx, repo)
	}()
	go func() {
		defer wg.Done()
		time.Sleep(30 * time.Millisecond)
		cancelLeader()
		followerRepo, followerErr = svc.RefreshRepo(bgCtx, repo)
	}()
	wg.Wait()
	if leaderErr == nil {
		t.Fatal("expected leader cancellation error")
	}
	if followerErr != nil || followerRepo.Branch != "main" {
		t.Fatalf("follower failed after leader cancel: repo=%+v err=%v", followerRepo, followerErr)
	}
}

func TestScanCacheSameInstanceReuseSinceWindowAndTTLExpiry(t *testing.T) {
	t.Setenv("GIT_OPTIONAL_LOCKS", "0")
	f := newFixture(t)
	repo := f.init("miwu/reuse")
	f.commit(repo, "initial")

	cacheDir := t.TempDir()
	log1 := filepath.Join(t.TempDir(), "git1.log")
	log2 := filepath.Join(t.TempDir(), "git2.log")
	git1 := installCountingGitWrapper(t, log1, "")
	git2 := installCountingGitWrapper(t, log2, "")

	svc1 := newWrappedService(t, f.root, cacheDir, git1)
	svc2 := newWrappedService(t, f.root, cacheDir, git2)

	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	svc1.clock = func() time.Time { return now }
	svc2.clock = func() time.Time { return now }

	if UsesSharedScanCache(t.Context()) {
		t.Fatal("plain context must report UsesSharedScanCache=false")
	}
	bgCtx := WithSharedScanCache(gitexec.WithBackground(t.Context()))
	if !UsesSharedScanCache(bgCtx) {
		t.Fatal("WithSharedScanCache context must report UsesSharedScanCache=true")
	}

	// 1. Focus-pass same-instance reuse since focusStart.
	focusStart := now
	now = now.Add(50 * time.Millisecond)
	r1, err := svc1.RefreshRepo(bgCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	finishedAt := now
	if got := countStatusCalls(t, log1); got != 1 {
		t.Fatalf("initial scan status calls = %d, want 1", got)
	}

	// Default bgCtx still rejects sequential same-instance reuse.
	now = now.Add(100 * time.Millisecond)
	if _, err := svc1.RefreshRepo(bgCtx, repo); err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log1); got != 2 {
		t.Fatalf("default same-instance scan should not reuse: calls=%d, want 2", got)
	}
	finishedAt = now

	// WithSameInstanceReuseSince(focusStart) reuses same-instance entry written after focusStart
	// and preserves FinishedAt without extending it.
	now = now.Add(200 * time.Millisecond)
	rHit, err := svc1.RefreshRepo(WithSameInstanceReuseSince(bgCtx, focusStart), repo)
	if err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log1); got != 2 {
		t.Fatalf("focus-pass same-instance hit should make 0 calls, got %d", got)
	}
	if !rHit.ScannedAt.Equal(finishedAt) {
		t.Fatalf("cache hit altered ScannedAt: got %v, want %v", rHit.ScannedAt, finishedAt)
	}
	if rHit.Branch != r1.Branch {
		t.Fatalf("branch mismatch: got %q, want %q", rHit.Branch, r1.Branch)
	}

	// A newer focusStart after finishedAt must NOT reuse the older entry.
	laterFocus := finishedAt.Add(10 * time.Millisecond)
	if _, err := svc1.RefreshRepo(WithSameInstanceReuseSince(bgCtx, laterFocus), repo); err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log1); got != 3 {
		t.Fatalf("newer focusStart should rescan fresh: calls=%d, want 3", got)
	}
	finishedAt = now

	// Even with an earlier focusStart, reuse still respects the 5s TTL ceiling.
	now = finishedAt.Add(6 * time.Second)
	if _, err := svc1.RefreshRepo(WithSameInstanceReuseSince(bgCtx, focusStart), repo); err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log1); got != 4 {
		t.Fatalf("expired TTL should not reuse: calls=%d, want 4", got)
	}
	finishedAt = now

	// 2. WithSameInstanceReuseWindow(1s) reuses same-instance within 1s, misses past 1s,
	// while cross-instance still reuses up to 5s TTL.
	now = finishedAt.Add(500 * time.Millisecond)
	if _, err := svc1.RefreshRepo(WithSameInstanceReuseWindow(bgCtx, time.Second), repo); err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log1); got != 4 {
		t.Fatalf("same-instance within 1s window should hit: calls=%d, want 4", got)
	}

	now = finishedAt.Add(1200 * time.Millisecond)
	// Cross-instance (svc2) still hits at 1.2s (< 5s TTL) under WithSameInstanceReuseWindow(1s).
	if _, err := svc2.RefreshRepo(WithSameInstanceReuseWindow(bgCtx, time.Second), repo); err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log2); got != 0 {
		t.Fatalf("cross-instance at 1.2s should hit full TTL: svc2 calls=%d, want 0", got)
	}

	// Legacy WithSharedScanReuseWindow(1s) caps BOTH cross-instance and same-instance at 1s.
	if _, err := svc2.RefreshRepo(WithSharedScanReuseWindow(bgCtx, time.Second), repo); err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log2); got != 1 {
		t.Fatalf("legacy 1s cap must reject 1.2s cross-instance entry: svc2 calls=%d, want 1", got)
	}
	finishedAt = now

	// Same-instance under WithSharedScanReuseWindow(1s) hits at 500ms, misses at 1.2s.
	now = finishedAt.Add(500 * time.Millisecond)
	if _, err := svc2.RefreshRepo(WithSharedScanReuseWindow(bgCtx, time.Second), repo); err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log2); got != 1 {
		t.Fatalf("legacy 1s cap should hit same-instance at 500ms: svc2 calls=%d, want 1", got)
	}
	now = finishedAt.Add(1200 * time.Millisecond)
	if _, err := svc2.RefreshRepo(WithSharedScanReuseWindow(bgCtx, time.Second), repo); err != nil {
		t.Fatal(err)
	}
	if got := countStatusCalls(t, log2); got != 2 {
		t.Fatalf("legacy 1s cap must reject same-instance at 1.2s: svc2 calls=%d, want 2", got)
	}
}

func TestScanCacheCancelledContextDoesNotLeakAdvisoryLock(t *testing.T) {
	f := newFixture(t)
	repo := f.init("miwu/lock-leak")
	f.commit(repo, "initial")

	cacheDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "git.log")
	gitPath := installCountingGitWrapper(t, logPath, "")
	svc := newWrappedService(t, f.root, cacheDir, gitPath)
	_, lockPath := sharedScanPaths(cacheDir, repo)

	// Hold the advisory lock, start a scan with a context we cancel right around release,
	// and verify the advisory lock is never leaked after scanSharedLocked returns.
	for range 5 {
		unlock, locked := acquireScanLock(t.Context(), lockPath, time.Second)
		if !locked {
			t.Fatal("failed to acquire test lock")
		}
		ctx, cancel := context.WithCancel(WithSharedScanCache(gitexec.WithBackground(t.Context())))
		done := make(chan error, 1)
		go func() {
			_, err := svc.RefreshRepo(ctx, repo)
			done <- err
		}()
		time.Sleep(15 * time.Millisecond)
		unlock()
		cancel()
		<-done

		// The lock must be immediately acquirable without timing out.
		probeCtx, probeCancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		u2, ok := acquireScanLock(probeCtx, lockPath, 200*time.Millisecond)
		probeCancel()
		if !ok {
			t.Fatal("advisory scan lock was leaked after context cancellation")
		}
		u2()
	}
}

func TestInProcessSingleFlightDriftedStampFollowerRetriesOnce(t *testing.T) {
	f := newFixture(t)
	repo := f.init("miwu/drift")
	f.commit(repo, "initial")

	dir := t.TempDir()
	logPath := filepath.Join(dir, "git.log")
	ready := filepath.Join(dir, "ready")
	release := filepath.Join(dir, "release")
	hook := fmt.Sprintf(
		"case \"$*\" in *\"status --porcelain\"*)\n"+
			"  if [ ! -f %q ]; then\n"+
			"    : > %q\n"+
			"    while [ ! -f %q ]; do sleep 0.01; done\n"+
			"  fi\n"+
			";; esac",
		release, ready, release,
	)
	gitPath := installCountingGitWrapper(t, logPath, hook)
	svc := newWrappedService(t, f.root, t.TempDir(), gitPath)

	bgCtx := WithSharedScanCache(gitexec.WithBackground(t.Context()))
	var wg sync.WaitGroup
	var leaderRepo, followerRepo model.RepoSummary
	var leaderErr, followerErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		leaderRepo, leaderErr = svc.RefreshRepo(bgCtx, repo)
	}()

	// Wait until leader has entered git status, then attach a follower to inFlight.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	go func() {
		defer wg.Done()
		followerRepo, followerErr = svc.RefreshRepo(bgCtx, repo)
	}()
	// Wait briefly so follower joins s.inFlight[repo] before leader releases.
	time.Sleep(40 * time.Millisecond)

	// Mutate .git/index while leader is in flight so leader's metadata stamp drifts.
	f.write(repo, "staged.txt", "drifted\n")
	f.git(repo, "add", "staged.txt")
	if err := os.WriteFile(release, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}

	wg.Wait()
	if leaderErr != nil || followerErr != nil {
		t.Fatalf("leaderErr=%v followerErr=%v", leaderErr, followerErr)
	}
	if leaderRepo.Branch != "main" {
		t.Fatalf("leaderRepo = %+v", leaderRepo)
	}
	if followerRepo.StagedCount != 1 {
		t.Fatalf("follower did not retry once on drifted leader stamp: %+v", followerRepo)
	}
	if got := countStatusCalls(t, logPath); got != 2 {
		t.Fatalf("expected 1 leader + 1 bounded follower retry = 2 status calls, got %d", got)
	}
}
