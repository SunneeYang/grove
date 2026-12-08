//go:build !grammar_subset || !gotreesitter_no_copyleft

package highlight

import (
	"context"
	"errors"
)

func AnalyzeSyntax(context.Context, string, []byte) (SyntaxDocument, string) {
	return SyntaxDocument{}, "unsupported-language"
}

func ParseYAML(context.Context, []byte, int) (*DataNode, error) {
	return nil, errors.New("YAML semantic diff requires the bundled YAML grammar")
}

func TOMLLines(context.Context, []byte, int) map[string]int { return nil }
