//go:build grammar_subset && gotreesitter_no_copyleft

package highlight

import (
	"bytes"
	"context"
	"path/filepath"
	"strconv"
	"strings"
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
	if syntaxLineCount(src) > maxSyntaxLines {
		return "", "budget"
	}
	if !utf8.Valid(src) || bytes.IndexByte(src, 0) >= 0 {
		return "", "invalid-syntax"
	}
	lang := grammar()
	if ctx.Err() != nil {
		return lang.Name, "budget"
	}
	tree, err := parseTree(ctx, lang, src, true)
	if tree != nil {
		defer tree.Release()
	}
	if reason := validateParsedTree(ctx, src, tree, err); reason != "" {
		return lang.Name, reason
	}
	reason := visit(ctx, tree.RootNode(), lang)
	if ctx.Err() != nil {
		return lang.Name, "budget"
	}
	return lang.Name, reason
}

func extractSyntaxDocument(ctx context.Context, root *ts.Node, lang *ts.Language, text string) (SyntaxDocument, string) {
	doc := SyntaxDocument{
		Language: lang.Name,
		Tokens:   make([]SyntaxToken, 0, max(16, len(text)/8)),
	}
	sensitive := lang.Name == "python" || lang.Name == "yaml"
	var lines []string
	if sensitive {
		lines = strings.Split(text, "\n")
	}
	kindCache := make(map[[2]string]string, 128)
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
	var visit func(*ts.Node, string, int) string
	visit = func(node *ts.Node, parent string, depth int) string {
		if depth > maxSyntaxDepth || ctx.Err() != nil {
			return "budget"
		}
		kind := node.Type(lang)
		if node.IsMissing() || kind == "ERROR" {
			return "invalid-syntax"
		}
		isComment, isString := isCommentOrString(kind)
		childCount := node.ChildCount()
		if !isComment && !isString && childCount > 0 {
			for i := range childCount {
				if reason := visit(node.Child(i), kind, depth+1); reason != "" {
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
		comment := isComment && !directiveComment(text[start:end])
		if sensitive && first > lastIndentLine {
			line := lines[first-1]
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			doc.Tokens = append(doc.Tokens, SyntaxToken{Kind: "indent", Text: indent, Start: first, End: first, ByteStart: uint32(start), ByteEnd: uint32(start + 1), Comment: comment})
			lastIndentLine = last
		}
		// Parent kind distinguishes line-sensitive parses such as JS return followed by ASI.
		key := [2]string{parent, kind}
		tokenKind, ok := kindCache[key]
		if !ok {
			tokenKind = parent + "/" + kind
			kindCache[key] = tokenKind
		}
		doc.Tokens = append(doc.Tokens, SyntaxToken{Kind: tokenKind, Text: text[start:end], Start: first, End: last,
			ByteStart: uint32(start), ByteEnd: uint32(end), Comment: comment})
		return ""
	}
	if reason := visit(root, "", 0); reason != "" {
		return SyntaxDocument{Language: lang.Name}, reason
	}
	appendTrivia(len(text))
	switch lang.Name {
	case "json", "yaml", "toml":
		// Data formats define no named scopes in syntaxScope.
		if ctx.Err() != nil {
			return SyntaxDocument{Language: lang.Name}, "budget"
		}
		return doc, ""
	}
	var scopes func(*ts.Node, *ts.Node, string, string)
	scopes = func(node, declaration *ts.Node, owner, wrapper string) {
		if ctx.Err() != nil {
			return
		}
		kind := node.Type(lang)
		label, name, receiver := syntaxScope(node, kind, lang, text)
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
		return SyntaxDocument{Language: lang.Name}, "budget"
	}
	return doc, ""
}

func AnalyzeSyntax(ctx context.Context, filename string, src []byte) (SyntaxDocument, string) {
	var doc SyntaxDocument
	lang, reason := withSyntaxTree(ctx, filename, src, MaxStructureBytes, func(ctx context.Context, root *ts.Node, lang *ts.Language) string {
		var r string
		doc, r = extractSyntaxDocument(ctx, root, lang, string(src))
		return r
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

func syntaxScope(node *ts.Node, nodeKind string, lang *ts.Language, text string) (kind, name, receiver string) {
	var nameNode *ts.Node
	switch nodeKind {
	case "function_declaration", "function_definition", "function_item", "function_signature_item", "generator_function_declaration":
		kind = "function"
		nameNode = node.ChildByFieldName("name", lang)
		if nameNode == nil {
			for declarator := node.ChildByFieldName("declarator", lang); declarator != nil; declarator = declarator.ChildByFieldName("declarator", lang) {
				switch declarator.Type(lang) {
				case "identifier", "field_identifier", "qualified_identifier", "operator_name", "destructor_name":
					nameNode = declarator
				}
			}
		}
	case "method_definition", "method_declaration", "constructor_declaration", "method_signature", "abstract_method_signature":
		kind = "method"
		nameNode = node.ChildByFieldName("name", lang)
		if recv := node.ChildByFieldName("receiver", lang); recv != nil && recv.NamedChildCount() == 1 {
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
		nameNode = node.ChildByFieldName("name", lang)
	case "struct_item", "struct_declaration", "struct_specifier":
		kind = "struct"
		nameNode = node.ChildByFieldName("name", lang)
	case "interface_declaration", "trait_item":
		kind = "interface"
		nameNode = node.ChildByFieldName("name", lang)
	case "type_spec", "type_alias", "type_alias_declaration", "type_item", "type_definition":
		kind = "type"
		nameNode = node.ChildByFieldName("name", lang)
		if typ := node.ChildByFieldName("type", lang); typ != nil {
			switch typ.Type(lang) {
			case "struct_type":
				kind = "struct"
			case "interface_type":
				kind = "interface"
			}
		}
		if nameNode == nil {
			nameNode = node.ChildByFieldName("declarator", lang)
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
