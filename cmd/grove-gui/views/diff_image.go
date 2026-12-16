package views

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
)

var decodeDiffPNG = ui.DecodeImage

func imageDiffView(p theme.Palette, vm ViewModel, diff *model.FileDiff, act Actions, enhanced func() *model.FileDiff, enhancing func() bool) {
	img := diff.Image
	currentImg := func() *model.ImageDiff {
		if enhanced != nil {
			if cur := enhanced(); cur != nil && cur.Image != nil {
				return cur.Image
			}
		}
		return img
	}
	isEnhancing := func() bool {
		return enhancing != nil && enhancing()
	}
	mode, zoom100 := ui.NewSignal(0), ui.NewSignal(false)
	canDecode := !img.TooLarge && img.Error == ""
	ready := ui.NewSignal[*decodedImageDiff](nil)
	var decoded *ui.Async[*decodedImageDiff]
	if canDecode {
		decoded = ui.NewAsync(nil, func(ctx context.Context, _ struct{}) (*decodedImageDiff, error) {
			return decodeImageDiff(ctx, img)
		})
		ui.Watch(decoded.Get, func(images, _ *decodedImageDiff) { ready.Set(images) })
	}
	var controls func()
	if canDecode {
		controls = func() {
			ui.DynamicOn(ready.Get, func(images *decodedImageDiff) {
				if images == nil {
					return
				}
				imageModeSwitcher(p, mode, images, currentImg, isEnhancing)
			})
		}
	}
	diffHeader(p, diff, controls, act)
	ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Gap(4), s.Wrap(true), s.Align(s.Center), s.NoShrink(true)).Children(func() {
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
		type imgChangedBadge struct {
			total   int
			percent float64
		}
		ui.DynamicOn(func() imgChangedBadge {
			cur := currentImg()
			return imgChangedBadge{total: cur.TotalPixels, percent: cur.ChangedPercent}
		}, func(badge imgChangedBadge) {
			if badge.total > 0 {
				Badge(p, fmt.Sprintf("%.2f%% changed", badge.percent), p.Accent, p.AccentSubtle)
			}
		})
		if canDecode {
			compact := p
			compact.FontCaption = min(p.FontCaption, 11)
			ui.Row().Style(s.Gap(1), s.NoShrink(true), s.Padding(1), s.Radius(theme.RadiusSm), s.Background(p.BgControl)).Children(func() {
				semanticPill(compact, "Fit", "Fit image to viewport", func() bool { return !zoom100.Get() }, func() { zoom100.Set(false) })
				semanticPill(compact, "100%", "Actual pixel size", zoom100.Get, func() { zoom100.Set(true) })
			})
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

	ui.Loading(func() {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
			ui.Spinner().Style(s.TextColor(p.Accent))
			ui.Text("Decoding image…").Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextMuted))
		})
	}, func() {
		ui.DynamicOn(decoded.Get, func(images *decodedImageDiff) {
			imageDiffModes(p, img, currentImg, isEnhancing, images, mode, zoom100)
		})
	})
}

func imageModeSwitcher(p theme.Palette, mode *ui.Signal[int], images *decodedImageDiff, currentImg func() *model.ImageDiff, isEnhancing func() bool) {
	labels := []string{"Side-by-Side", "Onion Skin", "Pixel Diff"}
	canPixelDiff := func() bool {
		cur := currentImg()
		if len(cur.DiffPNG) > 0 {
			return true
		}
		return isEnhancing() && images.before != nil && images.after != nil &&
			cur.Old != nil && cur.New != nil && cur.Old.Format != "svg" && cur.New.Format != "svg"
	}
	available := func(i int) bool {
		return i == 0 || i == 1 && images.before != nil && images.after != nil || i == 2 && canPixelDiff()
	}
	fontSize := min(p.FontCaption, 10)
	ui.Row().Style(s.Padding(1), s.Gap(1), s.Align(s.Center), s.NoShrink(true), s.Radius(theme.RadiusMd+1),
		s.BorderWidth(1), s.Background(p.BgInput), s.BorderColor(p.BorderHairline)).Children(func() {
		for i, label := range labels {
			selected := func() bool { return mode.Get() == i }
			ui.ButtonBase().AccessSelected(selected).Disabled(func() bool { return !available(i) }).
				OnClick(func() { mode.Set(i) }).
				Style(s.Padding(0, 4), s.Align(s.Center), s.Justify(s.Center), s.Radius(theme.RadiusMd-1),
					s.BorderWidth(1), s.NoShrink(true), s.Cursor(s.CursorPointer), controlTransition(),
					s.Dynamic(func() s.Attr {
						bg, border, hover := s.Transparent, s.Transparent, p.BgHover
						if selected() {
							bg, border, hover = p.BgElevated, p.BorderStrong, p.BgElevated
						}
						return s.Of(s.Height(max(18, p.SearchHeight-6)), s.Background(bg), s.BorderColor(border), s.Hover(s.Background(hover)))
					})).
				Children(func() {
					ui.Text(label).Style(s.SingleLine(true), s.Dynamic(func() s.Attr {
						fg, weight := p.TextSecondary, s.Medium
						if selected() {
							fg, weight = p.TextPrimary, s.Semibold
						}
						return s.Of(s.FontSize(fontSize), s.TextColor(fg), s.FontWeight(weight))
					}))
				})
		}
	})
}

type decodedImageDiff struct {
	before, after           ui.ImageSource
	beforeLabel, afterLabel string
}

func decodeImageDiff(ctx context.Context, img *model.ImageDiff) (*decodedImageDiff, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	images := &decodedImageDiff{}
	if img.Old != nil && img.New != nil {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			images.before, images.beforeLabel = imagePreview(img.Old)
		}()
		go func() {
			defer wg.Done()
			images.after, images.afterLabel = imagePreview(img.New)
		}()
		wg.Wait()
	} else {
		images.before, images.beforeLabel = imagePreview(img.Old)
		images.after, images.afterLabel = imagePreview(img.New)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return images, nil
}

func imageDiffModes(p theme.Palette, img *model.ImageDiff, currentImg func() *model.ImageDiff, isEnhancing func() bool, images *decodedImageDiff, mode *ui.Signal[int], zoom100 *ui.Signal[bool]) {
	before, after := images.before, images.after
	beforeLabel, afterLabel := images.beforeLabel, images.afterLabel
	opacity := ui.NewSignal(0.5)
	pixelRequested := ui.NewSignal(false)
	pixelSrc := ui.NewSignal[ui.ImageSource](nil)
	pixelDone := ui.NewSignal(false)
	ui.Watch(mode.Get, func(m, _ int) {
		if m == 2 {
			pixelRequested.Set(true)
		}
	})
	ui.Show(func() bool {
		return pixelRequested.Get() && len(currentImg().DiffPNG) > 0
	}, func() {
		pngBytes := ui.Untrack(currentImg).DiffPNG
		pxAsync := ui.NewAsync(nil, func(ctx context.Context, _ struct{}) (ui.ImageSource, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			src, err := decodeDiffPNG(pngBytes)
			if err != nil {
				return nil, nil
			}
			return src, ctx.Err()
		})
		ui.Watch(pxAsync.Get, func(src, _ ui.ImageSource) {
			pixelSrc.Set(src)
			pixelDone.Set(true)
		})
	})

	maxW, maxH := 0, 0
	for _, side := range []*model.ImageSide{img.Old, img.New} {
		if side != nil {
			maxW = max(maxW, side.Width)
			maxH = max(maxH, side.Height)
		}
	}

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
				ui.DynamicOn(zoom100.Get, func(actual bool) {
					imageCheckerboard(p).Children(func() {
						overlay := s.Of(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill))
						if actual && maxW > 0 && maxH > 0 {
							ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Direction(s.Stacked), s.Overflow(s.ScrollBoth), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								ui.Box().Style(s.Width(float32(maxW)), s.Height(float32(maxH)), s.NoShrink(true)).Children(func() {
									staticImage(before).Label("Before image").Style(overlay, ui.LiveOpacity(func() float32 { return float32(1 - opacity.Get()) }))
									staticImage(after).Label("After image").Style(overlay, ui.LiveOpacity(func() float32 { return float32(opacity.Get()) }))
								})
							})
							return
						}
						staticImage(before).Label("Before image").Style(overlay, ui.LiveOpacity(func() float32 { return float32(1 - opacity.Get()) }))
						staticImage(after).Label("After image").Style(overlay, ui.LiveOpacity(func() float32 { return float32(opacity.Get()) }))
					})
				})
			case 2:
				ui.DynamicOn(func() [2]int {
					cur := currentImg()
					return [2]int{cur.ChangedPixels, cur.TotalPixels}
				}, func(counts [2]int) {
					if counts[1] > 0 {
						ui.Text(fmt.Sprintf("%d of %d pixels changed", counts[0], counts[1])).
							Style(s.NoShrink(true), s.MarginBottom(4), s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
					}
				})
				ui.DynamicOn(zoom100.Get, func(actual bool) {
					imageCheckerboard(p).Children(func() {
						renderAsyncDiffImage(pixelSrc.Get, "Pixel difference image", maxW, maxH, actual)
						ui.Show(func() bool { return pixelSrc.Get() == nil }, func() {
							ui.Column().IgnoreInput(true).Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill),
								s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
								ui.DynamicOn(func() string {
									if pixelDone.Get() {
										return "Pixel diff unavailable"
									}
									if len(currentImg().DiffPNG) == 0 && isEnhancing() {
										return "Computing pixel diff…"
									}
									if len(currentImg().DiffPNG) > 0 {
										return "Decoding pixel diff…"
									}
									return "Pixel diff unavailable"
								}, func(msg string) {
									if msg != "Pixel diff unavailable" {
										ui.Spinner().Style(s.TextColor(p.Accent))
									}
									ui.Text(msg).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
								})
							})
						})
					})
				})
			default:
				ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
					imageComparisonCard(p, "Before", img.Old, before, beforeLabel, zoom100, p.Removed, p.RemovedBg)
					imageComparisonCard(p, "After", img.New, after, afterLabel, zoom100, p.Added, p.AddedBg)
				})
			}
		})
	})
}

func imageSideCaption(side *model.ImageSide) string {
	if side == nil {
		return ""
	}
	if side.Width > 0 && side.Height > 0 {
		if side.ByteSize > 0 {
			return fmt.Sprintf("%d×%d · %s", side.Width, side.Height, FormatBytes(side.ByteSize))
		}
		return fmt.Sprintf("%d×%d", side.Width, side.Height)
	}
	if side.ByteSize > 0 {
		return FormatBytes(side.ByteSize)
	}
	return ""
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

func imageComparisonCard(p theme.Palette, title string, side *model.ImageSide, src ui.ImageSource, fallback string, zoom100 *ui.Signal[bool], fg, bg s.Color) {
	ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.Gap(4), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
			Badge(p, title, fg, bg)
			if caption := imageSideCaption(side); caption != "" {
				ui.Text(caption).Tooltip(caption).Style(s.MinWidth(0), s.Font(theme.FontMono),
					s.FontSize(min(p.FontCaption, 11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted),
					s.SingleLine(true), s.Ellipsis("…"))
			}
		})
		ui.DynamicOn(zoom100.Get, func(actual bool) {
			imageCheckerboard(p).Children(func() {
				if src != nil {
					w, h := 0, 0
					if side != nil {
						w, h = side.Width, side.Height
					}
					renderDiffImage(src, title+" image", w, h, actual)
				} else {
					ui.Text(fallback).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
				}
			})
		})
	})
}

func staticImage(src ui.ImageSource) *ui.ImageElement {
	switch s := src.(type) {
	case *ui.Bitmap:
		return ui.Image(s)
	case *ui.SVG:
		return ui.Image(s)
	default:
		return ui.Image(func() ui.ImageSource { return src })
	}
}

func renderDiffImage(src ui.ImageSource, label string, w, h int, actual bool) {
	if actual && w > 0 && h > 0 {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Direction(s.Stacked), s.Overflow(s.ScrollBoth), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			staticImage(src).Label(label).Style(s.Width(float32(w)), s.Height(float32(h)), s.NoShrink(true))
		})
		return
	}
	fillDiffImage(src, label)
}

func renderAsyncDiffImage(src func() ui.ImageSource, label string, w, h int, actual bool) {
	if actual && w > 0 && h > 0 {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Direction(s.Stacked), s.Overflow(s.ScrollBoth), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Image(src).Label(label).Style(s.Width(float32(w)), s.Height(float32(h)), s.NoShrink(true))
		})
		return
	}
	ui.Image(src).Label(label).Style(s.Width(s.Fill), s.Height(s.Fill), s.MaxWidth(s.Fill), s.MaxHeight(s.Fill))
}

func fillDiffImage(src ui.ImageSource, label string) {
	staticImage(src).Label(label).Style(s.Width(s.Fill), s.Height(s.Fill), s.MaxWidth(s.Fill), s.MaxHeight(s.Fill))
}

var (
	checkerboardMu    sync.Mutex
	checkerboardCache = map[s.Color]*ui.Bitmap{}
)

func cachedCheckerboard(c s.Color) *ui.Bitmap {
	checkerboardMu.Lock()
	defer checkerboardMu.Unlock()
	if bmp := checkerboardCache[c]; bmp != nil {
		return bmp
	}
	const tile = 12
	const size = 240
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	col := color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A}
	for row := 0; row < size/tile; row++ {
		for x0 := (row % 2) * tile; x0 < size; x0 += tile * 2 {
			y0 := row * tile
			for y := y0; y < y0+tile; y++ {
				for x := x0; x < x0+tile; x++ {
					img.SetNRGBA(x, y, col)
				}
			}
		}
	}
	bmp := ui.NewBitmap(img).Pixelated()
	checkerboardCache[c] = bmp
	return bmp
}

func imageCheckerboard(p theme.Palette) ui.Element {
	bmp := cachedCheckerboard(p.BgControl)
	_, tileSize := bmp.Size()
	sz := float32(tileSize)
	return ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0),
		s.Background(p.BgPane), s.Overflow(s.Clip), s.Radius(theme.RadiusMd),
		s.Align(s.Center), s.Justify(s.Center)).
		Draw(func(painter *ui.Painter, rect ui.Rect) {
			for y := float32(0); y < rect.H; y += sz {
				h := min(sz, rect.H-y)
				for x := float32(0); x < rect.W; x += sz {
					w := min(sz, rect.W-x)
					painter.ImageRegion(bmp, ui.Rect{W: w, H: h}, ui.Rect{X: rect.X + x, Y: rect.Y + y, W: w, H: h})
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
