package highlight

import (
	"strings"
	"testing"

	"grove/internal/core/model"
)

func TestHighlightLines(t *testing.T) {
	hl := NewDefault()
	for _, tc := range []struct {
		name  string
		lines []string
		kind  string
	}{
		{"file.go", []string{"/* comment", "continued */", "package main\r"}, "Comment"},
		{"file.json", []string{"{", "  \"value\": 1", "}"}, "LiteralNumber"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tokens := hl.HighlightLines(tc.name, tc.lines)
			if len(tokens) != len(tc.lines) {
				t.Fatalf("got %d token lines, want %d", len(tokens), len(tc.lines))
			}
			found := false
			for i, row := range tokens {
				if joined(row) != tc.lines[i] {
					t.Fatalf("line %d = %q, want %q", i, joined(row), tc.lines[i])
				}
				for _, tok := range row {
					found = found || strings.HasPrefix(tok.Type, tc.kind) && strings.HasPrefix(tok.ColorHex, "#")
				}
			}
			if !found {
				t.Fatalf("missing styled %s: %#v", tc.kind, tokens)
			}
		})
	}
	for _, filename := range []string{"file.no-such-extension", ""} {
		for range 2 {
			tokens := hl.HighlightLine(filename, "  unclassified ")
			if len(tokens) != 1 || tokens[0].Text != "  unclassified " || tokens[0].Type != "Text" {
				t.Fatalf("plain tokens for %q: %#v", filename, tokens)
			}
		}
	}
	light := hl.HighlightLine("a.go", "package p")[0]
	dark := NewWithTheme(true).HighlightLine("a.go", "package p")[0]
	if light.ColorHex == dark.ColorHex {
		t.Fatalf("theme colors match: %#v / %#v", light, dark)
	}
}

func TestHighlightDiff(t *testing.T) {
	file := model.FileDiff{Path: "file.go", Hunks: []model.DiffHunk{
		{Lines: []model.DiffLine{
			{Kind: model.DiffContext, Text: "package p"},
			{Kind: model.DiffDeletion, Text: "/* old"},
			{Kind: model.DiffAddition, Text: "/* new"},
			{Kind: model.DiffDeletion, Text: "- comment */"},
			{Kind: model.DiffAddition, Text: "+ comment */"},
			{Kind: model.DiffMeta, Text: "\\ No newline at end of file"},
		}},
	}}
	New("monokai").HighlightDiff(&file)
	for i, line := range file.Hunks[0].Lines {
		if line.Kind == model.DiffMeta {
			if len(line.Tokens) != 0 {
				t.Fatalf("metadata was highlighted: %#v", line)
			}
			continue
		}
		if len(line.Tokens) == 0 || joined(line.Tokens) != line.Text {
			t.Fatalf("line %d lost content: %#v", i, line)
		}
		if i > 0 && !strings.HasPrefix(line.Tokens[0].Type, "Comment") {
			t.Fatalf("line %d lost multiline state: %#v", i, line)
		}
	}
}

func joined(tokens []model.HighlightToken) string {
	var text strings.Builder
	for _, token := range tokens {
		text.WriteString(token.Text)
	}
	return text.String()
}
