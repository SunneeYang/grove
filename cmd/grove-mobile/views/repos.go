package views

import (
	"fmt"
	"sort"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/mobile"
	"grove/internal/remote/runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type repoEntry struct {
	host       *runtime.HostSnapshot
	repo       model.RepoSummary
	worktree   *model.WorktreeInfo // non-nil for secondary worktree child rows
	key        app.RepoKey
	isWorktree bool
	continues  bool
	groupName  string
}

func collectHostEntries(hosts []runtime.HostSnapshot, scopeHostID string) []repoEntry {
	var out []repoEntry
	for i := range hosts {
		h := &hosts[i]
		if scopeHostID != "" && h.Meta.ID != scopeHostID {
			continue
		}
		secondaryPaths := make(map[string]bool)
		for _, r := range h.Repos {
			for _, wt := range r.Worktrees {
				if wt.IsMain || wt.Path == r.Path || wt.IsPrunable {
					continue
				}
				secondaryPaths[wt.Path] = true
			}
		}
		for _, r := range h.Repos {
			if secondaryPaths[r.Path] {
				continue
			}
			out = append(out, repoEntry{
				host:      h,
				repo:      r,
				key:       app.RepoKey{HostID: h.Meta.ID, Path: r.Path},
				groupName: normalizeGroupName(r.Group),
			})
			var extra []model.WorktreeInfo
			for _, wt := range r.Worktrees {
				if wt.IsMain || wt.Path == r.Path || wt.IsPrunable {
					continue
				}
				extra = append(extra, wt)
			}
			for j := range extra {
				wt := extra[j]
				out = append(out, repoEntry{
					host:       h,
					repo:       r,
					worktree:   &wt,
					key:        app.RepoKey{HostID: h.Meta.ID, Path: wt.Path},
					isWorktree: true,
					continues:  j+1 < len(extra),
					groupName:  normalizeGroupName(r.Group),
				})
			}
		}
	}
	return out
}

func normalizeGroupName(g string) string {
	g = strings.TrimSpace(g)
	if g == "" || strings.EqualFold(g, "other") {
		return "other"
	}
	return g
}

func entryBranch(e repoEntry) string {
	if e.worktree != nil {
		if e.worktree.Branch != "" {
			return e.worktree.Branch
		}
		if e.worktree.IsDetached && e.worktree.HeadSHA != "" {
			return ShortSHA(e.worktree.HeadSHA)
		}
		return "(detached)"
	}
	if e.repo.Branch != "" {
		return e.repo.Branch
	}
	if e.repo.Detached && e.repo.HeadSHA != "" {
		return ShortSHA(e.repo.HeadSHA)
	}
	return "HEAD"
}

func entryIsDirty(e repoEntry) bool {
	if e.worktree != nil {
		return e.worktree.IsDirty
	}
	return DirtyCount(e.repo) > 0
}

// renderWorkspaceDrawer mounts the Desktop Col 1 Workspace Drawer as a left-anchored ui.Overlay.
// Search TextInput lives outside snapshot-driven ui.Dynamic so typing & snapshots never drop focus.
func renderWorkspaceDrawer(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks) {
	closeDrawer := func() {
		st.DrawerOpen.Set(false)
	}
	safeArea := ui.Current().SafeArea()
	ui.Overlay(func() {
		ui.Box().Modal().
			OverlayShortcut(0, ui.KeyEscape, closeDrawer).
			OverlayShortcut(0, ui.KeyBack, closeDrawer).
			OnClick(closeDrawer).
			Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop), s.Align(s.Start), s.Justify(s.Start),
			).
			Children(func() {
				ui.Column().Role(ui.RoleDialog).Label("Workspace drawer").OnClick(func() {}).
					Style(
						s.Width(s.Fill), s.MaxWidth(332), s.Height(s.Fill),
						s.PaddingTop(func() float32 { return safeArea.Get().Top }),
						s.PaddingBottom(func() float32 { return safeArea.Get().Bottom }),
						s.Background(p.BgElevated), s.BorderWidth(0, 1, 0, 0), s.BorderColor(p.BorderStrong),
						s.Overflow(s.Clip),
					).
					Children(func() {
						// 1. Drawer header (dynamic online count + refresh + close)
						ui.Dynamic(func() {
							state := read()
							onlineHosts := 0
							for i := range state.Hosts {
								if HostIsOnline(&state.Hosts[i]) {
									onlineHosts++
								}
							}
							ui.Row().Style(
								s.Width(s.Fill), s.MinHeight(50), s.Padding(0, 8, 0, 14), s.Gap(6),
								s.Align(s.Center), s.NoShrink(true),
								s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
							).Children(func() {
								ui.Text("Workspace").Style(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
								if len(state.Hosts) > 0 {
									pillBadge(p, fmt.Sprintf("%d/%d online", onlineHosts, len(state.Hosts)), p.TextSecondary, p.BgControl)
								}
								ui.Box().Style(s.Grow(1))
								iconBtn(p, icRefresh, 17, p.TextSecondary, "Refresh repositories", state.Loading, func() {
									hooks.light()
									if act.Refresh != nil {
										act.Refresh(st.HostScope.Peek())
									}
								})
								iconBtn(p, icClose, 18, p.TextSecondary, "Close workspace", false, closeDrawer)
							})

							// 2. Host scope filter pills
							if len(state.Hosts) > 0 {
								curScope := st.HostScope.Get()
								ui.ScrollView().Style(
									s.Width(s.Fill), s.Height(42), s.NoShrink(true), s.Overflow(s.ScrollX),
									s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
								).Children(func() {
									ui.Row().Style(s.Height(42), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
										hostScopePill(p, "", "All Hosts", app.HostOnline, false, curScope == "", func() {
											hooks.selection()
											st.HostScope.Set("")
										})
										for i := range state.Hosts {
											h := &state.Hosts[i]
											hid := h.Meta.ID
											hostScopePill(p, hid, HostDisplayName(h), h.Status, true, curScope == hid, func() {
												hooks.selection()
												st.HostScope.Set(hid)
											})
										}
									})
								})
							}
						})

						// 3. Stable search input (mounted ONCE outside read() Dynamic!)
						ui.Row().Style(
							s.Width(s.Fill), s.Padding(8, 12, 4, 12), s.Align(s.Center), s.NoShrink(true),
						).Children(func() {
							ui.Row().Style(
								s.Grow(1), s.MinWidth(0), s.MinHeight(40), s.Padding(0, 4, 0, 10),
								s.Gap(6), s.Align(s.Center), s.Radius(8), s.Background(p.BgInput),
							).Children(func() {
								icSearch.at(15, p.TextMuted)
								ui.TextInput(st.RepoSearch).Placeholder("Search repos, branches or hosts…").Label("Search repositories").
									Style(s.Grow(1), s.MinWidth(0), s.FontSize(13.5), s.TextColor(p.TextPrimary), s.Background(s.Transparent))
								ui.Show(func() bool { return st.RepoSearch.Get() != "" }, func() {
									iconBtn(p, icClose, 14, p.TextSecondary, "Clear repository search", false, func() {
										st.RepoSearch.Set("")
									})
								})
							})
						})

						// 4. Filter chips + Pinned + Collapsible Host -> Group -> Repo -> Worktree tree
						ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
							ui.Dynamic(func() {
								state := read()
								renderDrawerRepoTree(p, st, state, act, hooks)
							})
						})

						// 4b. Android App Updates row (reactive to UpdateState, hidden when updates are disabled)
						if hooks.UpdateEnabled {
							ui.Dynamic(func() {
								snap := st.UpdateState.Get()
								sub, badge := updateRowSummary(snap)
								showDot := ShouldShowUpdateBadge(snap)
								ui.ButtonBase().Label("App Updates").OnClick(func() {
									hooks.selection()
									st.DrawerOpen.Set(false)
									st.OpenSheet(SheetUpdate, ui.Untrack(read).Target)
								}).Style(
									s.Width(s.Fill), s.MinHeight(46), s.Padding(6, 12), s.Gap(8),
									s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
									s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline),
									s.Hover(s.Background(p.BgHover)),
								).Children(func() {
									icCol := p.TextSecondary
									if showDot {
										icCol = p.Accent
									}
									icFetch.at(16, icCol)
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
										ui.Text("App Updates").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true))
										if sub != "" {
											ui.Text(sub).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
										}
									})
									if showDot {
										if badge != "" {
											pillBadge(p, badge, p.Accent, p.AccentSubtle)
										} else {
											ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(p.Accent), s.NoShrink(true))
										}
									}
									icRightChevron.at(13, p.TextMuted)
								})
							})
						}

						// 5. Drawer Footer: Hosts management & pairing + Settings
						ui.Row().Style(
							s.Width(s.Fill), s.MinHeight(52), s.Padding(6, 10), s.Gap(8),
							s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline),
						).Children(func() {
							ui.ButtonBase().Label("Manage Hosts").OnClick(func() {
								hooks.selection()
								st.DrawerOpen.Set(false)
								st.OpenSheet(SheetHosts, ui.Untrack(read).Target)
							}).Style(
								s.Grow(1), s.MinHeight(MinTouchTarget), s.Padding(0, 10), s.Gap(6),
								s.Align(s.Center), s.Justify(s.Center), s.Radius(8),
								s.Background(p.BgControl), s.Hover(s.Background(p.BgHover)),
							).Children(func() {
								icTabHosts.at(16, p.TextPrimary)
								ui.Text("Manage Hosts").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true))
							})
							ui.ButtonBase().Label("Settings").OnClick(func() {
								hooks.selection()
								st.DrawerOpen.Set(false)
								st.OpenSheet(SheetSettings, ui.Untrack(read).Target)
							}).Style(
								s.MinHeight(MinTouchTarget), s.Padding(0, 12), s.Gap(5),
								s.Align(s.Center), s.Justify(s.Center), s.Radius(8), s.NoShrink(true),
								s.Background(p.BgControl), s.Hover(s.Background(p.BgHover)),
							).Children(func() {
								icSettings.at(16, p.TextSecondary)
								ui.Text("Settings").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true))
							})
						})
					})
			})
	})
}

func hostScopePill(p theme.Palette, hostID, label string, status app.HostStatus, showDot, active bool, onClick func()) {
	bg, fg := p.BgControl, p.TextSecondary
	if active {
		bg, fg = p.AccentSubtle, p.Accent
	}
	ui.ButtonBase().Label("Filter by host " + label).AccessSelected(active).OnClick(onClick).Style(
		s.Height(30), s.Padding(0, 9), s.Gap(5), s.Radius(15),
		s.Align(s.Center), s.Justify(s.Center), s.Background(bg), s.NoShrink(true),
	).Children(func() {
		if showDot {
			hostColorDot(p, hostID, 7)
		}
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(fg), s.SingleLine(true), s.MaxWidth(110), s.Ellipsis("…"))
		if showDot && status != app.HostOnline {
			statusDot(p, status)
		}
	})
}

func renderDrawerRepoTree(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	scope := st.HostScope.Get()
	filter := st.RepoFilter.Get()
	query := strings.TrimSpace(strings.ToLower(st.RepoSearch.Get()))
	collapsed := st.CollapsedHosts.Get()

	all := collectHostEntries(state.Hosts, scope)
	dirtyN, wtN := 0, 0
	for _, e := range all {
		if entryIsDirty(e) {
			dirtyN++
		}
		if e.isWorktree {
			wtN++
		}
	}

	// Filter chips: All / Changed / Worktrees
	chipLabels := []struct {
		name  string
		count int
	}{
		{"All", len(all)},
		{"Changed", dirtyN},
		{"Worktrees", wtN},
	}
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(42), s.Padding(0, 12), s.Gap(12),
		s.Align(s.Center), s.NoShrink(true),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		for idx, ch := range chipLabels {
			active := filter == idx
			i := idx
			ui.ButtonBase().Label(ch.name).AccessSelected(active).OnClick(func() {
				st.RepoFilter.Set(i)
				hooks.selection()
			}).Style(
				s.MinHeight(40), s.Padding(0, 2), s.Gap(5), s.Align(s.Center), s.Justify(s.Center),
				s.BorderWidth(0, 0, 2, 0), s.BorderColor(func() s.Color {
					if active {
						return p.Accent
					}
					return s.Transparent
				}),
			).Children(func() {
				fg, w := p.TextSecondary, s.Medium
				if active {
					fg, w = p.Accent, s.Semibold
				}
				ui.Text(ch.name).Style(s.FontSize(12.5), s.FontWeight(w), s.TextColor(fg), s.SingleLine(true))
				cBg, cFg := p.BorderHairline, p.TextSecondary
				if active {
					cBg, cFg = p.AccentSubtle, p.Accent
				}
				pillBadge(p, fmt.Sprintf("%d", ch.count), cFg, cBg)
			})
		}
	})

	if state.Loading && len(state.Hosts) == 0 {
		skeletonRows(p, 5)
		return
	}

	if len(state.Hosts) == 0 {
		emptyState(p, icQRScan, "No paired computers", "Scan the QR code in Grove on your computer or paste a pairing invite.")
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 16, 16), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			primaryBtn(p, "Pair a Computer", false, func() {
				st.DrawerOpen.Set(false)
				st.OpenSheet(SheetPair, state.Target)
			})
		})
		return
	}

	var filtered []repoEntry
	var pinnedEntries []repoEntry
	for _, e := range all {
		if filter == 1 && !entryIsDirty(e) {
			continue
		}
		if filter == 2 && !e.isWorktree {
			continue
		}
		if query != "" {
			hay := strings.ToLower(e.repo.Name + " " + entryBranch(e) + " " + HostDisplayName(e.host) + " " + e.groupName)
			if !strings.Contains(hay, query) {
				continue
			}
		}
		filtered = append(filtered, e)
		if state.Pinned[e.key] {
			pinnedEntries = append(pinnedEntries, e)
		}
	}

	ui.ScrollView().TrackScroll(st.ReposScroll).
		PullToRefresh(st.Refreshing, func() {
			if act.Refresh != nil {
				act.Refresh(st.HostScope.Peek())
			} else {
				st.Refreshing.Set(false)
			}
		}).
		Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).
		Children(func() {
			if len(filtered) == 0 {
				renderReposEmptyState(p, st, state, act, hooks, scope, len(all))
				return
			}

			// PINNED section at top with host badge
			if len(pinnedEntries) > 0 {
				ui.Row().Style(
					s.Width(s.Fill), s.Height(30), s.Padding(0, 12), s.Gap(6), s.Align(s.Center),
					s.Background(p.BgSidebar), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
				).Children(func() {
					icPin.at(12, p.Accent)
					ui.Text("PINNED").Style(
						s.FontSize(11), s.FontWeight(s.Semibold), s.LetterSpacing(0.5), s.TextColor(p.Accent),
					)
				})
				for _, entry := range pinnedEntries {
					renderDrawerRepoRow(p, st, state, act, hooks, entry, false, true)
				}
			}

			// Collapsible Host -> Group -> Repo -> Worktree tree
			for hi := range state.Hosts {
				h := &state.Hosts[hi]
				if scope != "" && h.Meta.ID != scope {
					continue
				}
				var hEntries []repoEntry
				groups := map[string]bool{}
				for _, e := range filtered {
					if e.host.Meta.ID == h.Meta.ID {
						hEntries = append(hEntries, e)
						groups[e.groupName] = true
					}
				}
				if len(hEntries) == 0 {
					continue
				}
				hostID := h.Meta.ID
				isClosed := collapsed[hostID]
				ui.ButtonBase().Label("Group "+HostDisplayName(h)).OnClick(func() {
					next := make(map[string]bool, len(collapsed)+1)
					for k, v := range collapsed {
						next[k] = v
					}
					next[hostID] = !isClosed
					st.CollapsedHosts.Set(next)
				}).Style(
					s.Width(s.Fill), s.MinHeight(40), s.Padding(0, 12), s.Gap(7),
					s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
				).Children(func() {
					hostColorDot(p, hostID, 8)
					hostIcon(h.Meta.OS, h.Meta.Kind).at(15, p.TextSecondary)
					ui.Text(HostDisplayName(h)).Style(
						s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary),
						s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
					)
					statusDot(p, h.Status)
					ui.Box().Style(s.Grow(1))
					ui.Text(HostStatusLabel(h)).Style(
						s.Font(theme.FontMono), s.FontSize(10.5), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true),
					)
					chev := icDownChevron
					if isClosed {
						chev = icRightChevron
					}
					chev.at(13, p.TextMuted)
				})
				if isClosed {
					continue
				}

				showGroups := len(groups) > 1 || (!groups["other"] && len(groups) == 1)
				groupOrder := make([]string, 0, len(groups))
				for g := range groups {
					groupOrder = append(groupOrder, g)
				}
				sort.Strings(groupOrder)

				for _, gName := range groupOrder {
					if showGroups {
						label := gName
						if label == "other" {
							label = "Other"
						}
						ui.Row().Style(
							s.Width(s.Fill), s.Height(26), s.Padding(0, 12), s.Align(s.Center),
							s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
						).Children(func() {
							ui.Text(strings.ToUpper(label)).Style(
								s.FontSize(10.5), s.FontWeight(s.Semibold), s.LetterSpacing(0.5), s.TextColor(p.TextMuted),
							)
						})
					}
					for _, entry := range hEntries {
						if entry.groupName != gName {
							continue
						}
						renderDrawerRepoRow(p, st, state, act, hooks, entry, filter == 0 && query == "", false)
					}
				}
			}
		})
}

func renderReposEmptyState(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, scope string, totalInScope int) {
	if totalInScope > 0 {
		emptyState(p, icSearch, "No matching repositories", "Try a different filter or search term.")
		return
	}

	scopedHosts := 0
	scopedOnline := 0
	var offlineIDs []string
	for i := range state.Hosts {
		h := &state.Hosts[i]
		if scope != "" && h.Meta.ID != scope {
			continue
		}
		scopedHosts++
		if HostIsOnline(h) {
			scopedOnline++
		} else {
			offlineIDs = append(offlineIDs, h.Meta.ID)
		}
	}

	if scopedHosts == 0 {
		emptyState(p, icTabHosts, "Host unavailable", "Switch to All Hosts or check your paired computers in Manage Hosts.")
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 16, 16), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			secondaryBtn(p, "Show All Hosts", false, func() {
				st.HostScope.Set("")
			})
		})
		return
	}

	if scopedOnline == 0 {
		title := "Paired hosts are offline"
		if scope != "" {
			if h := HostByID(state.Hosts, scope); h != nil {
				title = HostDisplayName(h) + " is offline"
			}
		}
		emptyState(p, icTabHosts, title, "Reconnect or pull to refresh the repository list.")
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 16, 16), s.Gap(8), s.Justify(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
			primaryBtn(p, "Manage Hosts", false, func() {
				st.DrawerOpen.Set(false)
				st.OpenSheet(SheetHosts, state.Target)
			})
			secondaryBtn(p, "Reconnect", act.Reconnect == nil || len(offlineIDs) == 0, func() {
				hooks.light()
				for _, id := range offlineIDs {
					act.Reconnect(id)
				}
			})
		})
		return
	}

	emptyState(p, icRepoFolder, "No shared repositories found", "Check the shared folders under Settings → Hosts & Roots on your computer, then pull to refresh.")
}

func renderDrawerRepoRow(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, e repoEntry, showGraft, inPinnedSection bool) {
	selected := state.Target.Key == e.key
	pinned := state.Pinned[e.key]
	branch := entryBranch(e)
	isTree := e.isWorktree && showGraft && !inPinnedSection

	rowH := float32(54)
	if isTree {
		rowH = 44
	}
	bg := p.BgElevated
	if selected {
		bg = p.AccentSubtle
	}

	openRepo := func(targetTab Tab) {
		if e.key == state.Target.Key {
			st.BeginSelect(e.key, state, act)
			st.DrawerOpen.Set(false)
			selectTab(st, state, act, hooks, targetTab)
			return
		}
		hooks.selection()
		if st.BeginSelect(e.key, state, act) {
			st.Tab.Set(targetTab)
			st.FocusDiff.Set(false)
			st.DrawerOpen.Set(false)
		}
	}
	openActions := func() {
		hooks.light()
		st.SheetRepoKey = e.key
		st.SheetHostID = e.host.Meta.ID
		st.OpenSheet(SheetRepoActions, state.Target)
	}

	rowLabel := e.repo.Name + " " + branch
	if inPinnedSection {
		rowLabel = "Pinned " + rowLabel
	}

	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(rowH), s.Padding(0, 4, 0, 0),
		s.Align(s.Center), s.NoShrink(true), s.Background(bg),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		if selected {
			ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(2), s.Background(p.Accent))
		}
		ui.ButtonBase().Label(rowLabel).AccessSelected(selected).
			OnClick(func() { openRepo(TabHistory) }).
			OnLongPress(openActions).
			Style(
				s.Grow(1), s.MinWidth(0), s.MinHeight(rowH), s.Padding(4, 4, 4, 10), s.Gap(8),
				s.Align(s.Center), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
			).Children(func() {
			if isTree {
				ui.Box().Style(s.Width(20), s.Height(rowH), s.NoShrink(true)).Draw(func(painter *ui.Painter, r ui.Rect) {
					midY := r.Y + r.H/2
					trunkX := r.X + 8
					endY := midY
					if e.continues {
						endY = r.Y + r.H
					}
					painter.Line(trunkX, r.Y, trunkX, endY, 1, p.BorderStrong)
					painter.Line(trunkX, midY, r.X+r.W-2, midY, 1, p.BorderStrong)
				})
				icCol := p.TextSecondary
				if selected {
					icCol = p.Accent
				}
				icWorktree.at(15, icCol)
			} else {
				icCol := p.TextSecondary
				if selected {
					icCol = p.Accent
				}
				if e.isWorktree {
					icWorktree.at(15, icCol)
				} else {
					icRepoFolder.at(16, icCol)
				}
			}

			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				titleCol := p.TextPrimary
				if selected {
					titleCol = p.Accent
				}
				if isTree {
					ui.Text(branch).Style(
						s.Font(theme.FontMono), s.FontSize(12.5), s.FontWeight(s.Medium),
						s.TextColor(titleCol), s.SingleLine(true), s.Ellipsis("…"),
					)
				} else {
					ui.Row().Style(s.Gap(5), s.Align(s.Center), s.MinWidth(0)).Children(func() {
						ui.Text(e.repo.Name).Style(
							s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(titleCol),
							s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
						)
						if pinned && !inPinnedSection {
							icPin.at(11, p.Accent)
						}
						if inPinnedSection {
							ui.Row().Style(
								s.Padding(1, 5), s.Radius(4), s.Gap(4), s.Align(s.Center),
								s.Background(p.BgControl), s.NoShrink(true),
							).Children(func() {
								hostColorDot(p, e.host.Meta.ID, 6)
								ui.Text(HostDisplayName(e.host)).Style(
									s.FontSize(10), s.TextColor(p.TextSecondary), s.SingleLine(true), s.MaxWidth(76), s.Ellipsis("…"),
								)
							})
						}
					})
					ui.Row().Style(s.Gap(4), s.Align(s.Center), s.MinWidth(0)).Children(func() {
						icBranch.at(11, p.TextMuted)
						ui.Text(branch).Style(
							s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted),
							s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
						)
						if !e.isWorktree {
							if e.repo.Ahead > 0 {
								ui.Text(fmt.Sprintf("↑%d", e.repo.Ahead)).Style(s.Font(theme.FontMono), s.FontSize(10.5), s.TextColor(p.Accent), s.NoShrink(true))
							}
							if e.repo.Behind > 0 {
								ui.Text(fmt.Sprintf("↓%d", e.repo.Behind)).Style(s.Font(theme.FontMono), s.FontSize(10.5), s.TextColor(p.Behind), s.NoShrink(true))
							}
						}
					})
				}
			})
		})

		// Tappable dirty count badge -> jumps straight to TabChanges!
		if e.isWorktree {
			if e.worktree.IsDirty {
				dirtyLbl := "View changes for " + e.repo.Name + " " + branch
				if inPinnedSection {
					dirtyLbl = "Pinned " + dirtyLbl
				}
				ui.ButtonBase().Label(dirtyLbl).OnClick(func() { openRepo(TabChanges) }).
					Style(s.MinHeight(36), s.Padding(0, 6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
					Children(func() {
						pillBadge(p, "M", p.Modified, p.Modified.Alpha(0.14))
					})
			}
		} else if dirty := DirtyCount(e.repo); dirty > 0 {
			dirtyLbl := "View changes for " + e.repo.Name + " " + branch
			if inPinnedSection {
				dirtyLbl = "Pinned " + dirtyLbl
			}
			ui.ButtonBase().Label(dirtyLbl).OnClick(func() { openRepo(TabChanges) }).
				Style(s.MinHeight(36), s.Padding(0, 6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Children(func() {
					pillBadge(p, fmt.Sprintf("M%d", dirty), p.Modified, p.Modified.Alpha(0.14))
				})
		}

		// Visible … action button alongside OnLongPress
		actLbl := "Repository actions for " + e.repo.Name + " " + branch
		if inPinnedSection {
			actLbl = "Pinned " + actLbl
		}
		iconBtn(p, icMore, 16, p.TextMuted, actLbl, false, openActions)
	})
}
