//go:build !grammar_subset || !gotreesitter_no_copyleft

package highlight

import (
	"context"

	"grove/internal/core/model"
)

// The upstream scanner package requires subset tags to exclude copyleft scanners.
func highlightTreeDocument(context.Context, string, []byte, string) [][]model.HighlightToken {
	return nil
}
