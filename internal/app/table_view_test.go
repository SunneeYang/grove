package app

import (
	"slices"
	"testing"

	"grove/internal/core/model"
)

func TestTableFormatTitle(t *testing.T) {
	if len(TableFormats) != 5 {
		t.Fatalf("len(TableFormats) = %d, want 5", len(TableFormats))
	}
	for _, opt := range TableFormats {
		if got := TableFormatTitle(opt.Value); got != opt.Title {
			t.Errorf("TableFormatTitle(%q) = %q, want %q", opt.Value, got, opt.Title)
		}
	}
	if got := TableFormatTitle("unknown"); got != "Auto" {
		t.Errorf("TableFormatTitle(unknown) = %q, want Auto", got)
	}
}

func TestTableRowKeyAndHeaders(t *testing.T) {
	if got := TableDataRowKey(nil); got != 0 {
		t.Fatalf("TableDataRowKey(nil) = %d, want 0", got)
	}
	if got := TableDataRowKey(&model.TableRow{OldRow: 4, NewRow: 7}); got != 7 {
		t.Fatalf("TableDataRowKey(new=7) = %d, want 7", got)
	}
	if got := TableDataRowKey(&model.TableRow{OldRow: 4, NewRow: 0}); got != -4 {
		t.Fatalf("TableDataRowKey(removed old=4) = %d, want -4", got)
	}

	colHeaderRows := model.TableColumn{Name: "id", HeaderRows: []string{"ID", "int", "client"}}
	if got := ColumnHeaderRows(colHeaderRows); !slices.Equal(got, []string{"ID", "int", "client"}) {
		t.Fatalf("ColumnHeaderRows(HeaderRows) = %v", got)
	}
	colDesc := model.TableColumn{Name: "hp", ColumnDesc: "Health\nMax"}
	if got := ColumnHeaderRows(colDesc); !slices.Equal(got, []string{"hp", "Health", "Max"}) {
		t.Fatalf("ColumnHeaderRows(ColumnDesc) = %v", got)
	}
	colPlain := model.TableColumn{Name: "name"}
	if got := ColumnHeaderRows(colPlain); !slices.Equal(got, []string{"name"}) {
		t.Fatalf("ColumnHeaderRows(plain) = %v", got)
	}

	if v, ok := ColumnOldHeaderRow(colPlain, 0); v != "" || ok {
		t.Fatalf("ColumnOldHeaderRow(empty) = (%q,%v), want (\"\",false)", v, ok)
	}
	colOld := model.TableColumn{OldHeaderRows: []string{"old_name", "string"}}
	if v, ok := ColumnOldHeaderRow(colOld, 1); v != "string" || !ok {
		t.Fatalf("ColumnOldHeaderRow(1) = (%q,%v), want (\"string\",true)", v, ok)
	}
	if v, ok := ColumnOldHeaderRow(colOld, 5); v != "" || !ok {
		t.Fatalf("ColumnOldHeaderRow(5) = (%q,%v), want (\"\",true)", v, ok)
	}
	if v, ok := ColumnOldHeaderRow(colOld, -1); v != "" || !ok {
		t.Fatalf("ColumnOldHeaderRow(-1) = (%q,%v), want (\"\",true)", v, ok)
	}

	if got := TableMaxHeaderRows(nil); got != 1 {
		t.Fatalf("TableMaxHeaderRows(nil) = %d, want 1", got)
	}
	sheet := &model.TableSheetDiff{Columns: []model.TableColumn{colPlain, colDesc, colHeaderRows}}
	if got := TableMaxHeaderRows(sheet); got != 3 {
		t.Fatalf("TableMaxHeaderRows = %d, want 3", got)
	}
}

func TestComputeChangedColumns(t *testing.T) {
	if changed, count := ComputeChangedColumns(nil); changed != nil || count != 0 {
		t.Fatalf("ComputeChangedColumns(nil) = (%v,%d), want (nil,0)", changed, count)
	}

	sheet := &model.TableSheetDiff{
		Columns: []model.TableColumn{
			{Name: "id"},
			{Name: "added_col", Status: "+"},
			{Name: "removed_col", Status: "-"},
			{Name: "unchanged"},
			{Name: "edited"},
			{Name: "tail_col"},
		},
		Rows: []model.TableRow{
			{
				Status: "~",
				Moved:  true,
				Cells: []model.TableCell{
					{Old: "1", New: "1", Changed: false},
					{New: "x", Changed: true},
					{Old: "y", Changed: true},
					{Old: "same", New: "same", Changed: false},
					{Old: "old", New: "new", Changed: true},
					// Intentionally omit tail_col to verify bounds safety on ragged rows.
				},
			},
		},
	}

	changed, count := ComputeChangedColumns(sheet)
	want := []bool{false, true, true, false, true, false}
	if count != 3 || !slices.Equal(changed, want) {
		t.Fatalf("ComputeChangedColumns = (%v,%d), want (%v,3)", changed, count, want)
	}

	// Early exit when all columns are changed by status or cells.
	allChangedSheet := &model.TableSheetDiff{
		Columns: []model.TableColumn{{Name: "a", Status: "+"}, {Name: "b"}},
		Rows: []model.TableRow{
			{Cells: []model.TableCell{{}, {Changed: true}}},
			{Cells: []model.TableCell{{}, {}}},
		},
	}
	changed2, count2 := ComputeChangedColumns(allChangedSheet)
	if count2 != 2 || !slices.Equal(changed2, []bool{true, true}) {
		t.Fatalf("all changed = (%v,%d), want ([true true],2)", changed2, count2)
	}
}
