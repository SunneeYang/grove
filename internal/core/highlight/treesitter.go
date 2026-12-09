//go:build grammar_subset && gotreesitter_no_copyleft

package highlight

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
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

var parserPools sync.Map // map[*gotreesitter.Language]*sync.Pool

func acquireParser(lang *gotreesitter.Language) *gotreesitter.Parser {
	poolAny, ok := parserPools.Load(lang)
	if !ok {
		newPool := &sync.Pool{New: func() any { return gotreesitter.NewParser(lang) }}
		poolAny, _ = parserPools.LoadOrStore(lang, newPool)
	}
	return poolAny.(*sync.Pool).Get().(*gotreesitter.Parser)
}

func releaseParser(lang *gotreesitter.Language, p *gotreesitter.Parser) {
	p.SetCancellationFlag(nil)
	p.SetTimeoutMicros(0)
	p.SetParseWorkLimits(gotreesitter.ParseWorkLimits{})
	if poolAny, ok := parserPools.Load(lang); ok {
		poolAny.(*sync.Pool).Put(p)
	}
}

func parseTree(ctx context.Context, lang *gotreesitter.Language, source []byte, deterministicSmall bool) (*gotreesitter.Tree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parser := acquireParser(lang)
	defer releaseParser(lang, parser)

	parser.SetMemoryBudgetBytes(64 << 20)
	if deterministicSmall && len(source) <= 8192 {
		// Use a deterministic budget for small files so first-use grammar setup
		// and race instrumentation cannot consume the entire parse allowance.
		parser.SetTimeoutMicros(0)
		parser.SetParseWorkLimits(gotreesitter.ParseWorkLimits{IterationLimit: max(20_000, len(source)*64)})
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		parser.SetParseWorkLimits(gotreesitter.ParseWorkLimits{})
		parser.SetTimeoutMicros(250_000)
	}
	var cancelled uint32
	if ctx.Done() != nil {
		parser.SetCancellationFlag(&cancelled)
		stop := context.AfterFunc(ctx, func() { atomic.StoreUint32(&cancelled, 1) })
		defer stop()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return parser.Parse(source)
}

func validateParsedTree(ctx context.Context, src []byte, tree *gotreesitter.Tree, err error) string {
	if ctx.Err() != nil {
		return "budget"
	}
	if bytes.IndexByte(src, 0) >= 0 {
		return "invalid-syntax"
	}
	if err != nil || tree == nil {
		return "invalid-syntax"
	}
	if tree.RetryStopReason() != gotreesitter.ParseStopNone {
		return "budget"
	}
	if tree.ParseStoppedEarly() {
		switch tree.ParseStopReason() {
		case gotreesitter.ParseStopNoStacksAlive, gotreesitter.ParseStopTokenSourceEOF, gotreesitter.ParseStopAcceptedPrefix:
			return "invalid-syntax"
		default:
			return "budget"
		}
	}
	root := tree.RootNode()
	if root == nil || root.HasErrorOrMissing() {
		return "invalid-syntax"
	}
	return ""
}

func syntaxLineCount(src []byte) int {
	n := bytes.Count(src, []byte{'\n'})
	if len(src) > 0 && src[len(src)-1] != '\n' {
		n++
	}
	return n
}

func highlightTreeDocument(ctx context.Context, filename string, source []byte, text string) ([][]model.HighlightToken, bool) {
	grammar := treeLanguages[strings.ToLower(filepath.Ext(filename))]
	if grammar == nil || !utf8.ValidString(text) {
		return nil, false
	}
	if ctx.Err() != nil {
		return nil, true
	}
	lang := grammar()
	tree, err := parseTree(ctx, lang, source, true)
	if tree == nil {
		return nil, true
	}
	defer tree.Release()
	if err != nil || ctx.Err() != nil || tree.ParseStoppedEarly() {
		return nil, true
	}
	return extractHighlightTokens(ctx, tree.RootNode(), lang, text), true
}

func analyzeTreeDocument(ctx context.Context, filename string, src []byte, text string, opts DocumentAnalysisOptions) (DocumentAnalysis, bool) {
	var res DocumentAnalysis
	grammar := treeLanguages[strings.ToLower(filepath.Ext(filename))]
	if grammar == nil {
		if opts.NeedStructure {
			res.StructureReason = "unsupported-language"
		}
		if opts.NeedYAML {
			res.YAMLErr = errors.New("unsupported language")
		}
		return res, false
	}
	if ctx.Err() != nil {
		res.TokensHandled = opts.NeedHighlight
		if opts.NeedStructure {
			res.StructureReason = "budget"
		}
		if opts.NeedYAML {
			res.YAMLErr = errors.New("budget")
		}
		return res, true
	}
	if !utf8.Valid(src) {
		if opts.NeedStructure {
			res.StructureReason = "invalid-syntax"
		}
		if opts.NeedYAML {
			res.YAMLErr = errors.New("invalid syntax")
		}
		return res, false
	}
	lang := grammar()
	res.Structure.Language = lang.Name
	lineCount := syntaxLineCount(src)
	structOK := opts.NeedStructure && len(src) <= MaxStructureBytes && lineCount <= maxSyntaxLines
	yamlOK := opts.NeedYAML && len(src) <= opts.DataLimit && lineCount <= maxSyntaxLines
	tomlOK := opts.NeedTOML && len(src) <= opts.DataLimit && lineCount <= maxSyntaxLines
	if !opts.NeedHighlight && !structOK && !yamlOK && !tomlOK {
		if opts.NeedStructure {
			res.StructureReason = "budget"
		}
		if opts.NeedYAML {
			res.YAMLErr = errors.New("budget")
		}
		return res, true
	}
	tree, err := parseTree(ctx, lang, src, true)
	if tree != nil {
		defer tree.Release()
	}
	if opts.NeedHighlight {
		res.TokensHandled = true
		if err == nil && ctx.Err() == nil && tree != nil && !tree.ParseStoppedEarly() {
			res.Tokens = extractHighlightTokens(ctx, tree.RootNode(), lang, text)
		}
	}
	treeReason := ""
	if structOK || yamlOK || tomlOK {
		treeReason = validateParsedTree(ctx, src, tree, err)
	}
	if opts.NeedStructure {
		switch {
		case !structOK:
			res.StructureReason = "budget"
		case treeReason != "":
			res.StructureReason = treeReason
		default:
			res.Structure, res.StructureReason = extractSyntaxDocument(ctx, tree.RootNode(), lang, text)
		}
	}
	if opts.NeedYAML {
		switch {
		case !yamlOK:
			res.YAMLErr = errors.New("budget")
		case treeReason != "":
			res.YAMLErr = errors.New(strings.ReplaceAll(treeReason, "-", " "))
		default:
			res.YAML, res.YAMLErr = extractYAML(ctx, tree.RootNode(), lang, text)
		}
	}
	if opts.NeedTOML && tomlOK && treeReason == "" {
		res.TOMLLines = extractTOMLLines(ctx, tree.RootNode(), lang, text)
	}
	return res, true
}

func extractHighlightTokens(ctx context.Context, root *gotreesitter.Node, lang *gotreesitter.Language, text string) [][]model.HighlightToken {
	if root == nil || ctx.Err() != nil {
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
	var visit func(node, parent *gotreesitter.Node, childIndex int, parentKind string, depth int)
	visit = func(node, parent *gotreesitter.Node, childIndex int, parentKind string, depth int) {
		if node == nil || depth > 256 || ctx.Err() != nil {
			return
		}
		start, end := int(node.StartByte()), int(node.EndByte())
		if start < offset || end > len(text) || end <= start ||
			!utf8.RuneStart(text[start]) || (end < len(text) && !utf8.RuneStart(text[end])) {
			return
		}
		nodeKind := node.Type(lang)
		cat := treeCategory(node, nodeKind, lang, parent, childIndex, parentKind)
		childCount := node.ChildCount()
		if cat != "" || childCount == 0 {
			emit(offset, start, "plain")
			if cat == "" {
				cat = "plain"
			}
			emit(start, end, cat)
			offset = end
			return
		}
		for i := range childCount {
			visit(node.Child(i), node, i, nodeKind, depth+1)
		}
	}
	visit(root, nil, 0, "", 0)
	if ctx.Err() != nil {
		return nil
	}
	emit(offset, len(text), "plain")
	return rows
}

func isCommentOrString(kind string) (isComment, isString bool) {
	if strings.Contains(kind, "comment") {
		return true, false
	}
	switch kind {
	case "string", "raw_string", "raw_string_literal", "interpreted_string_literal",
		"string_literal", "character_literal", "char_literal",
		"template_string", "string_content", "quoted_string",
		"single_quote_scalar", "double_quote_scalar", "block_scalar", "attribute_value":
		return false, true
	}
	return false, false
}

func treeCategory(node *gotreesitter.Node, kind string, lang *gotreesitter.Language, parent *gotreesitter.Node, childIndex int, parentKind string) string {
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
	case kind == "identifier":
		if parent != nil {
			switch parent.FieldNameForChild(childIndex, lang) {
			case "function", "method":
				return "function"
			case "name":
				switch parentKind {
				case "function_declaration", "function_definition", "method_declaration", "method_definition":
					return "function"
				}
			case "operator":
				return "operator"
			}
		}
		return ""
	case !node.IsNamed():
		isLetter := strings.IndexFunc(kind, unicode.IsLetter) == 0
		isPunct := !isLetter && strings.Contains("(){}[]:;,.<>", kind)
		if !isLetter && !isPunct {
			return "operator"
		}
		if parent != nil && (isLetter || kind == "<" || kind == ">") {
			if parent.FieldNameForChild(childIndex, lang) == "operator" {
				return "operator"
			}
		}
		if isLetter {
			return "keyword"
		}
		return "punctuation"
	case parent != nil && node.ChildCount() == 0:
		if parent.FieldNameForChild(childIndex, lang) == "operator" {
			return "operator"
		}
	}
	return ""
}
