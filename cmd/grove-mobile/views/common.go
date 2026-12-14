package views

import (
	"fmt"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/remote/runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func hairlineH(p theme.Palette) ui.Element {
	return ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.BorderHairline), s.NoShrink(true))
}

func hairlineV(p theme.Palette) ui.Element {
	return ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(p.BorderHairline), s.NoShrink(true))
}

func statusDot(p theme.Palette, status app.HostStatus) ui.Element {
	col := p.TextMuted
	switch status {
	case app.HostOnline:
		col = p.Added
	case app.HostConnecting, app.HostBootstrapping, app.HostReconnecting:
		col = p.Modified
	case app.HostError:
		col = p.Removed
	}
	return ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(col), s.NoShrink(true))
}

func hostColorDot(p theme.Palette, hostID string, size float32) ui.Element {
	return ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Background(HostColor(p, hostID)), s.NoShrink(true))
}

func iconBtn(p theme.Palette, ic vecIcon, size float32, color s.Color, label string, disabled bool, onClick func()) ui.Element {
	return ui.ButtonBase().Label(label).Disabled(disabled).OnClick(onClick).
		Style(
			s.Width(MinTouchTarget), s.Height(MinTouchTarget), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center), s.Radius(8),
			s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
			s.Disabled(s.Opacity(0.38)),
		).
		Children(func() {
			ic.at(size, color)
		})
}

func primaryBtn(p theme.Palette, label string, disabled bool, onClick func()) ui.Element {
	fg := p.AccentText
	if !p.Dark {
		fg = p.TextInverse
	}
	return ui.ButtonBase().Label(label).Disabled(disabled).OnClick(onClick).
		Style(
			s.MinHeight(MinTouchTarget), s.Padding(0, 18), s.Radius(9),
			s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.NoShrink(true),
			s.Background(p.AccentFill), s.Hover(s.Background(p.AccentHover)), s.Pressed(s.Background(p.AccentPressed)),
			s.Disabled(s.Opacity(0.42)),
		).
		Children(func() {
			ui.Text(label).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(fg), s.TextAlign(s.Center))
		})
}

func secondaryBtn(p theme.Palette, label string, disabled bool, onClick func()) ui.Element {
	return ui.ButtonBase().Label(label).Disabled(disabled).OnClick(onClick).
		Style(
			s.MinHeight(MinTouchTarget), s.Padding(0, 16), s.Radius(9),
			s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.NoShrink(true),
			s.Background(p.BgControl), s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
			s.Disabled(s.Opacity(0.42)),
		).
		Children(func() {
			ui.Text(label).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true))
		})
}

func dangerBtn(p theme.Palette, label string, disabled bool, onClick func()) ui.Element {
	return ui.ButtonBase().Label(label).Disabled(disabled).OnClick(onClick).
		Style(
			s.MinHeight(MinTouchTarget), s.Padding(0, 18), s.Radius(9),
			s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.NoShrink(true),
			s.Background(p.Danger), s.Disabled(s.Opacity(0.42)),
		).
		Children(func() {
			ui.Text(label).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(p.TextInverse), s.TextAlign(s.Center))
		})
}

func pillBadge(p theme.Palette, text string, fg, bg s.Color) ui.Element {
	return ui.Box().Style(
		s.Padding(2, 6), s.Radius(5), s.Background(bg), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
	).Children(func() {
		ui.Text(text).Style(
			s.Font(theme.FontMono), s.FontSize(11), s.FontWeight(s.Semibold),
			s.FontFeatures("tnum"), s.TextColor(fg), s.SingleLine(true),
		)
	})
}

func repoContextCapsule(p theme.Palette, h *runtime.HostSnapshot, repoName, branch string, hasHosts bool, onClick func()) ui.Element {
	title := "Select Repository"
	if !hasHosts {
		title = "No paired computers"
	} else if repoName != "" {
		title = repoName
		if branch != "" {
			title += " / " + branch
		}
	}
	return ui.ButtonBase().Label("Open workspace").OnClick(onClick).
		Style(
			s.MinHeight(MinTouchTarget), s.MinWidth(MinTouchTarget),
			s.Align(s.Center), s.Shrink(1), s.MinWidth(0),
		).
		Children(func() {
			ui.Row().Style(
				s.Padding(5, 9), s.Radius(8), s.Gap(6), s.Align(s.Center),
				s.Background(p.HostRemoteSubtle), s.MaxWidth(240), s.MinWidth(0), s.Shrink(1),
			).Children(func() {
				icMenu.at(15, p.HostRemote)
				if h != nil {
					hostColorDot(p, h.Meta.ID, 8)
				}
				ui.Text(title).Style(
					s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(p.HostRemote),
					s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
				)
				icDownChevron.at(12, p.HostRemote)
			})
		})
}

func sectionBar(p theme.Palette, title string, count int, right func()) {
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(42), s.Padding(0, 10), s.Gap(4), s.Wrap(right != nil),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary), s.SingleLine(true), s.NoShrink(true))
		if count >= 0 {
			pillBadge(p, fmt.Sprintf("%d", count), p.TextSecondary, p.BorderHairline)
		}
		ui.Box().Style(s.Grow(1))
		if right != nil {
			right()
		}
	})
}

func statBlocks(p theme.Palette, adds, dels int) {
	total := adds + dels
	if total <= 0 {
		return
	}
	green := int((adds*5 + total/2) / total)
	if adds > 0 && green == 0 {
		green = 1
	}
	if dels > 0 && green == 5 {
		green = 4
	}
	ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		for i := range 5 {
			col := p.Removed
			if i < green {
				col = p.Added
			}
			ui.Box().Style(s.Width(6), s.Height(10), s.Radius(1), s.Background(col), s.NoShrink(true))
		}
	})
}

func inlineDiffStats(p theme.Palette, adds, dels int, isBinary bool, showBlocks bool) {
	ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		if isBinary && adds == 0 && dels == 0 {
			ui.Text("BIN").Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true))
			return
		}
		ui.Text(fmt.Sprintf("+%d", adds)).Style(
			s.Font(theme.FontMono), s.FontSize(11), s.FontWeight(s.Semibold),
			s.FontFeatures("tnum"), s.TextColor(p.Added), s.SingleLine(true),
		)
		ui.Text(fmt.Sprintf("−%d", dels)).Style(
			s.Font(theme.FontMono), s.FontSize(11), s.FontWeight(s.Semibold),
			s.FontFeatures("tnum"), s.TextColor(p.Removed), s.SingleLine(true),
		)
		if showBlocks {
			statBlocks(p, adds, dels)
		}
	})
}

func emptyState(p theme.Palette, ic vecIcon, title, desc string) {
	ui.Column().Style(
		s.Width(s.Fill), s.Grow(1), s.Padding(36, 20), s.Gap(10),
		s.Align(s.Center), s.Justify(s.Center),
	).Children(func() {
		ic.at(28, p.Accent)
		ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.TextAlign(s.Center))
		if desc != "" {
			ui.Text(desc).Style(s.FontSize(13), s.TextColor(p.TextMuted), s.TextAlign(s.Center))
		}
	})
}

// Quiet skeleton placeholder (DESIGN_MOBILE.md §5.4: no centered spinner overlays).
func skeletonRows(p theme.Palette, count int) {
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(12, 16), s.Gap(12)).Children(func() {
		for i := range count {
			w1 := float32(150 + (i%3)*40)
			w2 := float32(95 + (i%2)*45)
			ui.Column().Style(
				s.Width(s.Fill), s.Height(52), s.Justify(s.Center), s.Gap(6),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				ui.Box().Style(s.Width(w1), s.Height(12), s.Radius(4), s.Background(p.BgControl))
				ui.Box().Style(s.Width(w2), s.Height(9), s.Radius(4), s.Background(p.BorderHairline))
			})
		}
	})
}

func offlineBanner(p theme.Palette, h *runtime.HostSnapshot, updated string, onReconnect func()) {
	if h == nil || HostIsOnline(h) {
		return
	}
	msg := HostStatusLabel(h)
	if updated != "" {
		msg += " · Snapshot " + updated + " · Read-only"
	} else {
		msg += " · Read-only"
	}
	if h.LastError != "" && h.Status == app.HostError {
		msg = "Connection error · " + h.LastError
	}
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(40), s.Padding(0, 12), s.Gap(8),
		s.Align(s.Center), s.NoShrink(true),
		s.Background(p.BannerWarnBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BannerWarnBorder),
	).Children(func() {
		ui.Text(msg).Style(
			s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.BannerWarnText),
			s.MaxLines(3), s.Ellipsis("…"),
		)
		ui.ButtonBase().Label("Retry connection").OnClick(onReconnect).
			Style(s.MinHeight(36), s.Padding(0, 10), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
			Children(func() {
				ui.Text("Reconnect").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.Modified))
			})
	})
}

func statusTypeColor(p theme.Palette, status string) s.Color {
	switch status {
	case "A":
		return p.Added
	case "D":
		return p.Removed
	case "R":
		return p.Renamed
	case "?", "??":
		return p.Untracked
	default:
		return p.Modified
	}
}
