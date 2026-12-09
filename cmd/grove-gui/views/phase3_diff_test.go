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

	// Show entire file expands all remaining gaps and keeps Stage Hunk intact.
	v6Click(t, tester, "Show entire file")
	if tester.HasText("unchanged lines") || !tester.HasText("line 30") || !tester.HasText("Stage Hunk") {
		t.Fatalf("Show entire file did not render full file with hunk actions, texts=%v", tester.Texts())
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Show entire file"); !ok || !btn.Selected {
		t.Fatalf("Show entire file button = %+v (ok=%v), want selected", btn, ok)
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Show more context lines"); !ok || !btn.Disabled {
		t.Fatalf("Show more context lines during full file = %+v (ok=%v), want disabled", btn, ok)
	}

	// Toggling Show entire file off restores collapsed gaps cleanly.
	v6Click(t, tester, "Show entire file")
	if !tester.HasExactText("⋮ 8 unchanged lines") || !tester.HasExactText("⋮ 9 unchanged lines") {
		t.Fatalf("turning off Show entire file did not restore gaps, texts=%v", tester.Texts())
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
