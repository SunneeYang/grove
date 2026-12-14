package views

import (
	"fmt"
	"slices"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func fileOptionsFor(st *UIState, base mobile.Options) mobile.Options {
	opts := base
	if st != nil {
		opts.AllTableRows = !st.TableChangedOnly.Peek()
	}
	return opts
}

func activeTableSheet(table *model.TableDiff, chosen string) (int, *model.TableSheetDiff) {
	if table == nil || len(table.Sheets) == 0 {
		return -1, nil
	}
	sheetIdx := 0
	if chosen != "" {
		if idx := slices.IndexFunc(table.Sheets, func(sh model.TableSheetDiff) bool { return sh.Name == chosen }); idx >= 0 {
			sheetIdx = idx
		}
	} else if idx := slices.IndexFunc(table.Sheets, func(sh model.TableSheetDiff) bool { return sh.Status != "=" }); idx >= 0 {
		sheetIdx = idx
	}
	return sheetIdx, &table.Sheets[sheetIdx]
}

func renderTableDiffView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, diff *model.FileDiff) {
	table := diff.Table
	if table == nil {
		emptyState(p, icFile, "Could not read table diff", "")
		return
	}
	if table.TooLarge {
		emptyState(p, icWarn, "Table exceeds the size limit", FormatBytes(table.OldBytes)+" → "+FormatBytes(table.NewBytes))
		return
	}
	if table.Error != "" {
		emptyState(p, icWarn, "Table diff unavailable", table.Error)
		return
	}
	if len(table.Sheets) == 0 {
		emptyState(p, icFile, "No sheets to compare", "")
		return
	}

	sheetIdx, sheet := activeTableSheet(table, st.TableSheet.Get())

	// Multi-sheet strip when workbook has >1 sheet
	if len(table.Sheets) > 1 {
		ui.ScrollView().Style(
			s.Width(s.Fill), s.Height(38), s.NoShrink(true), s.Overflow(s.ScrollX),
			s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			ui.Row().Style(s.Height(38), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				for i, sh := range table.Sheets {
					name := sh.Name
					label := name
					if sh.Status != "=" && sh.Status != "" {
						label += " " + sh.Status
					}
					active := i == sheetIdx
					controlChip(p, label, active, func() {
						hooks.selection()
						st.TableSheet.Set(name)
					})
				}
			})
		})
	}

	changedOnly := st.TableChangedOnly.Get()
	changedColsOnly := st.TableChangedCols.Get()
	changedColSet, changedColCount := app.ComputeChangedColumns(sheet)

	var visibleRows []model.TableRow
	for _, r := range sheet.Rows {
		if changedOnly && r.Status == "=" && !r.Moved {
			continue
		}
		visibleRows = append(visibleRows, r)
	}

	keyColName := sheet.KeyColumn
	if keyColName == "" && len(sheet.Columns) > 0 {
		keyColName = sheet.Columns[0].Name
	}
	if keyColName == "" {
		keyColName = "Row number"
	}

	// Keep the key and row count visible above the filters on narrow screens.
	ui.Row().Style(
		s.Width(s.Fill), s.Padding(5, 12), s.Gap(8),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Text("Key · "+keyColName).Style(
			s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary),
			s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
		)
		pillBadge(p, fmt.Sprintf("Rows · %d", len(visibleRows)), p.TextSecondary, p.BorderHairline)
	})
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(44), s.Padding(0, 10), s.Gap(4), s.Wrap(true),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		if len(sheet.Columns) > 2 && changedColCount > 0 && changedColCount < len(sheet.Columns) {
			controlChip(p, fmt.Sprintf("Changed columns · %d", changedColCount), changedColsOnly, func() {
				st.TableChangedCols.Set(!changedColsOnly)
			})
		}
		ui.ButtonBase().Label("Changes Only").AccessSelected(changedOnly).OnClick(func() {
			hooks.selection()
			nextChangedOnly := !changedOnly
			st.TableChangedOnly.Set(nextChangedOnly)
			if !nextChangedOnly && !state.Options.AllTableRows && act.ShowFile != nil {
				opts := state.Options
				opts.AllTableRows = true
				act.ShowFile(state.Target, state.File, opts)
			}
		}).Style(
			s.MinHeight(MinTouchTarget), s.Padding(0, 6), s.Gap(4), s.Align(s.Center), s.NoShrink(true),
		).Children(func() {
			if changedOnly {
				icCheck.at(14, p.Accent)
			}
			col := p.TextSecondary
			if changedOnly {
				col = p.Accent
			}
			ui.Text("Changes Only").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(col), s.SingleLine(true))
		})
		ui.Box().Style(s.Grow(1))
		ui.ButtonBase().Label("Table options").OnClick(func() {
			st.OpenSheet(SheetTableOptions, state.Target)
		}).Style(
			s.MinHeight(MinTouchTarget), s.Padding(0, 6), s.Align(s.Center), s.NoShrink(true),
		).Children(func() {
			ui.Text("Options").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.TextSecondary), s.SingleLine(true))
		})
	})

	if len(visibleRows) == 0 {
		emptyState(p, icCheck, "No changed rows", "Turn off Changes Only to see the full sheet.")
		return
	}

	// Determine frozen key column index and scrollable remaining columns.
	keyIdx := 0
	for i, col := range sheet.Columns {
		if sheet.KeyColumn != "" && col.Name == sheet.KeyColumn {
			keyIdx = i
			break
		}
	}
	var otherCols []int
	for i := range sheet.Columns {
		if i == keyIdx {
			continue
		}
		if changedColsOnly && i < len(changedColSet) && !changedColSet[i] {
			continue
		}
		otherCols = append(otherCols, i)
	}

	const (
		keyColW  float32 = 112
		dataColW float32 = 128
		rowH     float32 = 44
		hdrH     float32 = 40
	)
	rightTotalW := max(float32(200), float32(len(otherCols))*dataColW)

	// Single outer vertical scroll containing frozen left Key column + horizontally scrollable right columns.
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
			// Frozen left Key column
			ui.Column().Style(
				s.Width(keyColW), s.NoShrink(true), s.Background(p.BgPane),
				s.BorderWidth(0, 1, 0, 0), s.BorderColor(p.BorderStrong),
			).Children(func() {
				hdrText := keyColName
				if keyIdx < len(sheet.Columns) {
					hdrRows := app.ColumnHeaderRows(sheet.Columns[keyIdx])
					if len(hdrRows) > 0 && hdrRows[0] != "" {
						hdrText = hdrRows[0]
					}
				}
				ui.Row().Style(
					s.Width(keyColW), s.Height(hdrH), s.Padding(0, 10), s.Align(s.Center),
					s.Background(p.BgSidebar), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
				).Children(func() {
					ui.Text(hdrText).Style(
						s.Font(theme.FontMono), s.FontSize(11.5), s.FontWeight(s.Semibold),
						s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"),
					)
				})
				for _, r := range visibleRows {
					renderTableKeyCell(p, r, keyIdx, keyColW, rowH)
				}
			})

			// Horizontally scrollable data columns
			ui.ScrollView().Style(s.Grow(1), s.MinWidth(0), s.Overflow(s.ScrollX)).Children(func() {
				ui.Column().Style(s.MinWidth(rightTotalW), s.Width(s.Fill)).Children(func() {
					ui.Row().Style(
						s.Width(s.Fill), s.Height(hdrH), s.Background(p.BgSidebar),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
					).Children(func() {
						for _, ci := range otherCols {
							col := sheet.Columns[ci]
							hdrText := col.Name
							if rows := app.ColumnHeaderRows(col); len(rows) > 0 && rows[0] != "" {
								hdrText = rows[0]
							}
							fg := p.TextSecondary
							switch col.Status {
							case "+":
								fg = p.Added
								hdrText = "+ " + hdrText
							case "-":
								fg = p.Removed
								hdrText = "− " + hdrText
							}
							ui.Row().Style(s.Width(dataColW), s.Height(hdrH), s.Padding(0, 10), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								ui.Text(hdrText).Style(
									s.Font(theme.FontMono), s.FontSize(11.5), s.FontWeight(s.Semibold),
									s.TextColor(fg), s.SingleLine(true), s.Ellipsis("…"),
								)
							})
						}
					})
					for _, r := range visibleRows {
						renderTableDataRow(p, r, otherCols, dataColW, rowH)
					}
				})
			})
		})
	})
}

func renderTableKeyCell(p theme.Palette, r model.TableRow, keyIdx int, w, h float32) {
	bg, fg, prefix := p.BgPane, p.TextPrimary, ""
	switch r.Status {
	case "+":
		bg, fg, prefix = p.AddedBg, p.Added, "+ "
	case "-":
		bg, fg, prefix = p.RemovedBg, p.Removed, "− "
	}
	val := r.Key
	if val == "" && keyIdx < len(r.Cells) {
		val = r.Cells[keyIdx].New
		if val == "" {
			val = r.Cells[keyIdx].Old
		}
	}
	if val == "" {
		val = fmt.Sprintf("#%d", max(r.NewRow, r.OldRow))
	}
	ui.Row().Style(
		s.Width(w), s.Height(h), s.Padding(0, 10), s.Align(s.Center),
		s.Background(bg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Text(prefix+val).Style(
			s.Font(theme.FontMono), s.FontSize(12), s.FontWeight(s.Medium),
			s.TextColor(fg), s.SingleLine(true), s.Ellipsis("…"),
		)
	})
}

func renderTableDataRow(p theme.Palette, r model.TableRow, cols []int, colW, h float32) {
	rowBg := p.BgCanvas
	switch r.Status {
	case "+":
		rowBg = p.AddedBg
	case "-":
		rowBg = p.RemovedBg
	}
	ui.Row().Style(
		s.Width(s.Fill), s.Height(h), s.Background(rowBg),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		for _, ci := range cols {
			var cell model.TableCell
			if ci < len(r.Cells) {
				cell = r.Cells[ci]
			}
			cellBg := s.Transparent
			if r.Status == "~" && cell.Changed {
				cellBg = p.Modified.Alpha(0.14)
			}
			ui.Row().Style(
				s.Width(colW), s.Height(h), s.Padding(0, 10), s.Align(s.Center),
				s.Background(cellBg), s.NoShrink(true),
			).Children(func() {
				switch {
				case r.Status == "~" && cell.Changed:
					ui.Spans([]ui.Span{
						{Text: cell.Old, Style: s.Of(s.TextColor(p.Removed), s.Strikethrough(true))},
						{Text: " → ", Style: s.TextColor(p.TextMuted)},
						{Text: cell.New, Style: s.Of(s.TextColor(p.Added), s.FontWeight(s.Semibold))},
					}).Style(s.Font(theme.FontMono), s.FontSize(12), s.SingleLine(true), s.Ellipsis("…"))
				case r.Status == "+":
					ui.Text(cell.New).Style(s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.Added), s.SingleLine(true), s.Ellipsis("…"))
				case r.Status == "-":
					ui.Text(cell.Old).Style(s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.Removed), s.Strikethrough(true), s.SingleLine(true), s.Ellipsis("…"))
				default:
					val := cell.New
					if val == "" {
						val = cell.Old
					}
					ui.Text(val).Style(s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
				}
			})
		}
	})
}
