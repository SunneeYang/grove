package main

import (
	"grove/cmd/grove-gui/views"
	"grove/internal/core/model"
)

type historyPage struct {
	commits  []model.CommitItem
	hasMore  bool
	maxLanes int
}

type worktreeSnapshot struct {
	repo        string
	used        uint64
	branches    []model.BranchInfo
	tags        []model.TagInfo
	stashes     []model.StashItem
	changes     []model.FileChange
	history     map[model.CommitSortOrder]historyPage
	flow        model.GitFlowConfig
	lfs         model.LFSStatus
	operation   model.RepoOperationState
	step, total int
}

// Cache only successful, current request results. Both the cache and the live
// model may share these immutable results; Snapshot still copies for readers.
func (c *Controller) cacheTargetLocked() *worktreeSnapshot {
	path := c.vm.SelectedWorktreePath
	if c.worktreeCache == nil {
		c.worktreeCache = make(map[string]*worktreeSnapshot)
	}
	entry := c.worktreeCache[path]
	if entry == nil {
		const capacity = 16
		if len(c.worktreeCache) == capacity {
			var oldest string
			for key, item := range c.worktreeCache {
				if oldest == "" || item.used < c.worktreeCache[oldest].used {
					oldest = key
				}
			}
			delete(c.worktreeCache, oldest)
		}
		entry = &worktreeSnapshot{repo: c.vm.SelectedRepoPath}
		c.worktreeCache[path] = entry
	}
	c.worktreeCacheClock++
	entry.used = c.worktreeCacheClock
	return entry
}

type commitFilesKey struct {
	repo string
	hash string
}

type commitFilesEntry struct {
	used  uint64
	files []model.FileChange
}

func (c *Controller) cachedCommitFilesLocked(repo, hash string) ([]model.FileChange, bool) {
	if c.commitFilesCache == nil || hash == "" {
		return nil, false
	}
	key := commitFilesKey{repo: repo, hash: hash}
	entry, ok := c.commitFilesCache[key]
	if !ok {
		return nil, false
	}
	c.commitFilesCacheClock++
	entry.used = c.commitFilesCacheClock
	c.commitFilesCache[key] = entry
	return entry.files, true
}

func (c *Controller) cacheCommitFilesLocked(repo, hash string, files []model.FileChange) {
	if hash == "" {
		return
	}
	if c.commitFilesCache == nil {
		c.commitFilesCache = make(map[commitFilesKey]commitFilesEntry)
	}
	key := commitFilesKey{repo: repo, hash: hash}
	if _, exists := c.commitFilesCache[key]; !exists {
		const capacity = 16
		if len(c.commitFilesCache) == capacity {
			var oldest commitFilesKey
			var oldestUsed uint64
			first := true
			for k, item := range c.commitFilesCache {
				if first || item.used < oldestUsed {
					oldest, oldestUsed, first = k, item.used, false
				}
			}
			delete(c.commitFilesCache, oldest)
		}
	}
	c.commitFilesCacheClock++
	c.commitFilesCache[key] = commitFilesEntry{used: c.commitFilesCacheClock, files: files}
}

func (c *Controller) hydrateTargetLocked() {
	vm := &c.vm
	entry := c.worktreeCache[vm.SelectedWorktreePath]
	if entry == nil || entry.repo != vm.SelectedRepoPath {
		return
	}
	c.worktreeCacheClock++
	entry.used = c.worktreeCacheClock
	vm.Branches, vm.Tags, vm.Stashes, vm.Changes = entry.branches, entry.tags, entry.stashes, entry.changes
	vm.GitFlow, vm.LFSStatus, vm.OperationState = entry.flow, entry.lfs, entry.operation
	vm.RebaseStep, vm.RebaseTotal = entry.step, entry.total
	vm.RefsRevision++
	vm.ChangesRevision++
	if page, ok := entry.history[vm.HistorySortOrder]; ok && vm.MiddleTab == views.TabHistory {
		c.setHistoryPageLocked(page)
	}
}

func (c *Controller) cachedHistoryPageLocked() (historyPage, bool) {
	vm := &c.vm
	entry := c.worktreeCache[vm.SelectedWorktreePath]
	if entry == nil || entry.repo != vm.SelectedRepoPath {
		return historyPage{}, false
	}
	page, ok := entry.history[vm.HistorySortOrder]
	if !ok {
		return historyPage{}, false
	}
	c.worktreeCacheClock++
	entry.used = c.worktreeCacheClock
	return page, true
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
			c.refRequest.cancel == nil && len(page.commits) > 0 {
			c.selectDefaultHistoryCommitLocked(page.commits)
		}
		return true
	}
	if commitIndex(page.commits, tip) >= 0 {
		c.centerCommitLocked(tip)
		return true
	}
	if !page.hasMore {
		c.toastLocked(views.ToastInfo, "Commit outside current log window — showing details")
		return true
	}
	c.loadHistoryLocked(false, tip)
	return true
}

func (c *Controller) invalidateWorktreeChangesLocked(repo string) {
	for _, entry := range c.worktreeCache {
		if repo == "" || entry.repo == repo {
			entry.changes = nil
		}
	}
}

func (c *Controller) invalidateWorktreeCacheLocked(repo string) {
	if repo == "" {
		clear(c.worktreeCache)
		return
	}
	for path, entry := range c.worktreeCache {
		if entry.repo == repo {
			delete(c.worktreeCache, path)
		}
	}
}

func (c *Controller) setHistoryPageLocked(page historyPage) {
	c.vm.Commits, c.vm.HasMoreCommits, c.vm.CommitMaxLanes = page.commits, page.hasMore, page.maxLanes
	c.vm.CommitsRevision++
}
