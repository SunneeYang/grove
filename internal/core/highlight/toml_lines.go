//go:build grammar_subset && gotreesitter_no_copyleft

package highlight

import (
	"context"
	"strconv"
	"strings"

	ts "github.com/odvcencio/gotreesitter"
)

func TOMLLines(ctx context.Context, src []byte, limit int) map[string]int {
	var positions map[string]int
	_, reason := withSyntaxTree(ctx, "data.toml", src, limit, func(ctx context.Context, root *ts.Node, lang *ts.Language) string {
		positions = extractTOMLLines(ctx, root, lang, string(src))
		if positions == nil {
			return "budget"
		}
		return ""
	})
	if reason != "" || ctx.Err() != nil {
		return nil
	}
	return positions
}

func extractTOMLLines(ctx context.Context, root *ts.Node, lang *ts.Language, text string) map[string]int {
	positions := make(map[string]int)
	var keys func(*ts.Node) []string
	keys = func(node *ts.Node) []string {
		switch node.Type(lang) {
		case "dotted_key":
			var parts []string
			for _, child := range node.Children() {
				if child.IsNamed() {
					parts = append(parts, keys(child)...)
				}
			}
			return parts
		case "bare_key":
			return []string{nodeText(node, text)}
		case "quoted_key":
			raw := nodeText(node, text)
			if strings.HasPrefix(raw, "'") {
				return []string{raw[1 : len(raw)-1]}
			}
			if decoded, err := strconv.Unquote(raw); err == nil {
				return []string{decoded}
			}
		}
		return nil
	}
	arrays := map[string]int{}
	aborted := false
	var visit func(*ts.Node, string, int)
	visit = func(node *ts.Node, path string, depth int) {
		if aborted || depth > maxSyntaxDepth || ctx.Err() != nil {
			aborted = true
			return
		}
		kind := node.Type(lang)
		if node.IsMissing() || kind == "ERROR" {
			aborted = true
			return
		}
		line, _ := syntaxLines(node)
		switch kind {
		case "pair", "table", "table_array_element":
			children := node.Children()
			var keyNode *ts.Node
			keyIdx := -1
			for i, child := range children {
				if child.IsNamed() {
					keyNode = child
					keyIdx = i
					break
				}
			}
			if keyNode == nil {
				return
			}
			parts := keys(keyNode)
			if len(parts) == 0 {
				return
			}
			for i, part := range parts {
				path += "\x00" + part
				switch n := arrays[path]; {
				case i+1 == len(parts) && kind == "table_array_element":
					arrays[path] = n + 1
					path += "\x00" + strconv.Itoa(n)
				case n > 0 && kind != "pair":
					path += "\x00" + strconv.Itoa(n-1)
				}
				if _, ok := positions[path]; !ok || i+1 == len(parts) {
					positions[path] = line
				}
			}
			for i := keyIdx + 1; i < len(children); i++ {
				if children[i].IsNamed() {
					visit(children[i], path, depth+1)
				}
			}
		case "array":
			index := 0
			for _, item := range node.Children() {
				if !item.IsNamed() || item.Type(lang) == "comment" {
					continue
				}
				p := path + "\x00" + strconv.Itoa(index)
				positions[p], _ = syntaxLines(item)
				visit(item, p, depth+1)
				index++
			}
		case "document", "inline_table":
			for _, child := range node.Children() {
				if child.IsNamed() {
					visit(child, path, depth+1)
				}
			}
		}
	}
	visit(root, "", 0)
	if aborted || ctx.Err() != nil {
		return nil
	}
	return positions
}
