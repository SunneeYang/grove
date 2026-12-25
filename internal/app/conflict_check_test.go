package app

import (
	"context"
	"slices"
	"testing"

	"grove/internal/core/model"
)

func TestSummarizeConflictCheck(t *testing.T) {
	// Loading state.
	if got := SummarizeConflictCheck(model.ConflictCheckMerge, model.MergeDefault, true, nil); got.Tone != ConflictToneLoading || got.Text == "" {
		t.Fatalf("loading = %+v", got)
	}

	// Merge clean vs FF-only diverged vs FF-only linear.
	divergedClean := &model.ConflictCheckResult{Status: model.ConflictCheckClean, CanFastForward: false}
	if got := SummarizeConflictCheck(model.ConflictCheckMerge, model.MergeDefault, false, divergedClean); got.Tone != ConflictToneClean || got.Text != "Merge can be done without conflicts" {
		t.Fatalf("merge default clean = %+v", got)
	}
	if got := SummarizeConflictCheck(model.ConflictCheckMerge, model.MergeFFOnly, false, divergedClean); got.Tone != ConflictToneWarn || got.Text != "Cannot fast-forward — branches have diverged" {
		t.Fatalf("merge ff-only diverged = %+v", got)
	}
	ffClean := &model.ConflictCheckResult{Status: model.ConflictCheckClean, CanFastForward: true}
	if got := SummarizeConflictCheck(model.ConflictCheckMerge, model.MergeFFOnly, false, ffClean); got.Tone != ConflictToneClean || got.Text != "Fast-forward can be done without conflicts" {
		t.Fatalf("merge ff-only clean = %+v", got)
	}

	// Rebase conflict with commit + files.
	rebaseConflict := &model.ConflictCheckResult{
		Status:         model.ConflictCheckConflict,
		CommitCount:    3,
		ConflictCommit: "abc1234",
		ConflictFiles:  []string{"a.go", "b.go", "c.go", "d.go"},
	}
	got := SummarizeConflictCheck(model.ConflictCheckRebase, "", false, rebaseConflict)
	if got.Tone != ConflictToneWarn || got.Text != "Rebase will result in conflicts at abc1234 (4 files)" {
		t.Fatalf("rebase conflict = %+v", got)
	}
	if inline := FormatConflictFilesInline(got.Files, 3); inline != "a.go, b.go, c.go +1 more" {
		t.Fatalf("FormatConflictFilesInline = %q", inline)
	}

	// Unavailable without reason hides cleanly.
	unavail := &model.ConflictCheckResult{Status: model.ConflictCheckUnavailable}
	if got := SummarizeConflictCheck(model.ConflictCheckCherryPick, "", false, unavail); got.Tone != ConflictToneNone || got.Text != "" {
		t.Fatalf("unavailable silent = %+v", got)
	}
}

type fakeConflictBranchSvc struct {
	BranchService
	results map[string]model.ConflictCheckResult
}

func (f *fakeConflictBranchSvc) CheckConflicts(_ context.Context, _ string, req model.ConflictCheckRequest) (model.ConflictCheckResult, error) {
	return f.results[req.TargetRef], nil
}

func TestCheckGitFlowFinishConflicts(t *testing.T) {
	cfg := model.GitFlowConfig{
		Initialized:      true,
		ProductionBranch: "main",
		DevelopBranch:    "develop",
	}
	svc := &fakeConflictBranchSvc{
		results: map[string]model.ConflictCheckResult{
			"refs/heads/main":    {Status: model.ConflictCheckClean},
			"refs/heads/develop": {Status: model.ConflictCheckConflict, ConflictFiles: []string{"app.go"}},
		},
	}
	res, err := CheckGitFlowFinishConflicts(t.Context(), svc, "/repo", cfg, model.FlowRelease, "release/1.0")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != model.ConflictCheckConflict || !slices.Equal(res.ConflictFiles, []string{"app.go"}) {
		t.Fatalf("release finish check = %+v", res)
	}
}
