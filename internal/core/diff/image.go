package diff

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"grove/internal/core/model"
)

const (
	maxImageDimension = 4096
	maxImagePixels    = int64(maxImageDimension) * int64(maxImageDimension)
	dimmedOpaqueAlpha = uint8(uint16(0xff) * 28 / 100)
)

type pngBufferPool struct {
	pool sync.Pool
}

func (p *pngBufferPool) Get() *png.EncoderBuffer {
	if v := p.pool.Get(); v != nil {
		return v.(*png.EncoderBuffer)
	}
	return nil
}

func (p *pngBufferPool) Put(b *png.EncoderBuffer) {
	p.pool.Put(b)
}

var diffPNGBufferPool = &pngBufferPool{}

func encodeDiffPNG(canvas *image.NRGBA, hint int) ([]byte, error) {
	var out bytes.Buffer
	if hint > 0 {
		out.Grow(hint)
	}
	encoder := png.Encoder{
		CompressionLevel: png.BestSpeed,
		BufferPool:       diffPNGBufferPool,
	}
	if err := encoder.Encode(&out, canvas); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func diffPNGSizeHint(diff *model.ImageDiff) int {
	base := max(len(diff.Old.Data), len(diff.New.Data))
	return max(base+base/4, 4096)
}

func reuseCanvas(img image.Image, bounds image.Rectangle, width, height int) *image.NRGBA {
	if bounds.Min != (image.Point{}) || bounds.Dx() < width || bounds.Dy() < height {
		return nil
	}
	switch src := img.(type) {
	case *image.NRGBA:
		return src
	case *image.RGBA:
		return &image.NRGBA{Pix: src.Pix, Stride: src.Stride, Rect: image.Rect(0, 0, width, height)}
	default:
		return nil
	}
}

func dimRGBARow(dst, src []byte, inPlace bool) {
	n := len(src)
	if n == 0 {
		return
	}
	_, _ = src[n-1], dst[n-1]
	for i := 0; i < n; i += 4 {
		switch a := src[i+3]; a {
		case 0xff:
			if !inPlace {
				dst[i], dst[i+1], dst[i+2] = src[i], src[i+1], src[i+2]
			}
			dst[i+3] = dimmedOpaqueAlpha
		case 0:
			dst[i], dst[i+1], dst[i+2], dst[i+3] = 0, 0, 0, 0
		default:
			a32 := uint32(a)
			dst[i] = uint8(((uint32(src[i]) * 0xffff) / a32) >> 8)
			dst[i+1] = uint8(((uint32(src[i+1]) * 0xffff) / a32) >> 8)
			dst[i+2] = uint8(((uint32(src[i+2]) * 0xffff) / a32) >> 8)
			dst[i+3] = uint8(uint16(a) * 28 / 100)
		}
	}
}

func imageSide(data []byte, size int64, path string) *model.ImageSide {
	format := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	if format == "jpg" {
		format = "jpeg"
	}
	side := &model.ImageSide{Data: data, ByteSize: size, Format: format}
	if format == "svg" {
		side.Width, side.Height = svgDimensions(data)
	} else if cfg, actual, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		side.Width, side.Height, side.Format = cfg.Width, cfg.Height, actual
	}
	return side
}

func imageDimensionsOverBudget(w, h int) bool {
	return w > maxImageDimension || h > maxImageDimension ||
		(w > 0 && h > 0 && int64(w) > maxImagePixels/int64(h))
}

func downscaleImage(ctx context.Context, data []byte, format string, maxDim int, forcePNG bool) (out []byte, overBudget bool) {
	if ctx != nil && ctx.Err() != nil {
		return data, false
	}
	if maxDim <= 0 || len(data) == 0 || strings.EqualFold(format, "svg") {
		return data, false
	}
	maxDim = min(maxDim, maxImageDimension)
	cfg, decodedFormat, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return data, false
	}
	// Reject oversized rasters from header dimensions before allocating full decoded pixels.
	if imageDimensionsOverBudget(cfg.Width, cfg.Height) {
		return nil, true
	}
	if cfg.Width <= maxDim && cfg.Height <= maxDim {
		return data, false
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil || (ctx != nil && ctx.Err() != nil) {
		return data, false
	}
	bounds := src.Bounds()
	if imageDimensionsOverBudget(bounds.Dx(), bounds.Dy()) {
		return nil, true
	}
	// GIF decoding returns just the first frame, possibly offset within the logical screen.
	srcW, srcH := cfg.Width, cfg.Height
	if screen := image.Rect(0, 0, srcW, srcH); bounds != screen {
		canvas := image.NewNRGBA(screen)
		draw.Draw(canvas, bounds, src, bounds.Min, draw.Src)
		src, bounds = canvas, screen
	}
	var dstW, dstH int
	if srcW >= srcH {
		dstW = maxDim
		dstH = min(maxDim, max(1, int(math.Round(float64(srcH)*float64(maxDim)/float64(srcW)))))
	} else {
		dstH = maxDim
		dstW = min(maxDim, max(1, int(math.Round(float64(srcW)*float64(maxDim)/float64(srcH)))))
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, bounds, xdraw.Over, nil)
	// Re-encoding strips EXIF. Apply it only to the bounded preview.
	if decodedFormat == "jpeg" {
		dst = orientNRGBA(dst, jpegExifOrientation(data))
	}

	hasAlpha := forcePNG
	if !hasAlpha {
		for i := 3; i < len(dst.Pix); i += 4 {
			if dst.Pix[i] != 0xff {
				hasAlpha = true
				break
			}
		}
	}
	if hasAlpha {
		encoded, err := encodeDiffPNG(dst, 0)
		if err != nil {
			return data, false
		}
		return encoded, false
	}
	var jpegBuf bytes.Buffer
	jpegErr := jpeg.Encode(&jpegBuf, dst, &jpeg.Options{Quality: 85})
	pngBytes, pngErr := encodeDiffPNG(dst, 0)
	switch {
	case jpegErr == nil && pngErr == nil:
		if len(pngBytes) < jpegBuf.Len() {
			return pngBytes, false
		}
		return jpegBuf.Bytes(), false
	case jpegErr == nil:
		return jpegBuf.Bytes(), false
	case pngErr == nil:
		return pngBytes, false
	default:
		return data, false
	}
}

func jpegExifOrientation(data []byte) int {
	if len(data) < 2 || data[0] != 0xff || data[1] != 0xd8 {
		return 0
	}
	data = data[2:]
	for len(data) >= 2 && data[0] == 0xff {
		data = data[1:]
		if data[0] == 0xff { // Marker fill byte.
			continue
		}
		marker := data[0]
		data = data[1:]
		if marker == 0xda || marker == 0x00 { // Stop before entropy-coded data.
			return 0
		}
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd9) {
			continue
		}
		if len(data) < 2 {
			return 0
		}
		size := int(binary.BigEndian.Uint16(data))
		if size < 2 || size > len(data) {
			return 0
		}
		segment := data[2:size]
		if marker == 0xe1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			if orientation := tiffOrientation(segment[6:]); orientation != 0 {
				return orientation
			}
		}
		data = data[size:]
	}
	return 0
}

func tiffOrientation(data []byte) int {
	if len(data) < 8 {
		return 0
	}
	var order binary.ByteOrder
	switch string(data[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	ifd := int(order.Uint32(data[4:]))
	if order.Uint16(data[2:]) != 42 || ifd < 8 || ifd > len(data)-2 {
		return 0
	}
	count := int(order.Uint16(data[ifd:]))
	entries := data[ifd+2:]
	if count > len(entries)/12 {
		return 0
	}
	for range count {
		if order.Uint16(entries) == 0x0112 && order.Uint16(entries[2:]) == 3 && order.Uint32(entries[4:]) >= 1 {
			if o := int(order.Uint16(entries[8:])); o >= 1 && o <= 8 {
				return o
			}
		}
		entries = entries[12:]
	}
	return 0
}

func orientNRGBA(img *image.NRGBA, orientation int) *image.NRGBA {
	if orientation < 2 || orientation > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if orientation >= 5 {
		dw, dh = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		for x := range dw {
			var sx, sy int
			switch orientation {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			dst.SetNRGBA(x, y, img.NRGBAAt(b.Min.X+sx, b.Min.Y+sy))
		}
	}
	return dst
}

func svgDimensions(data []byte) (int, int) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err != nil {
			return 0, 0
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if start.Name.Local != "svg" {
			return 0, 0
		}
		dimension := func(text string) int {
			n, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(text), "px"), 64)
			if err != nil || math.IsNaN(n) || n <= 0 || n > math.MaxInt32 {
				return 0
			}
			return int(math.Ceil(n))
		}
		var width, height, viewWidth, viewHeight int
		for _, attr := range start.Attr {
			switch attr.Name.Local {
			case "width":
				width = dimension(attr.Value)
			case "height":
				height = dimension(attr.Value)
			case "viewBox":
				fields := strings.Fields(strings.ReplaceAll(attr.Value, ",", " "))
				if len(fields) == 4 {
					viewWidth, viewHeight = dimension(fields[2]), dimension(fields[3])
				}
			}
		}
		if width == 0 {
			width = viewWidth
		}
		if height == 0 {
			height = viewHeight
		}
		return width, height
	}
}

func toNRGBA(img image.Image) *image.NRGBA {
	if nrgba, ok := img.(*image.NRGBA); ok {
		return nrgba
	}
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst
}

func fillChangedSpan(pix []byte, count int) {
	for i := 0; i < count*4; i += 4 {
		pix[i] = 0xf4
		pix[i+1] = 0x3f
		pix[i+2] = 0x5e
		pix[i+3] = 0xff
	}
}

func canComparePixels(diff *model.ImageDiff) bool {
	canDecode := func(side *model.ImageSide) bool {
		return side != nil && side.Format != "svg" &&
			side.Width > 0 && side.Height > 0 && !imageDimensionsOverBudget(side.Width, side.Height)
	}
	return diff != nil && canDecode(diff.Old) && canDecode(diff.New)
}

func sideMatchesOriginalDimensions(side *model.ImageSide) bool {
	if side == nil || len(side.Data) == 0 {
		return false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(side.Data))
	return err == nil && cfg.Width == side.Width && cfg.Height == side.Height
}

func parallelStripes(height int, work func(y0, y1 int) int) int {
	if height <= 0 {
		return 0
	}
	workers := min(runtime.GOMAXPROCS(0), 8, height)
	if height < 64 || workers <= 1 {
		return work(0, height)
	}
	counts := make([]int, workers)
	var wg sync.WaitGroup
	for w := range workers {
		y0 := w * height / workers
		y1 := (w + 1) * height / workers
		if w == workers-1 {
			counts[w] = work(y0, y1)
		} else {
			wg.Add(1)
			go func(w, y0, y1 int) {
				defer wg.Done()
				counts[w] = work(y0, y1)
			}(w, y0, y1)
		}
	}
	wg.Wait()
	total := 0
	for _, c := range counts {
		total += c
	}
	return total
}

// ComputePixelDiff populates DiffPNG and changed-pixel metrics for img in place.
func ComputePixelDiff(ctx context.Context, img *model.ImageDiff) {
	if ctx == nil {
		ctx = context.Background()
	}
	if img == nil || img.TooLarge || img.Error != "" || !canComparePixels(img) ||
		!sideMatchesOriginalDimensions(img.Old) || !sideMatchesOriginalDimensions(img.New) {
		return
	}
	comparePixels(ctx, img)
}

func comparePixels(ctx context.Context, diff *model.ImageDiff) {
	if ctx.Err() != nil || !canComparePixels(diff) {
		return
	}
	// Check identical bytes before decoding so unchanged images only decode once.
	if bytes.Equal(diff.Old.Data, diff.New.Data) {
		before, _, err := image.Decode(bytes.NewReader(diff.Old.Data))
		if err != nil || ctx.Err() != nil {
			return
		}
		a := before.Bounds()
		width, height := a.Dx(), a.Dy()
		var canvas *image.NRGBA
		if br, ok := before.(*image.RGBA); ok && a.Min == (image.Point{}) {
			canvas = &image.NRGBA{Pix: br.Pix, Stride: br.Stride, Rect: image.Rect(0, 0, width, height)}
			before = nil
			parallelStripes(height, func(y0, y1 int) int {
				n := width * 4
				for y := y0; y < y1; y++ {
					if (y-y0)&63 == 0 && ctx.Err() != nil {
						return 0
					}
					row := canvas.Pix[y*canvas.Stride : y*canvas.Stride+n]
					dimRGBARow(row, row, true)
				}
				return 0
			})
		} else {
			if bn, ok := before.(*image.NRGBA); ok && a.Min == (image.Point{}) {
				canvas = bn
			} else {
				canvas = toNRGBA(before)
			}
			before = nil
			parallelStripes(height, func(y0, y1 int) int {
				n := width * 4
				for y := y0; y < y1; y++ {
					if (y-y0)&63 == 0 && ctx.Err() != nil {
						return 0
					}
					row := canvas.Pix[y*canvas.Stride : y*canvas.Stride+n]
					for x := 3; x < len(row); x += 4 {
						row[x] = uint8(uint16(row[x]) * 28 / 100)
					}
				}
				return 0
			})
		}
		if ctx.Err() != nil {
			return
		}
		encoded, err := encodeDiffPNG(canvas, diffPNGSizeHint(diff))
		if err != nil {
			diff.Error = err.Error()
			return
		}
		diff.DiffPNG = encoded
		diff.TotalPixels = width * height
		diff.ChangedPixels = 0
		diff.ChangedPercent = 0
		return
	}

	var before, after image.Image
	var errA, errB error
	var decodeWG sync.WaitGroup
	decodeWG.Add(1)
	go func() {
		defer decodeWG.Done()
		before, _, errA = image.Decode(bytes.NewReader(diff.Old.Data))
	}()
	after, _, errB = image.Decode(bytes.NewReader(diff.New.Data))
	decodeWG.Wait()
	if errA != nil || errB != nil || ctx.Err() != nil {
		return
	}
	a, b := before.Bounds(), after.Bounds()
	width, height := max(a.Dx(), b.Dx()), max(a.Dy(), b.Dy())
	overlapW, overlapH := min(a.Dx(), b.Dx()), min(a.Dy(), b.Dy())

	canvas := reuseCanvas(before, a, width, height)
	if canvas == nil {
		canvas = reuseCanvas(after, b, width, height)
	}
	if canvas == nil {
		canvas = image.NewNRGBA(image.Rect(0, 0, width, height))
	}

	changedPixels := 0
	if beforeRGBA, okA := before.(*image.RGBA); okA {
		if afterRGBA, okB := after.(*image.RGBA); okB {
			inPlace := len(canvas.Pix) > 0 && len(beforeRGBA.Pix) > 0 && &canvas.Pix[0] == &beforeRGBA.Pix[0]
			changedPixels = parallelStripes(overlapH, func(y0, y1 int) int {
				localChanged := 0
				n := overlapW * 4
				for y := y0; y < y1; y++ {
					if (y-y0)&63 == 0 && ctx.Err() != nil {
						return 0
					}
					bOff := (a.Min.Y+y-beforeRGBA.Rect.Min.Y)*beforeRGBA.Stride + (a.Min.X-beforeRGBA.Rect.Min.X)*4
					aOff := (b.Min.Y+y-afterRGBA.Rect.Min.Y)*afterRGBA.Stride + (b.Min.X-afterRGBA.Rect.Min.X)*4
					cOff := y * canvas.Stride
					bp := beforeRGBA.Pix[bOff : bOff+n]
					ap := afterRGBA.Pix[aOff : aOff+n]
					cp := canvas.Pix[cOff : cOff+width*4]
					if n > 0 {
						_, _, _ = bp[n-1], ap[n-1], cp[n-1]
					}
					if bytes.Equal(bp, ap) {
						dimRGBARow(cp[:n], bp, inPlace)
					} else {
						for i := 0; i < n; i += 4 {
							r1, g1, b1, a1 := bp[i], bp[i+1], bp[i+2], bp[i+3]
							r2, g2, b2, a2 := ap[i], ap[i+1], ap[i+2], ap[i+3]
							if (a1 == 0 && a2 == 0) || (r1 == r2 && g1 == g2 && b1 == b2 && a1 == a2) {
								switch a1 {
								case 0xff:
									if !inPlace {
										cp[i], cp[i+1], cp[i+2] = r1, g1, b1
									}
									cp[i+3] = dimmedOpaqueAlpha
								case 0:
									cp[i], cp[i+1], cp[i+2], cp[i+3] = 0, 0, 0, 0
								default:
									a32 := uint32(a1)
									cp[i] = uint8(((uint32(r1) * 0xffff) / a32) >> 8)
									cp[i+1] = uint8(((uint32(g1) * 0xffff) / a32) >> 8)
									cp[i+2] = uint8(((uint32(b1) * 0xffff) / a32) >> 8)
									cp[i+3] = uint8(uint16(a1) * 28 / 100)
								}
							} else {
								cp[i], cp[i+1], cp[i+2], cp[i+3] = 0xf4, 0x3f, 0x5e, 0xff
								localChanged++
							}
						}
					}
					if overlapW < width {
						fillChangedSpan(cp[n:], width-overlapW)
						localChanged += width - overlapW
					}
				}
				return localChanged
			})
			beforeRGBA, afterRGBA = nil, nil
			if ctx.Err() != nil {
				return
			}
			goto fillBottom
		}
	}

	{
		var beforeN, afterN *image.NRGBA
		_, beforeIsNRGBA := before.(*image.NRGBA)
		_, afterIsNRGBA := after.(*image.NRGBA)
		if !beforeIsNRGBA && !afterIsNRGBA {
			var convWG sync.WaitGroup
			convWG.Add(1)
			go func() {
				defer convWG.Done()
				beforeN = toNRGBA(before)
			}()
			afterN = toNRGBA(after)
			convWG.Wait()
		} else {
			beforeN = toNRGBA(before)
			afterN = toNRGBA(after)
		}
		if ctx.Err() != nil {
			return
		}
		sameBefore := beforeN == before
		sameAfter := afterN == after
		inPlace := sameBefore && canvas == beforeN
		changedPixels = parallelStripes(overlapH, func(y0, y1 int) int {
			localChanged := 0
			n := overlapW * 4
			for y := y0; y < y1; y++ {
				if (y-y0)&63 == 0 && ctx.Err() != nil {
					return 0
				}
				bOff := y * beforeN.Stride
				if sameBefore {
					bOff = (a.Min.Y+y-beforeN.Rect.Min.Y)*beforeN.Stride + (a.Min.X-beforeN.Rect.Min.X)*4
				}
				aOff := y * afterN.Stride
				if sameAfter {
					aOff = (b.Min.Y+y-afterN.Rect.Min.Y)*afterN.Stride + (b.Min.X-afterN.Rect.Min.X)*4
				}
				cOff := y * canvas.Stride
				bp := beforeN.Pix[bOff : bOff+n]
				ap := afterN.Pix[aOff : aOff+n]
				cp := canvas.Pix[cOff : cOff+width*4]
				if n > 0 {
					_, _, _ = bp[n-1], ap[n-1], cp[n-1]
				}
				if bytes.Equal(bp, ap) {
					if !inPlace {
						copy(cp[:n], bp)
					}
					for i := 3; i < n; i += 4 {
						cp[i] = uint8(uint16(cp[i]) * 28 / 100)
					}
				} else {
					for i := 0; i < n; i += 4 {
						r1, g1, b1, a1 := bp[i], bp[i+1], bp[i+2], bp[i+3]
						r2, g2, b2, a2 := ap[i], ap[i+1], ap[i+2], ap[i+3]
						if (a1 == 0 && a2 == 0) || (r1 == r2 && g1 == g2 && b1 == b2 && a1 == a2) {
							if !inPlace {
								cp[i], cp[i+1], cp[i+2] = r1, g1, b1
							}
							cp[i+3] = uint8(uint16(a1) * 28 / 100)
						} else {
							cp[i], cp[i+1], cp[i+2], cp[i+3] = 0xf4, 0x3f, 0x5e, 0xff
							localChanged++
						}
					}
				}
				if overlapW < width {
					fillChangedSpan(cp[n:], width-overlapW)
					localChanged += width - overlapW
				}
			}
			return localChanged
		})
		beforeN, afterN = nil, nil
		if ctx.Err() != nil {
			return
		}
	}

fillBottom:
	if overlapH < height {
		firstRowOff := overlapH * canvas.Stride
		firstRow := canvas.Pix[firstRowOff : firstRowOff+width*4]
		fillChangedSpan(firstRow, width)
		changedPixels += width
		for y := overlapH + 1; y < height; y++ {
			if y&63 == 0 && ctx.Err() != nil {
				return
			}
			rowOff := y * canvas.Stride
			copy(canvas.Pix[rowOff:rowOff+width*4], firstRow)
			changedPixels += width
		}
	}

	before, after = nil, nil
	if ctx.Err() != nil {
		return
	}
	encoded, err := encodeDiffPNG(canvas, diffPNGSizeHint(diff))
	if err != nil {
		diff.Error = err.Error()
		return
	}
	diff.DiffPNG = encoded
	diff.ChangedPixels = changedPixels
	diff.TotalPixels = width * height
	diff.ChangedPercent = 100 * float64(diff.ChangedPixels) / float64(diff.TotalPixels)
}
