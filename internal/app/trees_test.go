package app

import (
	"slices"
	"testing"

	"grove/internal/core/model"
)

func TestBuildBranchTreeRowsNestedAndCollapsed(t *testing.T) {
	branches := []model.BranchInfo{
		{Name: "origin/main", FullRef: "refs/remotes/origin/main", IsRemote: true},
		{Name: "origin/feature/b/two", FullRef: "refs/remotes/origin/feature/b/two", IsRemote: true},
		{Name: "origin/feature/a", FullRef: "refs/remotes/origin/feature/a", IsRemote: true},
		{Name: "origin/bugfix/one", FullRef: "refs/remotes/origin/bugfix/one", IsRemote: true},
		{Name: "origin/bad//slash", FullRef: "refs/remotes/origin/bad//slash", IsRemote: true},
	}

	collapsed := map[string]bool{
		"remote-dir:origin:feature": true,
	}
	rows := BuildBranchTreeRows(branches, "origin/", "remote-dir:origin:", 1, "", collapsed, false)

	// Leaves come before folders at each level; folders are sorted ("bugfix", "feature").
	want := []struct {
		isDir bool
		key   string
		label string
		path  string
		depth int
		count int
		open  bool
	}{
		{false, "refs/remotes/origin/main", "main", "", 1, 0, false},
		{false, "refs/remotes/origin/bad//slash", "bad//slash", "", 1, 0, false},
		{true, "remote-dir:origin:bugfix", "bugfix", "bugfix", 1, 1, true},
		{false, "refs/remotes/origin/bugfix/one", "one", "", 2, 0, false},
		{true, "remote-dir:origin:feature", "feature", "feature", 1, 2, false},
	}
	if len(rows) != len(want) {
		t.Fatalf("len(rows) = %d, want %d (%+v)", len(rows), len(want), rows)
	}
	for i, w := range want {
		got := rows[i]
		if got.IsDir != w.isDir || got.Key != w.key || got.Label != w.label || got.Path != w.path ||
			got.Depth != w.depth || got.Count != w.count || got.Open != w.open {
			t.Errorf("row[%d] = %+v, want %+v", i, got, w)
		}
	}

	// Non-empty query with flatOnQuery=false keeps collapsed folders open and filters matches.
	filteredTree := BuildBranchTreeRows(branches, "origin/", "remote-dir:origin:", 1, "TWO", collapsed, false)
	if len(filteredTree) != 3 ||
		!filteredTree[0].IsDir || filteredTree[0].Label != "feature" || !filteredTree[0].Open || filteredTree[0].Depth != 1 ||
		!filteredTree[1].IsDir || filteredTree[1].Label != "b" || !filteredTree[1].Open || filteredTree[1].Depth != 2 ||
		filteredTree[2].IsDir || filteredTree[2].Label != "two" || filteredTree[2].Depth != 3 {
		t.Fatalf("filtered tree = %+v", filteredTree)
	}

	// Non-empty query with flatOnQuery=true returns flat rows at Depth 0.
	flat := BuildBranchTreeRows(branches, "origin/", "remote-dir:origin:", 1, "feature", collapsed, true)
	if len(flat) != 2 {
		t.Fatalf("flat len = %d, want 2 (%+v)", len(flat), flat)
	}
	for _, r := range flat {
		if r.IsDir || r.Depth != 0 {
			t.Errorf("flat row should be non-dir depth 0, got %+v", r)
		}
	}
	if flat[0].Label != "origin/feature/b/two" || flat[1].Label != "origin/feature/a" {
		t.Errorf("flat labels = [%q, %q]", flat[0].Label, flat[1].Label)
	}
}

func TestSplitDirBaseAndFilterFileChanges(t *testing.T) {
	if dir, base := SplitDirBase("README.md"); dir != "" || base != "README.md" {
		t.Fatalf("SplitDirBase(README.md) = (%q,%q)", dir, base)
	}
	if dir, base := SplitDirBase("a/b/c.go"); dir != "a/b/" || base != "c.go" {
		t.Fatalf("SplitDirBase(a/b/c.go) = (%q,%q)", dir, base)
	}

	files := []model.FileChange{
		{Path: "cmd/Main.go"},
		{Path: "internal/new.go", OldPath: "internal/Legacy.go"},
		{Path: "README.md"},
	}
	if got := FilterFileChanges(files, ""); !slices.Equal(got, files) {
		t.Fatalf("empty query should return all files")
	}
	if got := FilterFileChanges(files, "legacy"); len(got) != 1 || got[0].Path != "internal/new.go" {
		t.Fatalf("OldPath match got %+v", got)
	}
	if got := FilterFileChanges(files, "main"); len(got) != 1 || got[0].Path != "cmd/Main.go" {
		t.Fatalf("Path match got %+v", got)
	}
	if got := FilterFileChanges(files, "zzz"); len(got) != 0 {
		t.Fatalf("no match got %+v", got)
	}
}

func TestBuildFileTreeRows(t *testing.T) {
	if rows := BuildFileTreeRows(FileTreeGroup{Title: "Staged"}, true, nil); len(rows) != 0 {
		t.Fatalf("empty group should return 0 rows, got %d", len(rows))
	}

	group := FileTreeGroup{
		Title:    "Staged",
		Editable: true,
		Staged:   true,
		Files: []model.FileChange{
			{Path: "z.go"},
			{Path: "a/b/file.go"},
			{Path: "a/root.go"},
			{Path: "m.go"},
		},
	}

	// Collapsed section returns only the section row.
	collapsedSection := BuildFileTreeRows(group, true, map[string]bool{"Staged\x00": true})
	if len(collapsedSection) != 1 || !collapsedSection[0].Section || !collapsedSection[0].Collapsed || collapsedSection[0].Count != 4 {
		t.Fatalf("collapsed section = %+v", collapsedSection)
	}

	// Flat mode keeps input order at depth 0 under section.
	flat := BuildFileTreeRows(group, false, nil)
	if len(flat) != 5 || !flat[0].Section || flat[1].Label != "z.go" || flat[2].Label != "file.go" || flat[2].Depth != 0 {
		t.Fatalf("flat rows = %+v", flat)
	}

	// Tree mode sorts dirs before sorted files; collapsed subdir hides its children.
	tree := BuildFileTreeRows(group, true, map[string]bool{"Staged\x00dir:a/b": true})
	wantKeys := []string{
		"Staged\x00",
		"Staged\x00dir:a",
		"Staged\x00dir:a/b",
		"Staged\x00file:a/root.go",
		"Staged\x00file:m.go",
		"Staged\x00file:z.go",
	}
	if len(tree) != len(wantKeys) {
		t.Fatalf("tree len = %d, want %d (%+v)", len(tree), len(wantKeys), tree)
	}
	for i, wk := range wantKeys {
		if tree[i].Key != wk {
			t.Errorf("tree[%d].Key = %q, want %q", i, tree[i].Key, wk)
		}
	}
	if tree[1].Directory != "a" || tree[1].Count != 2 || tree[1].Depth != 0 || !tree[1].Staged || !tree[1].Editable {
		t.Errorf("dir a row = %+v", tree[1])
	}
	if tree[2].Directory != "a/b" || tree[2].Count != 1 || tree[2].Depth != 1 || !tree[2].Collapsed {
		t.Errorf("dir a/b row = %+v", tree[2])
	}
	if tree[3].Label != "root.go" || tree[3].Depth != 1 {
		t.Errorf("a/root.go row = %+v", tree[3])
	}
}
