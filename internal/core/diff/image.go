package diff

import (
	"bytes"
	"encoding/xml"
	"image"
	"image/color"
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

func comparePixels(diff *model.ImageDiff) {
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
	after, _, err := image.Decode(bytes.NewReader(diff.New.Data))
	if err != nil {
		return
	}
	a, b := before.Bounds(), after.Bounds()
	width, height := max(a.Dx(), b.Dx()), max(a.Dy(), b.Dy())
	canvas := image.NewNRGBA(image.Rect(0, 0, width, height))
	changed := color.NRGBA{R: 0xf4, G: 0x3f, B: 0x5e, A: 0xff}
	for y := range height {
		for x := range width {
			p, q := a.Min.Add(image.Pt(x, y)), b.Min.Add(image.Pt(x, y))
			if p.In(a) && q.In(b) {
				r, g, b, alpha := before.At(p.X, p.Y).RGBA()
				r2, g2, b2, alpha2 := after.At(q.X, q.Y).RGBA()
				if r == r2 && g == g2 && b == b2 && alpha == alpha2 {
					pixel := color.NRGBAModel.Convert(before.At(p.X, p.Y)).(color.NRGBA)
					pixel.A = uint8(uint16(pixel.A) * 28 / 100)
					canvas.SetNRGBA(x, y, pixel)
					continue
				}
			}
			canvas.SetNRGBA(x, y, changed)
			diff.ChangedPixels++
		}
	}
	var out bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&out, canvas); err != nil {
		diff.Error = err.Error()
		return
	}
	diff.DiffPNG = out.Bytes()
	diff.TotalPixels = width * height
	diff.ChangedPercent = 100 * float64(diff.ChangedPixels) / float64(diff.TotalPixels)
}
