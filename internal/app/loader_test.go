package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"

	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/core/stash"
)

func initLoaderTestRepo(t *testing.T, runner *gitexec.Runner) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		if _, err := runner.Run(t.Context(), dir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test User")
	runGit("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "initial")
	return dir
}

func newLoaderTestServices(t *testing.T) (*gitexec.Runner, RepoLoaderServices) {
	t.Helper()
	runner := gitexec.NewRunner(8)
	t.Cleanup(runner.Close)
	cfg := config.Default()
	return runner, RepoLoaderServices{
		Branch:  branch.NewService(runner, nil),
		Stash:   stash.NewService(runner, cfg, nil),
		Diff:    diff.NewService(runner, cfg, nil),
		GitFlow: gitflow.NewService(runner, nil),
		LFS:     lfs.NewService(runner, nil),
	}
}

func TestLoadBranchStateAndPartialStashError(t *testing.T) {
	t.Parallel()
	runner, svcs := newLoaderTestServices(t)
	repo := initLoaderTestRepo(t, runner)

	if _, err := runner.Run(t.Context(), repo, "branch", "feature/demo"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("stashed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(t.Context(), repo, "stash", "push", "-m", "wip change"); err != nil {
		t.Fatal(err)
	}

	state, err := LoadBranchState(t.Context(), svcs.Branch, svcs.Stash, repo)
	if err != nil {
		t.Fatalf("LoadBranchState err = %v", err)
	}
	if state.StashErr != nil {
		t.Fatalf("StashErr = %v, want nil", state.StashErr)
	}
	if !slices.ContainsFunc(state.Branches, func(b model.BranchInfo) bool { return b.Name == "main" && b.IsCurrent }) {
		t.Fatalf("missing current main branch in %+v", state.Branches)
	}
	if !slices.ContainsFunc(state.Branches, func(b model.BranchInfo) bool { return b.Name == "feature/demo" }) {
		t.Fatalf("missing feature/demo branch in %+v", state.Branches)
	}
	if len(state.Stashes) != 1 || state.Stashes[0].Ref != "stash@{0}" {
		t.Fatalf("stashes = %+v, want 1 stash", state.Stashes)
	}
	if state.Operation.InProgress {
		t.Fatalf("expected no in-progress operation, got %+v", state.Operation)
	}

	// Point stash ref and reflog at a missing object so stash.List fails while ListBranches still succeeds.
	missingOID := "1111111111111111111111111111111111111111"
	if err := os.WriteFile(filepath.Join(repo, ".git", "refs", "stash"), []byte(missingOID+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stashLog := filepath.Join(repo, ".git", "logs", "refs", "stash")
	if err := os.WriteFile(stashLog, []byte("0000000000000000000000000000000000000000 "+missingOID+" Test User <test@example.com> 1700000000 +0000\tWIP\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	partial, err := LoadBranchState(t.Context(), svcs.Branch, svcs.Stash, repo)
	if err == nil || partial.StashErr == nil {
		t.Fatalf("expected stash error preserved, got err=%v stashErr=%v", err, partial.StashErr)
	}
	if !slices.ContainsFunc(partial.Branches, func(b model.BranchInfo) bool { return b.Name == "main" }) {
		t.Fatalf("branches dropped on partial stash failure: %+v", partial.Branches)
	}
}

func TestLoadRepoSnapshotAndLoadRepoTags(t *testing.T) {
	t.Parallel()
	runner, svcs := newLoaderTestServices(t)
	repo := initLoaderTestRepo(t, runner)

	if _, err := runner.Run(t.Context(), repo, "tag", "v0.1.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(t.Context(), repo, "tag", "-a", "v0.2.0", "-m", "release"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(t.Context(), repo, "config", "gitflow.branch.master", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(t.Context(), repo, "config", "gitflow.branch.develop", "develop"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	snap := LoadRepoSnapshot(t.Context(), svcs, repo)
	if snap.Err != nil || snap.ChangeErr != nil {
		t.Fatalf("LoadRepoSnapshot errors: err=%v changeErr=%v", snap.Err, snap.ChangeErr)
	}
	if !slices.ContainsFunc(snap.Branches, func(b model.BranchInfo) bool { return b.Name == "main" && b.IsCurrent }) {
		t.Fatalf("missing main branch in %+v", snap.Branches)
	}
	if !slices.ContainsFunc(snap.Changes, func(c model.FileChange) bool { return c.Path == "README.md" }) {
		t.Fatalf("missing modified README.md in %+v", snap.Changes)
	}
	if !snap.Flow.Initialized || snap.Flow.ProductionBranch != "main" || snap.Flow.DevelopBranch != "develop" {
		t.Fatalf("unexpected gitflow config: %+v", snap.Flow)
	}
	if snap.Operation.InProgress {
		t.Fatalf("expected clean operation state, got %+v", snap.Operation)
	}

	tags, err := LoadRepoTags(t.Context(), svcs.Branch, repo)
	if err != nil {
		t.Fatalf("LoadRepoTags err = %v", err)
	}
	if len(tags) != 2 ||
		!slices.ContainsFunc(tags, func(tag model.TagInfo) bool { return tag.Name == "v0.1.0" }) ||
		!slices.ContainsFunc(tags, func(tag model.TagInfo) bool { return tag.Name == "v0.2.0" && tag.Subject == "release" }) {
		t.Fatalf("unexpected tags: %+v", tags)
	}
}

func TestScanRepoOperations(t *testing.T) {
	t.Parallel()
	runner, svcs := newLoaderTestServices(t)
	cleanRepo := initLoaderTestRepo(t, runner)
	mergeRepo := initLoaderTestRepo(t, runner)
	cherryRepo := initLoaderTestRepo(t, runner)

	head, err := runner.Run(t.Context(), mergeRepo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mergeRepo, ".git", "MERGE_HEAD"), []byte(head+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cherryRepo, ".git", "CHERRY_PICK_HEAD"), []byte(head+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	repos := []model.RepoSummary{
		{Path: cleanRepo},
		{Path: mergeRepo},
		{Path: cherryRepo},
		{Path: ""},
	}
	ops := ScanRepoOperations(t.Context(), svcs.Branch, repos, 2)
	if len(ops) != 2 {
		t.Fatalf("ScanRepoOperations len = %d, got %+v", len(ops), ops)
	}
	if ops[mergeRepo] != model.OpMerge {
		t.Fatalf("mergeRepo op = %v, want %v", ops[mergeRepo], model.OpMerge)
	}
	if ops[cherryRepo] != model.OpCherryPick {
		t.Fatalf("cherryRepo op = %v, want %v", ops[cherryRepo], model.OpCherryPick)
	}
	if _, ok := ops[cleanRepo]; ok {
		t.Fatalf("cleanRepo should not appear in ops: %+v", ops)
	}
}

func TestReadRepoOperationsStopsQueuedReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		go ReadRepoOperations(ctx, []string{"first", "queued", "last"}, 1, func(context.Context, string) (model.RepoOperationState, error) {
			calls++
			<-ctx.Done()
			return model.RepoOperationState{}, ctx.Err()
		})
		synctest.Wait()
		cancel()
		synctest.Wait()
		if calls != 1 {
			t.Fatalf("started %d reads, want only the first", calls)
		}
	})
}
