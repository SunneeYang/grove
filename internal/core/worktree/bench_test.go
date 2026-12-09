package worktree

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"grove/internal/config"
	"grove/internal/core/gitexec"
)

func BenchmarkWorktreeListMany(b *testing.B) {
	b.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	b.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	parent, err := filepath.EvalSymlinks(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	setupRunner := gitexec.NewRunner(4)
	git := func(dir string, args ...string) {
		b.Helper()
		if _, err := setupRunner.Run(b.Context(), dir, args...); err != nil {
			b.Fatalf("git %v: %v", args, err)
		}
	}

	repo := filepath.Join(parent, "repo")
	git(parent, "init", "--template=", "-b", "main", "--", repo)
	git(repo, "config", "user.name", "Benchmark")
	git(repo, "config", "user.email", "bench@example.invalid")
	git(repo, "commit", "--allow-empty", "-m", "base")
	git(repo, "commit", "--allow-empty", "-m", "main-tip")

	const linkedCount = 10
	for i := range linkedCount {
		wtPath := filepath.Join(parent, fmt.Sprintf("wt-%02d", i))
		switch i % 3 {
		case 0:
			git(repo, "worktree", "add", "-b", fmt.Sprintf("merged-%02d", i), "--", wtPath, "HEAD~1")
		case 1:
			git(repo, "worktree", "add", "-b", fmt.Sprintf("feature-%02d", i), "--", wtPath, "HEAD")
			git(wtPath, "commit", "--allow-empty", "-m", fmt.Sprintf("feature-%02d", i))
			if err := os.WriteFile(filepath.Join(wtPath, "dirty.txt"), []byte("dirty\n"), 0o600); err != nil {
				b.Fatal(err)
			}
		case 2:
			git(repo, "worktree", "add", "--detach", "--", wtPath, "HEAD~1")
		}
	}

	cfg := config.Default()
	runner := gitexec.NewRunner(cfg.ScanConcurrency)
	svc := NewService(runner, cfg)

	var count int
	for b.Loop() {
		list, err := svc.List(b.Context(), repo)
		if err != nil {
			b.Fatal(err)
		}
		count = len(list)
	}
	if count != linkedCount+1 {
		b.Fatalf("expected %d worktrees, got %d", linkedCount+1, count)
	}
	b.ReportMetric(float64(count), "worktrees")
	b.ReportMetric(float64(b.Elapsed())/float64(time.Millisecond)/float64(b.N), "ms/op")
}
