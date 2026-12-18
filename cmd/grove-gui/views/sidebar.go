package views

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type sidebarNodeKind uint8

const (
	sidebarGroup sidebarNodeKind = iota
	sidebarRepo
	sidebarWorktree
	sidebarHost
	sidebarHostStatus
	sidebarPinnedHeader
	sidebarPinnedRepo
	sidebarHiddenHeader
	sidebarHiddenItem
)

type sidebarGroupMeta struct {
	hostID     string
	name       string
	repoCount  int
	dirtyCount int
	collapsed  bool
}

type sidebarNode struct {
	key         string
	kind        sidebarNodeKind
	hostID      string
	hostKind    app.HostKind
	hostName    string
	host        HostSection
	hostOpen    bool
	firstHost   bool
	nested      bool
	group       sidebarGroupMeta
	repo        model.RepoSummary
	worktree    model.WorktreeInfo
	isLastWT    bool
	firstGroup  bool
	pinnedCount int
	hiddenCount int
	hiddenOpen  bool
	hiddenEntry app.HiddenEntry
}

func workspaceSidebar(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, visible [2]bool, width func() float32) ui.Element {
	searchSig, searchChanged := bindInputSignal(func() inputSnapshot {
		vm := read()
		return inputSnapshot{vm.SearchQuery, vm.InputEdits.RepoSearch}
	}, act.SetSearch)
	showHidden := ui.NewSignal(false)
	var lastSidebarRev uint64
	var lastShowHidden bool
	var lastSidebarNodes []sidebarNode
	nodes := ui.NewMemoFunc(func() []sidebarNode {
		vm := read()
		openHidden := showHidden.Get()
		if vm.SidebarRevision != 0 && vm.SidebarRevision == lastSidebarRev && openHidden == lastShowHidden {
			return lastSidebarNodes
		}
		next := flattenSidebarWithHidden(*vm, openHidden)
		lastSidebarRev, lastShowHidden, lastSidebarNodes = vm.SidebarRevision, openHidden, next
		return next
	}, func(a, b []sidebarNode) bool {
		if len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0]) {
			return true
		}
		return reflect.DeepEqual(a, b)
	})
	hostScopeMemo := ui.NewMemoFunc(func() hostScopeKey {
		p, vm := palette(), read()
		if len(vm.Hosts) <= 1 {
			return hostScopeKey{palette: p}
		}
		items := make([]hostScopeItem, len(vm.Hosts))
		for i, h := range vm.Hosts {
			hid := cmp.Or(h.Meta.ID, app.LocalHostID)
			items[i] = hostScopeItem{
				id:         hid,
				name:       cmp.Or(h.Meta.Name, hid),
				osName:     h.Meta.OS,
				kind:       h.Meta.Kind,
				status:     h.Status,
				repoCount:  h.RepoCount,
				dirtyCount: h.DirtyCount,
			}
		}
		return hostScopeKey{palette: p, scope: vm.HostScope, items: items}
	}, func(a, b hostScopeKey) bool {
		return a.palette == b.palette && a.scope == b.scope && slices.Equal(a.items, b.items)
	})
	draggingGroup, dragOverGroup := ui.NewSignal(""), ui.NewSignal("")
	vibrant := ui.Current().Vibrancy()
	sidebarBg := func() s.Color {
		if vibrant.Get() {
			return s.Transparent
		}
		return palette().BgSidebar
	}

	return ui.Column().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.MinWidth(0),
			s.MinHeight(0),
			s.Grow(1),
			s.NoShrink(true),
			s.Background(sidebarBg),
			s.Overflow(s.Clip),
		).
		Children(func() {
			type sidebarHeaderKey struct {
				palette         theme.Palette
				hostScope       string
				scopeName       string
				busy            bool
				hasRepos        bool
				hasCollapsible  bool
				sortActive      bool
				anyExpanded     bool
				fetchBase       string
				pullBase        string
				fetchShortcut   ui.KeyShortcut
				pullShortcut    ui.KeyShortcut
				refreshShortcut ui.KeyShortcut
				fetchTip        string
				pullTip         string
				refreshTip      string
			}
			ui.Row().Style(
				s.Width(s.Fill), s.Height(func() s.Length { return s.Px(palette().SubHeaderHeight) }), s.NoShrink(true),
				s.Padding(0, 8, 0, 10), s.Gap(4), s.Align(s.Center),
				s.Background(sidebarBg),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(func() s.Color { return palette().BorderHairline }),
			).Children(func() {
				// Keep the Host Switcher anchor mounted across background refreshes so an open
				// popover (and its 6+ host filter input) never loses state.
				sidebarHostSwitcher(hostScopeMemo.Get, palette, act, splits)
				ui.DynamicOn(func() sidebarHeaderKey {
					p, vm := palette(), read()
					shortcuts := ResolveShortcutsFor(vm)
					fetchBase, pullBase := scopedBatchLabels(vm)
					scopeName := "All Hosts"
					if len(vm.Hosts) > 1 && vm.HostScope != "" {
						scopeName = hostNameByID(vm.Hosts, vm.HostScope)
					}
					return sidebarHeaderKey{
						palette:         p,
						hostScope:       vm.HostScope,
						scopeName:       scopeName,
						busy:            toolbarBusy(vm),
						hasRepos:        vm.TotalRepos > 0,
						hasCollapsible:  vm.TotalRepos > 0 || len(vm.Groups) > 0 || len(vm.Hosts) > 0,
						sortActive:      vm.RepoSort == config.RepoSortActive,
						anyExpanded:     sidebarAnyExpanded(vm),
						fetchBase:       fetchBase,
						pullBase:        pullBase,
						fetchShortcut:   shortcuts.Binding(CmdFetchAll),
						pullShortcut:    shortcuts.Binding(CmdPullAll),
						refreshShortcut: shortcuts.Binding(CmdRefreshAll),
						fetchTip:        shortcuts.TooltipWithShortcut(fetchBase, CmdFetchAll),
						pullTip:         shortcuts.TooltipWithShortcut(pullBase, CmdPullAll),
						refreshTip:      shortcuts.TooltipWithShortcut("Refresh All Repositories", CmdRefreshAll),
					}
				}, func(key sidebarHeaderKey) {
					p := key.palette
					btnSz := max(24, min(32, p.SearchHeight))
					workspaceToolbarActions(
						p, key.busy, key.hasRepos, key.hasCollapsible, key.sortActive, key.anyExpanded,
						key.scopeName, key.hostScope != "",
						key.fetchBase, key.pullBase, key.fetchShortcut, key.pullShortcut, key.refreshShortcut,
						key.fetchTip, key.pullTip, key.refreshTip, act, btnSz,
					)
				})
			})
			// Keep repository filters together above the list.
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(8, 10, 6, 10),
				s.Gap(6),
				s.NoShrink(true),
			).Children(func() {
				sf := ui.SearchField(searchSig).
					Placeholder("Filter repositories…").
					OnChange(searchChanged)
				sf.Label("Filter repositories").Tooltip(func() string {
					return ResolveShortcutsFor(read()).TooltipWithShortcut("Filter repositories", CmdSearchRepos)
				}).FocusBind(splits.focusTarget, searchFocus{focusWorkspace, visible}).Style(
					s.Width(s.Fill),
					s.Height(func() s.Length { return s.Px(palette().SearchHeight + 2) }),
					s.Padding(0, 26, 0, 28),
					s.FontSize(func() float32 { return palette().FontBodySm }),
					s.Background(func() s.Color { return palette().BgInput }),
					s.Radius(theme.RadiusMd),
				)

				type sidebarFilterKey struct {
					palette    theme.Palette
					filter     FilterMode
					totalRepos int
					dirtyRepos int
					warnRepos  int
				}
				ui.DynamicOn(func() sidebarFilterKey {
					vm := read()
					return sidebarFilterKey{
						palette:    palette(),
						filter:     vm.Filter,
						totalRepos: vm.TotalRepos,
						dirtyRepos: vm.DirtyRepos,
						warnRepos:  vm.WarnRepos,
					}
				}, func(key sidebarFilterKey) {
					p := key.palette
					ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						FilterChip(p, "All", key.filter == FilterAll, key.totalRepos, func() {
							if act.SetFilter != nil {
								act.SetFilter(FilterAll)
							}
						})
						FilterChip(p, "Dirty", key.filter == FilterDirty, key.dirtyRepos, func() {
							if act.SetFilter != nil {
								act.SetFilter(FilterDirty)
							}
						})
						FilterChip(p, "WT", key.filter == FilterMultiWT, -1, func() {
							if act.SetFilter != nil {
								act.SetFilter(FilterMultiWT)
							}
						}).Tooltip("Worktrees")
						FilterChip(p, "Health", key.filter == FilterHealth, key.warnRepos, func() {
							if act.SetFilter != nil {
								act.SetFilter(FilterHealth)
							}
						})
					})
				})
			})

			ui.DynamicOn(palette, func(p theme.Palette) { HairlineH(p) })
			ui.DynamicOn(func() bool { return len(nodes.Get()) != 0 }, func(hasRepos bool) {
				if !hasRepos {
					ui.Dynamic(func() { sidebarEmpty(palette(), *read(), act) })
					return
				}
				ctx := ui.Current()
				var list *ui.ListElement[sidebarNode, string]
				var container ui.Element
				container = ui.Column().Focusable().FocusRing(false).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).
					OnKey(func(key ui.KeyEvent) bool {
						if ctx.FocusTakesText() {
							return false
						}
						vm := read()
						if workspaceModalOpen(vm) {
							return false
						}
						items := nodes.Get()
						var selectable []int
						for i, n := range items {
							if n.kind == sidebarPinnedRepo || n.kind == sidebarRepo || n.kind == sidebarWorktree {
								selectable = append(selectable, i)
							}
						}
						if len(selectable) == 0 {
							return false
						}
						curPos := slices.IndexFunc(selectable, func(idx int) bool {
							n := items[idx]
							if n.kind == sidebarWorktree {
								return vm.IsSelectedWorktree(n.hostID, n.repo.Path, n.worktree.Path)
							}
							if vm.ActiveHostID() != cmp.Or(n.hostID, app.LocalHostID) || vm.SelectedRepoPath != n.repo.Path {
								return false
							}
							if n.kind == sidebarRepo && repoHasWorktrees(n.repo) && vm.IsRepoExpanded(n.hostID, n.repo.Path) {
								return !slices.ContainsFunc(n.repo.Worktrees, func(wt model.WorktreeInfo) bool { return wt.Path == vm.SelectedWorktreePath })
							}
							return true
						})
						selectNodeRepo := func(hostID, repoPath string) {
							if act.SelectHostRepo != nil && (hostID != "" && hostID != app.LocalHostID || act.SelectRepo == nil) {
								act.SelectHostRepo(cmp.Or(hostID, app.LocalHostID), repoPath)
							} else if act.SelectRepo != nil {
								act.SelectRepo(repoPath)
							}
						}
						selectNodeWT := func(hostID, repoPath, wtPath string) {
							if act.SelectHostWorktree != nil && (hostID != "" && hostID != app.LocalHostID || act.SelectWorktree == nil) {
								act.SelectHostWorktree(cmp.Or(hostID, app.LocalHostID), repoPath, wtPath)
							} else if act.SelectWorktree != nil {
								act.SelectWorktree(repoPath, wtPath)
							}
						}
						toggleNodeExpand := func(hostID, repoPath string) {
							if act.ToggleHostRepoExpand != nil && (hostID != "" && hostID != app.LocalHostID || act.ToggleRepoExpand == nil) {
								act.ToggleHostRepoExpand(cmp.Or(hostID, app.LocalHostID), repoPath)
							} else if act.ToggleRepoExpand != nil {
								act.ToggleRepoExpand(repoPath)
							}
						}
						switch {
						case key.Mods == 0 && (key.Key == ui.KeyUp || key.Key == ui.KeyDown):
							sameRepoTarget := func(a, b sidebarNode) bool {
								if a.kind == sidebarWorktree || b.kind == sidebarWorktree {
									return false
								}
								return cmp.Or(a.hostID, app.LocalHostID) == cmp.Or(b.hostID, app.LocalHostID) && a.repo.Path == b.repo.Path
							}
							var nextPos int
							if curPos < 0 {
								if key.Key == ui.KeyUp {
									nextPos = len(selectable) - 1
								} else {
									nextPos = 0
								}
							} else if key.Key == ui.KeyUp {
								nextPos = curPos
								for nextPos > 0 {
									nextPos--
									if !sameRepoTarget(items[selectable[curPos]], items[selectable[nextPos]]) {
										break
									}
								}
							} else {
								nextPos = curPos
								for nextPos < len(selectable)-1 {
									nextPos++
									if !sameRepoTarget(items[selectable[curPos]], items[selectable[nextPos]]) {
										break
									}
								}
							}
							target := items[selectable[nextPos]]
							container.Focus()
							if target.kind == sidebarWorktree {
								selectNodeWT(target.hostID, target.repo.Path, target.worktree.Path)
							} else {
								selectNodeRepo(target.hostID, target.repo.Path)
							}
							if list != nil {
								list.ScrollTo(selectable[nextPos], 0)
							}
							return true
						case key.Mods == 0 && (key.Key == ui.KeyLeft || key.Key == ui.KeyRight) && curPos >= 0:
							cur := items[selectable[curPos]]
							if cur.kind == sidebarRepo && repoHasWorktrees(cur.repo) && (act.ToggleRepoExpand != nil || act.ToggleHostRepoExpand != nil) {
								expanded := vm.IsRepoExpanded(cur.hostID, cur.repo.Path)
								if key.Key == ui.KeyRight && !expanded {
									container.Focus()
									toggleNodeExpand(cur.hostID, cur.repo.Path)
									return true
								}
								if key.Key == ui.KeyLeft && expanded {
									container.Focus()
									toggleNodeExpand(cur.hostID, cur.repo.Path)
									return true
								}
							}
							if cur.kind == sidebarWorktree && key.Key == ui.KeyLeft && (act.SelectRepo != nil || act.SelectHostRepo != nil) {
								container.Focus()
								selectNodeRepo(cur.hostID, cur.repo.Path)
								if vm.IsRepoExpanded(cur.hostID, cur.repo.Path) {
									toggleNodeExpand(cur.hostID, cur.repo.Path)
								}
								return true
							}
						}
						return false
					})
				activePane := ui.NewMemo(func() bool { return ctx.WindowActive().Get() && container.FocusWithin() }).Get
				container.Children(func() {
					list = ui.List(nodes, func(n sidebarNode) string { return n.key }, func(n sidebarNode, _ ui.ListRow) {
						switch n.kind {
						case sidebarPinnedHeader:
							sidebarPinnedHeaderRow(palette, n.pinnedCount)
						case sidebarPinnedRepo:
							sidebarHostRepoRow(palette, read, n.hostID, n.hostKind, false, true, n.hostName, n.repo, act, width, activePane)
						case sidebarHost:
							sidebarHostRow(palette, read, n.host, n.hostOpen, n.firstHost, act)
						case sidebarHostStatus:
							sidebarHostStatusRow(palette, n.host, act)
						case sidebarRepo:
							sidebarHostRepoRow(palette, read, n.hostID, n.hostKind, n.nested, false, "", n.repo, act, width, activePane)
						case sidebarGroup:
							sidebarGroupRow(palette, read, n.group, n.firstGroup, n.nested, act, draggingGroup, dragOverGroup)
						case sidebarWorktree:
							sidebarHostWorktreeRow(palette, read, n.hostID, n.hostKind, n.repo, n.worktree, n.isLastWT, act, activePane)
						case sidebarHiddenHeader:
							sidebarHiddenHeaderRow(palette, n.hiddenCount, n.hiddenOpen, func() {
								showHidden.Set(!showHidden.Peek())
							})
						case sidebarHiddenItem:
							sidebarHiddenItemRow(palette, n.hiddenEntry, n.hostName, act, width)
						}
					}).EstimatedRowHeight(ui.Untrack(palette).RepoRowHeight).Overscan(12).
						Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(4, 0, 8, 0))
					ui.Watch(func() float32 { return palette().RepoRowHeight }, func(h, _ float32) { list.EstimatedRowHeight(h) })
					rememberListScroll(list, &splits.workspaceScroll, ui.Untrack(read).SearchQuery)
				})
			})
		})
}

func repoHasWorktrees(repo model.RepoSummary) bool {
	return repo.WorktreeCount > 1 || len(repo.Worktrees) > 1
}

func hostNameByID(hosts []HostSection, hostID string) string {
	id := cmp.Or(hostID, app.LocalHostID)
	for _, h := range hosts {
		if cmp.Or(h.Meta.ID, app.LocalHostID) == id {
			return cmp.Or(h.Meta.Name, id)
		}
	}
	return id
}

func scopedBatchLabels(vm *ViewModel) (fetchBase, pullBase string) {
	fetchBase = "Fetch All Repositories"
	pullBase = "Pull All Repositories FF-Only"
	if vm.HostScope == "" || len(vm.Hosts) <= 1 {
		return fetchBase, pullBase
	}
	name := hostNameByID(vm.Hosts, vm.HostScope)
	if vm.TotalRepos > 0 {
		return fmt.Sprintf("Fetch %s (%d)", name, vm.TotalRepos),
			fmt.Sprintf("Pull %s FF-Only (%d)", name, vm.TotalRepos)
	}
	return "Fetch " + name, "Pull " + name + " FF-Only"
}

func sidebarAnyExpanded(vm *ViewModel) bool {
	if len(vm.Hosts) <= 1 {
		for _, g := range vm.Groups {
			if !vm.CollapsedGroups[g.Name] {
				return true
			}
			for _, r := range g.Repos {
				if repoHasWorktrees(r) && vm.IsRepoExpanded(app.LocalHostID, r.Path) {
					return true
				}
			}
		}
		return false
	}
	for _, h := range vm.Hosts {
		hid := cmp.Or(h.Meta.ID, app.LocalHostID)
		if vm.HostScope != "" && hid != vm.HostScope {
			continue
		}
		if vm.HostScope == "" && vm.CollapsedHosts[hid] {
			continue
		}
		omitSingleOther := len(h.Groups) == 1 && strings.EqualFold(h.Groups[0].Name, "other")
		for _, g := range h.Groups {
			if !omitSingleOther && !vm.IsGroupCollapsed(hid, g.Name) {
				return true
			}
			for _, r := range g.Repos {
				if repoHasWorktrees(r) && vm.IsRepoExpanded(hid, r.Path) {
					return true
				}
			}
		}
	}
	return false
}

type hostScopeItem struct {
	id         string
	name       string
	osName     string
	kind       app.HostKind
	status     app.HostStatus
	repoCount  int
	dirtyCount int
}

type hostScopeKey struct {
	palette theme.Palette
	scope   string
	items   []hostScopeItem
}

func findHostScopeItem(items []hostScopeItem, id string) hostScopeItem {
	for _, item := range items {
		if item.id == id {
			return item
		}
	}
	return hostScopeItem{id: id, name: id}
}

func hostScopeTotals(items []hostScopeItem) (repos, dirty int) {
	for _, item := range items {
		repos += item.repoCount
		dirty += item.dirtyCount
	}
	return repos, dirty
}

func hostStatusLabel(h HostSection) string {
	switch h.Status {
	case app.HostOnline, "":
		if h.VersionBehind {
			return "Online · Update available"
		}
		return "Online"
	case app.HostConnecting:
		return "Connecting…"
	case app.HostBootstrapping:
		return "Probing server…"
	case app.HostReconnecting:
		if h.RetryInSeconds > 0 {
			return fmt.Sprintf("Reconnecting in %ds…", h.RetryInSeconds)
		}
		return "Reconnecting…"
	case app.HostError:
		return "Error"
	default:
		return "Offline"
	}
}

func formatRepoDirtyCount(repos, dirty int) string {
	unit := "repos"
	if repos == 1 {
		unit = "repo"
	}
	if dirty > 0 {
		return fmt.Sprintf("%d %s, %d dirty", repos, unit, dirty)
	}
	return fmt.Sprintf("%d %s", repos, unit)
}

func sidebarHostSwitcher(getHostScope func() hostScopeKey, palette func() theme.Palette, act Actions, splits *SplitState) {
	popoverOpen := ui.NewSignal(false)
	popoverFilter := ui.NewSignal("")
	ui.Watch(popoverOpen.Get, func(open, _ bool) {
		if !open {
			popoverFilter.Set("")
		}
	})
	hasMultipleHosts := ui.NewMemo(func() bool {
		return len(getHostScope().items) > 1
	})
	ui.DynamicOn(hasMultipleHosts.Get, func(multiHost bool) {
		if !multiHost {
			if popoverOpen.Peek() {
				popoverOpen.Set(false)
			}
			ui.DynamicOn(palette, func(p theme.Palette) {
				ui.Text("REPOS").Style(
					s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.FontWeight(s.Semibold),
					s.LetterSpacing(0.6), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"),
				)
			})
			return
		}
		selectScope := func(id string) {
			popoverFilter.Set("")
			popoverOpen.Set(false)
			if act.SetHostScope != nil {
				act.SetHostScope(id)
			}
		}
		btnH := func() float32 { return max(24, min(32, palette().SearchHeight)) }

		anchor := ui.Row().Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Height(func() s.Length { return s.Px(btnH()) }),
			s.Gap(3),
			s.Align(s.Center),
		)
		anchor.Children(func() {
			trigger := ui.ButtonBase().
				Label("Host Scope").
				Tooltip(func() string {
					hk := getHostScope()
					if hk.scope == "" {
						return fmt.Sprintf("Host Scope: All Hosts (%d hosts) — click to switch", len(hk.items))
					}
					active := findHostScopeItem(hk.items, hk.scope)
					return fmt.Sprintf("Host Scope: %s (%s) — click to switch", active.name, formatRepoDirtyCount(active.repoCount, active.dirtyCount))
				}).
				Expanded(popoverOpen.Get).
				OnClick(func() {
					popoverOpen.Set(!popoverOpen.Peek())
				}).
				Style(
					s.MinWidth(0),
					s.Shrink(1),
					s.Height(s.Fill),
					s.Padding(0, 6),
					s.Gap(5),
					s.Align(s.Center),
					s.Radius(theme.RadiusMd),
					s.Cursor(s.CursorPointer),
					controlTransition(),
					s.Dynamic(func() s.Attr {
						hk := getHostScope()
						p := hk.palette
						bg, hoverBg := s.Transparent, p.BgHover
						if hk.scope != "" {
							active := findHostScopeItem(hk.items, hk.scope)
							if active.id != app.LocalHostID && active.kind != app.HostKindLocal {
								bg, hoverBg = p.HostRemoteSubtle, p.HostRemoteSubtle
							} else {
								bg, hoverBg = p.AccentSubtle, p.AccentSubtle
							}
						}
						return s.Of(
							s.Background(bg),
							s.Hover(s.Background(hoverBg)),
							s.Pressed(s.Background(p.BgPressed)),
						)
					}),
				)
			trigger.Children(func() {
				ui.Dynamic(func() {
					hk := getHostScope()
					p := hk.palette
					iconSz := max(11, p.FontCaption)
					if hk.scope == "" {
						icRemoteGlobe.at(iconSz, p.TextSecondary)
						ui.Text("All Hosts").Style(
							s.MinWidth(0),
							s.Shrink(1),
							s.FontSize(p.FontBodySm),
							s.FontWeight(s.Semibold),
							s.TextColor(p.TextPrimary),
							s.SingleLine(true),
							s.Ellipsis("…"),
						)
						icDown.at(max(9, p.FontCaption-2), p.TextMuted)
						return
					}
					active := findHostScopeItem(hk.items, hk.scope)
					isRemote := active.id != app.LocalHostID && active.kind != app.HostKindLocal
					fg, iconCol := p.TextPrimary, p.TextSecondary
					if isRemote {
						fg, iconCol = p.HostRemote, p.HostRemote
					}
					ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(hostStatusColor(p, active.status)), s.NoShrink(true))
					hostOSScaledIcon(active.osName, active.kind).at(iconSz, iconCol)
					ui.Text(active.name).Style(
						s.MinWidth(0),
						s.Shrink(1),
						s.FontSize(p.FontBodySm),
						s.FontWeight(s.Semibold),
						s.TextColor(fg),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
					icDown.at(max(9, p.FontCaption-2), iconCol)
				})
			})

			ui.DynamicOn(func() bool { return getHostScope().scope != "" }, func(scoped bool) {
				if !scoped {
					return
				}
				ui.ButtonBase().
					Label("Clear host scope").
					Tooltip("Show all hosts").
					OnClick(func() { selectScope("") }).
					Style(
						s.Width(20),
						s.Height(20),
						s.NoShrink(true),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Radius(theme.RadiusSm),
						s.Cursor(s.CursorPointer),
						controlTransition(),
						s.Dynamic(func() s.Attr {
							p := palette()
							return s.Of(
								s.Background(s.Transparent),
								s.Hover(s.Background(p.BgHover)),
								s.Pressed(s.Background(p.BgPressed)),
							)
						}),
					).
					Children(func() {
						ui.DynamicOn(palette, func(p theme.Palette) {
							vecClose(p.TextMuted)
						})
					})
			})
		})

		ui.PopoverBase(anchor, popoverOpen, func(panel ui.Element) {
			panel.Label("Host Scope menu").FocusGroup(ui.Vertical).TabStop(false).FocusRing(false).Style(
				s.MinWidth(236),
				s.Padding(4),
				s.Gap(4),
				s.Background(func() s.Color { return palette().BgElevated }),
				s.Radius(theme.RadiusLg),
				s.BorderWidth(1),
				s.BorderColor(func() s.Color { return palette().BorderStrong }),
				s.Shadow(func() []s.BoxShadow { return cardShadowFor(palette()) }),
				s.Overflow(s.Clip),
				popoverPanelTransition(),
			)
			ui.DynamicOn(func() bool { return len(getHostScope().items) >= 6 }, func(showFilter bool) {
				if !showFilter {
					return
				}
				ui.SearchField(popoverFilter).
					Placeholder("Filter hosts…").
					Label("Filter hosts").
					AutoFocus().
					Style(
						s.Width(s.Fill),
						s.Height(func() s.Length { return s.Px(max(26, palette().SearchHeight)) }),
						s.Padding(0, 24, 0, 26),
						s.FontSize(func() float32 { return palette().FontBodySm }),
						s.Background(func() s.Color { return palette().BgInput }),
						s.Radius(theme.RadiusMd),
						s.NoShrink(true),
					)
			})
			ui.ScrollView().Style(
				s.Width(s.Fill),
				s.MinWidth(0),
				s.MinHeight(0),
				s.MaxHeight(260),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Dynamic(func() {
						hk := getHostScope()
						p := hk.palette
						q := strings.TrimSpace(popoverFilter.Get())
						showAll := q == "" || app.FuzzyMatch("All Hosts", q)
						var matched []hostScopeItem
						for _, item := range hk.items {
							if q == "" || app.FuzzyMatch(item.name, q) || app.FuzzyMatch(item.id, q) {
								matched = append(matched, item)
							}
						}
						if showAll {
							totalRepos, totalDirty := hostScopeTotals(hk.items)
							tip := fmt.Sprintf("Show all hosts (%d hosts, %s)", len(hk.items), formatRepoDirtyCount(totalRepos, totalDirty))
							sidebarHostScopeOption(p, "All Hosts", "All Hosts", tip, hk.scope == "", false, s.Color{}, nil, totalRepos, 0, func() {
								selectScope("")
							})
							if len(matched) > 0 {
								HairlineH(p).Style(s.Margin(3, 6))
							}
						}
						for _, item := range matched {
							hid := item.id
							isRemote := hid != app.LocalHostID && item.kind != app.HostKindLocal
							tip := fmt.Sprintf("%s (%s)", item.name, formatRepoDirtyCount(item.repoCount, item.dirtyCount))
							sidebarHostScopeOption(p, item.name, "Scope "+item.name, tip, hk.scope == hid, isRemote, hostStatusColor(p, item.status), hostOSIcon(item.osName, item.kind), item.repoCount, item.dirtyCount, func() {
								selectScope(hid)
							})
						}
						if !showAll && len(matched) == 0 {
							ui.Text("No matching hosts").Style(
								s.Padding(10, 8),
								s.FontSize(p.FontCaption),
								s.TextColor(p.TextMuted),
								s.SingleLine(true),
							)
						}
					})
				})
			})
			ui.DynamicOn(palette, func(p theme.Palette) {
				HairlineH(p).Style(s.Margin(2, 4))
				ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
					sidebarHostScopeAction(p, "+ Add Computer…", act.OpenAddComputer == nil, func() {
						popoverOpen.Set(false)
						if act.OpenAddComputer != nil {
							act.OpenAddComputer(AddComputerPeer)
						}
					})
					sidebarHostScopeAction(p, "Remote Settings…", splits == nil, func() {
						popoverOpen.Set(false)
						if splits != nil {
							splits.openSettings(SettingsRemote, act)
						}
					})
				})
			})
		}, ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 4, EdgeMargin: 8})
	})
}

func sidebarHostScopeAction(p theme.Palette, label string, disabled bool, onClick func()) {
	fg := p.TextSecondary
	if disabled {
		fg = p.TextMuted
	}
	ui.ButtonBase().
		Label(label).
		Disabled(disabled).
		OnClick(onClick).
		Style(
			s.Width(s.Fill),
			s.Height(26),
			s.Padding(0, 8),
			s.Align(s.Center),
			s.Radius(theme.RadiusMd),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.BgHover)),
			s.Pressed(s.Background(p.BgPressed)),
		).
		Children(func() {
			ui.Text(label).Style(
				s.FontSize(p.FontBodySm),
				s.FontWeight(s.Medium),
				s.TextColor(fg),
				s.SingleLine(true),
			)
		})
}

func sidebarHostScopeOption(p theme.Palette, text, label, tip string, selected, isRemote bool, dotCol s.Color, osIcon vectorIcon, repoCount, dirtyCount int, onClick func()) {
	bg, hoverBg, weight := s.Transparent, p.BgHover, s.Medium
	iconCol, checkCol := p.TextSecondary, p.Accent
	if isRemote {
		iconCol = p.HostRemote
		checkCol = p.HostRemote
	}
	if selected {
		if isRemote {
			bg, hoverBg = p.HostRemoteSubtle, p.HostRemoteSubtle
		} else {
			bg, hoverBg = p.AccentSubtle, p.AccentSubtle
		}
		weight = s.Semibold
		if osIcon == nil {
			iconCol = p.Accent
		}
	}
	btn := ui.ButtonBase().
		Label(label).
		Tooltip(tip).
		AccessSelected(selected).
		OnClick(onClick).
		Style(
			s.Width(s.Fill),
			s.MinWidth(0),
			s.Height(max(26, p.RepoRowHeight-2)),
			s.Padding(0, 8),
			s.Gap(6),
			s.Align(s.Center),
			s.Radius(theme.RadiusMd),
			s.Background(bg),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(hoverBg)),
			s.Pressed(s.Background(p.BgPressed)),
			controlTransition(),
		)
	btn.Children(func() {
		if osIcon != nil {
			osIcon(iconCol)
		} else {
			icRemoteGlobe.at(12, iconCol)
		}
		if dotCol != (s.Color{}) {
			ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(dotCol), s.NoShrink(true))
		}
		ui.Text(text).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.FontSize(p.FontBodySm),
			s.FontWeight(weight),
			s.TextColor(p.TextPrimary),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)
		if repoCount > 0 || dirtyCount > 0 {
			ui.Text(formatRepoDirtyCount(repoCount, dirtyCount)).Style(
				s.Font(theme.FontMono),
				s.FontSize(min(p.FontCaption, 10.5)),
				s.FontFeatures("tnum"),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
				s.NoShrink(true),
			)
		}
		ui.Box().Style(s.Width(12), s.Height(12), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			if selected {
				vecCheck(checkCol)
			}
		})
	})
}

func workspaceToolbarActions(
	p theme.Palette,
	busy, hasRepos, hasCollapsible, sortActive, anyExpanded bool,
	scopeName string, scoped bool,
	fetchBase, pullBase string, fetchShortcut, pullShortcut, refreshShortcut ui.KeyShortcut,
	fetchTip, pullTip, refreshTip string,
	act Actions, btnSz float32,
) {
	batchDisabled := busy || !hasRepos
	fetchAll := func() {
		if act.BatchFetch != nil {
			act.BatchFetch("")
		}
	}
	pullAll := func() {
		if act.BatchPullFF != nil {
			act.BatchPullFF("")
		}
	}
	collapseLabel := "Expand All"
	toggleCollapse := func() { safeCall(act.ExpandAllSidebar) }
	if anyExpanded {
		collapseLabel = "Collapse All"
		toggleCollapse = func() { safeCall(act.CollapseAllSidebar) }
	}
	iconSz := max(12, p.ToolbarIconSize-2)
	syncTip := "Sync repositories (Fetch, Pull FF, Refresh)"
	if scoped && scopeName != "" {
		syncTip = fmt.Sprintf("Sync %s (Fetch, Pull FF, Refresh)", scopeName)
	}
	viewTip := "View options"
	if sortActive {
		viewTip = "View options · Sorted by activity"
	}

	ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		toolbarScaledIconButton(p, "Sync", syncTip, icFetch, btnSz, iconSz, busy, nil).
			Menu(func(menu *ui.Menu) {
				fi := menu.Item(fetchBase).Tooltip(fetchTip).Disabled(batchDisabled).OnClick(fetchAll)
				if !fetchShortcut.IsZero() {
					fi.Shortcut(fetchShortcut.Mods, fetchShortcut.Key)
				}
				pi := menu.Item(pullBase).Tooltip(pullTip).Disabled(batchDisabled).OnClick(pullAll)
				if !pullShortcut.IsZero() {
					pi.Shortcut(pullShortcut.Mods, pullShortcut.Key)
				}
				menu.Separator()
				ri := menu.Item("Refresh All Repositories").Tooltip(refreshTip).Disabled(busy).OnClick(func() { safeCall(act.RefreshAll) })
				if !refreshShortcut.IsZero() {
					ri.Shortcut(refreshShortcut.Mods, refreshShortcut.Key)
				}
			})

		viewFg, viewBg, viewHover := p.TextSecondary, s.Transparent, p.BgHover
		if sortActive {
			viewFg, viewBg, viewHover = p.Accent, p.AccentSubtle, p.AccentSubtle
		}
		ui.ButtonBase().Label("View options").Tooltip(viewTip).AccessSelected(sortActive).
			Style(
				s.Width(btnSz), s.Height(btnSz), s.Radius(theme.RadiusMd), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
				s.Background(viewBg), s.Hover(s.Background(viewHover)), s.Pressed(s.Background(p.BgPressed)),
			).
			Menu(func(menu *ui.Menu) {
				menu.Item("Sort by Group").Radio(!sortActive).OnClick(func() {
					if act.SetRepoSort != nil {
						act.SetRepoSort(config.RepoSortGroup)
					}
				})
				menu.Item("Sort by Activity").Subtitle("Dirty & behind first").Radio(sortActive).OnClick(func() {
					if act.SetRepoSort != nil {
						act.SetRepoSort(config.RepoSortActive)
					}
				})
				menu.Separator()
				menu.Item(collapseLabel).Disabled(!hasCollapsible).OnClick(toggleCollapse)
			}).
			Children(func() {
				icSliders.at(iconSz, viewFg)
				if sortActive {
					ui.Box().HitTest(func(float32, float32, ui.Rect) bool { return false }).Style(
						s.Position(s.Absolute), s.Top(3), s.Right(3),
						s.Width(4), s.Height(4), s.Radius(2), s.Background(p.Accent),
					)
				}
			})
	})
}

func flattenSidebar(vm ViewModel) []sidebarNode {
	return flattenSidebarWithHidden(vm, false)
}

func flattenSidebarWithHidden(vm ViewModel, showHidden bool) []sidebarNode {
	var nodes []sidebarNode
	multiHost := len(vm.Hosts) > 1
	showHostTag := multiHost && vm.HostScope == ""

	if len(vm.PinnedRepos) > 0 {
		nodes = append(nodes, sidebarNode{
			key:         "pinned:hdr",
			kind:        sidebarPinnedHeader,
			pinnedCount: len(vm.PinnedRepos),
		})
		for _, item := range vm.PinnedRepos {
			hid := cmp.Or(item.HostID, app.LocalHostID)
			tag := ""
			if showHostTag {
				tag = cmp.Or(item.HostName, hostNameByID(vm.Hosts, hid))
			}
			nodes = append(nodes, sidebarNode{
				key:      "pin:" + hid + ":" + item.Repo.Path,
				kind:     sidebarPinnedRepo,
				hostID:   hid,
				hostKind: item.HostKind,
				hostName: tag,
				repo:     item.Repo,
			})
		}
	}

	hasPinned := len(vm.PinnedRepos) > 0
	appendGroups := func(hid string, hKind app.HostKind, groups []GroupSection, nested, omitSingleOther, localKeys bool) {
		for gi, g := range groups {
			dirty := 0
			for _, r := range g.Repos {
				if r.StagedCount > 0 || r.UnstagedCount > 0 || r.UntrackedCount > 0 {
					dirty++
				}
			}
			collapsed := false
			if !omitSingleOther {
				gKey := "g:" + hid + ":" + g.Name
				if localKeys {
					gKey = "g:" + g.Name
					collapsed = vm.CollapsedGroups[g.Name]
				} else {
					collapsed = vm.IsGroupCollapsed(hid, g.Name)
				}
				nodes = append(nodes, sidebarNode{
					key:      gKey,
					kind:     sidebarGroup,
					hostID:   hid,
					hostKind: hKind,
					nested:   nested,
					group: sidebarGroupMeta{
						hostID:     hid,
						name:       g.Name,
						repoCount:  len(g.Repos),
						dirtyCount: dirty,
						collapsed:  collapsed,
					},
					firstGroup: gi == 0 && (nested || !hasPinned),
				})
				if collapsed {
					continue
				}
			}
			for _, repo := range g.Repos {
				rKey := "r:" + hid + ":" + repo.Path
				expanded := vm.IsRepoExpanded(hid, repo.Path)
				if localKeys {
					rKey = "r:" + repo.Path
					expanded = vm.ExpandedRepos[repo.Path]
				}
				nodes = append(nodes, sidebarNode{
					key:      rKey,
					kind:     sidebarRepo,
					hostID:   hid,
					hostKind: hKind,
					nested:   nested,
					repo:     repo,
				})
				if repoHasWorktrees(repo) && expanded {
					for idx, wt := range repo.Worktrees {
						wKey := "w:" + hid + ":" + repo.Path + ":" + wt.Path
						if localKeys {
							wKey = "w:" + repo.Path + ":" + wt.Path
						}
						nodes = append(nodes, sidebarNode{
							key:      wKey,
							kind:     sidebarWorktree,
							hostID:   hid,
							hostKind: hKind,
							nested:   nested,
							repo:     repo,
							worktree: wt,
							isLastWT: idx == len(repo.Worktrees)-1,
						})
					}
				}
			}
		}
	}

	if !multiHost {
		appendGroups(app.LocalHostID, app.HostKindLocal, vm.Groups, false, false, true)
	} else if vm.HostScope != "" {
		for _, h := range vm.Hosts {
			hid := cmp.Or(h.Meta.ID, app.LocalHostID)
			if hid != vm.HostScope {
				continue
			}
			if h.Status != app.HostOnline && h.Status != "" {
				nodes = append(nodes, sidebarNode{
					key:      "hs:" + hid,
					kind:     sidebarHostStatus,
					hostID:   hid,
					hostKind: h.Meta.Kind,
					host:     h,
				})
				break
			}
			omitSingleOther := len(h.Groups) == 1 && strings.EqualFold(h.Groups[0].Name, "other")
			appendGroups(hid, h.Meta.Kind, h.Groups, false, omitSingleOther, false)
			break
		}
	} else {
		for hi, h := range vm.Hosts {
			hid := cmp.Or(h.Meta.ID, app.LocalHostID)
			open := !vm.CollapsedHosts[hid]
			nodes = append(nodes, sidebarNode{
				key:       "h:" + hid,
				kind:      sidebarHost,
				hostID:    hid,
				hostKind:  h.Meta.Kind,
				host:      h,
				hostOpen:  open,
				firstHost: hi == 0 && !hasPinned,
			})
			if !open {
				continue
			}
			if h.Status != app.HostOnline && h.Status != "" {
				nodes = append(nodes, sidebarNode{
					key:      "hs:" + hid,
					kind:     sidebarHostStatus,
					hostID:   hid,
					hostKind: h.Meta.Kind,
					host:     h,
				})
				continue
			}
			omitSingleOther := len(h.Groups) == 1 && strings.EqualFold(h.Groups[0].Name, "other")
			appendGroups(hid, h.Meta.Kind, h.Groups, true, omitSingleOther, false)
		}
	}

	if len(vm.HiddenEntries) > 0 {
		nodes = append(nodes, sidebarNode{
			key:         "hidden:hdr",
			kind:        sidebarHiddenHeader,
			hiddenCount: len(vm.HiddenEntries),
			hiddenOpen:  showHidden,
		})
		if showHidden {
			for _, entry := range vm.HiddenEntries {
				hid := cmp.Or(entry.HostID, app.LocalHostID)
				kindTag := "r"
				if entry.IsDir {
					kindTag = "d"
				}
				tag := ""
				if showHostTag {
					tag = hostNameByID(vm.Hosts, hid)
				}
				nodes = append(nodes, sidebarNode{
					key:         "hidden:" + hid + ":" + kindTag + ":" + entry.Value,
					kind:        sidebarHiddenItem,
					hostID:      hid,
					hostName:    tag,
					hiddenEntry: entry,
				})
			}
		}
	}
	return nodes
}

func sidebarEmpty(p theme.Palette, vm ViewModel, act Actions) {
	if vm.Scanning {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
			ui.Spinner().Style(s.TextColor(p.Accent))
			ui.Text("Scanning repositories…").Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextMuted))
		})
		return
	}
	if vm.SearchQuery != "" || vm.Filter != FilterAll {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(16), s.Gap(8)).Children(func() {
			ui.Text("No matching repositories").Style(s.FontSize(p.FontBody), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary))
			ActionButton(p, "Clear Filters", BtnSecondary, false, func() {
				if act.SetSearch != nil {
					act.SetSearch("")
				}
				if act.SetFilter != nil {
					act.SetFilter(FilterAll)
				}
			})
		})
		return
	}
	if vm.HostScope != "" && len(vm.Hosts) > 1 {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(16), s.Gap(8)).Children(func() {
			ui.Text("No repositories on this host").Style(s.FontSize(p.FontBody), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary))
			ActionButton(p, "Show All Hosts", BtnSecondary, false, func() {
				if act.SetHostScope != nil {
					act.SetHostScope("")
				}
			})
		})
		return
	}
	EmptyState(p, "No repositories found", "Check roots in ~/.config/grove/config.toml.")
}

type groupDragPayload struct{ Name string }

func hostStatusColor(p theme.Palette, status app.HostStatus) s.Color {
	switch status {
	case app.HostOnline:
		return p.HealthOK
	case app.HostConnecting, app.HostBootstrapping, app.HostReconnecting:
		return p.HealthWarn
	case app.HostError:
		return p.HealthErr
	default:
		return p.TextMuted
	}
}

func sidebarHostRow(palette func() theme.Palette, read func() *ViewModel, host HostSection, open, first bool, act Actions) {
	hid := cmp.Or(host.Meta.ID, app.LocalHostID)
	hovered := ui.NewSignal(false)
	name := cmp.Or(host.Meta.Name, hid)
	isLocal := host.Meta.Kind == app.HostKindLocal || hid == app.LocalHostID
	isOnline := host.Status == app.HostOnline || host.Status == ""

	row := ui.Column().Style(s.Width(s.Fill)).OnHover(hovered.Set)
	if !first {
		row.Style(s.MarginTop(10))
	}
	row.Children(func() {
		if !first {
			ui.DynamicOn(palette, func(p theme.Palette) { HairlineH(p) })
		}
		ui.DynamicOn(palette, func(p theme.Palette) {
			iconCol := p.TextSecondary
			if !isLocal {
				iconCol = p.HostRemote
			}
			bar := ui.Row().Style(
				s.Width(s.Fill),
				s.Height(30),
				s.Padding(0, 8),
				s.Gap(5),
				s.Align(s.Center),
				s.Background(p.BgPane),
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(p.BorderHairline),
				s.Hover(s.Background(p.BgHover)),
				s.Cursor(s.CursorPointer),
			).ContextMenu(func(m *ui.Menu) {
				m.Item("Focus Host").Disabled(act.SetHostScope == nil).OnClick(func() { act.SetHostScope(hid) })
				m.Separator()
				m.Item("Refresh Host").Disabled(act.RefreshHost == nil).OnClick(func() { act.RefreshHost(hid) })
				m.Item("Fetch All on Host").Disabled(!isOnline || act.FetchHost == nil).OnClick(func() { act.FetchHost(hid) })
				if !isLocal {
					m.Separator()
					if isOnline {
						m.Item("Disconnect").Disabled(act.DisconnectHost == nil).OnClick(func() { act.DisconnectHost(hid) })
					} else {
						m.Item("Reconnect").Disabled(act.ReconnectHost == nil).OnClick(func() { act.ReconnectHost(hid) })
					}
					if host.Meta.Kind == app.HostKindSSH && host.VersionBehind {
						m.Item("Upgrade Remote Grove…").Disabled(act.UpgradeHost == nil).OnClick(func() { act.UpgradeHost(hid) })
					}
					m.Item("Edit Host…").Disabled(act.OpenEditComputer == nil).OnClick(func() { act.OpenEditComputer(hid) })
				}
			})
			bar.Children(func() {
				toggleBtn := ui.ButtonBase().
					Label("Host "+name).
					Expanded(open).
					OnClick(func() {
						if act.ToggleHost != nil {
							act.ToggleHost(hid)
						}
					}).
					Style(
						s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer),
					)
				toggleBtn.Children(func() {
					vecChevron(open, p.TextMuted)
					hostOSIcon(host.Meta.OS, host.Meta.Kind)(iconCol)
					ui.Text(name).TooltipTruncated().Style(
						s.Grow(1),
						s.MinWidth(0),
						s.FontSize(p.FontBodySm),
						s.FontWeight(s.Semibold),
						s.TextColor(p.TextPrimary),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
				})

				if host.VersionBehind && host.Meta.Version != "" {
					verLabel := "v" + strings.TrimPrefix(host.Meta.Version, "v") + " ↑"
					tip := "Remote Grove " + verLabel + " is older than this client"
					if host.Meta.Kind == app.HostKindSSH {
						tip += " — click to upgrade and restart"
					}
					pill := ui.ButtonBase().Label("Upgrade "+name).Tooltip(tip).
						Style(
							s.Padding(1, 5), s.Radius(theme.RadiusSm), s.NoShrink(true),
							s.Background(p.HealthWarn.Alpha(0.14)), s.Cursor(s.CursorPointer),
							s.Hover(s.Background(p.HealthWarn.Alpha(0.24))),
						).
						OnClick(func() {
							if host.Meta.Kind == app.HostKindSSH && act.UpgradeHost != nil {
								act.UpgradeHost(hid)
							}
						})
					pill.Children(func() {
						ui.Text(verLabel).Style(
							s.Font(theme.FontMono), s.FontSize(11), s.FontWeight(s.Medium),
							s.FontFeatures("tnum"), s.TextColor(p.HealthWarn), s.SingleLine(true),
						)
					})
				}

				ui.Box().Label(string(host.Status)).Style(
					s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
					s.Background(hostStatusColor(p, host.Status)),
				)

				ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(strconv.Itoa(host.RepoCount)).Tooltip(fmt.Sprintf("%d repositories", host.RepoCount)).Style(
						s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontFeatures("tnum"),
						s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true),
					)
					if host.DirtyCount > 0 {
						Badge(p, strconv.Itoa(host.DirtyCount), p.Modified, p.Modified.Alpha(0.14)).
							Tooltip(fmt.Sprintf("%d dirty repositories", host.DirtyCount))
					}
				})

				ui.Show(hovered.Get, func() {
					ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						if act.SetHostScope != nil {
							MiniAction(p, "Focus", "Focus "+name, false, func() { act.SetHostScope(hid) })
						}
						actionTip := "Refresh " + name
						actionFn := func() {
							if act.RefreshHost != nil {
								act.RefreshHost(hid)
							}
						}
						if !isOnline && !isLocal {
							actionTip = "Reconnect " + name
							actionFn = func() {
								if act.ReconnectHost != nil {
									act.ReconnectHost(hid)
								}
							}
						}
						MiniAction(p, "", actionTip, false, actionFn, vecRefresh)
					})
				})
			})
		})
	})
}

func sidebarHostStatusRow(palette func() theme.Palette, host HostSection, act Actions) {
	hid := cmp.Or(host.Meta.ID, app.LocalHostID)
	ui.DynamicOn(palette, func(p theme.Palette) {
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(6, 12), s.Gap(6), s.Align(s.Center),
		).Children(func() {
			switch host.Status {
			case app.HostConnecting, app.HostBootstrapping:
				ui.Spinner().Style(s.Width(12), s.Height(12), s.TextColor(p.Accent), s.NoShrink(true))
				msg := "Connecting…"
				if host.Status == app.HostBootstrapping {
					msg = "Probing Linux server…"
				}
				ui.Text(msg).Style(
					s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
					s.SingleLine(true), s.Ellipsis("…"),
				)
			case app.HostReconnecting:
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(p.HealthWarn))
				msg := "Reconnecting…"
				if host.RetryInSeconds > 0 {
					msg = fmt.Sprintf("Reconnecting in %ds…", host.RetryInSeconds)
				}
				ui.Text(msg).Tooltip(cmp.Or(host.LastError, msg)).Style(
					s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
					s.SingleLine(true), s.Ellipsis("…"),
				)
				MiniAction(p, "Retry", "Retry connection to "+host.Meta.Name, false, func() {
					if act.ReconnectHost != nil {
						act.ReconnectHost(hid)
					}
				})
			default:
				dotCol := p.TextMuted
				if host.Status == app.HostError {
					dotCol = p.HealthErr
				}
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(dotCol))
				msg := cmp.Or(strings.TrimSpace(host.LastError), "Disconnected")
				ui.Text(msg).Tooltip(msg).Style(
					s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
					s.SingleLine(true), s.Ellipsis("…"),
				)
				MiniAction(p, "Reconnect", "Reconnect to "+host.Meta.Name, false, func() {
					if act.ReconnectHost != nil {
						act.ReconnectHost(hid)
					}
				})
			}
		})
	})
}

func sidebarGroupRow(palette func() theme.Palette, read func() *ViewModel, group sidebarGroupMeta, first, nested bool, act Actions, draggingGroup, dragOverGroup *ui.Signal[string]) {
	hostID := cmp.Or(group.hostID, app.LocalHostID)
	name := group.name
	hovered := ui.NewSignal(false)
	fetchGroup := func() {
		if act.BatchFetchHostGroup != nil && (hostID != app.LocalHostID || act.BatchFetch == nil) {
			act.BatchFetchHostGroup(hostID, name)
		} else if act.BatchFetch != nil {
			act.BatchFetch(name)
		}
	}
	row := ui.Column().Style(s.Width(s.Fill)).OnHover(hovered.Set).ContextMenu(func(m *ui.Menu) {
		m.Item("Fetch Group").Disabled(act.BatchFetchHostGroup == nil && act.BatchFetch == nil).OnClick(fetchGroup)
		m.Item("Hide Directory / Group").Disabled(act.HideDir == nil).OnClick(func() {
			if act.HideDir != nil {
				act.HideDir(hostID, name)
			}
		})
	})
	if !first {
		if nested {
			row.Style(s.MarginTop(8))
		} else {
			row.Style(s.MarginTop(12))
		}
	}
	allowReorder := act.ReorderGroup != nil && hostID == app.LocalHostID && !nested
	if allowReorder {
		row.Drag(groupDragPayload{Name: name}).OnDragging(func(active bool) {
			if active {
				draggingGroup.Set(name)
			} else {
				draggingGroup.Set("")
				dragOverGroup.Set("")
			}
		}).OnDragOver(func(v groupDragPayload, over bool) {
			if over && v.Name != name {
				dragOverGroup.Set(name)
			} else if dragOverGroup.Get() == name {
				dragOverGroup.Set("")
			}
		}).OnDrop(func(v groupDragPayload, _ ui.Point) {
			if v.Name != name {
				act.ReorderGroup(v.Name, name)
			}
		})
		row.Style(s.Opacity(func() float32 {
			if draggingGroup.Get() == name {
				return 0.55
			}
			return 1
		}), s.Background(func() s.Color {
			if dragOverGroup.Get() == name {
				return palette().AccentSubtle
			}
			return s.Transparent
		}))
	}
	row.Children(func() {
		type headerState struct {
			palette  theme.Palette
			expanded bool
		}
		ui.DynamicOn(func() headerState {
			return headerState{palette(), !read().IsGroupCollapsed(hostID, name)}
		}, func(state headerState) {
			p := state.palette
			hdr := SectionHeader(p, name, group.repoCount, state.expanded, func() {
				if act.ToggleHostGroup != nil && (hostID != app.LocalHostID || act.ToggleGroup == nil) {
					act.ToggleHostGroup(hostID, name)
				} else if act.ToggleGroup != nil {
					act.ToggleGroup(name)
				}
			}, func() {
				MiniAction(p, "Fetch", "Fetch group "+name, false, fetchGroup).Style(s.Opacity(func() float32 {
					if hovered.Get() {
						return 1
					}
					return 0
				}), s.FocusVisible(s.Opacity(1)), miniActionTransition())
			})
			if nested {
				hdr.Style(s.Padding(0, 8, 0, 14))
			}
		})
		if allowReorder {
			ui.Box().HitTest(func(float32, float32, ui.Rect) bool { return false }).Style(
				s.Position(s.Absolute), s.Left(3), s.Top(0), s.Bottom(0), s.Width(6),
				s.Opacity(func() float32 {
					if hovered.Get() || draggingGroup.Get() == name {
						return 1
					}
					return 0
				}),
				miniActionTransition(),
			).Draw(func(painter *ui.Painter, r ui.Rect) {
				col := palette().TextMuted.Alpha(0.65)
				midY := r.Y + r.H/2
				for _, dx := range []float32{1.5, 4.5} {
					for _, dy := range []float32{-3, 0, 3} {
						painter.Fill(ui.Rect{X: r.X + dx - 0.75, Y: midY + dy - 0.75, W: 1.5, H: 1.5}, col, 0.75)
					}
				}
			})
			dropBelow := func() bool {
				source := draggingGroup.Get()
				for _, group := range read().Groups {
					if group.Name == name {
						return false
					}
					if group.Name == source {
						return true
					}
				}
				return false
			}
			for i, edge := range []s.Attr{s.Top(0), s.Bottom(0)} {
				ui.Box().Style(s.Position(s.Absolute), edge, s.Left(0), s.Right(0), s.Height(2), s.Background(func() s.Color {
					if dragOverGroup.Get() == name && dropBelow() == (i == 1) {
						return palette().Accent
					}
					return s.Transparent
				}))
			}
		}
	})
}

func sidebarPinnedHeaderRow(palette func() theme.Palette, count int) {
	ui.DynamicOn(palette, func(p theme.Palette) {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Height(p.FileRowHeight),
			s.Padding(0, 8),
			s.Gap(5),
			s.Align(s.Center),
		).Children(func() {
			vecPin(p.TextMuted)
			ui.Text("PINNED").Style(
				s.FontSize(p.FontCaption),
				s.FontWeight(s.Semibold),
				s.LetterSpacing(0.6),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
			)
			ui.Text(strconv.Itoa(count)).Style(
				s.Font(theme.FontMono),
				s.FontSize(p.FontCaption),
				s.FontFeatures("tnum"),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
			)
		})
	})
}

func sidebarHiddenHeaderRow(palette func() theme.Palette, count int, open bool, onToggle func()) {
	ui.Column().Style(s.Width(s.Fill), s.MarginTop(10)).Children(func() {
		ui.DynamicOn(palette, func(p theme.Palette) {
			HairlineH(p)
			ui.Row().Style(
				s.Width(s.Fill),
				s.Height(p.FileRowHeight),
				s.Padding(0, 8),
				s.Align(s.Center),
			).Children(func() {
				btn := ui.ButtonBase().
					Label(fmt.Sprintf("Hidden (%d)", count)).
					Expanded(open).
					OnClick(onToggle).
					Style(
						s.Gap(4),
						s.Align(s.Center),
						s.Padding(2, 4),
						s.Radius(theme.RadiusSm),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(p.BgHover)),
					)
				btn.Children(func() {
					vecChevron(open, p.TextMuted)
					vecEyeOff(p.TextMuted)
					ui.Text(fmt.Sprintf("HIDDEN (%d)", count)).Style(
						s.FontSize(p.FontCaption),
						s.FontWeight(s.Semibold),
						s.LetterSpacing(0.6),
						s.TextColor(p.TextMuted),
						s.SingleLine(true),
					)
				})
			})
		})
	})
}

func sidebarHostBadgeMaxWidth(p theme.Palette, paneW float32, wrapped bool) float32 {
	if wrapped {
		w := max(108, p.FontCaption*10)
		if paneW > 0 {
			w = min(w, max(64, paneW-72))
		}
		return w
	}
	w := max(76, p.FontCaption*7)
	if paneW > 0 {
		w = min(w, max(48, paneW*0.38))
	}
	return w
}

func sidebarHiddenItemRow(palette func() theme.Palette, entry app.HiddenEntry, hostBadge string, act Actions, width func() float32) {
	kindLabel := "Repo"
	if entry.IsDir {
		kindLabel = "Dir"
	}
	type hiddenItemKey struct {
		palette theme.Palette
		paneW   float32
	}
	ui.DynamicOn(func() hiddenItemKey {
		return hiddenItemKey{palette: palette(), paneW: float32(int(width()))}
	}, func(key hiddenItemKey) {
		p := key.palette
		ui.Row().Style(
			s.Width(s.Fill),
			s.Height(p.WorktreeRowHeight),
			s.Padding(0, 8, 0, 12),
			s.Margin(0, 4),
			s.Gap(5),
			s.Align(s.Center),
			s.Radius(theme.RadiusSm),
			s.Hover(s.Background(p.BgHover)),
		).Children(func() {
			Badge(p, kindLabel, p.TextMuted, p.BgControl)
			ui.Text(entry.Label).Tooltip(entry.Value).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.FontSize(p.FontBodySm),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)
			if hostBadge != "" {
				Badge(p, hostBadge, p.TextMuted, p.BgControl, s.MaxWidth(sidebarHostBadgeMaxWidth(p, key.paneW, false)), s.Ellipsis("…")).Tooltip(hostBadge)
			}
			MiniAction(p, "Unhide", "Unhide "+entry.Label, false, func() {
				if act.UnhideEntry != nil {
					act.UnhideEntry(entry)
				}
			})
		})
	})
}

func sidebarRepoRow(palette func() theme.Palette, read func() *ViewModel, repo model.RepoSummary, act Actions, width func() float32, activePane ...func() bool) {
	sidebarHostRepoRow(palette, read, app.LocalHostID, app.HostKindLocal, false, false, "", repo, act, width, activePane...)
}

func sidebarHostRepoRow(palette func() theme.Palette, read func() *ViewModel, hostID string, hostKind app.HostKind, nested, pinned bool, hostBadge string, repo model.RepoSummary, act Actions, width func() float32, activePane ...func() bool) {
	hostID = cmp.Or(hostID, app.LocalHostID)
	isRemote := hostID != app.LocalHostID
	branch, branchTip := repo.Branch, repo.Branch
	detached := repo.Detached || branch == ""
	if detached {
		branch, branchTip = shortDetached(repo.HeadSHA), repo.HeadSHA
	}
	selected := func() bool {
		return read().IsSelectedRepo(hostID, repo.Path)
	}
	active := func() bool { return paneActive(activePane...) }
	hasWorktrees := !pinned && repoHasWorktrees(repo)
	showWorktreeCount := !pinned && repo.WorktreeCount > 1
	isCleanSynced := repo.StagedCount == 0 && repo.UnstagedCount == 0 && repo.UntrackedCount == 0 &&
		repo.Ahead == 0 && repo.Behind == 0 && !showWorktreeCount
	var tokens int
	for _, count := range []int{repo.StagedCount, repo.UnstagedCount, repo.UntrackedCount, repo.Ahead, repo.Behind} {
		if count > 0 {
			tokens++
		}
	}
	if showWorktreeCount {
		tokens++
	}
	compact := func() bool {
		p := palette()
		paneW := width()
		telemetryWidth := 18 * float32(tokens)
		if sum := read().RepoOperationSummary(hostID, repo.Path); sum.InProgress || sum.HasConflicts {
			telemetryWidth += 64
		}
		baseWidth := float32(140)
		if hostBadge != "" {
			baseWidth += sidebarHostBadgeMaxWidth(p, paneW, false) + 16 + max(0, (p.FontBody-13)*6)
		}
		return paneW < baseWidth+telemetryWidth
	}
	wrappedHost := func() bool { return hostBadge != "" && compact() }
	topRowHeight := func(p theme.Palette, wrapped bool) float32 {
		if wrapped {
			return max(18, p.RepoRowHeight-6)
		}
		return p.RepoRowHeight
	}
	secondRowHeight := func(p theme.Palette) float32 {
		return max(20, p.FontCaption+8)
	}
	rowHeight := func() float32 {
		p := palette()
		if wrappedHost() {
			return topRowHeight(p, true) + secondRowHeight(p)
		}
		return p.RepoRowHeight
	}

	hovered := ui.NewSignal(false)
	background := func() s.Color {
		p := palette()
		if selected() {
			if active() {
				if isRemote {
					return p.HostRemoteSubtle
				}
				return p.BgSelected
			}
			return p.BgSelectedInactive
		}
		if hovered.Get() {
			return p.BgHover
		}
		return s.Transparent
	}
	selectThisRepo := func() {
		if act.SelectHostRepo != nil && (isRemote || act.SelectRepo == nil) {
			act.SelectHostRepo(hostID, repo.Path)
		} else if act.SelectRepo != nil {
			act.SelectRepo(repo.Path)
		}
	}
	toggleThisExpand := func() {
		if act.ToggleHostRepoExpand != nil && (isRemote || act.ToggleRepoExpand == nil) {
			act.ToggleHostRepoExpand(hostID, repo.Path)
		} else if act.ToggleRepoExpand != nil {
			act.ToggleRepoExpand(repo.Path)
		}
	}
	withRepo := func(action func()) func() {
		return func() {
			selectThisRepo()
			safeCall(action)
		}
	}
	busy := func() bool { vm := read(); return vm.BusyMessage != "" || vm.SyncRunning }
	fetch := func() {
		if act.FetchHostRepo != nil && (isRemote || act.FetchRepo == nil) {
			act.FetchHostRepo(hostID, repo.Path)
		} else if act.FetchRepo != nil {
			act.FetchRepo(repo.Path)
		}
	}
	pull := func(strategy model.PullStrategy) {
		if act.PullHostRepo != nil && (isRemote || act.PullRepo == nil) {
			act.PullHostRepo(hostID, repo.Path, strategy)
		} else if act.PullRepo != nil {
			act.PullRepo(repo.Path, strategy)
		}
	}
	copyRemote := copyValue(repo.Path, "remote path", act)

	leftPad := float32(4)
	if nested {
		leftPad = 10
	}

	renderHostBadge := func(p theme.Palette, paneW float32, wrapped bool) {
		badgeFg, badgeBg := p.TextMuted, p.BgControl
		if isRemote {
			badgeFg, badgeBg = p.HostRemote, p.HostRemoteSubtle
		}
		Badge(p, hostBadge, badgeFg, badgeBg, s.MaxWidth(sidebarHostBadgeMaxWidth(p, paneW, wrapped)), s.Ellipsis("…")).
			Label("Host " + hostBadge).
			Tooltip(hostBadge)
	}
	renderBranchText := func(p theme.Palette, minW float32) {
		branchCol := p.TextSecondary
		if detached {
			branchCol = p.Modified
		} else if isCleanSynced {
			branchCol = p.TextMuted
		}
		branchText := ui.Text(branch).Style(
			s.MinWidth(minW),
			s.MaxWidth(max(96, p.FontCaption*9)),
			s.Shrink(1),
			s.Font(theme.FontMono),
			s.FontSize(p.FontCaption),
			s.TextColor(branchCol),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)
		if detached && branchTip != "" && branchTip != branch {
			branchText.Tooltip(branchTip)
		} else {
			branchText.TooltipTruncated()
		}
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(func() s.Length { return s.Px(rowHeight()) }),
		s.Overflow(s.Clip),
		s.Padding(0, 6, 0, leftPad),
		s.Margin(0, 4),
		s.Justify(s.Center),
		s.Radius(theme.RadiusMd),
		s.Background(background),
	).OnHover(hovered.Set).ContextMenu(func(m *ui.Menu) {
		m.Item("Fetch (--prune)").Disabled(busy()).OnClick(fetch)
		m.Item("Pull (Fast-Forward)").Disabled(busy()).OnClick(func() { pull(model.PullFFOnly) })
		m.Item("Pull (Rebase)").Disabled(busy()).OnClick(func() { pull(model.PullRebase) })
		m.Separator()
		m.Item("New Worktree…").OnClick(withRepo(act.OpenCreateWorktreeModal))
		m.Item("Inspect Health…").OnClick(withRepo(act.OpenHealthModal))
		m.Separator()
		pinLabel := "Pin Repository"
		if pinned || app.RepoPinned(hostID, repo.Path, read().Config) {
			pinLabel = "Unpin Repository"
		}
		m.Item(pinLabel).Disabled(act.TogglePinRepo == nil).OnClick(func() {
			if act.TogglePinRepo != nil {
				act.TogglePinRepo(hostID, repo.Path)
			}
		})
		m.Item("Hide Repository").Disabled(act.HideRepo == nil).OnClick(func() {
			if act.HideRepo != nil {
				act.HideRepo(hostID, repo.Path)
			}
		})
		m.Separator()
		if !isRemote {
			m.Item("Open in " + read().gitGUILabel()).Disabled(read().externalApps().GitGUI == "").OnClick(withRepo(func() {
				if act.OpenExternal != nil {
					act.OpenExternal(workspace.ToolGitGUI)
				}
			}))
			m.Item("Open in " + read().editorLabel()).Disabled(read().externalApps().Editor == "").OnClick(withRepo(func() {
				if act.OpenExternal != nil {
					act.OpenExternal(workspace.ToolEditor)
				}
			}))
		} else {
			if hostKind == app.HostKindSSH {
				m.Item("Open in Terminal (SSH)").OnClick(withRepo(func() {
					if act.OpenExternal != nil {
						act.OpenExternal(workspace.ToolTerminal)
					}
				}))
				if editor := read().externalApps().Editor; isRemoteSSHEditorName(editor) {
					m.Item("Open in " + editor + " (Remote SSH)").OnClick(withRepo(func() {
						if act.OpenExternal != nil {
							act.OpenExternal(workspace.ToolEditor)
						}
					}))
				}
			}
			m.Item("Copy Remote Path").OnClick(copyRemote)
		}
	}).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Height(func() s.Length { return s.Px(topRowHeight(palette(), wrappedHost())) }),
			s.Overflow(s.Clip),
			s.Gap(5),
			s.Align(s.Center),
		).Children(func() {
			// Worktree expand chevron (always reserves 16px so repo names align vertically).
			type disclosure struct {
				palette theme.Palette
				open    bool
			}
			ui.DynamicOn(func() disclosure {
				return disclosure{palette(), hasWorktrees && read().IsRepoExpanded(hostID, repo.Path)}
			}, func(key disclosure) {
				if hasWorktrees {
					MiniAction(key.palette, "", "Toggle worktrees", false, toggleThisExpand, func(color s.Color) ui.Element { return vecChevron(key.open, color) }).
						Style(s.Width(16), s.MinWidth(16), s.Padding(0))
				} else if pinned {
					ui.Row().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						vecPin(key.palette.TextMuted)
					})
				} else {
					ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true))
				}
			})

			// Clickable repo body.
			rowLabel := "Repository " + repo.Name
			if pinned {
				rowLabel = "Pinned repository " + repo.Name
				if hostBadge != "" {
					rowLabel += " (" + hostBadge + ")"
				}
			}
			rowBtn := ui.ButtonBase().
				Label(rowLabel).
				Tooltip(func() string {
					if compact() {
						if hostBadge != "" {
							return repo.Name + " · " + hostBadge + " · " + branchTip
						}
						return repo.Name + " · " + branchTip
					}
					return ""
				}).
				AccessSelected(selected).
				OnPointer(func(ev ui.PointerEvent) {
					if doubleClick(ev) && hasWorktrees {
						toggleThisExpand()
					}
				}).
				Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Height(s.Fill),
					s.Overflow(s.Clip),
					s.Gap(5),
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
				)
			if act.SelectRepo != nil || act.SelectHostRepo != nil {
				rowBtn = rowBtn.OnClick(selectThisRepo)
			}
			type repoRowBodyKey struct {
				palette theme.Palette
				compact bool
				paneW   float32
			}
			rowBtn.Children(func() {
				ui.DynamicOn(func() repoRowBodyKey {
					return repoRowBodyKey{palette: palette(), compact: compact(), paneW: float32(int(width()))}
				}, func(key repoRowBodyKey) {
					p, narrow := key.palette, key.compact
					if !narrow {
						ui.Icon(icRepoFolder.path).Style(
							s.Width(icRepoFolder.width), s.Height(icRepoFolder.height), s.NoShrink(true),
							s.TextColor(func() s.Color {
								if selected() && active() {
									if isRemote {
										return p.HostRemote
									}
									return p.Accent
								}
								return p.TextMuted
							}),
						)
					}

					nameMin := float32(44)
					if narrow {
						nameMin = 0
					}
					ui.Text(repo.Name).TooltipTruncated().Style(
						s.Grow(1),
						s.MinWidth(nameMin),
						s.FontSize(p.FontBody),
						s.FontWeight(s.Medium),
						s.TextColor(p.TextPrimary),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)

					if repo.HealthStatus == model.HealthWarn || repo.HealthStatus == model.HealthError {
						StatusDot(p, repo.HealthStatus)
					}
					if narrow {
						return
					}
					if hostBadge != "" {
						renderHostBadge(p, key.paneW, false)
					}
					renderBranchText(p, 28)
				})
			})
			type telemetry struct {
				palette       theme.Palette
				summary       RepoOperationSummary
				expanded      bool
				wtAffected    int
				wtAffectedTip string
			}
			ui.DynamicOn(func() telemetry {
				vm := read()
				expanded := hasWorktrees && vm.IsRepoExpanded(hostID, repo.Path)
				wtAffected := 0
				var affectedNames []string
				if !expanded && showWorktreeCount {
					for _, wt := range repo.Worktrees {
						if wt.IsMain || wt.Path == repo.Path {
							continue
						}
						ws := vm.RepoOperationSummary(hostID, wt.Path)
						if ws.HasConflicts || ws.InProgress {
							wtAffected++
							name := cmp.Or(wt.Branch, remotepath.Base(wt.Path))
							affectedNames = append(affectedNames, name)
						}
					}
				}
				tip := ""
				if len(affectedNames) > 0 {
					tip = "Active conflict/operation in worktrees: " + strings.Join(affectedNames, ", ")
				}
				return telemetry{
					palette:       palette(),
					summary:       vm.RepoOperationSummary(hostID, repo.Path),
					expanded:      expanded,
					wtAffected:    wtAffected,
					wtAffectedTip: tip,
				}
			}, func(key telemetry) {
				if isCleanSynced && !key.summary.InProgress && !key.summary.HasConflicts && key.wtAffected == 0 {
					return
				}
				p := key.palette
				p.FontCaption = min(p.FontCaption, 11)
				ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(4)).Children(func() {
					for _, badge := range []struct {
						prefix string
						count  int
						color  s.Color
					}{{"S", repo.StagedCount, p.StagedBadge}, {"U", repo.UnstagedCount, p.Modified},
						{"?", repo.UntrackedCount, p.Untracked}, {"↑", repo.Ahead, p.Ahead}} {
						if badge.count > 0 {
							telemetryNum(p, fmt.Sprintf("%s%d", badge.prefix, badge.count), badge.color)
						}
					}
					sidebarOperationBadge(p, key.summary)
					if showWorktreeCount {
						if !key.expanded && key.wtAffected > 0 {
							Badge(p, fmt.Sprintf("%dwt · !%d", repo.WorktreeCount, key.wtAffected), p.HealthWarn, p.HealthWarn.Alpha(0.14)).
								Tooltip(key.wtAffectedTip)
						} else {
							telemetryNum(p, fmt.Sprintf("%dwt", repo.WorktreeCount), p.WorktreeBadge)
						}
					}
					if repo.Behind > 0 {
						label := fmt.Sprintf("↓%d", repo.Behind)
						button := ui.ButtonBase().Label(label).Disabled(busy).OnClick(func() { pull(read().defaultPullStrategy()) }).
							Tooltip(func() string {
								return fmt.Sprintf("%d commits behind · click to Pull (%s)", repo.Behind, pullModeName(read().defaultPullStrategy()))
							}).
							Style(s.Height(max(18, p.SearchHeight-6)), s.Padding(0, 3), s.Radius(4), s.Align(s.Center), s.Background(p.BehindBg),
								s.Hover(s.Background(p.Behind.Alpha(0.22))), s.Pressed(s.Background(p.Behind.Alpha(0.30))),
								s.Cursor(s.CursorPointer), s.NoShrink(true))
						button.Children(func() { telemetryNum(p, label, p.Behind) })
					}
				})
			})
			type newWorktreeKey struct {
				palette theme.Palette
				show    bool
			}
			ui.DynamicOn(func() newWorktreeKey {
				return newWorktreeKey{palette: palette(), show: hovered.Get() && !compact()}
			}, func(key newWorktreeKey) {
				if !key.show {
					return
				}
				MiniAction(key.palette, "", "New Worktree…", false, withRepo(act.OpenCreateWorktreeModal), vecPlus).
					Style(s.Width(18), s.MinWidth(18), s.Padding(0))
			})
		})
		if hostBadge != "" {
			type wrappedHostKey struct {
				palette theme.Palette
				wrapped bool
				paneW   float32
			}
			ui.DynamicOn(func() wrappedHostKey {
				return wrappedHostKey{palette: palette(), wrapped: wrappedHost(), paneW: float32(int(width()))}
			}, func(key wrappedHostKey) {
				if !key.wrapped {
					return
				}
				p := key.palette
				subRow := ui.Row().Style(
					s.Width(s.Fill),
					s.Height(secondRowHeight(p)),
					s.Padding(0, 0, 2, 21),
					s.Gap(5),
					s.Align(s.Center),
					s.Overflow(s.Clip),
					s.Cursor(s.CursorPointer),
				)
				if act.SelectRepo != nil || act.SelectHostRepo != nil {
					subRow = subRow.OnClick(selectThisRepo)
				}
				subRow.Children(func() {
					renderHostBadge(p, key.paneW, true)
					renderBranchText(p, 0)
				})
			})
		}
		selectionRail(3, func() s.Color {
			if selected() && active() {
				if isRemote {
					return palette().HostRemote
				}
				return palette().Accent
			}
			return s.Transparent
		})
	})
}

func telemetryNum(p theme.Palette, text string, col s.Color) {
	ui.Text(text).Style(
		s.Font(theme.FontMono),
		s.FontSize(p.FontCaption),
		s.FontWeight(s.Medium),
		s.FontFeatures("tnum"),
		s.TextColor(col),
		s.SingleLine(true),
		s.NoShrink(true),
	)
}

func sidebarWorktreeRow(palette func() theme.Palette, read func() *ViewModel, repo model.RepoSummary, wt model.WorktreeInfo, isLast bool, act Actions, activePane ...func() bool) {
	sidebarHostWorktreeRow(palette, read, app.LocalHostID, app.HostKindLocal, repo, wt, isLast, act, activePane...)
}

func sidebarHostWorktreeRow(palette func() theme.Palette, read func() *ViewModel, hostID string, hostKind app.HostKind, repo model.RepoSummary, wt model.WorktreeInfo, isLast bool, act Actions, activePane ...func() bool) {
	hostID = cmp.Or(hostID, app.LocalHostID)
	isRemote := hostID != app.LocalHostID
	selected := func() bool {
		return read().IsSelectedWorktree(hostID, repo.Path, wt.Path)
	}
	active := func() bool { return paneActive(activePane...) }
	reveal := ui.NewSignal(false)
	background := func() s.Color {
		p := palette()
		if selected() {
			if active() {
				if isRemote {
					return p.HostRemoteSubtle
				}
				return p.BgSelected
			}
			return p.BgSelectedInactive
		}
		if reveal.Get() {
			return p.BgHover
		}
		return s.Transparent
	}

	label := wt.Branch
	if wt.IsDetached || label == "" {
		label = shortDetached(wt.HeadSHA)
		if label == "detached" {
			label = remotepath.Base(wt.Path)
		}
	}

	repoPath, wtPath, wtCopy := repo.Path, wt.Path, wt
	copyPath := copyValue(wtPath, "worktree path", act)
	selectThisWT := func() {
		if act.SelectHostWorktree != nil && (isRemote || act.SelectWorktree == nil) {
			act.SelectHostWorktree(hostID, repoPath, wtPath)
		} else if act.SelectWorktree != nil {
			act.SelectWorktree(repoPath, wtPath)
		}
	}
	selectThisRepo := func() {
		if act.SelectHostRepo != nil && (isRemote || act.SelectRepo == nil) {
			act.SelectHostRepo(hostID, repoPath)
		} else if act.SelectRepo != nil {
			act.SelectRepo(repoPath)
		}
	}
	openTool := func(tool workspace.ExternalTool) func() {
		return func() {
			if !wt.IsPrunable {
				selectThisWT()
			}
			if act.OpenExternal != nil {
				act.OpenExternal(tool)
			}
		}
	}
	removeWorktree := func() {
		vm := read()
		if vm.ActiveHostID() != hostID || vm.SelectedRepoPath != repoPath {
			selectThisRepo()
		}
		if act.OpenRemoveWorktreeModal != nil {
			act.OpenRemoveWorktreeModal(wtCopy)
		}
	}

	ui.Row().
		Style(
			s.Height(func() s.Length { return s.Px(palette().WorktreeRowHeight) }),
			s.Padding(0, 8, 0, 30),
			s.Margin(0, 4),
			s.Gap(5),
			s.Align(s.Center),
			s.Radius(5),
			s.Background(background),
		).
		OnHover(reveal.Set).
		ContextMenu(func(m *ui.Menu) {
			vm := read()
			apps := vm.externalApps()
			noOpen := wt.IsPrunable || act.OpenExternal == nil
			if !isRemote {
				m.Item("Open in " + vm.editorLabel()).Disabled(noOpen || apps.Editor == "").OnClick(openTool(workspace.ToolEditor))
				m.Item("Open in " + cmp.Or(apps.Terminal, "Terminal")).Disabled(noOpen || apps.Terminal == "").OnClick(openTool(workspace.ToolTerminal))
				m.Item("Open in " + vm.gitGUILabel()).Disabled(noOpen || apps.GitGUI == "").OnClick(openTool(workspace.ToolGitGUI))
				m.Item("Reveal in " + workspace.FileManagerName()).Disabled(noOpen).OnClick(openTool(workspace.ToolFinder))
				m.Separator()
				m.Item("Copy Worktree Path").OnClick(copyPath)
			} else {
				if hostKind == app.HostKindSSH {
					if isRemoteSSHEditorName(apps.Editor) {
						m.Item("Open in " + apps.Editor + " (Remote SSH)").Disabled(noOpen).OnClick(openTool(workspace.ToolEditor))
					}
					m.Item("Open in Terminal (SSH)").Disabled(noOpen).OnClick(openTool(workspace.ToolTerminal))
					m.Separator()
				}
				m.Item("Copy Remote Path").OnClick(copyPath)
			}
			if !wt.IsMain {
				m.Separator()
				m.Item("Remove Worktree…").Danger().Disabled(act.OpenRemoveWorktreeModal == nil).OnClick(removeWorktree)
			}
		}).
		Draw(func(painter *ui.Painter, r ui.Rect) {
			p := palette()
			sum := read().RepoOperationSummary(hostID, wt.Path)
			branchCol := p.BorderStrong
			switch {
			case sum.HasConflicts:
				branchCol = p.HealthWarn
			case sum.InProgress && sum.ConflictKnown && !sum.HasConflicts:
				branchCol = p.HealthOK
			case sum.InProgress:
				branchCol = p.HealthWarn
			}
			drawGraftRail(painter, r, p.BorderStrong, branchCol, isLast)
		}).
		Children(func() {
			bodyStyle := []s.Attr{
				s.Grow(1),
				s.MinWidth(0),
				s.Height(s.Fill),
				s.Gap(5),
				s.Align(s.Center),
			}
			var body ui.Element
			if wt.IsPrunable {
				// Non-button body so right-clicking a prunable row still opens the row context menu.
				body = ui.Row().Style(append(bodyStyle, s.Cursor(s.CursorDefault))...)
			} else {
				btn := ui.ButtonBase().
					AccessSelected(selected).
					Style(append(bodyStyle, s.Cursor(s.CursorPointer))...)
				if act.SelectWorktree != nil || act.SelectHostWorktree != nil {
					btn = btn.OnClick(selectThisWT)
				}
				body = btn
			}
			body.Children(func() {
				type wtRowKey struct {
					palette theme.Palette
					summary RepoOperationSummary
				}
				ui.DynamicOn(func() wtRowKey {
					return wtRowKey{palette: palette(), summary: read().RepoOperationSummary(hostID, wt.Path)}
				}, func(key wtRowKey) {
					p := key.palette
					lbl := ui.Text(label).Style(
						s.Grow(1),
						s.MinWidth(0),
						s.Font(theme.FontMono),
						s.FontSize(p.FontCaption),
						s.TextColor(func() s.Color {
							p := palette()
							if selected() {
								return p.TextPrimary
							}
							if wt.IsPrunable {
								return p.TextMuted
							}
							return p.TextSecondary
						}),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
					if wt.IsDetached && wt.HeadSHA != "" && wt.HeadSHA != label {
						lbl.Tooltip(wt.HeadSHA)
					} else {
						lbl.TooltipTruncated()
					}
					if wt.IsMain {
						Badge(p, "main", p.TextMuted, p.BgControl)
					}
					sidebarOperationBadge(p, key.summary)
					if wt.IsDirty {
						ui.Box().Label("Dirty").Style(
							s.Width(5),
							s.Height(5),
							s.Radius(2.5),
							s.Background(p.Modified),
							s.NoShrink(true),
						)
					}
					if wt.IsMerged && !wt.IsMain {
						Badge(p, "merged", p.HealthOK, p.HealthOK.Alpha(0.14))
					}
					if wt.IsPrunable {
						Badge(p, "prunable", p.HealthWarn, p.HealthWarn.Alpha(0.14))
					}
				})
			})

			if !wt.IsMain {
				show := func() float32 {
					if selected() || reveal.Get() {
						return 1
					}
					return 0
				}
				ui.DynamicOn(palette, func(p theme.Palette) {
					MiniAction(p, "", "Remove worktree", true, removeWorktree, vecClose).Style(
						s.Opacity(show),
						s.Hover(s.Opacity(1)),
						s.FocusVisible(s.Opacity(1)),
						miniActionTransition(),
					)
				})
			}
			selectionRail(3, func() s.Color {
				if selected() && active() {
					if isRemote {
						return palette().HostRemote
					}
					return palette().Accent
				}
				return s.Transparent
			})
		})
}

func isRemoteSSHEditorName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(lower, "visual studio code") ||
		lower == "code" || lower == "vscode" ||
		strings.Contains(lower, "cursor")
}

func sidebarOperationBadge(p theme.Palette, sum RepoOperationSummary) {
	switch {
	case sum.HasConflicts:
		label := string(sum.Kind)
		if label == "" {
			label = "conflict"
		}
		if sum.ConflictCount > 0 {
			label = fmt.Sprintf("%s · %d", label, sum.ConflictCount)
		}
		Badge(p, label, p.HealthWarn, p.HealthWarn.Alpha(0.14))
	case sum.InProgress && sum.ConflictKnown && !sum.HasConflicts && sum.Kind != model.OpNone:
		Badge(p, fmt.Sprintf("%s · ✓", sum.Kind), p.HealthOK, p.HealthOK.Alpha(0.14))
	case sum.InProgress && sum.Kind != model.OpNone:
		Badge(p, string(sum.Kind), p.HealthWarn, p.HealthWarn.Alpha(0.14))
	}
}

func drawGraftRail(painter *ui.Painter, r ui.Rect, stemCol, branchCol s.Color, isLast bool) {
	stemX := r.X + 19
	midY := r.Y + r.H/2
	bottomY := r.Y + r.H
	if isLast {
		bottomY = midY
	}
	painter.Line(stemX, r.Y, stemX, bottomY, 1, stemCol)
	painter.Line(stemX, midY, stemX+9, midY, 1, branchCol)
}
