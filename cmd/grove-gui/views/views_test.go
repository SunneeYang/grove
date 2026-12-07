package views

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/history"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func sampleViewModel() ViewModel {
	mainWT := model.WorktreeInfo{
		Path:   "/work/pineapple/client",
		Branch: "develop",
		IsMain: true,
	}
	featWT := model.WorktreeInfo{
		Path:    "/work/pineapple/client-wt-cache",
		Branch:  "feat/wt-cache",
		IsDirty: true,
	}
	mergedWT := model.WorktreeInfo{
		Path:     "/work/pineapple/client-wt-old",
		Branch:   "fix/old-ref",
		IsMerged: true,
	}
	prunableWT := model.WorktreeInfo{
		Path:       "/work/pineapple/client-wt-gone",
		Branch:     "chore/stale",
		IsPrunable: true,
	}

	clientRepo := model.RepoSummary{
		ID:             "client",
		Name:           "client",
		Group:          "pineapple",
		Path:           "/work/pineapple/client",
		Branch:         "develop",
		StagedCount:    1,
		UnstagedCount:  2,
		UntrackedCount: 1,
		Ahead:          2,
		WorktreeCount:  4,
		HealthStatus:   model.HealthWarn,
		Worktrees:      []model.WorktreeInfo{mainWT, featWT, mergedWT, prunableWT},
	}
	assetsRepo := model.RepoSummary{
		ID:           "assets",
		Name:         "assets",
		Group:        "miwu",
		Path:         "/work/miwu/assets",
		Branch:       "main",
		Behind:       3,
		HealthStatus: model.HealthOK,
	}

	return ViewModel{
		DarkMode:        true,
		CollapsedGroups: map[string]bool{},
		ExpandedRepos:   map[string]bool{clientRepo.Path: true},
		Groups: []GroupSection{
			{Name: "pineapple", Repos: []model.RepoSummary{clientRepo}, DirtyCount: 1},
			{Name: "miwu", Repos: []model.RepoSummary{assetsRepo}},
		},
		TotalRepos:           2,
		DirtyRepos:           1,
		WarnRepos:            1,
		SelectedRepoPath:     clientRepo.Path,
		SelectedWorktreePath: featWT.Path,
		SelectedRepo:         &clientRepo,
		SelectedWorktree:     &featWT,
		MiddleTab:            TabChanges,
		FileTreeMode:         true,
		Changes: []model.FileChange{
			{Path: "internal/diff/parser.go", Status: "M", Staged: true, Additions: 12, Deletions: 4},
			{Path: "cmd/grove-gui/views/diffview.go", Status: "A", Staged: false, Additions: 84, Deletions: 0},
			{Path: "README.md", Status: "?", Staged: false, Additions: 6, Deletions: 0},
		},
		SelectedFilePath:   "cmd/grove-gui/views/diffview.go",
		SelectedFileStaged: false,
		CurrentDiff: &model.FileDiff{
			Path:   "cmd/grove-gui/views/diffview.go",
			Status: "M",
			Hunks: []model.DiffHunk{
				{
					Header:   "@@ -10,4 +10,5 @@ func ParseDiff()",
					OldStart: 10, OldCount: 4, NewStart: 10, NewCount: 5,
					Lines: []model.DiffLine{
						{Kind: model.DiffContext, OldLine: 10, NewLine: 10, Text: "func ParseDiff() {"},
						{Kind: model.DiffDeletion, OldLine: 11, Text: "    return parseLegacy()"},
						{
							Kind: model.DiffAddition, NewLine: 11, Text: "    return parseStreaming()",
							Tokens: []model.HighlightToken{
								{Text: "    ", Type: "Text"},
								{Text: "return", Type: "Keyword"},
								{Text: " ", Type: "Text"},
								{Text: "parseStreaming", Type: "NameFunction"},
								{Text: "()", Type: "Punctuation"},
							},
						},
						{Kind: model.DiffContext, OldLine: 12, NewLine: 12, Text: "}"},
					},
				},
			},
		},
		CommitMessage: "feat: virtualized diff viewer",
	}
}

func TestRootLightAndDarkWorkspaceInteractions(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			vm := sampleViewModel()
			vm.DarkMode = dark

			var gotFilter FilterMode
			var gotRepo string
			var gotTab MiddleTab
			var sideBySideToggled bool
			var hunkStaged bool
			var openedTool workspace.ExternalTool
			var themeToggled bool

			act := Actions{
				SetFilter:        func(f FilterMode) { gotFilter = f },
				SelectRepo:       func(p string) { gotRepo = p },
				SetMiddleTab:     func(tab MiddleTab) { gotTab = tab },
				ToggleSideBySide: func() { sideBySideToggled = true },
				StageHunk:        func(h model.DiffHunk, unstage bool) { hunkStaged = !unstage },
				OpenExternal:     func(tool workspace.ExternalTool) { openedTool = tool },
				ToggleTheme:      func() { themeToggled = true },
			}

			tester := ui.NewTester(func() {
				Root(vm, act)
			}, 1360, 860)

			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Errorf("unexpected untracked signal reads: %v", untracked)
			}

			for _, want := range []string{
				"PINEAPPLE", "MIWU", "client", "assets",
				"feat/wt-cache", "merged", "prunable", "+ New Worktree",
				"STAGED", "UNSTAGED", "diffview.go",
				"@@ -10,4 +10,5 @@ func ParseDiff()", "parseStreaming", "Stage Hunk",
			} {
				if !tester.HasText(want) {
					t.Errorf("expected text %q to be rendered", want)
				}
			}

			if err := tester.Click("Dirty"); err != nil {
				t.Fatalf("click Dirty filter: %v", err)
			}
			if gotFilter != FilterDirty {
				t.Errorf("got filter %v, want FilterDirty", gotFilter)
			}

			if err := tester.Click("assets"); err != nil {
				t.Fatalf("click assets repo: %v", err)
			}
			if gotRepo != "/work/miwu/assets" {
				t.Errorf("got repo %q, want /work/miwu/assets", gotRepo)
			}

			if err := tester.Click("Branch"); err != nil {
				t.Fatalf("click Branch tab: %v", err)
			}
			if gotTab != TabBranch {
				t.Errorf("got tab %v, want TabBranch", gotTab)
			}

			if err := tester.Click("Side-by-Side"); err != nil {
				t.Fatalf("click Side-by-Side: %v", err)
			}
			if !sideBySideToggled {
				t.Error("expected ToggleSideBySide callback to fire")
			}

			if err := tester.Click("Stage Hunk"); err != nil {
				t.Fatalf("click Stage Hunk: %v", err)
			}
			if !hunkStaged {
				t.Error("expected StageHunk callback to fire")
			}

			if err := tester.Click("Cursor"); err != nil {
				t.Fatalf("click Cursor launcher: %v", err)
			}
			if openedTool != workspace.ToolEditor {
				t.Errorf("got external tool %q, want %q", openedTool, workspace.ToolEditor)
			}

			themeBtn := "Dark"
			if dark {
				themeBtn = "Light"
			}
			if err := tester.Click(themeBtn); err != nil {
				t.Fatalf("click theme toggle %q: %v", themeBtn, err)
			}
			if !themeToggled {
				t.Error("expected ToggleTheme callback to fire")
			}
		})
	}
}

func TestSideBySideAndLargeFileDiffProtection(t *testing.T) {
	t.Run("side-by-side", func(t *testing.T) {
		vm := sampleViewModel()
		vm.SideBySide = true
		vm.SelectedFileStaged = true

		unstageFired := false
		tester := ui.NewTester(func() {
			Root(vm, Actions{
				StageHunk: func(_ model.DiffHunk, unstage bool) { unstageFired = unstage },
			})
		}, 1360, 860)

		if !tester.HasText("parseLegacy") || !tester.HasText("parseStreaming") {
			t.Error("expected both deleted and added sides in side-by-side diff")
		}
		if err := tester.Click("Unstage Hunk"); err != nil {
			t.Fatalf("click Unstage Hunk: %v", err)
		}
		if !unstageFired {
			t.Error("expected unstage=true on Unstage Hunk")
		}
	})

	t.Run("large-file-force-load", func(t *testing.T) {
		vm := sampleViewModel()
		vm.CurrentDiff = &model.FileDiff{
			Path:       "assets/generated.json",
			Status:     "M",
			TooLarge:   true,
			FileBytes:  1536 * 1024,
			TotalLines: 12840,
		}
		forced := false
		tester := ui.NewTester(func() {
			Root(vm, Actions{ForceLoadDiff: func() { forced = true }})
		}, 1360, 860)

		if !tester.HasText("Large diff collapsed") || !tester.HasText("1.5 MB") || !tester.HasText("12840 lines") {
			t.Error("expected large diff card details")
		}
		if err := tester.Click("Force Load Diff"); err != nil {
			t.Fatalf("click Force Load Diff: %v", err)
		}
		if !forced {
			t.Error("expected ForceLoadDiff callback to fire")
		}
	})

	t.Run("binary-file-card", func(t *testing.T) {
		vm := sampleViewModel()
		vm.CurrentDiff = &model.FileDiff{
			Path:      "art/hero.png",
			Status:    "M",
			IsBinary:  true,
			FileBytes: 4 * 1024 * 1024,
		}
		tester := ui.NewTester(func() { Root(vm, Actions{}) }, 1360, 860)
		if !tester.HasText("Binary file changed") {
			t.Error("expected binary diff protection card")
		}
		if tester.HasText("Force Load Diff") {
			t.Error("binary files should not show Force Load Diff button")
		}
	})

	t.Run("virtualized-large-hunk", func(t *testing.T) {
		vm := sampleViewModel()
		lines := make([]model.DiffLine, 5000)
		for i := range lines {
			lines[i] = model.DiffLine{
				Kind:    model.DiffAddition,
				NewLine: i + 1,
				Text:    fmt.Sprintf("line_%04d := value", i+1),
			}
		}
		vm.CurrentDiff = &model.FileDiff{
			Path:   "huge.go",
			Status: "A",
			Hunks:  []model.DiffHunk{{Header: "@@ -0,0 +1,5000 @@", Lines: lines}},
		}
		tester := ui.NewTester(func() { Root(vm, Actions{}) }, 1360, 860)
		if !tester.HasText("line_0001") {
			t.Error("expected first visible diff line to render")
		}
		if tester.HasText("line_4999") {
			t.Error("expected offscreen diff line 4999 to be virtualized away")
		}
	})
}

func TestSplitDiffUsesEqualColumns(t *testing.T) {
	long := strings.Repeat("long line ", 50)
	left := model.DiffLine{OldLine: 20, Text: long}
	right := model.DiffLine{NewLine: 21, Text: "short"}
	rightOnly := model.DiffLine{NewLine: 22, Text: long}
	leftOnly := model.DiffLine{OldLine: 23, Text: "left only"}
	tester := ui.NewTester(func() {
		p := theme.Dark()
		ui.Column().Children(func() {
			diffSplitLineRow(p, &left, &right)
			diffSplitLineRow(p, nil, &rightOnly)
			diffSplitLineRow(p, &leftOnly, nil)
		})
	}, 401, 200)

	for _, label := range []string{"21", "22"} {
		r, ok := tester.Find(label)
		if !ok || r.X != 201 {
			t.Errorf("right gutter %q at %+v, want X=201", label, r)
		}
	}
	if r, ok := tester.Find("left only"); !ok || r.X+r.W != 200 {
		t.Errorf("left-only code box at %+v, want right edge at 200", r)
	}
}

func TestMinimumWindowKeepsDiffAndToolbarActionsVisible(t *testing.T) {
	vm := sampleViewModel()
	vm.SelectedRepo.Name = strings.Repeat("long-repository-", 20)
	vm.SelectedWorktree.Branch = strings.Repeat("feature/long-branch-", 20)
	vm.CurrentDiff.Path = strings.Repeat("deep-directory/", 24) + "target.go"
	vm.CurrentDiff.Hunks[0].Lines[0].Text = strings.Repeat("wide line ", 100)
	var staged, toggled, refreshed bool
	tester := ui.NewTester(func() {
		Root(vm, Actions{
			StageHunk:          func(_ model.DiffHunk, unstage bool) { staged = !unstage },
			ToggleFileTreeMode: func() { toggled = true },
			RefreshAll:         func() { refreshed = true },
		})
	}, 960, 600)

	tester.SetTitleBar(ui.TitleBar{Height: 28, Left: 76, Bottom: 25})
	if r, ok := tester.Find("target.go"); !ok || r.W == 0 || r.X+r.W > 960 {
		t.Errorf("diff filename is outside the minimum window: %+v", r)
	}
	for _, label := range []string{"Stage Hunk", "Tree", "Refresh all repositories"} {
		if err := tester.Click(label); err != nil {
			t.Errorf("click %q at minimum size: %v", label, err)
		}
	}
	if !staged || !toggled || !refreshed {
		t.Errorf("minimum-size actions fired: stage=%v tree=%v refresh=%v", staged, toggled, refreshed)
	}
	if tester.HasExactText("Stage All") || tester.HasExactText("Unstage All") {
		t.Error("duplicate bulk actions in Changes toolbar")
	}
}

func TestBusyToolbarFitsWithMacTrafficLights(t *testing.T) {
	for _, dark := range []bool{false, true} {
		t.Run(fmt.Sprintf("dark=%v", dark), func(t *testing.T) {
			vm := sampleViewModel()
			vm.DarkMode = dark
			vm.SelectedRepo.Group = "workspace"
			vm.SelectedRepo.Name = "grove-client"
			vm.SelectedRepo.Behind = 12
			vm.SelectedWorktree.Branch = "release/v2"
			vm.Branches = []model.BranchInfo{{Name: "release/v2", IsCurrent: true, Behind: 12}}
			vm.BusyMessage = "Fast-forwarding repository to its upstream branch…"
			var toggled bool
			tester := ui.NewTester(func() {
				Root(vm, Actions{ToggleTheme: func() { toggled = true }})
			}, 960, 600)
			tester.SetTitleBar(ui.TitleBar{Height: 28, Left: 76})

			themeLabel := "Dark"
			if dark {
				themeLabel = "Light"
			}
			for _, want := range []struct {
				label string
				minW  float32
			}{
				{"grove-client", 64},
				{"release/v2", 58},
				{"Pull ↓12", 55},
				{"Health · Warn", 42},
				{themeLabel, 25},
			} {
				entry, ok := tester.AccessNamed(want.label)
				r := entry.Bounds
				if !ok || r.X < 76 || r.X+r.W > 960 || r.W+0.01 < want.minW || r.H < 12 {
					t.Errorf("%q is clipped or too narrow at 960×600: %+v", want.label, r)
				}
			}
			bounds, ok := tester.Find(themeLabel)
			if !ok || bounds.X+bounds.W > 960 {
				t.Errorf("theme button extends beyond the window: %+v", bounds)
			}
			if err := tester.Click(themeLabel); err != nil || !toggled {
				t.Errorf("theme control is unreachable: %v", err)
			}
		})
	}
}

func TestHealthModalScrollsAtMinimumWindowHeight(t *testing.T) {
	vm := sampleViewModel()
	vm.HealthModalOpen = true
	vm.HealthReport = &model.HealthReport{RepoName: "client"}
	vm.MaintenanceResult = &model.MaintenanceResult{}
	for i := range 24 {
		vm.MaintenanceResult.Steps = append(vm.MaintenanceResult.Steps, model.MaintenanceStepResult{
			Action: fmt.Sprintf("Maintenance step %d", i+1),
			Output: "Complete",
		})
	}
	var ran bool
	tester := ui.NewTester(func() {
		Root(vm, Actions{RunMaintenance: func() { ran = true }})
	}, 1360, 860)
	tester.Resize(960, 600)

	footer, ok := tester.Find("Run Maintenance")
	if !ok || footer.Y+footer.H > 576 {
		t.Fatalf("health footer at %+v, want it inside the 24px inset", footer)
	}
	const lastStep = "Maintenance step 24"
	tester.Scroll(ui.Point{X: 480, Y: 300}, 0, 2000)
	if r, ok := tester.Find(lastStep); !ok || r.Y < 24 || r.Y+r.H >= footer.Y {
		t.Errorf("last maintenance step after scrolling at %+v, want it above footer at %+v", r, footer)
	}
	if err := tester.Click("Run Maintenance"); err != nil || !ran {
		t.Errorf("health footer was not usable after scrolling: %v", err)
	}
}

func TestBranchReviewAndHistoryTabs(t *testing.T) {
	t.Run("branch-review", func(t *testing.T) {
		vm := sampleViewModel()
		vm.MiddleTab = TabBranch
		vm.BranchBase = "develop"
		vm.BranchChanges = []model.FileChange{
			{Path: "internal/core/worktree/service.go", Status: "M", Additions: 40, Deletions: 5},
		}
		var picked string
		tester := ui.NewTester(func() {
			Root(vm, Actions{SelectFile: func(path string, _ bool) { picked = path }})
		}, 1360, 860)

		if !tester.HasText("develop...HEAD") {
			t.Error("expected branch comparison badge")
		}
		if err := tester.Click("service.go"); err != nil {
			t.Fatalf("click branch file: %v", err)
		}
		if picked != "internal/core/worktree/service.go" {
			t.Errorf("got picked %q", picked)
		}
	})

	t.Run("history-pagination-and-commit-files", func(t *testing.T) {
		vm := sampleViewModel()
		vm.MiddleTab = TabHistory
		vm.HasMoreCommits = true
		vm.SelectedCommitHash = "abcdef1234567"
		vm.Commits = []model.CommitItem{
			{
				Hash:      "abcdef1234567",
				ShortHash: "abcdef1",
				Author:    "Alice",
				Date:      time.Now().Add(-2 * time.Hour),
				Subject:   "Add native diff viewer",
				Refs:      []string{"HEAD", "develop"},
			},
		}
		vm.CommitFiles = []model.FileChange{
			{Path: "cmd/grove-gui/views/root.go", Status: "M", Additions: 20, Deletions: 2},
		}
		var loadedMore bool
		var pickedCommitFile string
		tester := ui.NewTester(func() {
			Root(vm, Actions{
				LoadMoreCommits:  func() { loadedMore = true },
				SelectCommitFile: func(p string) { pickedCommitFile = p },
			})
		}, 1360, 860)

		if !tester.HasText("abcdef1") || !tester.HasText("Add native diff viewer") {
			t.Error("expected commit hash and subject")
		}
		if err := tester.Click("Load More"); err != nil {
			t.Fatalf("click Load More: %v", err)
		}
		if !loadedMore {
			t.Error("expected LoadMoreCommits callback")
		}
		if err := tester.Click("root.go"); err != nil {
			t.Fatalf("click commit file: %v", err)
		}
		if pickedCommitFile != "cmd/grove-gui/views/root.go" {
			t.Errorf("got commit file %q", pickedCommitFile)
		}
	})
}

func TestModalsAndToast(t *testing.T) {
	t.Run("health-modal", func(t *testing.T) {
		vm := sampleViewModel()
		vm.HealthModalOpen = true
		vm.HealthReport = &model.HealthReport{
			RepoName:           "client",
			GitObjectsBytes:    8 * 1024 * 1024 * 1024,
			LFSBytes:           2 * 1024 * 1024 * 1024,
			PrunableWorktrees:  3,
			CleanableRefs:      []string{"refs/t3/1", "refs/codex/1"},
			CleanableRefCounts: map[string]int{"refs/t3/": 1, "refs/codex/": 1},
			MissingPerfConfig:  []string{"core.fsmonitor", "core.commitGraph"},
			Status:             model.HealthWarn,
		}
		vm.MaintenanceOpts = model.MaintenanceOptions{DryRun: true, PruneWorktrees: true}
		vm.MaintenanceResult = &model.MaintenanceResult{
			DryRun: true,
			Steps:  []model.MaintenanceStepResult{{Action: "git worktree prune", Output: "would prune 3"}},
		}

		var closed, ran bool
		var updatedOpts model.MaintenanceOptions
		tester := ui.NewTester(func() {
			Root(vm, Actions{
				CloseHealthModal:      func() { closed = true },
				RunMaintenance:        func() { ran = true },
				UpdateMaintenanceOpts: func(opts model.MaintenanceOptions) { updatedOpts = opts },
			})
		}, 1360, 860)

		for _, want := range []string{
			"Repository Health — client",
			"8.0 GB", "2.0 GB", "core.fsmonitor",
			"refs/orca/*", "git worktree prune",
		} {
			if !tester.HasText(want) {
				t.Errorf("expected health modal text %q", want)
			}
		}

		if err := tester.Click("Clean legacy agent refs"); err != nil {
			t.Fatalf("click Clean legacy agent refs checkbox: %v", err)
		}
		if !updatedOpts.CleanAgentRefs {
			t.Error("expected UpdateMaintenanceOpts with CleanAgentRefs=true")
		}

		if err := tester.Click("Preview Maintenance"); err != nil {
			t.Fatalf("click Preview Maintenance: %v", err)
		}
		if !ran {
			t.Error("expected RunMaintenance callback")
		}

		if err := tester.Click("Close"); err != nil {
			t.Fatalf("click Close: %v", err)
		}
		if !closed {
			t.Error("expected CloseHealthModal callback")
		}
	})

	t.Run("worktree-create-and-remove", func(t *testing.T) {
		vm := sampleViewModel()
		vm.WorktreeModalOpen = true
		vm.WorktreeModalMode = "create"
		var created bool
		tester := ui.NewTester(func() {
			Root(vm, Actions{
				CreateWorktree: func(branch, baseRef, targetPath string, newBranch bool) {
					created = newBranch && baseRef == "develop"
				},
			})
		}, 1360, 860)

		if err := tester.Click("Create Worktree"); err != nil {
			t.Fatalf("click Create Worktree: %v", err)
		}
		if !created {
			t.Error("expected CreateWorktree callback with default baseRef=develop and newBranch=true")
		}

		vm.WorktreeModalMode = "remove"
		vm.WorktreeTarget = &model.WorktreeInfo{
			Path:    "/work/pineapple/client-wt-cache",
			Branch:  "feat/wt-cache",
			IsDirty: true,
		}
		vm.WorktreeForceConfirm = true
		vm.WorktreeError = "worktree has uncommitted changes"

		var removedCalled, removedForce bool
		tester2 := ui.NewTester(func() {
			Root(vm, Actions{
				ConfirmRemoveWorktree: func(force, deleteBranch bool) {
					removedCalled = true
					removedForce = force
				},
			})
		}, 1360, 860)

		if !tester2.HasText("Uncommitted Changes Detected") || !tester2.HasText("worktree has uncommitted changes") {
			t.Error("expected dirty warning and error banner in remove worktree modal")
		}
		if err := tester2.Click("Force remove dirty worktree"); err != nil {
			t.Fatalf("click Force remove checkbox: %v", err)
		}
		if err := tester2.Click("Force Remove"); err != nil {
			t.Fatalf("click Force Remove: %v", err)
		}
		if !removedCalled || !removedForce {
			t.Errorf("expected ConfirmRemoveWorktree(force=true), got called=%v force=%v", removedCalled, removedForce)
		}
	})

	t.Run("discard-confirm-and-toast", func(t *testing.T) {
		vm := sampleViewModel()
		vm.DiscardConfirmPath = "cmd/grove-gui/views/diffview.go"
		var confirmed bool
		tester := ui.NewTester(func() {
			Root(vm, Actions{ConfirmDiscard: func() { confirmed = true }})
		}, 1360, 860)

		if !tester.HasText("Discard Changes?") {
			t.Error("expected Discard Changes? dialog")
		}
		if err := tester.Click("Discard Changes"); err != nil {
			t.Fatalf("click Discard Changes: %v", err)
		}
		if !confirmed {
			t.Error("expected ConfirmDiscard callback")
		}

		vm.DiscardConfirmPath = ""
		vm.Toast = &ToastMessage{Kind: ToastSuccess, Text: "Branch pushed."}
		var dismissed bool
		testerToast := ui.NewTester(func() {
			Root(vm, Actions{DismissToast: func() { dismissed = true }})
		}, 1360, 860)

		if !testerToast.HasText("Branch pushed.") {
			t.Error("expected toast text")
		}
		if err := testerToast.Click("Dismiss"); err != nil {
			t.Fatalf("click toast Dismiss: %v", err)
		}
		if !dismissed {
			t.Error("expected DismissToast callback")
		}
	})
}

func TestResizableWorkspaceKeepsDividersMounted(t *testing.T) {
	vm := sampleViewModel()
	snapshot := ui.NewSignal(&vm)
	splits := NewSplitState()
	tester := ui.NewTester(func() { LiveRoot(snapshot, Actions{}, splits) }, 1360, 840)
	dividers := func() []ui.AccessInfo {
		var out []ui.AccessInfo
		for _, node := range tester.AccessAll() {
			if node.Role == ui.RoleSplitter {
				out = append(out, node)
			}
		}
		return out
	}
	center := func(d ui.AccessInfo) ui.Point {
		return ui.Point{X: d.Bounds.X + d.Bounds.W/2, Y: d.Bounds.Y + d.Bounds.H/2}
	}
	ds := dividers()
	if len(ds) != 3 || ds[1].Now != 280 || ds[2].Now != 280 {
		t.Fatalf("initial dividers: %+v", ds)
	}
	sidebarDivider := center(ds[0])
	tester.Drag(sidebarDivider, ui.Point{X: sidebarDivider.X, Y: sidebarDivider.Y + 40})
	if got := splits.SidebarReposPct.Get(); got < 48 || got > 50 {
		t.Fatalf("sidebar split lost its resize: %.1f%%", got)
	}
	from := center(ds[1])
	to := ui.Point{X: from.X + 50, Y: from.Y}
	tester.Press(from, 0)
	updated := vm
	updated.BusyMessage = "Refreshing repository…"
	snapshot.Set(&updated)
	tester.Frame()
	tester.MoveTo(to)
	tester.Release(to)
	if got := splits.SidebarWidth.Get(); got != 330 {
		t.Fatalf("sidebar width after snapshot during drag = %v; want 330", got)
	}
	from = center(dividers()[2])
	tester.Drag(from, ui.Point{X: from.X + 30, Y: from.Y})
	if got := splits.ChangesWidth.Get(); got != 310 {
		t.Fatalf("changes width = %v, want 310", got)
	}
	selected := updated
	selected.MiddleTab = TabHistory
	selected.SelectedCommitHash = "1111111aaaa"
	selected.SelectedCommitDetail = &model.CommitItem{Hash: selected.SelectedCommitHash}
	snapshot.Set(&selected)
	tester.Frame()
	ds = dividers()
	historyRoom := func(windowHeight float32) float64 {
		return float64(windowHeight - theme.ToolbarHeight - theme.SubHeaderHeight - 2)
	}
	wantTop := float64(theme.HistoryTopDefaultPct) / 100 * historyRoom(840)
	if len(ds) != 4 || ds[2].Now < wantTop-0.5 || ds[2].Now > wantTop+0.5 || ds[3].Now != 300 {
		t.Fatalf("history dividers: %+v", ds)
	}
	from = center(ds[2])
	tester.Drag(from, ui.Point{X: from.X, Y: from.Y + 100})
	from = center(dividers()[3])
	tester.Drag(from, ui.Point{X: from.X + 35, Y: from.Y})
	wantPct := 100 * (wantTop + 100) / historyRoom(840)
	if pct := float64(splits.HistoryTopPct.Get()); pct < wantPct-0.1 || pct > wantPct+0.1 || splits.CommitFilesWidth.Get() != 335 {
		t.Fatalf("history resize = %.0f DIPs × %.1f%%", splits.CommitFilesWidth.Get(), splits.HistoryTopPct.Get())
	}
	tester.Resize(1360, 1040)
	wantTall := wantPct / 100 * historyRoom(1040)
	if top := dividers()[2].Now; top < wantTall-0.5 || top > wantTall+0.5 {
		t.Fatalf("history did not scale proportionally at 1040px high: got %.1f, want %.1f", top, wantTall)
	}
	tester.Resize(960, 600)
	tester.Frame()
	ds = dividers()
	if len(ds) != 4 || ds[2].Now != ds[2].Max || ds[3].Now != ds[3].Max {
		t.Fatalf("history panes did not clamp at minimum window size: %+v", ds)
	}
	for _, label := range []string{"GRAPH", "HASH", "Branches", "Refresh all repositories", "Filter commit history"} {
		r, ok := tester.Find(label)
		if !ok || r.X < 0 || r.X+r.W > 960 {
			t.Errorf("%s overflows the minimum window: %+v", label, r)
		}
	}
	tester.Resize(1360, 840)
	reset := func(d ui.AccessInfo) {
		p := center(d)
		tester.ClickAt(p)
		tester.ClickCount(p, 2)
	}
	reset(dividers()[1])
	if splits.SidebarWidth.Get() != 280 {
		t.Errorf("double-click failed to reset Sidebar: %.0f", splits.SidebarWidth.Get())
	}
	reset(dividers()[0])
	reset(dividers()[2])
	reset(dividers()[3])
	if splits.SidebarReposPct.Get() != theme.SidebarReposDefaultPct || splits.HistoryTopPct.Get() != theme.HistoryTopDefaultPct || splits.CommitFilesWidth.Get() != 300 {
		t.Errorf("double-click failed to reset History splits")
	}
	snapshot.Set(&updated)
	tester.Frame()
	if width := dividers()[2].Now; width != 310 {
		t.Errorf("switching modes lost the working changes width: %.0f", width)
	}
}

func TestHistorySearchResyncsOnRepositoryChange(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.CommitSearch = "author:Alice"
	snapshot := ui.NewSignal(&vm)
	var edits []string
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{SetCommitSearch: func(query string) { edits = append(edits, query) }}, nil)
	}, 960, 600)
	assertSearch := func(want string) {
		t.Helper()
		field, ok := tester.AccessNamed("Filter commit history")
		if !ok || field.Value != want {
			t.Errorf("history search value = %q, want %q", field.Value, want)
		}
	}
	assertSearch("author:Alice")
	if err := tester.Click("Filter commit history"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyEnd)
	tester.Type(" Smith")
	updated := vm
	updated.BusyMessage = "Refreshing repository…"
	snapshot.Set(&updated)
	tester.Frame()
	assertSearch("author:Alice Smith")

	next := vm
	next.SelectedRepoPath = "/work/miwu/assets"
	next.CommitSearch = "path:README.md"
	snapshot.Set(&next)
	tester.Frame()
	assertSearch("path:README.md")
	if !slices.Equal(edits, []string{"author:Alice Smith"}) {
		t.Errorf("resync emitted a user edit: %q", edits)
	}
}

func TestCommitGraphPaintAndDetailAtBothWindowSizes(t *testing.T) {
	for _, size := range []struct{ w, h float32 }{{960, 600}, {1360, 840}} {
		t.Run(fmt.Sprintf("%.0fx%.0f", size.w, size.h), func(t *testing.T) {
			vm := sampleViewModel()
			vm.MiddleTab, vm.HistoryAllBranches = TabHistory, true
			vm.DarkMode = size.w == 1360
			now := time.Now().In(time.Local)
			now = time.Date(now.Year(), now.Month(), now.Day(), 17, 15, 0, 0, time.Local)
			vm.Commits = []model.CommitItem{
				{Hash: "1111111aaaa", Author: "Alice", Date: now, Subject: "Merge the topic",
					Refs:    []string{"HEAD -> develop", "origin/develop", "tag: v1.2", "release", "extra"},
					HasBody: true,
					Parents: []string{"2222222bbbb", "3333333cccc"}, Body: "First paragraph.\nSecond line."},
				{Hash: "3333333cccc", Author: "Charlie", Date: now, Subject: "Topic change", Refs: []string{"feat/topic"}, Parents: []string{"4444444dddd"}},
				{Hash: "2222222bbbb", Author: "Bob", Date: now, Subject: "Develop change", Parents: []string{"4444444dddd"}},
				{Hash: "4444444dddd", Author: "Alice", Date: now, Subject: "Common ancestor"},
			}
			vm.CommitMaxLanes = history.BuildGraph(vm.Commits, vm.Commits[0].Hash)
			vm.SelectedCommitHash, vm.SelectedCommitDetail = vm.Commits[0].Hash, &vm.Commits[0]
			vm.CommitFiles = []model.FileChange{{Path: "cmd/review.go", Status: "M", Additions: 7, Deletions: 2}}
			var file, parent string
			var toggled bool
			var order model.CommitSortOrder
			snapshot := ui.NewSignal(&vm)
			tester := ui.NewTester(func() {
				LiveRoot(snapshot, Actions{
					SelectCommitFile:         func(path string) { file = path },
					SelectCommit:             func(hash string) { parent = hash },
					ToggleHistoryAllBranches: func() { toggled = true },
					SetHistorySortOrder:      func(value model.CommitSortOrder) { order = value },
					SetCommitInspectorTab: func(tab CommitInspectorTab) {
						next := *snapshot.Peek()
						next.InspectorTab = tab
						snapshot.Set(&next)
					},
				}, nil)
			}, size.w, size.h)
			for _, label := range []string{"GRAPH", "COMMIT", "AUTHOR", "HASH", "DATE", "✓", "develop", "origin/develop",
				"v1.2", "feat/topic", "↩", "+1", "Today at 17:15", "1111111aa", "Filter files", "parseStreaming"} {
				if !tester.HasText(label) {
					t.Errorf("expected %q in rendered history", label)
				}
			}
			lastX := float32(0)
			for _, label := range []string{"GRAPH", "COMMIT", "AUTHOR", "HASH", "DATE"} {
				box, ok := tester.Find(label)
				if !ok || box.W <= 0 || box.X <= lastX || box.X+box.W > size.w {
					t.Errorf("column %s has invalid bounds or order: %+v after x=%g", label, box, lastX)
				}
				lastX = box.X
			}
			assertClick := func(label string, fn func() bool) {
				t.Helper()
				if err := tester.Click(label); err != nil || !fn() {
					t.Errorf("click %q failed: %v", label, err)
				}
			}
			if tester.HasText("First paragraph.") {
				t.Error("full body occupied Changes inspector")
			}
			assertClick("review.go", func() bool { return file == "cmd/review.go" })
			assertClick("Copy SHA", func() bool { return tester.Clipboard() == "1111111aaaa" })
			assertClick("Current", func() bool { return toggled })
			assertClick("Topo", func() bool { return order == model.SortByTopo })

			tab, ok := tester.Find("Commit")
			summary, found := tester.Find("1111111aa")
			filter, hasFilter := tester.Find("Filter files")
			if !ok || !found || !hasFilter || summary.Y-tab.Y > 31 || filter.Y-summary.Y > 32 {
				t.Errorf("inspector tab, summary and file filter are not compact: %v %v %v", tab, summary, filter)
			}
			assertClick("Commit", func() bool { return tester.HasText("First paragraph.") && tester.HasText("Parents") })
			if tester.HasText("Filter files") {
				t.Error("file tree remained mounted in Commit inspector")
			}
			assertClick("Select parent 3333333cccc", func() bool { return parent == "3333333cccc" })
			assertClick("Changes", func() bool { return tester.HasText("Filter files") })
			header, ok := tester.Find("GRAPH")
			if !ok {
				t.Fatal("graph header absent")
			}
			img := tester.Image()
			first, second := theme.ForAppearance(vm.DarkMode).GraphLanes[0], theme.ForAppearance(vm.DarkMode).GraphLanes[1]
			pixels := map[color.RGBA]int{}
			for y := int(header.Y + header.H); y < int(header.Y+header.H)+104; y++ {
				for x := int(header.X); x < int(header.X+graphColumnWidth(vm.CommitMaxLanes)); x++ {
					pixels[img.RGBAAt(x, y)]++
				}
			}
			for i, c := range []color.RGBA{{R: first.R, G: first.G, B: first.B, A: 255}, {R: second.R, G: second.G, B: second.B, A: 255}} {
				matches, nearest := 0, 255*3
				var closest color.RGBA
				for pixel, count := range pixels {
					abs := func(a int) int { return max(a, -a) }
					distance := abs(int(pixel.R)-int(c.R)) + abs(int(pixel.G)-int(c.G)) + abs(int(pixel.B)-int(c.B))
					if distance < nearest {
						nearest, closest = distance, pixel
					}
					if distance < 20 {
						matches += count
					}
				}
				if matches < 4 {
					t.Errorf("expected drawn lane %d (%v) in graph column, got %d pixels, closest %v", i, c, matches, closest)
				}
			}
		})
	}
}

func TestToolbarPullMenuAndConflictBanner(t *testing.T) {
	vm := sampleViewModel()
	vm.SelectedRepo.Behind = 2
	vm.SelectedWorktree = &vm.SelectedRepo.Worktrees[0]
	snapshot := ui.NewSignal(&vm)
	var calls []string
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			FetchSelected:       func() { calls = append(calls, "fetch") },
			PullSelected:        func(strategy model.PullStrategy) { calls = append(calls, string(strategy)) },
			FastForwardUpstream: func() { calls = append(calls, "upstream") },
			OpenBranchModal:     func(action string) { calls = append(calls, action) },
			ContinueOperation:   func() { calls = append(calls, "continue") },
			AbortOperation:      func() { calls = append(calls, "abort") },
			OpenExternal:        func(tool workspace.ExternalTool) { calls = append(calls, string(tool)) },
		}, nil)
	}, 960, 600)
	for _, label := range []string{"Fetch", "Pull ↓2", "Branches"} {
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
	}
	for _, item := range []string{"Pull (Rebase)", "Pull (Merge)", "Fast-Forward to Upstream"} {
		if err := tester.Click("Pull options"); err != nil {
			t.Fatalf("open pull menu: %v", err)
		}
		if err := tester.Click(item); err != nil {
			t.Fatalf("choose %q: %v", item, err)
		}
	}
	conflict := vm
	conflict.OperationState = model.RepoOperationState{
		Kind: model.OpRebase, InProgress: true, HasConflicts: true, ConflictFiles: []string{"file.go", "other.go"},
	}
	conflict.RebaseStep, conflict.RebaseTotal = 2, 4
	conflict.Changes = append(slices.Clone(vm.Changes), model.FileChange{Path: "file.go", Status: "UU"})
	snapshot.Set(&conflict)
	tester.Frame()
	for _, label := range []string{"Rebase in progress (2/4)", "2 conflicted files", "CONFLICTS"} {
		if !tester.HasText(label) {
			t.Errorf("conflict view missing %q", label)
		}
	}
	if entry, ok := tester.AccessNamed("Continue"); !ok || !entry.Disabled {
		t.Errorf("Continue should be disabled with unresolved files: %+v", entry)
	}
	for _, label := range []string{"Abort", "Open in Fork"} {
		if err := tester.Click(label); err != nil {
			t.Errorf("click %s: %v", label, err)
		}
	}
	resolved := conflict
	resolved.OperationState.HasConflicts, resolved.OperationState.ConflictFiles = false, nil
	snapshot.Set(&resolved)
	tester.Frame()
	if err := tester.Click("Continue"); err != nil {
		t.Errorf("continue resolved conflict: %v", err)
	}
	want := []string{"fetch", "ff-only", "switch", "rebase", "merge", "upstream", "abort", string(workspace.ToolGitGUI), "continue"}
	if !slices.Equal(calls, want) {
		t.Errorf("actions = %v, want %v", calls, want)
	}
}

func TestBranchOperationsModalFiltersAndInvokesSelectedAction(t *testing.T) {
	vm := sampleViewModel()
	vm.BranchModalOpen, vm.BranchModalAction = true, "merge"
	vm.Branches = []model.BranchInfo{
		{Name: "develop", FullRef: "refs/heads/develop", IsCurrent: true, HeadSHA: "1234567", LastCommit: "Current tip"},
		{Name: "feat/wt-cache", FullRef: "refs/heads/feat/wt-cache", HeadSHA: "2222222", LastCommit: "Linked tree"},
		{Name: "origin/review", FullRef: "refs/remotes/origin/review", IsRemote: true, Ahead: 2, Behind: 4,
			HeadSHA: "abc1234", LastCommit: "Review topic"},
	}
	snapshot := ui.NewSignal(&vm)
	set := func(fn func(*ViewModel)) {
		next := *snapshot.Get()
		fn(&next)
		snapshot.Set(&next)
	}
	var target string
	var mergeNoFF bool
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			SetBranchModalAction: func(mode string) { set(func(v *ViewModel) { v.BranchModalAction = mode }) },
			SetBranchModalNoFF:   func(value bool) { set(func(v *ViewModel) { v.BranchModalNoFF = value }) },
			CloseBranchModal:     func() { set(func(v *ViewModel) { v.BranchModalOpen = false }) },
			MergeBranch:          func(ref string, noFF bool) { target, mergeNoFF = ref, noFF },
		}, nil)
	}, 960, 600)
	for _, label := range []string{"Branch Operations — client", "Current", "LOCAL BRANCHES", "REMOTE BRANCHES", "↑2", "↓4"} {
		if !tester.HasText(label) {
			t.Errorf("missing %q in branch modal", label)
		}
	}
	if err := tester.Click("Filter branches"); err != nil {
		t.Fatal(err)
	}
	tester.Type("review")
	if !tester.HasText("origin/review") || tester.HasText("Linked tree") {
		t.Errorf("branch filter did not narrow the list: %v", tester.Texts())
	}
	if err := tester.Click("origin/review"); err != nil {
		t.Fatal(err)
	}
	if !tester.HasText("Selected: origin/review") {
		t.Error("target is missing from the footer")
	}
	if err := tester.Click("--no-ff"); err != nil || !snapshot.Get().BranchModalNoFF {
		t.Fatalf("merge no-ff toggle failed: %v", err)
	}
	if err := tester.Click("Merge origin/review"); err != nil {
		t.Fatal(err)
	}
	if target != "refs/remotes/origin/review" || !mergeNoFF {
		t.Errorf("got merge %q, noFF=%v", target, mergeNoFF)
	}
	set(func(v *ViewModel) { v.BranchModalError = "Branches diverged. Use Merge or Rebase." })
	tester.Frame()
	if !tester.HasText("Branches diverged") {
		t.Error("operation error not in the modal")
	}
	tester.Key(0, ui.KeyEscape)
	if snapshot.Get().BranchModalOpen {
		t.Error("Escape did not close the branch modal")
	}
}

func TestHistoryFileRemainsReachableBelowLongCommitMessage(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.SelectedCommitHash = "1111111aaaa"
	vm.SelectedCommitDetail = &model.CommitItem{
		Hash: vm.SelectedCommitHash, Author: "Alice", Date: time.Now(),
		Subject: strings.Repeat("A detailed commit subject ", 5),
		Body:    strings.Repeat("A separate line of the commit body.\n", 16),
		Parents: []string{"2222222bbbb", "3333333cccc", "4444444dddd", "5555555eeee"},
	}
	vm.CommitFiles = []model.FileChange{{Path: "keep-visible.go", Status: "A", Additions: 1}}
	var path string
	tester := ui.NewTester(func() {
		Root(vm, Actions{SelectCommitFile: func(file string) { path = file }})
	}, 960, 600)
	if err := tester.Click("keep-visible.go"); err != nil || path != "keep-visible.go" {
		t.Fatalf("change file hidden below long detail at minimum height: %q, %v", path, err)
	}
}

func TestHistoryDatesUseLocalCalendar(t *testing.T) {
	now := time.Date(2026, 12, 7, 17, 15, 0, 0, time.Local)
	for _, test := range []struct {
		date time.Time
		want string
	}{
		{now.UTC(), "Today at 17:15"},
		{time.Date(2026, 12, 6, 14, 20, 0, 0, time.Local).UTC(), "Yesterday at 14:20"},
		{time.Date(2026, 12, 5, 1, 48, 0, 0, time.Local).UTC(), "Dec 5, 2026 at 01:48"},
	} {
		if got := historyDate(test.date, now); got != test.want {
			t.Errorf("historyDate(%v) = %q, want %q", test.date, got, test.want)
		}
	}
}

func TestRefPillsUseTheirCommitLane(t *testing.T) {
	for _, p := range []theme.Palette{theme.Light(), theme.Dark()} {
		for i, lane := range p.GraphLaneColors {
			branches := []model.BranchInfo{{Name: "upstream/feature", IsRemote: true}}
			for _, ref := range []string{"origin/topic", "upstream/feature", "local/topic"} {
				got := refPillStyle(p, ref, i+8, branches)
				if got.label != ref || got.bg != lane.PillBg || got.fg != lane.PillText || got.border != lane.PillBorder {
					t.Errorf("lane %d pill for %q uses wrong colors: %+v", i, ref, got)
				}
				want := refBranch
				if !strings.HasPrefix(ref, "local/") {
					want = refRemote
				}
				if got.glyph != want {
					t.Errorf("ref %q glyph %v, want %v", ref, got.glyph, want)
				}
			}
			head := refPillStyle(p, "HEAD -> dev", i, nil)
			if head.label != "dev" || head.glyph != refCurrent || head.bg != lane.ActiveBg || head.border != lane.ActiveBorder || head.fg != lane.ActiveText {
				t.Errorf("HEAD pill for lane %d: %+v", i, head)
			}
			tag := refPillStyle(p, "tag: v16.1.1", i, nil)
			if tag.label != "v16.1.1" || tag.glyph != refTag || tag.bg != p.TagBadgeBg || tag.fg != p.TagBadge || tag.border != p.TagBadgeBorder {
				t.Errorf("tag pill for lane %d: %+v", i, tag)
			}
		}
	}
}

func TestSharedFileTreeCollapseFilterAndSelect(t *testing.T) {
	for _, tab := range []struct {
		name string
		mode MiddleTab
	}{{"history", TabHistory}, {"local", TabChanges}, {"branch", TabBranch}} {
		t.Run(tab.name, func(t *testing.T) {
			vm := sampleViewModel()
			vm.MiddleTab = tab.mode
			vm.SelectedCommitHash = "1234567abcd"
			vm.SelectedCommitDetail = &model.CommitItem{Hash: vm.SelectedCommitHash, Subject: "Tree change"}
			const path = "project/assets/firebull/meta.prefab"
			files := []model.FileChange{
				{Path: path, OldPath: "project/old.prefab", Status: "R", Additions: 12},
				{Path: "project/scripts/setup.go", Status: "A"},
			}
			vm.CommitFiles, vm.BranchChanges, vm.Changes = files, files, files
			snapshot := ui.NewSignal(&vm)
			var picked string
			pick := func(path string, staged bool) {
				picked = path
				next := *snapshot.Peek()
				next.SelectedFilePath, next.SelectedFileStaged = path, staged
				snapshot.Set(&next)
			}
			tester := ui.NewTester(func() {
				LiveRoot(snapshot, Actions{
					SelectFile:       pick,
					SelectCommitFile: func(path string) { pick(path, false) },
					ToggleFileTreeMode: func() {
						next := *snapshot.Peek()
						next.FileTreeMode = !next.FileTreeMode
						snapshot.Set(&next)
					},
				}, nil)
			}, 1360, 840)
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			assetFolder := "project/assets"
			if !tester.HasExactText("meta.prefab") {
				t.Fatal("folder was collapsed on initial load")
			}
			click("Collapse folder " + assetFolder)
			if tester.HasExactText("meta.prefab") || !tester.HasExactText("setup.go") {
				t.Fatal("collapse hid the wrong subtree")
			}
			updated := *snapshot.Peek()
			updated.BusyMessage = "Refreshing repository…"
			snapshot.Set(&updated)
			tester.Frame()
			if tester.HasExactText("meta.prefab") {
				t.Fatal("folder reopened on background snapshot")
			}
			click("Expand folder " + assetFolder)
			click("meta.prefab")
			if picked != path {
				t.Fatalf("file selection = %q, want %q", picked, path)
			}
			row, ok := tester.Find("meta.prefab")
			if !ok {
				t.Fatal("selected filename absent")
			}
			img := tester.Image()
			expected := theme.ForAppearance(vm.DarkMode).FileSelectedBg
			pixel := img.RGBAAt(int(row.X)-24, int(row.Y+row.H/2))
			if pixel.R != expected.R || pixel.G != expected.G || pixel.B != expected.B {
				t.Errorf("selected row background near filename = %v, want %v", pixel, expected)
			}
			click("Filter files")
			tester.Type("old.prefab")
			if !tester.HasExactText("meta.prefab") || tester.HasExactText("setup.go") || !tester.HasExactText("1/2") {
				t.Fatal("rename-source filter did not keep only the matching file")
			}
			click("Tree")
			if !tester.HasExactText("Flat") || tester.HasExactText("firebull") || !tester.HasExactText("meta.prefab") {
				t.Fatal("Flat mode did not preserve filtered results")
			}
		})
	}
}

func TestActiveRepoExplorerAtBothWindowSizes(t *testing.T) {
	for _, size := range []struct{ w, h float32 }{{960, 600}, {1360, 840}} {
		t.Run(fmt.Sprintf("%.0fx%.0f", size.w, size.h), func(t *testing.T) {
			vm := sampleViewModel()
			vm.Branches = []model.BranchInfo{
				{Name: "worktree-active", FullRef: "refs/heads/worktree-active", IsCurrent: true},
				{Name: "topic-local", FullRef: "refs/heads/topic-local"},
				{Name: "origin/team-remote", FullRef: "refs/remotes/origin/team-remote", IsRemote: true},
			}
			vm.Tags = []model.TagInfo{{Name: "v2.3.4"}}
			var navigated MiddleTab
			picked := "(none)"
			tester := ui.NewTester(func() {
				Root(vm, Actions{
					SetMiddleTab:     func(tab MiddleTab) { navigated = tab },
					SetHistoryBranch: func(ref string) { picked = ref },
				})
			}, size.w, size.h)
			checkBounds := func(label string) ui.Rect {
				t.Helper()
				rect, ok := tester.Find(label)
				if !ok || rect.W <= 0 || rect.H <= 0 || rect.X+rect.W > theme.SidebarWidth || rect.Y+rect.H > size.h {
					t.Errorf("%q is outside the sidebar viewport: %+v", label, rect)
				}
				return rect
			}
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			top := checkBounds("Filter repositories")
			bottom := checkBounds("Collapse Active Repo Explorer")
			if top.Y >= bottom.Y {
				t.Fatal("explorer appeared above the repository pane")
			}
			for _, label := range []string{"All Commits", "Branch Review", "Filter branches and tags", "Collapse Branches", "worktree-active"} {
				checkBounds(label)
			}
			click("Branch Review")
			if navigated != TabBranch {
				t.Errorf("Branch Review routed to %v", navigated)
			}
			click("All Commits")
			if picked != "" {
				t.Errorf("All Commits selected %q", picked)
			}
			click("topic-local")
			if picked != "refs/heads/topic-local" {
				t.Errorf("branch clicked %q", picked)
			}
			click("Collapse Branches")
			if tester.HasExactText("topic-local") {
				t.Fatal("collapsed branches are still exposed")
			}
			refList, _ := tester.Find("Collapse Remotes")
			tester.Scroll(refList.Center(), 0, 90)
			checkBounds("v2.3.4")
			click("v2.3.4")
			if picked != "refs/tags/v2.3.4" {
				t.Errorf("tag clicked %q", picked)
			}
			click("Filter branches and tags")
			tester.Type("no matches")
			if tester.HasExactText("v2.3.4") || tester.HasExactText("team-remote") {
				t.Fatal("refs were not filtered")
			}
			click("Collapse Active Repo Explorer")
			if tester.HasExactText("Filter branches and tags") {
				t.Fatal("collapsed explorer still shows quick navigation")
			}
			click("Expand Active Repo Explorer")
			checkBounds("Filter branches and tags")
		})
	}
}

func TestExplorerCapsUnfilteredTagsAndLargeRemoteGroups(t *testing.T) {
	vm := &ViewModel{}
	for i := range 10 {
		name := fmt.Sprintf("origin/feature-%02d", i)
		vm.Branches = append(vm.Branches, model.BranchInfo{Name: name, FullRef: "refs/remotes/" + name, IsRemote: true})
	}
	for i := range 55 {
		vm.Tags = append(vm.Tags, model.TagInfo{Name: fmt.Sprintf("v%02d", 55-i)})
	}
	rows := explorerRows(vm, "", nil, false)
	find := func(rows []explorerEntry, id string) int {
		return slices.IndexFunc(rows, func(row explorerEntry) bool { return row.id == id })
	}
	remote := find(rows, "remote:origin")
	if remote < 0 || rows[remote].open || find(rows, "refs/remotes/origin/feature-00") >= 0 {
		t.Error("large remote group was not initially collapsed")
	}
	newest, fiftieth := find(rows, "refs/tags/v55"), find(rows, "refs/tags/v06")
	if newest < 0 || fiftieth-newest != 49 || find(rows, "refs/tags/v05") >= 0 || find(rows, "show-tags") < 0 {
		t.Error("initial tag list did not show the 50 newest tags")
	}
	if find(explorerRows(vm, "", nil, true), "refs/tags/v01") < 0 || find(explorerRows(vm, "v01", nil, false), "refs/tags/v01") < 0 {
		t.Error("show all or filtering could not reach the oldest tag")
	}
}

func TestLongCommitSubjectKeepsBranchPillsAtMinimumWidth(t *testing.T) {
	measure := func(subject string) map[string]float32 {
		vm := sampleViewModel()
		vm.MiddleTab = TabHistory
		vm.Commits = []model.CommitItem{{
			Hash: "1111111aaaa", Subject: subject, Author: "Alice", Date: time.Now(),
			Refs: []string{"HEAD -> dev", "origin/develop"},
		}}
		vm.CommitMaxLanes = history.BuildGraph(vm.Commits, vm.Commits[0].Hash)
		tester := ui.NewTester(func() { Root(vm, Actions{}) }, 960, 600)
		widths := make(map[string]float32)
		for _, label := range []string{"✓", "dev", "origin/develop", subject} {
			bounds, ok := tester.Find(label)
			if !ok || bounds.W <= 0 {
				t.Fatalf("missing rendered %q: %+v", label, bounds)
			}
			widths[label] = bounds.W
		}
		return widths
	}
	short := measure("Fix history")
	subject := strings.Repeat("long subject", 10)
	long := measure(subject)
	for _, label := range []string{"✓", "dev", "origin/develop"} {
		if long[label] < short[label]-1 {
			t.Errorf("%q shrank from %.1f to %.1f DIPs with a 120-character subject", label, short[label], long[label])
		}
	}
}

func TestV4LongRefPillUsesNaturalWidth(t *testing.T) {
	const name = "origin/feature/v2.0.0-bytedance"
	p := theme.Light()
	natural := ui.NewTester(func() {
		ui.Row().Children(func() {
			ui.Text(name).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.NoShrink(true))
		})
	}, 800, 60)
	want, ok := natural.Find(name)
	if !ok || want.W <= 168 {
		t.Fatalf("fixture did not exceed old pill cap: %+v", want)
	}
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.Branches = []model.BranchInfo{
		{Name: "origin/HEAD", FullRef: "refs/remotes/origin/HEAD", IsRemote: true},
		{Name: name, FullRef: "refs/remotes/" + name, IsRemote: true},
	}
	vm.Commits = []model.CommitItem{{
		Hash: "1111111aaaa", Subject: strings.Repeat("Long subject ", 16), Author: "Alice",
		Refs: []string{"origin/HEAD -> origin/main", "upstream/HEAD", "HEAD -> main", "tag: v4", "release", name},
	}}
	vm.CommitMaxLanes = history.BuildGraph(vm.Commits, vm.Commits[0].Hash)
	tester := ui.NewTester(func() { Root(vm, Actions{}) }, 1360, 840)
	if got, ok := tester.Find(name); !ok || got.W < want.W-1 {
		t.Errorf("installed pill width %+v, natural text width %.1f", got, want.W)
	}
	if tester.HasText("origin/HEAD") || tester.HasText("upstream/HEAD") || tester.HasExactText("+2") {
		t.Error("symbolic remote HEAD appeared or consumed a ref slot")
	}
}

func TestV4DisplayPopoverStaysOpenAtMinimumSize(t *testing.T) {
	vm := sampleViewModel()
	vm.UIFontSize, vm.MonoFontSize = 16, 16
	vm.SelectedRepo.HealthStatus = model.HealthWarn
	vm.Branches = []model.BranchInfo{{Name: "release/v2", IsCurrent: true, Behind: 12}}
	vm.BusyMessage = "Fast-forwarding repository to its upstream branch…"
	snapshot := ui.NewSignal(&vm)
	adjust := func(uiDelta, monoDelta int) {
		next := *snapshot.Peek()
		next.UIFontSize += uiDelta
		next.MonoFontSize += monoDelta
		snapshot.Set(&next)
	}
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			AdjustUIFontSize:   func(step int) { adjust(step, 0) },
			AdjustMonoFontSize: func(step int) { adjust(0, step) },
			ResetFontSizes:     func() { next := *snapshot.Peek(); next.UIFontSize, next.MonoFontSize = 12, 12; snapshot.Set(&next) },
		}, nil)
	}, 960, 600)
	tester.SetTitleBar(ui.TitleBar{Height: 28, Left: 76})
	checkToolbar := func() {
		t.Helper()
		label := "Light"
		if !snapshot.Peek().DarkMode {
			label = "Dark"
		}
		for _, control := range []string{"Pull ↓12", "Health · Warn", "Aa ▾", label} {
			entry, ok := tester.AccessNamed(control)
			if r := entry.Bounds; !ok || r.X < 76 || r.X+r.W > 960 || r.Y+r.H > 36 {
				t.Fatalf("toolbar control %q outside 960×36: %+v", control, r)
			}
		}
	}
	checkToolbar()
	for _, button := range []string{"Aa ▾", "UI Font +", "Code Font +", "UI Font +", "Code Font +"} {
		if err := tester.Click(button); err != nil {
			t.Fatalf("click %s: %v", button, err)
		}
	}
	if next := snapshot.Peek(); next.UIFontSize != 18 || next.MonoFontSize != 18 {
		t.Fatalf("font stepping = %d/%d", next.UIFontSize, next.MonoFontSize)
	}
	if box, ok := tester.Find("Code Font"); !ok || box.X < 0 || box.X+box.W > 960 || box.Y < 36 {
		t.Errorf("popover failed to stay open under anchor: %+v", box)
	}
	checkToolbar()
	if err := tester.Click("Reset to Default"); err != nil || snapshot.Peek().UIFontSize != 12 || snapshot.Peek().MonoFontSize != 12 {
		t.Errorf("popover reset failed: %v", err)
	}
}

func TestV4ScaledVirtualRows(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab, vm.FileTreeMode = TabHistory, false
	vm.Branches = []model.BranchInfo{
		{Name: "one", FullRef: "refs/heads/one"}, {Name: "two", FullRef: "refs/heads/two"},
	}
	m := theme.MetricsForFontSize(16, 16)
	vm.Commits = []model.CommitItem{
		{Hash: "1111111aaaa", Subject: "First subject", Author: "Alice"},
		{Hash: "2222222bbbb", Subject: "Second subject", Author: "Bob"},
		{Hash: "3333333cccc", Subject: "Third subject", Author: "Charlie"},
	}
	vm.CommitMaxLanes = history.BuildGraph(vm.Commits, vm.Commits[0].Hash)
	vm.SelectedCommitHash, vm.SelectedCommitDetail = vm.Commits[0].Hash, &vm.Commits[0]
	vm.CommitFiles = []model.FileChange{{Path: "alpha.go", Status: "M"}, {Path: "beta.go", Status: "A"}}
	vm.CurrentDiff.Hunks[0].Lines = []model.DiffLine{
		{Text: "firstDiffLine", OldLine: 1, NewLine: 1}, {Text: "secondDiffLine", OldLine: 2, NewLine: 2},
	}
	snapshot := ui.NewSignal(&vm)
	tester := ui.NewTester(func() { LiveRoot(snapshot, Actions{}, nil) }, 1360, 840)
	zoom := vm
	zoom.UIFontSize, zoom.MonoFontSize = 16, 16
	snapshot.Set(&zoom)
	tester.Frame()
	for _, rows := range []struct {
		first, second string
		gap           float32
	}{
		{"First subject", "Second subject", m.CommitRowHeight},
		{"Second subject", "Third subject", m.CommitRowHeight},
		{"alpha.go", "beta.go", m.FileRowHeight},
		{"firstDiffLine", "secondDiffLine", m.DiffLineHeight},
		{"Branch one", "Branch two", m.ExplorerRowHeight},
	} {
		a, foundA := tester.Find(rows.first)
		b, foundB := tester.Find(rows.second)
		if !foundA || !foundB || a.Y+a.H > b.Y+.01 || a.H < 15 || b.Y-a.Y < rows.gap-.1 || b.Y+b.H > 840 {
			t.Errorf("%s and %s have overlapping or clipped bounds %v and %v, expected %.0f pitch", rows.first, rows.second, a, b, rows.gap)
		}
	}
}

func TestV4AsymmetricFontBounds(t *testing.T) {
	for _, scale := range [][2]int{{10, 20}, {18, 10}} {
		t.Run(fmt.Sprintf("%d/%d", scale[0], scale[1]), func(t *testing.T) {
			p := theme.ForAppearanceAndScale(false, scale[0], scale[1])
			const ref = "origin/topic"
			vm := sampleViewModel()
			vm.SelectedRepo.Behind = 123
			c := model.CommitItem{Hash: "abcdef123", ShortHash: "abcdef1", Subject: "Edited fixture", Author: "Alice", Refs: []string{ref}}
			var staged bool
			tester := ui.NewTester(func() {
				ui.Themed(p.UITheme()).Children(func() {
					ui.Column().Style(s.Width(s.Fill)).Children(func() {
						ui.Text("Caption reference").Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption))
						ui.Column().Label("Repository row").Children(func() {
							sidebarRepoRow(p, vm, *vm.SelectedRepo, Actions{})
						})
						ui.Column().Label("Tag row").Children(func() {
							explorerRef(p, &vm, explorerEntry{id: "refs/tags/v4", label: "v4", glyph: refTag}, Actions{}, nil, nil)
						})
						ui.Column().Label("Stash row").Children(func() {
							explorerStash(p, &vm, model.StashItem{Ref: "stash@{2}", Message: "Fixture stash"}, Actions{})
						})
						ui.Column().Label("Commit row").Children(func() {
							commitGraphRow(p, c, func() s.Length { return s.Px(40) }, false, Actions{}, nil, &vm)
						})
						ui.Row().Label("Parent row").Children(func() {
							hashPill(p, "parent1", "Copy parent", p.TextMuted, s.Transparent, p.Accent, func() {})
						})
						ui.Column().Label("File row").Children(func() {
							fileChangeRow(p, fileTreeEntry{label: "code.go", file: model.FileChange{Path: "code.go", Status: "M"}}, false, false, 240, Actions{})
						})
						ui.Column().Label("Hunk row").Children(func() {
							diffHunkHeaderRow(p, vm, vm.CurrentDiff.Hunks[0], Actions{
								StageHunk: func(_ model.DiffHunk, _ bool) { staged = true },
							})
						})
						DiffLineView(p, model.DiffLine{Text: "First code line", OldLine: 301, NewLine: 301}, true)
						DiffLineView(p, model.DiffLine{Text: "Second code line", OldLine: 302, NewLine: 302}, true)
					})
				})
			}, 960, 600)
			bounds := func(label string) ui.Rect {
				t.Helper()
				r, ok := tester.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 {
					t.Fatalf("missing %q: %+v", label, r)
				}
				return r
			}
			caption := bounds("Caption reference")
			for _, pair := range [][2]string{
				{"↓123", "Repository row"}, {"v4", "Tag row"}, {"stash@{2}", "Stash row"},
				{ref, "Commit row"}, {"abcdef1", "Commit row"}, {"parent1", "Parent row"}, {"M", "File row"},
			} {
				text, row := bounds(pair[0]), bounds(pair[1])
				if math.Abs(float64(text.H-caption.H)) > 1 || text.Y < row.Y || text.Y+text.H > row.Y+row.H+.1 {
					t.Errorf("%q with caption height %.1f is outside %q or mis-scaled: text %+v, row %+v", pair[0], caption.H, pair[1], text, row)
				}
			}
			hunk := bounds("Hunk row")
			button, ok := tester.AccessNamed("Stage Hunk")
			if !ok || hunk.H != p.HunkHeaderHeight || button.Bounds.H != max(20, p.SearchHeight-4) ||
				button.Bounds.Y < hunk.Y || button.Bounds.Y+button.Bounds.H > hunk.Y+hunk.H {
				t.Errorf("stage action %+v does not fit hunk row %+v", button.Bounds, hunk)
			}
			if err := tester.Click("Stage Hunk"); err != nil || !staged {
				t.Errorf("stage action was unreachable: %v", err)
			}
			first, second := bounds("First code line"), bounds("Second code line")
			if math.Abs(float64(second.Y-first.Y-p.DiffLineHeight)) > .1 || first.Y+first.H > second.Y+.1 ||
				first.H < float32(scale[1]) {
				t.Errorf("code lines do not fit at %.1f pitch: %+v and %+v", p.DiffLineHeight, first, second)
			}
		})
	}
}

func TestV4DetachedHeadActionLabels(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.SelectedWorktree.IsDetached = true
	vm.Branches = []model.BranchInfo{{Name: "topic", FullRef: "refs/heads/topic"}}
	vm.Commits = []model.CommitItem{{Hash: "123456789", Subject: "Detached commit"}}
	tester := ui.NewTester(func() { Root(vm, Actions{}) }, 960, 600)
	for row, labels := range map[string][]string{
		"Branch topic":    {"Merge 'topic' into 'HEAD'", "Rebase 'HEAD' onto 'topic'"},
		"Detached commit": {"Reset 'HEAD' to Here…"},
	} {
		if err := tester.RightClick(row); err != nil {
			t.Fatal(err)
		}
		items := tester.Menu()
		for _, label := range labels {
			if !slices.Contains(items, label) {
				t.Errorf("menu for %q is missing %q: %v", row, label, items)
			}
		}
		tester.Key(0, ui.KeyEscape)
	}
}

func TestV4ActionDialogRecolorsWithoutLosingDraft(t *testing.T) {
	vm := sampleViewModel()
	vm.DarkMode = false
	vm.ActionDialog = &ActionDialog{ID: 1, Kind: ActionNewBranch, Base: "develop"}
	snapshot := ui.NewSignal(&vm)
	var draft ActionInput
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{SubmitActionDialog: func(_ uint64, input ActionInput) { draft = input }}, nil)
	}, 960, 600)
	checkPanel := func(p theme.Palette) {
		t.Helper()
		title, ok := tester.Find("New Branch")
		if !ok {
			t.Fatal("new branch dialog is missing")
		}
		assertPaintColor(t, tester, int(title.X)-6, int(title.Center().Y), p.BgElevated, "open action dialog")
	}
	checkPanel(theme.Light())
	if err := tester.Click("Checkout new branch"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("feature/my-branch"); err != nil {
		t.Fatal(err)
	}
	tester.Type("feature/draft")
	dark := vm
	dark.DarkMode = true
	snapshot.Set(&dark)
	tester.Frame()
	checkPanel(theme.Dark())
	if err := tester.Click("Create Branch"); err != nil || draft.Text != "feature/draft" || draft.Option {
		t.Errorf("recoloring lost dialog state: %+v, %v", draft, err)
	}
}

func TestV4WorkingFileContextMenu(t *testing.T) {
	vm := sampleViewModel()
	vm.FileTreeMode = false
	var dialog ActionDialog
	var unstaged string
	tester := ui.NewTester(func() {
		Root(vm, Actions{
			OpenActionDialog: func(d ActionDialog) { dialog = d },
			StageFile:        func(string) {},
			UnstageFile:      func(path string) { unstaged = path },
			RequestDiscard:   func(string) {},
		})
	}, 960, 600)
	if err := tester.RightClick("README.md"); err != nil {
		t.Fatal(err)
	}
	want := []string{"Stage", "Discard Changes…", "Stash This File…", "-", "File History", "-",
		"Copy Relative Path", "Open in Cursor", "Reveal in Finder"}
	if got := tester.Menu(); !slices.Equal(got, want) {
		t.Fatalf("working file menu = %q, want %q", got, want)
	}
	if err := tester.ChooseMenuItem("Stash This File…"); err != nil || dialog.Kind != ActionSaveStash || dialog.File != "README.md" {
		t.Fatalf("partial stash dialog = %+v, error %v", dialog, err)
	}
	if err := tester.RightClick("parser.go"); err != nil {
		t.Fatal(err)
	}
	if items := tester.Menu(); !slices.Contains(items, "Unstage") || slices.Contains(items, "Discard Changes…") {
		t.Fatalf("staged file menu = %q", items)
	}
	if err := tester.ChooseMenuItem("Unstage"); err != nil || unstaged != "internal/diff/parser.go" {
		t.Fatalf("unstaged file = %q, error %v", unstaged, err)
	}
	if err := tester.Click("Stash"); err != nil || dialog.Kind != ActionSaveStash || dialog.File != "" {
		t.Fatalf("full stash dialog = %+v, error %v", dialog, err)
	}
}

func TestV4NativeBranchCommitAndStashActions(t *testing.T) {
	vm := sampleViewModel()
	vm.UIFontSize, vm.MonoFontSize = 16, 16
	vm.MiddleTab, vm.FileTreeMode = TabHistory, false
	vm.Changes = nil
	vm.SelectedRepo.StagedCount, vm.SelectedRepo.UnstagedCount, vm.SelectedRepo.UntrackedCount = 0, 0, 0
	vm.Branches = []model.BranchInfo{
		{Name: "develop", FullRef: "refs/heads/develop", IsCurrent: true},
		{Name: "topic", FullRef: "refs/heads/topic"},
	}
	vm.SelectedWorktree.Branch = "develop"
	vm.SelectedWorktree.IsDirty = false
	vm.Commits = []model.CommitItem{{Hash: "123456789abc", Subject: "Commit menu specimen", Body: "Full body", HasBody: true}}
	vm.SelectedCommitHash, vm.SelectedCommitDetail = vm.Commits[0].Hash, &vm.Commits[0]
	vm.CommitFiles = []model.FileChange{{Path: "doc/file.go", Status: "M"}}
	vm.Stashes = []model.StashItem{{Ref: "stash@{0}", Hash: "abcdefg", Branch: "develop", Message: "Draft stash"}}
	snapshot := ui.NewSignal(&vm)
	var dialog ActionDialog
	var input ActionInput
	publish := func(apply func(*ViewModel)) {
		next := *snapshot.Peek()
		apply(&next)
		snapshot.Set(&next)
	}
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			OpenActionDialog: func(d ActionDialog) {
				dialog = d
				d.ID = 1
				publish(func(vm *ViewModel) { vm.ActionDialog = &d })
			},
			CloseActionDialog:     func() { publish(func(vm *ViewModel) { vm.ActionDialog = nil }) },
			SubmitActionDialog:    func(_ uint64, submitted ActionInput) { input = submitted },
			FileHistory:           func(file string) { publish(func(vm *ViewModel) { vm.CommitFileFilter = file }) },
			ClearCommitFileFilter: func() { publish(func(vm *ViewModel) { vm.CommitFileFilter = "" }) },
			SelectStash: func(item model.StashItem) {
				publish(func(vm *ViewModel) {
					vm.SelectedStash = &item
					vm.StashFiles = []model.FileChange{{Path: "stashed.go", Status: "M"}}
				})
			},
		}, nil)
	}, 960, 600)
	tester.SetSystemMenus(true)
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	menu := func(row string, labels ...string) {
		t.Helper()
		if err := tester.RightClick(row); err != nil {
			t.Fatal(err)
		}
		items := tester.Menu()
		if items == nil {
			t.Fatalf("no native menu for %s", row)
		}
		for _, want := range labels {
			if !slices.Contains(items, want) {
				t.Errorf("menu for %q is missing %q", row, want)
			}
		}
	}
	choose := func(label string) {
		t.Helper()
		if err := tester.ChooseMenuItem(label); err != nil {
			t.Fatal(err)
		}
	}
	menu("topic", "Checkout 'topic'", "New Branch from 'topic'…", "Fast-Forward to 'topic'",
		"Merge 'topic' into 'develop'", "Rebase 'develop' onto 'topic'", "Push 'topic'", "Rename 'topic'…", "Delete 'topic'", "Copy Branch Name")
	choose("Copy Branch Name")
	if tester.Clipboard() != "topic" {
		t.Errorf("branch clipboard = %q", tester.Clipboard())
	}
	target, ok := tester.Find("Branch topic")
	source, found := tester.Find("Branch develop")
	if !ok || !found {
		t.Fatal("missing drop rows")
	}
	self := source.Center()
	tester.Drag(self, ui.Point{X: self.X + 20, Y: self.Y})
	if dialog.Kind != "" {
		t.Fatal("self drop opened a dialog")
	}
	tester.Drag(source.Center(), target.Center())
	for _, label := range []string{"develop  →  topic", "Merge 'develop' into 'topic'…", "Rebase 'develop' on 'topic'…", "Fast-Forward 'topic' to 'develop'"} {
		if !tester.HasText(label) {
			t.Errorf("branch drop dialog missing %q", label)
		}
	}
	if dialog.Source.FullRef != "refs/heads/develop" || dialog.Target.FullRef != "refs/heads/topic" {
		t.Fatalf("unexpected drop payload %+v", dialog)
	}
	click("Create merge commit (--no-ff)")
	click("Merge 'develop' into 'topic'…")
	if input.DropAction != "merge" || !input.Option {
		t.Fatalf("merge submit input = %+v", input)
	}
	click("Cancel")
	menu("Commit menu specimen", "Cherry-Pick Commit", "Revert Commit", "Reset 'develop' to Here…", "New Branch Here…", "Create Tag Here…",
		"Copy Commit SHA", "Copy Commit Message")
	choose("Copy Commit Message")
	if tester.Clipboard() != "Commit menu specimen\n\nFull body" {
		t.Errorf("commit message clipboard = %q", tester.Clipboard())
	}
	menu("Commit menu specimen")
	choose("Reset 'develop' to Here…")
	if !tester.HasText("Reset (Mixed)") {
		t.Fatal("Mixed reset was not the default")
	}
	click("Hard")
	if !tester.HasText("Destructive:") {
		t.Fatal("hard reset warning absent")
	}
	click("Hard Reset")
	if input.ResetMode != model.ResetHard {
		t.Fatalf("reset submit input = %+v", input)
	}
	click("Cancel")
	menu("Commit menu specimen")
	choose("New Branch Here…")
	click("feature/my-branch")
	tester.Type("topic/test")
	click("Create Branch")
	if input.Text != "topic/test" || !input.Option || dialog.Base != "123456789abc" {
		t.Fatalf("quick input = %+v, target %+v", input, dialog)
	}
	click("Cancel")
	menu("file.go", "File History", "Copy Relative Path", "Open in Cursor", "Reveal in Finder")
	choose("File History")
	if !tester.HasText("File: file.go") {
		t.Fatal("file history chip missing")
	}
	if r, ok := tester.Find("Clear file history filter"); !ok || r.X+r.W > 960 {
		t.Fatalf("file history chip outside the window: %+v", r)
	}
	click("Clear file history filter")
	if snapshot.Peek().CommitFileFilter != "" {
		t.Fatal("file history chip failed to clear")
	}
	// Stashes sit below the refs and may start outside the explorer viewport.
	explorer, _ := tester.Find("Filter branches and tags")
	tester.Scroll(ui.Point{X: explorer.Center().X, Y: 560}, 0, 320)
	menu("Draft stash", "Apply Stash", "Pop Stash", "Drop Stash…")
	choose("Drop Stash…")
	if !tester.HasText("Drop stash@{0}?") {
		t.Fatal("stash drop confirmation absent")
	}
	click("Cancel")
	click("Draft stash")
	for _, label := range []string{"Stashes", "stashed.go", "Apply", "Pop", "Drop"} {
		if !tester.HasText(label) {
			t.Errorf("stash inspection missing %q", label)
		}
	}
}

func TestSelectedFileActionsKeepInverseTextAndPointerStates(t *testing.T) {
	for _, p := range []theme.Palette{theme.Light(), theme.Dark()} {
		tester := ui.NewTester(func() {
			ui.Themed(p.UITheme()).Children(func() {
				ui.Column().Children(func() {
					for _, staged := range []bool{false, true} {
						path := "changed.go"
						if staged {
							path = "staged.go"
						}
						entry := fileTreeEntry{label: path, editable: true, file: model.FileChange{Path: path, Status: "M", Staged: staged}}
						fileChangeRow(p, entry, true, true, 280, Actions{
							StageFile: func(string) {}, UnstageFile: func(string) {}, RequestDiscard: func(string) {},
						})
					}
				})
			})
		}, 280, 100)
		for _, label := range []string{"Stage changed.go", "Discard changed.go", "Unstage staged.go"} {
			box, ok := tester.Find(label)
			if !ok {
				t.Fatalf("missing selected action %q", label)
			}
			img := tester.Image()
			brightest := uint8(0)
			for y := int(box.Y); y < int(box.Y+box.H); y++ {
				for x := int(box.X); x < int(box.X+box.W); x++ {
					pixel := img.RGBAAt(x, y)
					brightest = max(brightest, min(pixel.R, pixel.G, pixel.B))
				}
			}
			if brightest < 245 {
				t.Errorf("dark=%v %q glyph lacks inverse text, brightest neutral channel %d", p.Dark, label, brightest)
			}
			x, y := int(box.Center().X), int(box.Y)+2
			tester.MoveTo(box.Center())
			assertPaintColor(t, tester, x, y, p.TextInverse.Alpha(.22).Over(p.FileSelectedBg), label+" hovered")
			tester.Press(box.Center(), 0)
			assertPaintColor(t, tester, x, y, p.TextInverse.Alpha(.32).Over(p.FileSelectedBg), label+" pressed")
			tester.Release(box.Center())
		}
	}
}

func TestExplorerAndInspectorHoverAndCollapsedDivider(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.DarkMode = false
	vm.Branches = []model.BranchInfo{{Name: "topic/hover", FullRef: "refs/heads/topic/hover"}}
	p := theme.ForAppearance(vm.DarkMode)
	tester := ui.NewTester(func() { Root(vm, Actions{}) }, 960, 600)
	for _, label := range []string{"Branch Review", "topic/hover"} {
		box, ok := tester.Find(label)
		if !ok {
			t.Fatalf("missing explorer row %q", label)
		}
		spot := ui.Point{X: box.X + box.W - 16, Y: box.Center().Y}
		tester.MoveTo(spot)
		assertPaintColor(t, tester, int(spot.X), int(spot.Y), p.BgHover.Over(p.BgSidebar), label+" hovered")
	}
	tab, ok := tester.Find("Changes")
	if !ok {
		t.Fatal("missing Changes inspector tab")
	}
	tester.MoveTo(tab.Center())
	assertPaintColor(t, tester, int(tab.X)-4, int(tab.Center().Y), p.BgElevated, "active inspector tab hovered")
	if err := tester.Click("Collapse Active Repo Explorer"); err != nil {
		t.Fatal(err)
	}
	tester.MoveTo(ui.Point{X: 500, Y: 100})
	header, ok := tester.Find("Expand Active Repo Explorer")
	if !ok {
		t.Fatal("missing collapsed explorer header")
	}
	assertPaintColor(t, tester, 200, int(header.Y)-1, p.BorderHairline.Over(p.BgSidebar), "collapsed explorer divider")
}

func TestDeepFileTreeKeepsOneIndentStep(t *testing.T) {
	for _, depth := range []int{7, 8, 12} {
		if got := folderIndent(depth); got != 106 || got+theme.FileTreeIndentStep != 120 {
			t.Errorf("depth %d folder indent = %.0f, want 106 with room for a 14-pixel file indent", depth, got)
		}
	}
}

func assertPaintColor(t *testing.T, tester *ui.Tester, x, y int, want s.Color, state string) {
	t.Helper()
	got := tester.Image().RGBAAt(x, y)
	for _, channels := range [][2]uint8{{got.R, want.R}, {got.G, want.G}, {got.B, want.B}} {
		delta := int(channels[0]) - int(channels[1])
		if delta < -2 || delta > 2 {
			t.Errorf("%s pixel at (%d, %d) = %v, want RGB(%d, %d, %d)", state, x, y, got, want.R, want.G, want.B)
			break
		}
	}
}
