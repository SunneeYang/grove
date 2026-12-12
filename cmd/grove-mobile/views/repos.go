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
		for _, r := range h.Repos {
			out = append(out, repoEntry{
				host:      h,
				repo:      r,
				key:       app.RepoKey{HostID: h.Meta.ID, Path: r.Path},
				groupName: normalizeGroupName(r.Group),
			})
			var extra []model.WorktreeInfo
			for _, wt := range r.Worktrees {
				if wt.IsMain || wt.Path == r.Path {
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

func renderReposPane(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, unfolded bool) {
	// Keep inline search bar mounted outside read()/RepoSearch-driven Dynamic so typing
	// and incoming snapshots never recreate the TextInput or drop keyboard focus.
	ui.Show(st.RepoSearchOpen.Get, func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(6, 12), s.Gap(6), s.Align(s.Center), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(
				s.Grow(1), s.MinWidth(0), s.MinHeight(MinTouchTarget), s.Padding(0, 6, 0, 12),
				s.Gap(8), s.Align(s.Center), s.Radius(8), s.Background(p.BgInput),
			).Children(func() {
				icSearch.at(16, p.TextMuted)
				ui.TextInput(st.RepoSearch).Placeholder("搜索仓库、分支或主机…").Label("搜索仓库关键词").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(14), s.TextColor(p.TextPrimary), s.Background(s.Transparent))
				iconBtn(p, icClose, 16, p.TextSecondary, "关闭搜索", false, func() {
					st.RepoSearch.Set("")
					st.RepoSearchOpen.Set(false)
				})
			})
		})
	})

	ui.Dynamic(func() {
		state := read()
		reposView(p, st, state, act, hooks, unfolded)
	})
}

func reposView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, unfolded bool) {
	scope := st.HostScope.Get()
	filter := st.RepoFilter.Get()
	searchOpen := st.RepoSearchOpen.Get()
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
	onlineHosts := 0
	for i := range state.Hosts {
		if HostIsOnline(&state.Hosts[i]) {
			onlineHosts++
		}
	}

	// Title row (hidden when inline search bar above is open)
	if !searchOpen {
		ui.Row().Style(
			s.Width(s.Fill), s.MinHeight(44), s.Padding(0, 14), s.Gap(8),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
		).Children(func() {
			titleSize := float32(22)
			if unfolded {
				titleSize = 19
			}
			ui.Text("仓库").Style(s.FontSize(titleSize), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary), s.SingleLine(true))
			ui.Text(fmt.Sprintf("%d / %d 台在线", onlineHosts, len(state.Hosts))).Style(
				s.Font(theme.FontMono), s.FontSize(11.5), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true),
			)
		})
	}

	// Filter chips: 全部 / 有改动 / 工作树
	chipLabels := []struct {
		name  string
		count int
	}{
		{"全部", len(all)},
		{"有改动", dirtyN},
		{"工作树", wtN},
	}
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(46), s.Padding(0, 14), s.Gap(14),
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
				s.MinHeight(MinTouchTarget), s.Padding(0, 2), s.Gap(6), s.Align(s.Center), s.Justify(s.Center),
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
				ui.Text(ch.name).Style(s.FontSize(13), s.FontWeight(w), s.TextColor(fg), s.SingleLine(true))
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
		emptyState(p, icQRScan, "尚未配对任何电脑", "前往「主机」扫描桌面端 Grove 的配对二维码或粘贴邀请串。")
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 20, 20, 20), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			primaryBtn(p, "配对新电脑", false, func() {
				st.OpenSheet(SheetPair, state.Target)
			})
		})
		return
	}

	// Filter entries
	var filtered []repoEntry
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
	}

	scroll := ui.ScrollView().TrackScroll(st.ReposScroll).
		PullToRefresh(st.Refreshing, func() {
			if act.Refresh != nil {
				act.Refresh(st.HostScope.Peek())
			} else {
				st.Refreshing.Set(false)
			}
		}).
		Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))

	scroll.Children(func() {
		if len(filtered) == 0 {
			renderReposEmptyState(p, st, state, act, hooks, scope, len(all))
			return
		}
		// Group by Host -> (optional Group if >1 distinct group) -> Repo -> Worktree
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
			ui.ButtonBase().Label("分组 "+HostDisplayName(h)).OnClick(func() {
				next := make(map[string]bool, len(collapsed)+1)
				for k, v := range collapsed {
					next[k] = v
				}
				next[hostID] = !isClosed
				st.CollapsedHosts.Set(next)
			}).Style(
				s.Width(s.Fill), s.MinHeight(MinTouchTarget), s.Padding(0, 14), s.Gap(8),
				s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				hostIcon(h.Meta.OS, h.Meta.Kind).at(16, p.TextSecondary)
				ui.Text(HostDisplayName(h)).Style(
					s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary),
					s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
				)
				statusDot(p, h.Status)
				ui.Box().Style(s.Grow(1))
				ui.Text(HostStatusLabel(h)).Style(
					s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true),
				)
				chev := icDownChevron
				if isClosed {
					chev = icRightChevron
				}
				chev.at(14, p.TextMuted)
			})
			if isClosed {
				continue
			}

			// Single "other" group is automatically omitted (DESIGN_MOBILE.md §5.2).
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
						label = "其他"
					}
					ui.Row().Style(
						s.Width(s.Fill), s.Height(28), s.Padding(0, 14), s.Align(s.Center),
						s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
					).Children(func() {
						ui.Text(strings.ToUpper(label)).Style(
							s.FontSize(11), s.FontWeight(s.Semibold), s.LetterSpacing(0.5), s.TextColor(p.TextMuted),
						)
					})
				}
				for _, entry := range hEntries {
					if entry.groupName != gName {
						continue
					}
					renderRepoRow(p, st, state, act, hooks, entry, unfolded, filter == 0 && query == "")
				}
			}
		}
	})
}

func renderReposEmptyState(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, scope string, totalInScope int) {
	// 1. Repositories exist in current host scope, but filter chips or search matched none.
	if totalInScope > 0 {
		emptyState(p, icSearch, "没有匹配的仓库", "尝试调整筛选条件或搜索关键词。")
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

	// 2. Scoped host no longer exists.
	if scopedHosts == 0 {
		emptyState(p, icTabHosts, "所选主机不可用", "请切换为「全部主机」或前往「主机」检查已配对电脑。")
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 20, 20, 20), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			secondaryBtn(p, "查看全部主机", false, func() {
				st.SelectHostScope("", state, act)
			})
		})
		return
	}

	// 3. Paired host(s) exist in scope, but none are connected yet (e.g. cold start 0/1 online).
	if scopedOnline == 0 {
		title := "已配对主机暂未连接"
		if scope != "" {
			if h := HostByID(state.Hosts, scope); h != nil {
				title = HostDisplayName(h) + " 暂未连接"
			}
		}
		emptyState(p, icTabHosts, title, "当前没有在线主机，暂时无法获取仓库列表。可下拉刷新，或前往「主机」查看状态并重连。")
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 20, 20, 20), s.Gap(10), s.Justify(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
			primaryBtn(p, "前往主机查看", false, func() {
				if scope != "" {
					st.SelectedHostID.Set(scope)
				}
				selectTab(st, state, act, hooks, TabHosts)
			})
			secondaryBtn(p, "重新连接", act.Reconnect == nil || len(offlineIDs) == 0, func() {
				hooks.light()
				for _, id := range offlineIDs {
					act.Reconnect(id)
				}
			})
		})
		return
	}

	// 4. Online host(s) connected, but no repositories were discovered under shared roots.
	emptyState(p, icRepoFolder, "未发现共享仓库", "已连接的主机暂未扫描到 Git 仓库。请在电脑端 Grove「主机与共享」确认共享目录，或下拉刷新。")
}

func renderRepoRow(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, e repoEntry, unfolded, showGraft bool) {
	selected := state.Target.Key == e.key
	pinned := state.Pinned[e.key]
	branch := entryBranch(e)
	isTree := e.isWorktree && showGraft

	rowH := float32(58)
	if unfolded {
		rowH = 52
	}
	if isTree {
		rowH = 46
		if unfolded {
			rowH = 44
		}
	}

	bg := p.BgPane
	if selected {
		bg = p.AccentSubtle
	}

	row := ui.ButtonBase().Label(e.repo.Name+" "+branch).AccessSelected(selected).
		OnClick(func() {
			hooks.selection()
			st.BeginSelect(e.key, state, act)
			// On Compact, selecting a repo drills into Changes.
			// On Unfolded, keep Repos tree on left and update Changes on right!
			if !unfolded {
				st.Tab.Set(TabChanges)
			}
		}).
		OnLongPress(func() {
			hooks.light()
			st.SheetRepoKey = e.key
			st.SheetHostID = e.host.Meta.ID
			st.OpenSheet(SheetRepoActions, state.Target)
		}).
		Style(
			s.Width(s.Fill), s.MinHeight(rowH), s.Padding(6, 12, 6, 12), s.Gap(10),
			s.Align(s.Center), s.NoShrink(true), s.Background(bg),
			s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		)

	row.Children(func() {
		if selected {
			ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(2), s.Background(p.Accent))
		}
		if isTree {
			// 1px Worktree Graft Rail matching Grove's visual signature.
			ui.Box().Style(s.Width(24), s.Height(rowH), s.NoShrink(true)).Draw(func(painter *ui.Painter, r ui.Rect) {
				midY := r.Y + r.H/2
				trunkX := r.X + 10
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
			icWorktree.at(16, icCol)
		} else {
			icCol := p.TextSecondary
			if selected {
				icCol = p.Accent
			}
			icRepoFolder.at(18, icCol)
		}

		// Main title + branch subline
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
						s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(titleCol),
						s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
					)
					if pinned {
						icPin.at(12, p.Accent)
					}
				})
				ui.Row().Style(s.Gap(4), s.Align(s.Center), s.MinWidth(0)).Children(func() {
					icBranch.at(11, p.TextMuted)
					ui.Text(branch).Style(
						s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextMuted),
						s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
					)
				})
			}
		})

		// Right-aligned tnum telemetry strip
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			hasTelemetry := false
			if e.isWorktree {
				if e.worktree.IsDirty {
					ui.Text("M").Style(s.Font(theme.FontMono), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(p.Modified))
					hasTelemetry = true
				}
				if e.worktree.Locked {
					icLock.at(12, p.TextMuted)
					hasTelemetry = true
				}
			} else {
				dirty := DirtyCount(e.repo)
				if dirty > 0 {
					ui.Text(fmt.Sprintf("M%d", dirty)).Style(
						s.Font(theme.FontMono), s.FontSize(11), s.FontWeight(s.Semibold),
						s.FontFeatures("tnum"), s.TextColor(p.Modified), s.SingleLine(true),
					)
					hasTelemetry = true
				}
				if e.repo.Ahead > 0 {
					ui.Text(fmt.Sprintf("↑%d", e.repo.Ahead)).Style(
						s.Font(theme.FontMono), s.FontSize(11), s.FontWeight(s.Semibold),
						s.FontFeatures("tnum"), s.TextColor(p.Accent), s.SingleLine(true),
					)
					hasTelemetry = true
				}
				if e.repo.Behind > 0 {
					ui.Text(fmt.Sprintf("↓%d", e.repo.Behind)).Style(
						s.Font(theme.FontMono), s.FontSize(11), s.FontWeight(s.Semibold),
						s.FontFeatures("tnum"), s.TextColor(p.Behind), s.SingleLine(true),
					)
					hasTelemetry = true
				}
				if e.repo.WorktreeCount > 1 && !showGraft {
					pillBadge(p, fmt.Sprintf("%dwt", e.repo.WorktreeCount), p.WorktreeBadge, p.WorktreeBadgeBg)
					hasTelemetry = true
				}
			}
			if !hasTelemetry {
				icCheck.at(14, p.TextMuted)
			}
			icRightChevron.at(13, p.TextMuted)
		})
	})
}
