package views

import (
	"cmp"
	"fmt"
	"math"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Toolbar renders the native title bar and workspace actions.
func Toolbar(p theme.Palette, vm ViewModel, act Actions, splits *SplitState) ui.Element {
	titleBar := ui.Current().TitleBar()
	scale := p.Metrics
	p.Metrics = theme.DefaultMetrics()
	p.FontBodySm = min(scale.FontBodySm, 13)
	p.FontBody = min(scale.FontBody, 13)
	p.FontCaption = min(scale.FontCaption, 12)

	return ui.Row().DragWindow().Style(
		s.Width(s.Fill), s.Height(func() s.Length { return s.Px(max(theme.ToolbarHeight, titleBar.Get().Height)) }),
		s.Padding(func() s.Edges { b := titleBar.Get(); return s.Pad(0, b.Right+10, 0, b.Left+12) }),
		s.Gap(5), s.Align(s.Center), s.Background(p.BgToolbar), s.NoShrink(true),
	).Children(func() {
		railToggle(p, splits.Col1Visible, false, "Toggle Workspace Tree (⌘1)")
		railToggle(p, splits.Col2Visible, true, "Toggle Repo Navigator (⌘2)")
		toolbarContext(p, vm, act, splits)
		if vm.Scanning || vm.BusyMessage != "" || vm.BatchRunning {
			toolbarBusyPill(p, vm)
		}
		toolbarDivider(p)
		ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() { toolbarSync(p, vm, act) })
		toolbarDivider(p)
		editor := "Cursor"
		if vm.Config != nil {
			editor = vm.Config.External.Editor
		}
		toolbarOpenIn(p, editor, vm.SelectedWorktreePath == "", act)
		ActionButton(p, "↻", BtnGhost, vm.Scanning || vm.BusyMessage != "", act.RefreshAll).
			Style(s.Width(24), s.Height(24), s.Padding(0)).
			Label("Refresh all repositories").Tooltip("Refresh all repositories (⌘R)")
		toolbarSettingsButton(p, splits, act)
	})
}

func railToggle(p theme.Palette, visible *ui.Signal[bool], second bool, label string) {
	button := ui.ButtonBase().Label(label).Tooltip(label).AccessSelected(visible.Get).
		OnClick(func() { visible.Set(!visible.Get()) }).
		Style(s.Width(24), s.Height(24), s.Radius(6), s.NoShrink(true),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover))).
		Draw(func(painter *ui.Painter, bounds ui.Rect) {
			r := ui.Rect{X: bounds.X + (bounds.W-13)/2, Y: bounds.Y + (bounds.H-11)/2, W: 13, H: 11}
			fg := p.TextMuted
			if visible.Get() {
				fg = p.Accent
				fill := ui.Rect{X: r.X + 1, Y: r.Y + 1, W: 3.25, H: 9}
				if second {
					fill.X, fill.W = r.X+3.5, 4
				}
				painter.Fill(fill, p.Accent.Alpha(.22), 0)
			}
			painter.Border(r, fg, 1.25, 2)
			x := r.X + 4.25
			if second {
				x = r.X + 3.5
				painter.Line(r.X+7.5, r.Y+1, r.X+7.5, r.Y+10, 1, fg)
			}
			painter.Line(x, r.Y+1, x, r.Y+10, 1, fg)
		})
	ui.Watch(visible.Get, func(_, _ bool) { button.Repaint() })
}

func toolbarOpenIn(p theme.Palette, editor string, disabled bool, act Actions) {
	open := func(tool workspace.ExternalTool) func() {
		return func() {
			if act.OpenExternal != nil {
				act.OpenExternal(tool)
			}
		}
	}
	button := ui.SplitButton("Open In")
	button.Group.Disabled(disabled).Style(s.Height(24), s.NoShrink(true), s.BorderColor(p.BorderStrong))
	button.Button.Disabled(editor == "").Tooltip(fmt.Sprintf("Open in %s (⇧⌘O)", cmp.Or(editor, "editor"))).
		Style(s.Padding(0, 8), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium)).
		OnClick(open(workspace.ToolEditor))
	button.Arrow.Label("Open In options").Style(s.Padding(0, 5)).PopoverMenuButton(func(menu *ui.Menu) {
		menu.Item(cmp.Or(editor, "Default editor")).Subtitle("Default editor").Disabled(editor == "").OnClick(open(workspace.ToolEditor))
		menu.Separator()
		menu.Item("lazygit").OnClick(open(workspace.ToolLazygit))
		menu.Item("Fork").OnClick(open(workspace.ToolGitGUI))
		menu.Item("Terminal").OnClick(open(workspace.ToolTerminal))
		menu.Item("Finder").OnClick(open(workspace.ToolFinder))
	}, toolbarMenu(p))
}

func toolbarMenu(p theme.Palette) ui.PopoverMenuButtonOptions {
	return ui.PopoverMenuButtonOptions{
		Placement: ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4},
		Panel:     s.Of(s.Background(p.BgElevated), s.BorderColor(p.BorderStrong), s.Radius(8), s.Shadow(cardShadow)),
	}
}

func pullModeName(strategy model.PullStrategy) string {
	switch strategy {
	case model.PullFFOnly:
		return "Fast-Forward Only"
	case model.PullMerge:
		return "Merge"
	default:
		return "Rebase"
	}
}

func toolbarSync(p theme.Palette, vm ViewModel, act Actions) {
	disabled := vm.SelectedWorktreePath == "" || vm.SyncRunning || vm.BusyMessage != ""
	ActionButton(p, "Fetch", BtnSecondary, disabled, act.FetchSelected).Style(s.Height(24)).Tooltip("Fetch (⇧⌘F)")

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
	defaultStrategy := vm.defaultPullStrategy()
	pull.Group.Disabled(disabled).Style(s.Height(24), s.NoShrink(true), s.BorderColor(p.BorderStrong))
	pull.Button.Disabled(vm.OperationState.InProgress).Tooltip("Pull ("+pullModeName(defaultStrategy)+" · ⇧⌘P)").
		Style(s.Padding(0, 8), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium), s.FontFeatures("tnum")).
		OnClick(func() {
			if act.PullSelected != nil {
				act.PullSelected(defaultStrategy)
			}
		})
	if behind > 0 {
		pull.Group.Style(s.Background(p.BehindBg), s.BorderColor(p.Behind.Alpha(0.30)))
		pull.Button.Style(s.TextColor(p.Behind))
	}
	pull.Arrow.Style(s.Padding(0, 5)).Label("Pull options").PopoverMenuButton(func(m *ui.Menu) {
		for _, item := range []struct {
			strategy model.PullStrategy
			subtitle string
		}{
			{model.PullRebase, "git pull --rebase · replay local commits"},
			{model.PullFFOnly, "git pull --ff-only · stop if branches diverge"},
			{model.PullMerge, "git pull --no-rebase · merge if branches diverge"},
		} {
			if item.strategy == defaultStrategy {
				item.subtitle += " · default"
			}
			m.Item("Pull (" + pullModeName(item.strategy) + ")").Subtitle(item.subtitle).Disabled(vm.OperationState.InProgress).OnClick(func() {
				if act.PullSelected != nil {
					act.PullSelected(item.strategy)
				}
			})
		}
		m.Item("Fast-Forward to Upstream").Disabled(behind == 0 || vm.OperationState.InProgress).
			OnClick(func() { safeCall(act.FastForwardUpstream) })
	}, toolbarMenu(p))
	label = "Push"
	pushPalette := p
	if ahead > 0 {
		label = fmt.Sprintf("Push ↑%d", ahead)
		pushPalette.TextPrimary, pushPalette.BgControl, pushPalette.BorderStrong = p.Ahead, p.Ahead.Alpha(.12), p.Ahead.Alpha(.30)
	}
	blocked := disabled || vm.OperationState.InProgress
	ActionButton(pushPalette, label, BtnSecondary, blocked || (upstream && ahead == 0), act.Push).Tooltip("Push (⌘P)").
		Style(s.Height(24), s.FontFeatures("tnum"))
	ActionButton(p, "Stash", BtnSecondary, blocked || len(vm.Changes) == 0 || act.OpenActionDialog == nil, func() {
		act.OpenActionDialog(ActionDialog{Kind: ActionSaveStash})
	}).Style(s.Height(24)).Tooltip("Stash (⇧⌘S)")
}

func toolbarContext(p theme.Palette, vm ViewModel, act Actions, splits *SplitState) {
	if vm.SelectedRepo == nil {
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(90), s.Overflow(s.Clip)).Children(func() {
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
				s.MinWidth(0),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)
			toolbarHealthAlert(p, vm, act, splits)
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

	ui.Row().Style(s.Align(s.Center), s.Gap(4), s.Grow(1), s.MinWidth(90), s.Overflow(s.Clip)).Children(func() {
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
			s.MinWidth(12),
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
		Badge(p, branch, branchFg, branchBg, s.MinWidth(0), s.Ellipsis("…")).
			Style(s.MinWidth(28), s.NoShrink(false), s.Overflow(s.Clip))
		if linkedWT {
			Badge(p, "wt", p.WorktreeBadge, p.WorktreeBadgeBg)
		}
		toolbarHealthAlert(p, vm, act, splits)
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
	if msg == "" && vm.BatchRunning {
		msg = "Running batch…"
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

func toolbarDivider(p theme.Palette) {
	ui.Box().Style(
		s.Width(1),
		s.Height(14),
		s.Background(p.BorderHairline),
		s.NoShrink(true),
	)
}

func toolbarHealthAlert(p theme.Palette, vm ViewModel, act Actions, splits *SplitState) {
	color := p.HealthWarn
	var label, tooltip string
	onClick := act.OpenHealthModal
	if vm.SelectedRepo != nil {
		switch vm.SelectedRepo.HealthStatus {
		case model.HealthWarn:
			label, tooltip = "Repository health warning", "Health warning — inspect repository (⇧⌘E)"
		case model.HealthError:
			color = p.HealthErr
			label, tooltip = "Repository health error", "Health error — inspect repository (⇧⌘E)"
		default:
			return
		}
	} else {
		if vm.WarnRepos == 0 {
			return
		}
		label, tooltip = fmt.Sprintf("%d repositories with health warnings", vm.WarnRepos), "Show repositories with health warnings"
		onClick = func() {
			splits.Col1Visible.Set(true)
			if act.SetFilter != nil {
				act.SetFilter(FilterHealth)
			}
		}
	}
	ui.ButtonBase().Label(label).Tooltip(tooltip).OnClick(func() { safeCall(onClick) }).
		Style(s.Width(20), s.Height(20), s.Radius(theme.RadiusSm), s.Align(s.Center), s.Justify(s.Center),
			s.NoShrink(true), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed))).
		Draw(func(painter *ui.Painter, r ui.Rect) {
			x, y := r.X+r.W/2, r.Y+r.H/2
			painter.Fill(ui.Rect{X: x - 5.5, Y: y - 5.5, W: 11, H: 11}, color.Alpha(.2), 5.5)
			painter.Fill(ui.Rect{X: x - 3.5, Y: y - 3.5, W: 7, H: 7}, color, 3.5)
		})
}

func toolbarSettingsButton(p theme.Palette, splits *SplitState, act Actions) {
	button := ui.ButtonBase().Label("Settings").Tooltip("Settings… (⌘,)").AccessSelected(splits.settingsOpen.Get).
		OnClick(func() { splits.toggleSettings(splits.settingsTab.Peek(), act) }).
		Style(s.Width(24), s.Height(24), s.Radius(6), s.NoShrink(true), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed))).
		Draw(func(painter *ui.Painter, r ui.Rect) {
			x, y := r.X+r.W/2, r.Y+r.H/2
			fg := p.TextSecondary
			if splits.settingsOpen.Get() {
				painter.Fill(r, p.Accent.Alpha(.14), 6)
				fg = p.Accent
			}
			for i := range 8 {
				sin, cos := math.Sincos(float64(i) * math.Pi / 4)
				dx, dy := float32(cos), float32(sin)
				// Painter.Line is axis-aligned in beta.4.
				painter.StrokePolyline([][2]float32{{x + dx*4.2, y + dy*4.2}, {x + dx*6.1, y + dy*6.1}}, 1.7, fg)
			}
			painter.Border(ui.Rect{X: x - 4.6, Y: y - 4.6, W: 9.2, H: 9.2}, fg, 1.4, 4.6)
			painter.Border(ui.Rect{X: x - 2, Y: y - 2, W: 4, H: 4}, fg, 1.25, 2)
		})
	ui.Watch(splits.settingsOpen.Get, func(_, _ bool) { button.Repaint() })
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
