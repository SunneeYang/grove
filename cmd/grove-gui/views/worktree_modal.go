package views

import (
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// WorktreeModal renders either the Create Worktree or Remove Worktree dialog
// when vm.WorktreeModalOpen is true.
func WorktreeModal(p theme.Palette, vm ViewModel, act Actions) {
	open := ui.NewSignal(true)
	ui.Watch(func() bool { return open.Get() }, func(v, prev bool) {
		if prev && !v {
			safeCall(act.CloseWorktreeModal)
		}
	})

	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		ui.Shortcut(0, ui.KeyEnter, func() { safeCall(act.ConfirmDiscard) })
		backdrop.Style(s.Background(p.Backdrop), s.Padding(24))
		panel.Style(
			s.Width(460),
			s.MaxWidth(s.Fill),
			s.Background(p.BgElevated),
			s.Radius(theme.RadiusModal),
			s.BorderWidth(1),
			s.BorderColor(p.BorderStrong),
			s.Shadow(modalShadow),
			s.Overflow(s.Clip),
		)

		if vm.WorktreeModalMode == "remove" {
			worktreeRemoveContent(p, vm, act)
			return
		}
		worktreeCreateContent(p, vm, act)
	})
}

func worktreeCreateContent(p theme.Palette, vm ViewModel, act Actions) {
	branchSig := ui.NewSignal("")
	baseDefault := ""
	if vm.SelectedRepo != nil {
		baseDefault = vm.SelectedRepo.Branch
	}
	baseSig := ui.NewSignal(baseDefault)
	targetSig := ui.NewSignal("")
	newBranchSig := ui.NewSignal(true)

	ui.Column().Style(s.Width(s.Fill)).Children(func() {
		modalHeader(p, "Create Worktree", act.CloseWorktreeModal)
		HairlineH(p)

		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(10)).Children(func() {
			formField(p, "Branch Name", branchSig, "feat/my-branch")
			formField(p, "Base Ref", baseSig, "develop (optional)")
			formField(p, "Target Path (optional)", targetSig, "Auto-generated beside repository")

			ui.Checkbox(newBranchSig, "Create new branch").Style(
				s.FontSize(p.FontBodySm),
				s.TextColor(p.TextPrimary),
			)

			if vm.WorktreeError != "" {
				errorBanner(p, vm.WorktreeError)
			}
		})

		HairlineH(p)
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(12, 16),
			s.Gap(8),
			s.Justify(s.End),
			s.Align(s.Center),
			s.Background(p.BgPane),
		).Children(func() {
			ActionButton(p, "Cancel", BtnSecondary, false, act.CloseWorktreeModal)
			ActionButton(p, "Create Worktree", BtnPrimary, false, func() {
				if act.CreateWorktree != nil {
					act.CreateWorktree(
						strings.TrimSpace(branchSig.Get()),
						strings.TrimSpace(baseSig.Get()),
						strings.TrimSpace(targetSig.Get()),
						newBranchSig.Get(),
					)
				}
			})
		})
	})
}

func worktreeRemoveContent(p theme.Palette, vm ViewModel, act Actions) {
	wt := vm.WorktreeTarget
	deleteDefault := wt != nil && wt.IsMerged
	deleteBranchSig := ui.NewSignal(deleteDefault)
	forceSig := ui.NewSignal(false)
	confirm := func() {
		if vm.WorktreeForceConfirm && !forceSig.Get() {
			return
		}
		if act.ConfirmRemoveWorktree != nil {
			force := vm.WorktreeForceConfirm && forceSig.Get()
			act.ConfirmRemoveWorktree(force, deleteBranchSig.Get())
		}
	}
	ui.Shortcut(0, ui.KeyEnter, confirm)

	ui.Column().Style(s.Width(s.Fill)).Children(func() {
		modalHeader(p, "Remove Worktree", act.CloseWorktreeModal)
		HairlineH(p)

		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(10)).Children(func() {
			if wt != nil {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(10, 12),
					s.Gap(5),
					s.Radius(theme.RadiusMd),
					s.Background(p.BgPane),
					s.BorderWidth(1),
					s.BorderColor(p.BorderHairline),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						branch := wt.Branch
						if branch == "" {
							branch = shortDetached(wt.HeadSHA)
						}
						ui.Text(branch).Style(
							s.Font(theme.FontMono),
							s.FontSize(p.FontBodySm),
							s.FontWeight(s.Semibold),
							s.TextColor(p.TextPrimary),
						)
						if wt.IsDirty {
							Badge(p, "dirty", p.Modified, p.Modified.Alpha(0.14))
						}
						if wt.IsMerged {
							Badge(p, "merged", p.HealthOK, p.HealthOK.Alpha(0.14))
						}
						if wt.IsPrunable {
							Badge(p, "prunable", p.HealthWarn, p.HealthWarn.Alpha(0.14))
						}
					})
					ui.Text(wt.Path).Style(
						s.Font(theme.FontMono),
						s.FontSize(p.FontCaption),
						s.TextColor(p.TextMuted),
					)
				})
			}

			if (wt != nil && wt.IsDirty) || vm.WorktreeForceConfirm {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(8, 10),
					s.Gap(3),
					s.Radius(theme.RadiusMd),
					s.Background(p.HealthWarn.Alpha(0.14)),
					s.BorderWidth(1),
					s.BorderColor(p.HealthWarn.Alpha(0.35)),
				).Children(func() {
					ui.Text("Uncommitted Changes Detected").Style(
						s.FontSize(p.FontCaption),
						s.FontWeight(s.Semibold),
						s.TextColor(p.HealthWarn),
					)
					ui.Text("Removing a dirty worktree will permanently discard uncommitted edits.").Style(
						s.FontSize(p.FontCaption),
						s.TextColor(p.TextSecondary),
					)
				})
			}

			if vm.WorktreeError != "" {
				errorBanner(p, vm.WorktreeError)
			}

			if wt != nil && wt.Branch != "" {
				ui.Checkbox(deleteBranchSig, "Delete local branch ("+wt.Branch+")").Style(
					s.FontSize(p.FontBodySm),
					s.TextColor(p.TextPrimary),
				)
			}

			if vm.WorktreeForceConfirm {
				ui.Checkbox(forceSig, "Force remove dirty worktree").AutoFocus().Style(
					s.FontSize(p.FontBodySm),
					s.TextColor(p.Danger),
				)
			}
		})

		HairlineH(p)
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(12, 16),
			s.Gap(8),
			s.Justify(s.End),
			s.Align(s.Center),
			s.Background(p.BgPane),
		).Children(func() {
			ActionButton(p, "Cancel", BtnSecondary, false, act.CloseWorktreeModal)
			btnLabel := "Remove Worktree"
			if vm.WorktreeForceConfirm {
				btnLabel = "Force Remove"
			}
			confirmBtn := ActionButton(p, btnLabel, BtnDanger, false, confirm)
			if vm.WorktreeForceConfirm {
				confirmBtn.Disabled(func() bool { return !forceSig.Get() })
			} else {
				confirmBtn.AutoFocus()
			}
		})
	})
}

// DiscardConfirmModal asks for confirmation before discarding unstaged changes.
func DiscardConfirmModal(p theme.Palette, vm ViewModel, act Actions) {
	target := vm.DiscardConfirmPaths[0]
	prompt := "Discard unstaged changes in this file?"
	if vm.DiscardConfirmLabel != "" {
		target = vm.DiscardConfirmLabel
		change := "changes"
		if len(vm.DiscardConfirmPaths) == 1 {
			change = "change"
		}
		prompt = fmt.Sprintf("Discard %d unstaged %s in '%s'?", len(vm.DiscardConfirmPaths), change, target)
	}
	open := ui.NewSignal(true)
	ui.Watch(func() bool { return open.Get() }, func(v, prev bool) {
		if prev && !v {
			safeCall(act.CancelDiscard)
		}
	})

	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		ui.Shortcut(0, ui.KeyEnter, func() { safeCall(act.ConfirmDiscard) })
		backdrop.Style(s.Background(p.Backdrop), s.Padding(24))
		panel.Style(
			s.Width(420),
			s.MaxWidth(s.Fill),
			s.Background(p.BgElevated),
			s.Radius(theme.RadiusModal),
			s.BorderWidth(1),
			s.BorderColor(p.BorderStrong),
			s.Shadow(modalShadow),
			s.Overflow(s.Clip),
		)

		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			modalHeader(p, "Discard Changes?", act.CancelDiscard)
			HairlineH(p)

			ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(8)).Children(func() {
				ui.Text(prompt).Style(
					s.FontSize(p.FontBodySm),
					s.TextColor(p.TextSecondary),
				)
				if vm.DiscardConfirmLabel == "" {
					ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(theme.RadiusMd),
						s.Background(p.BgPane), s.BorderWidth(1), s.BorderColor(p.BorderHairline)).
						Children(func() {
							ui.Text(target).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary))
						})
				}
				ui.Text("Tracked files will be reverted to the index. Untracked files will be permanently deleted.").Style(
					s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary),
				)
			})

			HairlineH(p)
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(12, 16),
				s.Gap(8),
				s.Justify(s.End),
				s.Align(s.Center),
				s.Background(p.BgPane),
			).Children(func() {
				ActionButton(p, "Cancel", BtnSecondary, false, act.CancelDiscard)
				ActionButton(p, "Discard Changes", BtnDanger, false, act.ConfirmDiscard).AutoFocus()
			})
		})
	})
}

func modalHeader(p theme.Palette, title string, onClose func()) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(14, 16),
		s.Gap(8),
		s.Align(s.Center),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(title).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.FontSize(p.FontModalTitle),
			s.FontWeight(s.Semibold),
			s.TextColor(p.TextPrimary),
			s.SingleLine(true),
		)
		MiniAction(p, "", "Close", false, onClose, vecClose)
	})
}

func formField(p theme.Palette, label string, sig *ui.Signal[string], placeholder string) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Text(label).Style(
			s.FontSize(p.FontCaption),
			s.FontWeight(s.Medium),
			s.TextColor(p.TextSecondary),
		)
		inp := ui.TextInput(sig).Placeholder(placeholder)
		inp.Style(
			s.Width(s.Fill),
			s.Height(p.SearchHeight+4),
			s.Padding(0, 8),
			s.Font(theme.FontMono),
			s.FontSize(p.FontBodySm),
			s.Background(p.BgInput),
			s.BorderWidth(1),
			s.BorderColor(p.BorderStrong),
			s.Radius(theme.RadiusMd),
		)
	})
}

func errorBanner(p theme.Palette, msg string) {
	ui.Box().Style(
		s.Width(s.Fill),
		s.Padding(8, 10),
		s.Radius(theme.RadiusMd),
		s.Background(p.DangerBg),
		s.BorderWidth(1),
		s.BorderColor(p.Danger.Alpha(0.35)),
	).Children(func() {
		ui.Text(msg).Style(
			s.FontSize(p.FontCaption),
			s.TextColor(p.Danger),
		)
	})
}
