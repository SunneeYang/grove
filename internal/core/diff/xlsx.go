package diff

import (
	"archive/zip"
	"bytes"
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

type xlsxArchive struct {
	files     map[string]*zip.File
	remaining uint64
}

func readXLSX(data []byte) ([]tableSheet, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	book := xlsxArchive{files: make(map[string]*zip.File, len(reader.File)), remaining: maxWorkbookXMLBytes}
	for _, entry := range reader.File {
		if _, ok := book.files[entry.Name]; ok {
			return nil, fmt.Errorf("duplicate XLSX ZIP entry %q", entry.Name)
		}
		book.files[entry.Name] = entry
	}
	type workbookSheet struct {
		Name string `xml:"name,attr"`
		ID   string `xml:"id,attr"`
	}
	var ordered []workbookSheet
	names := make(map[string]bool)
	if err := book.parse("xl/workbook.xml", "workbook", "sheet", func(d *xml.Decoder, start xml.StartElement) error {
		var sheet workbookSheet
		if err := d.DecodeElement(&sheet, &start); err != nil {
			return err
		}
		if sheet.Name == "" || sheet.ID == "" || names[sheet.Name] || len(ordered) >= maxWorkbookSheets {
			return fmt.Errorf("invalid or excessive XLSX sheets")
		}
		names[sheet.Name] = true
		ordered = append(ordered, sheet)
		return nil
	}); err != nil {
		return nil, err
	}
	rels := make(map[string]string)
	sharedPath := "xl/sharedStrings.xml"
	if err := book.parse("xl/_rels/workbook.xml.rels", "Relationships", "Relationship", func(d *xml.Decoder, start xml.StartElement) error {
		var rel struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
			Mode   string `xml:"TargetMode,attr"`
			Type   string `xml:"Type,attr"`
		}
		if err := d.DecodeElement(&rel, &start); err != nil {
			return err
		}
		if rel.Mode == "External" {
			return nil
		}
		target := path.Clean(path.Join("xl", rel.Target))
		if strings.HasPrefix(rel.Target, "/") {
			target = path.Clean(strings.TrimPrefix(rel.Target, "/"))
		}
		if target == "." || strings.HasPrefix(target, "../") {
			return fmt.Errorf("invalid XLSX relationship path %q", rel.Target)
		}
		if strings.HasSuffix(rel.Type, "/sharedStrings") {
			sharedPath = target
		}
		if rel.ID == "" || rels[rel.ID] != "" || len(rels) >= 16_384 {
			return fmt.Errorf("invalid or excessive XLSX relationships")
		}
		rels[rel.ID] = target
		return nil
	}); err != nil {
		return nil, err
	}

	var shared []string
	if book.files[sharedPath] != nil {
		if err := book.parse(sharedPath, "sst", "si", func(d *xml.Decoder, start xml.StartElement) error {
			if len(shared) >= maxTableCells {
				return fmt.Errorf("too many XLSX shared strings")
			}
			var text xlsxText
			if err := d.DecodeElement(&text, &start); err != nil {
				return err
			}
			shared = append(shared, text.value())
			return nil
		}); err != nil {
			return nil, err
		}
	}
	var sheets []tableSheet
	cells := 0
	for _, sheet := range ordered {
		target := rels[sheet.ID]
		if target == "" {
			return nil, fmt.Errorf("missing sheet relationship for %q", sheet.Name)
		}
		out := tableSheet{name: sheet.Name}
		if err := book.parse(target, "worksheet", "row", func(d *xml.Decoder, start xml.StartElement) error {
			if len(out.rows) >= maxTableRows {
				return fmt.Errorf("sheet %q exceeds %d rows", sheet.Name, maxTableRows)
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
			row, err := readXLSXRow(d, start, number, shared, &cells)
			if err != nil {
				return err
			}
			out.rows = append(out.rows, row)
			return nil
		}); err != nil {
			return nil, fmt.Errorf("sheet %q: %w", sheet.Name, err)
		}
		sheets = append(sheets, out)
	}
	return sheets, nil
}

type xlsxText struct {
	Text string `xml:"t"`
	Runs []struct {
		Text string `xml:"t"`
	} `xml:"r"`
}

func (t xlsxText) value() string {
	if len(t.Runs) == 0 {
		return t.Text
	}
	var value strings.Builder
	value.WriteString(t.Text)
	for _, run := range t.Runs {
		value.WriteString(run.Text)
	}
	return value.String()
}

func readXLSXRow(d *xml.Decoder, start xml.StartElement, number int, shared []string, cells *int) (tableRow, error) {
	row := tableRow{number: number}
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
			var cell struct {
				Ref    string   `xml:"r,attr"`
				Type   string   `xml:"t,attr"`
				Value  string   `xml:"v"`
				Inline xlsxText `xml:"is"`
			}
			if err := d.DecodeElement(&cell, &el); err != nil {
				return row, err
			}
			col := nextCol
			if cell.Ref != "" {
				var err error
				col, err = xlsxColumn(cell.Ref, number)
				if err != nil {
					return row, err
				}
			}
			if col < nextCol || col >= maxTableColumns {
				return row, fmt.Errorf("invalid or excessive XLSX cells")
			}
			nextCol = col + 1
			value := cell.Value
			switch cell.Type {
			case "s":
				i, err := strconv.Atoi(value)
				if err != nil || i < 0 || i >= len(shared) {
					return row, fmt.Errorf("invalid shared string index %q", value)
				}
				value = shared[i]
			case "inlineStr":
				value = cell.Inline.value()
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

func (z *xlsxArchive) parse(name, rootName, member string, read func(*xml.Decoder, xml.StartElement) error) error {
	f := z.files[name]
	if f == nil {
		return fmt.Errorf("missing XLSX entry %q", name)
	}
	if f.UncompressedSize64 > maxXLSXXMLBytes || f.UncompressedSize64 > z.remaining {
		return fmt.Errorf("XLSX XML size limit exceeded in %q", name)
	}
	z.remaining -= f.UncompressedSize64
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	// The ZIP checksum reader validates actual size at EOF. Limit the stream too
	// so a forged directory size cannot make the XML decoder allocate beyond it.
	limited := &io.LimitedReader{R: r, N: int64(f.UncompressedSize64) + 1}
	d := xml.NewDecoder(limited)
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
	}
}
