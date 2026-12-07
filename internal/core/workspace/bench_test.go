package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/worktree"
)

func BenchmarkScanAllSynthetic24(b *testing.B) {
	b.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	b.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := b.TempDir()
	runner := gitexec.NewRunner(1)
	git := func(dir string, args ...string) {
		b.Helper()
		if _, err := runner.Run(b.Context(), dir, args...); err != nil {
			b.Fatal(err)
		}
	}
	const repoCount = 24
	for i := range repoCount {
		repo := filepath.Join(root, fmt.Sprintf("repo-%02d", i))
		git(root, "init", "--template=", "-b", "main", "--", repo)
		git(repo, "-c", "user.name=Benchmark", "-c", "user.email=bench@example.invalid",
			"commit", "--allow-empty", "-m", "initial")
		switch i % 3 {
		case 1:
			if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("dirty\n"), 0o600); err != nil {
				b.Fatal(err)
			}
		case 2:
			git(repo, "worktree", "add", "--detach", repo+"-linked", "HEAD")
		}
	}
	cfg := config.Default()
	cfg.Roots = []string{root}
	repos := benchmarkScanAll(b, cfg)
	var dirty, linked int
	for _, repo := range repos {
		if repo.LastError != "" {
			b.Fatalf("scan %s: %s", repo.Name, repo.LastError)
		}
		if repo.UntrackedCount > 0 {
			dirty++
		}
		if repo.WorktreeCount > 1 {
			linked++
		}
	}
	if len(repos) != repoCount || dirty != repoCount/3 || linked != repoCount/3 {
		b.Fatalf("expected %d repos, %d dirty and %d with linked worktrees, got %d, %d and %d", repoCount, repoCount/3, repoCount/3, len(repos), dirty, linked)
	}
}

func BenchmarkScanRealWorkspace(b *testing.B) {
	configuredRoot := os.Getenv("GROVE_BENCH_ROOT")
	root := configuredRoot
	if configuredRoot == "" {
		root = "/Users/hcm-b0677/Documents/work"
	}
	info, err := os.Stat(root)
	if configuredRoot == "" && os.IsNotExist(err) {
		b.Skip("default workspace is absent; set GROVE_BENCH_ROOT to benchmark a local workspace")
	}
	if err != nil {
		b.Fatal(err)
	}
	if !info.IsDir() {
		b.Fatalf("workspace root %q is not a directory", root)
	}
	cfg := config.Default()
	cfg.Roots = []string{root}
	benchmarkScanAll(b, cfg)
}

func benchmarkScanAll(b *testing.B, cfg *config.Config) []model.RepoSummary {
	b.Helper()
	// Prevent optional index writes and fetching missing objects from partial clones.
	b.Setenv("GIT_OPTIONAL_LOCKS", "0")
	b.Setenv("GIT_NO_LAZY_FETCH", "1")
	b.Setenv("GIT_ALLOW_PROTOCOL", "")
	runner := gitexec.NewRunner(cfg.ScanConcurrency)
	svc := NewService(runner, cfg, eventbus.New(), worktree.NewService(runner, cfg))

	var repos []model.RepoSummary
	for b.Loop() {
		var err error
		repos, err = svc.ScanAll(b.Context())
		if err != nil {
			b.Fatal(err)
		}
	}
	var failed int
	for _, repo := range repos {
		if repo.LastError != "" {
			failed++
		}
	}
	b.ReportMetric(float64(len(repos)), "repos")
	b.ReportMetric(float64(failed), "repo-errors")
	b.ReportMetric(float64(b.Elapsed())/float64(time.Millisecond)/float64(b.N), "ms/op")
	return repos
}
