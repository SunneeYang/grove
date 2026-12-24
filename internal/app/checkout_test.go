package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/worktree"
)

func TestCheckoutLocalName(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		branch model.BranchInfo
		want   string
	}{
		{
			name:   "local branch",
			branch: model.BranchInfo{FullRef: "refs/heads/feat/login"},
			want:   "feat/login",
		},
		{
			name:   "remote branch",
			branch: model.BranchInfo{FullRef: "refs/remotes/origin/feat/login", IsRemote: true},
			want:   "feat/login",
		},
		{
			name:   "empty ref",
			branch: model.BranchInfo{},
			want:   "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CheckoutLocalName(tc.branch); got != tc.want {
				t.Fatalf("CheckoutLocalName(%+v) = %q, want %q", tc.branch, got, tc.want)
			}
		})
	}
}

func TestFindBranchWorktree(t *testing.T) {
	t.Parallel()
	worktrees := []model.WorktreeInfo{
		{Path: "/repo/main", Branch: "main"},
		{Path: "/repo/prunable", Branch: "topic", IsPrunable: true},
		{Path: "/repo/detached", Branch: "topic", IsDetached: true},
		{Path: "/repo/topic", Branch: "topic"},
		{Path: "/repo/empty", Branch: ""},
	}
	if got := FindBranchWorktree(worktrees, "topic", "/repo/main"); got != "/repo/topic" {
		t.Fatalf("FindBranchWorktree(topic) = %q, want /repo/topic", got)
	}
	if got := FindBranchWorktree(worktrees, "topic", "/repo/topic"); got != "" {
		t.Fatalf("FindBranchWorktree(current target) = %q, want empty", got)
	}
	if got := FindBranchWorktree(worktrees, "missing", "/repo/main"); got != "" {
		t.Fatalf("FindBranchWorktree(missing) = %q, want empty", got)
	}
	if got := FindBranchWorktree(worktrees, "", "/repo/main"); got != "" {
		t.Fatalf("FindBranchWorktree(empty) = %q, want empty", got)
	}
}

func TestPlanBranchCheckout(t *testing.T) {
	t.Parallel()
	branches := []model.BranchInfo{
		{Name: "main", FullRef: "refs/heads/main", IsCurrent: true},
		{Name: "feature", FullRef: "refs/heads/feature"},
		{Name: "held", FullRef: "refs/heads/held"},
		{Name: "origin/main", FullRef: "refs/remotes/origin/main", IsRemote: true},
	}
	worktrees := []model.WorktreeInfo{
		{Path: "/repo", Branch: "main"},
		{Path: "/repo-held", Branch: "held"},
	}

	// Looks up full branch metadata by FullRef and detects IsCurrent.
	got := PlanBranchCheckout(branches, worktrees, "/repo", "other", false, model.BranchInfo{FullRef: "refs/heads/main"})
	if got.Kind != CheckoutAlreadyCurrent || !got.Target.IsCurrent || got.LocalName != "main" {
		t.Fatalf("already current via IsCurrent = %+v", got)
	}

	// Remote branch matching current local branch name is already current.
	got = PlanBranchCheckout(branches, worktrees, "/repo", "main", false, model.BranchInfo{FullRef: "refs/remotes/origin/main", IsRemote: true})
	if got.Kind != CheckoutAlreadyCurrent || got.LocalName != "main" {
		t.Fatalf("already current via remote match = %+v", got)
	}

	// Branch held by another worktree.
	got = PlanBranchCheckout(branches, worktrees, "/repo", "main", true, model.BranchInfo{FullRef: "refs/heads/held"})
	if got.Kind != CheckoutHeldByWorktree || got.WorktreePath != "/repo-held" || got.LocalName != "held" {
		t.Fatalf("held by worktree = %+v", got)
	}

	// Dirty working tree triggers stash prompt.
	got = PlanBranchCheckout(branches, worktrees, "/repo", "main", true, model.BranchInfo{FullRef: "refs/heads/feature"})
	if got.Kind != CheckoutNeedsStash || got.BaseRef != "refs/heads/feature" || got.Target.Name != "feature" {
		t.Fatalf("needs stash = %+v", got)
	}

	// Clean working tree is ready to switch.
	got = PlanBranchCheckout(branches, worktrees, "/repo", "main", false, model.BranchInfo{FullRef: "refs/heads/feature"})
	if got.Kind != CheckoutReady || got.LocalName != "feature" || got.BaseRef != "refs/heads/feature" {
		t.Fatalf("ready = %+v", got)
	}
}

func TestPlanCommitCheckout(t *testing.T) {
	t.Parallel()
	branches := []model.BranchInfo{
		{Name: "main", FullRef: "refs/heads/main", IsCurrent: true, HeadSHA: "aaaa111"},
		{Name: "feature/push", FullRef: "refs/heads/feature/push", HeadSHA: "aaaa111"},
		{Name: "topic", FullRef: "refs/heads/topic", HeadSHA: "bbbb222"},
		{Name: "origin/main", FullRef: "refs/remotes/origin/main", IsRemote: true, HeadSHA: "aaaa111"},
		{Name: "origin/topic", FullRef: "refs/remotes/origin/topic", IsRemote: true, HeadSHA: "cccc333"},
		{Name: "origin/remote-only", FullRef: "refs/remotes/origin/remote-only", IsRemote: true, HeadSHA: "dddd444"},
	}

	// Current branch + matching remote + tag only -> already on current branch.
	got := PlanCommitCheckout(branches, "main", model.CommitItem{
		Hash: "aaaa1110000000",
		Refs: []string{"HEAD -> main", "origin/main", "origin/HEAD -> origin/main", "tag: v1.0"},
	})
	if got.CurrentBranch != "main" || len(got.Candidates) != 0 {
		t.Fatalf("current-only = %+v", got)
	}

	// Current branch plus another local branch at same commit offers the other branch.
	got = PlanCommitCheckout(branches, "main", model.CommitItem{
		Hash: "aaaa1110000000",
		Refs: []string{"HEAD -> main", "feature/push", "origin/main"},
	})
	if got.CurrentBranch != "main" || len(got.Candidates) != 1 || got.Candidates[0].FullRef != "refs/heads/feature/push" {
		t.Fatalf("current + sibling = %+v", got)
	}

	// Detached HEAD at a local branch tip offers reattaching to that branch.
	detachedBranches := []model.BranchInfo{
		{Name: "main", FullRef: "refs/heads/main", HeadSHA: "aaaa111"},
	}
	got = PlanCommitCheckout(detachedBranches, "", model.CommitItem{
		Hash: "aaaa1110000000",
		Refs: []string{"HEAD", "main"},
	})
	if got.CurrentBranch != "" || len(got.Candidates) != 1 || got.Candidates[0].Name != "main" {
		t.Fatalf("detached at main = %+v", got)
	}

	// Remote branch whose local branch exists on a DIFFERENT commit is excluded (stays detached).
	got = PlanCommitCheckout(branches, "main", model.CommitItem{
		Hash: "cccc3330000000",
		Refs: []string{"origin/topic"},
	})
	if got.CurrentBranch != "" || len(got.Candidates) != 0 {
		t.Fatalf("diverged remote = %+v", got)
	}

	// Remote-only branch with no local counterpart is offered for tracking checkout.
	got = PlanCommitCheckout(branches, "main", model.CommitItem{
		Hash: "dddd4440000000",
		Refs: []string{"origin/remote-only", "tag: release"},
	})
	if got.CurrentBranch != "" || len(got.Candidates) != 1 || got.Candidates[0].FullRef != "refs/remotes/origin/remote-only" {
		t.Fatalf("remote-only = %+v", got)
	}

	// Multiple candidates sort locals before trackable remotes.
	multiBranches := append([]model.BranchInfo(nil), branches...)
	multiBranches = append(multiBranches, model.BranchInfo{Name: "zeta", FullRef: "refs/heads/zeta", HeadSHA: "dddd444"})
	got = PlanCommitCheckout(multiBranches, "main", model.CommitItem{
		Hash: "dddd4440000000",
		Refs: []string{"origin/remote-only", "zeta"},
	})
	if len(got.Candidates) != 2 || got.Candidates[0].Name != "zeta" || got.Candidates[1].Name != "origin/remote-only" {
		t.Fatalf("multi order = %+v", got)
	}

	// Stale commit decoration whose branch has moved to another SHA is ignored.
	got = PlanCommitCheckout(branches, "main", model.CommitItem{
		Hash: "eeee5550000000",
		Refs: []string{"topic"},
	})
	if got.CurrentBranch != "" || len(got.Candidates) != 0 {
		t.Fatalf("stale ref = %+v", got)
	}
}

func TestExecuteCheckout(t *testing.T) {
	t.Parallel()
	runner := gitexec.NewRunner(2)
	branchSvc := branch.NewService(runner, nil)
	stashSvc := stash.NewService(runner, nil, nil)
	wtSvc := worktree.NewService(runner, config.Default())

	repo, remote := initWorkflowRepoWithRemote(t, runner)
	ctx := t.Context()

	// Create local branch "feature", remote-only branch "remote-only", and a tag "v1.0".
	workflowGit(t, runner, repo, "switch", "-c", "feature")
	writeWorkflowFile(t, repo, "shared.txt", "feature version\n")
	workflowGit(t, runner, repo, "add", "shared.txt")
	workflowGit(t, runner, repo, "commit", "-m", "feature commit")
	featureSHA := strings.TrimSpace(workflowGit(t, runner, repo, "rev-parse", "HEAD"))
	workflowGit(t, runner, repo, "tag", "v1.0", featureSHA)
	workflowGit(t, runner, repo, "push", "-u", "origin", "feature")

	workflowGit(t, runner, repo, "switch", "-c", "remote-only")
	writeWorkflowFile(t, repo, "remote.txt", "remote only\n")
	workflowGit(t, runner, repo, "add", "remote.txt")
	workflowGit(t, runner, repo, "commit", "-m", "remote-only commit")
	workflowGit(t, runner, repo, "push", "-u", "origin", "remote-only")
	workflowGit(t, runner, repo, "switch", "main")
	workflowGit(t, runner, repo, "branch", "-D", "remote-only")
	workflowGit(t, runner, repo, "fetch", "origin")
	_ = remote

	// 1. Switch to local branch.
	out, err := ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath: repo,
		Target:     model.BranchInfo{Name: "feature", FullRef: "refs/heads/feature"},
		BaseRef:    "refs/heads/feature",
	})
	if err != nil || out.Kind != CheckoutSucceeded || out.Detached || out.Label != "feature" || out.SaveStash {
		t.Fatalf("local switch = %+v, err = %v", out, err)
	}
	if got := strings.TrimSpace(workflowGit(t, runner, repo, "branch", "--show-current")); got != "feature" {
		t.Fatalf("current branch = %q, want feature", got)
	}

	// 2. Switch to remote-only branch creates tracking local branch.
	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath: repo,
		Target:     model.BranchInfo{Name: "origin/remote-only", FullRef: "refs/remotes/origin/remote-only", IsRemote: true},
		BaseRef:    "refs/remotes/origin/remote-only",
	})
	if err != nil || out.Kind != CheckoutSucceeded || out.Detached {
		t.Fatalf("remote-only switch = %+v, err = %v", out, err)
	}
	if got := strings.TrimSpace(workflowGit(t, runner, repo, "branch", "--show-current")); got != "remote-only" {
		t.Fatalf("current branch = %q, want remote-only", got)
	}

	// 3. Switch to remote branch when matching local branch already exists switches to local branch.
	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath: repo,
		Target:     model.BranchInfo{Name: "origin/feature", FullRef: "refs/remotes/origin/feature", IsRemote: true},
		BaseRef:    "refs/remotes/origin/feature",
	})
	if err != nil || out.Kind != CheckoutSucceeded || out.Detached {
		t.Fatalf("remote-to-existing-local switch = %+v, err = %v", out, err)
	}
	if got := strings.TrimSpace(workflowGit(t, runner, repo, "branch", "--show-current")); got != "feature" {
		t.Fatalf("current branch = %q, want feature", got)
	}

	// 4. Detached commit checkout uses short commit label.
	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath: repo,
		BaseRef:    featureSHA,
	})
	if err != nil || out.Kind != CheckoutSucceeded || !out.Detached || out.Label != featureSHA[:7] {
		t.Fatalf("detached commit checkout = %+v, err = %v", out, err)
	}

	// 5. Detached tag checkout keeps tag name label and resolves CommitHash.
	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath: repo,
		BaseRef:    "refs/tags/v1.0",
		CommitHash: featureSHA,
	})
	if err != nil || out.Kind != CheckoutSucceeded || !out.Detached || out.Label != "v1.0" {
		t.Fatalf("detached tag checkout = %+v, err = %v", out, err)
	}

	// Return to main for guard tests.
	workflowGit(t, runner, repo, "switch", "main")

	// 6. Dirty working tree conflict classifies as CheckoutOutcomeNeedsStash when SaveStash is false.
	writeWorkflowFile(t, repo, "shared.txt", "dirty local edits\n")
	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath: repo,
		Target:     model.BranchInfo{Name: "feature", FullRef: "refs/heads/feature"},
		BaseRef:    "refs/heads/feature",
	})
	if err != nil || out.Kind != CheckoutOutcomeNeedsStash {
		t.Fatalf("dirty conflict = %+v, err = %v, want CheckoutOutcomeNeedsStash", out, err)
	}

	// 7. Dirty working tree with SaveStash stashes and switches (without reapply when false).
	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath: repo,
		Target:     model.BranchInfo{Name: "feature", FullRef: "refs/heads/feature"},
		BaseRef:    "refs/heads/feature",
		SaveStash:  true,
	})
	if err != nil || out.Kind != CheckoutSucceeded || !out.SaveStash || out.Reapplied {
		t.Fatalf("stash and switch = %+v, err = %v", out, err)
	}
	// Existing stash stays at stash@{0}; clean checkout with ReapplyStash must NOT pop it.
	existingHash := strings.TrimSpace(workflowGit(t, runner, repo, "rev-parse", "stash@{0}"))
	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath:   repo,
		Target:       model.BranchInfo{Name: "main", FullRef: "refs/heads/main"},
		BaseRef:      "refs/heads/main",
		SaveStash:    true,
		ReapplyStash: true,
	})
	if err != nil || out.Kind != CheckoutSucceeded || out.SaveStash || out.Reapplied {
		t.Fatalf("clean reapply checkout = %+v, err = %v", out, err)
	}
	if got := strings.TrimSpace(workflowGit(t, runner, repo, "rev-parse", "stash@{0}")); got != existingHash {
		t.Fatalf("clean reapply checkout altered existing stash: got %s want %s", got, existingHash)
	}

	// 7b. Dirty working tree with SaveStash + ReapplyStash restores tracked & untracked edits cleanly and drops auto-stash.
	writeWorkflowFile(t, repo, "notes.txt", "carried untracked\n")
	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath:   repo,
		Target:       model.BranchInfo{Name: "feature", FullRef: "refs/heads/feature"},
		BaseRef:      "refs/heads/feature",
		SaveStash:    true,
		ReapplyStash: true,
	})
	if err != nil || out.Kind != CheckoutSucceeded || !out.SaveStash || !out.Reapplied || out.HasConflicts || out.ReapplyError != "" {
		t.Fatalf("stash and reapply = %+v, err = %v", out, err)
	}
	if got := strings.TrimSpace(workflowGit(t, runner, repo, "rev-parse", "stash@{0}")); got != existingHash {
		t.Fatalf("auto-stash was not dropped after clean reapply: top=%s want=%s", got, existingHash)
	}
	if data, rerr := os.ReadFile(filepath.Join(repo, "notes.txt")); rerr != nil || string(data) != "carried untracked\n" {
		t.Fatalf("reapplied untracked file = %q, err = %v", data, rerr)
	}
	_ = os.Remove(filepath.Join(repo, "notes.txt"))
	workflowGit(t, runner, repo, "switch", "main")

	// 7c. Conflicting SaveStash + ReapplyStash switches branch, reports conflicts, and preserves auto-stash.
	writeWorkflowFile(t, repo, "shared.txt", "conflicting local edits\n")
	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath:   repo,
		Target:       model.BranchInfo{Name: "feature", FullRef: "refs/heads/feature"},
		BaseRef:      "refs/heads/feature",
		SaveStash:    true,
		ReapplyStash: true,
	})
	if err != nil || out.Kind != CheckoutSucceeded || !out.SaveStash || out.Reapplied || !out.HasConflicts || len(out.ConflictFiles) != 1 || out.ConflictFiles[0] != "shared.txt" {
		t.Fatalf("conflicting reapply = %+v, err = %v", out, err)
	}
	if got := strings.TrimSpace(workflowGit(t, runner, repo, "branch", "--show-current")); got != "feature" {
		t.Fatalf("current branch after conflicting reapply = %q, want feature", got)
	}
	if got := strings.TrimSpace(workflowGit(t, runner, repo, "rev-parse", "stash@{0}")); got == existingHash {
		t.Fatal("conflicting reapply did not preserve auto-stash")
	}
	// Clean up conflict and auto-stash before continuing.
	workflowGit(t, runner, repo, "reset", "--hard", "HEAD")
	workflowGit(t, runner, repo, "stash", "drop", "stash@{0}")
	workflowGit(t, runner, repo, "switch", "main")

	// 7d. Non-conflict reapply refusal (untracked file exists on target branch) switches cleanly and preserves auto-stash.
	writeWorkflowFile(t, repo, "remote.txt", "local untracked collision\n")
	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath:   repo,
		Target:       model.BranchInfo{Name: "remote-only", FullRef: "refs/heads/remote-only"},
		BaseRef:      "refs/heads/remote-only",
		SaveStash:    true,
		ReapplyStash: true,
	})
	if err != nil || out.Kind != CheckoutSucceeded || !out.SaveStash || out.Reapplied || out.HasConflicts || out.ReapplyError == "" {
		t.Fatalf("refused reapply = %+v, err = %v", out, err)
	}
	if got := strings.TrimSpace(workflowGit(t, runner, repo, "branch", "--show-current")); got != "remote-only" {
		t.Fatalf("current branch after refused reapply = %q, want remote-only", got)
	}
	if got := strings.TrimSpace(workflowGit(t, runner, repo, "rev-parse", "stash@{0}")); got == existingHash {
		t.Fatal("refused reapply did not preserve auto-stash")
	}
	workflowGit(t, runner, repo, "stash", "drop", "stash@{0}")
	workflowGit(t, runner, repo, "switch", "main")

	// 8. Linked worktree holding "feature" triggers CheckoutOutcomeHeldByWorktree
	// both without SaveStash (via Git error classification) and with SaveStash + remote (parallel preflight).
	wtRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linkedPath := filepath.Join(wtRoot, "wt-feature")
	workflowGit(t, runner, repo, "worktree", "add", linkedPath, "feature")

	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath: repo,
		Target:     model.BranchInfo{Name: "feature", FullRef: "refs/heads/feature"},
		BaseRef:    "refs/heads/feature",
	})
	if err != nil || out.Kind != CheckoutOutcomeHeldByWorktree || out.WorktreePath != linkedPath {
		t.Fatalf("worktree conflict (no stash) = %+v, err = %v, want %q", out, err, linkedPath)
	}

	out, err = ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath: repo,
		Target:     model.BranchInfo{Name: "origin/feature", FullRef: "refs/remotes/origin/feature", IsRemote: true},
		BaseRef:    "refs/remotes/origin/feature",
		SaveStash:  true,
	})
	if err != nil || out.Kind != CheckoutOutcomeHeldByWorktree || out.WorktreePath != linkedPath {
		t.Fatalf("worktree conflict (parallel remote+stash) = %+v, err = %v, want %q", out, err, linkedPath)
	}

	// 9. In-progress operation blocks checkout with exact error message.
	mergeHead := filepath.Join(repo, ".git", "MERGE_HEAD")
	if err := os.WriteFile(mergeHead, []byte(featureSHA+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(mergeHead)
	if _, err := ExecuteCheckout(ctx, branchSvc, stashSvc, wtSvc, CheckoutRequest{
		TargetPath: repo,
		Target:     model.BranchInfo{Name: "remote-only", FullRef: "refs/heads/remote-only"},
		BaseRef:    "refs/heads/remote-only",
	}); err == nil || err.Error() != "Continue or abort the current operation first." {
		t.Fatalf("in-progress error = %v, want exact guard message", err)
	}
}

func initWorkflowRepoWithRemote(t *testing.T, runner *gitexec.Runner) (repo, remote string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remote = filepath.Join(base, "origin.git")
	repo = filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	workflowGit(t, runner, base, "init", "--bare", "--initial-branch=main", remote)
	workflowGit(t, runner, repo, "init", "--initial-branch=main")
	workflowGit(t, runner, repo, "config", "user.name", "Grove Test")
	workflowGit(t, runner, repo, "config", "user.email", "grove@example.com")
	workflowGit(t, runner, repo, "config", "core.autocrlf", "false")
	writeWorkflowFile(t, repo, "shared.txt", "initial\n")
	workflowGit(t, runner, repo, "add", "shared.txt")
	workflowGit(t, runner, repo, "commit", "-m", "initial commit")
	workflowGit(t, runner, repo, "remote", "add", "origin", remote)
	workflowGit(t, runner, repo, "push", "-u", "origin", "main")
	return repo, remote
}

func workflowGit(t *testing.T, runner *gitexec.Runner, dir string, args ...string) string {
	t.Helper()
	out, err := runner.Run(t.Context(), dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return out
}

func writeWorkflowFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
