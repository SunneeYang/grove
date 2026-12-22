package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"grove/internal/core/branch"
	"grove/internal/core/gitexec"
	"grove/internal/core/worktree"
)

func TestDiagnoseGitErrorCommonFailures(t *testing.T) {
	tests := []struct {
		name             string
		err              error
		wantKind         GitErrorKind
		wantPresentation GitErrorPresentation
		wantExpand       bool
		wantSummarySub   string
		wantHintSub      string
		wantActionKinds  []GitErrorActionKind
		wantBranch       string
		wantDest         string
	}{
		{
			name: "push rejected fetch first via porcelain stdout even without advice hints",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "push", "--porcelain", "--", "origin", "refs/heads/main:refs/heads/main"},
				Dir:      "/work/repo",
				ExitCode: 1,
				Stdout:   "To https://example.com/org/repo.git\n!\trefs/heads/main:refs/heads/main\t[rejected] (fetch first)\nDone\n",
				Stderr:   "error: failed to push some refs to 'https://example.com/org/repo.git'\n",
			},
			wantKind:         GitErrorPushRemoteAhead,
			wantPresentation: ErrorPresentationDialog,
			wantSummarySub:   "remote has newer commits",
			wantHintSub:      "Pull remote updates",
			wantActionKinds:  []GitErrorActionKind{ErrorActionPullRebase, ErrorActionPullMerge, ErrorActionFetch},
			wantBranch:       "main",
			wantDest:         "origin/main",
		},
		{
			name: "push rejected non-fast-forward via stderr hints",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "push", "--porcelain", "--", "origin", "refs/heads/dev:refs/heads/dev"},
				Dir:      "/work/repo",
				ExitCode: 1,
				Stderr:   "error: failed to push some refs to 'origin'\nhint: Updates were rejected because the tip of your current branch is behind\nhint: its remote counterpart.\n",
			},
			wantKind:         GitErrorPushRemoteAhead,
			wantPresentation: ErrorPresentationDialog,
			wantSummarySub:   "remote has newer commits",
			wantHintSub:      "Pull remote updates",
			wantActionKinds:  []GitErrorActionKind{ErrorActionPullRebase, ErrorActionPullMerge, ErrorActionFetch},
			wantBranch:       "dev",
			wantDest:         "origin/dev",
		},
		{
			name: "push tag already exists",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "push", "--porcelain", "--no-follow-tags", "--", "origin", "refs/tags/v1.0:refs/tags/v1.0"},
				Dir:      "/work/repo",
				ExitCode: 1,
				Stdout:   "To origin\n!\trefs/tags/v1.0:refs/tags/v1.0\t[rejected] (already exists)\nDone\n",
				Stderr:   "error: failed to push some refs to 'origin'\n",
			},
			wantKind:         GitErrorPushTagExists,
			wantPresentation: ErrorPresentationBanner,
			wantSummarySub:   "Tag already exists",
			wantHintSub:      "Fetch remotes",
			wantActionKinds:  []GitErrorActionKind{ErrorActionFetch},
		},
		{
			name: "push rejected by protected branch rule expands details",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "push", "--porcelain", "--", "origin", "refs/heads/main:refs/heads/main"},
				Dir:      "/work/repo",
				ExitCode: 1,
				Stdout:   "To origin\n!\trefs/heads/main:refs/heads/main\t[remote rejected] (pre-receive hook declined)\nDone\n",
				Stderr:   "remote: GitLab: You are not allowed to push code to protected branches on this project.\nerror: failed to push some refs to 'origin'\n",
			},
			wantKind:         GitErrorPushProtectedBranch,
			wantPresentation: ErrorPresentationBanner,
			wantExpand:       true,
			wantSummarySub:   "Remote rejected the push",
			wantHintSub:      "server output",
			wantActionKinds:  []GitErrorActionKind{ErrorActionNewBranch},
			wantBranch:       "main",
		},
		{
			name: "pull ff-only diverged",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "-c", "core.editor=true", "pull", "--ff-only"},
				Dir:      "/work/repo",
				ExitCode: 128,
				Stderr:   "hint: Diverging branches can't be fast-forwarded\nfatal: Not possible to fast-forward, aborting.\n",
			},
			wantKind:         GitErrorPullDiverged,
			wantPresentation: ErrorPresentationDialog,
			wantSummarySub:   "diverged",
			wantHintSub:      "Rebase or Merge",
			wantActionKinds:  []GitErrorActionKind{ErrorActionPullRebase, ErrorActionPullMerge, ErrorActionFetch},
		},
		{
			name: "upstream fast-forward merge diverged",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "merge", "--ff-only", "--no-overwrite-ignore", "--", "@{u}"},
				Dir:      "/work/repo",
				ExitCode: 128,
				Stderr:   "hint: Diverging branches can't be fast-forwarded\nfatal: Not possible to fast-forward, aborting.\n",
			},
			wantKind:         GitErrorPullDiverged,
			wantPresentation: ErrorPresentationDialog,
			wantSummarySub:   "diverged",
			wantHintSub:      "Rebase or Merge",
			wantActionKinds:  []GitErrorActionKind{ErrorActionPullRebase, ErrorActionPullMerge, ErrorActionFetch},
		},
		{
			name: "local branch fast-forward merge diverged does not offer pull recovery",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "merge", "--ff-only", "--no-overwrite-ignore", "--", "refs/heads/conflict"},
				Dir:      "/work/repo",
				ExitCode: 128,
				Stderr:   "hint: Diverging branches can't be fast-forwarded\nfatal: Not possible to fast-forward, aborting.\n",
			},
			wantKind:         GitErrorGeneric,
			wantPresentation: ErrorPresentationToast,
			wantSummarySub:   "Not possible to fast-forward",
			wantHintSub:      "Merge or Rebase",
		},
		{
			name: "no upstream tracking branch",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "pull", "--rebase"},
				Dir:      "/work/repo",
				ExitCode: 1,
				Stderr:   "There is no tracking information for the current branch.\n",
			},
			wantKind:         GitErrorNoUpstream,
			wantPresentation: ErrorPresentationDialog,
			wantSummarySub:   "no upstream",
			wantHintSub:      "Publish",
			wantActionKinds:  []GitErrorActionKind{ErrorActionPush, ErrorActionFetch},
		},
		{
			name:             "dirty working tree sentinel",
			err:              branch.ErrDirtyWorkingTree,
			wantKind:         GitErrorDirtyWorkingTree,
			wantPresentation: ErrorPresentationDialog,
			wantSummarySub:   "uncommitted changes",
			wantHintSub:      "Commit or stash",
			wantActionKinds:  []GitErrorActionKind{ErrorActionStash, ErrorActionViewConflicts},
		},
		{
			name: "dirty working tree during pull rebase",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "pull", "--rebase"},
				Dir:      "/work/repo",
				ExitCode: 128,
				Stderr:   "error: cannot pull with rebase: You have unstaged changes.\nerror: please commit or stash them.\n",
			},
			wantKind:         GitErrorDirtyWorkingTree,
			wantPresentation: ErrorPresentationDialog,
			wantSummarySub:   "uncommitted changes",
			wantHintSub:      "Commit or stash",
			wantActionKinds:  []GitErrorActionKind{ErrorActionStash, ErrorActionViewConflicts},
		},
		{
			name: "auth failed preserves specific git headline",
			err: fmt.Errorf("push failed: %w", &gitexec.GitError{
				Cmd:      []string{"git", "push", "origin", "main"},
				Dir:      "/work/repo",
				ExitCode: 128,
				Stderr:   "\nhint: Check the remote configuration.\nfatal: Could not read from remote repository.\n\nPlease make sure you have the correct access rights.\n",
			}),
			wantKind:         GitErrorAuthFailed,
			wantPresentation: ErrorPresentationDialog,
			wantSummarySub:   "Could not read from remote repository.",
			wantHintSub:      "Git & Auth",
			wantActionKinds:  []GitErrorActionKind{ErrorActionOpenGitAuth},
		},
		{
			name: "missing git author identity",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "commit", "-m", "init"},
				Dir:      "/work/repo",
				ExitCode: 128,
				Stderr:   "Author identity unknown\n\n*** Please tell me who you are.\n",
			},
			wantKind:         GitErrorIdentityMissing,
			wantPresentation: ErrorPresentationDialog,
			wantSummarySub:   "author name or email",
			wantHintSub:      "Git & Auth",
			wantActionKinds:  []GitErrorActionKind{ErrorActionOpenGitAuth},
		},
		{
			name: "remote DNS unreachable stays non-blocking toast",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "fetch", "--all"},
				Dir:      "/work/repo",
				ExitCode: 128,
				Stderr:   "fatal: unable to access 'https://git.internal/repo.git/': Could not resolve host: git.internal\n",
			},
			wantKind:         GitErrorRemoteUnreachable,
			wantPresentation: ErrorPresentationToast,
			wantSummarySub:   "Could not resolve host",
			wantHintSub:      "network",
		},
		{
			name: "index lock file",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "add", "--", "a.go"},
				Dir:      "/work/repo",
				ExitCode: 128,
				Stderr:   "fatal: Unable to create '/work/repo/.git/index.lock': File exists.\n\nAnother git process seems to be running in this repository.\n",
			},
			wantKind:         GitErrorIndexLocked,
			wantPresentation: ErrorPresentationBanner,
			wantSummarySub:   "locked by another Git process",
			wantHintSub:      "index.lock",
		},
		{
			name: "hook failed expands details inline",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "commit", "-m", "test"},
				Dir:      "/work/repo",
				ExitCode: 1,
				Stderr:   "husky - pre-commit hook exited with code 1 (error)\n",
			},
			wantKind:         GitErrorHookFailed,
			wantPresentation: ErrorPresentationBanner,
			wantExpand:       true,
			wantSummarySub:   "Git hook blocked",
			wantHintSub:      "hook output",
		},
		{
			name: "nothing to commit stdout-only",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "commit", "-m", "empty"},
				Dir:      "/work/repo",
				ExitCode: 1,
				Stdout:   "On branch main\nnothing to commit, working tree clean\n",
			},
			wantKind:         GitErrorNothingToCommit,
			wantPresentation: ErrorPresentationToast,
			wantSummarySub:   "Nothing staged",
			wantHintSub:      "Stage",
		},
		{
			name: "operation in progress",
			err: &gitexec.GitError{
				Cmd:      []string{"git", "merge", "feature"},
				Dir:      "/work/repo",
				ExitCode: 128,
				Stderr:   "fatal: You have not concluded your merge (MERGE_HEAD exists).\n",
			},
			wantKind:         GitErrorOperationInProgress,
			wantPresentation: ErrorPresentationBanner,
			wantSummarySub:   "already in progress",
			wantHintSub:      "resolve conflicts",
			wantActionKinds:  []GitErrorActionKind{ErrorActionViewConflicts},
		},
		{
			name:             "detached HEAD on push",
			err:              errors.New(`HEAD is not on a local branch: ""`),
			wantKind:         GitErrorDetachedHEAD,
			wantPresentation: ErrorPresentationBanner,
			wantSummarySub:   "detached HEAD",
			wantHintSub:      "local branch",
			wantActionKinds:  []GitErrorActionKind{ErrorActionNewBranch},
		},
		{
			name:             "branch not merged sentinel",
			err:              branch.ErrBranchNotMerged,
			wantKind:         GitErrorBranchNotMerged,
			wantPresentation: ErrorPresentationBanner,
			wantSummarySub:   "unmerged commits",
			wantHintSub:      "force delete",
		},
		{
			name:             "worktree dirty sentinel",
			err:              worktree.ErrWorktreeDirty,
			wantKind:         GitErrorWorktreeDirty,
			wantPresentation: ErrorPresentationBanner,
			wantSummarySub:   "Worktree has uncommitted changes",
			wantHintSub:      "removing it",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := DiagnoseGitError(tc.err)
			if got.Kind != tc.wantKind {
				t.Fatalf("Kind = %q, want %q (diag=%+v)", got.Kind, tc.wantKind, got)
			}
			if got.Presentation != tc.wantPresentation {
				t.Fatalf("Presentation = %q, want %q", got.Presentation, tc.wantPresentation)
			}
			if got.ExpandDetail != tc.wantExpand {
				t.Fatalf("ExpandDetail = %v, want %v", got.ExpandDetail, tc.wantExpand)
			}
			if tc.wantSummarySub != "" && !strings.Contains(strings.ToLower(got.Summary), strings.ToLower(tc.wantSummarySub)) {
				t.Fatalf("Summary = %q, want substring %q", got.Summary, tc.wantSummarySub)
			}
			if tc.wantHintSub != "" && !strings.Contains(strings.ToLower(got.Hint), strings.ToLower(tc.wantHintSub)) {
				t.Fatalf("Hint = %q, want substring %q", got.Hint, tc.wantHintSub)
			}
			var gotKinds []GitErrorActionKind
			for _, a := range got.Actions {
				gotKinds = append(gotKinds, a.Kind)
			}
			if !slices.Equal(gotKinds, tc.wantActionKinds) {
				t.Fatalf("Actions = %v, want %v", gotKinds, tc.wantActionKinds)
			}
			if tc.wantBranch != "" && got.TargetBranch != tc.wantBranch {
				t.Fatalf("TargetBranch = %q, want %q", got.TargetBranch, tc.wantBranch)
			}
			if tc.wantDest != "" && got.TargetDestination() != tc.wantDest {
				t.Fatalf("TargetDestination = %q, want %q", got.TargetDestination(), tc.wantDest)
			}
		})
	}
}

func TestDiagnoseGitErrorBranchAndUpstreamMismatch(t *testing.T) {
	err := &gitexec.GitError{
		Cmd:      []string{"git", "push", "--porcelain", "--no-follow-tags", "-u", "--", "origin", "refs/heads/release:refs/heads/release"},
		Dir:      "/work/repo",
		ExitCode: 1,
		Stdout:   "!\trefs/heads/release:refs/heads/release\t[rejected] (fetch first)\n",
		Stderr:   "error: failed to push some refs to 'origin'\n",
	}
	diag := DiagnoseGitError(err).ForBranchContext("feature/ui", "origin/feature/ui")
	if len(diag.Actions) != 1 || diag.Actions[0].Kind != ErrorActionFetch {
		t.Fatalf("non-current branch push actions = %+v, want [Fetch]", diag.Actions)
	}
	if !strings.Contains(diag.Hint, "'release'") {
		t.Fatalf("Hint = %q, want target branch name", diag.Hint)
	}

	// Same branch name, but upstream points to a different remote/ref -> Fetch only.
	mismatch := DiagnoseGitError(err).ForBranchContext("release", "upstream/main")
	if len(mismatch.Actions) != 1 || mismatch.Actions[0].Kind != ErrorActionFetch {
		t.Fatalf("upstream mismatch actions = %+v, want [Fetch]", mismatch.Actions)
	}
	if !strings.Contains(mismatch.Hint, "upstream/main") {
		t.Fatalf("Hint = %q, want upstream mismatch explanation", mismatch.Hint)
	}
}
