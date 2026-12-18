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
			modalPanelChrome(palette),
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
	newBranchSig := ui.NewSignal(initial.uiDefaults().CreateWorktreeNewBranch)

	canSubmit := func() bool {
		return strings.TrimSpace(branchSig.Get()) != "" && !actionsBlocked(read())
	}
	submitCreate := func() {
		if !canSubmit() || act.CreateWorktree == nil {
			return
		}
		baseRef := ""
		if newBranchSig.Get() {
			baseRef = strings.TrimSpace(baseSig.Get())
		}
		act.CreateWorktree(
			strings.TrimSpace(branchSig.Get()),
			baseRef,
			strings.TrimSpace(targetSig.Get()),
			newBranchSig.Get(),
		)
	}

	ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.DynamicOn(palette, func(p theme.Palette) {
			dialogHeader(p, "Create Worktree", "", toneAccent, vecRepoFolder, false, act.CloseWorktreeModal)
		})

		ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(2, 20, 18, 20), s.Gap(12)).Children(func() {
				formField(palette, "Branch Name", branchSig, "feat/my-branch").OnSubmit(submitCreate).AutoFocus()
				ui.Show(newBranchSig.Get, func() {
					formField(palette, "Base Ref", baseSig, "develop (optional)").OnSubmit(submitCreate)
				})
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
			s.Padding(12, 20),
			s.Gap(8),
			s.Justify(s.End),
			s.Align(s.Center),
			s.Background(func() s.Color { return modalFooterBg(palette()) }),
			s.NoShrink(true),
		).Children(func() {
			actionButton(palette, "Cancel", func() ButtonVariant { return BtnSecondary }, func() bool { return false }, act.CloseWorktreeModal).
				Style(s.Height(func() s.Length { return s.Px(max(28, palette().SearchHeight+4)) }), s.Padding(0, 13))
			actionButton(palette, "Create Worktree", func() ButtonVariant { return BtnPrimary }, func() bool { return !canSubmit() }, submitCreate).
				Style(s.Height(func() s.Length { return s.Px(max(28, palette().SearchHeight+4)) }), s.Padding(0, 13))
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
			dialogHeader(p, "Remove Worktree", "", toneDanger, vecTrash, false, act.CloseWorktreeModal)
		})

		ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(2, 20, 18, 20), s.Gap(12)).Children(func() {
				ui.Dynamic(func() {
					p, wt := palette(), read().WorktreeTarget
					if wt == nil {
						return
					}
					dialogTargetCard(p, func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
							vecBranch(p.TextSecondary)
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
						ui.Text(wt.Path).Tooltip(wt.Path).Style(
							s.Font(theme.FontMono),
							s.FontSize(p.FontCaption),
							s.TextColor(p.TextMuted),
							s.SingleLine(true),
							s.Ellipsis("…"),
						)
					})
				})

				ui.Dynamic(func() {
					p, vm := palette(), read()
					wt := vm.WorktreeTarget
					if (wt != nil && wt.IsDirty) || vm.WorktreeForceConfirm {
						fg, bg, border := dialogToneColors(p, toneWarn)
						titleCol, bodyCol := fg, p.TextSecondary
						if !p.Dark {
							bg, border, titleCol = p.BannerWarnBg, p.BannerWarnBorder, p.BannerWarnText
						}
						ui.Row().Style(
							s.Width(s.Fill), s.Padding(10, 12), s.Gap(9), s.Align(s.Start), s.Radius(8),
							s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
						).Children(func() {
							vecWarnTriangle(fg).Style(s.MarginTop(1))
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text("Uncommitted Changes Detected").Style(
									s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.TextColor(titleCol),
								)
								ui.Text("Force removal permanently discards all uncommitted edits.").Style(
									s.FontSize(p.FontCaption), s.TextColor(bodyCol),
								)
							})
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
						ui.DynamicOn(palette, func(p theme.Palette) {
							dialogOptionBox(p, toneNeutral, deleteBranchSig.Get, func() {
								ui.Checkbox(deleteBranchSig, "Delete local branch ("+branch+")").Style(
									s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary),
								)
							})
						})
					}
				})

				ui.Show(func() bool { return read().WorktreeForceConfirm }, func() {
					ui.DynamicOn(palette, func(p theme.Palette) {
						dialogOptionBox(p, toneDanger, forceSig.Get, func() {
							ui.Checkbox(forceSig, "Force remove dirty worktree").AutoFocus().
								FocusRingColor(p.Danger.Alpha(0.55)).
								Style(s.FontSize(p.FontBodySm), s.TextColor(p.Danger))
						})
					})
				})
			})
		})

		ui.DynamicOn(palette, func(p theme.Palette) { HairlineH(p) })
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(12, 20),
			s.Gap(8),
			s.Justify(s.End),
			s.Align(s.Center),
			s.Background(func() s.Color { return modalFooterBg(palette()) }),
			s.NoShrink(true),
		).Children(func() {
			actionButton(palette, "Cancel", func() ButtonVariant { return BtnSecondary }, func() bool { return false }, act.CloseWorktreeModal).
				Style(s.Height(func() s.Length { return s.Px(max(28, palette().SearchHeight+4)) }), s.Padding(0, 13))
			ui.DynamicOn(func() bool { return read().WorktreeForceConfirm }, func(forceConfirm bool) {
				btnLabel := "Remove Worktree"
				if forceConfirm {
					btnLabel = "Force Remove"
				}
				confirmBtn := actionButton(palette, btnLabel, func() ButtonVariant { return BtnDangerPrimary }, func() bool {
					return actionsBlocked(read()) || (forceConfirm && !forceSig.Get())
				}, confirm).Style(s.Height(func() s.Length { return s.Px(max(28, palette().SearchHeight+4)) }), s.Padding(0, 13))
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
	count := len(initial.DiscardConfirmPaths)
	isFolderOrGroup := initial.DiscardConfirmLabel != ""
	if isFolderOrGroup {
		target = initial.DiscardConfirmLabel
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
			s.Width(436),
			s.MaxWidth(s.Fill),
			modalPanelChrome(palette),
		)

		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			ui.DynamicOn(palette, func(p theme.Palette) {
				dialogHeader(p, "Discard Changes?", "", toneDanger, vecWarnTriangle, false, act.CancelDiscard)
			})

			ui.DynamicOn(palette, func(p theme.Palette) {
				ui.Column().Style(s.Width(s.Fill), s.Padding(2, 20, 18, 20), s.Gap(12)).Children(func() {
					dialogTargetCard(p, func() {
						if isFolderOrGroup {
							change := "changes"
							if count == 1 {
								change = "change"
							}
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
								vecRepoFolder(p.TextSecondary)
								ui.Text(target).Tooltip(target).Style(s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono),
									s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
								Badge(p, fmt.Sprintf("%d %s", count, change), p.Danger, p.Danger.Alpha(0.12))
							})
							ui.Text(fmt.Sprintf("Discard %d unstaged %s in '%s'?", count, change, target)).Style(
								s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
						} else {
							dir, base := splitDirBase(target)
							ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
								ui.Text(base).Tooltip(target).Style(s.Font(theme.FontMono), s.FontSize(p.FontBodySm),
									s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
								if dir != "" {
									ui.Text(dir).Tooltip(target).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption),
										s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
								}
							})
						}
					})
					dialogNote(p, "Tracked files revert to the index. Untracked files will be permanently deleted.")
				})
				HairlineH(p)
			})

			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(12, 20),
				s.Gap(8),
				s.Justify(s.End),
				s.Align(s.Center),
				s.Background(func() s.Color { return modalFooterBg(palette()) }),
			).Children(func() {
				actionButton(palette, "Cancel", func() ButtonVariant { return BtnSecondary }, func() bool { return false }, act.CancelDiscard).
					Style(s.Height(func() s.Length { return s.Px(max(28, palette().SearchHeight+4)) }), s.Padding(0, 13))
				actionButton(palette, "Discard Changes", func() ButtonVariant { return BtnDangerPrimary }, func() bool { return actionsBlocked(read()) }, act.ConfirmDiscard).
					Style(s.Height(func() s.Length { return s.Px(max(28, palette().SearchHeight+4)) }), s.Padding(0, 13)).AutoFocus()
			})
		})
	})
}

func modalHeader(p theme.Palette, title string, onClose func()) {
	dialogHeader(p, title, "", toneNeutral, nil, false, onClose)
}

func formField(palette func() theme.Palette, label string, sig *ui.Signal[string], placeholder string) *ui.TextInputElement {
	var inp *ui.TextInputElement
	ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		ui.Text(label).Style(
			s.FontSize(func() float32 { return palette().FontCaption }),
			s.FontWeight(s.Medium),
			s.TextColor(func() s.Color { return palette().TextSecondary }),
		)
		inp = ui.TextInput(sig).Placeholder(placeholder)
		inp.Label(label)
		inp.Style(
			s.Width(s.Fill),
			s.Font(theme.FontMono),
			s.Dynamic(func() s.Attr { return sheetInputStyle(palette()) }),
		)
	})
	return inp
}

func errorBanner(p theme.Palette, msg string) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(9, 12),
		s.Gap(8),
		s.Align(s.Center),
		s.Radius(8),
		s.Background(p.DangerBg),
		s.BorderWidth(1),
		s.BorderColor(p.Danger.Alpha(0.32)),
	).Children(func() {
		vecWarnTriangle(p.Danger)
		ui.Text(msg).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.FontSize(p.FontCaption),
			s.TextColor(p.Danger),
		)
	})
}
