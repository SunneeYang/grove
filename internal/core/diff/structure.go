package diff

import (
	"bytes"
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

func analyzeStructure(ctx context.Context, result *model.FileDiff, old, next []byte) *model.StructuralDiff {
	out := &model.StructuralDiff{Mode: "text"}
	oldPath := result.OldPath
	if oldPath == "" {
		oldPath = result.Path
	}
	a, reason := highlight.AnalyzeSyntax(ctx, oldPath, old)
	out.Language = a.Language
	if reason != "" {
		out.Reason = reason
		return out
	}
	b, reason := highlight.AnalyzeSyntax(ctx, result.Path, next)
	if reason != "" || a.Language != b.Language {
		out.Reason = reason
		if reason == "" {
			out.Reason = "unsupported-language"
		}
		return out
	}
	out = compareSyntax(ctx, result, a, b)
	if bytes.Equal(old, next) {
		out.FormattingOnly = false
	}
	return out
}

func compareSyntax(ctx context.Context, result *model.FileDiff, old, next highlight.SyntaxDocument) *model.StructuralDiff {
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	out := &model.StructuralDiff{Mode: "structural", Language: next.Language}
	out.FormattingOnly = equalSyntax(old.Tokens, next.Tokens, false)
	out.CommentOnly = !out.FormattingOnly && equalSyntax(old.Tokens, next.Tokens, true)
	for i, hunk := range result.Hunks {
		if ctx.Err() != nil {
			return &model.StructuralDiff{Mode: "text", Language: next.Language, Reason: "budget"}
		}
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
		lines := movedLines(ctx, result, s)
		out.Moves = append(out.Moves, model.MovedBlock{
			Kind: s.Kind, Name: s.Name, OldStart: s.OldStart, OldEnd: s.OldEnd,
			NewStart: s.NewStart, NewEnd: s.NewEnd, Modified: modified, HunkLines: lines,
		})
	}
	if ctx.Err() != nil {
		return &model.StructuralDiff{Mode: "text", Language: next.Language, Reason: "budget"}
	}
	labels := make([]string, len(result.Hunks))
	for i, h := range result.Hunks {
		if ctx.Err() != nil {
			return &model.StructuralDiff{Mode: "text", Language: next.Language, Reason: "budget"}
		}
		line, useOld := h.NewStart, h.NewCount == 0
		// A deletion-only change may still have new-side context.
		for _, l := range h.Lines {
			if l.Kind == model.DiffDeletion {
				useOld = true
			}
			if l.Kind == model.DiffAddition {
				useOld = false
				break
			}
		}
		if useOld {
			line = h.OldStart
		}
		labels[i] = enclosingScope(out.Scopes, line, useOld)
		if labels[i] == "" {
			for _, l := range h.Lines {
				if useOld && l.Kind == model.DiffDeletion {
					labels[i] = enclosingScope(out.Scopes, l.OldLine, true)
					break
				}
				if !useOld && l.Kind == model.DiffAddition {
					labels[i] = enclosingScope(out.Scopes, l.NewLine, false)
					break
				}
			}
		}
	}
	for i, label := range labels {
		result.Hunks[i].Scope = label
	}
	return out
}

func scopeTokens(tokens []highlight.SyntaxToken, scope highlight.NamedScope) []highlight.SyntaxToken {
	start := sort.Search(len(tokens), func(i int) bool { return tokens[i].ByteStart >= scope.ByteStart })
	end := sort.Search(len(tokens), func(i int) bool { return tokens[i].ByteStart >= scope.ByteEnd })
	return tokens[start:end]
}

func enclosingScope(scopes []model.StructuralScope, line int, old bool) string {
	span, label := int(^uint(0)>>1), ""
	for _, s := range scopes {
		a, b := s.NewStart, s.NewEnd
		if old {
			a, b = s.OldStart, s.OldEnd
		}
		if a > 0 && a <= line && line <= b && b-a <= span {
			kind := s.Kind
			if kind == "function" {
				kind = "func"
			}
			span, label = b-a, kind+" "+s.Name
		}
	}
	return label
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
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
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
		matrix := make([]int, (na-i+1)*width)
		for ai := na - i - 1; ai >= 0; ai-- {
			if ctx.Err() != nil {
				return nil
			}
			for bj := nb - j - 1; bj >= 0; bj-- {
				k := ai*width + bj
				matrix[k] = max(matrix[k+1], matrix[k+width])
				if a[i+ai] == b[j+bj] {
					matrix[k] = matrix[k+width+1] + 1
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
