package diff

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"grove/internal/core/model"
)

func TestWordDiffPreservesSyntaxAndUnicode(t *testing.T) {
	old := "let 中文 = 102 + 😀"
	next := "let 中文 = 305 + 😀"
	d := model.FileDiff{Hunks: []model.DiffHunk{{Lines: []model.DiffLine{
		{Kind: model.DiffDeletion, Text: old, Tokens: []model.HighlightToken{{Text: "let 中文 = 1", Type: "keyword"}, {Text: "02 + 😀", Type: "number", ColorHex: "#ac452a"}}},
		{Kind: model.DiffAddition, Text: next},
		{Kind: model.DiffContext, Text: "context"},
		{Kind: model.DiffDeletion, Text: "abcdef"},
		{Kind: model.DiffAddition, Text: "xyz"},
		{Kind: model.DiffContext, Text: "context"},
		{Kind: model.DiffDeletion, Text: strings.Repeat("a", 2001)},
		{Kind: model.DiffAddition, Text: strings.Repeat("b", 2001)},
	}}}}
	ComputeWordDiff(&d)
	for i, want := range []string{"102", "305"} {
		line := d.Hunks[0].Lines[i]
		var all, changed strings.Builder
		for _, tok := range line.Tokens {
			all.WriteString(tok.Text)
			if tok.Changed {
				changed.WriteString(tok.Text)
			}
		}
		if all.String() != line.Text || changed.String() != want {
			t.Fatalf("line %d tokens = %+v", i, line.Tokens)
		}
	}
	lines := d.Hunks[0].Lines
	if lines[0].Tokens[2].ColorHex != "#ac452a" || len(lines[3].Tokens)+len(lines[4].Tokens)+len(lines[6].Tokens)+len(lines[7].Tokens) != 0 {
		t.Fatalf("unexpected style/minified/noise behavior: %+v", lines[0].Tokens)
	}
}

func TestDocumentProjectionAndIgnoreWhitespace(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	old := "package p\r\n/* open\r\n" + strings.Repeat("inside\r\n", 12) + "\t原来 =  1 🙂\r\n" + strings.Repeat("inside\r\n", 12) + "*/\r\n"
	writeFile(t, repo, "full.go", old)
	git("add", "full.go")
	git("commit", "-m", "original")
	writeFile(t, repo, "full.go", strings.Replace(old, "  1", " 1", 1))
	d, err := svc.GetFileDiff(t.Context(), repo, "full.go", DiffOptions{Highlight: true, IgnoreWhitespace: true, ContextLines: 1})
	if err != nil || len(d.Hunks) != 0 {
		t.Fatalf("whitespace diff: %+v, %v", d, err)
	}
	next := strings.Replace(old, "原来 =  1", "原来 = 23", 1)
	writeFile(t, repo, "full.go", next)
	d, err = svc.GetFileDiff(t.Context(), repo, "full.go", DiffOptions{Highlight: true, ContextLines: 1})
	if err != nil || len(d.Hunks) != 1 {
		t.Fatalf("highlight diff: %+v, %v", d, err)
	}
	for _, line := range d.Hunks[0].Lines {
		var text strings.Builder
		for _, tok := range line.Tokens {
			text.WriteString(tok.Text)
			if !strings.HasPrefix(strings.ToLower(tok.Type), "comment") {
				t.Errorf("multiline comment did not reach hunk: %+v", tok)
			}
		}
		if text.String() != line.Text {
			t.Errorf("projection changed %q into %q", line.Text, text.String())
		}
	}

	writeFile(t, repo, "stage.txt", "aaa  bbb\nfoo\nccc\n")
	git("add", "stage.txt")
	writeFile(t, repo, "stage.txt", "aaabbb\nbar\nccc\n")
	d, err = svc.GetFileDiff(t.Context(), repo, "stage.txt", DiffOptions{IgnoreWhitespace: true})
	if err != nil || len(d.Hunks) != 1 {
		t.Fatalf("hunk for staging: %+v, %v", d, err)
	}
	if err := svc.StageHunk(t.Context(), repo, "stage.txt", d.Hunks[0], false); err != nil {
		t.Fatal(err)
	}
	if got := git("show", ":stage.txt"); got != "aaa  bbb\nbar\nccc\n" {
		t.Fatalf("staging changed ignored whitespace: %q", got)
	}
}

func imageFixture(t *testing.T, width int, red uint8, encode func(io.Writer, image.Image) error) []byte {
	t.Helper()
	frame := image.NewNRGBA(image.Rect(0, 0, width, 2))
	frame.SetNRGBA(0, 0, color.NRGBA{R: red, A: 255})
	var out bytes.Buffer
	if err := encode(&out, frame); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestImageFormatsAndPixelDiff(t *testing.T) {
	old := imageFixture(t, 2, 100, png.Encode)
	next := imageFixture(t, 3, 120, png.Encode)
	jpg := imageFixture(t, 3, 80, func(w io.Writer, i image.Image) error { return jpeg.Encode(w, i, nil) })
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4TAYAAAAvAAAAAAfQ//73v/+BiOh/AAA=")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		data             []byte
		filename, format string
		w, h             int
	}{
		{old, "test.PNG", "png", 2, 2},
		{jpg, "test.jpeg", "jpeg", 3, 2},
		{webp, "test.webp", "webp", 1, 1},
		{[]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 128 32"><rect width="10" height="10"/></svg>`), "test.svg", "svg", 128, 32},
	} {
		s := imageSide(tc.data, int64(len(tc.data)), tc.filename)
		if s.Width != tc.w || s.Height != tc.h || s.Format != tc.format {
			t.Errorf("%s metadata = %+v", tc.filename, s)
		}
	}
	diff := model.ImageDiff{Old: imageSide(old, int64(len(old)), "a.png"), New: imageSide(next, int64(len(next)), "a.png")}
	comparePixels(t.Context(), &diff)
	if diff.TotalPixels != 6 || diff.ChangedPixels != 3 || diff.ChangedPercent != 50 {
		t.Fatalf("pixel stats = %d/%d %f", diff.ChangedPixels, diff.TotalPixels, diff.ChangedPercent)
	}
	frame, err := png.Decode(bytes.NewReader(diff.DiffPNG))
	if err != nil {
		t.Fatal(err)
	}
	if got := color.NRGBAModel.Convert(frame.At(2, 1)); got != (color.NRGBA{R: 244, G: 63, B: 94, A: 255}) {
		t.Errorf("changed pixel = %+v", got)
	}
}

func TestStructuredSources(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	path := "cover.PNG"
	versions := [][]byte{imageFixture(t, 1, 20, png.Encode), imageFixture(t, 2, 40, png.Encode), imageFixture(t, 3, 60, png.Encode)}
	setImage := func(i int) { writeFile(t, repo, path, string(versions[i])) }
	assert := func(d model.FileDiff, err error, old, next int) {
		t.Helper()
		if err != nil || d.Kind != model.DiffKindImage || d.Image == nil {
			t.Fatalf("image source = %+v, %v", d, err)
		}
		for i, side := range []*model.ImageSide{d.Image.Old, d.Image.New} {
			want := []int{old, next}[i]
			if want < 0 && side != nil || want >= 0 && (side == nil || !bytes.Equal(side.Data, versions[want])) {
				t.Fatalf("image side %d = %+v, want version %d", i, side, want)
			}
		}
	}
	setImage(0)
	d, err := svc.GetFileDiff(t.Context(), repo, path, DiffOptions{})
	assert(d, err, -1, 0)
	git("add", path)
	d, err = svc.GetFileDiff(t.Context(), repo, path, DiffOptions{Staged: true})
	assert(d, err, -1, 0)
	git("commit", "-m", "root")
	base := strings.TrimSpace(git("rev-parse", "HEAD"))
	d, err = svc.GetCommitFileDiff(t.Context(), repo, base, path, DiffOptions{})
	assert(d, err, -1, 0)
	git("branch", "other")
	setImage(1)
	git("add", path)
	setImage(2)
	d, err = svc.GetFileDiff(t.Context(), repo, path, DiffOptions{Staged: true})
	assert(d, err, 0, 1)
	d, err = svc.GetFileDiff(t.Context(), repo, path, DiffOptions{})
	assert(d, err, 1, 2)
	git("commit", "-m", "index")
	d, err = svc.GetCommitFileDiff(t.Context(), repo, "HEAD", path, DiffOptions{})
	assert(d, err, 0, 1)
	d, err = svc.GetRangeFileDiff(t.Context(), repo, base, "HEAD", path, DiffOptions{})
	assert(d, err, 0, 1)
	git("stash", "push", "-m", "image")
	d, err = svc.GetCommitFileDiff(t.Context(), repo, "stash@{0}", path, DiffOptions{})
	assert(d, err, 1, 2)
	git("switch", "other")
	setImage(2)
	git("add", path)
	git("commit", "-m", "other side")
	git("switch", "main")
	d, err = svc.GetBranchFileDiff(t.Context(), repo, "other", path, DiffOptions{})
	assert(d, err, 0, 1)
	git("rm", path)
	d, err = svc.GetFileDiff(t.Context(), repo, path, DiffOptions{Staged: true})
	assert(d, err, 1, -1)
	git("commit", "-m", "remove")
	f, err := os.Create(filepath.Join(repo, path))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxStructuredBytes + 17); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	d, err = svc.GetFileDiff(t.Context(), repo, path, DiffOptions{Force: true})
	if err != nil || d.Image == nil || !d.Image.TooLarge || d.Image.New.ByteSize != maxStructuredBytes+17 || len(d.Image.New.Data) != 0 {
		t.Fatalf("size protection: %+v, %v", d.Image, err)
	}
	git("add", path)
	d, err = svc.GetFileDiff(t.Context(), repo, path, DiffOptions{Staged: true})
	if err != nil || d.Image == nil || !d.Image.TooLarge || d.Image.New.ByteSize != maxStructuredBytes+17 {
		t.Fatalf("blob size protection: %+v, %v", d.Image, err)
	}
}

func TestCSVAndMovaTableDiff(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	old := "\xef\xbb\xbfid,name,old\nint,string,bool\nID,名称,active\nserver,client,both\n10,旧,true\n20,stable,false\n30,removed,true\n"
	next := "name,id,new\nstring,int,int[]\n名称,ID,items\nclient,server,both\nstable,20,\n新,10,4\nadded,40,\n"
	writeFile(t, repo, "table.csv", old)
	git("add", "table.csv")
	git("commit", "-m", "data")
	writeFile(t, repo, "table.csv", next)
	d, err := svc.GetFileDiff(t.Context(), repo, "table.csv", DiffOptions{})
	if err != nil || d.Kind != model.DiffKindTable || d.Table == nil || len(d.Table.Sheets) != 1 || len(d.Hunks) != 1 {
		t.Fatalf("CSV table and raw diff = %+v, %v", d, err)
	}
	sheet := d.Table.Sheets[0]
	if sheet.HeaderMode != "mova" || sheet.KeyColumn != "id" || sheet.Added != 1 || sheet.Removed != 1 || sheet.Modified != 2 || sheet.Moved != 2 ||
		!reflect.DeepEqual(sheet.AddedColumns, []string{"new"}) || !reflect.DeepEqual(sheet.RemovedColumns, []string{"old"}) {
		t.Fatalf("worksheet summary = %+v", sheet)
	}
	if got := sheet.Rows[1].Cells[0]; got != (model.TableCell{Old: "旧", New: "新", Changed: true}) {
		t.Errorf("name cell = %+v", got)
	}
	if !strings.Contains(sheet.Columns[0].ColumnDesc, "名称") {
		t.Fatalf("column metadata = %+v", sheet.Columns)
	}
	if err := svc.StageHunk(t.Context(), repo, d.Path, d.Hunks[0], false); err != nil {
		t.Fatal(err)
	}
	if got := git("show", ":table.csv"); got != next {
		t.Errorf("staged CSV = %q", got)
	}
	data, err := readTable(t.Context(), []byte("id\tname\n1\t\"Hello\tWorld\"\n"), "table.tsv")
	if err != nil || cellValue(data[0].rows[1].values, 1) != "Hello\tWorld" {
		t.Fatalf("TSV = %+v, %v", data, err)
	}
}

func workbookBytes(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	for p, xml := range parts {
		entry, err := writer.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, xml); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestXLSXAndXMLGuards(t *testing.T) {
	parts := map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="rel"><sheets><sheet name="Config" sheetId="1" r:id="r2"/><sheet name="Empty" sheetId="2" r:id="r1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="r1" Target="worksheets/empty.xml"/><Relationship Id="r2" Target="/xl/worksheets/config.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<sst><si><t>id</t></si><si><r><t>中</t></r><r><t>文</t></r></si></sst>`,
		"xl/worksheets/config.xml":   `<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="inlineStr"><is><t>value</t></is></c></row><row r="12"><c r="A12"><v>42</v></c><c r="C12" t="s"><v>1</v></c><c r="D12" t="b"><v>1</v></c><c r="AA12"><f>2+2</f><v>4</v></c></row></sheetData></worksheet>`,
		"xl/worksheets/empty.xml":    `<worksheet><sheetData/></worksheet>`,
	}
	data := workbookBytes(t, parts)
	book, err := readXLSX(t.Context(), data)
	if err != nil || len(book) != 2 || book[0].name != "Config" || book[1].name != "Empty" {
		t.Fatalf("workbook = %+v, %v", book, err)
	}
	row := book[0].rows[1]
	if row.number != 12 || len(row.values) != 27 || row.values[0] != "42" || row.values[1] != "" ||
		row.values[2] != "中文" || row.values[3] != "TRUE" || row.values[26] != "4" {
		t.Fatalf("XLSX row = %+v", row)
	}
	repo, git, svc := testRepo(t, nil)
	writeFile(t, repo, "config.xlsx", string(data))
	git("add", "config.xlsx")
	git("commit", "-m", "sheet")
	parts["xl/worksheets/config.xml"] = strings.Replace(parts["xl/worksheets/config.xml"], "<v>4</v>", "<v>5</v>", 1)
	writeFile(t, repo, "config.xlsx", string(workbookBytes(t, parts)))
	d, err := svc.GetFileDiff(t.Context(), repo, "config.xlsx", DiffOptions{})
	if err != nil || d.Table == nil || len(d.Table.Sheets) != 2 || d.Table.Sheets[0].Modified != 1 || len(d.Hunks) != 0 {
		t.Fatalf("XLSX diff = %+v, %v", d, err)
	}
	var bad bytes.Buffer
	w := zip.NewWriter(&bad)
	if _, err := w.CreateRaw(&zip.FileHeader{Name: "xl/workbook.xml", UncompressedSize64: maxXLSXXMLBytes + 1}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := readXLSX(t.Context(), bad.Bytes()); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("oversized XML = %v", err)
	}

	var many strings.Builder
	many.WriteString("<worksheet><sheetData>")
	many.WriteString(strings.Repeat("<row/>", maxTableRows+1))
	many.WriteString("</sheetData></worksheet>")
	parts["xl/worksheets/config.xml"] = many.String()
	if _, err := readXLSX(t.Context(), workbookBytes(t, parts)); err == nil || !strings.Contains(err.Error(), "50000") {
		t.Fatalf("oversized sheet = %v", err)
	}
}
