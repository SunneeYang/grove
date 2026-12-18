package app

import (
	"fmt"
	"strings"
	"testing"

	"grove/internal/config"
	"grove/internal/core/model"
)

func TestWorktreeCacheLRUEvictionAndGet(t *testing.T) {
	var cache WorktreeCache
	if got, ok := cache.Get("/wt/0", "/repo/0"); ok || got != nil {
		t.Fatalf("empty Get = (%v, %v), want (nil, false)", got, ok)
	}
	if got := cache.TouchOrCreate("", "/repo/0"); got != nil {
		t.Fatalf("TouchOrCreate empty target = %v, want nil", got)
	}

	for i := range WorktreeCacheCapacity {
		target := fmt.Sprintf("/wt/%02d", i)
		repo := fmt.Sprintf("/repo/%02d", i)
		snap := cache.TouchOrCreate(target, repo)
		snap.Branch = fmt.Sprintf("branch-%02d", i)
	}
	if cache.Len() != WorktreeCacheCapacity {
		t.Fatalf("Len = %d, want %d", cache.Len(), WorktreeCacheCapacity)
	}

	// Touch /wt/00 via Get so /wt/01 becomes LRU.
	snap0, ok := cache.Get("/wt/00", "/repo/00")
	if !ok || snap0.Branch != "branch-00" {
		t.Fatalf("Get(/wt/00) = (%+v, %v), want branch-00", snap0, ok)
	}
	// Mismatched repoPath must miss without evicting.
	if _, ok := cache.Get("/wt/00", "/repo/other"); ok {
		t.Fatal("Get with mismatched repoPath should miss")
	}
	// Empty repoPath accepts any Repo.
	if _, ok := cache.Get("/wt/00", ""); !ok {
		t.Fatal("Get with empty repoPath should hit")
	}

	// Inserting one more evicts /wt/01 (oldest), keeping /wt/00.
	cache.TouchOrCreate("/wt/16", "/repo/16")
	if cache.Len() != WorktreeCacheCapacity {
		t.Fatalf("Len after eviction = %d, want %d", cache.Len(), WorktreeCacheCapacity)
	}
	if _, ok := cache.Get("/wt/01", ""); ok {
		t.Fatal("expected /wt/01 to be evicted as LRU")
	}
	if _, ok := cache.Get("/wt/00", "/repo/00"); !ok {
		t.Fatal("expected recently touched /wt/00 to remain cached")
	}
}

func TestWorktreeCachePutTagsDoesNotCreatePartialEntry(t *testing.T) {
	var cache WorktreeCache
	tags := []model.TagInfo{{Name: "v1.0.0"}}

	if cache.PutTags("/wt/missing", tags) {
		t.Fatal("PutTags on missing entry returned true, want false")
	}
	if cache.Len() != 0 {
		t.Fatalf("PutTags created partial entry: Len = %d", cache.Len())
	}

	snap := cache.TouchOrCreate("/wt/a", "/repo/a")
	snap.Branch = "main"
	if !cache.PutTags("/wt/a", tags) {
		t.Fatal("PutTags on existing entry returned false, want true")
	}
	got, ok := cache.Get("/wt/a", "/repo/a")
	if !ok || len(got.Tags) != 1 || got.Tags[0].Name != "v1.0.0" {
		t.Fatalf("unexpected tags after PutTags: %+v, ok=%v", got, ok)
	}
}

func TestWorktreeCacheInvalidateChangesAndRepo(t *testing.T) {
	var cache WorktreeCache
	mainA := cache.TouchOrCreate("/repos/a", "/repos/a")
	mainA.Changes = []model.FileChange{{Path: "a.go"}}
	wtA := cache.TouchOrCreate("/repos/a-wt", "/repos/a")
	wtA.Changes = []model.FileChange{{Path: "wt.go"}}
	mainB := cache.TouchOrCreate("/repos/b", "/repos/b")
	mainB.Changes = []model.FileChange{{Path: "b.go"}}

	// Invalidate changes for repo A clears both main repo and linked worktree, leaving repo B intact.
	cache.InvalidateChanges("/repos/a")
	if len(mainA.Changes) != 0 || len(wtA.Changes) != 0 {
		t.Fatalf("expected repo A changes cleared: main=%v wt=%v", mainA.Changes, wtA.Changes)
	}
	if len(mainB.Changes) != 1 {
		t.Fatalf("expected repo B changes intact, got %v", mainB.Changes)
	}

	// Empty repoPath clears changes across all entries.
	cache.InvalidateChanges("")
	if len(mainB.Changes) != 0 {
		t.Fatalf("expected all changes cleared, got %v", mainB.Changes)
	}

	// InvalidateRepo removes both main repo and linked worktrees for /repos/a.
	cache.InvalidateRepo("/repos/a")
	if _, ok := cache.Get("/repos/a", ""); ok {
		t.Fatal("expected /repos/a removed")
	}
	if _, ok := cache.Get("/repos/a-wt", ""); ok {
		t.Fatal("expected linked worktree /repos/a-wt removed")
	}
	if _, ok := cache.Get("/repos/b", "/repos/b"); !ok {
		t.Fatal("expected /repos/b retained")
	}

	// Empty repoPath clears entire cache.
	cache.InvalidateRepo("")
	if cache.Len() != 0 {
		t.Fatalf("expected empty cache after InvalidateRepo(\"\"), got %d", cache.Len())
	}

	cache.TouchOrCreate("/repos/c", "/repos/c")
	cache.Clear()
	if cache.Len() != 0 {
		t.Fatalf("expected empty cache after Clear, got %d", cache.Len())
	}
}

func TestCommitFilesCacheLRU(t *testing.T) {
	var cache CommitFilesCache
	if cache.Has("/repo", "abc") {
		t.Fatal("empty cache should not have entry")
	}
	cache.Put("/repo", "", []model.FileChange{{Path: "ignored.go"}})
	if cache.Len() != 0 {
		t.Fatalf("empty hash should not be cached, Len = %d", cache.Len())
	}

	for i := range CommitFilesCacheCapacity {
		hash := fmt.Sprintf("commit-%02d", i)
		cache.Put("/repo", hash, []model.FileChange{{Path: hash + ".go"}})
	}
	// Touch commit-00 so commit-01 is evicted next.
	files, ok := cache.Get("/repo", "commit-00")
	if !ok || len(files) != 1 || files[0].Path != "commit-00.go" {
		t.Fatalf("Get(commit-00) = (%v, %v)", files, ok)
	}
	cache.Put("/repo", "commit-16", []model.FileChange{{Path: "commit-16.go"}})
	if cache.Len() != CommitFilesCacheCapacity {
		t.Fatalf("Len = %d, want %d", cache.Len(), CommitFilesCacheCapacity)
	}
	if cache.Has("/repo", "commit-01") {
		t.Fatal("expected commit-01 to be evicted as LRU")
	}
	if !cache.Has("/repo", "commit-00") || !cache.Has("/repo", "commit-16") {
		t.Fatal("expected commit-00 and commit-16 to remain cached")
	}

	cache.Clear()
	if cache.Len() != 0 {
		t.Fatalf("Len after Clear = %d, want 0", cache.Len())
	}
}

func TestDiffCacheCapacityByteBudgetAndSyncLimits(t *testing.T) {
	cache := NewDiffCache[string](0, 0)

	// Nil diff is ignored.
	nilKey := MakeDiffCacheKey("/wt", "commit", "aaa", "", "", "nil.go", false, "", nil, false, false)
	cache.Put(nilKey, nil, "meta")
	if cache.Len() != 0 {
		t.Fatalf("nil diff should not be cached, Len = %d", cache.Len())
	}

	// Capacity eviction (16 entries).
	for i := range DiffCacheMaxEntries {
		k := MakeDiffCacheKey("/wt", "commit", "aaa", "", "", fmt.Sprintf("f%02d.go", i), false, "csv", []string{"id", "name"}, true, false)
		cache.Put(k, &model.FileDiff{Path: k.Path, Hunks: []model.DiffHunk{{Header: "@@ -1 +1 @@"}}}, fmt.Sprintf("m%02d", i))
	}
	if cache.Len() != DiffCacheMaxEntries {
		t.Fatalf("Len = %d, want %d", cache.Len(), DiffCacheMaxEntries)
	}
	k0 := MakeDiffCacheKey("/wt", "commit", "aaa", "", "", "f00.go", false, "csv", []string{"id", "name"}, true, false)
	k1 := MakeDiffCacheKey("/wt", "commit", "aaa", "", "", "f01.go", false, "csv", []string{"id", "name"}, true, false)
	entry0, ok := cache.Get(k0)
	if !ok || entry0.Meta != "m00" || entry0.Diff.Path != "f00.go" {
		t.Fatalf("Get(k0) = (%+v, %v)", entry0, ok)
	}

	k16 := MakeDiffCacheKey("/wt", "commit", "aaa", "", "", "f16.go", false, "csv", []string{"id", "name"}, true, false)
	cache.Put(k16, &model.FileDiff{Path: "f16.go"}, "m16")
	if cache.Len() != DiffCacheMaxEntries {
		t.Fatalf("Len after capacity eviction = %d, want %d", cache.Len(), DiffCacheMaxEntries)
	}
	if cache.Has(k1) {
		t.Fatal("expected f01.go evicted as LRU")
	}
	if !cache.Has(k0) || !cache.Has(k16) {
		t.Fatal("expected f00.go and f16.go retained")
	}

	// Byte-budget eviction (16 MiB).
	big1 := MakeDiffCacheKey("/wt", "commit", "aaa", "", "", "big1.txt", false, "", nil, false, false)
	big2 := MakeDiffCacheKey("/wt", "commit", "aaa", "", "", "big2.txt", false, "", nil, false, false)
	tooBig := MakeDiffCacheKey("/wt", "commit", "aaa", "", "", "toobig.txt", false, "", nil, false, false)

	cache.Put(big1, &model.FileDiff{Path: "big1.txt", OldLines: []string{strings.Repeat("x", 10<<20)}}, "b1")
	cache.Put(big2, &model.FileDiff{Path: "big2.txt", OldLines: []string{strings.Repeat("y", 10<<20)}}, "b2")
	if cache.Has(big1) {
		t.Fatal("expected big1 evicted to stay within 16 MiB budget")
	}
	if !cache.Has(big2) || cache.Bytes() > DiffCacheMaxBytes {
		t.Fatalf("unexpected byte budget state: has2=%v bytes=%d", cache.Has(big2), cache.Bytes())
	}

	// Oversized entry (> 16 MiB) is skipped without evicting existing entries.
	bytesBefore := cache.Bytes()
	cache.Put(tooBig, &model.FileDiff{Path: "toobig.txt", OldLines: []string{strings.Repeat("z", DiffCacheMaxBytes+1)}}, "tb")
	if cache.Has(tooBig) || !cache.Has(big2) || cache.Bytes() != bytesBefore {
		t.Fatalf("oversized Put should be ignored: hasTooBig=%v hasBig2=%v bytes=%d want=%d", cache.Has(tooBig), cache.Has(big2), cache.Bytes(), bytesBefore)
	}

	// SyncLimits clears cache when DiffConfig changes, and preserves when unchanged.
	limits := config.DiffConfig{MaxFileBytes: 1234, MaxFileLines: 56}
	cache.SyncLimits(limits)
	if cache.Len() != 0 || cache.Bytes() != 0 {
		t.Fatalf("SyncLimits did not clear cache: len=%d bytes=%d", cache.Len(), cache.Bytes())
	}
	cache.Put(k0, &model.FileDiff{Path: "f00.go"}, "m00")
	cache.SyncLimits(limits)
	if cache.Len() != 1 {
		t.Fatalf("SyncLimits with identical config should preserve cache, len=%d", cache.Len())
	}
	cache.SyncLimits(config.DiffConfig{MaxFileBytes: 9999, MaxFileLines: 56})
	if cache.Len() != 0 || cache.Bytes() != 0 {
		t.Fatalf("SyncLimits with changed config should clear cache: len=%d bytes=%d", cache.Len(), cache.Bytes())
	}
}

func TestCanCacheDiffAndEstimateBytes(t *testing.T) {
	if CanCacheDiff(nil) {
		t.Fatal("CanCacheDiff(nil) = true, want false")
	}
	if EstimateFileDiffBytes(nil) != 0 {
		t.Fatalf("EstimateFileDiffBytes(nil) = %d, want 0", EstimateFileDiffBytes(nil))
	}

	regular := &model.FileDiff{
		Path: "main.go",
		Hunks: []model.DiffHunk{{
			OldStart: 1,
			NewStart: 1,
			Lines: []model.DiffLine{
				{Kind: model.DiffAddition, Text: "package main"},
			},
		}},
	}
	if !CanCacheDiff(regular) {
		t.Fatal("CanCacheDiff(regular) = false, want true")
	}
	if got := EstimateFileDiffBytes(regular); got <= 256 {
		t.Fatalf("EstimateFileDiffBytes(regular) = %d, want > 256", got)
	}

	lfsDiff := &model.FileDiff{
		Path: "assets/hero.png",
		Hunks: []model.DiffHunk{{
			OldStart: 0,
			NewStart: 1,
			Lines: []model.DiffLine{
				{Kind: model.DiffAddition, Text: "version https://git-lfs.github.com/spec/v1"},
				{Kind: model.DiffAddition, Text: "oid sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
				{Kind: model.DiffAddition, Text: "size 4096"},
			},
		}},
	}
	if CanCacheDiff(lfsDiff) {
		t.Fatal("CanCacheDiff(lfsDiff) = true, want false")
	}

	conflictDiff := &model.FileDiff{
		Path:   "conflict.go",
		Status: "U",
		Conflict: &model.ConflictDiff{
			Code: "UU",
			Regions: []model.ConflictRegion{
				{Index: 1, StartRow: 0, EndRow: 0, OursLines: 1, TheirsLines: 1},
			},
			Rows: []model.ConflictAlignedRow{{
				Kind:        "conflict",
				RegionIndex: 1,
				Ours: &model.ConflictCell{
					LineNum:   1,
					Text:      "return alpha()",
					Tokens:    []model.HighlightToken{{Text: "return"}, {Text: " "}, {Text: "alpha"}, {Text: "()"}},
					WordSpans: []model.WordSpan{{Start: 7, End: 12}},
				},
				Theirs: &model.ConflictCell{
					LineNum:   1,
					Text:      "return beta()",
					Tokens:    []model.HighlightToken{{Text: "return"}, {Text: " "}, {Text: "beta"}, {Text: "()"}},
					WordSpans: []model.WordSpan{{Start: 7, End: 11}},
				},
			}},
		},
	}
	baseOnly := &model.FileDiff{Path: "conflict.go", Status: "U"}
	if EstimateFileDiffBytes(conflictDiff) <= EstimateFileDiffBytes(baseOnly)+512 {
		t.Fatalf("EstimateFileDiffBytes did not account for Conflict payload: with=%d without=%d",
			EstimateFileDiffBytes(conflictDiff), EstimateFileDiffBytes(baseOnly))
	}
}

func TestCachesIsolateIdenticalPathsAcrossHosts(t *testing.T) {
	localKey := RepoKey{HostID: LocalHostID, Path: "/work/app"}
	winKey := RepoKey{HostID: "win", Path: "/work/app"}

	// WorktreeCache isolation and per-host invalidation.
	var wtCache WorktreeCache
	localSnap := wtCache.TouchOrCreateKey(localKey, localKey)
	localSnap.Branch = "main"
	winSnap := wtCache.TouchOrCreateKey(winKey, winKey)
	winSnap.Branch = "feature/win"

	gotLocal, ok1 := wtCache.GetKey(localKey, localKey)
	gotWin, ok2 := wtCache.GetKey(winKey, winKey)
	if !ok1 || !ok2 || gotLocal.Branch != "main" || gotWin.Branch != "feature/win" {
		t.Fatalf("WorktreeCache collision: local=(%v,%+v) win=(%v,%+v)", ok1, gotLocal, ok2, gotWin)
	}
	wtCache.InvalidateHost("win")
	if _, ok := wtCache.GetKey(winKey, winKey); ok {
		t.Fatal("InvalidateHost did not evict win worktree entry")
	}
	if _, ok := wtCache.GetKey(localKey, localKey); !ok {
		t.Fatal("InvalidateHost(win) evicted local worktree entry")
	}

	// CommitFilesCache isolation and per-host invalidation.
	var cfCache CommitFilesCache
	cfCache.PutKey(localKey, "abc123", []model.FileChange{{Path: "local.go"}})
	cfCache.PutKey(winKey, "abc123", []model.FileChange{{Path: "win.go"}})

	fLocal, ok1 := cfCache.GetKey(localKey, "abc123")
	fWin, ok2 := cfCache.GetKey(winKey, "abc123")
	if !ok1 || !ok2 || fLocal[0].Path != "local.go" || fWin[0].Path != "win.go" {
		t.Fatalf("CommitFilesCache collision: local=%+v win=%+v", fLocal, fWin)
	}
	cfCache.InvalidateHost("win")
	if cfCache.HasKey(winKey, "abc123") || !cfCache.HasKey(localKey, "abc123") {
		t.Fatal("CommitFilesCache.InvalidateHost did not isolate hosts")
	}

	// DiffCache isolation and per-host invalidation.
	dCache := NewDiffCache[string](8, 1<<20)
	kLocal := MakeHostDiffCacheKey(localKey, "working", "", "", "", "main.go", false, "", nil, false, false)
	kWin := MakeHostDiffCacheKey(winKey, "working", "", "", "", "main.go", false, "", nil, false, false)
	dCache.Put(kLocal, &model.FileDiff{Path: "main.go", Raw: "local-diff"}, "local")
	dCache.Put(kWin, &model.FileDiff{Path: "main.go", Raw: "win-diff"}, "win")

	eLocal, ok1 := dCache.Get(kLocal)
	eWin, ok2 := dCache.Get(kWin)
	if !ok1 || !ok2 || eLocal.Diff.Raw != "local-diff" || eWin.Diff.Raw != "win-diff" {
		t.Fatalf("DiffCache collision: local=%+v win=%+v", eLocal, eWin)
	}
	dCache.InvalidateHost("win")
	if dCache.Has(kWin) || !dCache.Has(kLocal) || dCache.Len() != 1 {
		t.Fatalf("DiffCache.InvalidateHost failed: hasWin=%v hasLocal=%v len=%d", dCache.Has(kWin), dCache.Has(kLocal), dCache.Len())
	}
}
