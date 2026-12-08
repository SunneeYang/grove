package views

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"
)

func tableDiffView(p theme.Palette, vm ViewModel, diff *model.FileDiff, act Actions, activeSheet *ui.Signal[string]) {
	table := diff.Table
	raw := ui.NewSignal(0)
	if len(diff.Hunks) > 0 {
		ui.Row().Style(s.Width(s.Fill), s.Padding(3, 8), s.Justify(s.End), s.NoShrink(true), s.Background(p.BgPane)).Children(func() {
			segmentedControl(func() theme.Palette { return p }, []string{"Table", "Raw Text"}, raw.Get, false, raw.Set)
		})
	}
	first := slices.IndexFunc(table.Sheets, func(sheet model.TableSheetDiff) bool { return sheet.Status != "=" })
	selected := slices.IndexFunc(table.Sheets, func(sheet model.TableSheetDiff) bool { return sheet.Name == activeSheet.Peek() })
	if selected < 0 {
		selected = max(first, 0)
	}
	sheetSelected := ui.NewSignal(selected)
	ui.DynamicOn(raw.Get, func(mode int) {
		if mode == 1 {
			textDiffView(p, vm, diff, act, nil, nil, nil)
			return
		}
		diffHeader(p, diff, nil)
		if table.TooLarge {
			detail := FormatBytes(table.OldBytes) + " → " + FormatBytes(table.NewBytes)
			structuredDiffProtection(p, vm, diff.Path, "Table exceeds 16 MiB", detail, act)
			return
		}
		if table.Error != "" {
			structuredDiffProtection(p, vm, diff.Path, "Table preview unavailable", table.Error, act)
			return
		}
		if len(table.Sheets) == 0 {
			EmptyState(p, "No worksheets", "This file has no cells to compare.")
			return
		}
		ui.Box().Style(s.Width(s.Fill), s.NoShrink(true), s.Overflow(s.ScrollX), s.Padding(4, 8)).Children(func() {
			ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
				for i, sheet := range table.Sheets {
					label := sheet.Name
					if sheet.Status != "=" {
						label += "  " + tableStatusMark(sheet.Status)
					}
					tableChip(p, label, func() bool { return sheetSelected.Get() == i }, func() {
						activeSheet.Set(sheet.Name)
						sheetSelected.Set(i)
					})
				}
			})
		})
		ui.DynamicOn(sheetSelected.Get, func(i int) {
			tableSheetView(p, &table.Sheets[i], vm, act)
		})
	})
}

func tableChip(p theme.Palette, label string, active func() bool, click func()) {
	actionButton(func() theme.Palette { return p }, label, func() ButtonVariant { return BtnSecondary }, func() bool { return false }, click).
		AccessSelected(active).Style(s.NoShrink(true), s.Height(max(20, p.SearchHeight-4)), s.Background(func() s.Color {
		if active() {
			return p.AccentSubtle
		}
		return p.BgControl
	}))
}

var tableFormats = []struct{ value, title string }{
	{"auto", "Auto"}, {"mova", "Mova 4-row"}, {"vertical", "Vertical"}, {"standard", "Standard"}, {"headerless", "Headerless"},
}

func tableFormatTitle(value string) string {
	for _, format := range tableFormats {
		if value == format.value {
			return format.title
		}
	}
	return "Auto"
}

func tableSheetView(p theme.Palette, sheet *model.TableSheetDiff, vm ViewModel, act Actions) {
	hasChange := sheet.Added+sheet.Removed+sheet.Modified+sheet.Moved > 0
	changed := ui.NewSignal(hasChange)
	ui.Row().Style(s.Width(s.Fill), s.Padding(2, 8, 6, 8), s.Gap(4), s.Wrap(true), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		tableChip(p, "Changed Only", changed.Get, func() { changed.Set(!changed.Get()) })
		tableDiffOptions(p, sheet, vm, act)
		Badge(p, fmt.Sprintf("+%d", sheet.Added), p.Added, p.AddedBg).Tooltip("Added rows")
		Badge(p, fmt.Sprintf("−%d", sheet.Removed), p.Removed, p.RemovedBg).Tooltip("Removed rows")
		Badge(p, fmt.Sprintf("~%d", sheet.Modified), p.HealthWarn, p.HealthWarn.Alpha(.14)).Tooltip("Modified rows")
		Badge(p, fmt.Sprintf("↕%d", sheet.Moved), p.Accent, p.AccentSubtle).Tooltip("Moved rows")
		if n := len(sheet.AddedColumns); n > 0 {
			Badge(p, fmt.Sprintf("+%d columns", n), p.Added, p.AddedBg)
		}
		if n := len(sheet.RemovedColumns); n > 0 {
			Badge(p, fmt.Sprintf("−%d columns", n), p.Removed, p.RemovedBg)
		}
	})
	ui.DynamicOn(changed.Get, func(only bool) {
		tableRows(p, sheet, only)
	})
}

func tableDiffOptions(p theme.Palette, sheet *model.TableSheetDiff, vm ViewModel, act Actions) {
	format := vm.TableFormat
	if format == "" {
		format = "auto"
	}
	key := sheet.KeyColumn
	if key == "" {
		key = "Row #"
	}
	if act.SetTableDiffOptions == nil {
		Badge(p, tableFormatTitle(sheet.HeaderMode), p.TextSecondary, p.BgControl)
		Badge(p, "Key: "+key, p.TextSecondary, p.BgControl)
		return
	}
	style := s.Of(s.Height(max(20, p.SearchHeight-4)), s.FontSize(p.FontCaption), s.NoShrink(true))
	ui.PopoverMenuButton("Format: "+tableFormatTitle(format), func(m *ui.Menu) {
		for _, item := range tableFormats {
			m.Item(item.title).Radio(item.value == format).OnClick(func() {
				if item.value != format {
					act.SetTableDiffOptions(item.value, nil, vm.TableAlignByRow)
				}
			})
		}
	}, toolbarMenu(p)).Style(style).Tooltip("Detected format: " + tableFormatTitle(sheet.HeaderMode))
	ui.PopoverMenuButton("Key: "+key, func(m *ui.Menu) {
		m.Item("Auto").Radio(!vm.TableAlignByRow && len(vm.TableKeys) == 0).OnClick(func() {
			act.SetTableDiffOptions(format, nil, false)
		})
		m.Item("Row # (Position)").Radio(vm.TableAlignByRow).OnClick(func() {
			act.SetTableDiffOptions(format, nil, true)
		})
		m.Separator()
		for _, column := range sheet.Columns {
			name := column.Name
			index := slices.Index(vm.TableKeys, name)
			m.Item(name).Checked(index >= 0).OnClick(func() {
				keys := slices.Clone(vm.TableKeys)
				if index >= 0 {
					keys = slices.Delete(keys, index, index+1)
				} else {
					keys = append(keys, name)
				}
				act.SetTableDiffOptions(format, keys, false)
			})
		}
	}, toolbarMenu(p)).Style(style).Tooltip(key)
}

func tableRows(p theme.Palette, sheet *model.TableSheetDiff, only bool) {
	rows := make([]*model.TableRow, 0, len(sheet.Rows))
	for i := range sheet.Rows {
		row := &sheet.Rows[i]
		if !only || row.Status != "=" || row.Moved {
			rows = append(rows, row)
		}
	}
	label := sheet.KeyColumn
	if label == "" {
		label = "Row"
	}
	columns := []ui.TableColumn{{Title: label, ID: "row", Width: 100, Fixed: true, Frozen: true, RowHeader: true}}
	for i, col := range sheet.Columns {
		columns = append(columns, ui.TableColumn{Title: col.Name, ID: fmt.Sprint(i), Width: 156, Fixed: true})
	}
	// MyGo's table is a virtual List with a sticky, horizontally synced header.
	grid := ui.Table(rows, func(row *model.TableRow) int {
		if row.NewRow > 0 {
			return row.NewRow
		}
		return -row.OldRow
	}, columns, func(row *model.TableRow, col int) {
		if col == 0 {
			label, tip, status := tableRowLabel(row)
			tableValue(p, label, tip, status, true)
			return
		}
		if col > len(row.Cells) {
			return
		}
		cell := row.Cells[col-1]
		value, status := tableCellLabel(row.Status, sheet.Columns[col-1].Status, cell)
		tableValue(p, value, value, status, false)
	}).VirtualColumns().RowHeight(max(26, p.SearchHeight+2)).HeaderCell(func(header ui.Element, i int) {
		tip, status := columns[i].Title, ""
		if i > 0 {
			col := sheet.Columns[i-1]
			status = col.Status
			if col.ColumnDesc != "" {
				tip += "\n" + col.ColumnDesc
			}
		}
		_, bg := tableStatusColor(p, status, p.BgPane)
		header.Tooltip(tip).Style(s.Background(bg), s.BorderWidth(0, 1, 0, 0), s.BorderColor(p.BorderHairline))
	}).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(p.BgCanvas))
	grid.Rows.Overscan(4)
	if len(rows) == 0 {
		grid.Label("No rows to show")
	}
}

func tableRowLabel(row *model.TableRow) (label, tip, status string) {
	label, status = row.Key, row.Status
	if row.Moved && status == "=" {
		status = "moved"
	}
	mark := tableStatusMark(status)
	if row.Moved && status != "moved" {
		mark += " ↕"
	}
	if mark != "" {
		label = mark + "  " + label
	}
	tip = label
	switch {
	case row.OldRow > 0 && row.NewRow > 0:
		tip += fmt.Sprintf("  (%d → %d)", row.OldRow, row.NewRow)
	case row.OldRow > 0:
		tip += fmt.Sprintf("  (row %d)", row.OldRow)
	case row.NewRow > 0:
		tip += fmt.Sprintf("  (row %d)", row.NewRow)
	}
	return label, tip, status
}

func tableCellLabel(rowStatus, columnStatus string, cell model.TableCell) (string, string) {
	if !cell.Changed {
		return cell.New, ""
	}
	switch rowStatus {
	case "A":
		return cell.New, "A"
	case "D":
		return cell.Old, "D"
	}
	old, next := cell.Old, cell.New
	if old == "" {
		old = "⟨empty⟩"
	}
	if next == "" {
		next = "⟨empty⟩"
	}
	status := "M"
	if columnStatus == "A" || columnStatus == "D" {
		status = columnStatus
	}
	return old + " → " + next, status
}

func tableValue(p theme.Palette, value, tip, status string, strong bool) {
	weight := s.Regular
	if strong {
		weight = s.Semibold
	}
	fg, bg := tableStatusColor(p, status, p.BgCanvas)
	ui.Text(value).Tooltip(tip).Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(1, 3), s.Radius(3),
		s.SingleLine(true), s.Ellipsis("…"), s.FontSize(p.FontCaption), s.FontWeight(weight), s.TextColor(fg), s.Background(bg))
}

func tableStatusMark(status string) string {
	switch status {
	case "A":
		return "+"
	case "D":
		return "−"
	case "M":
		return "~"
	case "moved":
		return "↕"
	default:
		return ""
	}
}

func tableStatusColor(p theme.Palette, status string, background s.Color) (s.Color, s.Color) {
	switch status {
	case "A":
		return p.Added, p.AddedBg
	case "D":
		return p.Removed, p.RemovedBg
	case "M":
		return p.TextPrimary, p.HealthWarn.Alpha(.14)
	case "moved":
		return p.Accent, p.AccentSubtle
	default:
		return p.TextPrimary, background
	}
}
