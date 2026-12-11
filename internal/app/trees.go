package app

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"grove/internal/core/model"
)

type BranchTreeRow struct {
	IsDir  bool
	Key    string
	Label  string
	Path   string
	Count  int
	Depth  int
	Open   bool
	Branch model.BranchInfo
}

// BuildBranchTreeRows projects branches into nested folder/leaf rows or, when
// flatOnQuery is true and query is non-empty, a flat filtered list at Depth 0.
// In tree mode both leaves and folder rows at a given level share Depth == depth,
// with children nested at depth+1; frontends that indent folders deeper can add +1.
func BuildBranchTreeRows(branches []model.BranchInfo, prefix, keyPrefix string, baseDepth int, query string, collapsed map[string]bool, flatOnQuery bool) []BranchTreeRow {
	lowerQuery := strings.ToLower(query)
	if flatOnQuery && lowerQuery != "" {
		var rows []BranchTreeRow
		for _, b := range branches {
			if strings.Contains(strings.ToLower(b.Name), lowerQuery) {
				rows = append(rows, BranchTreeRow{
					Key:    b.FullRef,
					Label:  b.Name,
					Branch: b,
				})
			}
		}
		return rows
	}

	type leaf struct {
		label  string
		branch model.BranchInfo
	}
	type folder struct {
		children map[string]*folder
		leaves   []leaf
		count    int
	}
	root := &folder{}
	for _, b := range branches {
		if lowerQuery != "" && !strings.Contains(strings.ToLower(b.Name), lowerQuery) {
			continue
		}
		rel := strings.TrimPrefix(b.Name, prefix)
		parts := strings.Split(rel, "/")
		if len(parts) > 1 && !slices.Contains(parts, "") {
			node := root
			for _, seg := range parts[:len(parts)-1] {
				if node.children == nil {
					node.children = make(map[string]*folder)
				}
				child := node.children[seg]
				if child == nil {
					child = &folder{}
					node.children[seg] = child
				}
				child.count++
				node = child
			}
			node.leaves = append(node.leaves, leaf{label: parts[len(parts)-1], branch: b})
			continue
		}
		root.leaves = append(root.leaves, leaf{label: rel, branch: b})
	}

	var rows []BranchTreeRow
	var visit func(node *folder, dir string, depth int)
	visit = func(node *folder, dir string, depth int) {
		for _, item := range node.leaves {
			rows = append(rows, BranchTreeRow{
				Key:    item.branch.FullRef,
				Label:  item.label,
				Depth:  depth,
				Branch: item.branch,
			})
		}
		for _, name := range slices.Sorted(maps.Keys(node.children)) {
			child := node.children[name]
			path := name
			if dir != "" {
				path = dir + "/" + name
			}
			key := keyPrefix + path
			// Keep matching folders expanded while filtering so search hits stay visible.
			open := lowerQuery != "" || !collapsed[key]
			rows = append(rows, BranchTreeRow{
				IsDir: true,
				Key:   key,
				Label: name,
				Path:  path,
				Count: child.count,
				Depth: depth,
				Open:  open,
			})
			if open {
				visit(child, path, depth+1)
			}
		}
	}
	visit(root, "", baseDepth)
	return rows
}

type FileTreeGroup struct {
	Title    string
	Files    []model.FileChange
	Editable bool
	Staged   bool
}

type FileTreeRow struct {
	Key       string
	Label     string
	Directory string
	Depth     int
	Count     int
	Collapsed bool
	File      model.FileChange
	Editable  bool
	Staged    bool
	Section   bool
}

func SplitDirBase(path string) (dir, base string) {
	idx := strings.LastIndex(path, "/")
	if idx < 0 {
		return "", path
	}
	return path[:idx+1], path[idx+1:]
}

func FilterFileChanges(files []model.FileChange, lowerQuery string) []model.FileChange {
	if lowerQuery == "" {
		return files
	}
	var result []model.FileChange
	for _, f := range files {
		if strings.Contains(strings.ToLower(f.Path), lowerQuery) || strings.Contains(strings.ToLower(f.OldPath), lowerQuery) {
			result = append(result, f)
		}
	}
	return result
}

func BuildFileTreeRows(group FileTreeGroup, treeMode bool, collapsed map[string]bool) []FileTreeRow {
	var rows []FileTreeRow
	if len(group.Files) == 0 {
		return rows
	}
	prefix := group.Title + "\x00"
	if group.Title != "" {
		rows = append(rows, FileTreeRow{
			Key:       prefix,
			Label:     group.Title,
			Section:   true,
			Editable:  group.Editable,
			Count:     len(group.Files),
			Collapsed: collapsed[prefix],
		})
		if collapsed[prefix] {
			return rows
		}
	}

	addFile := func(f model.FileChange, depth int) {
		_, base := SplitDirBase(f.Path)
		rows = append(rows, FileTreeRow{
			Key:      prefix + "file:" + f.Path,
			Label:    base,
			File:     f,
			Depth:    depth,
			Editable: group.Editable,
		})
	}
	if !treeMode {
		for _, f := range group.Files {
			addFile(f, 0)
		}
		return rows
	}

	type folder struct {
		children map[string]*folder
		files    []model.FileChange
		count    int
	}
	root := &folder{}
	for _, f := range group.Files {
		dir, _ := SplitDirBase(f.Path)
		node := root
		if dir != "" {
			for name := range strings.SplitSeq(strings.TrimSuffix(dir, "/"), "/") {
				if node.children == nil {
					node.children = make(map[string]*folder)
				}
				child := node.children[name]
				if child == nil {
					child = &folder{}
					node.children[name] = child
				}
				child.count++
				node = child
			}
		}
		node.files = append(node.files, f)
	}
	var visit func(node *folder, path string, depth int)
	visit = func(node *folder, path string, depth int) {
		for _, name := range slices.Sorted(maps.Keys(node.children)) {
			child := node.children[name]
			dir := path + name
			key := prefix + "dir:" + dir
			rows = append(rows, FileTreeRow{
				Key:       key,
				Label:     name,
				Directory: dir,
				Depth:     depth,
				Count:     child.count,
				Collapsed: collapsed[key],
				Editable:  group.Editable,
				Staged:    group.Staged,
			})
			if !collapsed[key] {
				visit(child, dir+"/", depth+1)
			}
		}
		slices.SortFunc(node.files, func(a, b model.FileChange) int { return cmp.Compare(a.Path, b.Path) })
		for _, f := range node.files {
			addFile(f, depth)
		}
	}
	visit(root, "", 0)
	return rows
}
