package views

import (
	"cmp"
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type dialogTone uint8

const (
	toneNeutral dialogTone = iota
	toneAccent
	toneWarn
	toneDanger
)

func actionsBlocked(vm *ViewModel) bool {
	return vm.BusyMessage != "" || vm.OperationState.InProgress || vm.OperationState.HasConflicts
}

func changesWriteBlocked(vm *ViewModel) bool {
	return vm.BusyMessage != ""
}

func actionModal(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	initial := ui.Untrack(read)
	d := *initial.ActionDialog
	open := ui.NewSignal(true)
	closeDialog := func() { open.Set(false) }
	ui.Watch(open.Get, func(active, _ bool) {
		if !active {
			safeCall(act.CloseActionDialog)
		}
	})
	submit := func(input ActionInput) {
		if !actionsBlocked(read()) && act.SubmitActionDialog != nil {
			act.SubmitActionDialog(d.ID, input)
		}
	}
	size := ui.Current().Size()
	width, capPx := float32(436), float32(380)
	var render func(theme.Palette)
	var onEnter func()
	switch d.Kind {
	case ActionReset:
		width, capPx = 460, 480
		mode := ui.NewSignal(model.ResetMixed)
		render = func(p theme.Palette) { ResetModal(p, read, d, mode, closeDialog, submit) }
	case ActionMerge:
		width, capPx = 460, 560
		strategy := ui.NewSignal(initial.defaultMergeStrategy())
		onEnter = func() {
			vm := read()
			_, _, _, blocked := mergeModalState(vm, d.Target, strategy.Get())
			if !actionsBlocked(vm) && !blocked {
				submit(ActionInput{MergeStrategy: strategy.Get()})
			}
		}
		render = func(p theme.Palette) { MergeModal(p, read, d, strategy, closeDialog, submit) }
	case ActionRebase:
		width, capPx = 460, 440
		onEnter = func() {
			vm := read()
			_, _, _, blocked := rebaseModalState(vm, d.Source)
			if !actionsBlocked(vm) && !blocked {
				submit(ActionInput{})
			}
		}
		render = func(p theme.Palette) { RebaseModal(p, read, d, closeDialog, submit) }
	case ActionCherryPick, ActionRevert:
		width, capPx = 448, 400
		onEnter = func() {
			if !actionsBlocked(read()) {
				submit(ActionInput{})
			}
		}
		render = func(p theme.Palette) { CommitOpModal(p, read, d, closeDialog, submit) }
	case ActionPush:
		width, capPx = 460, 480
		preferred := cmp.Or(d.Target.FullRef, d.Target.Name)
		if preferred == "" {
			preferred = checkedOutBranch(*initial)
		}
		selectedBranch := ui.NewSignal("")
		if br, ok := app.DefaultPushBranch(initial.Branches, preferred); ok {
			selectedBranch.Set(app.PushLocalBranchName(br))
		}
		selectedTarget := ui.NewSignal("")
		syncTarget := func(branchName string) {
			vm := read()
			if br, ok := app.DefaultPushBranch(vm.Branches, branchName); ok {
				if targets := app.PushTargetsForBranch(br, vm.Branches, vm.DefaultRemote); len(targets) > 0 {
					selectedTarget.Set(targets[0].Key())
					return
				}
			}
			selectedTarget.Set("")
		}
		syncTarget(selectedBranch.Get())
		pushAllTags := ui.NewSignal(initial.uiDefaults().PushAllTags)
		forcePush := ui.NewSignal(false)
		onEnter = func() {
			vm := read()
			if opts, _, _, ready := pushModalSelection(vm, selectedBranch.Get(), selectedTarget.Get(), pushAllTags.Get(), forcePush.Get()); ready && !actionsBlocked(vm) {
				submit(ActionInput{PushOptions: opts})
			}
		}
		render = func(p theme.Palette) {
			PushModal(p, read, selectedBranch, selectedTarget, syncTarget, pushAllTags, forcePush, closeDialog, submit)
		}
	case ActionDeleteBranch:
		capPx = 440
		force := ui.NewSignal(false)
		deleteRemote := ui.NewSignal(false)
		remoteRef := branch.MatchingRemoteBranch(d.Target, initial.Branches, cmp.Or(initial.DefaultRemote, "origin"))
		onEnter = func() {
			vm := read()
			unmerged := vm.ActionDialog != nil && vm.ActionDialog.Unmerged
			if !actionsBlocked(vm) && (!unmerged || force.Get()) {
				submit(ActionInput{Option: force.Get(), DeleteRemote: remoteRef != "" && deleteRemote.Get()})
			}
		}
		render = func(p theme.Palette) {
			DeleteBranchModal(p, read, d, remoteRef, force, deleteRemote, closeDialog, submit)
		}
	case ActionCreateTag:
		width, capPx = 448, 460
		name, note, push := ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal(initial.uiDefaults().CreateTagPush)
		render = func(p theme.Palette) { CreateTagModal(p, read, d, name, note, push, closeDialog, submit) }
	case ActionDeleteTag:
		capPx = 400
		remote := ui.NewSignal(false)
		onEnter = func() {
			if !actionsBlocked(read()) {
				submit(ActionInput{Option: remote.Get()})
			}
		}
		render = func(p theme.Palette) { DeleteTagModal(p, read, d, remote, closeDialog, submit) }
	case ActionGitFlowInit:
		width, capPx = 468, 480
		render = gitFlowInitModal(read, initial, closeDialog, submit)
	case ActionGitFlowStart:
		capPx = 380
		render = gitFlowStartModal(read, d, closeDialog, submit)
	case ActionGitFlowFinish:
		width, capPx = 460, 480
		render = gitFlowFinishModal(read, d, closeDialog, submit)
	case ActionDropStash:
		capPx = 380
		onEnter = func() {
			if !actionsBlocked(read()) {
				submit(ActionInput{})
			}
		}
		render = func(p theme.Palette) { DropStashConfirm(p, read, d, closeDialog, submit) }
	case ActionJumpWorktree, ActionStashSwitch, ActionCheckoutCommit:
		var reapply *ui.Signal[bool]
		var selectedBranch *ui.Signal[string]
		switch d.Kind {
		case ActionJumpWorktree:
			capPx = 320
		case ActionStashSwitch:
			capPx = 360
			reapply = ui.NewSignal(initial.uiDefaults().StashSwitchReapply)
			onEnter = func() {
				if !actionsBlocked(read()) {
					submit(ActionInput{Option: reapply.Get()})
				}
			}
		case ActionCheckoutCommit:
			width, capPx = 460, 380
			initialChoice := ""
			if len(d.Branches) > 0 {
				capPx = 480
				initialChoice = cmp.Or(d.Branches[0].FullRef, d.Branches[0].Name)
			}
			selectedBranch = ui.NewSignal(initialChoice)
			onEnter = func() {
				vm := read()
				if actionsBlocked(vm) {
					return
				}
				choice := selectedBranch.Get()
				if choice == "" && (len(vm.Changes) > 0 || checkedOutDirty(*vm)) {
					return
				}
				submit(ActionInput{Text: choice})
			}
		}
		render = func(p theme.Palette) { checkoutDialog(p, read, act, d, reapply, selectedBranch, closeDialog, submit) }
	default:
		prefill := ""
		if d.Kind == ActionRenameBranch {
			prefill = d.Target.Name
		}
		checkInit := false
		switch d.Kind {
		case ActionNewBranch:
			checkInit = initial.uiDefaults().NewBranchCheckout
		case ActionSaveStash:
			checkInit = initial.uiDefaults().SaveStashIncludeUntracked
		}
		value, check := ui.NewSignal(prefill), ui.NewSignal(checkInit)
		render = func(p theme.Palette) { QuickInputModal(p, read, d, value, check, closeDialog, submit) }
	}
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		if onEnter != nil {
			ui.Shortcut(0, ui.KeyEnter, onEnter)
		}
		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		panel.Style(
			s.Width(width), s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(min(capPx, max(280, size.Get().Height-48))) }),
			modalPanelChrome(palette),
		)
		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			ui.Dynamic(func() { render(palette()) })
		})
	})
}

func dialogToneColors(p theme.Palette, tone dialogTone) (fg, bg, border s.Color) {
	switch tone {
	case toneAccent:
		return p.Accent, p.AccentSubtle, p.Accent.Alpha(0.24)
	case toneWarn:
		return p.HealthWarn, p.HealthWarn.Alpha(0.12), p.HealthWarn.Alpha(0.28)
	case toneDanger:
		return p.Danger, p.Danger.Alpha(0.12), p.Danger.Alpha(0.28)
	default:
		return p.TextSecondary, p.BgControl, p.BorderHairline
	}
}

func dialogIconWell(p theme.Palette, tone dialogTone, icon vectorIcon) {
	fg, bg, border := dialogToneColors(p, tone)
	ui.Box().Style(
		s.Width(28), s.Height(28), s.Radius(8), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
	).Children(func() {
		icon(fg)
	})
}

func dialogHeader(p theme.Palette, title, context string, tone dialogTone, icon vectorIcon, bordered bool, closeDialog func()) {
	pad := s.Padding(18, 20, 10, 20)
	border := s.Attr{}
	if bordered {
		pad = s.Padding(14, 18)
		border = s.Of(s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline))
	}
	ui.Row().Style(s.Width(s.Fill), pad, s.Gap(10), s.Align(s.Center), s.NoShrink(true), border).
		Children(func() {
			if icon != nil {
				dialogIconWell(p, tone, icon)
			}
			ui.Text(title).Tooltip(title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontModalTitle),
				s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			if context != "" {
				Badge(p, context, p.Accent, p.AccentSubtle, s.MaxWidth(156), s.Ellipsis("…")).Tooltip(context)
			}
			MiniAction(p, "", "Close", false, closeDialog, vecClose).Style(s.Width(24), s.Height(24), s.Radius(theme.RadiusMd))
		})
}

func actionHeader(p theme.Palette, title, context string, closeDialog func()) {
	dialogHeader(p, title, context, toneNeutral, nil, true, closeDialog)
}

func dialogBody(p theme.Palette, read func() *ViewModel, compactTop bool, content func()) {
	pad := s.Padding(14, 20, 16, 20)
	if compactTop {
		pad = s.Padding(2, 20, 18, 20)
	}
	ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), pad, s.Gap(12)).Children(func() {
			content()
			if read != nil {
				ui.Dynamic(func() {
					if d := read().ActionDialog; d != nil && d.Error != "" {
						errorBanner(p, d.Error)
					}
				})
			}
		})
	})
}

func actionBody(p theme.Palette, read func() *ViewModel, content func()) {
	dialogBody(p, read, false, content)
}

func modalFooterBg(p theme.Palette) s.Color {
	if p.Dark {
		return s.RGBA(0, 0, 0, 0.16)
	}
	return s.RGBA(15, 23, 42, 0.024)
}

func modalActionButton(p theme.Palette, label string, variant ButtonVariant, disabled bool, onClick func()) ui.Element {
	return ActionButton(p, label, variant, disabled, onClick).
		Style(s.Height(max(28, p.SearchHeight+4)), s.Padding(0, 13), s.MaxWidth(s.Fill))
}

func actionFooter(p theme.Palette, closeDialog func(), confirm func()) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(12, 20), s.Gap(8), s.Wrap(true), s.Align(s.Center), s.Justify(s.End),
		s.NoShrink(true), s.Background(modalFooterBg(p)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline)).
		Children(func() {
			modalActionButton(p, "Cancel", BtnSecondary, false, closeDialog)
			if confirm != nil {
				ui.Dynamic(confirm)
			}
		})
}

func dialogTargetCard(p theme.Palette, content func()) {
	bg, border := s.Hex("#F5F7FA"), s.RGBA(15, 23, 42, 0.08)
	if p.Dark {
		bg, border = s.Hex("#14161C"), s.RGBA(255, 255, 255, 0.075)
	}
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(11, 13), s.Gap(6), s.Radius(8),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border), s.Shadow(insetShadowFor(p)),
	).Children(content)
}

func dialogOptionBox(p theme.Palette, tone dialogTone, active func() bool, content func()) {
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Gap(5), s.Radius(8), s.BorderWidth(1), controlTransition(),
		s.Dynamic(func() s.Attr {
			bg, border := s.RGBA(15, 23, 42, 0.02), p.BorderHairline
			if p.Dark {
				bg, border = s.RGBA(255, 255, 255, 0.025), s.RGBA(255, 255, 255, 0.08)
			}
			on := active != nil && active()
			if on || tone == toneDanger {
				_, tintBg, tintBorder := dialogToneColors(p, tone)
				if on {
					bg, border = tintBg, tintBorder
				} else {
					border = tintBorder
				}
			}
			return s.Of(s.Background(bg), s.BorderColor(border))
		}),
	).Children(content)
}

func dialogNote(p theme.Palette, text string) {
	ui.Text(text).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
}

func dialogCallout(p theme.Palette, tone dialogTone, message string) {
	fg, bg, border := dialogToneColors(p, tone)
	textColor := fg
	if tone == toneWarn && !p.Dark {
		textColor = p.BannerWarnText
		bg, border = p.BannerWarnBg, p.BannerWarnBorder
	}
	ui.Row().Style(
		s.Width(s.Fill), s.Padding(9, 12), s.Gap(8), s.Align(s.Center), s.Radius(8),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
	).Children(func() {
		vecWarnTriangle(fg)
		ui.Text(message).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(textColor))
	})
}

func conflictCheckStatus(p theme.Palette, kind model.ConflictCheckKind, strategy model.MergeStrategy, d *ActionDialog) {
	var loading bool
	var res *model.ConflictCheckResult
	if d != nil {
		loading = d.ConflictCheckLoading
		res = d.ConflictCheck
	}
	summary := app.SummarizeConflictCheck(kind, strategy, loading, res)
	switch summary.Tone {
	case app.ConflictToneLoading:
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Align(s.Center), s.Radius(8),
			s.Background(p.BgControl), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
		).Children(func() {
			vecCircle(false, p.TextMuted)
			ui.Text(summary.Text).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
		})
	case app.ConflictToneClean:
		bg, border := p.HealthOK.Alpha(0.10), p.HealthOK.Alpha(0.28)
		textColor := p.TextPrimary
		if !p.Dark {
			bg, border = p.HealthOK.Alpha(0.08), p.HealthOK.Alpha(0.26)
		}
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(8, 11), s.Gap(8), s.Align(s.Center), s.Radius(8),
			s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
		).Children(func() {
			vecCheckCircle(p.HealthOK)
			ui.Text(summary.Text).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(textColor))
		})
	case app.ConflictToneWarn:
		fg, bg, border := dialogToneColors(p, toneWarn)
		textColor := fg
		if !p.Dark {
			textColor = p.BannerWarnText
			bg, border = p.BannerWarnBg, p.BannerWarnBorder
		}
		row := ui.Row().Style(
			s.Width(s.Fill), s.Padding(9, 12), s.Gap(8), s.Align(s.Start), s.Radius(8),
			s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
		)
		if summary.Tooltip != "" {
			row.Tooltip(summary.Tooltip)
		}
		row.Children(func() {
			ui.Box().Style(s.Padding(1, 0, 0, 0), s.NoShrink(true)).Children(func() {
				vecWarnTriangle(fg)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Text(summary.Text).Style(s.Width(s.Fill), s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(textColor))
				if files := app.FormatConflictFilesInline(summary.Files, 3); files != "" {
					ui.Text(files).Style(s.Width(s.Fill), s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta),
						s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"))
				}
			})
		})
	case app.ConflictToneNeutral:
		dialogNote(p, summary.Text)
	}
}

func checkoutDialog(p theme.Palette, read func() *ViewModel, act Actions, d ActionDialog, reapply *ui.Signal[bool], selectedBranch *ui.Signal[string], closeDialog func(), submit func(ActionInput)) {
	vm := read()
	blocked := actionsBlocked(vm)
	label := d.Target.Name
	if label == "" {
		if tag, ok := strings.CutPrefix(d.Base, "refs/tags/"); ok {
			label = tag
		} else {
			label = shortHash(d.Base, 7)
		}
	}
	dirty := len(vm.Changes) > 0 || checkedOutDirty(*vm)
	if d.Kind == ActionJumpWorktree {
		if d.Target.IsRemote {
			_, label, _ = strings.Cut(label, "/")
		}
		dialogHeader(p, "Branch Active in Worktree", "", toneAccent, vecBranch, false, closeDialog)
		dialogBody(p, read, true, func() {
			dialogTargetCard(p, func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					vecBranch(p.Accent)
					ui.Text(label).Tooltip(label).Style(s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontBodySm),
						s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
					Badge(p, remotepath.Base(d.WorktreePath), p.WorktreeBadge, p.WorktreeBadgeBg)
				})
				ui.Text(d.WorktreePath).Tooltip(d.WorktreePath).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption),
					s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
			})
			dialogNote(p, "Git only allows a branch to be checked out in one worktree at a time.")
		})
		actionFooter(p, closeDialog, func() {
			modalActionButton(p, "Jump to Worktree", BtnPrimary, blocked || act.SelectWorktree == nil, func() {
				act.SelectWorktree(vm.SelectedRepoPath, d.WorktreePath)
				closeDialog()
			})
		})
		return
	}
	if d.Kind == ActionStashSwitch {
		if reapply == nil {
			reapply = ui.NewSignal(vm.uiDefaults().StashSwitchReapply)
		}
		dialogHeader(p, "Uncommitted Changes", "", toneWarn, vecStash, false, closeDialog)
		dialogBody(p, read, true, func() {
			current := cmp.Or(checkedOutBranch(*vm), "HEAD")
			dialogTargetCard(p, func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					Badge(p, current, p.TextPrimary, p.BgControl)
					vecRight(p.TextMuted)
					Badge(p, label, p.Accent, p.AccentSubtle)
					if n := len(vm.Changes); n > 0 {
						ui.Spacer()
						Badge(p, fmt.Sprintf("%d modified", n), p.HealthWarn, p.HealthWarn.Alpha(0.14))
					}
				})
			})
			ui.Checkbox(reapply, "Reapply changes after switching").Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
			ui.DynamicOn(reapply.Get, func(on bool) {
				if on {
					dialogNote(p, "Your local edits (including untracked files) will be stashed, switched, and reapplied. If conflicts occur, the stash is preserved.")
				} else {
					dialogNote(p, "Your local edits (including untracked files) will be stashed before switching.")
				}
			})
		})
		actionFooter(p, closeDialog, func() {
			btnLabel := "Stash & Switch"
			if reapply.Get() {
				btnLabel = "Stash & Reapply"
			}
			modalActionButton(p, btnLabel, BtnPrimary, blocked, func() { submit(ActionInput{Option: reapply.Get()}) })
		})
		return
	}
	hasBranches := len(d.Branches) > 0
	if selectedBranch == nil {
		initialChoice := ""
		if hasBranches {
			initialChoice = cmp.Or(d.Branches[0].FullRef, d.Branches[0].Name)
		}
		selectedBranch = ui.NewSignal(initialChoice)
	}
	title, subtitle, icon := "Checkout Commit", label, vecAllCommits
	switch {
	case strings.HasPrefix(d.Base, "refs/tags/"):
		title, icon = "Checkout Tag", vecTag
	case hasBranches:
		title, subtitle, icon = "Checkout Branch", label, vecBranch
		if len(d.Branches) == 1 {
			subtitle = d.Branches[0].Name
		}
	}
	dialogHeader(p, title, subtitle, toneAccent, icon, false, closeDialog)
	dialogBody(p, read, true, func() {
		commit := d.Commit
		if vm.ActionDialog != nil {
			commit = vm.ActionDialog.Commit
		}
		dialogTargetCard(p, func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				telemetryNum(p, cmp.Or(commitShortHash(commit), label), p.Accent)
				if commit.Author != "" {
					ui.Spacer()
					ui.Text(commit.Author+" · "+fullHistoryDate(commit.Date)).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted),
						s.SingleLine(true), s.Ellipsis("…"))
				}
			})
			if commit.Subject != "" {
				ui.Text(commit.Subject).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary),
					s.SingleLine(true), s.Ellipsis("…"))
			}
		})
		if hasBranches {
			renderChoice := func(value, accessLabel, name, badgeText, desc string, badgeFG, badgeBG s.Color, monoName bool) {
				selected := func() bool { return selectedBranch.Get() == value }
				ui.RadioBase(selectedBranch, value).Label(accessLabel).
					Style(s.Width(s.Fill), s.Direction(s.Vertical), s.Align(s.Start), s.Gap(3), s.Padding(9, 12), s.Radius(8), s.BorderWidth(1),
						s.Cursor(s.CursorPointer), controlTransition(),
						s.BorderColor(p.BorderHairline), s.Hover(s.Background(p.BgHover), s.BorderColor(p.BorderStrong)),
						s.Checked(s.BorderColor(p.Accent), s.Background(p.AccentSubtle))).
					Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.DynamicOn(selected, func(on bool) {
								ring, fill := p.BorderStrong, s.Transparent
								if on {
									ring, fill = p.Accent, p.Accent
								}
								ui.Box().Style(s.Width(13), s.Height(13), s.Radius(6.5), s.NoShrink(true), s.BorderWidth(1.5),
									s.BorderColor(ring), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									if on {
										ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(fill))
									}
								})
							})
							nameEl := ui.Text(name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold),
								s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
							if monoName {
								nameEl.Style(s.Font(theme.FontMono))
							}
							if badgeText != "" {
								Badge(p, badgeText, badgeFG, badgeBG)
							}
						})
						ui.Text(desc).Style(s.Margin(0, 0, 0, 21), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
							s.SingleLine(true), s.Ellipsis("…"))
					})
			}
			ui.RadioGroup(func() {
				for _, b := range d.Branches {
					choiceVal := cmp.Or(b.FullRef, b.Name)
					badgeText, badgeFG, badgeBG := "Local", p.Accent, p.AccentSubtle
					desc := fmt.Sprintf("Switches HEAD to branch '%s'.", b.Name)
					if b.IsRemote {
						badgeText, badgeFG, badgeBG = "Remote", p.HostRemote, p.HostRemoteSubtle
						desc = fmt.Sprintf("Creates and tracks local branch '%s'.", app.CheckoutLocalName(b))
					}
					if held := branchWorktree(*vm, b); held != "" {
						badgeText, badgeFG, badgeBG = "Worktree", p.WorktreeBadge, p.WorktreeBadgeBg
						desc = fmt.Sprintf("Active in worktree '%s' — jumps there.", remotepath.Base(held))
					}
					renderChoice(choiceVal, "Checkout branch "+b.Name, b.Name, badgeText, desc, badgeFG, badgeBG, true)
				}
				renderChoice("", "Checkout detached HEAD", "Detached HEAD", cmp.Or(commitShortHash(commit), label),
					"Enters detached HEAD state at this commit.", p.TextMuted, p.BgControl, false)
			}).Style(s.Direction(s.Vertical), s.Gap(6))
		} else {
			dialogNote(p, "Enters detached HEAD state. Create a branch to keep new commits.")
		}
		ui.Show(func() bool { return dirty && selectedBranch.Get() == "" }, func() {
			message := "Working tree has uncommitted changes — commit or stash first."
			if n := len(vm.Changes); n > 0 {
				message = fmt.Sprintf("Working tree has %d uncommitted changes — commit or stash first.", n)
			}
			dialogCallout(p, toneWarn, message)
		})
	})
	actionFooter(p, closeDialog, func() {
		compact := p
		compact.FontBodySm = min(p.FontBodySm, 13)
		modalActionButton(compact, "New Branch Here…", BtnSecondary, blocked || act.OpenActionDialog == nil, func() {
			act.OpenActionDialog(ActionDialog{Kind: ActionNewBranch, Base: d.Base})
		}).Style(s.Padding(0, 8))
		choice := selectedBranch.Get()
		btnLabel := "Checkout (Detached HEAD)"
		btnDisabled := blocked || dirty
		if choice != "" {
			btnLabel = "Checkout Branch"
			btnDisabled = blocked
			for _, b := range d.Branches {
				if cmp.Or(b.FullRef, b.Name) == choice && b.IsRemote {
					btnLabel = "Checkout & Track"
					break
				}
			}
		}
		modalActionButton(compact, btnLabel, BtnPrimary, btnDisabled, func() { submit(ActionInput{Text: choice}) }).
			Style(s.Padding(0, 8))
	})
}

func ErrorDetailModal(palette func() theme.Palette, toast *ToastMessage, open *ui.Signal[bool]) {
	errorDetailModal(palette, toast, open, nil)
}

func errorDetailModal(palette func() theme.Palette, toast *ToastMessage, open *ui.Signal[bool], onAction func(app.GitErrorActionKind)) {
	text := toastCopyText(toast)
	ctx := ui.Current()
	var footerActions func(theme.Palette, func())
	if toast != nil && len(toast.Actions) > 0 && onAction != nil {
		actions := toast.Actions
		footerActions = func(p theme.Palette, closeDialog func()) {
			for i, action := range actions {
				a := action
				variant := BtnSecondary
				if i == 0 {
					variant = BtnPrimary
				}
				modalActionButton(p, a.Label, variant, false, func() {
					closeDialog()
					onAction(a.Kind)
				})
			}
			ui.Spacer()
		}
	}
	operationReportModal(palette, open, "Error Details", toneDanger, vecWarnTriangle, func() { ctx.WriteClipboard(text) }, footerActions, true, func(p theme.Palette, _ func()) {
		if toast != nil && strings.TrimSpace(toast.Hint) != "" {
			dialogCallout(p, toneWarn, toast.Hint)
		}
		dialogTargetCard(p, func() {
			ui.Text(text).Selectable().Style(s.Width(s.Fill), s.BreakAll(true), s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta), s.TextColor(p.TextPrimary))
		})
	})
}

func BatchReportModal(palette func() theme.Palette, result *model.BatchResult, open *ui.Signal[bool], selectRepo func(string)) {
	type reportItem struct {
		idx  int
		item model.BatchItemResult
	}
	var items []reportItem
	if result != nil {
		for _, item := range result.Items {
			if item.Error == "" && !item.Skipped {
				continue
			}
			items = append(items, reportItem{idx: len(items), item: item})
		}
	}
	operationReportModal(palette, open, "Batch Report", toneWarn, vecWarnTriangle, nil, nil, false, func(p theme.Palette, closeDialog func()) {
		ui.List(items, func(entry reportItem) int { return entry.idx }, func(entry reportItem, _ ui.ListRow) {
			item := entry.item
			name := cmp.Or(item.RepoName, remotepath.Base(item.RepoPath))
			status, reason, color := "Failed", item.Error, p.Danger
			if item.Skipped {
				status, reason, color = "Skipped", item.Output, p.HealthWarn
			}
			jump := selectRepo != nil && item.RepoPath != ""
			var row ui.Element
			if jump {
				row = ui.ButtonBase().Label("Open repository "+name).Tooltip(item.RepoPath).OnClick(func() {
					selectRepo(item.RepoPath)
					closeDialog()
				}).Style(s.Direction(s.Vertical), s.Align(s.Start), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)), controlTransition())
			} else {
				row = ui.Column()
			}
			ui.Box().Style(s.Width(s.Fill), s.Padding(0, 0, 8, 0)).Children(func() {
				row.Style(s.Width(s.Fill), s.Gap(5), s.Padding(10, 12), s.Radius(8),
					s.Background(p.BgPane), s.BorderWidth(1), s.BorderColor(p.BorderHairline)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						Badge(p, status, color, color.Alpha(.12))
						fg := p.TextPrimary
						if jump {
							fg = p.Accent
						}
						ui.Text(name).Style(s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold),
							s.TextColor(fg), s.SingleLine(true), s.Ellipsis("…"))
						if jump {
							vecRight(fg)
						}
					})
					ui.Text(reason).Style(s.Width(s.Fill), s.BreakAll(true), s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta), s.TextColor(p.TextSecondary))
				})
			})
		}).EstimatedRowHeight(72).Overscan(4).Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1), s.Padding(12, 18, 4, 18))
	})
}

func operationReportModal(palette func() theme.Palette, open *ui.Signal[bool], title string, tone dialogTone, icon vectorIcon, copyText func(), leadingFooter func(theme.Palette, func()), scrollBody bool, content func(theme.Palette, func())) {
	size := ui.Current().Size()
	closeDialog := func() { open.Set(false) }
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		panel.Label(title).Style(
			s.Width(620), s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(size.Get().Height - 48) }),
			modalPanelChrome(palette),
		)
		ui.DynamicOn(palette, func(p theme.Palette) {
			dialogHeader(p, title, "", tone, icon, true, closeDialog)
			if scrollBody {
				ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(14, 18), s.Gap(8)).Children(func() { content(p, closeDialog) })
				})
			} else {
				content(p, closeDialog)
			}
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 18), s.Gap(8), s.Wrap(true), s.Align(s.Center), s.Justify(s.End), s.NoShrink(true),
				s.Background(modalFooterBg(p)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline)).Children(func() {
				if leadingFooter != nil {
					leadingFooter(p, closeDialog)
				}
				if copyText != nil {
					modalActionButton(p, "Copy", BtnSecondary, false, copyText)
				}
				modalActionButton(p, "Close", BtnSecondary, false, closeDialog)
			})
		})
	})
}
func ResetModal(p theme.Palette, read func() *ViewModel, d ActionDialog, mode *ui.Signal[model.ResetMode], closeDialog func(), submit func(ActionInput)) {
	hash := commitShortHash(d.Commit)
	current := cmp.Or(checkedOutBranch(*ui.Untrack(read)), "HEAD")
	dialogHeader(p, "Reset '"+current+"'", hash, toneWarn, vecReset, false, closeDialog)
	dialogBody(p, read, true, func() {
		dialogTargetCard(p, func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				telemetryNum(p, hash, p.Accent)
				if d.Commit.Author != "" {
					ui.Spacer()
					ui.Text(d.Commit.Author+" · "+fullHistoryDate(d.Commit.Date)).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted),
						s.SingleLine(true), s.Ellipsis("…"))
				}
			})
			ui.Text(d.Commit.Subject).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary),
				s.SingleLine(true), s.Ellipsis("…"))
		})
		ui.RadioGroup(func() {
			for _, option := range []struct {
				mode             model.ResetMode
				name, flag, desc string
				danger           bool
			}{
				{model.ResetSoft, "Soft", "--soft", "Keep all changes staged in the index.", false},
				{model.ResetMixed, "Mixed", "--mixed", "Keep changes in the working tree as unstaged.", false},
				{model.ResetHard, "Hard", "--hard", "Discard all staged and unstaged changes.", true},
			} {
				selected := func() bool { return mode.Get() == option.mode }
				borderCol, bgCol := p.Accent, p.AccentSubtle
				if option.danger {
					borderCol, bgCol = p.Danger.Alpha(0.55), p.Danger.Alpha(0.10)
				}
				ui.RadioBase(mode, option.mode).Label(option.name).
					Style(s.Width(s.Fill), s.Direction(s.Vertical), s.Align(s.Start), s.Gap(3), s.Padding(10, 12), s.Radius(8), s.BorderWidth(1),
						s.Cursor(s.CursorPointer), controlTransition(),
						s.BorderColor(p.BorderHairline), s.Hover(s.Background(p.BgHover), s.BorderColor(p.BorderStrong)),
						s.Checked(s.BorderColor(borderCol), s.Background(bgCol))).
					Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.DynamicOn(selected, func(on bool) {
								ring, fill := p.BorderStrong, s.Transparent
								if on {
									ring, fill = borderCol, borderCol
									if option.danger {
										ring, fill = p.Danger, p.Danger
									}
								}
								ui.Box().Style(s.Width(13), s.Height(13), s.Radius(6.5), s.NoShrink(true), s.BorderWidth(1.5),
									s.BorderColor(ring), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									if on {
										ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(fill))
									}
								})
							})
							ui.Text(option.name).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
							ui.Spacer()
							Badge(p, option.flag, p.TextMuted, p.BgControl)
						})
						ui.Text(option.desc).Style(s.Margin(0, 0, 0, 21), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
					})
			}
		}).Style(s.Direction(s.Vertical), s.Gap(6))
		ui.Show(func() bool { return mode.Get() == model.ResetHard }, func() {
			dialogCallout(p, toneDanger, "Destructive: uncommitted local changes will be permanently discarded.")
		})
	})
	actionFooter(p, closeDialog, func() {
		label, variant := "Reset (Mixed)", BtnPrimary
		switch mode.Get() {
		case model.ResetSoft:
			label = "Reset (Soft)"
		case model.ResetHard:
			label, variant = "Hard Reset", BtnDangerPrimary
		}
		modalActionButton(p, label, variant, actionsBlocked(read()), func() { submit(ActionInput{ResetMode: mode.Get()}) })
	})
}

func mergeModalState(vm *ViewModel, target model.BranchInfo, strategy model.MergeStrategy) (current, held string, needsSwitch, blocked bool) {
	current = checkedOutBranch(*vm)
	held = branchWorktree(*vm, target)
	dirty := len(vm.Changes) != 0 || checkedOutDirty(*vm)
	otherBranch := target.Name != "" && target.Name != current
	needsSwitch = otherBranch && strategy != model.MergeFFOnly
	blocked = target.IsRemote || held != "" || (needsSwitch && dirty)
	return current, held, needsSwitch, blocked
}

func MergeModal(p theme.Palette, read func() *ViewModel, d ActionDialog, strategy *ui.Signal[model.MergeStrategy], closeDialog func(), submit func(ActionInput)) {
	dialogHeader(p, "Merge", "", toneAccent, vecMerge, false, closeDialog)
	dialogBody(p, read, true, func() {
		vm := read()
		current := checkedOutBranch(*vm)
		labelWidth := max(44, p.FontCaption*4.2)
		dialogTargetCard(p, func() {
			row := func(label string, b model.BranchInfo, accent bool, badge string) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(label).Style(s.Width(labelWidth), s.NoShrink(true), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
						s.TextColor(p.TextMuted), s.SingleLine(true))
					iconColor := p.TextSecondary
					if accent {
						iconColor = p.Accent
					}
					vecBranch(iconColor)
					ui.Text(b.Name).Tooltip(b.Name).Style(s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontBodySm),
						s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
					if badge != "" {
						bg := p.BgControl
						if accent {
							bg = p.AccentSubtle
						}
						Badge(p, badge, iconColor, bg)
					}
				})
			}
			srcBadge, dstBadge := "", ""
			if d.Source.IsRemote {
				srcBadge = "remote"
			}
			if d.Target.Name != "" && d.Target.Name == current {
				dstBadge = "current"
			}
			row("Merge", d.Source, false, srcBadge)
			row("Into", d.Target, true, dstBadge)
		})
		sheetFieldLabel(p, "Merge type")
		ui.RadioGroup(func() {
			for _, option := range []struct {
				mode             model.MergeStrategy
				name, flag, desc string
			}{
				{model.MergeDefault, "Default", "git default", "Follow Git's default merge behavior (fast-forward when allowed)."},
				{model.MergeNoFF, "No Fast-Forward", "--no-ff", "Always create a merge commit even when linear."},
				{model.MergeFFOnly, "Fast-Forward Only", "--ff-only", "Fast-forward only; abort if branches have diverged."},
			} {
				selected := func() bool { return strategy.Get() == option.mode }
				ui.RadioBase(strategy, option.mode).Label(option.name).
					Style(s.Width(s.Fill), s.Direction(s.Vertical), s.Align(s.Start), s.Gap(3), s.Padding(10, 12), s.Radius(8), s.BorderWidth(1),
						s.Cursor(s.CursorPointer), controlTransition(),
						s.BorderColor(p.BorderHairline), s.Hover(s.Background(p.BgHover), s.BorderColor(p.BorderStrong)),
						s.Checked(s.BorderColor(p.Accent), s.Background(p.AccentSubtle))).
					Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.DynamicOn(selected, func(on bool) {
								ring, fill := p.BorderStrong, s.Transparent
								if on {
									ring, fill = p.Accent, p.Accent
								}
								ui.Box().Style(s.Width(13), s.Height(13), s.Radius(6.5), s.NoShrink(true), s.BorderWidth(1.5),
									s.BorderColor(ring), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									if on {
										ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(fill))
									}
								})
							})
							ui.Text(option.name).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
							ui.Spacer()
							Badge(p, option.flag, p.TextMuted, p.BgControl)
						})
						ui.Text(option.desc).Style(s.Margin(0, 0, 0, 21), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
					})
			}
		}).Style(s.Direction(s.Vertical), s.Gap(6))
		ui.Dynamic(func() {
			latest := read()
			cur, held, needsSwitch, blocked := mergeModalState(latest, d.Target, strategy.Get())
			if !d.Target.IsRemote && held == "" {
				conflictCheckStatus(p, model.ConflictCheckMerge, strategy.Get(), latest.ActionDialog)
			}
			switch {
			case d.Target.IsRemote:
				dialogCallout(p, toneWarn, "Cannot merge into a remote-tracking branch.")
			case held != "":
				dialogCallout(p, toneWarn, "Branch '"+d.Target.Name+"' is checked out in "+remotepath.Base(held)+".")
			case blocked:
				dialogCallout(p, toneWarn, "Working tree has uncommitted changes — commit or stash before switching to '"+d.Target.Name+"'.")
			case needsSwitch:
				dialogNote(p, "Grove will switch to '"+d.Target.Name+"' before merging.")
			case d.Target.Name != "" && d.Target.Name != cur && strategy.Get() == model.MergeFFOnly:
				dialogNote(p, "Fast-forwards '"+d.Target.Name+"' without switching branches.")
			}
		})
	})
	initialFocus := true
	actionFooter(p, closeDialog, func() {
		vm := read()
		mode := strategy.Get()
		_, _, _, blocked := mergeModalState(vm, d.Target, mode)
		label := "Merge"
		switch mode {
		case model.MergeNoFF:
			label = "Merge (--no-ff)"
		case model.MergeFFOnly:
			label = "Fast-Forward"
		}
		btn := modalActionButton(p, label, BtnPrimary, actionsBlocked(vm) || blocked, func() {
			submit(ActionInput{MergeStrategy: mode})
		})
		if initialFocus {
			initialFocus = false
			btn.AutoFocus()
		}
	})
}

func rebaseModalState(vm *ViewModel, source model.BranchInfo) (current, held string, needsSwitch, blocked bool) {
	current = checkedOutBranch(*vm)
	held = branchWorktree(*vm, source)
	dirty := len(vm.Changes) != 0 || checkedOutDirty(*vm)
	needsSwitch = source.Name != "" && source.Name != current
	blocked = source.IsRemote || held != "" || (needsSwitch && dirty)
	return current, held, needsSwitch, blocked
}

func RebaseModal(p theme.Palette, read func() *ViewModel, d ActionDialog, closeDialog func(), submit func(ActionInput)) {
	dialogHeader(p, "Rebase", "", toneAccent, vecRebase, false, closeDialog)
	dialogBody(p, read, true, func() {
		vm := read()
		current := checkedOutBranch(*vm)
		labelWidth := max(44, p.FontCaption*4.2)
		dialogTargetCard(p, func() {
			row := func(label string, b model.BranchInfo, accent bool, badge string) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(label).Style(s.Width(labelWidth), s.NoShrink(true), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
						s.TextColor(p.TextMuted), s.SingleLine(true))
					iconColor := p.TextSecondary
					if accent {
						iconColor = p.Accent
					}
					vecBranch(iconColor)
					ui.Text(b.Name).Tooltip(b.Name).Style(s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontBodySm),
						s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
					if badge != "" {
						bg := p.BgControl
						if accent {
							bg = p.AccentSubtle
						}
						Badge(p, badge, iconColor, bg)
					}
				})
			}
			srcBadge, ontoBadge := "", ""
			if d.Source.Name != "" && d.Source.Name == current {
				srcBadge = "current"
			}
			if d.Target.IsRemote {
				ontoBadge = "remote"
			} else if d.Target.Name != "" && d.Target.Name == current {
				ontoBadge = "current"
			}
			row("Rebase", d.Source, true, srcBadge)
			row("Onto", d.Target, false, ontoBadge)
		})
		ui.Dynamic(func() {
			latest := read()
			_, held, needsSwitch, blocked := rebaseModalState(latest, d.Source)
			if !d.Source.IsRemote && held == "" {
				conflictCheckStatus(p, model.ConflictCheckRebase, "", latest.ActionDialog)
			}
			switch {
			case d.Source.IsRemote:
				dialogCallout(p, toneWarn, "Cannot rebase a remote-tracking branch.")
			case held != "":
				dialogCallout(p, toneWarn, "Branch '"+d.Source.Name+"' is checked out in "+remotepath.Base(held)+".")
			case blocked:
				dialogCallout(p, toneWarn, "Working tree has uncommitted changes — commit or stash before switching to '"+d.Source.Name+"'.")
			case needsSwitch:
				dialogNote(p, "Grove will switch to '"+d.Source.Name+"' before rebasing.")
			}
		})
	})
	initialFocus := true
	actionFooter(p, closeDialog, func() {
		vm := read()
		_, _, _, blocked := rebaseModalState(vm, d.Source)
		btn := modalActionButton(p, "Rebase", BtnPrimary, actionsBlocked(vm) || blocked, func() {
			submit(ActionInput{})
		})
		if initialFocus {
			initialFocus = false
			btn.AutoFocus()
		}
	})
}

func CommitOpModal(p theme.Palette, read func() *ViewModel, d ActionDialog, closeDialog func(), submit func(ActionInput)) {
	isRevert := d.Kind == ActionRevert
	title, btnLabel, tone, icon, checkKind := "Cherry-Pick Commit", "Cherry-Pick", toneAccent, vecAllCommits, model.ConflictCheckCherryPick
	if isRevert {
		title, btnLabel, tone, icon, checkKind = "Revert Commit", "Revert", toneWarn, vecReset, model.ConflictCheckRevert
	}
	hash := cmp.Or(commitShortHash(d.Commit), shortHash(d.Base, 7))
	current := cmp.Or(checkedOutBranch(*ui.Untrack(read)), "HEAD")
	dialogHeader(p, title, "on "+current, tone, icon, false, closeDialog)
	dialogBody(p, read, true, func() {
		dialogTargetCard(p, func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				telemetryNum(p, hash, p.Accent)
				if d.Commit.Author != "" {
					ui.Spacer()
					ui.Text(d.Commit.Author+" · "+fullHistoryDate(d.Commit.Date)).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted),
						s.SingleLine(true), s.Ellipsis("…"))
				}
			})
			if d.Commit.Subject != "" {
				ui.Text(d.Commit.Subject).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary),
					s.SingleLine(true), s.Ellipsis("…"))
			}
		})
		ui.Dynamic(func() {
			conflictCheckStatus(p, checkKind, "", read().ActionDialog)
		})
		if isRevert {
			dialogNote(p, "Creates a new commit on '"+current+"' that undoes the changes from "+hash+".")
		} else {
			dialogNote(p, "Applies the changes from "+hash+" onto '"+current+"'.")
		}
	})
	initialFocus := true
	actionFooter(p, closeDialog, func() {
		btn := modalActionButton(p, btnLabel, BtnPrimary, actionsBlocked(read()), func() {
			submit(ActionInput{})
		})
		if initialFocus {
			initialFocus = false
			btn.AutoFocus()
		}
	})
}

func pushModalSelection(vm *ViewModel, branchName, targetKey string, pushAllTags, forcePush bool) (diff.PushOptions, model.BranchInfo, app.PushTarget, bool) {
	if vm == nil || branchName == "" {
		return diff.PushOptions{}, model.BranchInfo{}, app.PushTarget{}, false
	}
	br, ok := app.DefaultPushBranch(vm.Branches, branchName)
	if !ok {
		return diff.PushOptions{}, model.BranchInfo{}, app.PushTarget{}, false
	}
	targets := app.PushTargetsForBranch(br, vm.Branches, vm.DefaultRemote)
	if len(targets) == 0 {
		return diff.PushOptions{}, br, app.PushTarget{}, false
	}
	chosen := targets[0]
	for _, t := range targets {
		if t.Key() == targetKey {
			chosen = t
			break
		}
	}
	return app.BuildPushOptions(br, chosen, pushAllTags, forcePush), br, chosen, true
}

func pushRouteRow(
	p theme.Palette,
	rowLabel, accessLabel, tooltip string,
	icon func(s.Color) ui.Element,
	iconColor s.Color,
	disabled bool,
	labelWidth float32,
	buildMenu func(*ui.Menu),
	value func(),
	meta func(),
) ui.Element {
	if disabled {
		iconColor = p.TextMuted
	}
	btn := ui.ButtonBase().Label(accessLabel).Disabled(disabled).
		Style(
			s.Width(s.Fill), s.Height(max(36, p.SearchHeight+12)), s.Padding(0, 10), s.Gap(8),
			s.Align(s.Center), s.Radius(theme.RadiusMd-1), s.Background(s.Transparent),
			s.Cursor(s.CursorPointer), controlTransition(),
			s.Hover(s.Background(p.BgHover)),
			s.Pressed(s.Background(p.BgPressed)),
		)
	if tooltip != "" {
		btn.Tooltip(tooltip)
	}
	if buildMenu != nil && !disabled {
		btn.Menu(buildMenu)
	}
	return btn.Children(func() {
		ui.Text(rowLabel).Style(
			s.Width(labelWidth), s.NoShrink(true), s.FontSize(p.FontCaption),
			s.FontWeight(s.Medium), s.TextColor(p.TextMuted), s.SingleLine(true),
		)
		ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			icon(iconColor)
		})
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6)).Children(value)
		if meta != nil {
			meta()
		}
		vecUpDown(p.TextMuted)
	})
}

func pushModalHeader(p theme.Palette, vm *ViewModel, forcePush *ui.Signal[bool], closeDialog func()) {
	repoName := ""
	if vm.SelectedRepo != nil {
		repoName = vm.SelectedRepo.Name
	}
	wtName := ""
	if vm.SelectedWorktree != nil && !vm.SelectedWorktree.IsMain {
		wtName = remotepath.Base(vm.SelectedWorktree.Path)
	}
	scopeText := repoName
	if wtName != "" {
		if scopeText != "" && scopeText != wtName {
			scopeText += " / " + wtName
		} else {
			scopeText = wtName
		}
	}
	remoteHost := ""
	if vm.SelectedHostKind() != app.HostKindLocal {
		remoteHost = vm.SelectedHostName()
	}

	ui.Row().Style(s.Width(s.Fill), s.Padding(16, 20, 12, 20), s.Gap(10), s.Align(s.Center), s.NoShrink(true)).
		Children(func() {
			ui.DynamicOn(forcePush.Get, func(armed bool) {
				tone := toneAccent
				if armed {
					tone = toneDanger
				}
				dialogIconWell(p, tone, vecPush)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text("Push").Style(
					s.FontSize(p.FontModalTitle), s.FontWeight(s.Semibold),
					s.TextColor(p.TextPrimary), s.SingleLine(true),
				)
				if scopeText != "" || remoteHost != "" {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						if remoteHost != "" {
							Badge(p, remoteHost, p.HostRemote, p.HostRemoteSubtle, s.MaxWidth(120), s.Ellipsis("…")).Tooltip(remoteHost)
						}
						if scopeText != "" {
							ui.Text(scopeText).Tooltip(scopeText).Style(
								s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption),
								s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"),
							)
						}
					})
				}
			})
			MiniAction(p, "", "Close", false, closeDialog, vecClose).Style(s.Width(24), s.Height(24), s.Radius(theme.RadiusMd))
		})
}

func PushModal(
	p theme.Palette,
	read func() *ViewModel,
	selectedBranch *ui.Signal[string],
	selectedTarget *ui.Signal[string],
	syncTarget func(string),
	pushAllTags *ui.Signal[bool],
	forcePush *ui.Signal[bool],
	closeDialog func(),
	submit func(ActionInput),
) {
	pushModalHeader(p, read(), forcePush, closeDialog)
	dialogBody(p, read, true, func() {
		labelWidth := max(46, p.FontCaption*4.4)
		refSize := p.FontMono
		ui.Dynamic(func() {
			vm := read()
			locals := app.LocalPushBranches(vm.Branches)
			curBranchName := selectedBranch.Get()
			_, br, target, ready := pushModalSelection(vm, curBranchName, selectedTarget.Get(), pushAllTags.Get(), forcePush.Get())
			targets := app.PushTargetsForBranch(br, vm.Branches, vm.DefaultRemote)

			// Unified recessed Push Route card (Branch -> To) with concentric hover rows.
			ui.Column().Style(
				s.Width(s.Fill), s.Padding(3), s.Radius(theme.RadiusMd+2),
				s.Background(p.BgPane), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
				s.Shadow(insetShadowFor(p)),
			).Children(func() {
				// Source branch picker row
				pushRouteRow(
					p, "Branch", "Push branch", curBranchName, vecBranch, p.Accent,
					len(locals) == 0, labelWidth,
					func(m *ui.Menu) {
						for _, item := range locals {
							local := item
							name := app.PushLocalBranchName(local)
							subParts := make([]string, 0, 4)
							if local.IsCurrent {
								subParts = append(subParts, "current worktree")
							}
							if local.Ahead > 0 {
								subParts = append(subParts, fmt.Sprintf("↑%d", local.Ahead))
							}
							if local.Behind > 0 {
								subParts = append(subParts, fmt.Sprintf("↓%d", local.Behind))
							}
							if local.Upstream != "" {
								subParts = append(subParts, local.Upstream)
							}
							mi := m.Item(name).Radio(name == curBranchName).OnClick(func() {
								selectedBranch.Set(name)
								syncTarget(name)
							})
							if len(subParts) > 0 {
								mi.Subtitle(strings.Join(subParts, ", "))
							}
						}
					},
					func() {
						text, fg := curBranchName, p.TextPrimary
						if text == "" {
							text, fg = "Select a local branch…", p.TextMuted
						} else if len(locals) == 0 {
							fg = p.TextMuted
						}
						ui.Text(text).Style(
							s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(refSize),
							s.TextColor(fg), s.SingleLine(true), s.Ellipsis("…"),
						)
					},
					func() {
						if !ready {
							return
						}
						if br.Ahead > 0 {
							Badge(p, fmt.Sprintf("↑%d", br.Ahead), p.Ahead, p.Ahead.Alpha(0.14))
						}
						if br.Behind > 0 {
							Badge(p, fmt.Sprintf("↓%d", br.Behind), p.Behind, p.BehindBg)
						}
					},
				)

				ui.Box().Style(s.Width(s.Fill), s.Padding(2, 10)).Children(func() {
					HairlineH(p)
				})

				// Destination picker row
				targetTip := ""
				if ready {
					targetTip = target.DisplayRef()
				}
				pushRouteRow(
					p, "To", "Push destination", targetTip, vecRemoteGlobe, p.TextSecondary,
					!ready || len(targets) == 0, labelWidth,
					func(m *ui.Menu) {
						for i, item := range targets {
							t := item
							if i == 1 {
								m.Separator()
							}
							sub := "existing remote branch"
							switch {
							case t.IsDefault && t.CreatesNew && t.SetUpstream:
								sub = "default, creates remote branch and sets upstream (-u)"
							case t.IsDefault && !t.CreatesNew:
								sub = "default tracked upstream"
							case t.CreatesNew:
								sub = "creates remote branch"
							}
							m.Item(t.DisplayRef()).Subtitle(sub).Radio(t.Key() == target.Key()).OnClick(func() {
								selectedTarget.Set(t.Key())
							})
						}
					},
					func() {
						if !ready {
							ui.Text("Select destination…").Style(
								s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(refSize),
								s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"),
							)
							return
						}
						if target.Remote != "" && target.RemoteBranch != "" {
							ui.Spans([]ui.Span{
								{Text: target.Remote + "/", Style: s.TextColor(p.TextSecondary)},
								{Text: target.RemoteBranch, Style: s.TextColor(p.TextPrimary)},
							}).Style(
								s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(refSize),
								s.SingleLine(true), s.Ellipsis("…"),
							)
							return
						}
						ui.Text(target.DisplayRef()).Style(
							s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(refSize),
							s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"),
						)
					},
					func() {
						if !ready {
							return
						}
						switch {
						case target.CreatesNew && target.SetUpstream:
							Badge(p, "new (-u)", p.Accent, p.AccentSubtle)
						case target.CreatesNew:
							Badge(p, "new", p.Accent, p.AccentSubtle)
						case target.IsDefault:
							ui.Text("default").Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.NoShrink(true))
						}
					},
				)
			})

			switch {
			case len(locals) == 0:
				dialogCallout(p, toneWarn, "No local branches available to push.")
			case !ready:
				dialogCallout(p, toneWarn, "HEAD is detached in this worktree — choose a local branch above to push.")
			case br.Behind > 0 && target.IsDefault && !forcePush.Get():
				dialogCallout(p, toneWarn, fmt.Sprintf("'%s' is %d commit(s) behind %s — pull first, or enable Force push.", br.Name, br.Behind, target.DisplayRef()))
			case !target.IsDefault && target.RemoteBranch != app.PushLocalBranchName(br):
				dialogNote(p, fmt.Sprintf("Pushes '%s' to '%s' without changing upstream tracking.", br.Name, target.DisplayRef()))
			}
		})

		// Unified flush options aligned to the modal's 20px horizontal rail.
		ui.Column().Style(s.Width(s.Fill), s.Padding(2, 0, 0, 0), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinHeight(26), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Checkbox(pushAllTags, "Push all tags").Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
				ui.Spacer()
				ui.Text("--tags").Style(s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta), s.TextColor(p.TextMuted), s.NoShrink(true))
			})
			dangerTheme := p.UITheme()
			dangerTheme.Accent = p.Danger
			dangerTheme.AccentHover = p.Danger
			dangerTheme.AccentPressed = p.Danger
			dangerTheme.Focus = p.Danger.Alpha(0.55)
			if p.Dark {
				dangerTheme.AccentText = p.AccentText
			} else {
				dangerTheme.AccentText = p.TextInverse
			}
			ui.Row().Style(s.Width(s.Fill), s.MinHeight(26), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Themed(dangerTheme).Style(s.Background(s.Transparent)).Children(func() {
					ui.Checkbox(forcePush, "Force push").FocusRingColor(p.Danger.Alpha(0.55)).Style(
						s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary),
					)
				})
				ui.Spacer()
				ui.Text("--force-with-lease").Style(
					s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta), s.NoShrink(true),
					s.Dynamic(func() s.Attr {
						if forcePush.Get() {
							return s.TextColor(p.Danger)
						}
						return s.TextColor(p.TextMuted)
					}),
				)
			})
			ui.Show(forcePush.Get, func() {
				dialogCallout(p, toneDanger, "Rewrites remote history only if it matches your last fetch.")
			})
		})
	})
	initialFocus := true
	actionFooter(p, closeDialog, func() {
		vm := read()
		opts, _, _, ready := pushModalSelection(vm, selectedBranch.Get(), selectedTarget.Get(), pushAllTags.Get(), forcePush.Get())
		label, variant := "Push", BtnPrimary
		if forcePush.Get() {
			label, variant = "Force Push", BtnDangerPrimary
		}
		btn := modalActionButton(p, label, variant, actionsBlocked(vm) || !ready, func() {
			submit(ActionInput{PushOptions: opts})
		})
		if initialFocus {
			initialFocus = false
			btn.AutoFocus()
		}
	})
}

func QuickInputModal(p theme.Palette, read func() *ViewModel, d ActionDialog, value *ui.Signal[string], check *ui.Signal[bool], closeDialog func(), submit func(ActionInput)) {
	title, context, fieldLabel, placeholder, label, checkLabel := "", "", "", "", "", ""
	icon := vecBranch
	switch d.Kind {
	case ActionNewBranch:
		title, context, fieldLabel, placeholder, label = "New Branch", "from "+actionRefLabel(d), "Branch name", "feature/my-branch", "Create Branch"
		checkLabel = "Checkout new branch"
	case ActionRenameBranch:
		title, context, fieldLabel, placeholder, label = "Rename Branch", d.Target.Name, "New branch name", "New branch name", "Rename"
	case ActionSaveStash:
		title, fieldLabel, placeholder, label = "Save Stash", "Message (optional)", "Stash message (optional)", "Stash"
		checkLabel = "Include untracked files (-u)"
		icon = vecStash
		if d.File != "" {
			context = remotepath.Base(d.File)
		}
	}
	canSubmit := func() bool {
		return !actionsBlocked(read()) && (d.Kind == ActionSaveStash || strings.TrimSpace(value.Get()) != "")
	}
	send := func() {
		if canSubmit() {
			submit(ActionInput{Text: value.Get(), Option: check.Get()})
		}
	}
	dialogHeader(p, title, context, toneAccent, icon, false, closeDialog)
	dialogBody(p, read, true, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			sheetFieldLabel(p, fieldLabel)
			ui.TextInput(value).Placeholder(placeholder).OnSubmit(send).AutoFocus().Label(placeholder).
				Style(s.Width(s.Fill), sheetInputStyle(p))
		})
		if checkLabel != "" {
			ui.Checkbox(check, checkLabel).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
		}
	})
	actionFooter(p, closeDialog, func() {
		modalActionButton(p, label, BtnPrimary, !canSubmit(), send)
	})
}

func sheetFieldLabel(p theme.Palette, label string) ui.Element {
	return ui.Text(label).Style(s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(p.TextSecondary))
}

func sheetInputStyle(p theme.Palette) s.Attr {
	border := p.BorderStrong
	if p.Dark {
		border = s.RGBA(255, 255, 255, 0.11)
	}
	return s.Of(
		s.Height(max(30, p.SearchHeight+6)), s.MinWidth(0), s.Padding(0, 10),
		s.Background(p.BgInput), s.BorderWidth(1), s.BorderColor(border),
		s.Shadow(insetShadowFor(p)), s.Radius(theme.RadiusMd), s.FontSize(p.FontBodySm),
		s.Hover(s.BorderColor(p.BorderStrong)),
	)
}

func sheetTextAreaStyle(p theme.Palette) s.Attr {
	border := p.BorderStrong
	if p.Dark {
		border = s.RGBA(255, 255, 255, 0.11)
	}
	return s.Of(
		s.Width(s.Fill), s.MinHeight(0), s.Padding(8, 10),
		s.Background(p.BgInput), s.BorderWidth(1), s.BorderColor(border),
		s.Shadow(insetShadowFor(p)), s.Radius(theme.RadiusMd), s.FontSize(p.FontBodySm),
		s.Hover(s.BorderColor(p.BorderStrong)),
	)
}

func CreateTagModal(p theme.Palette, read func() *ViewModel, d ActionDialog, name, note *ui.Signal[string], push *ui.Signal[bool], closeDialog func(), submit func(ActionInput)) {
	canSubmit := func() bool { return !actionsBlocked(read()) && strings.TrimSpace(name.Get()) != "" }
	send := func() {
		if canSubmit() {
			submit(ActionInput{Text: name.Get(), SecondaryText: note.Get(), Option: push.Get()})
		}
	}
	dialogHeader(p, "Create Tag", "at "+cmp.Or(actionRefLabel(d), "HEAD"), toneAccent, vecTag, false, closeDialog)
	dialogBody(p, read, true, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			sheetFieldLabel(p, "Tag name")
			ui.TextInput(name).Placeholder("v1.0.0").OnSubmit(send).AutoFocus().Label("Tag name").
				Style(s.Width(s.Fill), sheetInputStyle(p))
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				sheetFieldLabel(p, "Annotation message (optional)").Style(s.Grow(1), s.MinWidth(0))
				ui.Dynamic(func() {
					if strings.TrimSpace(note.Get()) == "" {
						Badge(p, "Lightweight", p.TextMuted, p.BgControl)
					} else {
						Badge(p, "Annotated (-a)", p.Accent, p.AccentSubtle)
					}
				})
			})
			ui.TextArea(note).Lines(2, 4).Placeholder("Leave empty for lightweight tag, or enter release notes…").
				Label("Annotation message").Style(sheetTextAreaStyle(p))
		})
		ui.Checkbox(push, "Push tag to "+cmp.Or(read().DefaultRemote, "origin")).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
	})
	actionFooter(p, closeDialog, func() {
		label := "Create Tag"
		if push.Get() {
			label = "Create & Push"
		}
		modalActionButton(p, label, BtnPrimary, !canSubmit(), send)
	})
}

func DeleteTagModal(p theme.Palette, read func() *ViewModel, d ActionDialog, remote *ui.Signal[bool], closeDialog func(), submit func(ActionInput)) {
	remoteName := cmp.Or(read().DefaultRemote, "origin")
	dialogHeader(p, "Delete Tag", "", toneDanger, vecTag, false, closeDialog)
	dialogBody(p, read, true, func() {
		dialogTargetCard(p, func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				vecTag(p.TextSecondary)
				ui.Text(d.Tag.Name).Tooltip(d.Tag.Name).Style(s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono),
					s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
				if d.Tag.HeadSHA != "" {
					telemetryNum(p, shortHash(d.Tag.HeadSHA, 7), p.Accent)
				}
				if rel := formatRelativeTime(d.Tag.Date); rel != "" {
					ui.Text(rel).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.NoShrink(true))
				}
			})
			if subject := strings.TrimSpace(d.Tag.Subject); subject != "" {
				ui.Text(subject).Tooltip(subject).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
					s.SingleLine(true), s.Ellipsis("…"))
			}
		})
		dialogOptionBox(p, toneWarn, remote.Get, func() {
			ui.Checkbox(remote, "Also delete from "+remoteName).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
			ui.Show(remote.Get, func() {
				textCol := p.HealthWarn
				if !p.Dark {
					textCol = p.BannerWarnText
				}
				ui.Text("Updates "+remoteName+" immediately and affects collaborators.").Style(
					s.Margin(0, 0, 0, 22), s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(textCol))
			})
		})
	})
	actionFooter(p, closeDialog, func() {
		modalActionButton(p, "Delete Tag", BtnDangerPrimary, actionsBlocked(read()), func() { submit(ActionInput{Option: remote.Get()}) }).AutoFocus()
	})
}

func actionRefLabel(d ActionDialog) string {
	if d.Commit.Hash != "" {
		return commitShortHash(d.Commit)
	}
	return strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(d.Base, "refs/heads/"), "refs/remotes/"), "refs/tags/")
}

func DeleteBranchModal(p theme.Palette, read func() *ViewModel, d ActionDialog, remoteRef string, force, deleteRemote *ui.Signal[bool], closeDialog func(), submit func(ActionInput)) {
	unmerged := func() bool {
		current := read().ActionDialog
		return current != nil && current.Unmerged
	}
	remoteLabel := strings.TrimPrefix(remoteRef, "refs/remotes/")
	dialogHeader(p, "Delete Branch", "", toneDanger, vecTrash, false, closeDialog)
	dialogBody(p, read, true, func() {
		dialogTargetCard(p, func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				vecBranch(p.TextSecondary)
				ui.Text(d.Target.Name).Tooltip(d.Target.Name).Style(s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono),
					s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
				if d.Target.Ahead > 0 {
					Badge(p, fmt.Sprintf("↑%d", d.Target.Ahead), p.HealthWarn, p.HealthWarn.Alpha(0.14))
				}
				if d.Target.HeadSHA != "" {
					telemetryNum(p, shortHash(d.Target.HeadSHA, 7), p.Accent)
				}
			})
			if subject := strings.TrimSpace(d.Target.LastCommit); subject != "" {
				ui.Text(subject).Tooltip(subject).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
					s.SingleLine(true), s.Ellipsis("…"))
			}
			if d.Target.Upstream != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
					ui.Text("Upstream").Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
					ui.Text(d.Target.Upstream).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
						s.SingleLine(true), s.Ellipsis("…"))
				})
			}
		})
		ui.DynamicOn(unmerged, func(unsafe bool) {
			if unsafe {
				dialogCallout(p, toneDanger, "Unmerged commits on this branch may become unreachable after deletion.")
				dialogOptionBox(p, toneDanger, force.Get, func() {
					ui.Checkbox(force, "Force delete unmerged branch (-D)").AutoFocus().
						FocusRingColor(p.Danger.Alpha(0.55)).
						Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
				})
				return
			}
			if remoteRef == "" {
				note := "Removes the local branch reference."
				if d.Target.Upstream != "" {
					note = "Removes the local branch only; remote tracking branch is untouched."
				}
				dialogNote(p, note)
			}
		})
		if remoteRef != "" {
			dialogOptionBox(p, toneWarn, deleteRemote.Get, func() {
				ui.Checkbox(deleteRemote, "Also delete remote branch '"+remoteLabel+"'").
					Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
				ui.Show(deleteRemote.Get, func() {
					textCol := p.HealthWarn
					if !p.Dark {
						textCol = p.BannerWarnText
					}
					ui.Text("Deleting '"+remoteLabel+"' updates the remote immediately and affects collaborators.").Style(
						s.Margin(0, 0, 0, 22), s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(textCol))
				})
			})
		}
	})
	actionFooter(p, closeDialog, func() {
		label := "Delete Branch"
		if unmerged() {
			label = "Force Delete (-D)"
		}
		btn := modalActionButton(p, label, BtnDangerPrimary, actionsBlocked(read()) || (unmerged() && !force.Get()),
			func() { submit(ActionInput{Option: force.Get(), DeleteRemote: remoteRef != "" && deleteRemote.Get()}) })
		if !unmerged() {
			btn.AutoFocus()
		}
	})
}

func DropStashConfirm(p theme.Palette, read func() *ViewModel, d ActionDialog, closeDialog func(), submit func(ActionInput)) {
	dialogHeader(p, "Drop "+d.Stash.Ref+"?", "", toneDanger, vecStash, false, closeDialog)
	dialogBody(p, read, true, func() {
		dialogTargetCard(p, func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				Badge(p, d.Stash.Ref, p.Danger, p.Danger.Alpha(0.12))
				if d.Stash.Branch != "" {
					ui.Text(d.Stash.Branch).Style(s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontCaption),
						s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"))
				} else {
					ui.Spacer()
				}
				if rel := formatRelativeTime(d.Stash.Date); rel != "" {
					ui.Text(rel).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.NoShrink(true))
				}
			})
			if msg := strings.TrimSpace(d.Stash.Message); msg != "" {
				ui.Text(msg).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
			}
		})
		dialogNote(p, "Permanently deletes this stash entry and cannot be undone.")
	})
	actionFooter(p, closeDialog, func() {
		modalActionButton(p, "Drop Stash", BtnDangerPrimary, actionsBlocked(read()), func() { submit(ActionInput{}) }).AutoFocus()
	})
}

func actionCallout(p theme.Palette, message string, bg, border, fg s.Color) {
	ui.Box().Style(s.Width(s.Fill), s.Padding(9, 12), s.Radius(8), s.Background(bg), s.BorderWidth(1), s.BorderColor(border)).
		Children(func() { ui.Text(message).Style(s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(fg)) })
}
