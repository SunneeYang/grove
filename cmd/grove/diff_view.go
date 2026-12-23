package main

import (
	"context"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"grove/internal/config"
	"grove/internal/core/model"
)

type diffCanvas struct {
	enhancing, previewApplied                           bool
	fullFile                                            bool
	visibleHunks                                        []int
	hiddenHunks                                         int
	expandedGaps                                        map[int]int
	gaps, splitGaps                                     map[int]contextGap
	counts, splitCounts                                 []diffMarks
	maxLineTotal, maxSplitLeftTotal, maxSplitRightTotal int

	semanticView   bool
	semanticCursor int
	semanticQuery  string
	diffQuery      string
	diffMatches    []int
	diffMatch      int
	movesOpen      bool
	moveCursor     int
	moveOffset     int
	moveExpanded   map[int]bool

	tableState
	pixelDiff       bool
	images          imagePreviews
	conflictSummary bool
	conflictRegion  int
}

type contextGap struct {
	id, oldBefore, newBefore, oldCount, newCount int
}

func (g contextGap) count() int { return max(g.oldCount, g.newCount) }

func (g contextGap) label(shown int) string {
	start, count := g.newBefore, g.newCount
	if g.oldCount > g.newCount {
		start, count = g.oldBefore, g.oldCount
	}
	return fmt.Sprintf(" ⋯ +%d hidden lines (L%d–%d) · [e] expand 20 · [+] all", count-shown, start+shown+1, start+count)
}

func (s *stageState) isLFS() bool { return s.oldPtr != nil || s.newPtr != nil }

func (s *stageState) showTable() bool {
	return s.patch.Kind == model.DiffKindTable && s.patch.Table != nil && !s.tableRaw && !s.isLFS()
}

func (s *stageState) showImage() bool {
	return s.patch.Kind == model.DiffKindImage && s.patch.Image != nil && !s.isLFS()
}

func (s *stageState) hasRawTable() bool {
	return s.patch.Kind == model.DiffKindTable && s.patch.Table != nil && len(s.patch.Hunks) > 0 && !s.isLFS()
}

func (s *stageState) textDiff() bool {
	return !s.isLFS() && !s.showImage() && !s.showTable() && !s.patch.IsBinary && s.patchErr == nil && !s.patchBusy
}

func (s *stageState) splitDiff() bool { return s.split && !s.isLFS() }

func (s *stageState) marks() []int {
	if s.splitDiff() {
		return s.splitMarks
	}
	return s.hunks
}

func (s *stageState) activeGaps() map[int]contextGap {
	if s.splitDiff() {
		return s.splitGaps
	}
	return s.gaps
}

func (s *stageState) moves() []model.MovedBlock {
	if s.patch.Structure != nil {
		return s.patch.Structure.Moves
	}
	return nil
}

func hunkBefore(start, count int) int {
	if count > 0 {
		return max(0, start-1)
	}
	return max(0, start)
}

func contextLine(lines []string, tokens [][]model.HighlightToken, i int) model.DiffLine {
	l := model.DiffLine{Kind: model.DiffContext, Text: lines[i]}
	if i < len(tokens) {
		l.Tokens = tokens[i]
	}
	return l
}

func (s *stageState) isHunkHeaderRow(i int) bool {
	if s.splitDiff() {
		return i >= 0 && i < len(s.splitRows) && s.splitRows[i].header != ""
	}
	return i >= 0 && i < len(s.lines) && s.lines[i].Kind == model.DiffMeta && strings.HasPrefix(s.lines[i].Text, "@@ ")
}

func (s *stageState) appendContext(g contextGap) bool {
	if g.count() == 0 {
		return true
	}
	p := &s.patch
	shown := min(g.count(), s.expandedGaps[g.id])
	if s.fullFile {
		shown = g.count()
	}
	for i := range shown {
		var old, next model.DiffLine
		if i < g.oldCount {
			old = contextLine(p.OldLines, p.OldTokens, g.oldBefore+i)
			old.OldLine = g.oldBefore + i + 1
		}
		if i < g.newCount {
			next = contextLine(p.NewLines, p.NewTokens, g.newBefore+i)
			next.NewLine = g.newBefore + i + 1
		}
		line := next
		if next.Kind == "" {
			line = old
		}
		line.OldLine = old.OldLine
		s.lines = append(s.lines, line)
		s.splitRows = append(s.splitRows, splitRow{pair: [2]model.DiffLine{old, next}})
	}
	if shown < g.count() {
		s.gaps[len(s.lines)], s.splitGaps[len(s.splitRows)] = g, g
		s.lines = append(s.lines, model.DiffLine{Kind: model.DiffMeta})
		s.splitRows = append(s.splitRows, splitRow{})
		return false
	}
	return true
}

// A gap covers only real context between original hunks, even when a hunk is filtered out.
func (m *app) rebuildDiffRows() {
	s := &m.stage
	hunkCount := len(s.patch.Hunks)
	s.hiddenHunks = 0
	s.gaps, s.splitGaps = map[int]contextGap{}, map[int]contextGap{}
	hidden := make([]bool, hunkCount)
	if st := s.patch.Structure; st != nil {
		for _, filter := range []struct {
			on      bool
			indices []int
		}{{m.cfg.UI.HideFormatting, st.FormattingHunks}, {m.cfg.UI.IgnoreComments, st.CommentHunks}} {
			if filter.on {
				for _, i := range filter.indices {
					if i >= 0 && i < len(hidden) {
						hidden[i] = true
					}
				}
			}
		}
	}
	estLines, estVisible := 0, 0
	for i, h := range s.patch.Hunks {
		if !hidden[i] {
			estVisible++
			estLines += len(h.Lines) + 1
		}
	}
	s.lines = make([]model.DiffLine, 0, estLines)
	s.splitRows = make([]splitRow, 0, estLines)
	s.hunks = make([]int, 0, estVisible)
	s.splitMarks = make([]int, 0, estVisible)
	s.visibleHunks = make([]int, 0, estVisible)
	oldEnd, newEnd := 0, 0
	source := len(s.patch.OldLines) > 0 || len(s.patch.NewLines) > 0
	gap := func(id, old, next int) bool {
		oldClamped := min(old, len(s.patch.OldLines))
		nextClamped := min(next, len(s.patch.NewLines))
		filled := s.appendContext(contextGap{id, oldEnd, newEnd, max(0, oldClamped-oldEnd), max(0, nextClamped-newEnd)})
		return filled && old <= len(s.patch.OldLines) && next <= len(s.patch.NewLines)
	}
	skippedHidden := false
	for i, h := range s.patch.Hunks {
		old, next := hunkBefore(h.OldStart, h.OldCount), hunkBefore(h.NewStart, h.NewCount)
		if hidden[i] {
			s.hiddenHunks++
			skippedHidden = true
		} else {
			gapFilled := old == oldEnd && next == newEnd
			if source {
				gapFilled = gap(i, old, next)
			}
			if skippedHidden && old == oldEnd && next == newEnd {
				gapFilled = false
			}
			skippedHidden = false
			header := h.Header
			if h.Scope != "" && !strings.Contains(header, h.Scope) {
				header += " " + h.Scope
			}
			lineStart, splitStart := len(s.lines), len(s.splitRows)
			// Omit hunk separators in full-file view once preceding lines are continuous.
			if !s.fullFile || !gapFilled {
				s.lines = append(s.lines, model.DiffLine{Kind: model.DiffMeta, Text: header})
				s.splitRows = append(s.splitRows, splitRow{header: header, hunk: i})
			}
			s.lines = append(s.lines, h.Lines...)
			for _, pair := range splitDiffLines(h.Lines) {
				s.splitRows = append(s.splitRows, splitRow{pair: pair})
			}
			if len(s.lines) > lineStart && len(s.splitRows) > splitStart {
				s.visibleHunks = append(s.visibleHunks, i)
				s.hunks, s.splitMarks = append(s.hunks, lineStart), append(s.splitMarks, splitStart)
			}
		}
		oldEnd, newEnd = old+h.OldCount, next+h.NewCount
	}
	if source && len(s.visibleHunks) > 0 && s.visibleHunks[len(s.visibleHunks)-1] == hunkCount-1 {
		gap(hunkCount, len(s.patch.OldLines), len(s.patch.NewLines))
	}
	s.counts = make([]diffMarks, len(s.lines)+1)
	s.splitCounts = make([]diffMarks, len(s.splitRows)+1)
	s.maxLineTotal, s.maxSplitLeftTotal, s.maxSplitRightTotal = 0, 0, 0
	for i, l := range s.lines {
		s.counts[i+1] = s.counts[i].with(l.Kind)
		if l.Kind != model.DiffMeta {
			s.maxLineTotal = updateDiffLineTotal(s.maxLineTotal, l, false, false)
		}
	}
	hasSplitGaps := len(s.splitGaps) > 0
	for i, r := range s.splitRows {
		k := r.pair[0].Kind
		isGap := false
		if r.header != "" {
			k = model.DiffMeta
		} else if hasSplitGaps {
			if _, ok := s.splitGaps[i]; ok {
				k = model.DiffMeta
				isGap = true
			}
		}
		if r.header == "" && !isGap {
			if r.pair[0].Kind != "" {
				s.maxSplitLeftTotal = updateDiffLineTotal(s.maxSplitLeftTotal, r.pair[0], true, false)
			}
			if r.pair[1].Kind != "" {
				s.maxSplitRightTotal = updateDiffLineTotal(s.maxSplitRightTotal, r.pair[1], true, true)
			}
		}
		s.splitCounts[i+1] = s.splitCounts[i].with(k).with(r.pair[1].Kind)
	}
	m.rebuildDiffMatches(false)
}

func (m *app) rebuildDiffMatches(jump bool) {
	s := &m.stage
	s.diffMatches = s.diffMatches[:0]
	q := strings.ToLower(s.diffQuery)
	if q == "" {
		s.diffMatch = 0
		return
	}
	if m.showConflictView() {
		if file, ok := m.isSelectedFileConflicted(); ok {
			w := max(1, m.diffPaneInnerWidth())
			all, _ := m.buildConflictDisplayLines(file, w)
			if len(all) > 1 {
				for i, line := range all[1:] {
					if strings.Contains(strings.ToLower(ansi.Strip(line)), q) {
						s.diffMatches = append(s.diffMatches, i)
					}
				}
			}
			if len(s.diffMatches) == 0 {
				s.diffMatch = 0
				return
			}
			if jump {
				i, _ := slices.BinarySearch(s.diffMatches, s.offset)
				if i >= len(s.diffMatches) {
					i = 0
				}
				s.diffMatch = i
				s.offset = s.diffMatches[i]
			} else {
				s.diffMatch = clamp(s.diffMatch, 0, len(s.diffMatches)-1)
			}
			return
		}
	}
	if s.splitDiff() {
		for i, r := range s.splitRows {
			if strings.Contains(strings.ToLower(r.header), q) ||
				strings.Contains(strings.ToLower(r.pair[0].Text), q) ||
				strings.Contains(strings.ToLower(r.pair[1].Text), q) {
				s.diffMatches = append(s.diffMatches, i)
			}
		}
	} else {
		for i, l := range s.lines {
			if strings.Contains(strings.ToLower(l.Text), q) {
				s.diffMatches = append(s.diffMatches, i)
			}
		}
	}
	if len(s.diffMatches) == 0 {
		s.diffMatch = 0
		return
	}
	if jump {
		i, _ := slices.BinarySearch(s.diffMatches, s.offset)
		if i >= len(s.diffMatches) {
			i = 0
		}
		s.diffMatch = i
		m.setPatchOffset(s.diffMatches[i])
	} else {
		s.diffMatch = clamp(s.diffMatch, 0, len(s.diffMatches)-1)
	}
}

func (m *app) patchLineCount() int {
	if m.stage.splitDiff() {
		return len(m.stage.splitRows)
	}
	return len(m.stage.lines)
}

func (m *app) setPatchOffset(index int) {
	s := &m.stage
	s.offset = clamp(index, 0, max(0, m.patchLineCount()-1))
	marks := s.marks()
	if len(marks) != 0 {
		i := sort.SearchInts(marks, s.offset+1) - 1
		s.hunk = s.visibleHunks[max(0, i)]
	}
}

const (
	splitDividerCols    = 1
	splitSideGutterCols = 9 // "%4d" + " │" + " + " in renderDiffLine(singleGutter=true)
	minSplitSideCols    = 36
)

func lineNumCols(n int) int {
	if n < 10000 {
		return 4
	}
	cols := 0
	for n > 0 {
		n /= 10
		cols++
	}
	return cols
}

// updateDiffLineTotal tracks max(actual prefix width + expanded code width) so
// 5+ digit "%4d" line numbers never under-count required horizontal scroll.
func updateDiffLineTotal(cur int, l model.DiffLine, single, isRight bool) int {
	var prefix int
	if single {
		n := l.OldLine
		if isRight {
			n = l.NewLine
		}
		prefix = lineNumCols(n) + 5
	} else {
		prefix = lineNumCols(l.OldLine) + lineNumCols(l.NewLine) + 6
	}
	text := l.Text
	if text == "" && len(l.Tokens) > 0 {
		var b strings.Builder
		for _, tok := range l.Tokens {
			b.WriteString(tok.Text)
		}
		text = b.String()
	}
	if prefix+len(text)*4 <= cur {
		return cur
	}
	return max(cur, prefix+ansi.StringWidth(terminalText(text)))
}

func (m *app) maxDiffHorizontal() int {
	s := &m.stage
	if m.width <= 0 || !s.textDiff() || s.showSemantic() {
		return 0
	}
	innerW := m.diffPaneInnerWidth()
	if innerW <= 0 {
		return 0
	}
	codeW := innerW
	if innerW >= 48 && m.patchLineCount() > 0 {
		codeW--
	}
	limit := 0
	if s.splitDiff() {
		if codeW >= 3 {
			leftW := (codeW - splitDividerCols) / 2
			rightW := codeW - splitDividerCols - leftW
			limit = max(0, max(s.maxSplitLeftTotal-leftW, s.maxSplitRightTotal-rightW))
		}
	} else {
		limit = max(0, s.maxLineTotal-codeW)
	}
	if s.movesOpen {
		moveTotal := 0
		for i, mv := range s.moves() {
			if !s.moveExpanded[i] {
				continue
			}
			for _, l := range mv.HunkLines {
				moveTotal = updateDiffLineTotal(moveTotal, l, false, false)
			}
		}
		limit = max(limit, moveTotal-innerW)
	}
	return limit
}

func (m *app) setDiffHorizontal(next int) {
	m.stage.horizontal = clamp(next, 0, m.maxDiffHorizontal())
}

func (m *app) clampDiffHorizontal() {
	if m.stage.horizontal > 0 {
		m.setDiffHorizontal(m.stage.horizontal)
	}
}

func splitSideCodeCols(diffInnerW int) int {
	codeW := diffInnerW
	if diffInnerW >= 48 {
		codeW-- // 1-col minimap reserved by textDiffLayout
	}
	leftW := (codeW - splitDividerCols) / 2
	return max(0, leftW-splitSideGutterCols)
}

func (m *app) diffPaneInnerWidth() int {
	if m.width <= 0 {
		return 0
	}
	stagePane := m.layoutRects().panes[paneStage]
	if stagePane.w <= 0 {
		stagePane = rect{w: m.width, h: max(0, m.height-2)}
	}
	innerW := stagePane.inner().w
	if innerW <= 0 {
		return 0
	}
	if m.zoom || m.stage.mode == stageCommits && m.stage.metadata && m.stage.b.sha == "" {
		return innerW
	}
	if m.width >= narrowWidth && innerW >= 78 {
		fileW := clamp(innerW*32/100, 24, 34)
		return innerW - fileW - 1
	}
	return innerW
}

func (m *app) defaultSplitForWidth() bool {
	if m.cfg != nil {
		switch m.cfg.UI.DiffMode {
		case config.DiffSideBySide:
			return true
		case config.DiffUnified:
			return false
		}
	}
	if m.width <= 0 {
		return false
	}
	return splitSideCodeCols(m.diffPaneInnerWidth()) >= minSplitSideCols
}

func (m *app) toggleSplit() {
	m.diffModeManual = true
	m.setSplit(!m.stage.split)
}

func (m *app) setSplit(split bool) {
	s := &m.stage
	if s.split == split {
		return
	}
	s.split = split
	i, _ := slices.BinarySearch(s.visibleHunks, s.hunk)
	s.offset = 0
	if marks := s.marks(); i < len(marks) {
		s.offset = marks[i]
	}
	m.rebuildDiffMatches(false)
	m.clampDiffHorizontal()
}

func (m *app) nearestGap() int {
	s := &m.stage
	best, dist := -1, m.patchLineCount()+1
	for row := range s.activeGaps() {
		d := max(row-s.offset, s.offset-row)
		if d < dist || d == dist && row < best {
			best, dist = row, d
		}
	}
	return best
}

func (m *app) expandGap(row int) {
	s := &m.stage
	if gap, ok := s.activeGaps()[row]; ok {
		if s.expandedGaps == nil {
			s.expandedGaps = make(map[int]int)
		}
		shift := min(20, gap.count()-s.expandedGaps[gap.id])
		s.expandedGaps[gap.id] += shift
		if row < s.offset {
			s.offset += shift
		}
		m.rebuildDiffRows()
	}
}

func (m *app) setAllGaps(expand bool) {
	s := &m.stage
	if expand {
		if s.expandedGaps == nil {
			s.expandedGaps = make(map[int]int)
		}
		oldOffset := s.offset
		beforeMarks := slices.Clone(s.marks())
		beforeHeaders := make([]bool, len(beforeMarks))
		for i, mark := range beforeMarks {
			beforeHeaders[i] = s.isHunkHeaderRow(mark)
		}
		shift := 0
		for row, gap := range s.activeGaps() {
			if row < oldOffset {
				shift += max(0, gap.count()-s.expandedGaps[gap.id]-1)
			}
			s.expandedGaps[gap.id] = gap.count()
		}
		s.fullFile = true
		m.rebuildDiffRows()
		afterMarks := s.marks()
		for i, mark := range beforeMarks {
			if mark < oldOffset && beforeHeaders[i] && i < len(afterMarks) && !s.isHunkHeaderRow(afterMarks[i]) {
				shift--
			}
		}
		m.setPatchOffset(oldOffset + shift)
		return
	}
	before := s.marks()
	oldOffset := s.offset
	s.fullFile = false
	clear(s.expandedGaps)
	m.rebuildDiffRows()
	m.clampDiffHorizontal()
	if i := sort.SearchInts(before, oldOffset+1) - 1; i >= 0 {
		m.setPatchOffset(s.marks()[i] + min(oldOffset-before[i], len(s.patch.Hunks[s.visibleHunks[i]].Lines)))
	} else {
		m.setPatchOffset(0)
	}
}

func (m *app) patchKey(k string) tea.Cmd {
	s := &m.stage
	if s.mode == stageCommits && s.metadata && s.b.sha == "" {
		if k == "y" && s.detail.Hash != "" {
			return m.copyText(s.detail.Hash, shortSHA(s.detail.Hash))
		}
		rect := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
		if index, ok := listMove(k, s.metadataOffset, len(m.styledMetadataLines(max(1, rect.w))), max(4, m.height/4)); ok {
			s.metadataOffset = index
		}
		return nil
	}
	if s.mode == stageChanges {
		if file, ok := m.isSelectedFileConflicted(); ok && m.showConflictView() {
			if k == "c" || k == "A" {
				return m.fileKey(k)
			}
			return m.conflictKey(file, k)
		}
	}
	switch {
	case k == "t" && s.hasSemantic():
		s.semanticView = !s.semanticView
		return nil
	case k == "t" && s.hasRawTable():
		s.tableRaw = !s.tableRaw
		return nil
	case (k == "c" || k == "A") && s.mode == stageChanges:
		return m.fileKey(k)
	case s.showSemantic():
		return m.semanticKey(k)
	case s.showTable():
		return m.tableKey(k)
	case s.showImage():
		if k == "v" {
			s.pixelDiff = !s.pixelDiff
		}
		return nil
	case s.movesOpen && len(s.moves()) > 0:
		switch k {
		case "enter":
			m.toggleMove(s.moveCursor)
			return nil
		case "pgup", "pgdown":
			rect := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
			file, _ := s.file()
			header, _ := m.diffHeader(file, rect.w)
			rows := len(m.textDiffLayout(rect.w, rect.h, len(header)).drawer)
			delta := max(1, rows-1)
			if k == "pgup" {
				delta = -delta
			}
			s.scrollMoves(delta, rows)
			return nil
		case "j", "k", "up", "down", "<", ">", "home", "end":
			s.moveCursor, _ = listMove(k, s.moveCursor, len(s.moves()), 3)
			s.moveOffset = 0
			return nil
		}
	}
	if index, ok := listMove(k, s.offset, m.patchLineCount(), max(4, m.height/4)); ok {
		m.setPatchOffset(index)
		return nil
	}
	switch k {
	case "left":
		m.setDiffHorizontal(s.horizontal - 8)
	case "right":
		m.setDiffHorizontal(s.horizontal + 8)
	case "^":
		s.horizontal = 0
	case "V":
		if s.textDiff() {
			m.toggleSplit()
		}
	case "{", "}":
		if len(s.visibleHunks) > 0 {
			i, found := slices.BinarySearch(s.visibleHunks, s.hunk)
			if k == "{" {
				i--
			} else if found {
				i++
			}
			i = clamp(i, 0, len(s.visibleHunks)-1)
			m.setPatchOffset(s.marks()[i])
		}
	case "w":
		if s.isLFS() {
			s.raw = !s.raw
		} else if s.textDiff() {
			return m.toggleDiffPreference(k)
		}
	case "f", "I", "#":
		if st := s.patch.Structure; st != nil && st.Mode == "structural" {
			return m.toggleDiffPreference(k)
		}
	case "m":
		if len(s.moves()) != 0 {
			s.movesOpen = !s.movesOpen
			m.clampDiffHorizontal()
		}
	case "e":
		m.expandGap(m.nearestGap())
	case "+", "=":
		m.setAllGaps(true)
	case "-":
		m.setAllGaps(false)
	case "enter":
		if s.isLFS() && !s.raw && m.activeBusy() == "" {
			if file, ok := s.file(); ok {
				return m.pullLFS(file.Path, nil)
			}
		}
		if (s.patch.TooLarge || s.patch.Truncated) && !s.patch.IsBinary {
			return m.loadPatch(true)
		}
		if row := m.nearestGap(); row >= 0 {
			m.expandGap(row)
		}
	case "n", "N":
		if len(s.diffMatches) > 0 {
			step := 1
			if k == "N" {
				step = len(s.diffMatches) - 1
			}
			s.diffMatch = (s.diffMatch + step) % len(s.diffMatches)
			m.setPatchOffset(s.diffMatches[s.diffMatch])
		}
	case "y":
		if slices.Contains(s.visibleHunks, s.hunk) {
			if code := hunkCopyText(s.patch.Hunks[s.hunk]); code != "" {
				return m.copyText(code, "hunk code")
			}
		}
	case " ":
		if s.mode == stageChanges && m.activeBusy() == "" {
			file, ok := s.file()
			if !ok {
				return nil
			}
			if m.isConflictedFile(file) {
				return m.promptResolveConflict(file, model.ConflictMarkResolved)
			}
			if !slices.Contains(s.visibleHunks, s.hunk) {
				return nil
			}
			activeSvc := m.activeServices()
			if activeSvc == nil {
				return nil
			}
			hunk, svc, target := s.patch.Hunks[s.hunk], activeSvc.Diff, m.active.target()
			s.wantFile = file
			return m.repoAction("Updating hunk…", nil, func(ctx context.Context) (string, error) {
				return "Updated index hunk", svc.StageHunk(ctx, target, file.Path, hunk, file.Staged)
			})
		}
	case "d":
		if s.mode == stageChanges && s.textDiff() && m.activeBusy() == "" && slices.Contains(s.visibleHunks, s.hunk) {
			if file, ok := s.file(); ok && !file.Staged && file.Status != "?" && !m.isConflictedFile(file) {
				activeSvc := m.activeServices()
				if activeSvc == nil {
					return nil
				}
				hunk, svc, target := s.patch.Hunks[s.hunk], activeSvc.Diff, m.active.target()
				s.wantFile = file
				m.openConfirm("Discard Hunk", "Discard hunk "+hunk.Header+" in "+file.Path+"?", true, "", func(ctx context.Context, _ bool) (string, error) {
					return "Discarded hunk in " + file.Path, svc.DiscardHunk(ctx, target, file.Path, hunk)
				})
				return nil
			}
		}
		return m.fileKey(k)
	case "a":
		return m.fileKey(k)
	}
	return nil
}

func hunkCopyText(hunk model.DiffHunk) string {
	var kept, deleted []string
	for _, l := range hunk.Lines {
		switch l.Kind {
		case model.DiffContext, model.DiffAddition:
			kept = append(kept, l.Text)
		case model.DiffDeletion:
			deleted = append(deleted, l.Text)
		}
	}
	if len(kept) > 0 {
		return strings.Join(kept, "\n")
	}
	return strings.Join(deleted, "\n")
}

type diffMarks [3]int

func (m diffMarks) with(k model.DiffLineKind) diffMarks {
	switch k {
	case model.DiffAddition:
		m[0]++
	case model.DiffDeletion:
		m[1]++
	case model.DiffMeta:
		m[2]++
	}
	return m
}

func (s *stageState) minimap(row, h, start int) string {
	var cache [10]string
	return s.minimapCell(row, h, start, &cache)
}

func (s *stageState) minimapCell(row, h, start int, cache *[10]string) string {
	counts := s.counts
	if s.splitDiff() {
		counts = s.splitCounts
	}
	total := len(counts) - 1
	if total <= 0 {
		return " "
	}
	lo, hi := (row*total+h-1)/h, ((row+1)*total+h-1)/h
	if lo >= hi {
		return " "
	}
	a, b := counts[hi][0]-counts[lo][0], counts[hi][1]-counts[lo][1]
	kind := 0
	switch {
	case a > 0 && b > 0:
		kind = 1
	case a > 0:
		kind = 2
	case b > 0:
		kind = 3
	case counts[hi][2] > counts[lo][2]:
		kind = 4
	}
	inView := hi > start && lo < start+h
	slot := kind
	if inView {
		slot += 5
	}
	if cached := cache[slot]; cached != "" {
		return cached
	}
	fg, glyph := tuiBorderSubtle, " "
	switch kind {
	case 1:
		fg, glyph = tuiModified, "▄"
	case 2:
		fg, glyph = tuiAdded, "▎"
	case 3:
		fg, glyph = tuiRemoved, "▎"
	case 4:
		fg, glyph = tuiAccent, "▎"
	}
	style := lipgloss.NewStyle().Foreground(fg)
	if inView {
		style = style.Background(tuiBgControl)
		if kind >= 1 && kind <= 3 {
			glyph = "█"
		} else if kind == 0 {
			style, glyph = style.Foreground(tuiTextMuted), "░"
		}
	}
	rendered := style.Render(glyph)
	cache[slot] = rendered
	return rendered
}

type diffButton struct {
	x, y, w int
	key     string
}

func chip(label string, fg, bg lipgloss.AdaptiveColor) string {
	return lipgloss.NewStyle().Foreground(fg).Background(bg).Render(" " + label + " ")
}

func modeChip(label string, active bool) string {
	if active {
		if lipgloss.ColorProfile() == termenv.Ascii {
			return "[" + label + "]"
		}
		return lipgloss.NewStyle().Foreground(tuiAccent).Background(tuiAccentSubtle).Bold(true).Render(" " + label + " ")
	}
	return chip(label, tuiTextSecondary, tuiBgControl)
}

func (m *app) diffHeader(file model.FileChange, w int) ([]string, []diffButton) {
	s := &m.stage
	bar := m.styles.WithRowBg(tuiBgPane)
	marker := "  "
	if m.focus == paneStage && s.focus == stageDiff {
		marker = lipgloss.NewStyle().Foreground(tuiAccent).Render("▸ ")
	}
	var right, key string
	var first, second string
	var alternate bool
	switch {
	case m.showConflictView():
		if m.canShowConflictTwoWay() {
			first, second, alternate, key = "2-Way", "Summary", s.conflictSummary, "v"
		} else {
			right = modeChip("Summary", true)
		}
	case s.showImage():
		first, second, alternate, key = "Side-by-Side", "Pixel Diff", s.pixelDiff, "v"
	case s.hasRawTable():
		first, second, alternate, key = "Table", "Raw", s.tableRaw, "t"
	case s.hasSemantic():
		first, second, alternate, key = "Text", fmt.Sprintf("Semantic · %d", len(s.patch.SemanticData.Entries)), s.semanticView, "t"
	case s.textDiff() && len(s.patch.Hunks) > 0:
		first, second, alternate, key = "Unified", "Split", s.splitDiff(), "V"
	case s.showTable():
		right = modeChip("Table", true)
	}
	if key != "" {
		right = modeChip(first, !alternate) + modeChip(second, alternate)
		if lipgloss.Width(right) > w/2 {
			label := first
			if alternate {
				label = second
			}
			right = modeChip(label, true)
		}
	}
	modeW := lipgloss.Width(right)
	if s.enhancing {
		right += bar.Muted.Render(" ⋯")
	}
	var buttons []diffButton
	rightW := lipgloss.Width(right)
	if key != "" && rightW < w {
		buttons = append(buttons, diffButton{w - rightW, 0, modeW, key})
	}
	dir, name := path.Split(file.Path)
	dir, name = terminalText(dir), terminalText(name)
	statusBadge := bar.RenderFileStatus(file.Status)
	if m.isConflictedFile(file) {
		statusBadge = bar.renderConflictCode(file, s.patch.Conflict)
	}
	prefix := marker + statusBadge + " "
	var delta string
	if file.Additions != 0 || file.Deletions != 0 {
		delta = " " + bar.StagedCount.Render(fmt.Sprintf("+%d", file.Additions)) +
			" " + bar.DiffDelSign.Render(fmt.Sprintf("−%d", file.Deletions))
	}
	pathW := max(0, w-lipgloss.Width(prefix+delta)-rightW-1)
	name = clip(name, pathW)
	dirW := pathW - lipgloss.Width(name)
	if dirW > 1 && lipgloss.Width(dir) > dirW {
		dir = ansi.TruncateLeft(dir, lipgloss.Width(dir)-dirW+1, "…")
	}
	dir = clip(dir, dirW)
	left := prefix + bar.Muted.Render(dir) + bar.RepoName.Render(name) + delta
	lines := []string{onSurface(alignStyled(left, right, w, bar.RowSpace), tuiBgPane)}
	if m.showConflictView() || !s.textDiff() || s.showSemantic() || m.cfg == nil || len(s.patch.Hunks) == 0 && !m.cfg.UI.IgnoreWhitespace {
		return lines, buttons
	}
	st := s.patch.Structure
	structural := st != nil && st.Mode == "structural"
	badge := ""
	if structural && st.FormattingOnly {
		badge = "Formatting only"
	} else if structural && st.CommentOnly {
		badge = "Comments only"
	}
	var rightParts []string
	if s.horizontal > 0 {
		rightParts = append(rightParts, fmt.Sprintf("col +%d", s.horizontal))
	}
	if i, ok := slices.BinarySearch(s.visibleHunks, s.hunk); ok {
		rightParts = append(rightParts, fmt.Sprintf("hunk %d/%d", i+1, len(s.visibleHunks)))
	}
	right = ""
	if len(rightParts) > 0 {
		right = m.styles.Muted.Render(strings.Join(rightParts, " · ") + " ")
	}
	rightChipW := lipgloss.Width(right)
	left, used := "", 0
	clipped := false
	add := func(label, key string, active bool, fg, bg lipgloss.AdaptiveColor) {
		t := modeChip(label, active)
		if fg != (lipgloss.AdaptiveColor{}) {
			t = chip(label, fg, bg)
		}
		n := lipgloss.Width(t)
		if clipped || used+n+rightChipW >= w {
			clipped = true
			return
		}
		if key != "" {
			buttons = append(buttons, diffButton{used, 1, n, key})
		}
		left += t + " "
		used += n + 1
	}
	if structural {
		add("f Fmt", "f", m.cfg.UI.HideFormatting, lipgloss.AdaptiveColor{}, lipgloss.AdaptiveColor{})
		add("I Cmt", "I", m.cfg.UI.IgnoreComments, lipgloss.AdaptiveColor{}, lipgloss.AdaptiveColor{})
	}
	add("w Ws", "w", m.cfg.UI.IgnoreWhitespace, lipgloss.AdaptiveColor{}, lipgloss.AdaptiveColor{})
	if n := len(s.moves()); n > 0 {
		add(fmt.Sprintf("m ↕ %d moved", n), "m", s.movesOpen, tuiRenamed, tuiRenamedBg)
	}
	if s.diffQuery != "" {
		matchLabel := fmt.Sprintf("/%s 0/0", clip(terminalText(s.diffQuery), 12))
		fg, bg := tuiHealthErr, tuiRemovedBg
		if len(s.diffMatches) > 0 {
			matchLabel = fmt.Sprintf("/%s %d/%d", clip(terminalText(s.diffQuery), 12), s.diffMatch+1, len(s.diffMatches))
			fg, bg = tuiAccent, tuiAccentSubtle
		}
		add(matchLabel, "n", true, fg, bg)
	}
	if badge != "" {
		add(badge, "", false, tuiModified, tuiModifiedBg)
	}
	return append(lines, onSurface(alignBar(strings.TrimSuffix(left, " "), right, w), tuiBgSidebar)), buttons
}

func (s *stageState) structuralNote() string {
	switch {
	case s.hiddenHunks > 0:
		return fmt.Sprintf("◆ %d formatting/comment hunk(s) hidden (Fmt/Cmt active)", s.hiddenHunks)
	case s.patch.Structure != nil && s.patch.Structure.FormattingOnly:
		return "◆ Formatting only — no syntax or logic changes detected."
	case s.patch.Structure != nil && s.patch.Structure.CommentOnly:
		return "◆ Comments only — no code changes detected."
	}
	return ""
}

type textDiffLayout struct {
	y, h, codeW, start int
	minimap            bool
	drawer             []moveRow
}

func (m *app) textDiffLayout(w, h, headerH int) textDiffLayout {
	s := &m.stage
	out := textDiffLayout{y: headerH, codeW: w}
	if s.structuralNote() != "" && out.y < h {
		out.y++
	}
	if s.movesOpen {
		out.drawer = s.moveWindow(min(clamp(h/3, 4, 10), max(0, h-out.y-1)))
		out.y += len(out.drawer)
	}
	out.h = max(0, h-out.y)
	out.start = clamp(s.offset, 0, max(0, m.patchLineCount()-out.h))
	out.minimap = w >= 48 && s.textDiff() && !s.showSemantic() && m.patchLineCount() > 0
	if out.minimap {
		out.codeW--
	}
	return out
}

func (m *app) patchLines(w, h int) []string {
	s := &m.stage
	if h <= 0 || w <= 0 {
		return nil
	}
	file, ok := s.file()
	if !ok {
		return []string{m.styles.Muted.Render(" Select a file to inspect.")}
	}
	lines, _ := m.diffHeader(file, w)
	lines = lines[:min(h, len(lines))]
	add := func(t string) []string {
		if len(lines) < h {
			lines = append(lines, clip(t, w))
		}
		return lines
	}
	remaining := h - len(lines)
	switch {
	case s.patchErr != nil:
		return add(m.styles.HealthErr.Render(" " + terminalText(s.patchErr.Error())))
	case s.patchBusy:
		return add(m.styles.Muted.Render(" Loading diff…"))
	case m.showConflictView():
		return append(lines, m.conflictLines(file, w, remaining)...)
	case s.isLFS() && !s.raw:
		return append(lines, m.styles.renderLFSCard(s.oldPtr, s.newPtr, s.downloaded, w, remaining)...)
	case s.showTable():
		return append(lines, m.tableLines(w, remaining)...)
	case s.showImage():
		return append(lines, m.imageLines(w, remaining)...)
	case s.showSemantic():
		return append(lines, m.semanticLines(w, remaining)...)
	case s.patch.IsBinary:
		return add(" ◈ Binary file · " + FormatBytes(s.patch.FileBytes))
	case s.patch.TooLarge || s.patch.Truncated:
		return add(fmt.Sprintf(" ◈ Diff collapsed · %s / %d lines · Enter to load", FormatBytes(s.patch.FileBytes), s.patch.TotalLines))
	}
	layout := m.textDiffLayout(w, h, len(lines))
	if note := s.structuralNote(); note != "" {
		lines = add(diffCallout(note, w))
	}
	for _, row := range layout.drawer {
		lines = append(lines, m.renderMoveRow(row, w))
	}
	if s.hiddenHunks > 0 && len(s.visibleHunks) == 0 {
		if layout.h > 0 {
			lines = append(lines, centerDiff(fmt.Sprintf("All %d hunk(s) hidden by active Fmt/Cmt filters · Press [f]/[I] to show", s.hiddenHunks), w, layout.h)...)
		}
		return lines
	}
	if m.patchLineCount() == 0 {
		return add(m.styles.Muted.Render(" No textual changes."))
	}
	gaps, closest := s.activeGaps(), m.nearestGap()
	gapStyle := lipgloss.NewStyle().Foreground(tuiHunkHeaderText).Background(tuiHunkHeaderBg)
	gapFocusStyle := gapStyle.Foreground(tuiAccent)
	focusedDiff := m.focus == paneStage && s.focus == stageDiff
	emptyRow := strings.Repeat(" ", layout.codeW)
	var miniCells [10]string
	lineCount := m.patchLineCount()
	for y := range layout.h {
		i := layout.start + y
		var body string
		if i < lineCount {
			if g, ok := gaps[i]; ok {
				style := gapStyle
				if i == closest && focusedDiff {
					style = gapFocusStyle
				}
				body = fit(style.Render(fit(g.label(s.expandedGaps[g.id]), layout.codeW)), layout.codeW)
			} else {
				body = fit(m.renderDiffRow(i, layout.codeW), layout.codeW)
			}
		} else {
			body = emptyRow
		}
		if layout.minimap {
			body += s.minimapCell(y, layout.h, layout.start, &miniCells)
		}
		lines = append(lines, body)
	}
	return lines
}

func diffCallout(note string, w int) string {
	return lipgloss.NewStyle().Foreground(tuiModified).Background(tuiModifiedBg).Render(fit(" "+note, w))
}

func centerDiff(notice string, w, h int) []string {
	lines := make([]string, max(0, h))
	parts := wrapText(notice, max(1, w-2))
	for i, part := range parts[:min(len(parts), len(lines))] {
		lines[max(0, (h-len(parts))/2)+i] = lipgloss.NewStyle().Foreground(tuiTextMuted).Render(strings.Repeat(" ", max(0, (w-lipgloss.Width(part))/2)) + part)
	}
	return lines
}

func (m *app) renderDiffRow(i, w int) string {
	s, styles := &m.stage, m.styles
	if len(s.diffMatches) > 0 {
		if mi, found := slices.BinarySearch(s.diffMatches, i); found {
			if mi == s.diffMatch {
				styles.DiffGutter = styles.DiffGutter.Foreground(tuiAccent).Bold(true)
				styles.DiffGutterRule = styles.DiffGutterRule.Foreground(tuiAccent)
			} else {
				styles.DiffGutter = styles.DiffGutter.Foreground(tuiModified)
				styles.DiffGutterRule = styles.DiffGutterRule.Foreground(tuiModified)
			}
		}
	}
	hi, head := slices.BinarySearch(s.marks(), i)
	isHeader := head && s.isHunkHeaderRow(i)
	active := isHeader && s.visibleHunks[hi] == s.hunk
	if isHeader && !active {
		styles.DiffHunkRange = styles.DiffHunkHeader
	}
	hint := ""
	if active && s.mode == stageChanges {
		f, _ := s.file()
		if !m.isConflictedFile(f) {
			for _, candidate := range []string{"[Space] Stage Hunk · [d] Discard", "[Space] Stage Hunk"} {
				if f.Staged {
					candidate = "[Space] Unstage Hunk"
				} else if f.Status == "?" {
					candidate = "[Space] Stage Hunk"
				}
				if n := w - lipgloss.Width(candidate) - 1; n >= 22 {
					w = n
					hint = styles.DiffHunkRange.Render(" " + candidate)
					break
				}
				if f.Staged || f.Status == "?" {
					break
				}
			}
		}
	}
	if s.splitDiff() {
		return styles.renderSplitRow(s.splitRows[i], w, s.horizontal, s.hunk) + hint
	}
	return styles.renderDiffLine(s.lines[i], w, s.horizontal, false) + hint
}
