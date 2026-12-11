package app

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"grove/internal/core/branch"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

func TestDeleteBranchWithRemoteGuards(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	if _, err := DeleteBranchWithRemote(ctx, nil, DeleteBranchOptions{
		Branch: model.BranchInfo{Name: "origin/feat", FullRef: "refs/remotes/origin/feat", IsRemote: true},
	}); err == nil {
		t.Fatal("expected error when deleting remote branch directly")
	}

	if _, err := DeleteBranchWithRemote(ctx, nil, DeleteBranchOptions{
		Branch: model.BranchInfo{Name: "main", FullRef: "refs/heads/main", IsCurrent: true},
	}); err == nil {
		t.Fatal("expected error when deleting current branch")
	}

	if _, err := DeleteBranchWithRemote(ctx, nil, DeleteBranchOptions{}); err == nil {
		t.Fatal("expected error when branch name is empty")
	}
}

func TestDeleteBranchWithRemoteExecution(t *testing.T) {
	t.Parallel()
	runner := gitexec.NewRunner(2)
	branchSvc := branch.NewService(runner, nil)
	ctx := t.Context()

	repo, remote := initWorkflowRepoWithRemote(t, runner)

	// 1. Local-only deletion.
	workflowGit(t, runner, repo, "branch", "local-only")
	res, err := DeleteBranchWithRemote(ctx, branchSvc, DeleteBranchOptions{
		TargetPath: repo,
		Branch:     model.BranchInfo{Name: "local-only", FullRef: "refs/heads/local-only"},
	})
	if err != nil || !res.DeletedLocal || res.RemoteRef != "" || res.RemoteErr != nil {
		t.Fatalf("local-only delete = %+v, err = %v", res, err)
	}

	// 2. Unmerged branch refuses without Force and succeeds with Force + DeleteRemote.
	workflowGit(t, runner, repo, "switch", "-c", "feat/unmerged")
	writeWorkflowFile(t, repo, "unmerged.txt", "wip\n")
	workflowGit(t, runner, repo, "add", "unmerged.txt")
	workflowGit(t, runner, repo, "commit", "-m", "pushed work")
	workflowGit(t, runner, repo, "push", "-u", "origin", "feat/unmerged")
	// Add a local commit ahead of upstream so git branch -d treats it as unmerged.
	writeWorkflowFile(t, repo, "unmerged.txt", "wip 2\n")
	workflowGit(t, runner, repo, "add", "unmerged.txt")
	workflowGit(t, runner, repo, "commit", "-m", "unmerged local work")
	workflowGit(t, runner, repo, "switch", "main")

	branches, err := branchSvc.ListBranches(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	var unmerged model.BranchInfo
	for _, b := range branches {
		if !b.IsRemote && b.Name == "feat/unmerged" {
			unmerged = b
			break
		}
	}

	res, err = DeleteBranchWithRemote(ctx, branchSvc, DeleteBranchOptions{
		TargetPath:   repo,
		Branch:       unmerged,
		Branches:     branches,
		DeleteRemote: true,
	})
	if !errors.Is(err, branch.ErrBranchNotMerged) || res.DeletedLocal {
		t.Fatalf("unmerged delete without force = %+v, err = %v, want ErrBranchNotMerged", res, err)
	}

	res, err = DeleteBranchWithRemote(ctx, branchSvc, DeleteBranchOptions{
		TargetPath:   repo,
		Branch:       unmerged,
		Branches:     branches,
		Force:        true,
		DeleteRemote: true,
	})
	if err != nil || !res.DeletedLocal || res.RemoteRef != "refs/remotes/origin/feat/unmerged" || res.RemoteErr != nil {
		t.Fatalf("force delete local+remote = %+v, err = %v", res, err)
	}
	if got := strings.TrimSpace(workflowGit(t, runner, remote, "for-each-ref", "--format=%(refname:short)", "refs/heads/feat/unmerged")); got != "" {
		t.Fatalf("remote branch survived delete: %q", got)
	}

	// 3. Partial failure: local delete succeeds, remote delete fails -> returns DeletedLocal=true + RemoteErr != nil + err == nil.
	workflowGit(t, runner, repo, "switch", "-c", "feat/offline")
	workflowGit(t, runner, repo, "push", "-u", "origin", "feat/offline")
	workflowGit(t, runner, repo, "switch", "main")
	branches, err = branchSvc.ListBranches(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	var offline model.BranchInfo
	for _, b := range branches {
		if !b.IsRemote && b.Name == "feat/offline" {
			offline = b
			break
		}
	}
	// Break remote URL so git push fails while local branch deletion succeeds.
	missingRemote := filepath.Join(t.TempDir(), "missing.git")
	workflowGit(t, runner, repo, "remote", "set-url", "origin", missingRemote)

	res, err = DeleteBranchWithRemote(ctx, branchSvc, DeleteBranchOptions{
		TargetPath:   repo,
		Branch:       offline,
		Branches:     branches,
		DeleteRemote: true,
	})
	if err != nil {
		t.Fatalf("partial remote failure returned top-level err = %v, want nil with RemoteErr", err)
	}
	if !res.DeletedLocal || res.RemoteRef != "refs/remotes/origin/feat/offline" || res.RemoteErr == nil {
		t.Fatalf("partial remote failure result = %+v, want DeletedLocal=true and non-nil RemoteErr", res)
	}
}

func TestValidateGitFlowInit(t *testing.T) {
	t.Parallel()
	if err := ValidateGitFlowInit(" main ", " develop "); err != nil {
		t.Fatalf("valid gitflow init returned error: %v", err)
	}
	for _, tc := range []struct {
		name, prod, dev string
	}{
		{"empty prod", "", "develop"},
		{"whitespace prod", "   ", "develop"},
		{"empty dev", "main", ""},
		{"whitespace dev", "main", "\t"},
		{"equal names", "main", "main"},
		{"equal after trim", " main ", "main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateGitFlowInit(tc.prod, tc.dev); err == nil {
				t.Fatalf("ValidateGitFlowInit(%q, %q) = nil, want error", tc.prod, tc.dev)
			}
		})
	}
}

func TestFormatCommitMessage(t *testing.T) {
	t.Parallel()
	if got := FormatCommitMessage("Fix crash", ""); got != "Fix crash" {
		t.Fatalf("subject only = %q", got)
	}
	if got := FormatCommitMessage("Fix crash", "Line 1\n\nLine 2"); got != "Fix crash\n\nLine 1\n\nLine 2" {
		t.Fatalf("subject + body = %q", got)
	}
}
