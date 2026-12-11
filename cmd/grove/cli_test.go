package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
)

type testWorkspace struct {
	cfg        *config.Config
	configPath string
	dirty      string
	clean      string
	svc        *groveapp.Services
	bus        *eventbus.Bus
}

func newTestWorkspace(t *testing.T) testWorkspace {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_DATE", "2000-01-01T00:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2000-01-01T00:00:00Z")
	t.Setenv("NO_COLOR", "1")

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Roots, cfg.Groups.Order = []string{root}, []string{"alpha", "beta"}
	bus := eventbus.New()
	svc := groveapp.NewServices(cfg, bus)
	t.Cleanup(svc.Close)
	w := testWorkspace{
		cfg: cfg, configPath: filepath.Join(root, "grove.toml"),
		dirty: filepath.Join(root, "alpha", "dirty-repo"),
		clean: filepath.Join(root, "beta", "clean-repo"),
		svc:   svc,
		bus:   bus,
	}
	if err := config.Save(w.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	head := seedRepo(t, w.svc, w.dirty)
	seedRepo(t, w.svc, w.clean)
	writeFile(t, w.dirty, ".git/refs/codex/cleanup", head+"\n")
	writeFile(t, w.dirty, ".git/refs/orca/protected", head+"\n")
	writeFile(t, w.dirty, "baseline.go", "package baseline\n\nvar Unstaged = true\n")
	writeFile(t, w.dirty, "staged.go", "package baseline\n\nvar Staged = true\n")
	writeFile(t, w.dirty, "untracked.go", "package baseline\n\nvar Untracked = true\n")
	if err := w.svc.Diff.StageFiles(t.Context(), w.dirty, []string{"staged.go"}); err != nil {
		t.Fatal(err)
	}
	return w
}

func writeFile(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func seedRepo(t *testing.T, svc *groveapp.Services, path string) string {
	t.Helper()
	// Seed the empty repository layout, then use the normal services for Git operations.
	for _, dir := range []string{".git/objects", ".git/refs/heads"} {
		if err := os.MkdirAll(filepath.Join(path, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, path, ".git/HEAD", "ref: refs/heads/main\n")
	writeFile(t, path, ".git/config", "[core]\n\trepositoryformatversion = 0\n\tbare = false\n[user]\n\tname = Grove Test\n\temail = grove@example.invalid\n")
	writeFile(t, path, "baseline.go", "package baseline\n")
	if err := svc.Diff.StageFiles(t.Context(), path, []string{"baseline.go"}); err != nil {
		t.Fatal(err)
	}
	hash, err := svc.Diff.Commit(t.Context(), path, diff.CommitOptions{Message: "Initial commit"})
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func snapshot(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	files := make(map[string][32]byte)
	if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[path] = sha256.Sum256(content)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

func invoke(t *testing.T, configPath string, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(t.Context(), append(args, "--config", configPath), &out); err != nil {
		t.Fatalf("grove %v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

func assertContains(t *testing.T, output string, terms ...string) {
	t.Helper()
	for _, term := range terms {
		if !strings.Contains(output, term) {
			t.Errorf("output missing %q:\n%s", term, output)
		}
	}
}

func TestCLIStatusDirtyHealthAndClean(t *testing.T) {
	w := newTestWorkspace(t)

	status := invoke(t, w.configPath, "status")
	assertContains(t, status, "◆ grove status  2 repos · 1 dirty · 2 wt", "Group", "Repo", "Branch", "S/U/?", "↑/↓", "WT", "Health",
		"alpha", "dirty-repo", "main", "S1 U1 ?1", "beta", "clean-repo", "●")
	if filtered := invoke(t, w.configPath, "status", "beta"); strings.Contains(filtered, "dirty-repo") {
		t.Fatalf("unexpected repo in group beta:\n%s", filtered)
	}
	dirty := invoke(t, w.configPath, "dirty")
	assertContains(t, dirty, "dirty-repo")
	if strings.Contains(dirty, "clean-repo") {
		t.Fatalf("clean repo listed as dirty:\n%s", dirty)
	}
	health := invoke(t, w.configPath, "health", "alpha")
	assertContains(t, health, ".git/objects", ".git/lfs", "Prunable WT", "Cleanable refs",
		"Missing perf config", "core.untrackedCache", "dirty-repo", "▲ warn")
	if strings.Contains(health, "clean-repo") {
		t.Fatalf("unexpected repo in health group alpha:\n%s", health)
	}

	if empty := invoke(t, w.configPath, "status", "missing"); empty != "No matching repositories.\n" {
		t.Fatalf("empty status: %q", empty)
	}
	before := snapshot(t, w.dirty)
	plan := invoke(t, w.configPath, "clean", "alpha", "--dry-run", "--clean-agent-refs")
	assertContains(t, plan, "◆ dirty-repo", "• git lfs prune", "Dry run · planned actions", "git lfs prune", "git worktree prune",
		"git pack-refs", "git commit-graph", "core.untrackedCache", "git gc --auto", "Would delete refs/codex/cleanup")
	if strings.Contains(plan, "refs/orca/") || strings.Contains(plan, "clean-repo") {
		t.Fatalf("unexpected cleanup target:\n%s", plan)
	}
	full := invoke(t, w.configPath, "clean", "--dry-run", "--prune-worktrees", "--full-gc", "alpha")
	assertContains(t, full, "git worktree prune", "git gc --prune=now")
	if strings.Contains(full, "git lfs prune") || strings.Contains(full, "git pack-refs") {
		t.Fatalf("unselected steps listed:\n%s", full)
	}
	if after := snapshot(t, w.dirty); !reflect.DeepEqual(before, after) {
		t.Fatal("clean --dry-run changed the repository")
	}
}

func TestCLIFetchAndDivergence(t *testing.T) {
	w := newTestWorkspace(t)
	remote := filepath.Join(t.TempDir(), "upstream")
	seedRepo(t, w.svc, remote)
	writeFile(t, remote, "baseline.go", "package baseline\n\nvar Advance = true\n")
	if err := w.svc.Diff.StageFiles(t.Context(), remote, []string{"baseline.go"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Diff.Commit(t.Context(), remote, diff.CommitOptions{Message: "Advance upstream"}); err != nil {
		t.Fatal(err)
	}
	localConfig := filepath.Join(w.clean, ".git/config")
	current, err := os.ReadFile(localConfig)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, w.clean, ".git/config", string(current)+fmt.Sprintf(
		"[remote \"origin\"]\n\turl = %s\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n[branch \"main\"]\n\tremote = origin\n\tmerge = refs/heads/main\n", remote))

	fetched := invoke(t, w.configPath, "fetch", "beta")
	assertContains(t, fetched, "[1/1] ✓ beta/clean-repo  fetched", "1 succeeded · 0 failed · 0 skipped")
	dirty := invoke(t, w.configPath, "dirty", "beta")
	assertContains(t, dirty, "clean-repo", "↓1")
}

func TestCLIHelpAndOptionErrors(t *testing.T) {
	var out bytes.Buffer
	missing := filepath.Join(t.TempDir(), "missing.toml")
	if err := run(context.Background(), []string{"clean", "--help", "--config", missing}, &out); err != nil {
		t.Fatal(err)
	}
	assertContains(t, out.String(), "Usage", "Clean options", "--dry-run")
	for _, args := range [][]string{
		{"--config"}, {"status", "alpha", "beta"}, {"status", "--dry-run"},
		{"clean", "--unknown"}, {"status", "--config=" + missing},
	} {
		if err := run(t.Context(), args, &out); err == nil {
			t.Errorf("grove %v succeeded unexpectedly", args)
		}
	}
}
