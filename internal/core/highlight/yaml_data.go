//go:build grammar_subset && gotreesitter_no_copyleft

package highlight

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"

	ts "github.com/odvcencio/gotreesitter"
)

func ParseYAML(ctx context.Context, data []byte, limit int) (*DataNode, error) {
	var doc *DataNode
	var err error
	_, reason := withSyntaxTree(ctx, "data.yaml", data, limit, func(ctx context.Context, root *ts.Node, lang *ts.Language) string {
		src := strings.ReplaceAll(string(data), "\r\n", "\n")
		read := yamlReader{ctx: ctx, lang: lang, text: string(data), lines: strings.Split(src, "\n"), anchors: map[string]*DataNode{}}
		doc, err = read.node(root)
		return ""
	})
	if reason != "" {
		return nil, errors.New(strings.ReplaceAll(reason, "-", " "))
	}
	return doc, err
}

type yamlReader struct {
	ctx     context.Context
	lang    *ts.Language
	text    string
	lines   []string
	anchors map[string]*DataNode
}

func (y yamlReader) kind(n *ts.Node) string { return n.Type(y.lang) }

func (y yamlReader) children(n *ts.Node) []*ts.Node {
	var children []*ts.Node
	for i := range n.NamedChildCount() {
		child := n.NamedChild(i)
		if y.kind(child) != "comment" {
			children = append(children, child)
		}
	}
	return children
}

func (y yamlReader) node(n *ts.Node) (*DataNode, error) {
	if y.ctx.Err() != nil {
		return nil, y.ctx.Err()
	}
	kind, raw := y.kind(n), nodeText(n, y.text)
	line, _ := syntaxLines(n)
	out := &DataNode{Line: line}
	children := y.children(n)
	bad := func() (*DataNode, error) { return nil, fmt.Errorf("unsupported YAML %s at line %d", kind, line) }
	switch kind {
	case "stream", "document", "block_node", "flow_node", "block_sequence_item", "plain_scalar":
		var anchor, tag string
		found := false
		for _, child := range children {
			switch y.kind(child) {
			case "anchor":
				anchor = strings.TrimPrefix(nodeText(child, y.text), "&")
			case "tag":
				tag = nodeText(child, y.text)
			default:
				if found {
					return bad()
				}
				found = true
				item, err := y.node(child)
				if err != nil {
					return nil, err
				}
				out = item
				if tag == "!!str" && y.kind(child) == "plain_scalar" {
					out.Value = foldYAMLFlow(nodeText(child, y.text))
				}
			}
		}
		if tag != "" && tag != "!!str" {
			return bad()
		}
		if tag == "!!str" {
			if _, ok := out.Value.(string); !ok {
				return bad()
			}
		}
		if anchor != "" {
			y.anchors[anchor] = out
		}
	case "alias":
		ref := y.anchors[strings.TrimPrefix(raw, "*")]
		if ref == nil {
			return bad()
		}
		out.Value = ref.Value
	case "block_mapping", "flow_mapping":
		fields := make(map[string]*DataNode, len(children))
		for _, pair := range children {
			k := pair.ChildByFieldName("key", y.lang)
			v := pair.ChildByFieldName("value", y.lang)
			if k == nil && (y.kind(pair) == "flow_node" || y.kind(pair) == "plain_scalar") {
				k = pair // A set-like entry in a flow map has a null value.
			}
			if k == nil {
				return bad()
			}
			key, err := y.node(k)
			if err != nil {
				return nil, err
			}
			name, ok := key.Value.(string)
			if !ok || name == "<<" && y.kind(k) == "flow_node" && nodeText(k, y.text) == "<<" {
				return bad()
			}
			if fields[name] != nil {
				return nil, fmt.Errorf("duplicate YAML key %q at line %d", name, key.Line)
			}
			value := &DataNode{}
			if v != nil {
				value, err = y.node(v)
				if err != nil {
					return nil, err
				}
			}
			fields[name] = &DataNode{Value: value.Value, Line: key.Line}
		}
		out.Value = fields
	case "block_sequence", "flow_sequence":
		items := make([]*DataNode, 0, len(children))
		for _, child := range children {
			item, err := y.node(child)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		out.Value = items
	case "string_scalar":
		out.Value = foldYAMLFlow(raw)
	case "single_quote_scalar":
		out.Value = strings.ReplaceAll(foldYAMLFlow(raw[1:len(raw)-1]), "''", "'")
	case "double_quote_scalar":
		decoded, err := yamlDoubleQuote(raw[1 : len(raw)-1])
		if err != nil {
			return nil, fmt.Errorf("YAML string at line %d: %w", line, err)
		}
		out.Value = decoded
	case "block_scalar":
		value, ok := y.blockScalar(n)
		if !ok {
			return bad()
		}
		out.Value = value
	case "null_scalar":
	case "boolean_scalar":
		out.Value = strings.EqualFold(raw, "true")
	case "integer_scalar":
		base := 10
		clean := strings.ReplaceAll(raw, "_", "")
		abs := strings.TrimLeft(clean, "+-")
		if strings.HasPrefix(abs, "0x") || strings.HasPrefix(abs, "0o") || strings.HasPrefix(abs, "0b") {
			base = 0
		}
		num, ok := new(big.Int).SetString(clean, base)
		if !ok {
			return bad()
		}
		out.Value = yamlInteger(num.String())
	case "float_scalar":
		switch strings.ToLower(raw) {
		case ".nan":
			out.Value = math.NaN()
		case ".inf", "+.inf":
			out.Value = math.Inf(1)
		case "-.inf":
			out.Value = math.Inf(-1)
		default:
			num, err := strconv.ParseFloat(strings.ReplaceAll(raw, "_", ""), 64)
			if err != nil {
				return bad()
			}
			out.Value = num
		}
	default:
		return bad()
	}
	return out, nil
}

type yamlInteger string

func (n yamlInteger) String() string { return string(n) }

func foldYAMLFlow(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	if len(lines) == 1 {
		return raw
	}
	var out strings.Builder
	out.WriteString(strings.TrimRight(lines[0], " \t"))
	empty := 0
	for i, line := range lines[1:] {
		line = strings.TrimLeft(line, " \t")
		if i < len(lines)-2 {
			line = strings.TrimRight(line, " \t")
		}
		if line == "" && i < len(lines)-2 {
			empty++
			continue
		}
		if empty == 0 {
			out.WriteByte(' ')
		} else {
			out.WriteString(strings.Repeat("\n", empty))
			empty = 0
		}
		out.WriteString(line)
	}
	return out.String()
}

func yamlDoubleQuote(raw string) (string, error) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	// Encode escaped newlines as line joins before folding unescaped line breaks.
	var joined strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			i++
			if raw[i] == '\n' {
				for i+1 < len(raw) && (raw[i+1] == ' ' || raw[i+1] == '\t') {
					i++
				}
				continue
			}
			joined.WriteByte('\\')
		}
		joined.WriteByte(raw[i])
	}
	raw = foldYAMLFlow(joined.String())
	var out strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			out.WriteByte(raw[i])
			continue
		}
		i++
		if i >= len(raw) {
			return "", errors.New("unterminated escape")
		}
		switch c := raw[i]; c {
		case ' ', '/', '"', '\\':
			out.WriteByte(c)
		case '0':
			out.WriteByte(0)
		case 'N':
			out.WriteRune('\u0085')
		case '_':
			out.WriteRune('\u00a0')
		case 'L':
			out.WriteRune('\u2028')
		case 'P':
			out.WriteRune('\u2029')
		case 'x', 'u', 'U':
			size := map[byte]int{'x': 2, 'u': 4, 'U': 8}[c]
			end := i + 1 + size
			if end > len(raw) {
				return "", errors.New("truncated Unicode escape")
			}
			value, err := strconv.ParseUint(raw[i+1:end], 16, 32)
			if err != nil || !utf8.ValidRune(rune(value)) {
				return "", errors.New("invalid Unicode escape")
			}
			out.WriteRune(rune(value))
			i = end - 1
		default:
			value, err := strconv.Unquote("\"\\" + string(c) + "\"")
			if err != nil || c == '\'' {
				return "", errors.New("invalid escape")
			}
			out.WriteString(value)
		}
	}
	return out.String(), nil
}

func (y yamlReader) blockScalar(n *ts.Node) (string, bool) {
	first, last := syntaxLines(n)
	header, _, _ := strings.Cut(nodeText(n, y.text), "\n")
	folded := strings.HasPrefix(header, ">")
	keep, strip := strings.Contains(header, "+"), strings.Contains(header, "-")
	// shortcut: explicit block indentation falls back to text until parent indentation is tracked.
	if strings.ContainsAny(header, "123456789") {
		return "", false
	}
	lines := y.lines[first:last]
	indent := 0
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			indent = len(line) - len(strings.TrimLeft(line, " "))
			break
		}
	}
	var out strings.Builder
	moreIndented := false
	for i, line := range lines {
		if len(line) < indent {
			line = ""
		} else {
			line = line[indent:]
		}
		if i > 0 {
			prev := lines[i-1]
			afterText := strings.TrimSpace(prev) != ""
			indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
			switch {
			case !folded || moreIndented || indented:
				out.WriteByte('\n')
			case afterText && line != "":
				out.WriteByte(' ')
			case line == "" || i == 1 && !afterText:
				out.WriteByte('\n')
			}
			moreIndented = indented
		} else {
			moreIndented = strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		}
		out.WriteString(line)
	}
	if last < len(y.lines) && len(lines) > 0 {
		out.WriteByte('\n')
		if keep {
			for i := last; i < len(y.lines)-1 && strings.TrimSpace(y.lines[i]) == ""; i++ {
				out.WriteByte('\n')
			}
		}
	}
	value := out.String()
	switch {
	case strip:
		value = strings.TrimRight(value, "\n")
	case !keep && strings.HasSuffix(value, "\n"):
		value = strings.TrimRight(value, "\n") + "\n"
	}
	return value, true
}
