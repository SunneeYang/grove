package views

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type fileGroup = app.FileTreeGroup
type fileTreeEntry = app.FileTreeRow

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
	return app.FilterFileChanges(files, query)
}

func fileTreeRows(group fileGroup, tree bool, collapsed map[string]bool) []fileTreeEntry {
	return app.BuildFileTreeRows(group, tree, collapsed)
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
	splits     *SplitState
}

func fileTreeList(read func() *ViewModel, palette func() theme.Palette, act Actions, collapsed *ui.Signal[map[string]bool], hasFiles func() bool, groups func(*ViewModel) []fileGroup, empty func(), splitsOpt ...*SplitState) fileTreeHandle {
	var splits *SplitState
	if len(splitsOpt) > 0 {
		splits = splitsOpt[0]
	}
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
				if gs[i].Title != lastTreeGroups[i].Title || gs[i].Editable != lastTreeGroups[i].Editable ||
					!sameFileChanges(gs[i].Files, lastTreeGroups[i].Files) {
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
		next[entry.Key] = !entry.Collapsed
		collapsed.Set(next)
	}
	nav := &fileTreeNav{
		rows:      rowsMemo.Get,
		toggleDir: toggleDir,
		splits:    splits,
	}
	updateMeta := func(rows []fileTreeEntry) (editable, staged bool) {
		for _, r := range rows {
			if r.Editable {
				return true, r.Staged || r.File.Staged
			}
		}
		return false, false
	}
	rowSelected := func(vm *ViewModel, r fileTreeEntry) bool {
		if r.Section {
			return false
		}
		if r.Directory != "" {
			return r.Editable && vm.IsChangeFolderSelected(r.Directory, r.Staged)
		}
		if r.Editable {
			return vm.IsChangeFileSelected(r.File.Path, r.File.Staged)
		}
		return r.File.Path == vm.SelectedFilePath
	}
	isSelectableRow := func(r fileTreeEntry, editableList bool) bool {
		if r.Section {
			return false
		}
		if editableList {
			return r.Editable
		}
		return r.Directory == ""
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
		if entry.Section {
			return
		}
		if !entry.Editable {
			nav.anchorKey, nav.cursorKey = entry.Key, entry.Key
			if entry.Directory == "" && act.SelectFile != nil {
				act.SelectFile(entry.File.Path, entry.File.Staged)
			}
			return
		}
		staged := entry.Staged
		if entry.Directory == "" {
			staged = entry.File.Staged
		}
		vm := read()
		if mods&ui.Cmd != 0 && act.SetChangeSelection != nil {
			files, folders := currentSelectionSets(vm, staged)
			lead := vm.SelectedFilePath
			if entry.Directory != "" {
				if idx := slices.Index(folders, entry.Directory); idx >= 0 {
					folders = slices.Delete(folders, idx, idx+1)
				} else {
					folders = append(folders, entry.Directory)
				}
			} else {
				if idx := slices.Index(files, entry.File.Path); idx >= 0 {
					files = slices.Delete(files, idx, idx+1)
					if lead == entry.File.Path {
						lead = ""
					}
				} else {
					files = append(files, entry.File.Path)
					lead = entry.File.Path
				}
			}
			if lead != "" && !slices.Contains(files, lead) {
				lead = ""
			}
			if lead == "" && len(files) > 0 {
				lead = files[len(files)-1]
			}
			nav.anchorKey, nav.cursorKey = entry.Key, entry.Key
			act.SetChangeSelection(files, folders, staged, lead)
			return
		}
		if mods&ui.Shift != 0 && act.SetChangeSelection != nil {
			rows := rowsMemo.Get()
			targetIdx := slices.IndexFunc(rows, func(r fileTreeEntry) bool { return r.Key == entry.Key })
			anchorIdx := -1
			if nav.anchorKey != "" {
				anchorIdx = slices.IndexFunc(rows, func(r fileTreeEntry) bool { return r.Key == nav.anchorKey && r.Editable })
			}
			if anchorIdx < 0 {
				anchorIdx = slices.IndexFunc(rows, func(r fileTreeEntry) bool { return r.Editable && rowSelected(vm, r) })
			}
			if targetIdx >= 0 && anchorIdx >= 0 {
				lo, hi := min(anchorIdx, targetIdx), max(anchorIdx, targetIdx)
				var files, folders []string
				lead := ""
				for _, r := range rows[lo : hi+1] {
					if !r.Editable {
						continue
					}
					if r.Directory != "" {
						folders = append(folders, r.Directory)
					} else {
						files = append(files, r.File.Path)
					}
				}
				if entry.Directory == "" {
					lead = entry.File.Path
				} else if len(files) > 0 {
					lead = files[len(files)-1]
				}
				nav.cursorKey = entry.Key
				if nav.anchorKey == "" {
					nav.anchorKey = rows[anchorIdx].Key
				}
				act.SetChangeSelection(files, folders, staged, lead)
				return
			}
		}
		nav.anchorKey, nav.cursorKey = entry.Key, entry.Key
		if entry.Directory != "" {
			if act.SelectFolder != nil {
				act.SelectFolder(entry.Directory, staged)
			}
		} else if act.SelectFile != nil {
			act.SelectFile(entry.File.Path, staged)
		}
	}
	nav.ensureRow = func(entry fileTreeEntry) {
		if !entry.Editable || entry.Section {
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
			if !r.Editable {
				continue
			}
			if r.Directory != "" {
				folders = append(folders, r.Directory)
			} else {
				files = append(files, r.File.Path)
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
			if r.Editable {
				nav.anchorKey = r.Key
				break
			}
		}
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i].Editable {
				nav.cursorKey = rows[i].Key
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
					curPos = slices.IndexFunc(selectable, func(idx int) bool { return rows[idx].Key == nav.cursorKey })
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
					curIdx = slices.IndexFunc(rows, func(r fileTreeEntry) bool { return r.Key == nav.cursorKey })
				}
				if curIdx < 0 {
					curIdx = slices.IndexFunc(rows, func(r fileTreeEntry) bool { return rowSelected(vm, r) })
				}
				if curIdx < 0 {
					return false
				}
				cur := rows[curIdx]
				if key.Key == ui.KeyLeft {
					if cur.Directory != "" && !cur.Collapsed {
						container.Focus()
						toggleDir(cur)
						return true
					}
					if cur.Depth > 0 {
						for i := curIdx - 1; i >= 0; i-- {
							if rows[i].Directory != "" && rows[i].Editable && rows[i].Depth == cur.Depth-1 {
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
				if cur.Directory != "" {
					if cur.Collapsed {
						container.Focus()
						toggleDir(cur)
						return true
					}
					if curIdx+1 < len(rows) && rows[curIdx+1].Editable && rows[curIdx+1].Depth == cur.Depth+1 {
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
			list := ui.List(rowsMemo.Get, func(entry fileTreeEntry) string { return entry.Key }, func(entry fileTreeEntry, _ ui.ListRow) {
				if !entry.Section && entry.Directory == "" {
					fileChangeRow(palette, read, entry, width.Get, act, nav)
					return
				}
				ui.DynamicOn(palette, func(p theme.Palette) {
					toggleOpen := func() { toggleDir(entry) }
					if entry.Section {
						SectionHeader(p, entry.Label, -1, !entry.Collapsed, toggleOpen, func() {
							Badge(p, fmt.Sprint(entry.Count), p.Modified, p.Modified.Alpha(0.14))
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
	stageBlocked := changesWriteBlocked(vm)
	discardBlocked := actionsBlocked(vm)
	if staged {
		m.Item(fmt.Sprintf("Unstage %d Files", len(paths))).Disabled(stageBlocked || act.UnstageFiles == nil).
			OnClick(func() { act.UnstageFiles(paths) })
	} else {
		m.Item(fmt.Sprintf("Stage %d Files", len(paths))).Disabled(stageBlocked || act.StageFiles == nil).
			OnClick(func() { act.StageFiles(paths) })
		m.Item(fmt.Sprintf("Discard %d Files…", len(paths))).Danger().Disabled(discardBlocked || act.RequestDiscardFiles == nil).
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
	dir := entry.Directory
	label := "Collapse folder " + dir
	if entry.Collapsed {
		label = "Expand folder " + dir
	}
	selected := func() bool {
		if !entry.Editable {
			return false
		}
		return read().IsChangeFolderSelected(dir, entry.Staged)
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
	row := ui.Row().Style(s.Height(p.ExplorerRowHeight), s.Margin(0, 4), s.Padding(0, 8, 0, folderIndent(entry.Depth)),
		s.Radius(5), s.Align(s.Center), s.Gap(5), s.Background(background)).
		OnHover(func(in bool) { reveal.Set(in) })
	menuLabel, symbol, tip, stage := "Stage Folder", "+", "Stage folder "+dir, act.StageFolder
	if entry.Staged {
		menuLabel, symbol, tip, stage = "Unstage Folder", "−", "Unstage folder "+dir, act.UnstageFolder
	}
	stageBlocked := func() bool { return changesWriteBlocked(read()) }
	discardBlocked := func() bool { return actionsBlocked(read()) }
	if entry.Editable {
		row.ContextMenu(func(m *ui.Menu) {
			vm := read()
			if nav != nil {
				if vm.IsChangeFolderSelected(dir, entry.Staged) && batchChangeContextMenu(m, vm, act, nav.copyPaths) {
					return
				}
				nav.ensureRow(entry)
			}
			m.Item(menuLabel).Disabled(stageBlocked() || stage == nil).OnClick(func() { stage(dir) })
			if !entry.Staged {
				m.Item("Discard Changes in Folder…").Danger().Disabled(discardBlocked() || act.RequestDiscardFolder == nil).
					OnClick(func() { act.RequestDiscardFolder(dir) })
			}
		})
	}
	row.Children(func() {
		if entry.Editable {
			ui.ButtonBase().Label(label).Expanded(!entry.Collapsed).Tooltip(label).OnClick(toggle).
				Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
					s.Radius(theme.RadiusSm), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgControl))).
				Children(func() {
					vecChevron(!entry.Collapsed, p.TextMuted)
				})
			activated := false
			folderBtn := ui.ButtonBase().Label("Folder "+dir).AccessSelected(selected).OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress {
					activated = !stageBlocked() && doubleClick(ev)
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
					act.SelectFolder(dir, entry.Staged)
				}
			}).OnKey(func(key ui.KeyEvent) bool {
				if key.Mods == 0 && key.Key == ui.KeySpace && !ctx.FocusTakesText() {
					return stageSelectedChanges(read(), act)
				}
				return false
			}).Style(s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer))
			if dir != entry.Label {
				folderBtn.Tooltip(dir)
			}
			folderBtn.Children(func() {
				vecRepoFolder(p.TextMuted)
				nameText := ui.Text(entry.Label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium),
					s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
				if dir == entry.Label {
					nameText.TooltipTruncated()
				}
				if entry.Collapsed {
					telemetryNum(p, fmt.Sprint(entry.Count), p.TextMuted)
				}
			})
			show := func() float32 {
				if selected() || reveal.Get() {
					return 1
				}
				return 0
			}
			if stage != nil {
				MiniAction(p, symbol, tip, false, func() { stage(dir) }).Disabled(stageBlocked).
					Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)), miniActionTransition())
			}
			if !entry.Staged && act.RequestDiscardFolder != nil {
				MiniAction(p, "", "Discard folder "+dir, true, func() { act.RequestDiscardFolder(dir) }, vecClose).Disabled(discardBlocked).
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
		roFolderBtn := ui.ButtonBase().Label(label).Expanded(!entry.Collapsed).OnClick(toggle).
			Style(s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer))
		if dir != entry.Label {
			roFolderBtn.Tooltip(dir)
		}
		roFolderBtn.Children(func() {
			vecChevron(!entry.Collapsed, p.TextMuted)
			vecRepoFolder(p.TextMuted)
			nameText := ui.Text(entry.Label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium),
				s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			if dir == entry.Label {
				nameText.TooltipTruncated()
			}
			if entry.Collapsed {
				telemetryNum(p, fmt.Sprint(entry.Count), p.TextMuted)
			}
		})
	})
}

func fileChangeRow(palette func() theme.Palette, read func() *ViewModel, entry fileTreeEntry, width func() float32, act Actions, navs ...*fileTreeNav) {
	var nav *fileTreeNav
	if len(navs) > 0 {
		nav = navs[0]
	}
	f := entry.File
	selected := func() bool {
		vm := read()
		if entry.Editable {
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
			return folderIndent(entry.Depth) + theme.FileTreeIndentStep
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
		stageBlocked := changesWriteBlocked(vm)
		blocked := actionsBlocked(vm)
		conflicted := !entry.Editable && vm.MiddleTab == TabChanges && vm.SelectedStash == nil && vm.IsConflicted(f)
		if conflicted {
			var splits *SplitState
			if nav != nil {
				splits = nav.splits
			}
			targetPath := f.Path
			c := conflictMetaForFile(*vm, f)
			openGuard := captureConflictGuard(*vm, targetPath, c)
			_, _, _, oursVerb, _, oursDanger := conflictSideMeta(*vm, c, true)
			_, _, _, theirsVerb, _, theirsDanger := conflictSideMeta(*vm, c, false)
			canConfirm := canConfirmConflict(splits)

			requestMenuSideResolve := func(ours bool) {
				latest := read()
				if latest == nil || changesWriteBlocked(latest) || !conflictGuardMatches(*latest, openGuard) {
					return
				}
				liveChange, found := findChangeByPath(*latest, targetPath)
				if !found || !latest.IsConflicted(liveChange) {
					return
				}
				curC := conflictMetaForFile(*latest, liveChange)
				title, label, sha, verb, conseq, isDel := conflictSideMeta(*latest, curC, ours)
				meta := title + " · " + label
				if sha != "" {
					meta += " (" + sha + ")"
				}
				res := model.ConflictOurs
				if !ours {
					res = model.ConflictTheirs
				}
				openResolveConfirm(*latest, act, splits, conflictConfirmDialog{
					Title:       strings.TrimSuffix(verb, "…") + "?",
					TargetLabel: targetPath,
					TargetMeta:  meta,
					Consequence: conseq,
					ConfirmText: strings.TrimSuffix(verb, "…"),
					FilePath:    targetPath,
					Resolution:  res,
					Danger:      isDel,
					Guard:       captureConflictGuard(*latest, targetPath, curC),
				})
			}

			oursItem := m.Item(oursVerb).Disabled(stageBlocked || act.ResolveConflict == nil || !canConfirm).
				OnClick(func() { requestMenuSideResolve(true) })
			if oursDanger {
				oursItem.Danger()
			}
			theirsItem := m.Item(theirsVerb).Disabled(stageBlocked || act.ResolveConflict == nil || !canConfirm).
				OnClick(func() { requestMenuSideResolve(false) })
			if theirsDanger {
				theirsItem.Danger()
			}
			markersClean := c.WorkingMarkers == 0
			markLabel := "Stage with markers…"
			if markersClean {
				markLabel = "Mark Resolved"
			}
			markDisabled := stageBlocked || (act.ResolveConflict == nil && act.StageFile == nil) || (!markersClean && !canConfirm)
			markItem := m.Item(markLabel).Disabled(markDisabled).
				OnClick(func() {
					latest := read()
					if latest == nil || changesWriteBlocked(latest) || !conflictGuardMatches(*latest, openGuard) {
						return
					}
					liveChange, found := findChangeByPath(*latest, targetPath)
					if !found || !latest.IsConflicted(liveChange) {
						return
					}
					// Live Marker Guard re-check: ONLY allow direct Mark Resolved when the latest diff for this exact file verifies WorkingMarkers == 0.
					curDiffMatches := latest.CurrentDiff != nil && latest.CurrentDiff.Path == targetPath && latest.CurrentDiff.Conflict != nil
					if curDiffMatches && latest.CurrentDiff.Conflict.WorkingMarkers == 0 {
						if act.ResolveConflict != nil {
							act.ResolveConflict(targetPath, model.ConflictMarkResolved)
						} else if act.StageFile != nil {
							act.StageFile(targetPath)
						}
						return
					}
					// Markers appeared, changed, or cannot be verified — never bypass Marker Guard!
					curC := conflictMetaForFile(*latest, liveChange)
					meta := "Markers unverified"
					conseq := "Stage working copy as resolved even though conflict markers could not be verified."
					if curDiffMatches && latest.CurrentDiff.Conflict.WorkingMarkers > 0 {
						n := latest.CurrentDiff.Conflict.WorkingMarkers
						blockWord := "blocks"
						if n == 1 {
							blockWord = "block"
						}
						meta = fmt.Sprintf("%d marker %s remaining", n, blockWord)
						conseq = fmt.Sprintf("Stage working copy even though %d conflict marker %s were detected on disk.", n, blockWord)
					}
					openResolveConfirm(*latest, act, splits, conflictConfirmDialog{
						Title:       "Stage File with Markers?",
						TargetLabel: targetPath,
						TargetMeta:  meta,
						Consequence: conseq,
						ConfirmText: "Stage Anyway",
						FilePath:    targetPath,
						Resolution:  model.ConflictMarkResolved,
						Danger:      true,
						Guard:       captureConflictGuard(*latest, targetPath, curC),
					})
				})
			if !markersClean {
				markItem.Danger()
			}
			m.Separator()
		} else if entry.Editable {
			if nav != nil {
				if vm.IsChangeFileSelected(f.Path, f.Staged) && batchChangeContextMenu(m, vm, act, nav.copyPaths) {
					return
				}
				nav.ensureRow(entry)
			}
			if f.Staged {
				m.Item("Unstage").Disabled(stageBlocked || act.UnstageFile == nil).OnClick(func() { act.UnstageFile(f.Path) })
			} else {
				m.Item("Stage").Disabled(stageBlocked || act.StageFile == nil).OnClick(func() { act.StageFile(f.Path) })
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
		m.Item("Reveal in " + workspace.FileManagerName()).Disabled(act.RevealFileInFinder == nil).OnClick(func() { act.RevealFileInFinder(f.Path) })
	})
	row.Children(func() {
		activated := false
		renamed := f.OldPath != "" && f.OldPath != f.Path
		rowTip := func() string {
			if renamed || (read().FileTreeMode && tip != entry.Label) {
				return tip
			}
			return ""
		}
		btn := ui.ButtonBase().AccessSelected(selected).Tooltip(rowTip).OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress {
				activated = entry.Editable && !changesWriteBlocked(read()) && doubleClick(ev)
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
		if entry.Editable {
			btn = btn.OnKey(func(key ui.KeyEvent) bool {
				if key.Mods == 0 && key.Key == ui.KeySpace && !ctx.FocusTakesText() {
					return stageSelectedChanges(read(), act)
				}
				return false
			})
		}
		type fileRowBodyKey struct {
			palette    theme.Palette
			treeMode   bool
			showStats  bool
			conflicted bool
		}
		btn.Style(s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer)).
			Children(func() {
				ui.DynamicOn(func() fileRowBodyKey {
					vm := read()
					return fileRowBodyKey{
						palette:    palette(),
						treeMode:   vm.FileTreeMode,
						showStats:  !entry.Editable && width()-pad() >= 176,
						conflicted: !entry.Editable && vm.MiddleTab == TabChanges && vm.SelectedStash == nil && vm.IsConflicted(f),
					}
				}, func(key fileRowBodyKey) {
					p, treeMode := key.palette, key.treeMode
					if key.conflicted {
						ConflictCodeBadge(p, cmp.Or(f.ConflictCode, f.Status), f.IsBinary)
					} else {
						GitStatusBadge(p, f.Status)
					}
					nameText := ui.Text(entry.Label).Style(s.MinWidth(0), s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary),
						s.SingleLine(true), s.Ellipsis("…"))
					if !renamed && (!treeMode || tip == entry.Label) {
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

		if entry.Editable {
			show := func() float32 {
				if selected() || reveal.Get() {
					return 1
				}
				return 0
			}
			ui.DynamicOn(palette, func(p theme.Palette) {
				if f.Staged && act.UnstageFile != nil {
					MiniAction(p, "−", "Unstage "+f.Path, false, func() { act.UnstageFile(f.Path) }).
						Disabled(func() bool { return changesWriteBlocked(read()) }).
						Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)), miniActionTransition())
				}
				if !f.Staged && act.StageFile != nil {
					MiniAction(p, "+", "Stage "+f.Path, false, func() { act.StageFile(f.Path) }).
						Disabled(func() bool { return changesWriteBlocked(read()) }).
						Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)), miniActionTransition())
				}
				if !f.Staged && act.RequestDiscard != nil {
					MiniAction(p, "", "Discard "+f.Path, true, func() { act.RequestDiscard(f.Path) }, vecClose).
						Disabled(func() bool { return actionsBlocked(read()) }).
						Style(s.Opacity(show), s.Hover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)), miniActionTransition())
				}
			})
		} else if vm := ui.Untrack(read); vm.MiddleTab == TabChanges && vm.SelectedStash == nil && vm.IsConflicted(f) {
			type conflictRowTrailKey struct {
				palette      theme.Palette
				markersClean bool
				editorLabel  string
				canOpen      bool
			}
			show := func() float32 {
				if selected() || reveal.Get() {
					return 1
				}
				return 0
			}
			ui.DynamicOn(func() conflictRowTrailKey {
				cur := read()
				clean := cur.CurrentDiff != nil && cur.CurrentDiff.Path == f.Path &&
					cur.CurrentDiff.Conflict != nil && cur.CurrentDiff.Conflict.WorkingMarkers == 0
				return conflictRowTrailKey{
					palette:      palette(),
					markersClean: clean,
					editorLabel:  cur.editorLabel(),
					canOpen:      act.OpenFileExternal != nil && cur.externalApps().Editor != "",
				}
			}, func(key conflictRowTrailKey) {
				p := key.palette
				if key.markersClean {
					ui.Row().Tooltip("No conflict markers detected in working file").
						Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
						Children(func() { vecCheck(p.HealthOK) })
				}
				if key.canOpen {
					MiniAction(p, "", "Open "+f.Path+" in "+key.editorLabel, false, func() { act.OpenFileExternal(f.Path) }, vecExternal).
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
