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

func sameFileChanges(a, b []model.FileChange) bool {
	if len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0]) {
		return true
	}
	return slices.Equal(a, b)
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
	type filterCacheKey struct {
		ptr   *model.FileChange
		n     int
		query string
	}
	var lastFilterKey filterCacheKey
	var lastFilterRes []model.FileChange
	var hasFilterCache bool
	results := ui.NewMemoFunc(func() []model.FileChange {
		files := totalFiles(read())
		q := query.Get()
		var ptr *model.FileChange
		if len(files) > 0 {
			ptr = &files[0]
		}
		key := filterCacheKey{ptr: ptr, n: len(files), query: q}
		if hasFilterCache && key == lastFilterKey {
			return lastFilterRes
		}
		res := filterFiles(files, q)
		lastFilterKey, lastFilterRes, hasFilterCache = key, res, true
		return res
	}, sameFileChanges)
	ui.Row().Style(s.Width(s.Fill), s.Height(func() s.Length { return s.Px(palette().SearchHeight + 2) }), s.NoShrink(true), s.Padding(0, 8), s.Gap(6), s.Align(s.Center),
		s.Background(func() s.Color { return palette().BgPane }), s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(func() s.Color { return palette().BorderHairline })).Children(func() {
		ui.SearchField(search).Placeholder("Filter files…").Label("Filter files").
			OnChange(changed).Style(s.Grow(1), s.MinWidth(0), s.Height(func() s.Length { return s.Px(palette().SearchHeight) }), s.Padding(0, 24, 0, 25),
			s.Radius(5), s.FontSize(func() float32 { return palette().FontCaption }), s.Background(func() s.Color { return palette().BgInput }))
		type filterBarKey struct {
			palette  theme.Palette
			treeMode bool
			total    int
			shown    int
		}
		ui.DynamicOn(func() filterBarKey {
			vm := read()
			return filterBarKey{
				palette:  palette(),
				treeMode: vm.FileTreeMode,
				total:    len(totalFiles(vm)),
				shown:    len(results.Get()),
			}
		}, func(key filterBarKey) {
			p := key.palette
			label, tip, icon := "Flat", "Switch to folder tree", vecFlatView
			if key.treeMode {
				label, tip = "Tree", "Switch to flat file list"
				icon = func(s.Color) ui.Element { return vecTreeView(p.Accent) }
			}
			toggle := MiniAction(p, "", tip, false, act.ToggleFileTreeMode, icon).Label(label).AccessSelected(key.treeMode)
			if key.treeMode {
				toggle.Style(s.Background(p.AccentSubtle), s.Hover(s.Background(p.Accent.Alpha(0.18))))
			}
			count := fmt.Sprint(key.total)
			if key.shown != key.total {
				count = fmt.Sprintf("%d/%d", key.shown, key.total)
			}
			telemetryNum(p, count, p.TextMuted)
		})
	})
	return results.Get
}

type fileTreeHandle struct {
	focusWithin func() bool
	selectAll   func()
}

type fileTreeNav struct {
	rows       func() []fileTreeEntry
	anchorKey  string
	cursorKey  string
	editable   bool
	staged     bool
	toggleDir  func(entry fileTreeEntry)
	selectRow  func(entry fileTreeEntry, mods ui.Modifiers)
	ensureRow  func(entry fileTreeEntry)
	selectAll  func()
	copyPaths  func() bool
	activePane func() bool
}

func fileTreeList(read func() *ViewModel, palette func() theme.Palette, act Actions, collapsed *ui.Signal[map[string]bool], hasFiles func() bool, groups func(*ViewModel) []fileGroup, empty func()) fileTreeHandle {
	width := ui.NewSignal(float32(0))
	ctx := ui.Current()
	var lastTreeMode bool
	var lastTreeFolders map[string]bool
	var lastTreeGroups []fileGroup
	var lastTreeRows []fileTreeEntry
	var hasLastTree bool
	rowsMemo := ui.NewMemoFunc(func() []fileTreeEntry {
		vm, folders := read(), collapsed.Get()
		gs := groups(vm)
		if hasLastTree && vm.FileTreeMode == lastTreeMode && maps.Equal(folders, lastTreeFolders) && len(gs) == len(lastTreeGroups) {
			same := true
			for i := range gs {
				if gs[i].title != lastTreeGroups[i].title || gs[i].editable != lastTreeGroups[i].editable ||
					!sameFileChanges(gs[i].files, lastTreeGroups[i].files) {
					same = false
					break
				}
			}
			if same {
				return lastTreeRows
			}
		}
		var rows []fileTreeEntry
		for _, group := range gs {
			rows = append(rows, fileTreeRows(group, vm.FileTreeMode, folders)...)
		}
		hasLastTree = true
		lastTreeMode = vm.FileTreeMode
		lastTreeFolders = maps.Clone(folders)
		lastTreeGroups = gs
		lastTreeRows = rows
		return rows
	}, func(a, b []fileTreeEntry) bool {
		if len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0]) {
			return true
		}
		return slices.Equal(a, b)
	})
	var scrollTo func(int)
	toggleDir := func(entry fileTreeEntry) {
		next := maps.Clone(collapsed.Get())
		next[entry.key] = !entry.collapsed
		collapsed.Set(next)
	}
	nav := &fileTreeNav{
		rows:      rowsMemo.Get,
		toggleDir: toggleDir,
	}
	updateMeta := func(rows []fileTreeEntry) (editable, staged bool) {
		for _, r := range rows {
			if r.editable {
				return true, r.staged || r.file.Staged
			}
		}
		return false, false
	}
	rowSelected := func(vm *ViewModel, r fileTreeEntry) bool {
		if r.section {
			return false
		}
		if r.directory != "" {
			return r.editable && vm.IsChangeFolderSelected(r.directory, r.staged)
		}
		if r.editable {
			return vm.IsChangeFileSelected(r.file.Path, r.file.Staged)
		}
		return r.file.Path == vm.SelectedFilePath
	}
	isSelectableRow := func(r fileTreeEntry, editableList bool) bool {
		if r.section {
			return false
		}
		if editableList {
			return r.editable
		}
		return r.directory == ""
	}
	currentSelectionSets := func(vm *ViewModel, staged bool) (files, folders []string) {
		if vm.HasMultiChangeSelection() {
			if vm.SelectedChangeStaged != staged {
				return nil, nil
			}
			return slices.Clone(vm.SelectedChangeFiles), slices.Clone(vm.SelectedChangeFolders)
		}
		if vm.FileTreeMode && vm.SelectedFolderPath != "" && vm.SelectedFolderStaged == staged {
			return nil, []string{vm.SelectedFolderPath}
		}
		if vm.SelectedFilePath != "" && vm.SelectedFileStaged == staged {
			return []string{vm.SelectedFilePath}, nil
		}
		return nil, nil
	}
	nav.selectRow = func(entry fileTreeEntry, mods ui.Modifiers) {
		if entry.section {
			return
		}
		if !entry.editable {
			nav.anchorKey, nav.cursorKey = entry.key, entry.key
			if entry.directory == "" && act.SelectFile != nil {
				act.SelectFile(entry.file.Path, entry.file.Staged)
			}
			return
		}
		staged := entry.staged
		if entry.directory == "" {
			staged = entry.file.Staged
		}
		vm := read()
		if mods&ui.Cmd != 0 && act.SetChangeSelection != nil {
			files, folders := currentSelectionSets(vm, staged)
			lead := vm.SelectedFilePath
			if entry.directory != "" {
				if idx := slices.Index(folders, entry.directory); idx >= 0 {
					folders = slices.Delete(folders, idx, idx+1)
				} else {
					folders = append(folders, entry.directory)
				}
			} else {
				if idx := slices.Index(files, entry.file.Path); idx >= 0 {
					files = slices.Delete(files, idx, idx+1)
					if lead == entry.file.Path {
						lead = ""
					}
				} else {
					files = append(files, entry.file.Path)
					lead = entry.file.Path
				}
			}
			if lead != "" && !slices.Contains(files, lead) {
				lead = ""
			}
			if lead == "" && len(files) > 0 {
				lead = files[len(files)-1]
			}
			nav.anchorKey, nav.cursorKey = entry.key, entry.key
			act.SetChangeSelection(files, folders, staged, lead)
			return
		}
		if mods&ui.Shift != 0 && act.SetChangeSelection != nil {
			rows := rowsMemo.Get()
			targetIdx := slices.IndexFunc(rows, func(r fileTreeEntry) bool { return r.key == entry.key })
			anchorIdx := -1
			if nav.anchorKey != "" {
				anchorIdx = slices.IndexFunc(rows, func(r fileTreeEntry) bool { return r.key == nav.anchorKey && r.editable })
			}
			if anchorIdx < 0 {
				anchorIdx = slices.IndexFunc(rows, func(r fileTreeEntry) bool { return r.editable && rowSelected(vm, r) })
			}
			if targetIdx >= 0 && anchorIdx >= 0 {
				lo, hi := min(anchorIdx, targetIdx), max(anchorIdx, targetIdx)
				var files, folders []string
				lead := ""
				for _, r := range rows[lo : hi+1] {
					if !r.editable {
						continue
					}
					if r.directory != "" {
						folders = append(folders, r.directory)
					} else {
						files = append(files, r.file.Path)
					}
				}
				if entry.directory == "" {
					lead = entry.file.Path
				} else if len(files) > 0 {
					lead = files[len(files)-1]
				}
				nav.cursorKey = entry.key
				if nav.anchorKey == "" {
					nav.anchorKey = rows[anchorIdx].key
				}
				act.SetChangeSelection(files, folders, staged, lead)
				return
			}
		}
		nav.anchorKey, nav.cursorKey = entry.key, entry.key
		if entry.directory != "" {
			if act.SelectFolder != nil {
				act.SelectFolder(entry.directory, staged)
			}
		} else if act.SelectFile != nil {
			act.SelectFile(entry.file.Path, staged)
		}
	}
	nav.ensureRow = func(entry fileTreeEntry) {
		if !entry.editable || entry.section {
			return
		}
		vm := read()
		if rowSelected(vm, entry) {
			return
		}
		nav.selectRow(entry, 0)
	}
	nav.selectAll = func() {
		if act.SetChangeSelection == nil {
			return
		}
		rows := rowsMemo.Get()
		editable, staged := updateMeta(rows)
		if !editable {
			return
		}
		var files, folders []string
		for _, r := range rows {
			if !r.editable {
				continue
			}
			if r.directory != "" {
				folders = append(folders, r.directory)
			} else {
				files = append(files, r.file.Path)
			}
		}
		if len(files) == 0 && len(folders) == 0 {
			return
		}
		lead := ""
		if len(files) > 0 {
			lead = files[0]
		}
		for _, r := range rows {
			if r.editable {
				nav.anchorKey = r.key
				break
			}
		}
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i].editable {
				nav.cursorKey = rows[i].key
				break
			}
		}
		act.SetChangeSelection(files, folders, staged, lead)
	}
	nav.copyPaths = func() bool {
		vm := read()
		rows := rowsMemo.Get()
		editable, _ := updateMeta(rows)
		if editable {
			paths, _, _ := vm.ResolveSelectedChangeFiles()
			if len(paths) == 0 {
				return false
			}
			label := "relative path"
			if len(paths) > 1 {
				label = fmt.Sprintf("%d relative paths", len(paths))
			}
			ctx.WriteClipboard(strings.Join(paths, "\n"))
			if act.ShowCopied != nil {
				act.ShowCopied(label)
			}
			return true
		}
		if vm.SelectedFilePath != "" {
			ctx.WriteClipboard(vm.SelectedFilePath)
			if act.ShowCopied != nil {
				act.ShowCopied("relative path")
			}
			return true
		}
		return false
	}

	var container ui.Element
	container = ui.Column().Focusable().FocusRing(false).
		Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).
		OnKey(func(key ui.KeyEvent) bool {
			if ctx.FocusTakesText() {
				return false
			}
			vm := read()
			if workspaceModalOpen(vm) {
				return false
			}
			rows := rowsMemo.Get()
			editable, _ := updateMeta(rows)
			switch {
			case key.Mods == ui.Cmd && key.Key == ui.KeyA && editable:
				nav.selectAll()
				return true
			case key.Mods == ui.Cmd && key.Key == ui.KeyC:
				return nav.copyPaths()
			case key.Mods == 0 && key.Key == ui.KeySpace && editable && container.Focused():
				return stageSelectedChanges(vm, act)
			case (key.Key == ui.KeyUp || key.Key == ui.KeyDown) && (key.Mods == 0 || (key.Mods == ui.Shift && editable)):
				var selectable []int
				for i, r := range rows {
					if isSelectableRow(r, editable) {
						selectable = append(selectable, i)
					}
				}
				if len(selectable) == 0 {
					return false
				}
				curPos := -1
				if nav.cursorKey != "" {
					curPos = slices.IndexFunc(selectable, func(idx int) bool { return rows[idx].key == nav.cursorKey })
				}
				if curPos < 0 {
					curPos = slices.IndexFunc(selectable, func(idx int) bool { return rowSelected(vm, rows[idx]) })
				}
				var nextPos int
				if curPos < 0 {
					if key.Key == ui.KeyUp {
						nextPos = len(selectable) - 1
					} else {
						nextPos = 0
					}
				} else if key.Key == ui.KeyUp {
					nextPos = max(0, curPos-1)
				} else {
					nextPos = min(len(selectable)-1, curPos+1)
				}
				targetIdx := selectable[nextPos]
				container.Focus()
				nav.selectRow(rows[targetIdx], key.Mods)
				if scrollTo != nil {
					scrollTo(targetIdx)
				}
				return true
			case (key.Key == ui.KeyLeft || key.Key == ui.KeyRight) && key.Mods == 0 && vm.FileTreeMode && editable:
				curIdx := -1
				if nav.cursorKey != "" {
					curIdx = slices.IndexFunc(rows, func(r fileTreeEntry) bool { return r.key == nav.cursorKey })
				}
				if curIdx < 0 {
					curIdx = slices.IndexFunc(rows, func(r fileTreeEntry) bool { return rowSelected(vm, r) })
				}
				if curIdx < 0 {
					return false
				}
				cur := rows[curIdx]
				if key.Key == ui.KeyLeft {
					if cur.directory != "" && !cur.collapsed {
						container.Focus()
						toggleDir(cur)
						return true
					}
					if cur.depth > 0 {
						for i := curIdx - 1; i >= 0; i-- {
							if rows[i].directory != "" && rows[i].editable && rows[i].depth == cur.depth-1 {
								container.Focus()
								nav.selectRow(rows[i], 0)
								if scrollTo != nil {
									scrollTo(i)
								}
								return true
							}
						}
					}
					return true
				}
				if cur.directory != "" {
					if cur.collapsed {
						container.Focus()
						toggleDir(cur)
						return true
					}
					if curIdx+1 < len(rows) && rows[curIdx+1].editable && rows[curIdx+1].depth == cur.depth+1 {
						container.Focus()
						nav.selectRow(rows[curIdx+1], 0)
						if scrollTo != nil {
							scrollTo(curIdx + 1)
						}
					}
					return true
				}
			}
			return false
		})
	nav.activePane = ui.NewMemo(func() bool { return ctx.WindowActive().Get() && container.FocusWithin() }).Get
	container.Children(func() {
		ui.DynamicOn(hasFiles, func(hasFiles bool) {
			if !hasFiles {
				scrollTo = nil
				ui.Dynamic(empty)
				return
			}
			rowHeight := func() float32 {
				p := palette()
				if !read().FileTreeMode || p.FileRowHeight == p.ExplorerRowHeight {
					return p.FileRowHeight
				}
				return 0
			}
			list := ui.List(rowsMemo.Get, func(entry fileTreeEntry) string { return entry.key }, func(entry fileTreeEntry, _ ui.ListRow) {
				if !entry.section && entry.directory == "" {
					fileChangeRow(palette, read, entry, width.Get, act, nav)
					return
				}
				ui.DynamicOn(palette, func(p theme.Palette) {
					toggleOpen := func() { toggleDir(entry) }
					if entry.section {
						SectionHeader(p, entry.label, -1, !entry.collapsed, toggleOpen, func() {
							Badge(p, fmt.Sprint(entry.count), p.Removed, p.RemovedBg)
						})
					} else {
						fileFolderRow(p, entry, toggleOpen, read, act, nav)
					}
				})
			}).RowHeight(ui.Untrack(rowHeight)).EstimatedRowHeight(ui.Untrack(palette).FileRowHeight).Overscan(8).OnWidth(func(w float32) { width.Set(w) }).
				Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(4, 0, 8, 0))
			scrollTo = func(i int) { list.ScrollTo(i, 0) }
			ui.Watch(rowHeight, func(h, _ float32) { list.RowHeight(h) })
			ui.Watch(func() float32 { return palette().FileRowHeight }, func(h, _ float32) { list.EstimatedRowHeight(h) })
		})
	})
	return fileTreeHandle{
		focusWithin: container.FocusWithin,
		selectAll:   nav.selectAll,
	}
}

func folderIndent(depth int) float32 {
	return 8 + float32(min(depth, 7))*theme.FileTreeIndentStep
}

func batchChangeContextMenu(m *ui.Menu, vm *ViewModel, act Actions, copyPaths func() bool) bool {
	if !vm.HasMultiChangeSelection() {
		return false
	}
	paths, staged, label := vm.ResolveSelectedChangeFiles()
	if len(paths) <= 1 {
		return false
	}
	blocked := actionsBlocked(vm)
	if staged {
		m.Item(fmt.Sprintf("Unstage %d Files", len(paths))).Disabled(blocked || act.UnstageFiles == nil).
			OnClick(func() { act.UnstageFiles(paths) })
	} else {
		m.Item(fmt.Sprintf("Stage %d Files", len(paths))).Disabled(blocked || act.StageFiles == nil).
			OnClick(func() { act.StageFiles(paths) })
		m.Item(fmt.Sprintf("Discard %d Files…", len(paths))).Danger().Disabled(blocked || act.RequestDiscardFiles == nil).
			OnClick(func() { act.RequestDiscardFiles(paths, label) })
	}
	m.Separator()
	m.Item("Copy Relative Paths").OnClick(func() {
		if copyPaths != nil {
			copyPaths()
		}
	})
	return true
}

func fileFolderRow(p theme.Palette, entry fileTreeEntry, toggle func(), read func() *ViewModel, act Actions, navs ...*fileTreeNav) {
	var nav *fileTreeNav
	if len(navs) > 0 {
		nav = navs[0]
	}
	dir := entry.directory
	label := "Collapse folder " + dir
	if entry.collapsed {
		label = "Expand folder " + dir
	}
	selected := func() bool {
		if !entry.editable {
			return false
		}
		return read().IsChangeFolderSelected(dir, entry.staged)
	}
	active := func() bool { return nav == nil || paneActive(nav.activePane) }
	reveal := ui.NewSignal(false)
	background := func() s.Color {
		if selected() {
			if active() {
				return p.FileSelectedBg
			}
			return p.BgSelectedInactive
		}
		if reveal.Get() {
			return p.BgHover
		}
		return s.Transparent
	}
	ctx := ui.Current()
	row := ui.Row().Style(s.Height(p.ExplorerRowHeight), s.Margin(0, 4), s.Padding(0, 8, 0, folderIndent(entry.depth)),
		s.Radius(5), s.Align(s.Center), s.Gap(5), s.Background(background)).
		OnHover(func(in bool) { reveal.Set(in) })
	menuLabel, symbol, tip, stage := "Stage Folder", "+", "Stage folder "+dir, act.StageFolder
	if entry.staged {
		menuLabel, symbol, tip, stage = "Unstage Folder", "−", "Unstage folder "+dir, act.UnstageFolder
	}
	blocked := func() bool { return actionsBlocked(read()) }
	if entry.editable {
		row.ContextMenu(func(m *ui.Menu) {
			vm := read()
			if nav != nil {
				if vm.IsChangeFolderSelected(dir, entry.staged) && batchChangeContextMenu(m, vm, act, nav.copyPaths) {
					return
				}
				nav.ensureRow(entry)
			}
			m.Item(menuLabel).Disabled(blocked() || stage == nil).OnClick(func() { stage(dir) })
			if !entry.staged {
				m.Item("Discard Changes in Folder…").Danger().Disabled(blocked() || act.RequestDiscardFolder == nil).
					OnClick(func() { act.RequestDiscardFolder(dir) })
			}
		})
	}
	row.Children(func() {
		if entry.editable {
			ui.ButtonBase().Label(label).Expanded(!entry.collapsed).Tooltip(label).OnClick(toggle).
				Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
					s.Radius(theme.RadiusSm), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgControl))).
				Children(func() {
					vecChevron(!entry.collapsed, p.TextMuted)
				})
			activated := false
			folderBtn := ui.ButtonBase().Label("Folder "+dir).AccessSelected(selected).OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress {
					activated = !blocked() && doubleClick(ev)
					if activated && stage != nil {
						stage(dir)
					}
				}
			}).OnClick(func() {
				if activated {
					activated = false
					return
				}
				if nav != nil {
					nav.selectRow(entry, ctx.Modifiers())
				} else if act.SelectFolder != nil {
					act.SelectFolder(dir, entry.staged)
				}
			}).OnKey(func(key ui.KeyEvent) bool {
				if key.Mods == 0 && key.Key == ui.KeySpace && !ctx.FocusTakesText() {
					return stageSelectedChanges(read(), act)
				}
				return false
			}).Style(s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer))
			if dir != entry.label {
				folderBtn.Tooltip(dir)
			}
			folderBtn.Children(func() {
				vecRepoFolder(p.TextMuted)
				nameText := ui.Text(entry.label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium),
					s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
				if dir == entry.label {
					nameText.TooltipTruncated()
				}
				if entry.collapsed {
					telemetryNum(p, fmt.Sprint(entry.count), p.TextMuted)
				}
			})
			show := func() float32 {
				if selected() || reveal.Get() {
					return 1
				}
				return 0
			}
			if stage != nil {
				MiniAction(p, symbol, tip, false, func() { stage(dir) }).Disabled(blocked).
					Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)), miniActionTransition())
			}
			if !entry.staged && act.RequestDiscardFolder != nil {
				MiniAction(p, "", "Discard folder "+dir, true, func() { act.RequestDiscardFolder(dir) }, vecClose).Disabled(blocked).
					Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)), miniActionTransition())
			}
			selectionRail(3, func() s.Color {
				if selected() && active() {
					return p.Accent
				}
				return s.Transparent
			})
			return
		}
		roFolderBtn := ui.ButtonBase().Label(label).Expanded(!entry.collapsed).OnClick(toggle).
			Style(s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer))
		if dir != entry.label {
			roFolderBtn.Tooltip(dir)
		}
		roFolderBtn.Children(func() {
			vecChevron(!entry.collapsed, p.TextMuted)
			vecRepoFolder(p.TextMuted)
			nameText := ui.Text(entry.label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium),
				s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			if dir == entry.label {
				nameText.TooltipTruncated()
			}
			if entry.collapsed {
				telemetryNum(p, fmt.Sprint(entry.count), p.TextMuted)
			}
		})
	})
}

func fileChangeRow(palette func() theme.Palette, read func() *ViewModel, entry fileTreeEntry, width func() float32, act Actions, navs ...*fileTreeNav) {
	var nav *fileTreeNav
	if len(navs) > 0 {
		nav = navs[0]
	}
	f := entry.file
	selected := func() bool {
		vm := read()
		if entry.editable {
			return vm.IsChangeFileSelected(f.Path, f.Staged)
		}
		return f.Path == vm.SelectedFilePath
	}
	active := func() bool { return nav == nil || paneActive(nav.activePane) }
	background := func(hover bool) s.Color {
		p := palette()
		if selected() {
			if active() {
				return p.FileSelectedBg
			}
			return p.BgSelectedInactive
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
	ctx := ui.Current()
	reveal := ui.NewSignal(false)
	row := ui.Row().Style(s.Height(func() s.Length { return s.Px(palette().FileRowHeight) }), s.Margin(0, 4), s.Padding(func() s.Edges { return s.Pad(0, 8, 0, pad()) }), s.Gap(5),
		s.Align(s.Center), s.Radius(5), s.Background(func() s.Color { return background(reveal.Get()) })).
		OnHover(func(in bool) { reveal.Set(in) })
	copyPath := copyValue(f.Path, "relative path", act)
	row.ContextMenu(func(m *ui.Menu) {
		vm := read()
		blocked := actionsBlocked(vm)
		if entry.editable {
			if nav != nil {
				if vm.IsChangeFileSelected(f.Path, f.Staged) && batchChangeContextMenu(m, vm, act, nav.copyPaths) {
					return
				}
				nav.ensureRow(entry)
			}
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
		renamed := f.OldPath != "" && f.OldPath != f.Path
		rowTip := func() string {
			if renamed || (read().FileTreeMode && tip != entry.label) {
				return tip
			}
			return ""
		}
		btn := ui.ButtonBase().AccessSelected(selected).Tooltip(rowTip).OnPointer(func(ev ui.PointerEvent) {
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
			if nav != nil {
				nav.selectRow(entry, ctx.Modifiers())
			} else if act.SelectFile != nil {
				act.SelectFile(f.Path, f.Staged)
			}
		})
		if entry.editable {
			btn = btn.OnKey(func(key ui.KeyEvent) bool {
				if key.Mods == 0 && key.Key == ui.KeySpace && !ctx.FocusTakesText() {
					return stageSelectedChanges(read(), act)
				}
				return false
			})
		}
		type fileRowBodyKey struct {
			palette   theme.Palette
			treeMode  bool
			showStats bool
		}
		btn.Style(s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer)).
			Children(func() {
				ui.DynamicOn(func() fileRowBodyKey {
					return fileRowBodyKey{
						palette:   palette(),
						treeMode:  read().FileTreeMode,
						showStats: !entry.editable && width()-pad() >= 176,
					}
				}, func(key fileRowBodyKey) {
					p, treeMode := key.palette, key.treeMode
					GitStatusBadge(p, f.Status)
					nameText := ui.Text(entry.label).Style(s.MinWidth(0), s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary),
						s.SingleLine(true), s.Ellipsis("…"))
					if !renamed && (!treeMode || tip == entry.label) {
						nameText.TooltipTruncated()
					}
					if !treeMode {
						dir, _ := splitDirBase(f.Path)
						dirText := ui.Text(strings.TrimSuffix(dir, "/")).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption),
							s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
						if !renamed {
							dirText.TooltipTruncated()
						}
					} else {
						ui.Spacer()
					}
					if key.showStats {
						fileStats(p, f.Additions, f.Deletions, p.Added, p.Removed)
					}
				})
			})

		if entry.editable {
			show := func() float32 {
				if selected() || reveal.Get() {
					return 1
				}
				return 0
			}
			ui.DynamicOn(palette, func(p theme.Palette) {
				if f.Staged && act.UnstageFile != nil {
					MiniAction(p, "−", "Unstage "+f.Path, false, func() { act.UnstageFile(f.Path) }).
						Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)), miniActionTransition())
				}
				if !f.Staged && act.StageFile != nil {
					MiniAction(p, "+", "Stage "+f.Path, false, func() { act.StageFile(f.Path) }).
						Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)), miniActionTransition())
				}
				if !f.Staged && act.RequestDiscard != nil {
					MiniAction(p, "", "Discard "+f.Path, true, func() { act.RequestDiscard(f.Path) }, vecClose).
						Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)), miniActionTransition())
				}
			})
		}
		selectionRail(3, func() s.Color {
			if selected() && active() {
				return palette().Accent
			}
			return s.Transparent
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
