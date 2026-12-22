package views

import (
	"fmt"
	"testing"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
	"grove/internal/core/model"

	"github.com/egoist/mygo/ui"
)

func sampleTwoRegionConflictDiff(path string, markers int) *model.FileDiff {
	return &model.FileDiff{
		Path: path,
		Conflict: &model.ConflictDiff{
			Code: "UU",
			Ours: model.ConflictSide{
				Label:    "HEAD (onto 111aaaa)",
				ShortSHA: "111aaaa",
				ByteSize: 120,
			},
			Theirs: model.ConflictSide{
				Label:    "222bbbb (replayed)",
				ShortSHA: "222bbbb",
				ByteSize: 128,
			},
			Regions: []model.ConflictRegion{
				{Index: 1, StartRow: 1, EndRow: 1, OursLines: 1, TheirsLines: 1},
				{Index: 2, StartRow: 3, EndRow: 3, OursLines: 1, TheirsLines: 1},
			},
			Rows: []model.ConflictAlignedRow{
				{
					Kind:   "context",
					Ours:   &model.ConflictCell{LineNum: 1, Text: "package main"},
					Theirs: &model.ConflictCell{LineNum: 1, Text: "package main"},
				},
				{
					Kind:        "conflict",
					RegionIndex: 1,
					Ours:        &model.ConflictCell{LineNum: 2, Text: "const version = 1", WordSpans: []model.WordSpan{{Start: 16, End: 17}}},
					Theirs:      &model.ConflictCell{LineNum: 2, Text: "const version = 2", WordSpans: []model.WordSpan{{Start: 16, End: 17}}},
				},
				{
					Kind:   "context",
					Ours:   &model.ConflictCell{LineNum: 3, Text: "func main() {}"},
					Theirs: &model.ConflictCell{LineNum: 3, Text: "func main() {}"},
				},
				{
					Kind:        "conflict",
					RegionIndex: 2,
					Ours:        &model.ConflictCell{LineNum: 4, Text: "// ours tail"},
					Theirs:      &model.ConflictCell{LineNum: 4, Text: "// theirs tail"},
				},
			},
			WorkingMarkers: markers,
		},
	}
}

func TestStage2ThreeStateBannerAndCommitDockAdaptation(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.CommitSubject = "draft subject kept"
	vm.Changes = []model.FileChange{
		{Path: "a.go", Status: "U", ConflictCode: "UU", Staged: false},
		{Path: "b.go", Status: "U", ConflictCode: "DU", Staged: false},
		{Path: "clean.go", Status: "M", Staged: true},
	}
	vm.SelectedFilePath = "a.go"
	vm.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 2)

	// State 1: Blocked Merge (must omit ⋯ Skip menu, show Abort merge…, collapse Commit Dock to Lock Strip).
	vm.OperationState = model.RepoOperationState{
		Kind:           model.OpMerge,
		InProgress:     true,
		HasConflicts:   true,
		ConflictFiles:  []string{"a.go", "b.go"},
		CurrentSHA:     "deadbee",
		CurrentSubject: "merge feature branch",
		OursLabel:      "HEAD (main)",
		TheirsLabel:    "deadbee (incoming)",
	}
	snap := ui.NewSignalFunc(&vm, nil)
	var continued, aborted bool
	var selectedPath string
	var selectedStaged bool
	act := Actions{
		ContinueOperation: func() { continued = true },
		AbortOperation:    func() { aborted = true },
		SkipOperation:     func() { t.Fatal("Merge must not expose Skip") },
		SelectFile:        func(path string, staged bool) { selectedPath, selectedStaged = path, staged },
	}
	tester := ui.NewTester(func() {
		LiveRoot(snap, act, NewSplitState())
	}, 1280, 760)
	tester.Frame()

	if !tester.HasExactText("Merge") || !tester.HasExactText("2 files unresolved") {
		t.Fatal("blocked merge banner missing expected status text")
	}
	if !tester.HasText("deadbee") || !tester.HasText("merge feature branch") {
		t.Fatal("blocked merge banner missing CurrentSHA/CurrentSubject")
	}
	if _, ok := tester.AccessNamed("More operation actions"); ok {
		t.Fatal("OpMerge banner must omit the ⋯ Skip menu")
	}
	if !tester.HasExactText("Abort merge…") {
		t.Fatal("OpMerge banner missing directly visible Abort merge… button")
	}
	if !tester.HasText("Merge in progress · resolve 2 conflicts to continue") {
		t.Fatal("blocked InProgress Commit Dock must collapse into 44px Operation Lock Strip")
	}
	if _, ok := tester.AccessNamed("Commit subject"); ok {
		t.Fatal("Commit subject input must be collapsed during InProgress operation")
	}

	// State 2: Ready Merge (!HasConflicts) -> emerald Ready bar + Review staged link + extra-staged confirm.
	ready := vm
	ready.Changes = []model.FileChange{
		{Path: "a.go", Status: "M", Staged: true},
		{Path: "clean.go", Status: "M", Staged: true},
	}
	ready.OperationState.HasConflicts = false
	ready.OperationState.ConflictFiles = nil
	snap.Set(&ready)
	tester.Frame()

	if !tester.HasExactText("Ready to continue") || !tester.HasExactText("Continue Merge") {
		t.Fatal("ready banner missing Ready to continue / Continue Merge")
	}
	if !tester.HasText("All conflicts resolved · 2 staged files") {
		t.Fatal("ready Commit Dock lock strip missing staged count summary")
	}
	v6Click(t, tester, "Review staged")
	if selectedPath != "a.go" || !selectedStaged {
		t.Fatalf("Review staged selected (%q, %v), want (a.go, true)", selectedPath, selectedStaged)
	}
	// clean.go was NOT in conflictOpFiles, so Continue Merge opens the extra-staged confirmation dialog.
	v6Click(t, tester, "Continue Merge")
	if continued {
		t.Fatal("Continue Merge with extra non-conflict staged file should ask confirmation first")
	}
	if !tester.HasText("Continue Merge with Extra Staged Files?") {
		t.Fatal("expected extra-staged confirmation dialog")
	}
	v6Click(t, tester, "Continue Merge")
	if !continued {
		t.Fatal("confirming extra-staged modal did not call ContinueOperation")
	}

	// Abort confirmation from ready bar.
	v6Click(t, tester, "Abort merge…")
	if aborted {
		t.Fatal("Abort merge… must require confirmation")
	}
	v6Click(t, tester, "Abort Merge")
	if !aborted {
		t.Fatal("confirming Abort Merge modal did not call AbortOperation")
	}

	// State 3: No-Op conflict (!InProgress && HasConflicts, e.g. autostash) -> editable Commit Composer + guardrail + draft preserved!
	noop := vm
	noop.OperationState = model.RepoOperationState{
		InProgress:    false,
		HasConflicts:  true,
		ConflictFiles: []string{"a.go"},
	}
	noop.Changes = []model.FileChange{
		{Path: "a.go", Status: "U", ConflictCode: "UU", Staged: false},
		{Path: "clean.go", Status: "M", Staged: true},
	}
	snap.Set(&noop)
	tester.Frame()

	if !tester.HasExactText("Unresolved conflicts") || !tester.HasText("No operation in progress.") {
		t.Fatal("no-op conflict banner missing neutral copy")
	}
	if tester.HasExactText("Continue") || tester.HasText("Abort ") {
		t.Fatal("no-op conflict banner must have zero Continue/Abort controls")
	}
	if !tester.HasText("1 conflict blocking Commit · resolve above to unlock") {
		t.Fatal("no-op conflict Commit Dock missing 26px guardrail")
	}
	subjectEntry, ok := tester.AccessNamed("Commit subject")
	if !ok {
		t.Fatal("no-op conflict Commit Dock must keep Commit Composer editable")
	}
	if subjectEntry.Value != "draft subject kept" {
		t.Fatalf("CommitSubject draft = %q, want %q", subjectEntry.Value, "draft subject kept")
	}
}

func TestStage2ConflictViewer2WaySummaryDUAndMarkerGuard(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.OperationState = model.RepoOperationState{
		Kind:          model.OpRebase,
		InProgress:    true,
		HasConflicts:  true,
		ConflictFiles: []string{"a.go", "deleted.go"},
		OursLabel:     "HEAD (onto 111aaaa)",
		TheirsLabel:   "222bbbb (replayed)",
	}
	vm.Changes = []model.FileChange{
		{Path: "a.go", Status: "U", ConflictCode: "UU", Staged: false},
		{Path: "deleted.go", Status: "U", ConflictCode: "DU", Staged: false},
	}
	vm.SelectedFilePath = "a.go"
	vm.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 0) // Clean working markers -> promoted Mark Resolved!

	var resolvedPath string
	var resolvedKind model.ConflictResolution
	snap := ui.NewSignalFunc(&vm, nil)
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			ResolveConflict: func(path string, res model.ConflictResolution) {
				resolvedPath, resolvedKind = path, res
			},
		}, splits)
	}, 1280, 760)
	tester.Frame()

	// 2-Letter codes rendered on file tree rows.
	if !tester.HasExactText("UU") || !tester.HasExactText("DU") {
		t.Fatal("file tree missing 2-letter conflict codes UU and DU")
	}
	// Clean working markers promote Mark Resolved directly without confirmation modal.
	if !tester.HasExactText("No markers detected") {
		t.Fatal("missing clean marker indicator when WorkingMarkers == 0")
	}
	if entry, ok := tester.AccessNamed("Mark Resolved"); !ok || entry.Disabled {
		t.Fatalf("Mark Resolved should be enabled when WorkingMarkers == 0: %+v", entry)
	}
	// Region stepper starts at Region 1/2, advances to Region 2/2, survives Summary -> 2-Way toggle.
	if !tester.HasExactText("Region 1/2") {
		t.Fatal("expected initial region stepper Region 1/2")
	}
	v6Click(t, tester, "Next conflict region (⌥↓)")
	if !tester.HasExactText("Region 2/2") {
		t.Fatal("region stepper did not advance to Region 2/2")
	}
	v6Click(t, tester, "Summary")
	if !tester.HasExactText("Clean (0 markers)") || !tester.HasExactText("2 conflict regions") {
		t.Fatal("Summary view missing conflict metadata")
	}
	v6Click(t, tester, "2-Way")
	if !tester.HasExactText("Region 2/2") {
		t.Fatal("switching Summary -> 2-Way did not preserve active region Region 2/2")
	}
	if tester.HasExactText("3-Way") {
		t.Fatal("3-Way must never appear")
	}
	v6Click(t, tester, "Mark Resolved")
	if resolvedPath != "a.go" || resolvedKind != model.ConflictMarkResolved {
		t.Fatalf("clean Mark Resolved = (%q, %q), want (a.go, resolved)", resolvedPath, resolvedKind)
	}

	// DU conflict: Tombstone pane + Delete file… / Keep modified… confirmation flow.
	du := vm
	du.SelectedFilePath = "deleted.go"
	du.CurrentDiff = &model.FileDiff{
		Path: "deleted.go",
		Conflict: &model.ConflictDiff{
			Code: "DU",
			Ours: model.ConflictSide{
				Label:  "HEAD (onto 111aaaa)",
				Absent: true,
			},
			Theirs: model.ConflictSide{
				Label:    "222bbbb (replayed)",
				ShortSHA: "222bbbb",
				ByteSize: 18,
			},
			Regions: []model.ConflictRegion{{Index: 1, StartRow: 0, EndRow: 0, TheirsLines: 1}},
			Rows: []model.ConflictAlignedRow{{
				Kind:        "conflict",
				RegionIndex: 1,
				Ours:        &model.ConflictCell{Spacer: true},
				Theirs:      &model.ConflictCell{LineNum: 1, Text: "kept by theirs"},
			}},
			WorkingMarkers: 0,
		},
	}
	snap.Set(&du)
	tester.Frame()

	if !tester.HasText("Deleted by us / Modified by them") || !tester.HasText("Absent in this version") {
		t.Fatal("DU conflict missing tombstone state")
	}
	if !tester.HasExactText("Delete file…") || !tester.HasExactText("Keep modified…") {
		t.Fatal("DU conflict headers missing Delete file… / Keep modified… actions")
	}
	v6Click(t, tester, "Delete file…")
	v6Click(t, tester, "Delete file")
	if resolvedPath != "deleted.go" || resolvedKind != model.ConflictOurs {
		t.Fatalf("DU Delete file = (%q, %q), want (deleted.go, ours)", resolvedPath, resolvedKind)
	}
}

func TestStage2SidebarGraftRailRollupExplorerBadgeAndShortcuts(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.CommitSubject = "ready commit"
	// Ensure repo has 3 worktrees and starts collapsed to verify rollup badge.
	repo := vm.SelectedRepo
	repo.WorktreeCount = 3
	repo.Worktrees = []model.WorktreeInfo{
		{Path: repo.Path, Branch: "main", IsMain: true},
		{Path: repo.Path + "-wt1", Branch: "feat/conflict", IsMain: false},
		{Path: repo.Path + "-wt2", Branch: "feat/ready", IsMain: false},
	}
	vm.Groups[0].Repos[0] = *repo
	vm.ExpandedRepos = map[string]bool{}
	vm.RepoOperationSummaries = map[string]RepoOperationSummary{
		repo.Path + "-wt1": {Kind: model.OpRebase, InProgress: true, HasConflicts: true, ConflictCount: 2, ConflictKnown: true},
		repo.Path + "-wt2": {Kind: model.OpRebase, InProgress: true, HasConflicts: false, ConflictKnown: true},
	}
	vm.OperationState = model.RepoOperationState{
		Kind:          model.OpRebase,
		InProgress:    true,
		HasConflicts:  true,
		ConflictFiles: []string{"a.go", "b.go"},
	}
	vm.Changes = []model.FileChange{
		{Path: "a.go", Status: "U", ConflictCode: "UU"},
		{Path: "b.go", Status: "U", ConflictCode: "AA"},
		{Path: "normal.go", Status: "M"},
	}
	vm.SelectedFilePath = "a.go"
	vm.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 1)

	var selectedFile string
	var committed bool
	snap := ui.NewSignalFunc(&vm, nil)
	splits := NewSplitState()
	act := Actions{
		SelectFile: func(path string, _ bool) { selectedFile = path },
		Commit:     func() { committed = true },
	}
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snap.Get, act)
		LiveRoot(snap, act, splits)
	}, 1280, 760)
	tester.Frame()

	// Collapsed parent repo shows rollup badge 3wt · !2 (2 linked worktrees have active op/conflict).
	if !tester.HasExactText("3wt · !2") {
		t.Fatal("collapsed parent repo missing rollup badge 3wt · !2")
	}
	// Col 2 Local Changes shows amber !2 conflict badge alongside non-conflict count 1.
	if !tester.HasExactText("!2") {
		t.Fatal("Local Changes nav row missing !2 conflict badge")
	}

	// Expand repo to verify per-worktree badges: rebase · 2 and rebase · ✓.
	expanded := vm
	expanded.ExpandedRepos = map[string]bool{repo.Path: true}
	snap.Set(&expanded)
	tester.Frame()

	if !tester.HasExactText("rebase · 2") {
		t.Fatal("conflicted linked worktree missing amber 'rebase · 2' badge")
	}
	if !tester.HasExactText("rebase · ✓") {
		t.Fatal("ready linked worktree missing green 'rebase · ✓' badge")
	}

	// Shortcuts: Alt+Down / Alt+Up step conflict regions, F7 / Shift+F7 jump conflicted files.
	tester.Key(ui.Alt, ui.KeyDown)
	tester.Frame()
	if !tester.HasExactText("Region 2/2") {
		t.Fatal("Alt+Down did not advance conflict region to Region 2/2")
	}
	tester.Key(ui.Alt, ui.KeyUp)
	tester.Frame()
	if !tester.HasExactText("Region 1/2") {
		t.Fatal("Alt+Up did not step conflict region back to Region 1/2")
	}
	tester.Key(0, ui.KeyF7)
	if selectedFile != "b.go" {
		t.Fatalf("F7 selected %q, want b.go", selectedFile)
	}
	tester.Key(ui.Shift, ui.KeyF7)
	if selectedFile != "b.go" {
		t.Fatalf("Shift+F7 from a.go selected %q, want b.go (wrap)", selectedFile)
	}

	// Strictly preserve Cmd+Enter for Commit when clean (never remapped to Continue/Resolve).
	clean := expanded
	clean.OperationState = model.RepoOperationState{}
	clean.Changes = []model.FileChange{{Path: "normal.go", Status: "M", Staged: true}}
	snap.Set(&clean)
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyEnter)
	if !committed {
		t.Fatal("Cmd+Enter no longer triggers Commit")
	}
}

func TestStage2ReviewP0XYMappingContextMenuAndLegacyFallback(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.OperationState = model.RepoOperationState{
		Kind:          model.OpRebase,
		InProgress:    true,
		HasConflicts:  true,
		ConflictFiles: []string{"a.go", "au.go", "ua.go", "du.go"},
		OursLabel:     "HEAD (onto 111aaaa)",
		TheirsLabel:   "222bbbb (replayed)",
	}
	vm.Changes = []model.FileChange{
		{Path: "a.go", Status: "U", ConflictCode: "UU"},
		{Path: "au.go", Status: "U", ConflictCode: "AU"},
		{Path: "ua.go", Status: "U", ConflictCode: "UA"},
		{Path: "du.go", Status: "U", ConflictCode: "DU"},
	}
	vm.SelectedFilePath = "a.go"
	vm.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 1)

	var resolvedPath string
	var resolvedKind model.ConflictResolution
	snap := ui.NewSignalFunc(&vm, nil)
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			ResolveConflict: func(path string, res model.ConflictResolution) {
				resolvedPath, resolvedKind = path, res
			},
		}, splits)
	}, 1280, 760)
	tester.Frame()

	// P0 #1: Right-click AU file -> Theirs is ABSENT -> must show "Delete file…" (Danger=true), NEVER "Use Theirs…"!
	v6RightClick(t, tester, "au.go")
	v6ChooseMenu(t, tester, "Delete file…")
	dlg := splits.conflictConfirm.Peek()
	if dlg == nil || !dlg.Danger || dlg.Resolution != model.ConflictTheirs || dlg.FilePath != "au.go" {
		t.Fatalf("AU delete dialog = %+v, want Danger=true Theirs au.go", dlg)
	}
	if !tester.HasText("Delete file from working tree and stage removal.") {
		t.Fatal("AU confirmation dialog missing explicit deletion consequence")
	}
	// Cancel is auto-focused (P2): pressing Enter closes safely without invoking ResolveConflict.
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if resolvedPath != "" {
		t.Fatalf("Enter on default-focused Cancel unexpectedly resolved %q", resolvedPath)
	}

	// P0 #1: Right-click UA file -> Ours is ABSENT -> must show "Delete file…" (Danger=true) for Ours!
	v6RightClick(t, tester, "ua.go")
	v6ChooseMenu(t, tester, "Delete file…")
	dlg = splits.conflictConfirm.Peek()
	if dlg == nil || !dlg.Danger || dlg.Resolution != model.ConflictOurs || dlg.FilePath != "ua.go" {
		t.Fatalf("UA delete dialog = %+v, want Danger=true Ours ua.go", dlg)
	}
	v6Click(t, tester, "Delete file")
	if resolvedPath != "ua.go" || resolvedKind != model.ConflictOurs {
		t.Fatalf("UA confirmed resolution = (%q, %q), want (ua.go, ours)", resolvedPath, resolvedKind)
	}

	// P0 #1: Legacy peer DU file with Conflict == nil must still map Ours=Absent -> "Delete file…" in header!
	legacy := vm
	legacy.SelectedFilePath = "du.go"
	legacy.CurrentDiff = &model.FileDiff{Path: "du.go", Status: "U"} // Conflict == nil
	snap.Set(&legacy)
	tester.Frame()
	if !tester.HasExactText("Delete file…") || !tester.HasExactText("Keep modified…") {
		t.Fatal("legacy peer DU file with Conflict == nil must render Delete file… and Keep modified…")
	}
}

func TestStage2ReviewP0LiveMarkerGuardContextMenuReCheck(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.OperationState = model.RepoOperationState{
		Kind:          model.OpRebase,
		InProgress:    true,
		HasConflicts:  true,
		ConflictFiles: []string{"a.go"},
	}
	vm.Changes = []model.FileChange{{Path: "a.go", Status: "U", ConflictCode: "UU"}}
	vm.SelectedFilePath = "a.go"
	vm.DiffRevision = 1
	vm.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 0) // Clean at menu open time

	var resolved bool
	snap := ui.NewSignalFunc(&vm, nil)
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			ResolveConflict: func(string, model.ConflictResolution) { resolved = true },
		}, splits)
	}, 1280, 760)
	tester.Frame()

	// Open context menu while WorkingMarkers == 0 ("Mark Resolved" shown).
	v6RightClick(t, tester, "a.go")

	// Before clicking menu item, update DiffRevision and set WorkingMarkers = 3.
	dirty := vm
	dirty.DiffRevision = 2
	dirty.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 3)
	snap.Set(&dirty)
	tester.Frame()

	// Clicking the previously opened "Mark Resolved" item MUST NOT bypass Marker Guard!
	v6ChooseMenu(t, tester, "Mark Resolved")
	if resolved {
		t.Fatal("stale Mark Resolved menu item bypassed Marker Guard when WorkingMarkers changed 0 -> 3")
	}
	dlg := splits.conflictConfirm.Peek()
	if dlg == nil || !dlg.Danger || dlg.Title != "Stage File with Markers?" {
		t.Fatalf("expected Stage File with Markers? confirmation modal, got %+v", dlg)
	}
}

func TestStage2ReviewP0ConfirmDriftAutoCloseAndLiveContinueCheck(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.OperationState = model.RepoOperationState{
		Kind:          model.OpRebase,
		InProgress:    true,
		HasConflicts:  true,
		ConflictFiles: []string{"a.go"},
		CurrentSHA:    "111aaaa",
	}
	vm.Changes = []model.FileChange{
		{Path: "a.go", Status: "U", ConflictCode: "UU"},
	}
	vm.SelectedFilePath = "a.go"
	vm.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 1)
	vm.CurrentDiff.Conflict.Ours.BlobOID = "blob-ours-1"
	vm.CurrentDiff.Conflict.Theirs.BlobOID = "blob-theirs-1"

	var aborted, continued bool
	snap := ui.NewSignalFunc(&vm, nil)
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			AbortOperation:    func() { aborted = true },
			ContinueOperation: func() { continued = true },
			ResolveConflict:   func(string, model.ConflictResolution) {},
		}, splits)
	}, 1280, 760)
	tester.Frame()

	// P0 #3: Open Abort Rebase modal, mutate snapshot to OpMerge with new SHA -> modal auto-closes!
	v6Click(t, tester, "Abort rebase…")
	if splits.conflictConfirm.Peek() == nil {
		t.Fatal("Abort rebase… did not open confirmation modal")
	}
	drifted := vm
	drifted.OperationState.Kind = model.OpMerge
	drifted.OperationState.CurrentSHA = "999zzzz"
	snap.Set(&drifted)
	tester.Frame()
	if splits.conflictConfirm.Peek() != nil {
		t.Fatal("confirmation modal did not auto-close after operation drifted from Rebase to Merge")
	}
	if aborted {
		t.Fatal("drifted modal must not invoke AbortOperation")
	}

	// P0 #3 file blob drift: open Use Theirs… modal, change Theirs.BlobOID -> modal auto-closes!
	v6Click(t, tester, "Use Theirs…")
	if splits.conflictConfirm.Peek() == nil {
		t.Fatal("Use Theirs… did not open confirmation modal")
	}
	blobDrift := drifted
	blobDrift.DiffRevision = 5
	blobDrift.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 1)
	blobDrift.CurrentDiff.Conflict.Ours.BlobOID = "blob-ours-1"
	blobDrift.CurrentDiff.Conflict.Theirs.BlobOID = "blob-theirs-2"
	snap.Set(&blobDrift)
	tester.Frame()
	if splits.conflictConfirm.Peek() != nil {
		t.Fatal("file resolution confirmation modal did not auto-close after blob OID changed")
	}

	// P0 #4: Blocked -> Ready with only a.go staged, then add extra.go staged -> Continue MUST confirm!
	ready1 := blobDrift
	ready1.OperationState.HasConflicts = false
	ready1.OperationState.ConflictFiles = nil
	ready1.ChangesRevision = 10
	ready1.StagedChangeCount = 1
	ready1.Changes = []model.FileChange{{Path: "a.go", Status: "M", Staged: true}}
	snap.Set(&ready1)
	tester.Frame()

	// Publish new snapshot with extra.go staged WITHOUT changing ConflictBanner's key fields.
	ready2 := ready1
	ready2.ChangesRevision = 11
	ready2.StagedChangeCount = 2
	ready2.Changes = []model.FileChange{
		{Path: "a.go", Status: "M", Staged: true},
		{Path: "extra.go", Status: "M", Staged: true},
	}
	snap.Set(&ready2)
	tester.Frame()

	v6Click(t, tester, "Continue Merge")
	if continued {
		t.Fatal("Continue Merge skipped extra-staged confirmation when extra.go was staged after Ready")
	}
	dlg := splits.conflictConfirm.Peek()
	if dlg == nil || dlg.Kind != confirmContinueExtra || !tester.HasText("extra.go") {
		t.Fatalf("expected extra-staged confirmation listing extra.go, got %+v", dlg)
	}
	v6Click(t, tester, "Continue Merge")
	if !continued {
		t.Fatal("confirming extra-staged modal did not invoke ContinueOperation")
	}
}

func TestStage2ReviewP0ResponsiveBounds960And1280(t *testing.T) {
	for _, tc := range []struct {
		name    string
		width   float32
		markers int
		action  string
	}{
		{"960_blocked", 960, 2, "Stage with markers…"},
		{"960_clean", 960, 0, "Mark Resolved"},
		{"1280_blocked", 1280, 2, "Stage with markers…"},
		{"1280_clean", 1280, 0, "Mark Resolved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vm := sampleViewModel()
			vm.Config = config.Default()
			vm.Config.External.Editor = "Cursor"
			vm.MiddleTab = TabChanges
			vm.OperationState = model.RepoOperationState{
				Kind:           model.OpRebase,
				InProgress:     true,
				HasConflicts:   true,
				ConflictFiles:  []string{"a.go", "b.go"},
				CurrentSHA:     "2ed727e",
				CurrentSubject: "Resolve conflicts cleanly",
				OursLabel:      "HEAD (onto 12bce09)",
				TheirsLabel:    "2ed727e (replayed commit)",
			}
			vm.RebaseStep, vm.RebaseTotal = 3, 7
			vm.Changes = []model.FileChange{
				{Path: "a.go", Status: "U", ConflictCode: "UU"},
				{Path: "b.go", Status: "U", ConflictCode: "AU"},
			}
			vm.SelectedFilePath = "a.go"
			vm.CurrentDiff = sampleTwoRegionConflictDiff("a.go", tc.markers)

			var resolved bool
			snap := ui.NewSignalFunc(&vm, nil)
			splits := NewSplitState()
			tester := ui.NewTester(func() {
				LiveRoot(snap, Actions{
					ResolveConflict: func(string, model.ConflictResolution) { resolved = true },
				}, splits)
			}, tc.width, 600)
			// Run two frames so OnWidth layout signals settle.
			tester.Frame()
			tester.Frame()

			entry, ok := tester.AccessNamed(tc.action)
			if !ok {
				t.Fatalf("missing action %q at width %.0f", tc.action, tc.width)
			}
			b := entry.Bounds
			if b.W <= 0 || b.H <= 0 || b.X < 0 || b.X+b.W > tc.width {
				t.Fatalf("%q bounds %+v clipped outside viewport width %.0f", tc.action, b, tc.width)
			}
			// Click by real coordinates!
			tester.ClickAt(b.Center())
			tester.Frame()
			if tc.markers == 0 {
				if !resolved {
					t.Fatalf("coordinate click on %q did not resolve clean conflict", tc.action)
				}
			} else {
				if splits.conflictConfirm.Peek() == nil {
					t.Fatalf("coordinate click on %q did not open confirmation modal", tc.action)
				}
				// Close modal before verifying column headers.
				splits.conflictConfirm.Set(nil)
				tester.Frame()
			}

			// Verify column headers: Use Ours… / Use Theirs… stay inside viewport and do NOT overlap title text!
			for _, pair := range [][2]string{{"Ours", "Use Ours…"}, {"Theirs", "Use Theirs…"}} {
				btnEntry, ok := tester.AccessNamed(pair[1])
				if !ok {
					t.Fatalf("missing header button %q", pair[1])
				}
				bb := btnEntry.Bounds
				if bb.W <= 0 || bb.H <= 0 || bb.X+bb.W > tc.width {
					t.Fatalf("header button %q bounds %+v clipped outside %.0f", pair[1], bb, tc.width)
				}
				titleBox, ok := tester.Find(pair[0])
				if !ok || titleBox.W <= 10 || titleBox.H <= 0 || titleBox.X+titleBox.W > tc.width {
					t.Fatalf("column title %q missing or zero-width/clipped (%+v) at width %.0f", pair[0], titleBox, tc.width)
				}
				overlap := titleBox.X < bb.X+bb.W && titleBox.X+titleBox.W > bb.X &&
					titleBox.Y < bb.Y+bb.H && titleBox.Y+titleBox.H > bb.Y
				if overlap {
					t.Fatalf("column title %q (%+v) overlaps button %q (%+v) at width %.0f", pair[0], titleBox, pair[1], bb, tc.width)
				}
			}
		})
	}
}

func TestStage2ReviewV2P0UnselectedDriftAndStrictOIDGuard(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.OperationState = model.RepoOperationState{
		Kind:          model.OpRebase,
		InProgress:    true,
		HasConflicts:  true,
		ConflictFiles: []string{"a.go", "b.go"},
		CurrentSHA:    "111aaaa",
	}
	vm.Changes = []model.FileChange{
		{Path: "a.go", Status: "U", ConflictCode: "UU"},
		{Path: "b.go", Status: "U", ConflictCode: "UU"},
	}
	vm.ChangesRevision = 1
	vm.SelectedFilePath = "a.go"
	vm.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 1)
	vm.CurrentDiff.Conflict.Ours.BlobOID = "ours-oid-1"
	vm.CurrentDiff.Conflict.Theirs.BlobOID = "theirs-oid-1"

	var writes int
	snap := ui.NewSignalFunc(&vm, nil)
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			ResolveConflict: func(string, model.ConflictResolution) { writes++ },
		}, splits)
	}, 1280, 760)
	tester.Frame()

	// (a1) Unselected b.go (UU -> AU) while Use Theirs… confirmation modal is already open -> auto-closes, 0 writes!
	v6RightClick(t, tester, "b.go")
	v6ChooseMenu(t, tester, "Use Theirs…")
	if splits.conflictConfirm.Peek() == nil {
		t.Fatal("Use Theirs… on b.go did not open confirmation modal")
	}
	driftedAU := vm
	driftedAU.ChangesRevision = 2
	driftedAU.Changes = []model.FileChange{
		{Path: "a.go", Status: "U", ConflictCode: "UU"},
		{Path: "b.go", Status: "U", ConflictCode: "AU"},
	}
	snap.Set(&driftedAU)
	tester.Frame()
	if splits.conflictConfirm.Peek() != nil {
		t.Fatal("unselected b.go UU -> AU drift did not auto-close Use Theirs… confirmation modal")
	}

	// (a2) Open context menu on UU b.go, mutate b.go to AU BEFORE clicking menu item -> refuses stale item, 0 writes!
	resetUU := vm
	resetUU.ChangesRevision = 3
	snap.Set(&resetUU)
	tester.Frame()
	v6RightClick(t, tester, "b.go")
	driftedMenu := resetUU
	driftedMenu.ChangesRevision = 4
	driftedMenu.Changes = []model.FileChange{
		{Path: "a.go", Status: "U", ConflictCode: "UU"},
		{Path: "b.go", Status: "U", ConflictCode: "AU"},
	}
	snap.Set(&driftedMenu)
	tester.Frame()
	v6ChooseMenu(t, tester, "Use Theirs…")
	if splits.conflictConfirm.Peek() != nil || writes != 0 {
		t.Fatalf("stale UU menu item on AU b.go should not open or write: dlg=%+v writes=%d", splits.conflictConfirm.Peek(), writes)
	}

	// (b) Selected a.go with known OIDs: CurrentDiff nil, switched file, or OID emptied -> auto-closes, 0 writes!
	for _, tc := range []struct {
		name   string
		mutate func(*ViewModel)
	}{
		{"diff_nil", func(m *ViewModel) { m.CurrentDiff = nil; m.DiffRevision++ }},
		{"diff_switched", func(m *ViewModel) {
			m.SelectedFilePath = "b.go"
			m.CurrentDiff = sampleTwoRegionConflictDiff("b.go", 1)
			m.DiffRevision++
		}},
		{"oid_emptied", func(m *ViewModel) {
			d := sampleTwoRegionConflictDiff("a.go", 1)
			d.Conflict.Ours.BlobOID = ""
			d.Conflict.Theirs.BlobOID = "theirs-oid-1"
			m.CurrentDiff = d
			m.DiffRevision++
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := vm
			base.ChangesRevision++
			base.DiffRevision++
			snap.Set(&base)
			tester.Frame()
			v6Click(t, tester, "Use Theirs…")
			if splits.conflictConfirm.Peek() == nil {
				t.Fatalf("[%s] Use Theirs… did not open confirmation modal", tc.name)
			}
			next := base
			tc.mutate(&next)
			snap.Set(&next)
			tester.Frame()
			if splits.conflictConfirm.Peek() != nil {
				t.Fatalf("[%s] confirmation modal did not auto-close on OID/diff loss", tc.name)
			}
			if writes != 0 {
				t.Fatalf("[%s] unexpected write callback (%d)", tc.name, writes)
			}
		})
	}

	// (c1) Open context menu on a.go with known OIDs -> clear/switch CurrentDiff or empty OID BEFORE clicking Use Theirs… -> zero dialog/writes!
	for _, tc := range []struct {
		name   string
		mutate func(*ViewModel)
	}{
		{"menu_diff_nil", func(m *ViewModel) { m.CurrentDiff = nil; m.DiffRevision++ }},
		{"menu_diff_switched", func(m *ViewModel) {
			m.SelectedFilePath = "b.go"
			m.CurrentDiff = sampleTwoRegionConflictDiff("b.go", 1)
			m.DiffRevision++
		}},
		{"menu_oid_emptied", func(m *ViewModel) {
			d := sampleTwoRegionConflictDiff("a.go", 1)
			d.Conflict.Ours.BlobOID = ""
			d.Conflict.Theirs.BlobOID = "theirs-oid-1"
			m.CurrentDiff = d
			m.DiffRevision++
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := vm
			base.ChangesRevision++
			base.DiffRevision++
			snap.Set(&base)
			tester.Frame()
			v6RightClick(t, tester, "a.go")
			next := base
			tc.mutate(&next)
			snap.Set(&next)
			tester.Frame()
			v6ChooseMenu(t, tester, "Use Theirs…")
			if splits.conflictConfirm.Peek() != nil || writes != 0 {
				t.Fatalf("[%s] stale menu Use Theirs… opened dialog or wrote: dlg=%+v writes=%d", tc.name, splits.conflictConfirm.Peek(), writes)
			}
		})
	}

	// (c2) Open context menu on a.go with WorkingMarkers == 0 & known OIDs -> change OID keeping WorkingMarkers == 0 -> click Mark Resolved -> zero writes!
	t.Run("menu_mark_resolved_oid_changed", func(t *testing.T) {
		clean1 := vm
		clean1.ChangesRevision++
		clean1.DiffRevision++
		clean1.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 0)
		clean1.CurrentDiff.Conflict.Ours.BlobOID = "ours-clean-1"
		clean1.CurrentDiff.Conflict.Theirs.BlobOID = "theirs-clean-1"
		snap.Set(&clean1)
		tester.Frame()

		v6RightClick(t, tester, "a.go")
		clean2 := clean1
		clean2.DiffRevision++
		clean2.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 0)
		clean2.CurrentDiff.Conflict.Ours.BlobOID = "ours-clean-2"
		clean2.CurrentDiff.Conflict.Theirs.BlobOID = "theirs-clean-1"
		snap.Set(&clean2)
		tester.Frame()

		v6ChooseMenu(t, tester, "Mark Resolved")
		if splits.conflictConfirm.Peek() != nil || writes != 0 {
			t.Fatalf("stale Mark Resolved after OID change should not open dialog or write: dlg=%+v writes=%d", splits.conflictConfirm.Peek(), writes)
		}
	})
}

func TestStage2ReviewV2P0Font18AndDU960VisibleBounds(t *testing.T) {
	assertInViewport := func(t *testing.T, width float32, label string, r ui.Rect) {
		t.Helper()
		if r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > width+0.5 {
			t.Fatalf("%q rect %+v is zero-sized or clipped outside viewport width %.0f", label, r, width)
		}
	}

	// 1. UIFontSize=18, MonoFontSize=10 at 960x600 and 1280x600 with OpenFileExternal bound.
	for _, width := range []float32{960, 1280} {
		t.Run(fmt.Sprintf("font18_w%.0f", width), func(t *testing.T) {
			vm := sampleViewModel()
			vm.Config = config.Default()
			vm.Config.External.Editor = "Cursor"
			vm.UIFontSize = 18
			vm.MonoFontSize = 10
			vm.MiddleTab = TabChanges
			vm.OperationState = model.RepoOperationState{
				Kind:           model.OpRebase,
				InProgress:     true,
				HasConflicts:   true,
				ConflictFiles:  []string{"a.go", "b.go"},
				CurrentSHA:     "2ed727e",
				CurrentSubject: "Resolve conflicts cleanly",
				OursLabel:      "HEAD (onto 12bce09)",
				TheirsLabel:    "2ed727e (replayed commit)",
			}
			vm.RebaseStep, vm.RebaseTotal = 3, 7
			vm.Changes = []model.FileChange{
				{Path: "a.go", Status: "U", ConflictCode: "UU"},
				{Path: "b.go", Status: "U", ConflictCode: "UU"},
			}
			vm.SelectedFilePath = "a.go"
			vm.CurrentDiff = sampleTwoRegionConflictDiff("a.go", 2)

			var openedFile string
			snap := ui.NewSignalFunc(&vm, nil)
			splits := NewSplitState()
			tester := ui.NewTester(func() {
				LiveRoot(snap, Actions{
					AbortOperation:   func() {},
					SkipOperation:    func() {},
					ResolveConflict:  func(string, model.ConflictResolution) {},
					OpenFileExternal: func(path string) { openedFile = path },
				}, splits)
			}, width, 600)
			tester.Frame()

			// Abort rebase… must stay strictly inside viewport!
			abortEntry, ok := tester.AccessNamed("Abort rebase…")
			if !ok {
				t.Fatal("missing Abort rebase… button")
			}
			assertInViewport(t, width, "Abort rebase…", abortEntry.Bounds)

			// More conflict actions (⋯) must stay strictly inside viewport and open editor menu!
			moreEntry, ok := tester.AccessNamed("More conflict actions")
			if !ok {
				t.Fatal("missing More conflict actions button")
			}
			assertInViewport(t, width, "More conflict actions", moreEntry.Bounds)
			tester.ClickAt(moreEntry.Bounds.Center())
			tester.Frame()
			v6ChooseMenu(t, tester, "Open in Cursor")
			if openedFile != "a.go" {
				t.Fatalf("Open in Cursor via More conflict actions opened %q, want a.go", openedFile)
			}

			// At 1280x600 with font 18, Stage with markers… is directly visible and must fit strictly inside viewport!
			if width >= 1280 {
				stageEntry, ok := tester.AccessNamed("Stage with markers…")
				if !ok {
					t.Fatal("missing Stage with markers… at 1280x600 font 18")
				}
				assertInViewport(t, width, "Stage with markers…", stageEntry.Bounds)
			}

			// Ours and Theirs column titles must BOTH have visible non-zero width (> 15px) and zero overlap with buttons!
			for _, pair := range [][2]string{{"Ours", "Use Ours…"}, {"Theirs", "Use Theirs…"}} {
				titleBox, ok := tester.Find(pair[0])
				if !ok {
					t.Fatalf("missing column title %q", pair[0])
				}
				assertInViewport(t, width, pair[0], titleBox)
				if titleBox.W < 16 {
					t.Fatalf("column title %q width %.1f collapsed", pair[0], titleBox.W)
				}
				btnEntry, ok := tester.AccessNamed(pair[1])
				if !ok {
					t.Fatalf("missing column button %q", pair[1])
				}
				assertInViewport(t, width, pair[1], btnEntry.Bounds)
				overlap := titleBox.X < btnEntry.Bounds.X+btnEntry.Bounds.W && titleBox.X+titleBox.W > btnEntry.Bounds.X &&
					titleBox.Y < btnEntry.Bounds.Y+btnEntry.Bounds.H && titleBox.Y+titleBox.H > btnEntry.Bounds.Y
				if overlap {
					t.Fatalf("column title %q (%+v) overlaps %q (%+v)", pair[0], titleBox, pair[1], btnEntry.Bounds)
				}
			}
		})
	}

	// 2. DU conflict at 960x600 default font: Theirs must render full readable title (NOT "…") with zero overlap!
	t.Run("du_960_default", func(t *testing.T) {
		vm := sampleViewModel()
		vm.Config = config.Default()
		vm.Config.External.Editor = "Cursor"
		vm.MiddleTab = TabChanges
		vm.OperationState = model.RepoOperationState{
			Kind:          model.OpRebase,
			InProgress:    true,
			HasConflicts:  true,
			ConflictFiles: []string{"a.go"},
			OursLabel:     "HEAD (onto 12bce09)",
			TheirsLabel:   "2ed727e (replayed)",
		}
		vm.Changes = []model.FileChange{{Path: "a.go", Status: "U", ConflictCode: "DU"}}
		vm.SelectedFilePath = "a.go"
		vm.CurrentDiff = &model.FileDiff{
			Path: "a.go",
			Conflict: &model.ConflictDiff{
				Code:    "DU",
				Ours:    model.ConflictSide{Absent: true},
				Theirs:  model.ConflictSide{ShortSHA: "2ed727e", ByteSize: 40},
				Regions: []model.ConflictRegion{{Index: 1, StartRow: 0, EndRow: 0, TheirsLines: 1}},
				Rows: []model.ConflictAlignedRow{{
					Kind: "conflict", RegionIndex: 1,
					Ours:   &model.ConflictCell{Spacer: true},
					Theirs: &model.ConflictCell{LineNum: 1, Text: "package main"},
				}},
				WorkingMarkers: 2,
			},
		}
		snap := ui.NewSignalFunc(&vm, nil)
		tester := ui.NewTester(func() {
			LiveRoot(snap, Actions{
				AbortOperation:   func() {},
				ResolveConflict:  func(string, model.ConflictResolution) {},
				OpenFileExternal: func(string) {},
			}, NewSplitState())
		}, 960, 600)
		tester.Frame()

		for _, pair := range [][2]string{{"Ours", "Delete file…"}, {"Theirs", "Keep modified…"}} {
			titleBox, ok := tester.Find(pair[0])
			if !ok {
				t.Fatalf("missing DU column title %q at 960x600", pair[0])
			}
			assertInViewport(t, 960, pair[0], titleBox)
			if titleBox.W < 24 {
				t.Fatalf("DU column title %q width %.1f too narrow (clipped to ellipsis)", pair[0], titleBox.W)
			}
			btnEntry, ok := tester.AccessNamed(pair[1])
			if !ok {
				t.Fatalf("missing DU button %q at 960x600", pair[1])
			}
			assertInViewport(t, 960, pair[1], btnEntry.Bounds)
		}
	})
}

func TestStage2ReviewP1ReactiveLabelsOneSidedScrollGapCollapseAmendAndKindOnlySidebar(t *testing.T) {
	// 1. P1 #1 Reactive OursLabel/TheirsLabel update without resetting scroll + P1 #2 Gap expand & re-collapse.
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.OperationState = model.RepoOperationState{
		Kind:          model.OpRebase,
		InProgress:    true,
		HasConflicts:  true,
		ConflictFiles: []string{"long.go"},
		OursLabel:     "HEAD (initial)",
		TheirsLabel:   "abc1234 (initial)",
	}
	vm.Changes = []model.FileChange{{Path: "long.go", Status: "U", ConflictCode: "UU"}}
	vm.SelectedFilePath = "long.go"
	rows := make([]model.ConflictAlignedRow, 0, 26)
	rows = append(rows, model.ConflictAlignedRow{
		Kind: "conflict", RegionIndex: 1,
		Ours:   &model.ConflictCell{LineNum: 1, Text: "ours-top"},
		Theirs: &model.ConflictCell{LineNum: 1, Text: "theirs-top"},
	})
	for i := 2; i <= 25; i++ {
		line := fmt.Sprintf("ctx-line-%02d", i)
		rows = append(rows, model.ConflictAlignedRow{
			Kind:   "context",
			Ours:   &model.ConflictCell{LineNum: i, Text: line},
			Theirs: &model.ConflictCell{LineNum: i, Text: line},
		})
	}
	rows = append(rows, model.ConflictAlignedRow{
		Kind: "conflict", RegionIndex: 2,
		Ours:   &model.ConflictCell{LineNum: 26, Text: "ours-bot"},
		Theirs: &model.ConflictCell{LineNum: 26, Text: "theirs-bot"},
	})
	vm.CurrentDiff = &model.FileDiff{
		Path: "long.go",
		Conflict: &model.ConflictDiff{
			Code:    "UU",
			Ours:    model.ConflictSide{ShortSHA: "111aaaa"},
			Theirs:  model.ConflictSide{ShortSHA: "222bbbb"},
			Regions: []model.ConflictRegion{{Index: 1, StartRow: 0, EndRow: 0}, {Index: 2, StartRow: 25, EndRow: 25}},
			Rows:    rows,
		},
	}

	snap := ui.NewSignalFunc(&vm, nil)
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			ResolveConflict: func(string, model.ConflictResolution) {},
		}, splits)
	}, 1280, 760)
	tester.Frame()

	// Async label update reflects in headers AND confirmation modal without remounting!
	updated := vm
	updated.OperationState.OursLabel = "HEAD (onto refreshed)"
	updated.OperationState.TheirsLabel = "deadbee (refreshed)"
	snap.Set(&updated)
	tester.Frame()
	if !tester.HasText("HEAD (onto refreshed)") || !tester.HasText("deadbee (refreshed)") {
		t.Fatal("async OursLabel/TheirsLabel updates did not reflect in 2-Way headers")
	}

	// P1 #2: Expand context gap -> Collapse button appears -> clicking re-collapses!
	v6Click(t, tester, "⋮ Show 18 unchanged lines")
	if !tester.HasExactText("⌃ Collapse 18 unchanged lines") {
		t.Fatal("expanded context gap missing reverse Collapse button")
	}
	v6Click(t, tester, "⌃ Collapse 18 unchanged lines")
	if !tester.HasExactText("⋮ Show 18 unchanged lines") {
		t.Fatal("clicking Collapse did not re-fold unchanged context lines")
	}

	// P1 #2: Single-sided DU scroll preservation across Summary round-trip!
	duRows := make([]model.ConflictAlignedRow, 120)
	for i := range duRows {
		duRows[i] = model.ConflictAlignedRow{
			Kind: "conflict", RegionIndex: 1,
			Ours:   &model.ConflictCell{Spacer: true},
			Theirs: &model.ConflictCell{LineNum: i + 1, Text: fmt.Sprintf("THEIR%03d content", i)},
		}
	}
	duVM := updated
	duVM.SelectedFilePath = "du120.go"
	duVM.Changes = []model.FileChange{{Path: "du120.go", Status: "U", ConflictCode: "DU"}}
	duVM.OperationState.ConflictFiles = []string{"du120.go"}
	duVM.CurrentDiff = &model.FileDiff{
		Path: "du120.go",
		Conflict: &model.ConflictDiff{
			Code:    "DU",
			Ours:    model.ConflictSide{Absent: true},
			Theirs:  model.ConflictSide{ShortSHA: "222bbbb"},
			Regions: []model.ConflictRegion{{Index: 1, StartRow: 0, EndRow: 119, TheirsLines: 120}},
			Rows:    duRows,
		},
	}
	snap.Set(&duVM)
	tester.Frame()
	if box, ok := tester.Find("THEIR000 content"); ok {
		tester.Scroll(box.Center(), 0, 600)
		tester.Frame()
	} else {
		t.Fatal("missing initial THEIR000 content row in DU list")
	}
	v6Click(t, tester, "Summary")
	v6Click(t, tester, "2-Way")
	if splits.conflictScrollRow.Peek() == 0 {
		t.Fatal("single-sided DU list did not persist non-zero scrollRow across Summary round-trip")
	}
	if tester.HasText("THEIR000 content") {
		t.Fatal("single-sided DU list jumped back to THEIR000 after Summary round-trip")
	}

	// P1 #3: Autostash (!InProgress && HasConflicts) disables Amend checkbox and rejects SetAmend(true)!
	var amendCalled bool
	autoVM := sampleViewModel()
	autoVM.MiddleTab = TabChanges
	autoVM.OperationState = model.RepoOperationState{InProgress: false, HasConflicts: true, ConflictFiles: []string{"a.go"}}
	autoVM.Changes = []model.FileChange{{Path: "a.go", Status: "U", ConflictCode: "UU"}}
	// P1 #4: Kind-only RepoOperations (without ConflictKnown summary) must NOT show green Ready ✓!
	repo := autoVM.SelectedRepo
	repo.WorktreeCount = 2
	repo.Worktrees = []model.WorktreeInfo{
		{Path: repo.Path, Branch: "main", IsMain: true},
		{Path: repo.Path + "-kindonly", Branch: "feat/kindonly", IsMain: false},
	}
	autoVM.Groups[0].Repos[0] = *repo
	autoVM.ExpandedRepos = map[string]bool{repo.Path: true}
	autoVM.RepoOperations = map[string]model.RepoOperationKind{
		repo.Path + "-kindonly": model.OpRebase,
	}
	autoVM.RepoOperationSummaries = nil
	autoSnap := ui.NewSignalFunc(&autoVM, nil)
	autoTester := ui.NewTester(func() {
		LiveRoot(autoSnap, Actions{
			SetAmend: func(v bool) {
				if v {
					amendCalled = true
				}
			},
		}, NewSplitState())
	}, 1280, 760)
	autoTester.Frame()

	amendEntry, ok := autoTester.AccessNamed("Amend")
	if !ok || !amendEntry.Disabled {
		t.Fatalf("Amend checkbox must be disabled during non-in-progress conflict: ok=%v entry=%+v", ok, amendEntry)
	}
	autoTester.ClickAt(amendEntry.Bounds.Center())
	autoTester.Frame()
	if amendCalled {
		t.Fatal("clicking disabled Amend during conflict triggered SetAmend(true)")
	}
	if autoTester.HasExactText("rebase · ✓") {
		t.Fatal("kind-only RepoOperations without ConflictKnown summary must not render green Ready 'rebase · ✓'")
	}
	if !autoTester.HasExactText("rebase") {
		t.Fatal("kind-only RepoOperations worktree missing neutral/amber 'rebase' badge")
	}

	// P2: Standalone diffView without SplitState disables confirmation-requiring actions instead of executing directly.
	var directResolved bool
	standaloneTester := ui.NewTester(func() {
		p := theme.ForAppearance(true)
		diffView(p, vm, Actions{
			ResolveConflict: func(string, model.ConflictResolution) { directResolved = true },
		}, func() *ViewModel { return &vm }, ui.NewSignal(""), ui.NewSignal(0), ui.NewSignalFunc(map[int]gapExpansion{}, nil), ui.NewSignal(diffContextState{}))
	}, 1280, 600)
	standaloneTester.Frame()
	if entry, ok := standaloneTester.AccessNamed("Use Ours…"); !ok || !entry.Disabled {
		t.Fatalf("standalone diffView without SplitState must disable Use Ours…: ok=%v entry=%+v", ok, entry)
	}
	if directResolved {
		t.Fatal("standalone diffView executed resolution without confirmation")
	}
}

func TestRebaseAbortClickableUnderErrorToastAndBackgroundReload(t *testing.T) {
	baseVM := func() ViewModel {
		vm := sampleViewModel()
		vm.UIFontSize = 13
		vm.MonoFontSize = 13
		vm.MiddleTab = TabChanges
		vm.OperationState = model.RepoOperationState{
			Kind:           model.OpRebase,
			InProgress:     true,
			HasConflicts:   true,
			ConflictFiles:  []string{"report.xlsx"},
			CurrentSHA:     "2ed727e",
			CurrentSubject: "Update quarterly workbook",
			OntoSHA:        "12bce09",
			HeadName:       "main",
			OursLabel:      "HEAD (onto 12bce09)",
			TheirsLabel:    "2ed727e (replayed)",
		}
		vm.RebaseStep, vm.RebaseTotal = 1, 1
		vm.Changes = []model.FileChange{
			{Path: "report.xlsx", Status: "U", ConflictCode: "UU", IsBinary: true},
		}
		vm.SelectedFilePath = "report.xlsx"
		vm.CurrentDiff = &model.FileDiff{
			Kind:     model.DiffKindTable,
			Path:     "report.xlsx",
			Status:   "U",
			IsBinary: true,
			Conflict: &model.ConflictDiff{
				Code:        "UU",
				SummaryOnly: true,
				Ours:        model.ConflictSide{Label: "HEAD (onto 12bce09)", ByteSize: 4096, IsBinary: true, BlobOID: "ours-xlsx"},
				Theirs:      model.ConflictSide{Label: "2ed727e (replayed)", ByteSize: 4096, IsBinary: true, BlobOID: "theirs-xlsx"},
			},
		}
		vm.Toast = &ToastMessage{
			ID:     1,
			Kind:   ToastError,
			Text:   "pull has unresolved conflicts in 1 file(s)",
			Detail: "git -c core.editor=true pull --rebase --autostash",
		}
		return vm
	}

	t.Run("error-toast-does-not-occlude-abort-button", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			bar  ui.TitleBar
		}{
			{"default-titlebar", ui.TitleBar{}},
			{"macos-tall-titlebar-66", ui.TitleBar{Height: 66, Left: 79, Bottom: 33, ControlsLeft: 19}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				vm := baseVM()
				var aborted bool
				snap := ui.NewSignalFunc(&vm, nil)
				splits := NewSplitState()
				tester := ui.NewTester(func() {
					LiveRoot(snap, Actions{
						AbortOperation: func() { aborted = true },
						SkipOperation:  func() {},
						DismissToast:   func() {},
					}, splits)
				}, 1440, 840)
				tester.SetTitleBar(tc.bar)
				tester.Frame()

				abortEntry, ok := tester.AccessNamed("Abort rebase…")
				if !ok {
					t.Fatal("missing Abort rebase… button")
				}
				toastText, ok := tester.Find(vm.Toast.Text)
				if !ok {
					t.Fatal("missing error toast text")
				}
				dismiss, ok := tester.Find("Dismiss")
				if !ok {
					t.Fatal("missing toast Dismiss button")
				}
				details, ok := tester.Find("Details")
				if !ok {
					t.Fatal("missing toast Details button")
				}
				toastRect := ui.Rect{
					X: toastText.X - 30,
					Y: toastText.Y - 12,
					W: (dismiss.X + dismiss.W + 12) - (toastText.X - 30),
					H: (details.Y + details.H + 12) - (toastText.Y - 12),
				}
				if rectsOverlap(toastRect, abortEntry.Bounds) {
					t.Fatalf("error toast %+v overlaps Abort rebase… %+v", toastRect, abortEntry.Bounds)
				}

				// Click center and lower portion of Abort rebase… while error toast is active.
				for _, pt := range []ui.Point{
					abortEntry.Bounds.Center(),
					{X: abortEntry.Bounds.X + abortEntry.Bounds.W*0.5, Y: abortEntry.Bounds.Y + abortEntry.Bounds.H*0.8},
				} {
					tester.ClickAt(pt)
					tester.Frame()
					if !tester.HasExactText("Abort Rebase?") {
						t.Fatalf("clicking Abort rebase… at %+v while error toast visible did not open confirmation modal", pt)
					}
					tester.Key(0, ui.KeyEscape)
					tester.Frame()
				}

				// Confirm modal invokes AbortOperation.
				tester.ClickAt(abortEntry.Bounds.Center())
				tester.Frame()
				v6Click(t, tester, "Abort Rebase")
				if !aborted {
					t.Fatal("confirming Abort Rebase did not invoke AbortOperation")
				}
			})
		}
	})

	t.Run("background-branches-reload-does-not-disable-or-drop-abort-click", func(t *testing.T) {
		vm := baseVM()
		vm.Toast = nil
		vm.BranchesLoading = true
		snap := ui.NewSignalFunc(&vm, nil)
		splits := NewSplitState()
		tester := ui.NewTester(func() {
			LiveRoot(snap, Actions{
				AbortOperation: func() {},
				SkipOperation:  func() {},
			}, splits)
		}, 1440, 840)
		tester.Frame()

		abortEntry, ok := tester.AccessNamed("Abort rebase…")
		if !ok {
			t.Fatal("missing Abort rebase… button")
		}
		if abortEntry.Disabled {
			t.Fatal("Abort rebase… should remain enabled during background BranchesLoading refresh")
		}

		// Press button, flip BranchesLoading true -> false mid-click, then release: click must not be dropped.
		pt := abortEntry.Bounds.Center()
		tester.PressButton(pt, 0, 1)
		next := vm
		next.BranchesLoading = false
		snap.Set(&next)
		tester.Frame()
		tester.ReleaseButton(pt, 0)
		tester.Frame()
		if !tester.HasExactText("Abort Rebase?") {
			t.Fatal("Abort rebase… click was dropped when BranchesLoading toggled between press and release")
		}
		tester.Key(0, ui.KeyEscape)
		tester.Frame()

		// Active write (SyncRunning / BusyMessage) disables Abort rebase… reactively, then re-enables cleanly.
		busyVM := next
		busyVM.SyncRunning = true
		busyVM.BusyMessage = "Pulling…"
		snap.Set(&busyVM)
		tester.Frame()
		if entry, ok := tester.AccessNamed("Abort rebase…"); !ok || !entry.Disabled {
			t.Fatalf("Abort rebase… should be disabled while SyncRunning/BusyMessage active: ok=%v entry=%+v", ok, entry)
		}
		snap.Set(&next)
		tester.Frame()
		if entry, ok := tester.AccessNamed("Abort rebase…"); !ok || entry.Disabled {
			t.Fatalf("Abort rebase… should re-enable after busy clears: ok=%v entry=%+v", ok, entry)
		}
		tester.ClickAt(pt)
		tester.Frame()
		if !tester.HasExactText("Abort Rebase?") {
			t.Fatal("Abort rebase… did not open modal after busy cleared")
		}
	})

	t.Run("history-tab-view-conflicts-keeps-abort-in-viewport", func(t *testing.T) {
		vm := baseVM()
		vm.Toast = nil
		vm.MiddleTab = TabHistory
		snap := ui.NewSignalFunc(&vm, nil)
		splits := NewSplitState()
		splits.WorkspaceWidth.Set(366)
		splits.RepoNavWidth.Set(310)
		tester := ui.NewTester(func() {
			LiveRoot(snap, Actions{
				AbortOperation: func() {},
				SkipOperation:  func() {},
				SetMiddleTab:   func(MiddleTab) {},
			}, splits)
		}, 1200, 760)
		tester.Frame()

		abortEntry, ok := tester.AccessNamed("Abort rebase…")
		if !ok {
			t.Fatal("missing Abort rebase… button on TabHistory")
		}
		if abortEntry.Bounds.X < 0 || abortEntry.Bounds.X+abortEntry.Bounds.W > 1200 || abortEntry.Bounds.W < 85 {
			t.Fatalf("Abort rebase… clipped or outside viewport on TabHistory: %+v", abortEntry.Bounds)
		}
		tester.ClickAt(abortEntry.Bounds.Center())
		tester.Frame()
		if !tester.HasExactText("Abort Rebase?") {
			t.Fatal("clicking Abort rebase… on TabHistory did not open confirmation modal")
		}
	})
}
