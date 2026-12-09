package views

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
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
				s.MaxHeight(func() s.Length { return s.Px(min(620, max(440, size.Get().Height-64))) }),
				settingsSheetStyle(palette))
			roots := ui.NewSignalFunc([]string(nil), slices.Equal)
			path, localError := ui.NewSignal(""), ui.NewSignal("")
			busy := func() bool { return read().SettingsSaving }
			pick := settingsPickRoots(act, roots, busy)
			ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0)).
				Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(24), s.Gap(14)).Children(func() {
						settingsGroveMark(palette, 40)
						ui.Text("Welcome to Grove").Style(s.FontWeight(s.Semibold), s.FontSize(24), s.TextColor(func() s.Color { return palette().TextPrimary }))
						settingsCaption(palette, "Choose the folders containing your Git repositories. Grove scans them locally and never modifies your files.")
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
									settingsSectionTitle(palette, "SELECTED FOLDERS")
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
						message := func() string { return cmp.Or(localError.Get(), read().SettingsError) }
						ui.Show(func() bool { return message() != "" }, func() { settingsErrorStrip(palette, message) })
					})
				})
			settingsHairline(palette)
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 24), s.Gap(12), s.NoShrink(true), s.Align(s.Center),
				s.Background(func() s.Color { return modalFooterBg(palette()) })).Children(func() {
				settingsCaption(palette, func() string { return "Saves to " + settingsDisplayPath(read().ConfigPath) }).
					Tooltip(func() string { return cmp.Or(read().ConfigPath, settingsDefaultPath) }).
					Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.Font(theme.FontMono))
				ui.Show(busy, func() { ui.Spinner() })
				actionButton(palette, "Start Scanning", func() ButtonVariant { return BtnPrimary },
					func() bool { return busy() || len(roots.Get()) == 0 || act.CompleteOnboarding == nil }, func() {
						localError.Set("")
						if err := act.CompleteOnboarding(slices.Clone(roots.Peek())); err != nil {
							localError.Set(err.Error())
						}
					}).Style(s.Height(34), s.Padding(0, 18))
			})
		})
	})
}

func workspaceRootList(palette settingsPalette, roots *ui.Signal[[]string], busy func() bool) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.DynamicOn(func() string { return strings.Join(roots.Get(), "\x00") }, func(_ string) {
			for i, root := range roots.Peek() {
				ui.Row().Style(s.Width(s.Fill), s.Radius(8), s.BorderWidth(1), s.Padding(10, 12), s.Align(s.Center), s.Gap(12),
					palette.style(func(p theme.Palette) s.Attr {
						bg := s.Hex("#F5F7FA")
						if p.Dark {
							bg = s.Hex("#16181E")
						}
						return s.Of(s.Background(bg), s.BorderColor(p.BorderHairline), s.Shadow(insetShadowFor(p)))
					})).Children(func() {
					workspaceFolderTile(palette, 30)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(filepath.Base(workspacePathKey(root))).Style(s.FontWeight(s.Semibold), s.SingleLine(true), s.Ellipsis("…"),
							s.FontSize(func() float32 { return palette().FontBody }), s.TextColor(func() s.Color { return palette().TextPrimary }))
						settingsCaption(palette, settingsDisplayPath(root)).Tooltip(root).
							Style(s.Font(theme.FontMono), s.FontSize(11), s.SingleLine(true), s.Ellipsis("…"))
					})
					settingsCloseButton(palette, "Remove root", true, func() {
						roots.Set(slices.Delete(slices.Clone(roots.Peek()), i, i+1))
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
