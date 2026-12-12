package views

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
	"grove/internal/core/model"

	"github.com/egoist/mygo/ui"
)

func TestV23HeadlessLayoutMatrix(t *testing.T) {
	for _, size := range [][2]float32{{960, 600}, {1440, 840}} {
		for _, dark := range []bool{true, false} {
			for _, font := range []int{12, 15, 18} {
				t.Run(fmt.Sprintf("%.0fx%.0f/dark=%v/ui=%d", size[0], size[1], dark, font), func(t *testing.T) {
					vm := sampleViewModel()
					vm.DarkMode, vm.UIFontSize, vm.MonoFontSize = dark, font, font
					vm.DiffRevision = 1
					vm.CurrentDiff = v23LayoutDiff()
					state := ui.NewSignal(&vm)
					update := func(fn func(*ViewModel)) {
						next := *state.Peek()
						fn(&next)
						state.Set(&next)
					}
					act := Actions{
						ToggleHideFormatting:   func() { update(func(vm *ViewModel) { vm.HideFormatting = !vm.HideFormatting }) },
						ToggleIgnoreComments:   func() { update(func(vm *ViewModel) { vm.IgnoreComments = !vm.IgnoreComments }) },
						ToggleIgnoreWhitespace: func() {},
						ToggleSideBySide:       func() {},
					}
					tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, size[0], size[1])
					diffBounds, ok := tester.Find("File diff")
					if !ok || size[0] == 960 && diffBounds.W != 309 {
						t.Fatalf("DiffView bounds = %+v, found=%t", diffBounds, ok)
					}
					checkControls := func(labels ...string) {
						t.Helper()
						for _, label := range labels {
							v23CheckBounds(t, tester, diffBounds, label)
						}
					}
					checkControls("Hide formatting-only changes", "Ignore comment-only changes", "Moved blocks", "Ignore whitespace changes", "Prev Change", "Next Change")
					v6Click(t, tester, "Moved blocks")
					if !tester.HasText("Moved method Worker.Run") || !tester.HasText("Modified during move") {
						t.Fatal("moved card did not expand")
					}
					card := v23CheckBounds(t, tester, diffBounds, "↕ Moved method Worker.Run")
					if card.X <= diffBounds.X || card.X+card.W >= diffBounds.X+diffBounds.W {
						t.Fatalf("moved card %+v should be inset within DiffView %+v", card, diffBounds)
					}
					v23CheckBounds(t, tester, card, "Modified during move")
					compare := v23CheckBounds(t, tester, card, "Compare with original")
					overview := v23CheckBounds(t, tester, diffBounds, "Diff overview")
					if compare.Y+compare.H > overview.Y {
						t.Fatalf("compare button %+v extends past the moved panel ending at %v", compare, overview.Y)
					}
					v6Click(t, tester, "Compare with original")
					if !tester.HasText("original 10") || !tester.HasText("revised 20") {
						t.Fatal("moved local diff not rendered")
					}
					v6Click(t, tester, "Moved blocks")
					v6Click(t, tester, "Hide formatting-only changes")
					v6Click(t, tester, "Ignore comment-only changes")
					if !state.Peek().HideFormatting || !state.Peek().IgnoreComments || !tester.HasExactText("1/1") {
						t.Fatal("diff filters did not hide their hunks")
					}
					v6Click(t, tester, "Ignore comment-only changes")
					v6Click(t, tester, "Hide formatting-only changes")
					topRail, _ := tester.Find("Diff overview")
					tester.ClickAt(ui.Point{X: topRail.Center().X, Y: topRail.Y + 1})
					v6Click(t, tester, "⋮ 54 unchanged lines")
					if !tester.HasExactText("⋮ 34 unchanged lines") || !tester.HasText("context line 45") {
						t.Fatal("context expansion did not reveal 20 lines")
					}
					v6Click(t, tester, "Show entire file")
					if tester.HasExactText("⋮ 34 unchanged lines") {
						t.Fatal("expanded gap marker is still visible")
					}
					v6Click(t, tester, "Show entire file")
					if !tester.HasExactText("⋮ 54 unchanged lines") {
						t.Fatal("disabling show entire file did not restore collapsed gaps")
					}
					rail, found := tester.Find("Diff overview")
					if !found || rail.W != 10 || rail.H < 100 {
						t.Fatalf("overview bounds=%+v, found=%t", rail, found)
					}
					tester.ClickAt(ui.Point{X: rail.Center().X, Y: rail.Y + rail.H*.95})
					if !tester.HasText("last semantic edit") || !tester.HasExactText("3/3") {
						t.Fatal("overview pointer did not jump to the last hunk")
					}
					for _, format := range []string{"json", "yaml", "toml"} {
						update(func(vm *ViewModel) {
							vm.DiffRevision++
							diff := *vm.CurrentDiff
							diff.Path = "config." + format
							diff.Structure = nil
							diff.SemanticData = &model.SemanticDataDiff{Format: format, Added: 12, Removed: 3, Modified: 1, Entries: []model.SemanticDataEntry{
								{Path: "server.timeout", Status: "M", OldValue: "15", NewValue: "20", OldLine: 2, NewLine: 3},
							}}
							vm.CurrentDiff = &diff
						})
						tester.Frame()
						checkControls("Text diff", "Semantic diff", "Ignore whitespace changes", "Prev Change", "Next Change")
						if !tester.HasText("54 unchanged lines") {
							t.Fatal("new diff revision reused expanded context")
						}
						v6Click(t, tester, "⋮ 54 unchanged lines")
						v6Click(t, tester, "Semantic diff")
						checkControls(strings.ToUpper(format), "+12 added", "−3 removed", "~1 modified")
						if !tester.HasText("server.timeout") {
							t.Fatalf("%s semantic view missing key", format)
						}
						v6Click(t, tester, "Copy path server.timeout")
						if tester.Clipboard() != "server.timeout" {
							t.Fatalf("%s clipboard = %q", format, tester.Clipboard())
						}
						v6Click(t, tester, "Text diff")
						if !tester.HasExactText("⋮ 34 unchanged lines") {
							t.Fatal("switching modes discarded this file's expanded context")
						}
					}
					update(func(vm *ViewModel) {
						vm.DiffRevision++
						diff := *vm.CurrentDiff
						diff.SemanticData = &model.SemanticDataDiff{Format: "toml", FormattingOnly: true}
						vm.CurrentDiff = &diff
					})
					tester.Frame()
					checkControls("Text diff", "Semantic diff", "Formatting only", "Ignore whitespace changes")
					v6Click(t, tester, "Semantic diff")
					if !tester.HasExactText("No semantic changes") {
						t.Fatal("semantic formatting-only state missing")
					}
					checkV23Polish(t, size, vm)
				})
			}
		}
	}
}

func TestV23NarrowDiffHeaderWithThreeDigitCounts(t *testing.T) {
	for _, font := range []int{12, 15, 18} {
		for _, formattingOnly := range []bool{false, true} {
			t.Run(fmt.Sprintf("ui=%d/formattingOnly=%t", font, formattingOnly), func(t *testing.T) {
				vm := sampleViewModel()
				vm.UIFontSize, vm.MonoFontSize = font, font
				diff := &model.FileDiff{
					Path:         "internal/store/worker.json",
					Status:       "M",
					Hunks:        make([]model.DiffHunk, 120),
					Truncated:    true,
					SemanticData: &model.SemanticDataDiff{Format: "json", FormattingOnly: formattingOnly},
				}
				for i := range diff.Hunks {
					line := i*2 + 1
					diff.Hunks[i] = model.DiffHunk{OldStart: line, NewStart: line, OldCount: 1, NewCount: 1, Lines: []model.DiffLine{
						{Kind: model.DiffDeletion, OldLine: line, Text: "old"},
						{Kind: model.DiffAddition, NewLine: line, Text: "new"},
					}}
					if !formattingOnly {
						diff.SemanticData.Entries = append(diff.SemanticData.Entries, model.SemanticDataEntry{
							Path: fmt.Sprintf("entries[%d]", i), Status: "M", OldValue: "old", NewValue: "new",
						})
					}
				}
				vm.CurrentDiff = diff
				var toggles int
				tester := ui.NewTester(func() { Root(vm, Actions{ToggleSideBySide: func() { toggles++ }}) }, 960, 600)
				pane, found := tester.Find("File diff")
				if !found || pane.W != 309 {
					t.Fatalf("DiffView bounds = %+v, found=%t", pane, found)
				}
				checkBreadcrumb := func() ui.Rect {
					t.Helper()
					breadcrumb := v23CheckBounds(t, tester, pane, diff.Path)
					if breadcrumb.W < 64 {
						t.Fatalf("breadcrumb bounds = %+v, want width >= 64", breadcrumb)
					}
					return breadcrumb
				}
				breadcrumb := checkBreadcrumb()
				headerIcons := []string{
					"Ignore whitespace changes", "Show invisible characters", "Wrap lines",
					"Show fewer context lines", "Show more context lines", "Show entire file", "Side-by-Side",
				}
				for _, label := range headerIcons {
					button, found := tester.AccessByRole(ui.RoleButton, label)
					if r := button.Bounds; !found || r.W <= 0 || r.H <= 0 || r.X < pane.X ||
						r.X+r.W > pane.X+pane.W || r.Y < breadcrumb.Y || r.Y+r.H > breadcrumb.Y+breadcrumb.H {
						t.Fatalf("%q bounds = %+v, found=%t, DiffView = %+v, breadcrumb = %+v", label, r, found, pane, breadcrumb)
					}
				}
				v6Click(t, tester, "Side-by-Side")
				if toggles != 1 {
					t.Fatal("Side-by-Side did not dispatch the layout toggle")
				}
				for _, label := range []string{"+120", "−120"} {
					v23CheckBounds(t, tester, pane, label)
				}
				for _, label := range []string{"truncated", "Text diff", "Semantic diff", "Prev Change", "Next Change"} {
					if r := v23CheckBounds(t, tester, pane, label); r.Y < breadcrumb.Y+breadcrumb.H {
						t.Fatalf("%q bounds = %+v, want below breadcrumb %+v", label, r, breadcrumb)
					}
				}
				for range 11 {
					v6Click(t, tester, "Next Change")
				}
				v23CheckBounds(t, tester, pane, "12/120")
				label := "Semantic · 120"
				if formattingOnly {
					label = "Formatting only"
				}
				v23CheckBounds(t, tester, pane, label)
				v6Click(t, tester, "Semantic diff")
				checkBreadcrumb()
				v23CheckBounds(t, tester, pane, label)
				v23CheckBounds(t, tester, pane, "Text diff")
				v23CheckBounds(t, tester, pane, "Semantic diff")
			})
		}
	}
}

func v23CheckBounds(t *testing.T, tester *ui.Tester, container ui.Rect, label string) ui.Rect {
	t.Helper()
	r, found := tester.Find(label)
	if !found || r.W <= 0 || r.H <= 0 || r.X < container.X || r.Y < container.Y ||
		r.X+r.W > container.X+container.W || r.Y+r.H > container.Y+container.H {
		t.Fatalf("%q bounds = %+v, found=%t, container = %+v", label, r, found, container)
	}
	return r
}

func TestV23PhaseTwoPreservesAnchorWhenAddingGaps(t *testing.T) {
	vm := sampleViewModel()
	vm.DiffRevision, vm.DiffEnhancing = 2, true
	full := v23LayoutDiff()
	hunks := slices.Clone(full.Hunks)
	many := make([]model.DiffLine, 100)
	for i := range many {
		many[i] = model.DiffLine{Kind: model.DiffContext, OldLine: 55 + i, NewLine: 55 + i, Text: full.NewLines[54+i]}
	}
	hunks[0].OldCount, hunks[0].NewCount = len(many), len(many)
	hunks[0].Lines = many
	full.Hunks = hunks
	preview := *full
	preview.OldLines, preview.NewLines, preview.NewTokens, preview.Structure = nil, nil, nil, nil
	vm.CurrentDiff = &preview
	state := ui.NewSignal(&vm)
	tester := ui.NewTester(func() { liveDiffView(state.Get, theme.Dark, Actions{}) }, 740, 450)
	v6Click(t, tester, "Next Change")
	v6Click(t, tester, "Next Change")
	if !tester.HasText("last semantic edit") {
		t.Fatal("preview did not scroll to last hunk")
	}
	next := vm
	next.DiffEnhancing, next.CurrentDiff = false, full
	state.Set(&next)
	tester.Frame()
	if !tester.HasExactText("3/3") || !tester.HasText("last semantic edit") || !tester.HasText("25 unchanged lines") {
		t.Fatal("Phase 2 gap insertions moved the visible hunk")
	}
}

func v23LayoutDiff() *model.FileDiff {
	lines := make([]string, 725)
	tokens := make([][]model.HighlightToken, len(lines))
	for i := range lines {
		lines[i] = fmt.Sprintf("context line %02d", i+1)
		tokens[i] = []model.HighlightToken{{Text: lines[i], Type: "comment"}}
	}
	d := &model.FileDiff{Path: "internal/store/worker.go", Status: "M", OldLines: lines, NewLines: slices.Clone(lines), NewTokens: tokens}
	for i, line := range []int{55, 165, 700} {
		newText := []string{"formatting edit", "comment edit", "last semantic edit"}[i]
		d.NewLines[line-1] = newText
		d.Hunks = append(d.Hunks, model.DiffHunk{OldStart: line, OldCount: 1, NewStart: line, NewCount: 1, Scope: "method Worker.Run", Lines: []model.DiffLine{
			{Kind: model.DiffDeletion, OldLine: line, Text: lines[line-1]},
			{Kind: model.DiffAddition, NewLine: line, Text: newText},
		}})
	}
	d.Structure = &model.StructuralDiff{Mode: "structural", Language: "go", FormattingHunks: []int{0}, CommentHunks: []int{1}, Moves: []model.MovedBlock{
		{Kind: "method", Name: "Worker.Run", OldStart: 10, OldEnd: 12, NewStart: 700, NewEnd: 702, Modified: true, HunkLines: []model.DiffLine{
			{Kind: model.DiffDeletion, OldLine: 11, Text: "original 10", Tokens: []model.HighlightToken{{Text: "original "}, {Text: "10", Type: "number", Changed: true}}},
			{Kind: model.DiffAddition, NewLine: 701, Text: "revised 20", Tokens: []model.HighlightToken{{Text: "revised "}, {Text: "20", Type: "number", Changed: true}}},
		}},
	}}
	return d
}

func checkV23Polish(t *testing.T, size [2]float32, vm ViewModel) {
	t.Helper()
	vm.Config = config.Default()
	vm.Config.Roots = []string{"/test/workspace"}
	vm.SettingsOpen = true
	vm.SettingsTab = SettingsAppearance
	p := theme.ForAppearanceAndScale(vm.DarkMode, vm.UIFontSize, vm.MonoFontSize)
	act := Actions{SetAppearance: func(string) {}, PickWorkspaceFolders: func(func([]string)) {}}
	tester := ui.NewTester(func() { Root(vm, act) }, size[0], size[1])
	card, ok := tester.Find("System Auto")
	if !ok || card.W < 85 {
		t.Fatalf("system preview bounds=%+v, found=%t", card, ok)
	}
	img := tester.Image()
	y := int(card.Y + 7)
	left := img.RGBAAt(int(card.X+10), y)
	right := img.RGBAAt(int(card.X+card.W/2+9), y)
	want := theme.Dark().BgElevated
	if left.R <= 100 || right.R != want.R || right.G != want.G || right.B != want.B {
		t.Fatalf("split mini-window titlebar pixels = light %v dark %v, dark expected %v", left, right, want)
	}
	v6Click(t, tester, "Hosts & Roots")
	checkPicker := func(tester *ui.Tester) {
		t.Helper()
		r, found := tester.Find("Choose Folder…")
		if !found || r.H != max(32, p.SearchHeight+6) {
			t.Fatalf("folder picker bounds=%+v, found=%t, expected height=%f", r, found, max(32, p.SearchHeight+6))
		}
	}
	checkPicker(tester)

	vm.SettingsOpen, vm.OnboardingOpen = false, true
	tester = ui.NewTester(func() { Root(vm, act) }, size[0], size[1])
	checkPicker(tester)
	var fetches int
	commands := WorkspaceCommands(NewSplitState(), func() *ViewModel { return &vm }, Actions{FetchSelected: func() { fetches++ }})
	for _, command := range commands {
		if command.Label == "Fetch" {
			command.Run()
			vm.OnboardingOpen = false
			command.Run()
			if fetches != 1 {
				t.Fatalf("menu Fetch ran %d times while testing gate", fetches)
			}
			return
		}
	}
	t.Fatal("native Fetch command missing")
}
