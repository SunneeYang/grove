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
	s.tableCols = s.tableCols[:0]
	for i, c := range sheet.Columns {
		if !slices.Contains(keys, c.Name) {
			s.tableCols = append(s.tableCols, i)
		}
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
	case "y", "enter":
		if row, col, cell, ok := s.activeTableCell(); ok {
			if k == "y" {
				if row.Status == "D" {
					return m.copyText(defaultText(cell.New, cell.Old), "cell value")
				}
				return m.copyText(cell.New, "cell value")
			}
			m.dialog = &dialog{kind: "table-cell", title: "Cell · " + row.Key + " · " + col.Name, fields: []inputField{{"Old", cell.Old}, {"New", cell.New}}}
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
		if changed := slices.IndexFunc(row.Cells, func(c model.TableCell) bool { return c.Changed }); changed >= 0 {
			i = changed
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
			return m.copyText(d.fields[1].value, "cell value")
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
				labels = append(labels, mark+c.Name)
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
		return d.title, "", lines, d.index, "j/k scroll · [y] Copy new · [Esc] Close"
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
	pinned, cellW int
	cols          []int
}

func (s *stageState) tableGrid(w int) tableGrid {
	keyW := min(22, max(7, w/4))
	grid := tableGrid{pinned: keyW}
	maxCols := max(0, (w-keyW-4)/11)
	grid.cols = s.tableCols[s.colOffset:min(s.colOffset+maxCols, len(s.tableCols))]
	if len(grid.cols) > 0 {
		grid.cellW = (w-keyW-4)/len(grid.cols) - 1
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
	var chips []string
	for _, control := range []string{
		modeChip("d Changed Only", s.changedOnly),
		modeChip("f "+tableFormatLabel(format), false),
		modeChip("K Key: "+terminalText(name), false),
	} {
		n := lipgloss.Width(control)
		if n > budget {
			break
		}
		chips = append(chips, control)
		budget -= n + 1
	}
	lines := []string{tabs, onSurface(alignBar(strings.Join(chips, " "), counts, w), tuiBgPane)}
	header := "   " + m.styles.Brand.Render(fit(" "+terminalText(name), grid.pinned))
	for _, i := range grid.cols {
		col := sheet.Columns[i]
		label := terminalText(col.Name)
		switch col.Status {
		case "A":
			label += " +"
		case "D":
			label += " −"
		}
		header += m.styles.PaneDivider.Render("│") + m.styles.TabInactive.Render(fit(" "+label, grid.cellW))
	}
	lines = append(lines, onSurface(fit(header, w), tuiBgSidebar))
	if h < len(lines)+2 {
		return lines[:min(h, len(lines))]
	}
	bodyH := h - len(lines) - 2
	if sheet.SkippedBlankRows > 0 && bodyH > 1 {
		bodyH--
	}
	start := visibleStart(s.tableCursor, len(s.tableRows), bodyH)
	var body []string
	for i := start; i < min(start+bodyH, len(s.tableRows)); i++ {
		body = append(body, m.renderTableRow(sheet.Rows[s.tableRows[i]], grid, i == s.tableCursor, w))
	}
	if len(s.tableRows) == 0 {
		body = centerDiff("No matching rows", w, bodyH)
	}
	lines = append(lines, fillLines(body, w, bodyH)...)
	if len(lines)+2 < h {
		lines = append(lines, m.styles.Muted.Render(fmt.Sprintf(" %d blank rows skipped", sheet.SkippedBlankRows)))
	}
	return append(lines, m.tableCellStrip(w, grid)...)
}

func (m *app) renderTableRow(row model.TableRow, grid tableGrid, selected bool, w int) string {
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
	style := lipgloss.NewStyle().Foreground(tuiTextPrimary)
	line := m.styles.Brand.Render(marker) + lipgloss.NewStyle().Foreground(fg).Render(mark) + " " + style.Bold(true).Render(fit(" "+terminalText(row.Key), grid.pinned))
	for _, i := range grid.cols {
		text, cellStyle := "", style
		if i < len(row.Cells) {
			c := row.Cells[i]
			text = cellInline(c.New)
			switch {
			case row.Status == "D":
				text = cellInline(c.Old)
			case c.Changed && row.Status != "A":
				text = defaultText(cellInline(c.Old), "⟨empty⟩") + " → " + defaultText(cellInline(c.New), "⟨empty⟩")
				cellStyle = cellStyle.Foreground(tuiModified).Background(tuiModifiedBg)
			}
		}
		line += m.styles.PaneDivider.Render("│") + cellStyle.Render(fit(" "+text, grid.cellW))
	}
	return onSurface(fit(line, w), bg)
}

func cellInline(value string) string {
	return terminalText(strings.ReplaceAll(value, "\n", "↵"))
}

func (m *app) tableCellStrip(w int, grid tableGrid) []string {
	s := &m.stage
	row, col, cell, ok := s.activeTableCell()
	if !ok {
		return []string{"", ""}
	}
	scroll := fmt.Sprintf("Row %d/%d", s.tableCursor+1, len(s.tableRows))
	if len(grid.cols) > 0 {
		scroll += fmt.Sprintf(" · Cols %d–%d/%d", s.colOffset+1, s.colOffset+len(grid.cols), len(s.tableCols))
	}
	title := m.styles.Brand.Render(" [" + terminalText(row.Key) + " · " + terminalText(col.Name) + "]")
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
