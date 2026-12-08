//go:build grammar_subset && gotreesitter_no_copyleft

package highlight

import (
	"strings"
	"testing"
)

func TestTreeSitterDocuments(t *testing.T) {
	hl := NewDefault()
	for _, tc := range []struct{ filename, source, category string }{
		{"file.go", "package p\r\n/* start\r\n\t中文🙂\r\nend */\r\n", "comment"},
		{"file.ts", "const x: string = \"hi\";\n", "keyword"},
		{"file.tsx", "export const Foo = () => <div title=\"ok\">Hi</div>;\n", "attribute"},
		{"file.cs", "class Item { string Name = \"中文\"; }\n", "string"},
		{"file.lua", "local x = 2\n-- comment\n", "comment"},
		{"file.json", "{\"name\": 12}\n", "number"},
		{"file.yaml", "name: 12\n# comment\n", "comment"},
		{"file.prefab", "name: 12\n# comment\n", "Comment"},
		{"file.vue", "<div>Hi</div>\n", "NameTag"},
		{"file.mjs", "const x = 1;\n", "Keyword"},
		{".env", "# comment\nNAME=value\n", "Comment"},
	} {
		t.Run(tc.filename, func(t *testing.T) {
			lines := strings.Split(tc.source, "\n")
			tokens := hl.HighlightDocument(tc.filename, []byte(tc.source))
			if len(tokens) != len(lines) {
				t.Fatalf("line count = %d, want %d", len(tokens), len(lines))
			}
			found := false
			for i, row := range tokens {
				if got := joined(row); got != lines[i] {
					t.Fatalf("line %d = %q, want %q", i, got, lines[i])
				}
				for _, tok := range row {
					found = found || strings.HasPrefix(tok.Type, tc.category)
				}
			}
			if !found {
				t.Fatalf("missing %q in %+v", tc.category, tokens)
			}
		})
	}
}
