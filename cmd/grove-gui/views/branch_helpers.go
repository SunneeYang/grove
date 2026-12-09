package views

import (
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
)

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
			ui.Text("▲").Style(s.TextColor(p.HealthWarn), s.FontSize(p.FontCaption), s.NoShrink(true))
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
				Tooltip("Continue after resolving conflicts")
			ActionButton(p, "Abort", BtnDanger, busy, act.AbortOperation)
			toolbarDivider(p)
			ActionButton(p, "Open in "+vm.gitGUILabel(), BtnSecondary, vm.externalApps().GitGUI == "", func() {
				if act.OpenExternal != nil {
					act.OpenExternal(workspace.ToolGitGUI)
				}
			})
			ActionButton(p, vm.editorLabel(), BtnSecondary, vm.externalApps().Editor == "", func() {
				if act.OpenExternal != nil {
					act.OpenExternal(workspace.ToolEditor)
				}
			}).Tooltip("Open in " + vm.editorLabel())
		})
}
