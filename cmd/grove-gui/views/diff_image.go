package views

import (
	"context"
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
)

func imageDiffView(p theme.Palette, vm ViewModel, diff *model.FileDiff, act Actions) {
	img := diff.Image
	diffHeader(p, diff, nil)
	ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Gap(4), s.Wrap(true), s.NoShrink(true)).Children(func() {
		dim := func(side *model.ImageSide) string {
			if side == nil || side.Width == 0 || side.Height == 0 {
				return "—"
			}
			return fmt.Sprintf("%d×%d", side.Width, side.Height)
		}
		size := func(side *model.ImageSide) int64 {
			if side == nil {
				return 0
			}
			return side.ByteSize
		}
		a, b := size(img.Old), size(img.New)
		delta := ""
		if a != b {
			sign := "+"
			if b < a {
				sign = "−"
			}
			delta = " (" + sign + FormatBytes(max(b-a, a-b)) + ")"
		}
		Badge(p, dim(img.Old)+" → "+dim(img.New), p.TextSecondary, p.BgControl)
		Badge(p, FormatBytes(a)+" → "+FormatBytes(b)+delta, p.TextSecondary, p.BgControl)
		if img.TotalPixels > 0 {
			Badge(p, fmt.Sprintf("%.2f%% changed", img.ChangedPercent), p.Accent, p.AccentSubtle)
		}
	})
	if img.TooLarge {
		structuredDiffProtection(p, vm, diff.Path, "Image exceeds 16 MiB", "", act)
		return
	}
	if img.Error != "" {
		structuredDiffProtection(p, vm, diff.Path, "Image preview unavailable", img.Error, act)
		return
	}

	decoded := ui.NewAsync(nil, func(ctx context.Context, _ struct{}) (*decodedImageDiff, error) {
		return decodeImageDiff(ctx, img)
	})
	ui.Loading(func() {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
			ui.Spinner().Style(s.TextColor(p.Accent))
			ui.Text("Decoding image…").Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextMuted))
		})
	}, func() {
		ui.DynamicOn(decoded.Get, func(images *decodedImageDiff) {
			imageDiffModes(p, img, images)
		})
	})
}

type decodedImageDiff struct {
	before, after, pixels   ui.ImageSource
	beforeLabel, afterLabel string
}

func decodeImageDiff(ctx context.Context, img *model.ImageDiff) (*decodedImageDiff, error) {
	images := &decodedImageDiff{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	images.before, images.beforeLabel = imagePreview(img.Old)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	images.after, images.afterLabel = imagePreview(img.New)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(img.DiffPNG) != 0 {
		images.pixels, _ = ui.DecodeImage(img.DiffPNG)
	}
	return images, ctx.Err()
}

func imageDiffModes(p theme.Palette, img *model.ImageDiff, images *decodedImageDiff) {
	before, after, pixels := images.before, images.after, images.pixels
	beforeLabel, afterLabel := images.beforeLabel, images.afterLabel
	mode, opacity := ui.NewSignal(0), ui.NewSignal(0.5)
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 8, 4, 8), s.NoShrink(true)).Children(func() {
		controls := p
		controls.FontCaption = min(controls.FontCaption, 14)
		segmentedControl(func() theme.Palette { return controls }, []string{"Side-by-Side", "Onion Skin", "Pixel Diff"}, mode.Get, false, mode.Set,
			func(i int) bool { return i == 0 || i == 1 && before != nil && after != nil || i == 2 && pixels != nil })
	})

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(6, 8, 8, 8)).Children(func() {
		ui.DynamicOn(mode.Get, func(value int) {
			switch value {
			case 1:
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Height(p.SearchHeight+2), s.NoShrink(true)).Children(func() {
					ui.Text("Before").Style(s.FontSize(p.FontCaption), s.TextColor(p.Removed))
					ui.Slider(opacity, 0, 1).Label("After opacity").Style(s.Grow(1), s.MinWidth(0))
					ui.Text(func() string { return fmt.Sprintf("After %.0f%%", 100*opacity.Get()) }).
						Style(s.NoShrink(true), s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.Added))
				})
				imageCheckerboard(p).Children(func() {
					overlay := s.Of(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill))
					ui.Image(func() ui.ImageSource { return before }).Label("Before image").Style(overlay, s.Opacity(func() float32 { return float32(1 - opacity.Get()) }))
					ui.Image(func() ui.ImageSource { return after }).Label("After image").Style(overlay, s.Opacity(func() float32 { return float32(opacity.Get()) }))
				})
			case 2:
				ui.Text(fmt.Sprintf("%d of %d pixels changed", img.ChangedPixels, img.TotalPixels)).
					Style(s.NoShrink(true), s.MarginBottom(4), s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
				imageCheckerboard(p).Children(func() { fillDiffImage(pixels, "Pixel difference image") })
			default:
				ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
					imageComparisonCard(p, "Before", before, beforeLabel, p.Removed, p.RemovedBg)
					imageComparisonCard(p, "After", after, afterLabel, p.Added, p.AddedBg)
				})
			}
		})
	})
}

func imagePreview(side *model.ImageSide) (ui.ImageSource, string) {
	if side == nil {
		return nil, "No image"
	}
	if side.Format == "svg" {
		svg, err := ui.ParseSVG(side.Data)
		if err == nil {
			if w, h := svg.Size(); w > 0 && h > 0 {
				return svg, ""
			}
		}
		return nil, "Invalid SVG"
	}
	if side.Width <= 0 || side.Height <= 0 {
		return nil, "Invalid image"
	}
	if side.Width > 4096 || side.Height > 4096 {
		return nil, "Image exceeds 4096 px"
	}
	src, err := ui.DecodeImage(side.Data)
	if err != nil {
		return nil, "Image preview unavailable"
	}
	return src, ""
}

func imageComparisonCard(p theme.Palette, title string, src ui.ImageSource, fallback string, fg, bg s.Color) {
	ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.Gap(4), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.NoShrink(true)).Children(func() { Badge(p, title, fg, bg) })
		imageCheckerboard(p).Children(func() {
			if src != nil {
				fillDiffImage(src, title+" image")
			} else {
				ui.Text(fallback).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
			}
		})
	})
}

func fillDiffImage(src ui.ImageSource, label string) {
	ui.Image(func() ui.ImageSource { return src }).Label(label).Style(s.Width(s.Fill), s.Height(s.Fill), s.MaxWidth(s.Fill), s.MaxHeight(s.Fill))
}

func imageCheckerboard(p theme.Palette) ui.Element {
	return ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0),
		s.Background(p.BgPane), s.Overflow(s.Clip), s.Radius(theme.RadiusMd),
		s.Align(s.Center), s.Justify(s.Center)).
		Draw(func(painter *ui.Painter, rect ui.Rect) {
			const tile = 12
			for y, row := float32(0), 0; y < rect.H; y, row = y+tile, row+1 {
				for x := float32(row%2) * tile; x < rect.W; x += tile * 2 {
					painter.Fill(ui.Rect{X: rect.X + x, Y: rect.Y + y, W: min(tile, rect.W-x), H: min(tile, rect.H-y)}, p.BgControl, 0)
				}
			}
		})
}

func structuredDiffProtection(p theme.Palette, vm ViewModel, path, title, detail string, act Actions) {
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Padding(12), s.Gap(8)).
		Children(func() {
			ui.Text(title).Style(s.FontWeight(s.Semibold), s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
			if detail != "" {
				ui.Text(detail).Tooltip(detail).Style(s.MaxWidth(s.Fill), s.SingleLine(true), s.Ellipsis("…"), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
			}
			openDiffInEditor(p, vm, path, act)
		})
}
