package diff

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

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

func readTable(ctx context.Context, data []byte, filename string) ([]tableSheet, error) {
	if filename == "" {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == ".xlsx" {
		return readXLSX(ctx, data)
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
		if len(sheet.rows)&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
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
	needNonblank := auto || format == "mova" || format == "vertical"

	// Fuse blank-row filtering, width computation, and nonemptyCol detection into one pass.
	var nonblank []tableRow
	hasBlank := false
	var nonemptyCol []bool
	for idx, row := range rows {
		rowNonBlank := false
		for i, val := range row.values {
			if strings.TrimSpace(val) != "" {
				rowNonBlank = true
				if i >= len(nonemptyCol) {
					next := make([]bool, i+1)
					copy(next, nonemptyCol)
					nonemptyCol = next
				}
				nonemptyCol[i] = true
			}
		}
		if needNonblank {
			if !rowNonBlank {
				if !hasBlank {
					nonblank = make([]tableRow, idx, len(rows))
					copy(nonblank, rows[:idx])
					hasBlank = true
				}
			} else if hasBlank {
				nonblank = append(nonblank, row)
			}
		}
	}
	if needNonblank && !hasBlank {
		nonblank = rows
	}
	width, headerRows := len(nonemptyCol), 1
	if auto && len(nonblank) > 0 {
		// Check horizontal Mova type rows BEFORE scanning all rows in isVerticalTable.
		if len(nonblank) >= 4 && (isTypeRow(nonblank[0].values, nonblank[1].values, 2) ||
			isTypeRow(nonblank[0].values, nonblank[2].values, 2)) {
			h.mode = "mova"
		} else if len(nonblank) >= 4 && width <= 1 && (isTypeRow(nonblank[0].values, nonblank[1].values, 1) ||
			isTypeRow(nonblank[0].values, nonblank[2].values, 1)) {
			h.mode = "mova"
		} else {
			vertical := isVerticalTable(nonblank[0].values, nonblank[1:], width)
			switch {
			case !vertical && len(nonblank) >= 4 && (isTypeRow(nonblank[0].values, nonblank[1].values, 1) ||
				isTypeRow(nonblank[0].values, nonblank[2].values, 1)):
				h.mode = "mova"
			case vertical:
				h.mode = "vertical"
			}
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
	reserved := make(map[string]bool, width)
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

func verticalKey(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "id", "key", "name", "field", "enum", "字段名", "枚举名", "配置项":
		return true
	}
	return false
}

func isVerticalTable(header []string, nonblankRows []tableRow, width int) bool {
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
	nonempty := len(nonblankRows)
	if nonempty < 3 {
		return false
	}
	matches := make([]int, width)
	for _, row := range nonblankRows {
		limit := min(width, len(row.values))
		for i := range limit {
			if isTableType(row.values[i]) {
				matches[i]++
			}
		}
	}
	return slices.ContainsFunc(matches, func(n int) bool { return n*2 >= nonempty })
}

func isTableType(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) == 0 {
		return false
	}
	c0 := value[0]
	if (c0 < 'a' || c0 > 'z') && (c0 < 'A' || c0 > 'Z') {
		return false
	}
	value = strings.TrimRight(value, "[]?")
	if i := strings.IndexAny(value, "<{("); i >= 0 {
		value = strings.TrimSpace(value[:i])
	} else if len(value) > 32 {
		return false
	}
	if len(value) < 3 || len(value) > 7 {
		return false
	}
	var lower [7]byte
	for i := range len(value) {
		b := value[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		lower[i] = b
	}
	switch string(lower[:len(value)]) {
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

func compareTables(ctx context.Context, old, next []tableSheet, opts TableDiffOptions) ([]model.TableSheetDiff, error) {
	prev := make(map[string]tableSheet, len(old))
	for _, sheet := range old {
		prev[sheet.name] = sheet
	}
	type sheetPair struct {
		old, next tableSheet
	}
	pairs := make([]sheetPair, 0, max(len(old), len(next)))
	for _, sheet := range next {
		pairs = append(pairs, sheetPair{old: prev[sheet.name], next: sheet})
		delete(prev, sheet.name)
	}
	for _, sheet := range old {
		if _, ok := prev[sheet.name]; ok {
			pairs = append(pairs, sheetPair{old: sheet})
		}
	}
	if len(pairs) == 0 {
		return []model.TableSheetDiff{}, nil
	}
	if len(pairs) == 1 {
		sheet, _, err := compareTableSheet(ctx, pairs[0].old, pairs[0].next, maxTableCells, opts)
		if err != nil {
			return nil, err
		}
		return []model.TableSheetDiff{sheet}, nil
	}
	sheets := make([]model.TableSheetDiff, len(pairs))
	costs := make([]int, len(pairs))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(min(runtime.GOMAXPROCS(0), 8))
	for i, p := range pairs {
		g.Go(func() error {
			sheet, cost, err := compareTableSheet(gctx, p.old, p.next, maxTableCells, opts)
			if err != nil {
				return err
			}
			sheets[i] = sheet
			costs[i] = cost
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	budget := maxTableCells
	for _, cost := range costs {
		if cost > budget {
			return nil, fmt.Errorf("table diff exceeds the cell limit")
		}
		budget -= cost
	}
	return sheets, nil
}

func compareIdenticalTableSheet(ctx context.Context, sheet tableSheet, maxBudget int, opts TableDiffOptions) (model.TableSheetDiff, int, error) {
	h := readHeader(sheet, opts.Format)
	result := model.TableSheetDiff{
		Name:             sheet.name,
		HeaderMode:       h.mode,
		HeaderNameRow:    h.nameRow,
		Status:           "=",
		SkippedBlankRows: h.skipped * 2,
	}
	colCount := len(h.names)
	cols := make([]int, colCount)
	result.Columns = make([]model.TableColumn, colCount)
	for i, name := range h.names {
		ci := h.index[name]
		cols[i] = ci
		result.Columns[i] = model.TableColumn{
			Name:          name,
			ColumnDesc:    h.desc[ci],
			HeaderRows:    slices.Clone(h.headerRows[ci]),
			OldHeaderRows: slices.Clone(h.headerRows[ci]),
		}
	}
	worst := colCount * 2 * len(h.rows)
	if worst > maxBudget {
		return result, 0, fmt.Errorf("table diff exceeds the cell limit")
	}
	keys, keyCols, err := tableKeysSingle(ctx, h, h.names, opts)
	if err != nil {
		return result, 0, err
	}
	result.KeyColumn = strings.Join(keys, " + ")
	if opts.ChangedOnly {
		result.Rows = []model.TableRow{}
		return result, worst, nil
	}
	totalRows := len(h.rows)
	cellSlab := make([]model.TableCell, totalRows*colCount)
	result.Rows = make([]model.TableRow, totalRows)
	slabOffset := 0
	for i, row := range h.rows {
		if i&1023 == 0 && ctx.Err() != nil {
			return result, 0, ctx.Err()
		}
		cells := cellSlab[slabOffset : slabOffset+colCount : slabOffset+colCount]
		slabOffset += colCount
		for j, ci := range cols {
			v := cellValue(row.values, ci)
			cells[j] = model.TableCell{Old: v, New: v}
		}
		var keyLabel string
		if len(keyCols) > 0 {
			_, keyLabel = tableKey(row, keyCols)
		}
		if keyLabel == "" {
			keyLabel = strconv.Itoa(i + 1)
		}
		result.Rows[i] = model.TableRow{
			Key:    keyLabel,
			OldRow: row.number,
			NewRow: row.number,
			Status: "=",
			Cells:  cells,
		}
	}
	return result, worst, nil
}

func compareTableSheet(ctx context.Context, old, next tableSheet, maxBudget int, opts TableDiffOptions) (model.TableSheetDiff, int, error) {
	if err := ctx.Err(); err != nil {
		return model.TableSheetDiff{}, 0, err
	}
	if old.name != "" && next.name != "" &&
		len(old.rows) == len(next.rows) &&
		(len(old.rows) == 0 || &old.rows[0] == &next.rows[0]) {
		return compareIdenticalTableSheet(ctx, next, maxBudget, opts)
	}
	var a, b tableHeader
	if len(old.rows) >= 128 && len(next.rows) >= 128 {
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			a = readHeader(old, opts.Format)
		}()
		b = readHeader(next, opts.Format)
		wg.Wait()
	} else {
		a, b = readHeader(old, opts.Format), readHeader(next, opts.Format)
	}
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
	colCount := len(names)
	oldCols, newCols := make([]int, colCount), make([]int, colCount)
	result.Columns = make([]model.TableColumn, 0, colCount)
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
	worst := colCount * (len(a.rows) + len(b.rows))
	if worst > maxBudget {
		return result, 0, fmt.Errorf("table diff exceeds the cell limit")
	}

	keys, oldKey, newKey, err := tableKeys(ctx, a, b, names, opts)
	if err != nil {
		return result, 0, err
	}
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
	oldCounts := make(map[string]int, len(a.rows))
	newCounts := make(map[string]int, len(b.rows))
	oldKeys := make([]alignmentKey, len(a.rows))
	oldRows := make(map[alignmentKey]int, len(a.rows))
	for i, row := range a.rows {
		if i&1023 == 0 && ctx.Err() != nil {
			return result, 0, ctx.Err()
		}
		oldKeys[i] = rowKey(i, row, oldKey, oldCounts)
		oldRows[oldKeys[i]] = i
	}
	bMatches := make([]int, len(b.rows))
	bKeys := make([]alignmentKey, len(b.rows))
	for i, row := range b.rows {
		if i&1023 == 0 && ctx.Err() != nil {
			return result, 0, ctx.Err()
		}
		key := rowKey(i, row, newKey, newCounts)
		bKeys[i] = key
		if oi, ok := oldRows[key]; ok {
			bMatches[i] = oi
			delete(oldRows, key)
		} else {
			bMatches[i] = -1
		}
	}

	totalRows := len(b.rows) + len(oldRows)
	cellSlab := make([]model.TableCell, totalRows*colCount)
	result.Rows = make([]model.TableRow, 0, totalRows)
	var pairedRows, pairedOld []int
	if result.KeyColumn != "" {
		pairedRows = make([]int, 0, len(b.rows))
		pairedOld = make([]int, 0, len(b.rows))
	}
	slabOffset := 0
	for i, row := range b.rows {
		if i&1023 == 0 && ctx.Err() != nil {
			return result, 0, ctx.Err()
		}
		cells := cellSlab[slabOffset : slabOffset+colCount : slabOffset+colCount]
		slabOffset += colCount
		key := bKeys[i]
		if oi := bMatches[i]; oi >= 0 {
			if key.position == 0 {
				pairedRows = append(pairedRows, len(result.Rows))
				pairedOld = append(pairedOld, oi)
			}
			result.Rows = append(result.Rows, diffTableRow(label(key), a.rows[oi], row, oldCols, newCols, cells))
		} else {
			result.Rows = append(result.Rows, diffTableRow(label(key), tableRow{}, row, oldCols, newCols, cells))
		}
	}
	for i, row := range a.rows {
		if i&1023 == 0 && ctx.Err() != nil {
			return result, 0, ctx.Err()
		}
		key := oldKeys[i]
		if _, exists := oldRows[key]; exists {
			cells := cellSlab[slabOffset : slabOffset+colCount : slabOffset+colCount]
			slabOffset += colCount
			result.Rows = append(result.Rows, diffTableRow(label(key), row, tableRow{}, oldCols, newCols, cells))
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
	if opts.ChangedOnly {
		filtered := make([]model.TableRow, 0, min(len(result.Rows), result.Added+result.Removed+result.Modified+result.Moved))
		for _, row := range result.Rows {
			if row.Status != "=" || row.Moved {
				row.Cells = slices.Clone(row.Cells)
				filtered = append(filtered, row)
			}
		}
		result.Rows = filtered
	}
	return result, worst, nil
}

func tableKeysSingle(ctx context.Context, h tableHeader, names []string, opts TableDiffOptions) (keys []string, cols []int, err error) {
	if opts.AlignByRow {
		return nil, nil, nil
	}
	indexes := func(columns []string) []int {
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
		return opts.Keys, indexes(opts.Keys), nil
	}
	vertical := h.mode == "vertical"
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
	seen := make(map[string]struct{}, len(h.rows))
	try := func(columns []string, requireComplete bool) ([]int, bool, error) {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		idx := indexes(columns)
		if len(h.rows) != 0 && slices.Contains(idx, -1) {
			return nil, false, nil
		}
		hasVals, unique, err := uniqueKeys(ctx, h.rows, idx, requireComplete, seen)
		if err != nil {
			return nil, false, err
		}
		return idx, hasVals && unique, nil
	}
	for _, name := range candidates {
		c := []string{name}
		idx, ok, err := try(c, false)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			return c, idx, nil
		}
	}
	if len(names) >= 2 {
		idx, ok, err := try(names[:2], true)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			return names[:2], idx, nil
		}
	}
	return nil, nil, nil
}

func tableKeys(ctx context.Context, a, b tableHeader, names []string, opts TableDiffOptions) (keys []string, before, after []int, err error) {
	if opts.AlignByRow {
		return nil, nil, nil, nil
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
		return opts.Keys, indexes(a, opts.Keys), indexes(b, opts.Keys), nil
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
	seen := make(map[string]struct{}, max(len(a.rows), len(b.rows)))
	try := func(columns []string, requireComplete bool) ([]int, []int, bool, error) {
		if err := ctx.Err(); err != nil {
			return nil, nil, false, err
		}
		oi, ni := indexes(a, columns), indexes(b, columns)
		if len(a.rows) != 0 && slices.Contains(oi, -1) || len(b.rows) != 0 && slices.Contains(ni, -1) {
			return nil, nil, false, nil
		}
		oh, ou, err := uniqueKeys(ctx, a.rows, oi, requireComplete, seen)
		if err != nil || !ou {
			return nil, nil, false, err
		}
		nh, nu, err := uniqueKeys(ctx, b.rows, ni, requireComplete, seen)
		if err != nil {
			return nil, nil, false, err
		}
		return oi, ni, nu && (oh || nh), nil
	}
	for _, name := range candidates {
		cols := []string{name}
		oi, ni, ok, err := try(cols, false)
		if err != nil {
			return nil, nil, nil, err
		}
		if ok {
			return cols, oi, ni, nil
		}
	}
	if len(names) >= 2 {
		oi, ni, ok, err := try(names[:2], true)
		if err != nil {
			return nil, nil, nil, err
		}
		if ok {
			return names[:2], oi, ni, nil
		}
	}
	return nil, nil, nil, nil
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
	var key, display strings.Builder
	var numBuf [20]byte
	for i, col := range columns {
		value := cellValue(row.values, col)
		if strings.TrimSpace(value) == "" {
			return "", ""
		}
		// Length prefixes preserve boundaries when a cell itself contains a separator.
		if i > 0 {
			key.WriteByte('\x1f')
			display.WriteString(" | ")
		}
		key.Write(strconv.AppendInt(numBuf[:0], int64(len(value)), 10))
		key.WriteByte(':')
		key.WriteString(value)
		display.WriteString(value)
	}
	return key.String(), display.String()
}

func tableKeyValue(row tableRow, columns []int) string {
	switch len(columns) {
	case 0:
		return ""
	case 1:
		value := cellValue(row.values, columns[0])
		if strings.TrimSpace(value) != "" {
			return value
		}
		return ""
	}
	var key strings.Builder
	var numBuf [20]byte
	for i, col := range columns {
		value := cellValue(row.values, col)
		if strings.TrimSpace(value) == "" {
			return ""
		}
		if i > 0 {
			key.WriteByte('\x1f')
		}
		key.Write(strconv.AppendInt(numBuf[:0], int64(len(value)), 10))
		key.WriteByte(':')
		key.WriteString(value)
	}
	return key.String()
}

func uniqueKeys(ctx context.Context, rows []tableRow, columns []int, requireComplete bool, seen map[string]struct{}) (hasValues, unique bool, err error) {
	clear(seen)
	for i, row := range rows {
		if i&1023 == 0 && ctx.Err() != nil {
			return false, false, ctx.Err()
		}
		key := tableKeyValue(row, columns)
		if key == "" {
			if requireComplete {
				return false, false, nil
			}
			continue
		}
		if _, ok := seen[key]; ok {
			return true, false, nil
		}
		seen[key] = struct{}{}
	}
	return len(seen) > 0, true, nil
}

func diffTableRow(key string, old, next tableRow, oldCols, newCols []int, cells []model.TableCell) model.TableRow {
	row := model.TableRow{Key: key, OldRow: old.number, NewRow: next.number, Status: "=", Cells: cells}
	for i, oi := range oldCols {
		a, b := cellValue(old.values, oi), cellValue(next.values, newCols[i])
		cells[i] = model.TableCell{Old: a, New: b, Changed: a != b}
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
