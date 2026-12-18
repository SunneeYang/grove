package diff

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"grove/internal/core/model"
)

const maxWordDiffCells = 65_536

func ComputeWordDiff(diff *model.FileDiff) {
	computeWordDiff(context.Background(), diff)
}

type wordPair struct {
	old, next *model.DiffLine
}

func countWordPairs(hunks []model.DiffHunk) int {
	total := 0
	for h := range hunks {
		lines := hunks[h].Lines
		for i := 0; i < len(lines); {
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
			total += min(middle-start, i-middle)
		}
	}
	return total
}

func computeWordDiff(ctx context.Context, diff *model.FileDiff) {
	if ctx.Err() != nil || len(diff.Hunks) == 0 {
		return
	}
	totalPairs := countWordPairs(diff.Hunks)
	if totalPairs == 0 {
		return
	}
	workers := min(runtime.GOMAXPROCS(0), 8)
	if totalPairs < 64 || workers <= 1 {
		var scratch []uint16
		for h := range diff.Hunks {
			lines := diff.Hunks[h].Lines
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
					markWordPair(ctx, &lines[start+j], &lines[middle+j], &scratch)
				}
			}
		}
		return
	}

	pairs := make([]wordPair, 0, totalPairs)
	for h := range diff.Hunks {
		lines := diff.Hunks[h].Lines
		for i := 0; i < len(lines); {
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
				pairs = append(pairs, wordPair{old: &lines[start+j], next: &lines[middle+j]})
			}
		}
	}

	workers = min(workers, len(pairs))
	var wg sync.WaitGroup
	runChunk := func(chunk []wordPair) {
		var scratch []uint16
		for _, p := range chunk {
			if ctx.Err() != nil {
				return
			}
			markWordPair(ctx, p.old, p.next, &scratch)
		}
	}
	for w := range workers {
		lo := w * len(pairs) / workers
		hi := (w + 1) * len(pairs) / workers
		if w == workers-1 {
			runChunk(pairs[lo:hi])
		} else {
			wg.Add(1)
			go func(chunk []wordPair) {
				defer wg.Done()
				runChunk(chunk)
			}(pairs[lo:hi])
		}
	}
	wg.Wait()
}

type wordSegment struct {
	start, end int
	matched    bool
}

func wordSegments(text string) []wordSegment {
	segments := make([]wordSegment, 0, min(len(text)/2+1, 256))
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

func diffWordSegments(ctx context.Context, oldText, nextText string, scratch *[]uint16) ([]wordSegment, []wordSegment, bool) {
	if oldText == nextText || !utf8.ValidString(oldText) || !utf8.ValidString(nextText) {
		return nil, nil, false
	}
	size := max(utf8.RuneCountInString(oldText), utf8.RuneCountInString(nextText))
	if size > 2000 {
		return nil, nil, false
	}
	a, b := wordSegments(oldText), wordSegments(nextText)
	equal := func(i, j int) bool {
		return oldText[a[i].start:a[i].end] == nextText[b[j].start:b[j].end]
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
	if n*m > maxWordDiffCells {
		return nil, nil, false
	}
	if n > 0 && m > 0 {
		stride := m + 1
		need := (n + 1) * stride
		if cap(*scratch) < need {
			*scratch = make([]uint16, need)
		} else {
			*scratch = (*scratch)[:need]
			clear(*scratch)
		}
		grid := *scratch
		aMid := a[prefix : prefix+n]
		bMid := b[prefix : prefix+m]
		for i := n - 1; i >= 0; i-- {
			if i&31 == 0 && ctx.Err() != nil {
				return nil, nil, false
			}
			ai := oldText[aMid[i].start:aMid[i].end]
			row := i * stride
			nextRow := row + stride
			for j := m - 1; j >= 0; j-- {
				at := row + j
				if ai == nextText[bMid[j].start:bMid[j].end] {
					grid[at] = 1 + grid[nextRow+j+1]
				} else {
					grid[at] = max(grid[at+1], grid[nextRow+j])
				}
			}
		}
		for i, j := 0, 0; i < n && j < m; {
			at := i*stride + j
			switch {
			case oldText[aMid[i].start:aMid[i].end] == nextText[bMid[j].start:bMid[j].end]:
				aMid[i].matched, bMid[j].matched = true, true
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
			unchanged += utf8.RuneCountInString(oldText[seg.start:seg.end])
		}
	}
	if unchanged*4 < size {
		return nil, nil, false
	}
	return a, b, true
}

func markWordPair(ctx context.Context, old, next *model.DiffLine, scratch *[]uint16) {
	a, b, ok := diffWordSegments(ctx, old.Text, next.Text, scratch)
	if !ok {
		return
	}
	markWordSegments(old, a)
	markWordSegments(next, b)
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
	result := make([]model.HighlightToken, 0, len(tokens))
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
