package diff

import (
	"bytes"
	"cmp"
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

func analyzeStructure(ctx context.Context, result *model.FileDiff, old, next []byte) *model.StructuralDiff {
	oldPath := result.OldPath
	if oldPath == "" {
		oldPath = result.Path
	}
	a, oldReason := highlight.AnalyzeSyntax(ctx, oldPath, old)
	if oldReason != "" {
		return &model.StructuralDiff{Mode: "text", Language: a.Language, Reason: oldReason}
	}
	b, newReason := highlight.AnalyzeSyntax(ctx, result.Path, next)
	return analyzeStructureDocs(ctx, result, old, next, a, oldReason, b, newReason)
}

func analyzeStructureDocs(ctx context.Context, result *model.FileDiff, old, next []byte, a highlight.SyntaxDocument, oldReason string, b highlight.SyntaxDocument, newReason string) *model.StructuralDiff {
	out, labels := analyzeStructureDocsWithLabels(ctx, result, old, next, a, oldReason, b, newReason)
	for i, label := range labels {
		result.Hunks[i].Scope = label
	}
	return out
}

func analyzeStructureDocsWithLabels(ctx context.Context, result *model.FileDiff, old, next []byte, a highlight.SyntaxDocument, oldReason string, b highlight.SyntaxDocument, newReason string) (*model.StructuralDiff, []string) {
	out := &model.StructuralDiff{Mode: "text", Language: a.Language}
	if oldReason != "" {
		out.Reason = oldReason
		return out, nil
	}
	if newReason != "" || a.Language != b.Language {
		out.Reason = newReason
		if newReason == "" {
			out.Reason = "unsupported-language"
		}
		return out, nil
	}
	out, labels := compareSyntax(ctx, result, a, b)
	if bytes.Equal(old, next) {
		out.FormattingOnly = false
	}
	return out, labels
}

type indexedScope struct {
	start, end int
	maxEnd     int
	order      int
	kind, name string
}

type scopeIndex struct {
	oldEntries []indexedScope
	newEntries []indexedScope
}

func buildScopeIndex(scopes []model.StructuralScope) scopeIndex {
	var idx scopeIndex
	idx.oldEntries = make([]indexedScope, 0, len(scopes))
	idx.newEntries = make([]indexedScope, 0, len(scopes))
	for i, s := range scopes {
		if s.OldStart > 0 {
			idx.oldEntries = append(idx.oldEntries, indexedScope{
				start: s.OldStart, end: s.OldEnd, order: i, kind: s.Kind, name: s.Name,
			})
		}
		if s.NewStart > 0 {
			idx.newEntries = append(idx.newEntries, indexedScope{
				start: s.NewStart, end: s.NewEnd, order: i, kind: s.Kind, name: s.Name,
			})
		}
	}
	prepare := func(entries []indexedScope) {
		slices.SortFunc(entries, func(a, b indexedScope) int {
			if c := cmp.Compare(a.start, b.start); c != 0 {
				return c
			}
			return cmp.Compare(a.order, b.order)
		})
		running := 0
		for i := range entries {
			if entries[i].end > running {
				running = entries[i].end
			}
			entries[i].maxEnd = running
		}
	}
	prepare(idx.oldEntries)
	prepare(idx.newEntries)
	return idx
}

func (idx *scopeIndex) enclosing(line int, old bool) string {
	entries := idx.newEntries
	if old {
		entries = idx.oldEntries
	}
	hi := sort.Search(len(entries), func(i int) bool { return entries[i].start > line })
	bestSpan, bestOrder := int(^uint(0)>>1), -1
	bestIdx := -1
	for i := hi - 1; i >= 0; i-- {
		if entries[i].maxEnd < line {
			break
		}
		e := entries[i]
		if e.end >= line {
			span := e.end - e.start
			if span < bestSpan || (span == bestSpan && e.order > bestOrder) {
				bestSpan, bestOrder, bestIdx = span, e.order, i
			}
		}
	}
	if bestIdx < 0 {
		return ""
	}
	s := entries[bestIdx]
	kind := s.kind
	if kind == "function" {
		kind = "func"
	}
	return kind + " " + s.name
}

func compareSyntax(ctx context.Context, result *model.FileDiff, old, next highlight.SyntaxDocument) (*model.StructuralDiff, []string) {
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	out := &model.StructuralDiff{Mode: "structural", Language: next.Language}
	out.FormattingOnly = equalSyntax(old.Tokens, next.Tokens, false)
	out.CommentOnly = !out.FormattingOnly && equalSyntax(old.Tokens, next.Tokens, true)
	for i := range result.Hunks {
		if ctx.Err() != nil {
			return &model.StructuralDiff{Mode: "text", Language: next.Language, Reason: "budget"}, nil
		}
		hunk := &result.Hunks[i]
		a := rangeTokens(old.Tokens, hunk.OldStart, hunk.OldStart+hunk.OldCount-1)
		b := rangeTokens(next.Tokens, hunk.NewStart, hunk.NewStart+hunk.NewCount-1)
		if equalSyntax(a, b, false) {
			out.FormattingHunks = append(out.FormattingHunks, i)
		} else if equalSyntax(a, b, true) {
			out.CommentHunks = append(out.CommentHunks, i)
		}
	}
	type scopeKey struct{ kind, name string }
	key := func(scope highlight.NamedScope) scopeKey { return scopeKey{scope.Kind, scope.Name} }
	index := func(scopes []highlight.NamedScope) map[scopeKey]int {
		result := make(map[scopeKey]int, len(scopes))
		for i, s := range scopes {
			if _, exists := result[key(s)]; exists {
				result[key(s)] = -1
			} else {
				result[key(s)] = i
			}
		}
		return result
	}
	a, b := index(old.Scopes), index(next.Scopes)
	type pair struct{ index, oldIndex int }
	groups := make(map[string][]pair)
	matched := make(map[int]bool, len(a))
	var scopePairs []pair
	for i, s := range next.Scopes {
		if k, ok := a[key(s)]; ok && k >= 0 && b[key(s)] == i {
			matched[k] = true
		}
	}
	for k, s := range old.Scopes {
		if !matched[k] {
			scopePairs = append(scopePairs, pair{index: -1, oldIndex: k})
			out.Scopes = append(out.Scopes, model.StructuralScope{Kind: s.Kind, Name: s.Name, OldStart: s.Start, OldEnd: s.End})
		}
	}
	for i, s := range next.Scopes {
		if ctx.Err() != nil {
			break
		}
		scope := model.StructuralScope{Kind: s.Kind, Name: s.Name, NewStart: s.Start, NewEnd: s.End}
		paired := pair{index: i, oldIndex: -1}
		if k, ok := a[key(s)]; ok && k >= 0 && b[key(s)] == i {
			prior := old.Scopes[k]
			scope.OldStart, scope.OldEnd = prior.Start, prior.End
			paired.oldIndex = k
			if prior.Parent == s.Parent {
				groups[s.Parent] = append(groups[s.Parent], pair{len(out.Scopes), k})
			}
		}
		scopePairs = append(scopePairs, paired)
		out.Scopes = append(out.Scopes, scope)
	}
	moved := make([]bool, len(out.Scopes))
	for _, group := range groups {
		maxOld, minOld := -1, len(old.Scopes)
		for _, p := range group {
			moved[p.index] = p.oldIndex < maxOld
			maxOld = max(maxOld, p.oldIndex)
		}
		for i := len(group) - 1; i >= 0; i-- {
			p := group[i]
			moved[p.index] = moved[p.index] || p.oldIndex > minOld
			minOld = min(minOld, p.oldIndex)
		}
	}
	for i, yes := range moved {
		if !yes || ctx.Err() != nil {
			continue
		}
		s := out.Scopes[i]
		if s.OldEnd > len(result.OldLines) || s.NewEnd > len(result.NewLines) {
			continue
		}
		p := scopePairs[i]
		modified := !equalSyntax(scopeTokens(old.Tokens, old.Scopes[p.oldIndex]), scopeTokens(next.Tokens, next.Scopes[p.index]), false)
		var lines []model.DiffLine
		if !modified {
			lines = unchangedMovedLines(result, s)
		} else {
			lines = movedLines(ctx, result, s)
		}
		out.Moves = append(out.Moves, model.MovedBlock{
			Kind: s.Kind, Name: s.Name, OldStart: s.OldStart, OldEnd: s.OldEnd,
			NewStart: s.NewStart, NewEnd: s.NewEnd, Modified: modified, HunkLines: lines,
		})
	}
	if ctx.Err() != nil {
		return &model.StructuralDiff{Mode: "text", Language: next.Language, Reason: "budget"}, nil
	}
	scopesIdx := buildScopeIndex(out.Scopes)
	labels := make([]string, len(result.Hunks))
	for i := range result.Hunks {
		if ctx.Err() != nil {
			return &model.StructuralDiff{Mode: "text", Language: next.Language, Reason: "budget"}, nil
		}
		h := &result.Hunks[i]
		line, useOld := h.NewStart, h.NewCount == 0
		// A deletion-only change may still have new-side context.
		for j := range h.Lines {
			kind := h.Lines[j].Kind
			if kind == model.DiffDeletion {
				useOld = true
			}
			if kind == model.DiffAddition {
				useOld = false
				break
			}
		}
		if useOld {
			line = h.OldStart
		}
		labels[i] = scopesIdx.enclosing(line, useOld)
		if labels[i] == "" {
			for j := range h.Lines {
				kind := h.Lines[j].Kind
				if useOld && kind == model.DiffDeletion {
					labels[i] = scopesIdx.enclosing(h.Lines[j].OldLine, true)
					break
				}
				if !useOld && kind == model.DiffAddition {
					labels[i] = scopesIdx.enclosing(h.Lines[j].NewLine, false)
					break
				}
			}
		}
	}
	return out, labels
}

func scopeTokens(tokens []highlight.SyntaxToken, scope highlight.NamedScope) []highlight.SyntaxToken {
	start := sort.Search(len(tokens), func(i int) bool { return tokens[i].ByteStart >= scope.ByteStart })
	end := sort.Search(len(tokens), func(i int) bool { return tokens[i].ByteStart >= scope.ByteEnd })
	return tokens[start:end]
}

func rangeTokens(tokens []highlight.SyntaxToken, from, to int) []highlight.SyntaxToken {
	if from <= 0 || to < from {
		return nil
	}
	start := sort.Search(len(tokens), func(i int) bool { return tokens[i].End >= from })
	end := sort.Search(len(tokens), func(i int) bool { return tokens[i].Start > to })
	return tokens[start:end]
}

func equalSyntax(a, b []highlight.SyntaxToken, ignoreComments bool) bool {
	if !ignoreComments {
		return slices.EqualFunc(a, b, func(l, r highlight.SyntaxToken) bool { return l.Kind == r.Kind && l.Text == r.Text })
	}
	for {
		for len(a) > 0 && a[0].Comment {
			a = a[1:]
		}
		for len(b) > 0 && b[0].Comment {
			b = b[1:]
		}
		if len(a) == 0 || len(b) == 0 {
			return len(a) == len(b)
		}
		if a[0].Kind != b[0].Kind || a[0].Text != b[0].Text {
			return false
		}
		a, b = a[1:], b[1:]
	}
}

func sourceLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	return sourceLinesText(string(data))
}

func sourceLinesText(text string) []string {
	if len(text) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

func unchangedMovedLines(diff *model.FileDiff, scope model.StructuralScope) []model.DiffLine {
	a := diff.OldLines[scope.OldStart-1 : scope.OldEnd]
	b := diff.NewLines[scope.NewStart-1 : scope.NewEnd]
	lines := make([]model.DiffLine, len(b))
	for k := range b {
		oldLine := 0
		if k < len(a) {
			oldLine = scope.OldStart + k
		}
		newLine := scope.NewStart + k
		var toks []model.HighlightToken
		if newLine <= len(diff.NewTokens) {
			toks = diff.NewTokens[newLine-1]
		} else if oldLine > 0 && oldLine <= len(diff.OldTokens) {
			toks = diff.OldTokens[oldLine-1]
		}
		lines[k] = model.DiffLine{
			Kind:    model.DiffContext,
			Text:    b[k],
			OldLine: oldLine,
			NewLine: newLine,
			Tokens:  toks,
		}
	}
	return lines
}

func movedLines(ctx context.Context, diff *model.FileDiff, scope model.StructuralScope) []model.DiffLine {
	a := diff.OldLines[scope.OldStart-1 : scope.OldEnd]
	b := diff.NewLines[scope.NewStart-1 : scope.NewEnd]
	var lines []model.DiffLine
	emit := func(kind model.DiffLineKind, i, j int) {
		line := model.DiffLine{Kind: kind}
		if i >= 0 {
			line.Text, line.OldLine = a[i], scope.OldStart+i
			if line.OldLine <= len(diff.OldTokens) {
				line.Tokens = diff.OldTokens[line.OldLine-1]
			}
		}
		if j >= 0 {
			line.Text, line.NewLine = b[j], scope.NewStart+j
			if line.NewLine <= len(diff.NewTokens) {
				line.Tokens = diff.NewTokens[line.NewLine-1]
			}
		}
		lines = append(lines, line)
	}
	i, j, na, nb := 0, 0, len(a), len(b)
	for i < na && j < nb && a[i] == b[j] {
		emit(model.DiffContext, i, j)
		i++
		j++
	}
	for na > i && nb > j && a[na-1] == b[nb-1] {
		na--
		nb--
	}
	width := nb - j + 1
	// shortcut: large changed middles use one replacement, refine when a bounded line aligner is available.
	if (na-i+1)*width <= 250_000 {
		matrix := make([]uint16, (na-i+1)*width)
		for ai := na - i - 1; ai >= 0; ai-- {
			if ctx.Err() != nil {
				return nil
			}
			aLine := a[i+ai]
			row := ai * width
			nextRow := row + width
			for bj := nb - j - 1; bj >= 0; bj-- {
				k := row + bj
				if aLine == b[j+bj] {
					matrix[k] = matrix[nextRow+bj+1] + 1
				} else {
					matrix[k] = max(matrix[k+1], matrix[nextRow+bj])
				}
			}
		}
		ai, bj := 0, 0
		for i+ai < na && j+bj < nb {
			k := ai*width + bj
			switch {
			case a[i+ai] == b[j+bj]:
				emit(model.DiffContext, i+ai, j+bj)
				ai++
				bj++
			case matrix[k+width] >= matrix[k+1]:
				emit(model.DiffDeletion, i+ai, -1)
				ai++
			default:
				emit(model.DiffAddition, -1, j+bj)
				bj++
			}
		}
		i, j = i+ai, j+bj
	}
	for ; i < na; i++ {
		emit(model.DiffDeletion, i, -1)
	}
	for ; j < nb; j++ {
		emit(model.DiffAddition, -1, j)
	}
	for na < len(a) {
		emit(model.DiffContext, na, nb)
		na++
		nb++
	}
	local := model.FileDiff{Hunks: []model.DiffHunk{{Lines: lines}}}
	computeWordDiff(ctx, &local)
	return lines
}
