package app

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"grove/internal/core/branch"
	"grove/internal/core/gitexec"
	"grove/internal/core/worktree"
)

type GitErrorKind string

const (
	GitErrorGeneric             GitErrorKind = ""
	GitErrorPushRemoteAhead     GitErrorKind = "push_remote_ahead"
	GitErrorPushTagExists       GitErrorKind = "push_tag_exists"
	GitErrorPushProtectedBranch GitErrorKind = "push_protected_branch"
	GitErrorPullDiverged        GitErrorKind = "pull_diverged"
	GitErrorNoUpstream          GitErrorKind = "no_upstream"
	GitErrorDirtyWorkingTree    GitErrorKind = "dirty_working_tree"
	GitErrorMergeConflict       GitErrorKind = "merge_conflict"
	GitErrorOperationInProgress GitErrorKind = "operation_in_progress"
	GitErrorAuthFailed          GitErrorKind = "auth_failed"
	GitErrorIdentityMissing     GitErrorKind = "identity_missing"
	GitErrorRemoteUnreachable   GitErrorKind = "remote_unreachable"
	GitErrorDetachedHEAD        GitErrorKind = "detached_head"
	GitErrorIndexLocked         GitErrorKind = "index_locked"
	GitErrorHookFailed          GitErrorKind = "hook_failed"
	GitErrorNothingToCommit     GitErrorKind = "nothing_to_commit"
	GitErrorLFSMissing          GitErrorKind = "lfs_missing"
	GitErrorBranchNotMerged     GitErrorKind = "branch_not_merged"
	GitErrorWorktreeDirty       GitErrorKind = "worktree_dirty"
)

type GitErrorPresentation string

const (
	ErrorPresentationToast  GitErrorPresentation = "toast"
	ErrorPresentationBanner GitErrorPresentation = "banner"
	ErrorPresentationDialog GitErrorPresentation = "dialog"
)

type GitErrorActionKind string

const (
	ErrorActionPull          GitErrorActionKind = "pull"
	ErrorActionPullRebase    GitErrorActionKind = "pull_rebase"
	ErrorActionPullMerge     GitErrorActionKind = "pull_merge"
	ErrorActionFetch         GitErrorActionKind = "fetch"
	ErrorActionStash         GitErrorActionKind = "stash"
	ErrorActionOpenGitAuth   GitErrorActionKind = "open_git_auth"
	ErrorActionViewConflicts GitErrorActionKind = "view_conflicts"
	ErrorActionOpenLFS       GitErrorActionKind = "open_lfs"
	ErrorActionNewBranch     GitErrorActionKind = "new_branch"
	ErrorActionPush          GitErrorActionKind = "push"
)

type GitErrorAction struct {
	Kind        GitErrorActionKind `json:"kind"`
	Label       string             `json:"label"`
	Description string             `json:"description,omitempty"`
	CommandHint string             `json:"commandHint,omitempty"`
	Secondary   bool               `json:"secondary,omitempty"`
}

type GitErrorDiagnosis struct {
	Kind            GitErrorKind         `json:"kind,omitempty"`
	Presentation    GitErrorPresentation `json:"presentation,omitempty"`
	Severity        string               `json:"severity,omitempty"` // "warn" or "danger"
	ExpandDetail    bool                 `json:"expandDetail,omitempty"`
	Summary         string               `json:"summary"`
	Hint            string               `json:"hint,omitempty"`
	Detail          string               `json:"detail,omitempty"`
	TargetBranch    string               `json:"targetBranch,omitempty"`
	TargetRemote    string               `json:"targetRemote,omitempty"`
	TargetRemoteRef string               `json:"targetRemoteRef,omitempty"`
	Actions         []GitErrorAction     `json:"actions,omitempty"`
}

// TargetDestination returns the formatted remote target (e.g. "origin/main") when known.
func (d GitErrorDiagnosis) TargetDestination() string {
	remote := cmp.Or(d.TargetRemote, "origin")
	ref := cmp.Or(d.TargetRemoteRef, d.TargetBranch)
	if ref == "" {
		return ""
	}
	return remote + "/" + ref
}

// ForCurrentBranch adjusts push-rejection actions when a non-current branch was pushed.
func (d GitErrorDiagnosis) ForCurrentBranch(currentBranch string) GitErrorDiagnosis {
	return d.ForBranchContext(currentBranch, "")
}

// ForBranchContext validates pushed branch & upstream tracking target so Pull actions
// are only offered when pulling the active checkout will actually reconcile the pushed ref.
func (d GitErrorDiagnosis) ForBranchContext(currentBranch, upstream string) GitErrorDiagnosis {
	if d.Kind != GitErrorPushRemoteAhead {
		return d
	}
	if d.TargetBranch != "" && currentBranch != "" && d.TargetBranch != currentBranch {
		d.Hint = fmt.Sprintf("You pushed '%s' while '%s' is checked out. Fetch remotes, then switch to '%s' to pull before pushing again.", d.TargetBranch, currentBranch, d.TargetBranch)
		d.Actions = []GitErrorAction{{
			Kind:        ErrorActionFetch,
			Label:       "Fetch Remotes",
			Description: "Download remote refs without modifying your checked-out branch.",
			CommandHint: "git fetch --all",
		}}
		return d
	}
	if upstream != "" && d.TargetRemote != "" {
		dest := d.TargetDestination()
		if dest != "" && dest != upstream {
			d.Hint = fmt.Sprintf("Pushed target '%s' differs from upstream '%s'. Fetch remotes and inspect before integrating.", dest, upstream)
			d.Actions = []GitErrorAction{{
				Kind:        ErrorActionFetch,
				Label:       "Fetch Remotes",
				Description: "Download remote refs without integrating an unrelated upstream.",
				CommandHint: "git fetch --all",
			}}
			return d
		}
	}
	return d
}

// DiagnoseGitError formats an error and classifies common Git failures into a
// human-readable summary, presentation tier, next-step hint, and safe follow-up actions.
func DiagnoseGitError(err error) GitErrorDiagnosis {
	if err == nil {
		return GitErrorDiagnosis{}
	}

	message := err.Error()
	headline := message
	var detail string
	var subcmd string
	var subArgs []string
	var targetBranch, targetRemote, targetRemoteRef string
	var combinedParts []string

	var gitErr *gitexec.GitError
	if errors.As(err, &gitErr) && gitErr != nil {
		subcmd, subArgs = gitSubcommandArgs(gitErr.Cmd)
		if subcmd == "push" {
			targetBranch, targetRemote, targetRemoteRef = pushedTargetFromGitError(gitErr)
		}
		detail = formatGitErrorDetail(gitErr, message)
		switch {
		case strings.TrimSpace(gitErr.Stderr) != "":
			headline = gitErr.Stderr
		case strings.TrimSpace(gitErr.Stdout) != "":
			headline = gitErr.Stdout
		default:
			if cause := gitErr.Unwrap(); cause != nil {
				headline = cause.Error()
			} else {
				headline = fmt.Sprintf("Git exited with status %d.", gitErr.ExitCode)
			}
		}
		if gitErr.Stderr != "" {
			combinedParts = append(combinedParts, gitErr.Stderr)
		}
		if gitErr.Stdout != "" {
			combinedParts = append(combinedParts, gitErr.Stdout)
		}
	} else if strings.ContainsAny(message, "\r\n") {
		detail = message
	}
	combinedParts = append(combinedParts, message)
	lower := strings.ToLower(strings.Join(combinedParts, "\n"))

	rawSummary, rawHint := extractGitHeadlineAndHint(headline)
	diag := GitErrorDiagnosis{
		Presentation:    ErrorPresentationToast,
		Severity:        "danger",
		Summary:         truncateRunes(rawSummary, 120),
		Hint:            rawHint,
		Detail:          detail,
		TargetBranch:    targetBranch,
		TargetRemote:    targetRemote,
		TargetRemoteRef: targetRemoteRef,
	}
	if diag.Detail == "" && len([]rune(rawSummary)) > 120 {
		diag.Detail = message
	}

	classifyGitError(err, subcmd, subArgs, lower, rawSummary, &diag)
	if diag.Detail == "" && diag.Summary != message {
		diag.Detail = message
	}
	return diag
}

func pullStrategyActions() []GitErrorAction {
	return []GitErrorAction{
		{
			Kind:        ErrorActionPullRebase,
			Label:       "Pull (Rebase)",
			Description: "Replay your local commits on top of the remote branch. Commit IDs may change.",
			CommandHint: "--rebase --autostash",
		},
		{
			Kind:        ErrorActionPullMerge,
			Label:       "Pull (Merge)",
			Description: "Keep existing local commits unchanged. Adds a merge commit if histories diverged.",
			CommandHint: "--no-rebase",
		},
		{
			Kind:        ErrorActionFetch,
			Label:       "Fetch only",
			Description: "Update remote tracking refs without changing your current branch or working tree.",
			CommandHint: "git fetch",
			Secondary:   true,
		},
	}
}

func classifyGitError(err error, subcmd string, subArgs []string, lower, rawSummary string, d *GitErrorDiagnosis) {
	isPush := subcmd == "push" || containsAny(lower, "failed to push some refs", "[rejected]", "[remote rejected]")

	// 1. Typed sentinels take highest precedence.
	switch {
	case errors.Is(err, branch.ErrBranchNotMerged):
		d.Kind = GitErrorBranchNotMerged
		d.Presentation = ErrorPresentationBanner
		d.Severity = "danger"
		d.Summary = "Branch has unmerged commits."
		d.Hint = "Merge the branch first, or confirm force delete to discard those commits."
		return
	case errors.Is(err, worktree.ErrWorktreeDirty):
		d.Kind = GitErrorWorktreeDirty
		d.Presentation = ErrorPresentationBanner
		d.Severity = "danger"
		d.Summary = "Worktree has uncommitted changes."
		d.Hint = "Commit, stash, or discard changes in that worktree before removing it."
		return
	case errors.Is(err, branch.ErrDirtyWorkingTree):
		d.Kind = GitErrorDirtyWorkingTree
		d.Presentation = ErrorPresentationDialog
		d.Severity = "warn"
		d.Summary = "Local uncommitted changes block this operation."
		d.Hint = "Commit or stash your changes, then try again."
		d.Actions = []GitErrorAction{
			{
				Kind:        ErrorActionStash,
				Label:       "Save Stash…",
				Description: "Temporarily shelter local changes in a stash so the working tree is clean.",
				CommandHint: "git stash push",
			},
			{
				Kind:        ErrorActionViewConflicts,
				Label:       "View Changes",
				Description: "Review, stage, commit, or discard modified files before retrying.",
				Secondary:   true,
			},
		}
		return
	}

	// 2. Push rejections (works even with advice.pushUpdateRejected=false via --porcelain stdout).
	if isPush {
		if containsAny(lower, "(already exists)") && containsAny(lower, "refs/tags/", "tag already exists") ||
			containsAny(lower, "tag already exists in the remote") {
			d.Kind = GitErrorPushTagExists
			d.Presentation = ErrorPresentationBanner
			d.Severity = "warn"
			d.Summary = "Tag already exists on remote."
			d.Hint = "Fetch remotes to sync tags, or delete the remote tag before pushing again."
			d.Actions = []GitErrorAction{{
				Kind:        ErrorActionFetch,
				Label:       "Fetch",
				Description: "Sync remote tags into your local repository.",
			}}
			return
		}
		if containsAny(lower,
			"(fetch first)",
			"(non-fast-forward)",
			"(stale info)",
			"updates were rejected because the remote contains work",
			"updates were rejected because the tip of your current branch is behind",
			"updates were rejected because a pushed branch tip is behind",
			"non-fast-forward updates were rejected",
		) || (strings.Contains(lower, "cannot lock ref") && strings.Contains(lower, "but expected")) {
			d.Kind = GitErrorPushRemoteAhead
			d.Presentation = ErrorPresentationDialog
			d.Severity = "warn"
			d.Summary = "Push rejected: remote has newer commits."
			d.Hint = "Pull remote updates first, then review before pushing again."
			d.Actions = pullStrategyActions()
			return
		}
		if containsAny(lower,
			"[remote rejected]",
			"protected branch",
			"pre-receive hook declined",
			"not allowed to push",
			"cannot force-push",
		) {
			d.Kind = GitErrorPushProtectedBranch
			d.Presentation = ErrorPresentationBanner
			d.Severity = "danger"
			d.ExpandDetail = true
			d.Summary = "Remote rejected the push (branch rule or server hook)."
			d.Hint = "Inspect the server output below, or create a new branch and open a merge request."
			d.Actions = []GitErrorAction{{
				Kind:        ErrorActionNewBranch,
				Label:       "New Branch…",
				Description: "Create a branch from HEAD so you can push and open a merge request.",
			}}
			return
		}
	}

	// 3. Repository lock file.
	if strings.Contains(lower, "index.lock") ||
		strings.Contains(lower, "another git process seems to be running") ||
		(strings.Contains(lower, "unable to create") && strings.Contains(lower, ".lock': file exists")) {
		d.Kind = GitErrorIndexLocked
		d.Presentation = ErrorPresentationBanner
		d.Severity = "danger"
		d.Summary = "Repository is locked by another Git process."
		d.Hint = "Wait for other Git tools to finish. If none are running, remove the stale .git/index.lock file."
		return
	}

	// 4. Missing Git user.name / user.email.
	if containsAny(lower,
		"author identity unknown",
		"please tell me who you are",
		"unable to auto-detect email address",
		"empty ident name",
	) {
		d.Kind = GitErrorIdentityMissing
		d.Presentation = ErrorPresentationDialog
		d.Severity = "warn"
		d.Summary = "Git author name or email is not configured."
		d.Hint = "Set your Git name and email in Git & Auth, then commit again."
		d.Actions = []GitErrorAction{{
			Kind:        ErrorActionOpenGitAuth,
			Label:       "Open Git & Auth…",
			Description: "Configure global user.name and user.email without losing your commit draft.",
		}}
		return
	}

	// 5. Diverged branches blocking fast-forward pull/merge.
	if containsAny(lower,
		"not possible to fast-forward",
		"diverging branches can't be fast-forwarded",
		"need to specify how to reconcile divergent branches",
		"branches diverged",
	) {
		if !isPullDivergedCommand(subcmd, subArgs) {
			d.Hint = "If the branches have diverged, use Merge or Rebase."
			return
		}
		d.Kind = GitErrorPullDiverged
		d.Presentation = ErrorPresentationDialog
		d.Severity = "warn"
		if !strings.EqualFold(strings.TrimSpace(rawSummary), "Branches diverged.") {
			d.Summary = "Branches have diverged and cannot fast-forward."
		}
		d.Hint = "Choose Rebase or Merge to combine local and remote commits."
		d.Actions = pullStrategyActions()
		return
	}

	// 6. Missing upstream tracking branch.
	if containsAny(lower,
		"no tracking information for the current branch",
		"no upstream configured for branch",
		"has no upstream branch",
		"fatal: no upstream",
	) {
		d.Kind = GitErrorNoUpstream
		d.Presentation = ErrorPresentationDialog
		d.Severity = "warn"
		d.Summary = "Current branch has no upstream tracking branch."
		d.Hint = "Publish the branch to set an upstream, or fetch remotes first."
		d.Actions = []GitErrorAction{
			{
				Kind:        ErrorActionPush,
				Label:       "Push Branch",
				Description: "Publish this branch to origin and set it as upstream (-u).",
				CommandHint: "git push -u origin",
			},
			{
				Kind:        ErrorActionFetch,
				Label:       "Fetch only",
				Description: "Refresh remote tracking branches without pushing local commits.",
				CommandHint: "git fetch",
				Secondary:   true,
			},
		}
		return
	}

	// 7. Existing in-progress merge / rebase / cherry-pick.
	if containsAny(lower,
		"you have not concluded your merge",
		"merge_head exists",
		"you are in the middle of a rebase",
		"rebase-merge",
		"rebase-apply",
		"cherry-pick is already in progress",
		"continue or abort the current operation",
		"resolve existing conflicts first",
		"exiting because of an unresolved conflict",
		"not possible because you have unmerged files",
	) {
		d.Kind = GitErrorOperationInProgress
		d.Presentation = ErrorPresentationBanner
		d.Severity = "warn"
		d.Summary = "Another Git operation is already in progress."
		d.Hint = "Open Local Changes to resolve conflicts and continue, or abort the operation first."
		d.Actions = []GitErrorAction{{
			Kind:        ErrorActionViewConflicts,
			Label:       "View Conflicts",
			Description: "Jump to Local Changes to resolve files or abort the active operation.",
		}}
		return
	}

	// 8. Merge / rebase / cherry-pick conflict.
	if containsAny(lower,
		"merge conflict in",
		"automatic merge failed",
		"fix conflicts and then commit",
		"resolve all conflicts manually",
		"unresolved conflict",
	) || (strings.Contains(lower, "could not apply") && strings.Contains(lower, "conflict")) {
		d.Kind = GitErrorMergeConflict
		d.Presentation = ErrorPresentationBanner
		d.Severity = "warn"
		d.Summary = "Merge conflicts need to be resolved."
		d.Hint = "Open Local Changes to resolve each conflicted file, then continue."
		d.Actions = []GitErrorAction{{
			Kind:        ErrorActionViewConflicts,
			Label:       "View Conflicts",
			Description: "Switch to Local Changes and inspect conflicted files.",
		}}
		return
	}

	// 9. Local dirty working tree blocking pull / rebase / merge / checkout.
	if containsAny(lower,
		"would be overwritten by merge",
		"would be overwritten by checkout",
		"would be removed by merge",
		"would be removed by checkout",
		"cannot pull with rebase: you have unstaged changes",
		"cannot pull with rebase: your index contains uncommitted changes",
		"cannot rebase: you have unstaged changes",
		"cannot rebase: your index contains uncommitted changes",
		"please commit or stash them",
		"please commit or stash your changes",
		"local changes would be overwritten",
		"working tree must be clean",
	) {
		d.Kind = GitErrorDirtyWorkingTree
		d.Presentation = ErrorPresentationDialog
		d.Severity = "warn"
		d.Summary = "Local uncommitted changes block this operation."
		d.Hint = "Commit or stash your changes, then try again."
		d.Actions = []GitErrorAction{
			{
				Kind:        ErrorActionStash,
				Label:       "Save Stash…",
				Description: "Save local changes to a stash so this operation can run safely.",
				CommandHint: "git stash push",
			},
			{
				Kind:        ErrorActionViewConflicts,
				Label:       "View Changes",
				Description: "Review, commit, or discard uncommitted files first.",
				Secondary:   true,
			},
		}
		return
	}

	// 10. Detached HEAD.
	if containsAny(lower,
		"head is not on a local branch",
		"you are not currently on a branch",
	) {
		d.Kind = GitErrorDetachedHEAD
		d.Presentation = ErrorPresentationBanner
		d.Severity = "warn"
		d.Summary = "Repository is in detached HEAD state."
		d.Hint = "Create or switch to a local branch before pushing or pulling."
		d.Actions = []GitErrorAction{{
			Kind:        ErrorActionNewBranch,
			Label:       "New Branch…",
			Description: "Create a local branch at HEAD to keep and push your commits.",
		}}
		return
	}

	// 11. Git LFS error.
	if strings.Contains(lower, "smudge filter lfs failed") ||
		(strings.Contains(lower, "git-lfs") && containsAny(lower, "not found", "not installed", "error downloading object", "filter 'lfs' failed", "is not a git command")) {
		d.Kind = GitErrorLFSMissing
		d.Presentation = ErrorPresentationBanner
		d.Severity = "danger"
		d.Summary = "Git LFS failed or is not installed."
		d.Hint = "Open Git LFS to check installation status or pull LFS objects."
		d.Actions = []GitErrorAction{{
			Kind:        ErrorActionOpenLFS,
			Label:       "Open Git LFS",
			Description: "Inspect LFS status, install hooks, or pull missing pointers.",
		}}
		return
	}

	// 12. Local Git hook blocked commit or push.
	if containsAny(lower,
		"pre-commit hook",
		"commit-msg hook",
		"pre-push hook",
		"prepare-commit-msg hook",
		"husky -",
	) || ((subcmd == "commit" || subcmd == "push") && strings.Contains(lower, "hook") && containsAny(lower, "failed", "declined", "blocked", "rejected")) {
		d.Kind = GitErrorHookFailed
		d.Presentation = ErrorPresentationBanner
		d.Severity = "danger"
		d.ExpandDetail = true
		d.Summary = "Git hook blocked the operation."
		d.Hint = "Inspect the hook output below, fix the reported issue, and retry."
		return
	}

	// 13. Nothing staged to commit.
	if containsAny(lower,
		"nothing to commit",
		"nothing added to commit",
		"no changes added to commit",
	) {
		d.Kind = GitErrorNothingToCommit
		d.Presentation = ErrorPresentationToast
		d.Severity = "warn"
		d.Summary = "Nothing staged to commit."
		d.Hint = "Stage one or more modified files before committing."
		return
	}

	// 14. Missing / unreachable remote repository (check before broad auth fallback).
	if containsAny(lower,
		"repository not found",
		"does not appear to be a git repository",
	) {
		d.Kind = GitErrorRemoteUnreachable
		d.Presentation = ErrorPresentationBanner
		d.Severity = "danger"
		d.Hint = "Verify the remote URL and your repository access permissions in Git & Auth."
		d.Actions = []GitErrorAction{{
			Kind:        ErrorActionOpenGitAuth,
			Label:       "Open Git & Auth…",
			Description: "Review HTTPS credentials, SSH keys, or repository access.",
		}}
		return
	}
	if containsAny(lower,
		"could not resolve host",
		"failed to connect to",
		"connection refused",
		"connection timed out",
		"operation timed out",
		"network is unreachable",
		"ssl certificate problem",
	) || (strings.Contains(lower, "unable to access") && !containsAny(lower, "401", "403", "authentication", "permission denied")) {
		d.Kind = GitErrorRemoteUnreachable
		d.Presentation = ErrorPresentationToast
		d.Severity = "danger"
		d.Hint = "Check your network, VPN/proxy, or remote URL and try again."
		return
	}

	// 15. Authentication / permission errors.
	if containsAny(lower,
		"authentication failed",
		"could not read username",
		"could not read password",
		"terminal prompts disabled",
		"permission denied (publickey",
		"host key verification failed",
		"invalid username or password",
		"invalid username or token",
		"returned error: 401",
		"returned error: 403",
		"http basic: access denied",
		"could not read from remote repository",
	) {
		d.Kind = GitErrorAuthFailed
		d.Presentation = ErrorPresentationDialog
		d.Severity = "danger"
		d.Hint = "Check HTTPS credentials, SSH keys, or repository access permissions in Git & Auth."
		d.Actions = []GitErrorAction{{
			Kind:        ErrorActionOpenGitAuth,
			Label:       "Open Git & Auth…",
			Description: "Inspect stored HTTPS credentials and SSH keys, then retry.",
		}}
		return
	}

	// 16. String fallbacks for branch/worktree checks.
	if strings.Contains(lower, "is not fully merged") {
		d.Kind = GitErrorBranchNotMerged
		d.Presentation = ErrorPresentationBanner
		d.Severity = "danger"
		d.Summary = "Branch has unmerged commits."
		d.Hint = "Merge the branch first, or confirm force delete to discard those commits."
		return
	}
	if strings.Contains(lower, "contains modified or untracked files") {
		d.Kind = GitErrorWorktreeDirty
		d.Presentation = ErrorPresentationBanner
		d.Severity = "danger"
		d.Summary = "Worktree has uncommitted changes."
		d.Hint = "Commit, stash, or discard changes in that worktree before removing it."
		return
	}
}

func formatGitErrorDetail(gitErr *gitexec.GitError, fullMessage string) string {
	args := slices.Clone(gitErr.Cmd)
	for i, arg := range args {
		if arg == "" || strings.ContainsAny(arg, "'\"\\") || strings.ContainsFunc(arg, unicode.IsSpace) {
			args[i] = strconv.Quote(arg)
		}
	}
	detail := strings.Join(args, " ") + "\nWorking directory: " + gitErr.Dir
	hasStderr := strings.TrimSpace(gitErr.Stderr) != ""
	hasStdout := strings.TrimSpace(gitErr.Stdout) != ""
	if hasStderr {
		detail += "\n\n" + gitErr.Stderr
	}
	if hasStdout && (!hasStderr || !strings.Contains(gitErr.Stderr, strings.TrimSpace(gitErr.Stdout))) {
		detail += "\n\n" + gitErr.Stdout
	}
	if !hasStderr && !hasStdout {
		var fallback string
		if cause := gitErr.Unwrap(); cause != nil {
			fallback = cause.Error()
		} else {
			fallback = fmt.Sprintf("Git exited with status %d.", gitErr.ExitCode)
		}
		detail += "\n\n" + fallback
	}
	if start, end, ok := strings.Cut(fullMessage, gitErr.Error()); ok {
		for _, note := range []string{strings.TrimSuffix(strings.TrimSpace(start), ":"), strings.TrimSpace(end)} {
			if note != "" {
				detail += "\n\n" + note
			}
		}
	}
	return detail
}

func extractGitHeadlineAndHint(headline string) (summary, hint string) {
	var firstLine string
	for line := range strings.SplitSeq(strings.ReplaceAll(headline, "\r", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "git ") {
			if _, rest, ok := strings.Cut(line, " failed:"); ok {
				line = strings.TrimSpace(rest)
			}
		}
		if text, ok := strings.CutPrefix(line, "hint:"); ok {
			if hint == "" {
				hint = strings.TrimSpace(text)
			}
			continue
		}
		cleaned := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(line, "fatal:"), "error:"))
		if cleaned == "" {
			continue
		}
		if firstLine == "" {
			firstLine = cleaned
		}
		// Skip bare "To <remote>" header when a more informative error line follows.
		if strings.HasPrefix(line, "To ") {
			continue
		}
		summary = cleaned
		break
	}
	if summary == "" {
		summary = cmp.Or(firstLine, hint, "Operation failed.")
	}
	return summary, hint
}

func gitSubcommandArgs(cmd []string) (string, []string) {
	for i := 1; i < len(cmd); i++ {
		arg := cmd[i]
		if arg == "--" {
			return "", nil
		}
		if strings.HasPrefix(arg, "-") {
			switch arg {
			case "-c", "-C", "--git-dir", "--work-tree", "--namespace", "--config-env":
				i++
			}
			continue
		}
		return arg, cmd[i+1:]
	}
	return "", nil
}

func isPullDivergedCommand(subcmd string, args []string) bool {
	switch subcmd {
	case "", "pull":
		return true
	case "merge":
		afterDash := false
		for _, arg := range args {
			if !afterDash {
				if arg == "--" {
					afterDash = true
					continue
				}
				if strings.HasPrefix(arg, "-") {
					continue
				}
			}
			return strings.EqualFold(arg, "@{u}") || strings.EqualFold(arg, "@{upstream}")
		}
	}
	return false
}

func pushedTargetFromGitError(gitErr *gitexec.GitError) (localBranch, remote, remoteBranch string) {
	if gitErr == nil {
		return "", "", ""
	}
	for line := range strings.SplitSeq(gitErr.Stdout, "\n") {
		if !strings.HasPrefix(line, "!\t") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 2 {
			continue
		}
		src, dst, _ := strings.Cut(fields[1], ":")
		if b, ok := strings.CutPrefix(src, "refs/heads/"); ok && b != "" {
			localBranch = b
		}
		if b, ok := strings.CutPrefix(dst, "refs/heads/"); ok && b != "" {
			remoteBranch = b
		}
		break
	}
	seenPush := false
	afterDash := false
	pos := 0
	for i := 1; i < len(gitErr.Cmd); i++ {
		arg := gitErr.Cmd[i]
		if !seenPush {
			if arg == "push" {
				seenPush = true
			}
			continue
		}
		if !afterDash {
			if arg == "--" {
				afterDash = true
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
		}
		pos++
		if pos == 1 {
			remote = arg
			continue
		}
		src, dst, _ := strings.Cut(arg, ":")
		if localBranch == "" {
			if b, ok := strings.CutPrefix(src, "refs/heads/"); ok && b != "" {
				localBranch = b
			}
		}
		if remoteBranch == "" {
			if b, ok := strings.CutPrefix(dst, "refs/heads/"); ok && b != "" {
				remoteBranch = b
			}
		}
	}
	return localBranch, remote, remoteBranch
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func truncateRunes(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return strings.TrimSpace(string(runes[:maxLen-1])) + "…"
}
