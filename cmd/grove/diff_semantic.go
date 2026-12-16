package main

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"grove/internal/core/model"
)

func (s *stageState) hasSemantic() bool {
	data := s.patch.SemanticData
	return data != nil && data.Error == "" && !s.isLFS()
}

func (s *stageState) showSemantic() bool { return s.semanticView && s.hasSemantic() }

func (s *stageState) semanticEntries() []model.SemanticDataEntry {
	if !s.hasSemantic() {
		return nil
	}
	entries := s.patch.SemanticData.Entries
	if s.semanticQuery == "" {
		return entries
	}
	query := strings.ToLower(s.semanticQuery)
	var out []model.SemanticDataEntry
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.Path), query) ||
			strings.Contains(strings.ToLower(e.OldValue), query) || strings.Contains(strings.ToLower(e.NewValue), query) {
			out = append(out, e)
		}
	}
	return out
}

func (m *app) semanticKey(k string) tea.Cmd {
	s := &m.stage
	entries := s.semanticEntries()
	if i, ok := listMove(k, s.semanticCursor, len(entries), max(4, m.height/4)); ok {
		s.semanticCursor = i
		return nil
	}
	if s.semanticCursor >= len(entries) {
		return nil
	}
	entry := entries[s.semanticCursor]
	switch k {
	case "enter":
		s.semanticView = false
		s.movesOpen = false
		m.jumpToDiffLine(entry)
	case "y":
		return m.copyText(entry.Path, "key path")
	}
	return nil
}

func (m *app) jumpToDiffLine(e model.SemanticDataEntry) {
	s := &m.stage
	isOld, line := e.NewLine <= 0, e.NewLine
	if isOld {
		line = e.OldLine
	}
	if line <= 0 {
		return
	}
	for _, gap := range s.activeGaps() {
		before, count := gap.newBefore, gap.newCount
		if isOld {
			before, count = gap.oldBefore, gap.oldCount
		}
		if line > before && line <= before+count {
			if s.expandedGaps == nil {
				s.expandedGaps = make(map[int]int)
			}
			s.expandedGaps[gap.id] = max(s.expandedGaps[gap.id], line-before)
			m.rebuildDiffRows()
			break
		}
	}
	best, distance := 0, int(^uint(0)>>1)
	for i := range m.patchLineCount() {
		var n int
		if s.splitDiff() {
			if isOld {
				n = s.splitRows[i].pair[0].OldLine
			} else {
				n = s.splitRows[i].pair[1].NewLine
			}
		} else if isOld {
			n = s.lines[i].OldLine
		} else {
			n = s.lines[i].NewLine
		}
		if n > 0 {
			d := max(n-line, line-n)
			if d < distance {
				best, distance = i, d
			}
			if d == 0 {
				break
			}
		}
	}
	m.setPatchOffset(best)
}

func (m *app) semanticLines(w, h int) []string {
	if h <= 0 {
		return nil
	}
	s := &m.stage
	if s.patch.SemanticData.FormattingOnly {
		return []string{diffCallout("Formatting only — keys and values are semantically identical.", w)}
	}
	entries := s.semanticEntries()
	if len(entries) == 0 {
		return centerDiff("No matching semantic changes", w, h)
	}
	start := m.listStart(viewportSemantic, s.semanticCursor, len(entries), h)
	pathW := w * 48 / 100
	var rows []string
	for i, e := range entries[start:min(start+h, len(entries))] {
		styles, marker := rowStyle(m.styles, start+i == s.semanticCursor, m.focus == paneStage && s.focus == stageDiff)
		old, next := styles.DiffDelSign.Render(terminalText(e.OldValue)), styles.DiffAddSign.Render(terminalText(e.NewValue))
		mark, value := styles.UnstagedCount.Render("~ "), old+styles.Muted.Render(" → ")+next
		switch e.Status {
		case "A":
			mark, value = styles.DiffAddSign.Render("+ "), next
		case "D":
			mark, value = styles.DiffDelSign.Render("- "), old
		}
		key := styles.RepoRow.Render(terminalText(e.Path))
		rows = append(rows, fitStyled(marker+mark+fitStyled(key, pathW, styles.RowSpace)+styles.RowSpace.Render(" ")+value, w, styles.RowSpace))
	}
	return rows
}

type moveRow struct {
	move int
	line *model.DiffLine
}

func (s *stageState) moveRowCount(i int) int {
	if s.moveExpanded[i] {
		return 1 + len(s.moves()[i].HunkLines)
	}
	return 1
}

func (s *stageState) moveBounds() (selected, total int) {
	for i := range s.moves() {
		if i == s.moveCursor {
			selected = total
		}
		total += s.moveRowCount(i)
	}
	return selected, total
}

func (s *stageState) scrollMoves(delta, h int) {
	if h > 0 {
		selected, total := s.moveBounds()
		start := clamp(selected+s.moveOffset, 0, max(0, total-h))
		s.moveOffset = clamp(start+delta, 0, max(0, total-h)) - selected
	}
}

func (s *stageState) moveWindow(h int) []moveRow {
	if h <= 0 {
		return nil
	}
	moves := s.moves()
	selected, total := s.moveBounds()
	start := clamp(selected+s.moveOffset, 0, max(0, total-h))
	var out []moveRow
	at := 0
	for i := range moves {
		n := s.moveRowCount(i)
		for j := max(0, start-at); j < n && len(out) < h; j++ {
			row := moveRow{move: i}
			if j > 0 {
				row.line = &moves[i].HunkLines[j-1]
			}
			out = append(out, row)
		}
		if len(out) == h {
			break
		}
		at += n
	}
	return out
}

func (m *app) toggleMove(i int) {
	s := &m.stage
	if i < 0 || i >= len(s.moves()) {
		return
	}
	if s.moveExpanded == nil {
		s.moveExpanded = make(map[int]bool)
	}
	s.moveCursor, s.moveOffset = i, 0
	s.moveExpanded[i] = !s.moveExpanded[i]
	m.clampDiffHorizontal()
}

func (m *app) renderMoveRow(row moveRow, w int) string {
	s := &m.stage
	if row.line != nil {
		return m.styles.renderDiffLine(*row.line, w, s.horizontal, false)
	}
	move := s.moves()[row.move]
	mark := " "
	bg := tuiBgPane
	if row.move == s.moveCursor {
		mark, bg = "▸", tuiAccentSubtle
	}
	if s.moveExpanded[row.move] {
		mark = "▾"
	}
	label := fmt.Sprintf("%s ↕ Moved %s %s · L%d–%d → L%d–%d", mark, move.Kind, move.Name, move.OldStart, move.OldEnd, move.NewStart, move.NewEnd)
	status := chip("Pure move", tuiAccent, tuiAccentSubtle)
	if move.Modified {
		status = chip("Modified", tuiModified, tuiModifiedBg)
	}
	status += " [↵] Compare"
	return onSurface(alignBar(terminalText(label), status, w), bg)
}
