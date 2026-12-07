package views

import (
	"fmt"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Toolbar renders the integrated macOS top bar with context breadcrumb,
// external tool launchers, health pill, refresh control, and theme toggle.
func Toolbar(p theme.Palette, vm ViewModel, act Actions, display ...*ui.Signal[bool]) ui.Element {
	titleBar := ui.Current().TitleBar()
	var open *ui.Signal[bool]
	if len(display) > 0 {
		open = display[0]
	}
	if open == nil {
		open = ui.NewSignal(false)
	}
	scale := p.Metrics
	p.Metrics = theme.DefaultMetrics()
	p.FontBodySm = min(scale.FontBodySm, 13)
	p.FontBody = min(scale.FontBody, 13)
	p.FontCaption = min(scale.FontCaption, 12)

	return ui.Row().
		DragWindow().
		Style(
			s.Width(s.Fill),
			s.Height(func() s.Length { return s.Px(max(theme.ToolbarHeight, titleBar.Get().Height)) }),
			s.Padding(func() s.Edges {
				b := titleBar.Get()
				return s.Pad(0, b.Right+10, 0, b.Left+12)
			}),
			s.Gap(5),
			s.Align(s.Center),
			s.Background(p.BgToolbar),
			s.NoShrink(true),
		).
		Children(func() {
			groveMark(p)
			toolbarContext(p, vm)
			if vm.Scanning || vm.BusyMessage != "" || vm.BatchRunning {
				toolbarBusyPill(p, vm)
			}

			toolbarDivider(p)
			ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
				toolbarSync(p, vm, act)
			})
			toolbarDivider(p)
			hasTarget := vm.SelectedWorktreePath != ""
			ui.Row().Style(s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
				externalLauncher(p, "Cursor", "Open in Cursor", !hasTarget, func() {
					if act.OpenExternal != nil {
						act.OpenExternal(workspace.ToolEditor)
					}
				})
				externalLauncher(p, "lazygit", "Open in lazygit", !hasTarget, func() {
					if act.OpenExternal != nil {
						act.OpenExternal(workspace.ToolLazygit)
					}
				})
				externalLauncher(p, "Fork", "Open in Fork", !hasTarget, func() {
					if act.OpenExternal != nil {
						act.OpenExternal(workspace.ToolGitGUI)
					}
				})
				externalLauncher(p, "Term", "Open in Terminal", !hasTarget, func() {
					if act.OpenExternal != nil {
						act.OpenExternal(workspace.ToolTerminal)
					}
				})
				externalLauncher(p, "Finder", "Reveal in Finder", !hasTarget, func() {
					if act.OpenExternal != nil {
						act.OpenExternal(workspace.ToolFinder)
					}
				})
			})

			toolbarDivider(p)
			toolbarHealthPill(p, vm, act)

			ActionButton(p, "↻", BtnGhost, vm.Scanning || vm.BusyMessage != "", act.RefreshAll).
				Style(s.Width(24), s.Padding(0)).
				Label("Refresh all repositories").
				Tooltip("Refresh all repositories (⌘R)")

			displayPopover(p, scale, open, act)
			themeLabel := "Dark"
			if vm.DarkMode {
				themeLabel = "Light"
			}
			ActionButton(p, themeLabel, BtnGhost, false, act.ToggleTheme).
				Tooltip("Toggle Light / Dark appearance")
		})
}

func displayPopover(p theme.Palette, m theme.Metrics, open *ui.Signal[bool], act Actions) {
	trigger := ActionButton(p, "Aa ▾", BtnGhost, false, func() { open.Set(!open.Get()) }).
		Label("Aa ▾").Tooltip("Font Size (⌘= / ⌘− / ⌘0)").Style(s.Height(24), s.Padding(0, 6))
	ui.PopoverBase(trigger, open, func(panel ui.Element) {
		panel.Style(s.Width(236), s.Padding(10, 12), s.Gap(8), s.Background(p.BgElevated),
			s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Radius(10), s.Shadow(cardShadow)).
			Children(func() {
				for _, row := range []struct {
					label        string
					value, upper int
					adjust       func(int)
				}{{"UI Font", m.UISize, 18, act.AdjustUIFontSize}, {"Code Font", m.MonoSize, 20, act.AdjustMonoFontSize}} {
					ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
						ui.Text(row.label).Style(s.Grow(1), s.TextColor(p.TextSecondary), s.FontSize(m.FontBodySm))
						step := func(label string, delta int, disabled bool) {
							ActionButton(p, label, BtnSecondary, disabled || row.adjust == nil, func() { row.adjust(delta) }).
								Label(row.label+" "+label).Style(s.Width(22), s.Height(22), s.Padding(0))
						}
						step("−", -1, row.value == 10)
						ui.Text(fmt.Sprintf("%dpx", row.value)).Style(s.Width(38), s.TextAlign(s.Center), s.NoShrink(true),
							s.Font(theme.FontMono), s.FontFeatures("tnum"), s.FontSize(min(m.FontCaption, 14)))
						step("+", 1, row.value == row.upper)
					})
				}
				HairlineH(p)
				ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					ActionButton(p, "Reset to Default", BtnGhost, m.UISize == 12 && m.MonoSize == 12, act.ResetFontSizes)
					ui.Spacer()
					ui.Text("⌘0").Style(s.Font(theme.FontMono), s.FontSize(min(m.FontCaption, 14)), s.TextColor(p.TextMuted))
				})
			})
	}, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4})
}

func toolbarSync(p theme.Palette, vm ViewModel, act Actions) {
	disabled := vm.SelectedWorktreePath == "" || vm.SyncRunning || vm.BusyMessage != ""
	ActionButton(p, "Fetch", BtnSecondary, disabled, act.FetchSelected).Tooltip("Fetch remotes (--prune)")

	ahead, behind, upstream := 0, 0, false
	if vm.SelectedRepo != nil && (vm.SelectedWorktree == nil || vm.SelectedWorktree.IsMain) {
		ahead, behind = vm.SelectedRepo.Ahead, vm.SelectedRepo.Behind
	}
	for _, b := range vm.Branches {
		if b.IsCurrent {
			ahead, behind, upstream = b.Ahead, b.Behind, b.Upstream != ""
			break
		}
	}
	label := "Pull"
	if behind > 0 {
		label = fmt.Sprintf("Pull ↓%d", behind)
	}
	pull := ui.SplitButton(label)
	pull.Group.Disabled(disabled).Style(s.Height(24), s.NoShrink(true), s.BorderColor(p.BorderStrong))
	pull.Button.Disabled(vm.OperationState.InProgress).
		Style(s.Padding(0, 8), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium), s.FontFeatures("tnum")).
		OnClick(func() {
			if act.PullSelected != nil {
				act.PullSelected(model.PullFFOnly)
			}
		})
	if behind > 0 {
		pull.Group.Style(s.Background(p.BehindBg), s.BorderColor(p.Behind.Alpha(0.30)))
		pull.Button.Style(s.TextColor(p.Behind))
	}
	pull.Arrow.Style(s.Padding(0, 5)).Label("Pull options").PopoverMenuButton(func(m *ui.Menu) {
		for _, item := range []struct {
			label, subtitle string
			strategy        model.PullStrategy
		}{
			{"Pull (Fast-Forward Only)", "git pull --ff-only · safe default", model.PullFFOnly},
			{"Pull (Rebase)", "git pull --rebase · replay local commits", model.PullRebase},
			{"Pull (Merge)", "git pull --no-rebase · preserve merge commit", model.PullMerge},
		} {
			m.Item(item.label).Subtitle(item.subtitle).Disabled(vm.OperationState.InProgress).OnClick(func() {
				if act.PullSelected != nil {
					act.PullSelected(item.strategy)
				}
			})
		}
		m.Item("Fast-Forward to Upstream").Disabled(behind == 0 || vm.OperationState.InProgress).
			OnClick(func() { safeCall(act.FastForwardUpstream) })
		m.Separator()
		m.Item("Fetch Remotes (--prune)").OnClick(func() { safeCall(act.FetchSelected) })
		push := "Push"
		if ahead > 0 {
			push = fmt.Sprintf("Push ↑%d", ahead)
		}
		m.Item(push).Disabled((upstream && ahead == 0) || vm.OperationState.InProgress).
			OnClick(func() { safeCall(act.Push) })
	}, ui.PopoverMenuButtonOptions{
		Placement: ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4},
		Panel:     s.Of(s.Background(p.BgElevated), s.BorderColor(p.BorderStrong), s.Radius(8), s.Shadow(cardShadow)),
	})
	ActionButton(p, "Branches", BtnSecondary, vm.SelectedWorktreePath == "", func() {
		if act.OpenBranchModal != nil {
			act.OpenBranchModal("switch")
		}
	}).Tooltip("Switch, Fast-Forward, Merge, or Rebase branches (⌘B)")
}

func groveMark(p theme.Palette) {
	ui.Box().
		Label("Grove").
		Style(
			s.Width(16),
			s.Height(16),
			s.Radius(theme.RadiusSm),
			s.Background(p.AccentSubtle),
			s.BorderWidth(1),
			s.BorderColor(p.Accent.Alpha(0.35)),
			s.NoShrink(true),
		).
		Draw(func(painter *ui.Painter, r ui.Rect) {
			// Minimal geometric pine-graft glyph inside the 16x16 mark.
			cx := r.X + r.W/2
			painter.Line(cx, r.Y+3.5, cx, r.Y+r.H-3.5, 1.5, p.Accent)
			painter.Line(cx, r.Y+7.5, r.X+r.W-4, r.Y+4.5, 1.3, p.Accent)
			painter.Line(cx, r.Y+10.5, r.X+4, r.Y+7.5, 1.3, p.Accent)
		})
}

func toolbarContext(p theme.Palette, vm ViewModel) {
	if vm.SelectedRepo == nil {
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text("Grove").Style(
				s.FontSize(p.FontBody),
				s.FontWeight(s.Semibold),
				s.TextColor(p.TextPrimary),
				s.SingleLine(true),
			)
			ui.Text(fmt.Sprintf("%d repositories · %d dirty · %d warnings", vm.TotalRepos, vm.DirtyRepos, vm.WarnRepos)).Style(
				s.Font(theme.FontMono),
				s.FontSize(p.FontCaption),
				s.FontFeatures("tnum"),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
			)
		})
		return
	}

	repo := vm.SelectedRepo
	branch := repo.Branch
	detached := repo.Detached
	sha := repo.HeadSHA
	linkedWT := false
	if vm.SelectedWorktree != nil {
		branch = vm.SelectedWorktree.Branch
		detached = vm.SelectedWorktree.IsDetached
		if vm.SelectedWorktree.HeadSHA != "" {
			sha = vm.SelectedWorktree.HeadSHA
		}
		linkedWT = !vm.SelectedWorktree.IsMain
	}
	if detached || branch == "" {
		branch = shortDetached(sha)
	}

	ui.Row().Style(s.Align(s.Center), s.Gap(4), s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
		if repo.Group != "" {
			ui.Text(repo.Group+" /").Style(
				s.MinWidth(0),
				s.MaxWidth(72),
				s.FontSize(p.FontBodySm),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)
		}
		ui.Text(repo.Name).Style(
			s.MinWidth(64),
			s.FontSize(p.FontBody),
			s.FontWeight(s.Semibold),
			s.TextColor(p.TextPrimary),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)
		ui.Text("›").Style(
			s.FontSize(p.FontBodySm),
			s.TextColor(p.TextMuted),
			s.SingleLine(true),
		)

		branchFg := p.TextSecondary
		branchBg := p.BgControl
		if detached {
			branchFg = p.Modified
			branchBg = p.Modified.Alpha(0.14)
		}
		Badge(p, branch, branchFg, branchBg, s.MinWidth(0), s.MaxWidth(90), s.Ellipsis("…")).
			Style(s.MinWidth(70), s.NoShrink(false), s.Overflow(s.Clip))
		if linkedWT {
			Badge(p, "wt", p.WorktreeBadge, p.WorktreeBadgeBg)
		}
	})
}

func toolbarBusyPill(p theme.Palette, vm ViewModel) {
	msg := vm.BusyMessage
	if msg == "" && vm.Scanning {
		msg = "Scanning…"
	}
	if vm.BatchRunning && vm.BatchProgress != nil && vm.BatchProgress.Total > 0 {
		msg = fmt.Sprintf("%s %d/%d", vm.BatchProgress.Operation, vm.BatchProgress.Completed, vm.BatchProgress.Total)
	}
	ui.Row().Tooltip(msg).Style(
		s.Height(22),
		s.Padding(0, 7),
		s.Gap(5),
		s.Align(s.Center),
		s.Radius(theme.RadiusSm),
		s.Background(p.BgControl),
		s.BorderWidth(1),
		s.BorderColor(p.BorderHairline),
		s.Basis(24),
		s.Grow(0.15),
		s.MaxWidth(84),
		s.MinWidth(24),
	).Children(func() {
		ui.Spinner().Style(s.FontSize(10), s.TextColor(p.Accent))
		ui.Text(msg).Style(
			s.FontSize(p.FontCaption),
			s.FontFeatures("tnum"),
			s.TextColor(p.TextSecondary),
			s.SingleLine(true),
			s.Ellipsis("…"),
			s.MinWidth(0),
		)
	})
}

func externalLauncher(p theme.Palette, label, tip string, disabled bool, onClick func()) {
	fg := p.TextSecondary
	cursor := s.CursorPointer
	if disabled {
		fg = p.TextMuted.Alpha(0.5)
		cursor = s.CursorDefault
	}
	btn := ui.ButtonBase().
		Disabled(disabled).
		Tooltip(tip).
		Style(
			s.Height(24),
			s.Padding(0, 4),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(theme.RadiusMd),
			s.Cursor(cursor),
			s.NoShrink(true),
			s.Hover(s.Background(p.BgHover)),
			s.Pressed(s.Background(p.BgPressed)),
		)
	if !disabled && onClick != nil {
		btn = btn.OnClick(onClick)
	}
	btn.Children(func() {
		ui.Text(label).Style(
			s.FontSize(p.FontCaption),
			s.FontWeight(s.Medium),
			s.TextColor(fg),
			s.SingleLine(true),
		)
	})
}

func toolbarDivider(p theme.Palette) {
	ui.Box().Style(
		s.Width(1),
		s.Height(14),
		s.Background(p.BorderHairline),
		s.NoShrink(true),
	)
}

func toolbarHealthPill(p theme.Palette, vm ViewModel, act Actions) {
	status := model.HealthOK
	label := "Health"
	accessLabel := label
	if vm.SelectedRepo != nil {
		status = vm.SelectedRepo.HealthStatus
		switch status {
		case model.HealthWarn:
			label, accessLabel = "Warn", "Health · Warn"
		case model.HealthError:
			label, accessLabel = "Error", "Health · Error"
		}
	} else if vm.WarnRepos > 0 {
		status = model.HealthWarn
		label = fmt.Sprintf("%d warn", vm.WarnRepos)
		accessLabel = label
	}

	disabled := vm.SelectedRepo == nil
	bg := p.BgControl
	fg := p.TextSecondary
	border := p.BorderHairline
	if status == model.HealthWarn {
		bg = p.HealthWarn.Alpha(0.14)
		fg = p.HealthWarn
		border = p.HealthWarn.Alpha(0.30)
	} else if status == model.HealthError {
		bg = p.HealthErr.Alpha(0.14)
		fg = p.HealthErr
		border = p.HealthErr.Alpha(0.30)
	}

	cursor := s.CursorPointer
	if disabled {
		cursor = s.CursorDefault
	}
	btn := ui.ButtonBase().
		Disabled(disabled).
		Label(accessLabel).
		Tooltip("Inspect repository health and run maintenance").
		Style(
			s.Height(24),
			s.Padding(0, 6),
			s.Gap(5),
			s.Align(s.Center),
			s.Radius(theme.RadiusMd),
			s.Background(bg),
			s.BorderWidth(1),
			s.BorderColor(border),
			s.Cursor(cursor),
			s.NoShrink(true),
			s.Hover(s.Background(p.BgHover)),
			s.Pressed(s.Background(p.BgPressed)),
		)
	if !disabled && act.OpenHealthModal != nil {
		btn = btn.OnClick(act.OpenHealthModal)
	}
	btn.Children(func() {
		StatusDot(p, status)
		ui.Text(label).Style(
			s.FontSize(p.FontCaption),
			s.FontWeight(s.Medium),
			s.FontFeatures("tnum"),
			s.TextColor(fg),
			s.SingleLine(true),
		)
	})
}

func shortDetached(sha string) string {
	if len(sha) > 7 {
		sha = sha[:7]
	}
	if sha == "" {
		return "detached"
	}
	return "@" + sha
}
