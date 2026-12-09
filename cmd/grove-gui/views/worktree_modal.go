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
	worktreeModal(func() *ViewModel { return &vm }, func() theme.Palette { return p }, act)
}

func worktreeModal(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	windowSize := ui.Current().Size()
	initial := ui.Untrack(read)
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(v, prev bool) {
		if prev && !v {
			safeCall(act.CloseWorktreeModal)
		}
	})

	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(func() s.Color { return palette().Backdrop }), s.Padding(24))
		panel.Style(
			s.Width(460),
			s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(min(540, max(300, windowSize.Get().Height-48))) }),
			s.Background(func() s.Color { return palette().BgElevated }),
			s.Radius(theme.RadiusModal),
			s.BorderWidth(1),
			s.BorderColor(func() s.Color { return palette().BorderStrong }),
			s.Shadow(func() []s.BoxShadow { return modalShadowFor(palette()) }),
			s.Overflow(s.Clip),
			modalPanelTransition(),
		)

		if initial.WorktreeModalMode == "remove" {
			worktreeRemoveContent(read, palette, act)
			return
		}
		worktreeCreateContent(read, palette, act)
	})
}

func worktreeCreateContent(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	initial := ui.Untrack(read)
	branchSig := ui.NewSignal("")
	baseDefault := ""
	if initial.SelectedRepo != nil {
		baseDefault = initial.SelectedRepo.Branch
	}
	baseSig := ui.NewSignal(baseDefault)
	targetSig := ui.NewSignal("")
	newBranchSig := ui.NewSignal(true)

	canSubmit := func() bool {
		return strings.TrimSpace(branchSig.Get()) != "" && !actionsBlocked(read())
	}
	submitCreate := func() {
		if !canSubmit() || act.CreateWorktree == nil {
			return
		}
		act.CreateWorktree(
			strings.TrimSpace(branchSig.Get()),
			strings.TrimSpace(baseSig.Get()),
			strings.TrimSpace(targetSig.Get()),
			newBranchSig.Get(),
		)
	}

	ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.DynamicOn(palette, func(p theme.Palette) {
			modalHeader(p, "Create Worktree", act.CloseWorktreeModal)
			HairlineH(p)
		})

		ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(10)).Children(func() {
				formField(palette, "Branch Name", branchSig, "feat/my-branch").OnSubmit(submitCreate).AutoFocus()
				formField(palette, "Base Ref", baseSig, "develop (optional)").OnSubmit(submitCreate)
				formField(palette, "Target Path (optional)", targetSig, "Auto-generated beside repository").OnSubmit(submitCreate)

				ui.Checkbox(newBranchSig, "Create new branch").Style(
					s.FontSize(func() float32 { return palette().FontBodySm }),
					s.TextColor(func() s.Color { return palette().TextPrimary }),
				)

				ui.Dynamic(func() {
					if errMsg := read().WorktreeError; errMsg != "" {
						errorBanner(palette(), errMsg)
					}
				})
			})
		})

		ui.DynamicOn(palette, func(p theme.Palette) { HairlineH(p) })
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(12, 16),
			s.Gap(8),
			s.Justify(s.End),
			s.Align(s.Center),
			s.Background(func() s.Color { return palette().BgPane }),
			s.NoShrink(true),
		).Children(func() {
			actionButton(palette, "Cancel", func() ButtonVariant { return BtnSecondary }, func() bool { return false }, act.CloseWorktreeModal)
			actionButton(palette, "Create Worktree", func() ButtonVariant { return BtnPrimary }, func() bool { return !canSubmit() }, submitCreate)
		})
	})
}

func worktreeRemoveContent(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	initial := ui.Untrack(read)
	deleteDefault := initial.WorktreeTarget != nil && initial.WorktreeTarget.IsMerged
	deleteBranchSig := ui.NewSignal(deleteDefault)
	forceSig := ui.NewSignal(false)
	confirm := func() {
		vm := read()
		if actionsBlocked(vm) || (vm.WorktreeForceConfirm && !forceSig.Get()) {
			return
		}
		if act.ConfirmRemoveWorktree != nil {
			force := vm.WorktreeForceConfirm && forceSig.Get()
			act.ConfirmRemoveWorktree(force, deleteBranchSig.Get())
		}
	}
	ui.Shortcut(0, ui.KeyEnter, confirm)

	ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.DynamicOn(palette, func(p theme.Palette) {
			modalHeader(p, "Remove Worktree", act.CloseWorktreeModal)
			HairlineH(p)
		})

		ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(10)).Children(func() {
				ui.Dynamic(func() {
					p, wt := palette(), read().WorktreeTarget
					if wt == nil {
						return
					}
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
				})

				ui.Dynamic(func() {
					p, vm := palette(), read()
					wt := vm.WorktreeTarget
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
				})

				ui.Dynamic(func() {
					if errMsg := read().WorktreeError; errMsg != "" {
						errorBanner(palette(), errMsg)
					}
				})

				ui.DynamicOn(func() string {
					if wt := read().WorktreeTarget; wt != nil {
						return wt.Branch
					}
					return ""
				}, func(branch string) {
					if branch != "" {
						ui.Checkbox(deleteBranchSig, "Delete local branch ("+branch+")").Style(
							s.FontSize(func() float32 { return palette().FontBodySm }),
							s.TextColor(func() s.Color { return palette().TextPrimary }),
						)
					}
				})

				ui.Show(func() bool { return read().WorktreeForceConfirm }, func() {
					ui.Checkbox(forceSig, "Force remove dirty worktree").AutoFocus().Style(
						s.FontSize(func() float32 { return palette().FontBodySm }),
						s.TextColor(func() s.Color { return palette().Danger }),
					)
				})
			})
		})

		ui.DynamicOn(palette, func(p theme.Palette) { HairlineH(p) })
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(12, 16),
			s.Gap(8),
			s.Justify(s.End),
			s.Align(s.Center),
			s.Background(func() s.Color { return palette().BgPane }),
			s.NoShrink(true),
		).Children(func() {
			actionButton(palette, "Cancel", func() ButtonVariant { return BtnSecondary }, func() bool { return false }, act.CloseWorktreeModal)
			ui.DynamicOn(func() bool { return read().WorktreeForceConfirm }, func(forceConfirm bool) {
				btnLabel := "Remove Worktree"
				if forceConfirm {
					btnLabel = "Force Remove"
				}
				confirmBtn := actionButton(palette, btnLabel, func() ButtonVariant { return BtnDanger }, func() bool {
					return actionsBlocked(read()) || (forceConfirm && !forceSig.Get())
				}, confirm)
				if !forceConfirm {
					confirmBtn.AutoFocus()
				}
			})
		})
	})
}

// DiscardConfirmModal asks for confirmation before discarding unstaged changes.
func DiscardConfirmModal(p theme.Palette, vm ViewModel, act Actions) {
	discardConfirmModal(func() *ViewModel { return &vm }, func() theme.Palette { return p }, act)
}

func discardConfirmModal(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	initial := ui.Untrack(read)
	if len(initial.DiscardConfirmPaths) == 0 {
		return
	}
	target := initial.DiscardConfirmPaths[0]
	prompt := "Discard unstaged changes in this file?"
	if initial.DiscardConfirmLabel != "" {
		target = initial.DiscardConfirmLabel
		change := "changes"
		if len(initial.DiscardConfirmPaths) == 1 {
			change = "change"
		}
		prompt = fmt.Sprintf("Discard %d unstaged %s in '%s'?", len(initial.DiscardConfirmPaths), change, target)
	}
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(v, prev bool) {
		if prev && !v {
			safeCall(act.CancelDiscard)
		}
	})

	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		ui.Shortcut(0, ui.KeyEnter, func() {
			if !actionsBlocked(read()) {
				safeCall(act.ConfirmDiscard)
			}
		})
		backdrop.Style(s.Background(func() s.Color { return palette().Backdrop }), s.Padding(24))
		panel.Style(
			s.Width(420),
			s.MaxWidth(s.Fill),
			s.Background(func() s.Color { return palette().BgElevated }),
			s.Radius(theme.RadiusModal),
			s.BorderWidth(1),
			s.BorderColor(func() s.Color { return palette().BorderStrong }),
			s.Shadow(func() []s.BoxShadow { return modalShadowFor(palette()) }),
			s.Overflow(s.Clip),
			modalPanelTransition(),
		)

		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			ui.DynamicOn(palette, func(p theme.Palette) {
				modalHeader(p, "Discard Changes?", act.CancelDiscard)
				HairlineH(p)
			})

			ui.DynamicOn(palette, func(p theme.Palette) {
				ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(8)).Children(func() {
					ui.Text(prompt).Style(
						s.FontSize(p.FontBodySm),
						s.TextColor(p.TextSecondary),
					)
					if initial.DiscardConfirmLabel == "" {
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
			})

			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(12, 16),
				s.Gap(8),
				s.Justify(s.End),
				s.Align(s.Center),
				s.Background(func() s.Color { return palette().BgPane }),
			).Children(func() {
				actionButton(palette, "Cancel", func() ButtonVariant { return BtnSecondary }, func() bool { return false }, act.CancelDiscard)
				actionButton(palette, "Discard Changes", func() ButtonVariant { return BtnDanger }, func() bool { return actionsBlocked(read()) }, act.ConfirmDiscard).AutoFocus()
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

func formField(palette func() theme.Palette, label string, sig *ui.Signal[string], placeholder string) *ui.TextInputElement {
	var inp *ui.TextInputElement
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Text(label).Style(
			s.FontSize(func() float32 { return palette().FontCaption }),
			s.FontWeight(s.Medium),
			s.TextColor(func() s.Color { return palette().TextSecondary }),
		)
		inp = ui.TextInput(sig).Placeholder(placeholder)
		inp.Label(label)
		inp.Style(
			s.Width(s.Fill),
			s.Height(func() s.Length { return s.Px(palette().SearchHeight + 4) }),
			s.Padding(0, 8),
			s.Font(theme.FontMono),
			s.FontSize(func() float32 { return palette().FontBodySm }),
			s.Background(func() s.Color { return palette().BgInput }),
			s.BorderWidth(1),
			s.BorderColor(func() s.Color { return palette().BorderStrong }),
			s.Radius(theme.RadiusMd),
		)
	})
	return inp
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
