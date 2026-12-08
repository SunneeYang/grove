package views

import (
	"maps"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type SplitState struct {
	WorkspaceWidth, RepoNavWidth               *ui.Signal[float32]
	Col1Visible, Col2Visible                   *ui.Signal[bool]
	focusTarget                                *ui.Signal[searchFocus]
	ChangesWidth                               *ui.Signal[float32]
	HistoryTopPct                              *ui.Signal[float32]
	CommitFilesWidth                           *ui.Signal[float32]
	settingsOpen                               *ui.Signal[bool]
	settingsTab                                *ui.Signal[SettingsTab]
	workspaceScroll, refsScroll, historyScroll listScroll
	refQuery                                   *ui.Signal[string]
	refSections                                *ui.Signal[map[string]bool]
	allTags                                    *ui.Signal[bool]
}

type SplitLayout struct {
	WorkspaceWidth, RepoNavWidth, ChangesWidth, CommitFilesWidth, HistoryTopPct float32
	ShowWorkspaceTree, ShowRepoNav                                              bool
}

func NewSplitState() *SplitState {
	return NewSplitStateFor(config.Default().UI)
}

func NewSplitStateFor(cfg config.UIConfig) *SplitState {
	return &SplitState{
		WorkspaceWidth:   ui.NewSignal(clampSplit(cfg.WorkspaceWidth, theme.WorkspaceMinWidth, theme.WorkspaceMaxWidth)),
		RepoNavWidth:     ui.NewSignal(clampSplit(cfg.RepoNavWidth, theme.RepoNavMinWidth, theme.RepoNavMaxWidth)),
		ChangesWidth:     ui.NewSignal(clampSplit(cfg.ChangesWidth, theme.ChangesMinWidth, theme.ChangesMaxWidth)),
		HistoryTopPct:    ui.NewSignal(clampSplit(cfg.HistoryTopPct, theme.HistoryTopMinPct, theme.HistoryTopMaxPct)),
		CommitFilesWidth: ui.NewSignal(clampSplit(cfg.CommitFilesWidth, theme.HistoryFilesMinWidth, theme.HistoryFilesMaxWidth)),
		Col1Visible:      ui.NewSignal(cfg.ShowWorkspaceTree),
		Col2Visible:      ui.NewSignal(cfg.ShowRepoNav),
		focusTarget:      ui.NewSignal(searchFocus{}),
		settingsOpen:     ui.NewSignal(false),
		settingsTab:      ui.NewSignal(SettingsAppearance),
		refQuery:         ui.NewSignal(""),
		refSections:      ui.NewSignalFunc(map[string]bool{}, maps.Equal),
		allTags:          ui.NewSignal(false),
	}
}

func clampSplit(value, lower, upper float32) float32 {
	if value >= lower {
		return min(value, upper)
	}
	return lower
}

var paneStyle = []s.Attr{s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0)}

// Root mounts a fixed workspace snapshot.
func Root(vm ViewModel, act Actions, splits ...*SplitState) ui.Element {
	var layout *SplitState
	if len(splits) > 0 {
		layout = splits[0]
	}
	return root(func() *ViewModel { return &vm }, act, layout)
}

// LiveRoot keeps split handles mounted while the contents of their panes update.
func LiveRoot(vm *ui.Signal[*ViewModel], act Actions, splits *SplitState) ui.Element {
	return root(vm.Get, act, splits)
}

func root(read func() *ViewModel, act Actions, splits *SplitState) ui.Element {
	if splits == nil {
		splits = NewSplitState()
	}
	p := ui.NewMemo(func() theme.Palette {
		vm := read()
		return theme.ForAppearanceAndScale(vm.DarkMode, vm.UIFontSize, vm.MonoFontSize)
	})
	palette := p.Get
	return ui.Themed(func() *ui.Theme { return palette().UITheme() }).
		Style(append(paneStyle, s.Background(func() s.Color { return palette().BgCanvas }), s.Overflow(s.Clip))...).
		Children(func() {
			if act.UpdateLayout != nil {
				ui.Watch(func() SplitLayout {
					return SplitLayout{
						WorkspaceWidth: splits.WorkspaceWidth.Get(), RepoNavWidth: splits.RepoNavWidth.Get(),
						ChangesWidth: splits.ChangesWidth.Get(), CommitFilesWidth: splits.CommitFilesWidth.Get(),
						HistoryTopPct:     splits.HistoryTopPct.Get(),
						ShowWorkspaceTree: splits.Col1Visible.Get(), ShowRepoNav: splits.Col2Visible.Get(),
					}
				}, func(layout, _ SplitLayout) {
					// The history divider has DIP minimums, so also cap its saved percentage.
					pct := clampSplit(layout.HistoryTopPct, theme.HistoryTopMinPct, theme.HistoryTopMaxPct)
					if pct != layout.HistoryTopPct {
						splits.HistoryTopPct.Set(pct)
						return
					}
					act.UpdateLayout(layout)
				})
			}
			ui.Watch(func() string { return read().SelectedWorktreePath }, func(path, previous string) {
				if path != previous {
					splits.refQuery.Set("")
					splits.refSections.Set(map[string]bool{})
					splits.allTags.Set(false)
				}
			})
			ui.Column().Style(paneStyle...).Children(func() {
				ui.Dynamic(func() {
					Toolbar(palette(), *read(), act, splits)
					HairlineH(palette())
				})
				ui.DynamicOn(splits.visibleColumns, func(visible [2]bool) {
					focused := splits.focusTarget.Peek()
					stage := func() { mainWorkspace(read, palette, act, splits, visible) }
					right := stage
					minimum := theme.MainStageMinWidth
					if visible[1] {
						right = func() {
							ui.Split(splits.RepoNavWidth, func() { repoExplorer(read, palette, act, splits, visible) }, stage).
								Limits(ui.SplitLimits{FirstMin: theme.RepoNavMinWidth, FirstMax: theme.RepoNavMaxWidth, SecondMin: theme.MainStageMinWidth}).
								Reset(theme.RepoNavWidth).Style(paneStyle...)
						}
						minimum += theme.RepoNavMinWidth + 1
					}
					if visible[0] {
						ui.Split(splits.WorkspaceWidth, func() { workspaceSidebar(read, palette, act, splits, visible) }, right).
							Limits(ui.SplitLimits{FirstMin: theme.WorkspaceMinWidth, FirstMax: theme.WorkspaceMaxWidth, SecondMin: minimum}).
							Reset(theme.WorkspaceWidth).Style(paneStyle...)
					} else {
						right()
					}
					if focused.field == focusCommits || focused.field == focusRefs && visible[1] || focused.field == focusWorkspace && visible[0] {
						splits.focusTarget.Set(searchFocus{focused.field, visible})
					}
				})
			})
			ui.DynamicOn(func() uint64 {
				if d := read().ActionDialog; d != nil {
					return d.ID
				}
				return 0
			}, func(id uint64) {
				if id != 0 {
					actionModal(read, palette, act)
				}
			})
			ui.Show(func() bool { return read().LFSModalOpen }, func() { lfsModal(read, palette, act) })
			settingsModal(read, palette, act, splits)
			ui.Dynamic(func() {
				vm, p := *read(), palette()
				if vm.HealthModalOpen {
					HealthModal(p, vm, act)
				}
				if vm.WorktreeModalOpen {
					WorktreeModal(p, vm, act)
				}
				if vm.DiscardConfirmPath != "" {
					DiscardConfirmModal(p, vm, act)
				}
				if vm.Toast != nil {
					ToastOverlay(p, vm.Toast, act.DismissToast)
				}
			})
		})
}

func mainWorkspace(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, visible [2]bool) {
	ui.Column().Style(paneStyle...).Children(func() {
		ui.Dynamic(func() {
			if vm := read(); vm.OperationState.InProgress {
				ConflictBanner(palette(), *vm, act)
			}
		})
		diffView := func() { liveDiffView(read, palette, act) }
		ui.DynamicOn(func() string {
			vm := read()
			if vm.SelectedStash != nil {
				return "stash"
			}
			if vm.MiddleTab == TabHistory {
				return "history"
			}
			return "changes"
		}, func(stage string) {
			switch stage {
			case "stash":
				stashPreview(read, palette, act, splits, diffView)
			case "history":
				historyHeader(read, palette, act, splits, visible)
				ui.SplitVerticalPercent(splits.HistoryTopPct, func() {
					HistoryGraph(read, palette, act, &splits.historyScroll)
				}, func() {
					ui.DynamicOn(func() bool { return read().CompareCommitHash != "" }, func(compare bool) {
						if compare {
							compareInspector(read, palette, act, splits, diffView)
						} else {
							commitInspector(read, palette, act, splits, diffView)
						}
					})
				}).Limits(ui.SplitLimits{FirstMin: theme.HistoryMinHeight, SecondMin: theme.HistoryBottomMinHeight}).
					Reset(theme.HistoryTopDefaultPct).Style(paneStyle...)
			default:
				ui.Split(splits.ChangesWidth, func() {
					ChangesPane(read, palette, act)
				}, diffView).Limits(ui.SplitLimits{
					FirstMin: theme.ChangesMinWidth, FirstMax: theme.ChangesMaxWidth, SecondMin: theme.DiffMinWidth,
				}).Reset(theme.ChangesDefaultWidth).Style(paneStyle...)
			}
		})
	})
}

func liveDiffView(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	type diffState struct {
		palette                            theme.Palette
		target, cleanBranch                string
		revision                           uint64
		diff                               *model.FileDiff
		repo, loading, split, stash, clean bool
		blocked, staged                    bool
		presence                           LFSPresence
		tab                                MiddleTab
	}
	ui.DynamicOn(func() diffState {
		vm := read()
		key := diffState{
			palette: palette(), target: vm.SelectedWorktreePath, repo: vm.SelectedRepo != nil,
			loading: vm.DiffLoading, split: vm.SideBySide, stash: vm.SelectedStash != nil, tab: vm.MiddleTab,
		}
		if vm.CurrentDiff != nil {
			key.revision = vm.DiffRevision
			if key.revision == 0 {
				key.diff = vm.CurrentDiff
			}
			key.presence, key.staged, key.blocked = vm.LFSDiffLocalPresence, vm.SelectedFileStaged, actionsBlocked(vm)
		} else if key.repo && key.tab == TabChanges && !key.stash && len(vm.Changes) == 0 {
			key.clean = true
			key.cleanBranch = vm.SelectedRepo.Branch
			if vm.SelectedWorktree != nil && vm.SelectedWorktree.Branch != "" {
				key.cleanBranch = vm.SelectedWorktree.Branch
			}
		}
		return key
	}, func(key diffState) {
		DiffView(key.palette, *ui.Untrack(read), act)
	})
}

type listScroll struct {
	key        string
	visible    func() (int, int)
	start      int
	generation uint64
}

func rememberListScroll[T any, K comparable](list *ui.ListElement[T, K], state *listScroll, key string) {
	if state.key == key {
		if state.visible != nil {
			state.start, _ = state.visible()
		}
		if state.start > 0 {
			list.ScrollTo(state.start, s.Start)
		}
	}
	state.generation++
	generation := state.generation
	state.key, state.visible = key, list.Visible
	ui.OnCleanup(func() {
		if state.generation == generation {
			state.start, _ = list.Visible()
			state.visible = nil
		}
	})
}

func doubleClick(ev ui.PointerEvent) bool {
	return ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 && ev.Mods == 0
}
