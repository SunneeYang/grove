package diff

import (
	"reflect"
	"strings"
	"testing"

	"grove/internal/core/model"
)

func TestTableDiffCrossFormatRenameCache(t *testing.T) {
	t.Run("pure rename csv to tsv stays consistent cold and warm", func(t *testing.T) {
		repo, git, svc := testRepo(t, nil)
		writeFile(t, repo, "items.csv", "id,name,score\n1,alpha,10\n2,beta,20\n")
		git("add", "items.csv")
		git("commit", "-m", "add items.csv")
		git("mv", "items.csv", "items.tsv")

		cold, err := svc.GetFileDiff(t.Context(), repo, "items.tsv", DiffOptions{Staged: true})
		if err != nil {
			t.Fatalf("cold diff: %v", err)
		}
		warm, err := svc.GetFileDiff(t.Context(), repo, "items.tsv", DiffOptions{Staged: true})
		if err != nil {
			t.Fatalf("warm diff: %v", err)
		}
		if cold.Kind != model.DiffKindTable || cold.Table == nil || cold.Table.Error != "" || len(cold.Table.Sheets) != 1 {
			t.Fatalf("unexpected cold table diff: %+v", cold)
		}
		sheet := cold.Table.Sheets[0]
		if sheet.Status != "M" || sheet.Modified == 0 {
			t.Fatalf("expected modified sheet for csv->tsv rename, got status=%q modified=%d sheet=%+v", sheet.Status, sheet.Modified, sheet)
		}
		if !reflect.DeepEqual(warm.Table, cold.Table) {
			t.Fatalf("warm table diff diverged from cold:\ncold=%+v\nwarm=%+v", cold.Table, warm.Table)
		}
	})

	t.Run("reverse pure rename tsv to csv stays consistent cold and warm", func(t *testing.T) {
		repo, git, svc := testRepo(t, nil)
		writeFile(t, repo, "items.tsv", "id\tname\tscore\n1\talpha\t10\n2\tbeta\t20\n")
		git("add", "items.tsv")
		git("commit", "-m", "add items.tsv")
		git("mv", "items.tsv", "items.csv")

		cold, err := svc.GetFileDiff(t.Context(), repo, "items.csv", DiffOptions{Staged: true})
		if err != nil {
			t.Fatalf("cold diff: %v", err)
		}
		warm, err := svc.GetFileDiff(t.Context(), repo, "items.csv", DiffOptions{Staged: true})
		if err != nil {
			t.Fatalf("warm diff: %v", err)
		}
		if cold.Kind != model.DiffKindTable || cold.Table == nil || cold.Table.Error != "" || len(cold.Table.Sheets) != 1 {
			t.Fatalf("unexpected cold table diff: %+v", cold)
		}
		sheet := cold.Table.Sheets[0]
		if sheet.Status != "M" || sheet.Modified == 0 {
			t.Fatalf("expected modified sheet for tsv->csv rename, got status=%q modified=%d sheet=%+v", sheet.Status, sheet.Modified, sheet)
		}
		if !reflect.DeepEqual(warm.Table, cold.Table) {
			t.Fatalf("warm table diff diverged from cold:\ncold=%+v\nwarm=%+v", cold.Table, warm.Table)
		}
	})

	t.Run("rename with content change ignores target-ext cache entry for old oid", func(t *testing.T) {
		repo, git, svc := testRepo(t, nil)
		baseCSV := "id,name,score\n1,alpha,10\n2,beta,20\n3,gamma,30\n4,delta,40\n"
		writeFile(t, repo, "items.csv", baseCSV)
		writeFile(t, repo, "warm.tsv", baseCSV)
		git("add", "items.csv", "warm.tsv")
		git("commit", "-m", "add csv and identical tsv")

		oldOID := strings.TrimSpace(git("rev-parse", "HEAD:items.csv"))
		// Warm oldOID in svc.tableCache under ".tsv" via a normal diff of warm.tsv.
		writeFile(t, repo, "warm.tsv", baseCSV+"5,epsilon,50\n")
		if _, err := svc.GetFileDiff(t.Context(), repo, "warm.tsv", DiffOptions{}); err != nil {
			t.Fatalf("warm.tsv diff: %v", err)
		}
		if _, ok := svc.tableCache.get(tableCacheKey{repo: repo, oid: oldOID, ext: ".tsv"}); !ok {
			t.Fatalf("expected oldOID %s to be cached under .tsv", oldOID)
		}
		git("checkout", "--", "warm.tsv")

		// Rename items.csv -> items.tsv with a small edit so Git detects rename with distinct OIDs.
		git("mv", "items.csv", "items.tsv")
		writeFile(t, repo, "items.tsv", strings.Replace(baseCSV, "4,delta,40", "4,delta,45", 1))
		git("add", "items.tsv")
		newOID := strings.TrimSpace(git("rev-parse", ":items.tsv"))
		if newOID == oldOID {
			t.Fatal("expected distinct OIDs for modified rename")
		}

		coldSvc := NewService(svc.runner, nil, svc.hl)
		cold, err := coldSvc.GetFileDiff(t.Context(), repo, "items.tsv", DiffOptions{Staged: true})
		if err != nil {
			t.Fatalf("cold diff: %v", err)
		}
		warmFirst, err := svc.GetFileDiff(t.Context(), repo, "items.tsv", DiffOptions{Staged: true})
		if err != nil {
			t.Fatalf("pre-warmed diff: %v", err)
		}
		warmSecond, err := svc.GetFileDiff(t.Context(), repo, "items.tsv", DiffOptions{Staged: true})
		if err != nil {
			t.Fatalf("second warm diff: %v", err)
		}
		if cold.Table == nil || cold.Table.Error != "" || len(cold.Table.Sheets) != 1 || cold.Table.Sheets[0].Status != "M" {
			t.Fatalf("unexpected cold diff: %+v", cold.Table)
		}
		if !reflect.DeepEqual(warmFirst.Table, cold.Table) {
			t.Fatalf("pre-warmed target-ext cache corrupted old side:\ncold=%+v\nwarm=%+v", cold.Table, warmFirst.Table)
		}
		if !reflect.DeepEqual(warmSecond.Table, cold.Table) {
			t.Fatalf("second warm diff diverged from cold:\ncold=%+v\nwarm=%+v", cold.Table, warmSecond.Table)
		}
	})

	t.Run("rename involving xlsx stays consistent cold and warm", func(t *testing.T) {
		xlsxParts := map[string]string{
			"xl/workbook.xml":            `<workbook xmlns:r="rel"><sheets><sheet name="Table" sheetId="1" r:id="r1"/></sheets></workbook>`,
			"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="r1" Target="worksheets/s1.xml"/></Relationships>`,
			"xl/worksheets/s1.xml": `<worksheet><sheetData>` +
				`<row r="1"><c r="A1" t="inlineStr"><is><t>id</t></is></c><c r="B1" t="inlineStr"><is><t>name</t></is></c></row>` +
				`<row r="2"><c r="A2"><v>1</v></c><c r="B2" t="inlineStr"><is><t>alpha</t></is></c></row>` +
				`</sheetData></worksheet>`,
		}
		xlsxData := workbookBytes(t, xlsxParts)

		t.Run("csv renamed to xlsx preserves parse error cold and warm", func(t *testing.T) {
			repo, git, svc := testRepo(t, nil)
			writeFile(t, repo, "items.csv", "id,name\n1,alpha\n")
			git("add", "items.csv")
			git("commit", "-m", "add items.csv")
			// Warm old CSV oid under .csv first.
			writeFile(t, repo, "items.csv", "id,name\n1,beta\n")
			if _, err := svc.GetFileDiff(t.Context(), repo, "items.csv", DiffOptions{}); err != nil {
				t.Fatalf("warm csv diff: %v", err)
			}
			git("checkout", "--", "items.csv")
			git("mv", "items.csv", "items.xlsx")

			cold, err := svc.GetFileDiff(t.Context(), repo, "items.xlsx", DiffOptions{Staged: true})
			if err != nil {
				t.Fatalf("cold diff: %v", err)
			}
			warm, err := svc.GetFileDiff(t.Context(), repo, "items.xlsx", DiffOptions{Staged: true})
			if err != nil {
				t.Fatalf("warm diff: %v", err)
			}
			if cold.Table == nil || cold.Table.Error == "" {
				t.Fatalf("expected xlsx parse error for csv bytes renamed to .xlsx, got %+v", cold.Table)
			}
			if !reflect.DeepEqual(warm.Table, cold.Table) {
				t.Fatalf("warm csv->xlsx error diverged from cold:\ncold=%+v\nwarm=%+v", cold.Table, warm.Table)
			}
		})

		t.Run("xlsx renamed to csv preserves parse error cold and warm", func(t *testing.T) {
			repo, git, svc := testRepo(t, nil)
			writeFile(t, repo, "sheet.xlsx", string(xlsxData))
			git("add", "sheet.xlsx")
			git("commit", "-m", "add sheet.xlsx")
			// Warm old XLSX oid under .xlsx first.
			changedParts := map[string]string{
				"xl/workbook.xml":            xlsxParts["xl/workbook.xml"],
				"xl/_rels/workbook.xml.rels": xlsxParts["xl/_rels/workbook.xml.rels"],
				"xl/worksheets/s1.xml":       strings.Replace(xlsxParts["xl/worksheets/s1.xml"], "alpha", "beta", 1),
			}
			writeFile(t, repo, "sheet.xlsx", string(workbookBytes(t, changedParts)))
			if _, err := svc.GetFileDiff(t.Context(), repo, "sheet.xlsx", DiffOptions{}); err != nil {
				t.Fatalf("warm xlsx diff: %v", err)
			}
			git("checkout", "--", "sheet.xlsx")
			git("mv", "sheet.xlsx", "sheet.csv")

			cold, err := svc.GetFileDiff(t.Context(), repo, "sheet.csv", DiffOptions{Staged: true})
			if err != nil {
				t.Fatalf("cold diff: %v", err)
			}
			warm, err := svc.GetFileDiff(t.Context(), repo, "sheet.csv", DiffOptions{Staged: true})
			if err != nil {
				t.Fatalf("warm diff: %v", err)
			}
			if cold.Table == nil || cold.Table.Error == "" {
				t.Fatalf("expected utf-8/csv parse error for xlsx bytes renamed to .csv, got %+v", cold.Table)
			}
			if !reflect.DeepEqual(warm.Table, cold.Table) {
				t.Fatalf("warm xlsx->csv error diverged from cold:\ncold=%+v\nwarm=%+v", cold.Table, warm.Table)
			}
		})

		t.Run("valid xlsx to valid csv structured load stays consistent cold and warm", func(t *testing.T) {
			repo, git, svc := testRepo(t, nil)
			writeFile(t, repo, "sheet.xlsx", string(xlsxData))
			git("add", "sheet.xlsx")
			git("commit", "-m", "add valid xlsx")
			git("rm", "sheet.xlsx")
			writeFile(t, repo, "sheet.csv", "id,name\n1,beta\n")
			git("add", "sheet.csv")

			sources := func() (sourcePair, error) {
				return sourcePair{
					old:  fileSource{path: "sheet.xlsx", ref: "HEAD:"},
					next: fileSource{path: "sheet.csv", ref: ":"},
				}, nil
			}
			coldRes := model.FileDiff{Kind: model.DiffKindText, Path: "sheet.csv", OldPath: "sheet.xlsx", Status: "R"}
			if _, ok, err := svc.loadStructured(t.Context(), repo, &coldRes, DiffOptions{Staged: true}, sources); err != nil || !ok {
				t.Fatalf("cold loadStructured: ok=%t err=%v", ok, err)
			}
			warmRes := model.FileDiff{Kind: model.DiffKindText, Path: "sheet.csv", OldPath: "sheet.xlsx", Status: "R"}
			if _, ok, err := svc.loadStructured(t.Context(), repo, &warmRes, DiffOptions{Staged: true}, sources); err != nil || !ok {
				t.Fatalf("warm loadStructured: ok=%t err=%v", ok, err)
			}
			if coldRes.Table == nil || coldRes.Table.Error != "" || len(coldRes.Table.Sheets) != 1 || coldRes.Table.Sheets[0].Modified != 1 {
				t.Fatalf("unexpected valid xlsx->csv table diff: %+v", coldRes.Table)
			}
			if !reflect.DeepEqual(warmRes.Table, coldRes.Table) {
				t.Fatalf("warm valid xlsx->csv diverged from cold:\ncold=%+v\nwarm=%+v", coldRes.Table, warmRes.Table)
			}
		})
	})

	t.Run("same-extension rename still uses skipBlobFetch cache fast-path", func(t *testing.T) {
		repo, git, svc := testRepo(t, nil)
		writeFile(t, repo, "a.csv", "id,name\n1,alpha\n2,beta\n")
		git("add", "a.csv")
		git("commit", "-m", "add a.csv")
		git("mv", "a.csv", "b.csv")

		sources := func() (sourcePair, error) {
			return sourcePair{
				old:  fileSource{path: "a.csv", ref: "HEAD:"},
				next: fileSource{path: "b.csv", ref: ":"},
			}, nil
		}
		coldRes := model.FileDiff{Kind: model.DiffKindText, Path: "b.csv", OldPath: "a.csv", Status: "R"}
		coldLoaded, ok, err := svc.loadStructured(t.Context(), repo, &coldRes, DiffOptions{Staged: true}, sources)
		if err != nil || !ok {
			t.Fatalf("cold loadStructured: ok=%t err=%v", ok, err)
		}
		if coldLoaded.old.data == nil || coldLoaded.next.data == nil {
			t.Fatalf("expected cold load to fetch git blobs, got old=%v next=%v", coldLoaded.old.data != nil, coldLoaded.next.data != nil)
		}

		warmRes := model.FileDiff{Kind: model.DiffKindText, Path: "b.csv", OldPath: "a.csv", Status: "R"}
		warmLoaded, ok, err := svc.loadStructured(t.Context(), repo, &warmRes, DiffOptions{Staged: true}, sources)
		if err != nil || !ok {
			t.Fatalf("warm loadStructured: ok=%t err=%v", ok, err)
		}
		if warmLoaded.old.data != nil || warmLoaded.next.data != nil {
			t.Fatalf("expected warm same-ext rename to skip blob fetch, got old=%dB next=%dB", len(warmLoaded.old.data), len(warmLoaded.next.data))
		}
		if warmRes.Table == nil || warmRes.Table.Error != "" || len(warmRes.Table.Sheets) != 1 || warmRes.Table.Sheets[0].Status != "=" {
			t.Fatalf("unexpected warm same-ext table diff: %+v", warmRes.Table)
		}
		if !reflect.DeepEqual(warmRes.Table, coldRes.Table) {
			t.Fatalf("warm same-ext rename diverged from cold:\ncold=%+v\nwarm=%+v", coldRes.Table, warmRes.Table)
		}
	})
}
