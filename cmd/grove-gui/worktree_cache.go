package main

import (
	"strings"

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

func (c *Controller) hasCachedCommitFilesLocked(repo, hash string) bool {
	if c.commitFilesCache == nil || hash == "" {
		return false
	}
	_, ok := c.commitFilesCache[commitFilesKey{repo: repo, hash: hash}]
	return ok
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

const (
	diffCacheMaxEntries = 16
	diffCacheMaxBytes   = 16 << 20 // 16 MiB
)

type diffCacheKey struct {
	target           string
	commitHash       string
	compareHash      string
	path             string
	ignoreWhitespace bool
	tableFormat      string
	tableKeys        string
	alignByRow       bool
	force            bool
}

type diffCacheEntry struct {
	used  uint64
	bytes int64
	diff  *model.FileDiff
}

func makeDiffCacheKey(target, commitHash, compareHash, path string, ignoreWhitespace bool, tableFormat string, tableKeys []string, alignByRow, force bool) diffCacheKey {
	return diffCacheKey{
		target:           target,
		commitHash:       commitHash,
		compareHash:      compareHash,
		path:             path,
		ignoreWhitespace: ignoreWhitespace,
		tableFormat:      tableFormat,
		tableKeys:        strings.Join(tableKeys, "\x00"),
		alignByRow:       alignByRow,
		force:            force,
	}
}

func (c *Controller) diffCacheKeyLocked() (diffCacheKey, bool) {
	vm := &c.vm
	if vm.MiddleTab != views.TabHistory || vm.SelectedStash != nil || vm.SelectedCommitHash == "" || vm.SelectedFilePath == "" {
		return diffCacheKey{}, false
	}
	return makeDiffCacheKey(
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
	if c.diffCache == nil {
		return false
	}
	_, ok := c.diffCache[key]
	return ok
}

func (c *Controller) cachedDiffLocked(key diffCacheKey) (*model.FileDiff, bool) {
	if c.diffCache == nil {
		return nil, false
	}
	entry, ok := c.diffCache[key]
	if !ok {
		return nil, false
	}
	c.diffCacheClock++
	entry.used = c.diffCacheClock
	c.diffCache[key] = entry
	return entry.diff, true
}

func (c *Controller) cacheDiffLocked(key diffCacheKey, d *model.FileDiff) {
	if d == nil {
		return
	}
	size := estimateFileDiffBytes(d)
	if size > diffCacheMaxBytes {
		return
	}
	if c.diffCache == nil {
		c.diffCache = make(map[diffCacheKey]diffCacheEntry)
	}
	if existing, ok := c.diffCache[key]; ok {
		c.diffCacheBytes -= existing.bytes
		delete(c.diffCache, key)
	}
	for len(c.diffCache) > 0 && (len(c.diffCache) >= diffCacheMaxEntries || c.diffCacheBytes+size > diffCacheMaxBytes) {
		var oldest diffCacheKey
		var oldestUsed uint64
		first := true
		for k, item := range c.diffCache {
			if first || item.used < oldestUsed {
				oldest, oldestUsed, first = k, item.used, false
			}
		}
		c.diffCacheBytes -= c.diffCache[oldest].bytes
		delete(c.diffCache, oldest)
	}
	c.diffCacheClock++
	c.diffCache[key] = diffCacheEntry{used: c.diffCacheClock, bytes: size, diff: d}
	c.diffCacheBytes += size
}

func (c *Controller) clearDiffCacheLocked() {
	clear(c.diffCache)
	c.diffCacheBytes = 0
}

func estimateFileDiffBytes(d *model.FileDiff) int64 {
	size := int64(256 + len(d.Raw) + len(d.Path) + len(d.OldPath))
	for i := range d.Hunks {
		h := &d.Hunks[i]
		size += int64(64 + len(h.Header) + len(h.Scope))
		for j := range h.Lines {
			line := &h.Lines[j]
			size += int64(64 + len(line.Text) + len(line.Tokens)*48)
			if line.IndexContext != nil {
				size += int64(len(*line.IndexContext))
			}
		}
	}
	for _, s := range d.OldLines {
		size += int64(16 + len(s))
	}
	for _, s := range d.NewLines {
		size += int64(16 + len(s))
	}
	for _, toks := range d.OldTokens {
		size += int64(len(toks) * 48)
	}
	for _, toks := range d.NewTokens {
		size += int64(len(toks) * 48)
	}
	if d.Image != nil {
		size += int64(len(d.Image.DiffPNG))
		if d.Image.Old != nil {
			size += int64(len(d.Image.Old.Data))
		}
		if d.Image.New != nil {
			size += int64(len(d.Image.New.Data))
		}
	}
	if d.Table != nil {
		size += d.Table.OldBytes + d.Table.NewBytes
		for i := range d.Table.Sheets {
			sh := &d.Table.Sheets[i]
			for j := range sh.Rows {
				size += int64(48 + len(sh.Rows[j].Cells)*48)
			}
		}
	}
	if d.Structure != nil {
		size += int64(len(d.Structure.Scopes)*64 + len(d.Structure.Moves)*128)
	}
	if d.SemanticData != nil {
		size += int64(len(d.SemanticData.Entries) * 96)
	}
	return size
}

func (c *Controller) hydrateTargetLocked() bool {
	vm := &c.vm
	entry := c.worktreeCache[vm.SelectedWorktreePath]
	if entry == nil || entry.repo != vm.SelectedRepoPath {
		return false
	}
	c.worktreeCacheClock++
	entry.used = c.worktreeCacheClock
	vm.Branches, vm.Tags, vm.Stashes, vm.Changes = entry.branches, entry.tags, entry.stashes, entry.changes
	vm.GitFlow, vm.LFSStatus, vm.OperationState = entry.flow, entry.lfs, entry.operation
	c.updateStagedChangeCountLocked()
	vm.RebaseStep, vm.RebaseTotal = entry.step, entry.total
	vm.RefsRevision++
	vm.ChangesRevision++
	hydratedCommit := false
	if page, ok := entry.history[vm.HistorySortOrder]; ok && vm.MiddleTab == views.TabHistory {
		c.setHistoryPageLocked(page)
		if vm.SelectedCommitHash == "" && vm.CompareCommitHash == "" && vm.SelectedStash == nil &&
			c.refRequest.cancel == nil && len(page.commits) > 0 {
			c.selectDefaultHistoryCommitLocked(page.commits)
			hydratedCommit = true
		}
	}
	return hydratedCommit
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
