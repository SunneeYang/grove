package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"grove/internal/core/gitexec"
)

func installWorkspaceStatusLoggingGit(t *testing.T, logPath, hook string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("logging git wrapper requires POSIX sh")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "git")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nprintf '%%s\\t%%s\\n' \"$PWD\" \"$*\" >> %q\n%s\nexec %q \"$@\"\n", logPath, hook, realGit)
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func countWorkspaceStatusArgs(t *testing.T, logPath string) (readOnly, optionalLock int) {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0
	}
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		_, args, ok := strings.Cut(line, "\t")
		if !ok {
			continue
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

func ageRepoIndex(t *testing.T, repoPath string) {
	t.Helper()
	gitDir, ok := gitexec.ResolveGitDir(repoPath)
	if !ok {
		t.Fatalf("ResolveGitDir(%q) failed", repoPath)
	}
	old := time.Now().Add(-5 * time.Second)
	if err := os.Chtimes(filepath.Join(gitDir, "index"), old, old); err != nil {
		t.Fatal(err)
	}
}

func TestBoundedOptionalLockMainAndLinkedWorktreeAndBatchPullReadOnly(t *testing.T) {
	f := newFixture(t)
	repo := f.init("miwu/multi")
	f.commit(repo, "initial")
	linked := filepath.Join(f.parent, "multi-wt1")
	f.git(repo, "worktree", "add", "-b", "wt1", "--", linked)
	f.write(linked, "dirty.txt", "changed\n")

	dir := t.TempDir()
	logPath := filepath.Join(dir, "git.log")
	slowFlag := filepath.Join(dir, "slow")
	hook := fmt.Sprintf("case \"$*\" in *\"status --porcelain\"*) if [ -f %q ]; then sleep 0.55; fi ;; esac", slowFlag)
	gitPath := installWorkspaceStatusLoggingGit(t, logPath, hook)
	svc := newWrappedService(t, f.root, t.TempDir(), gitPath)

	// 1. Slow scan arms both main and linked worktree gitdirs.
	if err := os.WriteFile(slowFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	r1, err := svc.RefreshRepo(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if r1.WorktreeCount != 2 || !r1.Worktrees[1].IsDirty {
		t.Fatalf("initial RefreshRepo = %+v", r1)
	}
	_ = os.Remove(slowFlag)
	ro, opt := countWorkspaceStatusArgs(t, logPath)
	if ro != 2 || opt != 0 {
		t.Fatalf("after slow arming scan: readOnly=%d optionalLock=%d, want 2/0", ro, opt)
	}

	// 2. BatchPullFF preflight stays strictly read-only even while main gitdir is armed!
	ageRepoIndex(t, repo)
	ageRepoIndex(t, linked)
	if _, err := svc.BatchPullFF(t.Context(), []string{repo}); err != nil {
		t.Fatal(err)
	}
	ro, opt = countWorkspaceStatusArgs(t, logPath)
	if ro != 3 || opt != 0 {
		t.Fatalf("BatchPullFF preflight must remain strictly read-only: readOnly=%d optionalLock=%d, want 3/0", ro, opt)
	}

	// 3. Next RefreshRepo runs one optional-lock status each for main and linked worktree.
	ageRepoIndex(t, repo)
	ageRepoIndex(t, linked)
	r2, err := svc.RefreshRepo(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if r2.WorktreeCount != 2 || !r2.Worktrees[1].IsDirty {
		t.Fatalf("optional-lock RefreshRepo = %+v", r2)
	}
	ro, opt = countWorkspaceStatusArgs(t, logPath)
	if ro != 3 || opt != 2 {
		t.Fatalf("after one-shot main+linked optional-lock: readOnly=%d optionalLock=%d, want 3/2", ro, opt)
	}

	// 4. Subsequent scan reverts to read-only for both.
	ageRepoIndex(t, repo)
	ageRepoIndex(t, linked)
	if _, err := svc.RefreshRepo(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	ro, opt = countWorkspaceStatusArgs(t, logPath)
	if ro != 5 || opt != 2 {
		t.Fatalf("after consumed optional-lock: readOnly=%d optionalLock=%d, want 5/2", ro, opt)
	}
}

func TestOptionalLockIndexRefreshSkipsUnstableCacheAndRepublishesStable(t *testing.T) {
	f := newFixture(t)
	repo := f.init("miwu/cache-stable")
	f.write(repo, "file.txt", "same-content\n")
	f.git(repo, "add", "file.txt")
	f.git(repo, "commit", "-m", "init")

	dir := t.TempDir()
	log1 := filepath.Join(dir, "git1.log")
	log2 := filepath.Join(dir, "git2.log")
	slowFlag := filepath.Join(dir, "slow")
	hook := fmt.Sprintf("case \"$*\" in *\"status --porcelain\"*) if [ -f %q ]; then sleep 0.55; fi ;; esac", slowFlag)
	git1 := installWorkspaceStatusLoggingGit(t, log1, hook)
	git2 := installWorkspaceStatusLoggingGit(t, log2, "")
	cacheDir := t.TempDir()

	svc1 := newWrappedService(t, f.root, cacheDir, git1)
	svc2 := newWrappedService(t, f.root, cacheDir, git2)

	// Arm via slow read-only scan.
	if err := os.WriteFile(slowFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc1.RefreshRepo(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(slowFlag)

	// Remove the cache file from the arming scan, age .git/index, and touch file.txt's mtime
	// so optional-lock git status genuinely refreshes .git/index stat metadata (mutating stamp).
	jsonPath, _ := sharedScanPaths(cacheDir, repo)
	_ = os.Remove(jsonPath)
	ageRepoIndex(t, repo)
	touched := time.Now().Add(-2 * time.Second)
	if err := os.Chtimes(filepath.Join(repo, "file.txt"), touched, touched); err != nil {
		t.Fatal(err)
	}
	stampBefore := gitMetadataStamp(repo)

	bgCtx := WithSharedScanCache(gitexec.WithBackground(t.Context()))
	if _, err := svc1.RefreshRepo(bgCtx, repo); err != nil {
		t.Fatal(err)
	}
	ro, opt := countWorkspaceStatusArgs(t, log1)
	if ro != 1 || opt != 1 {
		t.Fatalf("expected 1 read-only + 1 optional-lock status, got %d/%d", ro, opt)
	}
	stampAfter := gitMetadataStamp(repo)
	if stampAfter == stampBefore {
		t.Fatalf("expected optional-lock status to refresh .git/index stamp")
	}

	// Cache publication must have been skipped because stamp drifted during the optional-lock scan.
	if raw, err := os.ReadFile(jsonPath); err == nil {
		var entry sharedScanEntry
		if jsonErr := json.Unmarshal(raw, &entry); jsonErr == nil && entry.Stamp == stampAfter {
			t.Fatalf("unstable scan must not relabel/publish cache under new stamp %s", stampAfter)
		}
		t.Fatalf("expected unstable cache publication to be skipped, found %s", string(raw))
	}

	// A coalesced read-only follow-up scan publishes the stable stamp.
	if _, err := svc1.RefreshRepo(bgCtx, repo); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("stable follow-up did not publish cache: %v", err)
	}
	var entry sharedScanEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Stamp != stampAfter {
		t.Fatalf("published stamp = %s, want %s", entry.Stamp, stampAfter)
	}

	// Second instance now hits the stable published cache with 0 status calls.
	if _, err := svc2.RefreshRepo(bgCtx, repo); err != nil {
		t.Fatal(err)
	}
	ro2, opt2 := countWorkspaceStatusArgs(t, log2)
	if ro2 != 0 || opt2 != 0 {
		t.Fatalf("svc2 expected cache hit (0 calls), got readOnly=%d optionalLock=%d", ro2, opt2)
	}
}

func TestExternalEditDuringRefreshSkipsStaleCachePublication(t *testing.T) {
	f := newFixture(t)
	repo := f.init("miwu/ext-edit")
	f.commit(repo, "initial")

	dir := t.TempDir()
	log1 := filepath.Join(dir, "git1.log")
	log2 := filepath.Join(dir, "git2.log")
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
	git1 := installWorkspaceStatusLoggingGit(t, log1, hook)
	git2 := installWorkspaceStatusLoggingGit(t, log2, "")
	cacheDir := t.TempDir()

	svc1 := newWrappedService(t, f.root, cacheDir, git1)
	svc2 := newWrappedService(t, f.root, cacheDir, git2)

	bgCtx := WithSharedScanCache(gitexec.WithBackground(t.Context()))
	done := make(chan error, 1)
	go func() {
		_, err := svc1.RefreshRepo(bgCtx, repo)
		done <- err
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Mutate .git/index externally while svc1's scan is mid-flight.
	f.write(repo, "new-staged.txt", "staged during scan\n")
	f.git(repo, "add", "new-staged.txt")
	if err := os.WriteFile(release, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// Cache publication must have been skipped due to stamp change during scan,
	// so svc2 runs fresh and observes StagedCount == 1.
	jsonPath, _ := sharedScanPaths(cacheDir, repo)
	if _, err := os.Stat(jsonPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected drifted scan to skip cache write, stat err=%v", err)
	}
	r2, err := svc2.RefreshRepo(bgCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if r2.StagedCount != 1 {
		t.Fatalf("svc2 missed external edit during refresh: %+v", r2)
	}
}
