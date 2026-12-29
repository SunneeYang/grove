package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"grove/internal/config"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

func TestCreateListAndSafeRemove(t *testing.T) {
	ctx, cfg, svc, git, repo := newTestRepo(t, "main")
	git(repo, "branch", "develop")
	git(repo, "branch", "existing")
	if base := svc.DetectDefaultBranch(ctx, repo); base != "develop" {
		t.Fatalf("default branch = %q, want develop", base)
	}

	cfg.WorktreeTemplate = "worktrees/{repo}-{branch}"
	feature, err := svc.Create(ctx, repo, CreateOptions{Branch: "feature/dirty", NewBranch: true})
	wantPath := filepath.Join(filepath.Dir(repo), "worktrees", "repo-feature-dirty")
	if err != nil || feature.Path != wantPath || feature.Branch != "feature/dirty" || feature.HeadSHA == "" || !feature.IsMerged || feature.IsMain {
		t.Fatalf("Create = %+v, %v; want clean linked worktree at %s", feature, err, wantPath)
	}
	existing, err := svc.Create(ctx, repo, CreateOptions{Branch: "existing", TargetPath: "../existing path"})
	if err != nil || existing.Branch != "existing" || existing.IsDetached || !existing.IsMerged {
		t.Fatalf("Create existing = %+v, %v", existing, err)
	}

	git(feature.Path, "commit", "--allow-empty", "-m", "unmerged work")
	git(feature.Path, "config", "status.showUntrackedFiles", "no")
	writeTestFile(t, filepath.Join(feature.Path, "untracked"))
	detachedName := "detached 'new\nline"
	if runtime.GOOS == "windows" {
		detachedName = "detached 'new line"
	}
	detachedPath := filepath.Join(filepath.Dir(repo), detachedName)
	git(repo, "worktree", "add", "--detach", "--", detachedPath, "develop")
	git(repo, "worktree", "lock", "--reason", "temporarily unavailable", "--", detachedPath)
	zombiePath := filepath.Join(filepath.Dir(repo), "zombie")
	git(repo, "worktree", "add", "-b", "zombie", "--", zombiePath, "develop")
	if err := os.RemoveAll(zombiePath); err != nil {
		t.Fatal(err)
	}
	git(repo, "config", "gc.worktreePruneExpire", "now")

	list, err := svc.List(ctx, existing.Path)
	if err != nil || len(list) != 5 || list[0].Path != repo || !list[0].IsMain || !list[0].IsMerged {
		t.Fatalf("List = %+v, %v", list, err)
	}
	byPath := make(map[string]model.WorktreeInfo)
	for _, info := range list {
		byPath[info.Path] = info
	}
	if info := byPath[feature.Path]; !info.IsDirty || info.IsMerged || info.IsDetached {
		t.Fatalf("dirty feature = %+v", info)
	}
	if info := byPath[detachedPath]; !info.IsDetached || !info.IsMerged || !info.Locked || info.Branch != "" {
		t.Fatalf("detached worktree = %+v", info)
	}
	if info := byPath[zombiePath]; !info.IsPrunable || info.IsDirty {
		t.Fatalf("prunable worktree = %+v", info)
	}
	if err := svc.SafeRemove(ctx, repo, feature.Path, RemoveOptions{}); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("SafeRemove dirty = %v", err)
	}
	if err := svc.SafeRemove(ctx, existing.Path, repo, RemoveOptions{Force: true}); err == nil {
		t.Fatal("SafeRemove allowed removing main from a linked worktree")
	}
	if err := svc.SafeRemove(ctx, repo, repo, RemoveOptions{Force: true}); err == nil {
		t.Fatal("SafeRemove allowed removing its own repository path")
	}
	if err := svc.SafeRemove(ctx, repo, filepath.Join(repo, "existing path"), RemoveOptions{Force: true}); err == nil {
		t.Fatal("SafeRemove allowed a worktree matched by basename only")
	}
	if err := svc.SafeRemove(ctx, repo, feature.Path, RemoveOptions{Force: true, DeleteBranch: true, DeleteOnlyIfMerged: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(feature.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("forced removal left worktree: %v", err)
	}
	git(repo, "show-ref", "--verify", "refs/heads/feature/dirty")
	list, err = svc.List(ctx, repo)
	if err != nil || len(list) != 3 {
		t.Fatalf("List after remove and prune = %+v, %v", list, err)
	}

	if err := svc.SafeRemove(ctx, repo, existing.Path, RemoveOptions{DeleteBranch: true, DeleteOnlyIfMerged: true}); err != nil {
		t.Fatal(err)
	}
	if got := git(repo, "branch", "--list", "existing"); got != "" {
		t.Fatalf("merged branch was retained: %q", got)
	}
	git(repo, "worktree", "unlock", "--", detachedPath)
	if err := svc.SafeRemove(ctx, repo, detachedPath, RemoveOptions{DeleteBranch: true}); err != nil {
		t.Fatal(err)
	}
}

func TestCreateFromExplicitRefAndForceDelete(t *testing.T) {
	ctx, _, svc, git, repo := newTestRepo(t, "main")
	base := git(repo, "rev-parse", "HEAD")
	git(repo, "commit", "--allow-empty", "-m", "new main")
	info, err := svc.Create(ctx, repo, CreateOptions{Branch: "feature/one", NewBranch: true, BaseRef: base})
	wantPath := filepath.Join(filepath.Dir(repo), "repo-feature-one")
	if err != nil || info.HeadSHA != base || info.Path != wantPath {
		t.Fatalf("Create from explicit ref = %+v, %v", info, err)
	}
	git(info.Path, "commit", "--allow-empty", "-m", "unmerged")
	if err := svc.SafeRemove(ctx, repo, info.Path, RemoveOptions{Force: true, DeleteBranch: true}); err != nil {
		t.Fatal(err)
	}
	if got := git(repo, "branch", "--list", "feature/one"); got != "" {
		t.Fatalf("force deletion left branch %q", got)
	}
}

func TestCreateValidation(t *testing.T) {
	ctx, _, svc, git, repo := newTestRepo(t, "main")
	collision := filepath.Join(filepath.Dir(repo), "collision")
	if err := os.Symlink("missing-dir", collision); err != nil {
		t.Fatal(err)
	}
	for _, opts := range []CreateOptions{
		{NewBranch: true},
		{Branch: "--force", NewBranch: true},
		{Branch: "bad..branch", NewBranch: true},
		{Branch: "exists", TargetPath: collision, NewBranch: true},
		{Branch: "missing"},
		{Branch: "invalid-base", BaseRef: "--force", NewBranch: true},
	} {
		if info, err := svc.Create(ctx, repo, opts); err == nil {
			t.Fatalf("Create(%+v) succeeded: %+v", opts, info)
		}
	}
	if got := git(repo, "branch", "--list", "--format=%(refname:short)"); got != "main" {
		t.Fatalf("unexpected branches after rejected creation: %q", got)
	}
}

func TestSafeRemoveMissingWorktree(t *testing.T) {
	ctx, _, svc, git, repo := newTestRepo(t, "main")
	path := filepath.Join(filepath.Dir(repo), "missing")
	git(repo, "worktree", "add", "-b", "missing", "--", path)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := svc.SafeRemove(ctx, repo, path, RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if list, err := svc.List(ctx, repo); err != nil || len(list) != 1 {
		t.Fatalf("List after removing missing worktree = %+v, %v", list, err)
	}
}

func TestDefaultBranchOriginHeadAndBareList(t *testing.T) {
	ctx, _, svc, git, repo := newTestRepo(t, "topic")
	sha := git(repo, "rev-parse", "HEAD")
	git(repo, "update-ref", "refs/remotes/origin/trunk", sha)
	git(repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	if got := svc.DetectDefaultBranch(ctx, repo); got != "origin/trunk" {
		t.Fatalf("default branch = %q, want origin/trunk", got)
	}
	git(repo, "update-ref", "-d", "refs/remotes/origin/trunk")
	if got := svc.DetectDefaultBranch(ctx, repo); got != "" {
		t.Fatalf("dangling default branch = %q", got)
	}
	bare := filepath.Join(filepath.Dir(repo), "bare.git")
	git(repo, "clone", "--bare", "--", repo, bare)
	linked := filepath.Join(filepath.Dir(repo), "from-bare")
	git(bare, "worktree", "add", "-b", "main", "--", linked, "topic")
	list, err := svc.List(ctx, bare)
	if err != nil || len(list) != 2 || !list[0].IsMain || list[0].IsDirty || list[1].Branch != "main" {
		t.Fatalf("bare List = %+v, %v", list, err)
	}
}

func newTestRepo(t *testing.T, branch string) (context.Context, *config.Config, *Service, func(string, ...string) string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	runner := gitexec.NewRunner(4)
	t.Cleanup(runner.Close)
	git := func(dir string, args ...string) string {
		t.Helper()
		output, err := runner.Run(ctx, dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSuffix(output, "\n")
	}
	path := filepath.Join(parent, "repo")
	git(parent, "init", "-b", branch, "--", path)
	git(path, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "initial")
	git(path, "config", "user.name", "Test")
	git(path, "config", "user.email", "test@example.invalid")
	cfg := config.Default()
	return ctx, cfg, NewService(runner, cfg), git, path
}

func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestListConcurrentBatchMergeAndSafeRemoveSingleTarget(t *testing.T) {
	ctx, _, svc, git, repo := newTestRepo(t, "main")
	baseSHA := git(repo, "rev-parse", "HEAD")

	// Advance main so baseSHA is an ancestor of main (merged), while unmerged branches diverge.
	git(repo, "commit", "--allow-empty", "-m", "advance main")

	mergedBranchPath := filepath.Join(filepath.Dir(repo), "wt-merged")
	git(repo, "worktree", "add", "-b", "merged-branch", "--", mergedBranchPath, baseSHA)

	unmergedBranchPath := filepath.Join(filepath.Dir(repo), "wt-unmerged")
	git(repo, "worktree", "add", "-b", "unmerged-branch", "--", unmergedBranchPath, baseSHA)
	git(unmergedBranchPath, "commit", "--allow-empty", "-m", "diverged")
	unmergedSHA := git(unmergedBranchPath, "rev-parse", "HEAD")

	detachedMerged1 := filepath.Join(filepath.Dir(repo), "wt-det-merged-1")
	detachedMerged2 := filepath.Join(filepath.Dir(repo), "wt-det-merged-2")
	detachedUnmerged := filepath.Join(filepath.Dir(repo), "wt-det-unmerged")
	git(repo, "worktree", "add", "--detach", "--", detachedMerged1, baseSHA)
	git(repo, "worktree", "add", "--detach", "--", detachedMerged2, baseSHA)
	git(repo, "worktree", "add", "--detach", "--", detachedUnmerged, unmergedSHA)
	writeTestFile(t, filepath.Join(detachedUnmerged, "dirty.txt"))

	list, err := svc.List(ctx, repo)
	if err != nil || len(list) != 6 {
		t.Fatalf("List = %+v, err = %v", list, err)
	}
	byPath := make(map[string]model.WorktreeInfo, len(list))
	for _, info := range list {
		byPath[info.Path] = info
	}
	if !byPath[repo].IsMerged || byPath[repo].IsDirty {
		t.Fatalf("main worktree = %+v", byPath[repo])
	}
	if !byPath[mergedBranchPath].IsMerged || byPath[mergedBranchPath].IsDirty {
		t.Fatalf("merged branch worktree = %+v", byPath[mergedBranchPath])
	}
	if byPath[unmergedBranchPath].IsMerged || byPath[unmergedBranchPath].IsDirty {
		t.Fatalf("unmerged branch worktree = %+v", byPath[unmergedBranchPath])
	}
	if !byPath[detachedMerged1].IsMerged || !byPath[detachedMerged2].IsMerged {
		t.Fatalf("detached merged worktrees = %+v, %+v", byPath[detachedMerged1], byPath[detachedMerged2])
	}
	if byPath[detachedUnmerged].IsMerged || !byPath[detachedUnmerged].IsDirty {
		t.Fatalf("detached unmerged dirty worktree = %+v", byPath[detachedUnmerged])
	}

	// Corrupt a sibling worktree's .git file so any git status inside it fails;
	// SafeRemove on mergedBranchPath must still succeed without inspecting siblings.
	if err := os.WriteFile(filepath.Join(detachedUnmerged, ".git"), []byte("gitdir: /nonexistent-worktree-meta\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.SafeRemove(ctx, repo, mergedBranchPath, RemoveOptions{DeleteBranch: true, DeleteOnlyIfMerged: true}); err != nil {
		t.Fatalf("SafeRemove failed due to sibling worktree: %v", err)
	}
	if got := git(repo, "branch", "--list", "merged-branch"); got != "" {
		t.Fatalf("merged branch was not deleted: %q", got)
	}
}

func TestListSkipsInitializingWorktreeDirtyCheck(t *testing.T) {
	ctx, _, svc, git, repo := newTestRepo(t, "main")

	initPath := filepath.Join(filepath.Dir(repo), "wt-initializing")
	git(repo, "worktree", "add", "-b", "init-branch", "--", initPath)
	writeTestFile(t, filepath.Join(initPath, "untracked.txt"))
	// Simulate an in-progress `git worktree add` lock reason ("initializing").
	git(repo, "worktree", "lock", "--reason", "initializing", "--", initPath)

	manualPath := filepath.Join(filepath.Dir(repo), "wt-manual-lock")
	git(repo, "worktree", "add", "-b", "manual-branch", "--", manualPath)
	writeTestFile(t, filepath.Join(manualPath, "untracked.txt"))
	git(repo, "worktree", "lock", "--reason", "manual reason", "--", manualPath)

	list, err := svc.List(gitexec.WithBackground(ctx), repo)
	if err != nil {
		t.Fatal(err)
	}
	byPath := make(map[string]model.WorktreeInfo, len(list))
	for _, info := range list {
		byPath[info.Path] = info
	}
	if got := byPath[initPath]; !got.Locked || got.IsDirty {
		t.Fatalf("initializing worktree should skip dirty check: %+v", got)
	}
	if got := byPath[manualPath]; !got.Locked || !got.IsDirty {
		t.Fatalf("manually locked worktree should still report dirty: %+v", got)
	}
}

func TestListWithoutRepoStatusBoundedOptionalLockScope(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("logging git wrapper requires POSIX sh")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	logDir := t.TempDir()
	logPath := filepath.Join(logDir, "git.log")
	slowFlag := filepath.Join(logDir, "slow")
	wrapper := filepath.Join(logDir, "git")
	script := fmt.Sprintf(
		"#!/bin/sh\nset -eu\nprintf '%%s\\t%%s\\n' \"$PWD\" \"$*\" >> %q\n"+
			"case \"$*\" in *\"status --porcelain\"*) if [ -f %q ]; then sleep 0.55; fi ;; esac\n"+
			"exec %q \"$@\"\n",
		logPath, slowFlag, realGit,
	)
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	runner := gitexec.NewRunnerWithOptions(4, gitexec.RunnerOptions{
		GitSource:     config.GitSourceCustom,
		CustomGitPath: wrapper,
	})
	t.Cleanup(runner.Close)
	cfg := config.Default()
	svc := NewService(runner, cfg)
	ctx := t.Context()

	git := func(dir string, args ...string) {
		t.Helper()
		if _, err := runner.Run(ctx, dir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	repo := filepath.Join(parent, "repo")
	git(parent, "init", "-b", "main", "--", repo)
	git(repo, "config", "user.name", "Test")
	git(repo, "config", "user.email", "test@example.invalid")
	writeTestFile(t, filepath.Join(repo, "base.txt"))
	git(repo, "add", "base.txt")
	git(repo, "commit", "-m", "initial")

	linked := filepath.Join(parent, "wt-linked")
	git(repo, "worktree", "add", "-b", "linked", "--", linked)
	writeTestFile(t, filepath.Join(linked, "dirty.txt"))

	ageIndex := func(wt string) {
		t.Helper()
		gitDir, ok := gitexec.ResolveGitDir(wt)
		if !ok {
			t.Fatalf("ResolveGitDir(%q) failed", wt)
		}
		old := time.Now().Add(-5 * time.Second)
		if err := os.Chtimes(filepath.Join(gitDir, "index"), old, old); err != nil {
			t.Fatal(err)
		}
	}
	countArgs := func() (readOnly, optionalLock int) {
		t.Helper()
		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
			_, args, ok := strings.Cut(line, "\t")
			if !ok {
				continue
			}
			switch {
			case strings.HasPrefix(args, "--no-optional-locks status --porcelain "):
				readOnly++
			case strings.HasPrefix(args, "status --porcelain "):
				optionalLock++
			}
		}
		return readOnly, optionalLock
	}

	// 1. Slow ordinary List and SafeRemove remain strictly --no-optional-locks and never arm.
	if err := os.WriteFile(slowFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	ageIndex(repo)
	ageIndex(linked)
	if _, err := svc.List(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if err := svc.SafeRemove(ctx, repo, linked, RemoveOptions{}); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("SafeRemove dirty = %v, want ErrWorktreeDirty", err)
	}
	_ = os.Remove(slowFlag)
	ageIndex(repo)
	ageIndex(linked)
	if _, err := svc.List(ctx, repo); err != nil {
		t.Fatal(err)
	}
	ro, opt := countArgs()
	if opt != 0 || ro != 5 {
		t.Fatalf("ordinary List/SafeRemove must stay strictly read-only: readOnly=%d optionalLock=%d, want 5/0", ro, opt)
	}

	// 2. Slow ListWithoutRepoStatus arms linked worktree's gitdir.
	if err := os.WriteFile(slowFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := svc.ListWithoutRepoStatus(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || !list[1].IsDirty {
		t.Fatalf("ListWithoutRepoStatus missed linked dirty state: %+v", list)
	}
	_ = os.Remove(slowFlag)
	ro, opt = countArgs()
	if ro != 6 || opt != 0 {
		t.Fatalf("slow arming ListWithoutRepoStatus: readOnly=%d optionalLock=%d, want 6/0", ro, opt)
	}

	// 3. Ordinary List / SafeRemove still stay read-only even while linked gitdir is armed!
	ageIndex(linked)
	if _, err := svc.List(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if err := svc.SafeRemove(ctx, repo, linked, RemoveOptions{}); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("SafeRemove dirty = %v, want ErrWorktreeDirty", err)
	}
	ro, opt = countArgs()
	if ro != 9 || opt != 0 {
		t.Fatalf("ordinary List/SafeRemove must ignore armed state: readOnly=%d optionalLock=%d, want 9/0", ro, opt)
	}

	// 4. Next ListWithoutRepoStatus runs one optional-lock porcelain v1 check on linked worktree.
	ageIndex(linked)
	list, err = svc.ListWithoutRepoStatus(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || !list[1].IsDirty {
		t.Fatalf("optional-lock ListWithoutRepoStatus missed linked dirty state: %+v", list)
	}
	ro, opt = countArgs()
	if ro != 9 || opt != 1 {
		t.Fatalf("one-shot optional-lock ListWithoutRepoStatus: readOnly=%d optionalLock=%d, want 9/1", ro, opt)
	}

	// 5. Subsequent ListWithoutRepoStatus returns to read-only.
	ageIndex(linked)
	if _, err := svc.ListWithoutRepoStatus(ctx, repo); err != nil {
		t.Fatal(err)
	}
	ro, opt = countArgs()
	if ro != 10 || opt != 1 {
		t.Fatalf("post-consumed ListWithoutRepoStatus: readOnly=%d optionalLock=%d, want 10/1", ro, opt)
	}
}
