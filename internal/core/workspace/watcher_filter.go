package workspace

import "strings"

// shouldNotifyGitRelPath filters recursive .git subtree change notifications
// (used by ReadDirectoryChangesW on Windows) to match the macOS kqueue policy:
// react to refs/heads, refs/remotes, refs/tags, refs/stash, worktrees, and
// top-level Git state files while ignoring refs/orca/*, objects/*, and *.lock.
func shouldNotifyGitRelPath(relPath string) bool {
	p := strings.TrimPrefix(strings.ReplaceAll(relPath, "\\", "/"), "/")
	if p == "" {
		return false
	}
	lower := strings.ToLower(p)
	if strings.HasSuffix(lower, ".lock") {
		return false
	}
	if strings.HasPrefix(lower, "objects/") ||
		strings.HasPrefix(lower, "refs/orca/") || lower == "refs/orca" ||
		strings.HasPrefix(lower, "logs/refs/orca/") || lower == "logs/refs/orca" ||
		strings.HasPrefix(lower, "lfs/") || lower == "lfs" ||
		strings.HasPrefix(lower, "hooks/") ||
		strings.HasPrefix(lower, "info/") ||
		strings.HasPrefix(lower, "modules/") {
		return false
	}
	if strings.HasPrefix(lower, "refs/heads/") ||
		strings.HasPrefix(lower, "refs/remotes/") ||
		strings.HasPrefix(lower, "refs/tags/") ||
		lower == "refs/stash" ||
		strings.HasPrefix(lower, "logs/refs/heads/") ||
		strings.HasPrefix(lower, "logs/refs/remotes/") ||
		strings.HasPrefix(lower, "logs/refs/tags/") ||
		lower == "logs/refs/stash" ||
		lower == "logs/head" ||
		strings.HasPrefix(lower, "worktrees/") ||
		strings.HasPrefix(lower, "rebase-merge/") ||
		strings.HasPrefix(lower, "rebase-apply/") {
		return true
	}
	if !strings.Contains(lower, "/") {
		switch lower {
		case "head", "index", "packed-refs", "fetch_head", "merge_head",
			"rebase_head", "cherry_pick_head", "revert_head", "orig_head", "shallow":
			return true
		}
	}
	return false
}
