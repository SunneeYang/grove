package diff

import (
	"slices"
	"strings"
	"testing"

	"grove/internal/core/model"
)

func TestTableFormatsAndKeys(t *testing.T) {
	compare := func(t *testing.T, before, after string, opts TableDiffOptions) model.TableSheetDiff {
		t.Helper()
		old, err := readTable(t.Context(), []byte(before), "config.csv")
		if err != nil {
			t.Fatal(err)
		}
		next, err := readTable(t.Context(), []byte(after), "config.csv")
		if err != nil {
			t.Fatal(err)
		}
		sheets, err := compareTables(t.Context(), old, next, opts)
		if err != nil || len(sheets) != 1 {
			t.Fatalf("compareTables = %+v, %v", sheets, err)
		}
		return sheets[0]
	}

	t.Run("vertical type column and separators", func(t *testing.T) {
		old := "description,字段名,kind,setting\nOne,alpha,int[],1\n,,,\nTwo,beta,string,x\nThree,gamma,bool,true\n"
		next := "description,字段名,kind,setting\nTwo,beta,string,y\n,,,\nThree,gamma,bool,true\nOne,alpha,int[],1\n"
		got := compare(t, old, next, TableDiffOptions{})
		if got.HeaderMode != "vertical" || got.KeyColumn != "字段名" || len(got.Rows) != 3 ||
			got.SkippedBlankRows != 2 || got.Modified != 1 || got.Rows[0].OldRow != 4 || !got.Rows[0].Moved {
			t.Fatalf("vertical diff: %+v", got)
		}
		mova := "id,amount,label\nint,int,string\nID,Amount,Label\nall,all,all\n,,\n1,2,apple\n"
		got = compare(t, mova, mova, TableDiffOptions{})
		if got.HeaderMode != "mova" || got.SkippedBlankRows != 2 || len(got.Rows) != 1 || got.Rows[0].NewRow != 6 {
			t.Fatalf("Mova diff: %+v", got)
		}
		if want := []string{"label", "string", "Label", "all"}; !slices.Equal(got.Columns[2].HeaderRows, want) {
			t.Fatalf("Mova HeaderRows = %v, want %v", got.Columns[2].HeaderRows, want)
		}
		movaOld := "id,desc\nint,string\n,旧描述\nall,client\n1,hello\n"
		movaNew := "id,desc\nint,string\n,新描述\nall,all\n1,hello\n"
		got = compare(t, movaOld, movaNew, TableDiffOptions{})
		if got.HeaderMode != "mova" || got.Columns[1].Status != "M" ||
			!slices.Equal(got.Columns[1].OldHeaderRows, []string{"desc", "string", "旧描述", "client"}) ||
			!slices.Equal(got.Columns[1].HeaderRows, []string{"desc", "string", "新描述", "all"}) {
			t.Fatalf("Mova header row diff = %+v", got.Columns[1])
		}
		scopeFirstOld := "all,all,all\nint,string,Array(LootConfig)\nid,name,rewards\n编号,名称,奖励\n1,A,2_800003_20\n"
		scopeFirstNew := "all,all,all\nint,string,Array(LootConfig)\nid,name,rewards\n编号,名称,奖励\n1,A,2_300161_500\n"
		got = compare(t, scopeFirstOld, scopeFirstNew, TableDiffOptions{})
		if got.HeaderMode != "mova" || got.HeaderNameRow != 2 || got.KeyColumn != "id" ||
			got.Columns[0].Name != "id" || got.Columns[2].Name != "rewards" {
			t.Fatalf("scope-first Mova diff = %+v", got)
		}
		got = compare(t, "note,枚举名,值\nfirst,One,1\n", "note,枚举名,值\nfirst,One,2\n", TableDiffOptions{})
		if got.HeaderMode != "vertical" || got.KeyColumn != "枚举名" {
			t.Fatalf("vertical header detection: %+v", got)
		}
	})

	t.Run("automatic composite and positional override", func(t *testing.T) {
		old := "region,item,flag\nUS,1,yes\nUS,2,yes\nEU,1,no\nEU,2,no\n"
		next := "region,item,flag\nEU,1,yes\nUS,2,yes\nUS,1,no\nEU,2,no\n"
		got := compare(t, old, next, TableDiffOptions{})
		if got.KeyColumn != "region + item" || got.Rows[0].Key != "EU | 1" || got.Rows[0].OldRow != 4 ||
			got.Modified != 2 || got.Moved == 0 {
			t.Fatalf("composite diff: %+v", got)
		}
		got = compare(t, old, next, TableDiffOptions{Keys: []string{"item", "region"}})
		if got.KeyColumn != "item + region" || got.Rows[0].Key != "1 | EU" {
			t.Fatalf("explicit composite diff: %+v", got)
		}
		got = compare(t, old, next, TableDiffOptions{Keys: []string{"item"}, AlignByRow: true})
		if got.KeyColumn != "" || got.Rows[0].Key != "1" || got.Rows[0].OldRow != 2 || got.Moved != 0 {
			t.Fatalf("positional diff: %+v", got)
		}
		got = compare(t, old, next, TableDiffOptions{Keys: []string{"region"}})
		if len(got.Rows) != 4 || got.Added != 0 || got.Removed != 0 {
			t.Fatalf("explicit nonunique key lost rows: %+v", got)
		}
	})

	t.Run("headerless and forced standard", func(t *testing.T) {
		got := compare(t, "first,1\nsecond,2\n", "first,9\nsecond,2\n", TableDiffOptions{Format: "headerless", AlignByRow: true})
		if got.HeaderMode != "headerless" || got.Columns[0].Name != "Column 1" || got.Columns[1].Name != "Column 2" ||
			len(got.Rows) != 2 || got.Rows[0].OldRow != 1 || !got.Rows[0].Cells[1].Changed {
			t.Fatalf("headerless diff: %+v", got)
		}
		got = compare(t, "field,value\nroot,1\n", "field,value\nroot,2\n", TableDiffOptions{Format: "standard"})
		if got.HeaderMode != "standard" {
			t.Fatalf("manual standard: %+v", got)
		}
	})

	t.Run("strips empty trailing and interior ghost columns", func(t *testing.T) {
		oldCSV := "all,,all,,,,\nint,,string,,,,\nid,,label,,,,\n编号,,名称,,,,\n1,,old,,,,\n"
		nextCSV := "all,,all,,,,\nint,,string,,,,\nid,,label,,,,\n编号,,名称,,,,\n1,,new,,,,\n"
		got := compare(t, oldCSV, nextCSV, TableDiffOptions{})
		if len(got.Columns) != 2 || got.Columns[0].Name != "id" || got.Columns[1].Name != "label" ||
			len(got.Rows) != 1 || got.Rows[0].Cells[1] != (model.TableCell{Old: "old", New: "new", Changed: true}) {
			t.Fatalf("CSV empty column stripping: %+v", got)
		}
		parts := map[string]string{
			"xl/workbook.xml":            `<workbook xmlns:r="rel"><sheets><sheet name="Loot" sheetId="1" r:id="r1"/></sheets></workbook>`,
			"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="r1" Target="worksheets/s1.xml"/></Relationships>`,
			"xl/worksheets/s1.xml": `<worksheet><sheetData>` +
				`<row r="1"><c r="A1" t="inlineStr"><is><t>id</t></is></c><c r="B1" t="inlineStr"><is><t>name</t></is></c><c r="K1" s="5"/><c r="U1" s="5"/></row>` +
				`<row r="2"><c r="A2"><v>1</v></c><c r="B2" t="inlineStr"><is><t>sword</t></is></c><c r="K2" s="5"/><c r="U2" s="5"/></row>` +
				`</sheetData></worksheet>`,
		}
		book, err := readXLSX(t.Context(), workbookBytes(t, parts))
		if err != nil || len(book) != 1 || len(book[0].rows[0].values) != 2 || len(book[0].rows[1].values) != 2 {
			t.Fatalf("XLSX styled empty cells widened rows: %+v, %v", book, err)
		}
		sheets, err := compareTables(t.Context(), book, book, TableDiffOptions{})
		if err != nil || len(sheets) != 1 || len(sheets[0].Columns) != 2 {
			t.Fatalf("XLSX ghost columns kept: %+v, %v", sheets, err)
		}
	})
}

func TestLargeDiffPreviewPublishesBeforeEnhancement(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	before := "package p\n\n" + strings.Repeat("var number = 100\n", 560)
	writeFile(t, repo, "large.go", before)
	git("add", "large.go")
	git("commit", "-m", "large original")
	writeFile(t, repo, "large.go", strings.ReplaceAll(before, "100", "200"))
	var preview model.FileDiff
	got, err := svc.GetFileDiff(t.Context(), repo, "large.go", DiffOptions{
		Highlight: true, PublishPreview: func(d model.FileDiff) { preview = d },
	})
	if err != nil || len(got.Hunks) != 1 || len(preview.Hunks) != 1 {
		t.Fatalf("preview hunks=%d, result hunks=%d, err=%v", len(preview.Hunks), len(got.Hunks), err)
	}
	changed := slices.IndexFunc(got.Hunks[0].Lines, func(line model.DiffLine) bool { return line.Kind == model.DiffDeletion })
	if changed < 0 || len(preview.Hunks[0].Lines[changed].Tokens) != 0 ||
		!slices.ContainsFunc(got.Hunks[0].Lines[changed].Tokens, func(token model.HighlightToken) bool { return token.Changed && token.Text == "100" }) {
		t.Fatal("preview was mutated or final word diff is missing")
	}
	calls := 0
	writeFile(t, repo, "small.go", "package p\n")
	got, err = svc.GetFileDiff(t.Context(), repo, "small.go", DiffOptions{Highlight: true, PublishPreview: func(model.FileDiff) { calls++ }})
	if err != nil || calls != 0 || len(got.Hunks[0].Lines[0].Tokens) == 0 {
		t.Fatalf("small diff phases=%d, hunks=%+v, err=%v", calls, got.Hunks, err)
	}
}
