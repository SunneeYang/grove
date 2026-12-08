package views

import (
	"fmt"
	"path/filepath"
	"reflect"
	"unicode/utf8"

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

func workspaceSidebar(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, visible [2]bool) ui.Element {
	searchSig, searchChanged := bindInputSignal(func() inputSnapshot {
		vm := read()
		return inputSnapshot{vm.SearchQuery, vm.InputEdits.RepoSearch}
	}, act.SetSearch)
	nodes := ui.NewMemoFunc(func() []sidebarNode { return flattenSidebar(*read()) }, func(a, b []sidebarNode) bool {
		return reflect.DeepEqual(a, b)
	})
	draggingGroup, dragOverGroup := ui.NewSignal(""), ui.NewSignal("")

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
					OnChange(searchChanged)
				sf.Label("Filter repositories").Tooltip("Filter repositories (⌘K)").FocusBind(splits.focusTarget, searchFocus{focusWorkspace, visible}).Style(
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
						}).Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Tooltip("Fetch All Repositories (⌥⇧⌘F)")
						ActionButton(p, "Pull FF", BtnSecondary, batchDisabled, func() {
							if act.BatchPullFF != nil {
								act.BatchPullFF("")
							}
						}).Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Tooltip(
							"Pull All Repositories (⌥⇧⌘P) · Fast-forward only to avoid leaving background repositories mid-rebase")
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
					switch n.kind {
					case sidebarRepo:
						sidebarRepoRow(palette, read, n.repo, act)
						return
					case sidebarGroup:
						sidebarGroupRow(palette, read, n.group, act, draggingGroup, dragOverGroup)
						return
					}
					type rowState struct {
						palette                        theme.Palette
						repoSelected, worktreeSelected bool
					}
					ui.DynamicOn(func() rowState {
						vm := read()
						repoSelected := vm.SelectedRepoPath == n.repo.Path
						return rowState{palette(), repoSelected, repoSelected && vm.SelectedWorktreePath == n.worktree.Path}
					}, func(key rowState) {
						vm, p := *ui.Untrack(read), key.palette
						switch n.kind {
						case sidebarWorktree:
							sidebarWorktreeRow(p, vm, n.repo, n.worktree, n.isLastWT, act)
						case sidebarAddWorktree:
							sidebarAddWorktreeRow(p, vm, n.repo, act)
						}
					})
				}).EstimatedRowHeight(ui.Untrack(palette).RepoRowHeight).Overscan(12).
					Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(4, 0, 8, 0))
				ui.Watch(func() float32 { return palette().RepoRowHeight }, func(h, _ float32) { list.EstimatedRowHeight(h) })
				rememberListScroll(list, &splits.workspaceScroll, ui.Untrack(read).SearchQuery)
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

type groupDragPayload struct{ Name string }

func sidebarGroupRow(palette func() theme.Palette, read func() *ViewModel, group GroupSection, act Actions, draggingGroup, dragOverGroup *ui.Signal[string]) {
	name := group.Name
	row := ui.Column().Style(s.Width(s.Fill), s.MarginTop(4))
	if act.ReorderGroup != nil {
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
			return headerState{palette(), !read().CollapsedGroups[name]}
		}, func(state headerState) {
			p := state.palette
			SectionHeader(p, name, len(group.Repos), state.expanded, func() {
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
			})
		})
		if act.ReorderGroup != nil {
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

func sidebarRepoRow(palette func() theme.Palette, read func() *ViewModel, repo model.RepoSummary, act Actions) {
	branch, branchTip := repo.Branch, repo.Branch
	detached := repo.Detached || branch == ""
	if detached {
		branch, branchTip = shortDetached(repo.HeadSHA), repo.HeadSHA
	}
	selected := func() bool {
		vm := read()
		return vm.SelectedRepoPath == repo.Path && (vm.SelectedWorktreePath == "" || vm.SelectedWorktreePath == repo.Path)
	}
	hasWorktrees := repo.WorktreeCount > 1 || len(repo.Worktrees) > 0

	hovered := ui.NewSignal(false)
	background := func() s.Color {
		p := palette()
		if selected() {
			return p.BgSelected
		}
		if hovered.Get() {
			return p.BgHover
		}
		return s.Transparent
	}
	withRepo := func(action func()) func() {
		return func() {
			if act.SelectRepo != nil {
				act.SelectRepo(repo.Path)
			}
			safeCall(action)
		}
	}
	busy := func() bool { vm := read(); return vm.BusyMessage != "" || vm.SyncRunning }
	pull := func(strategy model.PullStrategy) {
		if act.PullRepo != nil {
			act.PullRepo(repo.Path, strategy)
		}
	}

	ui.Row().Style(
		s.Width(s.Fill),
		s.Wrap(true),
		s.Padding(0, 6, 0, 4),
		s.Margin(0, 4),
		s.Gap(3),
		s.Align(s.Center),
		s.Radius(theme.RadiusMd),
		s.Background(background),
	).OnHover(hovered.Set).ContextMenu(func(m *ui.Menu) {
		m.Item("Fetch (--prune)").Disabled(busy()).OnClick(func() {
			if act.FetchRepo != nil {
				act.FetchRepo(repo.Path)
			}
		})
		m.Item("Pull (Fast-Forward)").Disabled(busy()).OnClick(func() { pull(model.PullFFOnly) })
		m.Item("Pull (Rebase)").Disabled(busy()).OnClick(func() { pull(model.PullRebase) })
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
		// Keep enough room for a typical branch before placing telemetry on this line.
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Center),
			s.Height(func() s.Length { return s.Px(palette().RepoRowHeight) }),
			s.Basis(func() s.Length {
				return s.Px(108 + float32(min(12, utf8.RuneCountInString(branch)))*palette().FontCaption*.65)
			})).Children(func() {
			// Left 2px accent indicator when active.
			ui.Box().Style(
				s.Width(2),
				s.Height(16),
				s.Radius(1),
				s.Background(func() s.Color {
					if selected() {
						return palette().Accent
					}
					return s.Transparent
				}),
				s.NoShrink(true),
			)

			// Worktree expand chevron (always reserves 16px so repo names align vertically).
			type disclosure struct {
				palette theme.Palette
				open    bool
			}
			ui.DynamicOn(func() disclosure { return disclosure{palette(), read().ExpandedRepos[repo.Path]} }, func(key disclosure) {
				if hasWorktrees {
					chev := "▸"
					if key.open {
						chev = "▾"
					}
					MiniAction(key.palette, chev, "Toggle worktrees", false, func() {
						if act.ToggleRepoExpand != nil {
							act.ToggleRepoExpand(repo.Path)
						}
					})
				} else {
					ui.Box().Style(s.Width(18), s.Height(18), s.NoShrink(true))
				}
			})

			// Clickable repo body.
			repoPath := repo.Path
			rowBtn := ui.ButtonBase().
				Label("Repository "+repo.Name).
				AccessSelected(selected).
				OnPointer(func(ev ui.PointerEvent) {
					if doubleClick(ev) && hasWorktrees && act.ToggleRepoExpand != nil {
						act.ToggleRepoExpand(repoPath)
					}
				}).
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
				ui.DynamicOn(palette, func(p theme.Palette) {
					StatusDot(p, repo.HealthStatus)

					ui.Text(repo.Name).Style(
						s.Grow(1),
						s.MinWidth(56),
						s.FontSize(p.FontBody),
						s.FontWeight(s.Medium),
						s.TextColor(p.TextPrimary),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)

					branchCol := p.TextSecondary
					if detached {
						branchCol = p.Modified
					}
					ui.Text(branch).Tooltip(branchTip).Style(
						s.MinWidth(32),
						s.MaxWidth(max(120, p.FontCaption*11)),
						s.Shrink(1),
						s.Font(theme.FontMono),
						s.FontSize(p.FontCaption),
						s.TextColor(branchCol),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
				})
			})
		})
		type telemetry struct {
			palette   theme.Palette
			operation model.RepoOperationKind
		}
		ui.DynamicOn(func() telemetry { return telemetry{palette(), read().RepoOperations[repo.Path]} }, func(key telemetry) {
			if repo.StagedCount == 0 && repo.UnstagedCount == 0 && repo.UntrackedCount == 0 &&
				repo.Ahead == 0 && repo.Behind == 0 && repo.WorktreeCount <= 1 && key.operation == model.OpNone {
				return
			}
			p := key.palette
			ui.Row().Style(s.MaxWidth(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(3)).Children(func() {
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
					Badge(p, fmt.Sprintf("%dwt", repo.WorktreeCount), p.WorktreeBadge, p.WorktreeBadgeBg)
				}
				if repo.Behind > 0 {
					label := fmt.Sprintf("↓%d", repo.Behind)
					button := ui.ButtonBase().Disabled(busy).OnClick(func() { pull(read().defaultPullStrategy()) }).
						Tooltip(func() string {
							return fmt.Sprintf("%d commits behind · click to Pull (%s)", repo.Behind, pullModeName(read().defaultPullStrategy()))
						}).
						Style(s.Height(max(18, p.SearchHeight-6)), s.Padding(0, 4), s.Radius(4), s.Align(s.Center),
							s.Background(p.BehindBg), s.Hover(s.Background(p.Behind.Alpha(0.20))),
							s.Cursor(s.CursorPointer), s.NoShrink(true))
					button.Children(func() { telemetryNum(p, label, p.Behind) })
				}
			})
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
