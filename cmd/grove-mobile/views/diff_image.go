package views

import (
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	mobileui "github.com/egoist/mygo/ui/mobile"
)

func renderImageDiffView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, diff *model.FileDiff) {
	img := diff.Image
	if img == nil {
		emptyState(p, icFile, "Could not load image diff", "")
		return
	}
	if img.TooLarge {
		emptyState(p, icWarn, "Image exceeds the preview limit", "")
		return
	}
	if img.Error != "" {
		emptyState(p, icWarn, "Image preview unavailable", img.Error)
		return
	}

	// Metadata & mode strip
	fmtLabel := "IMG"
	dimLabel := "—"
	if img.New != nil {
		if img.New.Format != "" {
			fmtLabel = strings.ToUpper(img.New.Format)
		}
		if img.New.Width > 0 && img.New.Height > 0 {
			dimLabel = fmt.Sprintf("%d × %d", img.New.Width, img.New.Height)
		}
	} else if img.Old != nil {
		if img.Old.Format != "" {
			fmtLabel = strings.ToUpper(img.Old.Format)
		}
		if img.Old.Width > 0 && img.Old.Height > 0 {
			dimLabel = fmt.Sprintf("%d × %d", img.Old.Width, img.Old.Height)
		}
	}
	var oldBytes, newBytes int64
	if img.Old != nil {
		oldBytes = img.Old.ByteSize
	}
	if img.New != nil {
		newBytes = img.New.ByteSize
	}

	mode := st.ImageMode.Get()
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(42), s.Padding(0, 12), s.Gap(8),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Text(fmtLabel+" · "+dimLabel).Style(
			s.Font(theme.FontMono), s.FontSize(11.5), s.FontWeight(s.Semibold),
			s.TextColor(p.TextSecondary), s.SingleLine(true),
		)
		ui.Box().Style(s.Grow(1))
		ui.Text(FormatBytes(oldBytes)+" → "+FormatBytes(newBytes)).Style(
			s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true),
		)
	})

	// Mode selector pills: Overlay / Split / Pixel Diff
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(40), s.Padding(4, 12), s.Gap(6),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgPane),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		controlChip(p, "Overlay", mode == 0, func() {
			hooks.selection()
			st.ImageMode.Set(0)
		})
		controlChip(p, "Split", mode == 1, func() {
			hooks.selection()
			st.ImageMode.Set(1)
		})
		controlChip(p, "Pixel Diff", mode == 2, func() {
			hooks.selection()
			st.ImageMode.Set(2)
			if len(img.DiffPNG) == 0 && act.ShowFile != nil && !state.Options.PixelDiff {
				opts := state.Options
				opts.PixelDiff = true
				act.ShowFile(state.Target, state.File, opts)
			}
		})
		if img.TotalPixels > 0 {
			ui.Box().Style(s.Grow(1))
			pillBadge(p, fmt.Sprintf("%.2f%% changed", img.ChangedPercent), p.Accent, p.AccentSubtle)
		}
	})

	beforeSrc := decodeMobileImage(img.Old)
	afterSrc := decodeMobileImage(img.New)

	// Zoomable checkerboard stage (pinch + drag + double-tap 2x)
	stage := mobileui.Zoomable(st.ImageZoom, mobileui.ZoomOptions{Min: 1, Max: 4, DoubleTap: 2}, func() {
		checkerboard(p).Children(func() {
			switch mode {
			case 1:
				// Side-by-Side
				ui.Row().Style(
					s.Width(s.Fill), s.Height(s.Fill), s.Padding(12, 12), s.Gap(12),
					s.Align(s.Center), s.Justify(s.Center),
				).Children(func() {
					renderImageCard(p, "Before", img.Old, beforeSrc, p.Removed)
					renderImageCard(p, "After", img.New, afterSrc, p.Added)
				})
			case 2:
				// Pixel Diff
				if len(img.DiffPNG) > 0 {
					if diffSrc, err := ui.DecodeImage(img.DiffPNG); err == nil {
						ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16, 16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							renderImgSource(diffSrc, "Pixel diff image").Style(s.Width(s.Fill), s.Height(s.Fill))
						})
					} else {
						emptyState(p, icWarn, "Could not decode pixel diff", err.Error())
					}
				} else if state.LoadingDiff {
					emptyState(p, icRefresh, "Computing pixel diff…", "The host is comparing the images pixel by pixel.")
				} else {
					emptyState(p, icFile, "No pixel diff yet", "Tap Pixel Diff to compare images on the host.")
				}
			default:
				// Onion-Skin overlay (default)
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16, 16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					overlay := s.Of(s.Position(s.Absolute), s.Top(16), s.Left(16), s.Right(16), s.Bottom(16))
					if beforeSrc != nil {
						renderImgSource(beforeSrc, "Original image").Style(overlay)
					}
					if afterSrc != nil {
						renderImgSource(afterSrc, "New image").Style(overlay, ui.LiveOpacity(func() float32 {
							return float32(st.ImageOpacity.Get())
						}))
					}
					if beforeSrc == nil && afterSrc == nil {
						emptyState(p, icFile, "No image preview available", "")
					}
				})
			}
		})
	})
	stage.Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(180))

	// Bottom onion-skin blend slider or side-by-side labels
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(52), s.Padding(6, 16), s.Gap(10),
		s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
		s.Background(p.BgPane), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		switch mode {
		case 1:
			ui.Text("Before").Style(s.FontSize(12), s.TextColor(p.TextSecondary))
			ui.Text("Pinch or double-tap to zoom").Style(s.FontSize(11), s.TextColor(p.TextMuted))
			ui.Text("After").Style(s.FontSize(12), s.TextColor(p.TextSecondary))
		case 2:
			msg := "Pixel diff view"
			if img.TotalPixels > 0 {
				msg = fmt.Sprintf("Pixels changed: %d / %d (%.2f%%)", img.ChangedPixels, img.TotalPixels, img.ChangedPercent)
			}
			ui.Text(msg).Style(s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextSecondary))
		default:
			ui.Text("Before").Style(s.FontSize(12), s.TextColor(p.TextSecondary), s.NoShrink(true))
			ui.Slider(st.ImageOpacity, 0, 1).Label("New image opacity").Style(s.Grow(1), s.MinWidth(60))
			ui.Text(func() string {
				return fmt.Sprintf("%.0f%%", st.ImageOpacity.Get()*100)
			}).Style(s.Font(theme.FontMono), s.FontSize(12), s.FontFeatures("tnum"), s.TextColor(p.TextPrimary), s.Width(38), s.TextAlign(s.End), s.NoShrink(true))
			ui.Text("After").Style(s.FontSize(12), s.TextColor(p.TextSecondary), s.NoShrink(true))
		}
	})
}

func renderImageCard(p theme.Palette, title string, side *model.ImageSide, src ui.ImageSource, col s.Color) {
	ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.Gap(6), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		if src != nil {
			renderImgSource(src, title+" image").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
		} else {
			ui.Text("No image").Style(s.FontSize(12), s.TextColor(p.TextMuted))
		}
		caption := title
		if side != nil && side.Width > 0 && side.Height > 0 {
			caption = fmt.Sprintf("%s · %d×%d", title, side.Width, side.Height)
		}
		ui.Text(caption).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(col), s.SingleLine(true))
	})
}

func decodeMobileImage(side *model.ImageSide) ui.ImageSource {
	if side == nil || len(side.Data) == 0 {
		return nil
	}
	if strings.EqualFold(side.Format, "svg") {
		svg, err := ui.ParseSVG(side.Data)
		if err == nil {
			return svg
		}
		return nil
	}
	bmp, err := ui.DecodeImage(side.Data)
	if err != nil {
		return nil
	}
	return bmp
}

func renderImgSource(src ui.ImageSource, label string) ui.Element {
	switch v := src.(type) {
	case *ui.Bitmap:
		return ui.Image(v).Label(label)
	case *ui.SVG:
		return ui.Image(v).Label(label)
	default:
		return ui.Image(func() ui.ImageSource { return src }).Label(label)
	}
}

func checkerboard(p theme.Palette) ui.Element {
	cell := float32(12)
	c1 := p.BgCanvas
	c2 := p.BorderHairline
	return ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(painter *ui.Painter, r ui.Rect) {
		painter.Fill(r, c1, 0)
		cols := int(r.W/cell) + 1
		rows := int(r.H/cell) + 1
		for y := range rows {
			for x := range cols {
				if (x+y)%2 == 1 {
					rx := r.X + float32(x)*cell
					ry := r.Y + float32(y)*cell
					w := min(cell, r.X+r.W-rx)
					h := min(cell, r.Y+r.H-ry)
					if w > 0 && h > 0 {
						painter.Fill(ui.Rect{X: rx, Y: ry, W: w, H: h}, c2, 0)
					}
				}
			}
		}
	})
}
