package app

import (
	"slices"
	"strings"
	"unicode/utf8"

	"grove/internal/core/model"
)

const DefaultDiffContext = 3

type DiffRowKind uint8

const (
	DiffRowHunk DiffRowKind = iota
	DiffRowUnified
	DiffRowSplit
	DiffRowContext
	DiffRowGap
)

type DiffMarks uint8

const (
	MarkAddition DiffMarks = 1 << iota
	MarkDeletion
	MarkMove
)

func (m DiffMarks) WithKind(k model.DiffLineKind) DiffMarks {
	switch k {
	case model.DiffAddition:
		return m | MarkAddition
	case model.DiffDeletion:
		return m | MarkDeletion
	default:
		return m
	}
}

type GapEdge uint8

const (
	GapEdgeMiddle GapEdge = iota
	GapEdgeTop
	GapEdgeBottom
)

type DiffFilters struct {
	Formatting bool
	Comments   bool
}

type DiffContextState struct {
	Lines    int
	FullFile bool
}

type GapExpansion struct {
	Head int
	Tail int
}

type DiffRowKey struct {
	Kind              DiffRowKind
	Hunk, Left, Right int
	Split             bool
}

type DiffRow struct {
	Kind      DiffRowKind
	Hunk      int
	Left      int
	Right     int
	GapRemain int
	GapStart  int
	GapEdge   GapEdge
	Marks     DiffMarks
	Split     bool
}

func (r DiffRow) Key() DiffRowKey {
	return DiffRowKey{Kind: r.Kind, Hunk: r.Hunk, Left: r.Left, Right: r.Right, Split: r.Split}
}

type DiffRowLayout struct {
	Rows     []DiffRow
	Hunks    []int
	Overview []DiffMarks
	MaxChars int
	GapCount int
}

type DiffLowerCache struct {
	hunks    []model.DiffHunk
	newLines []string
	newCtx   map[int]string
}

func BuildDiffLowerCache(diff *model.FileDiff) *DiffLowerCache {
	if diff == nil {
		return nil
	}
	return &DiffLowerCache{hunks: diff.Hunks, newLines: diff.NewLines}
}

func (c *DiffLowerCache) LowerForLine(idx int) string {
	if c == nil || idx < 0 || idx >= len(c.newLines) {
		return ""
	}
	if v, ok := c.newCtx[idx]; ok {
		return v
	}
	v := strings.ToLower(c.newLines[idx])
	if c.newCtx == nil {
		c.newCtx = make(map[int]string)
	}
	c.newCtx[idx] = v
	return v
}

func isASCII(s string) bool {
	i := 0
	for ; i+8 <= len(s); i += 8 {
		if (s[i] | s[i+1] | s[i+2] | s[i+3] | s[i+4] | s[i+5] | s[i+6] | s[i+7]) >= utf8.RuneSelf {
			return false
		}
	}
	for ; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func containsFoldASCII(s, lowerQuery string) bool {
	n := len(lowerQuery)
	if n == 0 {
		return true
	}
	if n > len(s) {
		return false
	}
	c0 := lowerQuery[0]
	if c0 >= 'A' && c0 <= 'Z' {
		return false
	}
	if containsFoldASCIIFirst(s, lowerQuery, c0) {
		return true
	}
	if c0 >= 'a' && c0 <= 'z' {
		return containsFoldASCIIFirst(s, lowerQuery, c0-('a'-'A'))
	}
	return false
}

func containsFoldASCIIFirst(s, lowerQuery string, first byte) bool {
	n := len(lowerQuery)
	cLast := lowerQuery[n-1]
	if cLast >= 'A' && cLast <= 'Z' {
		return false
	}
	lastIsLetter := cLast >= 'a' && cLast <= 'z'
	limit := len(s) - n
	for i := 0; i <= limit; {
		idx := strings.IndexByte(s[i:limit+1], first)
		if idx < 0 {
			return false
		}
		i += idx
		if n == 1 {
			return true
		}
		okLast := s[i+n-1] == cLast
		if lastIsLetter {
			okLast = s[i+n-1]|0x20 == cLast
		}
		if okLast && (n == 2 || equalFoldASCIILower(s[i+1:i+n-1], lowerQuery[1:n-1])) {
			return true
		}
		i++
	}
	return false
}

func equalFoldASCIILower(s, lowerQuery string) bool {
	for i := 0; i < len(lowerQuery); i++ {
		b := s[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != lowerQuery[i] {
			return false
		}
	}
	return true
}

func diffLineMatchesLower(s, lowerQuery string) bool {
	if lowerQuery == "" {
		return true
	}
	if isASCII(lowerQuery) {
		if containsFoldASCII(s, lowerQuery) {
			return true
		}
		if isASCII(s) {
			return false
		}
	}
	return strings.Contains(strings.ToLower(s), lowerQuery)
}

func DiffRowMatchesLower(cache *DiffLowerCache, r DiffRow, lowerQuery string) bool {
	if cache == nil {
		return false
	}
	switch r.Kind {
	case DiffRowUnified:
		if r.Hunk >= 0 && r.Hunk < len(cache.hunks) && r.Left >= 0 && r.Left < len(cache.hunks[r.Hunk].Lines) {
			return diffLineMatchesLower(cache.hunks[r.Hunk].Lines[r.Left].Text, lowerQuery)
		}
	case DiffRowSplit:
		if r.Hunk >= 0 && r.Hunk < len(cache.hunks) {
			lines := cache.hunks[r.Hunk].Lines
			if r.Left >= 0 && r.Left < len(lines) && diffLineMatchesLower(lines[r.Left].Text, lowerQuery) {
				return true
			}
			if r.Right >= 0 && r.Right < len(lines) && diffLineMatchesLower(lines[r.Right].Text, lowerQuery) {
				return true
			}
		}
	case DiffRowContext:
		if r.Right > 0 && r.Right <= len(cache.newLines) {
			if lowerQuery == "" {
				return true
			}
			s := cache.newLines[r.Right-1]
			if isASCII(lowerQuery) {
				if containsFoldASCII(s, lowerQuery) {
					return true
				}
				if isASCII(s) {
					return false
				}
			}
			return strings.Contains(cache.LowerForLine(r.Right-1), lowerQuery)
		}
	}
	return false
}

func NextContextLines(cur int) int {
	switch {
	case cur < 1:
		return 1
	case cur < 3:
		return 3
	case cur < 6:
		return 6
	case cur < 12:
		return 12
	case cur < 25:
		return 25
	default:
		return cur * 2
	}
}

func PrevContextLines(cur int) int {
	switch {
	case cur <= 1:
		return 0
	case cur <= 3:
		return 1
	case cur <= 6:
		return 3
	case cur <= 12:
		return 6
	case cur <= 25:
		return 12
	case cur <= 50:
		return 25
	default:
		return cur / 2
	}
}

func HunkVisibleLines(lines []model.DiffLine, contextLines int) (keep []bool, leadTrim, trailTrim int) {
	if contextLines < 0 {
		contextLines = 0
	}
	if contextLines >= DefaultDiffContext || len(lines) == 0 {
		return nil, 0, 0
	}
	hasChange := false
	for _, l := range lines {
		if l.Kind != model.DiffContext {
			hasChange = true
			break
		}
	}
	if !hasChange {
		return nil, 0, 0
	}
	keep = make([]bool, len(lines))
	dist := contextLines + 1
	for i, l := range lines {
		if l.Kind != model.DiffContext {
			dist = 0
		} else if dist <= contextLines {
			dist++
		}
		if dist <= contextLines {
			keep[i] = true
		}
	}
	dist = contextLines + 1
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i].Kind != model.DiffContext {
			dist = 0
		} else if dist <= contextLines {
			dist++
		}
		if dist <= contextLines {
			keep[i] = true
		}
	}
	for leadTrim < len(keep) && !keep[leadTrim] {
		leadTrim++
	}
	for trailTrim < len(keep)-leadTrim && !keep[len(keep)-1-trailTrim] {
		trailTrim++
	}
	return keep, leadTrim, trailTrim
}

// DiffRuneCols returns the estimated monospace column width of a printable rune.
func DiffRuneCols(r rune) int {
	if r >= 0x1100 {
		return 2
	}
	return 1
}

// DiffDisplayCols returns s's width in display columns (4-column tab stops and
// double-width cells for wide/CJK runes matching diff_table.go).
func DiffDisplayCols(s string) int {
	cols := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b == '\t' {
				cols += 4 - cols%4
			} else if b != '\r' {
				cols++
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		cols += DiffRuneCols(r)
		i += size
	}
	return cols
}

func updateMaxChars(cur int, s string) int {
	if len(s)*4 <= cur {
		return cur
	}
	return max(cur, DiffDisplayCols(s))
}

func FlattenDiffRows(diff *model.FileDiff, sideBySide bool, filters DiffFilters, diffCtx DiffContextState, expansions map[int]GapExpansion) *DiffRowLayout {
	data := &DiffRowLayout{}
	if diff == nil {
		return data
	}
	var hidden map[int]bool
	var smallMoves []model.MovedBlock
	var movedOld, movedNew []int32
	if diff.Structure != nil {
		if filters.Formatting || filters.Comments {
			capHint := 0
			if filters.Formatting {
				capHint += len(diff.Structure.FormattingHunks)
			}
			if filters.Comments {
				capHint += len(diff.Structure.CommentHunks)
			}
			if capHint > 0 {
				hidden = make(map[int]bool, capHint)
				if filters.Formatting {
					for _, h := range diff.Structure.FormattingHunks {
						if h >= 0 && h < len(diff.Hunks) {
							hidden[h] = true
						}
					}
				}
				if filters.Comments {
					for _, h := range diff.Structure.CommentHunks {
						if h >= 0 && h < len(diff.Hunks) {
							hidden[h] = true
						}
					}
				}
			}
		}
		if moves := diff.Structure.Moves; len(moves) > 0 {
			if len(moves) <= 8 {
				smallMoves = moves
			} else {
				maxOld, maxNew := 0, 0
				for _, move := range moves {
					if move.OldStart > 0 && move.OldEnd >= move.OldStart && move.OldEnd <= len(diff.OldLines) && move.OldEnd > maxOld {
						maxOld = move.OldEnd
					}
					if move.NewStart > 0 && move.NewEnd >= move.NewStart && move.NewEnd <= len(diff.NewLines) && move.NewEnd > maxNew {
						maxNew = move.NewEnd
					}
				}
				if maxOld > 0 {
					movedOld = make([]int32, maxOld+2)
				}
				if maxNew > 0 {
					movedNew = make([]int32, maxNew+2)
				}
				for _, move := range moves {
					if move.OldStart > 0 && move.OldEnd >= move.OldStart && move.OldEnd+1 < len(movedOld) {
						movedOld[move.OldStart]++
						movedOld[move.OldEnd+1]--
					}
					if move.NewStart > 0 && move.NewEnd >= move.NewStart && move.NewEnd+1 < len(movedNew) {
						movedNew[move.NewStart]++
						movedNew[move.NewEnd+1]--
					}
				}
				for i := 1; i < len(movedOld); i++ {
					movedOld[i] += movedOld[i-1]
				}
				for i := 1; i < len(movedNew); i++ {
					movedNew[i] += movedNew[i-1]
				}
			}
		}
	}
	if len(hidden) == len(diff.Hunks) {
		return data
	}

	visibleHunks := len(diff.Hunks) - len(hidden)
	rowCap := visibleHunks*2 + 1
	hunkNewLines := 0
	for h := range diff.Hunks {
		if hidden[h] {
			continue
		}
		rowCap += len(diff.Hunks[h].Lines)
		hunkNewLines += diff.Hunks[h].NewCount
	}
	extraGapCap := 0
	if diffCtx.FullFile {
		extraGapCap = max(0, len(diff.NewLines)-hunkNewLines)
	} else {
		if diffCtx.Lines > DefaultDiffContext {
			extraGapCap += (diffCtx.Lines - DefaultDiffContext) * 2 * visibleHunks
		}
		for _, exp := range expansions {
			extraGapCap += exp.Head + exp.Tail
		}
		if maxGap := max(0, len(diff.NewLines)-hunkNewLines); extraGapCap > maxGap {
			extraGapCap = maxGap
		}
	}
	rowCap += extraGapCap
	data.Hunks = make([]int, 0, visibleHunks)
	data.Rows = make([]DiffRow, 0, rowCap)

	oldLen, newLen := len(diff.OldLines), len(diff.NewLines)
	isMoved := func(oldLine, newLine int) bool {
		if len(smallMoves) > 0 {
			for _, m := range smallMoves {
				if m.OldStart > 0 && oldLine >= m.OldStart && oldLine <= m.OldEnd && m.OldEnd <= oldLen {
					return true
				}
				if m.NewStart > 0 && newLine >= m.NewStart && newLine <= m.NewEnd && m.NewEnd <= newLen {
					return true
				}
			}
			return false
		}
		return (oldLine > 0 && oldLine < len(movedOld) && movedOld[oldLine] > 0) ||
			(newLine > 0 && newLine < len(movedNew) && movedNew[newLine] > 0)
	}
	lineMarks := func(line model.DiffLine) DiffMarks {
		marks := DiffMarks(0).WithKind(line.Kind)
		if isMoved(line.OldLine, line.NewLine) {
			marks |= MarkMove
		}
		return marks
	}
	needFullEq := diff.Truncated || (len(diff.Hunks) > 0 && diff.Hunks[0].IgnoreWhitespace)
	extraCtx := 0
	if !diffCtx.FullFile && diffCtx.Lines > DefaultDiffContext {
		extraCtx = diffCtx.Lines - DefaultDiffContext
	}
	oldAt, newAt := 1, 1
	appendGap := func(i, oldEnd, newEnd int, hasPrev, hasNext bool) bool {
		size := newEnd - newAt
		if size == 0 && oldEnd == oldAt {
			return true
		}
		if oldAt < 1 || newAt < 1 || size <= 0 || size != oldEnd-oldAt || newEnd > len(diff.NewLines)+1 || oldEnd > len(diff.OldLines)+1 {
			return false
		}
		if diff.OldLines[oldAt-1] != diff.NewLines[newAt-1] || diff.OldLines[oldEnd-2] != diff.NewLines[newEnd-2] {
			return false
		}
		if needFullEq && !slices.Equal(diff.OldLines[oldAt-1:oldEnd-1], diff.NewLines[newAt-1:newEnd-1]) {
			return false
		}
		appendContext := func(offset int) {
			oldLine, newLine := oldAt+offset, newAt+offset
			var marks DiffMarks
			if isMoved(oldLine, newLine) {
				marks = MarkMove
			}
			data.Rows = append(data.Rows, DiffRow{
				Kind:  DiffRowContext,
				Hunk:  i,
				Left:  oldLine,
				Right: newLine,
				Marks: marks,
				Split: sideBySide,
			})
			data.MaxChars = updateMaxChars(data.MaxChars, diff.NewLines[newLine-1])
		}
		if diffCtx.FullFile {
			for j := range size {
				appendContext(j)
			}
			return true
		}
		expansion := expansions[i]
		extraHead, extraTail := 0, 0
		if hasPrev {
			extraHead = extraCtx
		}
		if hasNext {
			extraTail = extraCtx
		}
		head := min(extraHead+expansion.Head, size)
		tail := min(extraTail+expansion.Tail, size-head)
		for j := range head {
			appendContext(j)
		}
		if remain := size - head - tail; remain > 0 {
			edge := GapEdgeMiddle
			if !hasPrev {
				edge = GapEdgeTop
			} else if !hasNext {
				edge = GapEdgeBottom
			}
			data.Rows = append(data.Rows, DiffRow{
				Kind:      DiffRowGap,
				Hunk:      i,
				GapRemain: remain,
				GapStart:  newAt + head,
				GapEdge:   edge,
			})
			data.GapCount++
		}
		for j := size - tail; j < size; j++ {
			appendContext(j)
		}
		return false
	}
	prevVisible := false
	skippedHidden := false
	for h := range diff.Hunks {
		hunk := &diff.Hunks[h]
		nextOld := max(1, hunk.OldStart)
		nextNew := max(1, hunk.NewStart)
		if hunk.OldCount == 0 && hunk.OldStart > 0 {
			nextOld++
		}
		if hunk.NewCount == 0 && hunk.NewStart > 0 {
			nextNew++
		}
		var keep []bool
		var leadTrim, trailTrim int
		if !hidden[h] && !diffCtx.FullFile {
			keep, leadTrim, trailTrim = HunkVisibleLines(hunk.Lines, diffCtx.Lines)
		}
		gapFilled := false
		if !hidden[h] {
			gapEndNew := nextNew + leadTrim
			gapFilled = appendGap(h, nextOld+leadTrim, gapEndNew, prevVisible, true)
			if skippedHidden && gapEndNew == newAt {
				gapFilled = false
			}
		}
		oldAt, newAt = nextOld+hunk.OldCount-trailTrim, nextNew+hunk.NewCount-trailTrim
		if hidden[h] {
			skippedHidden = true
			continue
		}
		prevVisible = true
		skippedHidden = false
		appendRow := func(kind DiffRowKind, left, right int) {
			var marks DiffMarks
			if left >= 0 {
				marks |= lineMarks(hunk.Lines[left])
				data.MaxChars = updateMaxChars(data.MaxChars, hunk.Lines[left].Text)
			}
			if right >= 0 {
				marks |= lineMarks(hunk.Lines[right])
				if right != left {
					data.MaxChars = updateMaxChars(data.MaxChars, hunk.Lines[right].Text)
				}
			}
			data.Rows = append(data.Rows, DiffRow{Kind: kind, Hunk: h, Left: left, Right: right, Marks: marks})
		}
		hunkRow := len(data.Rows)
		// Omit hunk separators in FullFile mode once preceding lines are continuous.
		if !diffCtx.FullFile || !gapFilled {
			appendRow(DiffRowHunk, -1, -1)
		}
		lines := hunk.Lines
		for i := 0; i < len(lines); {
			if keep != nil && !keep[i] {
				i++
				continue
			}
			if !sideBySide {
				appendRow(DiffRowUnified, i, -1)
				i++
				continue
			}
			switch lines[i].Kind {
			case model.DiffDeletion:
				start := i
				for i < len(lines) && lines[i].Kind == model.DiffDeletion {
					i++
				}
				middle := i
				for i < len(lines) && lines[i].Kind == model.DiffAddition {
					i++
				}
				for j := range max(middle-start, i-middle) {
					left, right := -1, -1
					if start+j < middle {
						left = start + j
					}
					if middle+j < i {
						right = middle + j
					}
					appendRow(DiffRowSplit, left, right)
				}
				continue
			case model.DiffAddition:
				appendRow(DiffRowSplit, -1, i)
			default:
				appendRow(DiffRowSplit, i, i)
			}
			i++
		}
		if len(data.Rows) > hunkRow {
			data.Hunks = append(data.Hunks, hunkRow)
		}
	}
	appendGap(len(diff.Hunks), len(diff.OldLines)+1, len(diff.NewLines)+1, prevVisible, false)
	// Bounded overview buffer keeps scrollbar/rail painting O(1) memory even for large diffs.
	n := len(data.Rows)
	ovLen := min(n, 1024)
	data.Overview = make([]DiffMarks, ovLen)
	if ovLen == n {
		for i, row := range data.Rows {
			data.Overview[i] = row.Marks
		}
	} else {
		for i, row := range data.Rows {
			if row.Marks != 0 {
				data.Overview[i*ovLen/n] |= row.Marks
			}
		}
	}
	return data
}

func CountDiffStats(diff *model.FileDiff) (adds, dels int) {
	if diff == nil {
		return 0, 0
	}
	for _, h := range diff.Hunks {
		for _, l := range h.Lines {
			switch l.Kind {
			case model.DiffAddition:
				adds++
			case model.DiffDeletion:
				dels++
			}
		}
	}
	return adds, dels
}
