//go:build !grammar_subset || !gotreesitter_no_copyleft

package highlight

import (
	"context"
	"errors"

	"grove/internal/core/model"
)

// The upstream scanner package requires subset tags to exclude copyleft scanners.
func highlightTreeDocument(context.Context, string, []byte, string) ([][]model.HighlightToken, bool) {
	return nil, false
}

func analyzeTreeDocument(_ context.Context, _ string, _ []byte, _ string, opts DocumentAnalysisOptions) (DocumentAnalysis, bool) {
	var res DocumentAnalysis
	if opts.NeedStructure {
		res.StructureReason = "unsupported-language"
	}
	if opts.NeedYAML {
		res.YAMLErr = errors.New("YAML semantic diff requires the bundled YAML grammar")
	}
	return res, false
}
