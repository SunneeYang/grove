package views

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
	"grove/internal/core/model"
)

func awaitRendered(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
		tester.Frame()
		if _, ok := tester.Find(label); ok {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("%q did not render", label)
}

func TestSettingsFilterAndContextualSave(t *testing.T) {
	vm := sampleViewModel()
	vm.SettingsOpen, vm.Config = true, config.Default()
	vm.Config.Roots = []string{"/work"}
	state := ui.NewSignal(&vm)
	var roots []string
	var counts []bool
	var selectedTab SettingsTab
	var picks, toggles int
	update := func(fn func(*ViewModel)) {
		next := *state.Peek()
		fn(&next)
		state.Set(&next)
	}
	act := Actions{
		OpenSettings:   func(tab SettingsTab) { update(func(v *ViewModel) { v.SettingsOpen, v.SettingsTab = true, tab }) },
		CloseSettings:  func() { update(func(v *ViewModel) { v.SettingsOpen = false }) },
		SetSettingsTab: func(tab SettingsTab) { update(func(v *ViewModel) { v.SettingsTab = tab }) },
		PickWorkspaceFolders: func(picked func([]string)) {
			picks++
			picked([]string{"/work/.", "/projects/game", "/projects/./game/"})
		},
		SaveConfig: func(cfg config.Config, tab SettingsTab, scan bool) error {
			selectedTab = tab
			roots = slices.Clone(cfg.Roots)
			counts = append(counts, scan)
			update(func(v *ViewModel) { v.Config = &cfg; v.SettingsSaved++ })
			return nil
		},
		ToggleIgnoreWhitespace: func() { toggles++; update(func(v *ViewModel) { v.IgnoreWhitespace = !v.IgnoreWhitespace }) },
	}
	tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1440, 840)
	panel, ok := tester.AccessByRole(ui.RoleDialog, "Settings")
	if !ok || panel.Bounds != (ui.Rect{X: 230, Y: 70, W: 980, H: 700}) {
		t.Fatalf("1440×840 Settings = %+v", panel.Bounds)
	}
	filter := func(query string) {
		v6Click(t, tester, "Filter settings")
		tester.Key(ui.Cmd, ui.KeyA)
		tester.Type(query)
	}
	filter("whitespace")
	if state.Peek().SettingsTab != SettingsWorkflowDiff || tester.HasExactText("Default Editor") {
		t.Fatal("search did not switch and filter to Workflow & Diff")
	}
	option, ok := tester.AccessByRole(ui.RoleButton, "Ignore Whitespace")
	if !ok {
		t.Fatal("Ignore Whitespace toggle missing")
	}
	tester.ClickAt(option.Bounds.Center())
	option, _ = tester.AccessByRole(ui.RoleButton, "Ignore Whitespace")
	if toggles != 1 || !option.Selected {
		t.Fatal("Ignore Whitespace toggle did not apply immediately")
	}
	filter("protected refs")
	if state.Peek().SettingsTab != SettingsHealth || !tester.HasExactText("refs/heads/*") {
		t.Fatal("protected ref search did not select Health & Scanning")
	}
	filter("Fetch Concurrency")
	if state.Peek().SettingsTab != SettingsHealth {
		t.Fatal("fetch concurrency did not select Health & Scanning")
	}
	v6Click(t, tester, "Fetch Concurrency")
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("3")
	if _, ok := tester.AccessNamed("Save Changes"); !ok {
		t.Fatal("fetch concurrency should use Save Changes")
	}
	tester.Key(ui.Cmd, ui.KeyS)
	if selectedTab != SettingsHealth || !slices.Equal(counts, []bool{false}) || state.Peek().Config.FetchConcurrency != 3 {
		t.Fatalf("Cmd+S saved tab %d with rescans %v", selectedTab, counts)
	}
	v6Click(t, tester, "Filter settings")
	tester.Key(0, ui.KeyEscape)
	if !state.Peek().SettingsOpen {
		t.Fatal("first Escape closed Settings instead of clearing search")
	}
	v6Click(t, tester, "Hosts & Roots")
	v6Click(t, tester, "Choose Folder…")
	if picks != 1 || !slices.Equal(roots, []string{"/work", "/projects/game"}) || !slices.Equal(counts, []bool{false, true}) || !tester.HasExactText("/projects/game") {
		t.Fatalf("workspace roots immediate save: picks=%d roots=%v rescans=%v", picks, roots, counts)
	}
	tester.Key(0, ui.KeyEscape)
	if state.Peek().SettingsOpen {
		t.Fatal("Escape with an empty filter did not close Settings")
	}
}

func TestOnboardingModalStaysOpenUntilWorkspaceIsChosen(t *testing.T) {
	vm := ViewModel{OnboardingOpen: true}
	state := ui.NewSignal(&vm)
	var completed []string
	tester := ui.NewTester(func() {
		LiveRoot(state, Actions{
			PickWorkspaceFolders: func(picked func([]string)) { picked([]string{"/test/work", "/test/work/."}) },
			CompleteOnboarding: func(roots []string) error {
				completed = roots
				next := *state.Peek()
				next.OnboardingOpen = false
				state.Set(&next)
				return nil
			},
		}, nil)
	}, 960, 600)
	opened := func() bool { _, ok := tester.AccessByRole(ui.RoleDialog, "Choose Workspace"); return ok }
	if button, ok := tester.AccessByRole(ui.RoleButton, "Start Scanning"); !opened() || !ok || !button.Disabled {
		t.Fatalf("initial onboarding action = %+v, present=%v", button, ok)
	}
	tester.ClickAt(ui.Point{X: 4, Y: 4})
	tester.Key(0, ui.KeyEscape)
	if !opened() {
		t.Fatal("onboarding dismissed before selecting a folder")
	}
	v6Click(t, tester, "Choose Folder…")
	if !tester.HasExactText("/test/work") {
		t.Fatal("native picker result did not populate the root card")
	}
	v6Click(t, tester, "Add workspace root")
	tester.Type("/test/another")
	tester.Key(0, ui.KeyEnter)
	v6Click(t, tester, "Start Scanning")
	if opened() || !slices.Equal(completed, []string{"/test/work", "/test/another"}) {
		t.Fatalf("onboarding remained open or submitted %v", completed)
	}
}

func TestOnboardingModalSupportsRemoteOnlySetup(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = nil
	vm := ViewModel{OnboardingOpen: true, Config: cfg}
	state := ui.NewSignal(&vm)
	var (
		openedAddMode AddComputerMode
		addCalled     bool
		completed     []string
	)
	tester := ui.NewTester(func() {
		LiveRoot(state, Actions{
			OpenAddComputer: func(mode AddComputerMode) {
				addCalled = true
				openedAddMode = mode
				next := *state.Peek()
				nextCfg := next.Config.Clone()
				nextCfg.Hosts = append(nextCfg.Hosts, config.HostConfig{
					ID:        "remote-mac",
					Name:      "Studio Mac",
					Kind:      config.HostKindPeer,
					Enabled:   true,
					Address:   "100.64.0.2:29418",
				})
				next.Config = &nextCfg
				state.Set(&next)
			},
			CompleteOnboarding: func(roots []string) error {
				completed = roots
				next := *state.Peek()
				next.OnboardingOpen = false
				state.Set(&next)
				return nil
			},
		}, nil)
	}, 960, 600)

	v6Click(t, tester, "Remote Computer")
	v6Click(t, tester, "Pair Peer Computer…")
	if !addCalled || openedAddMode != AddComputerPeer {
		t.Fatalf("OpenAddComputer = called:%v mode:%v, want peer", addCalled, openedAddMode)
	}
	if !tester.HasExactText("Studio Mac") {
		t.Fatal("paired host did not appear in onboarding remote card")
	}
	if !tester.HasExactText("Remote Computer (1)") {
		t.Fatal("remote count did not update in onboarding segmented control")
	}
	if button, ok := tester.AccessByRole(ui.RoleButton, "Save & Connect"); !ok || button.Disabled {
		t.Fatalf("Save & Connect should be enabled with remote host: %+v ok=%v", button, ok)
	}
	v6Click(t, tester, "Save & Connect")
	if _, stillOpen := tester.AccessByRole(ui.RoleDialog, "Choose Workspace"); stillOpen {
		t.Fatal("onboarding did not dismiss after remote-only completion")
	}
	if len(completed) != 0 {
		t.Fatalf("remote-only onboarding submitted unexpected local roots: %v", completed)
	}
}

func TestTableDiffFormatAndKeyPopovers(t *testing.T) {
	format := ""
	var keys []string
	alignByRow := false
	changes := ui.NewSignal(0)
	tester := ui.NewTester(func() {
		ui.DynamicOn(changes.Get, func(_ int) {
			sheet := model.TableSheetDiff{HeaderMode: "vertical", KeyColumn: "id",
				Columns: []model.TableColumn{{Name: "region"}, {Name: "item"}}, Rows: []model.TableRow{{Key: "1", NewRow: 1}}}
			if alignByRow {
				sheet.KeyColumn = ""
			} else if len(keys) > 0 {
				sheet.KeyColumn = strings.Join(keys, " + ")
			}
			tableSheetView(theme.Dark(), &sheet, ViewModel{TableFormat: format, TableKeys: keys, TableAlignByRow: alignByRow}, Actions{
				SetTableDiffOptions: func(f string, k []string, row bool) {
					format, keys, alignByRow = f, k, row
					changes.Set(changes.Peek() + 1)
				},
			})
		})
	}, 740, 450)
	choose := func(pill, item string) {
		t.Helper()
		v6Click(t, tester, pill)
		v6ChooseMenu(t, tester, item)
	}
	choose("Format: Auto", "Headerless")
	choose("Key: id", "region")
	choose("Key: region", "item")
	v6Click(t, tester, "Key: region + item")
	checked := map[string]bool{}
	if sysMenu := tester.SystemMenu(); sysMenu != nil {
		for _, item := range sysMenu.Items {
			checked[item.Label] = item.Checked
		}
	}
	for _, name := range []string{"region", "item"} {
		if !checked[name] {
			t.Fatalf("key menu item %q checked = %v, menu = %v", name, checked[name], tester.Menu())
		}
	}
	v6ChooseMenu(t, tester, "Row # (Position)")
	if format != "headerless" || len(keys) != 0 || !alignByRow {
		t.Fatalf("table options = %q,%v,%v", format, keys, alignByRow)
	}
	choose("Key: Row #", "Auto")
	if alignByRow {
		t.Fatal("Auto left positional matching enabled")
	}
}

func TestImageDecodeSurvivesSelectionChange(t *testing.T) {
	a := &model.ImageSide{Format: "svg", Data: []byte("<svg viewBox='0 0 12 12' xmlns='http://www.w3.org/2000/svg'><rect width='12' height='12'/></svg>")}
	first := sampleViewModel()
	first.CurrentDiff = &model.FileDiff{Kind: model.DiffKindImage, Path: "old.svg", Image: &model.ImageDiff{Old: a, New: a}}
	first.DiffRevision = 10
	state := ui.NewSignal(&first)
	tester := ui.NewTester(func() { liveDiffView(state.Get, theme.Light, Actions{}) }, 740, 450)
	next := first
	next.DiffRevision++
	next.CurrentDiff = &model.FileDiff{Kind: model.DiffKindImage, Path: "next.svg", Image: &model.ImageDiff{New: a}}
	state.Set(&next)
	awaitRendered(t, tester, "After image")
	if _, ok := tester.Find("Before image"); ok || !tester.HasExactText("No image") {
		t.Fatal("decoded image from the previous diff leaked into the new selection")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if decoded, err := decodeImageDiff(ctx, next.CurrentDiff.Image); err != context.Canceled || decoded != nil {
		t.Fatalf("cancelled image decode = %+v, %v", decoded, err)
	}
}

func TestEnhancedDiffRepaintsCurrentRowsWithoutResettingScroll(t *testing.T) {
	vm := sampleViewModel()
	vm.DiffRevision, vm.DiffEnhancing = 2, true
	pad := make([]model.DiffLine, 120)
	for i := range pad {
		pad[i] = model.DiffLine{Kind: model.DiffContext, NewLine: i + 1, Text: "first hunk line"}
	}
	vm.CurrentDiff = &model.FileDiff{Path: "large.go", Hunks: []model.DiffHunk{
		{Header: "@@ -1 +1 @@", Lines: pad},
		{Header: "@@ -160 +160 @@", Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 160, Text: "last line"}}},
	}}
	state := ui.NewSignal(&vm)
	tester := ui.NewTester(func() { liveDiffView(state.Get, theme.Dark, Actions{}) }, 740, 450)
	v6Click(t, tester, "Next Change")
	if !tester.HasExactText("2/2") || !tester.HasText("last line") {
		t.Fatal("preview did not scroll to last hunk")
	}
	next, rendered := vm, *vm.CurrentDiff
	rendered.Hunks = slices.Clone(rendered.Hunks)
	rendered.Hunks[1].Lines = slices.Clone(rendered.Hunks[1].Lines)
	rendered.Hunks[1].Lines[0].Tokens = []model.HighlightToken{{Text: "last line enhanced", Type: "keyword"}}
	next.DiffEnhancing, next.CurrentDiff = false, &rendered
	state.Set(&next)
	tester.Frame()
	if !tester.HasExactText("2/2") || !tester.HasText("last line enhanced") {
		t.Fatal("enhancement reset the active hunk or did not repaint its tokens")
	}
}
