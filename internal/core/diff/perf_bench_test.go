package diff

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"grove/internal/config"
	"grove/internal/core/gitexec"
	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

func TestMalformedJSONWithoutPrevalidation(t *testing.T) {
	for _, bad := range []string{
		`{"a": 1,}`,
		`[1,]`,
		`]`,
		`}`,
		`{"a": }`,
		`{"a": 1 "b": 2}`,
		`{"a": tru}`,
	} {
		got := compareData(t.Context(), "json", []byte(`{}`), []byte(bad), true, true, 512<<10)
		if got.Error == "" {
			t.Errorf("invalid JSON %q unexpectedly succeeded: %+v", bad, got)
		}
	}
}

func TestComparePixelsFastPathsAndTransparency(t *testing.T) {
	// Transparent pixels with different hidden RGB must compare equal.
	makeNRGBA := func(w, h int, fn func(x, y int) color.NRGBA) []byte {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				img.SetNRGBA(x, y, fn(x, y))
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	a := makeNRGBA(8, 8, func(x, y int) color.NRGBA {
		if x == 0 && y == 0 {
			return color.NRGBA{R: 10, G: 20, B: 30, A: 0}
		}
		return color.NRGBA{R: 40, G: 80, B: 120, A: 200}
	})
	b := makeNRGBA(8, 8, func(x, y int) color.NRGBA {
		if x == 0 && y == 0 {
			return color.NRGBA{R: 200, G: 100, B: 50, A: 0}
		}
		return color.NRGBA{R: 40, G: 80, B: 120, A: 200}
	})
	d := model.ImageDiff{Old: imageSide(a, int64(len(a)), "a.png"), New: imageSide(b, int64(len(b)), "b.png")}
	comparePixels(t.Context(), &d)
	if d.ChangedPixels != 0 || d.TotalPixels != 64 || len(d.DiffPNG) == 0 {
		t.Fatalf("transparent equality failed: %+v", d)
	}

	// Identical bytes fast path.
	same := model.ImageDiff{Old: imageSide(a, int64(len(a)), "a.png"), New: imageSide(a, int64(len(a)), "a.png")}
	comparePixels(t.Context(), &same)
	if same.ChangedPixels != 0 || same.TotalPixels != 64 || len(same.DiffPNG) == 0 {
		t.Fatalf("identical image fast path failed: %+v", same)
	}

	// Cancelled context aborts cleanly.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cancelled := model.ImageDiff{Old: imageSide(a, int64(len(a)), "a.png"), New: imageSide(b, int64(len(b)), "b.png")}
	comparePixels(ctx, &cancelled)
	if len(cancelled.DiffPNG) != 0 {
		t.Fatalf("cancelled comparePixels produced output")
	}
}

func TestXLSXPairSharingAndGuards(t *testing.T) {
	parts := map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="rel"><sheets><sheet name="Same" sheetId="1" r:id="r1"/><sheet name="Changed" sheetId="2" r:id="r2"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="r1" Target="worksheets/s1.xml"/><Relationship Id="r2" Target="worksheets/s2.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<sst uniqueCount="3"><si><t>id</t><rPh sb="0" eb="2"><t>ignored</t></rPh></si><si><r><rPr><b/></rPr><t>name</t></r></si><si><t>hero</t></si></sst>`,
		"xl/worksheets/s1.xml":       `<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row><row r="2"><c r="A2"><v>1</v></c><c r="B2" t="s"><v>2</v></c></row></sheetData></worksheet>`,
		"xl/worksheets/s2.xml":       `<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c></row><row r="2"><c r="A2"><v>10</v></c></row></sheetData></worksheet>`,
	}
	oldBytes := workbookBytes(t, parts)
	parts["xl/worksheets/s2.xml"] = strings.Replace(parts["xl/worksheets/s2.xml"], "<v>10</v>", "<v>20</v>", 1)
	newBytes := workbookBytes(t, parts)

	oldSheets, newSheets, err := readXLSXPair(t.Context(), oldBytes, newBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(oldSheets) != 2 || len(newSheets) != 2 {
		t.Fatalf("sheets = %d / %d", len(oldSheets), len(newSheets))
	}
	if oldSheets[0].rows[0].values[0] != "id" || oldSheets[0].rows[0].values[1] != "name" {
		t.Fatalf("shared strings phonetic/rich-text parse failed: %+v", oldSheets[0].rows[0].values)
	}
	if &oldSheets[0].rows[0] != &newSheets[0].rows[0] {
		t.Fatalf("unchanged worksheet was not shared between old and new")
	}
	if newSheets[1].rows[1].values[0] != "20" {
		t.Fatalf("changed worksheet value = %q, want 20", newSheets[1].rows[1].values[0])
	}

	// Differing sharedStrings.xml parses both sides concurrently.
	diffSST := map[string]string{
		"xl/workbook.xml":            parts["xl/workbook.xml"],
		"xl/_rels/workbook.xml.rels": parts["xl/_rels/workbook.xml.rels"],
		"xl/sharedStrings.xml":       `<sst uniqueCount="3"><si><t>id</t></si><si><t>title</t></si><si><t>villager</t></si></sst>`,
		"xl/worksheets/s1.xml":       parts["xl/worksheets/s1.xml"],
		"xl/worksheets/s2.xml":       parts["xl/worksheets/s2.xml"],
	}
	diffOld, diffNew, err := readXLSXPair(t.Context(), oldBytes, workbookBytes(t, diffSST))
	if err != nil || len(diffOld) != 2 || len(diffNew) != 2 || diffNew[0].rows[1].values[1] != "villager" {
		t.Fatalf("differing sharedStrings pair failed: err=%v new=%+v", err, diffNew)
	}

	// Invalid shared string indices must error.
	for _, badCell := range []string{`<c r="A2" t="s"><v>-1</v></c>`, `<c r="A2" t="s"/>`, `<c r="A2" t="s"><v>abc</v></c>`, `<c r="A2" t="s"><v>99</v></c>`} {
		badParts := map[string]string{
			"xl/workbook.xml":            parts["xl/workbook.xml"],
			"xl/_rels/workbook.xml.rels": parts["xl/_rels/workbook.xml.rels"],
			"xl/sharedStrings.xml":       parts["xl/sharedStrings.xml"],
			"xl/worksheets/s1.xml":       `<worksheet><sheetData><row r="2">` + badCell + `</row></sheetData></worksheet>`,
			"xl/worksheets/s2.xml":       parts["xl/worksheets/s2.xml"],
		}
		if _, err := readXLSX(t.Context(), workbookBytes(t, badParts)); err == nil {
			t.Errorf("bad shared string cell %s unexpectedly succeeded", badCell)
		}
	}
}

func TestByteLRUAndConcurrentServiceCache(t *testing.T) {
	cache := newByteLRU[string, int](2, 100)
	cache.put("a", 1, 60)
	cache.put("b", 2, 60) // exceeds 100 bytes -> evicts "a"
	if _, ok := cache.get("a"); ok {
		t.Fatal("expected a to be evicted by byte budget")
	}
	if v, ok := cache.get("b"); !ok || v != 2 {
		t.Fatalf("expected b=2, got %d, %v", v, ok)
	}
	cache.put("c", 3, 30)
	cache.put("d", 4, 30) // exceeds maxEntries=2 -> evicts "b"
	if _, ok := cache.get("b"); ok {
		t.Fatal("expected b to be evicted by entry limit")
	}

	// Concurrent GetFileDiff calls under -race with docCache & tableCache.
	repo, git, svc := testRepo(t, nil)
	writeFile(t, repo, "code.go", "package p\nfunc A() int { return 1 }\n")
	writeFile(t, repo, "data.csv", "id,name\nint,string\nID,Name\nall,all\n1,old\n")
	git("add", ".")
	git("commit", "-m", "base")
	writeFile(t, repo, "code.go", "package p\nfunc A() int { return 2 }\n")
	writeFile(t, repo, "data.csv", "id,name\nint,string\nID,Name\nall,all\n1,new\n")

	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			d, err := svc.GetFileDiff(t.Context(), repo, "code.go", DiffOptions{Highlight: true, IgnoreWhitespace: idx%2 == 0})
			if err != nil || len(d.Hunks) != 1 {
				t.Errorf("code diff err=%v hunks=%d", err, len(d.Hunks))
			}
		}(i)
		go func(idx int) {
			defer wg.Done()
			d, err := svc.GetFileDiff(t.Context(), repo, "data.csv", DiffOptions{TableDiffOptions: TableDiffOptions{AlignByRow: idx%2 == 1}})
			if err != nil || d.Table == nil || len(d.Table.Sheets) != 1 {
				t.Errorf("csv diff err=%v table=%+v", err, d.Table)
			}
		}(i)
	}
	wg.Wait()
}

func TestWordDiffMatrixCap(t *testing.T) {
	// Two 1500-char lines with > 300 distinct word segments each (n*m > 65_536) must not OOM or hang.
	var oldB, newB strings.Builder
	for i := range 320 {
		fmt.Fprintf(&oldB, "k%d=%d,", i, i)
		fmt.Fprintf(&newB, "x%d=%d,", i, i+1000)
	}
	d := model.FileDiff{Hunks: []model.DiffHunk{{Lines: []model.DiffLine{
		{Kind: model.DiffDeletion, Text: oldB.String()},
		{Kind: model.DiffAddition, Text: newB.String()},
	}}}}
	ComputeWordDiff(&d)
	if len(d.Hunks[0].Lines[0].Tokens) != 0 {
		t.Fatalf("expected capped word diff to leave tokens untouched, got %d", len(d.Hunks[0].Lines[0].Tokens))
	}
}

func buildLargeGoPair(funcs int) (string, string) {
	var oldB, newB strings.Builder
	oldB.WriteString("package bench\n\nimport \"fmt\"\n\n")
	newB.WriteString("package bench\n\nimport \"fmt\"\n\n")
	for i := range funcs {
		fnOld := fmt.Sprintf("// Compute%d computes a sample metric for item %d.\nfunc Compute%d(x, y int) int {\n\tsum := x + y + %d\n\tif sum > 100 {\n\t\treturn sum * 2\n\t}\n\treturn fmt.Sprintf(\"%%d\", sum)[0] - '0'\n}\n\n", i, i, i, i)
		oldB.WriteString(fnOld)
		if i%50 == 0 {
			fnNew := fmt.Sprintf("// Compute%d computes a revised metric for item %d.\nfunc Compute%d(x, y int) int {\n\tsum := x + y + %d\n\tif sum > 200 {\n\t\treturn sum * 3\n\t}\n\treturn fmt.Sprintf(\"%%d\", sum)[0] - '0'\n}\n\n", i, i, i, i+1)
			newB.WriteString(fnNew)
		} else {
			newB.WriteString(fnOld)
		}
	}
	return oldB.String(), newB.String()
}

func buildLargeYAMLPair(entries int) (string, string) {
	var oldB, newB strings.Builder
	oldB.WriteString("version: 2\nitems:\n")
	newB.WriteString("version: 2\nitems:\n")
	for i := range entries {
		blockOld := fmt.Sprintf("  item_%04d:\n    id: %d\n    name: \"Item Number %d\"\n    enabled: true\n    weight: %d.%d\n    tags: [alpha, beta, tier_%d]\n", i, i, i, i%100, i%10, i%5)
		oldB.WriteString(blockOld)
		if i%100 == 0 {
			blockNew := fmt.Sprintf("  item_%04d:\n    id: %d\n    name: \"Item Number %d Revised\"\n    enabled: false\n    weight: %d.%d\n    tags: [alpha, gamma, tier_%d]\n", i, i, i, (i+1)%100, i%10, i%5)
			newB.WriteString(blockNew)
		} else {
			newB.WriteString(blockOld)
		}
	}
	return oldB.String(), newB.String()
}

func buildMovaXLSXPair(b *testing.B, rows, cols int) ([]byte, []byte) {
	b.Helper()
	makeBook := func(mutateRow int) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		writePart := func(name, content string) {
			w, err := zw.Create(name)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := io.WriteString(w, content); err != nil {
				b.Fatal(err)
			}
		}
		writePart("xl/workbook.xml", `<workbook xmlns:r="rel"><sheets><sheet name="Items" sheetId="1" r:id="r1"/><sheet name="Static" sheetId="2" r:id="r2"/></sheets></workbook>`)
		writePart("xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="r1" Target="worksheets/s1.xml"/><Relationship Id="r2" Target="worksheets/s2.xml"/></Relationships>`)
		var sst strings.Builder
		sst.WriteString(fmt.Sprintf(`<sst uniqueCount="%d">`, cols*4+64))
		sharedIndex := map[string]int{}
		intern := func(s string) int {
			if idx, ok := sharedIndex[s]; ok {
				return idx
			}
			idx := len(sharedIndex)
			sharedIndex[s] = idx
			sst.WriteString("<si><t>")
			sst.WriteString(s)
			sst.WriteString("</t></si>")
			return idx
		}
		colRef := func(c int) string {
			return string(rune('A' + c))
		}
		var sheet1 strings.Builder
		sheet1.WriteString(`<worksheet><sheetData>`)
		// Mova 4-row header: scope, type, name, desc
		scopes := make([]string, cols)
		types := make([]string, cols)
		names := make([]string, cols)
		descs := make([]string, cols)
		for c := range cols {
			scopes[c] = "all"
			if c == 0 {
				types[c], names[c], descs[c] = "int", "id", "ID"
			} else if c%2 == 1 {
				types[c], names[c], descs[c] = "string", fmt.Sprintf("col_%d", c), fmt.Sprintf("Desc %d", c)
			} else {
				types[c], names[c], descs[c] = "int", fmt.Sprintf("val_%d", c), fmt.Sprintf("Value %d", c)
			}
		}
		for rIdx, hdr := range [][]string{scopes, types, names, descs} {
			fmt.Fprintf(&sheet1, `<row r="%d">`, rIdx+1)
			for c, val := range hdr {
				fmt.Fprintf(&sheet1, `<c r="%s%d" t="s"><v>%d</v></c>`, colRef(c), rIdx+1, intern(val))
			}
			sheet1.WriteString(`</row>`)
		}
		poolStr := make([]int, 32)
		for i := range poolStr {
			poolStr[i] = intern(fmt.Sprintf("label_%02d", i))
		}
		for r := range rows {
			rowNum := r + 5
			fmt.Fprintf(&sheet1, `<row r="%d">`, rowNum)
			fmt.Fprintf(&sheet1, `<c r="A%d"><v>%d</v></c>`, rowNum, r+1)
			for c := 1; c < cols; c++ {
				if c%2 == 1 {
					idx := poolStr[(r+c)%len(poolStr)]
					if r == mutateRow && c == 1 {
						idx = poolStr[(r+c+1)%len(poolStr)]
					}
					fmt.Fprintf(&sheet1, `<c r="%s%d" t="s"><v>%d</v></c>`, colRef(c), rowNum, idx)
				} else {
					v := r*10 + c
					if r == mutateRow {
						v += 999
					}
					fmt.Fprintf(&sheet1, `<c r="%s%d"><v>%d</v></c>`, colRef(c), rowNum, v)
				}
			}
			sheet1.WriteString(`</row>`)
		}
		sheet1.WriteString(`</sheetData></worksheet>`)

		// Second static sheet (identical between old and new)
		var sheet2 strings.Builder
		sheet2.WriteString(`<worksheet><sheetData>`)
		for r := range rows / 4 {
			rowNum := r + 1
			fmt.Fprintf(&sheet2, `<row r="%d"><c r="A%d"><v>%d</v></c><c r="B%d" t="s"><v>%d</v></c></row>`,
				rowNum, rowNum, r+1, rowNum, poolStr[r%len(poolStr)])
		}
		sheet2.WriteString(`</sheetData></worksheet>`)

		sst.WriteString(`</sst>`)
		writePart("xl/sharedStrings.xml", sst.String())
		writePart("xl/worksheets/s1.xml", sheet1.String())
		writePart("xl/worksheets/s2.xml", sheet2.String())
		if err := zw.Close(); err != nil {
			b.Fatal(err)
		}
		return buf.Bytes()
	}
	return makeBook(-1), makeBook(rows / 2)
}

func BenchmarkDiffLargeGoAndYAML(b *testing.B) {
	ctx := b.Context()
	repo := b.TempDir()
	runner := gitexec.NewRunner(2)
	git := func(args ...string) {
		b.Helper()
		if _, err := runner.Run(ctx, repo, args...); err != nil {
			b.Fatalf("git %v: %v", args, err)
		}
	}
	git("init", "--initial-branch=main", "--template=")
	git("config", "user.name", "Bench")
	git("config", "user.email", "bench@example.test")
	git("config", "commit.gpgSign", "false")

	oldGo, newGo := buildLargeGoPair(1000)       // ~205 KiB Go (~9k lines, full Phase 2)
	oldYAML, newYAML := buildLargeYAMLPair(1500) // ~210 KiB YAML (~9k lines, full Phase 2)
	writeFileBench(b, repo, "large.go", oldGo)
	writeFileBench(b, repo, "large.yaml", oldYAML)
	git("add", ".")
	git("commit", "-m", "base")
	writeFileBench(b, repo, "large.go", newGo)
	writeFileBench(b, repo, "large.yaml", newYAML)

	hl := highlight.NewDefault()
	b.Run("Go_205KiB_Cold", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			svc := NewService(runner, nil, hl)
			d, err := svc.GetFileDiff(ctx, repo, "large.go", DiffOptions{Highlight: true})
			if err != nil || len(d.Hunks) == 0 || d.Structure == nil {
				b.Fatalf("go diff err=%v hunks=%d structure=%+v", err, len(d.Hunks), d.Structure)
			}
		}
	})
	b.Run("YAML_210KiB_Cold", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			svc := NewService(runner, nil, hl)
			d, err := svc.GetFileDiff(ctx, repo, "large.yaml", DiffOptions{Highlight: true})
			if err != nil || len(d.Hunks) == 0 || d.SemanticData == nil {
				b.Fatalf("yaml diff err=%v hunks=%d semantic=%+v", err, len(d.Hunks), d.SemanticData)
			}
		}
	})
	b.Run("Go_205KiB_CachedToggle", func(b *testing.B) {
		svc := NewService(runner, nil, hl)
		if _, err := svc.GetFileDiff(ctx, repo, "large.go", DiffOptions{Highlight: true}); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			d, err := svc.GetFileDiff(ctx, repo, "large.go", DiffOptions{Highlight: true, IgnoreWhitespace: true})
			if err != nil || len(d.Hunks) == 0 || d.Structure == nil {
				b.Fatalf("go cached diff err=%v hunks=%d structure=%+v", err, len(d.Hunks), d.Structure)
			}
		}
	})
}

func BenchmarkXLSXAndTableDiff(b *testing.B) {
	ctx := b.Context()
	oldXLSX, newXLSX := buildMovaXLSXPair(b, 5000, 12)
	b.Run("ParseAndCompare_5kRows_12Cols_Cold", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			oldSheets, newSheets, err := readXLSXPair(ctx, oldXLSX, newXLSX)
			if err != nil {
				b.Fatal(err)
			}
			sheets, err := compareTables(ctx, oldSheets, newSheets, TableDiffOptions{})
			if err != nil || len(sheets) != 2 {
				b.Fatalf("sheets=%d err=%v", len(sheets), err)
			}
		}
	})
	b.Run("OptionToggle_Cached_5kRows_12Cols", func(b *testing.B) {
		repo := b.TempDir()
		runner := gitexec.NewRunner(2)
		git := func(args ...string) {
			b.Helper()
			if _, err := runner.Run(ctx, repo, args...); err != nil {
				b.Fatalf("git %v: %v", args, err)
			}
		}
		git("init", "--initial-branch=main", "--template=")
		git("config", "user.name", "Bench")
		git("config", "user.email", "bench@example.test")
		git("config", "commit.gpgSign", "false")
		writeFileBench(b, repo, "items.xlsx", string(oldXLSX))
		git("add", "items.xlsx")
		git("commit", "-m", "base")
		writeFileBench(b, repo, "items.xlsx", string(newXLSX))

		svc := NewService(runner, nil, nil)
		if _, err := svc.GetFileDiff(ctx, repo, "items.xlsx", DiffOptions{}); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			d, err := svc.GetFileDiff(ctx, repo, "items.xlsx", DiffOptions{
				TableDiffOptions: TableDiffOptions{AlignByRow: true},
			})
			if err != nil || d.Table == nil || len(d.Table.Sheets) != 2 {
				b.Fatalf("cached xlsx diff err=%v", err)
			}
		}
	})
}

func BenchmarkComparePixels2K(b *testing.B) {
	ctx := b.Context()
	makePNG := func(delta bool) []byte {
		img := image.NewNRGBA(image.Rect(0, 0, 2048, 2048))
		for y := range 2048 {
			off := y * img.Stride
			for x := range 2048 {
				i := off + x*4
				img.Pix[i] = uint8(x & 255)
				img.Pix[i+1] = uint8(y & 255)
				img.Pix[i+2] = uint8((x ^ y) & 255)
				img.Pix[i+3] = 255
			}
		}
		if delta {
			for y := 100; y < 200; y++ {
				off := y * img.Stride
				for x := 100; x < 200; x++ {
					img.Pix[off+x*4] ^= 0x7f
				}
			}
		}
		var buf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&buf, img); err != nil {
			b.Fatal(err)
		}
		return buf.Bytes()
	}
	oldPNG := makePNG(false)
	newPNG := makePNG(true)
	oldSide := imageSide(oldPNG, int64(len(oldPNG)), "a.png")
	newSide := imageSide(newPNG, int64(len(newPNG)), "b.png")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		d := model.ImageDiff{Old: oldSide, New: newSide}
		comparePixels(ctx, &d)
		if d.ChangedPixels != 10_000 || d.TotalPixels != 2048*2048 {
			b.Fatalf("changed=%d total=%d", d.ChangedPixels, d.TotalPixels)
		}
	}
}

func BenchmarkWordDiffLongLine(b *testing.B) {
	var oldB, newB strings.Builder
	oldB.WriteString(`{"records":[`)
	newB.WriteString(`{"records":[`)
	for i := range 50 {
		if i > 0 {
			oldB.WriteByte(',')
			newB.WriteByte(',')
		}
		oldVal := strconv.Itoa(i * 10)
		newVal := oldVal
		if i == 25 {
			newVal = "99999"
		}
		fmt.Fprintf(&oldB, `{"id":%d,"name":"item_%02d","val":%s}`, i, i, oldVal)
		fmt.Fprintf(&newB, `{"id":%d,"name":"item_%02d","val":%s}`, i, i, newVal)
	}
	oldB.WriteString(`]}`)
	newB.WriteString(`]}`)
	oldLine, newLine := oldB.String(), newB.String()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		d := model.FileDiff{Hunks: []model.DiffHunk{{Lines: []model.DiffLine{
			{Kind: model.DiffDeletion, Text: oldLine},
			{Kind: model.DiffAddition, Text: newLine},
		}}}}
		ComputeWordDiff(&d)
	}
}

func writeFileBench(b *testing.B, repo, name, value string) {
	b.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), []byte(value), 0o644); err != nil {
		b.Fatal(err)
	}
}

func TestImagePublishPreviewBeforeComparePixels(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	makePNG := func(delta bool) []byte {
		img := image.NewNRGBA(image.Rect(0, 0, 256, 256))
		for y := range 256 {
			for x := range 256 {
				c := color.NRGBA{R: uint8(x), G: uint8(y), B: 90, A: 255}
				if x == 0 && y == 0 {
					c = color.NRGBA{R: 10, G: 20, B: 30, A: 0}
					if delta {
						c = color.NRGBA{R: 200, G: 150, B: 100, A: 0}
					}
				} else if delta && x >= 10 && x < 20 && y >= 10 && y < 20 {
					c.R ^= 0xff
				}
				img.SetNRGBA(x, y, c)
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	oldPNG, newPNG := makePNG(false), makePNG(true)
	writeFile(t, repo, "sprite.png", string(oldPNG))
	git("add", "sprite.png")
	git("commit", "-m", "base image")
	writeFile(t, repo, "sprite.png", string(newPNG))

	var previews []model.FileDiff
	got, err := svc.GetFileDiff(t.Context(), repo, "sprite.png", DiffOptions{
		PublishPreview: func(p model.FileDiff) {
			previews = append(previews, p)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(previews) != 1 {
		t.Fatalf("expected 1 image preview, got %d", len(previews))
	}
	p := previews[0]
	if p.Kind != model.DiffKindImage || p.Image == nil || p.Image.Old == nil || p.Image.New == nil {
		t.Fatalf("image preview missing sides: %+v", p)
	}
	if p.Image.Old.Width != 256 || p.Image.New.Width != 256 || len(p.Image.Old.Data) == 0 || len(p.Image.New.Data) == 0 {
		t.Fatalf("image preview metadata incomplete: old=%+v new=%+v", p.Image.Old, p.Image.New)
	}
	if len(p.Image.DiffPNG) != 0 || p.Image.TotalPixels != 0 || p.Image.ChangedPixels != 0 {
		t.Fatalf("image preview already had Phase 2 pixel diff or was mutated: %+v", p.Image)
	}
	if got.Image == nil || len(got.Image.DiffPNG) == 0 || got.Image.TotalPixels != 256*256 || got.Image.ChangedPixels != 100 {
		t.Fatalf("final image diff unexpected: total=%d changed=%d png=%d", got.Image.TotalPixels, got.Image.ChangedPixels, len(got.Image.DiffPNG))
	}

	// Verify parallel decode + parallel toNRGBA + multi-stripe diff for JPEG (*image.YCbCr).
	makeJPEG := func(fill uint8) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 128, 128))
		for y := range 128 {
			for x := range 128 {
				img.SetRGBA(x, y, color.RGBA{R: fill, G: 80, B: 120, A: 255})
			}
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	ja, jb := makeJPEG(40), makeJPEG(200)
	jd := model.ImageDiff{Old: imageSide(ja, int64(len(ja)), "a.jpg"), New: imageSide(jb, int64(len(jb)), "b.jpg")}
	comparePixels(t.Context(), &jd)
	if jd.TotalPixels != 128*128 || jd.ChangedPixels == 0 || len(jd.DiffPNG) == 0 {
		t.Fatalf("JPEG multi-stripe diff failed: %+v", jd)
	}
}

func TestSkipPixelDiffAndComputePixelDiff(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	makePNG := func(w, h int, fill color.NRGBA, markDelta bool) []byte {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				c := fill
				if markDelta && x < 4 && y < 4 {
					c.R ^= 0xff
				}
				img.SetNRGBA(x, y, c)
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	oldPNG := makePNG(16, 16, color.NRGBA{R: 30, G: 60, B: 90, A: 255}, false)
	newPNG := makePNG(16, 16, color.NRGBA{R: 30, G: 60, B: 90, A: 255}, true)
	writeFile(t, repo, "icon.png", string(oldPNG))
	git("add", "icon.png")
	git("commit", "-m", "base icon")
	writeFile(t, repo, "icon.png", string(newPNG))

	previewCalls := 0
	skipped, err := svc.GetFileDiff(t.Context(), repo, "icon.png", DiffOptions{
		SkipPixelDiff: true,
		PublishPreview: func(model.FileDiff) {
			previewCalls++
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if previewCalls != 0 {
		t.Fatalf("SkipPixelDiff unexpectedly triggered PublishPreview %d times", previewCalls)
	}
	if skipped.Kind != model.DiffKindImage || skipped.Image == nil || skipped.Image.Old == nil || skipped.Image.New == nil {
		t.Fatalf("SkipPixelDiff missing image sides: %+v", skipped)
	}
	if len(skipped.Image.DiffPNG) != 0 || skipped.Image.TotalPixels != 0 || skipped.Image.ChangedPixels != 0 {
		t.Fatalf("SkipPixelDiff unexpectedly computed pixel diff: %+v", skipped.Image)
	}

	ComputePixelDiff(t.Context(), skipped.Image)
	if skipped.Image.TotalPixels != 256 || skipped.Image.ChangedPixels != 16 || len(skipped.Image.DiffPNG) == 0 {
		t.Fatalf("ComputePixelDiff unexpected result: total=%d changed=%d png=%d",
			skipped.Image.TotalPixels, skipped.Image.ChangedPixels, len(skipped.Image.DiffPNG))
	}

	// Guard cases: nil, TooLarge, and Error are safe no-ops.
	ComputePixelDiff(t.Context(), nil)
	tooLarge := &model.ImageDiff{Old: skipped.Image.Old, New: skipped.Image.New, TooLarge: true}
	ComputePixelDiff(t.Context(), tooLarge)
	if len(tooLarge.DiffPNG) != 0 {
		t.Fatal("ComputePixelDiff ran on TooLarge image")
	}
	errored := &model.ImageDiff{Old: skipped.Image.Old, New: skipped.Image.New, Error: "boom"}
	ComputePixelDiff(t.Context(), errored)
	if len(errored.DiffPNG) != 0 {
		t.Fatal("ComputePixelDiff ran on errored image")
	}

	// Identical opaque RGBA fast path (reuses *image.RGBA buffer in-place).
	sameOpaque := model.ImageDiff{Old: imageSide(oldPNG, int64(len(oldPNG)), "a.png"), New: imageSide(oldPNG, int64(len(oldPNG)), "b.png")}
	ComputePixelDiff(t.Context(), &sameOpaque)
	if sameOpaque.TotalPixels != 256 || sameOpaque.ChangedPixels != 0 || len(sameOpaque.DiffPNG) == 0 {
		t.Fatalf("identical opaque RGBA diff failed: %+v", sameOpaque)
	}
	decoded, err := png.Decode(bytes.NewReader(sameOpaque.DiffPNG))
	if err != nil {
		t.Fatal(err)
	}
	if got := color.NRGBAModel.Convert(decoded.At(0, 0)); got != (color.NRGBA{R: 30, G: 60, B: 90, A: dimmedOpaqueAlpha}) {
		t.Fatalf("identical opaque dimmed pixel = %+v", got)
	}
}

func TestCSVPublishPreviewBeforeRawTextDiff(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	oldCSV := "id,name,val\n1,alpha,10\n2,beta,20\n"
	newCSV := "id,name,val\n1,alpha,99\n2,beta,20\n"
	writeFile(t, repo, "items.csv", oldCSV)
	git("add", "items.csv")
	git("commit", "-m", "base csv")
	writeFile(t, repo, "items.csv", newCSV)

	var previews []model.FileDiff
	got, err := svc.GetFileDiff(t.Context(), repo, "items.csv", DiffOptions{
		Highlight: true,
		PublishPreview: func(p model.FileDiff) {
			previews = append(previews, p)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(previews) != 1 {
		t.Fatalf("expected 1 CSV table preview, got %d", len(previews))
	}
	p := previews[0]
	if p.Kind != model.DiffKindTable || p.Table == nil || len(p.Table.Sheets) != 1 || p.Table.Sheets[0].Modified != 1 {
		t.Fatalf("CSV preview missing table: %+v", p)
	}
	if len(p.Hunks) != 0 || p.Raw != "" {
		t.Fatalf("CSV preview included raw text diff before Phase 2: hunks=%d raw=%d", len(p.Hunks), len(p.Raw))
	}
	if got.Table == nil || len(got.Hunks) != 1 || got.Raw == "" {
		t.Fatalf("CSV final diff missing raw text hunks: table=%v hunks=%d", got.Table != nil, len(got.Hunks))
	}

	// Untracked CSV also publishes Table preview before raw text hunks.
	writeFile(t, repo, "untracked.csv", newCSV)
	previews = nil
	got, err = svc.GetFileDiff(t.Context(), repo, "untracked.csv", DiffOptions{
		Highlight:      true,
		PublishPreview: func(p model.FileDiff) { previews = append(previews, p) },
	})
	if err != nil || len(previews) != 1 || previews[0].Table == nil || len(previews[0].Hunks) != 0 || len(got.Hunks) != 1 {
		t.Fatalf("untracked CSV preview=%+v final=%+v err=%v", previews, got, err)
	}
}

func TestSinglePassOversizedTextDiffWithoutTempFiles(t *testing.T) {
	cfg := config.Default()
	cfg.Diff.MaxFileBytes = 4096
	cfg.Diff.MaxFileLines = 100
	repo, git, svc := testRepo(t, cfg)
	writeFile(t, repo, "huge.txt", "base\n")
	git("add", "huge.txt")
	git("commit", "-m", "base")

	// Write > 1.2 MiB so the old RunBytesLimited(1 MiB) fallback would have created a temp file.
	var huge strings.Builder
	for i := range 20_000 {
		fmt.Fprintf(&huge, "line-%05d-%s\n", i, strings.Repeat("abcdefghij", 6))
	}
	writeFile(t, repo, "huge.txt", huge.String())

	tmpCheck := t.TempDir()
	t.Setenv("TMPDIR", tmpCheck)

	collapsed, err := svc.GetFileDiff(t.Context(), repo, "huge.txt", DiffOptions{Highlight: true})
	if err != nil {
		t.Fatal(err)
	}
	if !collapsed.TooLarge || !collapsed.Truncated || collapsed.Raw != "" || len(collapsed.Hunks) != 0 {
		t.Fatalf("oversized diff not collapsed: %+v", collapsed)
	}
	entries, err := os.ReadDir(tmpCheck)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("single-pass diff unexpectedly created temp files: %v", entries)
	}

	forced, err := svc.GetFileDiff(t.Context(), repo, "huge.txt", DiffOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if forced.TooLarge || len(forced.Hunks) != 1 || collapsed.FileBytes != forced.FileBytes || collapsed.TotalLines != forced.TotalLines {
		t.Fatalf("single-pass counts mismatch: collapsed=%d/%d forced=%d/%d", collapsed.FileBytes, collapsed.TotalLines, forced.FileBytes, forced.TotalLines)
	}

	// Adversarial chunk-boundary test for measureWriter (7-byte chunks splitting headers & binary markers).
	const header = "diff --git a/target.txt b/target.txt\n"
	payload := "diff --git a/other.txt b/other.txt\n+ignored\x00binary\n" +
		header + "--- a/target.txt\n+++ b/target.txt\n@@ -1 +1 @@\n-a\n+b\n" +
		"diff --git a/tail.txt b/tail.txt\n+also ignored\n"
	var streamed model.FileDiff
	mw := newMeasureWriter(t.Context(), &streamed, config.Default().Diff, false, header)
	for i := 0; i < len(payload); i += 7 {
		end := min(i+7, len(payload))
		if _, err := mw.Write([]byte(payload[i:end])); err != nil {
			t.Fatal(err)
		}
	}
	gotRaw := mw.finish()
	wantRaw := header + "--- a/target.txt\n+++ b/target.txt\n@@ -1 +1 @@\n-a\n+b\n"
	if gotRaw != wantRaw || streamed.IsBinary || streamed.FileBytes != int64(len(wantRaw)) || streamed.TotalLines != 6 {
		t.Fatalf("chunked measureWriter: raw=%q want=%q diff=%+v", gotRaw, wantRaw, streamed)
	}

	// Chunked GIT binary patch split across write boundaries.
	var binDiff model.FileDiff
	binPayload := header + "GIT binary patch\nliteral 4\nabcd\n"
	bm := newMeasureWriter(t.Context(), &binDiff, config.Default().Diff, true, header)
	for i := 0; i < len(binPayload); i += 5 {
		end := min(i+5, len(binPayload))
		if _, err := bm.Write([]byte(binPayload[i:end])); err != nil {
			t.Fatal(err)
		}
	}
	if raw := bm.finish(); raw != "" || !binDiff.IsBinary || binDiff.FileBytes != int64(len(binPayload)) || binDiff.TotalLines != 4 {
		t.Fatalf("chunked binary measureWriter: raw=%q diff=%+v", raw, binDiff)
	}
}

func TestIdenticalSheetFastPathMatchesGeneralPath(t *testing.T) {
	cloneSheet := func(s tableSheet) tableSheet {
		rows := make([]tableRow, len(s.rows))
		for i, r := range s.rows {
			rows[i] = tableRow{number: r.number, values: slices.Clone(r.values)}
		}
		return tableSheet{name: s.name, rows: rows}
	}
	parseCSV := func(name, data string) tableSheet {
		t.Helper()
		sheets, err := readTable(t.Context(), []byte(data), "test.csv")
		if err != nil || len(sheets) != 1 {
			t.Fatalf("readTable: %v", err)
		}
		sheets[0].name = name
		return sheets[0]
	}

	cases := []struct {
		name  string
		sheet tableSheet
		opts  TableDiffOptions
	}{
		{
			name:  "mova with blank rows",
			sheet: parseCSV("Mova", "id,amount,label\nint,int,string\nID,Amount,Label\nall,all,all\n,,\n1,2,apple\n2,3,banana\n"),
		},
		{
			name:  "standard auto id",
			sheet: parseCSV("Std", "id,name,score\n1,a,10\n2,b,20\n"),
		},
		{
			name:  "composite auto key",
			sheet: parseCSV("Comp", "region,item,flag\nUS,1,yes\nUS,2,yes\nEU,1,no\nEU,2,no\n"),
		},
		{
			name:  "vertical table",
			sheet: parseCSV("Vert", "description,字段名,kind,setting\nOne,alpha,int[],1\n,,,\nTwo,beta,string,x\nThree,gamma,bool,true\n"),
		},
		{
			name:  "explicit nonunique key",
			sheet: parseCSV("Dup", "region,item\nUS,1\nUS,2\nEU,1\n"),
			opts:  TableDiffOptions{Keys: []string{"region"}},
		},
		{
			name:  "explicit missing key",
			sheet: parseCSV("MissingKey", "a,b\n1,2\n3,4\n"),
			opts:  TableDiffOptions{Keys: []string{"nope"}},
		},
		{
			name:  "align by row",
			sheet: parseCSV("Pos", "id,name\n1,a\n2,b\n"),
			opts:  TableDiffOptions{AlignByRow: true},
		},
		{
			name:  "headerless",
			sheet: parseCSV("NoHdr", "first,1\nsecond,2\n"),
			opts:  TableDiffOptions{Format: "headerless", AlignByRow: true},
		},
		{
			name:  "empty sheet",
			sheet: tableSheet{name: "Empty"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Same backing slice triggers fast-path; deep-cloned rows force general path.
			fast, fastCost, err := compareTableSheet(t.Context(), tc.sheet, tc.sheet, maxTableCells, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			cloned := cloneSheet(tc.sheet)
			if len(tc.sheet.rows) > 0 && &tc.sheet.rows[0] == &cloned.rows[0] {
				t.Fatal("clone unexpectedly shared backing array")
			}
			slow, slowCost, err := compareTableSheet(t.Context(), cloned, tc.sheet, maxTableCells, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if fastCost != slowCost {
				t.Fatalf("cost fast=%d slow=%d", fastCost, slowCost)
			}
			if !reflect.DeepEqual(fast, slow) {
				t.Fatalf("fast-path diverged from general path:\nfast = %#v\nslow = %#v", fast, slow)
			}
		})
	}
}

func TestKnownStatusAndScopedHunkFileMode(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	ctx := t.Context()
	writeFile(t, repo, "old.go", "package p\n"+strings.Repeat("// ctx\n", 10)+"var V = 1\n")
	writeFile(t, repo, "other.txt", "keep\n")
	git("add", ".")
	git("commit", "-m", "base")

	// Staged rename with KnownStatus + KnownOldPath.
	git("mv", "old.go", "new.go")
	writeFile(t, repo, "new.go", "package p\n"+strings.Repeat("// ctx\n", 10)+"var V = 2\n")
	git("add", "new.go")

	want, err := svc.GetFileDiff(ctx, repo, "new.go", DiffOptions{Staged: true, Highlight: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetFileDiff(ctx, repo, "new.go", DiffOptions{
		Staged: true, Highlight: true, KnownStatus: "R", KnownOldPath: "old.go",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.OldPath != want.OldPath || got.Status != want.Status || got.Raw != want.Raw || len(got.Hunks) != len(want.Hunks) {
		t.Fatalf("KnownStatus staged rename mismatch:\ngot  = %+v\nwant = %+v", got, want)
	}

	// Untracked file with KnownStatus: "?".
	writeFile(t, repo, "fresh.txt", "hello\nworld\n")
	untracked, err := svc.GetFileDiff(ctx, repo, "fresh.txt", DiffOptions{KnownStatus: "?"})
	if err != nil || untracked.Status != "?" || len(untracked.Hunks) != 1 || untracked.TotalLines != 2 {
		t.Fatalf("KnownStatus untracked = %+v, err=%v", untracked, err)
	}

	// Reject traversal in KnownOldPath.
	if _, err := svc.GetFileDiff(ctx, repo, "new.go", DiffOptions{Staged: true, KnownStatus: "R", KnownOldPath: "../escape"}); err == nil {
		t.Fatal("accepted path traversal in KnownOldPath")
	}

	// Commit and verify compareFile with KnownStatus on GetRangeFileDiff.
	git("commit", "-m", "rename")
	rangeGot, err := svc.GetRangeFileDiff(ctx, repo, "HEAD^", "HEAD", "new.go", DiffOptions{
		Highlight: true, KnownStatus: "R", KnownOldPath: "old.go",
	})
	if err != nil || rangeGot.OldPath != "old.go" || rangeGot.Status != "R" || len(rangeGot.Hunks) != 1 {
		t.Fatalf("KnownStatus range diff = %+v, err=%v", rangeGot, err)
	}

	// Scoped hunkFileMode unstaging whole-file addition & deletion alongside unrelated dirty files.
	writeFile(t, repo, "other.txt", "dirty unrelated\n")
	writeFile(t, repo, "added.txt", "brand new\n")
	git("add", "added.txt")
	addedDiff, err := svc.GetFileDiff(ctx, repo, "added.txt", DiffOptions{Staged: true})
	if err != nil || len(addedDiff.Hunks) != 1 {
		t.Fatalf("added diff = %+v, err=%v", addedDiff, err)
	}
	if err := svc.StageHunk(ctx, repo, "added.txt", addedDiff.Hunks[0], true); err != nil {
		t.Fatalf("unstage whole-file addition failed: %v", err)
	}
	if strings.Contains(git("ls-files"), "added.txt") {
		t.Fatal("added.txt still in index after unstage")
	}
}

func TestReadSourcePairSkipBlobFetchAndParallelWordDiff(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	writeFile(t, repo, "a.go", "package p\nvar X = 1\n")
	git("add", "a.go")
	git("commit", "-m", "base")
	writeFile(t, repo, "a.go", "package p\nvar X = 2\n")

	pair := sourcePair{old: fileSource{path: "a.go", ref: ":"}, next: fileSource{path: "a.go"}}
	var skippedOID string
	loaded := svc.readSourcePair(t.Context(), repo, pair, 1<<20, nil, func(oid string, size int64) bool {
		skippedOID = oid
		return true
	})
	if skippedOID == "" || loaded.old.oid != skippedOID || loaded.old.data != nil || loaded.old.size == 0 {
		t.Fatalf("skipBlobFetch did not skip blob payload: oid=%q old=%+v", skippedOID, loaded.old)
	}
	if string(loaded.next.data) != "package p\nvar X = 2\n" {
		t.Fatalf("worktree read failed alongside skipped blob: %+v", loaded.next)
	}

	// Parallel word diff fan-out (>= 64 changed pairs across hunks).
	var hunks []model.DiffHunk
	for h := range 8 {
		var lines []model.DiffLine
		for i := range 12 {
			lines = append(lines,
				model.DiffLine{Kind: model.DiffDeletion, OldLine: h*20 + i + 1, Text: fmt.Sprintf("value_%d := old_%d", h, i)},
				model.DiffLine{Kind: model.DiffAddition, NewLine: h*20 + i + 1, Text: fmt.Sprintf("value_%d := new_%d", h, i)},
			)
		}
		hunks = append(hunks, model.DiffHunk{Lines: lines})
	}
	d := model.FileDiff{Hunks: hunks}
	ComputeWordDiff(&d)
	for h, hunk := range d.Hunks {
		for i, line := range hunk.Lines {
			if !slices.ContainsFunc(line.Tokens, func(tok model.HighlightToken) bool { return tok.Changed }) {
				t.Fatalf("hunk %d line %d missing word diff token: %+v", h, i, line.Tokens)
			}
		}
	}
}

func TestParallelListChangesWithManyUntracked(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	writeFile(t, repo, "staged.txt", "a\n")
	writeFile(t, repo, "unstaged.txt", "b\n")
	git("add", ".")
	git("commit", "-m", "base")
	writeFile(t, repo, "staged.txt", "a\nadded-staged\n")
	git("add", "staged.txt")
	writeFile(t, repo, "unstaged.txt", "b\nadded-unstaged\n")
	for i := range 24 {
		writeFile(t, repo, fmt.Sprintf("u_%02d.txt", i), "one\ntwo\nthree\n")
	}
	writeFile(t, repo, "u_bin.dat", "\x00binary")

	changes, err := svc.ListChanges(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	assertChange(t, changes, model.FileChange{Path: "staged.txt", Status: "M", Staged: true, Additions: 1})
	assertChange(t, changes, model.FileChange{Path: "unstaged.txt", Status: "M", Additions: 1})
	assertChange(t, changes, model.FileChange{Path: "u_bin.dat", Status: "?", IsBinary: true})
	for i := range 24 {
		assertChange(t, changes, model.FileChange{Path: fmt.Sprintf("u_%02d.txt", i), Status: "?", Additions: 3})
	}
}

var sharedStringCases = []string{"Identical", "Append", "Reordered", "Modified"}

func buildMultiSheetXLSXPair(b testing.TB, sheetCount, rows, cols int, mode string) ([]byte, []byte) {
	b.Helper()
	makeBook := func(mutateSheet, mutateRow int) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		writePart := func(name, content string) {
			w, err := zw.Create(name)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := io.WriteString(w, content); err != nil {
				b.Fatal(err)
			}
		}
		var wb, rels strings.Builder
		wb.WriteString(`<workbook xmlns:r="rel"><sheets>`)
		rels.WriteString(`<Relationships>`)
		for s := range sheetCount {
			fmt.Fprintf(&wb, `<sheet name="Sheet_%02d" sheetId="%d" r:id="r%d"/>`, s+1, s+1, s+1)
			fmt.Fprintf(&rels, `<Relationship Id="r%d" Target="worksheets/s%d.xml"/>`, s+1, s+1)
		}
		wb.WriteString(`</sheets></workbook>`)
		rels.WriteString(`</Relationships>`)
		writePart("xl/workbook.xml", wb.String())
		writePart("xl/_rels/workbook.xml.rels", rels.String())

		var sst strings.Builder
		sst.WriteString(`<sst>`)
		sharedIndex := map[string]int{}
		intern := func(s string) int {
			if idx, ok := sharedIndex[s]; ok {
				return idx
			}
			idx := len(sharedIndex)
			sharedIndex[s] = idx
			sst.WriteString("<si><t>")
			sst.WriteString(s)
			sst.WriteString("</t></si>")
			return idx
		}
		headers := make([]int, cols)
		headers[0] = intern("id")
		for c := 1; c < cols; c++ {
			headers[c] = intern(fmt.Sprintf("col_%d", c))
		}
		pool := make([]int, 24)
		for i := range pool {
			value := fmt.Sprintf("val_%02d", i)
			if mutateSheet >= 0 {
				switch {
				case mode == "Reordered" && i < 2:
					value = fmt.Sprintf("val_%02d", 1-i)
				case mode == "Modified" && i == 0:
					value = "revised"
				}
			}
			pool[i] = intern(value)
		}
		colRef := func(c int) string { return string(rune('A' + c)) }
		sheetXMLs := make([]string, sheetCount)
		for s := range sheetCount {
			var sb strings.Builder
			sb.WriteString(`<worksheet><sheetData><row r="1">`)
			for c := range cols {
				fmt.Fprintf(&sb, `<c r="%s1" t="s"><v>%d</v></c>`, colRef(c), headers[c])
			}
			sb.WriteString(`</row>`)
			for r := range rows {
				rn := r + 2
				fmt.Fprintf(&sb, `<row r="%d"><c r="A%d"><v>%d</v></c>`, rn, rn, r+1)
				for c := 1; c < cols; c++ {
					if c%2 == 1 {
						idx := pool[(s+r+c)%len(pool)]
						if s == mutateSheet && r == mutateRow && c == 1 {
							idx = pool[(s+r+c+1)%len(pool)]
							if mode == "Append" {
								idx = intern("added")
							}
						}
						fmt.Fprintf(&sb, `<c r="%s%d" t="s"><v>%d</v></c>`, colRef(c), rn, idx)
					} else {
						v := s*1000 + r*10 + c
						if s == mutateSheet && r == mutateRow {
							v += 777
						}
						fmt.Fprintf(&sb, `<c r="%s%d"><v>%d</v></c>`, colRef(c), rn, v)
					}
				}
				sb.WriteString(`</row>`)
			}
			sb.WriteString(`</sheetData></worksheet>`)
			sheetXMLs[s] = sb.String()
		}
		sst.WriteString(`</sst>`)
		writePart("xl/sharedStrings.xml", sst.String())
		for s, xml := range sheetXMLs {
			writePart(fmt.Sprintf("xl/worksheets/s%d.xml", s+1), xml)
		}
		if err := zw.Close(); err != nil {
			b.Fatal(err)
		}
		return buf.Bytes()
	}
	return makeBook(-1, -1), makeBook(0, rows/2)
}

func BenchmarkXLSXMultiSheet20_1Changed(b *testing.B) {
	for _, mode := range sharedStringCases {
		b.Run(mode, func(b *testing.B) {
			ctx := b.Context()
			oldXLSX, newXLSX := buildMultiSheetXLSXPair(b, 20, 500, 10, mode)
			b.ReportAllocs()
			var parses, parsedRows, rows int
			for b.Loop() {
				oldSheets, newSheets, err := readXLSXPair(ctx, oldXLSX, newXLSX)
				if err != nil {
					b.Fatal(err)
				}
				sheets, err := compareTables(ctx, oldSheets, newSheets, TableDiffOptions{})
				if err != nil || len(sheets) != 20 || sheets[0].Modified == 0 {
					b.Fatalf("sheets=%d err=%v", len(sheets), err)
				}
				parses, parsedRows = worksheetCounts(oldSheets, newSheets)
				rows = 0
				for _, sheet := range sheets {
					rows += len(sheet.Rows)
				}
			}
			b.ReportMetric(float64(parses), "parses/op")
			b.ReportMetric(float64(parsedRows), "parsed-rows/op")
			b.ReportMetric(float64(rows), "diff-rows/op")
		})
	}
}

// Isolate tokenization cost. RawToken omits XML nesting and namespace checks.
func BenchmarkXLSXTokens(b *testing.B) {
	data, _ := buildMultiSheetXLSXPair(b, 1, 500, 10, "Identical")
	book, err := openXLSXArchive(b.Context(), data)
	if err != nil {
		b.Fatal(err)
	}
	file, err := book.files["xl/worksheets/s1.xml"].Open()
	if err != nil {
		b.Fatal(err)
	}
	defer file.Close()
	sheet, err := io.ReadAll(file)
	if err != nil {
		b.Fatal(err)
	}
	for _, method := range []string{"Token", "RawToken"} {
		b.Run(method, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				d := xml.NewDecoder(bytes.NewReader(sheet))
				next := d.Token
				if method == "RawToken" {
					next = d.RawToken
				}
				for {
					if _, err := next(); err == io.EOF {
						break
					} else if err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

func BenchmarkListChangesWithUntracked(b *testing.B) {
	ctx := b.Context()
	repo := b.TempDir()
	runner := gitexec.NewRunner(4)
	git := func(args ...string) {
		b.Helper()
		if _, err := runner.Run(ctx, repo, args...); err != nil {
			b.Fatalf("git %v: %v", args, err)
		}
	}
	git("init", "--initial-branch=main", "--template=")
	git("config", "user.name", "Bench")
	git("config", "user.email", "bench@example.test")
	git("config", "commit.gpgSign", "false")
	for i := range 20 {
		writeFileBench(b, repo, fmt.Sprintf("tracked_%02d.go", i), "package p\nvar A = 1\n")
	}
	git("add", ".")
	git("commit", "-m", "base")
	for i := range 10 {
		writeFileBench(b, repo, fmt.Sprintf("tracked_%02d.go", i), "package p\nvar A = 2\n")
	}
	git("add", "tracked_00.go", "tracked_01.go", "tracked_02.go", "tracked_03.go", "tracked_04.go")
	for i := 10; i < 20; i++ {
		writeFileBench(b, repo, fmt.Sprintf("tracked_%02d.go", i), "package p\nvar A = 3\n")
	}
	body := strings.Repeat("untracked content line\n", 100)
	for i := range 200 {
		writeFileBench(b, repo, fmt.Sprintf("untracked_%03d.txt", i), body)
	}
	svc := NewService(runner, nil, nil)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		changes, err := svc.ListChanges(ctx, repo)
		if err != nil || len(changes) < 215 {
			b.Fatalf("changes=%d err=%v", len(changes), err)
		}
	}
}
