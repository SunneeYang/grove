package diff

import (
	"bytes"
	"context"
	"encoding/xml"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"

	"grove/internal/core/model"
)

const maxImageDimension = 4096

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

func comparePixels(ctx context.Context, diff *model.ImageDiff) {
	if ctx.Err() != nil {
		return
	}
	canDecode := func(side *model.ImageSide) bool {
		return side != nil && side.Format != "svg" &&
			side.Width > 0 && side.Height > 0 && side.Width <= maxImageDimension && side.Height <= maxImageDimension
	}
	if !canDecode(diff.Old) || !canDecode(diff.New) {
		return
	}
	before, _, err := image.Decode(bytes.NewReader(diff.Old.Data))
	if err != nil {
		return
	}
	if bytes.Equal(diff.Old.Data, diff.New.Data) {
		if ctx.Err() != nil {
			return
		}
		a := before.Bounds()
		width, height := a.Dx(), a.Dy()
		var canvas *image.NRGBA
		if bn, ok := before.(*image.NRGBA); ok && a.Min == (image.Point{}) {
			canvas = bn
		} else {
			canvas = toNRGBA(before)
		}
		before = nil
		for y := range height {
			if y&63 == 0 && ctx.Err() != nil {
				return
			}
			row := canvas.Pix[y*canvas.Stride : y*canvas.Stride+width*4]
			for x := 0; x < len(row); x += 4 {
				row[x+3] = uint8(uint16(row[x+3]) * 28 / 100)
			}
		}
		if ctx.Err() != nil {
			return
		}
		var out bytes.Buffer
		encoder := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := encoder.Encode(&out, canvas); err != nil {
			diff.Error = err.Error()
			return
		}
		diff.DiffPNG = out.Bytes()
		diff.TotalPixels = width * height
		diff.ChangedPixels = 0
		diff.ChangedPercent = 0
		return
	}
	if ctx.Err() != nil {
		return
	}
	after, _, err := image.Decode(bytes.NewReader(diff.New.Data))
	if err != nil {
		return
	}
	if ctx.Err() != nil {
		return
	}
	a, b := before.Bounds(), after.Bounds()
	width, height := max(a.Dx(), b.Dx()), max(a.Dy(), b.Dy())
	overlapW, overlapH := min(a.Dx(), b.Dx()), min(a.Dy(), b.Dy())

	var canvas *image.NRGBA
	if bn, ok := before.(*image.NRGBA); ok && a.Dx() >= b.Dx() && a.Dy() >= b.Dy() && a.Min == (image.Point{}) {
		canvas = bn
	} else {
		canvas = image.NewNRGBA(image.Rect(0, 0, width, height))
	}

	changedPixels := 0
	if beforeRGBA, okA := before.(*image.RGBA); okA {
		if afterRGBA, okB := after.(*image.RGBA); okB {
			for y := range overlapH {
				if y&63 == 0 && ctx.Err() != nil {
					return
				}
				bOff := (a.Min.Y+y-beforeRGBA.Rect.Min.Y)*beforeRGBA.Stride + (a.Min.X-beforeRGBA.Rect.Min.X)*4
				aOff := (b.Min.Y+y-afterRGBA.Rect.Min.Y)*afterRGBA.Stride + (b.Min.X-afterRGBA.Rect.Min.X)*4
				cOff := y * canvas.Stride
				bp := beforeRGBA.Pix[bOff : bOff+overlapW*4]
				ap := afterRGBA.Pix[aOff : aOff+overlapW*4]
				cp := canvas.Pix[cOff : cOff+width*4]
				for i := 0; i < overlapW*4; i += 4 {
					r1, g1, b1, a1 := bp[i], bp[i+1], bp[i+2], bp[i+3]
					r2, g2, b2, a2 := ap[i], ap[i+1], ap[i+2], ap[i+3]
					if (a1 == 0 && a2 == 0) || (r1 == r2 && g1 == g2 && b1 == b2 && a1 == a2) {
						switch a1 {
						case 0:
							cp[i], cp[i+1], cp[i+2], cp[i+3] = 0, 0, 0, 0
						case 0xff:
							cp[i], cp[i+1], cp[i+2], cp[i+3] = r1, g1, b1, uint8(uint16(0xff)*28/100)
						default:
							a32 := uint32(a1)
							cp[i] = uint8(((uint32(r1) * 0xffff) / a32) >> 8)
							cp[i+1] = uint8(((uint32(g1) * 0xffff) / a32) >> 8)
							cp[i+2] = uint8(((uint32(b1) * 0xffff) / a32) >> 8)
							cp[i+3] = uint8(uint16(a1) * 28 / 100)
						}
					} else {
						cp[i], cp[i+1], cp[i+2], cp[i+3] = 0xf4, 0x3f, 0x5e, 0xff
						changedPixels++
					}
				}
				if overlapW < width {
					fillChangedSpan(cp[overlapW*4:], width-overlapW)
					changedPixels += width - overlapW
				}
			}
			beforeRGBA, afterRGBA = nil, nil
			goto fillBottom
		}
	}

	{
		beforeN := toNRGBA(before)
		afterN := toNRGBA(after)
		bMinX, bMinY := beforeN.Rect.Min.X, beforeN.Rect.Min.Y
		aMinX, aMinY := afterN.Rect.Min.X, afterN.Rect.Min.Y
		if beforeN != before {
			bMinX, bMinY = 0, 0
		}
		if afterN != after {
			aMinX, aMinY = 0, 0
		}
		for y := range overlapH {
			if y&63 == 0 && ctx.Err() != nil {
				return
			}
			bOff := y*beforeN.Stride + (bMinX-beforeN.Rect.Min.X)*4
			if beforeN == before {
				bOff = (a.Min.Y+y-beforeN.Rect.Min.Y)*beforeN.Stride + (a.Min.X-beforeN.Rect.Min.X)*4
			}
			aOff := y*afterN.Stride + (aMinX-afterN.Rect.Min.X)*4
			if afterN == after {
				aOff = (b.Min.Y+y-afterN.Rect.Min.Y)*afterN.Stride + (b.Min.X-afterN.Rect.Min.X)*4
			}
			_ = bMinY
			_ = aMinY
			cOff := y * canvas.Stride
			bp := beforeN.Pix[bOff : bOff+overlapW*4]
			ap := afterN.Pix[aOff : aOff+overlapW*4]
			cp := canvas.Pix[cOff : cOff+width*4]
			for i := 0; i < overlapW*4; i += 4 {
				r1, g1, b1, a1 := bp[i], bp[i+1], bp[i+2], bp[i+3]
				r2, g2, b2, a2 := ap[i], ap[i+1], ap[i+2], ap[i+3]
				if (a1 == 0 && a2 == 0) || (r1 == r2 && g1 == g2 && b1 == b2 && a1 == a2) {
					cp[i], cp[i+1], cp[i+2], cp[i+3] = r1, g1, b1, uint8(uint16(a1)*28/100)
				} else {
					cp[i], cp[i+1], cp[i+2], cp[i+3] = 0xf4, 0x3f, 0x5e, 0xff
					changedPixels++
				}
			}
			if overlapW < width {
				fillChangedSpan(cp[overlapW*4:], width-overlapW)
				changedPixels += width - overlapW
			}
		}
		beforeN, afterN = nil, nil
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
	var out bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&out, canvas); err != nil {
		diff.Error = err.Error()
		return
	}
	diff.DiffPNG = out.Bytes()
	diff.ChangedPixels = changedPixels
	diff.TotalPixels = width * height
	diff.ChangedPercent = 100 * float64(diff.ChangedPixels) / float64(diff.TotalPixels)
}
