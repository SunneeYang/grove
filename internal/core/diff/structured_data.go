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
	"sync"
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
	return compareDataInternal(ctx, format, old, next, "", "", oldExists, newExists, limit, nil, nil)
}

func compareDataPreparsed(ctx context.Context, format string, old, next []byte, oldText, newText string, oldExists, newExists bool, limit int64, oldAnalysis, newAnalysis highlight.DocumentAnalysis) *model.SemanticDataDiff {
	return compareDataInternal(ctx, format, old, next, oldText, newText, oldExists, newExists, limit, &oldAnalysis, &newAnalysis)
}

func compareDataInternal(ctx context.Context, format string, old, next []byte, oldText, newText string, oldExists, newExists bool, limit int64, oldAnalysis, newAnalysis *highlight.DocumentAnalysis) *model.SemanticDataDiff {
	out := &model.SemanticDataDiff{Format: format}
	read := func(src []byte, text string, exists bool, analysis *highlight.DocumentAnalysis) (*highlight.DataNode, error) {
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
			if analysis != nil {
				return analysis.YAML, analysis.YAMLErr
			}
			return highlight.ParseYAML(ctx, src, int(limit))
		case "toml":
			if text == "" && len(src) > 0 {
				text = string(src)
			}
			var data map[string]any
			if _, err := toml.Decode(text, &data); err != nil {
				return nil, err
			}
			var positions map[string]int
			if analysis != nil {
				positions = analysis.TOMLLines
			} else {
				positions = highlight.TOMLLines(ctx, src, int(limit))
			}
			nodeBudget := 100_000
			return tomlNode(ctx, data, nil, positions, 0, &nodeBudget)
		}
		return nil, errors.New("unsupported data format")
	}
	var a, b *highlight.DataNode
	var errA, errB error
	if oldExists && newExists && (format == "json" || format == "toml") {
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, errA = read(old, oldText, oldExists, oldAnalysis)
		}()
		b, errB = read(next, newText, newExists, newAnalysis)
		wg.Wait()
	} else {
		a, errA = read(old, oldText, oldExists, oldAnalysis)
		if errA == nil {
			b, errB = read(next, newText, newExists, newAnalysis)
		}
	}
	if errA != nil {
		out.Error = "Original: " + errA.Error()
		return out
	}
	if errB != nil {
		out.Error = "Modified: " + errB.Error()
		return out
	}
	budget := dataDiffBudget{nodes: 100_000, bytes: 4 << 20}
	var segs []dataPathSeg
	if !diffData(ctx, out, segs, 0, a, b, &budget) {
		return &model.SemanticDataDiff{Format: format, Error: "Semantic diff exceeds its work or 5,000-entry limit"}
	}
	out.FormattingOnly = len(out.Entries) == 0 && !bytes.Equal(old, next)
	return out
}

type dataDiffBudget struct{ nodes, bytes int }

type dataPathSeg struct {
	key   string
	index int // >= 0 for array index, < 0 for map key
}

func isSimpleDataKey(key string) bool {
	if key == "" {
		return false
	}
	for _, r := range key {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func keySegLen(pathLen int, key string) int {
	if isSimpleDataKey(key) {
		if pathLen == 0 {
			return len(key)
		}
		return 1 + len(key)
	}
	return 2 + len(strconv.Quote(key))
}

func indexSegLen(i int) int {
	n := 1
	for v := i; v >= 10; v /= 10 {
		n++
	}
	return 2 + n
}

func formatDataPath(segs []dataPathSeg) string {
	if len(segs) == 0 {
		return "$"
	}
	var b strings.Builder
	var numBuf [20]byte
	for _, seg := range segs {
		if seg.index >= 0 {
			b.WriteByte('[')
			b.Write(strconv.AppendInt(numBuf[:0], int64(seg.index), 10))
			b.WriteByte(']')
			continue
		}
		if !isSimpleDataKey(seg.key) {
			b.WriteByte('[')
			b.WriteString(strconv.Quote(seg.key))
			b.WriteByte(']')
		} else {
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(seg.key)
		}
	}
	return b.String()
}

func diffData(ctx context.Context, out *model.SemanticDataDiff, segs []dataPathSeg, pathLen int, a, b *highlight.DataNode, budget *dataDiffBudget) bool {
	budget.nodes--
	if budget.nodes < 0 || ctx.Err() != nil || pathLen > 8192 {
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
		keys := make([]string, 0, len(om)+len(nm))
		for k := range om {
			keys = append(keys, k)
		}
		for k := range nm {
			if _, ok := om[k]; !ok {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			childSegs := append(segs, dataPathSeg{key: k, index: -1})
			if !diffData(ctx, out, childSegs, pathLen+keySegLen(pathLen, k), om[k], nm[k], budget) {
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
			childSegs := append(segs, dataPathSeg{index: i})
			if !diffData(ctx, out, childSegs, pathLen+indexSegLen(i), l, r, budget) {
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
	entry := model.SemanticDataEntry{Path: formatDataPath(segs)}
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

func equalDataValues(a, b any) bool {
	switch l := a.(type) {
	case nil:
		return b == nil
	case string:
		r, ok := b.(string)
		return ok && l == r
	case bool:
		r, ok := b.(bool)
		return ok && l == r
	case json.Number:
		r, ok := b.(json.Number)
		return ok && l == r
	case int64:
		r, ok := b.(int64)
		return ok && l == r
	case float64:
		r, ok := b.(float64)
		return ok && (l == r || math.IsNaN(l) && math.IsNaN(r))
	case map[string]*highlight.DataNode, []*highlight.DataNode:
		return reflect.DeepEqual(a, b)
	}
	switch b.(type) {
	case map[string]*highlight.DataNode, []*highlight.DataNode:
		return false
	}
	if t := reflect.TypeOf(a); t != nil && t == reflect.TypeOf(b) && t.Comparable() {
		return a == b
	}
	return reflect.DeepEqual(a, b)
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
	if !utf8.Valid(src) {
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
			b := src[i]
			if b != ' ' && b != '\t' && b != '\n' && b != '\r' && b != ',' && b != ':' {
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
		case json.Delim('}'), json.Delim(']'):
			return nil, errors.New("invalid JSON syntax")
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

func tomlNode(ctx context.Context, value any, path []string, positions map[string]int, depth int, budget *int) (*highlight.DataNode, error) {
	*budget--
	if ctx.Err() != nil || depth > 256 || *budget < 0 {
		return nil, errors.New("TOML exceeds semantic diff budget")
	}
	line := 0
	if positions != nil && len(path) > 0 {
		line = positions["\x00"+strings.Join(path, "\x00")]
	}
	node := &highlight.DataNode{Value: value, Line: line}
	switch v := value.(type) {
	case map[string]any:
		fields := make(map[string]*highlight.DataNode, len(v))
		for name, elem := range v {
			child, err := tomlNode(ctx, elem, append(path, name), positions, depth+1, budget)
			if err != nil {
				return nil, err
			}
			fields[name] = child
		}
		node.Value = fields
	case []any:
		items := make([]*highlight.DataNode, len(v))
		for i, elem := range v {
			child, err := tomlNode(ctx, elem, append(path, strconv.Itoa(i)), positions, depth+1, budget)
			if err != nil {
				return nil, err
			}
			items[i] = child
		}
		node.Value = items
	case []map[string]any:
		items := make([]*highlight.DataNode, len(v))
		for i, elem := range v {
			child, err := tomlNode(ctx, elem, append(path, strconv.Itoa(i)), positions, depth+1, budget)
			if err != nil {
				return nil, err
			}
			items[i] = child
		}
		node.Value = items
	default:
		switch rv := reflect.ValueOf(value); rv.Kind() {
		case reflect.Map:
			fields := make(map[string]*highlight.DataNode, rv.Len())
			for it := rv.MapRange(); it.Next(); {
				name := it.Key().String()
				child, err := tomlNode(ctx, it.Value().Interface(), append(path, name), positions, depth+1, budget)
				if err != nil {
					return nil, err
				}
				fields[name] = child
			}
			node.Value = fields
		case reflect.Slice:
			items := make([]*highlight.DataNode, rv.Len())
			for i := range items {
				child, err := tomlNode(ctx, rv.Index(i).Interface(), append(path, strconv.Itoa(i)), positions, depth+1, budget)
				if err != nil {
					return nil, err
				}
				items[i] = child
			}
			node.Value = items
		}
	}
	return node, nil
}
