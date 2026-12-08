//go:build grammar_subset && gotreesitter_no_copyleft

package diff

import (
	"context"
	"slices"
	"strings"
	"testing"

	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

func TestV23StructuralClassification(t *testing.T) {
	for _, test := range []struct {
		name, file, old, next, reason string
		fmtOnly, commentsOnly         bool
	}{
		{"format", "test.go", "package p\nfunc run() { println(1) }\n", "package p\nfunc run() {  println( 1 ) }\n", "", true, false},
		{"comment", "test.go", "package p\n// original\nfunc run() {}\n", "package p\n// revised\nfunc run() {}\n", "", false, true},
		{"directive", "test.go", "//go:build linux\n\npackage p\n", "//go:build darwin\n\npackage p\n", "", false, false},
		{"string", "test.go", "package p\nvar s = \x60abc  def\x60\n", "package p\nvar s = \x60abc def\x60\n", "", false, false},
		{"ASI", "test.js", "function f() { return x }\n", "function f() { return\nx }\n", "", false, false},
		{"python-indentation", "test.py", "def run():\n    return 1\n", "def run():\n  return 1\n", "", false, false},
		{"python-comment-indentation", "test.py", "def run():\n    # note\n    return 1\n", "def run():\n  # note\n    return 1\n", "", false, true},
		{"yaml-indentation", "test.yaml", "a:\n  b: 1\n", "a:\n    b: 1\n", "", false, false},
		{"invalid", "test.go", "package p\nfunc f() {\n", "package p\nfunc f() { \n", "invalid-syntax", false, false},
		{"unsupported", "readme.txt", "hello\n", "hello \n", "unsupported-language", false, false},
		{"over-lines", "test.go", "package p\n" + strings.Repeat("\n", 10000) + "var x=1", "package p\n", "budget", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			old, next := []byte(test.old), []byte(test.next)
			d := &model.FileDiff{Path: test.file, OldLines: sourceLines(old), NewLines: sourceLines(next)}
			d.Hunks = []model.DiffHunk{{OldStart: 1, OldCount: len(d.OldLines), NewStart: 1, NewCount: len(d.NewLines)}}
			got := analyzeStructure(t.Context(), d, old, next)
			if got.Reason != test.reason || got.FormattingOnly != test.fmtOnly || got.CommentOnly != test.commentsOnly ||
				(len(got.FormattingHunks) == 1) != test.fmtOnly || (len(got.CommentHunks) == 1) != test.commentsOnly {
				t.Fatalf("structure = %+v", got)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := analyzeStructure(ctx, &model.FileDiff{Path: "test.go"}, nil, nil); got.Reason != "budget" {
		t.Fatalf("cancelled structure = %+v", got)
	}
}

func TestV23MovedBlocksThroughGitDiff(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	old := "package p\n\ntype Recv struct{}\n\nfunc (r *Recv) M() int {\n\treturn 10\n}\n\nfunc B() int {\n\treturn 3\n}\n"
	writeFile(t, repo, "test.go", old)
	git("add", "test.go")
	git("commit", "-m", "original")
	next := "package p\n\ntype Recv struct{}\n\nfunc B() int {\n\treturn 3\n}\n\nfunc (r *Recv) M() int {\n\treturn 20\n}\n"
	writeFile(t, repo, "test.go", next)
	d, err := svc.GetFileDiff(t.Context(), repo, "test.go", DiffOptions{Highlight: true, ContextLines: 1})
	if err != nil || d.Structure == nil || d.Structure.Mode != "structural" || len(d.Structure.Moves) != 2 {
		t.Fatalf("structural diff=%+v, err=%v", d.Structure, err)
	}
	pure, edited := d.Structure.Moves[0], d.Structure.Moves[1]
	if pure.Name != "B" || pure.Modified || edited.Name != "Recv.M" || !edited.Modified || edited.OldStart != 5 || edited.NewStart != 9 ||
		!slices.ContainsFunc(edited.HunkLines, func(line model.DiffLine) bool {
			return line.OldLine == 6 && slices.ContainsFunc(line.Tokens, func(token model.HighlightToken) bool { return token.Text == "10" && token.Changed })
		}) || !slices.ContainsFunc(d.Hunks, func(h model.DiffHunk) bool { return h.Scope != "" }) {
		t.Fatalf("moved blocks=%+v, hunks=%+v", d.Structure.Moves, d.Hunks)
	}

	shift := []byte("package p\n\n// Added above\n" + strings.TrimPrefix(old, "package p\n"))
	if got := analyzeStructure(t.Context(), &model.FileDiff{Path: "test.go"}, []byte(old), shift); len(got.Moves) != 0 || !got.CommentOnly {
		t.Fatalf("line shift = %+v", got)
	}
}

func TestV23YAMLSemantics(t *testing.T) {
	old := []byte("text: >-\n  hello\n  world\nserver:\n  timeout: 10\nitems:\n  - name: 'old'\n")
	formatted := []byte("items: [{name: \"old\"}]\nserver: {timeout: 10}\ntext: 'hello world'\n")
	same := compareData(t.Context(), "yaml", old, formatted, true, true, 512<<10)
	if same.Error != "" || !same.FormattingOnly {
		t.Fatalf("YAML formatting diff = %+v", same)
	}
	next := []byte(strings.ReplaceAll(string(formatted), "\"old\"", "\"n\\u00e9w\""))
	got := compareData(t.Context(), "yaml", old, next, true, true, 512<<10)
	if got.Error != "" || len(got.Entries) != 1 || got.Entries[0].Path != "items[0].name" ||
		got.Entries[0].OldLine != 7 || got.Entries[0].NewLine != 1 || got.Entries[0].NewValue != "\"néw\"" {
		t.Fatalf("YAML semantic diff = %+v", got)
	}
	for _, invalid := range []string{"a: [", "a: 1\na: 2\n", "a: !custom hello\n", "---\nnull\n---\nitem\n"} {
		if got := compareData(t.Context(), "yaml", old, []byte(invalid), true, true, 512<<10); got.Error == "" {
			t.Errorf("unsupported or invalid YAML %q yielded %+v", invalid, got)
		}
	}
}

func TestV23NamedScopesAndOverloads(t *testing.T) {
	hl := highlight.NewDefault()
	for _, test := range []struct {
		path, source, kind, name string
	}{
		{"test.ts", "export class Foo { bar() {} }", "method", "Foo.bar"},
		{"test.tsx", "export function render() { return <main /> }", "function", "render"},
		{"test.js", "class Foo { bar() {} }", "method", "Foo.bar"},
		{"test.cs", "namespace N { public class Foo { public void Bar() {} } }", "method", "N.Foo.Bar"},
		{"test.py", "class Foo:\n    def bar(self):\n        pass\n", "method", "Foo.bar"},
		{"test.rs", "struct Foo; impl Foo { fn bar(&self) {} }", "method", "Foo.bar"},
		{"test.lua", "function Foo:bar() end", "method", "Foo.bar"},
		{"test.c", "static void bar(void) {}", "function", "bar"},
		{"test.cpp", "class Foo { void bar() {} };", "method", "Foo.bar"},
	} {
		t.Run(test.path, func(t *testing.T) {
			src := []byte(test.source)
			// The GUI highlights the document before its bounded structural pass.
			hl.HighlightDocumentContext(t.Context(), test.path, src)
			got := analyzeStructure(t.Context(), &model.FileDiff{Path: test.path}, src, src)
			start := 1
			if test.path == "test.py" {
				start = 2
			}
			if got.Mode != "structural" || !slices.ContainsFunc(got.Scopes, func(scope model.StructuralScope) bool {
				return scope.Kind == test.kind && scope.Name == test.name && scope.OldStart == start && scope.NewStart == start
			}) {
				t.Fatalf("wanted %s %s: %+v", test.kind, test.name, got)
			}
		})
	}
	old := []byte("class C {\n void Run(int a) {}\n void Run(string b) {}\n}\n")
	next := []byte("class C {\n void Run(string b) {}\n void Run(int a) {}\n}\n")
	diff := &model.FileDiff{Path: "C.cs", OldLines: sourceLines(old), NewLines: sourceLines(next)}
	if got := analyzeStructure(t.Context(), diff, old, next); got.Mode != "structural" || len(got.Moves) != 0 {
		t.Fatalf("overloaded methods were paired: %+v", got)
	}
}
