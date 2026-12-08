//go:build grammar_subset && gotreesitter_no_copyleft

package highlight

import (
	"bytes"
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	ts "github.com/odvcencio/gotreesitter"
)

func withSyntaxTree(ctx context.Context, filename string, src []byte, limit int, visit func(context.Context, *ts.Node, *ts.Language) string) (string, string) {
	grammar := treeLanguages[strings.ToLower(filepath.Ext(filename))]
	if grammar == nil {
		return "", "unsupported-language"
	}
	if ctx.Err() != nil || len(src) > limit {
		return "", "budget"
	}
	lineCount := bytes.Count(src, []byte{'\n'})
	if len(src) > 0 && src[len(src)-1] != '\n' {
		lineCount++
	}
	if lineCount > maxSyntaxLines {
		return "", "budget"
	}
	if !utf8.Valid(src) || bytes.IndexByte(src, 0) >= 0 {
		return "", "invalid-syntax"
	}
	lang := grammar()
	if ctx.Err() != nil {
		return lang.Name, "budget"
	}
	// The grammar's shared tables are initialized by NewParser before parsing starts.
	parser := ts.NewParser(lang)
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	if ctx.Err() != nil {
		return lang.Name, "budget"
	}
	var cancelled uint32
	parser.SetCancellationFlag(&cancelled)
	stop := context.AfterFunc(ctx, func() { atomic.StoreUint32(&cancelled, 1) })
	defer stop()
	parser.SetMemoryBudgetBytes(64 << 20)
	parser.SetTimeoutMicros(250_000)
	tree, err := parser.Parse(src)
	if tree != nil {
		defer tree.Release()
	}
	if ctx.Err() != nil {
		return lang.Name, "budget"
	}
	if err != nil || tree == nil {
		return lang.Name, "invalid-syntax"
	}
	if tree.RetryStopReason() != ts.ParseStopNone {
		return lang.Name, "budget"
	}
	if tree.ParseStoppedEarly() {
		switch tree.ParseStopReason() {
		case ts.ParseStopNoStacksAlive, ts.ParseStopTokenSourceEOF, ts.ParseStopAcceptedPrefix:
			return lang.Name, "invalid-syntax"
		default:
			return lang.Name, "budget"
		}
	}
	root := tree.RootNode()
	if root == nil || root.HasErrorOrMissing() {
		return lang.Name, "invalid-syntax"
	}
	var validate func(*ts.Node, int) string
	validate = func(node *ts.Node, depth int) string {
		if depth > maxSyntaxDepth || ctx.Err() != nil {
			return "budget"
		}
		if node.IsMissing() || node.Type(lang) == "ERROR" {
			return "invalid-syntax"
		}
		for i := range node.ChildCount() {
			if reason := validate(node.Child(i), depth+1); reason != "" {
				return reason
			}
		}
		return ""
	}
	if reason := validate(root, 0); reason != "" {
		return lang.Name, reason
	}
	reason := visit(ctx, root, lang)
	if ctx.Err() != nil {
		return lang.Name, "budget"
	}
	return lang.Name, reason
}

func AnalyzeSyntax(ctx context.Context, filename string, src []byte) (SyntaxDocument, string) {
	var doc SyntaxDocument
	lang, reason := withSyntaxTree(ctx, filename, src, MaxStructureBytes, func(ctx context.Context, root *ts.Node, lang *ts.Language) string {
		text := string(src)
		sensitive := lang.Name == "python" || lang.Name == "yaml"
		var lines []string
		if sensitive {
			lines = strings.Split(text, "\n")
		}
		lastIndentLine := 0
		previous, previousLine := 0, 1
		appendTrivia := func(end int) {
			trivia := text[previous:end]
			if strings.TrimSpace(trivia) == "" {
				return
			}
			doc.Tokens = append(doc.Tokens, SyntaxToken{Kind: "unparsed", Text: trivia,
				Start: previousLine, End: previousLine + strings.Count(trivia, "\n"),
				ByteStart: uint32(previous), ByteEnd: uint32(end)})
		}
		var visit func(*ts.Node, string) string
		visit = func(node *ts.Node, parent string) string {
			if ctx.Err() != nil {
				return "budget"
			}
			kind := node.Type(lang)
			category := treeCategory(node, lang, "")
			if category != "comment" && category != "string" && node.ChildCount() > 0 {
				for i := range node.ChildCount() {
					if reason := visit(node.Child(i), kind); reason != "" {
						return reason
					}
				}
				return ""
			}
			start, end := int(node.StartByte()), int(node.EndByte())
			if start == end {
				return ""
			}
			if start < previous || end > len(text) {
				return "invalid-syntax"
			}
			appendTrivia(start)
			previous, previousLine = end, int(node.EndPoint().Row)+1
			first, last := syntaxLines(node)
			comment := category == "comment" && !directiveComment(text[start:end])
			if sensitive && first > lastIndentLine {
				line := lines[first-1]
				indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
				doc.Tokens = append(doc.Tokens, SyntaxToken{Kind: "indent", Text: indent, Start: first, End: first, ByteStart: uint32(start), ByteEnd: uint32(start + 1), Comment: comment})
				lastIndentLine = last
			}
			// Parent kind distinguishes line-sensitive parses such as JS return followed by ASI.
			doc.Tokens = append(doc.Tokens, SyntaxToken{Kind: parent + "/" + kind, Text: text[start:end], Start: first, End: last,
				ByteStart: uint32(start), ByteEnd: uint32(end), Comment: comment})
			return ""
		}
		if reason := visit(root, ""); reason != "" {
			return reason
		}
		appendTrivia(len(text))
		var scopes func(*ts.Node, *ts.Node, string, string)
		scopes = func(node, declaration *ts.Node, owner, wrapper string) {
			if ctx.Err() != nil {
				return
			}
			kind := node.Type(lang)
			label, name, receiver := syntaxScope(node, lang, text)
			if name != "" {
				parent := owner
				if receiver != "" {
					owner = receiver
				}
				if label == "function" && owner != "" && wrapper != "namespace" {
					label = "method"
				}
				if owner != "" {
					name = owner + "." + name
				}
				if declaration == nil {
					declaration = node
				}
				start, end := syntaxLines(declaration)
				doc.Scopes = append(doc.Scopes, NamedScope{Kind: label, Name: name, Parent: parent, Start: start, End: end,
					ByteStart: declaration.StartByte(), ByteEnd: declaration.EndByte()})
				declaration = nil
				switch label {
				case "class", "struct", "interface":
					owner = name
					wrapper = ""
				default:
					return
				}
			} else {
				switch kind {
				case "export_statement", "decorated_definition":
					declaration = node
				case "impl_item", "namespace_definition", "namespace_declaration":
					if kind == "impl_item" {
						owner = nodeText(node.ChildByFieldName("type", lang), text)
					} else {
						owner = nodeText(node.ChildByFieldName("name", lang), text)
						wrapper = "namespace"
					}
					if owner == "" {
						return
					}
				case "source_file", "program", "module", "chunk", "translation_unit", "compilation_unit",
					"type_declaration", "declaration",
					"class_body", "interface_body", "declaration_list", "field_declaration_list", "block":
				default:
					return
				}
			}
			if body := node.ChildByFieldName("body", lang); body != nil && (name != "" || kind == "impl_item" || kind == "namespace_definition" || kind == "namespace_declaration") {
				scopes(body, nil, owner, wrapper)
				return
			}
			for i := range node.ChildCount() {
				scopes(node.Child(i), declaration, owner, wrapper)
			}
		}
		scopes(root, nil, "", "")
		if ctx.Err() != nil {
			return "budget"
		}
		return ""
	})
	if reason != "" {
		return SyntaxDocument{Language: lang}, reason
	}
	doc.Language = lang
	return doc, ""
}

func syntaxLines(node *ts.Node) (int, int) {
	start, end := node.StartPoint(), node.EndPoint()
	last := int(end.Row) + 1
	if end.Column == 0 && end.Row > start.Row {
		last--
	}
	return int(start.Row) + 1, last
}

func directiveComment(text string) bool {
	for _, prefix := range []string{"//go:", "//line ", "// +build", "/*line ", "//@", "// @", "//#", "// #", "#!", "# type:"} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return strings.HasPrefix(text, "#") && strings.Contains(text, "coding")
}

func nodeText(node *ts.Node, text string) string {
	if node == nil {
		return ""
	}
	return text[node.StartByte():node.EndByte()]
}

func syntaxScope(node *ts.Node, lang *ts.Language, text string) (kind, name, receiver string) {
	field := func(name string) *ts.Node { return node.ChildByFieldName(name, lang) }
	nameNode := field("name")
	switch node.Type(lang) {
	case "function_declaration", "function_definition", "function_item", "function_signature_item", "generator_function_declaration":
		kind = "function"
		if nameNode == nil {
			for declarator := field("declarator"); declarator != nil; declarator = declarator.ChildByFieldName("declarator", lang) {
				switch declarator.Type(lang) {
				case "identifier", "field_identifier", "qualified_identifier", "operator_name", "destructor_name":
					nameNode = declarator
				}
			}
		}
	case "method_definition", "method_declaration", "constructor_declaration", "method_signature", "abstract_method_signature":
		kind = "method"
		if recv := field("receiver"); recv != nil && recv.NamedChildCount() == 1 {
			typ := recv.NamedChild(0).ChildByFieldName("type", lang)
			for typ != nil {
				switch typ.Type(lang) {
				case "type_identifier":
					receiver = nodeText(typ, text)
					typ = nil
				case "generic_type":
					typ = typ.ChildByFieldName("type", lang)
				case "pointer_type":
					typ = typ.NamedChild(0)
				default:
					typ = nil
				}
			}
			if receiver == "" {
				return "", "", ""
			}
		}
	case "class", "class_declaration", "class_definition", "class_specifier", "record_declaration", "abstract_class_declaration":
		kind = "class"
	case "struct_item", "struct_declaration", "struct_specifier":
		kind = "struct"
	case "interface_declaration", "trait_item":
		kind = "interface"
	case "type_spec", "type_alias", "type_alias_declaration", "type_item", "type_definition":
		kind = "type"
		if typ := field("type"); typ != nil {
			switch typ.Type(lang) {
			case "struct_type":
				kind = "struct"
			case "interface_type":
				kind = "interface"
			}
		}
		if nameNode == nil {
			nameNode = field("declarator")
		}
	default:
		return "", "", ""
	}
	name = nodeText(nameNode, text)
	if kind == "function" && strings.Contains(name, "::") && nameNode.Type(lang) == "qualified_identifier" {
		name = strings.ReplaceAll(name, "::", ".")
		kind = "method"
	}
	if lang.Name == "lua" {
		if left, right, ok := strings.Cut(name, ":"); ok {
			kind, receiver, name = "method", left, right
		}
	}
	if nameNode != nil && (nameNode.Type(lang) == "computed_property_name" || strings.ContainsAny(name, "\r\n")) {
		name = ""
	}
	if unquoted, err := strconv.Unquote(name); err == nil && strings.HasPrefix(name, "\"") {
		name = unquoted
	}
	return kind, name, receiver
}
