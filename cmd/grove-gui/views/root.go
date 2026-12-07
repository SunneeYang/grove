package views

import (
	"fmt"

	"grove/cmd/grove-gui/theme"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type SplitState struct {
	SidebarWidth             *ui.Signal[float32]
	SidebarReposPct          *ui.Signal[float32]
	SidebarExplorerCollapsed *ui.Signal[bool]
	ChangesWidth             *ui.Signal[float32]
	HistoryTopPct            *ui.Signal[float32]
	CommitFilesWidth         *ui.Signal[float32]
	DisplayPopoverOpen       *ui.Signal[bool]
}

func NewSplitState() *SplitState {
	return &SplitState{
		SidebarWidth:             ui.NewSignal(theme.SidebarWidth),
		SidebarReposPct:          ui.NewSignal(theme.SidebarReposDefaultPct),
		SidebarExplorerCollapsed: ui.NewSignal(false),
		ChangesWidth:             ui.NewSignal(theme.ChangesDefaultWidth),
		HistoryTopPct:            ui.NewSignal(theme.HistoryTopDefaultPct),
		CommitFilesWidth:         ui.NewSignal(theme.HistoryFilesDefaultWidth),
		DisplayPopoverOpen:       ui.NewSignal(false),
	}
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
			ui.Column().Style(paneStyle...).Children(func() {
				ui.Dynamic(func() {
					Toolbar(palette(), *read(), act, splits.DisplayPopoverOpen)
					HairlineH(palette())
				})
				ui.Split(splits.SidebarWidth, func() {
					Sidebar(read, palette, act, splits)
				}, func() {
					mainWorkspace(read, palette, act, splits)
				}).Limits(ui.SplitLimits{
					FirstMin: theme.SidebarMinWidth, FirstMax: theme.SidebarMaxWidth,
					SecondMin: theme.ChangesMinWidth + theme.DiffMinWidth + 1,
				}).Reset(theme.SidebarWidth).Style(paneStyle...)
			})
			ui.DynamicOn(func() bool { return read().BranchModalOpen }, func(open bool) {
				if open {
					BranchModal(palette, read, act)
				}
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

func mainWorkspace(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState) {
	ui.Column().Style(paneStyle...).Children(func() {
		ui.Dynamic(func() {
			if vm := read(); vm.OperationState.InProgress {
				ConflictBanner(palette(), *vm, act)
			}
		})
		modeBar := ui.Row().Style(
			s.Width(s.Fill), s.Height(func() s.Length { return s.Px(palette().SubHeaderHeight) }), s.Padding(0, 8), s.Gap(6), s.Align(s.Center), s.NoShrink(true),
			s.Background(func() s.Color { return palette().BgPane }),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(func() s.Color { return palette().BorderHairline }),
		)
		modeSize := modeBar.Size()
		separateFilters := func() bool {
			vm := read()
			return vm.MiddleTab == TabHistory && modeSize.Get().Width < 790 &&
				(vm.CommitFileFilter != "" || palette().UISize >= 15)
		}
		modeBar.Children(func() {
			ui.Dynamic(func() {
				vm, p := read(), palette()
				changes, history := "Local Changes", "All Commits"
				if modeSize.Get().Width < 720 {
					changes = "Changes"
				}
				if modeSize.Get().Width < 650 {
					history = "History"
				}
				if n := len(vm.Changes); n > 0 {
					changes = fmt.Sprintf("%s %d", changes, n)
				}
				SegmentedControl(p, []string{changes, "Branch", history}, int(vm.MiddleTab), false, func(idx int) {
					if act.SetMiddleTab != nil {
						act.SetMiddleTab(MiddleTab(idx))
					}
				})
			})
			ui.Spacer()
			ui.DynamicOn(func() bool { return read().MiddleTab == TabHistory && !separateFilters() }, func(visible bool) {
				if visible {
					historyFilters(read, palette, act, func() float32 { return modeSize.Get().Width })
				}
			})
		})
		ui.DynamicOn(separateFilters, func(separate bool) {
			if separate {
				ui.Row().Style(s.Width(s.Fill), s.Height(func() s.Length { return s.Px(palette().SearchHeight + 6) }),
					s.NoShrink(true), s.Align(s.Center), s.Padding(0, 8), s.Gap(6),
					s.Background(func() s.Color { return palette().BgPane }), s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(func() s.Color { return palette().BorderHairline })).Children(func() {
					historyFilters(read, palette, act, func() float32 { return modeSize.Get().Width })
				})
			}
		})

		diffView := func() { ui.Dynamic(func() { DiffView(palette(), *read(), act) }) }
		ui.DynamicOn(func() bool { return read().MiddleTab == TabHistory }, func(history bool) {
			if history {
				ui.SplitVerticalPercent(splits.HistoryTopPct, func() {
					HistoryGraph(read, palette, act)
				}, func() {
					ui.DynamicOn(func() bool { return read().SelectedStash != nil }, func(stashed bool) {
						if stashed {
							stashInspector(read, palette, act, splits, diffView)
						} else {
							commitInspector(read, palette, act, splits, diffView)
						}
					})
				}).Limits(ui.SplitLimits{FirstMin: theme.HistoryMinHeight, SecondMin: theme.HistoryBottomMinHeight}).
					Reset(theme.HistoryTopDefaultPct).Style(paneStyle...)
				return
			}
			ui.Split(splits.ChangesWidth, func() {
				ChangesPane(read, palette, act)
			}, diffView).Limits(ui.SplitLimits{
				FirstMin: theme.ChangesMinWidth, FirstMax: theme.ChangesMaxWidth, SecondMin: theme.DiffMinWidth,
			}).Reset(theme.ChangesDefaultWidth).Style(paneStyle...)
		})
	})
}
