package diff

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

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
