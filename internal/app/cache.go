package app

import (
	"strings"

	"grove/internal/config"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
)

const (
	WorktreeCacheCapacity    = 16
	CommitFilesCacheCapacity = 16
	DiffCacheMaxEntries      = 16
	DiffCacheMaxBytes        = 16 << 20 // 16 MiB
)

type HistoryPage struct {
	Commits  []model.CommitItem
	HasMore  bool
	MaxLanes int
}

type WorktreeSnapshot struct {
	Repo        string
	Used        uint64
	Branches    []model.BranchInfo
	Tags        []model.TagInfo
	Stashes     []model.StashItem
	Changes     []model.FileChange
	History     map[model.CommitSortOrder]HistoryPage
	Flow        model.GitFlowConfig
	LFS         model.LFSStatus
	Operation   model.RepoOperationState
	RebaseStep  int
	RebaseTotal int
	Head        string
	Branch      string
	Dirty       bool
}

// WorktreeCache is a bounded LRU cache of per-worktree snapshots.
// It is zero-value usable and caller-synchronized.
type WorktreeCache struct {
	entries map[string]*WorktreeSnapshot
	clock   uint64
}

func (c *WorktreeCache) Get(target, repoPath string) (*WorktreeSnapshot, bool) {
	if c.entries == nil || target == "" {
		return nil, false
	}
	entry := c.entries[target]
	if entry == nil || (repoPath != "" && entry.Repo != repoPath) {
		return nil, false
	}
	c.clock++
	entry.Used = c.clock
	return entry, true
}

func (c *WorktreeCache) TouchOrCreate(target, repoPath string) *WorktreeSnapshot {
	if target == "" {
		return nil
	}
	if c.entries == nil {
		c.entries = make(map[string]*WorktreeSnapshot, WorktreeCacheCapacity)
	}
	entry := c.entries[target]
	if entry == nil {
		if len(c.entries) >= WorktreeCacheCapacity {
			var oldest string
			var oldestUsed uint64
			first := true
			for key, item := range c.entries {
				if first || item.Used < oldestUsed {
					oldest, oldestUsed, first = key, item.Used, false
				}
			}
			delete(c.entries, oldest)
		}
		entry = &WorktreeSnapshot{Repo: repoPath}
		c.entries[target] = entry
	} else if repoPath != "" {
		entry.Repo = repoPath
	}
	c.clock++
	entry.Used = c.clock
	return entry
}

// PutTags updates tags only on an existing snapshot so partial tag-only
// snapshots are never cached.
func (c *WorktreeCache) PutTags(target string, tags []model.TagInfo) bool {
	if c.entries == nil || target == "" {
		return false
	}
	entry, ok := c.entries[target]
	if !ok || entry == nil {
		return false
	}
	entry.Tags = tags
	c.clock++
	entry.Used = c.clock
	return true
}

func (c *WorktreeCache) InvalidateChanges(repoPath string) {
	for target, entry := range c.entries {
		if repoPath == "" || target == repoPath || entry.Repo == repoPath {
			entry.Changes = nil
		}
	}
}

func (c *WorktreeCache) InvalidateRepo(repoPath string) {
	if repoPath == "" {
		clear(c.entries)
		return
	}
	for target, entry := range c.entries {
		if target == repoPath || entry.Repo == repoPath {
			delete(c.entries, target)
		}
	}
}

func (c *WorktreeCache) Clear() {
	clear(c.entries)
}

func (c *WorktreeCache) GetKey(target, repo RepoKey) (*WorktreeSnapshot, bool) {
	if target.Path == "" {
		return nil, false
	}
	var repoKey string
	if repo.Path != "" {
		repoKey = repo.String()
	}
	return c.Get(target.String(), repoKey)
}

func (c *WorktreeCache) TouchOrCreateKey(target, repo RepoKey) *WorktreeSnapshot {
	if target.Path == "" {
		return nil
	}
	var repoKey string
	if repo.Path != "" {
		repoKey = repo.String()
	}
	return c.TouchOrCreate(target.String(), repoKey)
}

func (c *WorktreeCache) PutTagsKey(target RepoKey, tags []model.TagInfo) bool {
	if target.Path == "" {
		return false
	}
	return c.PutTags(target.String(), tags)
}

func (c *WorktreeCache) InvalidateChangesKey(repo RepoKey) {
	if repo.Path == "" {
		return
	}
	c.InvalidateChanges(repo.String())
}

func (c *WorktreeCache) InvalidateRepoKey(repo RepoKey) {
	if repo.Path == "" {
		return
	}
	c.InvalidateRepo(repo.String())
}

func (c *WorktreeCache) InvalidateHost(hostID string) {
	if hostID == "" {
		return
	}
	prefix := hostID + "\x00"
	for target, entry := range c.entries {
		if strings.HasPrefix(target, prefix) || (entry != nil && strings.HasPrefix(entry.Repo, prefix)) {
			delete(c.entries, target)
		}
	}
}

func (c *WorktreeCache) Len() int {
	return len(c.entries)
}

type CommitFilesKey struct {
	Repo string
	Hash string
}

type commitFilesEntry struct {
	used  uint64
	files []model.FileChange
}

// CommitFilesCache is a bounded LRU cache of commit file lists.
// It is zero-value usable and caller-synchronized.
type CommitFilesCache struct {
	entries map[CommitFilesKey]commitFilesEntry
	clock   uint64
}

func (c *CommitFilesCache) Get(repo, hash string) ([]model.FileChange, bool) {
	if c.entries == nil || hash == "" {
		return nil, false
	}
	key := CommitFilesKey{Repo: repo, Hash: hash}
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	c.clock++
	entry.used = c.clock
	c.entries[key] = entry
	return entry.files, true
}

func (c *CommitFilesCache) Has(repo, hash string) bool {
	if c.entries == nil || hash == "" {
		return false
	}
	_, ok := c.entries[CommitFilesKey{Repo: repo, Hash: hash}]
	return ok
}

func (c *CommitFilesCache) Put(repo, hash string, files []model.FileChange) {
	if hash == "" {
		return
	}
	if c.entries == nil {
		c.entries = make(map[CommitFilesKey]commitFilesEntry, CommitFilesCacheCapacity)
	}
	key := CommitFilesKey{Repo: repo, Hash: hash}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= CommitFilesCacheCapacity {
		var oldest CommitFilesKey
		var oldestUsed uint64
		first := true
		for k, item := range c.entries {
			if first || item.used < oldestUsed {
				oldest, oldestUsed, first = k, item.used, false
			}
		}
		delete(c.entries, oldest)
	}
	c.clock++
	c.entries[key] = commitFilesEntry{used: c.clock, files: files}
}

func (c *CommitFilesCache) Clear() {
	clear(c.entries)
}

func (c *CommitFilesCache) GetKey(repo RepoKey, hash string) ([]model.FileChange, bool) {
	if repo.Path == "" {
		return nil, false
	}
	return c.Get(repo.String(), hash)
}

func (c *CommitFilesCache) HasKey(repo RepoKey, hash string) bool {
	if repo.Path == "" {
		return false
	}
	return c.Has(repo.String(), hash)
}

func (c *CommitFilesCache) PutKey(repo RepoKey, hash string, files []model.FileChange) {
	if repo.Path == "" {
		return
	}
	c.Put(repo.String(), hash, files)
}

func (c *CommitFilesCache) InvalidateHost(hostID string) {
	if hostID == "" {
		return
	}
	prefix := hostID + "\x00"
	for k := range c.entries {
		if strings.HasPrefix(k.Repo, prefix) {
			delete(c.entries, k)
		}
	}
}

func (c *CommitFilesCache) Len() int {
	return len(c.entries)
}

type DiffCacheKey struct {
	Target           string
	Mode             string
	CommitHash       string
	CompareHash      string
	StashRef         string
	Path             string
	IgnoreWhitespace bool
	TableFormat      string
	TableKeys        string
	AlignByRow       bool
	Force            bool
}

func MakeDiffCacheKey(target, mode, commitHash, compareHash, stashRef, path string, ignoreWhitespace bool, tableFormat string, tableKeys []string, alignByRow, force bool) DiffCacheKey {
	return DiffCacheKey{
		Target:           target,
		Mode:             mode,
		CommitHash:       commitHash,
		CompareHash:      compareHash,
		StashRef:         stashRef,
		Path:             path,
		IgnoreWhitespace: ignoreWhitespace,
		TableFormat:      tableFormat,
		TableKeys:        strings.Join(tableKeys, "\x00"),
		AlignByRow:       alignByRow,
		Force:            force,
	}
}

func MakeHostDiffCacheKey(target RepoKey, mode, commitHash, compareHash, stashRef, path string, ignoreWhitespace bool, tableFormat string, tableKeys []string, alignByRow, force bool) DiffCacheKey {
	return MakeDiffCacheKey(target.String(), mode, commitHash, compareHash, stashRef, path, ignoreWhitespace, tableFormat, tableKeys, alignByRow, force)
}

type DiffCacheEntry[M any] struct {
	Diff *model.FileDiff
	Meta M
}

type diffCacheSlot[M any] struct {
	used  uint64
	bytes int64
	entry DiffCacheEntry[M]
}

// DiffCache is a bounded entry-count and byte-budget LRU cache for file diffs.
// It is zero-value usable (defaulting to DiffCacheMaxEntries / DiffCacheMaxBytes)
// and caller-synchronized.
type DiffCache[M any] struct {
	entries    map[DiffCacheKey]diffCacheSlot[M]
	clock      uint64
	bytes      int64
	maxEntries int
	maxBytes   int64
	limits     config.DiffConfig
}

func NewDiffCache[M any](maxEntries int, maxBytes int64) *DiffCache[M] {
	if maxEntries <= 0 {
		maxEntries = DiffCacheMaxEntries
	}
	if maxBytes <= 0 {
		maxBytes = DiffCacheMaxBytes
	}
	return &DiffCache[M]{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
	}
}

func (c *DiffCache[M]) entryLimit() int {
	if c.maxEntries <= 0 {
		return DiffCacheMaxEntries
	}
	return c.maxEntries
}

func (c *DiffCache[M]) byteLimit() int64 {
	if c.maxBytes <= 0 {
		return DiffCacheMaxBytes
	}
	return c.maxBytes
}

func (c *DiffCache[M]) SyncLimits(limits config.DiffConfig) {
	if c.limits != limits {
		c.Clear()
		c.limits = limits
	}
}

func (c *DiffCache[M]) Has(key DiffCacheKey) bool {
	if c.entries == nil {
		return false
	}
	_, ok := c.entries[key]
	return ok
}

func (c *DiffCache[M]) Get(key DiffCacheKey) (DiffCacheEntry[M], bool) {
	if c.entries == nil {
		return DiffCacheEntry[M]{}, false
	}
	slot, ok := c.entries[key]
	if !ok {
		return DiffCacheEntry[M]{}, false
	}
	c.clock++
	slot.used = c.clock
	c.entries[key] = slot
	return slot.entry, true
}

func (c *DiffCache[M]) Put(key DiffCacheKey, d *model.FileDiff, meta M) {
	if d == nil {
		return
	}
	maxBytes := c.byteLimit()
	size := EstimateFileDiffBytes(d)
	if size > maxBytes {
		return
	}
	maxEntries := c.entryLimit()
	if c.entries == nil {
		c.entries = make(map[DiffCacheKey]diffCacheSlot[M], maxEntries)
	}
	if existing, ok := c.entries[key]; ok {
		c.bytes -= existing.bytes
		delete(c.entries, key)
	}
	for len(c.entries) > 0 && (len(c.entries) >= maxEntries || c.bytes+size > maxBytes) {
		var oldest DiffCacheKey
		var oldestUsed uint64
		first := true
		for k, item := range c.entries {
			if first || item.used < oldestUsed {
				oldest, oldestUsed, first = k, item.used, false
			}
		}
		c.bytes -= c.entries[oldest].bytes
		delete(c.entries, oldest)
	}
	c.clock++
	c.entries[key] = diffCacheSlot[M]{
		used:  c.clock,
		bytes: size,
		entry: DiffCacheEntry[M]{Diff: d, Meta: meta},
	}
	c.bytes += size
}

func (c *DiffCache[M]) Clear() {
	clear(c.entries)
	c.bytes = 0
}

func (c *DiffCache[M]) InvalidateHost(hostID string) {
	if hostID == "" {
		return
	}
	prefix := hostID + "\x00"
	for k, slot := range c.entries {
		if strings.HasPrefix(k.Target, prefix) {
			c.bytes -= slot.bytes
			delete(c.entries, k)
		}
	}
}

func (c *DiffCache[M]) Len() int {
	return len(c.entries)
}

func (c *DiffCache[M]) Bytes() int64 {
	return c.bytes
}

func EstimateFileDiffBytes(d *model.FileDiff) int64 {
	if d == nil {
		return 0
	}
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
	if c := d.Conflict; c != nil {
		size += int64(256 + len(c.Code) +
			len(c.Ours.Label) + len(c.Ours.ShortSHA) + len(c.Ours.BlobOID) +
			len(c.Theirs.Label) + len(c.Theirs.ShortSHA) + len(c.Theirs.BlobOID) +
			len(c.Regions)*40)
		for i := range c.Rows {
			size += 64
			if cell := c.Rows[i].Ours; cell != nil {
				size += int64(64 + len(cell.Text) + len(cell.Tokens)*48 + len(cell.WordSpans)*16)
			}
			if cell := c.Rows[i].Theirs; cell != nil {
				size += int64(64 + len(cell.Text) + len(cell.Tokens)*48 + len(cell.WordSpans)*16)
			}
		}
	}
	return size
}

// CanCacheDiff reports whether d is safe to cache across diff loads.
// LFS pointer diffs are excluded because local LFS checkout state can change.
func CanCacheDiff(d *model.FileDiff) bool {
	if d == nil {
		return false
	}
	_, _, isLFS := lfs.ParseDiffPointers(*d)
	return !isLFS
}
