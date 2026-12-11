package main

import (
	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/core/model"
)

type historyPage = app.HistoryPage
type worktreeSnapshot = app.WorktreeSnapshot
type diffCacheKey = app.DiffCacheKey

// Cache only successful, current request results. Both the cache and the live
// model may share these immutable results; Snapshot still copies for readers.
func (c *Controller) selectedRepoKeyLocked() app.RepoKey {
	return app.RepoKey{HostID: c.selectedHostIDLocked(), Path: c.vm.SelectedRepoPath}
}

func (c *Controller) selectedWorktreeKeyLocked() app.RepoKey {
	return app.RepoKey{HostID: c.selectedHostIDLocked(), Path: c.vm.SelectedWorktreePath}
}

func (c *Controller) cacheTargetLocked() *worktreeSnapshot {
	return c.worktreeCache.TouchOrCreateKey(c.selectedWorktreeKeyLocked(), c.selectedRepoKeyLocked())
}

func (c *Controller) cachedCommitFilesLocked(repo, hash string) ([]model.FileChange, bool) {
	return c.cachedHostCommitFilesLocked(c.selectedHostIDLocked(), repo, hash)
}

func (c *Controller) cachedHostCommitFilesLocked(hostID, repo, hash string) ([]model.FileChange, bool) {
	return c.commitFilesCache.GetKey(app.RepoKey{HostID: hostID, Path: repo}, hash)
}

func (c *Controller) hasCachedCommitFilesLocked(repo, hash string) bool {
	return c.hasCachedHostCommitFilesLocked(c.selectedHostIDLocked(), repo, hash)
}

func (c *Controller) hasCachedHostCommitFilesLocked(hostID, repo, hash string) bool {
	return c.commitFilesCache.HasKey(app.RepoKey{HostID: hostID, Path: repo}, hash)
}

func (c *Controller) cacheCommitFilesLocked(repo, hash string, files []model.FileChange) {
	c.cacheHostCommitFilesLocked(c.selectedHostIDLocked(), repo, hash, files)
}

func (c *Controller) cacheHostCommitFilesLocked(hostID, repo, hash string, files []model.FileChange) {
	c.commitFilesCache.PutKey(app.RepoKey{HostID: hostID, Path: repo}, hash, files)
}

func makeDiffCacheKey(target, commitHash, compareHash, path string, ignoreWhitespace bool, tableFormat string, tableKeys []string, alignByRow, force bool) diffCacheKey {
	return app.MakeDiffCacheKey(target, "history", commitHash, compareHash, "", path, ignoreWhitespace, tableFormat, tableKeys, alignByRow, force)
}

func makeHostDiffCacheKey(hostID, target, commitHash, compareHash, path string, ignoreWhitespace bool, tableFormat string, tableKeys []string, alignByRow, force bool) diffCacheKey {
	if hostID == "" || hostID == app.LocalHostID {
		return makeDiffCacheKey(target, commitHash, compareHash, path, ignoreWhitespace, tableFormat, tableKeys, alignByRow, force)
	}
	return app.MakeHostDiffCacheKey(app.RepoKey{HostID: hostID, Path: target}, "history", commitHash, compareHash, "", path, ignoreWhitespace, tableFormat, tableKeys, alignByRow, force)
}

func (c *Controller) diffCacheKeyLocked() (diffCacheKey, bool) {
	vm := &c.vm
	if vm.MiddleTab != views.TabHistory || vm.SelectedStash != nil || vm.SelectedCommitHash == "" || vm.SelectedFilePath == "" {
		return diffCacheKey{}, false
	}
	return makeHostDiffCacheKey(
		c.selectedHostIDLocked(),
		vm.SelectedWorktreePath,
		vm.SelectedCommitHash,
		vm.CompareCommitHash,
		vm.SelectedFilePath,
		vm.IgnoreWhitespace,
		vm.TableFormat,
		vm.TableKeys,
		vm.TableAlignByRow,
		c.diffForced,
	), true
}

func (c *Controller) hasCachedDiffLocked(key diffCacheKey) bool {
	return c.diffCache.Has(key)
}

func (c *Controller) cachedDiffLocked(key diffCacheKey) (*model.FileDiff, bool) {
	entry, ok := c.diffCache.Get(key)
	if !ok {
		return nil, false
	}
	return entry.Diff, true
}

func (c *Controller) cacheDiffLocked(key diffCacheKey, d *model.FileDiff) {
	c.diffCache.Put(key, d, struct{}{})
}

func (c *Controller) clearDiffCacheLocked() {
	c.diffCache.Clear()
}

func (c *Controller) hydrateTargetLocked() bool {
	vm := &c.vm
	entry, ok := c.worktreeCache.GetKey(c.selectedWorktreeKeyLocked(), c.selectedRepoKeyLocked())
	if !ok {
		return false
	}
	vm.Branches, vm.Tags, vm.Stashes, vm.Changes = entry.Branches, entry.Tags, entry.Stashes, entry.Changes
	vm.GitFlow, vm.LFSStatus, vm.OperationState = entry.Flow, entry.LFS, entry.Operation
	c.updateStagedChangeCountLocked()
	vm.RebaseStep, vm.RebaseTotal = entry.RebaseStep, entry.RebaseTotal
	vm.RefsRevision++
	vm.ChangesRevision++
	hydratedCommit := false
	if page, ok := entry.History[vm.HistorySortOrder]; ok && vm.MiddleTab == views.TabHistory {
		c.setHistoryPageLocked(page)
		if vm.SelectedCommitHash == "" && vm.CompareCommitHash == "" && vm.SelectedStash == nil &&
			c.refRequest.cancel == nil && len(page.Commits) > 0 {
			c.selectDefaultHistoryCommitLocked(page.Commits)
			hydratedCommit = true
		}
	}
	return hydratedCommit
}

func (c *Controller) cachedHistoryPageLocked() (historyPage, bool) {
	vm := &c.vm
	entry, ok := c.worktreeCache.GetKey(c.selectedWorktreeKeyLocked(), c.selectedRepoKeyLocked())
	if !ok {
		return historyPage{}, false
	}
	page, ok := entry.History[vm.HistorySortOrder]
	return page, ok
}

func (c *Controller) applyCachedHistoryLocked(tip string) bool {
	if c.vm.CommitSearch != "" || c.vm.CommitFileFilter != "" {
		return false
	}
	page, ok := c.cachedHistoryPageLocked()
	if !ok {
		return false
	}
	c.historyRequest.stop()
	c.setHistoryPageLocked(page)
	if tip == "" {
		if c.vm.SelectedCommitHash == "" && c.vm.CompareCommitHash == "" && c.vm.SelectedStash == nil &&
			c.refRequest.cancel == nil && len(page.Commits) > 0 {
			c.selectDefaultHistoryCommitLocked(page.Commits)
		}
		return true
	}
	if commitIndex(page.Commits, tip) >= 0 {
		c.centerCommitLocked(tip)
		return true
	}
	if !page.HasMore {
		c.toastLocked(views.ToastInfo, "Commit outside current log window — showing details")
		return true
	}
	c.loadHistoryLocked(false, tip)
	return true
}

func (c *Controller) invalidateWorktreeChangesLocked(hostID, repo string) {
	if repo == "" {
		if hostID == "" {
			c.worktreeCache.InvalidateChanges("")
		} else {
			c.worktreeCache.InvalidateHost(hostID)
		}
		return
	}
	c.worktreeCache.InvalidateChangesKey(app.RepoKey{HostID: hostID, Path: repo})
}

func (c *Controller) invalidateWorktreeCacheLocked(hostID, repo string) {
	if repo == "" {
		if hostID == "" {
			c.worktreeCache.Clear()
		} else {
			c.worktreeCache.InvalidateHost(hostID)
		}
		return
	}
	c.worktreeCache.InvalidateRepoKey(app.RepoKey{HostID: hostID, Path: repo})
}

func (c *Controller) setHistoryPageLocked(page historyPage) {
	c.vm.Commits, c.vm.HasMoreCommits, c.vm.CommitMaxLanes = page.Commits, page.HasMore, page.MaxLanes
	c.vm.CommitsRevision++
}
