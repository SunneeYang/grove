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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"

	"grove/internal/core/model"
)

type imagePreviews struct {
	old, next, pixels image.Image
}

func imagePreviewBytes(imgs imagePreviews) int64 {
	var total int64
	for _, img := range []image.Image{imgs.old, imgs.next, imgs.pixels} {
		if img == nil {
			continue
		}
		switch v := img.(type) {
		case *image.NRGBA:
			total += int64(len(v.Pix))
		case *image.RGBA:
			total += int64(len(v.Pix))
		default:
			b := img.Bounds()
			total += int64(b.Dx() * b.Dy() * 4)
		}
	}
	return total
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
	var out imagePreviews
	type decodeJob struct {
		data []byte
		dst  *image.Image
	}
	var jobs [3]decodeJob
	n := 0
	if img.Old != nil && len(img.Old.Data) > 0 {
		jobs[n] = decodeJob{data: img.Old.Data, dst: &out.old}
		n++
	}
	if img.New != nil && len(img.New.Data) > 0 {
		jobs[n] = decodeJob{data: img.New.Data, dst: &out.next}
		n++
	}
	if len(img.DiffPNG) > 0 {
		jobs[n] = decodeJob{data: img.DiffPNG, dst: &out.pixels}
		n++
	}
	if n == 0 || ctx.Err() != nil {
		return out
	}
	var wg sync.WaitGroup
	for i := 1; i < n; i++ {
		job := jobs[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			*job.dst = decodeImagePreview(ctx, job.data)
		}()
	}
	*jobs[0].dst = decodeImagePreview(ctx, jobs[0].data)
	wg.Wait()
	return out
}

func decodeImagePreview(ctx context.Context, data []byte) image.Image {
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
	dx, dy := bounds.Dx(), bounds.Dy()
	if dx <= 0 || dy <= 0 {
		return nil
	}
	w, h := scaledImageSize(dx, dy, 256, 256)
	if src, ok := pixels.(*image.NRGBA); ok && dx == w && dy == h && bounds.Min == (image.Point{}) {
		return src
	}
	small := image.NewNRGBA(image.Rect(0, 0, w, h))
	var sxOff [256]int
	for x := range w {
		sxOff[x] = (x * dx / w) * 4
	}
	switch src := pixels.(type) {
	case *image.NRGBA:
		baseX := (bounds.Min.X - src.Rect.Min.X) * 4
		for y := range h {
			sy := bounds.Min.Y + y*dy/h - src.Rect.Min.Y
			srcRow := src.Pix[sy*src.Stride+baseX:]
			dstRow := small.Pix[y*small.Stride:]
			for x := range w {
				si, di := sxOff[x], x*4
				dstRow[di] = srcRow[si]
				dstRow[di+1] = srcRow[si+1]
				dstRow[di+2] = srcRow[si+2]
				dstRow[di+3] = srcRow[si+3]
			}
		}
	case *image.RGBA:
		baseX := (bounds.Min.X - src.Rect.Min.X) * 4
		for y := range h {
			sy := bounds.Min.Y + y*dy/h - src.Rect.Min.Y
			srcRow := src.Pix[sy*src.Stride+baseX:]
			dstRow := small.Pix[y*small.Stride:]
			for x := range w {
				si, di := sxOff[x], x*4
				r, g, b, a := srcRow[si], srcRow[si+1], srcRow[si+2], srcRow[si+3]
				switch a {
				case 0:
					dstRow[di], dstRow[di+1], dstRow[di+2], dstRow[di+3] = 0, 0, 0, 0
				case 0xff:
					dstRow[di], dstRow[di+1], dstRow[di+2], dstRow[di+3] = r, g, b, 0xff
				default:
					a32 := uint32(a)
					dstRow[di] = uint8(((uint32(r) * 0xffff) / a32) >> 8)
					dstRow[di+1] = uint8(((uint32(g) * 0xffff) / a32) >> 8)
					dstRow[di+2] = uint8(((uint32(b) * 0xffff) / a32) >> 8)
					dstRow[di+3] = a
				}
			}
		}
	default:
		for y := range h {
			sy := bounds.Min.Y + y*dy/h
			for x := range w {
				small.Set(x, y, pixels.At(bounds.Min.X+x*dx/w, sy))
			}
		}
	}
	return small
}

func scaledImageSize(w, h, maxW, maxH int) (int, int) {
	scale := min(float64(maxW)/float64(w), float64(maxH)/float64(h), 1)
	return max(1, int(math.Round(float64(w)*scale))), max(1, int(math.Round(float64(h)*scale)))
}

const imageThumbCacheCap = 6

type imageThumbKey struct {
	img  image.Image
	w, h int
	dark bool
}

type imageThumbEntry struct {
	key   imageThumbKey
	lines []string
}

var imageThumbCache struct {
	mu       sync.Mutex
	entries  [imageThumbCacheCap]imageThumbEntry
	next     int
	rebuilds atomic.Int64
}

func clearImageThumbnailCache() {
	imageThumbCache.mu.Lock()
	imageThumbCache.entries = [imageThumbCacheCap]imageThumbEntry{}
	imageThumbCache.next = 0
	imageThumbCache.mu.Unlock()
}

func imageThumbnail(img image.Image, maxW, maxH int) []string {
	if img == nil || maxW <= 0 || maxH <= 0 {
		return nil
	}
	bounds := img.Bounds()
	dx, dy := bounds.Dx(), bounds.Dy()
	if dx <= 0 || dy <= 0 {
		return nil
	}
	w, h := scaledImageSize(dx, dy, maxW, maxH*2)
	dark := lipgloss.HasDarkBackground()
	key := imageThumbKey{img: img, w: w, h: h, dark: dark}
	imageThumbCache.mu.Lock()
	for i := range imageThumbCache.entries {
		if imageThumbCache.entries[i].lines != nil && imageThumbCache.entries[i].key == key {
			lines := imageThumbCache.entries[i].lines
			imageThumbCache.mu.Unlock()
			return lines
		}
	}
	imageThumbCache.mu.Unlock()

	out := renderImageThumbnail(img, bounds, w, h, dark)

	imageThumbCache.mu.Lock()
	for i := range imageThumbCache.entries {
		if imageThumbCache.entries[i].lines != nil && imageThumbCache.entries[i].key == key {
			imageThumbCache.entries[i].lines = out
			imageThumbCache.rebuilds.Add(1)
			imageThumbCache.mu.Unlock()
			return out
		}
	}
	imageThumbCache.entries[imageThumbCache.next] = imageThumbEntry{key: key, lines: out}
	imageThumbCache.next = (imageThumbCache.next + 1) % imageThumbCacheCap
	imageThumbCache.rebuilds.Add(1)
	imageThumbCache.mu.Unlock()
	return out
}

func renderImageThumbnail(img image.Image, bounds image.Rectangle, w, h int, dark bool) []string {
	dx, dy := bounds.Dx(), bounds.Dy()
	bg := [2][3]uint8{{29, 31, 37}, {38, 41, 50}}
	if !dark {
		bg = [2][3]uint8{{236, 238, 241}, {223, 226, 231}}
	}
	nrgba, isNRGBA := img.(*image.NRGBA)
	rgba, isRGBA := img.(*image.RGBA)
	sample := func(x, y int) [3]uint8 {
		base := bg[(x/2+y/2)%2]
		if y >= h {
			return base
		}
		sx := bounds.Min.X + x*dx/w
		sy := bounds.Min.Y + y*dy/h
		if isNRGBA {
			off := (sy-nrgba.Rect.Min.Y)*nrgba.Stride + (sx-nrgba.Rect.Min.X)*4
			r, g, b, a := nrgba.Pix[off], nrgba.Pix[off+1], nrgba.Pix[off+2], nrgba.Pix[off+3]
			switch a {
			case 0:
				return base
			case 0xff:
				return [3]uint8{r, g, b}
			default:
				a32, inv := uint32(a), uint32(255-a)
				return [3]uint8{
					uint8((uint32(r)*a32 + uint32(base[0])*inv) / 255),
					uint8((uint32(g)*a32 + uint32(base[1])*inv) / 255),
					uint8((uint32(b)*a32 + uint32(base[2])*inv) / 255),
				}
			}
		}
		if isRGBA {
			off := (sy-rgba.Rect.Min.Y)*rgba.Stride + (sx-rgba.Rect.Min.X)*4
			r, g, b, a := rgba.Pix[off], rgba.Pix[off+1], rgba.Pix[off+2], rgba.Pix[off+3]
			switch a {
			case 0:
				return base
			case 0xff:
				return [3]uint8{r, g, b}
			default:
				inv := uint32(255 - a)
				return [3]uint8{
					uint8(min(255, (uint32(r)*255+uint32(base[0])*inv)/255)),
					uint8(min(255, (uint32(g)*255+uint32(base[1])*inv)/255)),
					uint8(min(255, (uint32(b)*255+uint32(base[2])*inv)/255)),
				}
			}
		}
		r, g, b, a := img.At(sx, sy).RGBA()
		inv := 65535 - a
		return [3]uint8{
			uint8((r*255 + uint32(base[0])*inv) / 65535),
			uint8((g*255 + uint32(base[1])*inv) / 65535),
			uint8((b*255 + uint32(base[2])*inv) / 65535),
		}
	}
	out := make([]string, (h+1)/2)
	var buf [48]byte
	for y := range out {
		var row strings.Builder
		row.Grow(w*42 + 4)
		var prevFG, prevBG [3]uint8
		hasPrev := false
		topY, botY := y*2, y*2+1
		for x := range w {
			fg := sample(x, topY)
			bgc := sample(x, botY)
			b := buf[:0]
			if !hasPrev || fg != prevFG {
				b = append(b, "\x1b[38;2;"...)
				b = strconv.AppendUint(b, uint64(fg[0]), 10)
				b = append(b, ';')
				b = strconv.AppendUint(b, uint64(fg[1]), 10)
				b = append(b, ';')
				b = strconv.AppendUint(b, uint64(fg[2]), 10)
				b = append(b, 'm')
				prevFG = fg
			}
			if !hasPrev || bgc != prevBG {
				b = append(b, "\x1b[48;2;"...)
				b = strconv.AppendUint(b, uint64(bgc[0]), 10)
				b = append(b, ';')
				b = strconv.AppendUint(b, uint64(bgc[1]), 10)
				b = append(b, ';')
				b = strconv.AppendUint(b, uint64(bgc[2]), 10)
				b = append(b, 'm')
				prevBG = bgc
			}
			hasPrev = true
			b = append(b, "▀"...)
			row.Write(b)
		}
		if hasPrev {
			row.WriteString("\x1b[0m")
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
