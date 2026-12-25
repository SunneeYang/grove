package views

import (
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderHistoryPane(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, unfolded bool) {
	// Keep search TextInput mounted outside read()-driven Dynamic so typing & snapshots never drop focus.
	ui.Show(st.HasTarget.Get, func() {
		applyFilter := func(curBranchOnly bool) {
			state := ui.Untrack(read)
			st.QueueHistoryFilter(state, act, mobile.HistoryFilter{
				Search:            strings.TrimSpace(st.HistorySearchInput.Peek()),
				CurrentBranchOnly: curBranchOnly,
			})
		}

		ui.Column().Style(
			s.Width(s.Fill), s.Padding(6, 10, 6, 10), s.Gap(6), s.NoShrink(true),
			s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			// Search input row (mounted once)
			ui.Row().Style(
				s.Width(s.Fill), s.MinHeight(38), s.Padding(0, 4, 0, 10),
				s.Gap(6), s.Align(s.Center), s.Radius(8), s.Background(p.BgInput),
			).Children(func() {
				icSearch.at(14, p.TextMuted)
				ui.TextInput(st.HistorySearchInput).
					Placeholder("Search commits or SHA…").
					OnChange(func() {
						applyFilter(ui.Untrack(read).HistoryFilter.CurrentBranchOnly)
					}).
					OnSubmit(func() {
						applyFilter(ui.Untrack(read).HistoryFilter.CurrentBranchOnly)
					}).
					Label("Search commit history").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.TextColor(p.TextPrimary), s.Background(s.Transparent))
				ui.Show(func() bool { return st.HistorySearchInput.Get() != "" }, func() {
					iconBtn(p, icClose, 14, p.TextSecondary, "Clear history search", false, func() {
						st.HistorySearchInput.Set("")
						applyFilter(ui.Untrack(read).HistoryFilter.CurrentBranchOnly)
					})
				})
			})

			// Branch scope chips (tiny reactive scope; disabled while Loading/Busy)
			ui.Dynamic(func() {
				state := read()
				curOnly := state.HistoryFilter.CurrentBranchOnly
				busy := state.Loading || state.Busy != ""
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Box().Disabled(busy).Style(s.Disabled(s.Opacity(0.42))).Children(func() {
						controlChip(p, "All Branches", !curOnly, func() {
							if busy {
								return
							}
							hooks.selection()
							applyFilter(false)
						})
					})
					ui.Box().Disabled(busy).Style(s.Disabled(s.Opacity(0.42))).Children(func() {
						controlChip(p, "Current Branch", curOnly, func() {
							if busy {
								return
							}
							hooks.selection()
							applyFilter(true)
						})
					})
					if state.LoadingHistory {
						ui.Box().Style(s.Grow(1))
						ui.Text("Loading…").Style(s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true))
					}
				})
			})
		})
	})

	ui.Dynamic(func() {
		state := read()
		if renderTargetMismatchGuard(p, st, state, false) {
			return
		}
		historyListView(p, st, state, act, hooks, unfolded)
	})
}

func historyListView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, unfolded bool) {
	if state.Target.Key.Path == "" {
		renderNoRepoEmptyState(p, st, state, icTabHistory, "Select a repository to see its history")
		return
	}

	if state.LoadingHistory && len(state.Graph) == 0 {
		skeletonRows(p, 6)
		return
	}
	if len(state.Graph) == 0 {
		if strings.TrimSpace(state.HistoryFilter.Search) != "" || state.HistoryFilter.CurrentBranchOnly {
			emptyState(p, icSearch, "No matching commits", "Clear the search or switch to All Branches.")
			if act.FilterHistory != nil {
				ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 16, 16), s.Justify(s.Center)).Children(func() {
					secondaryBtn(p, "Reset filters", state.Loading || state.Busy != "", func() {
						st.HistorySearchInput.Set("")
						st.QueueHistoryFilter(state, act, mobile.HistoryFilter{})
					})
				})
			}
			return
		}
		emptyState(p, icTabHistory, "No commits yet", "Load the history or select another branch.")
		if act.History != nil {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 16, 16), s.Justify(s.Center)).Children(func() {
				secondaryBtn(p, "Load History", state.LoadingHistory, func() {
					act.History(state.Target, false)
				})
			})
		}
		return
	}

	graphW, graphPitch := mobileGraphMetrics(state.Graph, unfolded)
	rowH := float32(64)
	if unfolded {
		rowH = 56
	}

	remoteRefs := map[string]bool{}
	for _, b := range state.Branches {
		if b.IsRemote {
			remoteRefs[b.Name] = true
		}
	}
	loadingSHA := state.LoadingCommitSHA

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		histList := ui.List(state.Graph, func(c model.CommitItem) string { return c.Hash }, func(c model.CommitItem, _ ui.ListRow) {
			selected := state.Commit != nil && state.Commit.Hash == c.Hash
			loadingThis := loadingSHA != "" && loadingSHA == c.Hash && !selected
			bg := p.BgPane
			if selected || loadingThis {
				bg = p.AccentSubtle
			}
			ui.ButtonBase().Label("Commit "+c.ShortHash+" "+c.Subject).AccessSelected(selected).
				OnClick(func() {
					hooks.selection()
					if act.Detail != nil {
						act.Detail(state.Target, c.Hash)
					}
				}).
				Style(
					s.Width(s.Fill), s.Height(rowH), s.Padding(0, 10, 0, 8), s.Gap(8),
					s.Align(s.Center), s.Background(bg),
					s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
				).
				Children(func() {
					if selected || loadingThis {
						ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(2), s.Background(p.Accent))
					}
					gRow := c.Graph
					ui.Box().Style(s.Width(graphW), s.Height(rowH), s.NoShrink(true)).Draw(func(painter *ui.Painter, r ui.Rect) {
						paintMobileCommitGraph(painter, r, gRow, graphPitch, bg, p.GraphLanes)
					})
					ui.Column().Style(
						s.Grow(1), s.MinWidth(0), s.Height(rowH), s.Justify(s.Center), s.Gap(4),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
					).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
							ui.Text(c.Subject).Style(
								s.Grow(1), s.MinWidth(0), s.FontSize(13.5), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary),
								s.SingleLine(true), s.Ellipsis("…"),
							)
							if loadingThis {
								pillBadge(p, "Loading…", p.Accent, p.AccentSubtle)
							}
						})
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
				label := "Load 200 more"
				if state.LoadingHistory {
					label = "Loading…"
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

func commitDetailView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, unfolded bool) {
	loadingSHA := state.LoadingCommitSHA
	c := state.Commit
	if loadingSHA != "" && (c == nil || c.Hash != loadingSHA) {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(16, 16), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				pillBadge(p, "Loading…", p.Accent, p.AccentSubtle)
				ui.Text("Loading commit "+ShortSHA(loadingSHA)+"…").Style(
					s.FontSize(13.5), s.FontWeight(s.Medium), s.TextColor(p.TextSecondary),
				)
			})
			skeletonRows(p, 4)
		})
		return
	}
	if c == nil {
		desc := "Tap a commit to see its details and read-only diffs."
		if unfolded {
			desc = "Select a commit in the graph to see its details and read-only diffs."
		}
		emptyState(p, icTabHistory, "Select a commit", desc)
		return
	}

	ctx := ui.Current()
	remoteRefs := map[string]bool{}
	for _, b := range state.Branches {
		if b.IsRemote {
			remoteRefs[b.Name] = true
		}
	}
	writeDisabled := !state.CanWrite || state.Busy != ""

	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(8)).Children(func() {
			// Full SHA + Copy button (never stamp checked-out branch onto unrelated commits!)
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				pillBadge(p, "Read-only", p.Accent, p.AccentSubtle)
				ui.Text(c.Hash).Style(
					s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(11.5),
					s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"),
				)
				ui.ButtonBase().Label("Copy SHA").OnClick(func() {
					hooks.selection()
					ctx.WriteClipboard(c.Hash)
					st.LocalToast.Set("Copied SHA " + ShortSHA(c.Hash))
				}).Style(
					s.MinHeight(32), s.Padding(0, 8), s.Gap(4), s.Radius(6),
					s.Align(s.Center), s.Justify(s.Center), s.Background(p.BgControl), s.NoShrink(true),
					s.Hover(s.Background(p.BgHover)),
				).Children(func() {
					icCopy.at(12, p.TextSecondary)
					ui.Text("Copy SHA").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary), s.SingleLine(true))
				})
			})

			// Commit refs (only refs belonging to this commit)
			if len(c.Refs) > 0 {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
					laneColor := 0
					if c.Graph != nil {
						laneColor = c.Graph.Color
					}
					for _, ref := range c.Refs {
						if strings.HasSuffix(ref, "/HEAD") || strings.Contains(ref, "/HEAD -> ") {
							continue
						}
						renderRefPill(p, ref, laneColor, remoteRefs)
					}
				})
			}

			ui.Text(c.Subject).Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
			if strings.TrimSpace(c.Body) != "" {
				ui.Text(strings.TrimSpace(c.Body)).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
			}

			meta := c.Author
			if !c.Date.IsZero() {
				if meta != "" {
					meta += " · " + c.Date.Format("2006-01-02 15:04")
				} else {
					meta = c.Date.Format("2006-01-02 15:04")
				}
			}
			if meta != "" {
				ui.Text(meta).Style(s.FontSize(12), s.TextColor(p.TextMuted))
			}

			if len(c.Parents) > 0 {
				shortParents := make([]string, 0, len(c.Parents))
				for _, pHash := range c.Parents {
					shortParents = append(shortParents, ShortSHA(pHash))
				}
				ui.Text("Parents · "+strings.Join(shortParents, ", ")).Style(
					s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted),
				)
			}

			// Compact Commit Action chips (create branch at commit, checkout, cherry-pick, revert)
			ui.Row().Style(s.Width(s.Fill), s.Padding(4, 0, 0, 0), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
				commitActionChip(p, "New Branch Here", writeDisabled, func() {
					hooks.selection()
					st.SheetCommitSHA = c.Hash
					st.BranchNameInput.Set("")
					st.OpenSheet(SheetCreateBranchAt, state.Target)
				})
				commitActionChip(p, "Checkout", writeDisabled, func() {
					hooks.selection()
					plan := app.PlanCommitCheckout(state.Branches, state.Target.Branch, *c)
					if len(plan.Candidates) == 0 && plan.CurrentBranch != "" {
						st.LocalToast.Set(fmt.Sprintf("Already on '%s'", plan.CurrentBranch))
						return
					}
					st.SheetCommitSHA = c.Hash
					st.SheetCommitOp = "checkout"
					st.SheetCommitBranches = plan.Candidates
					if len(plan.Candidates) > 0 {
						st.SheetCheckoutChoice.Set(branchSwitchRef(plan.Candidates[0]))
					} else {
						st.SheetCheckoutChoice.Set("")
					}
					st.OpenSheet(SheetCommitOpConfirm, state.Target)
				})
				commitActionChip(p, "Cherry-Pick", writeDisabled, func() {
					hooks.selection()
					st.SheetCommitSHA = c.Hash
					st.SheetCommitOp = "cherry-pick"
					st.SheetCommitBranches = nil
					if act.CheckConflicts != nil {
						act.CheckConflicts(state.Target, model.ConflictCheckRequest{
							Kind:       model.ConflictCheckCherryPick,
							CommitHash: c.Hash,
						})
					}
					st.OpenSheet(SheetCommitOpConfirm, state.Target)
				})
				commitActionChip(p, "Revert", writeDisabled, func() {
					hooks.selection()
					st.SheetCommitSHA = c.Hash
					st.SheetCommitOp = "revert"
					st.SheetCommitBranches = nil
					if act.CheckConflicts != nil {
						act.CheckConflicts(state.Target, model.ConflictCheckRequest{
							Kind:       model.ConflictCheckRevert,
							CommitHash: c.Hash,
						})
					}
					st.OpenSheet(SheetCommitOpConfirm, state.Target)
				})
			})
		})

		sectionBar(p, "Files in commit", len(state.CommitFiles), nil)
		if len(state.CommitFiles) == 0 {
			emptyState(p, icFile, "No files changed in this commit", "")
			return
		}
		for _, f := range state.CommitFiles {
			file := f
			base, dir := FileBaseAndDir(file.Path)
			ui.ButtonBase().Label("View committed file "+file.Path).OnClick(func() {
				hooks.selection()
				if act.ShowFile != nil {
					next := mobile.File{Path: file.Path, Commit: c.Hash}
					act.ShowFile(state.Target, next, fileOptionsForTarget(st, state.File, next, state.Options))
				}
			}).Style(
				s.Width(s.Fill), s.MinHeight(56), s.Padding(6, 14), s.Gap(10),
				s.Align(s.Center), s.Background(p.BgPane),
				s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				stChar := file.Status
				if len(stChar) > 1 {
					stChar = stChar[:1]
				}
				if stChar == "" {
					stChar = "M"
				}
				ui.Text(stChar).Style(
					s.Width(14), s.Font(theme.FontMono), s.FontSize(12), s.FontWeight(s.Bold),
					s.TextColor(statusTypeColor(p, stChar)), s.NoShrink(true),
				)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(base).Style(
						s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary),
						s.SingleLine(true), s.Ellipsis("…"),
					)
					ui.Text(dir).Style(
						s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted),
						s.SingleLine(true), s.Ellipsis("…"),
					)
				})
				inlineDiffStats(p, file.Additions, file.Deletions, file.IsBinary, false)
				icRightChevron.at(13, p.TextMuted)
			})
		}
	})
}

func commitActionChip(p theme.Palette, label string, disabled bool, onClick func()) {
	ui.ButtonBase().Label(label).Disabled(disabled).OnClick(onClick).Style(
		s.MinHeight(34), s.Padding(0, 10), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
		s.Background(p.BgControl), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
		s.Disabled(s.Opacity(0.38)), s.NoShrink(true),
	).Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true))
	})
}

func mobileGraphMetrics(graph []model.CommitItem, unfolded bool) (graphW, pitch float32) {
	maxLanes := 1
	for _, item := range graph {
		if item.Graph != nil && item.Graph.ActiveLanes > maxLanes {
			maxLanes = item.Graph.ActiveLanes
		}
	}
	graphW = min(float32(64), max(float32(30), float32(maxLanes)*12+12))
	if unfolded {
		graphW = min(graphW, 42)
	}
	pitch = float32(12)
	if maxLanes > 1 {
		pitch = min(pitch, max(6, (graphW-16)/float32(maxLanes-1)))
	}
	return graphW, pitch
}

func paintMobileCommitGraph(painter *ui.Painter, r ui.Rect, row *model.CommitGraphRow, pitch float32, bg s.Color, colors [8]s.Color) {
	if row == nil {
		cx, mid := r.X+8, r.Y+r.H/2
		col := colors[0]
		painter.Line(cx, r.Y, cx, r.Y+r.H, 1.75, col)
		painter.Fill(ui.Rect{X: cx - 5, Y: mid - 5, W: 10, H: 10}, bg, 5)
		painter.Fill(ui.Rect{X: cx - 3.5, Y: mid - 3.5, W: 7, H: 7}, col, 3.5)
		return
	}
	if pitch <= 0 {
		pitch = 12
	}
	x := func(lane int) float32 { return r.X + 8 + float32(lane)*pitch }
	mid := r.Y + r.H/2

	painter.Clip(r, 0, func() {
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
	})
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
