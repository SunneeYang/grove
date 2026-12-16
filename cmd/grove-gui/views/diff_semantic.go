package views

import (
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type diffDisplay struct {
	current   func() *model.FileDiff
	filters   func() diffFilters
	semantic  *ui.Signal[bool]
	movesOpen *ui.Signal[bool]
}

func semanticPill(p theme.Palette, label, tooltip string, selected func() bool, onClick func()) {
	MiniAction(p, label, tooltip, false, onClick).Disabled(onClick == nil).AccessSelected(selected).
		Style(s.Background(func() s.Color {
			if selected() {
				return p.AccentSubtle
			}
			return p.BgControl
		}))
}

func diffSemanticMode(p theme.Palette, display *diffDisplay, data *model.SemanticDataDiff) {
	ui.Row().Style(s.Gap(1), s.NoShrink(true), s.Padding(1), s.Radius(theme.RadiusSm), s.Background(p.BgControl)).Children(func() {
		semanticPill(p, "Text", "Text diff", func() bool { return !display.semantic.Get() }, func() { display.semantic.Set(false) })
		label := "Semantic"
		if count := len(data.Entries); count != 0 {
			label = fmt.Sprintf("Semantic · %d", count)
		}
		semanticPill(p, label, "Semantic diff", display.semantic.Get, func() { display.semantic.Set(true) })
	})
}

func diffSemanticControls(p theme.Palette, diff *model.FileDiff, display *diffDisplay, act Actions) {
	if data := diff.SemanticData; data != nil && data.Error == "" {
		diffSemanticMode(p, display, data)
		if data.FormattingOnly {
			Badge(p, "Formatting only", p.HealthWarn, p.HealthWarn.Alpha(.12))
		}
		return
	}
	if structure := diff.Structure; structure != nil && structure.Mode == "structural" {
		semanticPill(p, "Fmt", "Hide formatting-only changes", func() bool { return display.filters().Formatting }, act.ToggleHideFormatting)
		semanticPill(p, "Cmt", "Ignore comment-only changes", func() bool { return display.filters().Comments }, act.ToggleIgnoreComments)
		if n := len(structure.Moves); n > 0 {
			MiniAction(p, fmt.Sprintf("↕ %d moved", n), "Moved blocks", false, func() { display.movesOpen.Set(!display.movesOpen.Peek()) }).
				AccessSelected(display.movesOpen.Get).Style(s.Background(p.AccentSubtle), s.TextColor(p.Accent))
		}
	}
}

func diffStructuralNotes(p theme.Palette, display *diffDisplay) {
	ui.DynamicOn(display.current, func(diff *model.FileDiff) {
		structure := diff.Structure
		if structure == nil || structure.Mode != "structural" {
			return
		}
		if data := diff.SemanticData; data != nil && data.Error == "" {
			return
		}
		message := ""
		switch {
		case structure.FormattingOnly:
			message = "Formatting only — no syntax or logic changes detected."
		case structure.CommentOnly:
			message = "Comments only — no code changes detected."
		}
		if message != "" {
			ui.Text(message).Tooltip(message).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(5, 12), s.FontSize(p.FontCaption),
				s.TextColor(p.HealthWarn), s.Background(p.HealthWarn.Alpha(.09)), s.SingleLine(true), s.Ellipsis("…"))
		}
		if len(structure.Moves) > 0 {
			ui.Show(display.movesOpen.Get, func() { movedBlocksPanel(p, structure.Moves) })
		}
	})
}

func movedBlocksPanel(p theme.Palette, moves []model.MovedBlock) {
	open := ui.NewSignal("")
	key := func(move model.MovedBlock) string { return move.Kind + " " + move.Name }
	baseHeight := p.SearchHeight + 50
	ui.List(moves, key, func(move model.MovedBlock, _ ui.ListRow) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 8)).Children(func() {
			movedBlockCard(p, move, func() bool { return open.Get() == key(move) }, func() {
				if open.Peek() == key(move) {
					open.Set("")
				} else {
					open.Set(key(move))
				}
			})
		})
	}).EstimatedRowHeight(baseHeight).Overscan(2).Style(s.Width(s.Fill), s.Height(func() float32 {
		height := baseHeight * float32(len(moves))
		if open.Get() != "" {
			height += 132
		}
		return min(218, height)
	}), s.NoShrink(true), s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline))
}

func movedBlockCard(p theme.Palette, move model.MovedBlock, open func() bool, toggle func()) {
	ranges := fmt.Sprintf("L%d–%d → L%d–%d", move.OldStart, move.OldEnd, move.NewStart, move.NewEnd)
	title := "↕ Moved " + move.Kind + " " + move.Name
	ui.Column().Label(title).Style(s.Width(s.Fill), s.MinWidth(0), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
		s.Background(p.BgElevated), s.Radius(theme.RadiusMd), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8, 0), s.Gap(5), s.Align(s.Center)).Children(func() {
			ui.Text(title).Tooltip(title).Style(s.MinWidth(0), s.Grow(1), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold),
				s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(ranges).Style(s.NoShrink(true), s.Font(theme.FontMono), s.FontSize(min(12, p.FontCaption)), s.TextColor(p.TextMuted))
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(2, 6, 4), s.Gap(4), s.Align(s.Center), s.Wrap(true)).Children(func() {
			compact := p
			compact.FontCaption = min(p.FontCaption, 13)
			compact.SearchHeight = min(p.SearchHeight, 28)
			if move.Modified {
				Badge(compact, "Modified during move", p.HealthWarn, p.HealthWarn.Alpha(.12))
			} else {
				Badge(compact, "Pure move", p.Added, p.AddedBg)
			}
			semanticPill(compact, "Compare with original", "Compare with original", open, toggle)
		})
		ui.Show(open, func() {
			lineNums := make([]int, len(move.HunkLines))
			maxCols := 0
			for i, l := range move.HunkLines {
				lineNums[i] = i
				if len(l.Text)*4 > maxCols {
					maxCols = max(maxCols, app.DiffDisplayCols(l.Text))
				}
			}
			widths := newCodeWidthTracker(p.DiffCharWidth, 0)
			opts := diffLineOpts{onCodeWidth: widths.observe}
			ui.List(lineNums, func(i int) int { return i }, func(i int, _ ui.ListRow) {
				diffLineView(p, move.HunkLines[i], true, opts)
			}).RowHeight(p.DiffLineHeight).RowWidth(func() float64 {
				return float64(2*p.GutterColWidth + 40 + widths.width(maxCols))
			}).Selectable().
				Style(s.Width(s.Fill), s.Height(min(132, float32(len(lineNums))*p.DiffLineHeight)), s.NoShrink(true))
		})
	})
}

func semanticDataView(p theme.Palette, data *model.SemanticDataDiff, act Actions) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center), s.Padding(4, 10), s.Wrap(true), s.NoShrink(true),
		s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).Children(func() {
		compact := p
		compact.FontCaption = min(p.FontCaption, 13)
		Badge(compact, strings.ToUpper(data.Format), p.Accent, p.AccentSubtle)
		Badge(compact, fmt.Sprintf("+%d added", data.Added), p.Added, p.AddedBg)
		Badge(compact, fmt.Sprintf("−%d removed", data.Removed), p.Removed, p.RemovedBg)
		Badge(compact, fmt.Sprintf("~%d modified", data.Modified), p.HealthWarn, p.HealthWarn.Alpha(.12))
	})
	if len(data.Entries) == 0 {
		message := "The parsed values are identical."
		if data.FormattingOnly {
			message = "Formatting or key order only."
		}
		EmptyState(p, "No semantic changes", message)
		return
	}
	ui.List(data.Entries, func(entry model.SemanticDataEntry) string { return entry.Path }, func(entry model.SemanticDataEntry, _ ui.ListRow) {
		semanticDataRow(p, entry, act)
	}).RowHeight(max(24, p.DiffLineHeight+5)).Overscan(12).
		Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
}

func semanticDataRow(p theme.Palette, entry model.SemanticDataEntry, act Actions) {
	mark, fg, bg := "~", p.HealthWarn, p.HealthWarn.Alpha(.12)
	switch entry.Status {
	case "A":
		mark, fg, bg = "+", p.Added, p.AddedBg
	case "D":
		mark, fg, bg = "−", p.Removed, p.RemovedBg
	}
	parent, leaf := "", entry.Path
	if i := strings.LastIndexAny(entry.Path, ".["); i > 0 {
		split := i
		if entry.Path[i] == '.' {
			split++
		}
		parent, leaf = entry.Path[:split], entry.Path[split:]
	}
	oldValue, newValue := entry.OldValue, entry.NewValue
	tip := oldValue + " → " + newValue
	if entry.OldLine != 0 || entry.NewLine != 0 {
		tip += fmt.Sprintf("\nOld line %d · New line %d", entry.OldLine, entry.NewLine)
	}
	ui.ButtonBase().Label("Copy path "+entry.Path).Tooltip(entry.Path+"\n"+tip).OnClick(copyValue(entry.Path, "Key path", act)).
		Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Gap(7), s.Padding(0, 10), s.Cursor(s.CursorPointer),
			s.Background(p.BgCanvas), s.Hover(s.Background(p.BgHover)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline)).
		Children(func() {
			Badge(p, mark, fg, bg)
			ui.Spans([]ui.Span{{Text: parent, Style: s.TextColor(p.TextMuted)}, {Text: leaf, Style: s.FontWeight(s.Bold)}}).
				Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontCaption),
					s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			ui.Row().Style(s.Grow(1.2), s.Basis(0), s.MinWidth(0), s.Align(s.Center), s.Gap(4)).Children(func() {
				value := func(text string, color s.Color) {
					ui.Text(text).Style(s.Shrink(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(p.FontCaption),
						s.TextColor(color), s.SingleLine(true), s.Ellipsis("…"))
				}
				if oldValue != "" {
					value(oldValue, p.Removed)
				}
				if oldValue != "" && newValue != "" {
					ui.Text("→").Style(s.NoShrink(true), s.TextColor(p.TextMuted), s.FontSize(p.FontCaption))
				}
				if newValue != "" {
					value(newValue, p.Added)
				}
			})
		})
}
