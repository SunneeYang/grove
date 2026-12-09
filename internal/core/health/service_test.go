package health

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

func TestIsCleanableRef(t *testing.T) {
	cfg := config.Default()
	cfg.Health.CleanableRefPrefixes = []string{"", "refs/"}
	cfg.Health.ProtectedRefPrefixes = []string{"refs/t3/keep/"}
	for _, ref := range []string{
		"refs/heads/main", "refs/remotes/origin/main", "refs/tags/v1", "refs/stash",
		"refs/orca/task-1", "refs/archive/old", "refs/HEADS/main", "refs/t3/keep/a",
		"", "HEAD", "refs/", "refs/t3/", "refs//a", "refs/t3/.a", "refs/t3/a.lock/b",
		"refs/t3/a.", "refs/t3/a..b", "refs/t3/a@{b", "refs/t3/a~b", "refs/t3/a^b",
		"refs/t3/a:b", "refs/t3/a?b", "refs/t3/a*b", "refs/t3/a[b", "refs/t3/a\\b",
		"refs/t3/a b", "refs/t3/a\u00a0b", "refs/t3/a\x00b", "refs/t3/a\x7fb",
		"refs/t3/a\nb", "refs/t3/a\rb", "refs/t3/a\tb",
	} {
		if IsCleanableRef(ref, cfg) {
			t.Errorf("accepted unsafe ref %q", ref)
		}
	}
	for _, ref := range []string{"refs/t3/a", "refs/jj/b", "refs/codex/c", "refs/codex-backup/d", "refs/t3/引用"} {
		if !IsCleanableRef(ref, cfg) {
			t.Errorf("rejected cleanable ref %q", ref)
		}
	}
	cfg.Health.CleanableRefPrefixes = []string{"", "refs/t3/"}
	if IsCleanableRef("refs/jj/unlisted", cfg) || IsCleanableRef("refs/t3/a", nil) {
		t.Fatal("cleanup accepted a ref without an explicit allowlist match")
	}
}

func TestMaintenanceProtectsRefs(t *testing.T) {
	repo, runner := initRepo(t)
	cfg := config.Default()
	cfg.Health.CleanableRefPrefixes = append(cfg.Health.CleanableRefPrefixes, "refs/orca/", "refs/heads/", "refs/remotes/", "refs/tags/", "refs/archive/", "refs/stash")
	cfg.Health.ProtectedRefPrefixes = []string{"refs/t3/keep/"}
	service := NewService(runner, cfg, nil)
	protected := []string{"refs/heads/main", "refs/tags/v1", "refs/remotes/origin/main", "refs/stash", "refs/orca/task-1", "refs/archive/old", "refs/t3/keep/local"}
	for _, ref := range protected {
		git(t, runner, repo, "update-ref", ref, "HEAD")
		if IsCleanableRef(ref, cfg) {
			t.Errorf("accepted protected ref %q", ref)
		}
	}
	git(t, runner, repo, "update-ref", "refs/notes/unlisted", "HEAD")
	cleanable := []string{"refs/codex-backup/d", "refs/codex/c", "refs/jj/b", "refs/t3/a"}
	for _, ref := range cleanable {
		git(t, runner, repo, "update-ref", ref, "HEAD")
	}
	git(t, runner, repo, "symbolic-ref", "refs/jj/alias", "refs/orca/task-1")
	git(t, runner, repo, "symbolic-ref", "refs/t3/alias", "refs/heads/main")
	cleanable = []string{"refs/codex-backup/d", "refs/codex/c", "refs/jj/alias", "refs/jj/b", "refs/t3/a", "refs/t3/alias"}

	report, err := service.CheckRepo(t.Context(), repo)
	counts := map[string]int{"refs/t3/": 2, "refs/jj/": 2, "refs/codex/": 1, "refs/codex-backup/": 1}
	if err != nil || !slices.Equal(report.CleanableRefs, cleanable) || !maps.Equal(report.CleanableRefCounts, counts) {
		t.Fatalf("scan = %+v, err = %v", report, err)
	}
	before := git(t, runner, repo, "for-each-ref", "--format=%(objectname) %(refname)")
	options := model.MaintenanceOptions{CleanAgentRefs: true}
	result := maintain(t, service, repo, options)
	if !slices.Equal(result.DeletedRefs, cleanable) {
		t.Fatalf("deleted refs = %q, want %q", result.DeletedRefs, cleanable)
	}
	remaining := slices.DeleteFunc(strings.Split(strings.TrimSuffix(before, "\n"), "\n"), func(line string) bool {
		_, ref, _ := strings.Cut(line, " ")
		return slices.Contains(cleanable, ref)
	})
	after := git(t, runner, repo, "for-each-ref", "--format=%(objectname) %(refname)")
	if after != strings.Join(remaining, "\n")+"\n" {
		t.Fatalf("remaining refs = %q, want %q", after, remaining)
	}
	result = maintain(t, service, repo, options)
	if len(result.DeletedRefs) != 0 || len(result.Steps) != 1 || result.Steps[0].Output != "No cleanable refs" {
		t.Fatalf("expected a clean no-op, got %+v", result)
	}
}

func TestMaintenanceProtectsRefAndReflogPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating the alias fixture requires symlink privileges on Windows")
	}
	repo, runner := initRepo(t)
	git(t, runner, repo, "update-ref", "refs/jj/main", "HEAD")
	for _, path := range []string{"refs/t3", "logs/refs/jj"} {
		if err := os.Symlink("heads", filepath.Join(repo, ".git", path)); err != nil {
			t.Fatal(err)
		}
	}
	before := git(t, runner, repo, "for-each-ref", "--format=%(refname) %(objectname)")
	if !strings.Contains(before, "refs/t3/main ") {
		t.Fatalf("Git did not enumerate the aliased ref: %q", before)
	}
	service := NewService(runner, config.Default(), nil)
	result := maintain(t, service, repo, model.MaintenanceOptions{CleanAgentRefs: true})
	if len(result.DeletedRefs) != 0 {
		t.Fatalf("removed aliased refs: %q", result.DeletedRefs)
	}
	if after := git(t, runner, repo, "for-each-ref", "--format=%(refname) %(objectname)"); after != before {
		t.Fatalf("alias cleanup changed refs: before %q, after %q", before, after)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "logs", "refs", "heads", "main")); err != nil {
		t.Fatal(err)
	}
}

func TestMaintenanceDryRunAndEvent(t *testing.T) {
	repo, runner := initRepo(t, "a", "b")
	git(t, runner, repo, "update-ref", "refs/t3/keep", "HEAD")
	refsBefore := git(t, runner, repo, "for-each-ref", "--format=%(refname) %(objectname)")
	configBefore := git(t, runner, repo, "config", "--local", "--list")
	cfg := config.Default()
	cfg.Health.FSMonitorMinFiles = 2
	bus := eventbus.New()
	events, unsubscribe := bus.Subscribe(1)
	defer unsubscribe()
	service := NewService(runner, cfg, bus)

	result := maintain(t, service, repo, model.MaintenanceOptions{
		DryRun: true, PruneLFS: true, PruneWorktrees: true, CleanAgentRefs: true,
		PackRefs: true, EnablePerfConfig: true, GC: true, FullGC: true,
	})
	wantActions := []string{
		"git lfs prune", "git worktree prune", "git update-ref --stdin",
		"git pack-refs --all", "git commit-graph write --reachable --changed-paths",
		"git config --worktree --replace-all core.untrackedCache true", "git config --worktree --replace-all core.commitGraph true",
		"git config --worktree --replace-all feature.manyFiles true", "git config --worktree --replace-all core.fsmonitor true",
		"git gc --prune=now",
	}
	if !result.DryRun || !slices.Equal(result.DeletedRefs, []string{"refs/t3/keep"}) || !slices.Equal(actions(result), wantActions) {
		t.Fatalf("unexpected plan: %+v", result)
	}
	if after := git(t, runner, repo, "for-each-ref", "--format=%(refname) %(objectname)"); after != refsBefore {
		t.Fatalf("dry run changed refs: %q -> %q", refsBefore, after)
	}
	if after := git(t, runner, repo, "config", "--local", "--list"); after != configBefore {
		t.Fatalf("dry run changed config: %q -> %q", configBefore, after)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "packed-refs")); !os.IsNotExist(err) {
		t.Fatalf("dry run packed refs: %v", err)
	}
	select {
	case event := <-events:
		if event.Type != model.EventMaintenanceCompleted || event.RepoPath != repo || event.Err != nil ||
			event.At.IsZero() || !reflect.DeepEqual(event.Maintenance, &result) {
			t.Fatalf("unexpected maintenance event: %+v", event)
		}
		result.DeletedRefs[0] = "changed by caller"
		result.Steps[0].Action = "changed by caller"
		if event.Maintenance.DeletedRefs[0] != "refs/t3/keep" || event.Maintenance.Steps[0].Action != wantActions[0] {
			t.Fatal("caller edits also changed the published event")
		}
	default:
		t.Fatal("missing maintenance event")
	}
}

func TestCheckRepoLinkedWorktreeAndPrune(t *testing.T) {
	repo, runner := initRepo(t, "a")
	cfg := config.Default()
	cfg.Health.WarnGitMB = 1
	cfg.Health.WarnLFSmb = 1
	service := NewService(runner, cfg, nil)

	before, err := service.CheckRepo(t.Context(), repo)
	if err != nil || before.LFSBytes != 0 || before.GitObjectsBytes == 0 {
		t.Fatalf("initial health = %+v, err = %v", before, err)
	}
	const mib = 1024 * 1024
	writeFile(t, filepath.Join(repo, ".git", "objects", "info", "size-probe"), make([]byte, mib))
	writeFile(t, filepath.Join(repo, ".git", "lfs", "objects", "nested", "size-probe"), make([]byte, mib))
	git(t, runner, repo, "config", "gc.worktreePruneExpire", "now")
	worktrees := t.TempDir()
	live, stale := filepath.Join(worktrees, "live"), filepath.Join(worktrees, "stale")
	git(t, runner, repo, "worktree", "add", "--detach", live)
	git(t, runner, repo, "worktree", "add", "--detach", stale)
	if err := os.RemoveAll(stale); err != nil {
		t.Fatal(err)
	}

	report, err := service.CheckRepo(t.Context(), live)
	if err != nil || report.Status != model.HealthWarn || report.RepoPath != live || report.RepoName != "live" ||
		report.PrunableWorktrees != 1 || report.GitObjectsBytes != before.GitObjectsBytes+mib || report.LFSBytes != mib ||
		!strings.Contains(strings.Join(report.Issues, "\n"), "LFS storage") || !strings.Contains(strings.Join(report.Issues, "\n"), "Git objects") {
		t.Fatalf("linked worktree health = %+v, err = %v", report, err)
	}
	maintain(t, service, live, model.MaintenanceOptions{PruneWorktrees: true})
	report, err = service.CheckRepo(t.Context(), repo)
	if err != nil || report.PrunableWorktrees != 0 {
		t.Fatalf("health after prune = %+v, err = %v", report, err)
	}
	list := git(t, runner, repo, "worktree", "list", "--porcelain")
	if strings.Contains(list, "stale") || !strings.Contains(list, "live") {
		t.Fatalf("unexpected worktrees after pruning: %q", list)
	}
}

func TestCheckRepoPerfConfigThreshold(t *testing.T) {
	repo, runner := initRepo(t, "one")
	cfg := config.Default()
	cfg.Health.FSMonitorMinFiles = 2
	service := NewService(runner, cfg, nil)
	baseKeys := []string{"core.untrackedCache", "core.commitGraph", "feature.manyFiles"}
	git(t, runner, repo, "config", "core.commitGraph", "false")
	report, err := service.CheckRepo(t.Context(), repo)
	if err != nil || report.Status != model.HealthWarn || report.FileCount != 1 || !slices.Equal(report.MissingPerfConfig, baseKeys) {
		t.Fatalf("health below threshold = %+v, err = %v", report, err)
	}

	options := model.MaintenanceOptions{EnablePerfConfig: true}
	if result := maintain(t, service, repo, options); len(result.Steps) != 3 {
		t.Fatalf("maintenance below threshold = %+v", result)
	}
	report, err = service.CheckRepo(t.Context(), repo)
	if err != nil || report.Status != model.HealthOK || len(report.MissingPerfConfig) != 0 {
		t.Fatalf("health after enabling base settings = %+v, err = %v", report, err)
	}

	filename := "two\nlines"
	if runtime.GOOS == "windows" {
		filename = "two"
	}
	writeFile(t, filepath.Join(repo, filename), []byte("tracked\n"))
	git(t, runner, repo, "add", "--", filename)
	report, err = service.CheckRepo(t.Context(), repo)
	if err != nil || report.Status != model.HealthWarn || report.FileCount != 2 ||
		!slices.Equal(report.MissingPerfConfig, []string{"core.fsmonitor"}) {
		t.Fatalf("health at threshold = %+v, err = %v", report, err)
	}
	if result := maintain(t, service, repo, options); len(result.Steps) != 4 {
		t.Fatalf("maintenance at threshold = %+v", result)
	}
	got := git(t, runner, repo, "config", "--local", "--get", "core.fsmonitor")
	report, err = service.CheckRepo(t.Context(), repo)
	if err != nil || report.Status != model.HealthOK || len(report.MissingPerfConfig) != 0 || got != "true\n" {
		t.Fatalf("health with fsmonitor enabled = %+v, local config = %q, err = %v", report, got, err)
	}
}

func TestMaintenanceEnablesPerfConfigInLinkedWorktree(t *testing.T) {
	repo, runner := initRepo(t, "one")
	cfg := config.Default()
	cfg.Health.FSMonitorMinFiles = 1
	service := NewService(runner, cfg, nil)
	git(t, runner, repo, "config", "extensions.worktreeConfig", "true")
	linked := filepath.Join(t.TempDir(), "linked")
	git(t, runner, repo, "worktree", "add", "--detach", linked)
	git(t, runner, linked, "config", "--worktree", "--add", "core.fsmonitor", "false")
	git(t, runner, linked, "config", "--worktree", "--add", "core.fsmonitor", "false")
	maintain(t, service, linked, model.MaintenanceOptions{EnablePerfConfig: true})
	report, err := service.CheckRepo(t.Context(), linked)
	if err != nil || report.Status != model.HealthOK || len(report.MissingPerfConfig) != 0 {
		t.Fatalf("linked worktree perf config = %+v, err = %v", report, err)
	}
}

func TestMaintenanceContinuesWhenLFSPruneFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("failing git-lfs fixture uses a POSIX shell")
	}
	repo, runner := initRepo(t)
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = prune ] || exit 1\nprintf 'LFS prune failed in fixture\\n' >&2\nexit 127\n"
	if err := os.WriteFile(filepath.Join(bin, "git-lfs"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	service := NewService(runner, config.Default(), nil)
	result, err := service.RunMaintenance(t.Context(), repo, model.MaintenanceOptions{PruneLFS: true, PackRefs: true})
	if err != nil || len(result.Steps) != 3 || result.Steps[0].Action != "git lfs prune" ||
		!strings.Contains(result.Steps[0].Error, "LFS prune failed in fixture") ||
		result.Steps[1].Error != "" || result.Steps[2].Error != "" {
		t.Fatalf("maintenance after failed LFS prune = %+v, err = %v", result, err)
	}
}

func TestMaintenancePackGCAndCheckAll(t *testing.T) {
	repo, runner := initRepo(t, "a")
	other, _ := initRepo(t, "a", "b")
	cfg := config.Default()
	cfg.ScanConcurrency = 2
	service := NewService(runner, cfg, nil)
	result := maintain(t, service, repo, model.MaintenanceOptions{PackRefs: true, GC: true})
	want := []string{"git pack-refs --all", "git commit-graph write --reachable --changed-paths", "git gc --auto"}
	if !slices.Equal(actions(result), want) {
		t.Fatalf("maintenance steps = %+v, want %q", result.Steps, want)
	}
	for _, path := range []string{"packed-refs", "objects/info/commit-graph"} {
		if _, err := os.Stat(filepath.Join(repo, ".git", path)); err != nil {
			t.Fatal(err)
		}
	}
	git(t, runner, repo, "commit-graph", "verify")
	result = maintain(t, service, repo, model.MaintenanceOptions{FullGC: true})
	if !slices.Equal(actions(result), []string{"git gc --prune=now"}) {
		t.Fatalf("full GC steps = %+v", result.Steps)
	}
	git(t, runner, repo, "show-ref", "--verify", "refs/heads/main")

	paths := []string{other, filepath.Join(t.TempDir(), "missing"), repo}
	reports, err := service.CheckAll(t.Context(), paths)
	if err != nil || len(reports) != len(paths) {
		t.Fatalf("batch reports = %+v, err = %v", reports, err)
	}
	for i, path := range paths {
		if reports[i].RepoPath != path || reports[i].RepoName != filepath.Base(path) {
			t.Errorf("report %d = %+v, want path %q", i, reports[i], path)
		}
	}
	if reports[0].FileCount != 2 || reports[0].Status != model.HealthWarn ||
		reports[1].Status != model.HealthError || len(reports[1].Issues) == 0 ||
		reports[2].FileCount != 1 || reports[2].Status != model.HealthWarn {
		t.Fatalf("unexpected batch reports: %+v", reports)
	}
}

func initRepo(t *testing.T, names ...string) (string, *gitexec.Runner) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := t.TempDir()
	runner := gitexec.NewRunner(4)
	git(t, runner, repo, "init", "--initial-branch=main", "--ref-format=files")
	git(t, runner, repo, "config", "user.name", "Grove Test")
	git(t, runner, repo, "config", "user.email", "grove@example.invalid")
	for _, name := range names {
		writeFile(t, filepath.Join(repo, name), []byte("tracked\n"))
	}
	git(t, runner, repo, "add", "--", ".")
	git(t, runner, repo, "commit", "--allow-empty", "-m", "base")
	return repo, runner
}

func git(t *testing.T, runner *gitexec.Runner, repo string, args ...string) string {
	t.Helper()
	output, err := runner.Run(t.Context(), repo, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return output
}

func writeFile(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
}

func maintain(t *testing.T, service *Service, repo string, opts model.MaintenanceOptions) model.MaintenanceResult {
	t.Helper()
	result, err := service.RunMaintenance(t.Context(), repo, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range result.Steps {
		if step.Error != "" {
			t.Errorf("maintenance step %q failed: %s", step.Action, step.Error)
		}
	}
	return result
}

func actions(result model.MaintenanceResult) []string {
	var names []string
	for _, step := range result.Steps {
		names = append(names, step.Action)
	}
	return names
}

func TestDirectoryBytesNestedLFSTree(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const xxCount, yyCount, filesPerLeaf, fileSize = 8, 4, 3, 64
	payload := make([]byte, fileSize)
	if err := os.MkdirAll(filepath.Join(root, "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	for xx := range xxCount {
		for yy := range yyCount {
			dir := filepath.Join(root, "objects", fmt.Sprintf("%02x", xx), fmt.Sprintf("%02x", yy))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for f := range filesPerLeaf {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("obj-%d", f)), payload, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	want := int64(xxCount * yyCount * filesPerLeaf * fileSize)
	gotPar, err := directoryBytes(t.Context(), root)
	if err != nil || gotPar != want {
		t.Fatalf("directoryBytes = %d, %v; want %d", gotPar, err, want)
	}
	gotSeq, err := directoryBytesSeq(t.Context(), root)
	if err != nil || gotSeq != want {
		t.Fatalf("directoryBytesSeq = %d, %v; want %d", gotSeq, err, want)
	}
}

func BenchmarkDirectoryBytesNestedLFS(b *testing.B) {
	root := b.TempDir()
	const xxCount, yyCount, filesPerLeaf, fileSize = 64, 8, 4, 32
	payload := make([]byte, fileSize)
	if err := os.MkdirAll(filepath.Join(root, "tmp"), 0o755); err != nil {
		b.Fatal(err)
	}
	for xx := range xxCount {
		for yy := range yyCount {
			dir := filepath.Join(root, "objects", fmt.Sprintf("%02x", xx), fmt.Sprintf("%02x", yy))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				b.Fatal(err)
			}
			for f := range filesPerLeaf {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("obj-%d", f)), payload, 0o600); err != nil {
					b.Fatal(err)
				}
			}
		}
	}
	want := int64(xxCount * yyCount * filesPerLeaf * fileSize)

	b.Run("Parallel", func(b *testing.B) {
		for b.Loop() {
			got, err := directoryBytes(b.Context(), root)
			if err != nil || got != want {
				b.Fatalf("directoryBytes = %d, %v; want %d", got, err, want)
			}
		}
		b.ReportMetric(float64(b.Elapsed())/float64(time.Millisecond)/float64(b.N), "ms/op")
	})

	b.Run("Sequential", func(b *testing.B) {
		for b.Loop() {
			got, err := directoryBytesSeq(b.Context(), root)
			if err != nil || got != want {
				b.Fatalf("directoryBytesSeq = %d, %v; want %d", got, err, want)
			}
		}
		b.ReportMetric(float64(b.Elapsed())/float64(time.Millisecond)/float64(b.N), "ms/op")
	})
}
