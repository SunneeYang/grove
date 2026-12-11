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
	hunks    [][]string
	newLines []string
	newCtx   map[int]string
}

func BuildDiffLowerCache(diff *model.FileDiff) *DiffLowerCache {
	if diff == nil {
		return nil
	}
	hunks := make([][]string, len(diff.Hunks))
	for i, h := range diff.Hunks {
		lines := make([]string, len(h.Lines))
		for j, l := range h.Lines {
			lines[j] = strings.ToLower(l.Text)
		}
		hunks[i] = lines
	}
	return &DiffLowerCache{hunks: hunks, newLines: diff.NewLines}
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

func DiffRowMatchesLower(cache *DiffLowerCache, r DiffRow, lowerQuery string) bool {
	if cache == nil {
		return false
	}
	switch r.Kind {
	case DiffRowUnified:
		if r.Hunk >= 0 && r.Hunk < len(cache.hunks) && r.Left >= 0 && r.Left < len(cache.hunks[r.Hunk]) {
			return strings.Contains(cache.hunks[r.Hunk][r.Left], lowerQuery)
		}
	case DiffRowSplit:
		if r.Hunk >= 0 && r.Hunk < len(cache.hunks) {
			lines := cache.hunks[r.Hunk]
			if r.Left >= 0 && r.Left < len(lines) && strings.Contains(lines[r.Left], lowerQuery) {
				return true
			}
			if r.Right >= 0 && r.Right < len(lines) && strings.Contains(lines[r.Right], lowerQuery) {
				return true
			}
		}
	case DiffRowContext:
		if r.Right > 0 && r.Right <= len(cache.newLines) {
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

func FlattenDiffRows(diff *model.FileDiff, sideBySide bool, filters DiffFilters, diffCtx DiffContextState, expansions map[int]GapExpansion) *DiffRowLayout {
	data := &DiffRowLayout{}
	if diff == nil {
		return data
	}
	hidden := make(map[int]bool)
	var movedOld, movedNew []int
	if diff.Structure != nil {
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
		if len(diff.Structure.Moves) > 0 {
			movedOld, movedNew = make([]int, len(diff.OldLines)+2), make([]int, len(diff.NewLines)+2)
			for _, move := range diff.Structure.Moves {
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
	if len(hidden) == len(diff.Hunks) {
		return data
	}
	lineMarks := func(line model.DiffLine) DiffMarks {
		var marks DiffMarks
		marks = marks.WithKind(line.Kind)
		if line.OldLine > 0 && line.OldLine < len(movedOld) && movedOld[line.OldLine] > 0 ||
			line.NewLine > 0 && line.NewLine < len(movedNew) && movedNew[line.NewLine] > 0 {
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
	appendGap := func(i, oldEnd, newEnd int, hasPrev, hasNext bool) {
		size := newEnd - newAt
		if oldAt < 1 || newAt < 1 || size <= 0 || size != oldEnd-oldAt || newEnd > len(diff.NewLines)+1 || oldEnd > len(diff.OldLines)+1 {
			return
		}
		if diff.OldLines[oldAt-1] != diff.NewLines[newAt-1] || diff.OldLines[oldEnd-2] != diff.NewLines[newEnd-2] {
			return
		}
		if needFullEq && !slices.Equal(diff.OldLines[oldAt-1:oldEnd-1], diff.NewLines[newAt-1:newEnd-1]) {
			return
		}
		appendContext := func(offset int) {
			oldLine, newLine := oldAt+offset, newAt+offset
			data.Rows = append(data.Rows, DiffRow{
				Kind:  DiffRowContext,
				Hunk:  i,
				Left:  oldLine,
				Right: newLine,
				Marks: lineMarks(model.DiffLine{OldLine: oldLine, NewLine: newLine}),
				Split: sideBySide,
			})
			if !sideBySide {
				data.MaxChars = max(data.MaxChars, utf8.RuneCountInString(diff.NewLines[newLine-1]))
			}
		}
		if diffCtx.FullFile {
			for j := range size {
				appendContext(j)
			}
			return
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
	}
	prevVisible := false
	for h, hunk := range diff.Hunks {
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
		if !hidden[h] {
			appendGap(h, nextOld+leadTrim, nextNew+leadTrim, prevVisible, true)
		}
		oldAt, newAt = nextOld+hunk.OldCount-trailTrim, nextNew+hunk.NewCount-trailTrim
		if hidden[h] {
			continue
		}
		prevVisible = true
		appendRow := func(kind DiffRowKind, left, right int) {
			var marks DiffMarks
			if left >= 0 {
				marks |= lineMarks(hunk.Lines[left])
			}
			if right >= 0 {
				marks |= lineMarks(hunk.Lines[right])
			}
			data.Rows = append(data.Rows, DiffRow{Kind: kind, Hunk: h, Left: left, Right: right, Marks: marks})
		}
		data.Hunks = append(data.Hunks, len(data.Rows))
		appendRow(DiffRowHunk, -1, -1)
		lines := hunk.Lines
		for i := 0; i < len(lines); {
			if keep != nil && !keep[i] {
				i++
				continue
			}
			if !sideBySide {
				data.MaxChars = max(data.MaxChars, utf8.RuneCountInString(lines[i].Text))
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
	}
	appendGap(len(diff.Hunks), len(diff.OldLines)+1, len(diff.NewLines)+1, prevVisible, false)
	// Bounded overview buffer keeps scrollbar/rail painting O(1) memory even for large diffs.
	data.Overview = make([]DiffMarks, min(len(data.Rows), 1024))
	for i, row := range data.Rows {
		data.Overview[i*len(data.Overview)/len(data.Rows)] |= row.Marks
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
