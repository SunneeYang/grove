package diff

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
)

const (
	maxXLSXXMLBytes     = 64 << 20
	maxWorkbookXMLBytes = 128 << 20
	maxWorkbookSheets   = 256
)

type workbookSheet struct {
	name string
	id   string
}

type xlsxArchive struct {
	raw        []byte
	files      map[string]*zip.File
	remaining  uint64
	ordered    []workbookSheet
	rels       map[string]string
	sharedPath string
}

func openXLSXArchive(ctx context.Context, data []byte) (*xlsxArchive, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	book := &xlsxArchive{
		raw:        data,
		files:      make(map[string]*zip.File, len(reader.File)),
		remaining:  maxWorkbookXMLBytes,
		rels:       make(map[string]string),
		sharedPath: "xl/sharedStrings.xml",
	}
	for _, entry := range reader.File {
		if _, ok := book.files[entry.Name]; ok {
			return nil, fmt.Errorf("duplicate XLSX ZIP entry %q", entry.Name)
		}
		book.files[entry.Name] = entry
	}
	names := make(map[string]bool)
	if err := book.parse(ctx, "xl/workbook.xml", "workbook", "sheet", nil, func(d *xml.Decoder, start xml.StartElement) error {
		var sheet workbookSheet
		for _, attr := range start.Attr {
			switch attr.Name.Local {
			case "name":
				sheet.name = attr.Value
			case "id":
				sheet.id = attr.Value
			}
		}
		if err := d.Skip(); err != nil {
			return err
		}
		if sheet.name == "" || sheet.id == "" || names[sheet.name] || len(book.ordered) >= maxWorkbookSheets {
			return fmt.Errorf("invalid or excessive XLSX sheets")
		}
		names[sheet.name] = true
		book.ordered = append(book.ordered, sheet)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := book.parse(ctx, "xl/_rels/workbook.xml.rels", "Relationships", "Relationship", nil, func(d *xml.Decoder, start xml.StartElement) error {
		var id, targetAttr, mode, relType string
		for _, attr := range start.Attr {
			switch attr.Name.Local {
			case "Id":
				id = attr.Value
			case "Target":
				targetAttr = attr.Value
			case "TargetMode":
				mode = attr.Value
			case "Type":
				relType = attr.Value
			}
		}
		if err := d.Skip(); err != nil {
			return err
		}
		if mode == "External" {
			return nil
		}
		target := path.Clean(path.Join("xl", targetAttr))
		if strings.HasPrefix(targetAttr, "/") {
			target = path.Clean(strings.TrimPrefix(targetAttr, "/"))
		}
		if target == "." || strings.HasPrefix(target, "../") {
			return fmt.Errorf("invalid XLSX relationship path %q", targetAttr)
		}
		if strings.HasSuffix(relType, "/sharedStrings") {
			book.sharedPath = target
		}
		if id == "" || book.rels[id] != "" || len(book.rels) >= 16_384 {
			return fmt.Errorf("invalid or excessive XLSX relationships")
		}
		book.rels[id] = target
		return nil
	}); err != nil {
		return nil, err
	}
	return book, nil
}

func (z *xlsxArchive) consumeBudget(name string, f *zip.File) error {
	if f == nil {
		return fmt.Errorf("missing XLSX entry %q", name)
	}
	if f.UncompressedSize64 > maxXLSXXMLBytes || f.UncompressedSize64 > z.remaining {
		return fmt.Errorf("XLSX XML size limit exceeded in %q", name)
	}
	z.remaining -= f.UncompressedSize64
	return nil
}

func (z *xlsxArchive) readSharedStrings(ctx context.Context) ([]string, error) {
	if z.files[z.sharedPath] == nil {
		return nil, nil
	}
	var shared []string
	onRoot := func(start xml.StartElement) {
		hint := 0
		for _, attr := range start.Attr {
			if attr.Name.Local == "uniqueCount" || (hint == 0 && attr.Name.Local == "count") {
				if n, err := strconv.Atoi(attr.Value); err == nil && n > 0 {
					hint = min(n, maxTableCells)
				}
			}
		}
		if hint > 0 {
			shared = make([]string, 0, hint)
		}
	}
	if err := z.parse(ctx, z.sharedPath, "sst", "si", onRoot, func(d *xml.Decoder, start xml.StartElement) error {
		if len(shared)&255 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if len(shared) >= maxTableCells {
			return fmt.Errorf("too many XLSX shared strings")
		}
		text, err := readXLSXText(d, start.Name)
		if err != nil {
			return err
		}
		shared = append(shared, text)
		return nil
	}); err != nil {
		return nil, err
	}
	return shared, nil
}

func (z *xlsxArchive) readWorksheet(ctx context.Context, sheetName, target string, shared []string, cells *int) (tableSheet, error) {
	out := tableSheet{name: sheetName}
	prevWidth := 0
	if err := z.parse(ctx, target, "worksheet", "row", nil, func(d *xml.Decoder, start xml.StartElement) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(out.rows) >= maxTableRows {
			return fmt.Errorf("sheet %q exceeds %d rows", sheetName, maxTableRows)
		}
		number := 1
		if n := len(out.rows); n != 0 {
			number = out.rows[n-1].number + 1
		}
		for _, attr := range start.Attr {
			if attr.Name.Local == "r" {
				n, err := strconv.Atoi(attr.Value)
				if err != nil || n < number || n > 1_048_576 {
					return fmt.Errorf("invalid XLSX row reference %q", attr.Value)
				}
				number = n
			}
		}
		row, err := readXLSXRow(d, start, number, shared, cells, prevWidth)
		if err != nil {
			return err
		}
		if len(row.values) > 0 {
			prevWidth = len(row.values)
		}
		out.rows = append(out.rows, row)
		return nil
	}); err != nil {
		return tableSheet{}, fmt.Errorf("sheet %q: %w", sheetName, err)
	}
	return out, nil
}

func readXLSX(ctx context.Context, data []byte) ([]tableSheet, error) {
	book, err := openXLSXArchive(ctx, data)
	if err != nil {
		return nil, err
	}
	shared, err := book.readSharedStrings(ctx)
	if err != nil {
		return nil, err
	}
	sheets := make([]tableSheet, 0, len(book.ordered))
	cells := 0
	for _, sheet := range book.ordered {
		target := book.rels[sheet.id]
		if target == "" {
			return nil, fmt.Errorf("missing sheet relationship for %q", sheet.name)
		}
		out, err := book.readWorksheet(ctx, sheet.name, target, shared, &cells)
		if err != nil {
			return nil, err
		}
		sheets = append(sheets, out)
	}
	return sheets, nil
}

type zipEntrySig struct {
	crc32            uint32
	uncompressedSize uint64
	compressedSize   uint64
	method           uint16
}

func sameZIPEntry(a *zip.File, aData []byte, b *zip.File, bData []byte) bool {
	if a == nil || b == nil || a.CRC32 != b.CRC32 ||
		a.UncompressedSize64 != b.UncompressedSize64 ||
		a.CompressedSize64 != b.CompressedSize64 ||
		a.Method != b.Method {
		return false
	}
	offA, errA := a.DataOffset()
	offB, errB := b.DataOffset()
	if errA != nil || errB != nil {
		return false
	}
	n := int64(a.CompressedSize64)
	if offA < 0 || offB < 0 || offA+n > int64(len(aData)) || offB+n > int64(len(bData)) {
		return false
	}
	return bytes.Equal(aData[offA:offA+n], bData[offB:offB+n])
}

// readXLSXPair parses two XLSX workbooks, sharing unchanged sharedStrings.xml
// and unchanged worksheets when ZIP entry CRC32, size, and raw bytes match.
func readXLSXPair(ctx context.Context, oldData, newData []byte) ([]tableSheet, []tableSheet, error) {
	if bytes.Equal(oldData, newData) {
		sheets, err := readXLSX(ctx, oldData)
		return sheets, sheets, err
	}
	oldBook, err := openXLSXArchive(ctx, oldData)
	if err != nil {
		return nil, nil, err
	}
	newBook, err := openXLSXArchive(ctx, newData)
	if err != nil {
		return nil, nil, err
	}
	oldShared, err := oldBook.readSharedStrings(ctx)
	if err != nil {
		return nil, nil, err
	}
	var newShared []string
	oldSharedFile := oldBook.files[oldBook.sharedPath]
	newSharedFile := newBook.files[newBook.sharedPath]
	sameShared := false
	switch {
	case oldSharedFile == nil && newSharedFile == nil:
		sameShared = true
	case sameZIPEntry(oldSharedFile, oldData, newSharedFile, newData):
		if err := newBook.consumeBudget(newBook.sharedPath, newSharedFile); err != nil {
			return nil, nil, err
		}
		newShared = oldShared
		sameShared = true
	default:
		newShared, err = newBook.readSharedStrings(ctx)
		if err != nil {
			return nil, nil, err
		}
	}

	type parsedWorksheet struct {
		file      *zip.File
		rows      []tableRow
		cellCount int
	}
	oldBySig := make(map[zipEntrySig][]parsedWorksheet, len(oldBook.ordered))
	oldSheets := make([]tableSheet, 0, len(oldBook.ordered))
	oldCells := 0
	for _, sheet := range oldBook.ordered {
		target := oldBook.rels[sheet.id]
		if target == "" {
			return nil, nil, fmt.Errorf("missing sheet relationship for %q", sheet.name)
		}
		beforeCells := oldCells
		out, err := oldBook.readWorksheet(ctx, sheet.name, target, oldShared, &oldCells)
		if err != nil {
			return nil, nil, err
		}
		oldSheets = append(oldSheets, out)
		if f := oldBook.files[target]; sameShared && f != nil {
			sig := zipEntrySig{f.CRC32, f.UncompressedSize64, f.CompressedSize64, f.Method}
			oldBySig[sig] = append(oldBySig[sig], parsedWorksheet{file: f, rows: out.rows, cellCount: oldCells - beforeCells})
		}
	}

	newSheets := make([]tableSheet, 0, len(newBook.ordered))
	newCells := 0
	for _, sheet := range newBook.ordered {
		target := newBook.rels[sheet.id]
		if target == "" {
			return nil, nil, fmt.Errorf("missing sheet relationship for %q", sheet.name)
		}
		if sameShared {
			if f := newBook.files[target]; f != nil {
				sig := zipEntrySig{f.CRC32, f.UncompressedSize64, f.CompressedSize64, f.Method}
				var reused *parsedWorksheet
				for i := range oldBySig[sig] {
					if sameZIPEntry(oldBySig[sig][i].file, oldData, f, newData) {
						reused = &oldBySig[sig][i]
						break
					}
				}
				if reused != nil {
					if err := newBook.consumeBudget(target, f); err != nil {
						return nil, nil, fmt.Errorf("sheet %q: %w", sheet.name, err)
					}
					if newCells+reused.cellCount > maxTableCells {
						return nil, nil, fmt.Errorf("sheet %q: invalid or excessive XLSX cells", sheet.name)
					}
					newCells += reused.cellCount
					newSheets = append(newSheets, tableSheet{name: sheet.name, rows: reused.rows})
					continue
				}
			}
		}
		out, err := newBook.readWorksheet(ctx, sheet.name, target, newShared, &newCells)
		if err != nil {
			return nil, nil, err
		}
		newSheets = append(newSheets, out)
	}
	return oldSheets, newSheets, nil
}

func readElementText(d *xml.Decoder, endName xml.Name) (string, error) {
	var first string
	var buf strings.Builder
	chunks := 0
	depth := 1
	for depth > 0 {
		token, err := d.Token()
		if err != nil {
			return "", err
		}
		switch t := token.(type) {
		case xml.CharData:
			if depth == 1 && len(t) > 0 {
				if chunks == 0 {
					first = string(t)
				} else {
					if chunks == 1 {
						buf.WriteString(first)
					}
					buf.Write(t)
				}
				chunks++
			}
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
			if depth == 0 && t.Name != endName {
				return "", fmt.Errorf("mismatched XML end element %q", t.Name.Local)
			}
		}
	}
	if chunks <= 1 {
		return first, nil
	}
	return buf.String(), nil
}

// readXLSXText reads <t> direct children and <r><t> rich-text runs inside <si> or <is>,
// skipping phonetic runs (<rPh>) and run properties (<rPr>) without reflection.
func readXLSXText(d *xml.Decoder, endName xml.Name) (string, error) {
	var first string
	var buf strings.Builder
	parts := 0
	inRun := false
	for {
		token, err := d.Token()
		if err != nil {
			return "", err
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch {
			case t.Name.Local == "t":
				s, err := readElementText(d, t.Name)
				if err != nil {
					return "", err
				}
				if s != "" {
					if parts == 0 {
						first = s
					} else {
						if parts == 1 {
							buf.WriteString(first)
						}
						buf.WriteString(s)
					}
					parts++
				}
			case !inRun && t.Name.Local == "r":
				inRun = true
			default:
				if err := d.Skip(); err != nil {
					return "", err
				}
			}
		case xml.EndElement:
			if inRun && t.Name.Local == "r" {
				inRun = false
				continue
			}
			if !inRun && t.Name == endName {
				if parts <= 1 {
					return first, nil
				}
				return buf.String(), nil
			}
		}
	}
}

func readSharedIndexElement(d *xml.Decoder, endName xml.Name) (idx int, valid bool, raw string, err error) {
	depth := 1
	hasDigit := false
	overflow := false
	var rawBuf strings.Builder
	for depth > 0 {
		token, tokErr := d.Token()
		if tokErr != nil {
			return 0, false, "", tokErr
		}
		switch t := token.(type) {
		case xml.CharData:
			if depth == 1 && len(t) > 0 {
				if !overflow {
					for _, b := range t {
						if b < '0' || b > '9' {
							overflow = true
							break
						}
						hasDigit = true
						idx = idx*10 + int(b-'0')
						if idx > maxTableCells {
							overflow = true
							break
						}
					}
				}
				if overflow {
					rawBuf.Write(t)
				}
			}
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
			if depth == 0 && t.Name != endName {
				return 0, false, "", fmt.Errorf("mismatched XML end element %q", t.Name.Local)
			}
		}
	}
	if !hasDigit || overflow {
		return 0, false, rawBuf.String(), nil
	}
	return idx, true, "", nil
}

func readXLSXRow(d *xml.Decoder, start xml.StartElement, number int, shared []string, cells *int, prevWidth int) (tableRow, error) {
	row := tableRow{number: number}
	if prevWidth > 0 {
		row.values = make([]string, 0, prevWidth)
	}
	nextCol := 0
	for {
		token, err := d.Token()
		if err != nil {
			return row, err
		}
		switch el := token.(type) {
		case xml.EndElement:
			if el.Name == start.Name {
				return row, nil
			}
		case xml.StartElement:
			if el.Name.Local != "c" {
				if err := d.Skip(); err != nil {
					return row, err
				}
				continue
			}
			var ref, cellType string
			for _, attr := range el.Attr {
				switch attr.Name.Local {
				case "r":
					ref = attr.Value
				case "t":
					cellType = attr.Value
				}
			}
			col := nextCol
			if ref != "" {
				col, err = xlsxColumn(ref, number)
				if err != nil {
					return row, err
				}
			}
			if col < nextCol || col >= maxTableColumns {
				return row, fmt.Errorf("invalid or excessive XLSX cells")
			}
			nextCol = col + 1

			var valStr, inlineVal string
			var sharedIdx int
			var sharedValid bool
			var sharedRaw string
			for {
				ctok, cerr := d.Token()
				if cerr != nil {
					return row, cerr
				}
				switch ce := ctok.(type) {
				case xml.EndElement:
					if ce.Name == el.Name {
						goto cellDone
					}
				case xml.StartElement:
					switch ce.Name.Local {
					case "v":
						if cellType == "s" {
							sharedIdx, sharedValid, sharedRaw, err = readSharedIndexElement(d, ce.Name)
							if err != nil {
								return row, err
							}
						} else {
							valStr, err = readElementText(d, ce.Name)
							if err != nil {
								return row, err
							}
						}
					case "is":
						if cellType == "inlineStr" {
							inlineVal, err = readXLSXText(d, ce.Name)
							if err != nil {
								return row, err
							}
						} else if err := d.Skip(); err != nil {
							return row, err
						}
					default:
						if err := d.Skip(); err != nil {
							return row, err
						}
					}
				}
			}
		cellDone:
			value := valStr
			switch cellType {
			case "s":
				if !sharedValid || sharedIdx < 0 || sharedIdx >= len(shared) {
					return row, fmt.Errorf("invalid shared string index %q", sharedRaw)
				}
				value = shared[sharedIdx]
			case "inlineStr":
				value = inlineVal
			case "b":
				switch value {
				case "0", "false":
					value = "FALSE"
				case "1", "true":
					value = "TRUE"
				default:
					return row, fmt.Errorf("invalid XLSX boolean %q", value)
				}
			}
			// Styled-but-empty XLSX cells (<c r="K1" s="..."/>) should not widen the row or create ghost columns.
			if value == "" {
				*cells++
				if *cells > maxTableCells {
					return row, fmt.Errorf("invalid or excessive XLSX cells")
				}
				continue
			}
			if *cells+col+1-len(row.values) > maxTableCells {
				return row, fmt.Errorf("invalid or excessive XLSX cells")
			}
			*cells += col + 1 - len(row.values)
			for len(row.values) < col {
				row.values = append(row.values, "")
			}
			row.values = append(row.values, value)
		}
	}
}

func xlsxColumn(ref string, row int) (int, error) {
	col, i := 0, 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		col = col*26 + int(ref[i]-'A'+1)
		i++
		if col > maxTableColumns {
			break
		}
	}
	r, err := strconv.Atoi(ref[i:])
	if col == 0 || col > maxTableColumns || err != nil || r != row {
		return 0, fmt.Errorf("invalid XLSX cell reference %q", ref)
	}
	return col - 1, nil
}

func (z *xlsxArchive) parse(ctx context.Context, name, rootName, member string, onRoot func(xml.StartElement), read func(*xml.Decoder, xml.StartElement) error) error {
	f := z.files[name]
	if err := z.consumeBudget(name, f); err != nil {
		return err
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	// The ZIP checksum reader validates actual size at EOF. Limit the stream too
	// so a forged directory size cannot make the XML decoder allocate beyond it.
	limited := &io.LimitedReader{R: r, N: int64(f.UncompressedSize64) + 1}
	br := bufio.NewReaderSize(limited, 32*1024)
	d := xml.NewDecoder(br)
	depth, rootSeen := 0, false
	for {
		token, err := d.Token()
		if err == io.EOF {
			if !rootSeen || depth != 0 || limited.N == 0 {
				return fmt.Errorf("invalid or oversized XLSX XML in %q", name)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("read XLSX XML %q: %w", name, err)
		}
		switch start := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if rootSeen || start.Name.Local != rootName {
					return fmt.Errorf("expected XLSX %s root in %q", rootName, name)
				}
				rootSeen = true
				if onRoot != nil {
					onRoot(start)
				}
			}
			if depth > 0 && start.Name.Local == member {
				if err := read(d, start); err != nil {
					return err
				}
			} else {
				depth++
			}
		case xml.EndElement:
			depth--
		}
		if ctx.Err() != nil && depth <= 1 {
			return ctx.Err()
		}
	}
}
