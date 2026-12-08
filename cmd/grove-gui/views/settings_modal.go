package views

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
)

const settingsDefaultPath = "~/.config/grove/config.toml"

var settingsTitles = [...]string{"Appearance", "Workspace", "Tools & Diff", "Health & Maintenance", "Keyboard Shortcuts"}
var settingsNav = [...]string{"Appearance", "Workspace", "Tools & Diff", "Health", "Shortcuts"}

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
	width := func() float32 { return min(720, max(320, size.Get().Width-48)) }
	ui.DialogBase(splits.settingsOpen, func(backdrop, panel ui.Element) {
		closeSheet := func() { splits.closeSettings(act) }
		ui.Shortcut(ui.Cmd, ui.KeyComma, closeSheet)
		ui.Shortcut(ui.Cmd, ui.KeySlash, func() { splits.toggleSettings(SettingsShortcuts, act) })
		ui.Shortcut(ui.Cmd, ui.KeyEqual, func() { safeCall(act.IncreaseFontSize) })
		ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual, func() { safeCall(act.IncreaseFontSize) })
		ui.Shortcut(ui.Cmd, ui.KeyMinus, func() { safeCall(act.DecreaseFontSize) })
		ui.Shortcut(ui.Cmd, ui.Key0, func() { safeCall(act.ResetFontSizes) })
		ui.Shortcut(ui.Cmd, ui.KeyD, func() { safeCall(act.ToggleSideBySide) })

		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		panel.Label("Settings").Style(
			s.Width(func() s.Length { return s.Px(width()) }),
			s.Height(func() s.Length { return s.Px(min(560, max(380, size.Get().Height-48))) }),
			s.Radius(theme.RadiusLg), s.BorderWidth(1), s.Shadow(cardShadow), s.Overflow(s.Clip),
			s.Background(func() s.Color { return palette().BgElevated }),
			s.BorderColor(func() s.Color { return palette().BorderStrong }))
		drafts := newSettingsDrafts(read)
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
			settingsRail(palette, act, splits)
			ui.Box().Style(s.Width(1), s.Height(s.Fill), s.NoShrink(true),
				s.Background(func() s.Color { return palette().BorderHairline }))
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
				ui.Row().Style(s.Height(func() s.Length { return s.Px(max(40, min(palette().SubHeaderHeight+8, 46))) }),
					s.Padding(0, 16, 0, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(func() string { return settingsTitles[splits.settingsTab.Get()] }).Style(
						s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.FontWeight(s.Semibold),
						palette.style(func(p theme.Palette) s.Attr { return s.Of(s.FontSize(p.FontModalTitle), s.TextColor(p.TextPrimary)) }))
					settingsMiniAction(palette, "×", "Close Settings (Esc)", false, closeSheet)
				})
				settingsHairline(palette)
				ui.DynamicOn(splits.settingsTab.Get, func(tab SettingsTab) {
					ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Padding(16, 20, 20, 20), s.Gap(14)).Children(func() {
							switch tab {
							case SettingsAppearance:
								settingsAppearance(read, palette, act)
							case SettingsShortcuts:
								settingsShortcuts(palette, func() bool { return width()-207 >= 460 && palette().UISize < 16 })
							default:
								settingsFields(read, palette, act, drafts, tab, closeSheet)
							}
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

func settingsRail(palette settingsPalette, act Actions, splits *SplitState) {
	ui.Column().Style(s.Width(164), s.Height(s.Fill), s.NoShrink(true), s.Padding(14, 10, 12, 10), s.Gap(3),
		s.Background(func() s.Color { return palette().BgSidebar })).Children(func() {
		ui.Text("Settings").Style(s.Padding(0, 8, 8, 8), s.FontWeight(s.Semibold), palette.style(func(p theme.Palette) s.Attr {
			return s.Of(s.FontSize(min(p.FontModalTitle, 17)), s.TextColor(p.TextPrimary))
		}))
		for i, label := range settingsNav {
			tab := SettingsTab(i)
			active := func() bool { return splits.settingsTab.Get() == tab }
			ui.ButtonBase().Label(label).AccessSelected(active).
				OnClick(func() { splits.setSettingsTab(tab, act) }).
				Style(s.Width(s.Fill), s.Padding(0, 8), s.Gap(8), s.Radius(theme.RadiusMd), s.Align(s.Center), s.Justify(s.Start),
					s.Cursor(s.CursorPointer), palette.style(func(p theme.Palette) s.Attr {
						bg, hover := s.Transparent, p.BgHover
						if active() {
							bg, hover = p.BgSelected, p.BgSelected
						}
						return s.Of(s.Height(max(28, min(p.RepoRowHeight, 34))), s.Background(bg), s.Hover(s.Background(hover)))
					})).Children(func() {
				ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(s.Percent(50)), s.Margin(-7, 0, 0), s.Width(2.5), s.Height(14),
					s.Radius(1.5), s.Background(func() s.Color {
						if active() {
							return palette().Accent
						}
						return s.Transparent
					}))
				icon := ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
					fg := palette().TextMuted
					if active() {
						fg = palette().Accent
					}
					drawSettingsGlyph(p, r, tab, fg)
				})
				ui.Watch(func() [2]s.Color { return [2]s.Color{palette().TextMuted, palette().Accent} }, func(_, _ [2]s.Color) { icon.Repaint() })
				ui.Watch(active, func(_, _ bool) { icon.Repaint() })
				ui.Text(label).Style(s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), palette.style(func(p theme.Palette) s.Attr {
					color, weight := p.TextSecondary, s.Medium
					if active() {
						color, weight = p.TextPrimary, s.Semibold
					}
					return s.Of(s.FontSize(min(p.FontBodySm, 15)), s.TextColor(color), s.FontWeight(weight))
				}))
			})
		}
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

func settingsMiniAction(palette settingsPalette, label, tooltip string, danger bool, click func()) ui.Element {
	variant := BtnGhost
	if danger {
		variant = BtnDanger
	}
	return actionButton(palette, label, func() ButtonVariant { return variant }, func() bool { return false }, click).
		Label(tooltip).Tooltip(tooltip).Style(s.MinWidth(18), s.Padding(0, 4),
		s.Background(s.Transparent), s.BorderColor(s.Transparent),
		s.Height(func() s.Length { return s.Px(max(18, palette().SearchHeight-6)) }))
}

func settingsGroup(palette settingsPalette, title string, rows ...func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		settingsCaption(palette, title).Style(s.FontWeight(s.Semibold), s.LetterSpacing(.6))
		ui.Column().Style(s.Width(s.Fill), s.Radius(theme.RadiusMd), s.BorderWidth(1), s.Padding(10, 12), s.Gap(10),
			s.Background(func() s.Color { return palette().BgPane }), s.BorderColor(func() s.Color { return palette().BorderHairline })).
			Children(func() {
				for i, row := range rows {
					if i > 0 {
						settingsHairline(palette)
					}
					row()
				}
			})
	})
}

func settingsLabel(palette settingsPalette, label string, caption func() string) {
	ui.Text(label).Style(s.FontWeight(s.Medium), palette.style(func(p theme.Palette) s.Attr {
		return s.Of(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
	}))
	settingsCaption(palette, caption)
}

func settingsRow(palette settingsPalette, label string, caption func() string, control func()) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.Wrap(true)).Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(200), s.MinWidth(160), s.Gap(2)).
			Children(func() { settingsLabel(palette, label, caption) })
		ui.Row().Style(s.Align(s.Center), s.Justify(s.End), s.Gap(6), s.NoShrink(true)).Children(control)
	})
}

func settingsKeycap(palette settingsPalette, keys string) {
	ui.Text(keys).Style(s.Font(theme.FontMono), s.NoShrink(true), s.SingleLine(true), s.Padding(2, 5),
		s.BorderWidth(1), s.Radius(theme.RadiusSm), palette.style(func(p theme.Palette) s.Attr {
			return s.Of(s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary), s.Background(p.BgControl), s.BorderColor(p.BorderHairline))
		}))
}

func settingsAppearance(read func() *ViewModel, palette settingsPalette, act Actions) {
	modes := [...]string{"system", "light", "dark"}
	settingsGroup(palette, "THEME", func() {
		settingsRow(palette, "Theme", func() string { return "Follow macOS appearance or lock a theme." }, func() {
			segmentedControl(palette, []string{"System", "Light", "Dark"}, func() int {
				switch read().AppearanceMode {
				case "light":
					return 1
				case "dark":
					return 2
				}
				return 0
			}, false, func(i int) {
				if act.SetAppearance != nil {
					act.SetAppearance(modes[i])
				}
			})
		})
	})
	settingsGroup(palette, "TYPOGRAPHY",
		func() {
			settingsStepper(palette, "UI Font Size", "Navigation, labels, and control density (10–18px).",
				func() int { return palette().UISize }, 18, act.AdjustUIFontSize)
		}, func() {
			settingsStepper(palette, "Code & Diff Font Size", "Diff code, line numbers, and monospace badges (10–20px).",
				func() int { return palette().MonoSize }, 20, act.AdjustMonoFontSize)
		}, func() {
			settingsRow(palette, "Reset Typography", func() string { return "Restore default 12px UI and 12px code typography." }, func() {
				actionButton(palette, "Reset to Default", func() ButtonVariant { return BtnSecondary },
					func() bool { return act.ResetFontSizes == nil || palette().UISize == 12 && palette().MonoSize == 12 }, act.ResetFontSizes)
				settingsKeycap(palette, "⌘0")
			})
		})
	settingsGroup(palette, "COMMITS & DIFF", func() {
		settingsRow(palette, "Commit Sort Order", func() string {
			return "Order commits by date (--date-order) or branch topology (--topo-order)."
		}, func() {
			orders := [...]model.CommitSortOrder{model.SortByDate, model.SortByTopo}
			segmentedControl(palette, []string{"By Date", "Topo"}, func() int {
				if read().HistorySortOrder == model.SortByTopo {
					return 1
				}
				return 0
			}, false, func(i int) {
				if act.SetHistorySortOrder != nil {
					act.SetHistorySortOrder(orders[i])
				}
			})
		})
	}, func() {
		settingsRow(palette, "Diff View Mode", func() string {
			return "Show diffs side-by-side or unified (toggle anytime with ⌘D)."
		}, func() {
			segmentedControl(palette, []string{"Side-by-Side", "Unified"}, func() int {
				if read().SideBySide {
					return 0
				}
				return 1
			}, false, func(i int) {
				if act.SetDiffMode != nil {
					act.SetDiffMode(i == 0)
				}
			})
		})
	}, func() {
		settingsRow(palette, "Default Pull Mode", func() string {
			return "Strategy for single-repo Pull and ⇧⌘P (batch Pull All stays FF-only for safety)."
		}, func() {
			modes := [...]model.PullStrategy{model.PullRebase, model.PullFFOnly, model.PullMerge}
			segmentedControl(palette, []string{"Rebase", "FF Only", "Merge"}, func() int {
				return slices.Index(modes[:], read().defaultPullStrategy())
			}, false, func(i int) {
				if act.SetPullStrategy != nil {
					act.SetPullStrategy(modes[i])
				}
			})
		})
	})
	settingsCaption(palette, "PREVIEW").Style(s.FontWeight(s.Semibold), s.LetterSpacing(.6), s.Margin(0, 0, -8))
	settingsPreview(palette)
	settingsCaption(palette, func() string {
		return "Appearance preferences apply and save immediately to " + settingsDisplayPath(read().ConfigPath)
	})
}

func settingsStepper(palette settingsPalette, label, caption string, size func() int, limit int, adjust func(int)) {
	settingsRow(palette, label, func() string { return caption }, func() {
		step := func(symbol string, delta, bound int) {
			actionButton(palette, symbol, func() ButtonVariant { return BtnSecondary },
				func() bool { return adjust == nil || size() == bound }, func() { adjust(delta) }).
				Label(label+" "+symbol).Style(s.Width(24), s.Height(24), s.Padding(0))
		}
		step("−", -1, 10)
		ui.Text(func() string { return fmt.Sprintf("%dpx", size()) }).Style(
			s.Width(44), s.NoShrink(true), s.Font(theme.FontMono), s.FontFeatures("tnum"), s.TextAlign(s.Center),
			palette.style(func(p theme.Palette) s.Attr {
				return s.Of(s.FontSize(max(12, min(p.FontMonoMeta, 15))), s.TextColor(p.TextPrimary))
			}))
		step("+", 1, limit)
	})
}

func settingsPreview(palette settingsPalette) {
	const samplePath = `"` + settingsDefaultPath + `"`
	const sampleCode = "func LoadConfig(" + samplePath + ")"
	ui.Column().Style(s.Width(s.Fill), s.BorderWidth(1), s.Radius(theme.RadiusMd), s.Overflow(s.Clip),
		s.BorderColor(func() s.Color { return palette().BorderStrong }), s.Background(func() s.Color { return palette().BgCanvas })).
		Children(func() {
			ui.Row().Style(s.Padding(7, 10), s.Gap(6), s.Align(s.Center),
				s.Background(func() s.Color { return palette().BgPane })).Children(func() {
				ui.Dynamic(func() { StatusDot(palette(), model.HealthOK) })
				ui.Text("grove / main").Style(s.FontWeight(s.Semibold), s.SingleLine(true), palette.style(func(p theme.Palette) s.Attr {
					return s.Of(s.FontSize(p.FontBody), s.TextColor(p.TextPrimary))
				}))
				settingsCaption(palette, "3 changed files").Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				ui.Dynamic(func() {
					p := palette()
					Badge(p, "↑2", p.Ahead, p.Ahead.Alpha(.12))
				})
			})
			settingsHairline(palette)
			ui.Row().Style(s.Align(s.Center), s.Overflow(s.Clip),
				s.Height(func() s.Length { return s.Px(palette().DiffLineHeight) }),
				s.Background(func() s.Color { return palette().AddedBg })).Children(func() {
				ui.Box().Style(s.Width(2), s.Height(s.Fill), s.NoShrink(true), s.Background(func() s.Color { return palette().Added }))
				ui.Text("+").Style(s.Width(16), s.NoShrink(true), s.TextAlign(s.Center), s.Font(theme.FontMono),
					palette.style(func(p theme.Palette) s.Attr { return s.Of(s.FontSize(p.FontMono), s.TextColor(p.Added)) }))
				ui.Spans(func() []ui.Span {
					p := palette()
					return []ui.Span{
						{Text: "func ", Style: s.TextColor(p.SynKeyword)},
						{Text: "LoadConfig", Style: s.TextColor(p.SynFunction)},
						{Text: "(", Style: s.TextColor(p.SynPunctuation)},
						{Text: samplePath, Style: s.TextColor(p.SynString)},
						{Text: ")", Style: s.TextColor(p.SynPunctuation)},
					}
				}).Label(sampleCode).Tooltip(sampleCode).Style(s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.Font(theme.FontMono),
					s.FontSize(func() float32 { return palette().FontMono }))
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

type shortcutRow struct{ label, keys string }

type shortcutSection struct {
	title string
	rows  []shortcutRow
}

var shortcutSections = []shortcutSection{
	{"Navigation & Search", []shortcutRow{
		{"Toggle Workspace Tree", "⌘1"},
		{"Toggle Repo Navigator", "⌘2"},
		{"Local Changes", "⇧⌘L"},
		{"All Commits", "⇧⌘H"},
		{"Search repositories", "⌘K"},
		{"Filter branches and tags", "⌘B"},
		{"Search commit message or SHA", "⌘F"},
		{"Close sheet, popover, or Compare", "Esc"},
	}},
	{"Git Sync & Staging", []shortcutRow{
		{"Fetch", "⇧⌘F"},
		{"Pull (default mode)", "⇧⌘P"},
		{"Fetch All Repositories", "⌥⇧⌘F"},
		{"Pull All Repositories (FF)", "⌥⇧⌘P"},
		{"Push", "⌘P"},
		{"Stash Changes…", "⇧⌘S"},
		{"Commit or amend", "⌘↩"},
		{"Stage All", "⇧⌘A"},
		{"Unstage All", "⇧⌘U"},
		{"Refresh All", "⌘R"},
		{"Refresh Repository", "⇧⌘R"},
	}},
	{"Branches, Tags & Fork Direct Ops", []shortcutRow{
		{"New Branch…", "⌘N"},
		{"Create Tag…", "⌘T"},
		{"Check out a branch or commit", "Double-click"},
		{"Compare", "⇧ + Click"},
		{"Branch → branch to merge or rebase", "Drag"},
	}},
	{"Diff, Tools & Display", []shortcutRow{
		{"Toggle side-by-side diff", "⌘D"},
		{"Create MR / PR", "⇧⌘M"},
		{"Open in Editor", "⇧⌘O"},
		{"Health Inspection", "⇧⌘E"},
		{"Increase font size", "⌘="},
		{"Decrease font size", "⌘−"},
		{"Reset font size", "⌘0"},
		{"Settings…", "⌘,"},
		{"Keyboard Shortcuts", "⌘/"},
		{"Show or hide Grove globally", "⇧⌘G"},
	}},
}

func settingsShortcuts(palette settingsPalette, twoColumns func() bool) {
	ui.DynamicOn(twoColumns, func(two bool) {
		if !two {
			for _, section := range shortcutSections {
				shortcutGroup(palette, section, false)
			}
			return
		}
		for i := 0; i < len(shortcutSections); i += 2 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(20), s.Align(s.Start)).Children(func() {
				shortcutGroup(palette, shortcutSections[i], true)
				shortcutGroup(palette, shortcutSections[i+1], true)
			})
		}
	})
}

func shortcutGroup(palette settingsPalette, section shortcutSection, twoColumns bool) {
	group := ui.Column().Style(s.MinWidth(0), s.Gap(4))
	if twoColumns {
		group.Style(s.Grow(1), s.Basis(0))
	}
	group.Children(func() {
		ui.Text(section.title).Style(s.FontWeight(s.Semibold), s.Margin(0, 0, 3),
			palette.style(func(p theme.Palette) s.Attr { return s.Of(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary)) }))
		for _, row := range section.rows {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(row.label).Style(s.Grow(1), s.MinWidth(0), palette.style(func(p theme.Palette) s.Attr {
					return s.Of(s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
				}))
				settingsKeycap(palette, row.keys)
			})
		}
	})
}
