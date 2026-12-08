package views

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type fileGroup struct {
	title    string
	files    []model.FileChange
	editable bool
	staged   bool
}

type fileTreeEntry struct {
	key, label, directory string
	depth, count          int
	collapsed             bool
	file                  model.FileChange
	editable              bool
	staged                bool
	section               bool
}

func newCollapsedFolders() *ui.Signal[map[string]bool] {
	return ui.NewSignalFunc(map[string]bool{}, maps.Equal)
}

func filterFiles(files []model.FileChange, query string) []model.FileChange {
	if query == "" {
		return files
	}
	var result []model.FileChange
	for _, f := range files {
		if strings.Contains(strings.ToLower(f.Path), query) || strings.Contains(strings.ToLower(f.OldPath), query) {
			result = append(result, f)
		}
	}
	return result
}

func fileTreeRows(group fileGroup, tree bool, collapsed map[string]bool) []fileTreeEntry {
	var rows []fileTreeEntry
	if len(group.files) == 0 {
		return rows
	}
	prefix := group.title + "\x00"
	if group.title != "" {
		rows = append(rows, fileTreeEntry{key: prefix, label: group.title, section: true, editable: group.editable,
			count: len(group.files), collapsed: collapsed[prefix]})
		if collapsed[prefix] {
			return rows
		}
	}

	addFile := func(f model.FileChange, depth int) {
		_, base := splitDirBase(f.Path)
		rows = append(rows, fileTreeEntry{key: prefix + "file:" + f.Path, label: base, file: f, depth: depth, editable: group.editable})
	}
	if !tree {
		for _, f := range group.files {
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
	for _, f := range group.files {
		dir, _ := splitDirBase(f.Path)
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
			rows = append(rows, fileTreeEntry{key: key, label: name, directory: dir, depth: depth,
				count: child.count, collapsed: collapsed[key], editable: group.editable, staged: group.staged})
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

func fileTree(read func() *ViewModel, palette func() theme.Palette, act Actions, collapsed *ui.Signal[map[string]bool], totalFiles func(*ViewModel) []model.FileChange, groups func(*ViewModel, []model.FileChange) []fileGroup, empty func(theme.Palette, *ViewModel)) {
	results := fileFilterBar(read, palette, act, totalFiles)
	fileTreeList(read, palette, act, collapsed, func() bool { return len(results()) > 0 }, func(vm *ViewModel) []fileGroup {
		return groups(vm, results())
	}, func() {
		p, vm := palette(), read()
		if len(totalFiles(vm)) == 0 {
			empty(p, vm)
		} else {
			EmptyState(p, "No matching files", "")
		}
	})
}

func fileFilterBar(read func() *ViewModel, palette func() theme.Palette, act Actions, totalFiles func(*ViewModel) []model.FileChange) func() []model.FileChange {
	search, changed := bindInputSignal(func() inputSnapshot {
		vm := read()
		return inputSnapshot{vm.FileFilter, vm.InputEdits.FileFilter}
	}, act.SetFileFilter)
	query := ui.NewMemo(func() string { return strings.ToLower(strings.TrimSpace(search.Get())) })
	results := ui.NewMemoFunc(func() []model.FileChange { return filterFiles(totalFiles(read()), query.Get()) }, slices.Equal)
	ui.Row().Style(s.Width(s.Fill), s.Height(func() s.Length { return s.Px(palette().SearchHeight + 2) }), s.NoShrink(true), s.Padding(0, 8), s.Gap(6), s.Align(s.Center),
		s.Background(func() s.Color { return palette().BgPane }), s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(func() s.Color { return palette().BorderHairline })).Children(func() {
		ui.SearchField(search).Placeholder("Filter files…").Label("Filter files").
			OnChange(changed).Style(s.Grow(1), s.MinWidth(0), s.Height(func() s.Length { return s.Px(palette().SearchHeight) }), s.Padding(0, 24, 0, 25),
			s.Radius(5), s.FontSize(func() float32 { return palette().FontCaption }), s.Background(func() s.Color { return palette().BgInput }))
		ui.Dynamic(func() {
			vm, p := read(), palette()
			label, icon := "Flat", vecFlatView
			if vm.FileTreeMode {
				label, icon = "Tree", vecTreeView
			}
			MiniAction(p, "", "Switch between folder tree and flat list", false, act.ToggleFileTreeMode, icon).Label(label)
			total, shown := len(totalFiles(vm)), len(results.Get())
			count := fmt.Sprint(total)
			if shown != total {
				count = fmt.Sprintf("%d/%d", shown, total)
			}
			telemetryNum(p, count, p.TextMuted)
		})
	})
	return results.Get
}

func fileTreeList(read func() *ViewModel, palette func() theme.Palette, act Actions, collapsed *ui.Signal[map[string]bool], hasFiles func() bool, groups func(*ViewModel) []fileGroup, empty func()) {
	width := ui.NewSignal(float32(0))
	ui.DynamicOn(hasFiles, func(hasFiles bool) {
		if !hasFiles {
			ui.Dynamic(empty)
			return
		}
		list := ui.List(func() []fileTreeEntry {
			vm, folders := read(), collapsed.Get()
			var rows []fileTreeEntry
			for _, group := range groups(vm) {
				rows = append(rows, fileTreeRows(group, vm.FileTreeMode, folders)...)
			}
			return rows
		}, func(entry fileTreeEntry) string { return entry.key }, func(entry fileTreeEntry, _ ui.ListRow) {
			if !entry.section && entry.directory == "" {
				fileChangeRow(palette, read, entry, width.Get, act)
				return
			}
			ui.Dynamic(func() {
				p := palette()
				toggleOpen := func() {
					next := maps.Clone(collapsed.Get())
					next[entry.key] = !entry.collapsed
					collapsed.Set(next)
				}
				if entry.section {
					SectionHeader(p, entry.label, -1, !entry.collapsed, toggleOpen, func() {
						Badge(p, fmt.Sprint(entry.count), p.Removed, p.RemovedBg)
					})
				} else {
					fileFolderRow(p, entry, toggleOpen, read, act)
				}
			})
		}).EstimatedRowHeight(ui.Untrack(palette).FileRowHeight).Overscan(8).OnWidth(func(w float32) { width.Set(w) }).
			Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(4, 0, 8, 0))
		ui.Watch(func() float32 { return palette().FileRowHeight }, func(h, _ float32) { list.EstimatedRowHeight(h) })
	})
}

func folderIndent(depth int) float32 {
	return 8 + float32(min(depth, 7))*theme.FileTreeIndentStep
}

func fileFolderRow(p theme.Palette, entry fileTreeEntry, toggle func(), read func() *ViewModel, act Actions) {
	dir := entry.directory
	label := "Collapse folder " + dir
	if entry.collapsed {
		label = "Expand folder " + dir
	}
	reveal := ui.NewSignal(false)
	row := ui.Row().Style(s.Height(p.ExplorerRowHeight), s.Margin(0, 4), s.Padding(0, 8, 0, folderIndent(entry.depth)),
		s.Radius(5), s.Align(s.Center), s.Gap(5), s.Hover(s.Background(p.BgHover))).
		OnHover(func(in bool) { reveal.Set(in) })
	menuLabel, symbol, tip, stage := "Stage Folder", "+", "Stage folder "+dir, act.StageFolder
	if entry.staged {
		menuLabel, symbol, tip, stage = "Unstage Folder", "−", "Unstage folder "+dir, act.UnstageFolder
	}
	blocked := func() bool { return actionsBlocked(read()) }
	if entry.editable {
		row.ContextMenu(func(m *ui.Menu) {
			m.Item(menuLabel).Disabled(blocked() || stage == nil).OnClick(func() { stage(dir) })
			if !entry.staged {
				m.Item("Discard Changes in Folder…").Danger().Disabled(blocked() || act.RequestDiscardFolder == nil).
					OnClick(func() { act.RequestDiscardFolder(dir) })
			}
		})
	}
	row.Children(func() {
		ui.ButtonBase().Label(label).Expanded(!entry.collapsed).Tooltip(dir).OnClick(toggle).
			Style(s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer)).
			Children(func() {
				vecChevron(!entry.collapsed, p.TextMuted)
				vecRepoFolder(p.TextMuted)
				ui.Text(entry.label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium),
					s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
				if entry.collapsed {
					telemetryNum(p, fmt.Sprint(entry.count), p.TextMuted)
				}
			})
		if entry.editable {
			show := func() float32 {
				if reveal.Get() {
					return 1
				}
				return 0
			}
			if stage != nil {
				MiniAction(p, symbol, tip, false, func() { stage(dir) }).Disabled(blocked).
					Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)))
			}
			if !entry.staged && act.RequestDiscardFolder != nil {
				MiniAction(p, "", "Discard folder "+dir, true, func() { act.RequestDiscardFolder(dir) }, vecClose).Disabled(blocked).
					Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)))
			}
		}
	})
}

func fileChangeRow(palette func() theme.Palette, read func() *ViewModel, entry fileTreeEntry, width func() float32, act Actions) {
	f := entry.file
	selected := func() bool {
		vm := read()
		return f.Path == vm.SelectedFilePath && (!entry.editable || vm.SelectedFileStaged == f.Staged)
	}
	background := func(hover bool) s.Color {
		p := palette()
		if selected() {
			return p.FileSelectedBg
		}
		if hover {
			return p.BgHover
		}
		return s.Transparent
	}
	pad := func() float32 {
		if read().FileTreeMode {
			return folderIndent(entry.depth) + theme.FileTreeIndentStep
		}
		return 8
	}
	tip := filePathLabel(f.OldPath, f.Path)
	reveal := ui.NewSignal(false)
	row := ui.Row().Style(s.Height(func() s.Length { return s.Px(palette().FileRowHeight) }), s.Margin(0, 4), s.Padding(func() s.Edges { return s.Pad(0, 8, 0, pad()) }), s.Gap(5),
		s.Align(s.Center), s.Radius(5), s.Background(func() s.Color { return background(reveal.Get()) })).
		OnHover(func(in bool) { reveal.Set(in) })
	copyPath := copyValue(f.Path, "relative path", act)
	row.ContextMenu(func(m *ui.Menu) {
		vm := read()
		blocked := actionsBlocked(vm)
		if entry.editable {
			if f.Staged {
				m.Item("Unstage").Disabled(blocked || act.UnstageFile == nil).OnClick(func() { act.UnstageFile(f.Path) })
			} else {
				m.Item("Stage").Disabled(blocked || act.StageFile == nil).OnClick(func() { act.StageFile(f.Path) })
				m.Item("Discard Changes…").Danger().Disabled(blocked || act.RequestDiscard == nil).
					OnClick(func() { act.RequestDiscard(f.Path) })
			}
			m.Item("Stash This File…").Disabled(blocked || act.OpenActionDialog == nil).
				OnClick(func() { act.OpenActionDialog(ActionDialog{Kind: ActionSaveStash, File: f.Path}) })
			m.Separator()
		}
		m.Item("File History").Disabled(act.FileHistory == nil).OnClick(func() { act.FileHistory(f.Path) })
		if vm.LFSStatus.Enabled || vm.LFSStatus.Installed {
			m.Submenu("Git LFS", func(sub *ui.Menu) { fileLFSMenu(sub, vm, f.Path, act) })
		}
		m.Separator()
		m.Item("Copy Relative Path").OnClick(copyPath)
		m.Item("Open in " + vm.editorLabel()).Disabled(act.OpenFileExternal == nil || vm.externalApps().Editor == "").OnClick(func() { act.OpenFileExternal(f.Path) })
		m.Item("Reveal in Finder").Disabled(act.RevealFileInFinder == nil).OnClick(func() { act.RevealFileInFinder(f.Path) })
	})
	row.Children(func() {
		activated := false
		ui.ButtonBase().AccessSelected(selected).Tooltip(tip).OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress {
				activated = entry.editable && !actionsBlocked(read()) && doubleClick(ev)
				if activated {
					toggle := act.StageFile
					if f.Staged {
						toggle = act.UnstageFile
					}
					if toggle != nil {
						toggle(f.Path)
					}
				}
			}
		}).OnClick(func() {
			if activated {
				activated = false
				return
			}
			if act.SelectFile != nil {
				act.SelectFile(f.Path, f.Staged)
			}
		}).Style(s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer)).
			Children(func() {
				ui.Dynamic(func() {
					p := palette()
					GitStatusBadge(p, f.Status)
					ui.Text(entry.label).Style(s.MinWidth(0), s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary),
						s.SingleLine(true), s.Ellipsis("…"))
					if !read().FileTreeMode {
						dir, _ := splitDirBase(f.Path)
						ui.Text(strings.TrimSuffix(dir, "/")).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption),
							s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
					} else {
						ui.Spacer()
					}
					if !entry.editable && width()-pad() >= 176 {
						fileStats(p, f.Additions, f.Deletions, p.Added, p.Removed)
					}
				})
			})

		ui.Dynamic(func() {
			if entry.editable {
				p, selected := palette(), selected()
				show := func() float32 {
					if selected || reveal.Get() {
						return 1
					}
					return 0
				}
				if f.Staged && act.UnstageFile != nil {
					MiniAction(p, "−", "Unstage "+f.Path, false, func() { act.UnstageFile(f.Path) }).
						Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)))
				}
				if !f.Staged && act.StageFile != nil {
					MiniAction(p, "+", "Stage "+f.Path, false, func() { act.StageFile(f.Path) }).
						Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)))
				}
				if !f.Staged && act.RequestDiscard != nil {
					MiniAction(p, "", "Discard "+f.Path, true, func() { act.RequestDiscard(f.Path) }, vecClose).
						Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)))
				}
			}
		})
	})
}

func fileLFSMenu(menu *ui.Menu, vm *ViewModel, path string, act Actions) {
	pattern := filepath.Base(path)
	if ext := filepath.Ext(path); ext != "" {
		pattern = "*" + ext
	}
	blocked := actionsBlocked(vm) || vm.LFSBusy
	tracked := vm.IsLFSPatternTracked(pattern)
	locked := slices.ContainsFunc(vm.LFSLocks, func(lock model.LFSLock) bool { return lock.Path == path })
	menu.Item("Pull LFS File").Disabled(blocked || !vm.LFSStatus.Enabled || act.LFSPullFile == nil).
		OnClick(func() { act.LFSPullFile(path) })
	label := "Track Pattern (" + pattern + ")"
	if tracked {
		label = "Already Tracked (" + pattern + ")"
	}
	menu.Item(label).Disabled(blocked || tracked || !vm.LFSStatus.Installed || act.LFSTrack == nil).
		OnClick(func() { act.LFSTrack(pattern) })
	menu.Separator()
	menu.Item("Lock File").Disabled(blocked || !vm.LFSStatus.Enabled || locked || act.LFSLock == nil).
		OnClick(func() { act.LFSLock(path) })
	menu.Item("Unlock File").Disabled(blocked || !vm.LFSStatus.Enabled || vm.LFSLocksLoaded && !locked || act.LFSUnlock == nil).
		OnClick(func() { act.LFSUnlock(path, false) })
}

func filePathLabel(oldPath, path string) string {
	if oldPath != "" && oldPath != path {
		return oldPath + " → " + path
	}
	return path
}

func fileStats(p theme.Palette, additions, deletions int, add, remove s.Color) {
	if additions > 0 {
		telemetryNum(p, fmt.Sprintf("+%d", additions), add)
	}
	if deletions > 0 {
		telemetryNum(p, fmt.Sprintf("−%d", deletions), remove)
	}
}
