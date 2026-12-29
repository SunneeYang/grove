//go:build darwin

package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

func TestOptionalLockBoundedKqueueEchoNoInfiniteLoop(t *testing.T) {
	f := newFixture(t)
	repo := f.init("miwu/kqueue-echo")
	f.write(repo, "file.txt", "content\n")
	f.git(repo, "add", "file.txt")
	f.git(repo, "commit", "-m", "init")

	dir := t.TempDir()
	logPath := filepath.Join(dir, "git.log")
	slowFlag := filepath.Join(dir, "slow")
	hook := fmt.Sprintf("case \"$*\" in *\"status --porcelain\"*) if [ -f %q ]; then sleep 0.55; fi ;; esac", slowFlag)
	gitPath := installWorkspaceStatusLoggingGit(t, logPath, hook)
	svc := newWrappedService(t, f.root, t.TempDir(), gitPath)

	// Arm via slow read-only scan before attaching the watcher.
	if err := os.WriteFile(slowFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RefreshRepo(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(slowFlag)

	ageRepoIndex(t, repo)
	touched := time.Now().Add(-2 * time.Second)
	if err := os.Chtimes(filepath.Join(repo, "file.txt"), touched, touched); err != nil {
		t.Fatal(err)
	}

	var echoes atomic.Int32
	echoDone := make(chan struct{}, 4)
	w, err := NewRepoWatcher(80*time.Millisecond, func(changedPath string) {
		if changedPath != repo {
			return
		}
		echoes.Add(1)
		bgCtx := WithSharedScanCache(gitexec.WithBackground(t.Context()))
		_, _ = svc.RefreshRepo(bgCtx, repo)
		select {
		case echoDone <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.SetRepos([]model.RepoSummary{{Path: repo}})

	// Run one scan that performs the bounded one-shot optional-lock refresh -> updates .git/index.
	bgCtx := WithSharedScanCache(gitexec.WithBackground(t.Context()))
	if _, err := svc.RefreshRepo(bgCtx, repo); err != nil {
		t.Fatal(err)
	}

	select {
	case <-echoDone:
	case <-time.After(3 * time.Second):
		t.Fatal("expected one bounded kqueue echo after optional-lock index update")
	}

	// Wait >4x debounce to confirm the read-only follow-up does NOT trigger a loop.
	time.Sleep(400 * time.Millisecond)

	if got := echoes.Load(); got != 1 {
		t.Fatalf("kqueue watcher echo count = %d, want 1 (bounded echo, no loop)", got)
	}
	ro, opt := countWorkspaceStatusArgs(t, logPath)
	if ro != 2 || opt != 1 {
		t.Fatalf("status call counts after bounded echo: readOnly=%d optionalLock=%d, want 2/1", ro, opt)
	}
}
