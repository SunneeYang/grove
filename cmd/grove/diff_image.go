package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"

	"grove/internal/core/model"
)

type imagePreviews struct {
	old, next, pixels image.Image
}

func imageColorEnabled() bool {
	return lipgloss.ColorProfile() == termenv.TrueColor && os.Getenv("NO_COLOR") == ""
}

func decodeImagePreviews(ctx context.Context, img *model.ImageDiff) imagePreviews {
	if img == nil || img.TooLarge || img.Error != "" || !imageColorEnabled() {
		return imagePreviews{}
	}
	for _, s := range []*model.ImageSide{img.Old, img.New} {
		if s != nil && strings.EqualFold(s.Format, "svg") {
			return imagePreviews{}
		}
	}
	decode := func(data []byte) image.Image {
		if len(data) == 0 || ctx.Err() != nil {
			return nil
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || max(cfg.Width, cfg.Height) > 4096 {
			return nil
		}
		pixels, _, err := image.Decode(bytes.NewReader(data))
		if err != nil || ctx.Err() != nil {
			return nil
		}
		bounds := pixels.Bounds()
		w, h := scaledImageSize(bounds.Dx(), bounds.Dy(), 256, 256)
		small := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				small.Set(x, y, pixels.At(bounds.Min.X+x*bounds.Dx()/w, bounds.Min.Y+y*bounds.Dy()/h))
			}
		}
		return small
	}
	side := func(s *model.ImageSide) image.Image {
		if s == nil {
			return nil
		}
		return decode(s.Data)
	}
	return imagePreviews{side(img.Old), side(img.New), decode(img.DiffPNG)}
}

func scaledImageSize(w, h, maxW, maxH int) (int, int) {
	scale := min(float64(maxW)/float64(w), float64(maxH)/float64(h), 1)
	return max(1, int(math.Round(float64(w)*scale))), max(1, int(math.Round(float64(h)*scale)))
}

func imageThumbnail(img image.Image, maxW, maxH int) []string {
	if img == nil || maxW <= 0 || maxH <= 0 {
		return nil
	}
	bounds := img.Bounds()
	w, h := scaledImageSize(bounds.Dx(), bounds.Dy(), maxW, maxH*2)
	bg := [2][3]uint32{{29, 31, 37}, {38, 41, 50}}
	if !lipgloss.HasDarkBackground() {
		bg = [2][3]uint32{{236, 238, 241}, {223, 226, 231}}
	}
	sample := func(x, y int) lipgloss.Color {
		base := bg[(x/2+y/2)%2]
		if y < h {
			r, g, b, a := img.At(bounds.Min.X+x*bounds.Dx()/w, bounds.Min.Y+y*bounds.Dy()/h).RGBA()
			mix := func(c, bg uint32) uint32 { return (c*255 + bg*(65535-a)) / 65535 }
			base = [3]uint32{mix(r, base[0]), mix(g, base[1]), mix(b, base[2])}
		}
		return lipgloss.Color(fmt.Sprintf("#%02x%02x%02x", base[0], base[1], base[2]))
	}
	out := make([]string, (h+1)/2)
	for y := range out {
		var row strings.Builder
		for x := range w {
			row.WriteString(lipgloss.NewStyle().Foreground(sample(x, y*2)).Background(sample(x, y*2+1)).Render("▀"))
		}
		out[y] = row.String()
	}
	return out
}

func (m *app) imageLines(w, h int) []string {
	if h <= 0 {
		return nil
	}
	s := &m.stage
	img := s.patch.Image
	dim := func(side *model.ImageSide) string {
		if side == nil || side.Width == 0 || side.Height == 0 {
			return "—"
		}
		return fmt.Sprintf("%d×%d", side.Width, side.Height)
	}
	size := func(side *model.ImageSide) int64 {
		if side != nil {
			return side.ByteSize
		}
		return 0
	}
	status, statusColor := "Modified", tuiModified
	switch {
	case img.Old == nil:
		status, statusColor = "Added", tuiAdded
	case img.New == nil:
		status, statusColor = "Removed", tuiRemoved
	}
	beforeFormat, afterFormat := "", ""
	if img.Old != nil {
		beforeFormat = strings.ToUpper(img.Old.Format)
	}
	if img.New != nil {
		afterFormat = strings.ToUpper(img.New.Format)
	}
	format := defaultText(afterFormat, beforeFormat)
	if beforeFormat != "" && afterFormat != "" && beforeFormat != afterFormat {
		format = beforeFormat + " → " + afterFormat
	}
	oldBytes, newBytes := size(img.Old), size(img.New)
	delta := ""
	if d := newBytes - oldBytes; d != 0 {
		sign := "+"
		if d < 0 {
			sign = "−"
		}
		delta = " (" + sign + FormatBytes(max(d, -d)) + ")"
	}
	labels := m.styles.Muted
	lines := []string{
		onSurface(alignBar(" Metadata & Pixel Delta", lipgloss.NewStyle().Foreground(statusColor).Render(terminalText(format+" · "+status+" ")), w), tuiBgSidebar),
		labels.Render(" Dimensions   ") + dim(img.Old) + " → " + dim(img.New),
		labels.Render(" Byte Size    ") + FormatBytes(oldBytes) + " → " + FormatBytes(newBytes) + delta,
	}
	if img.TotalPixels > 0 {
		n := clamp(int(math.Round(img.ChangedPercent/10)), 0, 10)
		if img.ChangedPixels > 0 {
			n = max(1, n)
		}
		bar := lipgloss.NewStyle().Foreground(tuiModified).Render(strings.Repeat("█", n)) +
			labels.Render(strings.Repeat("░", 10-n))
		lines = append(lines, labels.Render(" Changed Pixels ")+fmt.Sprintf("%.2f%% · %d / %d px ", img.ChangedPercent, img.ChangedPixels, img.TotalPixels)+bar)
	}
	action := "Pixel Diff"
	if s.pixelDiff {
		action = "Side-by-Side"
	}
	lines = append(lines, labels.Render(" [v] "+action+" · [o] Open In"))
	switch {
	case img.TooLarge:
		lines = append(lines, " ◈ Image exceeds 16 MiB")
	case img.Error != "":
		lines = append(lines, " ◈ "+terminalText(img.Error))
	case imageColorEnabled() && w >= 44 && h+1 >= 14:
		thumbH := min(14, h-len(lines)-2)
		if s.pixelDiff {
			if heatmap := imageThumbnail(s.images.pixels, w-4, thumbH); len(heatmap) > 0 {
				lines = append(lines, "", m.styles.Brand.Render(" PIXEL DIFF"))
				for _, row := range heatmap {
					lines = append(lines, " "+row)
				}
			} else {
				lines = append(lines, labels.Render(" Pixel comparison unavailable."))
			}
		} else if s.images.old != nil || s.images.next != nil {
			panelW := (w - 3) / 2
			old, next := imageThumbnail(s.images.old, panelW-2, thumbH), imageThumbnail(s.images.next, panelW-2, thumbH)
			lines = append(lines, "", fit(" "+m.styles.DiffDelSign.Render("OLD"), panelW)+" │ "+m.styles.DiffAddSign.Render("NEW"))
			for y := range max(len(old), len(next)) {
				var a, b string
				if y < len(old) {
					a = old[y]
				}
				if y < len(next) {
					b = next[y]
				}
				lines = append(lines, fit(" "+a, panelW)+" │ "+b)
			}
		}
	}
	lines = lines[:min(h, len(lines))]
	for i, line := range lines {
		lines[i] = clip(line, w)
	}
	return lines
}
