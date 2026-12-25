package app

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"grove/internal/core/model"
)

type ConflictSummaryTone uint8

const (
	ConflictToneNone ConflictSummaryTone = iota
	ConflictToneLoading
	ConflictToneClean
	ConflictToneWarn
	ConflictToneNeutral
)

type ConflictCheckSummary struct {
	Tone    ConflictSummaryTone
	Text    string
	Files   []string
	Tooltip string
}

// SummarizeConflictCheck converts a dry-run ConflictCheckResult into consistent
// Fork-style status copy shared by Desktop GUI, TUI, and Mobile.
func SummarizeConflictCheck(
	kind model.ConflictCheckKind,
	mergeStrategy model.MergeStrategy,
	loading bool,
	res *model.ConflictCheckResult,
) ConflictCheckSummary {
	if loading {
		return ConflictCheckSummary{
			Tone: ConflictToneLoading,
			Text: "Checking for conflicts…",
		}
	}
	if res == nil {
		return ConflictCheckSummary{}
	}

	switch kind {
	case model.ConflictCheckMerge:
		if mergeStrategy == model.MergeFFOnly {
			switch {
			case res.Status == model.ConflictCheckUpToDate:
				return ConflictCheckSummary{Tone: ConflictToneClean, Text: "Already up to date"}
			case res.CanFastForward:
				return ConflictCheckSummary{Tone: ConflictToneClean, Text: "Fast-forward can be done without conflicts"}
			case res.Status == model.ConflictCheckUnavailable && res.Reason != "":
				return ConflictCheckSummary{Tone: ConflictToneWarn, Text: res.Reason}
			default:
				return ConflictCheckSummary{Tone: ConflictToneWarn, Text: "Cannot fast-forward — branches have diverged"}
			}
		}
		switch res.Status {
		case model.ConflictCheckUpToDate:
			return ConflictCheckSummary{Tone: ConflictToneClean, Text: "Already up to date"}
		case model.ConflictCheckClean:
			return ConflictCheckSummary{Tone: ConflictToneClean, Text: "Merge can be done without conflicts"}
		case model.ConflictCheckConflict:
			return conflictWarnSummary("Merge", "", res.ConflictFiles)
		case model.ConflictCheckUnavailable:
			if res.Reason != "" {
				return ConflictCheckSummary{Tone: ConflictToneNeutral, Text: res.Reason}
			}
		}

	case model.ConflictCheckRebase:
		switch res.Status {
		case model.ConflictCheckUpToDate:
			return ConflictCheckSummary{Tone: ConflictToneClean, Text: "Already up to date"}
		case model.ConflictCheckClean:
			if res.CanFastForward {
				return ConflictCheckSummary{Tone: ConflictToneClean, Text: "Rebase can be fast-forwarded without conflicts"}
			}
			if res.CommitCount > 0 {
				return ConflictCheckSummary{
					Tone: ConflictToneClean,
					Text: fmt.Sprintf("Rebase can be done without conflicts (%s)", pluralCount(res.CommitCount, "commit")),
				}
			}
			return ConflictCheckSummary{Tone: ConflictToneClean, Text: "Rebase can be done without conflicts"}
		case model.ConflictCheckConflict:
			return conflictWarnSummary("Rebase", res.ConflictCommit, res.ConflictFiles)
		case model.ConflictCheckUnavailable:
			if res.Reason != "" {
				return ConflictCheckSummary{Tone: ConflictToneNeutral, Text: res.Reason}
			}
		}

	case model.ConflictCheckCherryPick:
		switch res.Status {
		case model.ConflictCheckClean:
			return ConflictCheckSummary{Tone: ConflictToneClean, Text: "Cherry-pick can be done without conflicts"}
		case model.ConflictCheckConflict:
			return conflictWarnSummary("Cherry-pick", "", res.ConflictFiles)
		case model.ConflictCheckUnavailable:
			if res.Reason != "" {
				return ConflictCheckSummary{Tone: ConflictToneNeutral, Text: res.Reason}
			}
		}

	case model.ConflictCheckRevert:
		switch res.Status {
		case model.ConflictCheckClean:
			return ConflictCheckSummary{Tone: ConflictToneClean, Text: "Revert can be done without conflicts"}
		case model.ConflictCheckConflict:
			return conflictWarnSummary("Revert", "", res.ConflictFiles)
		case model.ConflictCheckUnavailable:
			if res.Reason != "" {
				return ConflictCheckSummary{Tone: ConflictToneNeutral, Text: res.Reason}
			}
		}
	}
	return ConflictCheckSummary{}
}

func conflictWarnSummary(verb, commitSHA string, files []string) ConflictCheckSummary {
	var text string
	switch {
	case commitSHA != "" && len(files) > 0:
		text = fmt.Sprintf("%s will result in conflicts at %s (%s)", verb, commitSHA, pluralCount(len(files), "file"))
	case commitSHA != "":
		text = fmt.Sprintf("%s will result in conflicts at %s", verb, commitSHA)
	case len(files) > 0:
		text = fmt.Sprintf("%s will result in conflicts (%s)", verb, pluralCount(len(files), "file"))
	default:
		text = fmt.Sprintf("%s will result in conflicts", verb)
	}
	return ConflictCheckSummary{
		Tone:    ConflictToneWarn,
		Text:    text,
		Files:   files,
		Tooltip: strings.Join(files, "\n"),
	}
}

// FormatConflictFilesInline formats up to maxFiles paths with a "+N more" suffix.
func FormatConflictFilesInline(files []string, maxFiles int) string {
	if len(files) == 0 {
		return ""
	}
	if maxFiles <= 0 || len(files) <= maxFiles {
		return strings.Join(files, ", ")
	}
	return fmt.Sprintf("%s +%d more", strings.Join(files[:maxFiles], ", "), len(files)-maxFiles)
}

func pluralCount(n int, singular string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %ss", n, singular)
}

// CheckGitFlowFinishConflicts runs dry-run merge checks matching gitflow.Service.Finish:
// feature -> develop, or release/hotfix -> production and develop.
func CheckGitFlowFinishConflicts(
	ctx context.Context,
	branchSvc BranchService,
	repoPath string,
	cfg model.GitFlowConfig,
	kind model.GitFlowKind,
	branchName string,
) (model.ConflictCheckResult, error) {
	if branchSvc == nil || repoPath == "" || branchName == "" {
		return model.ConflictCheckResult{Status: model.ConflictCheckUnavailable}, nil
	}
	sourceRef := branchName
	if !strings.HasPrefix(sourceRef, "refs/") {
		sourceRef = "refs/heads/" + sourceRef
	}
	targets := []string{cfg.DevelopBranch}
	if kind == model.FlowRelease || kind == model.FlowHotfix {
		targets = []string{cfg.ProductionBranch, cfg.DevelopBranch}
	}

	var (
		hasConflict    bool
		hasUnavailable bool
		unavailReason  string
		allUpToDate    = true
		conflictFiles  []string
	)
	for _, dst := range targets {
		if strings.TrimSpace(dst) == "" {
			continue
		}
		targetRef := dst
		if !strings.HasPrefix(targetRef, "refs/") {
			targetRef = "refs/heads/" + targetRef
		}
		res, err := branchSvc.CheckConflicts(ctx, repoPath, model.ConflictCheckRequest{
			Kind:      model.ConflictCheckMerge,
			SourceRef: sourceRef,
			TargetRef: targetRef,
		})
		if err != nil {
			return model.ConflictCheckResult{}, err
		}
		if res.Status != model.ConflictCheckUpToDate {
			allUpToDate = false
		}
		switch res.Status {
		case model.ConflictCheckConflict:
			hasConflict = true
			for _, f := range res.ConflictFiles {
				if !slices.Contains(conflictFiles, f) {
					conflictFiles = append(conflictFiles, f)
				}
			}
		case model.ConflictCheckUnavailable:
			hasUnavailable = true
			if unavailReason == "" {
				unavailReason = res.Reason
			}
		}
	}
	switch {
	case hasConflict:
		return model.ConflictCheckResult{Status: model.ConflictCheckConflict, ConflictFiles: conflictFiles}, nil
	case hasUnavailable:
		return model.ConflictCheckResult{Status: model.ConflictCheckUnavailable, Reason: unavailReason}, nil
	case allUpToDate:
		return model.ConflictCheckResult{Status: model.ConflictCheckUpToDate, CanFastForward: true}, nil
	default:
		return model.ConflictCheckResult{Status: model.ConflictCheckClean}, nil
	}
}
