package diff

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"grove/internal/core/model"
)

func ComputeWordDiff(diff *model.FileDiff) {
	computeWordDiff(context.Background(), diff)
}

func computeWordDiff(ctx context.Context, diff *model.FileDiff) {
	for _, hunk := range diff.Hunks {
		lines := hunk.Lines
		for i := 0; i < len(lines); {
			if ctx.Err() != nil {
				return
			}
			if lines[i].Kind != model.DiffDeletion {
				i++
				continue
			}
			start := i
			for i < len(lines) && lines[i].Kind == model.DiffDeletion {
				i++
			}
			middle := i
			for i < len(lines) && lines[i].Kind == model.DiffAddition {
				i++
			}
			for j := range min(middle-start, i-middle) {
				if ctx.Err() != nil {
					return
				}
				markWordPair(&lines[start+j], &lines[middle+j])
			}
		}
	}
}

type wordSegment struct {
	start, end int
	matched    bool
}

func wordSegments(text string) []wordSegment {
	var segments []wordSegment
	last := byte(0)
	for i, r := range text {
		var kind byte
		switch {
		case unicode.IsSpace(r):
			kind = ' '
		case unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || r == '_':
			kind = 'w'
		}
		if kind != last || kind == 0 || i == 0 {
			if n := len(segments); n != 0 {
				segments[n-1].end = i
			}
			segments = append(segments, wordSegment{start: i})
		}
		last = kind
	}
	if n := len(segments); n != 0 {
		segments[n-1].end = len(text)
	}
	return segments
}

func markWordPair(old, next *model.DiffLine) {
	if old.Text == next.Text || !utf8.ValidString(old.Text) || !utf8.ValidString(next.Text) {
		return
	}
	size := max(utf8.RuneCountInString(old.Text), utf8.RuneCountInString(next.Text))
	if size > 2000 {
		return
	}
	a, b := wordSegments(old.Text), wordSegments(next.Text)
	equal := func(i, j int) bool {
		return old.Text[a[i].start:a[i].end] == next.Text[b[j].start:b[j].end]
	}
	// Trim common edges before allocating the LCS matrix for the changed middle.
	prefix, suffix := 0, 0
	for prefix < min(len(a), len(b)) && equal(prefix, prefix) {
		a[prefix].matched, b[prefix].matched = true, true
		prefix++
	}
	for prefix+suffix < min(len(a), len(b)) && equal(len(a)-1-suffix, len(b)-1-suffix) {
		a[len(a)-1-suffix].matched, b[len(b)-1-suffix].matched = true, true
		suffix++
	}
	n, m := len(a)-suffix-prefix, len(b)-suffix-prefix
	if n > 0 && m > 0 {
		stride := m + 1
		grid := make([]uint16, (n+1)*stride)
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				at := i*stride + j
				if equal(prefix+i, prefix+j) {
					grid[at] = 1 + grid[at+stride+1]
				} else {
					grid[at] = max(grid[at+1], grid[at+stride])
				}
			}
		}
		for i, j := 0, 0; i < n && j < m; {
			at := i*stride + j
			switch {
			case equal(prefix+i, prefix+j):
				a[prefix+i].matched, b[prefix+j].matched = true, true
				i++
				j++
			case grid[at+1] > grid[at+stride]:
				j++
			default:
				i++
			}
		}
	}
	unchanged := 0
	for _, seg := range a {
		if seg.matched {
			unchanged += utf8.RuneCountInString(old.Text[seg.start:seg.end])
		}
	}
	if unchanged*4 >= size {
		markWordSegments(old, a)
		markWordSegments(next, b)
	}
}

func markWordSegments(line *model.DiffLine, segments []wordSegment) {
	tokens := line.Tokens
	remaining := line.Text
	for _, token := range tokens {
		if !utf8.ValidString(token.Text) || !strings.HasPrefix(remaining, token.Text) {
			remaining = line.Text
			break
		}
		remaining = remaining[len(token.Text):]
	}
	if remaining != "" {
		tokens = []model.HighlightToken{{Text: line.Text, Type: "plain"}}
	}
	var result []model.HighlightToken
	offset, i := 0, 0
	for _, tok := range tokens {
		end := offset + len(tok.Text)
		for offset < end {
			stop := min(end, segments[i].end)
			part := tok
			part.Text = line.Text[offset:stop]
			part.Changed = !segments[i].matched
			if n := len(result); n > 0 && result[n-1].Type == part.Type && result[n-1].ColorHex == part.ColorHex && result[n-1].Changed == part.Changed {
				// Reuse contiguous slices of the original line.
				result[n-1].Text = line.Text[offset-len(result[n-1].Text) : stop]
			} else {
				result = append(result, part)
			}
			offset = stop
			if offset == segments[i].end {
				i++
			}
		}
	}
	line.Tokens = result
}
