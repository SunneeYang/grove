package diff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

const semanticEntryLimit = 5000

func dataFormat(path string) string {
	switch ext := strings.ToLower(filepath.Ext(path)); ext {
	case ".json", ".toml":
		return ext[1:]
	case ".yaml", ".yml":
		return "yaml"
	}
	return ""
}

func compareData(ctx context.Context, format string, old, next []byte, oldExists, newExists bool, limit int64) *model.SemanticDataDiff {
	out := &model.SemanticDataDiff{Format: format}
	read := func(src []byte, exists bool) (*highlight.DataNode, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !exists {
			return nil, nil
		}
		if int64(len(src)) > limit {
			return nil, errors.New("file exceeds semantic diff size limit")
		}
		switch format {
		case "json":
			return parseJSON(ctx, src)
		case "yaml":
			return highlight.ParseYAML(ctx, src, int(limit))
		case "toml":
			var data map[string]any
			if _, err := toml.Decode(string(src), &data); err != nil {
				return nil, err
			}
			positions := highlight.TOMLLines(ctx, src, int(limit))
			return tomlNode(ctx, data, nil, positions, 0)
		}
		return nil, errors.New("unsupported data format")
	}
	a, err := read(old, oldExists)
	if err != nil {
		out.Error = "Original: " + err.Error()
		return out
	}
	b, err := read(next, newExists)
	if err != nil {
		out.Error = "Modified: " + err.Error()
		return out
	}
	budget := dataDiffBudget{nodes: 100_000, bytes: 4 << 20}
	if !diffData(ctx, out, "", a, b, &budget) {
		return &model.SemanticDataDiff{Format: format, Error: "Semantic diff exceeds its work or 5,000-entry limit"}
	}
	out.FormattingOnly = len(out.Entries) == 0 && !bytes.Equal(old, next)
	return out
}

type dataDiffBudget struct{ nodes, bytes int }

func diffData(ctx context.Context, out *model.SemanticDataDiff, path string, a, b *highlight.DataNode, budget *dataDiffBudget) bool {
	budget.nodes--
	if budget.nodes < 0 || ctx.Err() != nil || len(path) > 8192 {
		return false
	}
	var oldVal, newVal any
	if a != nil {
		oldVal = a.Value
	}
	if b != nil {
		newVal = b.Value
	}
	om, oldMap := oldVal.(map[string]*highlight.DataNode)
	nm, newMap := newVal.(map[string]*highlight.DataNode)
	if (oldMap && newMap || oldMap && b == nil || newMap && a == nil) && len(om)+len(nm) > 0 {
		keys := make(map[string]struct{}, len(om)+len(nm))
		for k := range om {
			keys[k] = struct{}{}
		}
		for k := range nm {
			keys[k] = struct{}{}
		}
		for _, k := range slices.Sorted(maps.Keys(keys)) {
			if !diffData(ctx, out, dataKey(path, k), om[k], nm[k], budget) {
				return false
			}
		}
		return true
	}
	oa, oldArray := oldVal.([]*highlight.DataNode)
	na, newArray := newVal.([]*highlight.DataNode)
	if (oldArray && newArray || oldArray && b == nil || newArray && a == nil) && len(oa)+len(na) > 0 {
		for i := range max(len(oa), len(na)) {
			var l, r *highlight.DataNode
			if i < len(oa) {
				l = oa[i]
			}
			if i < len(na) {
				r = na[i]
			}
			if !diffData(ctx, out, path+"["+strconv.Itoa(i)+"]", l, r, budget) {
				return false
			}
		}
		return true
	}
	if a != nil && b != nil && equalDataValues(oldVal, newVal) {
		return true
	}
	if a == nil && b == nil {
		return true
	}
	if len(out.Entries) >= semanticEntryLimit {
		return false
	}
	entry := model.SemanticDataEntry{Path: path}
	if path == "" {
		entry.Path = "$"
	}
	if a != nil {
		value, ok := dataValue(ctx, oldVal, budget)
		if !ok {
			return false
		}
		entry.OldLine, entry.OldValue = a.Line, value
	}
	if b != nil {
		value, ok := dataValue(ctx, newVal, budget)
		if !ok {
			return false
		}
		entry.NewLine, entry.NewValue = b.Line, value
	}
	switch {
	case a == nil:
		entry.Status = "A"
		out.Added++
	case b == nil:
		entry.Status = "D"
		out.Removed++
	default:
		entry.Status = "M"
		out.Modified++
	}
	out.Entries = append(out.Entries, entry)
	return true
}

func dataKey(path, key string) string {
	if key == "" || strings.IndexFunc(key, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-'
	}) >= 0 {
		return path + "[" + strconv.Quote(key) + "]"
	}
	if path == "" {
		return key
	}
	return path + "." + key
}

func equalDataValues(a, b any) bool {
	l, lok := a.(float64)
	r, rok := b.(float64)
	return lok && rok && math.IsNaN(l) && math.IsNaN(r) || reflect.DeepEqual(a, b)
}

func dataValue(ctx context.Context, value any, budget *dataDiffBudget) (string, bool) {
	var out strings.Builder
	add := func(part string) bool {
		budget.bytes -= len(part)
		if budget.bytes < 0 {
			return false
		}
		out.WriteString(part)
		return true
	}
	var write func(any) bool
	write = func(value any) bool {
		budget.nodes--
		if budget.nodes < 0 || ctx.Err() != nil {
			return false
		}
		switch value := value.(type) {
		case string:
			return len(value) <= budget.bytes && add(strconv.Quote(value))
		case nil:
			return add("null")
		case []*highlight.DataNode:
			if !add("[") {
				return false
			}
			for i, item := range value {
				if i > 0 && !add(",") || !write(item.Value) {
					return false
				}
			}
			return add("]")
		case map[string]*highlight.DataNode:
			if !add("{") {
				return false
			}
			for i, key := range slices.Sorted(maps.Keys(value)) {
				if i > 0 && !add(",") || !write(key) || !add(":") || !write(value[key].Value) {
					return false
				}
			}
			return add("}")
		default:
			return add(fmt.Sprint(value))
		}
	}
	ok := write(value)
	return out.String(), ok
}

func parseJSON(ctx context.Context, src []byte) (*highlight.DataNode, error) {
	if !utf8.Valid(src) || !json.Valid(src) {
		return nil, errors.New("invalid JSON syntax")
	}
	decoder := json.NewDecoder(bytes.NewReader(src))
	decoder.UseNumber()
	line, offset, nodes := 1, 0, 0
	var parse func(int) (*highlight.DataNode, error)
	parse = func(depth int) (*highlight.DataNode, error) {
		nodes++
		if depth > 256 || nodes > 100_000 || ctx.Err() != nil {
			return nil, errors.New("JSON exceeds semantic diff budget")
		}
		for i := int(decoder.InputOffset()); i < len(src); i++ {
			if !strings.ContainsRune(" \t\n\r,:", rune(src[i])) {
				line += bytes.Count(src[offset:i], []byte{'\n'})
				offset = i
				break
			}
		}
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		n := &highlight.DataNode{Line: line, Value: token}
		switch token {
		case json.Delim('{'):
			fields := map[string]*highlight.DataNode{}
			for decoder.More() {
				key, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				name, ok := key.(string)
				if !ok || fields[name] != nil {
					return nil, fmt.Errorf("invalid or duplicate JSON key %q", key)
				}
				fields[name], err = parse(depth + 1)
				if err != nil {
					return nil, err
				}
			}
			n.Value = fields
		case json.Delim('['):
			items := []*highlight.DataNode{}
			for decoder.More() {
				item, err := parse(depth + 1)
				if err != nil {
					return nil, err
				}
				items = append(items, item)
			}
			n.Value = items
		default:
			return n, nil
		}
		_, err = decoder.Token()
		return n, err
	}
	node, err := parse(0)
	if err == nil {
		if _, trailing := decoder.Token(); trailing != io.EOF {
			return nil, errors.New("invalid trailing JSON data")
		}
	}
	return node, err
}

func tomlNode(ctx context.Context, value any, path []string, positions map[string]int, depth int) (*highlight.DataNode, error) {
	if ctx.Err() != nil || depth > 256 {
		return nil, errors.New("TOML exceeds semantic diff depth limit")
	}
	node := &highlight.DataNode{Value: value, Line: positions["\x00"+strings.Join(path, "\x00")]}
	switch value := reflect.ValueOf(value); value.Kind() {
	case reflect.Map:
		fields := make(map[string]*highlight.DataNode, value.Len())
		for it := value.MapRange(); it.Next(); {
			name := it.Key().String()
			child, err := tomlNode(ctx, it.Value().Interface(), append(path, name), positions, depth+1)
			if err != nil {
				return nil, err
			}
			fields[name] = child
		}
		node.Value = fields
	case reflect.Slice:
		items := make([]*highlight.DataNode, value.Len())
		for i := range items {
			child, err := tomlNode(ctx, value.Index(i).Interface(), append(path, strconv.Itoa(i)), positions, depth+1)
			if err != nil {
				return nil, err
			}
			items[i] = child
		}
		node.Value = items
	}
	return node, nil
}
