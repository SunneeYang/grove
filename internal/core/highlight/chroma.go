package highlight

import (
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
				return result
			}
		}
	}
	for i, line := range lines {
		result[i] = []model.HighlightToken{{Text: line, Type: chroma.Text.String()}}
	}
	return result
}

func (h *Highlighter) HighlightLine(filename, line string) []model.HighlightToken {
	return h.HighlightLines(filename, []string{line})[0]
}

// HighlightDiff lexes each side of a hunk separately to preserve multiline syntax.
func (h *Highlighter) HighlightDiff(diff *model.FileDiff) {
	if diff == nil || diff.IsBinary || diff.TooLarge {
		return
	}
	oldPath := diff.OldPath
	if oldPath == "" {
		oldPath = diff.Path
	}
	for i := range diff.Hunks {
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
		oldTokens := h.HighlightLines(oldPath, oldLines)
		newTokens := h.HighlightLines(diff.Path, newLines)
		for i := range lines {
			switch lines[i].Kind {
			case model.DiffContext:
				lines[i].Tokens = newTokens[0]
				oldTokens, newTokens = oldTokens[1:], newTokens[1:]
			case model.DiffDeletion:
				lines[i].Tokens = oldTokens[0]
				oldTokens = oldTokens[1:]
			case model.DiffAddition:
				lines[i].Tokens = newTokens[0]
				newTokens = newTokens[1:]
			}
		}
	}
}
