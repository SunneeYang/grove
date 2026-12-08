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
	if page, ok := entry.history[vm.HistorySortOrder]; ok && vm.MiddleTab == views.TabHistory {
		c.setHistoryPageLocked(page)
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
