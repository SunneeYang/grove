package views

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func explorerHeader(p theme.Palette, vm *ViewModel, open bool, toggle func()) {
	name, branch := "Active Repo Explorer", ""
	if vm.SelectedRepo != nil {
		name, branch = vm.SelectedRepo.Name, vm.SelectedRepo.Branch
		if vm.SelectedWorktree != nil {
			branch = vm.SelectedWorktree.Branch
			if branch == "" && vm.SelectedWorktree.HeadSHA != "" {
				branch = shortDetached(vm.SelectedWorktree.HeadSHA)
			}
		}
	}
	label := "Expand Active Repo Explorer"
	if open {
		label = "Collapse Active Repo Explorer"
	}
	ui.ButtonBase().Label(label).Tooltip(label).Expanded(open).OnClick(toggle).
		Style(s.Width(s.Fill), s.Height(p.SearchHeight+2), s.NoShrink(true), s.Padding(0, 10), s.Gap(5), s.Align(s.Center),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover))).
		Children(func() {
			disclosureText(p, open)
			ui.Text(name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold),
				s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			if branch != "" {
				Badge(p, branch, p.TextMuted, p.BgControl, s.MaxWidth(102), s.Ellipsis("…")).Tooltip(branch)
			}
		})
}

func repoExplorer(read func() *ViewModel, palette func() theme.Palette, act Actions, togglePanel func()) {
	draggingRef, dragOverRef := ui.NewSignal(""), ui.NewSignal("")
	ui.Column().Style(append(paneStyle, s.Overflow(s.Clip))...).Children(func() {
		ui.Dynamic(func() { explorerHeader(palette(), read(), true, togglePanel) })
		ui.DynamicOn(func() string { return read().SelectedWorktreePath }, func(path string) {
			if path == "" {
				ui.Dynamic(func() {
					p := palette()
					ui.Text("Select a repository to browse refs").Style(s.Padding(8, 10), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
				})
				return
			}
			ui.Dynamic(func() { explorerNavigation(palette(), read(), act) })
			query := ui.NewSignal("")
			collapsed := ui.NewSignalFunc(map[string]bool{}, maps.Equal)
			showTags := ui.NewSignal(false)
			ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(6, 8, 4, 8)).Children(func() {
				ui.SearchField(query).Placeholder("Filter branches, tags…").Label("Filter branches and tags").
					Style(s.Width(s.Fill), s.MinWidth(0), s.Height(func() s.Length { return s.Px(palette().SearchHeight) }), s.Padding(0, 24, 0, 26),
						s.FontSize(func() float32 { return palette().FontCaption }), s.Radius(6), s.Background(func() s.Color { return palette().BgInput }))
			})

			list := ui.List(func() []explorerEntry {
				return explorerRows(read(), strings.ToLower(strings.TrimSpace(query.Get())), collapsed.Get(), showTags.Get())
			}, func(row explorerEntry) string { return row.id }, func(row explorerEntry, _ ui.ListRow) {
				ui.Dynamic(func() {
					p, vm := palette(), read()
					switch {
					case row.section:
						explorerSection(p, row, func() {
							next := maps.Clone(collapsed.Get())
							next[row.id] = row.open
							collapsed.Set(next)
						})
					case row.id == "show-tags":
						explorerMoreTags(p, row, func() { showTags.Set(true) })
					case row.stash.Ref != "":
						explorerStash(p, vm, row.stash, act)
					default:
						explorerRef(p, vm, row, act, draggingRef, dragOverRef)
					}
				})
			}).RowHeight(ui.Untrack(palette).ExplorerRowHeight).Overscan(8).Style(s.Width(s.Fill), s.MinWidth(0), s.Grow(1), s.MinHeight(0), s.Padding(0, 0, 6, 0))
			ui.Watch(func() float32 { return palette().ExplorerRowHeight }, func(h, _ float32) { list.RowHeight(h) })
		})
	})
}

func explorerNavigation(p theme.Palette, vm *ViewModel, act Actions) {
	for _, item := range []struct {
		tab          MiddleTab
		label, glyph string
	}{
		{TabChanges, "Local Changes", "≡"},
		{TabHistory, "All Commits", "●"},
		{TabBranch, "Branch Review", "⑂"},
	} {
		active := item.tab == vm.MiddleTab && vm.SelectedStash == nil
		bg, fg, weight := s.Transparent, p.TextSecondary, s.Medium
		hover := p.BgHover
		if active {
			bg, fg, weight = p.BgSelected, p.TextPrimary, s.Semibold
			hover = bg
		}
		ui.ButtonBase().AccessSelected(active).OnClick(func() {
			if item.tab == TabHistory && act.SetHistoryBranch != nil {
				act.SetHistoryBranch("")
			} else if act.SetMiddleTab != nil {
				act.SetMiddleTab(item.tab)
			}
		}).Style(s.Height(p.FileRowHeight), s.NoShrink(true), s.Margin(0, 4), s.Padding(0, 8), s.Radius(5), s.Gap(6),
			s.Align(s.Center), s.Background(bg), s.Cursor(s.CursorPointer), s.Hover(s.Background(hover))).
			Children(func() {
				if active {
					ui.Box().HitTest(func(float32, float32, ui.Rect) bool { return false }).
						Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(2), s.Background(p.Accent))
				}
				ui.Text(item.glyph).Style(s.Width(12), s.NoShrink(true), s.TextAlign(s.Center), s.FontSize(p.FontBodySm), s.TextColor(p.TextMuted))
				ui.Text(item.label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(weight), s.TextColor(fg),
					s.SingleLine(true), s.Ellipsis("…"))
				if item.tab == TabChanges && len(vm.Changes) > 0 {
					Badge(p, fmt.Sprint(len(vm.Changes)), p.Modified, p.Modified.Alpha(.14), s.NoShrink(true))
				}
				if item.tab == TabBranch && vm.BranchBase != "" {
					ui.Text("vs "+vm.BranchBase).Style(s.MaxWidth(75), s.TextColor(p.TextMuted), s.FontSize(p.FontCaption),
						s.SingleLine(true), s.Ellipsis("…"))
				}
			})
	}
}

type explorerEntry struct {
	id, label     string
	glyph         refGlyphKind
	section, open bool
	count, depth  int
	current       bool
	branch        model.BranchInfo
	stash         model.StashItem
}

func explorerRows(vm *ViewModel, query string, collapsed map[string]bool, showTags bool) []explorerEntry {
	var rows []explorerEntry
	appendSection := func(id, name string, glyph refGlyphKind, depth, count int, closedByDefault bool) bool {
		closed, set := collapsed[id]
		if !set {
			closed = closedByDefault
		}
		open := !closed
		rows = append(rows, explorerEntry{id: id, label: name, glyph: glyph, count: count, depth: depth, section: true, open: open})
		return open
	}
	var locals []model.BranchInfo
	remotes := make(map[string][]model.BranchInfo)
	var tags []model.TagInfo
	for _, branch := range vm.Branches {
		if !strings.Contains(strings.ToLower(branch.Name), query) {
			continue
		}
		if !branch.IsRemote {
			locals = append(locals, branch)
			continue
		}
		if isSymbolicRemoteHead(branch.Name) || isSymbolicRemoteHead(branch.FullRef) {
			continue
		}
		remote, _, _ := strings.Cut(branch.Name, "/")
		remotes[remote] = append(remotes[remote], branch)
	}
	for _, tag := range vm.Tags {
		if strings.Contains(strings.ToLower(tag.Name), query) {
			tags = append(tags, tag)
		}
	}
	if appendSection("branches", "Branches", refNoGlyph, 0, len(locals), false) {
		for _, b := range locals {
			glyph := refBranch
			if b.IsCurrent {
				glyph = refCurrent
			}
			rows = append(rows, explorerEntry{id: b.FullRef, label: b.Name, glyph: glyph, current: b.IsCurrent, branch: b})
		}
	}
	if appendSection("remotes", "Remotes", refNoGlyph, 0, 0, false) {
		for _, remote := range slices.Sorted(maps.Keys(remotes)) {
			branches := remotes[remote]
			if appendSection("remote:"+remote, remote, refRemote, 1, len(branches), len(branches) > 8 && query == "") {
				for _, b := range branches {
					label := strings.TrimPrefix(b.Name, remote+"/")
					rows = append(rows, explorerEntry{id: b.FullRef, label: label, depth: 1, glyph: refRemote, branch: b})
				}
			}
		}
	}
	if appendSection("tags", "Tags", refNoGlyph, 0, len(tags), false) {
		limit := len(tags)
		if !showTags && query == "" {
			limit = min(50, limit)
		}
		for _, tag := range tags[:limit] {
			rows = append(rows, explorerEntry{id: "refs/tags/" + tag.Name, label: tag.Name, glyph: refTag})
		}
		if limit < len(tags) {
			rows = append(rows, explorerEntry{id: "show-tags", label: fmt.Sprintf("Show all %d tags", len(tags))})
		}
	}
	var stashes []model.StashItem
	for _, item := range vm.Stashes {
		if strings.Contains(strings.ToLower(item.Ref+" "+item.Branch+" "+item.Message), query) {
			stashes = append(stashes, item)
		}
	}
	if appendSection("stashes", "Stashes", refNoGlyph, 0, len(stashes), len(stashes) == 0) {
		for _, item := range stashes {
			rows = append(rows, explorerEntry{id: item.Ref, stash: item})
		}
	}
	return rows
}

func explorerSection(p theme.Palette, row explorerEntry, toggle func()) {
	label := "Collapse " + row.label
	if !row.open {
		label = "Expand " + row.label
	}
	ui.ButtonBase().Label(label).Expanded(row.open).OnClick(toggle).
		Style(s.Height(p.ExplorerRowHeight), s.Margin(0, 4), s.Padding(0, 8, 0, 6+float32(row.depth)*12),
			s.Radius(5), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover))).
		Children(func() {
			disclosureText(p, row.open)
			refGlyph(p, row.glyph, p.TextMuted)
			ui.Text(row.label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold),
				s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			if row.count > 0 || row.id == "stashes" {
				telemetryNum(p, fmt.Sprint(row.count), p.TextMuted)
			}
		})
}

func explorerMoreTags(p theme.Palette, row explorerEntry, show func()) {
	ui.ButtonBase().OnClick(show).Style(s.Height(p.ExplorerRowHeight), s.Margin(0, 4), s.Padding(0, 8, 0, 18), s.Align(s.Center),
		s.Cursor(s.CursorPointer), s.Radius(5), s.Hover(s.Background(p.BgHover))).
		Children(func() { ui.Text(row.label).Style(s.FontSize(p.FontCaption), s.TextColor(p.Accent)) })
}

type branchDragPayload struct{ Branch model.BranchInfo }

func explorerRef(p theme.Palette, vm *ViewModel, row explorerEntry, act Actions, draggingRef, dragOverRef *ui.Signal[string]) {
	selected := vm.MiddleTab == TabHistory && vm.HistoryBranchRef == row.id
	bg, weight, glyphColor := s.Transparent, s.Regular, p.TextMuted
	hover := p.BgHover
	if selected || row.current {
		bg, weight, glyphColor = p.BgSelected, s.Semibold, p.Accent
		hover = bg
	}
	if row.glyph == refTag {
		glyphColor = p.TagBadge
	}
	filter := func() {
		if act.SetHistoryBranch != nil {
			act.SetHistoryBranch(row.id)
		}
	}
	tip := row.label
	if row.branch.Name != "" {
		tip = row.branch.Name
	}
	button := ui.ButtonBase().AccessSelected(selected).Tooltip(tip).OnClick(filter).
		Style(s.Height(p.ExplorerRowHeight), s.Margin(0, 4), s.Padding(0, 8, 0, 18+float32(row.depth)*12),
			s.Radius(5), s.Align(s.Center), s.Gap(5), s.Background(bg), s.Cursor(s.CursorPointer))
	if row.branch.FullRef != "" {
		b := row.branch
		button.Label("Branch " + b.Name)
		copyName := copyValue(b.Name, "branch name", act)
		button.ContextMenu(func(m *ui.Menu) { explorerBranchMenu(m, vm, b, act, copyName) })
		if act.OpenActionDialog != nil {
			valid := func(v branchDragPayload) bool { return v.Branch.FullRef != b.FullRef && !actionsBlocked(vm) }
			button.Drag(branchDragPayload{b}).OnDragging(func(active bool) {
				if active {
					draggingRef.Set(b.FullRef)
				} else {
					draggingRef.Set("")
					dragOverRef.Set("")
				}
			}).OnDragOver(func(v branchDragPayload, over bool) {
				if valid(v) && over {
					dragOverRef.Set(b.FullRef)
				} else if dragOverRef.Get() == b.FullRef {
					dragOverRef.Set("")
				}
			}).OnDrop(func(v branchDragPayload, _ ui.Point) {
				if valid(v) {
					act.OpenActionDialog(ActionDialog{Kind: ActionBranchDrop, Source: v.Branch, Target: b})
				}
			})
		}
		hovered := ui.NewSignal(false)
		button.OnHover(hovered.Set)
		button.Style(s.Background(func() s.Color {
			if dragOverRef.Get() == b.FullRef {
				return p.AccentSubtle
			}
			if hovered.Get() {
				return hover
			}
			return bg
		}),
			s.BorderWidth(1.5), s.BorderColor(func() s.Color {
				if dragOverRef.Get() == b.FullRef {
					return p.Accent
				}
				return s.Transparent
			}), s.Opacity(func() float32 {
				if draggingRef.Get() == b.FullRef {
					return .55
				}
				return 1
			}))
	} else {
		button.Style(s.Hover(s.Background(hover)))
	}
	button.Children(func() {
		refGlyph(p, row.glyph, glyphColor)
		text := ui.Text(row.label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(weight),
			s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
		if row.glyph == refTag {
			text.Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TagBadge))
		}
	})
}

func explorerBranchMenu(menu *ui.Menu, vm *ViewModel, b model.BranchInfo, act Actions, copyName func()) {
	blocked := actionsBlocked(vm)
	current, held := checkedOutBranch(*vm), branchWorktree(*vm, b)
	currentLabel := cmp.Or(current, "HEAD")
	name := "'" + b.Name + "'"
	open := func(kind ActionKind) { act.OpenActionDialog(ActionDialog{Kind: kind, Target: b, Base: b.FullRef}) }
	menu.Item("Checkout " + name).Disabled(blocked || b.IsCurrent || held != "" || act.SwitchBranch == nil).
		OnClick(func() { act.SwitchBranch(b.FullRef) })
	menu.Item("New Branch from " + name + "…").Disabled(blocked || act.OpenActionDialog == nil).
		OnClick(func() { open(ActionNewBranch) })
	menu.Separator()
	menu.Item("Fast-Forward to " + name).Disabled(blocked || b.IsCurrent || act.FastForwardBranch == nil).
		OnClick(func() { act.FastForwardBranch(b.FullRef) })
	menu.Item("Merge " + name + " into '" + currentLabel + "'").Disabled(blocked || b.IsCurrent || current == "" || act.MergeBranch == nil).
		OnClick(func() { act.MergeBranch(b.FullRef, false) })
	menu.Item("Rebase '" + currentLabel + "' onto " + name).Disabled(blocked || b.IsCurrent || current == "" || act.RebaseBranch == nil).
		OnClick(func() { act.RebaseBranch(b.FullRef) })
	if !b.IsRemote {
		menu.Separator()
		menu.Item("Push " + name).Disabled(blocked || act.PushBranch == nil).OnClick(func() { act.PushBranch(b.Name) })
		menu.Item("Rename " + name + "…").Disabled(blocked || act.OpenActionDialog == nil).OnClick(func() { open(ActionRenameBranch) })
		menu.Item("Delete " + name).Danger().Disabled(blocked || b.IsCurrent || held != "" || act.OpenActionDialog == nil).
			OnClick(func() { open(ActionDeleteBranch) })
	}
	menu.Separator()
	menu.Item("Copy Branch Name").OnClick(copyName)
}

func explorerStash(p theme.Palette, vm *ViewModel, item model.StashItem, act Actions) {
	selected := vm.SelectedStash != nil && vm.SelectedStash.Ref == item.Ref
	bg, fg := s.Transparent, p.TextMuted
	if selected {
		bg, fg = p.BgSelected, p.Accent
	}
	ui.ButtonBase().AccessSelected(selected).Tooltip(item.Ref+" — "+stashBranch(item)+": "+item.Message+"\n"+fullHistoryDate(item.Date)).
		OnClick(func() {
			if act.SelectStash != nil {
				act.SelectStash(item)
			}
		}).
		ContextMenu(func(m *ui.Menu) {
			blocked := actionsBlocked(vm)
			m.Item("Apply Stash").Disabled(blocked || act.ApplyStash == nil).OnClick(func() { act.ApplyStash(item) })
			m.Item("Pop Stash").Disabled(blocked || act.PopStash == nil).OnClick(func() { act.PopStash(item) })
			m.Separator()
			m.Item("Drop Stash…").Danger().Disabled(blocked || act.OpenActionDialog == nil).
				OnClick(func() { act.OpenActionDialog(ActionDialog{Kind: ActionDropStash, Stash: item}) })
		}).
		Style(s.Height(p.ExplorerRowHeight), s.Margin(0, 4), s.Padding(0, 8, 0, 18), s.Radius(5), s.Gap(5),
			s.Align(s.Center), s.Background(bg), s.Hover(s.Background(p.BgHover)), s.Cursor(s.CursorPointer)).
		Children(func() {
			refGlyph(p, refStash, fg)
			telemetryNum(p, item.Ref, fg)
			ui.Text(item.Message).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary), s.Grow(1), s.MinWidth(0),
				s.SingleLine(true), s.Ellipsis("…"))
		})
}

func stashBranch(item model.StashItem) string {
	if item.Branch == "" {
		return "Detached HEAD"
	}
	return "On " + item.Branch
}
