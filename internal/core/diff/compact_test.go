package diff

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"grove/internal/core/model"
)

func TestChangedOnly(t *testing.T) {
	t.Parallel()
	repo, git, service := testRepo(t, nil)

	var oldCSV strings.Builder
	oldCSV.WriteString("id,name,score\n")
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&oldCSV, "row-%03d,Item %d,%d\n", i, i, i*10)
	}
	writeFile(t, repo, "items.csv", oldCSV.String())
	git("add", "items.csv")
	git("commit", "-m", "initial csv")

	// Build updated CSV:
	// - row-010 modified (M)
	// - row-020 and row-021 swapped, with row-020 also modified (M + Moved, and = + Moved)
	// - row-050 removed (D)
	// - row-201 added (A)
	// Total changed/moved rows: 5 (row-010, row-021, row-020, row-201, row-050).
	var newCSV strings.Builder
	newCSV.WriteString("id,name,score\n")
	for i := 1; i <= 200; i++ {
		switch i {
		case 10:
			fmt.Fprintf(&newCSV, "row-%03d,Item %d,%d\n", i, i, 9999)
		case 20:
			fmt.Fprintf(&newCSV, "row-021,Item 21,%d\n", 21*10)
		case 21:
			fmt.Fprintf(&newCSV, "row-020,Item 20 updated,%d\n", 20*10)
		case 50:
			continue
		default:
			fmt.Fprintf(&newCSV, "row-%03d,Item %d,%d\n", i, i, i*10)
		}
	}
	newCSV.WriteString("row-201,Item 201,2010\n")
	writeFile(t, repo, "items.csv", newCSV.String())

	// Query compact first to ensure cached table sheets are never mutated.
	compact, err := service.GetFileDiff(t.Context(), repo, "items.csv", DiffOptions{
		TableDiffOptions: TableDiffOptions{ChangedOnly: true},
	})
	if err != nil {
		t.Fatalf("compact GetFileDiff: %v", err)
	}
	full, err := service.GetFileDiff(t.Context(), repo, "items.csv", DiffOptions{})
	if err != nil {
		t.Fatalf("full GetFileDiff: %v", err)
	}
	if compact.Table == nil || full.Table == nil || len(compact.Table.Sheets) != 1 || len(full.Table.Sheets) != 1 {
		t.Fatalf("unexpected table diff structure: compact=%#v full=%#v", compact.Table, full.Table)
	}

	cs, fs := compact.Table.Sheets[0], full.Table.Sheets[0]
	if len(fs.Rows) != 201 {
		t.Fatalf("full rows = %d, want 201", len(fs.Rows))
	}
	if len(cs.Rows) != 5 {
		t.Fatalf("compact rows = %d, want 5: %#v", len(cs.Rows), cs.Rows)
	}
	for _, row := range cs.Rows {
		if row.Status == "=" && !row.Moved {
			t.Fatalf("unchanged unmoved row leaked into ChangedOnly result: %#v", row)
		}
	}
	if cs.Added != 1 || cs.Removed != 1 || cs.Modified != 2 || cs.Moved != 2 {
		t.Fatalf("unexpected compact counts: +%d -%d ~%d moved=%d", cs.Added, cs.Removed, cs.Modified, cs.Moved)
	}
	if cs.Added != fs.Added || cs.Removed != fs.Removed || cs.Modified != fs.Modified || cs.Moved != fs.Moved ||
		cs.Status != fs.Status || cs.KeyColumn != fs.KeyColumn ||
		cs.HeaderMode != fs.HeaderMode || cs.HeaderNameRow != fs.HeaderNameRow ||
		cs.SkippedBlankRows != fs.SkippedBlankRows ||
		!reflect.DeepEqual(cs.Columns, fs.Columns) ||
		!reflect.DeepEqual(cs.AddedColumns, fs.AddedColumns) ||
		!reflect.DeepEqual(cs.RemovedColumns, fs.RemovedColumns) {
		t.Fatalf("sheet metadata mismatch:\ncompact=%#v\nfull=%#v", cs, fs)
	}

	// Verify identical sheet (both pointer-identical fast path and separate-slice compare).
	sheets, err := readTable(t.Context(), []byte(oldCSV.String()), "items.csv")
	if err != nil {
		t.Fatalf("readTable: %v", err)
	}
	fastFull, err := compareTables(t.Context(), sheets, sheets, TableDiffOptions{})
	if err != nil {
		t.Fatalf("compareTables identical full: %v", err)
	}
	fastCompact, err := compareTables(t.Context(), sheets, sheets, TableDiffOptions{ChangedOnly: true})
	if err != nil {
		t.Fatalf("compareTables identical compact: %v", err)
	}
	if len(fastCompact) != 1 || fastCompact[0].Status != "=" || len(fastCompact[0].Rows) != 0 {
		t.Fatalf("identical fast path compact = %#v", fastCompact)
	}
	if fastCompact[0].KeyColumn != fastFull[0].KeyColumn ||
		fastCompact[0].HeaderMode != fastFull[0].HeaderMode ||
		fastCompact[0].HeaderNameRow != fastFull[0].HeaderNameRow ||
		fastCompact[0].SkippedBlankRows != fastFull[0].SkippedBlankRows ||
		!reflect.DeepEqual(fastCompact[0].Columns, fastFull[0].Columns) {
		t.Fatalf("identical fast path metadata mismatch: compact=%#v full=%#v", fastCompact[0], fastFull[0])
	}

	sheetsCopy, err := readTable(t.Context(), []byte(oldCSV.String()), "items.csv")
	if err != nil {
		t.Fatalf("readTable copy: %v", err)
	}
	slowCompact, err := compareTables(t.Context(), sheets, sheetsCopy, TableDiffOptions{ChangedOnly: true})
	if err != nil {
		t.Fatalf("compareTables equal-content compact: %v", err)
	}
	if len(slowCompact) != 1 || slowCompact[0].Status != "=" || len(slowCompact[0].Rows) != 0 {
		t.Fatalf("identical slow path compact = %#v", slowCompact)
	}
}

func TestOmitFullDocument(t *testing.T) {
	t.Parallel()
	repo, git, service := testRepo(t, nil)

	oldGo := strings.Join([]string{
		"package sample",
		"",
		"func Compute(x int) int {",
		"\ta := x + 1",
		"\tb := a + 2",
		"\tc := b + 3",
		"\td := c + 4",
		"\tbase := d + 1",
		"\treturn base * 2",
		"}",
		"",
	}, "\n")
	newGo := strings.Join([]string{
		"package sample",
		"",
		"func Compute(x int) int {",
		"\ta := x + 1",
		"\tb := a + 2",
		"\tc := b + 3",
		"\td := c + 4",
		"\tbase := d + 10",
		"\treturn base * 3",
		"}",
		"",
	}, "\n")

	oldJSON := "{\n  \"name\": \"grove\",\n  \"version\": 1,\n  \"enabled\": true\n}\n"
	newJSON := "{\n  \"name\": \"grove\",\n  \"version\": 2,\n  \"enabled\": false\n}\n"

	// Large Go file (>= 500 lines) to exercise PublishPreview path as well.
	var bigOld, bigNew strings.Builder
	bigOld.WriteString("package sample\n\nfunc Big() int {\n\tsum := 0\n")
	bigNew.WriteString("package sample\n\nfunc Big() int {\n\tsum := 1\n")
	for i := range 520 {
		fmt.Fprintf(&bigOld, "\tsum += %d\n", i)
		fmt.Fprintf(&bigNew, "\tsum += %d\n", i)
	}
	bigOld.WriteString("\treturn sum\n}\n")
	bigNew.WriteString("\treturn sum\n}\n")

	writeFile(t, repo, "sample.go", oldGo)
	writeFile(t, repo, "config.json", oldJSON)
	writeFile(t, repo, "big.go", bigOld.String())
	git("add", "sample.go", "config.json", "big.go")
	git("commit", "-m", "initial files")

	writeFile(t, repo, "sample.go", newGo)
	writeFile(t, repo, "config.json", newJSON)
	writeFile(t, repo, "big.go", bigNew.String())

	fullGo, err := service.GetFileDiff(t.Context(), repo, "sample.go", DiffOptions{Highlight: true})
	if err != nil {
		t.Fatalf("full Go diff: %v", err)
	}
	compactGo, err := service.GetFileDiff(t.Context(), repo, "sample.go", DiffOptions{
		Highlight:        true,
		OmitFullDocument: true,
	})
	if err != nil {
		t.Fatalf("compact Go diff: %v", err)
	}

	if compactGo.Raw != "" || compactGo.OldLines != nil || compactGo.NewLines != nil ||
		compactGo.OldTokens != nil || compactGo.NewTokens != nil {
		t.Fatalf("OmitFullDocument did not clear full-document fields: raw=%d oldLines=%d newLines=%d oldTok=%d newTok=%d",
			len(compactGo.Raw), len(compactGo.OldLines), len(compactGo.NewLines), len(compactGo.OldTokens), len(compactGo.NewTokens))
	}
	if fullGo.Raw == "" || len(fullGo.OldLines) == 0 || len(fullGo.NewLines) == 0 ||
		len(fullGo.OldTokens) == 0 || len(fullGo.NewTokens) == 0 {
		t.Fatalf("baseline full Go diff missing expected document fields")
	}
	if compactGo.FileBytes != fullGo.FileBytes || compactGo.TotalLines != fullGo.TotalLines || compactGo.FileBytes == 0 {
		t.Fatalf("file metrics mismatch: compact=(%d,%d) full=(%d,%d)",
			compactGo.FileBytes, compactGo.TotalLines, fullGo.FileBytes, fullGo.TotalLines)
	}
	if !reflect.DeepEqual(compactGo.Hunks, fullGo.Hunks) {
		t.Fatalf("hunks differ between OmitFullDocument and full")
	}
	if len(compactGo.Hunks) == 0 {
		t.Fatalf("expected non-empty hunks")
	}
	if fullGo.Structure != nil && fullGo.Structure.Mode == "structural" && compactGo.Hunks[0].Scope == "" {
		t.Fatalf("expected hunk with AST scope in structural mode, got %#v", compactGo.Hunks[0])
	}
	hasTokens, hasWordDiff := false, false
	for _, line := range compactGo.Hunks[0].Lines {
		if len(line.Tokens) > 0 {
			hasTokens = true
		}
		for _, tok := range line.Tokens {
			if tok.Changed {
				hasWordDiff = true
			}
		}
	}
	if !hasTokens || !hasWordDiff {
		t.Fatalf("expected syntax tokens (%v) and word diff (%v) on hunk lines", hasTokens, hasWordDiff)
	}
	if compactGo.Structure == nil || !reflect.DeepEqual(compactGo.Structure, fullGo.Structure) {
		t.Fatalf("structure mismatch: compact=%#v full=%#v", compactGo.Structure, fullGo.Structure)
	}

	// JSON file preserves SemanticData while clearing full-document fields.
	fullJSON, err := service.GetFileDiff(t.Context(), repo, "config.json", DiffOptions{Highlight: true})
	if err != nil {
		t.Fatalf("full JSON diff: %v", err)
	}
	compactJSON, err := service.GetFileDiff(t.Context(), repo, "config.json", DiffOptions{
		Highlight:        true,
		OmitFullDocument: true,
	})
	if err != nil {
		t.Fatalf("compact JSON diff: %v", err)
	}
	if compactJSON.Raw != "" || compactJSON.OldLines != nil || compactJSON.NewLines != nil ||
		compactJSON.OldTokens != nil || compactJSON.NewTokens != nil {
		t.Fatalf("JSON OmitFullDocument did not clear full-document fields")
	}
	if compactJSON.SemanticData == nil || !reflect.DeepEqual(compactJSON.SemanticData, fullJSON.SemanticData) {
		t.Fatalf("SemanticData mismatch: compact=%#v full=%#v", compactJSON.SemanticData, fullJSON.SemanticData)
	}

	// Large file PublishPreview also respects OmitFullDocument.
	var previews []model.FileDiff
	bigCompact, err := service.GetFileDiff(t.Context(), repo, "big.go", DiffOptions{
		Highlight:        true,
		OmitFullDocument: true,
		PublishPreview: func(preview model.FileDiff) {
			previews = append(previews, preview)
		},
	})
	if err != nil {
		t.Fatalf("big compact diff: %v", err)
	}
	if len(previews) == 0 {
		t.Fatalf("expected PublishPreview to be invoked for >500-line file")
	}
	for i, p := range previews {
		if p.Raw != "" || p.OldLines != nil || p.NewLines != nil || p.OldTokens != nil || p.NewTokens != nil {
			t.Fatalf("preview %d leaked full-document fields: raw=%d", i, len(p.Raw))
		}
		if len(p.Hunks) == 0 {
			t.Fatalf("preview %d missing hunks", i)
		}
	}
	if bigCompact.Raw != "" || bigCompact.OldLines != nil || bigCompact.NewLines != nil {
		t.Fatalf("final big compact diff leaked full-document fields")
	}
}

func makePatternPNG(t *testing.T, w, h int, transparent bool, mutateRect *image.Rectangle) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Deterministic high-entropy pattern so PNG size is large and downscaling shrinks it.
	var state uint32 = 0x9e3779b9
	for y := range h {
		for x := range w {
			state = state*1664525 + 1013904223
			r := uint8((x*3 + y*5 + int(state>>24)) & 0xff)
			g := uint8((x*7 + y*2 + int(state>>16)) & 0xff)
			b := uint8((x*11 + y*13 + int(state>>8)) & 0xff)
			a := uint8(0xff)
			if transparent && (x+y)%3 == 0 {
				a = uint8((x + y) & 0x7f)
			}
			if mutateRect != nil && image.Pt(x, y).In(*mutateRect) {
				r ^= 0xff
				g ^= 0xff
				b ^= 0xff
			}
			img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: a})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func writeBytes(t *testing.T, repo, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMaxImageDim(t *testing.T) {
	t.Parallel()
	repo, git, service := testRepo(t, nil)

	patchRect := image.Rect(100, 100, 200, 200)
	opaqueOld := makePatternPNG(t, 2000, 1000, false, nil)
	opaqueNew := makePatternPNG(t, 2000, 1000, false, &patchRect)
	transparentNew := makePatternPNG(t, 1600, 1200, true, nil)
	smallNew := makePatternPNG(t, 200, 200, false, nil)
	svgNew := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="2000" height="1000"><rect width="2000" height="1000" fill="red"/></svg>`)

	writeBytes(t, repo, "opaque.png", opaqueOld)
	git("add", "opaque.png")
	git("commit", "-m", "initial opaque image")

	writeBytes(t, repo, "opaque.png", opaqueNew)
	writeBytes(t, repo, "transparent.png", transparentNew)
	writeBytes(t, repo, "small.png", smallNew)
	writeBytes(t, repo, "vector.svg", svgNew)

	// 1. Large opaque 2000x1000 PNG with SkipPixelDiff: true.
	opaqueCompact, err := service.GetFileDiff(t.Context(), repo, "opaque.png", DiffOptions{
		SkipPixelDiff: true,
		MaxImageDim:   512,
	})
	if err != nil {
		t.Fatalf("opaque compact diff: %v", err)
	}
	if opaqueCompact.Image == nil || opaqueCompact.Image.Old == nil || opaqueCompact.Image.New == nil {
		t.Fatalf("missing image sides: %#v", opaqueCompact.Image)
	}
	for _, tc := range []struct {
		label string
		side  *model.ImageSide
		orig  []byte
	}{
		{"old", opaqueCompact.Image.Old, opaqueOld},
		{"new", opaqueCompact.Image.New, opaqueNew},
	} {
		if len(tc.side.Data) >= len(tc.orig)/2 {
			t.Fatalf("%s opaque data not significantly smaller: got %d vs orig %d", tc.label, len(tc.side.Data), len(tc.orig))
		}
		cfg, fmtName, err := image.DecodeConfig(bytes.NewReader(tc.side.Data))
		if err != nil {
			t.Fatalf("%s decode downscaled opaque: %v", tc.label, err)
		}
		if fmtName != "jpeg" {
			t.Fatalf("%s opaque downscaled format = %q, want jpeg", tc.label, fmtName)
		}
		if cfg.Width != 512 || cfg.Height != 256 {
			t.Fatalf("%s opaque downscaled dims = %dx%d, want 512x256", tc.label, cfg.Width, cfg.Height)
		}
		if tc.side.Width != 2000 || tc.side.Height != 1000 || tc.side.ByteSize != int64(len(tc.orig)) || tc.side.Format != "png" {
			t.Fatalf("%s opaque metadata mutated: %dx%d size=%d format=%q",
				tc.label, tc.side.Width, tc.side.Height, tc.side.ByteSize, tc.side.Format)
		}
	}

	// 2. Large transparent 1600x1200 PNG stays PNG with transparency and original metadata.
	transCompact, err := service.GetFileDiff(t.Context(), repo, "transparent.png", DiffOptions{
		SkipPixelDiff: true,
		MaxImageDim:   512,
	})
	if err != nil {
		t.Fatalf("transparent compact diff: %v", err)
	}
	ts := transCompact.Image.New
	if len(ts.Data) >= len(transparentNew) {
		t.Fatalf("transparent data not smaller: got %d vs orig %d", len(ts.Data), len(transparentNew))
	}
	decodedTrans, fmtName, err := image.Decode(bytes.NewReader(ts.Data))
	if err != nil {
		t.Fatalf("decode downscaled transparent: %v", err)
	}
	if fmtName != "png" {
		t.Fatalf("transparent downscaled format = %q, want png", fmtName)
	}
	tb := decodedTrans.Bounds()
	if tb.Dx() != 512 || tb.Dy() != 384 {
		t.Fatalf("transparent downscaled dims = %dx%d, want 512x384", tb.Dx(), tb.Dy())
	}
	foundTransparent := false
	for y := tb.Min.Y; y < tb.Max.Y && !foundTransparent; y++ {
		for x := tb.Min.X; x < tb.Max.X; x++ {
			if _, _, _, a := decodedTrans.At(x, y).RGBA(); a < 0xffff {
				foundTransparent = true
				break
			}
		}
	}
	if !foundTransparent {
		t.Fatalf("downscaled transparent PNG lost transparency")
	}
	if ts.Width != 1600 || ts.Height != 1200 || ts.ByteSize != int64(len(transparentNew)) || ts.Format != "png" {
		t.Fatalf("transparent metadata mutated: %dx%d size=%d format=%q", ts.Width, ts.Height, ts.ByteSize, ts.Format)
	}

	// 3. Small 200x200 PNG with MaxImageDim: 512 stays untouched.
	smallCompact, err := service.GetFileDiff(t.Context(), repo, "small.png", DiffOptions{
		SkipPixelDiff: true,
		MaxImageDim:   512,
	})
	if err != nil {
		t.Fatalf("small image diff: %v", err)
	}
	if !bytes.Equal(smallCompact.Image.New.Data, smallNew) {
		t.Fatalf("small image bytes were modified")
	}

	// 4. SVG with MaxImageDim: 512 stays untouched.
	svgCompact, err := service.GetFileDiff(t.Context(), repo, "vector.svg", DiffOptions{
		SkipPixelDiff: true,
		MaxImageDim:   512,
	})
	if err != nil {
		t.Fatalf("svg image diff: %v", err)
	}
	if !bytes.Equal(svgCompact.Image.New.Data, svgNew) {
		t.Fatalf("svg bytes were modified")
	}

	// 5. SkipPixelDiff: false with MaxImageDim: 512 and PublishPreview:
	// Pixel metrics must match full-res comparePixels, preview receives downscaled sides,
	// and DiffPNG is downscaled PNG <= 512.
	fullPixel, err := service.GetFileDiff(t.Context(), repo, "opaque.png", DiffOptions{})
	if err != nil {
		t.Fatalf("full pixel diff: %v", err)
	}
	var imgPreviews []model.FileDiff
	compactPixel, err := service.GetFileDiff(t.Context(), repo, "opaque.png", DiffOptions{
		MaxImageDim: 512,
		PublishPreview: func(preview model.FileDiff) {
			imgPreviews = append(imgPreviews, preview)
		},
	})
	if err != nil {
		t.Fatalf("compact pixel diff: %v", err)
	}
	if len(imgPreviews) != 1 {
		t.Fatalf("expected 1 image preview, got %d", len(imgPreviews))
	}
	prevImg := imgPreviews[0].Image
	if len(prevImg.DiffPNG) != 0 {
		t.Fatalf("preview unexpectedly included DiffPNG")
	}
	if len(prevImg.Old.Data) >= len(opaqueOld) || len(prevImg.New.Data) >= len(opaqueNew) {
		t.Fatalf("preview did not downscale Old/New images: old=%d/%d new=%d/%d",
			len(prevImg.Old.Data), len(opaqueOld), len(prevImg.New.Data), len(opaqueNew))
	}
	if prevImg.Old.Width != 2000 || prevImg.New.Width != 2000 {
		t.Fatalf("preview metadata mutated: old=%dx%d new=%dx%d",
			prevImg.Old.Width, prevImg.Old.Height, prevImg.New.Width, prevImg.New.Height)
	}

	cp, fp := compactPixel.Image, fullPixel.Image
	if cp.ChangedPixels != 100*100 || cp.TotalPixels != 2000*1000 ||
		cp.ChangedPixels != fp.ChangedPixels || cp.TotalPixels != fp.TotalPixels || cp.ChangedPercent != fp.ChangedPercent {
		t.Fatalf("pixel metrics mismatch: compact=(%d/%d %.4f%%) full=(%d/%d %.4f%%)",
			cp.ChangedPixels, cp.TotalPixels, cp.ChangedPercent,
			fp.ChangedPixels, fp.TotalPixels, fp.ChangedPercent)
	}
	diffImg, err := png.Decode(bytes.NewReader(cp.DiffPNG))
	if err != nil {
		t.Fatalf("decode downscaled DiffPNG as PNG: %v", err)
	}
	db := diffImg.Bounds()
	if db.Dx() != 512 || db.Dy() != 256 {
		t.Fatalf("downscaled DiffPNG dims = %dx%d, want 512x256", db.Dx(), db.Dy())
	}
	if len(cp.DiffPNG) >= len(fp.DiffPNG) {
		t.Fatalf("downscaled DiffPNG not smaller than full: %d vs %d", len(cp.DiffPNG), len(fp.DiffPNG))
	}
	if cp.Old.Width != 2000 || cp.Old.Height != 1000 || cp.Old.ByteSize != int64(len(opaqueOld)) ||
		cp.New.Width != 2000 || cp.New.Height != 1000 || cp.New.ByteSize != int64(len(opaqueNew)) {
		t.Fatalf("final pixel-diff image metadata mutated")
	}
}

func withJPEGOrientation(data []byte, order binary.ByteOrder, orientation uint16) []byte {
	var tiff [26]byte // TIFF header, one IFD entry, no next IFD.
	if order == binary.LittleEndian {
		copy(tiff[:], "II")
	} else {
		copy(tiff[:], "MM")
	}
	order.PutUint16(tiff[2:], 42)
	order.PutUint32(tiff[4:], 8)
	order.PutUint16(tiff[8:], 1)
	order.PutUint16(tiff[10:], 0x0112)
	order.PutUint16(tiff[12:], 3)
	order.PutUint32(tiff[14:], 1)
	order.PutUint16(tiff[18:], orientation)
	out := append([]byte{}, data[:2]...)
	out = append(out, 0xff, 0xe1, 0, 2+6+byte(len(tiff)))
	out = append(out, "Exif\x00\x00"...)
	out = append(out, tiff[:]...)
	return append(out, data[2:]...)
}

func TestJPEGExifOrientation(t *testing.T) {
	header := withJPEGOrientation([]byte{0xff, 0xd8}, binary.BigEndian, 8)
	// Fill bytes, standalone markers and a non-EXIF APP1 before the EXIF segment.
	prefix := []byte{0xff, 0xd8, 0xff, 0xff, 0x01, 0xff, 0xd0, 0xff, 0xd7, 0xff, 0xe1, 0, 3, 0}
	if got := jpegExifOrientation(append(prefix, header[2:]...)); got != 8 {
		t.Fatalf("orientation after other markers = %d, want 8", got)
	}
	for n := range len(header) {
		if got := jpegExifOrientation(header[:n]); got != 0 {
			t.Errorf("truncated at byte %d: got orientation %d", n, got)
		}
	}
	for _, tc := range []struct {
		name   string
		offset int
		value  byte
	}{
		{"byte order", 0, 'X'}, {"magic", 3, 43}, {"IFD offset", 4, 0xff},
		{"truncated IFD", 9, 2}, {"tag", 11, 0}, {"type", 13, 4},
		{"empty value", 17, 0}, {"out of range", 19, 9},
	} {
		bad := bytes.Clone(header)
		tiff := bad[12:] // SOI, APP1 marker and length, EXIF signature.
		tiff[tc.offset] = tc.value
		if got := jpegExifOrientation(bad); got != 0 {
			t.Errorf("invalid %s: got orientation %d", tc.name, got)
		}
	}
}

func TestOrientNRGBA(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for i := range 6 {
		img.SetNRGBA(i%3, i/3, color.NRGBA{R: 'a' + byte(i), A: 255})
	}
	for i, want := range []string{"abcdef", "cbafed", "fedcba", "defabc", "adbecf", "daebfc", "fcebda", "cfbead"} {
		orientation := i + 1
		got := orientNRGBA(img, orientation)
		w, h := 3, 2
		if orientation >= 5 {
			w, h = h, w
		}
		if got.Bounds() != image.Rect(0, 0, w, h) {
			t.Fatalf("orientation %d: bounds = %v, want %dx%d", orientation, got.Bounds(), w, h)
		}
		for j := range want {
			if c := got.NRGBAAt(j%w, j/w).R; c != want[j] {
				t.Errorf("orientation %d, pixel %d: got %c, want %c", orientation, j, c, want[j])
			}
		}
	}
}

func TestMaxImageDimJPEGOrientation(t *testing.T) {
	t.Parallel()
	repo, git, service := testRepo(t, nil)
	colors := color.Palette{color.RGBA{R: 255, A: 255}, color.RGBA{G: 255, A: 255}, color.RGBA{B: 255, A: 255}, color.White}
	img := image.NewRGBA(image.Rect(0, 0, 2000, 1000))
	for i, c := range colors {
		x, y := i%2*1000, i/2*500
		draw.Draw(img, image.Rect(x, y, x+1000, y+500), image.NewUniform(c), image.Point{}, draw.Src)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	// Only the orientation changes, so the stored pixels must still compare equal.
	mirrored := withJPEGOrientation(buf.Bytes(), binary.LittleEndian, 2)
	portrait := withJPEGOrientation(buf.Bytes(), binary.BigEndian, 6)
	writeBytes(t, repo, "photo.jpg", mirrored)
	git("add", "photo.jpg")
	writeBytes(t, repo, "photo.jpg", portrait)

	full, err := service.GetFileDiff(t.Context(), repo, "photo.jpg", DiffOptions{MaxImageDim: 2000, SkipPixelDiff: true})
	if err != nil {
		t.Fatal(err)
	}
	if full.Image == nil || full.Image.Old == nil || full.Image.New == nil ||
		!bytes.Equal(full.Image.Old.Data, mirrored) || !bytes.Equal(full.Image.New.Data, portrait) {
		t.Fatal("in-bounds JPEGs must retain their original bytes and EXIF")
	}
	ComputePixelDiff(t.Context(), full.Image)
	compact, err := service.GetFileDiff(t.Context(), repo, "photo.jpg", DiffOptions{MaxImageDim: 1280, SkipPixelDiff: false})
	if err != nil {
		t.Fatal(err)
	}
	if compact.Image == nil || compact.Image.Old == nil || compact.Image.New == nil {
		t.Fatal("missing JPEG previews")
	}
	for _, d := range []*model.ImageDiff{full.Image, compact.Image} {
		if d.TotalPixels != 2000*1000 || d.ChangedPixels != 0 || d.ChangedPercent != 0 {
			t.Fatalf("orientation-only change affected stored pixels: %d/%d (%.2f%%)", d.ChangedPixels, d.TotalPixels, d.ChangedPercent)
		}
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(compact.Image.DiffPNG))
	if err != nil || cfg.Width != 1280 || cfg.Height != 640 {
		t.Fatalf("DiffPNG must retain stored axes, got %dx%d, err=%v", cfg.Width, cfg.Height, err)
	}
	for _, tc := range []struct {
		side    *model.ImageSide
		w, h    int
		corners [4]int
	}{
		{compact.Image.Old, 1280, 640, [4]int{1, 0, 3, 2}},
		{compact.Image.New, 640, 1280, [4]int{2, 0, 3, 1}},
	} {
		if tc.side.Width != 2000 || tc.side.Height != 1000 {
			t.Fatalf("stored dimensions changed to %dx%d", tc.side.Width, tc.side.Height)
		}
		preview, _, err := image.Decode(bytes.NewReader(tc.side.Data))
		if err != nil {
			t.Fatal(err)
		}
		if preview.Bounds() != image.Rect(0, 0, tc.w, tc.h) {
			t.Fatalf("preview bounds = %v, want %dx%d", preview.Bounds(), tc.w, tc.h)
		}
		for i, want := range tc.corners {
			c := preview.At(i%2*(tc.w-1), i/2*(tc.h-1))
			if colors.Index(c) != want {
				t.Errorf("%dx%d corner %d = %v, want %v", tc.w, tc.h, i, c, colors[want])
			}
		}
	}
}

func TestMaxImageDimGIFSubframe(t *testing.T) {
	t.Parallel()
	repo, _, service := testRepo(t, nil)
	red := color.RGBA{R: 255, A: 255}
	first := image.NewPaletted(image.Rect(200, 100, 210, 110), color.Palette{red})
	second := image.NewPaletted(image.Rect(0, 0, 2000, 1000), palette.Plan9)
	for i := range second.Pix {
		second.Pix[i] = byte(i)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{
		Image: []*image.Paletted{first, second}, Delay: []int{1, 1},
		Config: image.Config{Width: 2000, Height: 1000},
	}); err != nil {
		t.Fatal(err)
	}
	writeBytes(t, repo, "frames.gif", buf.Bytes())
	got, err := service.GetFileDiff(t.Context(), repo, "frames.gif", DiffOptions{MaxImageDim: 1280, SkipPixelDiff: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Image == nil || got.Image.New == nil {
		t.Fatal("missing GIF preview")
	}
	data := got.Image.New.Data
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 1280 || cfg.Height != 640 {
		t.Fatalf("preview header = %dx%d, want 1280x640, err=%v", cfg.Width, cfg.Height, err)
	}
	preview, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if preview.Bounds() != image.Rect(0, 0, 1280, 640) || len(data) >= buf.Len() {
		t.Fatalf("preview bounds = %v, bytes = %d, original = %d", preview.Bounds(), len(data), buf.Len())
	}
	// The frame center (205, 105) scales to (131, 67) on a transparent screen.
	if c := preview.At(131, 67); color.RGBAModel.Convert(c) != red {
		t.Fatalf("scaled frame center = %v, want red", c)
	}
	if _, _, _, a := preview.At(0, 0).RGBA(); a != 0 {
		t.Fatal("outside of the scaled frame should be transparent")
	}
}

// makeOversizedPNG has a valid header but fails zlib initialization before raster allocation.
func makeOversizedPNG(t *testing.T, w, h uint32) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	writeChunk := func(typ string, payload []byte) {
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(payload)))
		buf.Write(lenBuf[:])
		buf.WriteString(typ)
		buf.Write(payload)
		crc := crc32.NewIEEE()
		crc.Write([]byte(typ))
		crc.Write(payload)
		var crcBuf [4]byte
		binary.BigEndian.PutUint32(crcBuf[:], crc.Sum32())
		buf.Write(crcBuf[:])
	}
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // truecolor RGB
	writeChunk("IHDR", ihdr[:])
	writeChunk("IDAT", []byte("not zlib"))
	writeChunk("IEND", nil)
	return buf.Bytes()
}

func TestMaxImageDimOversizedGuard(t *testing.T) {
	t.Parallel()
	repo, git, service := testRepo(t, nil)

	bombPNG := makeOversizedPNG(t, 8192, 8192)
	if len(bombPNG) >= 1024 {
		t.Fatalf("expected tiny bomb PNG, got %d bytes", len(bombPNG))
	}
	smallOld := makePatternPNG(t, 200, 200, false, nil)

	// Direct downscaleImage check on 16384x16384 with oversized maxDim: rejects before image.Decode.
	hugePNG := makeOversizedPNG(t, 16384, 16384)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(hugePNG))
	if err != nil || cfg.Width != 16384 || cfg.Height != 16384 {
		t.Fatalf("oversized PNG header = %dx%d, err=%v", cfg.Width, cfg.Height, err)
	}
	if _, _, err := image.Decode(bytes.NewReader(hugePNG)); err == nil {
		t.Fatal("oversized PNG with corrupt IDAT unexpectedly decoded")
	}
	out, overBudget := downscaleImage(t.Context(), hugePNG, "png", 8192, false)
	if !overBudget || out != nil {
		t.Fatalf("downscaleImage(16384x16384) = (len=%d, overBudget=%v), want (nil, true)", len(out), overBudget)
	}

	// Single-sided added oversized image with SkipPixelDiff: true, MaxImageDim: 1280.
	writeBytes(t, repo, "added-bomb.png", bombPNG)
	added, err := service.GetFileDiff(t.Context(), repo, "added-bomb.png", DiffOptions{
		SkipPixelDiff: true,
		MaxImageDim:   1280,
	})
	if err != nil {
		t.Fatalf("added-bomb GetFileDiff: %v", err)
	}
	if added.Image == nil || !added.Image.TooLarge {
		t.Fatalf("expected TooLarge=true for added 8192x8192 PNG, got %#v", added.Image)
	}
	if added.Image.Old != nil || added.Image.New == nil {
		t.Fatalf("unexpected sides for added image: old=%v new=%v", added.Image.Old, added.Image.New)
	}
	if added.Image.New.Data != nil || len(added.Image.DiffPNG) != 0 {
		t.Fatalf("expected cleared image bytes for over-budget image, got new=%d diff=%d",
			len(added.Image.New.Data), len(added.Image.DiffPNG))
	}
	if added.Image.New.Width != 8192 || added.Image.New.Height != 8192 ||
		added.Image.New.ByteSize != int64(len(bombPNG)) || added.Image.New.Format != "png" {
		t.Fatalf("over-budget metadata lost: %#v", added.Image.New)
	}

	// Two-sided modified image where new side is oversized: must mark TooLarge, clear both sides,
	// and skip PublishPreview + comparePixels.
	writeBytes(t, repo, "modified-bomb.png", smallOld)
	git("add", "modified-bomb.png")
	git("commit", "-m", "small base image")
	writeBytes(t, repo, "modified-bomb.png", bombPNG)

	previewCalls := 0
	modified, err := service.GetFileDiff(t.Context(), repo, "modified-bomb.png", DiffOptions{
		MaxImageDim: 1280,
		PublishPreview: func(model.FileDiff) {
			previewCalls++
		},
	})
	if err != nil {
		t.Fatalf("modified-bomb GetFileDiff: %v", err)
	}
	if previewCalls != 0 {
		t.Fatalf("PublishPreview called %d times on over-budget image", previewCalls)
	}
	if modified.Image == nil || !modified.Image.TooLarge {
		t.Fatalf("expected TooLarge=true for modified 8192x8192 PNG, got %#v", modified.Image)
	}
	if modified.Image.Old == nil || modified.Image.New == nil ||
		modified.Image.Old.Data != nil || modified.Image.New.Data != nil || len(modified.Image.DiffPNG) != 0 {
		t.Fatalf("expected both sides and DiffPNG cleared on over-budget diff: %#v", modified.Image)
	}
	if modified.Image.Old.Width != 200 || modified.Image.New.Width != 8192 || modified.Image.New.Height != 8192 {
		t.Fatalf("metadata lost on modified over-budget diff: old=%dx%d new=%dx%d",
			modified.Image.Old.Width, modified.Image.Old.Height, modified.Image.New.Width, modified.Image.New.Height)
	}

	// Cancelled context skips downscaling immediately.
	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	unchanged, overBudget := downscaleImage(cancelledCtx, bombPNG, "png", 1280, false)
	if overBudget || !bytes.Equal(unchanged, bombPNG) {
		t.Fatalf("cancelled downscaleImage did not return original untouched: len=%d overBudget=%v", len(unchanged), overBudget)
	}
	if _, err := service.GetFileDiff(cancelledCtx, repo, "added-bomb.png", DiffOptions{
		SkipPixelDiff: true,
		MaxImageDim:   1280,
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled GetFileDiff err = %v, want context.Canceled", err)
	}
}

func TestMaxImageDimStrictDimensionCap(t *testing.T) {
	t.Parallel()
	repo, _, service := testRepo(t, nil)

	pal := color.Palette{color.RGBA{R: 0x22, G: 0x44, B: 0x88, A: 0xff}}
	palImg := image.NewPaletted(image.Rect(0, 0, 2000, 1000), pal)

	var solidPNGBuf bytes.Buffer
	if err := png.Encode(&solidPNGBuf, palImg); err != nil {
		t.Fatalf("png.Encode indexed: %v", err)
	}
	solidPNG := solidPNGBuf.Bytes()

	var solidGIFBuf bytes.Buffer
	if err := gif.Encode(&solidGIFBuf, palImg, nil); err != nil {
		t.Fatalf("gif.Encode: %v", err)
	}
	solidGIF := solidGIFBuf.Bytes()

	writeBytes(t, repo, "solid.png", solidPNG)
	writeBytes(t, repo, "solid.gif", solidGIF)

	for _, tc := range []struct {
		name   string
		orig   []byte
		format string
	}{
		{"solid.png", solidPNG, "png"},
		{"solid.gif", solidGIF, "gif"},
	} {
		got, err := service.GetFileDiff(t.Context(), repo, tc.name, DiffOptions{
			SkipPixelDiff: true,
			MaxImageDim:   1280,
		})
		if err != nil {
			t.Fatalf("%s GetFileDiff: %v", tc.name, err)
		}
		if got.Image == nil || got.Image.New == nil {
			t.Fatalf("%s missing image side: %#v", tc.name, got.Image)
		}
		side := got.Image.New
		cfg, _, err := image.DecodeConfig(bytes.NewReader(side.Data))
		if err != nil {
			t.Fatalf("%s DecodeConfig resized data: %v", tc.name, err)
		}
		if cfg.Width > 1280 || cfg.Height > 640 || cfg.Width != 1280 || cfg.Height != 640 {
			t.Fatalf("%s resized dims = %dx%d, want 1280x640", tc.name, cfg.Width, cfg.Height)
		}
		if side.Width != 2000 || side.Height != 1000 || side.ByteSize != int64(len(tc.orig)) || side.Format != tc.format {
			t.Fatalf("%s original metadata mutated: %dx%d size=%d format=%q",
				tc.name, side.Width, side.Height, side.ByteSize, side.Format)
		}
	}
}

func TestMaxImageDimDeferredPixelDiffGuard(t *testing.T) {
	t.Parallel()
	repo, git, service := testRepo(t, nil)

	patchRect := image.Rect(10, 10, 30, 30)
	oldImg := makePatternPNG(t, 256, 128, false, nil)
	newImg := makePatternPNG(t, 256, 128, false, &patchRect)

	writeBytes(t, repo, "sample.png", oldImg)
	git("add", "sample.png")
	git("commit", "-m", "base sample")
	writeBytes(t, repo, "sample.png", newImg)

	// Deferred ComputePixelDiff must refuse downscaled preview payloads rather than reporting preview pixel counts.
	skipped, err := service.GetFileDiff(t.Context(), repo, "sample.png", DiffOptions{
		SkipPixelDiff: true,
		MaxImageDim:   64,
	})
	if err != nil {
		t.Fatalf("skipped GetFileDiff: %v", err)
	}
	ComputePixelDiff(t.Context(), skipped.Image)
	if skipped.Image.TotalPixels != 0 || skipped.Image.ChangedPixels != 0 ||
		skipped.Image.ChangedPercent != 0 || len(skipped.Image.DiffPNG) != 0 {
		t.Fatalf("ComputePixelDiff ran on downscaled preview: total=%d changed=%d pct=%v diff=%d",
			skipped.Image.TotalPixels, skipped.Image.ChangedPixels, skipped.Image.ChangedPercent, len(skipped.Image.DiffPNG))
	}

	// Non-deferred diff with MaxImageDim: 64 computes exact full-res metrics and downscales DiffPNG.
	fullMetrics, err := service.GetFileDiff(t.Context(), repo, "sample.png", DiffOptions{
		SkipPixelDiff: false,
		MaxImageDim:   64,
	})
	if err != nil {
		t.Fatalf("fullMetrics GetFileDiff: %v", err)
	}
	if fullMetrics.Image.TotalPixels != 256*128 || fullMetrics.Image.ChangedPixels != 20*20 {
		t.Fatalf("pixel metrics = %d/%d, want %d/%d",
			fullMetrics.Image.ChangedPixels, fullMetrics.Image.TotalPixels, 20*20, 256*128)
	}
	cfg, fmtName, err := image.DecodeConfig(bytes.NewReader(fullMetrics.Image.DiffPNG))
	if err != nil {
		t.Fatalf("decode downscaled DiffPNG: %v", err)
	}
	if fmtName != "png" || cfg.Width != 64 || cfg.Height != 32 {
		t.Fatalf("downscaled DiffPNG = %s %dx%d, want png 64x32", fmtName, cfg.Width, cfg.Height)
	}
}
