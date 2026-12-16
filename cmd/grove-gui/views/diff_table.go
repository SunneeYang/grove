package views

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"
)

func tableDiffView(p theme.Palette, vm ViewModel, diff *model.FileDiff, act Actions, read func() *ViewModel, activeSheet *ui.Signal[string], raw *ui.Signal[int]) {
	table := diff.Table
	if raw == nil {
		raw = ui.NewSignal(0)
	}
	first := slices.IndexFunc(table.Sheets, func(sheet model.TableSheetDiff) bool { return sheet.Status != "=" })
	selected := slices.IndexFunc(table.Sheets, func(sheet model.TableSheetDiff) bool { return sheet.Name == activeSheet.Peek() })
	if selected < 0 {
		selected = max(first, 0)
	}
	sheetSelected := ui.NewSignal(selected)
	modeToggle := func(cp theme.Palette) {
		if len(diff.Hunks) == 0 {
			return
		}
		cp.FontCaption = min(cp.FontCaption, 11)
		segmentedControl(func() theme.Palette { return cp }, []string{"Table", "Raw Text"}, raw.Get, false, raw.Set).Style(s.Padding(1))
	}
	ui.DynamicOn(raw.Get, func(mode int) {
		if mode == 1 && len(diff.Hunks) > 0 {
			textDiffViewWithExtra(p, vm, diff, act, read, nil, nil, nil, modeToggle)
			return
		}
		var controls func()
		if len(diff.Hunks) > 0 {
			controls = func() { modeToggle(p) }
		}
		diffHeader(p, diff, controls, act)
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

var tableFormats = app.TableFormats

func tableFormatTitle(value string) string { return app.TableFormatTitle(value) }

type tableCellRef struct {
	valid     bool
	rowKey    int
	rowIdx    int // original index into sheet.Rows (-1 for header rows)
	colIdx    int // original index into sheet.Columns
	headerRow int // -1 for data row, >=0 for extra header row
}

type tableViewMode struct {
	changedRows bool
	changedCols bool
	showHeaders bool
}

func tableSheetView(p theme.Palette, sheet *model.TableSheetDiff, vm ViewModel, act Actions) {
	hasChange := sheet.Added+sheet.Removed+sheet.Modified+sheet.Moved > 0
	maxHeaderRows := tableMaxHeaderRows(sheet)
	changedColSet, changedColsCount := computeChangedColumns(sheet)
	canFilterCols := len(sheet.Columns) > 1 && changedColsCount > 0 && changedColsCount < len(sheet.Columns)

	changed := ui.NewSignal(hasChange)
	changedCols := ui.NewSignal(false)
	showHeaders := ui.NewSignal(maxHeaderRows > 1)
	selectedCell := ui.NewSignal(tableCellRef{})

	ui.Row().Style(s.Width(s.Fill), s.Padding(2, 8, 6, 8), s.Gap(4), s.Wrap(true), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		tableChip(p, "Changed Only", changed.Get, func() {
			selectedCell.Set(tableCellRef{})
			changed.Set(!changed.Get())
		})
		if canFilterCols {
			tableChip(p, fmt.Sprintf("Changed Cols (%d/%d)", changedColsCount, len(sheet.Columns)), changedCols.Get, func() {
				selectedCell.Set(tableCellRef{})
				changedCols.Set(!changedCols.Get())
			})
		}
		if maxHeaderRows > 1 {
			label := fmt.Sprintf("%d-Row Header", maxHeaderRows)
			tableChip(p, label, showHeaders.Get, func() { showHeaders.Set(!showHeaders.Get()) })
		}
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
	ui.DynamicOn(func() tableViewMode {
		return tableViewMode{changed.Get(), changedCols.Get(), showHeaders.Get()}
	}, func(mode tableViewMode) {
		tableRows(p, sheet, mode, changedColSet, selectedCell)
	})
	ui.DynamicOn(selectedCell.Get, func(sel tableCellRef) {
		if !sel.valid {
			return
		}
		tableCellInspector(p, sheet, sel, act, func() { selectedCell.Set(tableCellRef{}) })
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
	ui.MenuButton("Format: "+tableFormatTitle(format), func(m *ui.Menu) {
		for _, item := range tableFormats {
			m.Item(item.Title).Radio(item.Value == format).OnClick(func() {
				if item.Value != format {
					act.SetTableDiffOptions(item.Value, nil, vm.TableAlignByRow)
				}
			})
		}
	}).Style(style).Tooltip("Detected format: " + tableFormatTitle(sheet.HeaderMode))
	ui.MenuButton("Key: "+key, func(m *ui.Menu) {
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
	}).Style(style).Tooltip(key)
}

type tableDisplayRow struct {
	key        int
	rowIdx     int // original index into sheet.Rows (-1 for header rows)
	headerRow  int // -1 for data row; 0..N-1 for extra header metadata rows (skipping sheet.HeaderNameRow)
	lastHeader bool
	data       *model.TableRow
}

func tableDataRowKey(row *model.TableRow) int { return app.TableDataRowKey(row) }

func columnHeaderRows(col model.TableColumn) []string { return app.ColumnHeaderRows(col) }

func columnOldHeaderRow(col model.TableColumn, r int) (string, bool) {
	return app.ColumnOldHeaderRow(col, r)
}

func tableMaxHeaderRows(sheet *model.TableSheetDiff) int {
	n := 1
	if sheet == nil {
		return n
	}
	for i := range sheet.Columns {
		col := &sheet.Columns[i]
		if len(col.HeaderRows) > 0 {
			n = max(n, len(col.HeaderRows))
		} else if col.ColumnDesc != "" {
			n = max(n, 2+strings.Count(col.ColumnDesc, "\n"))
		}
	}
	return n
}

type changedColsKey struct {
	sheet   *model.TableSheetDiff
	nCols   int
	nRows   int
	colPtr  *model.TableColumn
	rowPtr  *model.TableRow
	added   int
	removed int
	mod     int
	moved   int
}

func makeChangedColsKey(sheet *model.TableSheetDiff) changedColsKey {
	key := changedColsKey{
		sheet:   sheet,
		nCols:   len(sheet.Columns),
		nRows:   len(sheet.Rows),
		added:   sheet.Added,
		removed: sheet.Removed,
		mod:     sheet.Modified,
		moved:   sheet.Moved,
	}
	if len(sheet.Columns) > 0 {
		key.colPtr = &sheet.Columns[0]
	}
	if len(sheet.Rows) > 0 {
		key.rowPtr = &sheet.Rows[0]
	}
	return key
}

type changedColsEntry struct {
	key     changedColsKey
	changed []bool
	count   int
}

var (
	changedColsMu    sync.Mutex
	changedColsCache [8]changedColsEntry
	changedColsNext  int
)

func computeChangedColumns(sheet *model.TableSheetDiff) ([]bool, int) {
	if sheet == nil {
		return nil, 0
	}
	key := makeChangedColsKey(sheet)
	changedColsMu.Lock()
	for i := range changedColsCache {
		if changedColsCache[i].key == key && changedColsCache[i].changed != nil {
			res, count := changedColsCache[i].changed, changedColsCache[i].count
			changedColsMu.Unlock()
			return res, count
		}
	}
	changedColsMu.Unlock()

	changed, count := computeChangedColumnsUncached(sheet)

	changedColsMu.Lock()
	changedColsCache[changedColsNext] = changedColsEntry{key: key, changed: changed, count: count}
	changedColsNext = (changedColsNext + 1) % len(changedColsCache)
	changedColsMu.Unlock()
	return changed, count
}

func computeChangedColumnsUncached(sheet *model.TableSheetDiff) ([]bool, int) {
	return app.ComputeChangedColumns(sheet)
}

type tableLayoutKey struct {
	sheet       changedColsKey
	mode        tableViewMode
	fontCaption float32
}

type tableLayout struct {
	visibleCols  []int
	displayRows  []tableDisplayRow
	keyW         float32
	colWidths    []float32
	maxHeaders   int
	dataRowCount int
}

type tableLayoutEntry struct {
	key    tableLayoutKey
	layout *tableLayout
}

var (
	tableLayoutMu    sync.Mutex
	tableLayoutCache [8]tableLayoutEntry
	tableLayoutNext  int
)

func computeTableLayout(sheet *model.TableSheetDiff, mode tableViewMode, changedCols []bool, fontCaption float32) *tableLayout {
	key := tableLayoutKey{
		sheet:       makeChangedColsKey(sheet),
		mode:        mode,
		fontCaption: fontCaption,
	}
	tableLayoutMu.Lock()
	for i := range tableLayoutCache {
		if tableLayoutCache[i].layout != nil && tableLayoutCache[i].key == key {
			res := tableLayoutCache[i].layout
			tableLayoutMu.Unlock()
			return res
		}
	}
	tableLayoutMu.Unlock()

	layout := computeTableLayoutUncached(sheet, mode, changedCols, fontCaption)

	tableLayoutMu.Lock()
	tableLayoutCache[tableLayoutNext] = tableLayoutEntry{key: key, layout: layout}
	tableLayoutNext = (tableLayoutNext + 1) % len(tableLayoutCache)
	tableLayoutMu.Unlock()
	return layout
}

func computeTableLayoutUncached(sheet *model.TableSheetDiff, mode tableViewMode, changedCols []bool, fontCaption float32) *tableLayout {
	rowCap := len(sheet.Rows)
	if mode.changedRows {
		rowCap = min(len(sheet.Rows), sheet.Added+sheet.Removed+sheet.Modified+sheet.Moved)
	}
	dataRows := make([]*model.TableRow, 0, rowCap)
	dataRowIdxs := make([]int, 0, rowCap)
	for i := range sheet.Rows {
		row := &sheet.Rows[i]
		if !mode.changedRows || row.Status != "=" || row.Moved {
			dataRows = append(dataRows, row)
			dataRowIdxs = append(dataRowIdxs, i)
		}
	}
	visibleCols := make([]int, 0, len(sheet.Columns))
	for i := range sheet.Columns {
		if !mode.changedCols || (i < len(changedCols) && changedCols[i]) {
			visibleCols = append(visibleCols, i)
		}
	}
	if len(visibleCols) == 0 {
		for i := range sheet.Columns {
			visibleCols = append(visibleCols, i)
		}
	}

	maxHeaders := tableMaxHeaderRows(sheet)
	displayRows := make([]tableDisplayRow, 0, len(dataRows)+maxHeaders)
	if mode.showHeaders && maxHeaders > 1 {
		metaRows := make([]int, 0, maxHeaders)
		for r := range maxHeaders {
			if r != sheet.HeaderNameRow {
				metaRows = append(metaRows, r)
			}
		}
		for i, r := range metaRows {
			displayRows = append(displayRows, tableDisplayRow{
				key:        -1_000_000 - r,
				rowIdx:     -1,
				headerRow:  r,
				lastHeader: i == len(metaRows)-1,
			})
		}
	}
	for idx, row := range dataRows {
		displayRows = append(displayRows, tableDisplayRow{
			key:       tableDataRowKey(row),
			rowIdx:    dataRowIdxs[idx],
			headerRow: -1,
			data:      row,
		})
	}

	keyW, colWidths := computeTableColumnWidths(sheet, visibleCols, dataRows, fontCaption)
	return &tableLayout{
		visibleCols:  visibleCols,
		displayRows:  displayRows,
		keyW:         keyW,
		colWidths:    colWidths,
		maxHeaders:   maxHeaders,
		dataRowCount: len(dataRows),
	}
}

// columnStickySubtitle picks a concise secondary identifier from the other Mova header rows
// (preferring human descriptions/names over type/export scope tokens) so scrolled tables stay readable.
func columnStickySubtitle(col model.TableColumn, nameRow int) string {
	if len(col.HeaderRows) == 0 && col.ColumnDesc == "" {
		return ""
	}
	return columnStickySubtitleFromRows(col.Name, columnHeaderRows(col), nameRow)
}

func columnStickySubtitleFromRows(name string, rows []string, nameRow int) string {
	if len(rows) <= 1 {
		return ""
	}
	fallback := ""
	for r, cell := range rows {
		if r == nameRow {
			continue
		}
		v := strings.TrimSpace(cell)
		if v == "" || v == name {
			continue
		}
		if fallback == "" {
			fallback = v
		}
		if !isHeaderScopeOrTypeToken(v) {
			return v
		}
	}
	return fallback
}

func isHeaderScopeOrTypeToken(v string) bool {
	token := strings.TrimRight(strings.TrimSpace(v), "[]?")
	if i := strings.IndexAny(token, "<{("); i >= 0 {
		token = strings.TrimSpace(token[:i])
	}
	if len(token) == 0 || len(token) > 7 {
		return false
	}
	switch strings.ToLower(token) {
	case "all", "client", "server", "none", "both", "c", "s", "cs", "sc",
		"int", "integer", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64",
		"float", "float32", "float64", "string", "bool", "boolean", "long", "short", "double", "number",
		"array", "map", "json", "list", "dict", "enum", "byte":
		return true
	}
	return false
}

func visualTextUnits(text string) int {
	best, units := 0, 0
	for i := 0; i < len(text); {
		b := text[i]
		if b < utf8.RuneSelf {
			if b == '\n' {
				if units > best {
					best = units
				}
				units = 0
			} else {
				units++
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		if r >= 0x1100 {
			units += 2
		} else {
			units++
		}
		i += size
	}
	return max(best, units)
}

func computeTableColumnWidths(sheet *model.TableSheetDiff, visibleCols []int, rows []*model.TableRow, fontSize float32) (float32, []float32) {
	unitPx := max(float32(6.5), fontSize*0.62)
	keyUnits := visualTextUnits(sheet.KeyColumn)
	if keyUnits == 0 {
		keyUnits = 4
	}
	sample := min(len(rows), 200)
	for i := range sample {
		label, _ := tableRowDisplayLabel(rows[i])
		keyUnits = max(keyUnits, visualTextUnits(label))
	}
	keyWidth := min(float32(220), max(float32(92), float32(keyUnits)*unitPx+26))

	widths := make([]float32, len(visibleCols))
	for i, colIdx := range visibleCols {
		col := sheet.Columns[colIdx]
		nameUnits := visualTextUnits(col.Name)
		units := nameUnits
		if len(col.HeaderRows) > 0 || col.ColumnDesc != "" {
			headerRows := columnHeaderRows(col)
			if sub := columnStickySubtitleFromRows(col.Name, headerRows, sheet.HeaderNameRow); sub != "" {
				units = max(units, nameUnits+visualTextUnits(sub)+2)
			}
			for _, h := range headerRows {
				units = max(units, visualTextUnits(h))
			}
		}
		hasModified := false
		for r := range sample {
			if colIdx >= len(rows[r].Cells) {
				continue
			}
			cell := rows[r].Cells[colIdx]
			if cell.Changed && rows[r].Status == "M" {
				hasModified = true
				units = max(units, visualTextUnits(cell.Old)+2, visualTextUnits(cell.New)+2)
			} else {
				val := cell.New
				if rows[r].Status == "D" {
					val = cell.Old
				}
				units = max(units, visualTextUnits(val))
			}
		}
		capW := float32(340)
		if hasModified {
			capW = 380
		}
		widths[i] = min(capW, max(float32(96), float32(units)*unitPx+28))
	}
	return keyWidth, widths
}

func tableRows(p theme.Palette, sheet *model.TableSheetDiff, mode tableViewMode, changedCols []bool, selectedCell *ui.Signal[tableCellRef]) {
	layout := computeTableLayout(sheet, mode, changedCols, p.FontCaption)
	visibleCols := layout.visibleCols
	displayRows := layout.displayRows

	label := sheet.KeyColumn
	if label == "" {
		label = "Row"
	}
	columns := make([]ui.TableColumn, 0, len(visibleCols)+1)
	columns = append(columns, ui.TableColumn{
		Title: label, ID: "row", Width: layout.keyW, MinWidth: 80, MaxWidth: 320, Frozen: true, RowHeader: true,
	})
	for i, colIdx := range visibleCols {
		col := sheet.Columns[colIdx]
		columns = append(columns, ui.TableColumn{
			Title: col.Name, ID: strconv.Itoa(colIdx), Width: layout.colWidths[i], MinWidth: 88, MaxWidth: 720,
		})
	}

	sel := ui.NewSelector(selectedCell)
	toggleSelect := func(ref tableCellRef) {
		if selectedCell.Peek() == ref {
			selectedCell.Set(tableCellRef{})
		} else {
			selectedCell.Set(ref)
		}
	}

	// Only virtualize columns on very wide sheets (>64 columns): MyGo's VirtualColumns mounts non-frozen
	// cells lazily during Place() after ContentSize() has already measured row height, which clips tall
	// RowHeight(0) rows on first paint. Normal sheets virtualize rows only so Frame 1 heights are exact.
	grid := ui.Table(displayRows, func(row tableDisplayRow) int { return row.key }, columns, func(row tableDisplayRow, col int) {
		if row.headerRow >= 0 {
			tableHeaderMetaCell(p, sheet, visibleCols, row, col, sel, toggleSelect)
			return
		}
		if col == 0 {
			lbl, tip, status := tableRowLabel(row.data)
			tableValue(p, lbl, tip, status, true, nil, nil)
			return
		}
		origCol := visibleCols[col-1]
		if origCol >= len(row.data.Cells) {
			return
		}
		cell := row.data.Cells[origCol]
		ref := tableCellRef{valid: true, rowKey: row.key, rowIdx: row.rowIdx, colIdx: origCol, headerRow: -1}
		isSelected := func() bool { return sel.Is(ref) }
		onClick := func() { toggleSelect(ref) }
		if cell.Changed && row.data.Status != "A" && row.data.Status != "D" &&
			sheet.Columns[origCol].Status != "A" && sheet.Columns[origCol].Status != "D" {
			tableModifiedCell(p, cell.Old, cell.New, isSelected, onClick)
			return
		}
		value, status := tableCellLabel(row.data.Status, sheet.Columns[origCol].Status, cell)
		tableValue(p, value, value, status, false, isSelected, onClick)
	})
	if len(columns) > 64 {
		rowH := max(float32(34), p.SearchHeight+8)
		if sheet.Modified > 0 {
			rowH = max(float32(64), p.FontCaption*5.2)
		}
		grid = grid.VirtualColumns().RowHeight(rowH)
	} else {
		grid = grid.RowHeight(0)
	}
	grid = grid.HeaderCell(func(header ui.Element, i int) {
		tip, status := columns[i].Title, ""
		if i > 0 {
			col := sheet.Columns[visibleCols[i-1]]
			status = col.Status
			tip = formatColumnHeaderTooltip(col)
			if sub := columnStickySubtitle(col, sheet.HeaderNameRow); sub != "" {
				ui.Text("· "+sub).Style(s.FontSize(max(10, p.FontCaption-1)), s.TextColor(p.TextMuted),
					s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
			}
		}
		_, bg := tableStatusColor(p, status, p.BgPane)
		header.Tooltip(tip).Style(s.Background(bg), s.BorderWidth(0, 1, 0, 0), s.BorderColor(p.BorderHairline))
	}).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(p.BgCanvas))
	grid.Rows.Overscan(4)
	if layout.dataRowCount == 0 {
		grid.Label("No rows to show")
	}
}

func formatColumnHeaderTooltip(col model.TableColumn) string {
	rows := columnHeaderRows(col)
	if len(rows) <= 1 {
		return col.Name
	}
	var lines []string
	for i, val := range rows {
		if val == "" {
			val = "⟨empty⟩"
		}
		lines = append(lines, fmt.Sprintf("H%d: %s", i+1, val))
	}
	return strings.Join(lines, "\n")
}

func tableHeaderMetaCell(p theme.Palette, sheet *model.TableSheetDiff, visibleCols []int, row tableDisplayRow, col int, sel *ui.Selector[tableCellRef], toggleSelect func(tableCellRef)) {
	metaBg := p.BgPane
	if row.lastHeader {
		metaBg = p.BgControl
	}
	if col == 0 {
		label := fmt.Sprintf("H%d", row.headerRow+1)
		ui.Text(label).Tooltip(fmt.Sprintf("Header row %d", row.headerRow+1)).Style(
			s.Width(s.Fill), s.MinWidth(0), s.Padding(2, 4), s.Radius(3), s.Background(metaBg),
			s.Font(theme.FontMono), s.FontSize(max(10, p.FontCaption-1)), s.FontWeight(s.Semibold), s.TextColor(p.TextMuted), s.SingleLine(true))
		return
	}
	origCol := visibleCols[col-1]
	column := sheet.Columns[origCol]
	headers := columnHeaderRows(column)
	val := ""
	if row.headerRow < len(headers) {
		val = headers[row.headerRow]
	}
	oldVal, hasOld := columnOldHeaderRow(column, row.headerRow)
	ref := tableCellRef{valid: true, rowKey: row.key, rowIdx: -1, colIdx: origCol, headerRow: row.headerRow}
	isSelected := func() bool { return sel.Is(ref) }
	onClick := func() { toggleSelect(ref) }
	if hasOld && column.Status == "M" && oldVal != val {
		tableModifiedCell(p, oldVal, val, isSelected, onClick)
		return
	}
	fg, bg := tableStatusColor(p, column.Status, metaBg)
	if column.Status == "" {
		fg = p.TextSecondary
	}
	display := val
	if display == "" {
		display = "—"
		fg = p.TextMuted
	}
	ui.ButtonBase().Tooltip(formatColumnHeaderTooltip(column)).OnClick(onClick).
		Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(2, 4), s.Radius(3), s.Background(bg),
			s.BorderWidth(1),
			s.BorderColor(func() s.Color {
				if isSelected() {
					return p.Accent
				}
				return s.Transparent
			}), s.Cursor(s.CursorPointer)).
		Children(func() {
			// BreakAll keeps min-content width below column width so RowHeight(0) measures wrapped height.
			ui.Text(display).Style(s.Width(s.Fill), s.MinWidth(0), s.MaxLines(2), s.Ellipsis("…"), s.BreakAll(true),
				s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(fg))
		})
}

func tableDisplayValue(v string) (string, bool) {
	if v == "" {
		return "⟨empty⟩", true
	}
	return v, false
}

func tableModifiedCell(p theme.Palette, oldVal, newVal string, isSelected func() bool, onClick func()) {
	oldText, oldEmpty := tableDisplayValue(oldVal)
	newText, newEmpty := tableDisplayValue(newVal)
	tip := oldText + " → " + newText
	btn := ui.ButtonBase().Tooltip(tip).OnClick(onClick).Style(
		s.Width(s.Fill), s.MinWidth(0), s.Direction(s.Vertical), s.Gap(2), s.Padding(1, 2), s.Radius(4),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			if isSelected != nil && isSelected() {
				return p.Accent
			}
			return s.Transparent
		}),
	)
	btn.Children(func() {
		oldFg := p.Removed
		if oldEmpty {
			oldFg = p.TextMuted
		}
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4), s.Padding(1, 4), s.Radius(3), s.Background(p.RemovedBg), s.Align(s.Start)).Children(func() {
			ui.Text("−").Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.TextColor(p.Removed), s.NoShrink(true))
			ui.Text(oldText).Style(s.Grow(1), s.MinWidth(0), s.MaxLines(3), s.Ellipsis("…"), s.BreakAll(true), s.FontSize(p.FontCaption), s.TextColor(oldFg))
		})
		newFg := p.Added
		if newEmpty {
			newFg = p.TextMuted
		}
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4), s.Padding(1, 4), s.Radius(3), s.Background(p.AddedBg), s.Align(s.Start)).Children(func() {
			ui.Text("+").Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.TextColor(p.Added), s.NoShrink(true))
			ui.Text(newText).Style(s.Grow(1), s.MinWidth(0), s.MaxLines(3), s.Ellipsis("…"), s.BreakAll(true), s.FontSize(p.FontCaption), s.TextColor(newFg))
		})
	})
}

func tableCellInspector(p theme.Palette, sheet *model.TableSheetDiff, sel tableCellRef, act Actions, onClose func()) {
	if sel.colIdx < 0 || sel.colIdx >= len(sheet.Columns) {
		return
	}
	col := sheet.Columns[sel.colIdx]
	headers := columnHeaderRows(col)
	var headerParts []string
	for i, h := range headers {
		if h != "" {
			headerParts = append(headerParts, fmt.Sprintf("H%d: %s", i+1, h))
		}
	}
	headerSummary := strings.Join(headerParts, "  ·  ")
	if headerSummary == "" {
		headerSummary = col.Name
	}

	var rowTitle, oldVal, newVal, status string
	var isModified bool
	if sel.headerRow >= 0 {
		rowTitle = fmt.Sprintf("Header row %d", sel.headerRow+1)
		if sel.headerRow < len(headers) {
			newVal = headers[sel.headerRow]
		}
		if ov, ok := columnOldHeaderRow(col, sel.headerRow); ok && col.Status == "M" && ov != newVal {
			oldVal, isModified, status = ov, true, "M"
		} else {
			status = col.Status
		}
	} else {
		rowIdx := sel.rowIdx
		if rowIdx < 0 || rowIdx >= len(sheet.Rows) || tableDataRowKey(&sheet.Rows[rowIdx]) != sel.rowKey {
			rowIdx = slices.IndexFunc(sheet.Rows, func(r model.TableRow) bool { return tableDataRowKey(&r) == sel.rowKey })
		}
		if rowIdx < 0 || sel.colIdx >= len(sheet.Rows[rowIdx].Cells) {
			return
		}
		row := &sheet.Rows[rowIdx]
		cell := row.Cells[sel.colIdx]
		_, rowTitle, _ = tableRowLabel(row)
		oldVal, newVal = cell.Old, cell.New
		if cell.Changed && row.Status != "A" && row.Status != "D" && col.Status != "A" && col.Status != "D" {
			isModified, status = true, "M"
		} else {
			_, status = tableCellLabel(row.Status, col.Status, cell)
			if row.Status == "D" || col.Status == "D" {
				newVal = cell.Old
			}
		}
	}

	copyOld := copyValue(oldVal, "previous cell value", act)
	copyNew := copyValue(newVal, "cell value", act)
	ctx := ui.Current()
	ui.Shortcut(0, ui.KeyEscape, func() {
		if !ctx.FocusTakesText() {
			onClose()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyC, func() {
		if !ctx.FocusTakesText() {
			copyNew()
		}
	})
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Background(p.BgPane),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderStrong)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(5, 10), s.Gap(8), s.Align(s.Center),
			s.Background(p.BgControl), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).Children(func() {
			ui.Text(rowTitle).Style(s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.NoShrink(true))
			ui.Text(headerSummary).Tooltip(formatColumnHeaderTooltip(col)).Style(s.Grow(1), s.MinWidth(0),
				s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"))
			if isModified {
				MiniAction(p, "Copy Old", "Copy value before change", false, copyOld)
				MiniAction(p, "Copy New", "Copy value after change", false, copyNew)
			} else {
				MiniAction(p, "Copy", "Copy cell value", false, copyNew)
			}
			MiniAction(p, "", "Close cell inspector", false, onClose, vecClose)
		})
		ui.Box().Style(s.Width(s.Fill), s.MaxHeight(180), s.Overflow(s.Scroll), s.Padding(8, 10)).Children(func() {
			if isModified {
				oldText, oldEmpty := tableDisplayValue(oldVal)
				newText, newEmpty := tableDisplayValue(newVal)
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Stretch)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(6, 8), s.Radius(4), s.Gap(3),
						s.Background(p.RemovedBg), s.BorderWidth(1), s.BorderColor(p.Removed.Alpha(.25))).Children(func() {
						ui.Text("Before").Style(s.FontSize(max(10, p.FontCaption-1)), s.FontWeight(s.Semibold), s.TextColor(p.Removed))
						fg := p.TextPrimary
						if oldEmpty {
							fg = p.TextMuted
						}
						ui.Text(oldText).Selectable().Style(s.Width(s.Fill), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(fg))
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(6, 8), s.Radius(4), s.Gap(3),
						s.Background(p.AddedBg), s.BorderWidth(1), s.BorderColor(p.Added.Alpha(.25))).Children(func() {
						ui.Text("After").Style(s.FontSize(max(10, p.FontCaption-1)), s.FontWeight(s.Semibold), s.TextColor(p.Added))
						fg := p.TextPrimary
						if newEmpty {
							fg = p.TextMuted
						}
						ui.Text(newText).Selectable().Style(s.Width(s.Fill), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(fg))
					})
				})
				return
			}
			fg, bg := tableStatusColor(p, status, p.BgCanvas)
			text, empty := tableDisplayValue(newVal)
			if empty {
				fg = p.TextMuted
			}
			ui.Box().Style(s.Width(s.Fill), s.Padding(6, 8), s.Radius(4), s.Background(bg),
				s.BorderWidth(1), s.BorderColor(p.BorderHairline)).Children(func() {
				ui.Text(text).Selectable().Style(s.Width(s.Fill), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(fg))
			})
		})
	})
}

func tableRowDisplayLabel(row *model.TableRow) (label, status string) {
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
	return label, status
}

func tableRowLabel(row *model.TableRow) (label, tip, status string) {
	label, status = tableRowDisplayLabel(row)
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
	if columnStatus == "A" {
		return cell.New, "A"
	}
	if columnStatus == "D" {
		return cell.Old, "D"
	}
	old, next := cell.Old, cell.New
	if old == "" {
		old = "⟨empty⟩"
	}
	if next == "" {
		next = "⟨empty⟩"
	}
	return old + " → " + next, "M"
}

func tableValue(p theme.Palette, value, tip, status string, strong bool, isSelected func() bool, onClick func()) {
	weight := s.Regular
	if strong {
		weight = s.Semibold
	}
	fg, bg := tableStatusColor(p, status, p.BgCanvas)
	if onClick == nil {
		ui.Text(value).Tooltip(tip).Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(1, 3), s.Radius(3),
			s.SingleLine(true), s.Ellipsis("…"), s.FontSize(p.FontCaption), s.FontWeight(weight), s.TextColor(fg), s.Background(bg))
		return
	}
	ui.ButtonBase().Tooltip(tip).OnClick(onClick).Style(
		s.Width(s.Fill), s.MinWidth(0), s.Padding(2, 4), s.Radius(3), s.Background(bg),
		s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			if isSelected != nil && isSelected() {
				return p.Accent
			}
			return s.Transparent
		}), s.Cursor(s.CursorPointer),
	).Children(func() {
		ui.Text(value).Style(s.Width(s.Fill), s.MinWidth(0), s.MaxLines(4), s.Ellipsis("…"), s.BreakAll(true),
			s.FontSize(p.FontCaption), s.FontWeight(weight), s.TextColor(fg))
	})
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
