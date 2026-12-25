package views

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func repoExplorer(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, visible [2]bool, width func() float32) {
	query := splits.refQuery
	draggingRef, dragOverRef := ui.NewSignal(""), ui.NewSignal("")
	ui.Column().Style(append(paneStyle, s.Background(func() s.Color { return palette().BgPane }), s.Overflow(s.Clip))...).Children(func() {
		type explorerHeaderKey struct {
			palette      theme.Palette
			title        string
			tip          string
			remoteHost   string
			remoteOS     string
			remoteKind   app.HostKind
			hasRepo      bool
			lfsEnabled   bool
			pointerCount int
			tight        bool
			paneWidth    float32
			flowActive   bool
			disabled     bool
		}
		ui.Row().Style(
			s.Width(s.Fill), s.Height(func() s.Length { return s.Px(palette().SubHeaderHeight) }), s.NoShrink(true),
			s.Padding(0, 8, 0, 10), s.Gap(4), s.Align(s.Center),
			s.Background(func() s.Color { return palette().BgPane }),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(func() s.Color { return palette().BorderHairline }),
		).Children(func() {
			ui.DynamicOn(func() explorerHeaderKey {
				vm := read()
				title, tip := "No repository", ""
				var remoteHost, remoteOS string
				var remoteKind app.HostKind
				if repo := vm.SelectedRepo; repo != nil {
					title, tip = repo.Name, repo.Name
					if repo.Group != "" {
						tip = repo.Group + " / " + title
					}
					if vm.IsRemoteSelected() {
						remoteHost = vm.SelectedHostName()
						remoteKind = vm.SelectedHostKind()
						if sec := vm.SelectedHostSection(); sec != nil {
							remoteOS = sec.Meta.OS
						}
						if remoteHost != "" {
							tip = remoteHost + " · " + tip
						}
					}
				}
				cfg := vm.GitFlow
				_, _, flowMatch := matchGitFlowBranch(cfg, checkedOutBranch(*vm))
				paneW := float32(int(width()))
				return explorerHeaderKey{
					palette:      palette(),
					title:        title,
					tip:          tip,
					remoteHost:   remoteHost,
					remoteOS:     remoteOS,
					remoteKind:   remoteKind,
					hasRepo:      vm.SelectedRepo != nil,
					lfsEnabled:   vm.LFSStatus.Enabled,
					pointerCount: vm.LFSStatus.PointerCount,
					tight:        paneW > 0 && paneW < 210 && (vm.LFSStatus.Enabled || remoteHost != ""),
					paneWidth:    paneW,
					flowActive:   cfg.Initialized && flowMatch,
					disabled:     vm.SelectedWorktreePath == "",
				}
			}, func(key explorerHeaderKey) {
				repoNavigatorHeader(key.palette, read, act, key.title, key.tip, key.remoteHost, key.remoteOS, key.remoteKind, key.hasRepo, key.lfsEnabled, key.pointerCount, key.tight, key.paneWidth, key.flowActive, key.disabled)
			})
		})
		type explorerNavKey struct {
			palette          theme.Palette
			tab              MiddleTab
			hasStash         bool
			nonConflictCount int
			conflictCount    int
		}
		ui.DynamicOn(func() explorerNavKey {
			vm := read()
			conflicts, others := 0, 0
			for _, f := range vm.Changes {
				if vm.IsConflicted(f) {
					conflicts++
				} else {
					others++
				}
			}
			if conflicts == 0 && vm.OperationState.HasConflicts {
				conflicts = len(vm.OperationState.ConflictFiles)
			}
			return explorerNavKey{
				palette:          palette(),
				tab:              vm.MiddleTab,
				hasStash:         vm.SelectedStash != nil,
				nonConflictCount: others,
				conflictCount:    conflicts,
			}
		}, func(key explorerNavKey) {
			explorerNavigation(key.palette, key.tab, key.hasStash, key.nonConflictCount, key.conflictCount, act)
			HairlineH(key.palette).Style(s.Margin(4, 8))
		})
		ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(2, 8, 4, 8)).Children(func() {
			ui.SearchField(query).Placeholder(func() string {
				return ResolveShortcutsFor(read()).TooltipWithShortcut("Filter refs…", CmdFilterBranches)
			}).Label("Filter branches and tags").
				FocusBind(splits.focusTarget, searchFocus{focusRefs, visible}).
				Style(s.Width(s.Fill), s.MinWidth(0), s.Height(func() s.Length { return s.Px(palette().SearchHeight) }), s.Padding(0, 24, 0, 26),
					s.FontSize(func() float32 { return palette().FontCaption }), s.Radius(6), s.Background(func() s.Color { return palette().BgInput }))
		})
		ui.DynamicOn(func() string { return read().SelectedWorktreePath }, func(path string) {
			if path == "" {
				ui.Dynamic(func() {
					p := palette()
					ui.Text("Select a repository to browse refs").Style(s.Padding(8, 10), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
				})
				return
			}
			ctx := ui.Current()
			collapsed, showTags := splits.refSections, splits.allTags
			var lastRefsRev uint64
			var lastQuery string
			var lastShowTags bool
			var lastCollapsed map[string]bool
			var lastRows []explorerEntry
			dropPrompt := ui.NewSignal(branchDropPrompt{})
			ui.Watch(func() bool { return actionsBlocked(read()) }, func(blocked, _ bool) {
				if blocked && dropPrompt.Peek().Target.FullRef != "" {
					dropPrompt.Set(branchDropPrompt{})
				}
			})
			rows := ui.NewMemoFunc(func() []explorerEntry {
				vm := read()
				q := strings.ToLower(strings.TrimSpace(query.Get()))
				c := collapsed.Get()
				st := showTags.Get()
				if vm.RefsRevision != 0 && vm.RefsRevision == lastRefsRev &&
					q == lastQuery && st == lastShowTags && maps.Equal(c, lastCollapsed) {
					return lastRows
				}
				next := explorerRows(vm, q, c, st)
				lastRefsRev, lastQuery, lastShowTags = vm.RefsRevision, q, st
				lastCollapsed = maps.Clone(c)
				lastRows = next
				return next
			}, func(a, b []explorerEntry) bool {
				if len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0]) {
					return true
				}
				return slices.Equal(a, b)
			})
			var list *ui.ListElement[explorerEntry, string]
			container := ui.Column().Focusable().FocusRing(false).Style(s.Width(s.Fill), s.MinWidth(0), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).
				OnKey(func(key ui.KeyEvent) bool {
					if ctx.FocusTakesText() {
						return false
					}
					vm := read()
					if workspaceModalOpen(vm) {
						return false
					}
					items := rows.Get()
					switch {
					case key.Mods == ui.Cmd && key.Key == ui.KeyC:
						if vm.SelectedStash != nil {
							ctx.WriteClipboard(vm.SelectedStash.Ref)
							if act.ShowCopied != nil {
								act.ShowCopied("stash ref")
							}
							return true
						}
						if vm.HighlightedRef != "" {
							name := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(vm.HighlightedRef, "refs/heads/"), "refs/remotes/"), "refs/tags/")
							ctx.WriteClipboard(name)
							if act.ShowCopied != nil {
								act.ShowCopied("ref " + name)
							}
							return true
						}
					case key.Mods == 0 && (key.Key == ui.KeyUp || key.Key == ui.KeyDown):
						var selectable []int
						for i, r := range items {
							if r.branch.FullRef != "" || r.tag.Name != "" || r.stash.Ref != "" {
								selectable = append(selectable, i)
							}
						}
						if len(selectable) == 0 {
							return false
						}
						curPos := slices.IndexFunc(selectable, func(idx int) bool {
							r := items[idx]
							if r.stash.Ref != "" {
								return vm.SelectedStash != nil && vm.SelectedStash.Ref == r.stash.Ref
							}
							return vm.SelectedStash == nil && vm.HighlightedRef == r.id
						})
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
						target := items[selectable[nextPos]]
						if target.stash.Ref != "" {
							if act.SelectStash != nil {
								act.SelectStash(target.stash)
							}
						} else if act.JumpToRef != nil {
							hash := target.tag.HeadSHA
							if target.branch.FullRef != "" {
								hash = target.branch.HeadSHA
							}
							act.JumpToRef(target.id, hash)
						}
						if list != nil {
							list.ScrollTo(selectable[nextPos], 0)
						}
						return true
					}
					return false
				})
			activePane := ui.NewMemo(func() bool { return ctx.WindowActive().Get() && container.FocusWithin() }).Get
			container.Children(func() {
				list = ui.List(rows, func(row explorerEntry) string { return row.id }, func(row explorerEntry, _ ui.ListRow) {
					if row.branch.FullRef != "" || row.tag.Name != "" {
						explorerRef(palette, read, row, act, draggingRef, dragOverRef, dropPrompt, activePane)
						return
					}
					if row.stash.Ref != "" {
						explorerStashRow(palette, read, row.stash, act, activePane)
						return
					}
					ui.Dynamic(func() {
						p := palette()
						switch {
						case row.section:
							explorerSection(p, row, read, act, func() {
								next := maps.Clone(collapsed.Get())
								next[row.id] = row.open
								collapsed.Set(next)
							})
						case row.id == "show-tags":
							explorerMoreTags(p, row, func() { showTags.Set(true) })
						}
					})
				}).RowHeight(ui.Untrack(palette).ExplorerRowHeight).Overscan(8).Style(s.Width(s.Fill), s.MinWidth(0), s.Grow(1), s.MinHeight(0), s.Padding(0, 0, 6, 0))
				ui.Watch(func() float32 { return palette().ExplorerRowHeight }, func(h, _ float32) { list.RowHeight(h) })
				rememberListScroll(list, &splits.refsScroll, path)
			})
		})
	})
}

func explorerHostBadgeMaxWidth(p theme.Palette, paneW float32, tight, lfsEnabled bool) float32 {
	w := max(88, p.FontCaption*8)
	if tight {
		w = max(54, p.FontCaption*5.5)
	}
	if paneW > 0 {
		ratio := float32(0.42)
		if lfsEnabled {
			ratio = 0.32
		}
		w = min(w, max(48, paneW*ratio))
	}
	return w
}

func repoNavigatorHeader(p theme.Palette, read func() *ViewModel, act Actions, title, tip, remoteHost, remoteOS string, remoteKind app.HostKind, hasRepo, lfsEnabled bool, pointerCount int, tight bool, paneWidth float32, flowActive, disabled bool) {
	titleColor := p.TextMuted
	if hasRepo {
		titleColor = p.TextPrimary
	}
	pillFont, pillPad := p.FontCaption, float32(6)
	if tight {
		pillFont, pillPad = min(p.FontCaption, 13), 4
	}
	pillH := max(22, p.SearchHeight-2)
	if remoteHost != "" {
		hostMaxW := explorerHostBadgeMaxWidth(p, paneWidth, tight, lfsEnabled)
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
			ui.Row().Label("Remote host "+remoteHost).Tooltip("Remote host: "+remoteHost).Style(
				s.Align(s.Center), s.Gap(3), s.Padding(1, 5), s.Radius(theme.RadiusSm),
				s.Background(p.HostRemoteSubtle), s.MinWidth(0), s.Shrink(2), s.MaxWidth(hostMaxW),
				s.Overflow(s.Clip),
			).Children(func() {
				hostOSScaledIcon(remoteOS, remoteKind).at(max(10, p.FontCaption-1), p.HostRemote)
				ui.Text(remoteHost).Style(
					s.MinWidth(0), s.Shrink(1), s.Font(theme.FontMono), s.FontSize(min(p.FontCaption, 11)),
					s.FontWeight(s.Medium), s.TextColor(p.HostRemote), s.SingleLine(true), s.Ellipsis("…"),
				)
			})
			titleEl := ui.Text(title).Style(s.Grow(1), s.MinWidth(0), s.Shrink(1), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold),
				s.TextColor(titleColor), s.SingleLine(true), s.Ellipsis("…"))
			if tip != "" && tip != title {
				titleEl.Tooltip(tip)
			} else if hasRepo {
				titleEl.TooltipTruncated()
			}
		})
	} else {
		titleEl := ui.Text(title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold),
			s.TextColor(titleColor), s.SingleLine(true), s.Ellipsis("…"))
		if tip != "" && tip != title {
			titleEl.Tooltip(tip)
		} else if hasRepo {
			titleEl.TooltipTruncated()
		}
	}
	if lfsEnabled {
		repoLFSPill(p, pointerCount, act, pillH, pillFont, tight)
	}
	fg := p.TextSecondary
	if flowActive {
		fg = p.Accent
	}
	ui.ButtonBase().Label("Flow ▾").Disabled(disabled).
		Style(s.Height(pillH), s.Padding(0, pillPad), s.Gap(3), s.Align(s.Center), s.Radius(5), s.NoShrink(true),
			s.Hover(s.Background(p.BgHover)), s.Cursor(s.CursorPointer)).
		Menu(func(menu *ui.Menu) { repoFlowMenu(menu, read(), act) }).
		Children(func() {
			ui.Text("Flow").Style(s.FontSize(pillFont), s.FontWeight(s.Medium), s.TextColor(fg), s.SingleLine(true))
			icDown.at(max(9, pillFont-2), fg)
		})
}

func repoLFSPill(p theme.Palette, count int, act Actions, height, font float32, tight bool) {
	fg := p.TextSecondary
	tip := "Git LFS active — click to manage tracked patterns & files"
	if count > 0 {
		fg = p.TextPrimary
		tip = fmt.Sprintf("Git LFS — %d undownloaded pointer(s) · Click to pull or manage", count)
	}
	pad := float32(4)
	if tight {
		pad = 3
	}
	ui.ButtonBase().Label("LFS").Tooltip(tip).Disabled(act.OpenLFSModal == nil).OnClick(func() { safeCall(act.OpenLFSModal) }).
		Style(s.Height(height), s.MaxWidth(76), s.Padding(0, pad), s.Gap(3), s.Align(s.Center), s.Radius(5), s.NoShrink(true), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.BgHover)),
			s.Font(theme.FontMono), s.FontSize(font), s.FontFeatures("tnum")).
		Children(func() {
			ui.Text("LFS").Style(s.TextColor(fg), s.NoShrink(true))
			if count > 0 {
				ui.Text(fmt.Sprint(count)).Style(s.TextColor(p.HealthWarn), s.FontWeight(s.Semibold),
					s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
			}
		})
}

func repoFlowMenu(menu *ui.Menu, vm *ViewModel, act Actions) {
	cfg := vm.GitFlow
	blocked := actionsBlocked(vm) || vm.GitFlowLoading || act.OpenActionDialog == nil
	if !cfg.Initialized {
		menu.Item("Initialize Git Flow…").Disabled(blocked).
			OnClick(func() { act.OpenActionDialog(ActionDialog{Kind: ActionGitFlowInit}) })
	} else {
		for _, kind := range []model.GitFlowKind{model.FlowFeature, model.FlowRelease, model.FlowHotfix} {
			label, _, prefix, _ := gitFlowBranchInfo(cfg, kind)
			menu.Item("Start " + label + "…").Subtitle(prefix).Disabled(blocked).
				OnClick(func() { act.OpenActionDialog(ActionDialog{Kind: ActionGitFlowStart, FlowKind: kind}) })
		}
		menu.Separator()
		current := checkedOutBranch(*vm)
		if kind, short, ok := matchGitFlowBranch(cfg, current); ok {
			flowFinishMenuItem(menu, cfg, model.BranchInfo{Name: current, FullRef: "refs/heads/" + current, IsCurrent: true}, kind, short, "", blocked, act)
		} else {
			menu.Item("Finish Current Branch…").Disabled(true).Subtitle("Checkout a feature, release, or hotfix branch")
		}
		menu.Separator()
		menu.Item("Configure Git Flow…").Disabled(blocked).
			OnClick(func() { act.OpenActionDialog(ActionDialog{Kind: ActionGitFlowInit}) })
	}
	if !vm.LFSStatus.Enabled {
		menu.Separator()
		menu.Item("Git LFS…").Subtitle("Not enabled · Track or Install").Disabled(vm.SelectedWorktreePath == "" || act.OpenLFSModal == nil).
			OnClick(func() { safeCall(act.OpenLFSModal) })
	}
}

func flowFinishMenuItem(menu *ui.Menu, cfg model.GitFlowConfig, branch model.BranchInfo, kind model.GitFlowKind, short, held string, blocked bool, act Actions) {
	label, _, _, _ := gitFlowBranchInfo(cfg, kind)
	item := menu.Item("Finish " + label + " '" + short + "'…").Disabled(blocked || held != "" || act.OpenActionDialog == nil).
		OnClick(func() {
			act.OpenActionDialog(ActionDialog{Kind: ActionGitFlowFinish, Target: branch, FlowKind: kind, FlowName: short})
		})
	if held != "" {
		item.Tooltip("Checked out in " + held)
	}
}

func explorerNavigation(p theme.Palette, currentTab MiddleTab, hasStash bool, nonConflictCount, conflictCount int, act Actions) {
	for _, item := range []struct {
		tab   MiddleTab
		label string
		icon  vectorIcon
	}{
		{TabChanges, "Local Changes", vecLocalChanges},
		{TabHistory, "All Commits", vecAllCommits},
	} {
		active := item.tab == currentTab && !hasStash
		bg, fg, weight := s.Transparent, p.TextSecondary, s.Medium
		hover := p.BgHover
		if active {
			bg, fg, weight = p.BgSelected, p.TextPrimary, s.Semibold
			hover = bg
		}
		ui.ButtonBase().AccessSelected(active).OnClick(func() {
			if act.SetMiddleTab != nil {
				act.SetMiddleTab(item.tab)
			}
		}).Style(s.Height(p.FileRowHeight), s.NoShrink(true), s.Margin(0, 4), s.Padding(0, 8), s.Radius(5), s.Gap(6),
			s.Align(s.Center), s.Background(bg), s.Cursor(s.CursorPointer), s.Hover(s.Background(hover))).
			Children(func() {
				color := p.TextMuted
				if active {
					color = p.Accent
				}
				item.icon(color)
				ui.Text(item.label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(weight), s.TextColor(fg),
					s.SingleLine(true), s.Ellipsis("…"))
				if item.tab == TabChanges {
					if conflictCount > 0 {
						if nonConflictCount > 0 {
							telemetryNum(p, fmt.Sprint(nonConflictCount), p.TextMuted)
						}
						Badge(p, fmt.Sprintf("!%d", conflictCount), p.Modified, p.Modified.Alpha(.14), s.NoShrink(true)).
							Tooltip(fmt.Sprintf("%d unresolved conflicts", conflictCount))
					} else if nonConflictCount > 0 {
						Badge(p, fmt.Sprint(nonConflictCount), p.Modified, p.Modified.Alpha(.14), s.NoShrink(true))
					}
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
	tag           model.TagInfo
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
		rows = appendBranchTree(rows, locals, "", "branch-dir:", 0, query, collapsed)
	}
	if appendSection("remotes", "Remotes", refNoGlyph, 0, 0, false) {
		for _, remote := range slices.Sorted(maps.Keys(remotes)) {
			branches := remotes[remote]
			if appendSection("remote:"+remote, remote, refRemote, 1, len(branches), len(branches) > 8 && query == "") {
				rows = appendBranchTree(rows, branches, remote+"/", "remote-dir:"+remote+":", 1, query, collapsed)
			}
		}
	}
	if appendSection("tags", "Tags", refNoGlyph, 0, len(tags), false) {
		limit := len(tags)
		if !showTags && query == "" {
			limit = min(50, limit)
		}
		for _, tag := range tags[:limit] {
			rows = append(rows, explorerEntry{id: "refs/tags/" + tag.Name, label: tag.Name, glyph: refTag, tag: tag})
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

func appendBranchTree(rows []explorerEntry, branches []model.BranchInfo, prefix, idPrefix string, baseDepth int, query string, collapsed map[string]bool) []explorerEntry {
	for _, row := range app.BuildBranchTreeRows(branches, prefix, idPrefix, baseDepth, query, collapsed, false) {
		if row.IsDir {
			rows = append(rows, explorerEntry{
				id:      row.Key,
				label:   row.Label,
				glyph:   refFolder,
				count:   row.Count,
				depth:   row.Depth + 1,
				section: true,
				open:    row.Open,
			})
			continue
		}
		glyph := refBranch
		if row.Branch.IsRemote {
			glyph = refRemote
		} else if row.Branch.IsCurrent {
			glyph = refCurrent
		}
		rows = append(rows, explorerEntry{
			id:      row.Key,
			label:   row.Label,
			glyph:   glyph,
			depth:   row.Depth,
			current: !row.Branch.IsRemote && row.Branch.IsCurrent,
			branch:  row.Branch,
		})
	}
	return rows
}

func explorerSection(p theme.Palette, row explorerEntry, read func() *ViewModel, act Actions, toggle func()) {
	label := "Collapse " + row.label
	if !row.open {
		label = "Expand " + row.label
	}
	trigger := ui.ButtonBase().Label(label).Expanded(row.open).OnClick(toggle).
		Style(s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), s.Height(p.ExplorerRowHeight),
			s.Margin(0, 4), s.Padding(0, 8, 0, 6+float32(min(row.depth, 7))*12), s.Radius(5), s.Hover(s.Background(p.BgHover)))
	if row.id == "tags" {
		trigger.ContextMenu(func(menu *ui.Menu) { explorerTagsMenu(menu, read(), act) })
	}
	trigger.Children(func() {
		vecChevron(row.open, p.TextMuted)
		refGlyph(p, row.glyph, p.TextMuted)
		weight := s.Semibold
		if row.glyph == refFolder {
			weight = s.Medium
		}
		ui.Text(row.label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(weight),
			s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
		if row.count > 0 || row.id == "stashes" || row.id == "tags" {
			telemetryNum(p, fmt.Sprint(row.count), p.TextMuted)
		}
	})
}

func explorerTagsMenu(menu *ui.Menu, vm *ViewModel, act Actions) {
	blocked := actionsBlocked(vm)
	menu.Item("Create Tag on HEAD…").Disabled(blocked || act.OpenActionDialog == nil).
		OnClick(func() { act.OpenActionDialog(ActionDialog{Kind: ActionCreateTag, Base: "HEAD"}) })
	menu.Item("Push All Tags to " + cmp.Or(vm.DefaultRemote, "origin")).Disabled(blocked || len(vm.Tags) == 0 || act.PushAllTags == nil).
		OnClick(func() { safeCall(act.PushAllTags) })
}

func explorerTagMenu(menu *ui.Menu, vm *ViewModel, tag model.TagInfo, act Actions, copyName func()) {
	blocked, name := actionsBlocked(vm), "'"+tag.Name+"'"
	menu.Item("Checkout " + name + " (Detached HEAD)…").Disabled(blocked || act.ActivateTag == nil).
		OnClick(func() { act.ActivateTag(tag) })
	menu.Item("New Branch from " + name + "…").Disabled(blocked || act.OpenActionDialog == nil).
		OnClick(func() { act.OpenActionDialog(ActionDialog{Kind: ActionNewBranch, Base: "refs/tags/" + tag.Name}) })
	menu.Separator()
	menu.Item("Push " + name + " to " + cmp.Or(vm.DefaultRemote, "origin")).Disabled(blocked || act.PushTag == nil).
		OnClick(func() { act.PushTag(tag.Name) })
	menu.Item("Delete " + name + "…").Danger().Disabled(blocked || act.OpenActionDialog == nil).
		OnClick(func() { act.OpenActionDialog(ActionDialog{Kind: ActionDeleteTag, Tag: tag}) })
	menu.Separator()
	menu.Item("Copy Tag Name").OnClick(copyName)
}

func explorerMoreTags(p theme.Palette, row explorerEntry, show func()) {
	ui.ButtonBase().OnClick(show).Style(s.Height(p.ExplorerRowHeight), s.Margin(0, 4), s.Padding(0, 8, 0, 18), s.Align(s.Center),
		s.Cursor(s.CursorPointer), s.Radius(5), s.Hover(s.Background(p.BgHover))).
		Children(func() { ui.Text(row.label).Style(s.FontSize(p.FontCaption), s.TextColor(p.Accent)) })
}

type branchDragPayload struct{ Branch model.BranchInfo }

type branchDropPrompt struct {
	Source, Target model.BranchInfo
}

type branchDropOption struct {
	disabled bool
	warn     bool
	subtitle string
	tooltip  string
}

func evaluateBranchDrop(vm *ViewModel, source, target model.BranchInfo, act Actions) (mergeOpt, rebaseOpt branchDropOption) {
	blocked := actionsBlocked(vm)
	dirty := len(vm.Changes) != 0 || checkedOutDirty(*vm)
	current := checkedOutBranch(*vm)
	check := func(branch model.BranchInfo, remoteTip string, available, allowDirtyFF, ffOnlyDefault bool, actionTitle string) branchDropOption {
		if !available {
			return branchDropOption{disabled: true, tooltip: actionTitle}
		}
		held := branchWorktree(*vm, branch)
		switch {
		case blocked:
			return branchDropOption{disabled: true, subtitle: "Operation in progress", tooltip: "Wait for the current Git operation to finish"}
		case branch.IsRemote:
			return branchDropOption{disabled: true, subtitle: "Remote branch", tooltip: remoteTip}
		case held != "":
			return branchDropOption{disabled: true, subtitle: "Checked out in " + remotepath.Base(held), tooltip: "Checked out in " + held}
		case branch.Name != current && dirty:
			if allowDirtyFF {
				return branchDropOption{warn: true, subtitle: "Dirty tree — Fast-Forward Only", tooltip: "Working tree has uncommitted changes — only Fast-Forward Only is available without switching to '" + branch.Name + "'"}
			}
			if ffOnlyDefault {
				return branchDropOption{subtitle: "Fast-forwards without switching", tooltip: actionTitle + " (fast-forwards '" + branch.Name + "' without switching)"}
			}
			return branchDropOption{disabled: true, warn: true, subtitle: "Commit or stash changes first", tooltip: "Working tree has uncommitted changes — commit or stash before switching to '" + branch.Name + "'"}
		case branch.Name != current:
			if ffOnlyDefault {
				return branchDropOption{subtitle: "Fast-forwards without switching", tooltip: actionTitle + " (fast-forwards '" + branch.Name + "' without switching)"}
			}
			return branchDropOption{subtitle: "Switches to " + branch.Name, tooltip: actionTitle + " (switches to '" + branch.Name + "')"}
		default:
			return branchDropOption{tooltip: actionTitle}
		}
	}
	mergeFFOnly := vm.defaultMergeStrategy() == model.MergeFFOnly
	mergeOpt = check(target, "Cannot merge into a remote-tracking branch", act.OpenActionDialog != nil || act.MergeBranchInto != nil,
		act.OpenActionDialog != nil, mergeFFOnly, "Merge '"+source.Name+"' into '"+target.Name+"'")
	rebaseOpt = check(source, "Cannot rebase a remote-tracking branch", act.OpenActionDialog != nil || act.RebaseBranchOnto != nil,
		false, false, "Rebase '"+source.Name+"' onto '"+target.Name+"'")
	return mergeOpt, rebaseOpt
}

func branchDropPopover(anchor ui.Element, dropOpen *ui.Signal[bool], dropPrompt *ui.Signal[branchDropPrompt], palette func() theme.Palette, read func() *ViewModel, act Actions) {
	ui.PopoverBase(anchor, dropOpen, func(panel ui.Element) {
		prompt := dropPrompt.Peek()
		if prompt.Source.FullRef == "" || prompt.Target.FullRef == "" {
			return
		}
		a, b := prompt.Source, prompt.Target
		closePopover := func() {
			dropPrompt.Set(branchDropPrompt{})
			dropOpen.Set(false)
		}
		mergeOpt := ui.NewMemo(func() branchDropOption {
			m, _ := evaluateBranchDrop(read(), a, b, act)
			return m
		})
		rebaseOpt := ui.NewMemo(func() branchDropOption {
			_, r := evaluateBranchDrop(read(), a, b, act)
			return r
		})
		runMerge := func() bool {
			if mergeOpt.Get().disabled || (act.OpenActionDialog == nil && act.MergeBranchInto == nil) {
				return false
			}
			closePopover()
			if act.OpenActionDialog != nil {
				act.OpenActionDialog(ActionDialog{Kind: ActionMerge, Source: a, Target: b})
			} else {
				act.MergeBranchInto(a.FullRef, b.FullRef)
			}
			return true
		}
		runRebase := func() bool {
			if rebaseOpt.Get().disabled || (act.OpenActionDialog == nil && act.RebaseBranchOnto == nil) {
				return false
			}
			closePopover()
			if act.OpenActionDialog != nil {
				act.OpenActionDialog(ActionDialog{Kind: ActionRebase, Source: a, Target: b})
			} else {
				act.RebaseBranchOnto(a.FullRef, b.FullRef)
			}
			return true
		}
		mergeFocused, rebaseFocused := ui.NewSignal(false), ui.NewSignal(false)
		var mergeBtn, rebaseBtn ui.Element
		panel.Label("Branch drop actions").FocusGroup(ui.Vertical).TabStop(false).FocusRing(false).AutoFocus().
			OnKey(func(key ui.KeyEvent) bool {
				if key.Mods != 0 {
					return false
				}
				switch key.Key {
				case ui.KeyM:
					return runMerge()
				case ui.KeyR:
					return runRebase()
				case ui.KeyDown:
					if mergeFocused.Peek() || rebaseFocused.Peek() {
						return false
					}
					if !mergeOpt.Get().disabled {
						mergeBtn.Focus()
						return true
					}
					if !rebaseOpt.Get().disabled {
						rebaseBtn.Focus()
						return true
					}
				case ui.KeyUp:
					if mergeFocused.Peek() || rebaseFocused.Peek() {
						return false
					}
					if !rebaseOpt.Get().disabled {
						rebaseBtn.Focus()
						return true
					}
					if !mergeOpt.Get().disabled {
						mergeBtn.Focus()
						return true
					}
				}
				return false
			}).
			Style(
				s.MinWidth(232), s.MaxWidth(340), s.Padding(4), s.Gap(2),
				s.Background(func() s.Color { return palette().BgElevated }),
				s.Radius(10), s.BorderWidth(1),
				s.BorderColor(func() s.Color { return palette().BorderStrong }),
				s.Shadow(func() []s.BoxShadow { return cardShadowFor(palette()) }),
				s.Overflow(s.Clip), popoverPanelTransition(),
			)
		mergeBtn = branchDropRow(palette, "Merge…", "→", "M", a.Name, b.Name, "Merge '"+a.Name+"' into '"+b.Name+"'", vecMerge, mergeOpt.Get, mergeFocused, func() { runMerge() })
		rebaseBtn = branchDropRow(palette, "Rebase…", "onto", "R", a.Name, b.Name, "Rebase '"+a.Name+"' onto '"+b.Name+"'", vecRebase, rebaseOpt.Get, rebaseFocused, func() { runRebase() })
	}, ui.Placement{Side: ui.SideRight, Align: s.Start, Offset: 6, EdgeMargin: 8})
}

func branchDropRow(
	palette func() theme.Palette,
	title, connector, shortcut, sourceName, targetName, label string,
	icon vectorIcon,
	opt func() branchDropOption,
	focused *ui.Signal[bool],
	onClick func(),
) ui.Element {
	hovered := ui.NewSignal(false)
	active := func() bool { return !opt().disabled && (hovered.Get() || focused.Get()) }
	btn := ui.ButtonBase().
		Label(label).
		Tooltip(func() string { return opt().tooltip }).
		Disabled(func() bool { return opt().disabled }).
		OnHover(hovered.Set).
		OnFocus(focused.Set).
		OnClick(onClick).
		Style(
			s.Width(s.Fill), s.Padding(7, 9), s.Gap(8), s.Radius(theme.RadiusMd),
			s.Align(s.Center), controlTransition(),
			s.Dynamic(func() s.Attr {
				p := palette()
				if opt().disabled {
					return s.Of(s.Background(s.Transparent), s.Cursor(s.CursorDefault))
				}
				bg := s.Transparent
				if active() {
					bg = p.BgHover
				}
				return s.Of(s.Background(bg), s.Cursor(s.CursorPointer), s.Pressed(s.Background(p.BgPressed)))
			}),
		)
	btn.Children(func() {
		ui.Row().Style(
			s.Width(24), s.Height(24), s.Radius(theme.RadiusMd), s.Align(s.Center), s.Justify(s.Center),
			s.NoShrink(true),
			s.Background(func() s.Color {
				p := palette()
				if opt().disabled {
					return p.BgPane
				}
				if active() {
					return p.AccentSubtle
				}
				return p.BgControl
			}),
		).Children(func() {
			type iconKey struct {
				palette  theme.Palette
				disabled bool
				lit      bool
			}
			ui.DynamicOn(func() iconKey {
				return iconKey{palette(), opt().disabled, active()}
			}, func(k iconKey) {
				fg := k.palette.TextSecondary
				if k.disabled {
					fg = k.palette.TextMuted
				} else if k.lit {
					fg = k.palette.Accent
				}
				icon(fg)
			})
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(title).Style(
					s.Grow(1), s.MinWidth(0), s.FontSize(func() float32 { return palette().FontBodySm }),
					s.FontWeight(s.Semibold), s.SingleLine(true), s.Ellipsis("…"),
					s.TextColor(func() s.Color {
						p := palette()
						if opt().disabled {
							return p.TextMuted
						}
						return p.TextPrimary
					}),
				)
				ui.Show(func() bool { return !opt().disabled && shortcut != "" }, func() {
					ui.Text(shortcut).Style(
						s.NoShrink(true), s.Font(theme.FontMono),
						s.FontSize(func() float32 { return max(9, palette().FontCaption-1) }),
						s.FontWeight(s.Medium), s.SingleLine(true),
						s.TextColor(func() s.Color {
							p := palette()
							if active() {
								return p.TextSecondary
							}
							return p.TextMuted
						}),
					)
				})
			})
			branchColor := func() s.Color {
				p := palette()
				if opt().disabled {
					return p.TextMuted
				}
				return p.TextSecondary
			}
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Text(sourceName).Style(
					s.MinWidth(0), s.Shrink(1), s.FontSize(func() float32 { return palette().FontCaption }),
					s.FontWeight(s.Medium), s.TextColor(branchColor), s.SingleLine(true), s.Ellipsis("…"),
				)
				ui.Text(connector).Style(
					s.NoShrink(true), s.FontSize(func() float32 { return palette().FontCaption }),
					s.TextColor(func() s.Color { return palette().TextMuted }), s.SingleLine(true),
				)
				ui.Text(targetName).Style(
					s.MinWidth(0), s.Shrink(1), s.FontSize(func() float32 { return palette().FontCaption }),
					s.FontWeight(s.Medium), s.TextColor(branchColor), s.SingleLine(true), s.Ellipsis("…"),
				)
			})
			ui.Show(func() bool { return opt().subtitle != "" }, func() {
				ui.Text(func() string { return opt().subtitle }).Style(
					s.Width(s.Fill), s.MinWidth(0),
					s.FontSize(func() float32 { return max(9, palette().FontCaption-1) }),
					s.SingleLine(true), s.Ellipsis("…"),
					s.TextColor(func() s.Color {
						p := palette()
						if opt().warn {
							return p.HealthWarn
						}
						return p.TextMuted
					}),
				)
			})
		})
	})
	return btn
}

func explorerRef(palette func() theme.Palette, read func() *ViewModel, row explorerEntry, act Actions, draggingRef, dragOverRef *ui.Signal[string], dropPrompt *ui.Signal[branchDropPrompt], activePane ...func() bool) {
	endpoint := func() string {
		vm := read()
		if vm.CompareCommitHash == "" || vm.SelectedStash != nil {
			return ""
		}
		if row.id == vm.CompareRefA {
			return "A"
		}
		if row.id == vm.CompareRefB {
			return "B"
		}
		return ""
	}
	selected := func() bool {
		vm := read()
		return endpoint() != "" || (vm.MiddleTab == TabHistory && vm.SelectedStash == nil && vm.HighlightedRef == row.id)
	}
	active := func() bool { return paneActive(activePane...) }
	name, hash := row.label, row.tag.HeadSHA
	b := row.branch
	if b.FullRef != "" {
		name, hash = b.Name, b.HeadSHA
	}
	tip := name
	var ahead, behind string
	if b.FullRef != "" && !b.IsRemote {
		if b.Ahead > 0 {
			ahead = fmt.Sprintf("↑%d", b.Ahead)
		}
		if b.Behind > 0 {
			behind = fmt.Sprintf("↓%d", b.Behind)
		}
		if b.Upstream != "" {
			tip += " → " + b.Upstream
			if counts := strings.TrimSpace(ahead + " " + behind); counts != "" {
				tip += " (" + counts + ")"
			}
		}
	}
	ctx := ui.Current()
	hovered := ui.NewSignal(false)
	activated := false
	button := ui.ButtonBase().AccessSelected(selected).
		OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress {
				activated = doubleClick(ev)
			}
			if activated && doubleClick(ev) {
				if b.FullRef != "" && act.ActivateRef != nil {
					act.ActivateRef(b)
				} else if row.tag.Name != "" && act.ActivateTag != nil {
					act.ActivateTag(row.tag)
				}
			}
		}).OnClick(func() {
		if activated {
			activated = false
			return
		}
		if b.FullRef != "" && dropPrompt.Peek().Target.FullRef == b.FullRef {
			dropPrompt.Set(branchDropPrompt{})
			return
		}
		if ctx.Modifiers()&(ui.Shift|ui.Cmd) != 0 && act.CompareSelectRef != nil {
			act.CompareSelectRef(row.id, name, hash)
		} else if act.JumpToRef != nil {
			act.JumpToRef(row.id, hash)
		}
	}).OnHover(hovered.Set).
		Style(s.Height(func() s.Length { return s.Px(palette().ExplorerRowHeight) }), s.Margin(0, 4),
			s.Padding(0, 8, 0, 18+float32(min(row.depth, 7))*12), s.Radius(5), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				p := palette()
				switch {
				case dragOverRef.Get() == row.id || (b.FullRef != "" && dropPrompt.Get().Target.FullRef == b.FullRef):
					return p.AccentSubtle
				case endpoint() != "":
					return p.CompareBg.Over(p.BgPane)
				case selected() || row.current:
					if active() {
						return p.BgSelected
					}
					return p.BgSelectedInactive
				case hovered.Get():
					return p.BgHover
				default:
					return s.Transparent
				}
			}))
	if b.FullRef != "" {
		button.Label("Branch " + b.Name).Tooltip(tip)
		copyName := copyValue(b.Name, "branch name", act)
		button.ContextMenu(func(m *ui.Menu) { explorerBranchMenu(m, read(), b, act, copyName) })
		if act.MergeBranchInto != nil || act.RebaseBranchOnto != nil {
			valid := func(v branchDragPayload) bool {
				return v.Branch.FullRef != b.FullRef && !(v.Branch.IsRemote && b.IsRemote) && !actionsBlocked(read())
			}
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
					dropPrompt.Set(branchDropPrompt{Source: v.Branch, Target: b})
				}
			})
			dropOpen := ui.NewSignal(false)
			ui.Watch(func() bool { return dropPrompt.Get().Target.FullRef == b.FullRef }, func(on, _ bool) {
				if dropOpen.Peek() != on {
					dropOpen.Set(on)
				}
			})
			ui.Watch(dropOpen.Get, func(on, prev bool) {
				if !on && prev && dropPrompt.Peek().Target.FullRef == b.FullRef {
					dropPrompt.Set(branchDropPrompt{})
				}
			})
			branchDropPopover(button, dropOpen, dropPrompt, palette, read, act)
		}
		button.Style(s.BorderWidth(1.5), s.BorderColor(func() s.Color {
			if dragOverRef.Get() == b.FullRef || dropPrompt.Get().Target.FullRef == b.FullRef {
				return palette().Accent
			}
			return s.Transparent
		}), s.Opacity(func() float32 {
			if draggingRef.Get() == b.FullRef {
				return .55
			}
			return 1
		}))
	} else {
		copyName := copyValue(row.tag.Name, "tag name", act)
		button.Label("Tag " + row.tag.Name).
			ContextMenu(func(menu *ui.Menu) { explorerTagMenu(menu, read(), row.tag, act, copyName) })
	}
	button.Children(func() {
		type appearance struct {
			palette  theme.Palette
			selected bool
			endpoint string
		}
		ui.DynamicOn(func() appearance {
			return appearance{palette(), selected(), endpoint()}
		}, func(key appearance) {
			p := key.palette
			weight, glyphColor := s.Regular, p.TextMuted
			if key.selected || row.current {
				weight, glyphColor = s.Semibold, p.Accent
			}
			if row.glyph == refTag {
				glyphColor = p.TagBadge
			}
			refGlyph(p, row.glyph, glyphColor)
			text := ui.Text(row.label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(weight),
				s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			if row.glyph == refTag {
				text.TooltipTruncated().Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TagBadge))
			}
			if ahead != "" || behind != "" {
				ui.Row().Style(s.NoShrink(true), s.Gap(4), s.Align(s.Center)).Children(func() {
					if ahead != "" {
						telemetryNum(p, ahead, p.Ahead)
					}
					if behind != "" {
						telemetryNum(p, behind, p.Behind)
					}
				})
			}
			if key.endpoint != "" {
				compareBadge(p, key.endpoint)
			}
		})
		selectionRail(3, func() s.Color {
			p := palette()
			if ep := endpoint(); ep != "" {
				if ep == "B" {
					return p.CompareBadgeB
				}
				return p.Accent
			}
			if (selected() || row.current) && active() {
				return p.Accent
			}
			return s.Transparent
		})
	})
}

func currentBranchInfo(vm *ViewModel, current string) model.BranchInfo {
	for _, br := range vm.Branches {
		if !br.IsRemote && br.Name == current {
			return br
		}
	}
	return model.BranchInfo{Name: current, FullRef: "refs/heads/" + current, IsCurrent: true}
}

func explorerBranchMenu(menu *ui.Menu, vm *ViewModel, b model.BranchInfo, act Actions, copyName func()) {
	blocked := actionsBlocked(vm)
	current, held := checkedOutBranch(*vm), branchWorktree(*vm, b)
	currentLabel := "'" + cmp.Or(current, "HEAD") + "'"
	name := "'" + b.Name + "'"
	active := !b.IsRemote && b.IsCurrent
	upstream := "'" + b.Upstream + "'"
	upstreamRef := cmp.Or(b.UpstreamRef, b.Upstream)
	open := func(kind ActionKind) { act.OpenActionDialog(ActionDialog{Kind: kind, Target: b, Base: b.FullRef}) }
	push := func() {
		menu.Item("Push " + name + "…").Disabled(blocked || (act.OpenActionDialog == nil && act.PushBranch == nil)).OnClick(func() {
			if act.OpenActionDialog != nil {
				act.OpenActionDialog(ActionDialog{Kind: ActionPush, Target: b})
			} else {
				act.PushBranch(b.Name)
			}
		})
	}
	if active {
		if b.Upstream == "" {
			menu.Item("Pull (no upstream)").Disabled(true)
		} else {
			menu.Item("Pull " + upstream + " (Rebase)").Disabled(blocked || act.PullSelected == nil).
				OnClick(func() { act.PullSelected(model.PullRebase) })
			menu.Item("Pull " + upstream + " (Fast-Forward)").Disabled(blocked || act.PullSelected == nil).
				OnClick(func() { act.PullSelected(model.PullFFOnly) })
			menu.Item("Fast-Forward " + name + " to " + upstream).Disabled(blocked || b.Behind == 0 || act.FastForwardUpstream == nil).
				OnClick(func() { act.FastForwardUpstream() })
			menu.Item("Rebase " + name + " onto " + upstream + "…").Disabled(blocked || (act.OpenActionDialog == nil && act.RebaseBranch == nil)).
				OnClick(func() {
					if act.OpenActionDialog != nil {
						act.OpenActionDialog(ActionDialog{
							Kind:   ActionRebase,
							Source: b,
							Target: model.BranchInfo{Name: b.Upstream, FullRef: upstreamRef, IsRemote: strings.HasPrefix(upstreamRef, "refs/remotes/")},
						})
					} else {
						act.RebaseBranch(upstreamRef)
					}
				})
			menu.Item("Merge " + upstream + " into " + name + "…").Disabled(blocked || (act.OpenActionDialog == nil && act.MergeBranch == nil)).
				OnClick(func() {
					if act.OpenActionDialog != nil {
						act.OpenActionDialog(ActionDialog{
							Kind:   ActionMerge,
							Source: model.BranchInfo{Name: b.Upstream, FullRef: upstreamRef, IsRemote: strings.HasPrefix(upstreamRef, "refs/remotes/")},
							Target: b,
						})
					} else {
						act.MergeBranch(upstreamRef, false)
					}
				})
		}
		menu.Separator()
		push()
	} else {
		menu.Item("Checkout " + name).Disabled(blocked || (act.ActivateRef == nil && act.SwitchBranch == nil)).
			OnClick(func() {
				if act.ActivateRef != nil {
					act.ActivateRef(b)
				} else {
					act.SwitchBranch(b.FullRef)
				}
			})
		if !b.IsRemote && b.Upstream != "" {
			item := menu.Item("Fast-Forward " + name + " to " + upstream).
				Disabled(blocked || b.Behind == 0 || held != "" || act.FastForwardBranchTo == nil).
				OnClick(func() { act.FastForwardBranchTo(strings.TrimPrefix(b.FullRef, "refs/heads/"), upstreamRef) })
			if held != "" {
				item.Tooltip("Checked out in " + held)
			}
		}
	}
	menu.Item("New Branch from " + name + "…").Disabled(blocked || act.OpenActionDialog == nil).
		OnClick(func() { open(ActionNewBranch) })
	if cfg := vm.GitFlow; cfg.Initialized && !b.IsRemote {
		if kind, short, ok := matchGitFlowBranch(cfg, b.Name); ok {
			flowFinishMenuItem(menu, cfg, b, kind, short, held, blocked, act)
		}
	}
	menu.Separator()
	if !active {
		menu.Item("Fast-Forward " + currentLabel + " to " + name).Disabled(blocked || current == "" || act.FastForwardBranch == nil).
			OnClick(func() { act.FastForwardBranch(b.FullRef) })
		menu.Item("Merge " + name + " into " + currentLabel + "…").Disabled(blocked || current == "" || (act.OpenActionDialog == nil && act.MergeBranch == nil)).
			OnClick(func() {
				if act.OpenActionDialog != nil {
					act.OpenActionDialog(ActionDialog{Kind: ActionMerge, Source: b, Target: currentBranchInfo(vm, current)})
				} else {
					act.MergeBranch(b.FullRef, false)
				}
			})
		menu.Item("Rebase " + currentLabel + " onto " + name + "…").Disabled(blocked || current == "" || (act.OpenActionDialog == nil && act.RebaseBranch == nil)).
			OnClick(func() {
				if act.OpenActionDialog != nil {
					act.OpenActionDialog(ActionDialog{Kind: ActionRebase, Source: currentBranchInfo(vm, current), Target: b})
				} else {
					act.RebaseBranch(b.FullRef)
				}
			})
		menu.Separator()
	}
	if !b.IsRemote {
		if !active {
			push()
		}
		menu.Item("Rename " + name + "…").Disabled(blocked || act.OpenActionDialog == nil).OnClick(func() { open(ActionRenameBranch) })
		if !active {
			menu.Item("Delete " + name).Danger().Disabled(blocked || held != "" || act.OpenActionDialog == nil).
				OnClick(func() { open(ActionDeleteBranch) })
		}
	}
	menu.Item("Copy Branch Name").OnClick(copyName)
}

func explorerStash(p theme.Palette, vm *ViewModel, item model.StashItem, act Actions, activePane ...func() bool) {
	explorerStashRow(func() theme.Palette { return p }, func() *ViewModel { return vm }, item, act, activePane...)
}

func explorerStashRow(palette func() theme.Palette, read func() *ViewModel, item model.StashItem, act Actions, activePane ...func() bool) {
	selected := func() bool {
		vm := read()
		return vm.SelectedStash != nil && vm.SelectedStash.Ref == item.Ref
	}
	active := func() bool { return paneActive(activePane...) }
	hovered := ui.NewSignal(false)
	background := func() s.Color {
		p := palette()
		if selected() {
			if active() {
				return p.BgSelected
			}
			return p.BgSelectedInactive
		}
		if hovered.Get() {
			return p.BgHover
		}
		return s.Transparent
	}
	ui.ButtonBase().AccessSelected(selected).Tooltip(item.Ref+" — "+stashBranch(item)+": "+item.Message+"\n"+fullHistoryDate(item.Date)).
		OnHover(hovered.Set).
		OnClick(func() {
			if act.SelectStash != nil {
				act.SelectStash(item)
			}
		}).
		ContextMenu(func(m *ui.Menu) {
			blocked := actionsBlocked(read())
			m.Item("Apply Stash").Disabled(blocked || act.ApplyStash == nil).OnClick(func() { act.ApplyStash(item) })
			m.Item("Apply & Delete (Pop)").Disabled(blocked || act.PopStash == nil).OnClick(func() { act.PopStash(item) })
			m.Separator()
			m.Item("Drop Stash…").Danger().Disabled(blocked || act.OpenActionDialog == nil).
				OnClick(func() { act.OpenActionDialog(ActionDialog{Kind: ActionDropStash, Stash: item}) })
		}).
		Style(s.Height(func() s.Length { return s.Px(palette().ExplorerRowHeight) }), s.Margin(0, 4), s.Padding(0, 8, 0, 18), s.Radius(5), s.Gap(5),
			s.Align(s.Center), s.Background(background), s.Cursor(s.CursorPointer)).
		Children(func() {
			type stashLook struct {
				palette  theme.Palette
				selected bool
				active   bool
			}
			ui.DynamicOn(func() stashLook {
				return stashLook{palette(), selected(), active()}
			}, func(key stashLook) {
				p := key.palette
				fg := p.TextMuted
				if key.selected && key.active {
					fg = p.Accent
				}
				refGlyph(p, refStash, fg)
				telemetryNum(p, item.Ref, fg)
				ui.Text(item.Message).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary), s.Grow(1), s.MinWidth(0),
					s.SingleLine(true), s.Ellipsis("…"))
			})
			selectionRail(3, func() s.Color {
				if selected() && active() {
					return palette().Accent
				}
				return s.Transparent
			})
		})
}

func stashBranch(item model.StashItem) string {
	if item.Branch == "" {
		return "Detached HEAD"
	}
	return "On " + item.Branch
}
