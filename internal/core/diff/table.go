package diff

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"grove/internal/core/model"
)

const (
	maxTableRows    = 50_000
	maxTableColumns = 16_384
	maxTableCells   = 1_000_000
)

type tableSheet struct {
	name string
	rows []tableRow
}

type tableRow struct {
	number int
	values []string
}

func readTable(data []byte, filename string) ([]tableSheet, error) {
	if filename == "" {
		return nil, nil
	}
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == ".xlsx" {
		return readXLSX(data)
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("table text is not valid UTF-8")
	}
	r := csv.NewReader(bytes.NewReader(data))
	if ext == ".tsv" {
		r.Comma = '\t'
	}
	r.LazyQuotes, r.FieldsPerRecord = true, -1
	sheet := tableSheet{name: "Table"}
	cells := 0
	for {
		row, err := r.Read()
		if err == io.EOF {
			return []tableSheet{sheet}, nil
		}
		if err != nil {
			return nil, err
		}
		cells += len(row)
		if len(sheet.rows) == maxTableRows || len(row) > maxTableColumns || cells > maxTableCells {
			return nil, fmt.Errorf("table exceeds row, column, or cell limits")
		}
		line, _ := r.FieldPos(0)
		sheet.rows = append(sheet.rows, tableRow{line, row})
	}
}

type tableHeader struct {
	names      []string
	desc       []string
	headerRows [][]string
	nameRow    int
	index      map[string]int
	rows       []tableRow
	mode       string
	skipped    int
}

func cellValue(row []string, col int) string {
	if col < 0 || col >= len(row) {
		return ""
	}
	return row[col]
}

func readHeader(sheet tableSheet, format string) tableHeader {
	h := tableHeader{mode: "standard", index: make(map[string]int)}
	switch format {
	case "standard", "vertical", "mova", "headerless":
		h.mode = format
	}
	if len(sheet.rows) == 0 {
		return h
	}
	rows := sheet.rows
	auto := format == "" || format == "auto"
	var nonblank []tableRow
	if auto || format == "mova" || format == "vertical" {
		nonblank = slices.DeleteFunc(slices.Clone(rows), blankTableRow)
	}
	width, headerRows := 0, 1
	for _, row := range rows {
		for i := len(row.values) - 1; i >= width; i-- {
			if strings.TrimSpace(row.values[i]) != "" {
				width = i + 1
				break
			}
		}
	}
	if auto && len(nonblank) > 0 {
		vertical := isVerticalTable(nonblank[0].values, nonblank[1:], width)
		minTypes := 1
		if vertical && width > 1 {
			// A vertical type column alone is insufficient evidence of a horizontal header.
			minTypes = 2
		}
		switch {
		case len(nonblank) >= 4 && (isTypeRow(nonblank[0].values, nonblank[1].values, minTypes) ||
			isTypeRow(nonblank[0].values, nonblank[2].values, minTypes)):
			h.mode = "mova"
		case vertical:
			h.mode = "vertical"
		}
	}
	if h.mode == "mova" || h.mode == "vertical" {
		h.skipped, rows = len(rows)-len(nonblank), nonblank
		if len(rows) == 0 {
			return h
		}
	}
	title := rows[0].values
	switch h.mode {
	case "headerless":
		title, headerRows = nil, 0
	case "mova":
		headerRows = min(4, len(rows))
		if headerRows >= 3 && isScopeRow(rows[0].values) {
			switch {
			case isTypeRow(rows[0].values, rows[1].values, 1):
				h.nameRow, title = 2, rows[2].values
			case headerRows >= 4 && isTypeRow(rows[0].values, rows[2].values, 1):
				h.nameRow, title = 1, rows[1].values
			}
		}
	}
	nonemptyCol := make([]bool, width)
	for _, row := range rows {
		limit := min(width, len(row.values))
		for i := range limit {
			if !nonemptyCol[i] && strings.TrimSpace(row.values[i]) != "" {
				nonemptyCol[i] = true
			}
		}
	}
	reserved := make(map[string]bool)
	for i := range width {
		if !nonemptyCol[i] {
			continue
		}
		if name := strings.TrimSpace(cellValue(title, i)); name != "" {
			reserved[name] = true
		}
	}
	h.desc = make([]string, width)
	h.headerRows = make([][]string, width)
	for i := range width {
		if !nonemptyCol[i] {
			continue
		}
		name := strings.TrimSpace(cellValue(title, i))
		if name == "" {
			name = fmt.Sprintf("Column %d", i+1)
		}
		if _, exists := h.index[name]; exists {
			base := name
			for suffix := 2; reserved[name]; suffix++ {
				name = fmt.Sprintf("%s (%d)", base, suffix)
			}
		}
		reserved[name] = true
		h.index[name] = i
		h.names = append(h.names, name)
		var metadata []string
		for r := range headerRows {
			if r == h.nameRow {
				continue
			}
			if part := strings.TrimSpace(cellValue(rows[r].values, i)); part != "" {
				metadata = append(metadata, part)
			}
		}
		h.desc[i] = strings.Join(metadata, "\n")
		colHeaders := make([]string, headerRows)
		for r := range headerRows {
			colHeaders[r] = strings.TrimSpace(cellValue(rows[r].values, i))
		}
		h.headerRows[i] = colHeaders
	}
	h.rows = rows[headerRows:]
	return h
}

func blankTableRow(row tableRow) bool {
	return !slices.ContainsFunc(row.values, func(value string) bool { return strings.TrimSpace(value) != "" })
}

func verticalKey(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "id", "key", "name", "field", "enum", "字段名", "枚举名", "配置项":
		return true
	}
	return false
}

func isVerticalTable(header []string, rows []tableRow, width int) bool {
	hasKey, hasValue := false, false
	for _, name := range header {
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "field", "key", "name", "枚举名", "字段名":
			hasKey = true
		case "value", "值":
			hasValue = true
		}
	}
	if hasKey && hasValue {
		return true
	}
	matches := make([]int, width)
	nonempty := 0
	for _, row := range rows {
		if blankTableRow(row) {
			continue
		}
		nonempty++
		for i, value := range row.values {
			if isTableType(value) {
				matches[i]++
			}
		}
	}
	return nonempty >= 3 && slices.ContainsFunc(matches, func(n int) bool { return n*2 >= nonempty })
}

func isTableType(value string) bool {
	value = strings.TrimRight(strings.ToLower(strings.TrimSpace(value)), "[]?")
	if i := strings.IndexAny(value, "<{("); i >= 0 {
		value = strings.TrimSpace(value[:i])
	}
	switch value {
	case "int", "integer", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "float", "float32", "float64",
		"string", "bool", "boolean", "long", "short", "double", "number", "array", "map", "json", "list", "dict", "enum", "byte":
		return true
	}
	return false
}

func isTypeRow(header, row []string, minTypes int) bool {
	nonempty, matching := 0, 0
	for i, name := range header {
		if strings.TrimSpace(name) != "" {
			nonempty++
			if isTableType(cellValue(row, i)) {
				matching++
			}
		}
	}
	return matching >= minTypes && matching*2 >= nonempty
}

func isTableScope(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "all", "client", "server", "none", "both", "common", "c", "s", "cs", "sc":
		return true
	}
	return false
}

func isScopeRow(row []string) bool {
	nonempty, matching := 0, 0
	for _, cell := range row {
		if strings.TrimSpace(cell) != "" {
			nonempty++
			if isTableScope(cell) {
				matching++
			}
		}
	}
	return nonempty >= 2 && matching*2 >= nonempty
}

func compareTables(old, next []tableSheet, opts TableDiffOptions) ([]model.TableSheetDiff, error) {
	prev := make(map[string]tableSheet, len(old))
	for _, sheet := range old {
		prev[sheet.name] = sheet
	}
	var sheets []model.TableSheetDiff
	budget := maxTableCells
	add := func(a, b tableSheet) error {
		sheet, err := compareTableSheet(a, b, &budget, opts)
		if err == nil {
			sheets = append(sheets, sheet)
		}
		return err
	}
	for _, sheet := range next {
		if err := add(prev[sheet.name], sheet); err != nil {
			return nil, err
		}
		delete(prev, sheet.name)
	}
	for _, sheet := range old {
		if _, ok := prev[sheet.name]; ok {
			if err := add(sheet, tableSheet{}); err != nil {
				return nil, err
			}
		}
	}
	return sheets, nil
}

func compareTableSheet(old, next tableSheet, budget *int, opts TableDiffOptions) (model.TableSheetDiff, error) {
	a, b := readHeader(old, opts.Format), readHeader(next, opts.Format)
	if opts.Format == "" || opts.Format == "auto" {
		if a.mode == "vertical" && b.mode == "standard" {
			b = readHeader(next, "vertical")
		} else if b.mode == "vertical" && a.mode == "standard" {
			a = readHeader(old, "vertical")
		}
	}
	result := model.TableSheetDiff{Name: next.name, HeaderMode: b.mode, HeaderNameRow: b.nameRow, Status: "=", SkippedBlankRows: a.skipped + b.skipped}
	switch {
	case old.name == "":
		result.Status = "A"
	case next.name == "":
		result.Name, result.HeaderMode, result.HeaderNameRow, result.Status = old.name, a.mode, a.nameRow, "D"
	}
	names := slices.Clone(b.names)
	for _, name := range a.names {
		if _, ok := b.index[name]; !ok {
			names = append(names, name)
		}
	}
	oldCols, newCols := make([]int, len(names)), make([]int, len(names))
	for i, name := range names {
		oi, oldOK := a.index[name]
		ni, newOK := b.index[name]
		column := model.TableColumn{Name: name}
		if newOK {
			column.ColumnDesc = b.desc[ni]
			column.HeaderRows = slices.Clone(b.headerRows[ni])
		}
		if oldOK {
			column.OldHeaderRows = slices.Clone(a.headerRows[oi])
		}
		switch {
		case !oldOK:
			oi, column.Status = -1, "A"
			result.AddedColumns = append(result.AddedColumns, name)
		case !newOK:
			ni, column.Status = -1, "D"
			column.ColumnDesc = a.desc[oi]
			column.HeaderRows = slices.Clone(a.headerRows[oi])
			result.RemovedColumns = append(result.RemovedColumns, name)
		case a.desc[oi] != b.desc[ni] || !slices.Equal(a.headerRows[oi], b.headerRows[ni]):
			column.Status = "M"
			if result.Status == "=" {
				result.Status = "M"
			}
		}
		oldCols[i], newCols[i] = oi, ni
		result.Columns = append(result.Columns, column)
	}
	worst := len(names) * (len(a.rows) + len(b.rows))
	if worst > *budget {
		return result, fmt.Errorf("table diff exceeds the cell limit")
	}
	*budget -= worst

	keys, oldKey, newKey := tableKeys(a, b, names, opts)
	result.KeyColumn = strings.Join(keys, " + ")
	type alignmentKey struct {
		text, display        string
		position, occurrence int
	}
	rowKey := func(i int, row tableRow, columns []int, counts map[string]int) alignmentKey {
		value, display := tableKey(row, columns)
		if value == "" {
			return alignmentKey{position: i + 1}
		}
		counts[value]++
		return alignmentKey{text: value, display: display, occurrence: counts[value]}
	}
	label := func(key alignmentKey) string {
		if key.position != 0 {
			return strconv.Itoa(key.position)
		}
		return key.display
	}
	oldCounts, newCounts := make(map[string]int), make(map[string]int)
	oldKeys := make([]alignmentKey, len(a.rows))
	oldRows := make(map[alignmentKey]int, len(a.rows))
	for i, row := range a.rows {
		oldKeys[i] = rowKey(i, row, oldKey, oldCounts)
		oldRows[oldKeys[i]] = i
	}
	var pairedRows, pairedOld []int
	for i, row := range b.rows {
		key := rowKey(i, row, newKey, newCounts)
		if oi, ok := oldRows[key]; ok {
			if key.position == 0 {
				pairedRows = append(pairedRows, len(result.Rows))
				pairedOld = append(pairedOld, oi)
			}
			result.Rows = append(result.Rows, diffTableRow(label(key), a.rows[oi], row, oldCols, newCols))
			delete(oldRows, key)
		} else {
			result.Rows = append(result.Rows, diffTableRow(label(key), tableRow{}, row, oldCols, newCols))
		}
	}
	for i, row := range a.rows {
		key := oldKeys[i]
		if _, exists := oldRows[key]; exists {
			result.Rows = append(result.Rows, diffTableRow(label(key), row, tableRow{}, oldCols, newCols))
		}
	}
	// Changes to relative order are inversions among keys present on both sides.
	if result.KeyColumn != "" {
		maxOld, minOld := -1, len(a.rows)
		for i, oi := range pairedOld {
			result.Rows[pairedRows[i]].Moved = oi < maxOld
			maxOld = max(maxOld, oi)
		}
		for i := len(pairedOld) - 1; i >= 0; i-- {
			oi := pairedOld[i]
			result.Rows[pairedRows[i]].Moved = result.Rows[pairedRows[i]].Moved || oi > minOld
			minOld = min(minOld, oi)
		}
	}
	for _, row := range result.Rows {
		switch row.Status {
		case "A":
			result.Added++
		case "D":
			result.Removed++
		case "M":
			result.Modified++
		}
		if row.Moved {
			result.Moved++
		}
	}
	if result.Status == "=" && result.Added+result.Removed+result.Modified+result.Moved+len(result.AddedColumns)+len(result.RemovedColumns) > 0 {
		result.Status = "M"
	}
	return result, nil
}

func tableKeys(a, b tableHeader, names []string, opts TableDiffOptions) (keys []string, before, after []int) {
	if opts.AlignByRow {
		return nil, nil, nil
	}
	indexes := func(h tableHeader, columns []string) []int {
		result := make([]int, len(columns))
		for i, name := range columns {
			col, exists := h.index[name]
			if !exists {
				col = -1
			}
			result[i] = col
		}
		return result
	}
	if len(opts.Keys) > 0 {
		return opts.Keys, indexes(a, opts.Keys), indexes(b, opts.Keys)
	}
	vertical := a.mode == "vertical" || b.mode == "vertical"
	candidates := slices.Clone(names)
	preferred := func(name string) bool {
		if vertical {
			return verticalKey(name)
		}
		return strings.EqualFold(name, "id") || strings.EqualFold(name, "key")
	}
	slices.SortStableFunc(candidates, func(a, b string) int {
		if preferred(a) == preferred(b) {
			return 0
		}
		if preferred(a) {
			return -1
		}
		return 1
	})
	try := func(columns []string, requireComplete bool) ([]int, []int, bool) {
		oi, ni := indexes(a, columns), indexes(b, columns)
		if len(a.rows) != 0 && slices.Contains(oi, -1) || len(b.rows) != 0 && slices.Contains(ni, -1) {
			return nil, nil, false
		}
		oh, ou := uniqueKeys(a.rows, oi, requireComplete)
		nh, nu := uniqueKeys(b.rows, ni, requireComplete)
		return oi, ni, ou && nu && (oh || nh)
	}
	for _, name := range candidates {
		keys := []string{name}
		if oi, ni, ok := try(keys, false); ok {
			return keys, oi, ni
		}
	}
	if len(names) >= 2 {
		if oi, ni, ok := try(names[:2], true); ok {
			return names[:2], oi, ni
		}
	}
	return nil, nil, nil
}

func tableKey(row tableRow, columns []int) (string, string) {
	switch len(columns) {
	case 0:
		return "", ""
	case 1:
		value := cellValue(row.values, columns[0])
		if strings.TrimSpace(value) != "" {
			return value, value
		}
		return "", ""
	}
	values := make([]string, len(columns))
	var key strings.Builder
	for i, col := range columns {
		value := cellValue(row.values, col)
		if strings.TrimSpace(value) == "" {
			return "", ""
		}
		values[i] = value
		// Length prefixes preserve boundaries when a cell itself contains a separator.
		if i > 0 {
			key.WriteByte('\x1f')
		}
		fmt.Fprintf(&key, "%d:%s", len(value), value)
	}
	return key.String(), strings.Join(values, " | ")
}

func uniqueKeys(rows []tableRow, columns []int, requireComplete bool) (hasValues, unique bool) {
	seen := make(map[string]struct{})
	for _, row := range rows {
		key, _ := tableKey(row, columns)
		if key == "" {
			if requireComplete {
				return false, false
			}
			continue
		}
		if _, ok := seen[key]; ok {
			return true, false
		}
		seen[key] = struct{}{}
	}
	return len(seen) > 0, true
}

func diffTableRow(key string, old, next tableRow, oldCols, newCols []int) model.TableRow {
	row := model.TableRow{Key: key, OldRow: old.number, NewRow: next.number, Status: "=", Cells: make([]model.TableCell, len(oldCols))}
	for i, oi := range oldCols {
		a, b := cellValue(old.values, oi), cellValue(next.values, newCols[i])
		row.Cells[i] = model.TableCell{Old: a, New: b, Changed: a != b}
		if a != b {
			row.Status = "M"
		}
	}
	switch {
	case old.number == 0:
		row.Status = "A"
	case next.number == 0:
		row.Status = "D"
	}
	return row
}
