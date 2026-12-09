package views

import (
	"time"

	"grove/cmd/grove-gui/theme"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	controlTransitionAttr = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 130 * time.Millisecond, Ease: ui.EaseOut},
		Colors:    true,
		Opacity:   true,
	})

	hoverRevealTransitionAttr = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 110 * time.Millisecond, Ease: ui.EaseOut},
		Opacity:   true,
		Colors:    true,
	})

	pullGroupTransitionAttr = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut},
		Colors:    true,
	})

	capsuleColorTransitionAttr = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 130 * time.Millisecond, Ease: ui.EaseOut},
		Colors:    true,
	})

	// Opacity-only so dense 18px row actions keep instant hover/press feedback.
	miniActionTransitionAttr = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 110 * time.Millisecond, Ease: ui.EaseOut},
		Opacity:   true,
	})

	modalPanelTransitionAttr = s.Of(
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: 170 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 110 * time.Millisecond,
			Opacity:      true,
			Pose:         true,
		}),
		s.Enter(s.Opacity(0), s.Scale(0.975)),
		s.Exit(s.Opacity(0), s.Scale(0.975)),
	)

	popoverPanelTransitionAttr = s.Of(
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: 130 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 90 * time.Millisecond,
			Opacity:      true,
			Pose:         true,
		}),
		s.Enter(s.Opacity(0), s.Scale(0.97), s.X(-4)),
		s.Exit(s.Opacity(0), s.Scale(0.97)),
	)

	toastTransitionAttr = s.Of(
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 120 * time.Millisecond,
			Opacity:      true,
			Pose:         true,
		}),
		s.Enter(s.Opacity(0), s.Y(-6)),
		s.Exit(s.Opacity(0), s.Y(-4)),
	)

	sheetFadeTransitionAttr = s.Of(
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 100 * time.Millisecond,
			Opacity:      true,
		}),
		s.Enter(s.Opacity(0)),
		s.Exit(s.Opacity(0)),
	)

	lightModalShadow = []s.BoxShadow{
		{Y: 0, Blur: 0, Spread: 1, Color: s.RGBA(15, 23, 42, 0.06)},
		{Y: 4, Blur: 14, Color: s.RGBA(15, 23, 42, 0.08)},
		{Y: 22, Blur: 54, Color: s.RGBA(15, 23, 42, 0.16)},
		{Y: 1, Blur: 0, Color: s.RGBA(255, 255, 255, 0.90), Inset: true},
	}
	darkModalShadow = []s.BoxShadow{
		{Y: 0, Blur: 0, Spread: 1, Color: s.RGBA(0, 0, 0, 0.48)},
		{Y: 6, Blur: 16, Color: s.RGBA(0, 0, 0, 0.36)},
		{Y: 24, Blur: 60, Color: s.RGBA(0, 0, 0, 0.58)},
		{Y: 1, Blur: 0, Color: s.RGBA(255, 255, 255, 0.08), Inset: true},
	}

	lightCardShadow = []s.BoxShadow{
		{Y: 1, Blur: 2, Color: s.RGBA(15, 23, 42, 0.04)},
		{Y: 4, Blur: 14, Color: s.RGBA(15, 23, 42, 0.07)},
	}
	darkCardShadow = []s.BoxShadow{
		{Y: 1, Blur: 2, Color: s.RGBA(0, 0, 0, 0.24)},
		{Y: 8, Blur: 20, Color: s.RGBA(0, 0, 0, 0.34)},
		{Y: 1, Blur: 0, Color: s.RGBA(255, 255, 255, 0.05), Inset: true},
	}

	lightControlShadow = []s.BoxShadow{
		{Y: 1, Blur: 2, Color: s.RGBA(15, 23, 42, 0.05)},
	}
	darkControlShadow = []s.BoxShadow{
		{Y: 1, Blur: 2, Color: s.RGBA(0, 0, 0, 0.22)},
		{Y: 1, Blur: 0, Color: s.RGBA(255, 255, 255, 0.06), Inset: true},
	}

	primaryControlShadow = []s.BoxShadow{
		{Y: 1, Blur: 3, Color: s.RGBA(0, 0, 0, 0.16)},
		{Y: 1, Blur: 0, Color: s.RGBA(255, 255, 255, 0.18), Inset: true},
	}

	lightInsetShadow = []s.BoxShadow{
		{Y: 1, Blur: 2, Color: s.RGBA(15, 23, 42, 0.05), Inset: true},
	}
	darkInsetShadow = []s.BoxShadow{
		{Y: 1, Blur: 2, Color: s.RGBA(0, 0, 0, 0.28), Inset: true},
	}
)

func controlTransition() s.Attr     { return controlTransitionAttr }
func hoverRevealTransition() s.Attr { return hoverRevealTransitionAttr }
func miniActionTransition() s.Attr  { return miniActionTransitionAttr }
func modalPanelTransition() s.Attr   { return modalPanelTransitionAttr }
func popoverPanelTransition() s.Attr { return popoverPanelTransitionAttr }
func toastTransition() s.Attr        { return toastTransitionAttr }

func modalShadowFor(p theme.Palette) []s.BoxShadow {
	if p.Dark {
		return darkModalShadow
	}
	return lightModalShadow
}

func cardShadowFor(p theme.Palette) []s.BoxShadow {
	if p.Dark {
		return darkCardShadow
	}
	return lightCardShadow
}

func controlShadowFor(p theme.Palette) []s.BoxShadow {
	if p.Dark {
		return darkControlShadow
	}
	return lightControlShadow
}

func insetShadowFor(p theme.Palette) []s.BoxShadow {
	if p.Dark {
		return darkInsetShadow
	}
	return lightInsetShadow
}

func modalPanelSurface(palette func() theme.Palette) s.Attr {
	return s.Of(
		s.Radius(theme.RadiusModal),
		s.BorderWidth(1),
		s.Overflow(s.Clip),
		s.Dynamic(func() s.Attr {
			p := palette()
			if p.Dark {
				return s.Of(
					s.Background(p.BgElevated),
					s.BorderColor(p.BorderStrong),
					ui.BorderGradient(ui.LinearGradient{
						From:  s.RGBA(255, 255, 255, 0.16),
						To:    s.RGBA(255, 255, 255, 0.06),
						Angle: 180,
					}),
					s.Shadow(darkModalShadow),
				)
			}
			return s.Of(
				s.Background(p.BgElevated),
				s.BorderColor(p.BorderStrong),
				ui.BorderGradient(ui.LinearGradient{
					From:  s.RGBA(15, 23, 42, 0.08),
					To:    s.RGBA(15, 23, 42, 0.14),
					Angle: 180,
				}),
				s.Shadow(lightModalShadow),
			)
		}),
	)
}

func modalPanelChrome(palette func() theme.Palette) s.Attr {
	return s.Of(modalPanelSurface(palette), modalPanelTransition())
}

func modalSheetChrome(palette func() theme.Palette) s.Attr {
	return s.Of(modalPanelSurface(palette), sheetFadeTransitionAttr)
}
