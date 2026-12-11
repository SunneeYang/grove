package app

import (
	"strings"

	"grove/internal/core/model"
)

type TableFormatOption struct {
	Value string
	Title string
}

var TableFormats = []TableFormatOption{
	{Value: "auto", Title: "Auto"},
	{Value: "mova", Title: "Mova 4-row"},
	{Value: "vertical", Title: "Vertical"},
	{Value: "standard", Title: "Standard"},
	{Value: "headerless", Title: "Headerless"},
}

func TableFormatTitle(value string) string {
	for _, format := range TableFormats {
		if value == format.Value {
			return format.Title
		}
	}
	return "Auto"
}

func TableDataRowKey(row *model.TableRow) int {
	if row == nil {
		return 0
	}
	if row.NewRow > 0 {
		return row.NewRow
	}
	return -row.OldRow
}

func ColumnHeaderRows(col model.TableColumn) []string {
	if len(col.HeaderRows) > 0 {
		return col.HeaderRows
	}
	if col.ColumnDesc != "" {
		return append([]string{col.Name}, strings.Split(col.ColumnDesc, "\n")...)
	}
	return []string{col.Name}
}

func ColumnOldHeaderRow(col model.TableColumn, r int) (string, bool) {
	if len(col.OldHeaderRows) == 0 {
		return "", false
	}
	if r >= 0 && r < len(col.OldHeaderRows) {
		return col.OldHeaderRows[r], true
	}
	return "", true
}

func TableMaxHeaderRows(sheet *model.TableSheetDiff) int {
	n := 1
	if sheet == nil {
		return n
	}
	for _, col := range sheet.Columns {
		n = max(n, len(ColumnHeaderRows(col)))
	}
	return n
}

func ComputeChangedColumns(sheet *model.TableSheetDiff) (changed []bool, count int) {
	if sheet == nil {
		return nil, 0
	}
	nCols := len(sheet.Columns)
	changed = make([]bool, nCols)
	remaining := make([]int, 0, nCols)
	for i := range sheet.Columns {
		if sheet.Columns[i].Status != "" {
			changed[i] = true
			count++
		} else {
			remaining = append(remaining, i)
		}
	}
	if len(remaining) == 0 {
		return changed, count
	}
	for i := range sheet.Rows {
		cells := sheet.Rows[i].Cells
		nCells := len(cells)
		for j := 0; j < len(remaining); {
			colIdx := remaining[j]
			if colIdx < nCells && cells[colIdx].Changed {
				changed[colIdx] = true
				count++
				last := len(remaining) - 1
				remaining[j] = remaining[last]
				remaining = remaining[:last]
			} else {
				j++
			}
		}
		if len(remaining) == 0 {
			break
		}
	}
	return changed, count
}
