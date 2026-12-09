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

	lightModalShadow = []s.BoxShadow{
		{Y: 1, Blur: 4, Color: s.RGBA(0, 0, 0, 0.06)},
		{Y: 14, Blur: 36, Color: s.RGBA(0, 0, 0, 0.14)},
	}
	darkModalShadow = []s.BoxShadow{
		{Y: 2, Blur: 6, Color: s.RGBA(0, 0, 0, 0.24)},
		{Y: 14, Blur: 36, Color: s.RGBA(0, 0, 0, 0.38)},
	}

	lightCardShadow = []s.BoxShadow{
		{Y: 1, Blur: 3, Color: s.RGBA(0, 0, 0, 0.05)},
		{Y: 6, Blur: 18, Color: s.RGBA(0, 0, 0, 0.10)},
	}
	darkCardShadow = []s.BoxShadow{
		{Y: 1, Blur: 3, Color: s.RGBA(0, 0, 0, 0.22)},
		{Y: 8, Blur: 22, Color: s.RGBA(0, 0, 0, 0.34)},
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
