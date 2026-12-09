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

func perfBenchmarkViewModel(withRevisions bool) ViewModel {
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.SelectedStash = nil
	vm.Groups = nil
	for g := range 4 {
		group := GroupSection{Name: fmt.Sprintf("group-%d", g)}
		for r := range 5 {
			p := fmt.Sprintf("/tmp/grove/group-%d/repo-%d", g, r)
			group.Repos = append(group.Repos, model.RepoSummary{
				Name:          fmt.Sprintf("repo-%d-%d", g, r),
				Path:          p,
				Group:         group.Name,
				Branch:        "main",
				UnstagedCount: r % 3,
				WorktreeCount: 1,
			})
		}
		vm.Groups = append(vm.Groups, group)
	}
	vm.SelectedRepo = &vm.Groups[0].Repos[0]
	vm.SelectedRepoPath = vm.SelectedRepo.Path
	vm.SelectedWorktreePath = vm.SelectedRepo.Path
	vm.Branches = make([]model.BranchInfo, 40)
	for i := range vm.Branches {
		vm.Branches[i] = model.BranchInfo{
			Name:      fmt.Sprintf("feature/team-%d/branch-%02d", i%4, i),
			FullRef:   fmt.Sprintf("refs/heads/feature/team-%d/branch-%02d", i%4, i),
			HeadSHA:   fmt.Sprintf("%040x", i+1),
			IsCurrent: i == 0,
		}
	}
	vm.Changes = make([]model.FileChange, 30)
	for i := range vm.Changes {
		vm.Changes[i] = model.FileChange{
			Path:   fmt.Sprintf("internal/pkg%d/file_%02d.go", i%5, i),
			Status: "M",
			Staged: i%3 == 0,
		}
	}
	vm.SelectedFilePath = vm.Changes[1].Path
	lines := make([]model.DiffLine, 120)
	for i := range lines {
		lines[i] = model.DiffLine{
			Kind:    model.DiffAddition,
			NewLine: i + 1,
			Text:    fmt.Sprintf("func handler%02d(ctx context.Context) error { return nil }", i),
			Tokens: []model.HighlightToken{
				{Text: "func", Type: "KeywordDeclaration"},
				{Text: " ", Type: "Text"},
				{Text: fmt.Sprintf("handler%02d", i), Type: "NameFunction"},
				{Text: "(ctx context.Context) error", Type: "Text"},
			},
		}
	}
	vm.CurrentDiff = &model.FileDiff{
		Path:   vm.SelectedFilePath,
		Status: "M",
		Hunks:  []model.DiffHunk{{Header: "@@ -1,120 +1,120 @@", OldStart: 1, OldCount: 120, NewStart: 1, NewCount: 120, Lines: lines}},
	}
	vm.CommitsRevision = 1
	vm.DiffRevision = 1
	if withRevisions {
		vm.SidebarRevision = 1
		vm.RefsRevision = 1
		vm.ChangesRevision = 1
		vm.ShortcutsRevision = 1
	}
	return vm
}

func TestPerfCommitTypingZeroWidgetRebuilds(t *testing.T) {
	vm := perfBenchmarkViewModel(true)
	vm.CommitSubject = "feat: "
	vm.CommitMessage = vm.CommitSubject
	snap := ui.NewSignal(&vm)
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{}, NewSplitState())
	}, 1440, 840)

	madeBefore := tester.Stats().Made
	text := vm.CommitSubject
	for _, ch := range "speed" {
		text += string(ch)
		next := *snap.Peek()
		next.CommitSubject = text
		next.CommitMessage = text
		snap.Set(&next)
		tester.Frame()
	}
	if delta := tester.Stats().Made - madeBefore; delta > 0 {
		t.Fatalf("CommitSubject typing recreated %d widgets across 5 frames (want 0)", delta)
	}
}

func BenchmarkGUICommitTypingFrame(b *testing.B) {
	vm := perfBenchmarkViewModel(true)
	snap := ui.NewSignal(&vm)
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{}, NewSplitState())
	}, 1440, 840)

	made0, painted0 := tester.Stats().Made, tester.Stats().Painted
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		next := *snap.Peek()
		next.CommitSubject = fmt.Sprintf("feat: optimize frame %d", i)
		next.CommitMessage = next.CommitSubject
		snap.Set(&next)
		tester.Frame()
	}
	b.StopTimer()
	b.ReportMetric(float64(tester.Stats().Made-made0)/float64(b.N), "made/op")
	b.ReportMetric(float64(tester.Stats().Painted-painted0)/float64(b.N), "painted/op")
}

func BenchmarkGUIIconListScrollFrame(b *testing.B) {
	p := theme.Dark()
	items := make([]int, 80)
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
			}).RowHeight(28).Style(s.Width(280), s.Height(336))
		})
	}, 280, 336)

	moved0, painted0 := tester.Stats().Moved, tester.Stats().Painted
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		dy := float32(28)
		if i%2 == 1 {
			dy = -28
		}
		tester.Scroll(ui.Point{X: 120, Y: 160}, 0, dy)
	}
	b.StopTimer()
	b.ReportMetric(float64(tester.Stats().Moved-moved0)/float64(b.N), "moved/op")
	b.ReportMetric(float64(tester.Stats().Painted-painted0)/float64(b.N), "painted/op")
}

func BenchmarkGUIDiffSpans(b *testing.B) {
	p := theme.Dark()
	tokens := []model.HighlightToken{
		{Text: "func", Type: "KeywordDeclaration"},
		{Text: " ", Type: "Text"},
		{Text: "compute", Type: "NameFunction", Changed: true},
		{Text: "(", Type: "Punctuation"},
		{Text: "x", Type: "NameVariable"},
		{Text: " ", Type: "Text"},
		{Text: "int", Type: "KeywordType"},
		{Text: ") ", Type: "Punctuation"},
		{Text: `"ok"`, Type: "LiteralString"},
		{Text: " // note", Type: "CommentSingle"},
	}
	b.ReportAllocs()
	b.ResetTimer()
	var sink []ui.Span
	for range b.N {
		sink = diffSpans(p, model.DiffAddition, tokens)
	}
	_ = len(sink)
}
