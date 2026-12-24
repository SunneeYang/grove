package views

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestPhase3DiscardHunkPillAndDialog(t *testing.T) {
	baseDiff := &model.FileDiff{
		Path:   "internal/app/service.go",
		Status: "M",
		Hunks: []model.DiffHunk{
			{
				Header:   "@@ -10,2 +10,2 @@ func Run",
				OldStart: 10, OldCount: 2, NewStart: 10, NewCount: 2,
				Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 10, Text: "oldCall()"},
					{Kind: model.DiffAddition, NewLine: 10, Text: "newCall()"},
					{Kind: model.DiffContext, OldLine: 11, NewLine: 11, Text: "return nil"},
				},
			},
		},
	}

	// Unstaged tracked hunk shows Discard Hunk, Escape cancels, confirm invokes act.DiscardHunk.
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.SelectedStash = nil
	vm.SelectedFilePath = baseDiff.Path
	vm.SelectedFileStaged = false
	vm.CurrentDiff = baseDiff

	var discarded []model.DiffHunk
	act := Actions{
		StageHunk:   func(model.DiffHunk, bool) {},
		DiscardHunk: func(h model.DiffHunk) { discarded = append(discarded, h) },
	}
	tester := ui.NewTester(func() {
		ui.Themed(theme.Dark().UITheme()).Children(func() { DiffView(theme.Dark(), vm, act) })
	}, 740, 480)

	if _, ok := tester.Find("Discard Hunk"); !ok {
		t.Fatal("expected Discard Hunk pill on unstaged tracked hunk")
	}
	v6Click(t, tester, "Discard Hunk")
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Discard Hunk?"); !ok {
		t.Fatal("clicking Discard Hunk pill did not open confirmation dialog")
	}
	tester.Key(0, ui.KeyEscape)
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Discard Hunk?"); ok {
		t.Fatal("Escape did not close Discard Hunk dialog")
	}
	if len(discarded) != 0 {
		t.Fatalf("Escape should not discard hunk, got %d calls", len(discarded))
	}

	v6Click(t, tester, "Discard Hunk")
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Discard Hunk?"); !ok {
		t.Fatal("second Discard Hunk click did not open confirmation dialog")
	}
	tester.Key(0, ui.KeyEnter)
	if len(discarded) != 1 || discarded[0].Header != baseDiff.Hunks[0].Header {
		t.Fatalf("Enter confirm discarded = %+v, want 1 hunk %q", discarded, baseDiff.Hunks[0].Header)
	}
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Discard Hunk?"); ok {
		t.Fatal("Discard Hunk dialog stayed open after confirm")
	}

	// Staged file hides Discard Hunk pill.
	stagedVM := vm
	stagedVM.SelectedFileStaged = true
	stagedTester := ui.NewTester(func() {
		ui.Themed(theme.Dark().UITheme()).Children(func() { DiffView(theme.Dark(), stagedVM, act) })
	}, 740, 480)
	if _, ok := stagedTester.Find("Discard Hunk"); ok {
		t.Fatal("Discard Hunk pill should not appear on staged hunks")
	}

	// Untracked file hides Discard Hunk pill.
	untrackedVM := vm
	untrackedDiff := *baseDiff
	untrackedDiff.Status = "?"
	untrackedVM.CurrentDiff = &untrackedDiff
	untrackedTester := ui.NewTester(func() {
		ui.Themed(theme.Dark().UITheme()).Children(func() { DiffView(theme.Dark(), untrackedVM, act) })
	}, 740, 480)
	if _, ok := untrackedTester.Find("Discard Hunk"); ok {
		t.Fatal("Discard Hunk pill should not appear on untracked files")
	}

	// History tab hides Discard Hunk pill.
	histVM := vm
	histVM.MiddleTab = TabHistory
	histTester := ui.NewTester(func() {
		ui.Themed(theme.Dark().UITheme()).Children(func() { DiffView(theme.Dark(), histVM, act) })
	}, 740, 480)
	if _, ok := histTester.Find("Discard Hunk"); ok {
		t.Fatal("Discard Hunk pill should not appear in History tab")
	}
}

func TestPhase3DiffSelectableCodeCopy(t *testing.T) {
	diff := &model.FileDiff{
		Path:   "pkg/math/calc.go",
		Status: "M",
		Hunks: []model.DiffHunk{
			{
				Header:   "@@ -10,3 +10,3 @@ func Sum",
				OldStart: 10, OldCount: 3, NewStart: 10, NewCount: 3,
				Lines: []model.DiffLine{
					{Kind: model.DiffContext, OldLine: 10, NewLine: 10, Text: "alphaValue := 1"},
					{Kind: model.DiffDeletion, OldLine: 11, Text: "betaValue := 2", Tokens: []model.HighlightToken{
						{Text: "betaValue", Type: "plain"}, {Text: " := ", Type: "operator"}, {Text: "2", Type: "number", Changed: true},
					}},
					{Kind: model.DiffAddition, NewLine: 11, Text: "gammaValue := 3", Tokens: []model.HighlightToken{
						{Text: "gammaValue", Type: "plain"}, {Text: " := ", Type: "operator"}, {Text: "3", Type: "number", Changed: true},
					}},
				},
			},
		},
	}

	// Unified multi-line drag selection copies clean code without gutters or signs.
	vm := sampleViewModel()
	vm.CurrentDiff = diff
	var staged int
	act := Actions{StageHunk: func(model.DiffHunk, bool) { staged++ }}
	tester := ui.NewTester(func() {
		ui.Themed(theme.Dark().UITheme()).Children(func() { DiffView(theme.Dark(), vm, act) })
	}, 740, 420)

	r1, ok1 := tester.Find("alphaValue := 1")
	r3, ok3 := tester.Find("gammaValue := 3")
	if !ok1 || !ok3 {
		t.Fatalf("diff lines missing: ok1=%v ok3=%v", ok1, ok3)
	}
	tester.Drag(ui.Point{X: r1.X + 2, Y: r1.Center().Y}, ui.Point{X: r3.X + r3.W - 1, Y: r3.Center().Y})
	tester.SetClipboard("")
	tester.Key(ui.Cmd, ui.KeyC)
	got := tester.Clipboard()
	want := "alphaValue := 1\nbetaValue := 2\ngammaValue := 3"
	if got != want {
		t.Fatalf("unified copied = %q, want %q", got, want)
	}
	if strings.Contains(got, "10") || strings.Contains(got, "+") || strings.Contains(got, "-") || strings.Contains(got, "@@") {
		t.Fatalf("copied code leaked gutter/sign/header: %q", got)
	}

	// Buttons inside the selectable diff list remain clickable.
	v6Click(t, tester, "Stage Hunk")
	if staged != 1 {
		t.Fatalf("Stage Hunk clicks = %d, want 1", staged)
	}

	// Side-by-Side drag selection copies clean code without line number or sign.
	splitVM := vm
	splitVM.SideBySide = true
	splitTester := ui.NewTester(func() {
		ui.Themed(theme.Dark().UITheme()).Children(func() { DiffView(theme.Dark(), splitVM, act) })
	}, 740, 420)
	rs, ok := splitTester.Find("gammaValue := 3")
	if !ok {
		t.Fatal("side-by-side code line missing")
	}
	splitTester.Drag(ui.Point{X: rs.X + 1, Y: rs.Center().Y}, ui.Point{X: rs.X + rs.W - 1, Y: rs.Center().Y})
	splitTester.SetClipboard("")
	splitTester.Key(ui.Cmd, ui.KeyC)
	if got := splitTester.Clipboard(); got != "gammaValue := 3" {
		t.Fatalf("side-by-side copied = %q, want %q", got, "gammaValue := 3")
	}
}

func TestPhase3InDiffFindBar(t *testing.T) {
	lines := make([]model.DiffLine, 0, 95)
	lines = append(lines, model.DiffLine{Kind: model.DiffAddition, NewLine: 1, Text: "NeedleFirst := true"})
	for i := 2; i <= 45; i++ {
		lines = append(lines, model.DiffLine{Kind: model.DiffContext, OldLine: i, NewLine: i, Text: fmt.Sprintf("spacer line %d", i)})
	}
	lines = append(lines, model.DiffLine{Kind: model.DiffAddition, NewLine: 46, Text: "middle_needle := 42"})
	for i := 47; i <= 90; i++ {
		lines = append(lines, model.DiffLine{Kind: model.DiffContext, OldLine: i, NewLine: i, Text: fmt.Sprintf("spacer line %d", i)})
	}
	lines = append(lines, model.DiffLine{Kind: model.DiffAddition, NewLine: 91, Text: "NEEDLE_LAST := 99"})

	vm := sampleViewModel()
	vm.CurrentDiff = &model.FileDiff{
		Path:   "cmd/search.go",
		Status: "M",
		Hunks:  []model.DiffHunk{{Header: "@@ -1,91 +1,91 @@", OldStart: 1, OldCount: 88, NewStart: 1, NewCount: 91, Lines: lines}},
	}
	tester := ui.NewTester(func() {
		ui.Themed(theme.Dark().UITheme()).Children(func() { DiffView(theme.Dark(), vm, Actions{}) })
	}, 740, 360)

	// Open via "Find in diff" button.
	v6Click(t, tester, "Find in diff")
	if _, ok := tester.AccessByRole(ui.RoleToolbar, "Find"); !ok {
		t.Fatal("FindBar did not open after clicking Find in diff")
	}
	tester.Type("needle")
	if !tester.HasText("1 of 3") {
		t.Fatal("expected FindBar status '1 of 3' for case-insensitive matches")
	}
	// Jump to 2nd and 3rd matches (scrolling down to NEEDLE_LAST).
	tester.Key(0, ui.KeyEnter)
	if !tester.HasText("2 of 3") || !tester.HasText("middle_needle := 42") {
		t.Fatal("Enter did not advance to 2nd match")
	}
	tester.Key(0, ui.KeyEnter)
	if !tester.HasText("3 of 3") || !tester.HasText("NEEDLE_LAST := 99") {
		t.Fatal("Enter did not scroll to 3rd match")
	}
	// Escape closes FindBar.
	tester.Key(0, ui.KeyEscape)
	if _, ok := tester.AccessByRole(ui.RoleToolbar, "Find"); ok {
		t.Fatal("Escape did not close FindBar")
	}

	// Option+Cmd+F opens FindBar as well.
	tester.Key(ui.Cmd|ui.Alt, ui.KeyF)
	if _, ok := tester.AccessByRole(ui.RoleToolbar, "Find"); !ok {
		t.Fatal("Option+Cmd+F did not open FindBar")
	}
}

func TestPhase3TableCellInspectorShortcuts(t *testing.T) {
	sheet := &model.TableSheetDiff{
		Name: "Items", Status: "M", HeaderMode: "standard", KeyColumn: "id", Modified: 1, Removed: 1,
		Columns: []model.TableColumn{{Name: "title"}},
		Rows: []model.TableRow{
			{Key: "1", OldRow: 2, NewRow: 2, Status: "M", Cells: []model.TableCell{{Old: "Old Sword", New: "New Blade", Changed: true}}},
			{Key: "2", OldRow: 3, Status: "D", Cells: []model.TableCell{{Old: "Deleted Shield", Changed: true}}},
		},
	}
	tester := ui.NewTester(func() {
		ui.Themed(theme.Dark().UITheme()).Children(func() {
			tableSheetView(theme.Dark(), sheet, ViewModel{}, Actions{})
		})
	}, 740, 480)

	// Open inspector on modified cell, Cmd+C copies newVal, Esc closes.
	if err := tester.Click("Old Sword"); err != nil {
		t.Fatalf("click modified cell: %v", err)
	}
	if !tester.HasText("Copy New") {
		t.Fatal("cell inspector did not open")
	}
	tester.SetClipboard("")
	tester.Key(ui.Cmd, ui.KeyC)
	if got := tester.Clipboard(); got != "New Blade" {
		t.Fatalf("Cmd+C in modified cell inspector = %q, want %q", got, "New Blade")
	}
	tester.Key(0, ui.KeyEscape)
	if tester.HasText("Copy New") {
		t.Fatal("Escape did not close table cell inspector")
	}

	// Open inspector on deleted cell, Cmd+C copies oldVal, Esc closes.
	if err := tester.Click("Deleted Shield"); err != nil {
		t.Fatalf("click deleted cell: %v", err)
	}
	if !tester.HasText("Copy") {
		t.Fatal("deleted cell inspector did not open")
	}
	tester.SetClipboard("")
	tester.Key(ui.Cmd, ui.KeyC)
	if got := tester.Clipboard(); got != "Deleted Shield" {
		t.Fatalf("Cmd+C in deleted cell inspector = %q, want %q", got, "Deleted Shield")
	}
	tester.Key(0, ui.KeyEscape)
	if _, ok := tester.Find("Close cell inspector"); ok {
		t.Fatal("Escape did not close deleted cell inspector")
	}
}

func TestPhase3OverviewMinimapViewportAndDragScrub(t *testing.T) {
	vm := sampleViewModel()
	vm.CurrentDiff = v23LayoutDiff()
	tester := ui.NewTester(func() {
		ui.Themed(theme.Dark().UITheme()).Children(func() { DiffView(theme.Dark(), vm, Actions{}) })
	}, 740, 420)

	rail, ok := tester.Find("Diff overview")
	if !ok || rail.W != 10 || rail.H < 100 {
		t.Fatalf("overview rail bounds = %+v, ok=%v", rail, ok)
	}

	// Press at top, drag through middle to bottom, then back to top without panic.
	top := ui.Point{X: rail.Center().X, Y: rail.Y + 2}
	mid := ui.Point{X: rail.Center().X, Y: rail.Y + rail.H*0.5}
	bot := ui.Point{X: rail.Center().X, Y: rail.Y + rail.H*0.95}
	tester.PressButton(top, 0, 1)
	tester.MoveTo(mid)
	tester.MoveTo(bot)
	tester.ReleaseButton(bot, 0)
	if !tester.HasText("last semantic edit") || !tester.HasExactText("3/3") {
		t.Fatal("drag scrub to bottom did not jump to last hunk")
	}

	// Drag back up to top.
	tester.PressButton(bot, 0, 1)
	tester.MoveTo(top)
	tester.ReleaseButton(top, 0)
	if !tester.HasExactText("1/3") {
		t.Fatal("drag scrub back to top did not update hunk index to 1/3")
	}
}

func TestPhase3UnifiedHeadersLayoutAndNoJump(t *testing.T) {
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	imgSide := &model.ImageSide{Format: "png", Width: 2, Height: 2, ByteSize: 1024, Data: pngBuf.Bytes()}

	for _, size := range [][2]float32{{960, 600}, {1440, 840}} {
		t.Run(fmt.Sprintf("%.0fx%.0f", size[0], size[1]), func(t *testing.T) {
			vm := sampleViewModel()
			vm.DiffRevision = 1
			vm.CurrentDiff = &model.FileDiff{
				Path:   "config/settings.json",
				Status: "M",
				Hunks: []model.DiffHunk{{
					Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
					Lines: []model.DiffLine{
						{Kind: model.DiffDeletion, OldLine: 1, Text: `"timeout": 15`},
						{Kind: model.DiffAddition, NewLine: 1, Text: `"timeout": 20`},
					},
				}},
				SemanticData: &model.SemanticDataDiff{
					Format: "json", Modified: 1,
					Entries: []model.SemanticDataEntry{{Path: "timeout", Status: "M", OldValue: "15", NewValue: "20"}},
				},
			}
			state := ui.NewSignal(&vm)
			update := func(fn func(*ViewModel)) {
				next := *state.Peek()
				fn(&next)
				state.Set(&next)
			}
			tester := ui.NewTester(func() { LiveRoot(state, Actions{ToggleSideBySide: func() {}}, NewSplitState()) }, size[0], size[1])
			pane, ok := tester.Find("File diff")
			if !ok {
				t.Fatal("File diff missing")
			}

			// 1. Semantic diff: [Text | Semantic · 1] stays at identical coordinates when toggled.
			textBefore := v23CheckBounds(t, tester, pane, "Text diff")
			semBefore := v23CheckBounds(t, tester, pane, "Semantic diff")
			v6Click(t, tester, "Semantic diff")
			textAfter := v23CheckBounds(t, tester, pane, "Text diff")
			semAfter := v23CheckBounds(t, tester, pane, "Semantic diff")
			if textBefore.X != textAfter.X || textBefore.Y != textAfter.Y || semBefore.X != semAfter.X || semBefore.Y != semAfter.Y {
				t.Fatalf("semantic toggle jumped: text %+v->%+v, semantic %+v->%+v", textBefore, textAfter, semBefore, semAfter)
			}
			v6Click(t, tester, "Text diff")

			// 2. Table diff: [Table | Raw Text] sits in diffHeader on the same row as the breadcrumb.
			update(func(v *ViewModel) {
				v.DiffRevision++
				v.CurrentDiff = &model.FileDiff{
					Kind: model.DiffKindTable, Path: "data/items.csv", Status: "M",
					Hunks: []model.DiffHunk{{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
						Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 1, Text: "1,Sword"}}}},
					Table: &model.TableDiff{Sheets: []model.TableSheetDiff{{
						Name: "Items", Status: "M", HeaderMode: "standard", KeyColumn: "id", Modified: 1,
						Columns: []model.TableColumn{{Name: "name"}},
						Rows:    []model.TableRow{{Key: "1", OldRow: 2, NewRow: 2, Status: "M", Cells: []model.TableCell{{Old: "A", New: "B", Changed: true}}}},
					}}},
				}
			})
			tester.Frame()
			bc := v23CheckBounds(t, tester, pane, "data/items.csv")
			rawBtn := v23CheckBounds(t, tester, pane, "Raw Text")
			if rawBtn.Y < bc.Y || rawBtn.Y+rawBtn.H > bc.Y+bc.H {
				t.Fatalf("Table diff Raw Text %+v should sit inside header row %+v", rawBtn, bc)
			}
			v6Click(t, tester, "Raw Text")
			if !tester.HasText("1,Sword") {
				t.Fatal("Raw Text view did not render hunk text")
			}
			tableBtn := v23CheckBounds(t, tester, pane, "Table")
			if tableBtn.Y < bc.Y {
				t.Fatalf("Raw Text mode Table switch %+v stacked above breadcrumb %+v", tableBtn, bc)
			}
			v6Click(t, tester, "Table")
			if !tester.HasText("Items  ~") {
				t.Fatal("Table toggle did not return to table view")
			}

			// 3. LFS pointer diff: toggle sits inside header, never stacked above breadcrumb.
			update(func(v *ViewModel) {
				v.DiffRevision++
				v.CurrentDiff = &model.FileDiff{
					Path: "assets/hero.bin", Status: "M",
					Hunks: []model.DiffHunk{{
						Header: "@@ -1,3 +1,3 @@", OldStart: 1, OldCount: 3, NewStart: 1, NewCount: 3,
						Lines: []model.DiffLine{
							{Kind: model.DiffContext, OldLine: 1, NewLine: 1, Text: "version https://git-lfs.github.com/spec/v1"},
							{Kind: model.DiffDeletion, OldLine: 2, Text: "oid sha256:" + strings.Repeat("a", 64)},
							{Kind: model.DiffAddition, NewLine: 2, Text: "oid sha256:" + strings.Repeat("b", 64)},
							{Kind: model.DiffDeletion, OldLine: 3, Text: "size 1024"},
							{Kind: model.DiffAddition, NewLine: 3, Text: "size 2048"},
						},
					}},
				}
			})
			tester.Frame()
			lfsBC := v23CheckBounds(t, tester, pane, "assets/hero.bin")
			rawPtrBtn := v23CheckBounds(t, tester, pane, "Show Raw Pointer")
			if rawPtrBtn.Y < lfsBC.Y || rawPtrBtn.Y+rawPtrBtn.H > lfsBC.Y+lfsBC.H {
				t.Fatalf("Show Raw Pointer %+v should be inside header row %+v", rawPtrBtn, lfsBC)
			}
			v6Click(t, tester, "Show Raw Pointer")
			cardBtn := v23CheckBounds(t, tester, pane, "Show LFS Pointer Card")
			if cardBtn.Y < lfsBC.Y {
				t.Fatalf("Show LFS Pointer Card %+v stacked above breadcrumb %+v", cardBtn, lfsBC)
			}
			v6Click(t, tester, "Show LFS Pointer Card")
			if !tester.HasText("Git LFS Pointer") {
				t.Fatal("Show LFS Pointer Card did not return to pointer card")
			}

			// 4. Image diff: mode controls sit in diffHeader, per-side captions + Fit/100% zoom work.
			update(func(v *ViewModel) {
				v.DiffRevision++
				v.CurrentDiff = &model.FileDiff{
					Kind: model.DiffKindImage, Path: "graphics/icon.png", Status: "M",
					Image: &model.ImageDiff{Old: imgSide, New: imgSide, DiffPNG: pngBuf.Bytes(), TotalPixels: 4, ChangedPixels: 1, ChangedPercent: 25},
				}
			})
			awaitRendered(t, tester, "Onion Skin")
			imgBC := v23CheckBounds(t, tester, pane, "graphics/icon.png")
			for _, label := range []string{"Side-by-Side", "Onion Skin", "Pixel Diff"} {
				r := v23CheckBounds(t, tester, pane, label)
				if r.Y < imgBC.Y || r.Y+r.H > imgBC.Y+imgBC.H {
					t.Fatalf("Image mode %q bounds %+v should sit inside header row %+v", label, r, imgBC)
				}
			}
			if !tester.HasText("2×2 · 1.0 KB") {
				t.Fatal("per-side dimension & size caption missing in image comparison card")
			}
			v23CheckBounds(t, tester, pane, "Fit image to viewport")
			v23CheckBounds(t, tester, pane, "Actual pixel size")
			v6Click(t, tester, "Actual pixel size")
			v6Click(t, tester, "Onion Skin")
			v6Click(t, tester, "Pixel Diff")
			v6Click(t, tester, "Fit image to viewport")
		})
	}
}

func TestDiffHeaderContextControlsAndClickableGap(t *testing.T) {
	lines := make([]string, 30)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %02d", i+1)
	}
	diff := &model.FileDiff{
		Path:     "pkg/worker.go",
		Status:   "M",
		OldLines: lines,
		NewLines: append([]string(nil), lines...),
		Hunks: []model.DiffHunk{{
			Header:   "@@ -12,7 +12,7 @@ func work()",
			OldStart: 12, OldCount: 7, NewStart: 12, NewCount: 7,
			Lines: []model.DiffLine{
				{Kind: model.DiffContext, OldLine: 12, NewLine: 12, Text: "line 12"},
				{Kind: model.DiffContext, OldLine: 13, NewLine: 13, Text: "line 13"},
				{Kind: model.DiffContext, OldLine: 14, NewLine: 14, Text: "line 14"},
				{Kind: model.DiffDeletion, OldLine: 15, Text: "line 15"},
				{Kind: model.DiffAddition, NewLine: 15, Text: "line 15 edited"},
				{Kind: model.DiffContext, OldLine: 16, NewLine: 16, Text: "line 16"},
				{Kind: model.DiffContext, OldLine: 17, NewLine: 17, Text: "line 17"},
				{Kind: model.DiffContext, OldLine: 18, NewLine: 18, Text: "line 18"},
			},
		}},
	}
	diff.NewLines[14] = "line 15 edited"

	vm := sampleViewModel()
	vm.DiffRevision = 1
	vm.CurrentDiff = diff
	state := ui.NewSignal(&vm)
	tester := ui.NewTester(func() {
		ui.Themed(theme.Dark().UITheme()).Children(func() {
			liveDiffView(state.Get, theme.Dark, Actions{StageHunk: func(model.DiffHunk, bool) {}})
		})
	}, 740, 560)

	// Inline +20 / Expand all buttons are replaced by clickable gap rows + top-right context icons.
	if tester.HasText("+20") || tester.HasText("Expand all") {
		t.Fatal("legacy inline +20 / Expand all buttons should not render")
	}
	if !tester.HasExactText("⋮ 11 unchanged lines") || !tester.HasExactText("⋮ 12 unchanged lines") {
		t.Fatalf("expected top/bottom gap rows, texts=%v", tester.Texts())
	}

	// Fewer context: 3 -> 1 -> 0 hides hunk context lines and absorbs them into gaps.
	v6Click(t, tester, "Show fewer context lines")
	if tester.HasText("line 12") || tester.HasText("line 13") || !tester.HasText("line 14") || !tester.HasText("line 16") {
		t.Fatalf("context=1 should keep only 1 line around change, texts=%v", tester.Texts())
	}
	if !tester.HasExactText("⋮ 13 unchanged lines") {
		t.Fatalf("context=1 top gap should grow to 13, texts=%v", tester.Texts())
	}
	v6Click(t, tester, "Show fewer context lines")
	if tester.HasText("line 14") || tester.HasText("line 16") || !tester.HasText("line 15 edited") {
		t.Fatalf("context=0 should hide all context lines, texts=%v", tester.Texts())
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Show fewer context lines"); !ok || !btn.Disabled {
		t.Fatalf("Show fewer context lines at 0 = %+v (ok=%v), want disabled", btn, ok)
	}

	// More context: 0 -> 1 -> 3 -> 6 reveals additional unchanged lines around the hunk.
	for range 3 {
		v6Click(t, tester, "Show more context lines")
	}
	if !tester.HasText("line 09") || !tester.HasText("line 21") || !tester.HasExactText("⋮ 8 unchanged lines") {
		t.Fatalf("context=6 did not expand 3 extra lines above/below hunk, texts=%v", tester.Texts())
	}

	// Clicking a small gap row (<= 20 lines) expands that gap in place.
	v6Click(t, tester, "⋮ 8 unchanged lines")
	if tester.HasExactText("⋮ 8 unchanged lines") || !tester.HasText("line 01") {
		t.Fatalf("clicking gap row did not expand remaining 8 lines, texts=%v", tester.Texts())
	}

	// Show entire file expands all remaining gaps and hides hunk separators/actions while keeping change nav intact.
	v6Click(t, tester, "Show entire file")
	if tester.HasText("unchanged lines") || tester.HasText("@@ -12,7 +12,7 @@") || tester.HasText("Stage Hunk") || !tester.HasText("line 30") || !tester.HasExactText("1/1") {
		t.Fatalf("Show entire file should render continuous full file without hunk separators, texts=%v", tester.Texts())
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Show entire file"); !ok || !btn.Selected {
		t.Fatalf("Show entire file button = %+v (ok=%v), want selected", btn, ok)
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Show more context lines"); !ok || !btn.Disabled {
		t.Fatalf("Show more context lines during full file = %+v (ok=%v), want disabled", btn, ok)
	}

	// Toggling Show entire file off restores collapsed gaps and hunk actions cleanly.
	v6Click(t, tester, "Show entire file")
	if !tester.HasExactText("⋮ 8 unchanged lines") || !tester.HasExactText("⋮ 9 unchanged lines") || !tester.HasText("@@ -12,7 +12,7 @@") || !tester.HasText("Stage Hunk") {
		t.Fatalf("turning off Show entire file did not restore gaps and hunk actions, texts=%v", tester.Texts())
	}
}

func TestDiffShowInvisiblesAndLosslessCopy(t *testing.T) {
	rawLine1 := "\talpha · beta"
	rawLine2 := "  gamma"
	diff := &model.FileDiff{
		Path:   "pkg/ws.go",
		Status: "M",
		Hunks: []model.DiffHunk{{
			Header:   "@@ -1,2 +1,2 @@",
			OldStart: 1, OldCount: 2, NewStart: 1, NewCount: 2,
			Lines: []model.DiffLine{
				{Kind: model.DiffContext, OldLine: 1, NewLine: 1, Text: rawLine1, Tokens: []model.HighlightToken{
					{Text: "\t"}, {Text: "alpha", Type: "name"}, {Text: " · "}, {Text: "beta", Type: "name"},
				}},
				{Kind: model.DiffAddition, NewLine: 2, Text: rawLine2},
			},
		}},
	}

	for _, split := range []bool{false, true} {
		name := "unified"
		if split {
			name = "side-by-side"
		}
		t.Run(name, func(t *testing.T) {
			vm := sampleViewModel()
			vm.SideBySide = split
			vm.ShowInvisibles = true
			vm.CurrentDiff = diff
			tester := ui.NewTester(func() {
				ui.Themed(theme.Dark().UITheme()).Children(func() { DiffView(theme.Dark(), vm, Actions{}) })
			}, 740, 320)

			shown1 := "→   alpha··beta¶"
			shown2 := "··gamma¶"
			// Check rendered markers: tab -> "→   ", space -> "·", literal "·" preserved, EOL -> "¶".
			if !tester.HasText("→   alpha···beta¶") || !tester.HasText(shown2) {
				t.Fatalf("expected invisible markers (%q / %q), texts=%v", shown1, shown2, tester.Texts())
			}
			r1, ok1 := tester.Find("→   alpha···beta¶")
			r2, ok2 := tester.Find(shown2)
			if !ok1 || !ok2 {
				t.Fatalf("invisible lines missing: ok1=%v ok2=%v", ok1, ok2)
			}
			// Drag-copy must restore exact raw code (tabs, spaces, literal middle dot, no ¶).
			tester.Drag(ui.Point{X: r2.X + 1, Y: r2.Center().Y}, ui.Point{X: r2.X + r2.W - 1, Y: r2.Center().Y})
			tester.SetClipboard("")
			tester.Key(ui.Cmd, ui.KeyC)
			if got := tester.Clipboard(); got != rawLine2 {
				t.Fatalf("copied line2 = %q, want %q", got, rawLine2)
			}
			if !split {
				tester.Drag(ui.Point{X: r1.X + 1, Y: r1.Center().Y}, ui.Point{X: r2.X + r2.W - 1, Y: r2.Center().Y})
				tester.SetClipboard("")
				tester.Key(ui.Cmd, ui.KeyC)
				if got, want := tester.Clipboard(), rawLine1+"\n"+rawLine2; got != want {
					t.Fatalf("copied multi-line = %q, want %q", got, want)
				}
			}
		})
	}
}

func TestDiffWordWrapExpandsRowHeight(t *testing.T) {
	longText := strings.Repeat("wordwrap_token ", 24)
	diff := &model.FileDiff{
		Path:   "pkg/wrap.go",
		Status: "M",
		Hunks: []model.DiffHunk{{
			Header:   "@@ -1,1 +1,1 @@",
			OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
			Lines: []model.DiffLine{
				{Kind: model.DiffDeletion, OldLine: 1, Text: "short"},
				{Kind: model.DiffAddition, NewLine: 1, Text: longText},
			},
		}},
	}
	p := theme.Dark()
	for _, split := range []bool{false, true} {
		name := "unified"
		if split {
			name = "side-by-side"
		}
		t.Run(name, func(t *testing.T) {
			noWrapVM := sampleViewModel()
			noWrapVM.SideBySide, noWrapVM.WordWrap = split, false
			noWrapVM.CurrentDiff = diff
			noWrapTester := ui.NewTester(func() {
				ui.Themed(p.UITheme()).Children(func() { DiffView(p, noWrapVM, Actions{}) })
			}, 420, 320)
			rOff, okOff := noWrapTester.Find(longText)
			if !okOff || rOff.H > p.DiffLineHeight+1 {
				t.Fatalf("no-wrap bounds = %+v (ok=%v), want single line height %.0f", rOff, okOff, p.DiffLineHeight)
			}

			wrapVM := noWrapVM
			wrapVM.WordWrap = true
			wrapTester := ui.NewTester(func() {
				ui.Themed(p.UITheme()).Children(func() { DiffView(p, wrapVM, Actions{}) })
			}, 420, 320)
			rOn, okOn := wrapTester.Find(longText)
			if !okOn || rOn.H < p.DiffLineHeight*2 {
				t.Fatalf("word-wrap bounds = %+v (ok=%v), want wrapped height >= %.0f", rOn, okOn, p.DiffLineHeight*2)
			}
		})
	}
}

func TestDiffHorizontalScroll(t *testing.T) {
	p := theme.Dark()
	longLeft := "LEFT_" + strings.Repeat("abcdefghij", 18) + "_LEND"
	longRight := "RIGHT_" + strings.Repeat("0123456789", 18) + "_REND"

	t.Run("side-by-side keeps divider and scrolls synced", func(t *testing.T) {
		diff := &model.FileDiff{
			Path:   "pkg/wide.go",
			Status: "M",
			Hunks: []model.DiffHunk{{
				Header:   "@@ -1,1 +1,1 @@",
				OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 11, Text: longLeft},
					{Kind: model.DiffAddition, NewLine: 22, Text: longRight},
				},
			}},
		}
		vm := sampleViewModel()
		vm.SideBySide, vm.WordWrap = true, false
		vm.CurrentDiff = diff
		state := ui.NewSignal(&vm)
		tt := ui.NewTester(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					liveDiffView(state.Get, theme.Dark, Actions{})
				})
			})
		}, 600, 320)
		tt.Frame()

		leftBefore, okL := tt.Find(longLeft)
		rightBefore, okR := tt.Find(longRight)
		gutterBefore, okG := tt.Find("22")
		if !okL || !okR || !okG {
			t.Fatalf("missing split elements: okL=%v okR=%v okG=%v", okL, okR, okG)
		}
		if gutterBefore.X < 280 || gutterBefore.X > 310 {
			t.Fatalf("right gutter X = %v, want centered near 295-300 (not pushed off-screen)", gutterBefore.X)
		}

		pt := ui.Point{X: 180, Y: leftBefore.Center().Y}
		// Vertical-dominant diagonal jitter must not scroll horizontally.
		tt.Scroll(pt, 2, 40)
		if got, _ := tt.Find(longLeft); got.X != leftBefore.X {
			t.Fatalf("vertical-dominant jitter moved left X from %v to %v", leftBefore.X, got.X)
		}

		// Horizontal wheel/trackpad scrolls both halves equally while keeping gutters pinned.
		tt.Scroll(pt, 120, 0)
		leftAfter, _ := tt.Find(longLeft)
		rightAfter, _ := tt.Find(longRight)
		gutterAfter, _ := tt.Find("22")
		if leftAfter.X != leftBefore.X-120 || rightAfter.X != rightBefore.X-120 {
			t.Fatalf("after dx=120: left %v->%v, right %v->%v, want -120 each", leftBefore.X, leftAfter.X, rightBefore.X, rightAfter.X)
		}
		if gutterAfter.X != gutterBefore.X {
			t.Fatalf("right gutter moved from %v to %v while scrolling code", gutterBefore.X, gutterAfter.X)
		}

		// Shift+wheel scrolls horizontally too.
		tt.HoldModifiers(ui.Shift)
		tt.Scroll(pt, 0, 80)
		tt.HoldModifiers(0)
		if got, _ := tt.Find(longLeft); got.X != leftAfter.X-80 {
			t.Fatalf("after Shift+dy=80: left X = %v, want %v", got.X, leftAfter.X-80)
		}

		// Left/Right arrow keys scroll when pane is clicked.
		tt.ClickAt(pt)
		tt.Key(0, ui.KeyRight)
		afterKey, _ := tt.Find(longLeft)
		if afterKey.X >= leftAfter.X-80 {
			t.Fatalf("after KeyRight: left X = %v, want < %v", afterKey.X, leftAfter.X-80)
		}

		// Scrollbar appears at bottom and dragging it returns toward start.
		bar, okBar := tt.AccessByRole(ui.RoleScroll, "Horizontal diff scrollbar")
		if !okBar || bar.Bounds.H < 8 {
			t.Fatalf("horizontal scrollbar bounds = %+v (ok=%v), want visible height >= 8", bar.Bounds, okBar)
		}
		// Scroll to far end and verify it stops with the line tail inside the right pane.
		tt.Scroll(pt, 5000, 0)
		farRight, _ := tt.Find(longRight)
		if farRight.X >= rightBefore.X-1000 || farRight.X+farRight.W > 590 {
			t.Fatalf("far right scroll = %+v (before=%+v), want tail reachable inside 590px", farRight, rightBefore)
		}

		// Dragging the bottom horizontal scrollbar thumb back toward the left scrolls back.
		bar, _ = tt.AccessByRole(ui.RoleScroll, "Horizontal diff scrollbar")
		tt.Drag(ui.Point{X: float32(bar.Bounds.X+bar.Bounds.W) - 10, Y: float32(bar.Bounds.Y + bar.Bounds.H/2)},
			ui.Point{X: float32(bar.Bounds.X) + 10, Y: float32(bar.Bounds.Y + bar.Bounds.H/2)})
		tt.Frame()
		if dragged, _ := tt.Find(longLeft); dragged.X <= farRight.X-rightBefore.X+leftBefore.X+100 {
			t.Fatalf("dragging scrollbar left did not scroll back: left X = %v", dragged.X)
		}

		// Toggling back to Unified and then Side-by-Side resets horizontal offset.
		next := vm
		next.SideBySide = false
		state.Set(&next)
		tt.Frame()
		next2 := next
		next2.SideBySide = true
		state.Set(&next2)
		tt.Frame()
		if resetLeft, _ := tt.Find(longLeft); resetLeft.X != leftBefore.X {
			t.Fatalf("after toggling side-by-side: left X = %v, want %v", resetLeft.X, leftBefore.X)
		}
	})

	t.Run("side-by-side short lines hide scrollbar", func(t *testing.T) {
		diff := &model.FileDiff{
			Path:   "pkg/short.go",
			Status: "M",
			Hunks:  []model.DiffHunk{{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 1, Text: "short"}}}},
		}
		vm := sampleViewModel()
		vm.SideBySide, vm.WordWrap = true, false
		vm.CurrentDiff = diff
		tt := ui.NewTester(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					DiffView(p, vm, Actions{})
				})
			})
		}, 600, 320)
		tt.Frame()
		if bar, ok := tt.AccessByRole(ui.RoleScroll, "Horizontal diff scrollbar"); ok && bar.Bounds.H > 0 {
			t.Fatalf("short split diff showed horizontal scrollbar: %+v", bar.Bounds)
		}
	})

	t.Run("unified narrow viewport and tabbed line scroll", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			width float32
			text  string
		}{
			{"narrow_300", 300, strings.Repeat("abcdefghij", 4)},
			{"tabs_420", 420, strings.Repeat("\t", 20) + "TAB_TAIL"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				diff := &model.FileDiff{
					Path:   "pkg/u.go",
					Status: "M",
					Hunks:  []model.DiffHunk{{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 1, Text: tc.text}}}},
				}
				vm := sampleViewModel()
				vm.SideBySide, vm.WordWrap = false, false
				vm.CurrentDiff = diff
				tt := ui.NewTester(func() {
					ui.Themed(p.UITheme()).Children(func() { DiffView(p, vm, Actions{}) })
				}, tc.width, 320)
				before, ok := tt.Find(tc.text)
				if !ok {
					t.Fatal("text not found")
				}
				tt.Scroll(ui.Point{X: tc.width / 2, Y: before.Center().Y}, 200, 0)
				if after, _ := tt.Find(tc.text); after.X >= before.X {
					t.Fatalf("unified %s did not scroll: before=%v after=%v", tc.name, before.X, after.X)
				}
			})
		}
	})

	distinctAndInk := func(img *image.RGBA, r ui.Rect) (colors, ink int) {
		seen := map[color.RGBA]int{}
		b := img.Bounds()
		x0, y0 := max(b.Min.X, int(r.X)), max(b.Min.Y, int(r.Y))
		x1, y1 := min(b.Max.X, int(r.X+r.W)), min(b.Max.Y, int(r.Y+r.H))
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				seen[img.RGBAAt(x, y)]++
			}
		}
		var bg color.RGBA
		var bgCount int
		for c, n := range seen {
			if n > bgCount {
				bg, bgCount = c, n
			}
		}
		for c, n := range seen {
			if c != bg {
				ink += n
			}
		}
		return len(seen), ink
	}

	t.Run("split stays painted past one viewport and copies scrolled tail", func(t *testing.T) {
		ctxLine := "CTX_" + strings.Repeat("ctx0123456", 18) + "_CEND"
		tokLeft := []model.HighlightToken{
			{Text: "LEFT_", Type: "keyword"},
			{Text: strings.Repeat("abcdefghij", 18), Type: "string"},
			{Text: "_LEND", Type: "number", Changed: true},
		}
		tokRight := []model.HighlightToken{
			{Text: "RIGHT_", Type: "keyword"},
			{Text: strings.Repeat("0123456789", 18), Type: "string"},
			{Text: "_REND", Type: "number", Changed: true},
		}
		diff := &model.FileDiff{
			Path:     "pkg/paint.go",
			Status:   "M",
			OldLines: []string{ctxLine, longLeft},
			NewLines: []string{ctxLine, longRight},
			Hunks: []model.DiffHunk{{
				Header:   "@@ -2,2 +2,2 @@",
				OldStart: 2, OldCount: 2, NewStart: 2, NewCount: 2,
				Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 2, Text: longLeft},
					{Kind: model.DiffAddition, NewLine: 2, Text: longRight},
					{Kind: model.DiffDeletion, OldLine: 3, Text: longLeft, Tokens: tokLeft},
					{Kind: model.DiffAddition, NewLine: 3, Text: longRight, Tokens: tokRight},
				},
			}},
		}
		for _, invis := range []bool{false, true} {
			t.Run(fmt.Sprintf("invisibles=%v", invis), func(t *testing.T) {
				vm := sampleViewModel()
				vm.SideBySide, vm.WordWrap, vm.ShowInvisibles = true, false, invis
				vm.CurrentDiff = diff
				diffCtx := ui.NewSignal(diffContextState{Lines: defaultDiffContext, FullFile: true})
				state := ui.NewSignal(&vm)
				tt := ui.NewTester(func() {
					ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						diffView(p, *state.Get(), Actions{}, state.Get, ui.NewSignal(""), ui.NewSignal(0), nil, diffCtx)
					})
				}, 600, 350)
				tt.Frame()

				suffix := ""
				if invis {
					suffix = "¶"
				}
				rowPlain, okP := tt.Find(longLeft + suffix)
				rowCtx, okC := tt.Find(ctxLine + suffix)
				if !okP || !okC {
					t.Fatalf("missing rows: okP=%v okC=%v", okP, okC)
				}
				pt := ui.Point{X: 180, Y: rowPlain.Center().Y}
				// Scroll past one full ~235px code viewport.
				tt.Scroll(pt, 300, 0)
				img := tt.Image()
				for _, r := range []struct {
					name string
					rect ui.Rect
				}{
					{"plain-left-300", ui.Rect{X: 60, Y: rowPlain.Y, W: 220, H: rowPlain.H}},
					{"plain-right-300", ui.Rect{X: 360, Y: rowPlain.Y, W: 220, H: rowPlain.H}},
					{"tok-left-300", ui.Rect{X: 60, Y: rowPlain.Y + p.DiffLineHeight, W: 220, H: rowPlain.H}},
					{"tok-right-300", ui.Rect{X: 360, Y: rowPlain.Y + p.DiffLineHeight, W: 220, H: rowPlain.H}},
					{"ctx-left-300", ui.Rect{X: 60, Y: rowCtx.Y, W: 220, H: rowCtx.H}},
					{"ctx-right-300", ui.Rect{X: 360, Y: rowCtx.Y, W: 220, H: rowCtx.H}},
				} {
					colors, ink := distinctAndInk(img, r.rect)
					t.Logf("%s: colors=%d ink=%d", r.name, colors, ink)
					if colors < 2 || ink < 20 {
						t.Fatalf("%s went blank after dx=300: colors=%d ink=%d rect=%+v", r.name, colors, ink, r.rect)
					}
				}
				// Scroll to far end and verify ink + bounds + Cmd+C tail copy.
				tt.Scroll(pt, 5000, 0)
				imgFar := tt.Image()
				if colors, ink := distinctAndInk(imgFar, ui.Rect{X: 360, Y: rowPlain.Y, W: 220, H: rowPlain.H}); colors < 2 || ink < 20 {
					t.Fatalf("right pane blank at far end: colors=%d ink=%d", colors, ink)
				} else {
					t.Logf("far-right: colors=%d ink=%d", colors, ink)
				}
				if colors, ink := distinctAndInk(imgFar, ui.Rect{X: 60, Y: rowPlain.Y, W: 220, H: rowPlain.H}); colors < 2 || ink < 20 {
					t.Fatalf("left pane blank at far end: colors=%d ink=%d", colors, ink)
				} else {
					t.Logf("far-left: colors=%d ink=%d", colors, ink)
				}
				tt.Drag(ui.Point{X: 380, Y: rowPlain.Center().Y}, ui.Point{X: 580, Y: rowPlain.Center().Y})
				tt.SetClipboard("")
				tt.Key(ui.Cmd, ui.KeyC)
				if got := tt.Clipboard(); !strings.Contains(got, "_REND") {
					t.Fatalf("copied right tail after scroll = %q, want suffix _REND", got)
				}
			})
		}
	})

	t.Run("wide CJK tabs invisibles and emoji reach tail", func(t *testing.T) {
		cases := []struct {
			name  string
			text  string
			tail  string
			invis bool
		}{
			{"cjk_tab_off", strings.Repeat("中\t", 65) + "RIGHT_END", "RIGHT_END", false},
			{"cjk_tab_on", strings.Repeat("中\t", 65) + "RIGHT_END", "RIGHT_END", true},
			{"emoji_off", strings.Repeat("🚀", 90) + "END", "END", false},
			{"emoji_on", strings.Repeat("🚀", 90) + "END", "END", true},
		}
		for _, tc := range cases {
			for _, split := range []bool{false, true} {
				mode := "unified"
				if split {
					mode = "split"
				}
				t.Run(tc.name+"/"+mode, func(t *testing.T) {
					diff := &model.FileDiff{
						Path:   "pkg/wide.go",
						Status: "M",
						Hunks: []model.DiffHunk{{
							Header:   "@@ -1,1 +1,1 @@",
							OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
							Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 1, Text: tc.text}},
						}},
					}
					vm := sampleViewModel()
					vm.SideBySide, vm.WordWrap, vm.ShowInvisibles = split, false, tc.invis
					vm.CurrentDiff = diff
					tt := ui.NewTester(func() {
						ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
							DiffView(p, vm, Actions{})
						})
					}, 600, 320)
					tt.Frame()
					var matchedText string
					var beforeRect ui.Rect
					for _, txt := range tt.Texts() {
						if strings.Contains(txt, tc.tail) {
							matchedText = txt
							beforeRect, _ = tt.Find(txt)
							break
						}
					}
					if matchedText == "" {
						t.Fatalf("line containing %q not found", tc.tail)
					}
					lineY := beforeRect.Center().Y
					tt.Scroll(ui.Point{X: 300, Y: lineY}, 20000, 0)
					tt.Frame()
					afterRect, _ := tt.Find(matchedText)
					startX := float32(120)
					if split {
						startX = 360
					}
					tt.Drag(ui.Point{X: startX, Y: lineY}, ui.Point{X: 585, Y: lineY})
					tt.SetClipboard("")
					tt.Key(ui.Cmd, ui.KeyC)
					colors, ink := distinctAndInk(tt.Image(), ui.Rect{X: startX, Y: afterRect.Y, W: 585 - startX, H: afterRect.H})
					t.Logf("%s/%s: before.W=%.1f after.X=%.1f afterRight=%.1f colors=%d ink=%d", tc.name, mode, beforeRect.W, afterRect.X, afterRect.X+afterRect.W, colors, ink)
					if colors < 2 || ink < 20 {
						t.Fatalf("%s %s blank at max scroll: colors=%d ink=%d", tc.name, mode, colors, ink)
					}
					if got := tt.Clipboard(); !strings.Contains(got, tc.tail) {
						t.Fatalf("%s %s max-scroll drag copy = %q, missing tail %q (before=%+v after=%+v)", tc.name, mode, got, tc.tail, beforeRect, afterRect)
					}
				})
			}
		}
	})

	t.Run("image 100 percent scrolls horizontally", func(t *testing.T) {
		var buf bytes.Buffer
		_ = png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 2, 2)))
		side := &model.ImageSide{Width: 1100, Height: 520, Format: "png", Data: buf.Bytes(), ByteSize: int64(buf.Len())}
		vm := sampleViewModel()
		vm.CurrentDiff = &model.FileDiff{
			Kind: model.DiffKindImage, Path: "banner.png", Status: "M",
			Image: &model.ImageDiff{Old: side, New: side, DiffPNG: buf.Bytes(), TotalPixels: 4, ChangedPixels: 1},
		}
		tt := ui.NewTester(func() {
			ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				DiffView(p, vm, Actions{})
			})
		}, 400, 300)
		tt.Frame()
		awaitRendered(t, tt, "Before image")
		v6Click(t, tt, "Actual pixel size")
		tt.Frame()
		// Small 86x50 image stays centered in all three 100% modes and does not scroll.
		small := &model.ImageSide{Width: 86, Height: 50, Format: "png", Data: buf.Bytes(), ByteSize: int64(buf.Len())}
		smallVM := sampleViewModel()
		smallVM.CurrentDiff = &model.FileDiff{
			Kind: model.DiffKindImage, Path: "icon.png", Status: "M",
			Image: &model.ImageDiff{Old: small, New: small, DiffPNG: buf.Bytes(), TotalPixels: 4, ChangedPixels: 1},
		}
		smallTT := ui.NewTester(func() {
			ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				DiffView(p, smallVM, Actions{})
			})
		}, 400, 300)
		smallTT.Frame()
		awaitRendered(t, smallTT, "Before image")
		v6Click(t, smallTT, "Actual pixel size")
		smallTT.Frame()
		for _, mode := range []struct {
			tab, imgLabel string
			wantX         float32
		}{
			{"", "Before image", 59},
			{"Onion Skin", "After image", 157},
			{"Pixel Diff", "Pixel difference image", 157},
		} {
			if mode.tab != "" {
				v6Click(t, smallTT, mode.tab)
				smallTT.Frame()
			}
			awaitRendered(t, smallTT, mode.imgLabel)
			before, ok := smallTT.Find(mode.imgLabel)
			if !ok {
				t.Fatalf("small mode %q: missing %s", mode.tab, mode.imgLabel)
			}
			if before.X < mode.wantX-1 || before.X > mode.wantX+1 || before.Y < 80 {
				t.Fatalf("small mode %q: expected centered near X=%.0f (Y>=80), got %+v", mode.tab, mode.wantX, before)
			}
			smallTT.Scroll(before.Center(), 500, 500)
			smallTT.Frame()
			if after, _ := smallTT.Find(mode.imgLabel); after.X != before.X || after.Y != before.Y {
				t.Fatalf("small mode %q: scrolled unexpectedly %+v -> %+v", mode.tab, before, after)
			}
			t.Logf("small image 100%% mode=%q: X=%.1f Y=%.1f", mode.tab, before.X, before.Y)
		}

		// Large 1100x520 image starts at the left edge and scrolls horizontally in all three 100% modes.
		for _, mode := range []struct {
			tab, imgLabel string
		}{
			{"", "Before image"},
			{"Onion Skin", "After image"},
			{"Pixel Diff", "Pixel difference image"},
		} {
			if mode.tab != "" {
				v6Click(t, tt, mode.tab)
				tt.Frame()
			}
			awaitRendered(t, tt, mode.imgLabel)
			before, ok := tt.Find(mode.imgLabel)
			if !ok {
				t.Fatalf("mode %q: missing %s", mode.tab, mode.imgLabel)
			}
			pt := ui.Point{X: max(before.X+40, 100), Y: min(before.Y+40, 240)}
			if mode.tab != "" {
				pt = ui.Point{X: 200, Y: 200}
			}
			tt.Scroll(pt, 9000, 0)
			tt.Frame()
			after, _ := tt.Find(mode.imgLabel)
			if after.X >= before.X-100 {
				t.Fatalf("mode %q: 100%% image did not scroll horizontally: before=%+v after=%+v", mode.tab, before, after)
			}
			if before.X < 0 {
				t.Fatalf("mode %q: 100%% image started off-left at X=%v", mode.tab, before.X)
			}
			t.Logf("image 100%% mode=%q: X %.1f -> %.1f", mode.tab, before.X, after.X)
		}
	})

	t.Run("table raw text reacts to side-by-side and survives word-wrap", func(t *testing.T) {
		vm := sampleViewModel()
		vm.SelectedFilePath = "data.csv"
		vm.SideBySide, vm.WordWrap = true, false
		vm.CurrentDiff = &model.FileDiff{
			Kind: model.DiffKindTable, Path: "data.csv", Status: "M",
			Table: &model.TableDiff{Sheets: []model.TableSheetDiff{{Name: "Sheet1", Status: "M", Columns: []model.TableColumn{{Name: "a"}}}}},
			Hunks: []model.DiffHunk{{
				Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 1, Text: longRight}},
			}},
		}
		state := ui.NewSignal(&vm)
		tt := ui.NewTester(func() {
			ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				liveDiffView(state.Get, theme.Dark, Actions{})
			})
		}, 600, 320)
		tt.Frame()
		v6Click(t, tt, "Raw Text")
		tt.Frame()
		if !tt.HasText(longRight) {
			t.Fatal("Raw Text did not render raw diff line")
		}
		if bar, ok := tt.AccessByRole(ui.RoleScroll, "Horizontal diff scrollbar"); !ok || bar.Bounds.H < 8 {
			t.Fatalf("expected split scrollbar in Raw Text: ok=%v bounds=%+v", ok, bar.Bounds)
		}
		// Toggling SideBySide live switches Raw Text to Unified without leaving split scrollbar.
		next := vm
		next.SideBySide = false
		state.Set(&next)
		tt.Frame()
		if bar, ok := tt.AccessByRole(ui.RoleScroll, "Horizontal diff scrollbar"); ok && bar.Bounds.H > 0 {
			t.Fatalf("split scrollbar stayed visible after SideBySide=false: %+v", bar.Bounds)
		}
		// Toggling WordWrap triggers liveDiffView rebuild; Raw Text tab must persist.
		next2 := next
		next2.WordWrap = true
		state.Set(&next2)
		tt.Frame()
		if !tt.HasText(longRight) {
			t.Fatal("Raw Text reset back to Table after WordWrap toggle")
		}
		// Selecting another file resets tableRaw back to Table.
		next3 := next2
		next3.SelectedFilePath = "other.csv"
		next3.DiffRevision++
		state.Set(&next3)
		tt.Frame()
		if tt.HasText(longRight) {
			t.Fatal("Raw Text did not reset to Table on file selection change")
		}
	})

	t.Run("tab focuses read-only diff and unified filters diagonal jitter", func(t *testing.T) {
		lines := make([]model.DiffLine, 40)
		for i := range lines {
			lines[i] = model.DiffLine{Kind: model.DiffContext, OldLine: i + 1, NewLine: i + 1, Text: fmt.Sprintf("L%02d_%s", i, longRight)}
		}
		diff := &model.FileDiff{
			Path:   "pkg/ro.go",
			Status: "M",
			Hunks:  []model.DiffHunk{{Header: "@@ -1,40 +1,40 @@", OldStart: 1, OldCount: 40, NewStart: 1, NewCount: 40, Lines: lines}},
		}
		for _, split := range []bool{false, true} {
			vm := sampleViewModel()
			vm.SideBySide, vm.WordWrap = split, false
			vm.CurrentDiff = diff
			tt := ui.NewTester(func() {
				ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					DiffView(p, vm, Actions{})
				})
			}, 600, 260)
			tt.Frame()
			first, ok := tt.Find(lines[0].Text)
			if !ok {
				t.Fatal("first line missing")
			}
			moved := false
			for range 12 {
				tt.Key(0, ui.KeyTab)
				tt.Key(0, ui.KeyRight)
				if cur, ok := tt.Find(lines[0].Text); ok && cur.X < first.X {
					moved = true
					break
				}
			}
			if !moved {
				t.Fatalf("split=%v: Tab + KeyRight never scrolled read-only diff horizontally", split)
			}
		}

		// Opening FindBar keeps arrow keys inside the query input instead of scrolling the diff.
		findVM := sampleViewModel()
		findVM.SideBySide, findVM.WordWrap = true, false
		findVM.CurrentDiff = diff
		findTT := ui.NewTester(func() {
			ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				DiffView(p, findVM, Actions{})
			})
		}, 600, 260)
		findTT.Frame()
		beforeFind, _ := findTT.Find(lines[0].Text)
		v6Click(t, findTT, "Find in diff")
		findTT.Type("L00")
		findTT.Key(0, ui.KeyLeft)
		findTT.Key(0, ui.KeyRight)
		if afterFind, _ := findTT.Find(lines[0].Text); afterFind.X != beforeFind.X {
			t.Fatalf("FindBar arrow keys scrolled diff: %v -> %v", beforeFind.X, afterFind.X)
		}

		// Unified vertical-dominant diagonal jitter must scroll vertically without shifting X.
		vm := sampleViewModel()
		vm.SideBySide, vm.WordWrap = false, false
		vm.CurrentDiff = diff
		tt := ui.NewTester(func() {
			ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				DiffView(p, vm, Actions{})
			})
		}, 600, 220)
		tt.Frame()
		before, _ := tt.Find(lines[0].Text)
		tt.Scroll(ui.Point{X: 250, Y: before.Center().Y + 20}, 1, 50)
		if after, ok := tt.Find(lines[0].Text); ok {
			if after.X != before.X {
				t.Fatalf("unified diagonal jitter shifted X from %v to %v", before.X, after.X)
			}
			if after.Y >= before.Y {
				t.Fatalf("unified diagonal jitter did not scroll vertically: before=%v after=%v", before.Y, after.Y)
			}
		}
	})

	t.Run("unrelated VM update preserves off-screen measured width and scroll", func(t *testing.T) {
		lines := make([]model.DiffLine, 170)
		lines[0] = model.DiffLine{Kind: model.DiffAddition, NewLine: 1, Text: strings.Repeat("a", 183)}
		for i := 1; i < 169; i++ {
			lines[i] = model.DiffLine{Kind: model.DiffContext, OldLine: i, NewLine: i + 1, Text: fmt.Sprintf("mid_%03d", i)}
		}
		lines[169] = model.DiffLine{Kind: model.DiffAddition, NewLine: 170, Text: strings.Repeat("🚀", 90) + "END"}
		diff := &model.FileDiff{
			Path:   "pkg/long.go",
			Status: "M",
			Hunks:  []model.DiffHunk{{Header: "@@ -1,168 +1,170 @@", OldStart: 1, OldCount: 168, NewStart: 1, NewCount: 170, Lines: lines}},
		}
		for _, split := range []bool{false, true} {
			vm := sampleViewModel()
			vm.SelectedFilePath = diff.Path
			vm.DiffRevision = 1
			vm.SideBySide, vm.WordWrap = split, false
			vm.CurrentDiff = diff
			state := ui.NewSignal(&vm)
			tt := ui.NewTester(func() {
				ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					liveDiffView(state.Get, theme.Dark, Actions{})
				})
			}, 600, 320)
			tt.Frame()
			pt := ui.Point{X: 300, Y: 180}
			tt.Scroll(pt, 0, 10000)
			tt.Frame()
			tt.Frame()
			if !tt.HasText(lines[169].Text) {
				t.Fatalf("split=%v: line 170 not mounted after scroll down", split)
			}
			tt.Scroll(pt, 20000, 0)
			tt.Frame()
			tt.Frame()
			tt.Scroll(pt, 0, -10000)
			tt.Frame()
			tt.Frame()
			before, ok := tt.Find(lines[0].Text)
			if !ok {
				t.Fatalf("split=%v: line 1 not found after scrolling back up", split)
			}
			next := vm
			next.CommitSubject = "unrelated commit subject edit"
			state.Set(&next)
			for range 8 {
				tt.Frame()
			}
			after, ok := tt.Find(lines[0].Text)
			if !ok {
				t.Fatalf("split=%v: line 1 disappeared after CommitSubject update", split)
			}
			t.Logf("split=%v: CommitSubject update line1.X %.1f -> %.1f", split, before.X, after.X)
			if after.X != before.X {
				t.Fatalf("split=%v: unrelated VM update jumped horizontal scroll: %.1f -> %.1f", split, before.X, after.X)
			}
		}
	})

	t.Run("moved block compare scrolls horizontally", func(t *testing.T) {
		movedLine := strings.Repeat("🚀", 90) + "END"
		vm := sampleViewModel()
		vm.CurrentDiff = &model.FileDiff{
			Path:   "pkg/move.go",
			Status: "M",
			Hunks:  []model.DiffHunk{{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 1, Text: "ok"}}}},
			Structure: &model.StructuralDiff{
				Mode: "structural",
				Moves: []model.MovedBlock{{
					Kind: "func", Name: "relocated", OldStart: 1, OldEnd: 2, NewStart: 10, NewEnd: 11,
					HunkLines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 10, Text: movedLine}},
				}},
			},
		}
		tt := ui.NewTester(func() {
			ui.Themed(p.UITheme()).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				DiffView(p, vm, Actions{})
			})
		}, 500, 360)
		tt.Frame()
		v6Click(t, tt, "↕ 1 moved")
		v6Click(t, tt, "Compare with original")
		tt.Frame()
		tt.Frame()
		before, ok := tt.Find(movedLine)
		if !ok {
			t.Fatal("moved block line missing")
		}
		lineY := before.Center().Y
		tt.Scroll(ui.Point{X: 250, Y: lineY}, 20000, 0)
		tt.Frame()
		tt.Frame()
		after, _ := tt.Find(movedLine)
		colors, ink := distinctAndInk(tt.Image(), ui.Rect{X: 360, Y: after.Y, W: 120, H: after.H})
		t.Logf("moved block emoji: before.W=%.1f after.X=%.1f afterRight=%.1f colors=%d ink=%d", before.W, after.X, after.X+after.W, colors, ink)
		if after.X >= before.X-1000 {
			t.Fatalf("moved block line did not scroll far enough: before=%+v after=%+v", before, after)
		}
		if after.X+after.W > 496 {
			t.Fatalf("moved block tail extends past viewport: after=%+v", after)
		}
		if colors < 2 || ink < 20 {
			t.Fatalf("moved block tail blank at max scroll: colors=%d ink=%d", colors, ink)
		}
		tt.Drag(ui.Point{X: 385, Y: after.Y + 4}, ui.Point{X: 485, Y: after.Y + 4})
		tt.SetClipboard("SENTINEL")
		tt.Key(ui.Cmd, ui.KeyC)
		copied := tt.Clipboard()
		t.Logf("moved block drag copy: %q", copied)
		if !strings.Contains(copied, "END") || strings.Contains(copied, "10") || strings.Contains(copied, "+") {
			t.Fatalf("moved block drag copy = %q, want END without gutter/sign", copied)
		}
	})
}
