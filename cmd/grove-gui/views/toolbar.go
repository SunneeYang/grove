package views

import (
	"cmp"
	"fmt"
	"math"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/updater"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	workspaceToggleLabel = "Toggle Workspace Tree"
	repoNavToggleLabel   = "Toggle Repo Navigator"
)

// appToolbar renders the full-width Fork-style unified macOS toolbar:
// Left: stable rail toggles + primary Git actions (Fetch, Pull ▾, Push, Stash)
// Center: inset repo/branch/activity status capsule
// Right: Open In ▾ and Settings
func appToolbar(read func() *ViewModel, palette func() theme.Palette, act Actions, splits *SplitState, width func() float32) {
	titleBar := ui.Current().TitleBar()
	ui.Column().Style(
		s.Width(s.Fill), s.NoShrink(true),
		s.Height(func() s.Length { return s.Px(max(palette().ToolbarHeight, titleBar.Get().Height)) }),
		s.Background(func() s.Color { return palette().BgToolbar }),
	).Children(func() {
		ui.Column().HitTest(func(float32, float32, ui.Rect) bool { return false }).
			Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0)).Children(func() {
			type remoteBarKey struct {
				palette theme.Palette
				remote  bool
			}
			ui.DynamicOn(func() remoteBarKey {
				return remoteBarKey{palette: palette(), remote: read().IsRemoteSelected()}
			}, func(key remoteBarKey) {
				if !key.remote {
					return
				}
				ui.Box().Label("Remote host context").Style(
					s.Width(s.Fill), s.Height(2), s.Background(key.palette.HostRemote), s.NoShrink(true),
				)
			})
		})
		ui.Row().DragWindow().Style(
			s.Width(s.Fill), s.Height(s.Fill),
			s.Padding(func() s.Edges {
				tb := titleBar.Get()
				left, right := float32(12), float32(12)
				if tb.Left > 0 {
					left = tb.Left + 10
				}
				if tb.Right > 0 {
					right = tb.Right + 10
				}
				return s.Pad(0, right, 0, left)
			}),
			s.Gap(8), s.Align(s.Center),
		).Children(func() {
			// Left zone: fixed rail toggles + primary Git sync actions.
			ui.Row().Style(s.NoShrink(true), s.Gap(4), s.Align(s.Center)).Children(func() {
				type railZoneKey struct {
					palette theme.Palette
					wsTip   string
					repoTip string
				}
				ui.DynamicOn(func() railZoneKey {
					shortcuts := ResolveShortcutsFor(read())
					return railZoneKey{
						palette: palette(),
						wsTip:   shortcuts.TooltipWithShortcut(workspaceToggleLabel, CmdToggleWorkspaceTree),
						repoTip: shortcuts.TooltipWithShortcut(repoNavToggleLabel, CmdToggleRepoNav),
					}
				}, func(key railZoneKey) {
					p := key.palette
					railToggle(p, splits.Col1Visible, false, workspaceToggleLabel, key.wsTip)
					railToggle(p, splits.Col2Visible, true, repoNavToggleLabel, key.repoTip)
					toolbarGroupSep(p)
				})
				type syncZoneKey struct {
					palette      theme.Palette
					padX         float32
					busy         bool
					noWorktree   bool
					inProgress   bool
					hasChanges   bool
					ahead        int
					behind       int
					upstream     bool
					pullStrategy model.PullStrategy
					fetchTip     string
					pullDisplay  string
					pushTip      string
					stashTip     string
				}
				ui.DynamicOn(func() syncZoneKey {
					p, vm := palette(), read()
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
					shortcuts := ResolveShortcutsFor(vm)
					return syncZoneKey{
						palette:      p,
						padX:         forkActionPadX(p, width()),
						busy:         toolbarBusy(vm),
						noWorktree:   vm.SelectedWorktreePath == "",
						inProgress:   vm.OperationState.InProgress,
						hasChanges:   len(vm.Changes) > 0,
						ahead:        ahead,
						behind:       behind,
						upstream:     upstream,
						pullStrategy: vm.defaultPullStrategy(),
						fetchTip:     shortcuts.TooltipWithShortcut("Fetch", CmdFetch),
						pullDisplay:  shortcuts.Display(CmdPull),
						pushTip:      shortcuts.TooltipWithShortcut("Push", CmdPush),
						stashTip:     shortcuts.TooltipWithShortcut("Stash Changes…", CmdStashChanges),
					}
				}, func(key syncZoneKey) {
					toolbarSync(key.palette, key.busy, key.noWorktree, key.inProgress, key.hasChanges,
						key.ahead, key.behind, key.upstream, key.pullStrategy,
						key.fetchTip, key.pullDisplay, key.pushTip, key.stashTip, act, key.padX)
				})
			})

			// Center zone: Fork/Xcode inset repo, branch, and activity capsule.
			ui.Row().Style(s.Grow(1), s.MinWidth(140), s.Align(s.Center), s.Justify(s.Center), s.Padding(0, 4)).Children(func() {
				type capsuleKey struct {
					palette        theme.Palette
					busy           bool
					canCancel      bool
					hasRepo        bool
					remoteHost     string
					remoteOS       string
					remoteKind     app.HostKind
					repoName       string
					repoGroup      string
					branch         string
					detached       bool
					headSHA        string
					linkedWT       bool
					health         model.HealthStatus
					warnRepos      int
					narrow         bool
					showPaletteKey bool
					paletteKey     string
					healthTip      string
				}
				ui.DynamicOn(func() capsuleKey {
					p, vm := palette(), read()
					w := width()
					key := capsuleKey{
						palette:        p,
						busy:           toolbarBusy(vm),
						canCancel:      vm.SyncRunning || vm.BatchRunning,
						hasRepo:        vm.SelectedRepo != nil,
						warnRepos:      vm.WarnRepos,
						narrow:         w > 0 && w < 1040 && p.UISize >= 16,
						showPaletteKey: (w == 0 || w >= 1160) && p.UISize <= 14,
					}
					shortcuts := ResolveShortcutsFor(vm)
					key.paletteKey = shortcuts.Display(CmdCommandPalette)
					if vm.SelectedRepo != nil {
						if vm.IsRemoteSelected() {
							key.remoteHost = vm.SelectedHostName()
							key.remoteKind = vm.SelectedHostKind()
							if sec := vm.SelectedHostSection(); sec != nil {
								key.remoteOS = sec.Meta.OS
							}
						}
						key.repoName = vm.SelectedRepo.Name
						key.repoGroup = vm.SelectedRepo.Group
						key.branch = vm.SelectedRepo.Branch
						key.detached = vm.SelectedRepo.Detached
						key.headSHA = vm.SelectedRepo.HeadSHA
						key.health = vm.SelectedRepo.HealthStatus
						if wt := vm.SelectedWorktree; wt != nil {
							key.branch = wt.Branch
							key.detached = wt.IsDetached
							key.linkedWT = !wt.IsMain
							key.headSHA = cmp.Or(wt.HeadSHA, key.headSHA)
						}
						switch key.health {
						case model.HealthWarn:
							key.healthTip = shortcuts.TooltipWithShortcut("Health warning — inspect repository", CmdHealthInspection)
						case model.HealthError:
							key.healthTip = shortcuts.TooltipWithShortcut("Health error — inspect repository", CmdHealthInspection)
						}
					}
					return key
				}, func(key capsuleKey) {
					toolbarStatusCapsule(key.palette, read, key.busy, key.canCancel, key.hasRepo, key.remoteHost, key.remoteOS, key.remoteKind, key.repoName, key.repoGroup,
						key.branch, key.detached, key.headSHA, key.linkedWT, key.health, key.warnRepos,
						key.narrow, key.showPaletteKey, key.paletteKey, key.healthTip, act, splits)
				})
			})
			// Right zone: Open In + Settings.
			ui.Row().Style(s.NoShrink(true), s.Gap(4), s.Align(s.Center)).Children(func() {
				type openInKey struct {
					palette      theme.Palette
					padX         float32
					disabled     bool
					hostKind     app.HostKind
					remotePath   string
					editor       string
					gitGUI       string
					terminal     string
					extraEditors string
					tip          string
				}
				ui.DynamicOn(func() openInKey {
					p, vm := palette(), read()
					apps := vm.externalApps()
					shortcuts := ResolveShortcutsFor(vm)
					kind := vm.SelectedHostKind()
					tip := shortcuts.TooltipWithShortcut(fmt.Sprintf("Open in %s…", cmp.Or(apps.Editor, "editor")), CmdOpenEditor)
					if kind == app.HostKindPeer {
						tip = "Copy remote path"
					} else if kind == app.HostKindSSH {
						tip = "Open remote via SSH or copy path…"
					}
					return openInKey{
						palette:      p,
						padX:         forkActionPadX(p, width()),
						disabled:     vm.SelectedWorktreePath == "",
						hostKind:     kind,
						remotePath:   vm.SelectedWorktreePath,
						editor:       apps.Editor,
						gitGUI:       apps.GitGUI,
						terminal:     apps.Terminal,
						extraEditors: strings.Join(apps.ExtraEditors, "\x00"),
						tip:          tip,
					}
				}, func(key openInKey) {
					var extras []string
					if key.extraEditors != "" {
						extras = strings.Split(key.extraEditors, "\x00")
					}
					apps := config.ExternalConfig{
						Editor:       key.editor,
						GitGUI:       key.gitGUI,
						Terminal:     key.terminal,
						ExtraEditors: extras,
					}
					toolbarOpenIn(key.palette, apps, key.hostKind, key.remotePath, key.tip, key.disabled, act, func() {
						splits.openSettings(SettingsToolsDiff, act)
					}, key.padX)
				})
				type remotePillKey struct {
					palette        theme.Palette
					show           bool
					totalRemote    int
					onlineRemote   int
					anyWarning     bool
					sharingRunning bool
					activeClients  int
				}
				ui.DynamicOn(func() remotePillKey {
					vm := read()
					var totalRemote, onlineRemote int
					anyWarning := vm.RemoteServer.LastError != ""
					for _, h := range vm.Hosts {
						hid := cmp.Or(h.Meta.ID, app.LocalHostID)
						if hid == app.LocalHostID || h.Meta.Kind == app.HostKindLocal {
							continue
						}
						totalRemote++
						if h.Status == app.HostOnline || h.Status == "" {
							onlineRemote++
						} else {
							anyWarning = true
						}
						if h.VersionBehind {
							anyWarning = true
						}
					}
					return remotePillKey{
						palette:        palette(),
						show:           len(vm.Hosts) > 1 || vm.RemoteServer.Running || vm.RemoteServer.ActiveClientCount > 0,
						totalRemote:    totalRemote,
						onlineRemote:   onlineRemote,
						anyWarning:     anyWarning,
						sharingRunning: vm.RemoteServer.Running,
						activeClients:  vm.RemoteServer.ActiveClientCount,
					}
				}, func(key remotePillKey) {
					if !key.show {
						return
					}
					toolbarRemoteQuickPopover(key.palette, key.totalRemote, key.onlineRemote, key.anyWarning, key.sharingRunning, key.activeClients, read, act, splits)
				})
				type updatePillKey struct {
					palette       theme.Palette
					show          bool
					status        updater.Status
					version       string
					pct           int
					meteredPaused bool
				}
				ui.DynamicOn(func() updatePillKey {
					vm := read()
					if !vm.ShouldShowUpdatePill() {
						return updatePillKey{}
					}
					snap := vm.Update.Snapshot
					pct := -1
					if snap.Status == updater.StatusDownloading && snap.TotalBytes > 0 {
						pct = int(min(100, max(0, snap.DownloadedBytes*100/snap.TotalBytes)))
					}
					return updatePillKey{
						palette:       palette(),
						show:          true,
						status:        snap.Status,
						version:       strings.TrimPrefix(strings.TrimSpace(snap.Available.Version), "v"),
						pct:           pct,
						meteredPaused: snap.MeteredPaused,
					}
				}, func(key updatePillKey) {
					if !key.show {
						return
					}
					toolbarUpdatePill(key.palette, key.status, key.version, key.pct, key.meteredPaused, act)
				})
				type settingsKey struct {
					palette theme.Palette
					padX    float32
					open    bool
					tip     string
				}
				ui.DynamicOn(func() settingsKey {
					p := palette()
					return settingsKey{
						palette: p,
						padX:    forkActionPadX(p, width()),
						open:    splits.settingsOpen.Get(),
						tip:     ResolveShortcutsFor(read()).TooltipWithShortcut("Settings…", CmdSettings),
					}
				}, func(key settingsKey) {
					toolbarSettingsButton(key.palette, key.tip, key.open, splits, act, key.padX)
				})
			})
		})

		ui.Column().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0)).Children(func() {
			type progressKey struct {
				palette     theme.Palette
				busy        bool
				hasProgress bool
			}
			ui.DynamicOn(func() progressKey {
				vm := read()
				return progressKey{
					palette:     palette(),
					busy:        toolbarBusy(vm),
					hasProgress: vm.BatchRunning && vm.BatchProgress != nil && vm.BatchProgress.Total > 0,
				}
			}, func(key progressKey) {
				p := key.palette
				if !key.busy {
					HairlineH(p)
					return
				}
				pct := func() float64 {
					vm := read()
					if prog := vm.BatchProgress; vm.BatchRunning && prog != nil && prog.Total > 0 {
						return float64(prog.Completed) / float64(prog.Total)
					}
					return -1
				}
				ui.ProgressBar(pct).Label("Operation progress").Style(
					s.Width(s.Fill), s.Height(2), s.TextColor(p.Accent), s.Background(p.BorderHairline),
				)
			})
		})
	})
}

func forkActionPadX(p theme.Palette, windowWidth float32) float32 {
	if windowWidth > 0 && windowWidth < 1040 && p.UISize >= 16 {
		return 6
	}
	return 8
}

func toolbarGroupSep(p theme.Palette) {
	ui.Box().Style(
		s.Width(1), s.Height(max(20, p.ToolbarHeight-24)), s.Margin(0, 4),
		s.Background(p.BorderHairline), s.NoShrink(true),
	)
}

func toolbarDivider(p theme.Palette) {
	ui.Box().Style(
		s.Width(1), s.Height(s.Fill), s.Background(p.BorderHairline), s.NoShrink(true),
	)
}

func forkActionButton(p theme.Palette, label string, icon scaledIcon, iconFg s.Color, badge string, badgeFg, badgeBg s.Color, disabled bool, onClick func(), padX float32, suffix ...func(s.Color)) ui.Element {
	btnH := p.ToolbarHeight - 8
	labelFg, hoverBg, pressBg, cursor := p.TextSecondary, p.BgHover, p.BgPressed, s.CursorPointer
	if disabled {
		iconFg, labelFg = p.TextMuted, p.TextMuted
		hoverBg, pressBg, cursor = s.Transparent, s.Transparent, s.CursorDefault
	}
	button := ui.ButtonBase().Label(label).Disabled(disabled).
		Style(
			s.Direction(s.Vertical), s.Height(btnH), s.Padding(0, padX), s.Gap(2),
			s.Align(s.Center), s.Justify(s.Center), s.Radius(theme.RadiusMd), s.NoShrink(true),
			s.Cursor(cursor), s.Hover(s.Background(hoverBg)), s.Pressed(s.Background(pressBg)),
		)
	if onClick != nil {
		button.OnClick(onClick)
	}
	return button.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(3)).Children(func() {
			icon.at(p.ToolbarIconSize, iconFg)
			if badge != "" {
				fg, bg := badgeFg, badgeBg
				if disabled {
					fg, bg = p.TextMuted, p.BgControl
				}
				ui.Text(badge).Style(
					s.Padding(0, 4), s.Radius(999), s.Background(bg), s.TextColor(fg),
					s.Font(theme.FontMono), s.FontSize(max(10, p.FontCaption-1)), s.FontWeight(s.Semibold),
					s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
				)
			}
		})
		ui.Row().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(2)).Children(func() {
			ui.Text(label).Style(
				s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(labelFg),
				s.SingleLine(true), s.NoShrink(true),
			)
			for _, fn := range suffix {
				fn(labelFg)
			}
		})
	})
}

// toolbarButton renders a compact horizontal icon+label button reused by toasts and compare bars.
func toolbarButton(p theme.Palette, label string, icon vectorIcon, fg s.Color, disabled bool, onClick func()) ui.Element {
	button := ui.ButtonBase().Label(label).Disabled(disabled).
		Style(s.Height(max(24, p.SearchHeight)), s.Padding(0, 8), s.Gap(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)))
	if onClick != nil {
		button.OnClick(onClick)
	}
	return button.Children(func() {
		icon(fg)
		if label != "" {
			ui.Text(label).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Medium), s.TextColor(fg),
				s.FontFeatures("tnum"), s.SingleLine(true), s.MinWidth(0), s.Ellipsis("…"))
		}
	})
}

func toolbarScaledIconButton(p theme.Palette, label, tip string, icon scaledIcon, size, iconSize float32, disabled bool, onClick func()) ui.Element {
	fg, hoverBg, pressBg, cursor := p.TextSecondary, p.BgHover, p.BgPressed, s.CursorPointer
	if disabled {
		fg, hoverBg, pressBg, cursor = p.TextMuted, s.Transparent, s.Transparent, s.CursorDefault
	}
	btn := ui.ButtonBase().Label(label).Tooltip(tip).Disabled(disabled).
		Style(
			s.Width(size), s.Height(size), s.Radius(theme.RadiusMd), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center), s.Cursor(cursor),
			s.Hover(s.Background(hoverBg)), s.Pressed(s.Background(pressBg)),
		)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	return btn.Children(func() { icon.at(iconSize, fg) })
}

func toolbarChevron(p theme.Palette, label string, disabled bool) ui.Element {
	fg, hoverBg, pressBg, cursor := p.TextSecondary, p.BgHover, p.BgPressed, s.CursorPointer
	if disabled {
		fg, hoverBg, pressBg, cursor = p.TextMuted, s.Transparent, s.Transparent, s.CursorDefault
	}
	return ui.ButtonBase().Label(label).Disabled(disabled).
		Style(
			s.Width(max(14, p.ToolbarIconSize-2)), s.Height(p.ToolbarHeight-8), s.Radius(0),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Cursor(cursor), s.Hover(s.Background(hoverBg)), s.Pressed(s.Background(pressBg)),
		).
		Children(func() { icDown.at(max(10, p.ToolbarIconSize-5), fg) })
}

func railToggle(p theme.Palette, visible *ui.Signal[bool], second bool, label, tooltip string) {
	sz := max(28, min(36, p.SearchHeight+4))
	iconW := float32(math.Round(float64(p.ToolbarIconSize * 1.08)))
	iconH := float32(math.Round(float64(iconW * 0.82)))
	button := ui.ButtonBase().Label(label).Tooltip(tooltip).AccessSelected(visible.Get).
		OnClick(func() { visible.Set(!visible.Get()) }).
		Style(s.Width(sz), s.Height(sz), s.Radius(theme.RadiusMd), s.NoShrink(true),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed))).
		Draw(func(painter *ui.Painter, bounds ui.Rect) {
			r := ui.Rect{X: bounds.X + (bounds.W-iconW)/2, Y: bounds.Y + (bounds.H-iconH)/2, W: iconW, H: iconH}
			fg := p.TextMuted
			if visible.Get() {
				fg = p.Accent
				fill := ui.Rect{X: r.X + 1, Y: r.Y + 1, W: iconW * 0.27, H: iconH - 2}
				if second {
					fill.X, fill.W = r.X+iconW*0.28, iconW*0.30
				}
				painter.Fill(fill, p.Accent.Alpha(.22), 0)
			}
			painter.Border(r, fg, 1.35, 2.5)
			x := r.X + iconW*0.32
			if second {
				x = r.X + iconW*0.28
				painter.Line(r.X+iconW*0.58, r.Y+1, r.X+iconW*0.58, r.Y+iconH-1, 1.1, fg)
			}
			painter.Line(x, r.Y+1, x, r.Y+iconH-1, 1.1, fg)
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

func toolbarOpenIn(p theme.Palette, apps config.ExternalConfig, hostKind app.HostKind, remotePath, tip string, disabled bool, act Actions, configure func(), padX float32) {
	ctx := ui.Current()
	editor, gitGUI, terminal := apps.Editor, apps.GitGUI, apps.Terminal
	open := func(tool workspace.ExternalTool) func() {
		return func() {
			if act.OpenExternal != nil {
				act.OpenExternal(tool)
			}
		}
	}
	copyRemote := func() {
		if remotePath == "" {
			return
		}
		ctx.WriteClipboard(remotePath)
		if act.CopyRemotePath != nil {
			act.CopyRemotePath(remotePath)
		} else if act.ShowCopied != nil {
			act.ShowCopied("remote path")
		}
	}
	if hostKind == app.HostKindPeer {
		forkActionButton(p, "Copy Path", icCopy, p.HostRemote, "", s.Transparent, s.Transparent, disabled || remotePath == "", copyRemote, padX).
			Label("Copy Path").
			Tooltip(tip)
		return
	}
	if hostKind == app.HostKindSSH {
		forkActionButton(p, "Remote SSH", icExternal, p.HostRemote, "", s.Transparent, s.Transparent, disabled, nil, padX, func(fg s.Color) {
			icDown.at(max(9, p.FontCaption-2), fg)
		}).Label("Remote SSH").
			Tooltip(tip).
			PopoverMenuButton(func(menu *ui.Menu) {
				if isRemoteSSHEditorName(editor) {
					menu.Item(editor).Subtitle("Remote SSH").OnClick(open(workspace.ToolEditor))
				}
				seen := map[string]bool{strings.ToLower(editor): true}
				for _, name := range apps.ExtraEditors {
					name = strings.TrimSpace(name)
					key := strings.ToLower(name)
					if name == "" || seen[key] || !isRemoteSSHEditorName(name) {
						continue
					}
					seen[key] = true
					menu.Item(name).Subtitle("Remote SSH").Disabled(act.OpenExternalApp == nil).OnClick(func() { act.OpenExternalApp(name) })
				}
				menu.Item("Terminal (SSH)").Subtitle("ssh -t").OnClick(open(workspace.ToolTerminal))
				menu.Separator()
				menu.Item("Copy Remote Path").Disabled(remotePath == "").OnClick(copyRemote)
			}, toolbarMenu(p))
		return
	}
	forkActionButton(p, "Open In", icExternal, p.TextPrimary, "", s.Transparent, s.Transparent, disabled, nil, padX, func(fg s.Color) {
		icDown.at(max(9, p.FontCaption-2), fg)
	}).Label("Open In").
		Tooltip(tip).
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
			menu.Item(workspace.FileManagerName()).OnClick(open(workspace.ToolFinder))
			menu.Separator()
			menu.Item("Configure Apps…").OnClick(configure)
		}, toolbarMenu(p))
}

func toolbarRemoteQuickPopover(p theme.Palette, totalRemote, onlineRemote int, anyWarning, sharingRunning bool, activeClients int, read func() *ViewModel, act Actions, splits *SplitState) {
	dotCol, fgCol, bgCol, borderCol, hoverBg := p.TextMuted, p.TextSecondary, p.BgControl, p.BorderHairline, p.BgHover
	if anyWarning {
		dotCol = p.HealthWarn
		fgCol = p.HealthWarn
		bgCol = p.HealthWarn.Alpha(0.12)
		borderCol = p.HealthWarn.Alpha(0.28)
		hoverBg = p.HealthWarn.Alpha(0.20)
	} else if onlineRemote > 0 || sharingRunning || activeClients > 0 {
		dotCol = p.HealthOK
		if activeClients > 0 {
			fgCol = p.HealthOK
			bgCol = p.HealthOK.Alpha(0.12)
			borderCol = p.HealthOK.Alpha(0.28)
			hoverBg = p.HealthOK.Alpha(0.20)
		}
	}

	var countText, tip string
	switch {
	case activeClients > 0:
		countText = fmt.Sprintf("Remote · %d", activeClients)
		tip = fmt.Sprintf("%d active remote connection(s) — manage remote hosts & sharing", activeClients)
	case totalRemote > 0:
		countText = fmt.Sprintf("%d/%d", onlineRemote, totalRemote)
		tip = fmt.Sprintf("%d of %d remote hosts online — manage remote hosts & sharing", onlineRemote, totalRemote)
	default:
		countText = "Sharing"
		tip = "Remote sharing active — manage remote hosts & sharing"
	}

	ui.ButtonBase().Label("Remote status").Tooltip(tip).
		Style(
			s.Height(24), s.Padding(0, 8), s.Gap(5), s.Align(s.Center), s.Radius(999),
			s.NoShrink(true), s.Background(bgCol),
			s.BorderWidth(1), s.BorderColor(borderCol),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(hoverBg)), s.Pressed(s.Background(p.BgPressed)),
		).
		PopoverMenuButton(func(menu *ui.Menu) {
			vm := read()
			hasRemote := false
			for _, h := range vm.Hosts {
				hid := cmp.Or(h.Meta.ID, app.LocalHostID)
				if hid == app.LocalHostID || h.Meta.Kind == app.HostKindLocal {
					continue
				}
				hasRemote = true
				name := cmp.Or(h.Meta.Name, hid)
				isOnline := h.Status == app.HostOnline || h.Status == ""
				sub := hostStatusLabel(h)
				if isOnline && !h.VersionBehind {
					sub = fmt.Sprintf("Online · %s", formatRepoDirtyCount(h.RepoCount, h.DirtyCount))
				}
				item := menu.Item(name).Subtitle(sub)
				if isOnline {
					trailing := "Focus"
					if vm.HostScope == hid {
						trailing = "Focused"
					}
					item.Trailing(trailing).Disabled(act.SetHostScope == nil).OnClick(func() {
						if act.SetHostScope != nil {
							act.SetHostScope(hid)
						}
					})
				} else {
					item.Trailing("Reconnect").Disabled(act.ReconnectHost == nil).OnClick(func() {
						if act.ReconnectHost != nil {
							act.ReconnectHost(hid)
						}
					})
				}
			}
			if hasRemote {
				menu.Separator()
			}

			sharingSub := "This Computer · Sharing off"
			toggleLabel := "Start Remote Sharing"
			nextEnabled := true
			if vm.RemoteServer.Running {
				sharingSub = "This Computer · Sharing active"
				if vm.RemoteServer.ActiveClientCount > 0 {
					sharingSub = fmt.Sprintf("This Computer · %d connected", vm.RemoteServer.ActiveClientCount)
				}
				toggleLabel = "Stop Remote Sharing"
				nextEnabled = false
			}
			menu.Item(toggleLabel).
				Subtitle(sharingSub).
				Disabled(vm.RemoteServer.Busy || act.ToggleRemoteServer == nil).
				OnClick(func() {
					if act.ToggleRemoteServer != nil {
						act.ToggleRemoteServer(nextEnabled)
					}
				})

			menu.Separator()
			menu.Item("+ Add Computer…").Disabled(act.OpenAddComputer == nil).OnClick(func() {
				if act.OpenAddComputer != nil {
					act.OpenAddComputer(AddComputerPeer)
				}
			})
			menu.Item("Remote Settings…").OnClick(func() {
				if splits != nil {
					splits.openSettings(SettingsRemote, act)
				}
			})
		}, toolbarMenu(p)).
		Children(func() {
			icRemoteGlobe.at(max(11, p.FontCaption), fgCol)
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dotCol), s.NoShrink(true))
			ui.Text(countText).Style(
				s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
				s.FontFeatures("tnum"), s.TextColor(fgCol), s.SingleLine(true),
			)
		})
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

func toolbarSync(p theme.Palette, busy, noWorktree, inProgress, hasChanges bool, ahead, behind int, upstream bool, defaultStrategy model.PullStrategy, fetchTip, pullDisplay, pushTip, stashTip string, act Actions, padX float32) {
	disabled := noWorktree || busy

	pullLabel, pullBadge, pullFg := "Pull", "", p.TextPrimary
	if behind > 0 {
		pullBadge = fmt.Sprint(behind)
		pullLabel = fmt.Sprintf("Pull ↓%d", behind)
		pullFg = p.Behind
	}
	pushLabel, pushBadge, pushFg := "Push", "", p.TextPrimary
	if ahead > 0 {
		pushBadge = fmt.Sprint(ahead)
		pushLabel = fmt.Sprintf("Push ↑%d", ahead)
		pushFg = p.Ahead
	}
	blocked := disabled || inProgress
	pullDetail := pullModeName(defaultStrategy)
	if pullDisplay != "" {
		pullDetail += " · " + pullDisplay
	}

	forkActionButton(p, "Fetch", icFetch, p.TextPrimary, "", s.Transparent, s.Transparent, disabled, act.FetchSelected, padX).
		Label("Fetch").Tooltip(fetchTip)

	pullHovered := ui.NewSignal(false)
	ui.Row().OnHover(pullHovered.Set).Style(
		s.Align(s.Center), s.NoShrink(true), s.Radius(theme.RadiusMd), s.Overflow(s.Clip),
		s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			if pullHovered.Get() && !blocked {
				return p.BorderHairline
			}
			return s.Transparent
		}),
		s.Background(func() s.Color {
			if pullHovered.Get() && !blocked {
				return p.BgHover.Alpha(.55)
			}
			return s.Transparent
		}),
		pullGroupTransitionAttr,
	).Children(func() {
		forkActionButton(p, "Pull", icPull, pullFg, pullBadge, p.Behind, p.BehindBg, blocked, func() {
			if act.PullSelected != nil {
				act.PullSelected(defaultStrategy)
			}
		}, padX).Style(s.Padding(0, 4, 0, padX), s.Radius(0)).Label(pullLabel).Tooltip(pullLabel + " (" + pullDetail + ")")
		ui.Box().Style(
			s.Width(1), s.Height(max(18, p.ToolbarHeight-20)), s.NoShrink(true),
			s.Background(func() s.Color {
				if pullHovered.Get() && !blocked {
					return p.BorderHairline
				}
				return s.Transparent
			}),
		)
		toolbarChevron(p, "Pull options", blocked).PopoverMenuButton(func(m *ui.Menu) {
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
				m.Item("Pull (" + pullModeName(item.strategy) + ")").Subtitle(item.subtitle).Disabled(inProgress).OnClick(func() {
					if act.PullSelected != nil {
						act.PullSelected(item.strategy)
					}
				})
			}
			m.Item("Fast-Forward to Upstream").Disabled(behind == 0 || inProgress).
				OnClick(func() { safeCall(act.FastForwardUpstream) })
		}, toolbarMenu(p))
	})

	forkActionButton(p, "Push", icPush, pushFg, pushBadge, p.Ahead, p.Ahead.Alpha(.15), blocked || (upstream && ahead == 0), act.Push, padX).
		Label(pushLabel).Tooltip(pushTip)

	forkActionButton(p, "Stash", icStash, p.TextPrimary, "", s.Transparent, s.Transparent, blocked || !hasChanges || act.OpenActionDialog == nil, func() {
		act.OpenActionDialog(ActionDialog{Kind: ActionSaveStash})
	}, padX).Label("Stash").Tooltip(stashTip)
}

func toolbarBusy(vm *ViewModel) bool {
	return vm.Scanning || vm.SyncRunning || vm.BatchRunning || vm.BusyMessage != ""
}

func toolbarBusyText(vm ViewModel) string {
	msg := vm.BusyMessage
	switch {
	case vm.BatchRunning:
		verb := "Fetching"
		if vm.BatchProgress != nil && vm.BatchProgress.Operation == "pull" {
			verb = "Pulling"
		}
		msg = verb + " repositories…"
		if prog := vm.BatchProgress; prog != nil && prog.Total > 0 {
			msg = fmt.Sprintf("%s %d/%d", verb, prog.Completed, prog.Total)
			if prog.Item.RepoName != "" {
				msg += " · " + prog.Item.RepoName
			}
		}
	case vm.Scanning && msg == "":
		msg = "Scanning…"
	case msg == "":
		msg = "Synchronizing…"
	}
	return msg
}

func hasToolbarHealthAlert(vm ViewModel) bool {
	if vm.SelectedRepo != nil {
		return vm.SelectedRepo.HealthStatus == model.HealthWarn || vm.SelectedRepo.HealthStatus == model.HealthError
	}
	return vm.WarnRepos > 0
}

func toolbarStatusCapsule(p theme.Palette, read func() *ViewModel, busy, canCancel, hasRepo bool, remoteHost, remoteOS string, remoteKind app.HostKind, repoName, repoGroup, branch string, detached bool, headSHA string, linkedWT bool, health model.HealthStatus, warnRepos int, narrow, showPaletteKey bool, paletteKey, healthTip string, act Actions, splits *SplitState) {
	baseBorder := p.BorderHairline
	if remoteHost != "" {
		baseBorder = p.HostRemote.Alpha(0.35)
	}
	if busy {
		ui.Row().Tooltip(func() string { return toolbarBusyText(*read()) }).Style(
			s.Width(s.Fill), s.MaxWidth(440), s.MinWidth(140), s.Height(p.ToolbarCapsuleHeight),
			s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.Justify(s.Start),
			s.Radius(8), s.Background(p.BgInput), s.BorderWidth(1), s.BorderColor(baseBorder),
			s.Overflow(s.Clip),
		).Children(func() {
			spinSz := max(12, p.ToolbarIconSize-3)
			ui.Spinner().Style(s.Width(spinSz), s.Height(spinSz), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(func() string { return toolbarBusyText(*read()) }).Style(
				s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium),
				s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"),
			)
			toolbarHealthAlert(p, hasRepo, health, warnRepos, healthTip, act, splits)
			if canCancel {
				stopSz := max(22, p.ToolbarCapsuleHeight-10)
				toolbarScaledIconButton(p, "Stop", "Cancel operation", icStop, stopSz, max(10, p.ToolbarIconSize-6), act.CancelOperation == nil, act.CancelOperation).
					Style(s.Background(p.BgControl), s.Radius(theme.RadiusSm))
			}
		})
		return
	}

	tip := ""
	if hasRepo {
		b := branch
		if detached || b == "" {
			b = shortDetached(headSHA)
		}
		tip = repoName + " / " + b
		if repoGroup != "" {
			tip = repoGroup + " / " + tip
		}
		if remoteHost != "" {
			tip = remoteHost + " · " + tip
		}
	}
	capsuleTip := cmp.Or(tip, "Command Palette")
	if paletteKey != "" {
		capsuleTip += " — click or press " + paletteKey + " for Command Palette"
	} else {
		capsuleTip += " — click for Command Palette"
	}
	hasAlert := (hasRepo && (health == model.HealthWarn || health == model.HealthError)) || (!hasRepo && warnRepos > 0)
	hovered := ui.NewSignal(false)
	padRight := float32(10)
	if hasAlert {
		padRight = 4
	}
	hoverBorder := p.BorderStrong
	if remoteHost != "" {
		hoverBorder = p.HostRemote.Alpha(0.55)
	}

	ui.Row().Style(
		s.Width(s.Fill), s.MaxWidth(440), s.MinWidth(140), s.Height(p.ToolbarCapsuleHeight),
		s.Align(s.Center), s.Radius(8), s.Background(p.BgInput), s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			if hovered.Get() {
				return hoverBorder
			}
			return baseBorder
		}),
		s.Overflow(s.Clip), capsuleColorTransitionAttr,
	).Children(func() {
		ui.ButtonBase().Label("Switch repository").Tooltip(capsuleTip).OnHover(hovered.Set).OnClick(func() {
			if splits == nil {
				return
			}
			if splits.commandPalette != nil {
				splits.commandPalette.Open.Set(true)
				return
			}
			splits.Col1Visible.Set(true)
			if target := (searchFocus{focusWorkspace, splits.visibleColumns()}); splits.focusTarget.Peek() == target {
				splits.focusTarget.Set(searchFocus{})
				ui.Flush()
			}
			splits.focusSearch(focusWorkspace)
		}).Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Padding(0, padRight, 0, 10), s.Gap(6),
			s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.BgControl), s.BorderColor(hoverBorder)),
			s.Pressed(s.Background(p.BgPressed)),
			capsuleColorTransitionAttr,
		).Children(func() {
			if !hasRepo {
				ui.Text("No repository selected").Style(
					s.MinWidth(0), s.FontSize(p.FontBodySm), s.TextColor(p.TextMuted),
					s.SingleLine(true), s.Ellipsis("…"),
				)
				return
			}

			fg := p.TextPrimary
			shownBranch := branch
			if detached || shownBranch == "" {
				shownBranch, fg = shortDetached(headSHA), p.Modified
			}

			branchIconCol := p.Accent
			if remoteHost != "" {
				branchIconCol = p.HostRemote
			}
			scaledBranchIcon(max(13, p.ToolbarIconSize-2), branchIconCol)
			if remoteHost != "" {
				ui.Row().Style(
					s.Align(s.Center), s.Justify(s.Center), s.Gap(4),
					s.Padding(1, 5), s.Radius(theme.RadiusSm),
					s.Background(p.HostRemoteSubtle), s.NoShrink(true),
				).Children(func() {
					hostOSScaledIcon(remoteOS, remoteKind).at(max(10, p.FontCaption), p.HostRemote)
					ui.Text(remoteHost).Style(
						s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
						s.FontFeatures("tnum"), s.TextColor(p.HostRemote), s.SingleLine(true),
						s.MaxWidth(110), s.Ellipsis("…"),
					)
				})
			}
			if !narrow {
				ui.Text(repoName+" /").Style(
					s.MinWidth(0), s.Shrink(3), s.FontSize(p.FontBodySm), s.FontWeight(s.Medium),
					s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"),
				)
			}
			ui.Text(shownBranch).Style(
				s.MinWidth(44), s.Shrink(1), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold),
				s.TextColor(fg), s.SingleLine(true), s.Ellipsis("…"),
			)
			if linkedWT {
				ui.Text("wt").Tooltip("Linked worktree").Style(
					s.NoShrink(true), s.Padding(1, 5), s.Radius(theme.RadiusSm),
					s.Font(theme.FontMono), s.FontSize(max(10, p.FontCaption-1)), s.FontWeight(s.Medium),
					s.TextColor(p.WorktreeBadge), s.Background(p.WorktreeBadgeBg),
				)
			}
			if showPaletteKey && paletteKey != "" {
				ui.Text(paletteKey).Style(
					s.NoShrink(true), s.Padding(1, 5), s.Radius(theme.RadiusSm),
					s.Font(theme.FontMono), s.FontSize(max(10, p.FontCaption-1)), s.FontWeight(s.Medium),
					s.TextColor(p.TextMuted), s.Background(p.BgPane), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
					s.SingleLine(true),
				)
			}
		})
		if hasAlert {
			ui.Row().Style(s.Padding(0, 5, 0, 2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				toolbarHealthAlert(p, hasRepo, health, warnRepos, healthTip, act, splits)
			})
		}
	})
}

func toolbarHealthAlert(p theme.Palette, hasRepo bool, health model.HealthStatus, warnRepos int, healthTip string, act Actions, splits *SplitState) {
	color := p.HealthWarn
	var label, tooltip string
	onClick := act.OpenHealthModal
	if hasRepo {
		switch health {
		case model.HealthWarn:
			label = "Repository health warning"
			tooltip = healthTip
		case model.HealthError:
			color = p.HealthErr
			label = "Repository health error"
			tooltip = healthTip
		default:
			return
		}
	} else {
		if warnRepos == 0 {
			return
		}
		label, tooltip = fmt.Sprintf("%d repositories with health warnings", warnRepos), "Show repositories with health warnings"
		onClick = func() {
			splits.Col1Visible.Set(true)
			if act.SetFilter != nil {
				act.SetFilter(FilterHealth)
			}
		}
	}
	sz := max(22, p.ToolbarCapsuleHeight-10)
	dot := max(7, p.ToolbarIconSize*0.44)
	ui.ButtonBase().Label(label).Tooltip(tooltip).OnClick(func() { safeCall(onClick) }).
		Style(s.Width(sz), s.Height(sz), s.Radius(theme.RadiusSm), s.Align(s.Center), s.Justify(s.Center),
			s.NoShrink(true), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed))).
		Draw(func(painter *ui.Painter, r ui.Rect) {
			x, y := r.X+r.W/2, r.Y+r.H/2
			painter.Fill(ui.Rect{X: x - dot/2, Y: y - dot/2, W: dot, H: dot}, color, dot/2)
		})
}

func toolbarUpdatePill(p theme.Palette, status updater.Status, version string, pct int, meteredPaused bool, act Actions) {
	dotCol, fgCol, bgCol, borderCol, hoverBg := p.Accent, p.TextPrimary, p.BgControl, p.BorderHairline, p.BgHover
	label := "Update v" + version
	tip := fmt.Sprintf("Grove v%s is available — click to review release notes", version)
	onClick := act.OpenUpdateModal

	switch status {
	case updater.StatusReadyToRestart:
		dotCol = p.HealthOK
		fgCol = p.Accent
		bgCol = p.AccentSubtle
		borderCol = p.Accent.Alpha(0.32)
		hoverBg = p.Accent.Alpha(0.20)
		label = "Restart to Update"
		tip = fmt.Sprintf("Grove v%s is downloaded — click to restart and update", version)
		onClick = act.RequestRestartToUpdate
	case updater.StatusDownloading:
		if pct >= 0 {
			label = fmt.Sprintf("Downloading %d%%", pct)
		} else {
			label = "Downloading…"
		}
		tip = fmt.Sprintf("Downloading Grove v%s — click for progress", version)
	case updater.StatusReadOnly:
		dotCol = p.HealthWarn
		tip = fmt.Sprintf("Grove v%s is available — open release page to download", version)
	case updater.StatusAvailable:
		if meteredPaused {
			dotCol = p.HealthWarn
			tip = fmt.Sprintf("Grove v%s is available (auto-download paused on metered network)", version)
		}
	}

	ui.ButtonBase().Label(label).Tooltip(tip).OnClick(func() { safeCall(onClick) }).
		Style(
			s.Height(24), s.Padding(0, 8), s.Gap(5), s.Align(s.Center), s.Radius(999),
			s.NoShrink(true), s.Background(bgCol),
			s.BorderWidth(1), s.BorderColor(borderCol),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(hoverBg)), s.Pressed(s.Background(p.BgPressed)),
		).
		Children(func() {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dotCol), s.NoShrink(true))
			ui.Text(label).Style(
				s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(fgCol),
				s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
			)
		})
}

func toolbarSettingsButton(p theme.Palette, tip string, open bool, splits *SplitState, act Actions, padX float32) {
	btnH := p.ToolbarHeight - 8
	iconSz := p.ToolbarIconSize
	bg, iconFg, labelFg := s.Transparent, p.TextPrimary, p.TextSecondary
	if open {
		bg, iconFg, labelFg = p.Accent.Alpha(.14), p.Accent, p.Accent
	}
	ui.ButtonBase().Label("Settings").Tooltip(tip).AccessSelected(open).
		OnClick(func() { splits.toggleSettings(splits.settingsTab.Peek(), act) }).
		Style(
			s.Direction(s.Vertical), s.Height(btnH), s.Padding(0, padX), s.Gap(2),
			s.Align(s.Center), s.Justify(s.Center), s.Radius(theme.RadiusMd), s.NoShrink(true),
			s.Background(bg), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
		).
		Children(func() {
			ui.Box().Style(s.Width(iconSz), s.Height(iconSz), s.NoShrink(true)).Draw(func(painter *ui.Painter, r ui.Rect) {
				x, y := r.X+r.W/2, r.Y+r.H/2
				scale := iconSz / 14
				stroke := float32(1.25) + max(0, scale-1)*0.3
				innerR, outerR := 4.4*scale, 6.3*scale
				for i := range 8 {
					sin, cos := math.Sincos(float64(i) * math.Pi / 4)
					dx, dy := float32(cos), float32(sin)
					// Painter.Line is axis-aligned in beta.4.
					painter.StrokePolyline([][2]float32{{x + dx*innerR, y + dy*innerR}, {x + dx*outerR, y + dy*outerR}}, stroke, iconFg)
				}
				ringR := 4.7 * scale
				holeR := 2.1 * scale
				painter.Border(ui.Rect{X: x - ringR, Y: y - ringR, W: ringR * 2, H: ringR * 2}, iconFg, stroke, ringR)
				painter.Border(ui.Rect{X: x - holeR, Y: y - holeR, W: holeR * 2, H: holeR * 2}, iconFg, stroke, holeR)
			})
			ui.Text("Settings").Style(
				s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(labelFg),
				s.SingleLine(true), s.NoShrink(true),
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
