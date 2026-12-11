package views

import (
	"cmp"
	"os"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
)

const settingsDefaultPath = "~/.config/grove/config.toml"

var settingsTitles = [...]string{"Appearance", "Workspace", "Tools & Diff", "Health & Maintenance", "Keyboard Shortcuts", "Git & Auth", "Remote"}
var settingsSubtitles = [...]string{
	"Customize theme, typography scale, commit graph order, and live diff preview.",
	"Manage scanned directories, discovery concurrency, worktrees, and repository groups.",
	"Configure external editors, terminals, diff display preferences, and large-file safeguards.",
	"Set repository size alerts, fsmonitor thresholds, and automated ref cleanup rules.",
	"Fork-aligned defaults. Click a shortcut to record, or press Backspace to clear.",
	"Select Git toolchain, global identity, HTTPS keychain credentials, and SSH keys.",
	"Share this computer's repositories via mTLS and manage connected remote computers.",
}

func (sp *SplitState) openSettings(tab SettingsTab, act Actions) {
	if act.OpenSettings != nil {
		act.OpenSettings(tab)
	} else {
		sp.settingsTab.Set(tab)
		sp.settingsOpen.Set(true)
	}
}

func (sp *SplitState) closeSettings(act Actions) {
	sp.settingsOpen.Set(false)
	safeCall(act.CloseSettings)
}

func (sp *SplitState) setSettingsTab(tab SettingsTab, act Actions) {
	if act.SetSettingsTab != nil {
		act.SetSettingsTab(tab)
	} else {
		sp.settingsTab.Set(tab)
	}
}

func (sp *SplitState) toggleSettings(tab SettingsTab, act Actions) {
	if !sp.settingsOpen.Peek() {
		sp.openSettings(tab, act)
	} else if sp.settingsTab.Peek() == tab {
		sp.closeSettings(act)
	} else {
		sp.setSettingsTab(tab, act)
	}
}

type settingsPalette func() theme.Palette

func (palette settingsPalette) style(fn func(theme.Palette) s.Attr) s.Attr {
	return s.Dynamic(func() s.Attr { return fn(palette()) })
}

func settingsModal(read func() *ViewModel, palette settingsPalette, act Actions, splits *SplitState) {
	type selection struct {
		open bool
		tab  SettingsTab
	}
	ui.Watch(func() selection {
		vm := read()
		return selection{vm.SettingsOpen, vm.SettingsTab}
	}, func(current, _ selection) {
		if act.OpenSettings != nil || current.open {
			splits.settingsTab.Set(current.tab)
			splits.settingsOpen.Set(current.open)
		}
	})
	ui.Watch(splits.settingsOpen.Get, func(open, wasOpen bool) {
		if !open && wasOpen {
			safeCall(act.CloseSettings)
		}
	})
	size := ui.Current().Size()
	width := func() float32 { return min(980, max(760, size.Get().Width-72)) }
	railWidth := func() float32 {
		if width() < 900 {
			return 196
		}
		return 220
	}
	canvasPadding := func() float32 {
		if width() < 900 {
			return 24
		}
		return 32
	}
	contentWidth := func() float32 { return width() - railWidth() - 2*canvasPadding() - 1 }
	ui.DialogBase(splits.settingsOpen, func(backdrop, panel ui.Element) {
		closeSheet := func() { splits.closeSettings(act) }
		recordingShortcut := ui.NewSignal(false)
		ui.DynamicOn(func() string {
			return ResolveShortcutsFor(read()).Signature()
		}, func(string) {
			// Anchor shortcuts to a live child node so DynamicOn's staging group isn't retired out from under them.
			ui.Box().Style(s.Position(s.Absolute), s.Width(0), s.Height(0)).Children(func() {
				resolved := ResolveShortcutsFor(ui.Untrack(read))
				bind := func(id string, fn func()) {
					if k := resolved.Binding(id); !k.IsZero() {
						ui.Shortcut(k.Mods, k.Key, func() {
							if !recordingShortcut.Peek() {
								fn()
							}
						})
					}
				}
				bind(CmdSettings, closeSheet)
				bind(CmdKeyboardShortcuts, func() { splits.toggleSettings(SettingsShortcuts, act) })
				bind(CmdIncreaseFont, func() { safeCall(act.IncreaseFontSize) })
				shiftEqual := ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyEqual}
				if resolved.Binding(CmdIncreaseFont) == (ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyEqual}) {
					if _, taken := resolved.OwnerOf(shiftEqual, ""); !taken {
						ui.Shortcut(shiftEqual.Mods, shiftEqual.Key, func() {
							if !recordingShortcut.Peek() {
								safeCall(act.IncreaseFontSize)
							}
						})
					}
				}
				bind(CmdDecreaseFont, func() { safeCall(act.DecreaseFontSize) })
				bind(CmdResetFont, func() { safeCall(act.ResetFontSizes) })
				bind(CmdToggleSideBySide, func() { safeCall(act.ToggleSideBySide) })
			})
		})

		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		query := ui.NewSignal("")
		panel.Label("Settings").Style(settingsSheetStyle(palette),
			s.Width(func() s.Length { return s.Px(width()) }),
			s.Height(func() s.Length { return s.Px(min(700, max(500, size.Get().Height-64))) })).
			OnKey(func(key ui.KeyEvent) bool {
				if !recordingShortcut.Peek() && key.Key == ui.KeyEscape && key.Mods == 0 && query.Peek() != "" {
					query.Set("")
					return true
				}
				return false
			})
		drafts := newSettingsDrafts(read)
		saveCurrentTab := func() {
			if recordingShortcut.Peek() {
				return
			}
			tab := splits.settingsTab.Peek()
			if tab >= SettingsWorkspace && tab <= SettingsHealth {
				drafts.save(read, act, tab)
			}
		}
		splits.saveSettings = saveCurrentTab
		ui.OnCleanup(func() { splits.saveSettings = nil })
		ui.Shortcut(ui.Cmd, ui.KeyS, saveCurrentTab)
		ui.Watch(query.Get, func(value, _ string) {
			if strings.TrimSpace(value) == "" || settingsSearchCount(read, splits.settingsTab.Peek(), value) > 0 {
				return
			}
			for tab := SettingsAppearance; tab <= SettingsRemote; tab++ {
				if settingsSearchCount(read, tab, value) > 0 {
					splits.setSettingsTab(tab, act)
					return
				}
			}
		})
		groupOrderDraft := drafts.values[groupOrderSetting.label]
		ui.Watch(func() string { return groupOrderSetting.value(settingsConfig(read)) }, func(order, previous string) {
			if groupOrderDraft.Get() == previous {
				groupOrderDraft.Set(order)
			}
		})
		lastSaved := read().SettingsSaved
		previousConfig := settingsConfig(read)
		ui.Watch(func() uint64 { return read().SettingsSaved }, func(saved, _ uint64) {
			if saved == lastSaved {
				return
			}
			cfg := settingsConfig(read)
			for tab := SettingsWorkspace; tab <= SettingsHealth; tab++ {
				if tab == drafts.savingTab || !drafts.dirty(previousConfig, tab) {
					drafts.reset(cfg, tab)
				}
			}
			lastSaved, previousConfig, drafts.savingTab = saved, cfg, SettingsAppearance
		})
		ui.Watch(func() string { return read().SettingsError }, func(message, _ string) {
			if message != "" && drafts.savingTab != SettingsAppearance {
				drafts.errors[drafts.savingTab].Set(message)
				drafts.savingTab = SettingsAppearance
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
			settingsRail(read, palette, act, splits, drafts, query, railWidth)
			ui.Box().Style(s.Width(1), s.Height(s.Fill), s.NoShrink(true),
				s.Background(func() s.Color { return palette().BorderHairline }))
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0),
				s.Background(func() s.Color { return settingsCanvasBg(palette()) })).Children(func() {
				ui.DynamicOn(splits.settingsTab.Get, func(tab SettingsTab) {
					settingsHeader(read, palette, act, drafts, tab, canvasPadding, closeSheet)
					settingsHairline(palette)
					ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.AlignSelf(s.Center), s.MaxWidth(func() s.Length { return s.Px(720 + 2*canvasPadding()) }), s.Gap(24),
							s.Dynamic(func() s.Attr {
								if width() < 900 {
									return s.Padding(20, 24, 24, 24)
								}
								return s.Padding(24, 32, 28, 32)
							})).Children(func() {
							ui.DynamicOn(query.Get, func(value string) {
								if strings.TrimSpace(value) != "" && settingsSearchCount(read, tab, value) == 0 {
									settingsCaption(palette, "No matching settings.")
									return
								}
								switch tab {
								case SettingsAppearance:
									settingsAppearance(read, palette, act, value, contentWidth)
								case SettingsShortcuts:
									settingsShortcuts(read, palette, act, recordingShortcut, value)
								case SettingsGitAuth:
									settingsGitAuth(read, palette, act, value)
								case SettingsRemote:
									settingsRemote(read, palette, act, value)
								default:
									settingsFields(read, palette, act, drafts, tab, closeSheet, value, contentWidth)
								}
							})
						})
					})
					if tab >= SettingsWorkspace && tab <= SettingsHealth {
						settingsFooter(read, palette, act, drafts, tab)
					}
				})
			})
		})
	})
}

func settingsRailBg(p theme.Palette) s.Color {
	if p.Dark {
		return s.Hex("#14161B")
	}
	return s.Hex("#F1F3F6")
}

func settingsCanvasBg(p theme.Palette) s.Color {
	if p.Dark {
		return s.Hex("#191B21")
	}
	return s.Hex("#F7F8FA")
}

func settingsCardBg(p theme.Palette) s.Color {
	if p.Dark {
		return s.Hex("#20232B")
	}
	return s.Hex("#FFFFFF")
}

func settingsSheetStyle(palette settingsPalette) s.Attr {
	return modalSheetChrome(palette)
}

func settingsHeader(read func() *ViewModel, palette settingsPalette, act Actions, drafts *settingsDrafts, tab SettingsTab, pad func() float32, close func()) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.NoShrink(true),
		palette.style(func(p theme.Palette) s.Attr {
			bg := s.RGBA(255, 255, 255, 0.55)
			if p.Dark {
				bg = s.RGBA(255, 255, 255, 0.015)
			}
			return s.Of(s.Height(max(60, min(p.FontModalTitle*2+30, 72))), s.Padding(0, pad()), s.Background(bg))
		})).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(settingsTitles[tab]).Style(s.SingleLine(true), s.Ellipsis("…"), s.FontWeight(s.Semibold),
				palette.style(func(p theme.Palette) s.Attr {
					return s.Of(s.FontSize(min(p.FontModalTitle+3, 20)), s.TextColor(p.TextPrimary))
				}))
			ui.Text(settingsSubtitles[tab]).Style(s.SingleLine(true), s.Ellipsis("…"), palette.style(func(p theme.Palette) s.Attr {
				return s.Of(s.FontSize(min(p.FontBodySm, 13)), s.TextColor(p.TextMuted))
			}))
		})
		ui.Dynamic(func() {
			p, cfg := palette(), settingsConfig(read)
			switch {
			case drafts.needsRescan(cfg, tab):
				Badge(p, "• Rescan needed", p.Modified, p.Modified.Alpha(.12))
			case drafts.dirty(cfg, tab):
				Badge(p, "• Unsaved", p.Accent, p.AccentSubtle)
			case tab == SettingsAppearance || tab == SettingsShortcuts:
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
					vecCheck(p.HealthOK)
					ui.Text("Auto-saved").Style(s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(p.TextMuted), s.SingleLine(true))
				})
			}
		})
		if tab == SettingsShortcuts {
			actionButton(palette, "Reset All", func() ButtonVariant { return BtnSecondary },
				func() bool { return act.ResetAllShortcuts == nil || !ResolveShortcutsFor(read()).HasOverrides() },
				func() { safeCall(act.ResetAllShortcuts) },
			).Style(s.Height(28))
		}
		settingsCloseButton(palette, "Close Settings (Esc)", false, close).Style(s.Width(28), s.Height(28), s.Radius(theme.RadiusMd))
	})
}

func settingsGroveMark(palette settingsPalette, size float32) {
	mark := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(theme.RadiusMd),
		s.Background(func() s.Color { return palette().AccentSubtle })).Draw(func(painter *ui.Painter, r ui.Rect) {
		p := palette()
		k := r.W / 64
		painter.Transform(ui.Scaling(k, k).Then(ui.Translation(r.X+r.W*.125, r.Y+r.H*.125)), func() {
			painter.FillPath(heroPine, p.Accent)
			painter.FillPath(companionPine, p.Accent.Alpha(.7))
			painter.StrokePath(groveGround, 2, p.Accent)
		})
	})
	ui.Watch(func() s.Color { return palette().Accent }, func(_, _ s.Color) { mark.Repaint() })
}

func settingsRail(read func() *ViewModel, palette settingsPalette, act Actions, splits *SplitState, drafts *settingsDrafts, query *ui.Signal[string], width func() float32) {
	ui.Column().Style(s.Width(func() s.Length { return s.Px(width()) }), s.Height(s.Fill), s.NoShrink(true), s.Padding(18, 12, 14, 12), s.Gap(4),
		s.Background(func() s.Color { return settingsRailBg(palette()) })).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Padding(0, 4, 10, 4)).Children(func() {
			settingsGroveMark(palette, 24)
			ui.Text("Settings").Style(s.Grow(1), s.FontWeight(s.Semibold), palette.style(func(p theme.Palette) s.Attr {
				return s.Of(s.FontSize(min(p.FontModalTitle, 15)), s.TextColor(p.TextPrimary))
			}))
			settingsShortcutKeycap(read, palette, CmdSettings)
		})
		ui.Box().Style(s.Width(s.Fill)).Children(func() {
			entry := ui.TextInput(query).Placeholder("Filter settings…")
			entry.Label("Filter settings").Style(s.Width(s.Fill), settingsInputStyle(palette, false),
				s.Height(30), s.Padding(0, 8, 0, 26), s.Radius(7), s.FontSize(func() float32 { return min(palette().FontBodySm, 13) }),
				palette.style(func(p theme.Palette) s.Attr {
					focusBorder := s.RGBA(15, 23, 42, 0.24)
					if p.Dark {
						focusBorder = s.RGBA(255, 255, 255, 0.22)
					}
					return s.Focused(s.BorderColor(focusBorder))
				}))
			ui.Effect(func() {
				p := palette()
				if p.Dark {
					entry.FocusRingColor(s.RGBA(255, 255, 255, 0.14)).FocusRingOffset(0)
				} else {
					entry.FocusRingColor(s.RGBA(15, 23, 42, 0.14)).FocusRingOffset(0)
				}
			})
			ui.Box().Style(s.Position(s.Absolute), s.Left(8), s.Top(8)).Children(func() {
				ui.DynamicOn(func() s.Color { return palette().TextMuted }, func(c s.Color) { vecSearch(c) })
			})
		})
		for tab := SettingsAppearance; tab <= SettingsRemote; tab++ {
			if tab == SettingsAppearance {
				settingsCaption(palette, "PREFERENCES").Style(s.Margin(14, 0, 4, 6), s.FontSize(10), s.FontWeight(s.Semibold), s.LetterSpacing(.8))
			}
			active := func() bool { return splits.settingsTab.Get() == tab }
			hits := func() int { return settingsSearchCount(read, tab, query.Get()) }
			ui.ButtonBase().Label(settingsTitles[tab]).AccessSelected(active).OnClick(func() { splits.setSettingsTab(tab, act) }).
				Style(s.Width(s.Fill), s.Padding(0, 9), s.Gap(8), s.Radius(7), s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Start),
					s.Cursor(s.CursorPointer), controlTransition(), palette.style(func(p theme.Palette) s.Attr {
						bg, border, hover := s.Transparent, s.Transparent, p.BgHover
						var shadow []s.BoxShadow
						if active() {
							if p.Dark {
								bg, hover = s.Hex("#222630"), s.Hex("#222630")
								border = s.RGBA(255, 255, 255, 0.09)
								shadow = darkControlShadow
							} else {
								bg, hover = s.Hex("#FFFFFF"), s.Hex("#FFFFFF")
								border = s.RGBA(15, 23, 42, 0.08)
								shadow = lightControlShadow
							}
						}
						return s.Of(s.Height(max(34, min(p.RepoRowHeight+6, 38))), s.Background(bg), s.BorderColor(border),
							s.Shadow(shadow), s.Hover(s.Background(hover)))
					})).Children(func() {
				fg := func() s.Color {
					if active() {
						return palette().Accent
					}
					return palette().TextMuted
				}
				if tab == SettingsRemote {
					ui.DynamicOn(fg, func(c s.Color) { vecRemoteGlobe(c) })
				} else {
					icon := ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
						drawSettingsGlyph(p, r, tab, fg())
					})
					ui.Watch(fg, func(_, _ s.Color) { icon.Repaint() })
				}
				ui.Text(settingsTitles[tab]).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), palette.style(func(p theme.Palette) s.Attr {
					color, weight := p.TextSecondary, s.Medium
					if active() {
						color, weight = p.TextPrimary, s.Semibold
					} else if strings.TrimSpace(query.Get()) != "" && hits() == 0 {
						color = p.TextMuted
					}
					return s.Of(s.FontSize(min(p.FontBodySm, 14)), s.TextColor(color), s.FontWeight(weight))
				}))
				ui.Show(func() bool { return drafts.dirty(settingsConfig(read), tab) }, func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(func() s.Color { return palette().Accent }))
				})
				ui.DynamicOn(func() int {
					if strings.TrimSpace(query.Get()) == "" {
						return -1
					}
					return hits()
				}, func(count int) {
					if count > 0 {
						settingsUnit(palette, func() string { return strconv.Itoa(count) }).Style(s.FontSize(10), s.Padding(1, 4))
					} else if count < 0 && tab == SettingsShortcuts {
						ui.DynamicOn(func() string { return ResolveShortcutsFor(read()).Display(CmdKeyboardShortcuts) }, func(keys string) {
							if keys != "" {
								settingsCaption(palette, keys).Style(s.FontSize(10), s.NoShrink(true))
							}
						})
					}
				})
			})
		}
		ui.Box().Style(s.Grow(1))
		settingsHairline(palette)
		ui.Column().Style(s.Padding(8, 4, 0, 4), s.Gap(2)).Children(func() {
			settingsCaption(palette, func() string { return settingsDisplayPath(read().ConfigPath) }).
				Tooltip(func() string { return cmp.Or(read().ConfigPath, settingsDefaultPath) }).
				Style(s.Font(theme.FontMono), s.FontSize(10.5), s.SingleLine(true), s.Ellipsis("…"))
			settingsCaption(palette, "Grove 2.0").Style(s.FontSize(10.5))
		})
	})
}

func drawSettingsGlyph(p *ui.Painter, r ui.Rect, tab SettingsTab, fg s.Color) {
	x, y := r.X, r.Y
	switch tab {
	case SettingsAppearance:
		circle := ui.Rect{X: x + 1, Y: y + 1, W: 12, H: 12}
		var right ui.Path
		right.MoveTo(x+7, y).LineTo(x+14, y).LineTo(x+14, y+14).LineTo(x+7, y+14).Close()
		p.ClipPath(&right, func() { p.Fill(circle, fg, 6) })
		p.Border(circle, fg, 1.25, 6)
	case SettingsWorkspace:
		p.Border(ui.Rect{X: x + 1, Y: y + 4, W: 12, H: 8}, fg, 1.25, 2)
		p.Line(x+2, y+2, x+6, y+2, 1.25, fg)
		p.Line(x+2, y+2, x+2, y+4, 1.25, fg)
	case SettingsToolsDiff:
		p.Border(ui.Rect{X: x + 1, Y: y + 2, W: 12, H: 10}, fg, 1.25, 2)
		p.Line(x+6, y+3, x+6, y+11, 1, fg)
		p.Line(x+8, y+5, x+11, y+5, 1, fg)
		p.Line(x+8, y+8, x+11, y+8, 1, fg)
	case SettingsHealth:
		p.StrokePolyline([][2]float32{{x, y + 8}, {x + 3, y + 8}, {x + 6, y + 3},
			{x + 8, y + 11}, {x + 10, y + 8}, {x + 14, y + 8}}, 1.25, fg)
	case SettingsShortcuts:
		p.Border(ui.Rect{X: x + 1, Y: y + 3, W: 12, H: 8}, fg, 1.25, 2)
		p.Line(x+3, y+5.5, x+6, y+5.5, 1, fg)
		p.Line(x+8, y+5.5, x+11, y+5.5, 1, fg)
		p.Line(x+4, y+8, x+10, y+8, 1, fg)
	case SettingsGitAuth:
		p.Border(ui.Rect{X: x + 1, Y: y + 4, W: 5, H: 5}, fg, 1.25, 2.5)
		p.Line(x+6, y+6.5, x+13, y+6.5, 1.25, fg)
		p.Line(x+11, y+6.5, x+11, y+9, 1.25, fg)
		p.Line(x+9, y+6.5, x+9, y+8.5, 1.25, fg)
	}
}

func settingsHairline(palette settingsPalette) {
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true),
		s.Background(func() s.Color { return palette().BorderHairline }))
}

func settingsCaption[T ui.StringValue](palette settingsPalette, text T) ui.Element {
	return ui.Text(text).Style(palette.style(func(p theme.Palette) s.Attr {
		return s.Of(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
	}))
}

func settingsCloseButton(palette settingsPalette, label string, danger bool, click func()) ui.Element {
	return ui.ButtonBase().Label(label).Tooltip(label).OnClick(click).
		Style(s.MinWidth(18), s.Padding(0, 4), s.Align(s.Center), s.Justify(s.Center), s.Radius(theme.RadiusSm),
			s.NoShrink(true), s.Cursor(s.CursorPointer), palette.style(func(p theme.Palette) s.Attr {
				hover := p.BgHover
				if danger {
					hover = p.DangerBg
				}
				return s.Of(s.Height(max(18, p.SearchHeight-6)), s.Hover(s.Background(hover)), s.Pressed(s.Background(p.BgPressed)))
			})).
		Children(func() {
			ui.DynamicOn(func() s.Color {
				p := palette()
				if danger {
					return p.Danger
				}
				return p.TextSecondary
			}, func(color s.Color) { vecClose(color) })
		})
}

func settingsSectionTitle(palette settingsPalette, title string) {
	settingsCaption(palette, title).Style(s.FontWeight(s.Semibold), s.LetterSpacing(.7), s.FontSize(func() float32 {
		return min(palette().FontCaption, 12)
	}))
}

func settingsSection(palette settingsPalette, title, hint string, body func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
			settingsSectionTitle(palette, title)
			if hint != "" {
				ui.Dynamic(func() {
					p := palette()
					if hint == "Triggers rescan" {
						Badge(p, hint, p.Modified, p.Modified.Alpha(.12))
					} else {
						Badge(p, hint, p.Accent, p.AccentSubtle)
					}
				})
			}
		})
		body()
	})
}

func settingsCardStyle(palette settingsPalette) s.Attr {
	return s.Of(s.Width(s.Fill), s.Radius(theme.RadiusLg), s.BorderWidth(1), s.Padding(14, 18),
		palette.style(func(p theme.Palette) s.Attr {
			if p.Dark {
				return s.Of(
					s.Background(settingsCardBg(p)),
					s.BorderColor(s.RGBA(255, 255, 255, 0.075)),
					s.Shadow([]s.BoxShadow{
						{Y: 1, Blur: 3, Color: s.RGBA(0, 0, 0, 0.22)},
						{Y: 1, Blur: 0, Color: s.RGBA(255, 255, 255, 0.045), Inset: true},
					}),
				)
			}
			return s.Of(
				s.Background(settingsCardBg(p)),
				s.BorderColor(s.RGBA(15, 23, 42, 0.08)),
				s.Shadow(lightControlShadow),
			)
		}))
}

func settingsGroup(palette settingsPalette, title, hint string, rows ...func()) {
	if len(rows) == 0 {
		return
	}
	settingsSection(palette, title, hint, func() {
		ui.Column().Style(settingsCardStyle(palette), s.Padding(0, 18)).Children(func() {
			for i, row := range rows {
				if i > 0 {
					settingsHairline(palette)
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(14, 0)).Children(row)
			}
		})
	})
}

func settingsLabel(palette settingsPalette, label string, caption func() string) {
	ui.Text(label).Style(s.FontWeight(s.Medium), palette.style(func(p theme.Palette) s.Attr {
		return s.Of(s.FontSize(p.FontBody), s.TextColor(p.TextPrimary))
	}))
	settingsCaption(palette, caption).Style(palette.style(func(p theme.Palette) s.Attr {
		return s.Of(s.FontSize(min(p.FontBodySm, 14)), s.TextColor(p.TextSecondary))
	}))
}

func settingsRow(palette settingsPalette, label string, caption func() string, control func()) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.Wrap(true)).Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(220), s.MinWidth(180), s.Gap(2)).
			Children(func() { settingsLabel(palette, label, caption) })
		ui.Row().Style(s.Align(s.Center), s.Justify(s.End), s.Gap(6), s.NoShrink(true)).Children(control)
	})
}

func settingsKeycap(palette settingsPalette, keys string) {
	ui.Text(keys).Style(s.Font(theme.FontMono), s.NoShrink(true), s.SingleLine(true), s.Padding(2, 7),
		s.BorderWidth(1), s.Radius(5), palette.style(func(p theme.Palette) s.Attr {
			if p.Dark {
				return s.Of(
					s.FontSize(min(p.FontCaption, 12)), s.TextColor(p.TextPrimary),
					s.Background(s.Hex("#262A34")), s.BorderColor(s.RGBA(255, 255, 255, 0.12)),
					s.Shadow([]s.BoxShadow{
						{Y: 1, Color: s.RGBA(0, 0, 0, 0.35)},
						{Y: 1, Color: s.RGBA(255, 255, 255, 0.08), Inset: true},
					}),
				)
			}
			return s.Of(
				s.FontSize(min(p.FontCaption, 12)), s.TextColor(p.TextPrimary),
				s.Background(s.Hex("#FFFFFF")), s.BorderColor(s.RGBA(15, 23, 42, 0.14)),
				s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(15, 23, 42, 0.10)}),
			)
		}))
}

func settingsShortcutKeycap(read func() *ViewModel, palette settingsPalette, id string) {
	ui.DynamicOn(func() string { return ResolveShortcutsFor(read()).Display(id) }, func(keys string) {
		if keys != "" {
			settingsKeycap(palette, keys)
		}
	})
}

func settingsUnit[T ui.StringValue](palette settingsPalette, label T) ui.Element {
	return settingsCaption(palette, label).Style(s.NoShrink(true), s.SingleLine(true), s.Font(theme.FontMono),
		s.FontSize(11), s.Padding(3, 7), s.Radius(theme.RadiusSm), s.BorderWidth(1),
		s.Background(func() s.Color { return palette().BgControl }),
		s.BorderColor(func() s.Color { return palette().BorderHairline }),
		s.TextColor(func() s.Color { return palette().TextSecondary }))
}

func settingsControlHeight(p theme.Palette) float32 { return max(32, p.SearchHeight+6) }

func settingsTwoColumns(palette settingsPalette, twoColumns func() bool, divider bool, children ...func()) {
	ui.DynamicOn(twoColumns, func(two bool) {
		if !two {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				for _, child := range children {
					child()
				}
			})
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.Align(s.Start)).Children(func() {
			for i, child := range children {
				if i > 0 && divider {
					ui.Box().Style(s.Width(1), s.AlignSelf(s.Stretch), s.NoShrink(true), s.Background(func() s.Color { return palette().BorderHairline }))
				}
				ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(child)
			}
		})
	})
}

func settingsDisplayPath(path string) string {
	path = cmp.Or(path, settingsDefaultPath)
	if home := os.Getenv("HOME"); home != "" {
		if tail, ok := strings.CutPrefix(path, home+"/"); ok {
			return "~/" + tail
		}
	}
	return path
}
