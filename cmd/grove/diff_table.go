package main

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"grove/internal/core/diff"
	"grove/internal/core/model"
)

type tableState struct {
	tableOpts                     diff.TableDiffOptions
	file                          string
	staged, tableRaw              bool
	sheet, tableCursor, colOffset int
	sheetName                     string
	changedOnly                   bool
	changedCols                   bool
	showHeaders                   bool
	tableRows                     []int
	tableCols                     []int
}

func (s *stageState) tableSheet() *model.TableSheetDiff {
	if t := s.patch.Table; t != nil && s.sheet >= 0 && s.sheet < len(t.Sheets) {
		return &t.Sheets[s.sheet]
	}
	return nil
}

func (s *stageState) initTable() {
	t := s.patch.Table
	if t == nil || len(t.Sheets) == 0 {
		return
	}
	if i := slices.IndexFunc(t.Sheets, func(sheet model.TableSheetDiff) bool { return s.sheetName == sheet.Name }); i >= 0 && s.sheetName != "" {
		s.sheet = i
		s.rebuildTable()
		return
	}
	i := slices.IndexFunc(t.Sheets, func(sheet model.TableSheetDiff) bool {
		return sheet.Status != "=" || sheet.Added+sheet.Removed+sheet.Modified+sheet.Moved > 0
	})
	s.selectSheet(max(0, i))
}

func (s *stageState) selectSheet(index int) {
	if t := s.patch.Table; t == nil || len(t.Sheets) == 0 {
		return
	} else {
		s.sheet = clamp(index, 0, len(t.Sheets)-1)
	}
	sheet := s.tableSheet()
	s.sheetName = sheet.Name
	s.tableCursor, s.colOffset = 0, 0
	s.changedOnly = sheet.Added+sheet.Removed+sheet.Modified+sheet.Moved > 0
	s.changedCols = false
	s.showHeaders = tuiTableMaxHeaderRows(sheet) > 1
	s.rebuildTable()
}

func (s *stageState) rebuildTable() {
	sheet := s.tableSheet()
	if sheet == nil {
		return
	}
	keys := s.tableOpts.Keys
	if !s.tableOpts.AlignByRow && len(keys) == 0 && sheet.KeyColumn != "" {
		keys = strings.Split(sheet.KeyColumn, " + ")
		if slices.ContainsFunc(sheet.Columns, func(c model.TableColumn) bool { return c.Name == sheet.KeyColumn }) {
			keys = []string{sheet.KeyColumn}
		}
	}
	var allCols []int
	for i, c := range sheet.Columns {
		if !slices.Contains(keys, c.Name) {
			allCols = append(allCols, i)
		}
	}
	s.tableCols = s.tableCols[:0]
	if s.changedCols {
		for _, i := range allCols {
			if tuiTableColumnChanged(sheet, i) {
				s.tableCols = append(s.tableCols, i)
			}
		}
	}
	if len(s.tableCols) == 0 {
		s.tableCols = append(s.tableCols, allCols...)
	}
	s.tableRows = s.tableRows[:0]
	for i, row := range sheet.Rows {
		if !s.changedOnly || row.Status != "=" || row.Moved {
			s.tableRows = append(s.tableRows, i)
		}
	}
	s.tableCursor = clamp(s.tableCursor, 0, max(0, len(s.tableRows)-1))
	s.colOffset = clamp(s.colOffset, 0, max(0, len(s.tableCols)-1))
}

func tuiTableColumnHeaderRows(col model.TableColumn) []string {
	if len(col.HeaderRows) > 0 {
		return col.HeaderRows
	}
	if col.ColumnDesc != "" {
		return append([]string{col.Name}, strings.Split(col.ColumnDesc, "\n")...)
	}
	return []string{col.Name}
}

func tuiTableMaxHeaderRows(sheet *model.TableSheetDiff) int {
	if sheet == nil {
		return 1
	}
	n := 1
	for _, col := range sheet.Columns {
		n = max(n, len(tuiTableColumnHeaderRows(col)))
	}
	return n
}

func tuiTableColumnChanged(sheet *model.TableSheetDiff, colIdx int) bool {
	if colIdx < 0 || colIdx >= len(sheet.Columns) {
		return false
	}
	if sheet.Columns[colIdx].Status != "" {
		return true
	}
	for i := range sheet.Rows {
		if colIdx < len(sheet.Rows[i].Cells) && sheet.Rows[i].Cells[colIdx].Changed {
			return true
		}
	}
	return false
}

func tuiTableChangedNonKeyCount(sheet *model.TableSheetDiff, keys []string) (changed, total int) {
	for i, col := range sheet.Columns {
		if slices.Contains(keys, col.Name) {
			continue
		}
		total++
		if tuiTableColumnChanged(sheet, i) {
			changed++
		}
	}
	return changed, total
}

func tuiTableHeaderSubtitle(col model.TableColumn, nameRow int) string {
	rows := tuiTableColumnHeaderRows(col)
	if len(rows) <= 1 {
		return ""
	}
	fallback := ""
	for r, raw := range rows {
		if r == nameRow {
			continue
		}
		v := strings.TrimSpace(raw)
		if v == "" || v == col.Name {
			continue
		}
		if fallback == "" {
			fallback = v
		}
		if !tuiIsScopeOrTypeToken(v) {
			return v
		}
	}
	return fallback
}

func tuiIsScopeOrTypeToken(v string) bool {
	lower := strings.ToLower(strings.TrimRight(strings.TrimSpace(v), "[]?"))
	if i := strings.IndexAny(lower, "<{("); i >= 0 {
		lower = strings.TrimSpace(lower[:i])
	}
	switch lower {
	case "all", "client", "server", "none", "both", "common", "c", "s", "cs", "sc",
		"int", "integer", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64",
		"float", "float32", "float64", "string", "bool", "boolean", "long", "short", "double", "number",
		"array", "map", "json", "list", "dict", "enum", "byte":
		return true
	}
	return false
}

var tableFormats = []struct{ value, label string }{
	{"auto", "Auto"}, {"standard", "Standard"}, {"mova", "Mova 4-row"}, {"vertical", "Vertical"}, {"headerless", "Headerless"},
}

func tableFormatLabel(v string) string {
	for _, f := range tableFormats {
		if f.value == v {
			return f.label
		}
	}
	return "Auto"
}

type tablePicker struct {
	keys   []string
	edited bool
}

func (m *app) tableKey(k string) tea.Cmd {
	s := &m.stage
	sheet := s.tableSheet()
	if s.patch.Table.TooLarge || s.patch.Table.Error != "" || sheet == nil {
		return nil
	}
	if i, ok := listMove(k, s.tableCursor, len(s.tableRows), max(4, m.height/4)); ok {
		s.tableCursor = i
		return nil
	}
	switch k {
	case "{":
		if s.sheet > 0 {
			s.selectSheet(s.sheet - 1)
		}
	case "}":
		if s.sheet+1 < len(s.patch.Table.Sheets) {
			s.selectSheet(s.sheet + 1)
		}
	case "d":
		s.changedOnly = !s.changedOnly
		s.rebuildTable()
	case "D":
		s.changedCols = !s.changedCols
		s.rebuildTable()
	case "m":
		if tuiTableMaxHeaderRows(sheet) > 1 {
			s.showHeaders = !s.showHeaders
		}
	case "left":
		s.colOffset = max(0, s.colOffset-1)
	case "right":
		s.colOffset = min(s.colOffset+1, max(0, len(s.tableCols)-1))
	case "^":
		s.colOffset = 0
	case "f":
		i := slices.IndexFunc(tableFormats, func(f struct{ value, label string }) bool { return f.value == s.tableOpts.Format })
		m.dialog = &dialog{kind: "table-format", index: max(0, i)}
	case "K":
		i := 0
		keys := slices.Clone(s.tableOpts.Keys)
		if s.tableOpts.AlignByRow {
			i = 1
		} else if len(keys) > 0 {
			if at := slices.IndexFunc(sheet.Columns, func(c model.TableColumn) bool { return c.Name == keys[0] }); at >= 0 {
				i = at + 2
			}
		}
		m.dialog = &dialog{kind: "table-key", index: i, tablePicker: &tablePicker{keys: keys}}
	case "y", "Y", "enter":
		if row, col, cell, ok := s.activeTableCell(); ok {
			if k == "y" {
				if row.Status == "D" {
					return m.copyText(defaultText(cell.New, cell.Old), "cell value")
				}
				return m.copyText(cell.New, "cell value")
			}
			if k == "Y" {
				return m.copyText(cell.Old, "previous cell value")
			}
			fields := []inputField{{"Old", cell.Old}, {"New", cell.New}}
			if headers := tuiTableColumnHeaderRows(col); len(headers) > 1 {
				var lines []string
				for i, h := range headers {
					val := h
					if val == "" {
						val = "⟨empty⟩"
					}
					lines = append(lines, fmt.Sprintf("H%d: %s", i+1, val))
				}
				fields = append([]inputField{{"Column Header", strings.Join(lines, "\n")}}, fields...)
			}
			m.dialog = &dialog{kind: "table-cell", title: "Cell · " + row.Key + " · " + col.Name, fields: fields}
		}
	}
	return nil
}

func (s *stageState) activeTableCell() (model.TableRow, model.TableColumn, model.TableCell, bool) {
	sheet := s.tableSheet()
	if sheet == nil || len(s.tableRows) == 0 || s.tableCursor >= len(s.tableRows) {
		return model.TableRow{}, model.TableColumn{}, model.TableCell{}, false
	}
	row := sheet.Rows[s.tableRows[s.tableCursor]]
	if len(row.Cells) == 0 || len(sheet.Columns) == 0 {
		return row, model.TableColumn{}, model.TableCell{}, false
	}
	i := 0
	if len(s.tableCols) > 0 {
		i = s.tableCols[s.colOffset]
	}
	if s.colOffset == 0 {
		if changed := slices.IndexFunc(s.tableCols, func(ci int) bool {
			return ci < len(row.Cells) && row.Cells[ci].Changed
		}); changed >= 0 {
			i = s.tableCols[changed]
		} else if len(s.tableCols) == 0 {
			if changed := slices.IndexFunc(row.Cells, func(c model.TableCell) bool { return c.Changed }); changed >= 0 {
				i = changed
			}
		}
	}
	if i >= min(len(sheet.Columns), len(row.Cells)) {
		return row, model.TableColumn{}, model.TableCell{}, false
	}
	return row, sheet.Columns[i], row.Cells[i], true
}

func (m *app) tableDialogKey(d *dialog, k string) tea.Cmd {
	s := &m.stage
	switch d.kind {
	case "table-cell":
		if k == "y" {
			if idx := slices.IndexFunc(d.fields, func(f inputField) bool { return f.label == "New" }); idx >= 0 {
				return m.copyText(d.fields[idx].value, "cell value")
			}
		}
		if k == "Y" {
			if idx := slices.IndexFunc(d.fields, func(f inputField) bool { return f.label == "Old" }); idx >= 0 {
				return m.copyText(d.fields[idx].value, "previous cell value")
			}
		}
		_, _, lines, _, _ := m.tableDialogContent(d, max(1, min(56, m.width-4)-6))
		d.index, _ = listMove(k, d.index, max(1, len(lines)-max(1, m.height-7)+1), max(4, m.height/3))
	case "table-format":
		if k == "enter" {
			s.tableOpts.Format, s.tableOpts.Keys = tableFormats[d.index].value, nil
			m.dialog = nil
			return m.loadPatch(false)
		}
		d.index, _ = listMove(k, d.index, len(tableFormats), 8)
	case "table-key":
		sheet := s.tableSheet()
		if sheet == nil {
			m.dialog = nil
			return nil
		}
		d.index = clamp(d.index, 0, len(sheet.Columns)+1)
		switch {
		case k == " " && d.index >= 2:
			name := sheet.Columns[d.index-2].Name
			p := d.tablePicker
			if i := slices.Index(p.keys, name); i >= 0 {
				p.keys = slices.Delete(p.keys, i, i+1)
			} else {
				p.keys = append(p.keys, name)
			}
			p.edited = true
		case k == "enter":
			s.tableOpts.Keys, s.tableOpts.AlignByRow = nil, d.index == 1
			if d.index >= 2 {
				keys := d.tablePicker.keys
				name := sheet.Columns[d.index-2].Name
				if !d.tablePicker.edited && !slices.Contains(keys, name) {
					keys = []string{name}
				}
				s.tableOpts.Keys = slices.Clone(keys)
			}
			m.dialog = nil
			return m.loadPatch(false)
		default:
			d.index, _ = listMove(k, d.index, 2+len(sheet.Columns), 8)
		}
	}
	return nil
}

func (m *app) tableDialogContent(d *dialog, w int) (string, string, []string, int, string) {
	s := &m.stage
	switch d.kind {
	case "table-format":
		var labels []string
		for _, f := range tableFormats {
			labels = append(labels, f.label)
		}
		return "Table Format", "", stringChoices(labels, d.index, w, m.styles), d.index, "[Enter] Apply · [Esc] Cancel"
	case "table-key":
		sheet := s.tableSheet()
		var labels []string
		labels = append(labels, "Auto", "Row # (position)")
		if sheet != nil {
			for _, c := range sheet.Columns {
				mark := "[ ] "
				if slices.Contains(d.tablePicker.keys, c.Name) {
					mark = "[✓] "
				}
				label := c.Name
				if sub := tuiTableHeaderSubtitle(c, sheet.HeaderNameRow); sub != "" {
					label += " · " + sub
				}
				labels = append(labels, mark+label)
			}
		}
		return "Table Key", "", stringChoices(labels, d.index, w, m.styles), d.index, "[Space] Toggle · [Enter] Apply · [Esc] Cancel"
	default:
		var lines []string
		for _, f := range d.fields {
			lines = append(lines, m.styles.Brand.Render(f.label))
			for _, raw := range strings.Split(f.value, "\n") {
				lines = append(lines, wrapText(terminalText(raw), w)...)
			}
		}
		return d.title, "", lines, d.index, "j/k scroll · [y] Copy new · [Y] Copy old · [Esc] Close"
	}
}

func (m *app) tableTabs(w int) (string, []int) {
	s := &m.stage
	if s.patch.Table == nil {
		return "", nil
	}
	tabs := s.patch.Table.Sheets
	width := func(tab model.TableSheetDiff) string {
		label := terminalText(tab.Name)
		switch tab.Status {
		case "A":
			label += fmt.Sprintf(" +%d", tab.Added)
		case "D":
			label += fmt.Sprintf(" −%d", tab.Removed)
		case "M":
			label += " ~"
		default:
			label += " ="
		}
		return clip(label, max(1, w-2))
	}
	start, used := s.sheet, lipgloss.Width(width(tabs[s.sheet]))+3
	for start > 0 {
		n := lipgloss.Width(width(tabs[start-1])) + 3
		if n+used > w {
			break
		}
		start--
		used += n
	}
	var text string
	var cols []int
	for i := start; i < len(tabs); i++ {
		label := modeChip(width(tabs[i]), i == s.sheet)
		if lipgloss.Width(text)+lipgloss.Width(label) > w {
			break
		}
		for range lipgloss.Width(label) {
			cols = append(cols, i)
		}
		text += label
		if lipgloss.Width(text) < w {
			text += " "
			cols = append(cols, -1)
		}
	}
	return onSurface(fit(text, w), tuiBgSidebar), cols
}

type tableGrid struct {
	pinned int
	cols   []int
	colW   []int
}

func (s *stageState) tableGrid(w int) tableGrid {
	sheet := s.tableSheet()
	keyW := min(22, max(7, w/4))
	if sheet != nil {
		wantKey := lipgloss.Width(terminalText(defaultText(sheet.KeyColumn, "Row #"))) + 2
		sample := min(len(s.tableRows), 80)
		for i := range sample {
			wantKey = max(wantKey, lipgloss.Width(terminalText(sheet.Rows[s.tableRows[i]].Key))+2)
		}
		keyW = clamp(wantKey, 7, min(22, max(7, w/4)))
	}
	grid := tableGrid{pinned: keyW}
	avail := w - keyW - 3
	if avail <= 0 || len(s.tableCols) == 0 || sheet == nil {
		return grid
	}

	remaining := s.tableCols[s.colOffset:]
	sample := min(len(s.tableRows), 80)
	desired := make([]int, len(remaining))
	for idx, colIdx := range remaining {
		col := sheet.Columns[colIdx]
		want := lipgloss.Width(terminalText(col.Name)) + 3
		for _, h := range tuiTableColumnHeaderRows(col) {
			want = max(want, lipgloss.Width(terminalText(h))+2)
		}
		for r := range sample {
			row := sheet.Rows[s.tableRows[r]]
			if colIdx >= len(row.Cells) {
				continue
			}
			cell := row.Cells[colIdx]
			if cell.Changed && row.Status != "A" && row.Status != "D" {
				oldW := lipgloss.Width(defaultText(cellInline(cell.Old), "⟨empty⟩"))
				newW := lipgloss.Width(defaultText(cellInline(cell.New), "⟨empty⟩"))
				inlineW := oldW + newW + 5
				stackedW := max(oldW, newW) + 4
				if inlineW <= 36 {
					want = max(want, inlineW)
				} else {
					want = max(want, stackedW)
				}
			} else {
				val := cell.New
				if row.Status == "D" {
					val = cell.Old
				}
				want = max(want, lipgloss.Width(cellInline(val))+2)
			}
		}
		desired[idx] = max(10, want)
	}

	// Pack columns greedily from colOffset, capping each column so multiple columns can fit when reasonable.
	softCap := max(26, avail/2)
	if len(remaining) == 1 {
		softCap = avail - 1
	}
	used := 0
	for idx, colIdx := range remaining {
		need := min(desired[idx], softCap)
		if len(grid.cols) > 0 && used+need+1 > avail {
			break
		}
		if len(grid.cols) == 0 {
			need = min(avail-1, max(1, desired[idx]))
		}
		grid.cols = append(grid.cols, colIdx)
		grid.colW = append(grid.colW, max(1, need))
		used += max(1, need) + 1
	}

	// Distribute leftover horizontal room, favoring columns whose full content exceeded softCap.
	extra := avail - used
	for extra > 0 && len(grid.colW) > 0 {
		progressed := false
		for i := range grid.colW {
			if extra == 0 {
				break
			}
			if grid.colW[i] < desired[i] {
				grid.colW[i]++
				extra--
				progressed = true
			}
		}
		if !progressed {
			for i := range grid.colW {
				if extra == 0 {
					break
				}
				grid.colW[i]++
				extra--
			}
		}
	}
	return grid
}

func (m *app) tableLines(w, h int) []string {
	if h <= 0 {
		return nil
	}
	s := &m.stage
	table := s.patch.Table
	sheet := s.tableSheet()
	switch {
	case table.TooLarge:
		return centerDiff("◈ Table exceeds 16 MiB · [o] Open In", w, h)
	case table.Error != "":
		return centerDiff("◈ "+terminalText(table.Error)+" · [o] Open In", w, h)
	case sheet == nil:
		return centerDiff("◈ No sheets to display", w, h)
	}
	grid := s.tableGrid(w)
	tabs, _ := m.tableTabs(w)
	name := defaultText(sheet.KeyColumn, "Row #")
	format := defaultText(s.tableOpts.Format, sheet.HeaderMode)
	counts := m.styles.DiffAddSign.Render(fmt.Sprintf("+%d", sheet.Added)) + " " + m.styles.DiffDelSign.Render(fmt.Sprintf("−%d", sheet.Removed)) +
		m.styles.UnstagedCount.Render(fmt.Sprintf(" ~%d", sheet.Modified)) + m.styles.Brand.Render(fmt.Sprintf(" ↕%d", sheet.Moved))
	budget := w - lipgloss.Width(counts) - 1
	keys := s.tableOpts.Keys
	if !s.tableOpts.AlignByRow && len(keys) == 0 && sheet.KeyColumn != "" {
		keys = strings.Split(sheet.KeyColumn, " + ")
	}
	changedColsCount, totalColsCount := tuiTableChangedNonKeyCount(sheet, keys)
	maxHeaders := tuiTableMaxHeaderRows(sheet)
	controls := []string{
		modeChip("d Changed Only", s.changedOnly),
	}
	if totalColsCount > 1 && changedColsCount > 0 && changedColsCount < totalColsCount {
		controls = append(controls, modeChip(fmt.Sprintf("D ChgCols %d/%d", changedColsCount, totalColsCount), s.changedCols))
	}
	if maxHeaders > 1 {
		controls = append(controls, modeChip(fmt.Sprintf("m %d-Row", maxHeaders), s.showHeaders))
	}
	controls = append(controls,
		modeChip("f "+tableFormatLabel(format), false),
		modeChip("K Key: "+terminalText(name), false),
	)
	var chips []string
	for _, control := range controls {
		n := lipgloss.Width(control)
		if n > budget {
			break
		}
		chips = append(chips, control)
		budget -= n + 1
	}
	lines := []string{tabs, onSurface(alignBar(strings.Join(chips, " "), counts, w), tuiBgPane)}

	header := "   " + m.styles.Brand.Render(fit(" "+terminalText(name), grid.pinned))
	for ci, colIdx := range grid.cols {
		col := sheet.Columns[colIdx]
		label := terminalText(col.Name)
		if !s.showHeaders {
			if sub := tuiTableHeaderSubtitle(col, sheet.HeaderNameRow); sub != "" {
				candidate := label + " · " + terminalText(sub)
				if lipgloss.Width(candidate)+2 <= grid.colW[ci] {
					label = candidate
				}
			}
		}
		switch col.Status {
		case "A":
			label += " +"
		case "D":
			label += " −"
		case "M":
			label += " ~"
		}
		header += m.styles.PaneDivider.Render("│") + m.styles.TabInactive.Render(fit(" "+label, grid.colW[ci]))
	}
	lines = append(lines, onSurface(fit(header, w), tuiBgSidebar))

	// Render extra Mova header rows (H1..H4, skipping HeaderNameRow) directly below the primary header when height allows.
	if s.showHeaders && maxHeaders > 1 {
		var metaRows []int
		for r := range maxHeaders {
			if r != sheet.HeaderNameRow {
				metaRows = append(metaRows, r)
			}
		}
		if len(lines)+len(metaRows)+3 <= h {
			for _, r := range metaRows {
				lines = append(lines, m.renderTableHeaderMetaRow(sheet, grid, r, w))
			}
		}
	}

	if h < len(lines)+2 {
		return lines[:min(h, len(lines))]
	}
	bodyH := h - len(lines) - 2
	if sheet.SkippedBlankRows > 0 && bodyH > 1 {
		bodyH--
	}
	body := m.renderTableBody(sheet, grid, bodyH, w)
	lines = append(lines, fillLines(body, w, bodyH)...)
	if len(lines)+2 < h {
		lines = append(lines, m.styles.Muted.Render(fmt.Sprintf(" %d blank rows skipped", sheet.SkippedBlankRows)))
	}
	return append(lines, m.tableCellStrip(w, grid)...)
}

func (m *app) renderTableHeaderMetaRow(sheet *model.TableSheetDiff, grid tableGrid, headerRow, w int) string {
	line := "   " + m.styles.Muted.Render(fit(fmt.Sprintf(" H%d", headerRow+1), grid.pinned))
	for ci, colIdx := range grid.cols {
		col := sheet.Columns[colIdx]
		headers := tuiTableColumnHeaderRows(col)
		val := ""
		if headerRow < len(headers) {
			val = headers[headerRow]
		}
		cellStyle := m.styles.Muted
		text := cellInline(val)
		if col.Status == "M" && headerRow < len(col.OldHeaderRows) && col.OldHeaderRows[headerRow] != val {
			text = defaultText(cellInline(col.OldHeaderRows[headerRow]), "⟨empty⟩") + " → " + defaultText(text, "⟨empty⟩")
			cellStyle = lipgloss.NewStyle().Foreground(tuiModified).Background(tuiModifiedBg)
		} else if text == "" {
			text = "—"
		}
		line += m.styles.PaneDivider.Render("│") + cellStyle.Render(fit(" "+text, grid.colW[ci]))
	}
	return onSurface(fit(line, w), tuiBgPane)
}

func (m *app) renderTableBody(sheet *model.TableSheetDiff, grid tableGrid, bodyH, w int) []string {
	s := &m.stage
	if len(s.tableRows) == 0 {
		return centerDiff("No matching rows", w, bodyH)
	}
	allowStack := bodyH >= 2
	rowLines := func(idx int) []string {
		return m.renderTableRowLines(sheet.Rows[s.tableRows[idx]], grid, idx == s.tableCursor, w, allowStack)
	}
	cursorLines := rowLines(s.tableCursor)
	if len(cursorLines) > bodyH {
		return cursorLines[:bodyH]
	}

	// Build a window around tableCursor so multi-line stacked rows never push the cursor out of view.
	before := make([][]string, 0)
	used := len(cursorLines)
	// Walk backward from cursor to fill rows above (target roughly half screen above cursor when scrolling).
	targetAbove := min(s.tableCursor, max(0, (bodyH-used)/2))
	aboveLinesBudget := bodyH - used
	for i := s.tableCursor - 1; i >= 0 && len(before) < targetAbove; i-- {
		rl := rowLines(i)
		if len(rl) > aboveLinesBudget {
			break
		}
		before = append(before, rl)
		used += len(rl)
		aboveLinesBudget -= len(rl)
	}
	slices.Reverse(before)

	var body []string
	for _, rl := range before {
		body = append(body, rl...)
	}
	body = append(body, cursorLines...)
	for i := s.tableCursor + 1; i < len(s.tableRows) && len(body) < bodyH; i++ {
		rl := rowLines(i)
		if len(body)+len(rl) > bodyH {
			break
		}
		body = append(body, rl...)
	}
	// If there is still room at the bottom and rows exist above `before`, prepend them.
	for i := s.tableCursor - len(before) - 1; i >= 0 && len(body) < bodyH; i-- {
		rl := rowLines(i)
		if len(body)+len(rl) > bodyH {
			break
		}
		body = append(rl, body...)
	}
	return body
}

func (m *app) renderTableRowLines(row model.TableRow, grid tableGrid, selected bool, w int, allowStack bool) []string {
	bg, fg, mark := tuiBgCanvas, tuiTextSecondary, " "
	switch {
	case row.Status == "A":
		bg, fg, mark = tuiAddedBg, tuiAdded, "+"
	case row.Status == "D":
		bg, fg, mark = tuiRemovedBg, tuiRemoved, "−"
	case row.Status == "M":
		fg, mark = tuiModified, "~"
	case row.Moved:
		fg, mark = tuiRenamed, "↕"
	}
	marker := " "
	if selected {
		marker = "▌"
		if row.Status != "A" && row.Status != "D" {
			bg = tuiSelectedBg
		}
	}

	// Stack modified rows into 2 lines (− old / + new) when any changed cell overflows its column inline.
	stacked := false
	if allowStack && row.Status == "M" {
		for ci, colIdx := range grid.cols {
			if colIdx >= len(row.Cells) || !row.Cells[colIdx].Changed {
				continue
			}
			c := row.Cells[colIdx]
			inline := defaultText(cellInline(c.Old), "⟨empty⟩") + " → " + defaultText(cellInline(c.New), "⟨empty⟩")
			if lipgloss.Width(inline)+1 > grid.colW[ci] {
				stacked = true
				break
			}
		}
	}

	style := lipgloss.NewStyle().Foreground(tuiTextPrimary)
	if !stacked {
		line := m.styles.Brand.Render(marker) + lipgloss.NewStyle().Foreground(fg).Render(mark) + " " + style.Bold(true).Render(fit(" "+terminalText(row.Key), grid.pinned))
		for ci, colIdx := range grid.cols {
			text, cellStyle := "", style
			if colIdx < len(row.Cells) {
				c := row.Cells[colIdx]
				text = cellInline(c.New)
				switch {
				case row.Status == "D":
					text = cellInline(c.Old)
				case c.Changed && row.Status != "A":
					text = defaultText(cellInline(c.Old), "⟨empty⟩") + " → " + defaultText(cellInline(c.New), "⟨empty⟩")
					cellStyle = cellStyle.Foreground(tuiModified).Background(tuiModifiedBg)
				}
			}
			line += m.styles.PaneDivider.Render("│") + cellStyle.Render(fit(" "+text, grid.colW[ci]))
		}
		return []string{onSurface(fit(line, w), bg)}
	}

	oldLine := m.styles.Brand.Render(marker) + lipgloss.NewStyle().Foreground(fg).Render(mark) + " " + style.Bold(true).Render(fit(" "+terminalText(row.Key), grid.pinned))
	newLine := m.styles.Brand.Render(marker) + "  " + fit("", grid.pinned)
	oldStyle := lipgloss.NewStyle().Foreground(tuiRemoved).Background(tuiRemovedBg)
	newStyle := lipgloss.NewStyle().Foreground(tuiAdded).Background(tuiAddedBg)
	for ci, colIdx := range grid.cols {
		cw := grid.colW[ci]
		if colIdx < len(row.Cells) {
			c := row.Cells[colIdx]
			if c.Changed {
				oldText := "− " + defaultText(cellInline(c.Old), "⟨empty⟩")
				newText := "+ " + defaultText(cellInline(c.New), "⟨empty⟩")
				oldLine += m.styles.PaneDivider.Render("│") + oldStyle.Render(fit(" "+oldText, cw))
				newLine += m.styles.PaneDivider.Render("│") + newStyle.Render(fit(" "+newText, cw))
				continue
			}
			oldLine += m.styles.PaneDivider.Render("│") + style.Render(fit(" "+cellInline(c.New), cw))
			newLine += m.styles.PaneDivider.Render("│") + fit("", cw)
			continue
		}
		oldLine += m.styles.PaneDivider.Render("│") + fit("", cw)
		newLine += m.styles.PaneDivider.Render("│") + fit("", cw)
	}
	return []string{onSurface(fit(oldLine, w), bg), onSurface(fit(newLine, w), bg)}
}

func cellInline(value string) string {
	return terminalText(strings.ReplaceAll(value, "\n", "↵"))
}

func (m *app) tableCellStrip(w int, grid tableGrid) []string {
	s := &m.stage
	sheet := s.tableSheet()
	row, col, cell, ok := s.activeTableCell()
	if !ok {
		return []string{"", ""}
	}
	scroll := fmt.Sprintf("Row %d/%d", s.tableCursor+1, len(s.tableRows))
	if len(grid.cols) > 0 {
		scroll += fmt.Sprintf(" · Cols %d–%d/%d", s.colOffset+1, s.colOffset+len(grid.cols), len(s.tableCols))
	}
	colTitle := terminalText(col.Name)
	if sheet != nil {
		if sub := tuiTableHeaderSubtitle(col, sheet.HeaderNameRow); sub != "" {
			colTitle += " · " + terminalText(sub)
		}
	}
	title := m.styles.Brand.Render(" [" + terminalText(row.Key) + " · " + colTitle + "]")
	old, next := cellInline(cell.Old), cellInline(cell.New)
	oldLabel, newLabel := " Old: ", "  →  New: "
	budget := max(0, w-lipgloss.Width(oldLabel+newLabel))
	ow, nw := lipgloss.Width(old), lipgloss.Width(next)
	if ow+nw > budget {
		oldW := clamp(budget/2, max(0, budget-nw), min(budget, ow))
		old, next = clip(old, oldW), clip(next, budget-oldW)
	}
	detail := m.styles.Muted.Render(oldLabel) + m.styles.DiffDelSign.Render(old) + m.styles.Muted.Render(newLabel) + m.styles.DiffAddSign.Render(next)
	return []string{onSurface(alignBar(title, m.styles.Muted.Render(scroll+" "), w), tuiBgSidebar), onSurface(fit(detail, w), tuiBgSidebar)}
}
