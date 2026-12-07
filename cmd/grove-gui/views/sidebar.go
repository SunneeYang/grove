package views

import (
	"fmt"
	"path/filepath"

	"grove/cmd/grove-gui/theme"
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
)

type sidebarNode struct {
	key      string
	kind     sidebarNodeKind
	group    GroupSection
	repo     model.RepoSummary
	worktree model.WorktreeInfo
	isLastWT bool
}

// Sidebar keeps both scroll panes and their divider independent of snapshots.
func Sidebar(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState) {
	ui.Column().Style(append(paneStyle, s.Background(func() s.Color { return palette().BgSidebar }), s.Overflow(s.Clip))...).Children(func() {
		ui.DynamicOn(splits.SidebarExplorerCollapsed.Get, func(collapsed bool) {
			toggle := func() { splits.SidebarExplorerCollapsed.Set(!collapsed) }
			if collapsed {
				workspaceSidebar(read, palette, act)
				ui.Dynamic(func() {
					p := palette()
					HairlineH(p)
					explorerHeader(p, read(), false, toggle)
				})
				return
			}
			ui.SplitVerticalPercent(splits.SidebarReposPct, func() {
				workspaceSidebar(read, palette, act)
			}, func() {
				repoExplorer(read, palette, act, toggle)
			}).Limits(ui.SplitLimits{FirstMin: 140, SecondMin: 180}).Reset(theme.SidebarReposDefaultPct).Style(paneStyle...)
		})
	})
}

func workspaceSidebar(read func() *ViewModel, palette func() theme.Palette, act Actions) ui.Element {
	searchSig := ui.NewSignal(ui.Untrack(read).SearchQuery)
	ui.Watch(func() string { return read().SearchQuery }, func(query, _ string) { searchSig.Set(query) })
	nodes := ui.NewMemoFunc(func() []sidebarNode { return flattenSidebar(*read()) }, nil)

	return ui.Column().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.MinWidth(0),
			s.MinHeight(0),
			s.Grow(1),
			s.NoShrink(true),
			s.Background(func() s.Color { return palette().BgSidebar }),
			s.Overflow(s.Clip),
		).
		Children(func() {
			// Top search, filter chips, and quick batch action strip.
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(8, 8, 6, 8),
				s.Gap(6),
				s.NoShrink(true),
			).Children(func() {
				sf := ui.SearchField(searchSig).
					Placeholder("Filter repos, branches…").
					OnChange(func() {
						if act.SetSearch != nil {
							act.SetSearch(searchSig.Get())
						}
					})
				sf.Label("Filter repositories").Style(
					s.Width(s.Fill),
					s.Height(func() s.Length { return s.Px(palette().SearchHeight + 2) }),
					s.Padding(0, 26, 0, 28),
					s.FontSize(func() float32 { return palette().FontBodySm }),
					s.Background(func() s.Color { return palette().BgInput }),
					s.Radius(theme.RadiusMd),
				)

				ui.Dynamic(func() {
					vm, p := *read(), palette()
					ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Wrap(true)).Children(func() {
						FilterChip(p, "All", vm.Filter == FilterAll, vm.TotalRepos, func() {
							if act.SetFilter != nil {
								act.SetFilter(FilterAll)
							}
						})
						FilterChip(p, "Dirty", vm.Filter == FilterDirty, vm.DirtyRepos, func() {
							if act.SetFilter != nil {
								act.SetFilter(FilterDirty)
							}
						})
						FilterChip(p, "WT", vm.Filter == FilterMultiWT, -1, func() {
							if act.SetFilter != nil {
								act.SetFilter(FilterMultiWT)
							}
						}).Tooltip("Worktrees")
						FilterChip(p, "Health", vm.Filter == FilterHealth, vm.WarnRepos, func() {
							if act.SetFilter != nil {
								act.SetFilter(FilterHealth)
							}
						})
					})

					batchDisabled := vm.BatchRunning || vm.BusyMessage != "" || vm.TotalRepos == 0
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
						ActionButton(p, "Fetch All", BtnSecondary, batchDisabled, func() {
							if act.BatchFetch != nil {
								act.BatchFetch("")
							}
						}).Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
						ActionButton(p, "Pull FF", BtnSecondary, batchDisabled, func() {
							if act.BatchPullFF != nil {
								act.BatchPullFF("")
							}
						}).Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
					})

					if vm.BatchRunning {
						sidebarBatchProgress(p, vm.BatchProgress)
					}
				})
			})

			ui.Dynamic(func() { HairlineH(palette()) })
			ui.DynamicOn(func() bool { return len(nodes.Get()) != 0 }, func(hasRepos bool) {
				if !hasRepos {
					ui.Dynamic(func() { sidebarEmpty(palette(), *read(), act) })
					return
				}
				list := ui.List(nodes, func(n sidebarNode) string { return n.key }, func(n sidebarNode, _ ui.ListRow) {
					ui.Dynamic(func() {
						vm, p := *read(), palette()
						switch n.kind {
						case sidebarGroup:
							sidebarGroupRow(p, vm, n.group, act)
						case sidebarRepo:
							sidebarRepoRow(p, vm, n.repo, act)
						case sidebarWorktree:
							sidebarWorktreeRow(p, vm, n.repo, n.worktree, n.isLastWT, act)
						case sidebarAddWorktree:
							sidebarAddWorktreeRow(p, vm, n.repo, act)
						}
					})
				}).EstimatedRowHeight(ui.Untrack(palette).RepoRowHeight).Overscan(12).
					Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(4, 0, 8, 0))
				ui.Watch(func() float32 { return palette().RepoRowHeight }, func(h, _ float32) { list.EstimatedRowHeight(h) })
			})
		})
}

func flattenSidebar(vm ViewModel) []sidebarNode {
	var nodes []sidebarNode
	for _, g := range vm.Groups {
		nodes = append(nodes, sidebarNode{
			key:   "g:" + g.Name,
			kind:  sidebarGroup,
			group: g,
		})
		if vm.CollapsedGroups[g.Name] {
			continue
		}
		for _, repo := range g.Repos {
			nodes = append(nodes, sidebarNode{
				key:  "r:" + repo.Path,
				kind: sidebarRepo,
				repo: repo,
			})
			if vm.ExpandedRepos[repo.Path] {
				for i, wt := range repo.Worktrees {
					nodes = append(nodes, sidebarNode{
						key:      "w:" + repo.Path + ":" + wt.Path,
						kind:     sidebarWorktree,
						repo:     repo,
						worktree: wt,
						isLastWT: false, // Add-worktree row terminates the graft rail.
					})
					_ = i
				}
				nodes = append(nodes, sidebarNode{
					key:      "addwt:" + repo.Path,
					kind:     sidebarAddWorktree,
					repo:     repo,
					isLastWT: true,
				})
			}
		}
	}
	return nodes
}

func sidebarBatchProgress(p theme.Palette, prog *model.BatchProgress) {
	pct := float64(-1)
	label := "Running batch…"
	if prog != nil && prog.Total > 0 {
		pct = float64(prog.Completed) / float64(prog.Total)
		label = fmt.Sprintf("%s %d/%d", prog.Operation, prog.Completed, prog.Total)
		if prog.Item.RepoName != "" {
			label += " · " + prog.Item.RepoName
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
		ui.ProgressBar(pct).Style(s.Width(s.Fill), s.Height(3), s.TextColor(p.Accent), s.Background(p.BorderHairline))
		ui.Text(label).Style(
			s.Font(theme.FontMono),
			s.FontSize(p.FontCaption),
			s.FontFeatures("tnum"),
			s.TextColor(p.TextMuted),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)
	})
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

func sidebarGroupRow(p theme.Palette, vm ViewModel, group GroupSection, act Actions) {
	expanded := !vm.CollapsedGroups[group.Name]
	name := group.Name
	SectionHeader(p, name, len(group.Repos), expanded, func() {
		if act.ToggleGroup != nil {
			act.ToggleGroup(name)
		}
	}, func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
			if group.DirtyCount > 0 {
				Badge(p, fmt.Sprintf("%d dirty", group.DirtyCount), p.Modified, p.Modified.Alpha(0.14))
			}
			MiniAction(p, "Fetch", "Fetch group "+name, false, func() {
				if act.BatchFetch != nil {
					act.BatchFetch(name)
				}
			})
		})
	}).Style(s.MarginTop(4))
}

func sidebarRepoRow(p theme.Palette, vm ViewModel, repo model.RepoSummary, act Actions) {
	selected := vm.SelectedRepoPath == repo.Path &&
		(vm.SelectedWorktreePath == "" || vm.SelectedWorktreePath == repo.Path)
	expanded := vm.ExpandedRepos[repo.Path]
	hasWorktrees := repo.WorktreeCount > 1 || len(repo.Worktrees) > 0

	bg := s.Transparent
	hoverBg := p.BgHover
	if selected {
		bg = p.BgSelected
		hoverBg = p.BgSelected
	}
	withRepo := func(action func()) func() {
		return func() {
			if act.SelectRepo != nil {
				act.SelectRepo(repo.Path)
			}
			safeCall(action)
		}
	}
	busy := vm.BusyMessage != "" || vm.SyncRunning
	pull := func(strategy model.PullStrategy) func() {
		return func() {
			if act.PullRepo != nil {
				act.PullRepo(repo.Path, strategy)
			}
		}
	}

	ui.Row().Style(
		s.Height(p.RepoRowHeight),
		s.Padding(0, 6, 0, 4),
		s.Margin(0, 4),
		s.Gap(4),
		s.Align(s.Center),
		s.Radius(theme.RadiusMd),
		s.Background(bg),
		s.Hover(s.Background(hoverBg)),
	).ContextMenu(func(m *ui.Menu) {
		m.Item("Fetch (--prune)").Disabled(busy).OnClick(func() {
			if act.FetchRepo != nil {
				act.FetchRepo(repo.Path)
			}
		})
		m.Item("Pull (Fast-Forward)").Disabled(busy).OnClick(pull(model.PullFFOnly))
		m.Item("Pull (Rebase)").Disabled(busy).OnClick(pull(model.PullRebase))
		m.Item("Branch Operations…").OnClick(withRepo(func() {
			if act.OpenBranchModal != nil {
				act.OpenBranchModal("switch")
			}
		}))
		m.Separator()
		m.Item("New Worktree…").OnClick(withRepo(act.OpenCreateWorktreeModal))
		m.Item("Inspect Health…").OnClick(withRepo(act.OpenHealthModal))
		m.Separator()
		m.Item("Open in Fork").OnClick(withRepo(func() {
			if act.OpenExternal != nil {
				act.OpenExternal(workspace.ToolGitGUI)
			}
		}))
		m.Item("Open in Cursor").OnClick(withRepo(func() {
			if act.OpenExternal != nil {
				act.OpenExternal(workspace.ToolEditor)
			}
		}))
	}).Children(func() {
		// Left 2px accent indicator when active.
		barCol := s.Transparent
		if selected {
			barCol = p.Accent
		}
		ui.Box().Style(
			s.Width(2),
			s.Height(16),
			s.Radius(1),
			s.Background(barCol),
			s.NoShrink(true),
		)

		// Worktree expand chevron (always reserves 16px so repo names align vertically).
		if hasWorktrees {
			chev := "▸"
			if expanded {
				chev = "▾"
			}
			repoPath := repo.Path
			MiniAction(p, chev, "Toggle worktrees", false, func() {
				if act.ToggleRepoExpand != nil {
					act.ToggleRepoExpand(repoPath)
				}
			})
		} else {
			ui.Box().Style(s.Width(18), s.Height(18), s.NoShrink(true))
		}

		// Clickable repo body.
		repoPath := repo.Path
		rowBtn := ui.ButtonBase().
			AccessSelected(selected).
			Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Height(s.Fill),
				s.Gap(5),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
			)
		if act.SelectRepo != nil {
			rowBtn = rowBtn.OnClick(func() { act.SelectRepo(repoPath) })
		}
		rowBtn.Children(func() {
			StatusDot(p, repo.HealthStatus)

			ui.Text(repo.Name).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.FontSize(p.FontBody),
				s.FontWeight(s.Medium),
				s.TextColor(p.TextPrimary),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)

			branch := repo.Branch
			branchCol := p.TextSecondary
			if repo.Detached || branch == "" {
				branch = shortDetached(repo.HeadSHA)
				branchCol = p.Modified
			}
			ui.Text(branch).Style(
				s.MinWidth(28),
				s.MaxWidth(56),
				s.Font(theme.FontMono),
				s.FontSize(p.FontCaption),
				s.TextColor(branchCol),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)

			// Right-aligned tabular telemetry strip.
			ui.Row().Style(s.Align(s.Center), s.Gap(3), s.NoShrink(true)).Children(func() {
				if repo.StagedCount > 0 {
					telemetryNum(p, fmt.Sprintf("S%d", repo.StagedCount), p.StagedBadge)
				}
				if repo.UnstagedCount > 0 {
					telemetryNum(p, fmt.Sprintf("U%d", repo.UnstagedCount), p.Modified)
				}
				if repo.UntrackedCount > 0 {
					telemetryNum(p, fmt.Sprintf("?%d", repo.UntrackedCount), p.Untracked)
				}
				if repo.Ahead > 0 {
					telemetryNum(p, fmt.Sprintf("↑%d", repo.Ahead), p.Ahead)
				}
				if kind := vm.RepoOperations[repo.Path]; kind != model.OpNone {
					Badge(p, string(kind), p.HealthWarn, p.HealthWarn.Alpha(0.14))
				}
				if repo.WorktreeCount > 1 {
					Badge(p, fmt.Sprintf("%dwt", repo.WorktreeCount), p.WorktreeBadge, p.WorktreeBadgeBg)
				}
			})
		})
		if repo.Behind > 0 {
			label := fmt.Sprintf("↓%d", repo.Behind)
			button := ui.ButtonBase().Disabled(busy).OnClick(pull(model.PullFFOnly)).
				Tooltip(fmt.Sprintf("%d commits behind · click to Pull --ff-only", repo.Behind)).
				Style(s.Height(max(18, p.SearchHeight-6)), s.Padding(0, 4), s.Radius(4), s.Align(s.Center),
					s.Background(p.BehindBg), s.Hover(s.Background(p.Behind.Alpha(0.20))),
					s.Cursor(s.CursorPointer), s.NoShrink(true))
			button.Children(func() { telemetryNum(p, label, p.Behind) })
		}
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

func sidebarWorktreeRow(p theme.Palette, vm ViewModel, repo model.RepoSummary, wt model.WorktreeInfo, isLast bool, act Actions) {
	selected := vm.SelectedRepoPath == repo.Path && vm.SelectedWorktreePath == wt.Path
	bg := s.Transparent
	hoverBg := p.BgHover
	if selected {
		bg = p.BgSelected
		hoverBg = p.BgSelected
	}

	label := wt.Branch
	if wt.IsDetached || label == "" {
		label = shortDetached(wt.HeadSHA)
		if label == "detached" {
			label = filepath.Base(wt.Path)
		}
	}

	ui.Row().
		Style(
			s.Height(p.WorktreeRowHeight),
			s.Padding(0, 8, 0, 30),
			s.Margin(0, 4),
			s.Gap(5),
			s.Align(s.Center),
			s.Radius(5),
			s.Background(bg),
			s.Hover(s.Background(hoverBg)),
		).
		Draw(func(painter *ui.Painter, r ui.Rect) {
			drawGraftRail(painter, r, p.BorderStrong, isLast)
		}).
		Children(func() {
			repoPath, wtPath := repo.Path, wt.Path
			textCol := p.TextSecondary
			if selected {
				textCol = p.TextPrimary
			} else if wt.IsPrunable {
				textCol = p.TextMuted
			}

			cursor := s.CursorPointer
			if wt.IsPrunable {
				cursor = s.CursorDefault
			}
			btn := ui.ButtonBase().
				Disabled(wt.IsPrunable).
				AccessSelected(selected).
				Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Height(s.Fill),
					s.Gap(5),
					s.Align(s.Center),
					s.Cursor(cursor),
				)
			if !wt.IsPrunable && act.SelectWorktree != nil {
				btn = btn.OnClick(func() { act.SelectWorktree(repoPath, wtPath) })
			}
			btn.Children(func() {
				ui.Text(label).Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Font(theme.FontMono),
					s.FontSize(p.FontCaption),
					s.TextColor(textCol),
					s.SingleLine(true),
					s.Ellipsis("…"),
				)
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

			if !wt.IsMain {
				wtCopy := wt
				MiniAction(p, "✕", "Remove worktree", true, func() {
					if vm.SelectedRepoPath != repoPath && act.SelectRepo != nil {
						act.SelectRepo(repoPath)
					}
					if act.OpenRemoveWorktreeModal != nil {
						act.OpenRemoveWorktreeModal(wtCopy)
					}
				})
			}
		})
}

func sidebarAddWorktreeRow(p theme.Palette, vm ViewModel, repo model.RepoSummary, act Actions) {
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
				if vm.SelectedRepoPath != repoPath && act.SelectRepo != nil {
					act.SelectRepo(repoPath)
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
