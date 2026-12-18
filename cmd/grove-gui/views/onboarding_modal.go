package views

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
)

func onboardingModal(read func() *ViewModel, palette settingsPalette, act Actions) {
	size := ui.Current().Size()
	ui.Show(func() bool { return read().OnboardingOpen }, func() {
		// The controller owns dismissal. Ignore the dialog's backdrop/Escape writes.
		open := ui.NewSignalFunc(true, func(_, _ bool) bool { return true })
		ui.DialogBase(open, func(backdrop, panel ui.Element) {
			backdrop.Style(s.Background(func() s.Color { return palette().Backdrop }), s.Padding(24))
			panel.Label("Choose Workspace").Style(
				s.Width(func() s.Length { return s.Px(min(580, max(440, size.Get().Width-64))) }),
				s.MaxHeight(func() s.Length { return s.Px(min(640, max(440, size.Get().Height-64))) }),
				settingsSheetStyle(palette))
			roots := ui.NewSignalFunc([]string(nil), slices.Equal)
			path, localError := ui.NewSignal(""), ui.NewSignal("")
			mode := ui.NewSignal(0) // 0: Local Folders, 1: Remote Computer
			busy := func() bool { return read().SettingsSaving }
			hostCount := func() int { return len(settingsConfig(read).Hosts) }
			canFinish := func() bool { return len(roots.Get()) > 0 || hostCount() > 0 }
			pick := settingsPickRoots(act, roots, busy)
			ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0)).
				Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(24), s.Gap(14)).Children(func() {
						settingsGroveMark(palette, 40)
						ui.Text("Welcome to Grove").Style(s.FontWeight(s.Semibold), s.FontSize(24), s.TextColor(func() s.Color { return palette().TextPrimary }))
						settingsCaption(palette, "Choose local workspace folders or connect a remote computer. You can configure both or change them anytime in Settings.")
						ui.DynamicOn(func() string {
							return strconv.Itoa(len(roots.Get())) + ":" + strconv.Itoa(hostCount())
						}, func(_ string) {
							localLabel := "Local Folders"
							if n := len(roots.Peek()); n > 0 {
								localLabel = fmt.Sprintf("Local Folders (%d)", n)
							}
							remoteLabel := "Remote Computer"
							if n := hostCount(); n > 0 {
								remoteLabel = fmt.Sprintf("Remote Computer (%d)", n)
							}
							segmentedControl(palette, []string{localLabel, remoteLabel}, mode.Get, true, func(i int) {
								localError.Set("")
								mode.Set(i)
							})
						})
						ui.DynamicOn(mode.Get, func(activeMode int) {
							if activeMode == 1 {
								onboardingRemoteCard(read, palette, act, busy)
								return
							}
							ui.Column().Style(settingsCardStyle(palette), s.Gap(10)).Children(func() {
								ui.DynamicOn(func() bool { return len(roots.Get()) > 0 }, func(populated bool) {
									if !populated {
										ui.Column().Style(s.Align(s.Center), s.Padding(8, 6), s.Gap(9)).Children(func() {
											workspaceFolderTile(palette, 36)
											ui.Text("Choose your workspace folders").Style(s.FontWeight(s.Semibold), s.FontSize(14),
												s.TextColor(func() s.Color { return palette().TextPrimary }))
											settingsCaption(palette, "Pick parent directories like ~/Documents/work — Grove discovers nested repositories and worktrees automatically.").
												Style(s.MaxWidth(420), s.TextAlign(s.Center))
											workspacePickerButton(palette, "Choose Folder…", BtnPrimary, func() bool { return busy() || act.PickWorkspaceFolders == nil }, pick).
												Style(s.Padding(0, 18))
										})
										return
									}
									ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
										settingsSectionTitle(palette, "Selected folders")
										settingsUnit(palette, func() string { return strconv.Itoa(len(roots.Get())) })
										ui.Box().Style(s.Grow(1))
										workspacePickerButton(palette, "+ Choose Folder…", BtnSecondary, func() bool { return busy() || act.PickWorkspaceFolders == nil }, pick)
									})
									ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(210)).Children(func() {
										workspaceRootList(palette, roots, busy)
									})
								})
								workspaceManualPath(palette, roots, path, "Or type a path (e.g. ~/Documents/work)…", busy).Style(s.Width(s.Fill))
							})
						})
						message := func() string { return cmp.Or(localError.Get(), read().SettingsError) }
						ui.Show(func() bool { return message() != "" }, func() { settingsErrorStrip(palette, message) })
					})
				})
			settingsHairline(palette)
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 24), s.Gap(12), s.NoShrink(true), s.Align(s.Center),
				s.Background(func() s.Color { return modalFooterBg(palette()) })).Children(func() {
				settingsCaption(palette, func() string {
					nLocal, nRemote := len(roots.Get()), hostCount()
					savePath := "Saves to " + settingsDisplayPath(read().ConfigPath)
					if nLocal == 0 && nRemote == 0 {
						return savePath
					}
					return fmt.Sprintf("%d local · %d remote · %s", nLocal, nRemote, savePath)
				}).
					Tooltip(func() string { return cmp.Or(read().ConfigPath, settingsDefaultPath) }).
					Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.Font(theme.FontMono))
				ui.Show(busy, func() { ui.Spinner() })
				ui.DynamicOn(func() string {
					nLocal, nRemote := len(roots.Get()), hostCount()
					if nLocal == 0 && nRemote > 0 {
						return "Save & Connect"
					}
					if nLocal > 0 && nRemote > 0 {
						return "Start Using Grove"
					}
					return "Start Scanning"
				}, func(ctaLabel string) {
					actionButton(palette, ctaLabel, func() ButtonVariant { return BtnPrimary },
						func() bool { return busy() || !canFinish() || act.CompleteOnboarding == nil }, func() {
							localError.Set("")
							if err := act.CompleteOnboarding(slices.Clone(roots.Peek())); err != nil {
								localError.Set(err.Error())
							}
						}).Style(s.Height(34), s.Padding(0, 18))
				})
			})
		})
	})
}

func onboardingRemoteCard(read func() *ViewModel, palette settingsPalette, act Actions, busy func() bool) {
	openAdd := func(m AddComputerMode) {
		if !busy() && act.OpenAddComputer != nil {
			act.OpenAddComputer(m)
		}
	}
	ui.Column().Style(settingsCardStyle(palette), s.Gap(10)).Children(func() {
		ui.DynamicOn(func() string {
			hosts := settingsConfig(read).Hosts
			parts := make([]string, len(hosts))
			for i, h := range hosts {
				parts[i] = h.ID + "|" + h.Name + "|" + h.Kind + "|" + h.Address + "|" + h.SSHTarget
			}
			return strings.Join(parts, "\x00")
		}, func(_ string) {
			hosts := settingsConfig(read).Hosts
			if len(hosts) == 0 {
				ui.Column().Style(s.Align(s.Center), s.Padding(8, 6), s.Gap(9)).Children(func() {
					ui.Box().Style(s.Width(36), s.Height(36), s.NoShrink(true), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
						s.Background(func() s.Color { return palette().HostRemoteSubtle })).Children(func() {
						ui.DynamicOn(func() s.Color { return palette().HostRemote }, func(color s.Color) { vecRemoteGlobe(color) })
					})
					ui.Text("Connect a remote computer").Style(s.FontWeight(s.Semibold), s.FontSize(14),
						s.TextColor(func() s.Color { return palette().TextPrimary }))
					settingsCaption(palette, "Pair a macOS/Windows machine with a grove-pair:// invite, or connect to a Linux server over SSH.").
						Style(s.MaxWidth(420), s.TextAlign(s.Center))
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						actionButton(palette, "Pair Peer Computer…", func() ButtonVariant { return BtnPrimary },
							func() bool { return busy() || act.OpenAddComputer == nil }, func() { openAdd(AddComputerPeer) }).
							Style(s.Height(32), s.Padding(0, 14))
						actionButton(palette, "Connect Linux SSH…", func() ButtonVariant { return BtnSecondary },
							func() bool { return busy() || act.OpenAddComputer == nil }, func() { openAdd(AddComputerSSH) }).
							Style(s.Height(32), s.Padding(0, 14))
					})
				})
				return
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				settingsSectionTitle(palette, "Configured remote computers")
				settingsUnit(palette, strconv.Itoa(len(hosts)))
				ui.Box().Style(s.Grow(1))
				actionButton(palette, "+ Pair Peer…", func() ButtonVariant { return BtnSecondary },
					func() bool { return busy() || act.OpenAddComputer == nil }, func() { openAdd(AddComputerPeer) })
				actionButton(palette, "+ Linux SSH…", func() ButtonVariant { return BtnSecondary },
					func() bool { return busy() || act.OpenAddComputer == nil }, func() { openAdd(AddComputerSSH) })
			})
			ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(210)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
					for i, h := range hosts {
						if i > 0 {
							settingsHairline(palette)
						}
						host := h
						kindLabel := "Peer"
						detail := host.Address
						if host.Kind == config.HostKindSSH {
							kindLabel = "SSH"
							detail = host.SSHTarget
						}
						ui.Row().Style(s.Width(s.Fill), s.Padding(9, 4), s.Align(s.Center), s.Gap(10),
							s.Radius(theme.RadiusSm), palette.style(func(p theme.Palette) s.Attr {
								return s.Hover(s.Background(p.BgHover))
							})).Children(func() {
							ui.Box().Style(s.Width(28), s.Height(28), s.NoShrink(true), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
								s.Background(func() s.Color { return palette().HostRemoteSubtle })).Children(func() {
								ui.DynamicOn(func() s.Color { return palette().HostRemote }, func(color s.Color) { vecRemoteGlobe(color) })
							})
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
									ui.Text(cmp.Or(host.Name, host.ID)).Style(s.FontWeight(s.Semibold), s.SingleLine(true), s.Ellipsis("…"),
										s.FontSize(func() float32 { return palette().FontBody }), s.TextColor(func() s.Color { return palette().TextPrimary }))
									ui.Dynamic(func() {
										p := palette()
										Badge(p, kindLabel, p.HostRemote, p.HostRemoteSubtle)
									})
								})
								if detail != "" {
									settingsCaption(palette, detail).Style(s.Font(theme.FontMono), s.FontSize(11), s.SingleLine(true), s.Ellipsis("…"))
								}
							})
							if act.RemoveRemoteHost != nil {
								settingsCloseButton(palette, "Remove remote host "+cmp.Or(host.Name, host.ID), true, func() {
									act.RemoveRemoteHost(host.ID)
								}).Disabled(busy).Style(s.Width(26), s.Height(26))
							}
						})
					}
				})
			})
		})
	})
}

func workspaceRootList(palette settingsPalette, roots *ui.Signal[[]string], busy func() bool) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
		ui.DynamicOn(func() string { return strings.Join(roots.Get(), "\x00") }, func(_ string) {
			items := roots.Peek()
			for i, root := range items {
				if i > 0 {
					settingsHairline(palette)
				}
				idx := i
				ui.Row().Style(s.Width(s.Fill), s.Padding(9, 4), s.Align(s.Center), s.Gap(10),
					s.Radius(theme.RadiusSm), palette.style(func(p theme.Palette) s.Attr {
						return s.Hover(s.Background(p.BgHover))
					})).Children(func() {
					workspaceFolderTile(palette, 28)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
						ui.Text(filepath.Base(workspacePathKey(root))).Style(s.FontWeight(s.Semibold), s.SingleLine(true), s.Ellipsis("…"),
							s.FontSize(func() float32 { return palette().FontBody }), s.TextColor(func() s.Color { return palette().TextPrimary }))
						settingsCaption(palette, settingsDisplayPath(root)).Tooltip(root).
							Style(s.Font(theme.FontMono), s.FontSize(11), s.SingleLine(true), s.Ellipsis("…"))
					})
					settingsCloseButton(palette, "Remove root", true, func() {
						roots.Set(slices.Delete(slices.Clone(roots.Peek()), idx, idx+1))
					}).Disabled(busy).Style(s.Width(26), s.Height(26))
				})
			}
		})
	})
}

func workspaceFolderTile(palette settingsPalette, size float32) {
	ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color { return palette().AccentSubtle })).Children(func() {
		ui.DynamicOn(func() s.Color { return palette().Accent }, func(color s.Color) { vecRepoFolder(color) })
	})
}

func workspacePickerButton(palette settingsPalette, title string, variant ButtonVariant, disabled func() bool, pick func()) ui.Element {
	btn := styledActionButton(palette, func() ButtonVariant { return variant }, disabled, pick).
		Label(title).Style(s.Height(func() float32 { return settingsControlHeight(palette()) }), s.Padding(0, 12), s.Gap(7))
	if variant == BtnSecondary {
		btn.Style(s.BorderColor(func() s.Color { return palette().Accent.Alpha(.4) }))
	}
	return btn.Children(func() {
		ui.DynamicOn(func() s.Color {
			p := palette()
			if variant == BtnPrimary {
				if p.Dark {
					return p.AccentText
				}
				return p.TextInverse
			}
			return p.Accent
		}, func(color s.Color) { vecRepoFolder(color) })
		ui.Text(title).Style(s.SingleLine(true))
	})
}

func settingsPickRoots(act Actions, roots *ui.Signal[[]string], busy func() bool) func() {
	active := true
	ui.OnCleanup(func() { active = false })
	return func() {
		if act.PickWorkspaceFolders == nil || busy() {
			return
		}
		act.PickWorkspaceFolders(func(paths []string) {
			if active && !busy() {
				appendWorkspaceRoots(roots, paths)
			}
		})
	}
}

func workspaceManualPath(palette settingsPalette, roots *ui.Signal[[]string], path *ui.Signal[string], placeholder string, busy func() bool) ui.Element {
	add := func() {
		if !busy() {
			appendWorkspaceRoots(roots, []string{path.Peek()})
			path.Set("")
		}
	}
	return ui.Row().Style(s.MinWidth(180), s.Gap(6), s.Align(s.Center)).Children(func() {
		input := ui.TextInput(path).Placeholder(placeholder).OnSubmit(add)
		input.Label("Add workspace root").Disabled(busy).Style(s.Grow(1), s.MinWidth(0), settingsInputStyle(palette, true))
		actionButton(palette, "Add", func() ButtonVariant { return BtnSecondary },
			func() bool { return strings.TrimSpace(path.Get()) == "" || busy() }, add).
			Style(s.Height(func() s.Length { return s.Px(settingsControlHeight(palette())) }))
	})
}

func workspacePathKey(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
		}
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}

func appendWorkspaceRoots(roots *ui.Signal[[]string], paths []string) {
	next := slices.Clone(roots.Peek())
	seen := make(map[string]bool, len(next)+len(paths))
	for _, path := range next {
		seen[workspacePathKey(path)] = true
	}
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		key := workspacePathKey(path)
		if !seen[key] {
			next = append(next, settingsDisplayPath(key))
			seen[key] = true
		}
	}
	roots.Set(next)
}
