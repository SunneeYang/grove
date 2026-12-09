package highlight

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"

	"grove/internal/core/model"
)

type tokenStyle struct {
	kind     string
	colorHex string
}

const maxNameLexerCache = 256

// Highlighter is safe to share across views and background tasks.
type Highlighter struct {
	styleName   string
	style       *chroma.Style
	tokenStyles map[chroma.TokenType]tokenStyle
	extLexers   sync.Map
	nameMu      sync.RWMutex
	nameLexers  map[string]chroma.Lexer
}

func New(styleName string) *Highlighter {
	if styleName == "" {
		styleName = "github"
	}
	style := styles.Get(styleName)
	if style == nil {
		style = styles.Get("github")
	}
	precomputed := make(map[chroma.TokenType]tokenStyle, len(chroma.StandardTypes)+16)
	addType := func(t chroma.TokenType) {
		meta := tokenStyle{kind: t.String()}
		if color := style.Get(t).Colour; color.IsSet() {
			meta.colorHex = color.String()
		}
		precomputed[t] = meta
	}
	for t := range chroma.StandardTypes {
		addType(t)
	}
	for _, t := range style.Types() {
		addType(t)
	}
	return &Highlighter{
		styleName:   styleName,
		style:       style,
		tokenStyles: precomputed,
		nameLexers:  make(map[string]chroma.Lexer, 32),
	}
}

func NewDefault() *Highlighter {
	return New("github")
}

func NewWithTheme(dark bool) *Highlighter {
	if dark {
		return New("github-dark")
	}
	return NewDefault()
}

func (h *Highlighter) StyleName() string {
	if h == nil {
		return ""
	}
	return h.styleName
}

func (h *Highlighter) styleFor(t chroma.TokenType) tokenStyle {
	if meta, ok := h.tokenStyles[t]; ok {
		return meta
	}
	meta := tokenStyle{kind: t.String()}
	style := h.style
	if style == nil {
		style = styles.Get("github")
	}
	if color := style.Get(t).Colour; color.IsSet() {
		meta.colorHex = color.String()
	}
	return meta
}

func customExtensionLexer(ext string) (chroma.Lexer, bool) {
	switch ext {
	case ".meta", ".prefab", ".scene", ".asset":
		return lexers.Get("yaml"), true
	case ".shader", ".hlsl", ".cginc":
		return lexers.Get("hlsl"), true
	case ".vue":
		return lexers.Get("html"), true
	case ".mjs", ".cjs":
		return lexers.Get("javascript"), true
	case ".env":
		return lexers.Get("bash"), true
	}
	return nil, false
}

func wrapCoalesce(lexer chroma.Lexer) chroma.Lexer {
	if lexer == nil {
		return nil
	}
	return chroma.Coalesce(lexer)
}

func isOrdinaryExt(name, ext string) bool {
	if ext == "" || ext == name || strings.Count(name, ".") != 1 {
		return false
	}
	switch ext {
	case ".txt", ".conf", ".cfg", ".in", ".lock", ".mod":
		return false
	}
	return true
}

func (h *Highlighter) lexer(filename string) chroma.Lexer {
	// Match the basename so special names and compound extensions keep their lexers.
	name := filepath.Base(filename)
	ext := strings.ToLower(filepath.Ext(name))
	if ext != "" && (isOrdinaryExt(name, ext) || ext == ".meta" || ext == ".prefab" || ext == ".scene" ||
		ext == ".asset" || ext == ".shader" || ext == ".hlsl" || ext == ".cginc" || ext == ".vue" ||
		ext == ".mjs" || ext == ".cjs" || ext == ".env") {
		if cached, ok := h.extLexers.Load(ext); ok {
			lexer, _ := cached.(chroma.Lexer)
			return lexer
		}
		var lexer chroma.Lexer
		if custom, ok := customExtensionLexer(ext); ok {
			lexer = wrapCoalesce(custom)
		} else {
			lexer = wrapCoalesce(lexers.Match(name))
		}
		h.extLexers.Store(ext, lexer)
		return lexer
	}
	h.nameMu.RLock()
	lexer, ok := h.nameLexers[name]
	h.nameMu.RUnlock()
	if ok {
		return lexer
	}
	if custom, matched := customExtensionLexer(ext); matched {
		lexer = wrapCoalesce(custom)
	} else {
		lexer = wrapCoalesce(lexers.Match(name))
	}
	h.nameMu.Lock()
	if len(h.nameLexers) >= maxNameLexerCache {
		clear(h.nameLexers)
	}
	h.nameLexers[name] = lexer
	h.nameMu.Unlock()
	return lexer
}

func (h *Highlighter) tokeniseIntoLines(ctx context.Context, lexer chroma.Lexer, source string, lineCount int) (result [][]model.HighlightToken, ok bool) {
	if !utf8.ValidString(source) || ctx.Err() != nil {
		return nil, false
	}
	iter, err := lexer.Tokenise(&chroma.TokeniseOptions{State: "root"}, source)
	if err != nil {
		return nil, false
	}
	result = make([][]model.HighlightToken, lineCount)
	defer func() {
		if recover() != nil {
			result, ok = nil, false
		}
	}()
	lineIdx := 0
	n := 0
	for tok := iter(); tok != chroma.EOF; tok = iter() {
		if n&255 == 0 && ctx.Err() != nil {
			return nil, false
		}
		n++
		val := tok.Value
		if val == "" {
			continue
		}
		meta := h.styleFor(tok.Type)
		for val != "" {
			if lineIdx >= lineCount {
				break
			}
			nl := strings.IndexByte(val, '\n')
			if nl < 0 {
				result[lineIdx] = append(result[lineIdx], model.HighlightToken{Text: val, Type: meta.kind, ColorHex: meta.colorHex})
				break
			}
			if nl > 0 {
				result[lineIdx] = append(result[lineIdx], model.HighlightToken{Text: val[:nl], Type: meta.kind, ColorHex: meta.colorHex})
			}
			lineIdx++
			val = val[nl+1:]
		}
	}
	if ctx.Err() != nil {
		return nil, false
	}
	return result, true
}

func fixLineTokens(tokens []model.HighlightToken, line string) []model.HighlightToken {
	if tokensMatch(tokens, line) {
		return tokens
	}
	if strings.HasSuffix(line, "\r") && tokensMatch(tokens, line[:len(line)-1]) {
		return append(tokens, model.HighlightToken{Text: "\r", Type: "plain"})
	}
	return []model.HighlightToken{{Text: line, Type: "plain"}}
}

func (h *Highlighter) HighlightLines(filename string, lines []string) [][]model.HighlightToken {
	return h.highlightLinesContext(context.Background(), filename, lines)
}

func (h *Highlighter) highlightLinesContext(ctx context.Context, filename string, lines []string) [][]model.HighlightToken {
	if len(lines) == 0 || ctx.Err() != nil {
		return nil
	}
	if lexer := h.lexer(filename); lexer != nil {
		source := strings.Join(lines, "\n")
		if result, ok := h.tokeniseIntoLines(ctx, lexer, source, len(lines)); ok {
			for i, line := range lines {
				result[i] = fixLineTokens(result[i], line)
			}
			return result
		}
		if ctx.Err() != nil {
			return nil
		}
	}
	result := make([][]model.HighlightToken, len(lines))
	textType := chroma.Text.String()
	for i, line := range lines {
		result[i] = []model.HighlightToken{{Text: line, Type: textType}}
	}
	return result
}

func (h *Highlighter) highlightChromaDocument(ctx context.Context, filename, text string) [][]model.HighlightToken {
	if ctx.Err() != nil {
		return nil
	}
	lineCount := strings.Count(text, "\n") + 1
	if lexer := h.lexer(filename); lexer != nil {
		if result, ok := h.tokeniseIntoLines(ctx, lexer, text, lineCount); ok {
			rest := text
			for i := range result {
				var line string
				if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
					line, rest = rest[:nl], rest[nl+1:]
				} else {
					line, rest = rest, ""
				}
				result[i] = fixLineTokens(result[i], line)
			}
			return result
		}
		if ctx.Err() != nil {
			return nil
		}
	}
	result := make([][]model.HighlightToken, lineCount)
	textType := chroma.Text.String()
	rest := text
	for i := range result {
		var line string
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			line, rest = rest[:nl], rest[nl+1:]
		} else {
			line, rest = rest, ""
		}
		result[i] = []model.HighlightToken{{Text: line, Type: textType}}
	}
	return result
}

// AnalyzeDocument parses a document at most once to extract highlight tokens,
// structural syntax data, and optional YAML/TOML semantic data.
func AnalyzeDocument(ctx context.Context, hl *Highlighter, filename string, src []byte, text string, opts DocumentAnalysisOptions) DocumentAnalysis {
	res, handled := analyzeTreeDocument(ctx, filename, src, text, opts)
	if !handled && opts.NeedHighlight && hl != nil && ctx.Err() == nil {
		res.Tokens = hl.highlightChromaDocument(ctx, filename, text)
		res.TokensHandled = res.Tokens != nil
	}
	return res
}

func (h *Highlighter) HighlightDocument(filename string, source []byte) [][]model.HighlightToken {
	return h.HighlightDocumentContext(context.Background(), filename, source)
}

func (h *Highlighter) HighlightDocumentContext(ctx context.Context, filename string, source []byte) [][]model.HighlightToken {
	if ctx.Err() != nil {
		return nil
	}
	text := string(source)
	if tokens, handled := highlightTreeDocument(ctx, filename, source, text); handled {
		return tokens
	}
	if ctx.Err() != nil {
		return nil
	}
	return h.highlightChromaDocument(ctx, filename, text)
}

func (h *Highlighter) HighlightLine(filename, line string) []model.HighlightToken {
	return h.HighlightLines(filename, []string{line})[0]
}

// HighlightDiff lexes each side of a hunk separately to preserve multiline syntax.
func (h *Highlighter) HighlightDiff(diff *model.FileDiff) {
	h.HighlightDiffDocuments(diff, nil, nil)
}

func tokensMatch(tokens []model.HighlightToken, text string) bool {
	for _, token := range tokens {
		if !strings.HasPrefix(text, token.Text) {
			return false
		}
		text = text[len(token.Text):]
	}
	return text == ""
}

func (h *Highlighter) HighlightDiffDocuments(diff *model.FileDiff, oldSource, newSource []byte) {
	h.HighlightDiffDocumentsContext(context.Background(), diff, oldSource, newSource)
}

func (h *Highlighter) HighlightDiffDocumentsContext(ctx context.Context, diff *model.FileDiff, oldSource, newSource []byte) (oldDoc, newDoc [][]model.HighlightToken) {
	if ctx.Err() != nil || diff == nil || diff.IsBinary || diff.TooLarge {
		return
	}
	oldPath := diff.OldPath
	if oldPath == "" {
		oldPath = diff.Path
	}
	if oldSource != nil {
		oldDoc = h.HighlightDocumentContext(ctx, oldPath, oldSource)
	}
	if newSource != nil {
		newDoc = h.HighlightDocumentContext(ctx, diff.Path, newSource)
	}
	h.ProjectDiffTokens(ctx, diff, oldDoc, newDoc)
	return oldDoc, newDoc
}

// ProjectDiffTokens attaches precomputed document tokens to diff hunks, falling
// back to per-hunk Chroma highlighting only for lines that miss the document tokens.
func (h *Highlighter) ProjectDiffTokens(ctx context.Context, diff *model.FileDiff, oldDoc, newDoc [][]model.HighlightToken) {
	if ctx.Err() != nil || diff == nil || diff.IsBinary || diff.TooLarge {
		return
	}
	oldPath := diff.OldPath
	if oldPath == "" {
		oldPath = diff.Path
	}
	for i := range diff.Hunks {
		if ctx.Err() != nil {
			return
		}
		lines := diff.Hunks[i].Lines
		var oldLines, newLines []string
		var oldTokens, newTokens [][]model.HighlightToken
		oldIndex, newIndex := 0, 0
		buildSideLines := func(forNew bool) []string {
			out := make([]string, 0, len(lines))
			for _, line := range lines {
				if forNew {
					if line.Kind == model.DiffContext || line.Kind == model.DiffAddition {
						out = append(out, line.Text)
					}
				} else if line.Kind == model.DiffContext || line.Kind == model.DiffDeletion {
					out = append(out, line.Text)
				}
			}
			return out
		}
		project := func(item *model.DiffLine, doc [][]model.HighlightToken, number int, path string, forNew bool, index int, sideLines *[]string, fallback *[][]model.HighlightToken) {
			if number > 0 && number <= len(doc) && tokensMatch(doc[number-1], item.Text) {
				item.Tokens = doc[number-1]
				return
			}
			if *fallback == nil {
				if *sideLines == nil {
					*sideLines = buildSideLines(forNew)
				}
				*fallback = h.highlightLinesContext(ctx, path, *sideLines)
			}
			if index < len(*fallback) {
				item.Tokens = (*fallback)[index]
			}
		}
		for j := range lines {
			item := &lines[j]
			switch item.Kind {
			case model.DiffContext:
				project(item, newDoc, item.NewLine, diff.Path, true, newIndex, &newLines, &newTokens)
				oldIndex++
				newIndex++
			case model.DiffDeletion:
				project(item, oldDoc, item.OldLine, oldPath, false, oldIndex, &oldLines, &oldTokens)
				oldIndex++
			case model.DiffAddition:
				project(item, newDoc, item.NewLine, diff.Path, true, newIndex, &newLines, &newTokens)
				newIndex++
			}
		}
	}
}
