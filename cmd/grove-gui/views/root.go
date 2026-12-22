package views

import (
	"maps"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

type SplitState struct {
	WorkspaceWidth, RepoNavWidth               *ui.Signal[float32]
	Col1Visible, Col2Visible                   *ui.Signal[bool]
	focusTarget                                *ui.Signal[searchFocus]
	ctx                                        *ui.Context
	ChangesWidth                               *ui.Signal[float32]
	ChangesUnstagedPct                         *ui.Signal[float32]
	HistoryTopPct                              *ui.Signal[float32]
	CommitFilesWidth                           *ui.Signal[float32]
	settingsOpen                               *ui.Signal[bool]
	settingsTab                                *ui.Signal[SettingsTab]
	saveSettings                               func()
	commandPalette                             *command.State
	workspaceScroll, refsScroll, historyScroll listScroll
	refQuery                                   *ui.Signal[string]
	refSections                                *ui.Signal[map[string]bool]
	allTags                                    *ui.Signal[bool]
	conflictConfirm                            *ui.Signal[*conflictConfirmDialog]
	conflictMode                               *ui.Signal[string] // "2way" or "summary"
	conflictActiveRegion                       *ui.Signal[int]
	conflictScrollRow                          *ui.Signal[int]
	conflictExpandedGaps                       *ui.Signal[map[int]bool]
	conflictStepRegion                         func(delta int)
	conflictOpKey                              string
	conflictStepGen                            uint64
	conflictOpFiles                            map[string]bool
}

type SplitLayout struct {
	WorkspaceWidth, RepoNavWidth, ChangesWidth, CommitFilesWidth, HistoryTopPct float32
	ChangesUnstagedPct                                                          float32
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
		settingsTab:      ui.NewSignal(SettingsHosts),
		commandPalette:   newCommandPaletteState(),
		refQuery:             ui.NewSignal(""),
		refSections:          ui.NewSignalFunc(map[string]bool{}, maps.Equal),
		allTags:              ui.NewSignal(false),
		conflictConfirm:      ui.NewSignal[*conflictConfirmDialog](nil),
		conflictMode:         ui.NewSignal("2way"),
		conflictActiveRegion: ui.NewSignal(0),
		conflictScrollRow:    ui.NewSignal(0),
		conflictExpandedGaps: ui.NewSignalFunc(map[int]bool{}, maps.Equal),

		ChangesUnstagedPct: ui.NewSignal(clampSplit(cfg.ChangesUnstagedPct, theme.ChangesUnstagedMinPct, theme.ChangesUnstagedMaxPct)),
	}
}

func clampSplit(value, lower, upper float32) float32 {
	if value >= lower {
		return min(value, upper)
	}
	return lower
}

var paneStyle = []s.Attr{s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0)}

func paneActive(fns ...func() bool) bool {
	if len(fns) > 0 && fns[0] != nil {
		return fns[0]()
	}
	return true
}

func selectionRail(inset float32, color func() s.Color) {
	ui.Box().HitTest(func(float32, float32, ui.Rect) bool { return false }).Style(
		s.Position(s.Absolute), s.Left(0), s.Top(inset), s.Bottom(inset),
		s.Width(2), s.Radius(min(inset, 1)), s.Background(color),
	)
}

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
	ctx := ui.Current()
	vibrant := ctx.Vibrancy()
	ctx.Root().Style(s.Dynamic(func() s.Attr {
		if vibrant.Get() {
			return s.Background(s.Transparent)
		}
		return s.Attr{}
	}))
	return ui.Themed(func() *ui.Theme { return palette().UITheme() }).
		Style(append(paneStyle, s.Background(func() s.Color {
			if vibrant.Get() {
				return s.Transparent
			}
			return palette().BgCanvas
		}), s.Overflow(s.Clip))...).
		Children(func() {
			ui.Watch(func() SplitLayout {
				return SplitLayout{
					WorkspaceWidth: splits.WorkspaceWidth.Get(), RepoNavWidth: splits.RepoNavWidth.Get(),
					ChangesWidth: splits.ChangesWidth.Get(), CommitFilesWidth: splits.CommitFilesWidth.Get(),
					HistoryTopPct: splits.HistoryTopPct.Get(), ChangesUnstagedPct: splits.ChangesUnstagedPct.Get(),
					ShowWorkspaceTree: splits.Col1Visible.Get(), ShowRepoNav: splits.Col2Visible.Get(),
				}
			}, func(layout, _ SplitLayout) {
				// The vertical dividers have DIP minimums, so also cap their saved percentages.
				history := clampSplit(layout.HistoryTopPct, theme.HistoryTopMinPct, theme.HistoryTopMaxPct)
				unstaged := clampSplit(layout.ChangesUnstagedPct, theme.ChangesUnstagedMinPct, theme.ChangesUnstagedMaxPct)
				if history != layout.HistoryTopPct || unstaged != layout.ChangesUnstagedPct {
					splits.HistoryTopPct.Set(history)
					splits.ChangesUnstagedPct.Set(unstaged)
					return
				}
				if act.UpdateLayout != nil {
					act.UpdateLayout(layout)
				}
			})
			ui.Watch(func() [2]string {
				vm := read()
				return [2]string{vm.ActiveHostID(), vm.SelectedWorktreePath}
			}, func(cur, previous [2]string) {
				if cur != previous {
					splits.refQuery.Set("")
					splits.refSections.Set(map[string]bool{})
					splits.allTags.Set(false)
					splits.conflictConfirm.Set(nil)
					splits.conflictOpKey = ""
					splits.conflictOpFiles = nil
				}
			})
			recordConflictOpFiles := func(vm *ViewModel) {
				if vm == nil || !vm.OperationState.InProgress {
					splits.conflictOpKey = ""
					splits.conflictOpFiles = nil
					return
				}
				key := vm.ActiveHostID() + "\x00" + vm.SelectedWorktreePath + "\x00" + string(vm.OperationState.Kind) + "\x00" + vm.OperationState.CurrentSHA
				if splits.conflictOpKey != key {
					splits.conflictOpKey = key
					splits.conflictOpFiles = make(map[string]bool)
				}
				for _, f := range vm.OperationState.ConflictFiles {
					splits.conflictOpFiles[f] = true
				}
				for _, ch := range vm.Changes {
					if vm.IsConflicted(ch) {
						splits.conflictOpFiles[ch.Path] = true
					}
				}
			}
			recordConflictOpFiles(ui.Untrack(read))
			type opTrackKey struct {
				hostID       string
				target       string
				kind         model.RepoOperationKind
				currentSHA   string
				inProgress   bool
				hasConflicts bool
				count        int
				changesRev   uint64
				changesLen   int
			}
			ui.Watch(func() opTrackKey {
				vm := read()
				return opTrackKey{
					hostID:       vm.ActiveHostID(),
					target:       vm.SelectedWorktreePath,
					kind:         vm.OperationState.Kind,
					currentSHA:   vm.OperationState.CurrentSHA,
					inProgress:   vm.OperationState.InProgress,
					hasConflicts: vm.OperationState.HasConflicts,
					count:        len(vm.OperationState.ConflictFiles),
					changesRev:   vm.ChangesRevision,
					changesLen:   len(vm.Changes),
				}
			}, func(_, _ opTrackKey) {
				recordConflictOpFiles(ui.Untrack(read))
			})
			ui.Column().Style(paneStyle...).Children(func() {
				windowSize := ui.Current().Size()
				appToolbar(read, palette, act, splits, func() float32 { return windowSize.Get().Width })
				ui.Column().Style(paneStyle...).Children(func() {
					ui.DynamicOn(splits.visibleColumns, func(visible [2]bool) {
						focused := splits.focusTarget.Peek()
						navMin := theme.RepoNavMinWidth
						minimum := theme.MainStageMinWidth
						if visible[1] {
							minimum += navMin + 1
						}
						workspaceWidth := func() float32 {
							return max(theme.WorkspaceMinWidth, min(splits.WorkspaceWidth.Get(), windowSize.Get().Width-minimum-1))
						}
						repoNavWidth := func() float32 {
							avail := windowSize.Get().Width
							if visible[0] {
								avail -= workspaceWidth() + 1
							}
							return max(navMin, min(splits.RepoNavWidth.Get(), avail-theme.MainStageMinWidth-1))
						}
						stage := func() { mainWorkspace(read, palette, act, splits, visible) }
						right := stage
						if visible[1] {
							right = func() {
								ui.Split(splits.RepoNavWidth, func() { repoExplorer(read, palette, act, splits, visible, repoNavWidth) }, stage).
									Limits(ui.SplitLimits{FirstMin: navMin, FirstMax: theme.RepoNavMaxWidth, SecondMin: theme.MainStageMinWidth}).
									Reset(theme.RepoNavWidth).Style(paneStyle...)
							}
						}
						if visible[0] {
							ui.Split(splits.WorkspaceWidth, func() { workspaceSidebar(read, palette, act, splits, visible, workspaceWidth) }, right).
								Limits(ui.SplitLimits{FirstMin: theme.WorkspaceMinWidth, FirstMax: theme.WorkspaceMaxWidth, SecondMin: minimum}).
								Reset(theme.WorkspaceWidth).Style(paneStyle...)
						} else {
							right()
						}
						if focused.field == focusCommits || focused.field == focusCommit || focused.field == focusRefs && visible[1] || focused.field == focusWorkspace && visible[0] {
							splits.focusTarget.Set(searchFocus{focused.field, visible})
						}
					})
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
			ui.DynamicOn(func() uint64 {
				if r := read().RecoveryDialog; r != nil && r.Open {
					return r.ID
				}
				return 0
			}, func(id uint64) {
				if id != 0 {
					recoveryModal(read, palette, act)
				}
			})
			conflictConfirmModal(read, palette, act, splits)
			ui.Show(func() bool { return read().LFSModalOpen }, func() { lfsModal(read, palette, act) })
			settingsModal(read, palette, act, splits)
			ui.Show(func() bool { return read().Update.ModalOpen }, func() { updateModal(read, palette, act) })
			commandPaletteModal(read, palette, act, splits)
			onboardingModal(read, palette, act)
			ui.Show(func() bool { return read().HealthModalOpen }, func() { healthModal(read, palette, act) })
			type worktreeModalKey struct {
				open       bool
				mode       string
				targetPath string
			}
			ui.DynamicOn(func() worktreeModalKey {
				vm := read()
				if !vm.WorktreeModalOpen {
					return worktreeModalKey{}
				}
				targetPath := ""
				if vm.WorktreeTarget != nil {
					targetPath = vm.WorktreeTarget.Path
				}
				return worktreeModalKey{open: true, mode: vm.WorktreeModalMode, targetPath: targetPath}
			}, func(key worktreeModalKey) {
				if key.open {
					worktreeModal(read, palette, act)
				}
			})
			type discardModalKey struct {
				open     bool
				label    string
				pathsKey string
			}
			ui.DynamicOn(func() discardModalKey {
				vm := read()
				if len(vm.DiscardConfirmPaths) == 0 {
					return discardModalKey{}
				}
				return discardModalKey{
					open:     true,
					label:    vm.DiscardConfirmLabel,
					pathsKey: strings.Join(vm.DiscardConfirmPaths, "\x00"),
				}
			}, func(key discardModalKey) {
				if key.open {
					discardConfirmModal(read, palette, act)
				}
			})
			ui.DynamicOn(func() uint64 {
				if p := read().AskPassPrompt; p != nil {
					return p.ID
				}
				return 0
			}, func(id uint64) {
				if id != 0 {
					askPassModal(read, palette, act)
				}
			})
			ui.DynamicOn(func() uint64 {
				vm := read()
				if vm.SettingsOpen {
					return 0
				}
				if m := vm.AddComputer; m != nil && m.Open {
					return m.ID
				}
				return 0
			}, func(id uint64) {
				if id != 0 {
					addComputerModal(read, palette, act)
				}
			})
			ui.DynamicOn(func() uint64 {
				if m := read().SSHConsent; m != nil {
					return m.ID
				}
				return 0
			}, func(id uint64) {
				if id != 0 {
					sshConsentModal(read, palette, act)
				}
			})
			notificationOverlays(read, palette, act)
		})
}

func mainWorkspace(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, visible [2]bool) {
	ui.Column().Style(append(paneStyle, s.Background(func() s.Color { return palette().BgCanvas }))...).Children(func() {
		type conflictBannerKey struct {
			palette        theme.Palette
			show           bool
			inProgress     bool
			kind           model.RepoOperationKind
			hasConflicts   bool
			conflictCount  int
			rebaseStep     int
			rebaseTotal    int
			currentSHA     string
			currentSubject string
			ontoSHA        string
			headName       string
			middleTab      MiddleTab
			hasStash       bool
		}
		ui.DynamicOn(func() conflictBannerKey {
			vm := read()
			if !vm.OperationState.InProgress && !vm.OperationState.HasConflicts {
				return conflictBannerKey{}
			}
			return conflictBannerKey{
				palette:        palette(),
				show:           true,
				inProgress:     vm.OperationState.InProgress,
				kind:           vm.OperationState.Kind,
				hasConflicts:   vm.OperationState.HasConflicts,
				conflictCount:  operationConflictCount(*vm),
				rebaseStep:     vm.RebaseStep,
				rebaseTotal:    vm.RebaseTotal,
				currentSHA:     vm.OperationState.CurrentSHA,
				currentSubject: vm.OperationState.CurrentSubject,
				ontoSHA:        vm.OperationState.OntoSHA,
				headName:       vm.OperationState.HeadName,
				middleTab:      vm.MiddleTab,
				hasStash:       vm.SelectedStash != nil,
			}
		}, func(key conflictBannerKey) {
			if key.show {
				ConflictBannerLive(key.palette, read, act, splits)
			}
		})
		worktreeFeedbackStrip(read, palette, act)
		diffView := func() { liveDiffView(read, palette, act, splits) }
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
					ChangesPane(read, palette, act, splits)
				}, func() {
					ui.Column().Style(paneStyle...).Children(func() {
						diffView()
						ui.Show(func() bool { return read().SelectedWorktreePath != "" }, func() {
							ui.Dynamic(func() { HairlineH(palette()) })
							commitDock(read, palette, act, splits, visible)
						})
					})
				}).Limits(ui.SplitLimits{
					FirstMin: theme.ChangesMinWidth, FirstMax: theme.ChangesMaxWidth, SecondMin: theme.DiffMinWidth,
				}).Reset(theme.ChangesDefaultWidth).Style(paneStyle...)
			}
		})
	})
}

func liveDiffView(read func() *ViewModel, palette func() theme.Palette, act Actions, splits ...*SplitState) {
	var splitState *SplitState
	if len(splits) > 0 {
		splitState = splits[0]
	}
	tableSheet := ui.NewSignal("")
	tableRaw := ui.NewSignal(0)
	gaps := ui.NewSignalFunc(map[int]gapExpansion{}, nil)
	diffCtx := ui.NewSignal(diffContextState{Lines: defaultDiffContext})
	var gapRevision uint64
	var gapDiff *model.FileDiff
	type selection struct {
		target, path, commit, compare, stash string
		staged                               bool
	}
	ui.Watch(func() selection {
		vm := read()
		key := selection{target: vm.SelectedWorktreePath, path: vm.SelectedFilePath, commit: vm.SelectedCommitHash,
			compare: vm.CompareCommitHash, staged: vm.SelectedFileStaged}
		if vm.SelectedStash != nil {
			key.stash = vm.SelectedStash.Ref
		}
		return key
	}, func(_, _ selection) {
		tableSheet.Set("")
		tableRaw.Set(0)
		if splitState != nil {
			splitState.conflictActiveRegion.Set(0)
			splitState.conflictScrollRow.Set(0)
			splitState.conflictExpandedGaps.Set(map[int]bool{})
		}
	})
	type diffState struct {
		palette                     theme.Palette
		target, cleanBranch, editor string
		ignoreWhitespace            bool
		showInvisibles, wordWrap    bool
		revision                    uint64
		diff                        *model.FileDiff
		repo, loading, stash, clean bool
		staged, conflicted          bool
		presence                    LFSPresence
		tab                         MiddleTab
	}
	ui.DynamicOn(func() diffState {
		vm := read()
		key := diffState{
			palette: palette(), target: vm.SelectedWorktreePath, editor: vm.externalApps().Editor,
			ignoreWhitespace: vm.IgnoreWhitespace, showInvisibles: vm.ShowInvisibles, wordWrap: vm.WordWrap,
			repo: vm.SelectedRepo != nil, loading: vm.DiffLoading, stash: vm.SelectedStash != nil, tab: vm.MiddleTab,
		}
		if vm.CurrentDiff != nil {
			key.revision = vm.DiffRevision
			if key.revision == 0 {
				key.diff = vm.CurrentDiff
			}
			key.presence, key.staged = vm.LFSDiffLocalPresence, vm.SelectedFileStaged
			key.conflicted = isConflictedDiff(*vm, vm.CurrentDiff)
		} else if key.repo && key.tab == TabChanges && !key.stash && len(vm.Changes) == 0 {
			key.clean = true
			key.cleanBranch = vm.SelectedRepo.Branch
			if vm.SelectedWorktree != nil && vm.SelectedWorktree.Branch != "" {
				key.cleanBranch = vm.SelectedWorktree.Branch
			}
		}
		return key
	}, func(key diffState) {
		if key.revision != gapRevision || key.diff != gapDiff {
			gapRevision, gapDiff = key.revision, key.diff
			gaps.Set(map[int]gapExpansion{})
		}
		diffView(key.palette, *ui.Untrack(read), act, read, tableSheet, tableRaw, gaps, diffCtx, splitState)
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
