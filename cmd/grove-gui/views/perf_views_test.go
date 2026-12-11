package views

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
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
		StageHunk: func(model.DiffHunk, bool) { stagedCalls++ },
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
		vm.StagedChangeCount = 10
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

func TestPerfCommandPaletteReopenHitsCache(t *testing.T) {
	vm := perfBenchmarkViewModel(true)
	snap := ui.NewSignal(&vm)
	splits := NewSplitState()

	origBuild := buildPaletteItems
	var builds int
	buildPaletteItems = func(v *ViewModel, sp *SplitState, read func() *ViewModel, act Actions) ([]command.Item, map[string]func()) {
		builds++
		return origBuild(v, sp, read, act)
	}
	t.Cleanup(func() { buildPaletteItems = origBuild })

	var appearances []string
	act := Actions{
		SetAppearance: func(mode string) { appearances = append(appearances, mode) },
	}
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snap.Get, act)
		LiveRoot(snap, act, splits)
	}, 1280, 800)

	// First open builds once.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("Cmd+K did not open Command Palette")
	}
	if builds != 1 {
		t.Fatalf("first open builds = %d, want 1", builds)
	}

	// Close with Escape; unrelated ViewModel update while closed must not rebuild.
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if splits.commandPalette.Open.Peek() {
		t.Fatal("Escape did not close Command Palette")
	}
	next := *snap.Peek()
	next.CommitSubject = "feat: unrelated edit"
	snap.Set(&next)
	tester.Frame()
	if builds != 1 {
		t.Fatalf("closed update triggered rebuild: builds = %d, want 1", builds)
	}

	// Reopen with unchanged revisions hits cache (0 rebuilds) and still executes commands.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("second Cmd+K did not open Command Palette")
	}
	if builds != 1 {
		t.Fatalf("reopening Command Palette with unchanged revisions rebuilt items: builds = %d, want 1", builds)
	}
	if !tester.HasText("repo-0-0") {
		t.Fatal("cached Command Palette missing repository items on reopen")
	}
	tester.Type("Appearance: Dark")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if !slices.Equal(appearances, []string{"dark"}) {
		t.Fatalf("cached Command Palette action did not run: appearances = %v", appearances)
	}

	// Bumping RefsRevision invalidates the cache on next open.
	updated := *snap.Peek()
	updated.RefsRevision++
	updated.Branches = append(slices.Clone(updated.Branches), model.BranchInfo{
		Name:    "feat/cache-invalidation",
		FullRef: "refs/heads/feat/cache-invalidation",
		HeadSHA: "abcdef1234567890abcdef1234567890abcdef12",
	})
	snap.Set(&updated)
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	if builds != 2 {
		t.Fatalf("reopening after RefsRevision bump builds = %d, want 2", builds)
	}
	tester.Type("cache-invalidation")
	tester.Frame()
	if !tester.HasText("feat/cache-invalidation") {
		t.Fatal("Command Palette did not show new branch after RefsRevision bump")
	}
}

func perfTestPNGBytes(t testing.TB, r, g, b uint8) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := range 4 {
		for x := range 4 {
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPerfLazyDiffPNGNotDecodedInSideBySide(t *testing.T) {
	oldPNG := perfTestPNGBytes(t, 200, 40, 40)
	newPNG := perfTestPNGBytes(t, 40, 200, 40)
	diffPNG := perfTestPNGBytes(t, 244, 63, 94)

	oldSide := &model.ImageSide{Data: oldPNG, Format: "png", Width: 4, Height: 4, ByteSize: int64(len(oldPNG))}
	newSide := &model.ImageSide{Data: newPNG, Format: "png", Width: 4, Height: 4, ByteSize: int64(len(newPNG))}

	origDecode := decodeDiffPNG
	var diffPNGCalls atomic.Int32
	decodeDiffPNG = func(data []byte) (ui.ImageSource, error) {
		diffPNGCalls.Add(1)
		return origDecode(data)
	}
	t.Cleanup(func() { decodeDiffPNG = origDecode })

	vm := sampleViewModel()
	vm.DiffRevision = 1
	vm.CurrentDiff = &model.FileDiff{
		Kind:   model.DiffKindImage,
		Path:   "assets/hero.png",
		Status: "M",
		Image: &model.ImageDiff{
			Old:            oldSide,
			New:            newSide,
			DiffPNG:        diffPNG,
			TotalPixels:    16,
			ChangedPixels:  4,
			ChangedPercent: 25,
		},
	}
	snap := ui.NewSignal(&vm)
	tester := ui.NewTester(func() { liveDiffView(snap.Get, theme.Dark, Actions{}) }, 800, 520)

	awaitRendered(t, tester, "Onion Skin")
	if got := diffPNGCalls.Load(); got != 0 {
		t.Fatalf("DiffPNG decoded eagerly in Side-by-Side mode: calls = %d, want 0", got)
	}

	// Switching to Onion Skin must still not decode DiffPNG.
	v6Click(t, tester, "Onion Skin")
	if got := diffPNGCalls.Load(); got != 0 {
		t.Fatalf("DiffPNG decoded eagerly in Onion Skin mode: calls = %d, want 0", got)
	}

	// Clicking Pixel Diff triggers lazy decode exactly once.
	v6Click(t, tester, "Pixel Diff")
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
		tester.Frame()
		if diffPNGCalls.Load() == 1 && !tester.HasText("Decoding pixel diff…") {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if got := diffPNGCalls.Load(); got != 1 {
		t.Fatalf("DiffPNG decode calls after clicking Pixel Diff = %d, want 1", got)
	}
	if !tester.HasText("4 of 16 pixels changed") {
		t.Fatal("Pixel Diff stats missing after click")
	}
	if _, ok := tester.Find("Pixel difference image"); !ok {
		t.Fatal("Pixel difference image missing after click")
	}

	// Switching away and back to Pixel Diff reuses decoded bitmap without re-decoding.
	v6Click(t, tester, "Side-by-Side")
	v6Click(t, tester, "Pixel Diff")
	if got := diffPNGCalls.Load(); got != 1 {
		t.Fatalf("re-entering Pixel Diff re-decoded DiffPNG: calls = %d, want 1", got)
	}

	// Two-phase image preview: Old/New arrive first, DiffPNG arrives in Phase 2.
	diffPNGCalls.Store(0)
	phase1 := *snap.Peek()
	phase1.DiffRevision++
	phase1.DiffEnhancing = true
	phase1.CurrentDiff = &model.FileDiff{
		Kind:   model.DiffKindImage,
		Path:   "assets/phase2.png",
		Status: "M",
		Image:  &model.ImageDiff{Old: oldSide, New: newSide},
	}
	snap.Set(&phase1)
	awaitRendered(t, tester, "Onion Skin")
	if got := diffPNGCalls.Load(); got != 0 {
		t.Fatalf("Phase 1 image unexpectedly decoded DiffPNG: calls = %d", got)
	}

	// User enters Pixel Diff before Phase 2 completes and sees computing state.
	v6Click(t, tester, "Pixel Diff")
	if !tester.HasText("Computing pixel diff…") {
		t.Fatalf("expected computing indicator during Phase 1 Pixel Diff, texts=%v", tester.Texts())
	}

	// Phase 2 lands on the same DiffRevision with DiffPNG populated.
	phase2 := *snap.Peek()
	phase2.DiffEnhancing = false
	phase2.CurrentDiff = &model.FileDiff{
		Kind:   model.DiffKindImage,
		Path:   "assets/phase2.png",
		Status: "M",
		Image: &model.ImageDiff{
			Old:            oldSide,
			New:            newSide,
			DiffPNG:        diffPNG,
			TotalPixels:    16,
			ChangedPixels:  8,
			ChangedPercent: 50,
		},
	}
	snap.Set(&phase2)
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
		tester.Frame()
		if diffPNGCalls.Load() == 1 && !tester.HasText("Computing pixel diff…") && !tester.HasText("Decoding pixel diff…") {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if got := diffPNGCalls.Load(); got != 1 {
		t.Fatalf("Phase 2 DiffPNG decode calls = %d, want 1", got)
	}
	if !tester.HasText("50.00% changed") || !tester.HasText("8 of 16 pixels changed") {
		t.Fatalf("Phase 2 pixel diff stats did not update, texts=%v", tester.Texts())
	}
}

func TestPerfRound2ViewsFastPathCorrectness(t *testing.T) {
	// 1. Lazy diffLowerCache only lowercases NewLines when expanded context rows are queried.
	lines := make([]string, 200)
	for i := range lines {
		lines[i] = fmt.Sprintf("ContextLine_%03d", i+1)
	}
	diff := &model.FileDiff{
		Path:     "big.go",
		OldLines: lines,
		NewLines: slices.Clone(lines),
		Hunks: []model.DiffHunk{{
			OldStart: 100, OldCount: 1, NewStart: 100, NewCount: 1,
			Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 100, Text: "AddedNeedle"}},
		}},
	}
	cache := app.BuildDiffLowerCache(diff)
	if !app.DiffRowMatchesLower(cache, diffRow{Kind: diffRowUnified, Hunk: 0, Left: 0}, "addedneedle") {
		t.Fatal("hunk line did not match lowercased query")
	}
	if !app.DiffRowMatchesLower(cache, diffRow{Kind: diffRowContext, Right: 42}, "contextline_042") {
		t.Fatal("context row did not match lazy LowerForLine")
	}

	// 2. O(1) IsChangeFileSelected map cache for >4 selected files.
	selected := []string{"a.go", "b.go", "c.go", "d.go", "e.go", "f.go"}
	vm := ViewModel{
		ChangesRevision:      1,
		SelectedChangeFiles:  selected,
		SelectedChangeStaged: false,
	}
	for _, path := range selected {
		if !vm.IsChangeFileSelected(path, false) {
			t.Fatalf("expected %q to be selected", path)
		}
		if vm.IsChangeFileSelected(path, true) {
			t.Fatalf("expected %q on opposite staged side not to be selected", path)
		}
	}
	if vm.IsChangeFileSelected("unselected.go", false) {
		t.Fatal("unexpected match for unselected file")
	}
	vm.ChangesRevision++
	vm.SelectedChangeFiles = []string{"a.go", "b.go", "c.go", "d.go", "z.go"}
	if vm.IsChangeFileSelected("f.go", false) || !vm.IsChangeFileSelected("z.go", false) {
		t.Fatal("selected file cache did not invalidate on selection change")
	}

	// 3. computeChangedColumns early exit + caching matches brute-force scan.
	sheet := perfBenchmarkTableSheet(200, 10)
	gotSet, gotCount := computeChangedColumns(sheet)
	if gotCount != 3 || !gotSet[1] || !gotSet[5] || !gotSet[9] || gotSet[0] {
		t.Fatalf("computeChangedColumns = (%v, %d), want cols 1,5,9 changed", gotSet, gotCount)
	}
	gotSet2, gotCount2 := computeChangedColumns(sheet)
	if gotCount2 != gotCount || &gotSet2[0] != &gotSet[0] {
		t.Fatal("computeChangedColumns did not return cached slice on repeat call")
	}
}

func perfBenchmarkTableSheet(nRows, nCols int) *model.TableSheetDiff {
	cols := make([]model.TableColumn, nCols)
	for c := range nCols {
		cols[c] = model.TableColumn{Name: fmt.Sprintf("col_%02d", c)}
	}
	cols[nCols-1].Status = "A"
	rows := make([]model.TableRow, nRows)
	for r := range nRows {
		cells := make([]model.TableCell, nCols)
		for c := range nCols {
			v := fmt.Sprintf("r%d_c%d", r, c)
			cells[c] = model.TableCell{Old: v, New: v}
		}
		status := "="
		if r == 10 || r == nRows-1 {
			status = "M"
			cells[1] = model.TableCell{Old: "old_1", New: "new_1", Changed: true}
			cells[nCols/2] = model.TableCell{Old: "old_mid", New: "new_mid", Changed: true}
		}
		rows[r] = model.TableRow{
			Key:    fmt.Sprintf("id_%05d", r),
			OldRow: r + 2,
			NewRow: r + 2,
			Status: status,
			Cells:  cells,
		}
	}
	return &model.TableSheetDiff{
		Name:      "Config",
		Status:    "M",
		KeyColumn: "col_00",
		Columns:   cols,
		Rows:      rows,
		Modified:  2,
	}
}

func BenchmarkGUITableCellClick(b *testing.B) {
	sheet := perfBenchmarkTableSheet(5000, 20)
	p := theme.Dark()

	b.Run("InspectorLookup", func(b *testing.B) {
		sel := ui.NewSignal(tableCellRef{})
		tester := ui.NewTester(func() {
			ui.Themed(p.UITheme()).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.DynamicOn(sel.Get, func(ref tableCellRef) {
						if !ref.valid {
							return
						}
						tableCellInspector(p, sheet, ref, Actions{}, func() { sel.Set(tableCellRef{}) })
					})
				})
			})
		}, 960, 400)
		refA := tableCellRef{valid: true, rowKey: tableDataRowKey(&sheet.Rows[4998]), rowIdx: 4998, colIdx: 1, headerRow: -1}
		refB := tableCellRef{valid: true, rowKey: tableDataRowKey(&sheet.Rows[4999]), rowIdx: 4999, colIdx: 1, headerRow: -1}
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			if i%2 == 0 {
				sel.Set(refA)
			} else {
				sel.Set(refB)
			}
			tester.Frame()
		}
	})

	b.Run("ChangedColumnsCached", func(b *testing.B) {
		computeChangedColumns(sheet) // warm cache
		b.ReportAllocs()
		b.ResetTimer()
		var count int
		for range b.N {
			_, count = computeChangedColumns(sheet)
		}
		_ = count
	})

	b.Run("ChangedColumnsCold", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var count int
		for range b.N {
			_, count = computeChangedColumnsUncached(sheet)
		}
		_ = count
	})
}

func BenchmarkGUIDiffFindBarOpen(b *testing.B) {
	newLines := make([]string, 20000)
	for i := range newLines {
		newLines[i] = fmt.Sprintf("func GeneratedHandler_%05d(ctx context.Context) error { return nil }", i)
	}
	hunkLines := make([]model.DiffLine, 10)
	for i := range hunkLines {
		hunkLines[i] = model.DiffLine{
			Kind:    model.DiffAddition,
			NewLine: 10000 + i,
			Text:    fmt.Sprintf("const UpdatedValue_%02d = \"Needle_%02d\"", i, i),
		}
	}
	diff := &model.FileDiff{
		Path:     "internal/generated/large.go",
		Status:   "M",
		OldLines: newLines,
		NewLines: newLines,
		Hunks: []model.DiffHunk{{
			Header:   "@@ -10000,10 +10000,10 @@",
			OldStart: 10000, OldCount: 10, NewStart: 10000, NewCount: 10,
			Lines: hunkLines,
		}},
	}
	b.ReportAllocs()
	b.ResetTimer()
	var sink *diffLowerCache
	for range b.N {
		sink = app.BuildDiffLowerCache(diff)
	}
	_ = sink
}

func BenchmarkGUIFileFilterCommitTyping(b *testing.B) {
	vm := perfBenchmarkViewModel(true)
	vm.Changes = make([]model.FileChange, 500)
	for i := range vm.Changes {
		vm.Changes[i] = model.FileChange{
			Path:   fmt.Sprintf("internal/pkg%d/module_%03d.go", i%10, i),
			Status: "M",
			Staged: i%3 == 0,
		}
	}
	vm.FileFilter = "pkg"
	vm.SelectedFilePath = vm.Changes[1].Path
	snap := ui.NewSignal(&vm)
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{}, NewSplitState())
	}, 1440, 840)

	made0, painted0 := tester.Stats().Made, tester.Stats().Painted
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		next := *snap.Peek()
		next.CommitSubject = fmt.Sprintf("feat: filter typing %d", i)
		next.CommitMessage = next.CommitSubject
		snap.Set(&next)
		tester.Frame()
	}
	b.StopTimer()
	b.ReportMetric(float64(tester.Stats().Made-made0)/float64(b.N), "made/op")
	b.ReportMetric(float64(tester.Stats().Painted-painted0)/float64(b.N), "painted/op")
}

func BenchmarkGUIDiffListFrame(b *testing.B) {
	p := theme.Dark()
	vm := perfBenchmarkViewModel(true)
	lines := make([]model.DiffLine, 300)
	for i := range lines {
		lines[i] = model.DiffLine{
			Kind:    model.DiffAddition,
			NewLine: i + 1,
			Text:    fmt.Sprintf("func handler%03d(ctx context.Context) error { return nil }", i),
			Tokens: []model.HighlightToken{
				{Text: "func", Type: "KeywordDeclaration"},
				{Text: " ", Type: "Text"},
				{Text: fmt.Sprintf("handler%03d", i), Type: "NameFunction"},
				{Text: "(ctx context.Context) error { return nil }", Type: "Text"},
			},
		}
	}
	vm.CurrentDiff = &model.FileDiff{
		Path:   vm.SelectedFilePath,
		Status: "M",
		Hunks:  []model.DiffHunk{{Header: "@@ -1,300 +1,300 @@", OldStart: 1, OldCount: 300, NewStart: 1, NewCount: 300, Lines: lines}},
	}
	tester := ui.NewTester(func() {
		ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				DiffView(p, vm, Actions{})
			})
		})
	}, 960, 480)
	rowRect, ok := tester.Find(lines[5].Text)
	if !ok {
		b.Fatalf("expected diff row visible, texts=%v", tester.Texts())
	}
	scrollPt := rowRect.Center()

	made0, painted0 := tester.Stats().Made, tester.Stats().Painted
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		dy := float32(1200)
		if i%2 == 1 {
			dy = -1200
		}
		tester.Scroll(scrollPt, 0, dy)
	}
	b.StopTimer()
	b.ReportMetric(float64(tester.Stats().Made-made0)/float64(b.N), "made/op")
	b.ReportMetric(float64(tester.Stats().Painted-painted0)/float64(b.N), "painted/op")
}

func BenchmarkGUITableLayout(b *testing.B) {
	sheet := perfBenchmarkTableSheet(5000, 20)
	changedCols, _ := computeChangedColumns(sheet)
	modeAll := tableViewMode{changedRows: false, changedCols: false, showHeaders: true}
	modeChanged := tableViewMode{changedRows: true, changedCols: true, showHeaders: true}
	const fontCaption = float32(12)

	b.Run("Cold", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var sink *tableLayout
		for i := range b.N {
			m := modeAll
			if i%2 == 1 {
				m = modeChanged
			}
			sink = computeTableLayoutUncached(sheet, m, changedCols, fontCaption)
		}
		_ = sink
	})

	b.Run("Cached", func(b *testing.B) {
		computeTableLayout(sheet, modeAll, changedCols, fontCaption)
		computeTableLayout(sheet, modeChanged, changedCols, fontCaption)
		b.ReportAllocs()
		b.ResetTimer()
		var sink *tableLayout
		for i := range b.N {
			m := modeAll
			if i%2 == 1 {
				m = modeChanged
			}
			sink = computeTableLayout(sheet, m, changedCols, fontCaption)
		}
		_ = sink
	})
}

func TestPerfTableLayoutCacheAndTextUnits(t *testing.T) {
	sheet := perfBenchmarkTableSheet(200, 10)
	sheet.Columns[0].HeaderRows = []string{"id", "int", "主键描述"}
	sheet.HeaderNameRow = 0
	changedCols, _ := computeChangedColumns(sheet)

	modeAll := tableViewMode{changedRows: false, changedCols: false, showHeaders: true}
	modeChanged := tableViewMode{changedRows: true, changedCols: true, showHeaders: false}

	l1 := computeTableLayout(sheet, modeAll, changedCols, 12)
	l2 := computeTableLayout(sheet, modeAll, changedCols, 12)
	if l1 != l2 {
		t.Fatal("computeTableLayout did not return cached pointer on repeat call")
	}
	if l1.maxHeaders != 3 || l1.dataRowCount != 200 || len(l1.visibleCols) != 10 {
		t.Fatalf("unexpected layout for modeAll: maxHeaders=%d dataRowCount=%d visibleCols=%d", l1.maxHeaders, l1.dataRowCount, len(l1.visibleCols))
	}

	lChanged := computeTableLayout(sheet, modeChanged, changedCols, 12)
	if lChanged == l1 || lChanged.dataRowCount != 2 || len(lChanged.visibleCols) != 3 {
		t.Fatalf("unexpected layout for modeChanged: dataRowCount=%d visibleCols=%d", lChanged.dataRowCount, len(lChanged.visibleCols))
	}
	if lChanged2 := computeTableLayout(sheet, modeChanged, changedCols, 12); lChanged2 != lChanged {
		t.Fatal("computeTableLayout did not hit cache after mode toggle")
	}
	if lFont := computeTableLayout(sheet, modeAll, changedCols, 14); lFont == l1 {
		t.Fatal("computeTableLayout ignored fontCaption key change")
	}

	if got := visualTextUnits(""); got != 0 {
		t.Fatalf("visualTextUnits(empty) = %d, want 0", got)
	}
	if got := visualTextUnits("ab\n中文1"); got != 5 {
		t.Fatalf("visualTextUnits(multiline CJK) = %d, want 5", got)
	}
	if got := columnStickySubtitle(sheet.Columns[0], 0); got != "主键描述" {
		t.Fatalf("columnStickySubtitle = %q, want %q", got, "主键描述")
	}
	if got := columnStickySubtitle(sheet.Columns[1], 0); got != "" {
		t.Fatalf("columnStickySubtitle(plain) = %q, want empty", got)
	}
}
