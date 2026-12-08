package views

import (
	"cmp"
	"fmt"
	"math"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	workspaceToggleLabel = "Toggle Workspace Tree (⌘1)"
	repoNavToggleLabel   = "Toggle Repo Navigator (⌘2)"
)

func splitTitlebar(palette func() theme.Palette, background func(theme.Palette) s.Color, leftmost bool, children func(), edge ...func()) {
	titleBar := ui.Current().TitleBar()
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true),
		s.Height(func() s.Length { return s.Px(max(theme.ToolbarHeight, titleBar.Get().Height)) }),
		s.Background(func() s.Color { return background(palette()) })).Children(func() {
		ui.Row().DragWindow().Style(s.Width(s.Fill), s.Height(s.Fill),
			s.Padding(func() s.Edges {
				left := float32(12)
				if leftmost {
					left = titleBar.Get().Left + 10
				}
				return s.Pad(0, 12, 0, left)
			}),
			s.Gap(8), s.Align(s.Center),
		).Children(children)
		ui.Column().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0)).Children(func() {
			if len(edge) > 0 {
				edge[0]()
			} else {
				ui.Dynamic(func() { HairlineH(palette()) })
			}
		})
	})
}

func stageTitlebar(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, visible [2]bool, width func() float32) {
	compact := func() bool { return width() < 680 }
	compactSearch := func(vm *ViewModel) bool {
		return compact() && vm.MiddleTab == TabHistory && vm.SelectedStash == nil && (splits.commitSearchOpen.Get() || vm.CommitSearch != "")
	}
	splitTitlebar(palette, func(p theme.Palette) s.Color { return p.BgCanvas }, !visible[0] && !visible[1], func() {
		ui.Row().Style(s.MinWidth(0), s.Shrink(1), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.DynamicOn(palette, func(p theme.Palette) {
				if !visible[0] && !visible[1] {
					railToggle(p, splits.Col1Visible, false, workspaceToggleLabel)
					railToggle(p, splits.Col2Visible, true, repoNavToggleLabel)
				}
			})
			ui.Dynamic(func() {
				p, vm := palette(), *read()
				tight := compactSearch(&vm)
				toolbarContext(p, vm, tight)
				toolbarHealthAlert(p, vm, act, splits)
				if toolbarBusy(&vm) {
					toolbarBusyPill(p, vm, act, tight)
				}
			})
		})
		ui.Spacer()
		ui.Row().Style(s.NoShrink(true), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Dynamic(func() {
				p, vm := palette(), *read()
				compactSync := compactSearch(&vm) || compact() && (vm.SyncRunning || vm.BatchRunning)
				toolbarSync(p, vm, act, compactSync)
				toolbarOpenIn(p, vm.externalApps(), vm.SelectedWorktreePath == "", act, func() {
					splits.openSettings(SettingsToolsDiff, act)
				})
			})
			ui.Show(func() bool {
				vm := read()
				return vm.MiddleTab == TabHistory && vm.SelectedStash == nil
			}, func() { commitSearch(read, palette, act, splits, visible, compact) })
			ui.DynamicOn(palette, func(p theme.Palette) { toolbarSettingsButton(p, splits, act) })
		})
	}, func() {
		ui.Dynamic(func() {
			p, vm := palette(), read()
			if !toolbarBusy(vm) {
				HairlineH(p)
				return
			}
			pct := -1.0
			if prog := vm.BatchProgress; vm.BatchRunning && prog != nil && prog.Total > 0 {
				pct = float64(prog.Completed) / float64(prog.Total)
			}
			ui.ProgressBar(pct).Label("Operation progress").Style(s.Width(s.Fill), s.Height(2),
				s.TextColor(p.Accent), s.Background(p.BorderHairline))
		})
	})
}

func toolbarButton(p theme.Palette, label string, icon vectorIcon, fg s.Color, disabled bool, onClick func()) ui.Element {
	button := ui.ButtonBase().Label(label).Disabled(disabled).
		Style(s.Height(26), s.Padding(0, 8), s.Gap(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)))
	if onClick != nil {
		button.OnClick(onClick)
	}
	return button.Children(func() {
		icon(fg)
		if label != "" {
			ui.Text(label).Style(s.FontSize(min(p.FontBodySm, 12)), s.FontWeight(s.Medium), s.TextColor(fg),
				s.FontFeatures("tnum"), s.SingleLine(true), s.MinWidth(0), s.Ellipsis("…"))
		}
	})
}

func toolbarIconButton(p theme.Palette, label, tip string, icon vectorIcon, disabled bool, onClick func()) ui.Element {
	return toolbarButton(p, "", icon, p.TextSecondary, disabled, onClick).
		Style(s.Width(26), s.Padding(0), s.Radius(theme.RadiusMd)).Label(label).Tooltip(tip)
}

func toolbarChevron(p theme.Palette, label string, disabled bool) ui.Element {
	return ui.ButtonBase().Label(label).Disabled(disabled).
		Style(s.Width(16), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed))).
		Children(func() { vecDown(p.TextSecondary) })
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

func (vm ViewModel) externalApps() config.ExternalConfig {
	cfg := vm.Config
	if cfg == nil {
		cfg = config.Default()
	}
	apps := cfg.External
	apps.Editor, apps.GitGUI, apps.Terminal = strings.TrimSpace(apps.Editor), strings.TrimSpace(apps.GitGUI), strings.TrimSpace(apps.Terminal)
	return apps
}

func (vm ViewModel) editorLabel() string {
	return cmp.Or(vm.externalApps().Editor, "Editor")
}
func (vm ViewModel) gitGUILabel() string {
	return cmp.Or(vm.externalApps().GitGUI, "Git GUI")
}

func toolbarOpenIn(p theme.Palette, apps config.ExternalConfig, disabled bool, act Actions, configure func()) {
	editor, gitGUI, terminal := apps.Editor, apps.GitGUI, apps.Terminal
	open := func(tool workspace.ExternalTool) func() {
		return func() {
			if act.OpenExternal != nil {
				act.OpenExternal(tool)
			}
		}
	}
	toolbarButton(p, "", func(color s.Color) ui.Element {
		vecExternal(color)
		return vecDown(color)
	}, p.TextSecondary, disabled, nil).Label("Open In").
		Tooltip(fmt.Sprintf("Open in %s… (⇧⌘O)", cmp.Or(editor, "editor"))).
		Style(s.Padding(0, 5), s.Gap(3), s.Radius(theme.RadiusMd)).
		PopoverMenuButton(func(menu *ui.Menu) {
			menu.Item(cmp.Or(editor, "Default editor")).Subtitle("Default editor").Disabled(editor == "").OnClick(open(workspace.ToolEditor))
			seen := map[string]bool{strings.ToLower(editor): true}
			for _, name := range apps.ExtraEditors {
				name = strings.TrimSpace(name)
				key := strings.ToLower(name)
				if name == "" || seen[key] {
					continue
				}
				seen[key] = true
				menu.Item(name).Disabled(act.OpenExternalApp == nil).OnClick(func() { act.OpenExternalApp(name) })
			}
			menu.Separator()
			menu.Item("lazygit").OnClick(open(workspace.ToolLazygit))
			menu.Item(cmp.Or(gitGUI, "Git GUI")).Disabled(gitGUI == "").OnClick(open(workspace.ToolGitGUI))
			menu.Item(cmp.Or(terminal, "Terminal")).Disabled(terminal == "").OnClick(open(workspace.ToolTerminal))
			menu.Item("Finder").OnClick(open(workspace.ToolFinder))
			menu.Separator()
			menu.Item("Configure Apps…").OnClick(configure)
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

func toolbarSync(p theme.Palette, vm ViewModel, act Actions, compact bool) {
	busy := toolbarBusy(&vm)
	disabled := vm.SelectedWorktreePath == "" || busy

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
	metric := func(label, arrow string, count int, color s.Color) (string, string, s.Color) {
		text := label
		if compact {
			text = ""
		}
		if count > 0 {
			metric := fmt.Sprintf("%s%d", arrow, count)
			full := label + " " + metric
			if compact {
				if busy {
					return full, "", color
				}
				return full, metric, color
			}
			return full, full, color
		}
		return label, text, p.TextPrimary
	}
	fetchLabel, fetchText, _ := metric("Fetch", "", 0, p.TextPrimary)
	pullLabel, pullText, pullColor := metric("Pull", "↓", behind, p.Behind)
	pushLabel, pushText, pushColor := metric("Push", "↑", ahead, p.Ahead)
	blocked := disabled || vm.OperationState.InProgress
	defaultStrategy := vm.defaultPullStrategy()
	ui.Row().Style(s.Height(26), s.Align(s.Center), s.Radius(6), s.BorderWidth(1), s.BorderColor(p.BorderStrong),
		s.Background(p.BgControl), s.NoShrink(true), s.Overflow(s.Clip)).Children(func() {
		toolbarButton(p, fetchText, vecFetch, p.TextPrimary, disabled, act.FetchSelected).
			Style(s.Height(s.Fill)).Label(fetchLabel).Tooltip("Fetch (⇧⌘F)")
		toolbarDivider(p)
		toolbarButton(p, pullText, vecPull, pullColor, blocked, func() {
			if act.PullSelected != nil {
				act.PullSelected(defaultStrategy)
			}
		}).Style(s.Height(s.Fill), s.Padding(0, 2, 0, 8)).Label(pullLabel).Tooltip(pullLabel + " (" + pullModeName(defaultStrategy) + " · ⇧⌘P)")
		toolbarChevron(p, "Pull options", disabled).PopoverMenuButton(func(m *ui.Menu) {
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
		toolbarDivider(p)
		toolbarButton(p, pushText, vecPush, pushColor, blocked || (upstream && ahead == 0), act.Push).
			Style(s.Height(s.Fill)).Label(pushLabel).Tooltip(pushLabel + " (⌘P)")
	})
	toolbarIconButton(p, "Stash", "Stash Changes… (⇧⌘S)", vecStash, blocked || len(vm.Changes) == 0 || act.OpenActionDialog == nil, func() {
		act.OpenActionDialog(ActionDialog{Kind: ActionSaveStash})
	})
}

func toolbarContext(p theme.Palette, vm ViewModel, compact bool) {
	if vm.SelectedRepo == nil {
		return
	}
	branch, detached, sha := vm.SelectedRepo.Branch, vm.SelectedRepo.Detached, vm.SelectedRepo.HeadSHA
	linkedWT := false
	if wt := vm.SelectedWorktree; wt != nil {
		branch, detached, linkedWT = wt.Branch, wt.IsDetached, !wt.IsMain
		sha = cmp.Or(wt.HeadSHA, sha)
	}

	fg := p.TextPrimary
	if detached || branch == "" {
		branch, fg = shortDetached(sha), p.Modified
	}
	ui.Row().Tooltip(branch).Style(s.MinWidth(40), s.MaxWidth(200), s.Shrink(4), s.Overflow(s.Clip), s.Height(24), s.Padding(0, 5), s.Gap(4),
		s.Align(s.Center), s.Radius(12), s.Background(p.BgPane), s.BorderWidth(1), s.BorderColor(p.BorderHairline)).
		Children(func() {
			refGlyph(p, refBranch, p.Accent)
			ui.Text(branch).Style(s.MinWidth(0), s.Ellipsis("…"), s.SingleLine(true), s.TextColor(fg),
				s.FontSize(min(p.FontCaption, 12)), s.FontWeight(s.Semibold))
			if linkedWT && !compact {
				ui.Text("wt").Tooltip("Linked worktree").Style(s.NoShrink(true), s.Padding(0, 3), s.Radius(3),
					s.Font(theme.FontMono), s.FontSize(10), s.TextColor(p.WorktreeBadge), s.Background(p.WorktreeBadgeBg))
			}
		})
}

func toolbarBusy(vm *ViewModel) bool {
	return vm.Scanning || vm.SyncRunning || vm.BatchRunning || vm.BusyMessage != ""
}

func toolbarBusyPill(p theme.Palette, vm ViewModel, act Actions, compact bool) {
	msg := vm.BusyMessage
	var label string
	switch {
	case vm.BatchRunning:
		verb := "Fetching"
		if vm.BatchProgress != nil && vm.BatchProgress.Operation == "pull" {
			verb = "Pulling"
		}
		msg = verb + " repositories…"
		if prog := vm.BatchProgress; prog != nil && prog.Total > 0 {
			msg = fmt.Sprintf("%s %d/%d", verb, prog.Completed, prog.Total)
			if compact {
				label = msg
			}
			if prog.Item.RepoName != "" {
				msg += " · " + prog.Item.RepoName
			}
		}
	case vm.Scanning && msg == "":
		msg = "Scanning…"
	case msg == "":
		msg = "Synchronizing…"
	}
	cancel := vm.SyncRunning || vm.BatchRunning
	minWidth := float32(60)
	if cancel {
		minWidth = 130 // Leave 80px for text alongside the spinner and Stop button.
	}
	font := min(p.FontBodySm, 12)
	if compact {
		font = min(font, 11)
	}
	ui.Row().Label(msg).Tooltip(msg).Style(s.MinWidth(minWidth), s.MaxWidth(190), s.Height(26), s.Padding(0, 5), s.Gap(4),
		s.NoShrink(label != ""), s.Align(s.Center), s.Radius(theme.RadiusMd), s.Background(p.BgControl)).Children(func() {
		ui.Spinner().Style(s.Width(12), s.Height(12), s.TextColor(p.Accent), s.NoShrink(true))
		ui.Text(cmp.Or(label, msg)).Style(s.FontSize(font), s.TextColor(p.TextSecondary),
			s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		if cancel {
			toolbarIconButton(p, "Stop", "Cancel operation", vecStop, act.CancelOperation == nil, act.CancelOperation).
				Style(s.Width(20), s.Height(20))
		}
	})
}

func toolbarDivider(p theme.Palette) {
	ui.Box().Style(
		s.Width(1),
		s.Height(s.Fill),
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
			painter.Fill(ui.Rect{X: x - 3, Y: y - 3, W: 6, H: 6}, color, 3)
		})
}

func toolbarSettingsButton(p theme.Palette, splits *SplitState, act Actions) {
	button := ui.ButtonBase().Label("Settings").Tooltip("Settings… (⌘,)").AccessSelected(splits.settingsOpen.Get).
		OnClick(func() { splits.toggleSettings(splits.settingsTab.Peek(), act) }).
		Style(s.Width(26), s.Height(26), s.Radius(6), s.NoShrink(true), s.Cursor(s.CursorPointer),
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
				painter.StrokePolyline([][2]float32{{x + dx*4.2, y + dy*4.2}, {x + dx*6.1, y + dy*6.1}}, 1.25, fg)
			}
			painter.Border(ui.Rect{X: x - 4.6, Y: y - 4.6, W: 9.2, H: 9.2}, fg, 1.25, 4.6)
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
