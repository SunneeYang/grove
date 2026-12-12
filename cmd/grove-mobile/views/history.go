package views

import (
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func historyListView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, unfolded bool) {
	if state.Target.Key.Path == "" {
		emptyState(p, icTabHistory, "选择仓库查看提交历史", "先在「仓库」中点选一个仓库。")
		return
	}

	branch := state.Target.Branch
	if branch == "" {
		branch = state.Repo.Branch
	}
	repoName := state.Repo.Name
	if repoName == "" {
		repoName, _ = FileBaseAndDir(state.Target.Key.Path)
	}

	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(44), s.Padding(0, 14), s.Gap(8),
		s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
	).Children(func() {
		titleSize := float32(21)
		if unfolded {
			titleSize = 18
		}
		ui.Text("提交历史").Style(s.FontSize(titleSize), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary), s.SingleLine(true))
		ui.ButtonBase().Label("分支 "+branch).OnClick(func() {
			st.OpenSheet(SheetBranches, state.Target)
		}).Style(s.MinHeight(MinTouchTarget), s.Padding(0, 4), s.Gap(4), s.Align(s.Center)).Children(func() {
			icBranch.at(13, p.TextSecondary)
			ui.Text(branch).Style(s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(130))
		})
	})

	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(40), s.Padding(0, 14), s.Gap(8),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		icTabRepos.at(15, p.TextSecondary)
		ui.Text(repoName).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(p.TextSecondary), s.SingleLine(true))
		ui.Box().Style(s.Grow(1))
		ui.Text(fmt.Sprintf("↑%d ↓%d", state.Repo.Ahead, state.Repo.Behind)).Style(
			s.Font(theme.FontMono), s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true),
		)
	})

	if state.LoadingHistory && len(state.Graph) == 0 {
		skeletonRows(p, 6)
		return
	}
	if len(state.Graph) == 0 {
		emptyState(p, icTabHistory, "暂无提交记录", "点击加载历史或切换分支。")
		if act.History != nil {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 16, 16), s.Justify(s.Center)).Children(func() {
				secondaryBtn(p, "加载提交历史", state.LoadingHistory, func() {
					act.History(state.Target, false)
				})
			})
		}
		return
	}

	maxLanes := 1
	for _, item := range state.Graph {
		if item.Graph != nil && item.Graph.ActiveLanes > maxLanes {
			maxLanes = item.Graph.ActiveLanes
		}
	}
	graphW := min(float32(64), max(float32(30), float32(maxLanes)*12+12))
	if unfolded {
		graphW = min(graphW, 44)
	}
	rowH := float32(68)
	if unfolded {
		rowH = 56
	}

	remoteRefs := map[string]bool{}
	for _, b := range state.Branches {
		if b.IsRemote {
			remoteRefs[b.Name] = true
		}
	}

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		histList := ui.List(state.Graph, func(c model.CommitItem) string { return c.Hash }, func(c model.CommitItem, _ ui.ListRow) {
			selected := state.Commit != nil && state.Commit.Hash == c.Hash
			bg := p.BgPane
			if selected {
				bg = p.AccentSubtle
			}
			ui.ButtonBase().Label("提交 "+c.ShortHash+" "+c.Subject).AccessSelected(selected).
				OnClick(func() {
					hooks.selection()
					// Call Detail directly; controller clears any previous history file itself
					// without double-bumping Target.Version.
					if act.Detail != nil {
						st.CancelHistoryExit()
						st.historyDetailPending = true
						act.Detail(state.Target, c.Hash)
					}
				}).
				Style(
					s.Width(s.Fill), s.Height(rowH), s.Padding(0, 12, 0, 10), s.Gap(8),
					s.Align(s.Center), s.Background(bg),
					s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
				).
				Children(func() {
					if selected {
						ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(2), s.Background(p.Accent))
					}
					// 8-color vector commit graph column
					gRow := c.Graph
					ui.Box().Style(s.Width(graphW), s.Height(rowH), s.NoShrink(true)).Draw(func(painter *ui.Painter, r ui.Rect) {
						paintMobileCommitGraph(painter, r, gRow, bg, p.GraphLanes)
					})
					ui.Column().Style(
						s.Grow(1), s.MinWidth(0), s.Height(rowH), s.Justify(s.Center), s.Gap(4),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
					).Children(func() {
						ui.Text(c.Subject).Style(
							s.FontSize(13.5), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary),
							s.SingleLine(true), s.Ellipsis("…"),
						)
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
							sha := c.ShortHash
							if sha == "" {
								sha = ShortSHA(c.Hash)
							}
							ui.Text(sha).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextSecondary), s.NoShrink(true))
							laneColor := 0
							if c.Graph != nil {
								laneColor = c.Graph.Color
							}
							shownRefs := 0
							for _, ref := range c.Refs {
								if strings.HasSuffix(ref, "/HEAD") || strings.Contains(ref, "/HEAD -> ") {
									continue
								}
								if shownRefs >= 2 {
									break
								}
								renderRefPill(p, ref, laneColor, remoteRefs)
								shownRefs++
							}
							if !unfolded || shownRefs == 0 {
								who := c.Author
								when := RelativeTimeZH(c.Date)
								meta := who
								if when != "" {
									if meta != "" {
										meta += " · " + when
									} else {
										meta = when
									}
								}
								if meta != "" {
									ui.Text(meta).Style(
										s.FontSize(11), s.TextColor(p.TextMuted),
										s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
									)
								}
							}
						})
					})
				})
		}).RowHeight(rowH).Overscan(6).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		histList.TrackScroll(st.GraphScroll)

		if state.More {
			ui.Row().Style(
				s.Width(s.Fill), s.MinHeight(48), s.Padding(6, 14), s.Align(s.Center), s.Justify(s.Center),
				s.NoShrink(true), s.Background(p.BgPane), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				label := "加载更多（200 条）"
				if state.LoadingHistory {
					label = "正在加载…"
				}
				secondaryBtn(p, label, state.LoadingHistory, func() {
					if act.History != nil {
						act.History(state.Target, true)
					}
				})
			})
		}
	})
}

func renderRefPill(p theme.Palette, ref string, laneColor int, remotes map[string]bool) {
	lc := p.GraphLaneColors[absInt(laneColor)%len(p.GraphLaneColors)]
	label := ref
	fg, bg := lc.PillText, lc.PillBg
	switch {
	case strings.HasPrefix(ref, "HEAD -> "):
		label = strings.TrimPrefix(ref, "HEAD -> ")
		fg, bg = lc.ActiveText, lc.ActiveBg
	case strings.HasPrefix(ref, "tag: "):
		label = strings.TrimPrefix(ref, "tag: ")
		fg, bg = p.TagBadge, p.TagBadgeBg
	case remotes[ref] || strings.HasPrefix(ref, "origin/"):
		fg, bg = lc.PillText, lc.PillBg
	}
	ui.Box().Style(
		s.Padding(1, 5), s.Radius(4), s.Background(bg), s.MaxWidth(118), s.Shrink(1),
	).Children(func() {
		ui.Text(label).Style(
			s.Font(theme.FontMono), s.FontSize(10.5), s.FontWeight(s.Medium),
			s.TextColor(fg), s.SingleLine(true), s.Ellipsis("…"),
		)
	})
}

func commitDetailView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	c := state.Commit
	if c == nil {
		emptyState(p, icTabHistory, "选择一次提交", "在左侧提交图中点击任意提交，查看详情和只读文件差异。")
		return
	}

	sha := c.ShortHash
	if sha == "" {
		sha = ShortSHA(c.Hash)
	}
	repoName := state.Repo.Name
	if repoName == "" {
		repoName, _ = FileBaseAndDir(state.Target.Key.Path)
	}
	branch := state.Target.Branch
	if branch == "" {
		branch = state.Repo.Branch
	}

	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				pillBadge(p, "只读", p.Accent, p.AccentSubtle)
				ui.Text(fmt.Sprintf("%s · %s / %s", sha, repoName, branch)).Style(
					s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.Accent), s.SingleLine(true), s.Ellipsis("…"),
				)
			})
			ui.Text(c.Subject).Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
			if strings.TrimSpace(c.Body) != "" {
				ui.Text(strings.TrimSpace(c.Body)).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
			}
			meta := c.Author
			if !c.Date.IsZero() {
				meta += " · " + c.Date.Format("2006-01-02 15:04")
			}
			if meta != "" {
				ui.Text(meta).Style(s.FontSize(12), s.TextColor(p.TextMuted))
			}
		})

		sectionBar(p, "提交文件", len(state.CommitFiles), nil)
		if len(state.CommitFiles) == 0 {
			emptyState(p, icFile, "该提交无文件改动", "")
			return
		}
		for _, f := range state.CommitFiles {
			file := f
			ui.ButtonBase().Label("查看历史文件 "+file.Path).OnClick(func() {
				hooks.selection()
				if act.ShowFile != nil {
					next := mobile.File{Path: file.Path, Commit: c.Hash}
					act.ShowFile(state.Target, next, fileOptionsForTarget(st, state.File, next, state.Options))
				}
			}).Style(
				s.Width(s.Fill), s.MinHeight(54), s.Padding(6, 14), s.Gap(10),
				s.Align(s.Center), s.Background(p.BgPane),
				s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				icFile.at(16, p.TextSecondary)
				stChar := file.Status
				if len(stChar) > 1 {
					stChar = stChar[:1]
				}
				if stChar == "" {
					stChar = "M"
				}
				ui.Text(stChar).Style(
					s.Width(14), s.Font(theme.FontMono), s.FontSize(11.5), s.FontWeight(s.Bold),
					s.TextColor(statusTypeColor(p, stChar)), s.NoShrink(true),
				)
				ui.Text(file.Path).Style(
					s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(12.5),
					s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"),
				)
				inlineDiffStats(p, file.Additions, file.Deletions, file.IsBinary, false)
				icRightChevron.at(13, p.TextMuted)
			})
		}
	})
}

func paintMobileCommitGraph(painter *ui.Painter, r ui.Rect, row *model.CommitGraphRow, bg s.Color, colors [8]s.Color) {
	if row == nil {
		// Graceful fallback single vertical rail + dot when CommitGraphRow is absent.
		cx, mid := r.X+12, r.Y+r.H/2
		col := colors[0]
		painter.Line(cx, r.Y, cx, r.Y+r.H, 1.75, col)
		painter.Fill(ui.Rect{X: cx - 5, Y: mid - 5, W: 10, H: 10}, bg, 5)
		painter.Fill(ui.Rect{X: cx - 3.5, Y: mid - 3.5, W: 7, H: 7}, col, 3.5)
		return
	}
	pitch := float32(12)
	if row.ActiveLanes > 1 {
		pitch = min(pitch, max(6, (r.W-16)/float32(row.ActiveLanes-1)))
	}
	x := func(lane int) float32 { return r.X + 8 + float32(lane)*pitch }
	mid := r.Y + r.H/2

	type edgeGroup struct {
		y0, y1 float32
		items  []model.GraphEdge
	}
	groups := []edgeGroup{
		{r.Y, r.Y + r.H, row.Passing},
		{r.Y, mid, row.Incoming},
		{mid, r.Y + r.H, row.Outgoing},
	}
	var curves [8]ui.Path
	var drawn [8]bool
	for _, g := range groups {
		for _, e := range g.items {
			x0, x1 := x(e.FromLane), x(e.ToLane)
			ci := absInt(e.Color) % len(colors)
			if x0 == x1 {
				painter.Line(x0, g.y0-0.5, x0, g.y1+0.5, 1.75, colors[ci])
				continue
			}
			bend := (g.y0 + g.y1) / 2
			curves[ci].Cap(ui.RoundCap).MoveTo(x0, g.y0).CubeTo(x0, bend, x1, bend, x1, g.y1)
			drawn[ci] = true
		}
	}
	for i, ok := range drawn {
		if ok {
			painter.StrokePath(&curves[i], 1.75, colors[i])
		}
	}
	if row.Lane < 0 {
		return
	}
	cx := x(row.Lane)
	col := colors[absInt(row.Color)%len(colors)]
	circle := func(rad float32) ui.Rect {
		return ui.Rect{X: cx - rad, Y: mid - rad, W: 2 * rad, H: 2 * rad}
	}
	switch {
	case row.IsHead:
		painter.Fill(circle(6.5), bg, 6.5)
		painter.Border(circle(5.5), col, 1.75, 5.5)
		painter.Fill(circle(2.5), col, 2.5)
	case row.IsMerge:
		painter.Fill(circle(5.5), bg, 5.5)
		painter.Border(circle(4.2), col, 1.75, 4.2)
	default:
		painter.Fill(circle(5), bg, 5)
		painter.Fill(circle(3.5), col, 3.5)
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
