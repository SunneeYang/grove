package views

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/branch"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func actionsBlocked(vm *ViewModel) bool {
	return vm.BusyMessage != "" || vm.OperationState.InProgress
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
	width, capPx := float32(420), float32(300)
	var render func(theme.Palette)
	var onEnter func()
	switch d.Kind {
	case ActionBranchDrop:
		width, capPx = 390, 380
		noFF := ui.NewSignal(false)
		render = func(p theme.Palette) { BranchDropModal(p, read, d, noFF, closeDialog, submit) }
	case ActionReset:
		width, capPx = 440, 420
		mode := ui.NewSignal(model.ResetMixed)
		render = func(p theme.Palette) { ResetModal(p, read, d, mode, closeDialog, submit) }
	case ActionDeleteBranch:
		capPx = 380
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
		capPx = 360
		name, note, push := ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal(false)
		render = func(p theme.Palette) { CreateTagModal(p, read, d, name, note, push, closeDialog, submit) }
	case ActionDeleteTag:
		remote := ui.NewSignal(false)
		onEnter = func() {
			if !actionsBlocked(read()) {
				submit(ActionInput{Option: remote.Get()})
			}
		}
		render = func(p theme.Palette) { DeleteTagModal(p, read, d, remote, closeDialog, submit) }
	case ActionGitFlowInit:
		width, capPx = 440, 440
		render = gitFlowInitModal(read, initial, closeDialog, submit)
	case ActionGitFlowStart:
		capPx = 320
		render = gitFlowStartModal(read, d, closeDialog, submit)
	case ActionGitFlowFinish:
		width, capPx = 440, 420
		render = gitFlowFinishModal(read, d, closeDialog, submit)
	case ActionDropStash:
		capPx = 320
		onEnter = func() {
			if !actionsBlocked(read()) {
				submit(ActionInput{})
			}
		}
		render = func(p theme.Palette) { DropStashConfirm(p, read, d, closeDialog, submit) }
	case ActionJumpWorktree, ActionStashSwitch, ActionCheckoutCommit:
		switch d.Kind {
		case ActionJumpWorktree:
			capPx = 240
		case ActionStashSwitch:
			capPx = 260
		case ActionCheckoutCommit:
			capPx = 290
		}
		render = func(p theme.Palette) { checkoutDialog(p, read, act, d, closeDialog, submit) }
	default:
		prefill := ""
		if d.Kind == ActionRenameBranch {
			prefill = d.Target.Name
		}
		value, check := ui.NewSignal(prefill), ui.NewSignal(d.Kind == ActionNewBranch)
		render = func(p theme.Palette) { QuickInputModal(p, read, d, value, check, closeDialog, submit) }
	}
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		if onEnter != nil {
			ui.Shortcut(0, ui.KeyEnter, onEnter)
		}
		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		panel.Style(s.Width(width), s.MaxWidth(s.Fill), s.MaxHeight(func() s.Length { return s.Px(min(capPx, max(280, size.Get().Height-48))) }),
			s.Background(func() s.Color { return palette().BgElevated }), s.Radius(12), s.BorderWidth(1),
			s.BorderColor(func() s.Color { return palette().BorderStrong }),
			s.Shadow(func() []s.BoxShadow { return modalShadowFor(palette()) }), s.Overflow(s.Clip), modalPanelTransition())
		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			ui.Dynamic(func() { render(palette()) })
		})
	})
}

func checkoutDialog(p theme.Palette, read func() *ViewModel, act Actions, d ActionDialog, closeDialog func(), submit func(ActionInput)) {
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
		actionHeader(p, "Branch Already Checked Out", "", closeDialog)
		actionBody(p, read, func() {
			if d.Target.IsRemote {
				_, label, _ = strings.Cut(label, "/")
			}
			ui.Text(fmt.Sprintf("Branch '%s' is currently open in worktree '%s'.", label, filepath.Base(d.WorktreePath))).
				Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
			Badge(p, d.WorktreePath, p.TextSecondary, p.BgPane, s.MaxWidth(360), s.Ellipsis("…")).Tooltip(d.WorktreePath)
		})
		actionFooter(p, closeDialog, func() {
			ActionButton(p, "Jump to Worktree", BtnPrimary, blocked || act.SelectWorktree == nil, func() {
				act.SelectWorktree(vm.SelectedRepoPath, d.WorktreePath)
				closeDialog()
			})
		})
		return
	}
	if d.Kind == ActionStashSwitch {
		actionHeader(p, "Uncommitted Changes", "", closeDialog)
		actionBody(p, read, func() {
			message := fmt.Sprintf("Uncommitted changes conflict with '%s'. Stash them, including untracked files, before switching?", label)
			if n := len(vm.Changes); n > 0 {
				current := cmp.Or(checkedOutBranch(*vm), "HEAD")
				message = fmt.Sprintf("You have %d uncommitted change(s) on '%s'. Stash them, including untracked files, before switching to '%s'?", n, current, label)
			}
			actionCallout(p, message, p.BannerWarnBg, p.BannerWarnBorder, p.BannerWarnText)
		})
		actionFooter(p, closeDialog, func() {
			ActionButton(p, "Stash & Switch", BtnPrimary, blocked, func() { submit(ActionInput{}) })
		})
		return
	}
	title := "Checkout Commit"
	if strings.HasPrefix(d.Base, "refs/tags/") {
		title = "Checkout Tag '" + label + "'"
	}
	actionHeader(p, title, label, closeDialog)
	actionBody(p, read, func() {
		commit := d.Commit
		if vm.ActionDialog != nil {
			commit = vm.ActionDialog.Commit
		}
		ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(4), s.Radius(6), s.Background(p.BgPane),
			s.BorderWidth(1), s.BorderColor(p.BorderHairline)).Children(func() {
			telemetryNum(p, cmp.Or(commitShortHash(commit), label), p.Accent)
			ui.Text(commit.Subject).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			if commit.Author != "" {
				ui.Text(commit.Author+" · "+fullHistoryDate(commit.Date)).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
			}
		})
		ui.Text("Checking out a commit puts this repository in a detached HEAD state.").
			Style(s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
		if dirty {
			message := "Working tree has uncommitted changes — commit or stash first."
			if n := len(vm.Changes); n > 0 {
				message = fmt.Sprintf("Working tree has %d uncommitted changes — commit or stash first.", n)
			}
			actionCallout(p, message, p.BannerWarnBg, p.BannerWarnBorder, p.BannerWarnText)
		}
	})
	actionFooter(p, closeDialog, func() {
		compact := p
		compact.FontBodySm = min(p.FontBodySm, 13)
		ActionButton(compact, "New Branch Here…", BtnSecondary, blocked || act.OpenActionDialog == nil, func() {
			act.OpenActionDialog(ActionDialog{Kind: ActionNewBranch, Base: d.Base})
		}).Style(s.Padding(0, 5))
		ActionButton(compact, "Checkout (Detached HEAD)", BtnPrimary, blocked || dirty, func() { submit(ActionInput{}) }).
			Style(s.Padding(0, 5))
	})
}

func actionHeader(p theme.Palette, title, context string, closeDialog func()) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).
		Children(func() {
			ui.Text(title).Tooltip(title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontModalTitle),
				s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			if context != "" {
				Badge(p, context, p.Accent, p.AccentSubtle, s.MaxWidth(136), s.Ellipsis("…")).Tooltip(context)
			}
			MiniAction(p, "", "Close", false, closeDialog, vecClose)
		})
}

func actionBody(p theme.Palette, read func() *ViewModel, content func()) {
	ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(8)).Children(func() {
			content()
			ui.Dynamic(func() {
				if d := read().ActionDialog; d != nil && d.Error != "" {
					errorBanner(p, d.Error)
				}
			})
		})
	})
}

func actionFooter(p theme.Palette, closeDialog func(), confirm func()) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Justify(s.End),
		s.NoShrink(true), s.Background(p.BgPane), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline)).
		Children(func() {
			ActionButton(p, "Cancel", BtnSecondary, false, closeDialog)
			if confirm != nil {
				ui.Dynamic(confirm)
			}
		})
}

func ErrorDetailModal(palette func() theme.Palette, toast *ToastMessage, open *ui.Signal[bool]) {
	text := toastCopyText(toast)
	ctx := ui.Current()
	operationReportModal(palette, open, "Error Details", func() { ctx.WriteClipboard(text) }, func(p theme.Palette, _ func()) {
		ui.Text(text).Selectable().Style(s.Width(s.Fill), s.BreakAll(true), s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta), s.TextColor(p.TextPrimary))
	})
}

func BatchReportModal(palette func() theme.Palette, result *model.BatchResult, open *ui.Signal[bool], selectRepo func(string)) {
	operationReportModal(palette, open, "Batch Report", nil, func(p theme.Palette, closeDialog func()) {
		for _, item := range result.Items {
			if item.Error == "" && !item.Skipped {
				continue
			}
			name := cmp.Or(item.RepoName, filepath.Base(item.RepoPath))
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
				}).Style(s.Direction(s.Vertical), s.Align(s.Start), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)))
			} else {
				row = ui.Column()
			}
			row.Style(s.Width(s.Fill), s.Gap(5), s.Padding(8, 10), s.Radius(theme.RadiusMd),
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
		}
	})
}

func operationReportModal(palette func() theme.Palette, open *ui.Signal[bool], title string, copyText func(), content func(theme.Palette, func())) {
	size := ui.Current().Size()
	closeDialog := func() { open.Set(false) }
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		panel.Label(title).Style(s.Width(620), s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(size.Get().Height - 48) }),
			s.Background(func() s.Color { return palette().BgElevated }), s.Radius(12), s.BorderWidth(1),
			s.BorderColor(func() s.Color { return palette().BorderStrong }),
			s.Shadow(func() []s.BoxShadow { return modalShadowFor(palette()) }), s.Overflow(s.Clip), modalPanelTransition())
		ui.DynamicOn(palette, func(p theme.Palette) {
			actionHeader(p, title, "", closeDialog)
			ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(8)).Children(func() { content(p, closeDialog) })
			})
			ui.Row().Style(s.Width(s.Fill), s.Padding(10, 16), s.Gap(8), s.Justify(s.End), s.NoShrink(true),
				s.Background(p.BgPane), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline)).Children(func() {
				if copyText != nil {
					ActionButton(p, "Copy", BtnSecondary, false, copyText)
				}
				ActionButton(p, "Close", BtnSecondary, false, closeDialog)
			})
		})
	})
}

func BranchDropModal(p theme.Palette, read func() *ViewModel, d ActionDialog, noFF *ui.Signal[bool], closeDialog func(), submit func(ActionInput)) {
	a, b := d.Source, d.Target
	actionHeader(p, a.Name+"  →  "+b.Name, "", closeDialog)
	actionBody(p, read, func() {
		ui.Dynamic(func() {
			vm := read()
			disabled := actionsBlocked(vm)
			dirty := len(vm.Changes) != 0 || checkedOutDirty(*vm)
			current := checkedOutBranch(*vm)
			switchNote := func(branch model.BranchInfo, remoteTip string, checkout bool) string {
				held := branchWorktree(*vm, branch)
				switch {
				case branch.IsRemote:
					return remoteTip
				case held != "":
					return "Checked out in " + held
				case checkout && branch.Name != current && dirty:
					return "Commit or stash changes before switching branches."
				}
				return ""
			}
			mergeTip := switchNote(b, "Cannot merge into a remote-tracking branch", true)
			rebaseTip := switchNote(a, "Cannot rebase a remote-tracking branch", true)
			button := func(label, mode, tip string) {
				row := ActionButton(p, label, BtnSecondary, disabled || tip != "", func() {
					submit(ActionInput{DropAction: mode, Option: noFF.Get()})
				}).Style(s.Height(max(34, p.SearchHeight)), s.Justify(s.Start), s.Width(s.Fill), s.Overflow(s.Clip))
				if tip == "" {
					tip = label
				}
				row.Tooltip(tip)
			}
			button("Merge '"+a.Name+"' into '"+b.Name+"'…", "merge", mergeTip)
			ui.Checkbox(noFF, "Create merge commit (--no-ff)").Disabled(disabled || mergeTip != "").
				Style(s.Margin(0, 0, 0, 12), s.FontSize(p.FontCaption))
			button("Rebase '"+a.Name+"' on '"+b.Name+"'…", "rebase", rebaseTip)
			if !b.IsRemote {
				button("Fast-Forward '"+b.Name+"' to '"+a.Name+"'", "ff", switchNote(b, "", false))
			}
			var checkout []string
			if !b.IsRemote && b.Name != current {
				checkout = append(checkout, "'"+b.Name+"' for Merge")
			}
			if !a.IsRemote && a.Name != current {
				checkout = append(checkout, "'"+a.Name+"' for Rebase")
			}
			if len(checkout) > 0 {
				note := "Grove will switch to " + strings.Join(checkout, " and ") + "."
				bg, border, fg := p.BgPane, p.BorderHairline, p.TextSecondary
				if dirty {
					note = "Working tree has uncommitted changes. Commit or stash changes before switching branches."
					bg, border, fg = p.BannerWarnBg, p.BannerWarnBorder, p.BannerWarnText
				}
				actionCallout(p, note, bg, border, fg)
			}
		})
	})
	actionFooter(p, closeDialog, nil)
}

func ResetModal(p theme.Palette, read func() *ViewModel, d ActionDialog, mode *ui.Signal[model.ResetMode], closeDialog func(), submit func(ActionInput)) {
	hash := commitShortHash(d.Commit)
	current := cmp.Or(checkedOutBranch(*ui.Untrack(read)), "HEAD")
	actionHeader(p, "Reset '"+current+"' to "+hash, "", closeDialog)
	actionBody(p, read, func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(4), s.Radius(6), s.Background(p.BgPane),
			s.BorderWidth(1), s.BorderColor(p.BorderHairline)).Children(func() {
			telemetryNum(p, hash, p.Accent)
			ui.Text(d.Commit.Subject).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary),
				s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(d.Commit.Author+" · "+fullHistoryDate(d.Commit.Date)).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
		})
		ui.RadioGroup(func() {
			for _, option := range []struct {
				mode       model.ResetMode
				name, desc string
			}{
				{model.ResetSoft, "Soft", "Keep all changes staged in the index (--soft)."},
				{model.ResetMixed, "Mixed", "Keep changes in the working tree as unstaged (--mixed)."},
				{model.ResetHard, "Hard", "Discard all staged and unstaged changes (--hard)."},
			} {
				ui.RadioBase(mode, option.mode).Label(option.name).
					Style(s.Width(s.Fill), s.Direction(s.Vertical), s.Gap(2), s.Padding(8, 10), s.Radius(6), s.BorderWidth(1),
						s.BorderColor(p.BorderHairline), s.Checked(s.BorderColor(p.Accent), s.Background(p.AccentSubtle))).
					Children(func() {
						ui.Text(option.name).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
						ui.Text(option.desc).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
					})
			}
		}).Style(s.Direction(s.Vertical), s.Gap(6))
		ui.Show(func() bool { return mode.Get() == model.ResetHard }, func() {
			actionCallout(p, "Destructive: all uncommitted local changes will be permanently discarded and cannot be recovered.",
				p.RemovedBg, p.Removed.Alpha(.35), p.Removed)
		})
	})
	actionFooter(p, closeDialog, func() {
		label, variant := "Reset (Mixed)", BtnPrimary
		switch mode.Get() {
		case model.ResetSoft:
			label = "Reset (Soft)"
		case model.ResetHard:
			label, variant = "Hard Reset", BtnDanger
		}
		ActionButton(p, label, variant, actionsBlocked(read()), func() { submit(ActionInput{ResetMode: mode.Get()}) })
	})
}

func QuickInputModal(p theme.Palette, read func() *ViewModel, d ActionDialog, value *ui.Signal[string], check *ui.Signal[bool], closeDialog func(), submit func(ActionInput)) {
	title, context, placeholder, label, checkLabel := "", "", "", "", ""
	switch d.Kind {
	case ActionNewBranch:
		title, context, placeholder, label = "New Branch", "from "+actionRefLabel(d), "feature/my-branch", "Create Branch"
		checkLabel = "Checkout new branch"
	case ActionRenameBranch:
		title, context, placeholder, label = "Rename Branch", "current: "+d.Target.Name, "New branch name", "Rename"
	case ActionSaveStash:
		title, placeholder, label = "Save Stash", "Stash message (optional)", "Stash"
		checkLabel = "Include untracked files (-u)"
		if d.File != "" {
			context = "File: " + d.File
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
	actionHeader(p, title, context, closeDialog)
	actionBody(p, read, func() {
		ui.TextInput(value).Placeholder(placeholder).OnSubmit(send).AutoFocus().Label(placeholder).
			Style(s.Width(s.Fill), s.Height(p.SearchHeight+4), s.Padding(0, 8), s.Background(p.BgInput),
				s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Radius(6), s.FontSize(p.FontBodySm))
		if checkLabel != "" {
			ui.Checkbox(check, checkLabel).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
		}
	})
	actionFooter(p, closeDialog, func() {
		ActionButton(p, label, BtnPrimary, !canSubmit(), send)
	})
}

func sheetFieldLabel(p theme.Palette, label string) ui.Element {
	return ui.Text(label).Style(s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(p.TextSecondary))
}

func sheetInputStyle(p theme.Palette) s.Attr {
	return s.Of(s.Height(p.SearchHeight+4), s.MinWidth(0), s.Padding(0, 8), s.Background(p.BgInput),
		s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Radius(6), s.FontSize(p.FontBodySm))
}

func sheetTextAreaStyle(p theme.Palette) s.Attr {
	return s.Of(s.Width(s.Fill), s.MinHeight(0), s.Padding(6, 8), s.Background(p.BgInput),
		s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Radius(6), s.FontSize(p.FontBodySm))
}

func CreateTagModal(p theme.Palette, read func() *ViewModel, d ActionDialog, name, note *ui.Signal[string], push *ui.Signal[bool], closeDialog func(), submit func(ActionInput)) {
	canSubmit := func() bool { return !actionsBlocked(read()) && strings.TrimSpace(name.Get()) != "" }
	send := func() {
		if canSubmit() {
			submit(ActionInput{Text: name.Get(), SecondaryText: note.Get(), Option: push.Get()})
		}
	}
	actionHeader(p, "Create Tag", "at "+cmp.Or(actionRefLabel(d), "HEAD"), closeDialog)
	actionBody(p, read, func() {
		sheetFieldLabel(p, "Tag name")
		ui.TextInput(name).Placeholder("v1.0.0").OnSubmit(send).AutoFocus().Label("Tag name").
			Style(s.Width(s.Fill), sheetInputStyle(p))
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			sheetFieldLabel(p, "Annotation message (optional)").Style(s.Grow(1), s.MinWidth(0))
			ui.Dynamic(func() {
				if strings.TrimSpace(note.Get()) == "" {
					Badge(p, "Lightweight", p.TextMuted, p.BgControl)
				} else {
					Badge(p, "Annotated (-a)", p.TagBadge, p.TagBadgeBg)
				}
			})
		})
		ui.TextArea(note).Lines(2, 4).Placeholder("Leave empty for lightweight tag, or enter annotation…").
			Label("Annotation message").Style(sheetTextAreaStyle(p))
		ui.Checkbox(push, "Push tag to "+cmp.Or(read().DefaultRemote, "origin")).Style(s.FontSize(p.FontBodySm))
	})
	actionFooter(p, closeDialog, func() {
		label := "Create Tag"
		if push.Get() {
			label = "Create & Push"
		}
		ActionButton(p, label, BtnPrimary, !canSubmit(), send)
	})
}

func DeleteTagModal(p theme.Palette, read func() *ViewModel, d ActionDialog, remote *ui.Signal[bool], closeDialog func(), submit func(ActionInput)) {
	remoteName := cmp.Or(read().DefaultRemote, "origin")
	actionHeader(p, "Delete Tag '"+d.Tag.Name+"'", "", closeDialog)
	actionBody(p, read, func() {
		ui.Text("Delete local tag '"+d.Tag.Name+"' from this repository (git tag -d).").
			Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary))
		ui.Checkbox(remote, "Also delete from "+remoteName).Style(s.FontSize(p.FontBodySm))
		ui.Show(remote.Get, func() {
			actionCallout(p, "Deleting a remote tag updates "+remoteName+" immediately and affects collaborators.",
				p.BannerWarnBg, p.BannerWarnBorder, p.BannerWarnText)
		})
	})
	actionFooter(p, closeDialog, func() {
		ActionButton(p, "Delete Tag", BtnDanger, actionsBlocked(read()), func() { submit(ActionInput{Option: remote.Get()}) }).AutoFocus()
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
	actionHeader(p, "Delete Branch '"+d.Target.Name+"'", "", closeDialog)
	actionBody(p, read, func() {
		ui.DynamicOn(unmerged, func(unsafe bool) {
			if unsafe {
				actionCallout(p, "This branch contains commits that are not merged into its base. Force deletion removes the branch reference.",
					p.RemovedBg, p.Removed.Alpha(.35), p.Removed)
				ui.Checkbox(force, "Force delete unmerged branch (-D)").AutoFocus().Style(s.FontSize(p.FontBodySm))
			} else {
				ui.Text("Delete local branch '"+d.Target.Name+"' using safe delete (git branch -d).").
					Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary))
			}
		})
		if remoteRef != "" {
			ui.Checkbox(deleteRemote, "Also delete remote branch '"+remoteLabel+"'").Style(s.FontSize(p.FontBodySm))
			ui.Show(deleteRemote.Get, func() {
				actionCallout(p, "Deleting '"+remoteLabel+"' updates the remote immediately and affects collaborators.",
					p.BannerWarnBg, p.BannerWarnBorder, p.BannerWarnText)
			})
		}
	})
	actionFooter(p, closeDialog, func() {
		label := "Delete Branch"
		if unmerged() {
			label = "Force Delete (-D)"
		}
		btn := ActionButton(p, label, BtnDanger, actionsBlocked(read()) || (unmerged() && !force.Get()),
			func() { submit(ActionInput{Option: force.Get(), DeleteRemote: remoteRef != "" && deleteRemote.Get()}) })
		if !unmerged() {
			btn.AutoFocus()
		}
	})
}

func DropStashConfirm(p theme.Palette, read func() *ViewModel, d ActionDialog, closeDialog func(), submit func(ActionInput)) {
	actionHeader(p, "Drop "+d.Stash.Ref+"?", "", closeDialog)
	actionBody(p, read, func() {
		actionCallout(p, "This removes the stash from the repository. "+d.Stash.Message, p.RemovedBg, p.Removed.Alpha(.35), p.Removed)
	})
	actionFooter(p, closeDialog, func() {
		ActionButton(p, "Drop Stash", BtnDanger, actionsBlocked(read()), func() { submit(ActionInput{}) }).AutoFocus()
	})
}

func actionCallout(p theme.Palette, message string, bg, border, fg s.Color) {
	ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(6), s.Background(bg), s.BorderWidth(1), s.BorderColor(border)).
		Children(func() { ui.Text(message).Style(s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(fg)) })
}
