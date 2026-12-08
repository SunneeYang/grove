//go:build grammar_subset && gotreesitter_no_copyleft

package highlight

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/bash"
	"github.com/odvcencio/gotreesitter/grammars/c"
	"github.com/odvcencio/gotreesitter/grammars/c_sharp"
	"github.com/odvcencio/gotreesitter/grammars/cpp"
	"github.com/odvcencio/gotreesitter/grammars/css"
	"github.com/odvcencio/gotreesitter/grammars/go"
	"github.com/odvcencio/gotreesitter/grammars/html"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/json"
	"github.com/odvcencio/gotreesitter/grammars/lua"
	"github.com/odvcencio/gotreesitter/grammars/proto"
	"github.com/odvcencio/gotreesitter/grammars/python"
	"github.com/odvcencio/gotreesitter/grammars/rust"
	"github.com/odvcencio/gotreesitter/grammars/sql"
	"github.com/odvcencio/gotreesitter/grammars/toml"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
	"github.com/odvcencio/gotreesitter/grammars/yaml"
	"grove/internal/core/model"
)

// The standalone packages below are MIT-licensed at the pinned upstream commits.
var treeLanguages = map[string]func() *gotreesitter.Language{
	".sh":    bash.Language,
	".bash":  bash.Language,
	".c":     c.Language,
	".h":     c.Language,
	".cs":    c_sharp.Language,
	".cc":    cpp.Language,
	".cpp":   cpp.Language,
	".cxx":   cpp.Language,
	".hpp":   cpp.Language,
	".hh":    cpp.Language,
	".hxx":   cpp.Language,
	".css":   css.Language,
	".go":    golang.Language,
	".html":  html.Language,
	".htm":   html.Language,
	".js":    javascript.Language,
	".jsx":   javascript.Language,
	".json":  json.Language,
	".lua":   lua.Language,
	".proto": proto.Language,
	".py":    python.Language,
	".rs":    rust.Language,
	".sql":   sql.Language,
	".toml":  toml.Language,
	".tsx":   tsx.Language,
	".ts":    typescript.Language,
	".mts":   typescript.Language,
	".cts":   typescript.Language,
	".yaml":  yaml.Language,
	".yml":   yaml.Language,
}

func highlightTreeDocument(ctx context.Context, filename string, source []byte, text string) [][]model.HighlightToken {
	grammar := treeLanguages[strings.ToLower(filepath.Ext(filename))]
	if grammar == nil || !utf8.ValidString(text) {
		return nil
	}
	return highlightTree(ctx, grammar(), source, text)
}

func highlightTree(ctx context.Context, lang *gotreesitter.Language, source []byte, text string) [][]model.HighlightToken {
	if ctx.Err() != nil {
		return nil
	}
	parser := gotreesitter.NewParser(lang)
	var cancelled uint32
	if ctx.Done() != nil {
		parser.SetCancellationFlag(&cancelled)
		stop := context.AfterFunc(ctx, func() { atomic.StoreUint32(&cancelled, 1) })
		defer stop()
	}
	parser.SetMemoryBudgetBytes(64 << 20)
	// Use a deterministic budget for small files so first-use grammar setup
	// and race instrumentation cannot consume the entire parse allowance.
	if len(source) <= 8192 {
		parser.SetParseWorkLimits(gotreesitter.ParseWorkLimits{IterationLimit: max(20_000, len(source)*64)})
	} else {
		parser.SetTimeoutMicros(250_000)
	}
	tree, err := parser.Parse(source)
	if tree == nil {
		return nil
	}
	defer tree.Release()
	if err != nil || ctx.Err() != nil || tree.ParseStoppedEarly() {
		return nil
	}
	rows := make([][]model.HighlightToken, 1, strings.Count(text, "\n")+1)
	offset := 0
	emit := func(start, end int, kind string) {
		for part := range strings.SplitAfterSeq(text[start:end], "\n") {
			if part == "" {
				continue
			}
			trimmed := strings.TrimSuffix(part, "\n")
			if trimmed != "" {
				i := len(rows) - 1
				rows[i] = append(rows[i], model.HighlightToken{Text: trimmed, Type: kind})
			}
			if trimmed != part {
				rows = append(rows, nil)
			}
		}
	}
	var visit func(*gotreesitter.Node, string, int)
	visit = func(node *gotreesitter.Node, field string, depth int) {
		if node == nil || depth > 256 || ctx.Err() != nil {
			return
		}
		start, end := int(node.StartByte()), int(node.EndByte())
		if start < offset || end > len(text) || end <= start ||
			!utf8.RuneStart(text[start]) || (end < len(text) && !utf8.RuneStart(text[end])) {
			return
		}
		kind := treeCategory(node, lang, field)
		if kind != "" || node.ChildCount() == 0 {
			emit(offset, start, "plain")
			if kind == "" {
				kind = "plain"
			}
			emit(start, end, kind)
			offset = end
			return
		}
		for i := range node.ChildCount() {
			visit(node.Child(i), node.FieldNameForChild(i, lang), depth+1)
		}
	}
	visit(tree.RootNode(), "", 0)
	if ctx.Err() != nil {
		return nil
	}
	emit(offset, len(text), "plain")
	return rows
}

func treeCategory(node *gotreesitter.Node, lang *gotreesitter.Language, field string) string {
	kind := node.Type(lang)
	switch {
	case strings.Contains(kind, "comment"):
		return "comment"
	case kind == "string", kind == "raw_string", kind == "raw_string_literal", kind == "interpreted_string_literal",
		kind == "string_literal", kind == "character_literal", kind == "char_literal",
		kind == "template_string", kind == "string_content", kind == "quoted_string",
		kind == "single_quote_scalar", kind == "double_quote_scalar", kind == "block_scalar", kind == "attribute_value":
		return "string"
	case kind == "type_identifier", kind == "primitive_type", kind == "predefined_type", kind == "builtin_type":
		return "type"
	case kind == "attribute_name", kind == "tag_name", kind == "property_identifier", kind == "decorator":
		return "attribute"
	case kind == "number", kind == "integer", kind == "float", kind == "int_literal", kind == "integer_literal",
		kind == "float_literal", kind == "real_literal", kind == "integer_scalar", kind == "float_scalar":
		return "number"
	case kind == "true", kind == "false", kind == "boolean_scalar", kind == "null", kind == "nil", kind == "null_scalar":
		return "keyword"
	case (field == "function" || field == "method") && kind == "identifier":
		return "function"
	case field == "name" && kind == "identifier":
		if parent := node.Parent(); parent != nil {
			switch parent.Type(lang) {
			case "function_declaration", "function_definition", "method_declaration", "method_definition":
				return "function"
			}
		}
	case field == "operator":
		return "operator"
	case !node.IsNamed():
		if strings.IndexFunc(kind, unicode.IsLetter) == 0 {
			return "keyword"
		}
		if strings.Contains("(){}[]:;,.<>", kind) {
			return "punctuation"
		}
		return "operator"
	}
	return ""
}
