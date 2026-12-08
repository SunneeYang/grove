//go:build grammar_subset && gotreesitter_no_copyleft

package highlight

import (
	"context"
	"strconv"
	"strings"

	ts "github.com/odvcencio/gotreesitter"
)

func TOMLLines(ctx context.Context, src []byte, limit int) map[string]int {
	text := string(src)
	positions := make(map[string]int)
	_, reason := withSyntaxTree(ctx, "data.toml", src, limit, func(ctx context.Context, root *ts.Node, lang *ts.Language) string {
		var keys func(*ts.Node) []string
		keys = func(node *ts.Node) []string {
			switch node.Type(lang) {
			case "dotted_key":
				var parts []string
				for i := range node.NamedChildCount() {
					parts = append(parts, keys(node.NamedChild(i))...)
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
		var visit func(*ts.Node, string)
		visit = func(node *ts.Node, path string) {
			if ctx.Err() != nil {
				return
			}
			line, _ := syntaxLines(node)
			switch kind := node.Type(lang); kind {
			case "pair", "table", "table_array_element":
				if node.NamedChildCount() == 0 {
					return
				}
				parts := keys(node.NamedChild(0))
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
				for i := 1; i < node.NamedChildCount(); i++ {
					visit(node.NamedChild(i), path)
				}
			case "array":
				index := 0
				for i := range node.NamedChildCount() {
					item := node.NamedChild(i)
					if item.Type(lang) == "comment" {
						continue
					}
					p := path + "\x00" + strconv.Itoa(index)
					positions[p], _ = syntaxLines(item)
					visit(item, p)
					index++
				}
			case "document", "inline_table":
				for i := range node.NamedChildCount() {
					visit(node.NamedChild(i), path)
				}
			}
		}
		visit(root, "")
		return ""
	})
	if reason != "" || ctx.Err() != nil {
		return nil
	}
	return positions
}
