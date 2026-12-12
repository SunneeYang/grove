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
		emptyState(p, icFile, "无法加载图片差异", "")
		return
	}
	if img.TooLarge {
		emptyState(p, icWarn, "图片体积超出预览限制", "")
		return
	}
	if img.Error != "" {
		emptyState(p, icWarn, "图片预览不可用", img.Error)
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

	// Mode selector pills: 叠层 / 并排 / 像素
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(40), s.Padding(4, 12), s.Gap(6),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgPane),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		controlChip(p, "叠层", mode == 0, func() {
			hooks.selection()
			st.ImageMode.Set(0)
		})
		controlChip(p, "并排", mode == 1, func() {
			hooks.selection()
			st.ImageMode.Set(1)
		})
		controlChip(p, "像素差异", mode == 2, func() {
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
			pillBadge(p, fmt.Sprintf("%.2f%% 变化", img.ChangedPercent), p.Accent, p.AccentSubtle)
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
					renderImageCard(p, "修改前", img.Old, beforeSrc, p.Removed)
					renderImageCard(p, "修改后", img.New, afterSrc, p.Added)
				})
			case 2:
				// Pixel Diff
				if len(img.DiffPNG) > 0 {
					if diffSrc, err := ui.DecodeImage(img.DiffPNG); err == nil {
						ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16, 16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							renderImgSource(diffSrc, "像素差异图").Style(s.Width(s.Fill), s.Height(s.Fill))
						})
					} else {
						emptyState(p, icWarn, "像素差异图解码失败", err.Error())
					}
				} else if state.LoadingDiff {
					emptyState(p, icRefresh, "正在计算像素差异…", "由远端主机生成像素级对比图。")
				} else {
					emptyState(p, icFile, "暂未生成像素差异", "点击上方「像素差异」请求远端计算。")
				}
			default:
				// Onion-Skin overlay (default)
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16, 16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					overlay := s.Of(s.Position(s.Absolute), s.Top(16), s.Left(16), s.Right(16), s.Bottom(16))
					if beforeSrc != nil {
						renderImgSource(beforeSrc, "修改前图片").Style(overlay)
					}
					if afterSrc != nil {
						renderImgSource(afterSrc, "修改后图片").Style(overlay, ui.LiveOpacity(func() float32 {
							return float32(st.ImageOpacity.Get())
						}))
					}
					if beforeSrc == nil && afterSrc == nil {
						emptyState(p, icFile, "无图片预览数据", "")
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
			ui.Text("修改前").Style(s.FontSize(12), s.TextColor(p.TextSecondary))
			ui.Text("双指缩放 · 双击放大").Style(s.FontSize(11), s.TextColor(p.TextMuted))
			ui.Text("修改后").Style(s.FontSize(12), s.TextColor(p.TextSecondary))
		case 2:
			msg := "像素级差异视图"
			if img.TotalPixels > 0 {
				msg = fmt.Sprintf("变更 %d / %d 像素 (%.2f%%)", img.ChangedPixels, img.TotalPixels, img.ChangedPercent)
			}
			ui.Text(msg).Style(s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextSecondary))
		default:
			ui.Text("修改前").Style(s.FontSize(12), s.TextColor(p.TextSecondary), s.NoShrink(true))
			ui.Slider(st.ImageOpacity, 0, 1).Label("新图不透明度").Style(s.Grow(1), s.MinWidth(60))
			ui.Text(func() string {
				return fmt.Sprintf("%.0f%%", st.ImageOpacity.Get()*100)
			}).Style(s.Font(theme.FontMono), s.FontSize(12), s.FontFeatures("tnum"), s.TextColor(p.TextPrimary), s.Width(38), s.TextAlign(s.End), s.NoShrink(true))
			ui.Text("修改后").Style(s.FontSize(12), s.TextColor(p.TextSecondary), s.NoShrink(true))
		}
	})
}

func renderImageCard(p theme.Palette, title string, side *model.ImageSide, src ui.ImageSource, col s.Color) {
	ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.Gap(6), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		if src != nil {
			renderImgSource(src, title+"图片").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
		} else {
			ui.Text("无图片").Style(s.FontSize(12), s.TextColor(p.TextMuted))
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
