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

// Highlighter is safe to share across views and background tasks.
type Highlighter struct {
	style  *chroma.Style
	lexers sync.Map
}

func New(styleName string) *Highlighter {
	if styleName == "" {
		styleName = "github"
	}
	return &Highlighter{style: styles.Get(styleName)}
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

func (h *Highlighter) lexer(filename string) chroma.Lexer {
	// Match the basename so special names and compound extensions keep their lexers.
	name := filepath.Base(filename)
	if cached, ok := h.lexers.Load(name); ok {
		lexer, _ := cached.(chroma.Lexer)
		return lexer
	}
	lexer := lexers.Match(name)
	switch strings.ToLower(filepath.Ext(name)) {
	case ".meta", ".prefab", ".scene", ".asset":
		lexer = lexers.Get("yaml")
	case ".shader", ".hlsl", ".cginc":
		lexer = lexers.Get("hlsl")
	case ".vue":
		lexer = lexers.Get("html")
	case ".mjs", ".cjs":
		lexer = lexers.Get("javascript")
	case ".env":
		lexer = lexers.Get("bash")
	}
	h.lexers.Store(name, lexer)
	return lexer
}

func (h *Highlighter) HighlightLines(filename string, lines []string) [][]model.HighlightToken {
	if len(lines) == 0 {
		return nil
	}
	result := make([][]model.HighlightToken, len(lines))
	if lexer := h.lexer(filename); lexer != nil {
		source := strings.Join(lines, "\n")
		if utf8.ValidString(source) {
			options := &chroma.TokeniseOptions{State: "root"}
			if tokens, err := chroma.Tokenise(lexer, options, source); err == nil {
				style := h.style
				if style == nil {
					style = styles.Get("github")
				}
				for i, row := range chroma.SplitTokensIntoLines(tokens) {
					if i >= len(result) {
						break
					}
					for _, token := range row {
						value := strings.TrimSuffix(token.Value, "\n")
						if value == "" {
							continue
						}
						item := model.HighlightToken{Text: value, Type: token.Type.String()}
						if color := style.Get(token.Type).Colour; color.IsSet() {
							item.ColorHex = color.String()
						}
						result[i] = append(result[i], item)
					}
				}
				for i, line := range lines {
					if !tokensMatch(result[i], line) {
						if strings.HasSuffix(line, "\r") && tokensMatch(result[i], strings.TrimSuffix(line, "\r")) {
							result[i] = append(result[i], model.HighlightToken{Text: "\r", Type: "plain"})
						} else {
							result[i] = []model.HighlightToken{{Text: line, Type: "plain"}}
						}
					}
				}
				return result
			}
		}
	}
	for i, line := range lines {
		result[i] = []model.HighlightToken{{Text: line, Type: chroma.Text.String()}}
	}
	return result
}

func (h *Highlighter) HighlightDocument(filename string, source []byte) [][]model.HighlightToken {
	return h.HighlightDocumentContext(context.Background(), filename, source)
}

func (h *Highlighter) HighlightDocumentContext(ctx context.Context, filename string, source []byte) [][]model.HighlightToken {
	if ctx.Err() != nil {
		return nil
	}
	text := string(source)
	if tokens := highlightTreeDocument(ctx, filename, source, text); tokens != nil {
		return tokens
	}
	if ctx.Err() != nil {
		return nil
	}
	return h.HighlightLines(filename, strings.Split(text, "\n"))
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
	for i := range diff.Hunks {
		if ctx.Err() != nil {
			return
		}
		lines := diff.Hunks[i].Lines
		var oldLines, newLines []string
		for _, line := range lines {
			switch line.Kind {
			case model.DiffContext:
				oldLines = append(oldLines, line.Text)
				newLines = append(newLines, line.Text)
			case model.DiffDeletion:
				oldLines = append(oldLines, line.Text)
			case model.DiffAddition:
				newLines = append(newLines, line.Text)
			}
		}
		var oldTokens, newTokens [][]model.HighlightToken
		oldIndex, newIndex := 0, 0
		project := func(item *model.DiffLine, doc [][]model.HighlightToken, number int, path string, hunk []string, index int, fallback *[][]model.HighlightToken) {
			if number > 0 && number <= len(doc) && tokensMatch(doc[number-1], item.Text) {
				item.Tokens = doc[number-1]
				return
			}
			if *fallback == nil {
				*fallback = h.HighlightLines(path, hunk)
			}
			item.Tokens = (*fallback)[index]
		}
		for i := range lines {
			item := &lines[i]
			switch item.Kind {
			case model.DiffContext:
				project(item, newDoc, item.NewLine, diff.Path, newLines, newIndex, &newTokens)
				oldIndex++
				newIndex++
			case model.DiffDeletion:
				project(item, oldDoc, item.OldLine, oldPath, oldLines, oldIndex, &oldTokens)
				oldIndex++
			case model.DiffAddition:
				project(item, newDoc, item.NewLine, diff.Path, newLines, newIndex, &newTokens)
				newIndex++
			}
		}
	}
	return oldDoc, newDoc
}
