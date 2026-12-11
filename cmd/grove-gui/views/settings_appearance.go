package views

import (
	"fmt"
	"math"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
)

var settingsAppearanceSearch = [][]string{
	{"THEME", "system auto light porcelain dark graphite color macOS"},
	{"TYPOGRAPHY", "UI Font Size", "Code & Diff Font Size", "Reset Typography"},
	{"LIVE PREVIEW", "diff preview"},
	{"WORKFLOW DEFAULTS", "Commit Sort Order", "Diff View Mode", "Default Pull Mode"},
}

func settingMatches(query string, terms ...string) bool {
	haystack := strings.ToLower(strings.Join(terms, " "))
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(haystack, word) {
			return false
		}
	}
	return true
}

func appearanceMatches(query string, group int, fields ...string) bool {
	return settingMatches(query, append(fields, settingsAppearanceSearch[group][0], "Appearance")...)
}

func settingsSearchCount(read func() *ViewModel, tab SettingsTab, query string) int {
	count := 0
	add := func(match bool) {
		if match {
			count++
		}
	}
	switch tab {
	case SettingsAppearance:
		for i, group := range settingsAppearanceSearch {
			for _, field := range group[1:] {
				add(appearanceMatches(query, i, field))
			}
		}
	case SettingsShortcuts:
		return settingsShortcutsSearchCount(read, query)
	case SettingsGitAuth:
		return settingsGitAuthSearchCount(query)
	case SettingsRemote:
		return settingsRemoteSearchCount(query)
	default:
		for _, group := range settingsFieldGroups[tab] {
			for _, field := range group.fields {
				add(settingsFieldMatches(query, tab, group.title, field))
			}
		}
		switch tab {
		case SettingsWorkspace:
			add(settingsRootsMatch(query))
		case SettingsToolsDiff:
			add(settingsDiffMatches(query, "Diff Layout show side-by-side unified"))
			add(settingsDiffMatches(query, "Ignore Whitespace suppress whitespace-only changes"))
		case SettingsHealth:
			add(settingsRefsMatch(query))
			add(settingsInspectionMatch(query))
		}
	}
	return count
}

func settingsAppearance(read func() *ViewModel, palette settingsPalette, act Actions, query string, contentWidth func() float32) {
	if appearanceMatches(query, 0, settingsAppearanceSearch[0][1]) {
		settingsSection(palette, "THEME", "", func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				for i, card := range [][4]string{
					{"system", "System", "Match macOS", "System Auto"},
					{"light", "Light", "Porcelain", "Light Porcelain"},
					{"dark", "Dark", "Graphite", "Dark Graphite"},
				} {
					settingsThemeCard(palette, read, act, i, card)
				}
			})
		})
	}
	var sizeCards []func()
	if appearanceMatches(query, 1, settingsAppearanceSearch[1][1]) {
		sizeCards = append(sizeCards, func() {
			settingsStepper(palette, "UI Font Size", "Navigation, labels, and controls.",
				func() int { return palette().UISize }, 18, act.AdjustUIFontSize)
		})
	}
	if appearanceMatches(query, 1, settingsAppearanceSearch[1][2]) {
		sizeCards = append(sizeCards, func() {
			settingsStepper(palette, "Code & Diff Font Size", "Code, line numbers, and monospace metadata.",
				func() int { return palette().MonoSize }, 20, act.AdjustMonoFontSize)
		})
	}
	var typography []func()
	if len(sizeCards) > 0 {
		typography = append(typography, func() {
			settingsTwoColumns(palette, func() bool { return contentWidth() >= 620 && palette().UISize < 16 }, true, sizeCards...)
		})
	}
	if appearanceMatches(query, 1, settingsAppearanceSearch[1][3]) {
		typography = append(typography, func() {
			settingsRow(palette, "Reset Typography", func() string { return "Restore default 12px UI and 12px code scale." }, func() {
				settingsShortcutKeycap(read, palette, CmdResetFont)
				actionButton(palette, "Reset to Default", func() ButtonVariant { return BtnSecondary },
					func() bool { return act.ResetFontSizes == nil || palette().UISize == 12 && palette().MonoSize == 12 }, act.ResetFontSizes)
			})
		})
	}
	settingsGroup(palette, "TYPOGRAPHY", "", typography...)
	if appearanceMatches(query, 2, settingsAppearanceSearch[2][1]) {
		settingsSection(palette, "LIVE PREVIEW", "", func() { settingsPreview(palette) })
	}

	var workflow []func()
	if appearanceMatches(query, 3, settingsAppearanceSearch[3][1]) {
		workflow = append(workflow, func() {
			settingsRow(palette, "Commit Sort Order", func() string {
				return "Order commits by date (--date-order) or branch topology (--topo-order)."
			}, func() {
				orders := [...]model.CommitSortOrder{model.SortByDate, model.SortByTopo}
				segmentedControl(palette, []string{"By Date", "Topology"}, func() int {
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
		})
	}
	if appearanceMatches(query, 3, settingsAppearanceSearch[3][2]) {
		workflow = append(workflow, func() {
			settingsDiffLayout(read, palette, act, "Diff View Mode")
		})
	}
	if appearanceMatches(query, 3, settingsAppearanceSearch[3][3]) {
		workflow = append(workflow, func() {
			settingsRow(palette, "Default Pull Mode", func() string {
				if d := ResolveShortcutsFor(read()).Display(CmdPull); d != "" {
					return "Strategy for single-repo Pull and " + d + " (batch Pull All stays FF-only)."
				}
				return "Strategy for single-repo Pull (batch Pull All stays FF-only)."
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
	}
	settingsGroup(palette, "WORKFLOW DEFAULTS", "", workflow...)
}

func settingsThemeCard(palette settingsPalette, read func() *ViewModel, act Actions, index int, card [4]string) {
	selected := func() bool {
		mode := read().AppearanceMode
		return mode == card[0] || mode == "" && index == 0
	}
	ui.ButtonBase().Label(card[3]).AccessSelected(selected).Disabled(act.SetAppearance == nil).OnClick(func() {
		act.SetAppearance(card[0])
	}).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(114), s.Direction(s.Vertical),
		s.Align(s.Stretch), s.Cursor(s.CursorPointer), s.Radius(theme.RadiusLg), s.Overflow(s.Clip), controlTransition(),
		palette.style(func(p theme.Palette) s.Attr {
			if selected() {
				return s.Of(s.BorderWidth(2), s.BorderColor(p.Accent), s.Shadow(cardShadowFor(p)))
			}
			border := s.RGBA(15, 23, 42, 0.09)
			if p.Dark {
				border = s.RGBA(255, 255, 255, 0.08)
			}
			return s.Of(s.BorderWidth(1), s.BorderColor(border), s.Shadow(controlShadowFor(p)), s.Hover(s.BorderColor(p.BorderStrong)))
		})).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Draw(func(painter *ui.Painter, r ui.Rect) {
			if index == 0 {
				middle, right, bottom := r.X+r.W/2, r.X+r.W, r.Y+r.H
				var light, dark ui.Path
				light.MoveTo(r.X, r.Y).LineTo(middle, r.Y).LineTo(middle, bottom).LineTo(r.X, bottom).Close()
				dark.MoveTo(middle, r.Y).LineTo(right, r.Y).LineTo(right, bottom).LineTo(middle, bottom).Close()
				painter.ClipPath(&light, func() { drawSettingsMiniWindow(painter, r, theme.Light()) })
				painter.ClipPath(&dark, func() { drawSettingsMiniWindow(painter, r, theme.Dark()) })
			} else {
				drawSettingsMiniWindow(painter, r, theme.ForAppearance(index == 2))
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(36), s.NoShrink(true), s.Padding(0, 11), s.Gap(6), s.Align(s.Center),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(func() s.Color { return palette().BorderHairline }),
			s.Background(func() s.Color {
				p := palette()
				if selected() {
					return p.AccentSubtle.Over(settingsCardBg(p))
				}
				return settingsCardBg(p)
			})).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(5)).Children(func() {
				ui.Text(card[1]).Style(s.SingleLine(true), s.NoShrink(true), s.FontWeight(s.Semibold),
					s.FontSize(func() float32 { return min(palette().FontBodySm, 14) }),
					s.TextColor(func() s.Color { return palette().TextPrimary }))
				settingsCaption(palette, card[2]).Style(s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.FontSize(10))
			})
			ui.Dynamic(func() {
				p := palette()
				active := selected()
				bg, border := s.Transparent, p.BorderStrong
				if active {
					bg, border = p.Accent, p.Accent
				}
				ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Radius(8), s.BorderWidth(1),
					s.BorderColor(border), s.Background(bg), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					if active {
						vecCheck(p.AccentText)
					}
				})
			})
		})
	})
}

func drawSettingsMiniWindow(painter *ui.Painter, r ui.Rect, p theme.Palette) {
	if r.W < 10 || r.H < 14 {
		return
	}
	painter.Fill(r, p.BgCanvas, 0)
	painter.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 12}, p.BgElevated, 0)
	for i := range 3 {
		painter.Fill(ui.Rect{X: r.X + 6 + float32(i)*6, Y: r.Y + 4, W: 4, H: 4}, p.TextMuted.Alpha(.55), 2)
	}
	rail := r.W * .28
	painter.Fill(ui.Rect{X: r.X, Y: r.Y + 12, W: rail, H: r.H - 12}, p.BgSidebar, 0)
	for i := range 3 {
		color := p.TextMuted.Alpha(.45)
		if i == 1 {
			color = p.Accent
		}
		painter.Fill(ui.Rect{X: r.X + 4, Y: r.Y + 20 + float32(i)*10, W: max(2, rail-8), H: 3}, color, 1.5)
	}
	x, w := r.X+rail+5, max(2, r.W-rail-10)
	for i, fg := range []s.Color{p.TextMuted, p.Removed, p.Added} {
		y := r.Y + 20 + float32(i)*16
		painter.Fill(ui.Rect{X: x, Y: y, W: w, H: 12}, fg.Alpha(.12), 2)
		painter.Fill(ui.Rect{X: x + 3, Y: y + 5, W: w * .64, H: 2}, fg.Alpha(.75), 1)
	}
}

func settingsStepper(palette settingsPalette, label, caption string, size func() int, limit int, adjust func(int)) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(2, 0), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(label).Style(s.Grow(1), s.MinWidth(0), s.FontWeight(s.Medium), s.FontSize(func() float32 { return palette().FontBody }),
				s.TextColor(func() s.Color { return palette().TextPrimary }))
			ui.Text(func() string { return fmt.Sprintf("%dpx", size()) }).Style(s.NoShrink(true), s.Font(theme.FontMono), s.FontFeatures("tnum"),
				s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(func() s.Color { return palette().Accent }))
		})
		settingsCaption(palette, caption)
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(9)).Children(func() {
			step := func(symbol string, delta, bound int) {
				actionButton(palette, symbol, func() ButtonVariant { return BtnSecondary },
					func() bool { return adjust == nil || size() == bound }, func() { adjust(delta) }).
					Label(label+" "+symbol).Style(s.Width(28), s.Height(28), s.Padding(0))
			}
			step("−", -1, 10)
			track := ui.ButtonBase().Label(label+" scale").Disabled(adjust == nil).
				Style(s.Grow(1), s.MinWidth(30), s.Height(28), s.Cursor(s.CursorPointer)).
				Draw(func(painter *ui.Painter, r ui.Rect) {
					p := palette()
					w := max(1, r.W-12)
					x := r.X + 6 + w*float32(size()-10)/float32(limit-10)
					y := r.Y + r.H/2
					trackBg := p.BgInput
					if !p.Dark {
						trackBg = s.Hex("#E4E7EC")
					}
					painter.Fill(ui.Rect{X: r.X + 6, Y: y - 2, W: w, H: 4}, trackBg, 2)
					painter.Fill(ui.Rect{X: r.X + 6, Y: y - 2, W: x - r.X - 6, H: 4}, p.Accent, 2)
					thumb := ui.Rect{X: x - 6, Y: y - 6, W: 12, H: 12}
					painter.Fill(ui.Rect{X: thumb.X, Y: thumb.Y + 1, W: thumb.W, H: thumb.H}, s.RGBA(0, 0, 0, 0.18), 6)
					painter.Fill(thumb, s.Hex("#FFFFFF"), 6)
					painter.Border(thumb, p.Accent, 1.75, 6)
				})
			dragging := false
			scrub := func(x float32) {
				fraction := min(1, max(0, (x-6)/max(1, track.Bounds().W-12)))
				if delta := 10 + int(math.Round(float64(fraction)*float64(limit-10))) - size(); delta != 0 {
					adjust(delta)
				}
			}
			track.OnPointer(func(event ui.PointerEvent) {
				if adjust == nil {
					dragging = false
					return
				}
				switch event.Kind {
				case ui.PointerPress:
					if event.Button == 0 {
						dragging = true
						scrub(event.X)
					}
				case ui.PointerMove:
					if dragging && event.Button == 0 {
						scrub(event.X)
					}
				case ui.PointerRelease, ui.PointerCancel:
					dragging = false
				}
			}).OnKey(func(key ui.KeyEvent) bool {
				if adjust == nil || key.Mods != 0 {
					return false
				}
				switch key.Key {
				case ui.KeyLeft:
					adjust(-1)
				case ui.KeyRight:
					adjust(1)
				default:
					return false
				}
				return true
			})
			ui.Watch(func() [3]s.Color { p := palette(); return [3]s.Color{p.Accent, p.BgControl, p.BgElevated} },
				func(_, _ [3]s.Color) { track.Repaint() })
			ui.Watch(size, func(_, _ int) { track.Repaint() })
			step("+", 1, limit)
		})
	})
}

func settingsPreview(palette settingsPalette) {
	token := func(text, kind string) model.HighlightToken { return model.HighlightToken{Text: text, Type: kind} }
	rows := []model.DiffLine{
		{Kind: model.DiffContext, OldLine: 41, NewLine: 41, Text: "func LoadConfig(path string) (*Config, error) {",
			Tokens: []model.HighlightToken{token("func ", "keyword"), token("LoadConfig", "function"), token("(path string) (*Config, error) {", "plain")}},
		{Kind: model.DiffDeletion, OldLine: 42, Text: "   return Load(\"~/.grove.toml\")",
			Tokens: []model.HighlightToken{token("   return ", "keyword"), token("Load(", "plain"), token("\"~/.grove.toml\"", "string"), token(")", "plain")}},
		{Kind: model.DiffAddition, NewLine: 42, Text: "   return Load(\"~/.config/grove/config.toml\")",
			Tokens: []model.HighlightToken{token("   return ", "keyword"), token("Load(", "plain"), token("\"~/.config/grove/config.toml\"", "string"), token(")", "plain")}},
	}
	ui.Column().Style(s.Width(s.Fill), s.BorderWidth(1), s.Radius(theme.RadiusLg), s.Overflow(s.Clip),
		palette.style(func(p theme.Palette) s.Attr {
			border := s.RGBA(15, 23, 42, 0.08)
			if p.Dark {
				border = s.RGBA(255, 255, 255, 0.08)
			}
			return s.Of(s.BorderColor(border), s.Background(p.BgCanvas), s.Shadow(controlShadowFor(p)))
		})).
		Children(func() {
			ui.Row().Style(s.Padding(9, 14), s.Gap(8), s.Align(s.Center), s.Background(func() s.Color { return settingsCardBg(palette()) })).Children(func() {
				ui.Dynamic(func() { StatusDot(palette(), model.HealthOK) })
				ui.Text("grove").Style(s.FontWeight(s.Semibold), s.FontSize(func() float32 { return palette().FontBody }),
					s.TextColor(func() s.Color { return palette().TextPrimary }))
				settingsCaption(palette, "/")
				settingsCaption(palette, "main")
				settingsCaption(palette, "cmd/grove-gui/theme/theme.go").Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.Font(theme.FontMono))
				ui.Dynamic(func() {
					p := palette()
					Badge(p, "+12", p.Added, p.AddedBg)
					Badge(p, "−3", p.Removed, p.RemovedBg)
					Badge(p, "↑2", p.Ahead, p.Ahead.Alpha(.12))
				})
			})
			settingsHairline(palette)
			ui.Dynamic(func() {
				p := palette()
				for _, line := range rows {
					bg := p.BgCanvas
					switch line.Kind {
					case model.DiffDeletion:
						bg = p.RemovedBg
					case model.DiffAddition:
						bg = p.AddedBg
					}
					ui.Row().Style(s.Width(s.Fill), s.Height(p.DiffLineHeight), s.Align(s.Center), s.Background(bg)).Children(func() {
						gutterNum(p, max(line.OldLine, line.NewLine))
						DiffLineView(p, line, false).Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
					})
				}
			})
		})
}

func settingsDiffLayout(read func() *ViewModel, palette settingsPalette, act Actions, label string) {
	settingsRow(palette, label, func() string { return "Show diffs side-by-side or unified." }, func() {
		settingsShortcutKeycap(read, palette, CmdToggleSideBySide)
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
}
