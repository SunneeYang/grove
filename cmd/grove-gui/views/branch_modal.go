package views

import (
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var branchActionModes = []struct{ id, label string }{
	{"switch", "Switch"}, {"ff", "Fast-Forward"}, {"merge", "Merge"}, {"rebase", "Rebase"},
}

func BranchModal(palette func() theme.Palette, read func() *ViewModel, act Actions) {
	size := ui.Current().Size()
	open := ui.NewSignal(true)
	query, scope, target := ui.NewSignal(""), ui.NewSignal(0), ui.NewSignal("")
	localOpen, remoteOpen := ui.NewSignal(true), ui.NewSignal(true)
	noFF := ui.NewSignal(ui.Untrack(func() bool { return read().BranchModalNoFF }))
	ui.Watch(open.Get, func(value, previous bool) {
		if previous && !value {
			safeCall(act.CloseBranchModal)
		}
	})
	ui.Watch(noFF.Get, func(value, _ bool) {
		if act.SetBranchModalNoFF != nil {
			act.SetBranchModalNoFF(value)
		}
	})
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(func() s.Color { return palette().Backdrop }), s.Padding(24))
		panel.Style(s.Width(540), s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(min(640, size.Get().Height-48)) }),
			s.Background(func() s.Color { return palette().BgElevated }),
			s.Radius(theme.RadiusModal), s.BorderWidth(1), s.BorderColor(func() s.Color { return palette().BorderStrong }),
			s.Shadow(modalShadow), s.Overflow(s.Clip))

		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			ui.Dynamic(func() {
				p, vm := palette(), read()
				ui.Row().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).
					Children(func() {
						title := "Branch Operations"
						if vm.SelectedRepo != nil {
							title += " — " + vm.SelectedRepo.Name
						}
						ui.Text(title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontModalTitle), s.FontWeight(s.Semibold),
							s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
						if current := checkedOutBranch(*vm); current != "" {
							Badge(p, current, p.Accent, p.AccentSubtle, s.MaxWidth(140), s.Ellipsis("…"))
						}
						MiniAction(p, "×", "Close branch operations", false, act.CloseBranchModal)
					})
				ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 6, 16), s.NoShrink(true)).Children(func() {
					mode := 0
					labels := make([]string, 0, len(branchActionModes))
					for i, candidate := range branchActionModes {
						labels = append(labels, candidate.label)
						if candidate.id == vm.BranchModalAction {
							mode = i
						}
					}
					SegmentedControl(p, labels, mode, true, func(i int) {
						if act.SetBranchModalAction != nil {
							act.SetBranchModalAction(branchActionModes[i].id)
						}
					})
				})
			})
			ui.Row().Style(s.Width(s.Fill), s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).
				Children(func() {
					ui.SearchField(query).Placeholder("Filter local & remote branches…").Label("Filter branches").
						Style(s.Grow(1), s.MinWidth(0), s.Height(func() s.Length { return s.Px(palette().SearchHeight + 2) }),
							s.Padding(0, 26, 0, 28), s.Radius(theme.RadiusMd),
							s.Background(func() s.Color { return palette().BgInput }))
					ui.Dynamic(func() {
						SegmentedControl(palette(), []string{"All", "Local", "Remote"}, scope.Get(), false, scope.Set)
					})
				})
			ui.Dynamic(func() {
				p, vm := palette(), read()
				HairlineH(p)
				if vm.BranchModalError != "" {
					ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(72), s.NoShrink(true),
						s.Padding(6, 16), s.Background(p.BannerWarnBg)).Children(func() {
						ui.Text(vm.BranchModalError).Style(s.FontSize(p.FontCaption), s.TextColor(p.BannerWarnText))
					})
				}
			})

			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(200), s.Padding(6, 8)).Children(func() {
				ui.Dynamic(func() {
					p, vm := palette(), read()
					if vm.BranchesLoading && len(vm.Branches) == 0 {
						ui.Text("Loading branches…").Style(s.Padding(8), s.TextColor(p.TextMuted))
						return
					}
					filter := strings.ToLower(strings.TrimSpace(query.Get()))
					var local, remote []model.BranchInfo
					for _, b := range vm.Branches {
						if filter != "" && !strings.Contains(strings.ToLower(b.Name+" "+b.LastCommit+" "+b.HeadSHA), filter) {
							continue
						}
						if b.IsRemote {
							remote = append(remote, b)
						} else {
							local = append(local, b)
						}
					}
					selected := target.Get()
					if scope.Get() != 2 {
						branchSection(p, *vm, act, "Local Branches", local, selected, target.Set, localOpen)
					}
					if scope.Get() != 1 {
						branchSection(p, *vm, act, "Remote Branches", remote, selected, target.Set, remoteOpen)
					}
				})
			})
			ui.Dynamic(func() {
				p, vm := palette(), read()
				var selected model.BranchInfo
				for _, b := range vm.Branches {
					if b.FullRef == target.Get() {
						selected = b
						break
					}
				}
				branchModalFooter(p, *vm, act, selected, noFF)
			})
		})
	})
}

func checkedOutBranch(vm ViewModel) string {
	if vm.SelectedWorktree != nil {
		if vm.SelectedWorktree.IsDetached {
			return ""
		}
		return vm.SelectedWorktree.Branch
	}
	if vm.SelectedRepo != nil && !vm.SelectedRepo.Detached {
		return vm.SelectedRepo.Branch
	}
	return ""
}

func branchSection(p theme.Palette, vm ViewModel, act Actions, label string, branches []model.BranchInfo, selected string, selectRef func(string), open *ui.Signal[bool]) {
	SectionHeader(p, label, len(branches), open.Get(), func() { open.Set(!open.Get()) })
	if !open.Get() {
		return
	}
	for _, b := range branches {
		held := branchWorktree(vm, b)
		bg, hover, indicator := s.Transparent, p.BgHover, s.Transparent
		if selected == b.FullRef {
			bg, hover, indicator = p.BgSelected, p.BgSelected, p.Accent
		}
		ui.Row().Style(s.Width(s.Fill), s.Height(max(30, p.SearchHeight)), s.Padding(0, 6, 0, 3), s.Radius(6),
			s.Gap(6), s.Align(s.Center), s.NoShrink(true), s.Background(bg), s.Hover(s.Background(hover))).
			Children(func() {
				ui.Box().Style(s.Width(2), s.Height(16), s.NoShrink(true), s.Background(indicator))
				ui.ButtonBase().AccessSelected(selected == b.FullRef).Tooltip(b.HeadSHA+" · "+b.LastCommit).
					OnClick(func() { selectRef(b.FullRef) }).
					Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer)).
					Children(func() {
						dot, weight, text := s.Transparent, s.Medium, p.TextPrimary
						if b.IsCurrent {
							dot, weight = p.Accent, s.Semibold
						}
						if b.IsRemote {
							text = p.TextSecondary
						}
						ui.Box().Style(s.Width(6), s.Height(6), s.NoShrink(true), s.Radius(3), s.Background(dot))
						ui.Text(b.Name).Style(s.MaxWidth(150), s.MinWidth(40), s.Font(theme.FontMono), s.FontSize(p.FontCaption),
							s.FontWeight(weight), s.TextColor(text), s.SingleLine(true), s.Ellipsis("…"))
						if b.IsCurrent {
							Badge(p, "Current", p.Accent, p.AccentSubtle)
						}
						telemetryNum(p, b.HeadSHA, p.TextMuted)
						ui.Text(b.LastCommit).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted),
							s.SingleLine(true), s.Ellipsis("…"))
						if b.Ahead > 0 {
							telemetryNum(p, fmt.Sprintf("↑%d", b.Ahead), p.Ahead)
						}
						if b.Behind > 0 {
							telemetryNum(p, fmt.Sprintf("↓%d", b.Behind), p.Behind)
						}
						if held != "" {
							Badge(p, "wt", p.WorktreeBadge, p.WorktreeBadgeBg).Tooltip("Checked out in " + held)
						}
					})
				action := vm.BranchModalAction
				ActionButton(p, branchActionLabel(action), BtnSecondary, branchActionDisabled(vm, b, held, action), func() {
					selectRef(b.FullRef)
					invokeBranchAction(act, action, b.FullRef, vm.BranchModalNoFF)
				}).Label(branchActionLabel(action) + " " + b.Name).Style(s.Height(max(22, p.SearchHeight-2)))
			})
	}
}

func branchModalFooter(p theme.Palette, vm ViewModel, act Actions, selected model.BranchInfo, noFF *ui.Signal[bool]) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(8), s.NoShrink(true), s.Background(p.BgPane),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			label := "Select a target branch"
			if selected.Name != "" {
				label = "Selected: " + selected.Name
			}
			ui.Text(label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
				s.SingleLine(true), s.Ellipsis("…"))
			if checkedOutDirty(vm) {
				ui.Text("Working tree has uncommitted changes").Style(s.FontSize(p.FontCaption), s.TextColor(p.HealthWarn))
			}
			if vm.BranchModalAction == "merge" {
				ui.Checkbox(noFF, "--no-ff")
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Justify(s.End)).Children(func() {
			held := branchWorktree(vm, selected)
			for _, mode := range branchActionModes {
				label, variant := mode.label, BtnSecondary
				if mode.id == vm.BranchModalAction {
					variant = BtnPrimary
				}
				ActionButton(p, label, variant, branchActionDisabled(vm, selected, held, mode.id), func() {
					if act.SetBranchModalAction != nil {
						act.SetBranchModalAction(mode.id)
					}
					invokeBranchAction(act, mode.id, selected.FullRef, noFF.Get())
				})
			}
		})
	})
}

func checkedOutDirty(vm ViewModel) bool {
	if vm.SelectedWorktree != nil && !vm.SelectedWorktree.IsMain {
		return vm.SelectedWorktree.IsDirty
	}
	r := vm.SelectedRepo
	return r != nil && r.StagedCount+r.UnstagedCount+r.UntrackedCount > 0
}

func branchWorktree(vm ViewModel, b model.BranchInfo) string {
	if vm.SelectedRepo == nil || b.IsRemote {
		return ""
	}
	for _, wt := range vm.SelectedRepo.Worktrees {
		if wt.Branch == b.Name && wt.Path != vm.SelectedWorktreePath && !wt.IsPrunable {
			return wt.Path
		}
	}
	return ""
}

func branchActionDisabled(vm ViewModel, b model.BranchInfo, held, action string) bool {
	return b.FullRef == "" || b.IsCurrent || vm.BusyMessage != "" || vm.SyncRunning ||
		vm.BranchesLoading || vm.OperationState.InProgress || (action == "switch" && held != "")
}

func branchActionLabel(action string) string {
	for _, mode := range branchActionModes {
		if mode.id == action {
			return mode.label
		}
	}
	return "Switch"
}

func invokeBranchAction(act Actions, action, ref string, noFF bool) {
	switch action {
	case "switch":
		if act.SwitchBranch != nil {
			act.SwitchBranch(ref)
		}
	case "ff":
		if act.FastForwardBranch != nil {
			act.FastForwardBranch(ref)
		}
	case "merge":
		if act.MergeBranch != nil {
			act.MergeBranch(ref, noFF)
		}
	case "rebase":
		if act.RebaseBranch != nil {
			act.RebaseBranch(ref)
		}
	}
}

func ConflictBanner(p theme.Palette, vm ViewModel, act Actions) {
	state := vm.OperationState
	title := "Merge in progress"
	switch state.Kind {
	case model.OpRebase:
		title = "Rebase in progress"
		if vm.RebaseStep > 0 && vm.RebaseTotal >= vm.RebaseStep {
			title += fmt.Sprintf(" (%d/%d)", vm.RebaseStep, vm.RebaseTotal)
		}
	case model.OpCherryPick:
		title = "Cherry-pick in progress"
	case model.OpRevert:
		title = "Revert in progress"
	}
	busy := vm.SyncRunning || vm.BusyMessage != "" || vm.BranchesLoading
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(theme.ConflictBannerHeight), s.Padding(6, 12), s.Gap(8), s.Align(s.Center),
		s.NoShrink(true), s.Background(p.BannerWarnBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BannerWarnBorder)).
		Children(func() {
			ui.Text("▲").Style(s.TextColor(p.TagBadge), s.FontSize(p.FontCaption))
			ui.Text(title).Style(s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.BannerWarnText),
				s.SingleLine(true), s.Ellipsis("…"))
			if n := len(state.ConflictFiles); n > 0 {
				label := fmt.Sprintf("%d conflicted files", n)
				if n == 1 {
					label = "1 conflicted file"
				}
				Badge(p, label, p.Removed, p.RemovedBg)
			} else {
				Badge(p, "Ready to continue", p.HealthOK, p.HealthOK.Alpha(0.14))
			}
			ui.Spacer()
			ActionButton(p, "Continue", BtnPrimary, busy || state.HasConflicts, act.ContinueOperation).
				Tooltip("Continue after resolving conflicts in Fork or Cursor")
			ActionButton(p, "Abort", BtnDanger, busy, act.AbortOperation)
			toolbarDivider(p)
			ActionButton(p, "Open in Fork", BtnSecondary, false, func() {
				if act.OpenExternal != nil {
					act.OpenExternal(workspace.ToolGitGUI)
				}
			})
			ActionButton(p, "Cursor", BtnSecondary, false, func() {
				if act.OpenExternal != nil {
					act.OpenExternal(workspace.ToolEditor)
				}
			}).Tooltip("Open in Cursor")
		})
}
