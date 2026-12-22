package app

import (
	"fmt"
	"slices"
	"testing"

	"grove/internal/core/model"
)

func TestContextLineStepping(t *testing.T) {
	nextCases := [][2]int{
		{-1, 1}, {0, 1}, {1, 3}, {2, 3}, {3, 6}, {6, 12}, {12, 25}, {25, 50}, {50, 100},
	}
	for _, tc := range nextCases {
		if got := NextContextLines(tc[0]); got != tc[1] {
			t.Errorf("NextContextLines(%d) = %d, want %d", tc[0], got, tc[1])
		}
	}
	prevCases := [][2]int{
		{-1, 0}, {0, 0}, {1, 0}, {2, 1}, {3, 1}, {6, 3}, {12, 6}, {25, 12}, {50, 25}, {100, 50},
	}
	for _, tc := range prevCases {
		if got := PrevContextLines(tc[0]); got != tc[1] {
			t.Errorf("PrevContextLines(%d) = %d, want %d", tc[0], got, tc[1])
		}
	}
}

func TestDiffMarksAndStats(t *testing.T) {
	var m DiffMarks
	m = m.WithKind(model.DiffContext)
	if m != 0 {
		t.Fatalf("context mark = %v, want 0", m)
	}
	m = m.WithKind(model.DiffAddition).WithKind(model.DiffDeletion)
	if m != (MarkAddition | MarkDeletion) {
		t.Fatalf("marks = %v, want addition|deletion", m)
	}

	row := DiffRow{Kind: DiffRowSplit, Hunk: 1, Left: 2, Right: 3, Split: true}
	wantKey := DiffRowKey{Kind: DiffRowSplit, Hunk: 1, Left: 2, Right: 3, Split: true}
	if row.Key() != wantKey {
		t.Fatalf("Key() = %+v, want %+v", row.Key(), wantKey)
	}

	if adds, dels := CountDiffStats(nil); adds != 0 || dels != 0 {
		t.Fatalf("CountDiffStats(nil) = (%d,%d), want (0,0)", adds, dels)
	}
	diff := &model.FileDiff{
		Hunks: []model.DiffHunk{
			{Lines: []model.DiffLine{
				{Kind: model.DiffContext},
				{Kind: model.DiffAddition},
				{Kind: model.DiffAddition},
				{Kind: model.DiffDeletion},
				{Kind: model.DiffMeta},
			}},
		},
	}
	if adds, dels := CountDiffStats(diff); adds != 2 || dels != 1 {
		t.Fatalf("CountDiffStats = (%d,%d), want (2,1)", adds, dels)
	}
}

func TestHunkVisibleLines(t *testing.T) {
	lines := []model.DiffLine{
		{Kind: model.DiffContext},
		{Kind: model.DiffContext},
		{Kind: model.DiffContext},
		{Kind: model.DiffAddition},
		{Kind: model.DiffContext},
		{Kind: model.DiffContext},
		{Kind: model.DiffContext},
		{Kind: model.DiffDeletion},
		{Kind: model.DiffContext},
		{Kind: model.DiffContext},
	}

	if keep, lead, trail := HunkVisibleLines(lines, DefaultDiffContext); keep != nil || lead != 0 || trail != 0 {
		t.Fatalf("default context got (%v,%d,%d), want (nil,0,0)", keep, lead, trail)
	}
	if keep, lead, trail := HunkVisibleLines([]model.DiffLine{{Kind: model.DiffContext}}, 1); keep != nil || lead != 0 || trail != 0 {
		t.Fatalf("context-only hunk got (%v,%d,%d), want (nil,0,0)", keep, lead, trail)
	}

	keep, lead, trail := HunkVisibleLines(lines, 1)
	wantKeep := []bool{false, false, true, true, true, false, true, true, true, false}
	if !slices.Equal(keep, wantKeep) || lead != 2 || trail != 1 {
		t.Fatalf("context=1 got keep=%v lead=%d trail=%d, want %v 2 1", keep, lead, trail, wantKeep)
	}

	keep0, lead0, trail0 := HunkVisibleLines(lines, 0)
	wantKeep0 := []bool{false, false, false, true, false, false, false, true, false, false}
	if !slices.Equal(keep0, wantKeep0) || lead0 != 3 || trail0 != 2 {
		t.Fatalf("context=0 got keep=%v lead=%d trail=%d, want %v 3 2", keep0, lead0, trail0, wantKeep0)
	}
}

func TestFlattenDiffRowsEmptyAndHidden(t *testing.T) {
	if layout := FlattenDiffRows(nil, false, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil); len(layout.Rows) != 0 {
		t.Fatalf("nil diff rows = %d, want 0", len(layout.Rows))
	}
	diff := &model.FileDiff{
		Hunks: []model.DiffHunk{
			{OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []model.DiffLine{{Kind: model.DiffAddition, Text: "fmt"}}},
			{OldStart: 5, OldCount: 1, NewStart: 5, NewCount: 1, Lines: []model.DiffLine{{Kind: model.DiffAddition, Text: "// comment"}}},
			{OldStart: 10, OldCount: 1, NewStart: 10, NewCount: 1, Lines: []model.DiffLine{{Kind: model.DiffAddition, Text: "real"}}},
		},
		Structure: &model.StructuralDiff{
			FormattingHunks: []int{0, 99},
			CommentHunks:    []int{1},
		},
	}

	layout := FlattenDiffRows(diff, false, DiffFilters{Formatting: true, Comments: true}, DiffContextState{Lines: DefaultDiffContext}, nil)
	if len(layout.Hunks) != 1 || len(layout.Rows) != 2 {
		t.Fatalf("filtered hunks=%v rows=%+v, want 1 hunk and 2 rows", layout.Hunks, layout.Rows)
	}
	if layout.Rows[0].Kind != DiffRowHunk || layout.Rows[0].Hunk != 2 || layout.Rows[1].Kind != DiffRowUnified || layout.Rows[1].Hunk != 2 {
		t.Fatalf("unexpected rows: %+v", layout.Rows)
	}

	allHidden := &model.FileDiff{
		Hunks:     diff.Hunks[:2],
		Structure: &model.StructuralDiff{FormattingHunks: []int{0}, CommentHunks: []int{1}},
	}
	if got := FlattenDiffRows(allHidden, false, DiffFilters{Formatting: true, Comments: true}, DiffContextState{Lines: DefaultDiffContext}, nil); len(got.Rows) != 0 {
		t.Fatalf("all-hidden rows = %d, want 0", len(got.Rows))
	}
}

func TestFlattenDiffRowsSplitPairingAndMoves(t *testing.T) {
	oldLines := []string{"a", "b", "c", "d"}
	newLines := []string{"a", "x", "y", "z", "d"}
	diff := &model.FileDiff{
		OldLines: oldLines,
		NewLines: newLines,
		Hunks: []model.DiffHunk{
			{
				OldStart: 1, OldCount: 4, NewStart: 1, NewCount: 5,
				Lines: []model.DiffLine{
					{Kind: model.DiffContext, Text: "a", OldLine: 1, NewLine: 1},
					{Kind: model.DiffDeletion, Text: "b", OldLine: 2},
					{Kind: model.DiffDeletion, Text: "c", OldLine: 3},
					{Kind: model.DiffAddition, Text: "x", NewLine: 2},
					{Kind: model.DiffAddition, Text: "y", NewLine: 3},
					{Kind: model.DiffAddition, Text: "z", NewLine: 4},
					{Kind: model.DiffContext, Text: "d", OldLine: 4, NewLine: 5},
					{Kind: model.DiffAddition, Text: "standalone", NewLine: 5},
				},
			},
		},
		Structure: &model.StructuralDiff{
			Moves: []model.MovedBlock{{OldStart: 2, OldEnd: 2, NewStart: 4, NewEnd: 4}},
		},
	}

	layout := FlattenDiffRows(diff, true, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil)
	want := []struct {
		kind        DiffRowKind
		left, right int
		marks       DiffMarks
	}{
		{DiffRowHunk, -1, -1, 0},
		{DiffRowSplit, 0, 0, 0},
		{DiffRowSplit, 1, 3, MarkDeletion | MarkAddition | MarkMove},
		{DiffRowSplit, 2, 4, MarkDeletion | MarkAddition},
		{DiffRowSplit, -1, 5, MarkAddition | MarkMove},
		{DiffRowSplit, 6, 6, 0},
		{DiffRowSplit, -1, 7, MarkAddition},
	}
	if len(layout.Rows) != len(want) {
		t.Fatalf("len(Rows) = %d, want %d (%+v)", len(layout.Rows), len(want), layout.Rows)
	}
	for i, w := range want {
		got := layout.Rows[i]
		if got.Kind != w.kind || got.Left != w.left || got.Right != w.right || got.Marks != w.marks {
			t.Errorf("row[%d] = %+v, want kind=%v left=%d right=%d marks=%v", i, got, w.kind, w.left, w.right, w.marks)
		}
	}
}

func TestFlattenDiffRowsGapsExpansionAndValidation(t *testing.T) {
	lines := make([]string, 15)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%d", i+1)
	}
	oldLines := slices.Clone(lines)
	newLines := slices.Clone(lines)
	newLines[5] = "line-6-edited" // line 6 (1-based)
	newLines[11] = "line-12-edited"

	diff := &model.FileDiff{
		OldLines: oldLines,
		NewLines: newLines,
		Hunks: []model.DiffHunk{
			{
				OldStart: 6, OldCount: 1, NewStart: 6, NewCount: 1,
				Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, Text: oldLines[5], OldLine: 6},
					{Kind: model.DiffAddition, Text: newLines[5], NewLine: 6},
				},
			},
			{
				OldStart: 12, OldCount: 1, NewStart: 12, NewCount: 1,
				Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, Text: oldLines[11], OldLine: 12},
					{Kind: model.DiffAddition, Text: newLines[11], NewLine: 12},
				},
			},
		},
	}

	// Default context: 3 gaps (top: 1..5, middle: 7..11, bottom: 13..15)
	base := FlattenDiffRows(diff, false, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil)
	if base.GapCount != 3 {
		t.Fatalf("GapCount = %d, want 3", base.GapCount)
	}
	var gaps []DiffRow
	for _, r := range base.Rows {
		if r.Kind == DiffRowGap {
			gaps = append(gaps, r)
		}
	}
	if len(gaps) != 3 ||
		gaps[0].GapEdge != GapEdgeTop || gaps[0].GapRemain != 5 || gaps[0].GapStart != 1 ||
		gaps[1].GapEdge != GapEdgeMiddle || gaps[1].GapRemain != 5 || gaps[1].GapStart != 7 ||
		gaps[2].GapEdge != GapEdgeBottom || gaps[2].GapRemain != 3 || gaps[2].GapStart != 13 {
		t.Fatalf("unexpected gaps: %+v", gaps)
	}

	// Expand middle gap (hunk index 1) by head=2, tail=1 -> leaves 2 hidden lines starting at 9.
	expanded := FlattenDiffRows(diff, false, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, map[int]GapExpansion{
		1: {Head: 2, Tail: 1},
	})
	var midGap DiffRow
	ctxCount := 0
	for _, r := range expanded.Rows {
		if r.Hunk == 1 && r.Kind == DiffRowContext {
			ctxCount++
		}
		if r.Hunk == 1 && r.Kind == DiffRowGap {
			midGap = r
		}
	}
	if ctxCount != 3 || midGap.GapRemain != 2 || midGap.GapStart != 9 {
		t.Fatalf("expanded middle gap ctx=%d gap=%+v, want ctx=3 remain=2 start=9", ctxCount, midGap)
	}

	// FullFile mode expands all gaps with zero remaining gap rows and omits continuous hunk dividers.
	for _, split := range []bool{false, true} {
		full := FlattenDiffRows(diff, split, DiffFilters{}, DiffContextState{FullFile: true}, nil)
		if full.GapCount != 0 {
			t.Fatalf("FullFile (split=%v) GapCount = %d, want 0", split, full.GapCount)
		}
		for i, r := range full.Rows {
			if r.Kind == DiffRowHunk {
				t.Fatalf("FullFile (split=%v) emitted unexpected DiffRowHunk at row %d: %+v", split, i, r)
			}
		}
		wantRowKind := DiffRowUnified
		if split {
			wantRowKind = DiffRowSplit
		}
		if len(full.Hunks) != 2 {
			t.Fatalf("FullFile (split=%v) len(Hunks) = %d, want 2", split, len(full.Hunks))
		}
		for i, idx := range full.Hunks {
			if idx < 0 || idx >= len(full.Rows) || full.Rows[idx].Kind != wantRowKind || full.Rows[idx].Hunk != i {
				t.Fatalf("FullFile (split=%v) Hunks[%d]=%d -> %+v, want kind=%v hunk=%d", split, i, idx, full.Rows[idx], wantRowKind, i)
			}
		}
	}

	// FullFile keeps DiffRowHunk as a discontinuity marker when source lines are unavailable.
	noSources := &model.FileDiff{Hunks: diff.Hunks}
	partialFull := FlattenDiffRows(noSources, false, DiffFilters{}, DiffContextState{FullFile: true}, nil)
	hunkRows := 0
	for _, r := range partialFull.Rows {
		if r.Kind == DiffRowHunk {
			hunkRows++
		}
	}
	if hunkRows != 2 {
		t.Fatalf("FullFile without sources DiffRowHunk count = %d, want 2", hunkRows)
	}

	// IgnoreWhitespace requires full equality across gap interior; differing middle line suppresses the gap
	// and preserves DiffRowHunk in FullFile mode so the skipped lines are not silently hidden.
	mismatchOld := slices.Clone(oldLines)
	mismatchOld[2] = "different-middle"
	wsDiff := &model.FileDiff{
		OldLines: mismatchOld,
		NewLines: newLines,
		Hunks: []model.DiffHunk{
			{
				IgnoreWhitespace: true,
				OldStart:         6, OldCount: 1, NewStart: 6, NewCount: 1,
				Lines: []model.DiffLine{{Kind: model.DiffAddition, Text: newLines[5], NewLine: 6}},
			},
		},
	}
	wsLayout := FlattenDiffRows(wsDiff, false, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil)
	for _, r := range wsLayout.Rows {
		if r.Kind == DiffRowGap && r.GapEdge == GapEdgeTop {
			t.Fatalf("expected top gap to be rejected under IgnoreWhitespace interior mismatch")
		}
	}
	wsFull := FlattenDiffRows(wsDiff, false, DiffFilters{}, DiffContextState{FullFile: true}, nil)
	if len(wsFull.Rows) == 0 || wsFull.Rows[0].Kind != DiffRowHunk {
		t.Fatalf("expected FullFile to retain DiffRowHunk when IgnoreWhitespace rejects preceding gap, rows=%+v", wsFull.Rows)
	}

	// FullFile retains DiffRowHunk when an immediately preceding hidden hunk creates a line discontinuity.
	hiddenAdj := &model.FileDiff{
		OldLines: oldLines,
		NewLines: newLines,
		Structure: &model.StructuralDiff{
			FormattingHunks: []int{0},
		},
		Hunks: []model.DiffHunk{
			{
				OldStart: 1, OldCount: 5, NewStart: 1, NewCount: 5,
				Lines: []model.DiffLine{{Kind: model.DiffContext, OldLine: 1, NewLine: 1, Text: oldLines[0]}},
			},
			diff.Hunks[0], // starts at line 6, directly adjacent to hidden hunk 0
		},
	}
	hiddenFull := FlattenDiffRows(hiddenAdj, false, DiffFilters{Formatting: true}, DiffContextState{FullFile: true}, nil)
	if len(hiddenFull.Rows) == 0 || hiddenFull.Rows[0].Kind != DiffRowHunk {
		t.Fatalf("expected FullFile to retain DiffRowHunk after adjacent hidden hunk, rows=%+v", hiddenFull.Rows)
	}
}

func TestFlattenDiffRowsOverviewCapAndMaxChars(t *testing.T) {
	lines := make([]model.DiffLine, 2000)
	for i := range lines {
		kind := model.DiffContext
		if i == 0 {
			kind = model.DiffAddition
		} else if i == 1999 {
			kind = model.DiffDeletion
		}
		lines[i] = model.DiffLine{Kind: kind, Text: "héllo"}
	}
	diff := &model.FileDiff{
		Hunks: []model.DiffHunk{{OldStart: 1, OldCount: 2000, NewStart: 1, NewCount: 2000, Lines: lines}},
	}
	layout := FlattenDiffRows(diff, false, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil)
	if len(layout.Overview) != 1024 {
		t.Fatalf("len(Overview) = %d, want 1024", len(layout.Overview))
	}
	if layout.Overview[0]&MarkAddition == 0 {
		t.Fatalf("first overview bucket missing MarkAddition")
	}
	if layout.Overview[1023]&MarkDeletion == 0 {
		t.Fatalf("last overview bucket missing MarkDeletion")
	}
	if layout.MaxChars != 5 {
		t.Fatalf("MaxChars = %d, want 5 (rune count of héllo)", layout.MaxChars)
	}
}

func TestFlattenDiffRowsMaxCharsSplitTabsAndWide(t *testing.T) {
	diff := &model.FileDiff{
		OldLines: []string{"\t\t\t\tx", "ab\tc", "ok"}, // 4 tabs (16) + 1 = 17
		NewLines: []string{"\t\t\t\tx", "中文12", "ok"},
		Hunks: []model.DiffHunk{{
			OldStart: 2, OldCount: 2, NewStart: 2, NewCount: 2,
			Lines: []model.DiffLine{
				{Kind: model.DiffDeletion, OldLine: 2, Text: "ab\tc"},         // 2 + 2 + 1 = 5
				{Kind: model.DiffAddition, NewLine: 2, Text: "中文12"},          // 4 + 2 = 6
				{Kind: model.DiffContext, OldLine: 3, NewLine: 3, Text: "ok"}, // 2
			},
		}},
	}
	if got := FlattenDiffRows(diff, false, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil).MaxChars; got != 6 {
		t.Fatalf("unified MaxChars = %d, want 6", got)
	}
	if got := FlattenDiffRows(diff, true, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil).MaxChars; got != 6 {
		t.Fatalf("split MaxChars = %d, want 6", got)
	}
	if got := FlattenDiffRows(diff, true, DiffFilters{}, DiffContextState{FullFile: true}, nil).MaxChars; got != 17 {
		t.Fatalf("split full-file context MaxChars = %d, want 17", got)
	}
	diff.Hunks[0].Lines = append(diff.Hunks[0].Lines, model.DiffLine{Kind: model.DiffAddition, NewLine: 4, Text: "\t\t\tx"}) // 12 + 1 = 13 (len=4 < cur=6)
	if got := FlattenDiffRows(diff, true, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil).MaxChars; got != 13 {
		t.Fatalf("split tabbed MaxChars = %d, want 13", got)
	}
	if got := DiffDisplayCols("中\t"); got != 4 {
		t.Fatalf("DiffDisplayCols(中\\t) = %d, want 4", got)
	}
	if got := DiffDisplayCols("a\rb"); got != 2 {
		t.Fatalf("DiffDisplayCols(a\\rb) = %d, want 2", got)
	}
}

func TestDiffLowerCacheAndMatching(t *testing.T) {
	if BuildDiffLowerCache(nil) != nil {
		t.Fatalf("BuildDiffLowerCache(nil) should be nil")
	}
	var nilCache *DiffLowerCache
	if nilCache.LowerForLine(0) != "" || DiffRowMatchesLower(nil, DiffRow{Kind: DiffRowUnified}, "a") {
		t.Fatalf("nil cache should safely return empty/false")
	}

	diff := &model.FileDiff{
		NewLines: []string{"First Context Line", "Second Line"},
		Hunks: []model.DiffHunk{
			{Lines: []model.DiffLine{
				{Kind: model.DiffDeletion, Text: "OldValue"},
				{Kind: model.DiffAddition, Text: "NewValue"},
			}},
		},
	}
	cache := BuildDiffLowerCache(diff)

	if !DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowUnified, Hunk: 0, Left: 0}, "oldval") {
		t.Errorf("unified row should match")
	}
	if DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowUnified, Hunk: 0, Left: 0}, "newval") {
		t.Errorf("unified row should not match different line")
	}
	if !DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowSplit, Hunk: 0, Left: 0, Right: 1}, "newval") {
		t.Errorf("split row should match right side")
	}
	if !DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowContext, Right: 1}, "context") {
		t.Errorf("context row should match lazily lowercased NewLines")
	}
	if cache.LowerForLine(-1) != "" || cache.LowerForLine(99) != "" {
		t.Errorf("out-of-bounds LowerForLine should return empty string")
	}
	if DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowHunk}, "old") || DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowGap}, "old") {
		t.Errorf("hunk/gap rows should not match")
	}
}

func TestDiffRowMatchesLowerEdgeCasesAndUnicode(t *testing.T) {
	diff := &model.FileDiff{
		NewLines: []string{
			"Привет Мир",   // Cyrillic
			"Αλφα Βήτα",    // Greek
			"Café Résumé",  // Accented Latin
			"Kelvin KSign", // U+212A lowercases to ASCII 'k'
			"Plain ASCII Line_42",
		},
		Hunks: []model.DiffHunk{
			{Lines: []model.DiffLine{
				{Kind: model.DiffAddition, Text: "Привет Мир"},
				{Kind: model.DiffAddition, Text: "Αλφα Βήτα"},
				{Kind: model.DiffAddition, Text: "Café Résumé"},
				{Kind: model.DiffAddition, Text: "Kelvin KSign"},
				{Kind: model.DiffAddition, Text: "Plain ASCII Line_42"},
				{Kind: model.DiffAddition, Text: "A"},
			}},
		},
	}
	cache := BuildDiffLowerCache(diff)

	// Empty query matches valid rows (matching strings.Contains(s, "") == true),
	// but never matches hunk/gap or out-of-bounds rows.
	if !DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowUnified, Hunk: 0, Left: 0}, "") {
		t.Error("empty query should match valid unified row")
	}
	if !DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowSplit, Hunk: 0, Left: -1, Right: 0}, "") {
		t.Error("empty query should match valid split row")
	}
	if DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowSplit, Hunk: 0, Left: -1, Right: -1}, "") {
		t.Error("empty query should not match split row with both indices invalid")
	}
	if !DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowContext, Right: 1}, "") {
		t.Error("empty query should match valid context row")
	}
	if DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowHunk}, "") || DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowGap}, "") {
		t.Error("empty query should not match hunk/gap rows")
	}

	// Unicode case folding on both hunk and context rows.
	cases := []struct {
		idx   int
		query string
		want  bool
	}{
		{0, "привет", true},
		{0, "мир", true},
		{0, "другой", false},
		{1, "αλφα", true},
		{1, "βήτα", true},
		{2, "café", true},
		{2, "résumé", true},
		{3, "ksign", true}, // U+212A Kelvin sign folds to 'k'
		{4, "ascii line_42", true},
		{4, "_42", true},
		{4, "ASCII", false}, // lowerQuery with uppercase never matches strings.ToLower(s)
		{4, "plain ascii line_42", true},
		{4, "plain ascii line_42!", false},
	}
	for _, tc := range cases {
		uRow := DiffRow{Kind: DiffRowUnified, Hunk: 0, Left: tc.idx}
		if got := DiffRowMatchesLower(cache, uRow, tc.query); got != tc.want {
			t.Errorf("unified[%d] query=%q: got %v, want %v", tc.idx, tc.query, got, tc.want)
		}
		cRow := DiffRow{Kind: DiffRowContext, Right: tc.idx + 1}
		if got := DiffRowMatchesLower(cache, cRow, tc.query); got != tc.want {
			t.Errorf("context[%d] query=%q: got %v, want %v", tc.idx, tc.query, got, tc.want)
		}
	}

	// Single-char ASCII match and LowerForLine direct API.
	if !DiffRowMatchesLower(cache, DiffRow{Kind: DiffRowUnified, Hunk: 0, Left: 5}, "a") {
		t.Error("single-char ASCII match failed")
	}
	if got := cache.LowerForLine(0); got != "привет мир" {
		t.Errorf("LowerForLine(0) = %q, want %q", got, "привет мир")
	}
	if got := cache.LowerForLine(4); got != "plain ascii line_42" {
		t.Errorf("LowerForLine(4) = %q, want %q", got, "plain ascii line_42")
	}
}

func TestFlattenDiffRowsManyMovesPrefixSumPath(t *testing.T) {
	lines := make([]string, 30)
	hunkLines := make([]model.DiffLine, 30)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%02d", i+1)
		hunkLines[i] = model.DiffLine{Kind: model.DiffAddition, NewLine: i + 1, Text: lines[i]}
	}
	// >8 moves exercises the prefix-sum path, including invalid/out-of-range moves.
	moves := make([]model.MovedBlock, 0, 12)
	for i := 0; i < 10; i++ {
		ln := i*2 + 1
		moves = append(moves, model.MovedBlock{NewStart: ln, NewEnd: ln})
	}
	moves = append(moves,
		model.MovedBlock{NewStart: 0, NewEnd: 2},   // invalid start
		model.MovedBlock{NewStart: 25, NewEnd: 99}, // out-of-bounds end
	)
	diff := &model.FileDiff{
		OldLines: lines,
		NewLines: lines,
		Hunks:    []model.DiffHunk{{OldStart: 1, OldCount: 30, NewStart: 1, NewCount: 30, Lines: hunkLines}},
		Structure: &model.StructuralDiff{
			Moves: moves,
		},
	}
	layout := FlattenDiffRows(diff, false, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil)
	for i := 0; i < 30; i++ {
		row := layout.Rows[i+1] // row 0 is DiffRowHunk
		ln := i + 1
		wantMove := ln <= 19 && ln%2 == 1
		gotMove := row.Marks&MarkMove != 0
		if gotMove != wantMove {
			t.Errorf("line %d MarkMove = %v, want %v", ln, gotMove, wantMove)
		}
	}
}

func benchmarkLargeFileDiff() *model.FileDiff {
	const totalLines = 20000
	const hunkInterval = 200
	oldLines := make([]string, totalLines)
	newLines := make([]string, totalLines)
	for i := range totalLines {
		line := fmt.Sprintf("func GeneratedHandler_%05d(ctx context.Context) error { return processItem(%d) }", i+1, i+1)
		oldLines[i] = line
		newLines[i] = line
	}

	hunks := make([]model.DiffHunk, 0, totalLines/hunkInterval)
	for start := 100; start+10 < totalLines; start += hunkInterval {
		lines := make([]model.DiffLine, 0, 14)
		for c := range 3 {
			ln := start - 3 + c
			lines = append(lines, model.DiffLine{Kind: model.DiffContext, OldLine: ln, NewLine: ln, Text: oldLines[ln-1]})
		}
		for d := range 4 {
			ln := start + d
			oldLines[ln-1] = fmt.Sprintf("const OldValue_%05d = \"Legacy_%05d\"", ln, ln)
			lines = append(lines, model.DiffLine{Kind: model.DiffDeletion, OldLine: ln, Text: oldLines[ln-1]})
		}
		for a := range 4 {
			ln := start + a
			newLines[ln-1] = fmt.Sprintf("const NewValue_%05d = \"Needle_%05d\"", ln, ln)
			lines = append(lines, model.DiffLine{Kind: model.DiffAddition, NewLine: ln, Text: newLines[ln-1]})
		}
		for c := range 3 {
			ln := start + 4 + c
			lines = append(lines, model.DiffLine{Kind: model.DiffContext, OldLine: ln, NewLine: ln, Text: oldLines[ln-1]})
		}
		hunks = append(hunks, model.DiffHunk{
			Header:   fmt.Sprintf("@@ -%d,10 +%d,10 @@", start-3, start-3),
			OldStart: start - 3, OldCount: 10,
			NewStart: start - 3, NewCount: 10,
			Lines: lines,
		})
	}

	return &model.FileDiff{
		Path:     "internal/generated/large.go",
		Status:   "M",
		OldLines: oldLines,
		NewLines: newLines,
		Hunks:    hunks,
		Structure: &model.StructuralDiff{
			Moves: []model.MovedBlock{
				{OldStart: 100, OldEnd: 103, NewStart: 500, NewEnd: 503},
				{OldStart: 2100, OldEnd: 2103, NewStart: 4100, NewEnd: 4103},
				{OldStart: 8100, OldEnd: 8103, NewStart: 12100, NewEnd: 12103},
				{OldStart: 16100, OldEnd: 16103, NewStart: 18100, NewEnd: 18103},
			},
		},
	}
}

func BenchmarkBuildDiffLowerCache(b *testing.B) {
	diff := benchmarkLargeFileDiff()
	b.ReportAllocs()
	b.ResetTimer()
	var sink *DiffLowerCache
	for range b.N {
		sink = BuildDiffLowerCache(diff)
	}
	_ = sink
}

func BenchmarkDiffRowMatchesLower(b *testing.B) {
	diff := benchmarkLargeFileDiff()
	defaultLayout := FlattenDiffRows(diff, false, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil)
	fullLayout := FlattenDiffRows(diff, false, DiffFilters{}, DiffContextState{FullFile: true}, nil)

	b.Run("DefaultHunks", func(b *testing.B) {
		cache := BuildDiffLowerCache(diff)
		b.ReportAllocs()
		b.ResetTimer()
		var hits int
		for range b.N {
			hits = 0
			for _, r := range defaultLayout.Rows {
				if DiffRowMatchesLower(cache, r, "needle_1010") {
					hits++
				}
			}
		}
		_ = hits
	})

	b.Run("FullFileColdCache", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var hits int
		for range b.N {
			cache := BuildDiffLowerCache(diff)
			hits = 0
			for _, r := range fullLayout.Rows {
				if DiffRowMatchesLower(cache, r, "generatedhandler_19500") {
					hits++
				}
			}
		}
		_ = hits
	})

	b.Run("FullFileWarmCache", func(b *testing.B) {
		cache := BuildDiffLowerCache(diff)
		for _, r := range fullLayout.Rows {
			DiffRowMatchesLower(cache, r, "generatedhandler_19500")
		}
		b.ReportAllocs()
		b.ResetTimer()
		var hits int
		for range b.N {
			hits = 0
			for _, r := range fullLayout.Rows {
				if DiffRowMatchesLower(cache, r, "generatedhandler_19500") {
					hits++
				}
			}
		}
		_ = hits
	})
}

func BenchmarkFlattenDiffRows(b *testing.B) {
	diff := benchmarkLargeFileDiff()

	b.Run("Unified", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var sink *DiffRowLayout
		for range b.N {
			sink = FlattenDiffRows(diff, false, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil)
		}
		_ = sink
	})

	b.Run("SideBySide", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var sink *DiffRowLayout
		for range b.N {
			sink = FlattenDiffRows(diff, true, DiffFilters{}, DiffContextState{Lines: DefaultDiffContext}, nil)
		}
		_ = sink
	})

	b.Run("FullFile", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var sink *DiffRowLayout
		for range b.N {
			sink = FlattenDiffRows(diff, false, DiffFilters{}, DiffContextState{FullFile: true}, nil)
		}
		_ = sink
	})
}
