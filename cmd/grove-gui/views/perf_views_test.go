package views

import (
	"fmt"
	"testing"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestPerfIconsRestoreCopyMoved(t *testing.T) {
	p := theme.Dark()
	items := make([]int, 40)
	for i := range items {
		items[i] = i
	}
	tester := ui.NewTester(func() {
		ui.Themed(p.UITheme()).Children(func() {
			ui.List(items, func(i int) int { return i }, func(i int, _ ui.ListRow) {
				ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Align(s.Center), s.Gap(6), s.Padding(0, 8)).Children(func() {
					vecChevron(i%2 == 0, p.TextMuted)
					vecRepoFolder(p.TextMuted)
					scaledBranchIcon(13, p.Accent)
					vecWarnTriangle(p.HealthWarn)
					ui.Text(fmt.Sprintf("repo-%02d", i)).Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
				})
			}).RowHeight(28).Style(s.Width(280), s.Height(240))
		})
	}, 280, 240)

	before := tester.Stats().Moved
	tester.Scroll(ui.Point{X: 120, Y: 120}, 0, 28)
	after := tester.Stats().Moved
	if after <= before {
		t.Fatalf("expected copyMoved fast-path for SVG icons on whole-pixel scroll, got Moved %d -> %d", before, after)
	}
}

func TestPerfLiveDiffViewSurvivesBlockedAndSideBySide(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.SelectedStash = nil
	vm.SelectedFilePath = "pkg/calc.go"
	vm.SelectedFileStaged = false
	vm.DiffRevision = 1
	vm.CurrentDiff = &model.FileDiff{
		Path:   "pkg/calc.go",
		Status: "M",
		Hunks: []model.DiffHunk{{
			Header:   "@@ -1,3 +1,3 @@",
			OldStart: 1, OldCount: 3, NewStart: 1, NewCount: 3,
			Lines: []model.DiffLine{
				{Kind: model.DiffContext, OldLine: 1, NewLine: 1, Text: "const needleOne = 1"},
				{Kind: model.DiffDeletion, OldLine: 2, Text: "oldVal := 2"},
				{Kind: model.DiffAddition, NewLine: 2, Text: "needleTwo := 3"},
			},
		}},
	}
	snap := ui.NewSignal(&vm)
	stagedCalls := 0
	act := Actions{
		StageHunk:        func(model.DiffHunk, bool) { stagedCalls++ },
		ToggleSideBySide: func() {
			next := *snap.Peek()
			next.SideBySide = !next.SideBySide
			snap.Set(&next)
		},
	}

	tester := ui.NewTester(func() {
		LiveRoot(snap, act, NewSplitState())
	}, 1200, 720)

	// Open FindBar and type query.
	v6Click(t, tester, "Find in diff")
	tester.Type("needle")
	if !tester.HasText("1 of 2") {
		t.Fatalf("expected FindBar '1 of 2', texts=%v", tester.Texts())
	}

	// Background BusyMessage flips actionsBlocked: FindBar must remain mounted and Stage Hunk disabled.
	blocked := *snap.Peek()
	blocked.BusyMessage = "Fetching…"
	snap.Set(&blocked)
	tester.Frame()
	if !tester.HasText("1 of 2") {
		t.Fatal("FindBar state was wiped when actionsBlocked changed")
	}
	if node, ok := tester.AccessByRole(ui.RoleButton, "Stage Hunk"); !ok || !node.Disabled {
		t.Fatalf("Stage Hunk should be disabled while actionsBlocked, got ok=%v node=%+v", ok, node)
	}

	// Unblock and toggle Side-by-Side: FindBar stays mounted while layout switches to split view.
	unblocked := *snap.Peek()
	unblocked.BusyMessage = ""
	snap.Set(&unblocked)
	tester.Frame()
	v6Click(t, tester, "Side-by-Side")
	if !tester.HasText("1 of 2") {
		t.Fatal("FindBar state was wiped when toggling Side-by-Side")
	}
	if !snap.Peek().SideBySide {
		t.Fatal("SideBySide did not toggle on")
	}
	if !tester.HasText("needleTwo := 3") {
		t.Fatal("split diff line missing after Side-by-Side toggle")
	}
}

func TestPerfToolbarProgressAndToastStability(t *testing.T) {
	vm := sampleViewModel()
	vm.BatchRunning = true
	vm.BatchProgress = &model.BatchProgress{Operation: "fetch", Total: 10, Completed: 1}
	snap := ui.NewSignal(&vm)

	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{}, NewSplitState())
	}, 1200, 720)

	madeBefore := tester.Stats().Made
	for completed := 2; completed <= 4; completed++ {
		next := *snap.Peek()
		next.BatchProgress = &model.BatchProgress{Operation: "fetch", Total: 10, Completed: completed}
		snap.Set(&next)
		tester.Frame()
	}
	if got := tester.Stats().Made; got != madeBefore {
		t.Fatalf("BatchProgress ticks recreated toolbar nodes: Made %d -> %d", madeBefore, got)
	}

	// Settle a toast, then fire an unrelated VM update; toast animation must not replay.
	withToast := *snap.Peek()
	withToast.BatchRunning = false
	withToast.BatchProgress = nil
	withToast.Toast = &ToastMessage{ID: 11, Kind: ToastSuccess, Text: "Synced"}
	snap.Set(&withToast)
	tester.Frame()
	tester.Advance(250 * time.Millisecond)

	unrelated := *snap.Peek()
	unrelated.SelectedFilePath = "another/file.go"
	snap.Set(&unrelated)
	tester.Frame()
	if tester.Animating() {
		t.Fatal("unrelated ViewModel update replayed Toast animation")
	}
}
