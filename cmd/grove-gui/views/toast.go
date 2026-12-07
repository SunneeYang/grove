package views

import (
	"grove/cmd/grove-gui/theme"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ToastOverlay renders a subtle bottom-right floating notification pill with a
// semantic accent dot and dismiss button.
func ToastOverlay(p theme.Palette, toast *ToastMessage, onDismiss func()) {
	if toast == nil {
		return
	}

	dotCol := p.Accent
	switch toast.Kind {
	case ToastSuccess:
		dotCol = p.HealthOK
	case ToastWarn:
		dotCol = p.HealthWarn
	case ToastError:
		dotCol = p.Danger
	}
	border := p.BorderStrong
	if !p.Dark {
		border = s.RGBA(255, 255, 255, 0.14)
	}

	ui.Overlay(func() {
		ui.Row().Style(
			s.Position(s.Absolute),
			s.Right(16),
			s.Bottom(16),
			s.MaxWidth(420),
			s.Padding(8, 12),
			s.Gap(8),
			s.Align(s.Center),
			s.Radius(theme.RadiusLg),
			s.Background(p.ToastBg),
			s.BorderWidth(1),
			s.BorderColor(border),
			s.Shadow(toastShadow),
		).Children(func() {
			ui.Box().Style(
				s.Width(7),
				s.Height(7),
				s.Radius(3.5),
				s.Background(dotCol),
				s.NoShrink(true),
			)
			ui.Text(toast.Text).Style(
				s.FontSize(p.FontBodySm),
				s.FontWeight(s.Medium),
				s.TextColor(p.ToastText),
				s.MaxWidth(340),
			)
			btn := ui.ButtonBase().
				Label("Dismiss").
				Tooltip("Dismiss notification").
				Style(
					s.Height(20),
					s.Padding(0, 6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Radius(theme.RadiusSm),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Hover(s.Background(s.RGBA(255, 255, 255, 0.12))),
				)
			if onDismiss != nil {
				btn = btn.OnClick(onDismiss)
			}
			btn.Children(func() {
				ui.Text("×").Style(
					s.FontSize(p.FontBody),
					s.FontWeight(s.Semibold),
					s.TextColor(p.ToastText),
					s.SingleLine(true),
				)
			})
		})
	})
}
