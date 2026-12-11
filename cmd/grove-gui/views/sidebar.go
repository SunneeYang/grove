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
	sidebarAddWorktree
	sidebarHost
	sidebarHostStatus
)

type sidebarGroupMeta struct {
	hostID     string
	name       string
	repoCount  int
	dirtyCount int
	collapsed  bool
}

type sidebarNode struct {
	key        string
	kind       sidebarNodeKind
	hostID     string
	hostKind   app.HostKind
	host       HostSection
	hostOpen   bool
	firstHost  bool
	nested     bool
	group      sidebarGroupMeta
	repo       model.RepoSummary
	worktree   model.WorktreeInfo
	isLastWT   bool
	firstGroup bool
}

func workspaceSidebar(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, visible [2]bool, width func() float32) ui.Element {
	searchSig, searchChanged := bindInputSignal(func() inputSnapshot {
		vm := read()
		return inputSnapshot{vm.SearchQuery, vm.InputEdits.RepoSearch}
	}, act.SetSearch)
	var lastSidebarRev uint64
	var lastSidebarNodes []sidebarNode
	nodes := ui.NewMemoFunc(func() []sidebarNode {
		vm := read()
		if vm.SidebarRevision != 0 && vm.SidebarRevision == lastSidebarRev {
			return lastSidebarNodes
		}
		next := flattenSidebar(*vm)
		lastSidebarRev, lastSidebarNodes = vm.SidebarRevision, next
		return next
	}, func(a, b []sidebarNode) bool {
		if len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0]) {
			return true
		}
		return reflect.DeepEqual(a, b)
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
				palette    theme.Palette
				compact    bool
				busy       bool
				hasRepos   bool
				fetchTip   string
				pullTip    string
				refreshTip string
			}
			ui.Row().Style(
				s.Width(s.Fill), s.Height(func() s.Length { return s.Px(palette().SubHeaderHeight) }), s.NoShrink(true),
				s.Padding(0, 8, 0, 10), s.Gap(4), s.Align(s.Center),
				s.Background(sidebarBg),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(func() s.Color { return palette().BorderHairline }),
			).Children(func() {
				ui.DynamicOn(func() sidebarHeaderKey {
					p, vm := palette(), read()
					btnSz := max(24, min(32, p.SearchHeight))
					shortcuts := ResolveShortcutsFor(vm)
					return sidebarHeaderKey{
						palette:    p,
						compact:    width() < 3*btnSz+4+24,
						busy:       toolbarBusy(vm),
						hasRepos:   vm.TotalRepos > 0,
						fetchTip:   shortcuts.TooltipWithShortcut("Fetch All Repositories", CmdFetchAll),
						pullTip:    shortcuts.TooltipWithShortcut("Pull All Repositories FF-Only", CmdPullAll),
						refreshTip: shortcuts.TooltipWithShortcut("Refresh All Repositories", CmdRefreshAll),
					}
				}, func(key sidebarHeaderKey) {
					p := key.palette
					ui.Text("REPOS").Style(
						s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.FontWeight(s.Semibold),
						s.LetterSpacing(0.6), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"),
					)
					btnSz := max(24, min(32, p.SearchHeight))
					workspaceToolbarActions(p, key.busy, key.hasRepos, key.fetchTip, key.pullTip, key.refreshTip, act, key.compact, btnSz)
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
							if n.kind == sidebarRepo || n.kind == sidebarWorktree {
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
							if vm.IsRepoExpanded(n.hostID, n.repo.Path) {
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
							if cur.kind == sidebarRepo && len(cur.repo.Worktrees) > 1 && (act.ToggleRepoExpand != nil || act.ToggleHostRepoExpand != nil) {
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
						case sidebarHost:
							sidebarHostRow(palette, read, n.host, n.hostOpen, n.firstHost, act)
							return
						case sidebarHostStatus:
							sidebarHostStatusRow(palette, n.host, act)
							return
						case sidebarRepo:
							sidebarHostRepoRow(palette, read, n.hostID, n.hostKind, n.nested, n.repo, act, width, activePane)
							return
						case sidebarGroup:
							sidebarGroupRow(palette, read, n.group, n.firstGroup, n.nested, act, draggingGroup, dragOverGroup)
							return
						case sidebarWorktree:
							sidebarHostWorktreeRow(palette, read, n.hostID, n.hostKind, n.repo, n.worktree, n.isLastWT, act, activePane)
							return
						}
						ui.DynamicOn(palette, func(p theme.Palette) {
							sidebarHostAddWorktreeRow(p, *ui.Untrack(read), n.hostID, n.repo, act)
						})
					}).EstimatedRowHeight(ui.Untrack(palette).RepoRowHeight).Overscan(12).
						Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(4, 0, 8, 0))
					ui.Watch(func() float32 { return palette().RepoRowHeight }, func(h, _ float32) { list.EstimatedRowHeight(h) })
					rememberListScroll(list, &splits.workspaceScroll, ui.Untrack(read).SearchQuery)
				})
			})
		})
}

func workspaceToolbarActions(p theme.Palette, busy, hasRepos bool, fetchLabel, pullLabel, refreshLabel string, act Actions, compact bool, btnSz float32) {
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
	iconSz := max(12, p.ToolbarIconSize-2)
	if compact {
		toolbarScaledIconButton(p, "Workspace sync actions", "Workspace sync actions", icFetch, btnSz, iconSz, false, nil).
			PopoverMenuButton(func(menu *ui.Menu) {
				menu.Item(fetchLabel).Disabled(batchDisabled).OnClick(fetchAll)
				menu.Item(pullLabel).Disabled(batchDisabled).OnClick(pullAll)
				menu.Item(refreshLabel).Disabled(busy).OnClick(func() { safeCall(act.RefreshAll) })
			}, toolbarMenu(p))
		return
	}
	ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		toolbarScaledIconButton(p, "Fetch All", fetchLabel, icFetch, btnSz, iconSz, batchDisabled, fetchAll)
		toolbarScaledIconButton(p, "Pull FF", pullLabel, icPull, btnSz, iconSz, batchDisabled, pullAll)
		toolbarScaledIconButton(p, "Refresh all repositories", refreshLabel, icRefresh, btnSz, iconSz, busy, act.RefreshAll)
	})
}

func flattenSidebar(vm ViewModel) []sidebarNode {
	var nodes []sidebarNode
	if len(vm.Hosts) <= 1 {
		for i, g := range vm.Groups {
			dirty := 0
			for _, r := range g.Repos {
				if r.StagedCount > 0 || r.UnstagedCount > 0 || r.UntrackedCount > 0 {
					dirty++
				}
			}
			collapsed := vm.CollapsedGroups[g.Name]
			nodes = append(nodes, sidebarNode{
				key:      "g:" + g.Name,
				kind:     sidebarGroup,
				hostID:   app.LocalHostID,
				hostKind: app.HostKindLocal,
				group: sidebarGroupMeta{
					hostID:     app.LocalHostID,
					name:       g.Name,
					repoCount:  len(g.Repos),
					dirtyCount: dirty,
					collapsed:  collapsed,
				},
				firstGroup: i == 0,
			})
			if collapsed {
				continue
			}
			for _, repo := range g.Repos {
				nodes = append(nodes, sidebarNode{
					key:      "r:" + repo.Path,
					kind:     sidebarRepo,
					hostID:   app.LocalHostID,
					hostKind: app.HostKindLocal,
					repo:     repo,
				})
				if vm.ExpandedRepos[repo.Path] {
					for _, wt := range repo.Worktrees {
						nodes = append(nodes, sidebarNode{
							key:      "w:" + repo.Path + ":" + wt.Path,
							kind:     sidebarWorktree,
							hostID:   app.LocalHostID,
							hostKind: app.HostKindLocal,
							repo:     repo,
							worktree: wt,
							isLastWT: false, // Add-worktree row terminates the graft rail.
						})
					}
					nodes = append(nodes, sidebarNode{
						key:      "addwt:" + repo.Path,
						kind:     sidebarAddWorktree,
						hostID:   app.LocalHostID,
						hostKind: app.HostKindLocal,
						repo:     repo,
						isLastWT: true,
					})
				}
			}
		}
		return nodes
	}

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
			firstHost: hi == 0,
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
		for gi, g := range h.Groups {
			dirty := 0
			for _, r := range g.Repos {
				if r.StagedCount > 0 || r.UnstagedCount > 0 || r.UntrackedCount > 0 {
					dirty++
				}
			}
			collapsed := false
			if !omitSingleOther {
				collapsed = vm.IsGroupCollapsed(hid, g.Name)
				nodes = append(nodes, sidebarNode{
					key:      "g:" + hid + ":" + g.Name,
					kind:     sidebarGroup,
					hostID:   hid,
					hostKind: h.Meta.Kind,
					nested:   true,
					group: sidebarGroupMeta{
						hostID:     hid,
						name:       g.Name,
						repoCount:  len(g.Repos),
						dirtyCount: dirty,
						collapsed:  collapsed,
					},
					firstGroup: gi == 0,
				})
				if collapsed {
					continue
				}
			}
			for _, repo := range g.Repos {
				nodes = append(nodes, sidebarNode{
					key:      "r:" + hid + ":" + repo.Path,
					kind:     sidebarRepo,
					hostID:   hid,
					hostKind: h.Meta.Kind,
					nested:   true,
					repo:     repo,
				})
				if vm.IsRepoExpanded(hid, repo.Path) {
					for _, wt := range repo.Worktrees {
						nodes = append(nodes, sidebarNode{
							key:      "w:" + hid + ":" + repo.Path + ":" + wt.Path,
							kind:     sidebarWorktree,
							hostID:   hid,
							hostKind: h.Meta.Kind,
							nested:   true,
							repo:     repo,
							worktree: wt,
							isLastWT: false,
						})
					}
					nodes = append(nodes, sidebarNode{
						key:      "addwt:" + hid + ":" + repo.Path,
						kind:     sidebarAddWorktree,
						hostID:   hid,
						hostKind: h.Meta.Kind,
						nested:   true,
						repo:     repo,
						isLastWT: true,
					})
				}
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
			bar := ui.Row().Style(
				s.Width(s.Fill),
				s.Height(30),
				s.Padding(0, 8),
				s.Gap(5),
				s.Align(s.Center),
				s.Hover(s.Background(p.BgHover)),
				s.Cursor(s.CursorPointer),
			).ContextMenu(func(m *ui.Menu) {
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
					hostOSIcon(host.Meta.OS, host.Meta.Kind)(p.TextSecondary)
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
					pill := ui.ButtonBase().Label("Upgrade " + name).Tooltip(tip).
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

				countText := strconv.Itoa(host.RepoCount)
				if host.DirtyCount > 0 {
					countText = fmt.Sprintf("%d·%d", host.RepoCount, host.DirtyCount)
				}
				ui.Text(countText).Tooltip(fmt.Sprintf("%d repositories (%d dirty)", host.RepoCount, host.DirtyCount)).Style(
					s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontFeatures("tnum"),
					s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true),
				)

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
				MiniAction(p, "", actionTip, false, actionFn, vecRefresh).Style(
					s.Opacity(func() float32 {
						if hovered.Get() {
							return 1
						}
						return 0
					}),
					s.FocusVisible(s.Opacity(1)),
					miniActionTransition(),
				)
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
	row := ui.Column().Style(s.Width(s.Fill)).OnHover(hovered.Set)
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
				MiniAction(p, "Fetch", "Fetch group "+name, false, func() {
					if act.BatchFetchHostGroup != nil && (hostID != app.LocalHostID || act.BatchFetch == nil) {
						act.BatchFetchHostGroup(hostID, name)
					} else if act.BatchFetch != nil {
						act.BatchFetch(name)
					}
				}).Style(s.Opacity(func() float32 {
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

func sidebarRepoRow(palette func() theme.Palette, read func() *ViewModel, repo model.RepoSummary, act Actions, width func() float32, activePane ...func() bool) {
	sidebarHostRepoRow(palette, read, app.LocalHostID, app.HostKindLocal, false, repo, act, width, activePane...)
}

func sidebarHostRepoRow(palette func() theme.Palette, read func() *ViewModel, hostID string, hostKind app.HostKind, nested bool, repo model.RepoSummary, act Actions, width func() float32, activePane ...func() bool) {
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
	hasWorktrees := repo.WorktreeCount > 1 || len(repo.Worktrees) > 0
	var tokens int
	for _, count := range []int{repo.StagedCount, repo.UnstagedCount, repo.UntrackedCount, repo.Ahead, repo.Behind, repo.WorktreeCount - 1} {
		if count > 0 {
			tokens++
		}
	}
	compact := func() bool {
		telemetryWidth := 18 * float32(tokens)
		if read().RepoOperation(hostID, repo.Path) != model.OpNone {
			telemetryWidth += 56
		}
		return width() < 140+telemetryWidth
	}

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

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(func() s.Length { return s.Px(palette().RepoRowHeight) }),
		s.Overflow(s.Clip),
		s.Padding(0, 6, 0, leftPad),
		s.Margin(0, 4),
		s.Gap(5),
		s.Align(s.Center),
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
		// Worktree expand chevron (always reserves 16px so repo names align vertically).
		type disclosure struct {
			palette theme.Palette
			open    bool
		}
		ui.DynamicOn(func() disclosure { return disclosure{palette(), read().IsRepoExpanded(hostID, repo.Path)} }, func(key disclosure) {
			if hasWorktrees {
				MiniAction(key.palette, "", "Toggle worktrees", false, toggleThisExpand, func(color s.Color) ui.Element { return vecChevron(key.open, color) }).
					Style(s.Width(16), s.MinWidth(16), s.Padding(0))
			} else {
				ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true))
			}
		})

		// Clickable repo body.
		rowBtn := ui.ButtonBase().
			Label("Repository "+repo.Name).
			Tooltip(func() string {
				if compact() {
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
		}
		rowBtn.Children(func() {
			ui.DynamicOn(func() repoRowBodyKey {
				return repoRowBodyKey{palette: palette(), compact: compact()}
			}, func(key repoRowBodyKey) {
				p, narrow := key.palette, key.compact
				if !narrow {
					ui.Icon(icRepoFolder.path).Style(
						s.Width(icRepoFolder.width), s.Height(icRepoFolder.height), s.NoShrink(true),
						s.TextColor(func() s.Color {
							if selected() && active() {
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
				branchCol := p.TextSecondary
				if detached {
					branchCol = p.Modified
				}
				branchText := ui.Text(branch).Style(
					s.MinWidth(28),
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
			})
		})
		type telemetry struct {
			palette   theme.Palette
			operation model.RepoOperationKind
		}
		ui.DynamicOn(func() telemetry { return telemetry{palette(), read().RepoOperation(hostID, repo.Path)} }, func(key telemetry) {
			if repo.StagedCount == 0 && repo.UnstagedCount == 0 && repo.UntrackedCount == 0 &&
				repo.Ahead == 0 && repo.Behind == 0 && repo.WorktreeCount <= 1 && key.operation == model.OpNone {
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
				if key.operation != model.OpNone {
					Badge(p, string(key.operation), p.HealthWarn, p.HealthWarn.Alpha(0.14))
				}
				if repo.WorktreeCount > 1 {
					telemetryNum(p, fmt.Sprintf("%dwt", repo.WorktreeCount), p.WorktreeBadge)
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
		selectionRail(3, func() s.Color {
			if selected() && active() {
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
			drawGraftRail(painter, r, palette().BorderStrong, isLast)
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
				ui.DynamicOn(palette, func(p theme.Palette) {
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
					return palette().Accent
				}
				return s.Transparent
			})
		})
}

func sidebarAddWorktreeRow(p theme.Palette, vm ViewModel, repo model.RepoSummary, act Actions) {
	sidebarHostAddWorktreeRow(p, vm, app.LocalHostID, repo, act)
}

func sidebarHostAddWorktreeRow(p theme.Palette, vm ViewModel, hostID string, repo model.RepoSummary, act Actions) {
	hostID = cmp.Or(hostID, app.LocalHostID)
	isRemote := hostID != app.LocalHostID
	repoPath := repo.Path
	ui.Row().
		Style(
			s.Height(p.WorktreeRowHeight-2),
			s.Padding(0, 8, 0, 30),
			s.Margin(0, 4),
			s.Align(s.Center),
		).
		Draw(func(painter *ui.Painter, r ui.Rect) {
			drawGraftRail(painter, r, p.BorderStrong, true)
		}).
		Children(func() {
			btn := ui.ButtonBase().Style(
				s.Height(p.WorktreeRowHeight-4),
				s.Padding(0, 6),
				s.Align(s.Center),
				s.Radius(theme.RadiusSm),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(p.BgHover)),
			)
			btn = btn.OnClick(func() {
				if vm.ActiveHostID() != hostID || vm.SelectedRepoPath != repoPath {
					if act.SelectHostRepo != nil && (isRemote || act.SelectRepo == nil) {
						act.SelectHostRepo(hostID, repoPath)
					} else if act.SelectRepo != nil {
						act.SelectRepo(repoPath)
					}
				}
				if act.OpenCreateWorktreeModal != nil {
					act.OpenCreateWorktreeModal()
				}
			})
			btn.Children(func() {
				ui.Text("+ New Worktree").Style(
					s.FontSize(p.FontCaption),
					s.FontWeight(s.Medium),
					s.TextColor(p.Accent),
					s.SingleLine(true),
				)
			})
		})
}

func isRemoteSSHEditorName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(lower, "visual studio code") ||
		lower == "code" || lower == "vscode" ||
		strings.Contains(lower, "cursor")
}

func drawGraftRail(painter *ui.Painter, r ui.Rect, col s.Color, isLast bool) {
	stemX := r.X + 19
	midY := r.Y + r.H/2
	bottomY := r.Y + r.H
	if isLast {
		bottomY = midY
	}
	painter.Line(stemX, r.Y, stemX, bottomY, 1, col)
	painter.Line(stemX, midY, stemX+9, midY, 1, col)
}
