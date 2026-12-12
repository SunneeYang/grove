package diff

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// Each nonempty sheet in this fixture has distinct XML. Reused sheets share
// their backing rows, so we can count parses without global parser hooks.
func worksheetCounts(old, next []tableSheet) (parses, rows int) {
	for i, sheet := range old {
		parses++
		rows += len(sheet.rows)
		if &sheet.rows[0] != &next[i].rows[0] {
			parses++
			rows += len(next[i].rows)
		}
	}
	return parses, rows
}

func TestXLSXSharedStringMatrix(t *testing.T) {
	for _, mode := range sharedStringCases {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			oldData, newData := buildMultiSheetXLSXPair(t, 20, 24, 10, mode)
			old, next, err := readXLSXPair(ctx, oldData, newData)
			if err != nil {
				t.Fatal(err)
			}
			wantOld, err := readXLSX(ctx, oldData)
			if err != nil {
				t.Fatal(err)
			}
			wantNew, err := readXLSX(ctx, newData)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(old, wantOld) || !reflect.DeepEqual(next, wantNew) {
				t.Fatal("paired parse differs from independent workbook reads")
			}
			wantParses := 40
			if mode == "Identical" || mode == "Append" {
				wantParses = 21
			}
			if parses, rows := worksheetCounts(old, next); parses != wantParses || rows != wantParses*25 {
				t.Errorf("parsed %d sheets / %d rows, want %d / %d", parses, rows, wantParses, wantParses*25)
			}
			for _, opts := range []TableDiffOptions{{}, {AlignByRow: true}, {Keys: []string{"id", "col_1"}}} {
				want, err := compareTables(ctx, wantOld, wantNew, opts)
				if err != nil {
					t.Fatal(err)
				}
				got, err := compareTables(ctx, old, next, opts)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("diff differs from independent reads for %+v: %v", opts, err)
				}
				for _, sheet := range got {
					if len(sheet.Rows) < 24 {
						t.Fatalf("incomplete full view for %s: %d rows", sheet.Name, len(sheet.Rows))
					}
				}
			}
		})
	}
}

func TestXLSXAppendGuards(t *testing.T) {
	// Repeated references must each consume the new workbook's budgets.
	pair := func(body string, copies int) ([]byte, []byte) {
		parts := map[string]string{
			"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="r1" Target="worksheets/s.xml"/></Relationships>`,
			"xl/worksheets/s.xml":        "<worksheet><sheetData>" + body + "</sheetData></worksheet>",
		}
		book := func(n int, extra string) []byte {
			var wb strings.Builder
			wb.WriteString(`<workbook xmlns:r="rel"><sheets>`)
			for i := range n {
				fmt.Fprintf(&wb, `<sheet name="S%d" r:id="r1"/>`, i)
			}
			parts["xl/workbook.xml"] = wb.String() + "</sheets></workbook>"
			parts["xl/sharedStrings.xml"] = "<sst><si><t>a&amp;b</t></si>" + extra + "</sst>"
			return workbookBytes(t, parts)
		}
		return book(1, ""), book(copies, "<si><t>added</t></si>")
	}
	checkError := func(body string, copies int, want string) {
		t.Helper()
		a, b := pair(body, copies)
		if _, _, err := readXLSXPair(t.Context(), a, b); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("expected %q, got %v", want, err)
		}
	}
	checkError(`<row><c t="s"><v>1</v></c></row>`, 1, "invalid shared string index")
	checkError(`<row><c><v><b></i></v></c></row>`, 1, "closed by")
	checkError(strings.Repeat(" ", maxWorkbookXMLBytes/maxWorkbookSheets), maxWorkbookSheets, "size limit")
	var wide strings.Builder
	for i := 1; i <= maxTableCells/(2*maxTableColumns)+1; i++ {
		fmt.Fprintf(&wide, `<row><c r="XFD%d" t="s"><v>0</v></c></row>`, i)
	}
	checkError(wide.String(), 2, "excessive XLSX cells")
	a, b := pair(`<row><c t="s"><v>0</v></c></row>`, 1)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := readXLSXPair(ctx, a, b); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled pair: %v", err)
	}
}
