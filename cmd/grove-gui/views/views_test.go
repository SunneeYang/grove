package views

import (
	"bytes"
	"cmp"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
	"grove/internal/core/history"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func v6Click(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	if err := tester.Click(label); err != nil {
		t.Fatal(err)
	}
}

func v6RightClick(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	if err := tester.RightClick(label); err != nil {
		t.Fatal(err)
	}
}

func v6ChooseMenu(t *testing.T, tester *ui.Tester, path ...string) {
	t.Helper()
	if err := tester.ChooseMenuItem(path...); err != nil {
		t.Fatalf("choose %v: %v (menu=%v)", path, err, tester.Menu())
	}
}

func v6Sheet(t *testing.T, vm ViewModel, d ActionDialog) (*ui.Tester, *ActionInput) {
	t.Helper()
	input := new(ActionInput)
	d.ID = 1
	vm.ActionDialog = &d
	return ui.NewTester(func() {
		Root(vm, Actions{SubmitActionDialog: func(_ uint64, in ActionInput) { *input = in }})
	}, 960, 600), input
}

func TestV6TagMenusAndSheets(t *testing.T) {
	vm := sampleViewModel()
	vm.UIFontSize, vm.MonoFontSize = 18, 10
	tag := model.TagInfo{Name: "v6.0"}
	vm.Tags = []model.TagInfo{tag}
	var dialog ActionDialog
	var pushed, checkedOut string
	var allPushed bool
	tester := ui.NewTester(func() {
		Root(vm, Actions{
			OpenActionDialog: func(d ActionDialog) { dialog = d },
			ActivateTag:      func(tag model.TagInfo) { checkedOut = tag.Name },
			PushTag:          func(tag string) { pushed = tag },
			PushAllTags:      func() { allPushed = true },
		})
	}, 960, 600)
	want := []string{"Checkout 'v6.0' (Detached HEAD)…", "New Branch from 'v6.0'…", "-", "Push 'v6.0' to origin",
		"Delete 'v6.0'…", "-", "Copy Tag Name"}
	for _, item := range []string{want[0], want[1], want[3], want[4], want[6]} {
		v6RightClick(t, tester, "Tag v6.0")
		if got := tester.Menu(); !slices.Equal(got, want) {
			t.Fatalf("tag menu = %q", got)
		}
		if err := tester.ChooseMenuItem(item); err != nil {
			t.Fatal(err)
		}
		switch item {
		case want[0]:
			if checkedOut != tag.Name {
				t.Fatalf("checkout targeted %q", checkedOut)
			}
		case want[1]:
			if dialog.Kind != ActionNewBranch || dialog.Base != "refs/tags/v6.0" {
				t.Fatalf("new branch dialog = %+v", dialog)
			}
		case want[3]:
			if pushed != tag.Name {
				t.Fatalf("push targeted %q", pushed)
			}
		case want[4]:
			if dialog.Kind != ActionDeleteTag || dialog.Tag != tag {
				t.Fatalf("delete tag dialog = %+v", dialog)
			}
		case want[6]:
			if tester.Clipboard() != tag.Name {
				t.Fatalf("clipboard = %q", tester.Clipboard())
			}
		}
	}
	v6RightClick(t, tester, "Collapse Tags")
	if err := tester.ChooseMenuItem("Push All Tags to origin"); err != nil || !allPushed {
		t.Fatalf("push all tags = %v, %v", allPushed, err)
	}
	v6RightClick(t, tester, "Collapse Tags")
	if err := tester.ChooseMenuItem("Create Tag on HEAD…"); err != nil || dialog.Kind != ActionCreateTag || dialog.Base != "HEAD" {
		t.Fatalf("create tag on HEAD = %+v, %v", dialog, err)
	}
	if err := tester.Hover("Collapse Tags"); err != nil {
		t.Fatal(err)
	}
	if tester.HasExactText("Create tag on HEAD…") {
		t.Fatal("Tags still shows a create button on hover")
	}

	create, input := v6Sheet(t, vm, ActionDialog{Kind: ActionCreateTag, Base: "HEAD"})
	if !create.HasExactText("Lightweight") || !create.HasExactText("at HEAD") {
		t.Fatal("new tag should default to lightweight at HEAD")
	}
	v6Click(t, create, "Tag name")
	create.Type("v6.1")
	v6Click(t, create, "Annotation message")
	create.Type("Release notes")
	if !create.HasExactText("Annotated (-a)") {
		t.Fatal("annotation did not update the tag mode")
	}
	v6Click(t, create, "Push tag to origin")
	v6Click(t, create, "Create & Push")
	if input.Text != "v6.1" || input.SecondaryText != "Release notes" || !input.Option {
		t.Fatalf("tag draft = %+v", input)
	}
	remove, input := v6Sheet(t, vm, ActionDialog{Kind: ActionDeleteTag, Tag: tag})
	if remove.HasText("affects collaborators") {
		t.Fatal("remote tag deletion is enabled by default")
	}
	v6Click(t, remove, "Also delete from origin")
	if !remove.HasText("affects collaborators") {
		t.Fatal("remote tag deletion warning is missing")
	}
	v6Click(t, remove, "Delete Tag")
	if !input.Option {
		t.Fatal("remote tag deletion selection was lost")
	}
}

func TestExplorerSectionCountAlignment(t *testing.T) {
	rows := []explorerEntry{
		{id: "branches", label: "Branches", count: 7},
		{id: "remote:origin", label: "origin", count: 12, depth: 1},
		{id: "tags", label: "Tags", count: 123},
		{id: "stashes", label: "Stashes", count: 0},
	}
	vm := &ViewModel{}
	p := theme.Light()
	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(245)).Children(func() {
			for _, row := range rows {
				explorerSection(p, row, func() *ViewModel { return vm }, Actions{}, func() {})
			}
		})
	}, 400, 400)
	for _, hovered := range []bool{false, true} {
		if hovered {
			if err := tester.Hover("Expand Tags"); err != nil {
				t.Fatal(err)
			}
		}
		for _, row := range rows {
			section, sectionOK := tester.Find("Expand " + row.label)
			count, countOK := tester.Find(fmt.Sprint(row.count))
			if !sectionOK || !countOK || section.H != p.ExplorerRowHeight || count.Y < section.Y ||
				math.Abs(float64(count.X+count.W-(245-4-8))) > 0.01 {
				t.Errorf("%s section = %+v, count = %+v (hovered=%v)", row.label, section, count, hovered)
			}
		}
	}
}

func TestV6NavigatorAndGitFlowSheets(t *testing.T) {
	vm := sampleViewModel()
	vm.Changes = nil
	vm.SelectedWorktree.IsDirty = false
	vm.SelectedWorktree.Branch = "release/1.2.0"
	vm.Branches = []model.BranchInfo{
		{Name: "main", FullRef: "refs/heads/main"},
		{Name: "release/1.2.0", FullRef: "refs/heads/release/1.2.0", IsCurrent: true},
	}
	vm.GitFlow = model.GitFlowConfig{Initialized: true, ProductionBranch: "main", DevelopBranch: "develop",
		FeaturePrefix: "feature/", ReleasePrefix: "release/", HotfixPrefix: "hotfix/", TagPrefix: "v"}
	vm.LFSStatus = model.LFSStatus{Installed: true, Enabled: true, PointerCount: 12}
	for _, scale := range [][2]int{{10, 20}, {18, 10}} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			vm := vm
			vm.UIFontSize, vm.MonoFontSize = scale[0], scale[1]
			splits := NewSplitState()
			splits.RepoNavWidth.Set(theme.RepoNavMinWidth)
			var dialog ActionDialog
			var lfsOpened bool
			tester := ui.NewTester(func() {
				Root(vm, Actions{OpenActionDialog: func(d ActionDialog) { dialog = d }, OpenLFSModal: func() { lfsOpened = true }}, splits)
			}, 960, 600)
			p := theme.ForAppearanceAndScale(vm.DarkMode, scale[0], scale[1])
			wantPillH := max(22, p.SearchHeight-2)
			flow, flowOK := tester.AccessNamed("Flow ▾")
			lfs, lfsOK := tester.AccessNamed("LFS")
			local, localOK := tester.Find("Local Changes")
			if !flowOK || !lfsOK || !localOK || flow.Bounds.H != wantPillH || lfs.Bounds.H != wantPillH ||
				flow.Bounds.Y != lfs.Bounds.Y || flow.Bounds.Y+flow.Bounds.H > local.Y ||
				flow.Bounds.X+flow.Bounds.W > local.X+local.W+8 || lfs.Bounds.X+lfs.Bounds.W > flow.Bounds.X {
				t.Fatalf("repo header at %v: LFS=%+v Flow=%+v wantH=%.1f local changes=%+v", scale, lfs.Bounds, flow.Bounds, wantPillH, local)
			}
			navLeft := min(splits.WorkspaceWidth.Get()+1, 960-theme.MainStageMinWidth-theme.RepoNavMinWidth)
			if clearance := lfs.Bounds.X - navLeft - 8 - 4; clearance < 44 {
				t.Errorf("title clearance = %.1f px, want at least 44", clearance)
			}
			v6Click(t, tester, "LFS")
			if !lfsOpened {
				t.Fatal("LFS pill did not open the sheet")
			}
			v6Click(t, tester, "Flow ▾")
			for _, label := range []string{"Start Feature…", "Start Release…", "Start Hotfix…", "Finish Release '1.2.0'…", "Configure Git Flow…"} {
				if !slices.Contains(tester.Menu(), label) {
					t.Errorf("Flow menu missing %q (menu=%v)", label, tester.Menu())
				}
			}
			v6ChooseMenu(t, tester, "Start Hotfix…")
			if dialog.Kind != ActionGitFlowStart || dialog.FlowKind != model.FlowHotfix {
				t.Fatalf("Flow start dialog = %+v", dialog)
			}
			v6RightClick(t, tester, "Branch release/1.2.0")
			if err := tester.ChooseMenuItem("Finish Release '1.2.0'…"); err != nil || dialog.Kind != ActionGitFlowFinish ||
				dialog.FlowName != "1.2.0" || dialog.Target.Name != "release/1.2.0" {
				t.Fatalf("branch Finish dialog = %+v, %v", dialog, err)
			}
		})
	}
	vm.UIFontSize, vm.MonoFontSize = 18, 10
	uninitialized := vm
	uninitialized.GitFlow = model.GitFlowConfig{}
	uninitialized.LFSStatus = model.LFSStatus{Installed: true}
	var lfsOpened bool
	quiet := ui.NewTester(func() { Root(uninitialized, Actions{OpenLFSModal: func() { lfsOpened = true }}) }, 960, 600)
	if _, ok := quiet.AccessNamed("LFS"); ok {
		t.Fatal("a non-LFS repository has an LFS header pill")
	}
	v6Click(t, quiet, "Flow ▾")
	if !slices.Contains(quiet.Menu(), "Initialize Git Flow…") {
		t.Fatalf("uninitialized Flow menu is missing the init action (menu=%v)", quiet.Menu())
	}
	v6ChooseMenu(t, quiet, "Git LFS…")
	if !lfsOpened {
		t.Fatal("non-LFS menu did not open the sheet")
	}
	init, input := v6Sheet(t, uninitialized, ActionDialog{Kind: ActionGitFlowInit})
	for _, label := range []string{"Production branch", "Development branch", "Feature prefix", "Release prefix", "Hotfix prefix", "Version tag prefix"} {
		if !init.HasExactText(label) {
			t.Errorf("init sheet missing %q", label)
		}
	}
	v6Click(t, init, "Initialize Git Flow")
	if input.FlowConfig.ProductionBranch != "main" || input.FlowConfig.DevelopBranch != "develop" || input.FlowConfig.TagPrefix != "v" {
		t.Fatalf("init defaults = %+v", input.FlowConfig)
	}
	start, input := v6Sheet(t, vm, ActionDialog{Kind: ActionGitFlowStart, FlowKind: model.FlowHotfix})
	v6Click(t, start, "Hotfix name")
	start.Type("1.2.1")
	if !start.HasExactText("hotfix/1.2.1") || !start.HasExactText("from main") {
		t.Fatal("hotfix preview did not resolve prefix and production base")
	}
	v6Click(t, start, "Start Hotfix")
	if input.Text != "1.2.1" {
		t.Fatalf("hotfix draft = %+v", input)
	}
	finish, input := v6Sheet(t, vm, ActionDialog{Kind: ActionGitFlowFinish, FlowKind: model.FlowRelease, FlowName: "1.2.0", Target: vm.Branches[1]})
	if !finish.HasText("Tag v1.2.0") || !finish.HasText("Delete release/1.2.0") {
		t.Fatal("release merge plan is incomplete")
	}
	v6Click(t, finish, "Create tag")
	if finish.HasText("Tag v1.2.0") || finish.HasText("Tag message (optional)") {
		t.Fatal("tag toggle did not update the release merge plan")
	}
	v6Click(t, finish, "Finish Release")
	if input.CreateTag || !input.Option {
		t.Fatalf("finish options = %+v", input)
	}
}

func TestV6LFSModalAndFileTreeMenu(t *testing.T) {
	vm := sampleViewModel()
	vm.UIFontSize, vm.MonoFontSize = 18, 10
	vm.LFSStatus = model.LFSStatus{Installed: true, Enabled: true, PointerCount: 1, TrackedPatterns: []string{"*.bin", "*.png"}}
	vm.LFSModalOpen = true
	vm.LFSFiles = []model.LFSFile{
		{Path: "models/editable.bin", SizeBytes: 1400000},
		{Path: "textures/stored.png", SizeBytes: 1800000, Downloaded: true},
	}
	vm.LFSLocks = []model.LFSLock{{ID: "17", Path: "models/editable.bin", Owner: "Art"}}
	var pulled, tracked, untracked, unlocked string
	var fetched, pruned, allPulled, closed bool
	loads, refreshes := 0, 0
	act := Actions{
		LFSPullFile: func(path string) { pulled = path }, LFSTrack: func(pattern string) { tracked = pattern },
		LFSUntrack: func(pattern string) { untracked = pattern }, LFSUnlock: func(path string, _ bool) { unlocked = path },
		LFSPull: func() { allPulled = true }, LFSFetch: func() { fetched = true }, LFSPrune: func() { pruned = true },
		LFSLoadLocks: func() { loads++ }, LFSRefreshLocks: func() { refreshes++ }, CloseLFSModal: func() { closed = true },
	}
	tester := ui.NewTester(func() { Root(vm, act) }, 960, 600)
	for _, label := range []string{"Git LFS — client", "Tracked & Files", "TRACKED PATTERNS", "*.png", "editable.bin", "stored.png", "Pointers only"} {
		if !tester.HasText(label) {
			t.Errorf("LFS sheet missing %q", label)
		}
	}
	for _, label := range []string{"Pointer only — not downloaded", "Downloaded locally"} {
		if _, ok := tester.AccessNamed(label); !ok {
			t.Errorf("LFS status missing accessible label %q", label)
		}
	}
	if loads != 0 {
		t.Fatal("opening the LFS sheet automatically loaded locks")
	}
	for _, label := range []string{"LFS Pull", "Fetch", "Prune", "Pull models/editable.bin", "Untrack *.png"} {
		v6Click(t, tester, label)
	}
	v6Click(t, tester, "LFS track pattern")
	tester.Type("*.psd")
	v6Click(t, tester, "Track")
	if !allPulled || !fetched || !pruned || pulled != "models/editable.bin" || tracked != "*.psd" || untracked != "*.png" {
		t.Fatalf("LFS file actions: pull=%q track=%q untrack=%q all=%v fetch=%v prune=%v", pulled, tracked, untracked, allPulled, fetched, pruned)
	}
	v6Click(t, tester, "Pointers only")
	if tester.HasExactText("stored.png") || !tester.HasExactText("editable.bin") {
		t.Fatal("pointer filter did not hide downloaded files")
	}
	v6Click(t, tester, "Locks")
	if loads != 1 || !tester.HasExactText("Art") || !tester.HasExactText("#17") {
		t.Fatalf("lazy locks view loaded %d time(s)", loads)
	}
	v6Click(t, tester, "Refresh Locks")
	v6Click(t, tester, "Unlock models/editable.bin")
	if refreshes != 1 || unlocked != "models/editable.bin" {
		t.Fatalf("locks actions: refreshed=%d unlocked=%q", refreshes, unlocked)
	}
	v6Click(t, tester, "Close Git LFS")
	if !closed {
		t.Fatal("LFS close action did not fire")
	}

	vm.LFSModalOpen = false
	vm.Changes = []model.FileChange{{Path: "asset.png", Status: "M"}, {Path: "asset.psd", Status: "M"}}
	var locked string
	act.LFSLock = func(path string) { locked = path }
	fileTree := ui.NewTester(func() { Root(vm, act) }, 960, 600)
	v6RightClick(t, fileTree, "asset.png")
	if items := fileTree.Menu(); !slices.Contains(items, "Git LFS") || slices.Index(items, "Git LFS") != slices.Index(items, "File History")+1 {
		t.Fatalf("file tree LFS submenu position: %v", items)
	}
	if err := fileTree.ChooseMenuItem("Git LFS", "Pull LFS File"); err != nil || pulled != "asset.png" {
		t.Fatalf("file tree Pull used %q, %v", pulled, err)
	}
	for _, item := range []string{"Track Pattern (*.psd)", "Lock File", "Unlock File"} {
		v6RightClick(t, fileTree, "asset.psd")
		if err := fileTree.ChooseMenuItem("Git LFS", item); err != nil {
			t.Fatal(err)
		}
	}
	if tracked != "*.psd" || locked != "asset.psd" || unlocked != "asset.psd" {
		t.Fatalf("file submenu routed track=%q lock=%q unlock=%q", tracked, locked, unlocked)
	}
}

func TestV6LFSModalBoundsFollowLiveFontScale(t *testing.T) {
	vm := sampleViewModel()
	vm.UIFontSize, vm.MonoFontSize, vm.DarkMode = 10, 20, false
	vm.LFSModalOpen = true
	vm.LFSStatus = model.LFSStatus{Installed: true, Enabled: true, PointerCount: 1, TrackedPatterns: []string{"*.bin"}}
	vm.LFSFiles = []model.LFSFile{{Path: "models/editable.bin", SizeBytes: 14889779}}
	snapshot := ui.NewSignal(&vm)
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{LFSPullFile: func(string) {}, LFSUntrack: func(string) {}}, nil)
	}, 960, 600)
	bounds := func(label string) ui.Rect {
		t.Helper()
		r, ok := tester.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > 960 || r.Y+r.H > 600 {
			t.Fatalf("%q has invalid bounds at %d/%d: %+v", label, snapshot.Peek().UIFontSize, snapshot.Peek().MonoFontSize, r)
		}
		return r
	}
	inside := func(outer, inner ui.Rect) bool {
		return inner.X >= outer.X && inner.Y >= outer.Y && inner.X+inner.W <= outer.X+outer.W && inner.Y+inner.H <= outer.Y+outer.H
	}
	assertLayout := func() {
		t.Helper()
		current := snapshot.Peek()
		p := theme.ForAppearanceAndScale(current.DarkMode, current.UIFontSize, current.MonoFontSize)
		size, pull := bounds("14.2 MB"), bounds("Pull models/editable.bin")
		wantWidth := max(66, float32(math.Ceil(float64(p.FontCaption*5.2))))
		if size.W < wantWidth || size.H > p.FontCaption+6 || size.Y < pull.Y || size.Y+size.H > pull.Y+pull.H {
			t.Errorf("size wraps or overflows the file row at %d/%d: size=%+v Pull=%+v", p.UISize, p.MonoSize, size, pull)
		}
		if pull.H != max(18, p.FileRowHeight-6) || !inside(pull, bounds("Pull")) {
			t.Errorf("Pull text does not fit its pill at %d/%d: %+v", p.UISize, p.MonoSize, pull)
		}
		wantSlot := max(44, float32(math.Ceil(float64(p.FontCaption*3.4))))
		if slot := pull.X + pull.W - (size.X + size.W) - 8; slot != wantSlot {
			t.Errorf("Pull slot at %d/%d is %.1f px, want %.1f px", p.UISize, p.MonoSize, slot, wantSlot)
		}
		untrack := bounds("Untrack *.bin")
		side := max(16, p.FontCaption+4)
		if untrack.W != side || untrack.H != side || tester.HasExactText("✕") {
			t.Errorf("untrack icon button does not fit its square at %d/%d: %+v", p.UISize, p.MonoSize, untrack)
		}
		search, pattern := bounds("Filter LFS files"), bounds("LFS track pattern")
		if search.H != p.SearchHeight || pattern.H != p.SearchHeight {
			t.Errorf("input heights at %d/%d: search=%.1f pattern=%.1f, want %.1f", p.UISize, p.MonoSize, search.H, pattern.H, p.SearchHeight)
		}
		for label, r := range map[string]ui.Rect{"LFS search": search, "LFS pattern": pattern} {
			assertPaintColor(t, tester, int(r.X+r.W)-32, int(r.Center().Y), p.BgInput, label)
		}
		if caret, ok := tester.TextCaret(); !ok || !inside(search, caret) || caret.H < p.FontCaption ||
			caret.X-search.X < 24 || caret.X-search.X >= 28 {
			t.Errorf("search text starts outside its padded line at %d/%d: search=%+v caret=%+v", p.UISize, p.MonoSize, search, caret)
		}
	}
	v6Click(t, tester, "Filter LFS files")
	assertLayout()
	oldTitle := bounds("TRACKED PATTERNS")
	updated := vm
	updated.UIFontSize, updated.MonoFontSize, updated.DarkMode = 18, 10, true
	snapshot.Set(&updated)
	tester.Frame()
	if !tester.Focused("Filter LFS files") || bounds("TRACKED PATTERNS").H <= oldTitle.H {
		t.Fatal("live appearance change lost search focus or left the tracked-patterns title at the old size")
	}
	assertLayout()
}

func TestV6LFSPointerCardAndNarrowCompare(t *testing.T) {
	vm := sampleViewModel()
	vm.UIFontSize, vm.MonoFontSize = 18, 10
	vm.LFSStatus = model.LFSStatus{Installed: true, Enabled: true}
	vm.LFSDiffLocalPresence = LFSLocalPointer
	vm.CurrentDiff = &model.FileDiff{Path: "texture.png", Status: "M", Hunks: []model.DiffHunk{
		{OldStart: 1, NewStart: 1, Lines: []model.DiffLine{
			{Kind: model.DiffContext, Text: "version https://git-lfs.github.com/spec/v1"},
			{Kind: model.DiffDeletion, Text: "oid sha256:" + strings.Repeat("a", 64)},
			{Kind: model.DiffDeletion, Text: "size 1400000"},
			{Kind: model.DiffAddition, Text: "oid sha256:" + strings.Repeat("b", 64)},
			{Kind: model.DiffAddition, Text: "size 1800000"},
		}},
	}}
	p := theme.ForAppearanceAndScale(vm.DarkMode, vm.UIFontSize, vm.MonoFontSize)
	var pulled string
	var managed bool
	vm.DiffRevision = 1
	snapshot := ui.NewSignal(&vm)
	tester := ui.NewTester(func() {
		liveDiffView(snapshot.Get, func() theme.Palette { return p },
			Actions{LFSPullFile: func(path string) { pulled = path }, OpenLFSModal: func() { managed = true }})
	}, 520, 330)
	for _, label := range []string{"Git LFS Pointer", FormatBytes(1400000), FormatBytes(1800000), "sha256:bbbbbbbbbbbb…", "Local file is still an LFS pointer"} {
		if !tester.HasText(label) {
			t.Errorf("pointer card missing %q", label)
		}
	}
	v6Click(t, tester, "Pull LFS File")
	v6Click(t, tester, "Manage LFS…")
	v6Click(t, tester, "Copy LFS OID")
	if pulled != "texture.png" || !managed || tester.Clipboard() != "sha256:"+strings.Repeat("b", 64) {
		t.Fatalf("pointer card pull=%q manage=%v clipboard=%q", pulled, managed, tester.Clipboard())
	}
	v6Click(t, tester, "Show Raw Pointer")
	if !tester.HasText("https://git-lfs.github.com/spec/v1") {
		t.Fatal("raw pointer text did not replace the card")
	}
	unrelated := vm
	differentCopy := *vm.CurrentDiff
	unrelated.CurrentDiff = &differentCopy
	unrelated.Branches = []model.BranchInfo{{Name: "new branch"}}
	snapshot.Set(&unrelated)
	tester.Frame()
	if !tester.HasText("https://git-lfs.github.com/spec/v1") || tester.HasExactText("Git LFS Pointer") {
		t.Fatal("unrelated snapshot rebuilt the diff")
	}
	v6Click(t, tester, "Show LFS Pointer Card")
	if !tester.HasExactText("Git LFS Pointer") {
		t.Fatal("structured pointer did not return")
	}

	vm.MiddleTab = TabHistory
	vm.SelectedCommitHash, vm.CompareCommitHash = "aaaaaaa", "bbbbbbb"
	vm.CompareLabelA, vm.CompareLabelB = strings.Repeat("feature/long-name-a-", 12), strings.Repeat("feature/long-name-b-", 12)
	vm.CompareFiles = []model.FileChange{{Path: "texture.png", Additions: 2, Deletions: 2}}
	var cleared bool
	comparison := ui.NewTester(func() { Root(vm, Actions{ClearCompare: func() { cleared = true }}) }, 960, 600)
	if comparison.HasExactText("Comparing") || !comparison.HasExactText("A") || !comparison.HasExactText("B") || comparison.HasExactText("1 files") {
		t.Fatal("narrow Compare header did not prioritize the endpoint labels")
	}
	clear, ok := comparison.AccessByRole(ui.RoleButton, "Clear")
	if !ok || clear.Bounds.W < 44 || clear.Bounds.X+clear.Bounds.W > 960 {
		t.Fatalf("Clear action clipped at 18px: %+v", clear.Bounds)
	}
	if clear.Description != "Exit Compare Mode (Esc)" {
		t.Errorf("Clear tooltip = %q", clear.Description)
	}
	v6Click(t, comparison, "Clear")
	if !cleared {
		t.Fatal("Compare Clear action did not fire")
	}
}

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
		CommitSubject: "feat: virtualized diff viewer",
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
			var selectedTheme string

			act := Actions{
				SetFilter:        func(f FilterMode) { gotFilter = f },
				SelectRepo:       func(p string) { gotRepo = p },
				SetMiddleTab:     func(tab MiddleTab) { gotTab = tab },
				ToggleSideBySide: func() { sideBySideToggled = true },
				StageHunk:        func(h model.DiffHunk, unstage bool) { hunkStaged = !unstage },
				OpenExternal:     func(tool workspace.ExternalTool) { openedTool = tool },
				SetAppearance:    func(mode string) { selectedTheme = mode },
			}

			tester := ui.NewTester(func() {
				Root(vm, act)
			}, 1360, 860)

			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Errorf("unexpected untracked signal reads: %v", untracked)
			}

			for _, want := range []string{
				"PINEAPPLE", "MIWU", "client", "assets",
				"feat/wt-cache", "merged", "prunable",
				"Staged", "Unstaged", "diffview.go",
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

			if err := tester.Click("All Commits"); err != nil {
				t.Fatalf("click All Commits: %v", err)
			}
			if gotTab != TabHistory {
				t.Errorf("got tab %v, want TabHistory", gotTab)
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

			if err := tester.Click("Open In"); err != nil {
				t.Fatalf("open launcher menu: %v", err)
			}
			v6ChooseMenu(t, tester, vm.editorLabel())
			if openedTool != workspace.ToolEditor {
				t.Errorf("got external tool %q, want %q", openedTool, workspace.ToolEditor)
			}

			themeBtn := "Dark"
			if dark {
				themeBtn = "Light"
			}
			if err := tester.Click("Settings"); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click("Appearance"); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click(themeBtn); err != nil {
				t.Fatalf("click theme toggle %q: %v", themeBtn, err)
			}
			if selectedTheme != strings.ToLower(themeBtn) {
				t.Errorf("theme selection = %q, want %s", selectedTheme, themeBtn)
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
	for _, label := range []string{"Stage Hunk", "Tree"} {
		if err := tester.Click(label); err != nil {
			t.Errorf("click %q at minimum size: %v", label, err)
		}
	}
	if err := tester.Click("Sync"); err != nil {
		t.Errorf("click Sync at minimum size: %v", err)
	}
	if err := tester.ChooseMenuItem("Refresh All Repositories"); err != nil {
		t.Errorf("choose Refresh All Repositories at minimum size: %v (menu=%v)", err, tester.Menu())
	}
	if !staged || !toggled || !refreshed {
		t.Errorf("minimum-size actions fired: stage=%v tree=%v refresh=%v", staged, toggled, refreshed)
	}
	var stageAllCount, unstageAllCount int
	for _, node := range tester.AccessAll() {
		if node.Role == ui.RoleButton {
			switch node.Name {
			case "Stage All":
				stageAllCount++
			case "Unstage All":
				unstageAllCount++
			}
		}
	}
	if stageAllCount != 1 || unstageAllCount != 1 {
		t.Errorf("duplicate or missing bulk actions in Changes: Stage All=%d Unstage All=%d, want 1 each", stageAllCount, unstageAllCount)
	}
}

func TestSettingsToolbarFitsWithMacTrafficLights(t *testing.T) {
	for _, tc := range []struct {
		ui, mono int
		dark     bool
	}{{10, 20, false}, {18, 10, true}} {
		t.Run(fmt.Sprintf("%d/%d", tc.ui, tc.mono), func(t *testing.T) {
			vm := sampleViewModel()
			vm.UIFontSize, vm.MonoFontSize, vm.DarkMode = tc.ui, tc.mono, tc.dark
			vm.SelectedRepo.Group = "workspace"
			vm.SelectedRepo.Name = "grove-client"
			vm.SelectedRepo.HealthStatus = model.HealthWarn
			vm.SelectedWorktree.Branch = "release/v2"
			vm.Branches = []model.BranchInfo{{Name: "release/v2", IsCurrent: true, Behind: 12, Ahead: 3}}
			vm.BusyMessage = "Fast-forwarding repository to its upstream branch…"
			var inspected bool
			tester := ui.NewTester(func() {
				Root(vm, Actions{OpenHealthModal: func() { inspected = true }})
			}, 960, 600)
			tester.SetTitleBar(ui.TitleBar{Height: 28, Left: 76})

			p := theme.ForAppearanceAndScale(tc.dark, tc.ui, tc.mono)
			for _, want := range []struct {
				label string
				minW  float32
			}{
				{"Toggle Workspace Tree", 28},
				{"Toggle Repo Navigator", 28},
				{"Fetch", 40}, {"Pull ↓12", 44}, {"Pull options", 14}, {"Push ↑3", 44}, {"Stash", 40},
				{"Repository health warning", 22}, {"Open In", 54}, {"Settings", 48},
			} {
				entry, ok := tester.AccessNamed(want.label)
				r := entry.Bounds
				if !ok || r.X < 76 || r.X+r.W > 960 || r.Y < 0 || r.Y+r.H > p.ToolbarHeight+.01 || r.W+.01 < want.minW || r.H < 20 {
					t.Errorf("%q is clipped or too narrow at 960×600: %+v (toolbarH=%.1f)", want.label, r, p.ToolbarHeight)
				}
			}
			for _, col1Label := range []string{"Sync", "View options"} {
				btn, ok := tester.AccessNamed(col1Label)
				if !ok || btn.Bounds.Y < p.ToolbarHeight || btn.Bounds.Y+btn.Bounds.H > p.ToolbarHeight+p.SubHeaderHeight+.01 || btn.Bounds.W < 24 {
					t.Errorf("workspace %q outside Col 1 header: %+v", col1Label, btn.Bounds)
				}
			}
			health, hasHealth := tester.AccessNamed("Health")
			if tester.HasExactText("Aa ▾") || hasHealth && health.Bounds.Y < p.ToolbarHeight {
				t.Fatal("legacy toolbar controls are still present")
			}
			v6Click(t, tester, "Repository health warning")
			if !inspected {
				t.Fatal("health alert did not inspect the selected repository")
			}
			v6Click(t, tester, "Settings")
			if _, ok := tester.AccessByRole(ui.RoleDialog, "Settings"); !ok {
				t.Fatal("settings gear did not open the sheet")
			}
		})
	}
}

func TestSplitTitlebarLayout(t *testing.T) {
	for _, size := range [][2]float32{{960, 600}, {1440, 840}} {
		for _, dark := range []bool{false, true} {
			for _, font := range []int{12, 15, 18} {
				for _, visible := range [][2]bool{{true, true}, {true, false}, {false, true}, {false, false}} {
					name := fmt.Sprintf("%.0fx%.0f/dark=%t/%dpx/columns=%v", size[0], size[1], dark, font, visible)
					t.Run(name, func(t *testing.T) {
						vm := sampleViewModel()
						vm.UIFontSize, vm.MonoFontSize, vm.DarkMode = font, font, dark
						vm.MiddleTab = TabHistory
						vm.SelectedRepo.Name = strings.Repeat("repository-with-a-long-name", 4)
						vm.SelectedRepo.HealthStatus = model.HealthWarn
						vm.SelectedWorktree.Branch = strings.Repeat("topic/a-long-branch", 4)
						vm.SelectedWorktree.IsMain = false
						vm.Branches = []model.BranchInfo{{Name: vm.SelectedWorktree.Branch, IsCurrent: true, Ahead: 123, Behind: 456}}
						vm.BusyMessage = "Refreshing repository…"
						vm.LFSStatus = model.LFSStatus{Enabled: true, PointerCount: 12}
						snapshot, splits := ui.NewSignal(&vm), NewSplitState()
						splits.Col1Visible.Set(visible[0])
						splits.Col2Visible.Set(visible[1])
						splits.RepoNavWidth.Set(theme.RepoNavMinWidth)
						tester := ui.NewTester(func() { LiveRoot(snapshot, Actions{}, splits) }, float32(size[0]), float32(size[1]))
						tester.SetTitleBar(ui.TitleBar{Height: 28, Left: 76, Bottom: 25})

						p := theme.ForAppearanceAndScale(dark, font, font)
						if !tester.DragRegionAt(ui.Point{X: 96, Y: 3}) {
							t.Error("unified toolbar does not drag the window")
						}
						checkRow := func(minY, maxY, left, right float32, labels ...string) {
							t.Helper()
							for _, label := range labels {
								node, ok := tester.AccessNamed(label)
								r := node.Bounds
								if !ok || r.X < left-.01 || r.X+r.W > right+.01 || r.Y < minY-.01 || r.Y+r.H > maxY+.01 ||
									r.W < 14 || r.H < 20 {
									t.Errorf("%q clipped or overlapping in [%.1f, %.1f]×[%.1f, %.1f]: %+v", label, left, right, minY, maxY, r)
								}
								left = max(left, r.X+r.W)
							}
						}
						var edges []float32
						toggles := map[string]int{workspaceToggleLabel: 0, repoNavToggleLabel: 0}
						for _, node := range tester.AccessAll() {
							if node.Role == ui.RoleSplitter && math.Abs(float64(node.Bounds.Y-p.ToolbarHeight)) <= 1 && math.Abs(float64(node.Bounds.H-(size[1]-p.ToolbarHeight))) <= 1 {
								edges = append(edges, node.Bounds.Center().X)
							}
							if _, ok := toggles[node.Name]; ok && node.Role == ui.RoleButton {
								toggles[node.Name]++
							}
						}
						for label, count := range toggles {
							if count != 1 {
								t.Errorf("%q appears %d times, want exactly one", label, count)
							}
						}
						firstButton, ok := tester.AccessNamed(workspaceToggleLabel)
						if !ok || firstButton.Bounds.X != 86 {
							t.Errorf("leftmost rail toggle did not start after the traffic lights: %+v", firstButton.Bounds)
						}
						checkRow(0, p.ToolbarHeight, 86, size[0],
							workspaceToggleLabel, repoNavToggleLabel,
							"Fetch", "Pull ↓456", "Pull options", "Push ↑123", "Stash",
							"Repository health warning", "Open In", "Settings",
						)
						fetchNode, _ := tester.AccessNamed("Fetch")
						if fetchNode.Bounds.H != p.ToolbarHeight-8 {
							t.Errorf("Fetch button height = %.1f, want %.1f (scaled to %dpx UI font)", fetchNode.Bounds.H, p.ToolbarHeight-8, font)
						}
						subTop, subBot := p.ToolbarHeight, p.ToolbarHeight+p.SubHeaderHeight
						left := float32(0)
						if visible[0] {
							checkRow(subTop, subBot, 0, edges[0], "Sync", "View options")
							left, edges = edges[0], edges[1:]
						}
						if visible[1] {
							checkRow(subTop, subBot, left, edges[0], "LFS", "Flow ▾")
							left = edges[0]
						}
						checkRow(subTop, subBot, left, size[0], "Filter commit history")
						v6Click(t, tester, "Filter commit history")
						if !tester.Focused("Filter commit history") {
							t.Fatal("click did not focus commit search")
						}
						tester.Key(0, ui.KeyEscape)
						if tester.Focused("Filter commit history") {
							t.Fatal("Escape did not blur empty commit search")
						}
						graph, ok := tester.Find("GRAPH")
						if !ok || graph.Y < subBot || graph.Y >= subBot+22 {
							t.Errorf("history table did not sit directly below the subheader: GRAPH=%+v subBot=%.1f", graph, subBot)
						}

						filtered := vm
						filtered.CommitFileFilter, filtered.CompareCommitHash = "theme.go", "comparison"
						filtered.CompareLabelA, filtered.CompareLabelB = "main", "topic"
						snapshot.Set(&filtered)
						tester.Frame()
						if after, _ := tester.Find("GRAPH"); after.Y != graph.Y ||
							!tester.HasExactText("File: theme.go") || !tester.HasExactText("Compare main ↔ topic") {
							t.Errorf("contextual chips shifted history header or were missing: graph moved %.1f px", after.Y-graph.Y)
						}
					})
				}
			}
		}
	}
}

func TestToolbarScalesWithUIFontSize(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.SelectedWorktree.Branch = "feat/topbar-scale"
	vm.SelectedWorktree.IsMain = false
	vm.Branches = []model.BranchInfo{{Name: "feat/topbar-scale", IsCurrent: true, Ahead: 3, Behind: 1}}
	vm.LFSStatus = model.LFSStatus{Enabled: true, PointerCount: 2}
	snapshot := ui.NewSignal(&vm)
	tester := ui.NewTester(func() { LiveRoot(snapshot, Actions{}, NewSplitState()) }, 1440, 840)

	var prevFetchH, prevBranchH, prevFlowH float32
	for _, size := range []int{12, 15, 18} {
		next := vm
		next.UIFontSize, next.MonoFontSize = size, size
		snapshot.Set(&next)
		tester.Frame()

		fetch, ok := tester.AccessNamed("Fetch")
		branch, branchOK := tester.Find("feat/topbar-scale")
		flow, flowOK := tester.AccessNamed("Flow ▾")
		if !ok || !branchOK || !flowOK {
			t.Fatalf("size=%d missing controls: fetch=%v branch=%v flow=%v", size, ok, branchOK, flowOK)
		}
		if fetch.Bounds.H <= prevFetchH || branch.H <= prevBranchH || flow.Bounds.H <= prevFlowH {
			t.Errorf("size=%d did not grow monotonically: fetchH=%.1f(prev %.1f) branchH=%.1f(prev %.1f) flowH=%.1f(prev %.1f)",
				size, fetch.Bounds.H, prevFetchH, branch.H, prevBranchH, flow.Bounds.H, prevFlowH)
		}
		prevFetchH, prevBranchH, prevFlowH = fetch.Bounds.H, branch.H, flow.Bounds.H
	}
}

func TestToolbarHealthAlertOnlyForWarningOrError(t *testing.T) {
	vm := sampleViewModel()
	vm.WarnRepos = 2
	signal := ui.NewSignal(&vm)
	splits := NewSplitState()
	filter, inspected := FilterAll, 0
	tester := ui.NewTester(func() {
		LiveRoot(signal, Actions{
			SetFilter: func(value FilterMode) { filter = value }, OpenHealthModal: func() { inspected++ },
		}, splits)
	}, 960, 600)
	for _, tc := range []struct {
		status model.HealthStatus
		label  string
	}{
		{model.HealthWarn, "Repository health warning"},
		{model.HealthError, "Repository health error"},
		{model.HealthOK, ""},
		{"", ""},
	} {
		next, repo := vm, *vm.SelectedRepo
		repo.HealthStatus = tc.status
		next.SelectedRepo = &repo
		signal.Set(&next)
		tester.Frame()
		for _, label := range []string{"Repository health warning", "Repository health error", "2 repositories with health warnings"} {
			if _, present := tester.AccessNamed(label); present != (label == tc.label) {
				t.Errorf("status %v, alert %q present=%v", tc.status, label, present)
			}
		}
		if tc.label != "" {
			v6Click(t, tester, tc.label)
		}
	}
	if inspected != 2 {
		t.Errorf("inspections = %d, want 2", inspected)
	}
	vm.SelectedRepo = nil
	splits.Col1Visible.Set(false)
	next := vm
	signal.Set(&next)
	tester.Frame()
	v6Click(t, tester, "2 repositories with health warnings")
	if !splits.Col1Visible.Peek() || filter != FilterHealth || inspected != 2 {
		t.Fatalf("workspace health shortcut opened=%v filter=%v inspections=%d", splits.Col1Visible.Peek(), filter, inspected)
	}
	healthy := vm
	healthy.WarnRepos = 0
	signal.Set(&healthy)
	tester.Frame()
	if _, present := tester.AccessNamed("2 repositories with health warnings"); present {
		t.Fatal("healthy workspace shows a health alert")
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

func TestHistoryPaginationAndFiles(t *testing.T) {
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
					created = branch == "feat/wt-new" && newBranch && baseRef == "develop"
				},
			})
		}, 1360, 860)

		tester.Type("feat/wt-new")
		if err := tester.Click("Create Worktree"); err != nil {
			t.Fatalf("click Create Worktree: %v", err)
		}
		if !created {
			t.Error("expected CreateWorktree callback with branch=feat/wt-new, default baseRef=develop, and newBranch=true")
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
		vm.DiscardConfirmPaths = []string{"cmd/grove-gui/views/diffview.go"}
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

		vm.DiscardConfirmPaths = nil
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

func TestOperationNotifications(t *testing.T) {
	vm := sampleViewModel()
	vm.Toast = &ToastMessage{ID: 1, Kind: ToastError, Text: "Could not push branch.",
		Detail: "git push origin main\n\nfatal: No such remote.\n" + strings.Repeat("hint: Check your remote configuration.\n", 40)}
	snapshot := ui.NewSignal(&vm)
	var selected string
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{SelectRepo: func(path string) { selected = path }}, nil)
	}, 960, 600)
	wantCopy := vm.Toast.Text + "\n\n" + vm.Toast.Detail
	v6Click(t, tester, "Copy")
	if got := tester.Clipboard(); got != wantCopy {
		t.Fatalf("toast copy = %q", got)
	}
	v6Click(t, tester, "Details")
	assertDialog := func(title string) {
		t.Helper()
		dialog, ok := tester.AccessByRole(ui.RoleDialog, title)
		r := dialog.Bounds
		if !ok || r.W <= 0 || r.H <= 0 || r.X < 24 || r.Y < 24 || r.X+r.W > 936 || r.Y+r.H > 576 {
			t.Fatalf("%s is outside the dialog area: %+v", title, r)
		}
	}
	assertDialog("Error Details")
	if !tester.HasExactText(wantCopy) {
		t.Fatal("error details omit the full Git output")
	}
	tester.SetClipboard("")
	v6Click(t, tester, "Copy")
	if got := tester.Clipboard(); got != wantCopy {
		t.Fatalf("error details copy = %q", got)
	}
	tester.Key(0, ui.KeyEscape)
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Error Details"); ok {
		t.Fatal("Escape did not close the error dialog")
	}

	batch := vm
	batch.Toast = &ToastMessage{ID: 2, Kind: ToastWarn, Text: "Batch pull finished (1 succeeded, 1 failed, 1 skipped).", BatchReport: true}
	batch.LastBatch = &model.BatchResult{Operation: "pull", Failed: 1, Skipped: 1, Succeeded: 1, Items: []model.BatchItemResult{
		{RepoName: "finished", RepoPath: "/finished"},
		{RepoName: "client", RepoPath: "/client", Error: "fatal: Not possible to fast-forward.\nBranches have diverged."},
		{RepoName: "assets", RepoPath: "/assets", Skipped: true, Output: "working tree has uncommitted changes"},
	}}
	snapshot.Set(&batch)
	tester.Frame()
	v6Click(t, tester, "View Report")
	assertDialog("Batch Report")
	if !tester.HasExactText(batch.LastBatch.Items[1].Error) || !tester.HasExactText(batch.LastBatch.Items[2].Output) || tester.HasExactText("finished") {
		t.Fatal("batch report must show the exact failed and skipped reasons")
	}
	v6Click(t, tester, "Open repository client")
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Batch Report"); ok || selected != "/client" {
		t.Fatalf("failed report row did not jump to /client and close the report: %q", selected)
	}
	v6Click(t, tester, "View Report")
	v6Click(t, tester, "Open repository assets")
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Batch Report"); ok || selected != "/assets" {
		t.Fatalf("skipped report row did not jump to /assets and close the report: %q", selected)
	}
}

func TestTitlebarOperationProgress(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.UIFontSize, vm.MonoFontSize = 18, 18
	vm.SelectedWorktree.Branch = strings.Repeat("feature/long-branch-", 6)
	vm.Branches = []model.BranchInfo{{IsCurrent: true, Ahead: 123, Behind: 456}}
	vm.SelectedRepo.HealthStatus = model.HealthWarn
	snapshot := ui.NewSignal(&vm)
	var cancelled bool
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{CancelOperation: func() { cancelled = true }}, nil)
	}, 960, 600)
	p := theme.ForAppearanceAndScale(vm.DarkMode, vm.UIFontSize, vm.MonoFontSize)
	graph, _ := tester.Find("GRAPH")
	assertProgress := func(value float64, label string, cancellable bool) {
		t.Helper()
		progress, ok := tester.AccessByRole(ui.RoleProgress, "Operation progress")
		if !ok || progress.Now != value || progress.Bounds.H != 2 || progress.Bounds.Y+progress.Bounds.H != p.ToolbarHeight ||
			progress.Bounds.X != 0 || progress.Bounds.W != 960 {
			t.Errorf("progress bar = %+v, want value %.2f and full-width 2px at bottom of %.1fpx toolbar", progress, value, p.ToolbarHeight)
		}
		if after, _ := tester.Find("GRAPH"); after.Y != graph.Y {
			t.Errorf("progress shifted history from %.1f to %.1f", graph.Y, after.Y)
		}
		activity, ok := tester.Find(label)
		if !ok || activity.W < 140 || activity.H <= 0 {
			t.Errorf("activity %q is unreadable: %+v", label, activity)
		}
		stop, ok := tester.AccessNamed("Stop")
		stash, _ := tester.AccessNamed("Stash")
		openIn, _ := tester.AccessNamed("Open In")
		if ok != cancellable || ok && (stop.Disabled || stop.Description != "Cancel operation" || stop.Bounds.W < 22 ||
			stop.Bounds.X < stash.Bounds.X+stash.Bounds.W || stop.Bounds.X+stop.Bounds.W > openIn.Bounds.X) {
			t.Errorf("unexpected Cancel operation button: %+v, Stash: %+v, OpenIn: %+v", stop, stash, openIn)
		}
	}
	scan := vm
	scan.Scanning = true
	snapshot.Set(&scan)
	tester.Frame()
	assertProgress(-1, "Scanning…", false)
	batch := vm
	batch.BatchRunning = true
	batch.BatchProgress = &model.BatchProgress{Operation: "fetch", Completed: 12, Total: 25, Item: model.BatchItemResult{RepoName: "vast"}}
	snapshot.Set(&batch)
	tester.Frame()
	assertProgress(12.0/25, "Fetching 12/25 · vast", true)
	v6Click(t, tester, "Filter commit history")
	assertProgress(12.0/25, "Fetching 12/25 · vast", true)
	v6Click(t, tester, "Stop")
	if !cancelled {
		t.Fatal("Stop did not call CancelOperation")
	}
}

func TestCancellableTitlebarAtMinimumSize(t *testing.T) {
	const width, height = 960, 600
	for _, tc := range []struct {
		name, label string
		batch       bool
	}{
		{"batch", "Fetching 12/25 · grove", true},
		{"sync", "Fast-forwarding…", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vm := sampleViewModel()
			vm.MiddleTab = TabHistory
			vm.UIFontSize = 18
			vm.SelectedWorktree.Branch = strings.Repeat("feature/long-branch-", 6)
			vm.Branches = []model.BranchInfo{{IsCurrent: true, Ahead: 123, Behind: 456}}
			vm.BatchRunning, vm.SyncRunning = tc.batch, !tc.batch
			if tc.batch {
				vm.BatchProgress = &model.BatchProgress{Operation: "fetch", Completed: 12, Total: 25, Item: model.BatchItemResult{RepoName: "grove"}}
			} else {
				vm.BusyMessage = tc.label
			}
			splits := NewSplitState()
			splits.Col1Visible.Set(true)
			splits.Col2Visible.Set(true)
			var cancelled bool
			tester := ui.NewTester(func() {
				Root(vm, Actions{CancelOperation: func() { cancelled = true }}, splits)
			}, width, height)
			tester.SetTitleBar(ui.TitleBar{Height: 28, Left: 76, Bottom: 25})
			p := theme.ForAppearanceAndScale(vm.DarkMode, vm.UIFontSize, vm.MonoFontSize)

			left := float32(86)
			for _, want := range []struct {
				label string
				w, h  float32
			}{
				{workspaceToggleLabel, 28, 28}, {repoNavToggleLabel, 28, 28},
				{"Fetch", 48, p.ToolbarHeight - 8}, {"Pull ↓456", 60, p.ToolbarHeight - 8},
				{"Pull options", 14, p.ToolbarHeight - 8}, {"Push ↑123", 60, p.ToolbarHeight - 8},
				{"Stash", 48, p.ToolbarHeight - 8},
			} {
				button, ok := tester.AccessNamed(want.label)
				r := button.Bounds
				if !ok || r.W+.01 < want.w || r.H < want.h || r.X < left-.01 || r.Y < 0 || r.Y+r.H > p.ToolbarHeight+.01 {
					t.Errorf("%q clipped or overlapping: %+v", want.label, r)
				}
				left = r.X + r.W
			}
			activity, ok := tester.AccessByRole(ui.RoleText, tc.label)
			if !ok || activity.Bounds.W < 140 || activity.Bounds.X < left {
				t.Errorf("activity text %q is too narrow or overlaps actions: %+v (left=%.1f)", tc.label, activity.Bounds, left)
			}
			left = activity.Bounds.X + activity.Bounds.W
			for _, want := range []struct {
				label string
				w, h  float32
			}{
				{"Stop", 22, 22},
				{"Open In", 64, p.ToolbarHeight - 8}, {"Settings", 60, p.ToolbarHeight - 8},
			} {
				button, ok := tester.AccessNamed(want.label)
				r := button.Bounds
				if !ok || r.W+.01 < want.w || r.H < want.h || r.X < left-.01 || r.X+r.W > width-12+.01 || r.Y < 0 || r.Y+r.H > p.ToolbarHeight+.01 {
					t.Errorf("%q clipped or overlapping: %+v", want.label, r)
				}
				left = r.X + r.W
			}
			v6Click(t, tester, "Stop")
			if !cancelled {
				t.Fatal("Stop did not call CancelOperation")
			}
		})
	}
}

func TestNewSplitStateFor(t *testing.T) {
	cfg := config.Default().UI
	cfg.WorkspaceWidth, cfg.RepoNavWidth = 375.5, 300
	cfg.ChangesWidth, cfg.CommitFilesWidth, cfg.HistoryTopPct = 350, 410, 68
	cfg.ChangesUnstagedPct = 63
	cfg.ShowWorkspaceTree = false
	splits := NewSplitStateFor(cfg)
	if splits.WorkspaceWidth.Peek() != 375.5 || splits.RepoNavWidth.Peek() != 300 ||
		splits.ChangesWidth.Peek() != 350 || splits.CommitFilesWidth.Peek() != 410 ||
		splits.HistoryTopPct.Peek() != 68 || splits.ChangesUnstagedPct.Peek() != 63 || splits.Col1Visible.Peek() || !splits.Col2Visible.Peek() {
		t.Fatal("split state did not restore the configured layout")
	}
	cfg.WorkspaceWidth, cfg.RepoNavWidth = 999, -1
	cfg.ChangesWidth, cfg.CommitFilesWidth, cfg.HistoryTopPct = -1, 999, 99
	cfg.ChangesUnstagedPct = 1
	splits = NewSplitStateFor(cfg)
	if splits.WorkspaceWidth.Peek() != theme.WorkspaceMaxWidth || splits.RepoNavWidth.Peek() != theme.RepoNavMinWidth ||
		splits.ChangesWidth.Peek() != theme.ChangesMinWidth || splits.CommitFilesWidth.Peek() != theme.HistoryFilesMaxWidth ||
		splits.HistoryTopPct.Peek() != theme.HistoryTopMaxPct || splits.ChangesUnstagedPct.Peek() != theme.ChangesUnstagedMinPct {
		t.Fatal("split state did not clamp the configured layout")
	}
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
	if len(ds) != 4 || ds[0].Now != float64(theme.WorkspaceWidth) || ds[1].Now != float64(theme.RepoNavWidth) || ds[3].Now != float64(theme.ChangesDefaultWidth) {
		t.Fatalf("initial dividers: %+v", ds)
	}
	from := center(ds[1])
	tester.Drag(from, ui.Point{X: from.X + 40, Y: from.Y})
	if got, want := splits.RepoNavWidth.Get(), theme.RepoNavWidth+40; got != want {
		t.Fatalf("repo navigation width = %v; want %v", got, want)
	}
	from = center(ds[0])
	to := ui.Point{X: from.X + 50, Y: from.Y}
	tester.Press(from, 0)
	updated := vm
	updated.BusyMessage = "Refreshing repository…"
	snapshot.Set(&updated)
	tester.Frame()
	tester.MoveTo(to)
	tester.Release(to)
	if got, want := splits.WorkspaceWidth.Get(), theme.WorkspaceWidth+50; got != want {
		t.Fatalf("workspace width after snapshot during drag = %v; want %v", got, want)
	}
	from = center(dividers()[3])
	tester.Drag(from, ui.Point{X: from.X + 30, Y: from.Y})
	if got := splits.ChangesWidth.Get(); got != 290 {
		t.Fatalf("changes width = %v, want 290", got)
	}
	selected := updated
	selected.MiddleTab = TabHistory
	selected.SelectedCommitHash = "1111111aaaa"
	selected.SelectedCommitDetail = &model.CommitItem{Hash: selected.SelectedCommitHash}
	snapshot.Set(&selected)
	tester.Frame()
	ds = dividers()
	historyRoom := func(windowHeight float32) float64 {
		return float64(windowHeight - theme.ToolbarHeight - theme.SubHeaderHeight - 1)
	}
	wantTop := float64(theme.HistoryTopDefaultPct) / 100 * historyRoom(840)
	if len(ds) != 4 || ds[2].Now < wantTop-0.5 || ds[2].Now > wantTop+0.5 || ds[3].Now != 260 {
		t.Fatalf("history dividers: %+v", ds)
	}
	from = center(ds[2])
	tester.Drag(from, ui.Point{X: from.X, Y: from.Y + 100})
	from = center(dividers()[3])
	tester.Drag(from, ui.Point{X: from.X + 35, Y: from.Y})
	wantPct := 100 * (wantTop + 100) / historyRoom(840)
	if pct := float64(splits.HistoryTopPct.Get()); pct < wantPct-0.1 || pct > wantPct+0.1 || splits.CommitFilesWidth.Get() != 295 {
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
	if len(ds) != 4 || ds[2].Now > ds[2].Max || ds[3].Now != min(295, ds[3].Max) {
		t.Fatalf("history panes did not clamp at minimum window size: %+v", ds)
	}
	for _, label := range []string{"GRAPH", "HASH", "Branches", "Sync", "View options", "Filter commit history"} {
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
	if splits.RepoNavWidth.Get() != theme.RepoNavWidth {
		t.Errorf("double-click failed to reset navigator: %.0f", splits.RepoNavWidth.Get())
	}
	reset(dividers()[0])
	reset(dividers()[2])
	reset(dividers()[3])
	if splits.WorkspaceWidth.Get() != theme.WorkspaceWidth || splits.HistoryTopPct.Get() != theme.HistoryTopDefaultPct || splits.CommitFilesWidth.Get() != 260 {
		t.Errorf("double-click failed to reset History splits")
	}
	snapshot.Set(&updated)
	tester.Frame()
	if width := dividers()[3].Now; width != 290 {
		t.Errorf("switching modes lost the working changes width: %.0f", width)
	}
}

func TestLocalChangesSplitAndComposerLayout(t *testing.T) {
	for _, size := range [][2]float32{{960, 600}, {1440, 840}} {
		for _, dark := range []bool{false, true} {
			for _, font := range []int{12, 15, 18} {
				for _, visible := range [][2]bool{{true, true}, {true, false}, {false, true}, {false, false}} {
					t.Run(fmt.Sprintf("%.0fx%.0f/dark=%v/%dpx/columns=%v", size[0], size[1], dark, font, visible), func(t *testing.T) {
						vm := sampleViewModel()
						vm.DarkMode, vm.UIFontSize, vm.MonoFontSize = dark, font, font
						vm.CommitSubject, vm.CommitMessage = "", ""
						splits := NewSplitState()
						splits.Col1Visible.Set(visible[0])
						splits.Col2Visible.Set(visible[1])
						var stagedCount int
						tester := ui.NewTester(func() { Root(vm, Actions{StageHunk: func(model.DiffHunk, bool) { stagedCount++ }}, splits) }, float32(size[0]), float32(size[1]))
						tester.SetTitleBar(ui.TitleBar{Height: 28, Left: 76, Bottom: 25})
						bounds := func(label string) ui.Rect {
							t.Helper()
							r, ok := tester.Find(label)
							if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > size[0]+0.01 || r.Y+r.H > size[1]+0.01 {
								t.Fatalf("%q missing or outside the window: %+v", label, r)
							}
							return r
						}
						filter, unstaged, staged := bounds("Filter files"), bounds("Unstaged"), bounds("Staged")
						unstagedFile, stagedFile := bounds("README.md"), bounds("parser.go")
						diff := bounds("File diff")
						hunk, ok := tester.Find("@@ -10,4 +10,5 @@ func ParseDiff()")
						visLeft, visRight := max(hunk.X, diff.X), min(hunk.X+hunk.W, diff.X+diff.W, size[0])
						if !ok || hunk.W <= 0 || hunk.H <= 0 || visRight <= visLeft || hunk.Y < diff.Y || hunk.Y+hunk.H > diff.Y+diff.H {
							t.Fatalf("hunk header missing or outside diff pane: hunk=%+v diff=%+v", hunk, diff)
						}
						stageBtn := bounds("Stage Hunk")
						if stageBtn.X < diff.X || stageBtn.X+stageBtn.W > diff.X+diff.W || stageBtn.Y < diff.Y || stageBtn.Y+stageBtn.H > diff.Y+diff.H {
							t.Fatalf("Stage Hunk outside diff pane: btn=%+v diff=%+v", stageBtn, diff)
						}
						tester.ClickAt(stageBtn.Center())
						if stagedCount != 1 {
							t.Fatalf("Stage Hunk click count = %d, want 1", stagedCount)
						}
						subject, description := bounds("Commit subject"), bounds("Commit description")
						amend, commit := bounds("Amend"), bounds("Commit")
						if filter.Y+filter.H > unstaged.Y || unstaged.Y+unstaged.H > unstagedFile.Y || unstagedFile.Y+unstagedFile.H > staged.Y || staged.Y+staged.H > stagedFile.Y {
							t.Fatalf("left panes are out of order: filter=%+v unstaged=%+v file=%+v staged=%+v file=%+v", filter, unstaged, unstagedFile, staged, stagedFile)
						}
						if max(unstagedFile.X+unstagedFile.W, stagedFile.X+stagedFile.W) >= min(diff.X, subject.X) ||
							diff.Y+diff.H > subject.Y || subject.Y+subject.H > description.Y || description.Y+description.H > min(amend.Y, commit.Y) || amend.X+amend.W >= commit.X {
							t.Fatalf("right pane layout: diff=%+v subject=%+v description=%+v amend=%+v commit=%+v", diff, subject, description, amend, commit)
						}
						for _, node := range tester.AccessAll() {
							if node.Role == ui.RoleButton && node.Bounds.Y >= subject.Y && (strings.HasPrefix(node.Name, "Push") || strings.HasPrefix(node.Name, "MR")) {
								t.Errorf("commit dock contains %q", node.Name)
							}
						}
					})
				}
			}
		}
	}
}

func TestLocalChangesVerticalDivider(t *testing.T) {
	vm := sampleViewModel()
	snapshot := ui.NewSignal(&vm)
	splits := NewSplitState()
	var saved SplitLayout
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{UpdateLayout: func(layout SplitLayout) { saved = layout }}, splits)
	}, 1440, 840)
	divider := func() ui.AccessInfo {
		t.Helper()
		for _, node := range tester.AccessAll() {
			if node.Role == ui.RoleSplitter && node.Bounds.W > node.Bounds.H {
				return node
			}
		}
		t.Fatal("missing divider between Unstaged and Staged")
		return ui.AccessInfo{}
	}
	start := divider()
	if start.Min != 110 || start.Max+110 <= start.Now || math.Abs(start.Now/(start.Max+110)*100-float64(theme.ChangesUnstagedDefaultPct)) > .1 {
		t.Fatalf("unexpected default divider geometry: %+v", start)
	}
	p := start.Bounds.Center()
	tester.Press(p, 0)
	next := vm
	next.SelectedFilePath = "README.md"
	snapshot.Set(&next)
	tester.Frame()
	target := ui.Point{X: p.X, Y: p.Y + 80}
	tester.MoveTo(target)
	tester.Release(target)
	if got := divider().Now; math.Abs(got-start.Now-80) > 1 || saved.ChangesUnstagedPct != splits.ChangesUnstagedPct.Peek() {
		t.Fatalf("divider after drag = %.1f, saved percentage = %.1f", got, saved.ChangesUnstagedPct)
	}
	p = divider().Bounds.Center()
	tester.Drag(p, ui.Point{X: p.X, Y: p.Y + 400})
	if got := splits.ChangesUnstagedPct.Peek(); got != theme.ChangesUnstagedMaxPct || saved.ChangesUnstagedPct != got {
		t.Fatalf("drag beyond the percentage limit = %.1f, saved %.1f", got, saved.ChangesUnstagedPct)
	}
	p = divider().Bounds.Center()
	tester.ClickAt(p)
	tester.ClickCount(p, 2)
	if got := splits.ChangesUnstagedPct.Peek(); got != theme.ChangesUnstagedDefaultPct || saved.ChangesUnstagedPct != got {
		t.Fatalf("double-click reset = %.1f, saved %.1f", got, saved.ChangesUnstagedPct)
	}
}

func TestLocalChangesSectionActions(t *testing.T) {
	vm := sampleViewModel()
	vm.Changes = []model.FileChange{{Path: "conflicted.txt", Status: "UU"}}
	snapshot := ui.NewSignal(&vm)
	var stages, unstages int
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{StageAll: func() { stages++ }, UnstageAll: func() { unstages++ }}, nil)
	}, 960, 600)
	assertDisabled := func(label string, disabled bool) {
		t.Helper()
		if button, ok := tester.AccessByRole(ui.RoleButton, label); !ok || button.Disabled != disabled {
			t.Fatalf("%s disabled = %v, present = %v, want disabled = %v", label, button.Disabled, ok, disabled)
		}
	}
	assertDisabled("Stage All", true)
	assertDisabled("Unstage All", true)
	if !tester.HasExactText("CONFLICTS") || !tester.HasExactText("conflicted.txt") || !tester.HasExactText("No staged changes") {
		t.Fatal("conflict section or staged empty state missing")
	}
	updated := vm
	updated.Changes = append(sampleViewModel().Changes, vm.Changes...)
	snapshot.Set(&updated)
	tester.Frame()
	assertDisabled("Stage All", false)
	assertDisabled("Unstage All", false)
	filter := "Filter files"
	v6Click(t, tester, filter)
	tester.Type("no matching file")
	if !tester.HasExactText("0/4") || slices.Contains(tester.Texts(), "conflicted.txt") {
		t.Fatal("filter did not apply across both lists")
	}
	noMatches := 0
	for _, label := range tester.Texts() {
		if label == "No matching files" {
			noMatches++
		}
	}
	if noMatches != 2 {
		t.Fatalf("got %d filtered empty states, want 2", noMatches)
	}
	v6Click(t, tester, "Stage All")
	v6Click(t, tester, "Unstage All")
	if stages != 1 || unstages != 1 {
		t.Fatalf("bulk actions did not cover filtered files: stage=%d unstage=%d", stages, unstages)
	}
	blocked := updated
	blocked.BusyMessage = "Committing…"
	snapshot.Set(&blocked)
	tester.Frame()
	assertDisabled("Stage All", true)
	assertDisabled("Unstage All", true)
}

func TestHistorySearchIgnoresStaleSnapshotsAndResyncs(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.CommitSearch = ""
	snapshot := ui.NewSignal(&vm)
	var edits []inputSnapshot
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{SetCommitSearch: func(query string, id ...uint64) {
			edits = append(edits, inputSnapshot{query, id[0]})
		}}, nil)
	}, 960, 600)
	assertSearch := func(want string) {
		t.Helper()
		field, ok := tester.AccessNamed("Filter commit history")
		if !ok || field.Value != want {
			t.Errorf("history search value = %q, want %q", field.Value, want)
		}
	}
	if err := tester.Click("Filter commit history"); err != nil {
		t.Fatal(err)
	}
	const sha = "1453083"
	for i := range len(sha) {
		tester.Type(sha[i : i+1])
		if len(edits) != i+1 || edits[i].text != sha[:i+1] {
			t.Fatalf("edit %d = %v", i, edits)
		}
		stale := vm
		if i > 0 {
			stale.CommitSearch, stale.InputEdits.CommitSearch = edits[i-1].text, edits[i-1].edit
		}
		snapshot.Set(&stale)
		tester.Frame()
		assertSearch(sha[:i+1])
	}

	next := vm
	next.SelectedRepoPath = "/work/miwu/assets"
	next.CommitSearch = "path:README.md"
	next.InputEdits.CommitSearch = edits[len(edits)-1].edit
	snapshot.Set(&next)
	tester.Frame()
	assertSearch("path:README.md")
	if len(edits) != len(sha) {
		t.Errorf("resync emitted a user edit: %v", edits)
	}
}

func TestWorkspaceSidebarGroupDragCollapseAndFetch(t *testing.T) {
	p := theme.Light()
	vm := ViewModel{
		Groups: []GroupSection{
			{Name: "alpha", DirtyCount: 1, Repos: []model.RepoSummary{{Name: "alpha-repo", Path: "/alpha/repo"}}},
			{Name: "beta", Repos: []model.RepoSummary{{Name: "beta-repo", Path: "/beta/repo"}}},
		},
		TotalRepos: 2, DirtyRepos: 1,
	}
	snapshot := ui.NewSignal(&vm)
	var drops [][2]string
	var fetched string
	tester := ui.NewTester(func() {
		workspaceSidebar(snapshot.Get, func() theme.Palette { return p }, Actions{
			ReorderGroup: func(from, to string) {
				drops = append(drops, [2]string{from, to})
			},
			ToggleGroup: func(name string) {
				next := *snapshot.Peek()
				next.CollapsedGroups = map[string]bool{name: !next.CollapsedGroups[name]}
				snapshot.Set(&next)
			},
			BatchFetch: func(name string) { fetched = name },
		}, NewSplitState(), [2]bool{true, true}, func() float32 { return ui.Current().Size().Get().Width })
	}, theme.WorkspaceWidth, 320)
	source, sourceFound := tester.Find("ALPHA")
	target, targetFound := tester.Find("BETA")
	if !sourceFound || !targetFound {
		t.Fatal("missing group headers")
	}
	drag := func(from, to ui.Rect, targetName string, below bool) {
		t.Helper()
		fetch, found := tester.Find("Fetch group " + targetName)
		if !found {
			t.Fatalf("missing Fetch button for %s", targetName)
		}
		destination := ui.Point{X: theme.WorkspaceWidth - 10, Y: to.Center().Y}
		tester.Press(from.Center(), 0)
		tester.MoveTo(destination)
		top := fetch.Center().Y - p.FileRowHeight/2
		edge := top + 1
		if below {
			edge = top + p.FileRowHeight - 1
		}
		assertPaintColor(t, tester, 100, int(edge), p.Accent, "group insertion indicator")
		assertPaintColor(t, tester, 100, int(fetch.Center().Y), p.AccentSubtle.Over(p.BgSidebar), "group drop target")
		tester.Release(destination)
	}
	drag(source, target, "beta", true)
	drag(target, source, "alpha", false)
	if want := [][2]string{{"alpha", "beta"}, {"beta", "alpha"}}; !slices.Equal(drops, want) ||
		snapshot.Peek().CollapsedGroups["alpha"] || snapshot.Peek().CollapsedGroups["beta"] {
		t.Fatalf("group drag = %v, collapsed = %v", drops, snapshot.Peek().CollapsedGroups)
	}
	v6Click(t, tester, "ALPHA")
	if tester.HasExactText("alpha-repo") || tester.HasExactText("1 dirty") {
		t.Fatal("collapsed group retained the dirty badge or repository")
	}
	v6Click(t, tester, "Fetch group alpha")
	if fetched != "alpha" || !snapshot.Peek().CollapsedGroups["alpha"] {
		t.Fatalf("group fetch = %q, collapsed = %v", fetched, snapshot.Peek().CollapsedGroups)
	}
	v6Click(t, tester, "ALPHA")
	if !tester.HasExactText("alpha-repo") {
		t.Fatal("expanding the group did not restore its repository")
	}
}

func TestSidebarBranchAndTelemetryFit(t *testing.T) {
	for _, font := range []int{12, 15, 18} {
		for _, width := range []float32{300, 180} {
			t.Run(fmt.Sprintf("%dpx/%.0f", font, width), func(t *testing.T) {
				p := theme.ForAppearanceAndScale(false, font, 12)
				branch := strings.Repeat("feature/a-very-long-branch", 4)
				repos := []model.RepoSummary{
					{Name: "Clean", Path: "/clean", Branch: "main"},
					{Name: "Grove", Path: "/repo", Branch: branch, StagedCount: 1, UnstagedCount: 2,
						UntrackedCount: 3, Ahead: 4, Behind: 5, WorktreeCount: 2},
					{Name: "Next", Path: "/next", Branch: "develop"},
				}
				vm := ViewModel{Groups: []GroupSection{{Name: "Workspace", Repos: repos}}, TotalRepos: len(repos), UIFontSize: font, MonoFontSize: 12}
				splits := NewSplitState()
				splits.WorkspaceWidth.Set(width)
				var pulled string
				tester := ui.NewTester(func() {
					Root(vm, Actions{PullRepo: func(path string, _ model.PullStrategy) { pulled = path }}, splits)
				}, 1440, 840)
				var rows []ui.Rect
				for _, repo := range repos {
					row, ok := tester.AccessNamed("Repository " + repo.Name)
					if !ok || row.Bounds.H != p.RepoRowHeight || row.Bounds.W <= 0 {
						t.Fatalf("%s row = %+v, want height %.0f", repo.Name, row.Bounds, p.RepoRowHeight)
					}
					rows = append(rows, row.Bounds)
				}
				if rows[1].Y-rows[0].Y != p.RepoRowHeight || rows[2].Y-rows[1].Y != p.RepoRowHeight {
					t.Fatalf("repository rows have gaps: %v", rows)
				}
				labels := []string{"S1", "U2", "?3", "↑4", "2wt", "↓5"}
				left := rows[1].X + rows[1].W
				for _, label := range labels {
					r, found := tester.Find(label)
					if !found || r.X < left-.01 || r.X+r.W > width || r.W <= 0 || r.Y < rows[1].Y || r.Y+r.H > rows[1].Y+rows[1].H {
						t.Errorf("%q does not fit on the dirty repository row: %+v", label, r)
					}
					left = r.X + r.W
				}
				if width == 300 {
					if r, ok := tester.Find(branch); !ok || r.W < 28 || r.X+r.W > rows[1].X+rows[1].W+.01 {
						t.Errorf("long branch does not fit inside the repository body: %+v", r)
					}
				}
				v6Click(t, tester, "↓5")
				if pulled != repos[1].Path {
					t.Fatalf("pull targeted %q, want %q", pulled, repos[1].Path)
				}
			})
		}
	}
}

func TestCommitGraphPaintAndDetailAtBothWindowSizes(t *testing.T) {
	for _, size := range []struct{ w, h float32 }{{960, 600}, {1360, 840}} {
		t.Run(fmt.Sprintf("%.0fx%.0f", size.w, size.h), func(t *testing.T) {
			vm := sampleViewModel()
			vm.MiddleTab = TabHistory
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
			snapshot := ui.NewSignal(&vm)
			tester := ui.NewTester(func() {
				LiveRoot(snapshot, Actions{
					SelectCommitFile: func(path string) { file = path },
					SelectCommit:     func(hash string) { parent = hash },
					SetCommitInspectorTab: func(tab CommitInspectorTab) {
						next := *snapshot.Peek()
						next.InspectorTab = tab
						snapshot.Set(&next)
					},
				}, nil)
			}, size.w, size.h)
			for _, label := range []string{"GRAPH", "COMMIT", "AUTHOR", "HASH", "DATE", "develop", "origin/develop",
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
			if tester.HasExactText("Topo") || tester.HasExactText("By Date") {
				t.Error("history sort belongs in Settings")
			}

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
	var sidebarPulls []model.PullStrategy
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			FetchSelected: func() { calls = append(calls, "fetch") },
			Push:          func() { calls = append(calls, "push") },
			PullSelected:  func(strategy model.PullStrategy) { calls = append(calls, string(strategy)) },
			PullRepo: func(path string, strategy model.PullStrategy) {
				if path != "/work/miwu/assets" {
					t.Errorf("sidebar pull targeted %q", path)
				}
				sidebarPulls = append(sidebarPulls, strategy)
			},
			FastForwardUpstream: func() { calls = append(calls, "upstream") },
			ContinueOperation:   func() { calls = append(calls, "continue") },
			AbortOperation:      func() { calls = append(calls, "abort") },
			OpenExternal:        func(tool workspace.ExternalTool) { calls = append(calls, string(tool)) },
		}, nil)
	}, 960, 600)
	v6Click(t, tester, "↓3")
	for _, label := range []string{"Fetch", "Pull ↓2", "Push ↑2"} {
		button, ok := tester.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("missing sync action %q", label)
		}
		tester.ClickAt(button.Bounds.Center())
	}
	for _, item := range []string{"Pull (Fast-Forward Only)", "Pull (Merge)", "Fast-Forward to Upstream"} {
		if err := tester.Click("Pull options"); err != nil {
			t.Fatalf("open pull menu: %v", err)
		}
		if err := tester.ChooseMenuItem(item); err != nil {
			t.Fatalf("choose %q: %v (menu=%v)", item, err, tester.Menu())
		}
	}
	configured := vm
	configured.PullStrategy = model.PullMerge
	snapshot.Set(&configured)
	tester.Frame()
	v6Click(t, tester, "↓3")
	if !slices.Equal(sidebarPulls, []model.PullStrategy{model.PullRebase, model.PullMerge}) {
		t.Errorf("sidebar pull strategies = %v", sidebarPulls)
	}
	v6Click(t, tester, "Pull ↓2")
	v6Click(t, tester, "Pull options")
	foundMergeDefault := false
	if sysMenu := tester.SystemMenu(); sysMenu != nil {
		for _, item := range sysMenu.Items {
			if item.Label == "Pull (Merge)" && item.Subtitle == "git pull --no-rebase · merge if branches diverge · default" {
				foundMergeDefault = true
			}
		}
	}
	if !foundMergeDefault {
		t.Fatal("pull menu did not mark Merge as the default")
	}
	tester.Key(0, ui.KeyEscape)
	conflict := vm
	conflict.OperationState = model.RepoOperationState{
		Kind: model.OpRebase, InProgress: true, HasConflicts: true, ConflictFiles: []string{"file.go", "other.go"},
	}
	conflict.RebaseStep, conflict.RebaseTotal = 2, 4
	conflict.Changes = append(slices.Clone(vm.Changes), model.FileChange{Path: "file.go", Status: "UU"})
	snapshot.Set(&conflict)
	tester.Frame()
	for _, label := range []string{"Rebase", "2/4", "2 files unresolved", "CONFLICTS"} {
		if !tester.HasText(label) {
			t.Errorf("conflict view missing %q", label)
		}
	}
	if entry, ok := tester.AccessNamed("Continue"); !ok || !entry.Disabled {
		t.Errorf("Continue should be disabled with unresolved files: %+v", entry)
	}
	if err := tester.Click("Abort rebase…"); err != nil {
		t.Errorf("click Abort rebase…: %v", err)
	}
	if err := tester.Click("Abort Rebase"); err != nil {
		t.Errorf("confirm Abort Rebase: %v", err)
	}
	if err := tester.Click("Open In"); err != nil {
		t.Errorf("click Open In: %v", err)
	}
	v6ChooseMenu(t, tester, vm.gitGUILabel())
	resolved := conflict
	resolved.OperationState.HasConflicts, resolved.OperationState.ConflictFiles = false, nil
	resolved.Changes = []model.FileChange{{Path: "file.go", Status: "M", Staged: true}}
	snapshot.Set(&resolved)
	tester.Frame()
	if err := tester.Click("Continue Rebase"); err != nil {
		t.Errorf("continue resolved conflict: %v", err)
	}
	want := []string{"fetch", "rebase", "push", "ff-only", "merge", "upstream", "merge", "abort", string(workspace.ToolGitGUI), "continue"}
	if !slices.Equal(calls, want) {
		t.Errorf("actions = %v, want %v", calls, want)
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
	}{{"history", TabHistory}, {"local", TabChanges}} {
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
			vm.CommitFiles, vm.Changes = files, files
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
			p := theme.ForAppearance(vm.DarkMode)
			surface := p.BgCanvas
			if tab.mode == TabChanges {
				surface = p.BgPane
			}
			assertPaintColor(t, tester, int(row.X)-24, int(row.Center().Y), p.FileSelectedBg.Over(surface), "selected file row")
			click("Filter files")
			tester.Type("old.prefab")
			if !tester.HasExactText("meta.prefab") || tester.HasExactText("setup.go") || !tester.HasExactText("1/2") {
				t.Fatal("rename-source filter did not keep only the matching file")
			}
			click("Tree")
			if _, ok := tester.AccessNamed("Flat"); !ok || tester.HasExactText("firebull") || !tester.HasExactText("meta.prefab") {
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
					SetMiddleTab: func(tab MiddleTab) { navigated = tab },
					JumpToRef:    func(ref, _ string) { picked = ref },
				})
			}, size.w, size.h)
			checkBounds := func(label string) ui.Rect {
				t.Helper()
				rect, ok := tester.Find(label)
				left := min(theme.WorkspaceWidth, size.w-theme.MainStageMinWidth-theme.RepoNavMinWidth-1)
				right := min(left+theme.RepoNavWidth+1, size.w-theme.MainStageMinWidth)
				if !ok || rect.W <= 0 || rect.H <= 0 || rect.X < left || rect.X+rect.W > right || rect.Y+rect.H > size.h {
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
			for _, label := range []string{"Local Changes", "All Commits", "Filter branches and tags", "Collapse Branches", "worktree-active"} {
				checkBounds(label)
			}
			click("All Commits")
			if navigated != TabHistory || picked != "(none)" {
				t.Errorf("All Commits routed to %v and selected %q", navigated, picked)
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
			click("Toggle Repo Navigator")
			if tester.HasExactText("Filter branches and tags") {
				t.Fatal("collapsed explorer still shows quick navigation")
			}
			click("Toggle Repo Navigator")
			checkBounds("Filter branches and tags")
		})
	}
}

func TestRepoExplorerBranchTelemetry(t *testing.T) {
	const name = "feature/a-very-long-branch-name-that-needs-an-ellipsis"
	const leaf = "a-very-long-branch-name-that-needs-an-ellipsis"
	const upstream = "origin/a-very-long-branch"
	for _, dark := range []bool{false, true} {
		for _, size := range []int{12, 15, 18} {
			p := theme.ForAppearanceAndScale(dark, size, size)
			measure := ui.NewTester(func() {
				ui.Row().Children(func() {
					ui.Text(leaf).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.NoShrink(true))
					telemetryNum(p, "↑123", p.Ahead)
					telemetryNum(p, "↓45", p.Behind)
				})
			}, 1000, 50)
			for _, width := range []float32{theme.RepoNavMinWidth, theme.RepoNavWidth} {
				t.Run(fmt.Sprintf("dark=%t/font=%d/width=%.0f", dark, size, width), func(t *testing.T) {
					vm := sampleViewModel()
					vm.DarkMode, vm.UIFontSize, vm.MonoFontSize = dark, size, size
					vm.Branches = []model.BranchInfo{
						{Name: name, FullRef: "refs/heads/" + name, IsCurrent: true, Upstream: upstream, Ahead: 123, Behind: 45},
						{Name: "same", FullRef: "refs/heads/same", Upstream: "origin/same"},
						{Name: "untracked", FullRef: "refs/heads/untracked"},
						{Name: "origin/remote", FullRef: "refs/remotes/origin/remote", IsRemote: true, Ahead: 77, Behind: 88},
					}
					vm.CompareRefA, vm.CompareCommitHash = vm.Branches[0].FullRef, "test"
					snapshot := ui.NewSignal(&vm)
					splits := NewSplitState()
					splits.RepoNavWidth.Set(width)
					tester := ui.NewTester(func() { LiveRoot(snapshot, Actions{}, splits) }, 1440, 840)
					bounds := func(text string) ui.Rect {
						t.Helper()
						r, ok := tester.Find(text)
						if !ok || r.W <= 0 || r.H <= 0 {
							t.Fatalf("missing visible %q: %+v", text, r)
						}
						return r
					}
					label, ahead, behind, endpoint := bounds(leaf), bounds("↑123"), bounds("↓45"), bounds("A")
					naturalLabel, _ := measure.Find(leaf)
					if label.W >= naturalLabel.W || label.X+label.W > ahead.X || ahead.X+ahead.W > behind.X || behind.X+behind.W > endpoint.X {
						t.Fatalf("branch name and telemetry should fit in order: name=%+v ahead=%+v behind=%+v compare=%+v", label, ahead, behind, endpoint)
					}
					row, _ := tester.AccessNamed("Branch " + name)
					for text, badge := range map[string]ui.Rect{"↑123": ahead, "↓45": behind} {
						natural, _ := measure.Find(text)
						if math.Abs(float64(badge.W-natural.W)) > 1 || math.Abs(float64(badge.H-natural.H)) > 1 ||
							badge.X < row.Bounds.X || badge.X+badge.W > row.Bounds.X+row.Bounds.W ||
							badge.Y < row.Bounds.Y || badge.Y+badge.H > row.Bounds.Y+row.Bounds.H {
							t.Errorf("%q clipped: got %+v, natural size %+v, row %+v", text, badge, natural, row.Bounds)
						}
					}
					tip := func(branch, want string) {
						t.Helper()
						count := func() int {
							matches := 0
							for _, text := range tester.Texts() {
								if text == want {
									matches++
								}
							}
							return matches
						}
						before := count()
						if err := tester.Hover("Branch " + branch); err != nil {
							t.Fatal(err)
						}
						tester.Advance(time.Second)
						if count() != before+1 {
							t.Errorf("hovering branch %q did not show tooltip %q", branch, want)
						}
						tester.MoveTo(ui.Point{X: 1400, Y: 800})
					}
					tip(name, name+" → "+upstream+" (↑123 ↓45)")
					tip("same", "same → origin/same")
					tip("untracked", "untracked")
					tip("origin/remote", "origin/remote")
					if tester.HasExactText("↑77") || tester.HasExactText("↓88") {
						t.Fatal("remote ref rendered local tracking counts")
					}
					updated := vm
					updated.Branches = slices.Clone(vm.Branches)
					updated.Branches[0].Ahead, updated.Branches[0].Behind = 0, 7
					snapshot.Set(&updated)
					tester.Frame()
					bounds("↓7")
					if tester.HasExactText("↑123") || tester.HasExactText("↓45") {
						t.Fatal("branch row kept stale tracking counts")
					}
					tip(name, name+" → "+upstream+" (↓7)")
				})
			}
		}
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

func TestExplorerBranchTreeStructure(t *testing.T) {
	vm := sampleViewModel()
	vm.Branches = []model.BranchInfo{
		{Name: "develop", FullRef: "refs/heads/develop", IsCurrent: true},
		{Name: "feature/api", FullRef: "refs/heads/feature/api"},
		{Name: "feature/ui/login", FullRef: "refs/heads/feature/ui/login"},
		{Name: "hotfix/profession-rune-slot", FullRef: "refs/heads/hotfix/profession-rune-slot"},
		{Name: "master", FullRef: "refs/heads/master"},
		{Name: "origin/asia", FullRef: "refs/remotes/origin/asia", IsRemote: true},
		{Name: "origin/feature/royal", FullRef: "refs/remotes/origin/feature/royal", IsRemote: true},
		{Name: "origin/feature/tga-client", FullRef: "refs/remotes/origin/feature/tga-client", IsRemote: true},
		{Name: "origin/feature/world_boss_host", FullRef: "refs/remotes/origin/feature/world_boss_host", IsRemote: true},
	}

	rows := explorerRows(&vm, "", nil, false)
	type wantRow struct {
		id      string
		label   string
		glyph   refGlyphKind
		depth   int
		count   int
		section bool
	}
	want := []wantRow{
		{id: "branches", label: "Branches", glyph: refNoGlyph, depth: 0, count: 5, section: true},
		{id: "refs/heads/develop", label: "develop", glyph: refCurrent, depth: 0},
		{id: "refs/heads/master", label: "master", glyph: refBranch, depth: 0},
		{id: "branch-dir:feature", label: "feature", glyph: refFolder, depth: 1, count: 2, section: true},
		{id: "refs/heads/feature/api", label: "api", glyph: refBranch, depth: 1},
		{id: "branch-dir:feature/ui", label: "ui", glyph: refFolder, depth: 2, count: 1, section: true},
		{id: "refs/heads/feature/ui/login", label: "login", glyph: refBranch, depth: 2},
		{id: "branch-dir:hotfix", label: "hotfix", glyph: refFolder, depth: 1, count: 1, section: true},
		{id: "refs/heads/hotfix/profession-rune-slot", label: "profession-rune-slot", glyph: refBranch, depth: 1},
		{id: "remotes", label: "Remotes", glyph: refNoGlyph, depth: 0, section: true},
		{id: "remote:origin", label: "origin", glyph: refRemote, depth: 1, count: 4, section: true},
		{id: "refs/remotes/origin/asia", label: "asia", glyph: refRemote, depth: 1},
		{id: "remote-dir:origin:feature", label: "feature", glyph: refFolder, depth: 2, count: 3, section: true},
		{id: "refs/remotes/origin/feature/royal", label: "royal", glyph: refRemote, depth: 2},
		{id: "refs/remotes/origin/feature/tga-client", label: "tga-client", glyph: refRemote, depth: 2},
		{id: "refs/remotes/origin/feature/world_boss_host", label: "world_boss_host", glyph: refRemote, depth: 2},
	}
	if len(rows) < len(want) {
		t.Fatalf("got %d explorer rows, want at least %d", len(rows), len(want))
	}
	for i, w := range want {
		got := rows[i]
		if got.id != w.id || got.label != w.label || got.glyph != w.glyph || got.depth != w.depth || got.count != w.count || got.section != w.section {
			t.Errorf("row[%d] = {id:%q label:%q glyph:%d depth:%d count:%d section:%v}, want %+v",
				i, got.id, got.label, got.glyph, got.depth, got.count, got.section, w)
		}
	}

	// Collapsing a folder hides its children; filtering still reveals matches inside it.
	collapsed := map[string]bool{"remote-dir:origin:feature": true}
	hidden := explorerRows(&vm, "", collapsed, false)
	if slices.ContainsFunc(hidden, func(r explorerEntry) bool { return r.id == "refs/remotes/origin/feature/royal" }) {
		t.Fatal("collapsed remote branch folder did not hide its children")
	}
	filtered := explorerRows(&vm, "royal", collapsed, false)
	if !slices.ContainsFunc(filtered, func(r explorerEntry) bool { return r.id == "refs/remotes/origin/feature/royal" }) {
		t.Fatal("filtering did not reveal matching branch inside collapsed folder")
	}

	// Malformed slash segments stay flat without emitting blank folder labels.
	bad := &ViewModel{Branches: []model.BranchInfo{
		{Name: "/leading", FullRef: "refs/heads//leading"},
		{Name: "a//b", FullRef: "refs/heads/a//b"},
	}}
	for _, r := range explorerRows(bad, "", nil, false) {
		if r.label == "" {
			t.Fatalf("unexpected empty label for row %+v", r)
		}
	}

	// Interactive UI toggle: collapsing and expanding a branch folder updates visible rows.
	splits := NewSplitState()
	tester := ui.NewTester(func() { Root(vm, Actions{}, splits) }, 960, 600)
	if !tester.HasExactText("profession-rune-slot") {
		t.Fatal("expected hotfix leaf branch to be visible initially")
	}
	v6Click(t, tester, "Collapse hotfix")
	if tester.HasExactText("profession-rune-slot") {
		t.Fatal("collapsing hotfix folder did not hide its leaf branch")
	}
	v6Click(t, tester, "Expand hotfix")
	if !tester.HasExactText("profession-rune-slot") {
		t.Fatal("re-expanding hotfix folder did not restore its leaf branch")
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
		for _, label := range []string{"dev", "origin/develop", subject} {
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
	for _, label := range []string{"dev", "origin/develop"} {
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
	tester := ui.NewTester(func() { Root(vm, Actions{}) }, theme.DefaultWindowWidth, 840)
	if got, ok := tester.Find(name); !ok || got.W < want.W-1 {
		t.Errorf("installed pill width %+v, natural text width %.1f", got, want.W)
	}
	if tester.HasText("origin/HEAD") || tester.HasText("upstream/HEAD") || tester.HasExactText("+2") {
		t.Error("symbolic remote HEAD appeared or consumed a ref slot")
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
							sidebarRepoRow(func() theme.Palette { return p }, func() *ViewModel { return &vm }, *vm.SelectedRepo, Actions{}, func() float32 { return 960 })
						})
						ui.Column().Label("Tag row").Children(func() {
							explorerRef(func() theme.Palette { return p }, func() *ViewModel { return &vm },
								explorerEntry{id: "refs/tags/v4", label: "v4", glyph: refTag, tag: model.TagInfo{Name: "v4"}},
								Actions{}, ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal(branchDropPrompt{}))
						})
						ui.Column().Label("Stash row").Children(func() {
							explorerStash(p, &vm, model.StashItem{Ref: "stash@{2}", Message: "Fixture stash"}, Actions{})
						})
						ui.Column().Label("Commit row").Children(func() {
							commitGraphRow(func() theme.Palette { return p }, c, func() s.Length { return s.Px(40) }, func() float32 { return p.AuthorColWidth }, func() float32 { return p.DateColWidth }, Actions{}, func() *[]model.BranchInfo { return &vm.Branches }, func() *ViewModel { return &vm })
						})
						ui.Row().Label("Parent row").Children(func() {
							hashPill(p, "parent1", "Copy parent", p.TextMuted, s.Transparent, p.Accent, func() {})
						})
						ui.Column().Label("File row").Children(func() {
							fileChangeRow(func() theme.Palette { return p }, func() *ViewModel { return &ViewModel{} }, fileTreeEntry{Label: "code.go", File: model.FileChange{Path: "code.go", Status: "M"}}, func() float32 { return 240 }, Actions{})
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
				{"v4", "Tag row"}, {"stash@{2}", "Stash row"},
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
		"Branch topic":    {"Merge 'topic' into 'HEAD'…", "Rebase 'HEAD' onto 'topic'…"},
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
		"Copy Relative Path", "Open in " + vm.editorLabel(), "Reveal in Finder"}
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

func TestV20WorkingFolderActions(t *testing.T) {
	vm := sampleViewModel()
	snapshot := ui.NewSignal(&vm)
	var action string
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			StageFolder:   func(dir string) { action = "stage:" + dir },
			UnstageFolder: func(dir string) { action = "unstage:" + dir },
			StageAll:      func() { action = "stage all" },
			RequestDiscardFolder: func(dir string) {
				action = "discard:" + dir
				next := *snapshot.Peek()
				next.DiscardConfirmLabel = cmp.Or(dir, "Local Changes")
				next.DiscardConfirmPaths = []string{"cmd/grove-gui/views/diffview.go"}
				if dir == "" {
					next.DiscardConfirmPaths = append(next.DiscardConfirmPaths, "README.md")
				}
				snapshot.Set(&next)
			},
			CancelDiscard: func() { snapshot.Set(&vm) },
		}, nil)
	}, 960, 600)
	checkAction := func(want string, err error) {
		t.Helper()
		if action != want || err != nil {
			t.Fatalf("action = %q, error %v, want %q", action, err, want)
		}
		action = ""
	}
	checkMenu := func(target string, want ...string) {
		t.Helper()
		if err := tester.RightClick(target); err != nil {
			t.Fatal(err)
		}
		if got := tester.Menu(); !slices.Equal(got, want) {
			t.Fatalf("menu for %q = %q, want %q", target, got, want)
		}
	}
	const unstaged, staged = "Collapse folder cmd", "Collapse folder internal"
	checkMenu(unstaged, "Stage Folder", "Discard Changes in Folder…")
	checkAction("stage:cmd", tester.ChooseMenuItem("Stage Folder"))
	checkMenu(unstaged, "Stage Folder", "Discard Changes in Folder…")
	checkAction("discard:cmd", tester.ChooseMenuItem("Discard Changes in Folder…"))
	if !tester.HasText("Discard 1 unstaged change in 'cmd'?") || !tester.HasText("Untracked files will be permanently deleted.") {
		t.Fatal("folder confirmation is missing the folder, count, or warning")
	}
	if err := tester.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	checkMenu(staged, "Unstage Folder")
	checkAction("unstage:internal", tester.ChooseMenuItem("Unstage Folder"))
	checkMenu("Unstaged", "Stage All", "Discard All Unstaged…")
	checkAction("stage all", tester.ChooseMenuItem("Stage All"))
	checkMenu("Unstaged", "Stage All", "Discard All Unstaged…")
	checkAction("discard:", tester.ChooseMenuItem("Discard All Unstaged…"))
	if !tester.HasText("Discard 2 unstaged changes in 'Local Changes'?") {
		t.Fatal("discard-all confirmation is missing the count")
	}
	if err := tester.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ row, button, want string }{
		{unstaged, "Stage folder cmd", "stage:cmd"},
		{staged, "Unstage folder internal", "unstage:internal"},
		{unstaged, "Discard folder cmd", "discard:cmd"},
	} {
		if err := tester.Hover(tc.row); err != nil {
			t.Fatal(err)
		}
		checkAction(tc.want, tester.Click(tc.button))
	}
}

func TestV20DeleteShortcuts(t *testing.T) {
	topic := model.BranchInfo{Name: "topic", FullRef: "refs/heads/topic"}
	current := model.BranchInfo{Name: "current", FullRef: "refs/heads/current", IsCurrent: true}
	held := model.BranchInfo{Name: "fix/old-ref", FullRef: "refs/heads/fix/old-ref"}
	tag := model.TagInfo{Name: "v20"}
	stash := model.StashItem{Ref: "stash@{0}", Hash: "0123456789ab"}
	for _, tc := range []struct {
		name string
		edit func(*ViewModel)
		want string
	}{
		{"unstaged file", nil, "discard:cmd/grove-gui/views/diffview.go"},
		{"local branch", func(vm *ViewModel) { vm.MiddleTab, vm.HighlightedRef = TabHistory, topic.FullRef },
			"delete-branch:" + topic.FullRef},
		{"current branch", func(vm *ViewModel) { vm.MiddleTab, vm.HighlightedRef = TabHistory, current.FullRef }, ""},
		{"checked out elsewhere", func(vm *ViewModel) { vm.MiddleTab, vm.HighlightedRef = TabHistory, held.FullRef }, ""},
		{"tag", func(vm *ViewModel) { vm.MiddleTab, vm.HighlightedRef = TabHistory, "refs/tags/"+tag.Name }, "delete-tag:v20"},
		{"stash takes priority", func(vm *ViewModel) { vm.SelectedStash = &stash }, "drop-stash:" + stash.Ref},
		{"changes worktree", func(vm *ViewModel) { vm.SelectedFileStaged = true }, "worktree"},
		{"history worktree", func(vm *ViewModel) { vm.MiddleTab = TabHistory }, "worktree"},
		{"main worktree", func(vm *ViewModel) { vm.MiddleTab, vm.SelectedWorktree.IsMain = TabHistory, true }, ""},
		{"conflicted file", func(vm *ViewModel) { vm.Changes[1].Status, vm.SelectedWorktree.IsMain = "UU", true }, ""},
		{"action dialog", func(vm *ViewModel) { vm.ActionDialog = &ActionDialog{} }, ""},
		{"discard dialog", func(vm *ViewModel) { vm.DiscardConfirmPaths = []string{vm.SelectedFilePath} }, ""},
		{"worktree dialog", func(vm *ViewModel) { vm.WorktreeModalOpen = true }, ""},
		{"health dialog", func(vm *ViewModel) { vm.HealthModalOpen = true }, ""},
		{"LFS dialog", func(vm *ViewModel) { vm.LFSModalOpen = true }, ""},
		{"controller settings", func(vm *ViewModel) { vm.SettingsOpen = true }, ""},
		{"busy", func(vm *ViewModel) { vm.BusyMessage = "Working…" }, ""},
		{"operation in progress", func(vm *ViewModel) { vm.OperationState.InProgress = true }, ""},
		{"no repository", func(vm *ViewModel) { vm.SelectedWorktreePath = "" }, ""},
		{"local settings", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vm := sampleViewModel()
			vm.Branches, vm.Tags = []model.BranchInfo{topic, current, held}, []model.TagInfo{tag}
			if tc.edit != nil {
				tc.edit(&vm)
			}
			var calls []string
			act := Actions{
				RequestDiscard: func(path string) { calls = append(calls, "discard:"+path) },
				OpenActionDialog: func(d ActionDialog) {
					detail := d.Base + d.Tag.Name + d.Stash.Ref
					if d.Kind == ActionDeleteBranch && (d.Target != topic || d.Base != topic.FullRef) {
						t.Errorf("branch confirmation = %+v", d)
					}
					calls = append(calls, string(d.Kind)+":"+detail)
				},
				OpenRemoveWorktreeModal: func(wt model.WorktreeInfo) {
					if wt != *vm.SelectedWorktree {
						t.Errorf("worktree confirmation = %+v", wt)
					}
					calls = append(calls, "worktree")
				},
			}
			splits := NewSplitState()
			splits.settingsOpen.Set(tc.name == "local settings")
			tester := ui.NewTester(func() {
				WorkspaceShortcuts(splits, func() *ViewModel { return &vm }, act)
				ui.Row()
			}, 960, 600)
			for _, key := range []ui.Key{ui.KeyBackspace, ui.KeyDelete} {
				calls = nil
				tester.Key(0, key)
				var want []string
				if tc.want != "" {
					want = []string{tc.want}
				}
				if !slices.Equal(calls, want) {
					t.Errorf("key %v called %q, want %q", key, calls, want)
				}
			}
		})
	}
}

func TestV20DeleteShortcutsRespectTextFocus(t *testing.T) {
	for _, tc := range []struct {
		label string
		tab   MiddleTab
	}{
		{"Commit subject", TabChanges},
		{"Commit description", TabChanges},
		{"Filter repositories", TabChanges},
		{"Filter commit history", TabHistory},
	} {
		t.Run(tc.label, func(t *testing.T) {
			vm := sampleViewModel()
			vm.MiddleTab = tc.tab
			snapshot := ui.NewSignal(&vm)
			called := false
			act := Actions{
				RequestDiscard:          func(string) { called = true },
				OpenRemoveWorktreeModal: func(model.WorktreeInfo) { called = true },
			}
			splits := NewSplitState()
			tester := ui.NewTester(func() {
				WorkspaceShortcuts(splits, snapshot.Get, act)
				LiveRoot(snapshot, act, splits)
			}, 960, 600)
			if tc.tab == TabHistory {
				tester.Key(ui.Cmd, ui.KeyF)
			}
			if err := tester.Click(tc.label); err != nil || !tester.Focused(tc.label) {
				t.Fatalf("text field did not take focus: %v", err)
			}
			tester.Key(0, ui.KeyBackspace)
			tester.Key(0, ui.KeyDelete)
			if called {
				t.Fatal("delete shortcut ran while text field was focused")
			}
		})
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
	vm.SelectedWorktree = &vm.SelectedRepo.Worktrees[0]
	vm.SelectedWorktreePath = vm.SelectedWorktree.Path
	vm.SelectedWorktree.Branch = "develop"
	vm.SelectedWorktree.IsDirty = false
	vm.Commits = []model.CommitItem{{Hash: "123456789abc", Subject: "Commit menu specimen", Body: "Full body", HasBody: true}}
	vm.SelectedCommitHash, vm.SelectedCommitDetail = vm.Commits[0].Hash, &vm.Commits[0]
	vm.CommitFiles = []model.FileChange{{Path: "doc/file.go", Status: "M"}}
	vm.Stashes = []model.StashItem{{Ref: "stash@{0}", Hash: "abcdefg", Branch: "develop", Message: "Draft stash"}}
	snapshot := ui.NewSignal(&vm)
	var dialog ActionDialog
	var input ActionInput
	var mergedSource, mergedTarget, rebasedSource, rebasedOnto string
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
			MergeBranchInto:       func(sourceRef, targetBranch string) { mergedSource, mergedTarget = sourceRef, targetBranch },
			RebaseBranchOnto:      func(sourceBranch, ontoRef string) { rebasedSource, rebasedOnto = sourceBranch, ontoRef },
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
	menu("topic", "Checkout 'topic'", "New Branch from 'topic'…", "Fast-Forward 'develop' to 'topic'",
		"Merge 'topic' into 'develop'…", "Rebase 'develop' onto 'topic'…", "Push 'topic'…", "Rename 'topic'…", "Delete 'topic'", "Copy Branch Name")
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
	if tester.HasText("Switches to topic") || dialog.Kind != "" {
		t.Fatal("self drop opened a branch drop popover or dialog")
	}
	tester.Drag(source.Center(), target.Center())
	if dialog.Kind != "" {
		t.Fatalf("branch drop should use anchored popover, not modal dialog %+v", dialog)
	}
	for _, forbidden := range []string{"Create merge commit (--no-ff)", "Fast-Forward 'topic' to 'develop'", "Cancel"} {
		if tester.HasText(forbidden) {
			t.Errorf("branch drop popover should not show %q", forbidden)
		}
	}
	if _, ok := tester.AccessByRole(ui.RoleButton, "Merge 'develop' into 'topic'"); !ok {
		t.Fatal("branch drop popover missing Merge action")
	}
	if _, ok := tester.AccessByRole(ui.RoleButton, "Rebase 'develop' onto 'topic'"); !ok {
		t.Fatal("branch drop popover missing Rebase action")
	}
	click("Merge 'develop' into 'topic'")
	if dialog.Kind != ActionMerge || dialog.Source.FullRef != "refs/heads/develop" || dialog.Target.FullRef != "refs/heads/topic" {
		t.Fatalf("merge drop dialog = %+v, want ActionMerge develop -> topic", dialog)
	}
	if _, ok := tester.AccessByRole(ui.RoleButton, "Merge 'develop' into 'topic'"); ok {
		t.Fatal("branch drop popover stayed open after choosing Merge")
	}
	click("No Fast-Forward")
	click("Merge (--no-ff)")
	if input.MergeStrategy != model.MergeNoFF {
		t.Fatalf("merge submit input = %+v, want MergeNoFF", input)
	}
	click("Cancel")
	_ = mergedSource
	_ = mergedTarget
	tester.Drag(source.Center(), target.Center())
	click("Rebase 'develop' onto 'topic'")
	if dialog.Kind != ActionRebase || dialog.Source.FullRef != "refs/heads/develop" || dialog.Target.FullRef != "refs/heads/topic" {
		t.Fatalf("rebase drop dialog = %+v, want ActionRebase develop -> topic", dialog)
	}
	click("Cancel")
	_ = rebasedSource
	_ = rebasedOnto
	menu("Commit menu specimen", "Cherry-Pick Commit…", "Revert Commit…", "Reset 'develop' to Here…", "New Branch Here…", "Create Tag Here…",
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
	menu("file.go", "File History", "Copy Relative Path", "Open in "+vm.editorLabel(), "Reveal in Finder")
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
	menu("Draft stash", "Apply Stash", "Apply & Delete (Pop)", "Drop Stash…")
	choose("Drop Stash…")
	if !tester.HasText("Drop stash@{0}?") {
		t.Fatal("stash drop confirmation absent")
	}
	click("Cancel")
	click("Draft stash")
	for _, label := range []string{"Stashes", "stashed.go", "Apply", "Apply & Delete", "Drop"} {
		if !tester.HasText(label) {
			t.Errorf("stash inspection missing %q", label)
		}
	}
	if tester.HasExactText("GRAPH") || tester.HasExactText("Topo") || tester.HasExactText("Commit menu specimen") {
		t.Fatal("history graph remained mounted while previewing a stash")
	}
}

func TestExplorerBranchSyncMenus(t *testing.T) {
	vm := sampleViewModel()
	vm.SelectedWorktree = &vm.SelectedRepo.Worktrees[0]
	vm.SelectedWorktreePath = vm.SelectedWorktree.Path
	vm.Branches = []model.BranchInfo{
		{Name: "develop", FullRef: "refs/heads/develop", IsCurrent: true, Upstream: "origin/develop", UpstreamRef: "refs/remotes/origin/develop", Behind: 2},
		{Name: "topic", FullRef: "refs/heads/topic", Upstream: "support/main", UpstreamRef: "refs/heads/support/main", Behind: 1},
		{Name: "origin/develop", FullRef: "refs/remotes/origin/develop", IsRemote: true},
	}
	snapshot := ui.NewSignal(&vm)
	var call string
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			PullSelected:        func(strategy model.PullStrategy) { call = "pull " + string(strategy) },
			FastForwardUpstream: func() { call = "ff upstream" },
			FastForwardBranch:   func(ref string) { call = "ff " + ref },
			FastForwardBranchTo: func(local, source string) { call = "ff " + local + " to " + source },
			RebaseBranch:        func(ref string) { call = "rebase " + ref },
			MergeBranch:         func(ref string, noFF bool) { call = fmt.Sprintf("merge %s %v", ref, noFF) },
		}, nil)
	}, 960, 600)
	tester.SetSystemMenus(true)
	upstreamFF := "Fast-Forward 'topic' to 'support/main'"
	for _, tc := range []struct {
		row   string
		items []string
		calls []string
	}{
		{"develop", []string{"Pull 'origin/develop' (Rebase)", "Pull 'origin/develop' (Fast-Forward)",
			"Fast-Forward 'develop' to 'origin/develop'", "Rebase 'develop' onto 'origin/develop'…", "Merge 'origin/develop' into 'develop'…",
			"-", "Push 'develop'…", "New Branch from 'develop'…", "-", "Rename 'develop'…", "Copy Branch Name"},
			[]string{"pull rebase", "pull ff-only", "ff upstream", "rebase refs/remotes/origin/develop", "merge refs/remotes/origin/develop false"}},
		{"topic", []string{"Checkout 'topic'", upstreamFF, "New Branch from 'topic'…", "-", "Fast-Forward 'develop' to 'topic'",
			"Merge 'topic' into 'develop'…", "Rebase 'develop' onto 'topic'…", "-", "Push 'topic'…", "Rename 'topic'…", "Delete 'topic'", "Copy Branch Name"},
			[]string{"", "ff topic to refs/heads/support/main", "", "", "ff refs/heads/topic", "merge refs/heads/topic false", "rebase refs/heads/topic"}},
		{"origin/develop", []string{"Checkout 'origin/develop'", "New Branch from 'origin/develop'…", "-", "Fast-Forward 'develop' to 'origin/develop'",
			"Merge 'origin/develop' into 'develop'…", "Rebase 'develop' onto 'origin/develop'…", "-", "Copy Branch Name"},
			[]string{"", "", "", "ff refs/remotes/origin/develop", "merge refs/remotes/origin/develop false", "rebase refs/remotes/origin/develop"}},
	} {
		t.Run(tc.row, func(t *testing.T) {
			row := "Branch " + tc.row
			v6RightClick(t, tester, row)
			if got := tester.Menu(); !slices.Equal(got, tc.items) {
				t.Fatalf("menu = %q, want %q", got, tc.items)
			}
			tester.CloseMenu()
			for i, want := range tc.calls {
				if want == "" {
					continue
				}
				call = ""
				v6RightClick(t, tester, row)
				if err := tester.ChooseMenuItem(tc.items[i]); err != nil || call != want {
					t.Fatalf("%q called %q, %v; want %q", tc.items[i], call, err, want)
				}
			}
		})
	}

	updated := vm
	repo := *vm.SelectedRepo
	repo.Worktrees = append(slices.Clone(repo.Worktrees), model.WorktreeInfo{Path: "/work/topic", Branch: "topic"})
	updated.SelectedRepo = &repo
	updated.Branches = slices.Clone(vm.Branches)
	updated.Branches[0].Upstream, updated.Branches[0].UpstreamRef = "", ""
	snapshot.Set(&updated)
	tester.Frame()
	v6RightClick(t, tester, "Branch develop")
	if !slices.Contains(tester.Menu(), "Pull (no upstream)") {
		t.Fatal("current branch menu did not explain the missing upstream")
	}
	if err := tester.ChooseMenuItem("Pull (no upstream)"); err == nil {
		t.Fatal("pull was available without an upstream")
	}
	tester.CloseMenu()
	tester.SetSystemMenus(false)
	v6RightClick(t, tester, "Branch topic")
	if item, ok := tester.AccessByRole(ui.RoleMenuItem, upstreamFF); !ok || !item.Disabled || item.Description != "Checked out in /work/topic" {
		t.Fatalf("fast-forward for branch held by another worktree = %+v, present=%v", item, ok)
	}
}

func TestWorkspaceShortcutsAndPinnedWidths(t *testing.T) {
	vm := sampleViewModel()
	vm.Config = config.Default()
	vm.Config.Shortcuts = map[string]string{
		CmdToggleWorkspaceTree: "Alt+CmdOrCtrl+1",
		CmdToggleRepoNav:       "Alt+CmdOrCtrl+2",
	}
	splits := NewSplitState()
	splits.WorkspaceWidth.Set(380)
	splits.RepoNavWidth.Set(320)
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, func() *ViewModel { return &vm }, Actions{})
		Root(vm, Actions{}, splits)
	}, 960, 600)
	assertVisible := func(label string, visible bool) {
		t.Helper()
		r, ok := tester.Find(label)
		if ok != visible || (visible && (r.W <= 0 || r.X < 0 || r.X+r.W > 960)) {
			t.Fatalf("%q visible = %v at %+v, want %v", label, ok, r, visible)
		}
	}
	assertVisible("Filter repositories", true)
	assertVisible("Filter branches and tags", true)
	var splitsAtMin []ui.AccessInfo
	for _, node := range tester.AccessAll() {
		if node.Role == ui.RoleSplitter && node.Bounds.H > node.Bounds.W {
			splitsAtMin = append(splitsAtMin, node)
		}
	}
	if len(splitsAtMin) != 3 || splitsAtMin[0].Now != float64(960-theme.MainStageMinWidth-theme.RepoNavMinWidth-2) || splitsAtMin[1].Now != 170 || splitsAtMin[2].Now != 260 {
		t.Fatalf("split widths at 960: %+v", splitsAtMin)
	}
	tester.Key(ui.Cmd|ui.Alt, ui.Key1)
	assertVisible("Filter repositories", false)
	assertVisible("Filter branches and tags", true)
	tester.Key(ui.Cmd|ui.Alt, ui.Key2)
	assertVisible("Filter branches and tags", false)
	assertVisible("Filter files", true)
	tester.Key(ui.Cmd, ui.KeyB)
	assertVisible("Filter branches and tags", true)
	active, _ := tester.TextInputActive()
	if !tester.Focused("Filter branches and tags") || !active {
		t.Fatal("Cmd+B did not focus the mounted ref filter")
	}
	tester.Key(ui.Cmd|ui.Alt, ui.Key1)
	assertVisible("Filter repositories", true)
	if !tester.Focused("Filter branches and tags") {
		t.Fatal("retoggling the workspace moved focus out of the ref filter")
	}
	if splits.WorkspaceWidth.Get() != 380 || splits.RepoNavWidth.Get() != 320 {
		t.Fatal("toggling columns changed the preferred widths")
	}
}

func TestForkShortcuts(t *testing.T) {
	vm := sampleViewModel()
	snapshot := ui.NewSignal(&vm)
	update := func(edit func(*ViewModel)) {
		next := *snapshot.Peek()
		edit(&next)
		snapshot.Set(&next)
	}
	var called []string
	var dialog ActionDialog
	var pull model.PullStrategy
	var editor workspace.ExternalTool
	var requestedTab MiddleTab
	delayTab := true
	record := func(name string) func() { return func() { called = append(called, name) } }
	act := Actions{
		SetMiddleTab: func(tab MiddleTab) {
			requestedTab = tab
			if !delayTab {
				update(func(vm *ViewModel) { vm.MiddleTab = tab })
			}
		},
		SetCommitSubject: func(subject string) {
			update(func(vm *ViewModel) { vm.CommitSubject, vm.InputEdits.CommitSubject = subject, NextInputEdit() })
		},
		SetCommitDescription: func(description string) {
			update(func(vm *ViewModel) {
				vm.CommitDescription, vm.InputEdits.CommitDescription = description, NextInputEdit()
			})
		},
		FetchSelected: record("fetch"), PullSelected: func(strategy model.PullStrategy) { pull = strategy; record("pull")() },
		BatchFetch: func(group string) { record("batch fetch:" + group)() }, BatchPullFF: func(group string) { record("batch pull:" + group)() },
		Push: record("push"), RefreshSelected: record("refresh repo"), RefreshAll: record("refresh all"),
		OpenActionDialog: func(d ActionDialog) { dialog = d; record(string(d.Kind))() },
		JumpToRef:        func(ref, hash string) { record("jump:" + ref)() },
		Commit:           record("commit"), CommitAndPush: record("commit_and_push"),
		StageAll: record("stage"), UnstageAll: record("unstage"),
		ToggleSideBySide: record("diff"), OpenMR: record("MR"), OpenHealthModal: record("health"),
		OpenExternal:     func(tool workspace.ExternalTool) { editor = tool; record("external:" + string(tool))() },
		IncreaseFontSize: record("increase"), DecreaseFontSize: record("decrease"), ResetFontSizes: record("reset"),
	}
	splits := NewSplitState()
	splits.Col1Visible.Set(false)
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 960, 600)
	tester.Key(ui.Cmd, ui.KeyP)
	if !splits.Col1Visible.Peek() || !tester.Focused("Filter repositories") {
		t.Fatal("Cmd+P did not reopen the workspace and focus its search")
	}
	tester.Type("F/K")
	if field, ok := tester.AccessNamed("Filter repositories"); !ok || field.Value != "F/K" || len(called) != 0 {
		t.Fatalf("workspace search text = %q, shortcuts called = %v", field.Value, called)
	}
	tester.Key(ui.Cmd, ui.KeyF)
	if requestedTab != TabHistory || snapshot.Peek().MiddleTab != TabChanges {
		t.Fatal("Cmd+F did not request History from Local Changes")
	}
	delayTab = false
	update(func(vm *ViewModel) { vm.MiddleTab = requestedTab })
	tester.Frame()
	if snapshot.Peek().MiddleTab != TabHistory || !tester.Focused("Filter commit history") {
		t.Fatal("Cmd+F did not switch from changes to the focused commit search")
	}
	if field, ok := tester.AccessNamed("Filter commit history"); !ok || field.Placeholder != "Message or SHA…" {
		t.Fatalf("commit search field = %+v", field)
	}
	tester.Key(ui.Cmd, ui.Key1)
	if snapshot.Peek().MiddleTab != TabChanges || !tester.HasText("Filter files") {
		t.Fatal("Cmd+1 did not switch to Local Changes")
	}
	tester.Key(ui.Cmd, ui.Key2)
	if snapshot.Peek().MiddleTab != TabHistory || !tester.HasExactText("GRAPH") {
		t.Fatal("Cmd+2 did not switch to All Commits")
	}
	tester.Key(ui.Cmd|ui.Shift|ui.Alt, ui.KeyS)
	tester.Key(ui.Cmd|ui.Shift, ui.KeyU)
	tester.Key(ui.Cmd, ui.KeyEnter)
	tester.Key(ui.Cmd|ui.Shift, ui.KeyEnter)
	if len(called) != 0 {
		t.Fatalf("local changes action ran from history: %v", called)
	}
	tester.Key(ui.Cmd, ui.Key1)
	for _, tc := range []struct {
		mods ui.Modifiers
		key  ui.Key
		want string
		base string
	}{
		{ui.Cmd | ui.Shift, ui.KeyF, "fetch", ""},
		{ui.Cmd | ui.Shift, ui.KeyL, "pull", ""},
		{ui.Cmd | ui.Shift | ui.Alt, ui.KeyF, "batch fetch:", ""},
		{ui.Cmd | ui.Shift | ui.Alt, ui.KeyL, "batch pull:", ""},
		{ui.Cmd | ui.Shift, ui.KeyP, "push", ""},
		{ui.Cmd | ui.Shift, ui.KeyH, string(ActionSaveStash), ""},
		{ui.Cmd | ui.Shift, ui.KeyB, string(ActionNewBranch), "HEAD"},
		{ui.Cmd | ui.Shift, ui.KeyG, string(ActionCreateTag), "HEAD"},
		{ui.Cmd | ui.Shift | ui.Alt, ui.KeyS, "stage", ""},
		{ui.Cmd | ui.Shift, ui.KeyU, "unstage", ""},
		{ui.Cmd, ui.KeyR, "refresh repo", ""},
		{ui.Cmd | ui.Shift, ui.KeyR, "refresh all", ""},
		{ui.Cmd, ui.Key0, "jump:HEAD", ""},
		{ui.Cmd, ui.KeyD, "diff", ""},
		{ui.Cmd | ui.Shift, ui.KeyM, "MR", ""},
		{ui.Cmd | ui.Shift, ui.KeyO, "external:" + string(workspace.ToolEditor), ""},
		{ui.Cmd | ui.Ctrl, ui.KeyT, "external:" + string(workspace.ToolTerminal), ""},
		{ui.Cmd | ui.Ctrl, ui.KeyO, "external:" + string(workspace.ToolFinder), ""},
		{ui.Cmd | ui.Shift, ui.KeyE, "health", ""},
		{ui.Cmd, ui.KeyEqual, "increase", ""},
		{ui.Cmd | ui.Shift, ui.KeyEqual, "increase", ""},
		{ui.Cmd, ui.KeyMinus, "decrease", ""},
		{ui.Cmd | ui.Alt, ui.Key0, "reset", ""},
	} {
		called, dialog = nil, ActionDialog{}
		tester.Key(tc.mods, tc.key)
		if !slices.Equal(called, []string{tc.want}) || dialog.Base != tc.base {
			t.Errorf("shortcut for %s = %v, dialog = %+v", tc.want, called, dialog)
		}
	}
	if pull != model.PullRebase || editor != workspace.ToolFinder {
		t.Fatalf("pull strategy = %v, external tool = %v", pull, editor)
	}
	update(func(vm *ViewModel) { vm.PullStrategy = model.PullMerge })
	tester.Key(ui.Cmd|ui.Shift, ui.KeyL)
	if pull != model.PullMerge {
		t.Fatalf("configured pull shortcut used %q", pull)
	}
	called = nil
	v6Click(t, tester, "Commit subject")
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("Updated text")
	tester.Key(0, ui.KeyEnter)
	if subject := snapshot.Peek().CommitSubject; subject != "Updated text" || len(called) != 0 {
		t.Fatalf("plain Enter in the subject changed %q or ran %v", subject, called)
	}
	tester.Key(ui.Cmd, ui.KeyEnter)
	if !slices.Equal(called, []string{"commit"}) {
		t.Fatalf("Cmd+Enter in subject = %v", called)
	}
	called = nil
	tester.Key(ui.Cmd|ui.Shift, ui.KeyEnter)
	if !slices.Equal(called, []string{"commit_and_push"}) {
		t.Fatalf("Shift+Cmd+Enter in subject = %v", called)
	}
	called = nil
	v6Click(t, tester, "Commit description")
	tester.Type("Body")
	tester.Key(0, ui.KeyEnter)
	tester.Type("second line")
	if body := snapshot.Peek().CommitDescription; body != "Body\nsecond line" || !tester.Focused("Commit description") || len(called) != 0 {
		t.Fatalf("commit description = %q, actions = %v", body, called)
	}
	tester.Key(ui.Cmd, ui.KeyEnter)
	if !slices.Equal(called, []string{"commit"}) {
		t.Fatalf("Cmd+Enter in commit editor = %v", called)
	}
	called = nil
	update(func(vm *ViewModel) { vm.Changes, vm.Amend = nil, true })
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyEnter)
	if !slices.Equal(called, []string{"commit"}) {
		t.Fatalf("Cmd+Enter with Amend and no staged changes = %v", called)
	}
	called = nil
	update(func(vm *ViewModel) { vm.CommitSubject, vm.InputEdits.CommitSubject = "  ", NextInputEdit() })
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyEnter)
	if len(called) != 0 {
		t.Fatalf("amend ran without a subject: %v", called)
	}
	update(func(vm *ViewModel) {
		vm.CommitSubject, vm.CommitDescription, vm.Amend = "", "", false
		vm.InputEdits.CommitSubject, vm.InputEdits.CommitDescription = NextInputEdit(), NextInputEdit()
	})
	tester.Frame()
	for _, label := range []string{"Commit subject", "Commit description"} {
		if field, ok := tester.AccessNamed(label); !ok || field.Value != "" {
			t.Errorf("%s did not reset: %+v", label, field)
		}
	}
}

func TestSettingsSheetLayoutAndKeyboard(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ui, mono int
		dark     bool
	}{{"light 10/20", 10, 20, false}, {"dark 18/10", 18, 10, true}} {
		t.Run(tc.name, func(t *testing.T) {
			vm := sampleViewModel()
			vm.UIFontSize, vm.MonoFontSize, vm.DarkMode = tc.ui, tc.mono, tc.dark
			vm.Config = config.Default()
			vm.ConfigPath = "/tmp/grove-visual/config.toml"
			splits := NewSplitState()
			var fetches, inspections int
			var historySort model.CommitSortOrder
			act := Actions{
				FetchSelected: func() { fetches++ }, OpenHealthModal: func() { inspections++ },
				SetHistorySortOrder: func(order model.CommitSortOrder) { historySort = order },
			}
			tester := ui.NewTester(func() {
				WorkspaceShortcuts(splits, func() *ViewModel { return &vm }, act)
				Root(vm, act, splits)
			}, 960, 600)
			tester.SetTitleBar(ui.TitleBar{Height: 28, Left: 76})
			open := func() bool { _, ok := tester.AccessByRole(ui.RoleDialog, "Settings"); return ok }
			tester.Key(ui.Cmd, ui.KeyComma)
			panel, ok := tester.AccessByRole(ui.RoleDialog, "Settings")
			b := panel.Bounds
			if !ok || b.W != 888 || b.H != 536 || b.X != 36 || b.Y != 32 {
				t.Fatalf("Settings sheet bounds = %+v, present=%v", b, ok)
			}
			assertVisible := func(label string) {
				t.Helper()
				r, ok := tester.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 || r.X < b.X || r.Y < b.Y || r.X+r.W > b.X+b.W+.01 || r.Y+r.H > b.Y+b.H+.01 {
					t.Errorf("%q is outside the settings sheet: %+v, present=%v", label, r, ok)
				}
			}
			if splits.settingsTab.Peek() != SettingsHosts {
				t.Fatal("Cmd+, did not open Hosts & Roots")
			}
			for _, label := range []string{"Workspace", "Hosts & Roots", "Git & Auth", "Workflow", "Workflow & Diff", "Health & Scanning", "App", "Appearance", "Shortcuts", "This computer", "Remote computers"} {
				assertVisible(label)
			}
			if tester.HasExactText("Grove 2.0") || !tester.HasText("Grove v") {
				t.Fatal("Settings rail should show real Grove version instead of hardcoded Grove 2.0")
			}
			v6Click(t, tester, "Appearance")
			for _, label := range []string{"Theme", "UI Font Size", "Code & Diff Font Size", "System Auto", "Light Porcelain", "Dark Graphite"} {
				assertVisible(label)
			}
			tester.Scroll(ui.Point{X: b.X + b.W - 30, Y: b.Y + b.H/2}, 0, 1500)
			if !tester.HasText("func LoadConfig") {
				t.Fatal("live diff preview is missing")
			}
			if tester.HasText("Diff View Mode") || tester.HasText("Diff Layout") || tester.HasText("Default Pull Mode") {
				t.Fatal("Appearance tab should not duplicate workflow or diff controls")
			}
			v6Click(t, tester, "Workflow & Diff")
			assertVisible("Sync & history")
			v6Click(t, tester, "Topology")
			if historySort != model.SortByTopo {
				t.Fatalf("Settings selected %q, want topological sorting", historySort)
			}
			if tester.HasText("Diff View Mode") {
				t.Fatal("duplicate Diff View Mode should not appear alongside Diff Layout")
			}
			tester.Scroll(ui.Point{X: b.X + b.W - 30, Y: b.Y + b.H/2}, 0, 1500)
			assertVisible("Default Editor")
			v6Click(t, tester, "Health & Scanning")
			assertVisible("Discovery & concurrency")
			if _, ok := tester.AccessNamed("Save & Rescan"); ok {
				t.Fatal("clean tab displayed a contextual save button")
			}
			tester.Scroll(ui.Point{X: b.X + b.W - 30, Y: b.Y + b.H/2}, 0, 1500)
			assertVisible("Protected refs")
			if tester.HasText("Inspect Health…") || inspections != 0 {
				t.Fatal("Health & Scanning should not include active-repo Inspect Health button")
			}
			tester.Key(ui.Cmd, ui.KeySlash)
			if !open() || splits.settingsTab.Peek() != SettingsShortcuts {
				t.Fatal("Cmd+/ did not open Settings to Shortcuts")
			}
			assertVisible("Global hotkey")
			assertVisible("Show / Hide Grove")
			assertVisible("⌥⌘G")
			assertVisible("Navigation & View")
			tester.Scroll(ui.Point{X: b.X + b.W - 30, Y: b.Y + b.H/2}, 0, 5000)
			assertVisible("Direct actions")
			assertVisible("Double-click")
			tester.Key(ui.Cmd|ui.Shift, ui.KeyF)
			if fetches != 0 {
				t.Fatal("repository shortcut ran behind Settings")
			}
			tester.Key(ui.Cmd, ui.KeySlash)
			if open() {
				t.Fatal("repeat Cmd+/ left Settings open")
			}
			tester.Key(ui.Cmd, ui.KeyComma)
			tester.Key(ui.Cmd, ui.KeySlash)
			if splits.settingsTab.Peek() != SettingsShortcuts {
				t.Fatal("Cmd+/ did not switch the open sheet to Shortcuts")
			}
			tester.Key(ui.Cmd, ui.KeyComma)
			if open() {
				t.Fatal("Cmd+, left Settings open on Shortcuts")
			}
			tester.Key(ui.Cmd, ui.KeyComma)
			tester.Key(0, ui.KeyEscape)
			if open() {
				t.Fatal("Escape left Settings open")
			}
		})
	}
}

func TestSettingsDiffAndPullModes(t *testing.T) {
	for _, size := range [][2]float32{{960, 600}, {1440, 840}} {
		for _, dark := range []bool{false, true} {
			for _, font := range []int{12, 15, 18} {
				t.Run(fmt.Sprintf("%.0fx%.0f/dark=%v/%dpx", size[0], size[1], dark, font), func(t *testing.T) {
					vm := sampleViewModel()
					vm.UIFontSize, vm.DarkMode, vm.SideBySide = font, dark, true
					snapshot := ui.NewSignal(&vm)
					splits := NewSplitState()
					setMode := func(sideBySide bool) {
						next := *snapshot.Peek()
						next.SideBySide = sideBySide
						snapshot.Set(&next)
					}
					act := Actions{
						SetDiffMode: setMode, ToggleSideBySide: func() { setMode(!snapshot.Peek().SideBySide) },
						SetPullStrategy: func(strategy model.PullStrategy) {
							next := *snapshot.Peek()
							next.PullStrategy = strategy
							snapshot.Set(&next)
						},
						SetMergeStrategy: func(strategy model.MergeStrategy) {
							next := *snapshot.Peek()
							next.MergeStrategy = strategy
							snapshot.Set(&next)
						},
					}
					tester := ui.NewTester(func() {
						WorkspaceShortcuts(splits, snapshot.Get, act)
						LiveRoot(snapshot, act, splits)
					}, float32(size[0]), float32(size[1]))
					tester.SetTitleBar(ui.TitleBar{Height: 28, Left: 76})
					openSettingsTab := func() ui.Rect {
						t.Helper()
						tester.Key(ui.Cmd, ui.KeyComma)
						panel, ok := tester.AccessByRole(ui.RoleDialog, "Settings")
						if !ok {
							t.Fatal("Settings did not open")
						}
						v6Click(t, tester, "Workflow & Diff")
						return panel.Bounds
					}
					scrollToDiffLayout := func(b ui.Rect) {
						t.Helper()
						if r, ok := tester.Find("Diff Layout"); !ok || r.W <= 0 || r.H <= 0 || r.Y+r.H > b.Y+b.H {
							tester.Scroll(ui.Point{X: b.X + b.W - 30, Y: b.Y + b.H/2}, 0, 400)
						}
						if r, ok := tester.Find("Diff Layout"); !ok || r.W <= 0 || r.H <= 0 {
							t.Fatal("Diff Layout is missing from Workflow & Diff")
						}
					}
					assertSelected := func(sideBySide bool) {
						t.Helper()
						for _, label := range []string{"Side-by-Side", "Unified"} {
							option, ok := tester.AccessByRole(ui.RoleButton, label)
							want := (label == "Side-by-Side") == sideBySide
							if !ok || option.Bounds.W <= 0 || option.Bounds.H <= 0 || option.Selected != want {
								t.Fatalf("%q = %+v, present=%v; want selected=%v", label, option, ok, want)
							}
						}
					}
					panelBounds := openSettingsTab()
					if !tester.HasExactText("Default Pull Mode") {
						t.Fatal("Default Pull Mode is missing from Workflow & Diff")
					}
					if !tester.HasExactText("Default Merge Mode") {
						t.Fatal("Default Merge Mode is missing from Workflow & Diff")
					}
					assertPull := func(label string) {
						t.Helper()
						for _, name := range []string{"Rebase", "FF Only", "Merge"} {
							option, ok := tester.AccessByRole(ui.RoleButton, name)
							if !ok || option.Bounds.W <= 0 || option.Bounds.H <= 0 || option.Selected != (name == label) {
								t.Fatalf("pull option %q = %+v, present=%v; want %q selected", name, option, ok, label)
							}
						}
					}
					assertPull("Rebase")
					for _, option := range []struct {
						label    string
						strategy model.PullStrategy
					}{{"FF Only", model.PullFFOnly}, {"Merge", model.PullMerge}, {"Rebase", model.PullRebase}} {
						v6Click(t, tester, option.label)
						assertPull(option.label)
						if got := snapshot.Peek().PullStrategy; got != option.strategy {
							t.Errorf("%q applied %q, want %q", option.label, got, option.strategy)
						}
					}
					assertMerge := func(label string) {
						t.Helper()
						for _, name := range []string{"Default", "No-FF", "FF-Only"} {
							option, ok := tester.AccessByRole(ui.RoleButton, name)
							if !ok || option.Bounds.W <= 0 || option.Bounds.H <= 0 || option.Selected != (name == label) {
								t.Fatalf("merge option %q = %+v, present=%v; want %q selected", name, option, ok, label)
							}
						}
					}
					assertMerge("Default")
					for _, option := range []struct {
						label    string
						strategy model.MergeStrategy
					}{{"No-FF", model.MergeNoFF}, {"FF-Only", model.MergeFFOnly}, {"Default", model.MergeDefault}} {
						v6Click(t, tester, option.label)
						assertMerge(option.label)
						if got := snapshot.Peek().MergeStrategy; got != option.strategy {
							t.Errorf("%q applied %q, want %q", option.label, got, option.strategy)
						}
					}
					scrollToDiffLayout(panelBounds)
					assertSelected(true)
					v6Click(t, tester, "Unified")
					assertSelected(false)
					v6Click(t, tester, "Side-by-Side")
					assertSelected(true)
					tester.Key(ui.Cmd, ui.KeyD)
					assertSelected(false)
					tester.Key(0, ui.KeyEscape)
					v6Click(t, tester, "Side-by-Side")
					scrollToDiffLayout(openSettingsTab())
					assertSelected(true)
				})
			}
		}
	}
}

func TestSettingsDraftsAndLiveAppearance(t *testing.T) {
	vm := sampleViewModel()
	vm.Config = config.Default()
	vm.Config.Roots = []string{"/work"}
	vm.UIFontSize, vm.MonoFontSize = 10, 20
	snapshot := ui.NewSignal(&vm)
	splits := NewSplitState()
	update := func(change func(*ViewModel)) {
		next := *snapshot.Peek()
		change(&next)
		snapshot.Set(&next)
	}
	var rescan bool
	var saves int
	var savedTab SettingsTab
	act := Actions{
		OpenSettings:       func(tab SettingsTab) { update(func(vm *ViewModel) { vm.SettingsOpen, vm.SettingsTab = true, tab }) },
		CloseSettings:      func() { update(func(vm *ViewModel) { vm.SettingsOpen = false }) },
		SetSettingsTab:     func(tab SettingsTab) { update(func(vm *ViewModel) { vm.SettingsTab = tab }) },
		AdjustUIFontSize:   func(step int) { update(func(vm *ViewModel) { vm.UIFontSize += step }) },
		AdjustMonoFontSize: func(step int) { update(func(vm *ViewModel) { vm.MonoFontSize += step }) },
		SetAppearance: func(mode string) {
			update(func(vm *ViewModel) { vm.AppearanceMode, vm.DarkMode = mode, mode == "dark" })
		},
		SaveConfig: func(cfg config.Config, tab SettingsTab, scan bool) error {
			saves++
			savedTab, rescan = tab, scan
			update(func(vm *ViewModel) { vm.Config = &cfg; vm.SettingsSaved++ })
			return nil
		},
	}
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 960, 600)
	tester.Key(ui.Cmd, ui.KeyComma)
	// Removing the last root is rejected inline without saving.
	v6Click(t, tester, "Remove root")
	if !tester.HasText("Add at least one workspace root") || saves != 0 {
		t.Fatal("an empty root list was accepted")
	}
	// Adding a local workspace root trims and saves immediately with rescan.
	v6Click(t, tester, "Add workspace root")
	tester.Type("  ~/new-workspace  ")
	tester.Key(0, ui.KeyEnter)
	if saves != 1 || savedTab != SettingsHosts || !rescan || !slices.Equal(snapshot.Peek().Config.Roots, []string{"/work", "~/new-workspace"}) {
		t.Fatalf("inline root add did not trim and save immediately: saves=%d tab=%v rescan=%v roots=%v", saves, savedTab, rescan, snapshot.Peek().Config.Roots)
	}
	// Draft validation & live appearance changes preserving drafts on Health & Scanning.
	v6Click(t, tester, "Health & Scanning")
	v6Click(t, tester, "Max Scan Depth")
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("invalid")
	v6Click(t, tester, "Save & Rescan")
	if !tester.HasText("Max Scan Depth must be a whole number") || saves != 1 {
		t.Fatal("invalid scan depth was accepted")
	}
	v6Click(t, tester, "Appearance")
	v6Click(t, tester, "Dark")
	v6Click(t, tester, "UI Font Size +")
	v6Click(t, tester, "Code & Diff Font Size −")
	if next := snapshot.Peek(); !next.DarkMode || next.UIFontSize != 11 || next.MonoFontSize != 19 || !next.SettingsOpen {
		t.Fatalf("live appearance change = dark:%v %d/%d open:%v", next.DarkMode, next.UIFontSize, next.MonoFontSize, next.SettingsOpen)
	}
	v6Click(t, tester, "Health & Scanning")
	field, ok := tester.AccessByRole(ui.RoleTextField, "Max Scan Depth")
	if !ok || field.Value != "invalid" {
		t.Fatalf("live appearance discarded health drafts: %+v", field)
	}
	tester.ClickAt(field.Bounds.Center())
	update(func(vm *ViewModel) { vm.UIFontSize, vm.MonoFontSize, vm.DarkMode = 18, 10, false })
	tester.Frame()
	field, ok = tester.AccessByRole(ui.RoleTextField, "Max Scan Depth")
	if !ok || !field.Focused {
		t.Fatal("live scale and palette update remounted the focused field")
	}
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("5")
	reordered := []string{"common", "pineapple", "miwu", "other"}
	update(func(vm *ViewModel) {
		next := vm.Config.Clone()
		next.Groups.Order = reordered
		vm.Config = &next
	})
	tester.Frame()
	v6Click(t, tester, "Save & Rescan")
	if saves != 2 || savedTab != SettingsHealth || !rescan || snapshot.Peek().Config.MaxScanDepth != 5 ||
		!slices.Equal(snapshot.Peek().Config.Groups.Order, reordered) {
		t.Fatalf("health save = %d rescan=%v config=%+v", saves, rescan, snapshot.Peek().Config)
	}
	v6Click(t, tester, "Workflow & Diff")
	panel, _ := tester.AccessByRole(ui.RoleDialog, "Settings")
	tester.Scroll(ui.Point{X: panel.Bounds.X + panel.Bounds.W - 30, Y: panel.Bounds.Y + panel.Bounds.H/2}, 0, 1200)
	v6Click(t, tester, "Default Editor")
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("Zed")
	v6Click(t, tester, "Save Changes")
	if saves != 3 || savedTab != SettingsWorkflowDiff || rescan || snapshot.Peek().Config.External.Editor != "Zed" {
		t.Fatalf("workflow save = %d rescan=%v editor=%q", saves, rescan, snapshot.Peek().Config.External.Editor)
	}
	v6Click(t, tester, "Default Editor")
	tester.Key(0, ui.KeyEscape)
	if snapshot.Peek().SettingsOpen {
		t.Fatal("native Escape dismissal did not update the controller state")
	}
}

func TestDirectManipulationSurvivesSelectionFrames(t *testing.T) {
	vm := sampleViewModel()
	vm.Branches = []model.BranchInfo{
		{Name: "feature", FullRef: "refs/heads/feature", HeadSHA: "1111111"},
		{Name: "master", FullRef: "refs/heads/master", HeadSHA: "2222222"},
	}
	vm.Commits = []model.CommitItem{
		{Hash: "1111111", Subject: "Feature commit"},
		{Hash: "2222222", Subject: "Master commit"},
	}
	vm.Tags = []model.TagInfo{{Name: "v5", HeadSHA: "2222222"}}
	snapshot := ui.NewSignal(&vm)
	publish := func(change func(*ViewModel)) {
		next := *snapshot.Peek()
		change(&next)
		snapshot.Set(&next)
	}
	var branch, tag, commit, staged, unstaged, pickedRepo string
	var compareFiles []string
	act := Actions{
		SelectRepo: func(path string) {
			pickedRepo = path
			publish(func(vm *ViewModel) { vm.SelectedWorktreePath = path })
		},
		ToggleRepoExpand: func(path string) {
			publish(func(vm *ViewModel) {
				vm.ExpandedRepos = map[string]bool{path: !vm.ExpandedRepos[path]}
			})
		},
		SelectFile: func(path string, staged bool) {
			publish(func(vm *ViewModel) { vm.SelectedFilePath, vm.SelectedFileStaged = path, staged })
		},
		StageFile:   func(path string) { staged = path },
		UnstageFile: func(path string) { unstaged = path },
		SetMiddleTab: func(tab MiddleTab) {
			publish(func(vm *ViewModel) { vm.MiddleTab = tab })
		},
		JumpToRef: func(ref, tip string) {
			publish(func(vm *ViewModel) {
				vm.MiddleTab, vm.HighlightedRef, vm.SelectedCommitHash = TabHistory, ref, tip
				vm.CompareRefA, vm.CompareLabelA = ref, strings.TrimPrefix(ref, "refs/heads/")
				vm.CompareCommitHash, vm.CompareRefB = "", ""
			})
		},
		ActivateRef:    func(b model.BranchInfo) { branch = b.Name },
		ActivateTag:    func(t model.TagInfo) { tag = t.Name },
		ActivateCommit: func(c model.CommitItem) { commit = c.Hash },
		SelectCommit: func(hash string) {
			publish(func(vm *ViewModel) {
				vm.SelectedCommitHash, vm.CompareLabelA, vm.CompareCommitHash, vm.CompareRefA = hash, hash, "", ""
			})
		},
		CompareSelectCommit: func(hash string) {
			publish(func(vm *ViewModel) {
				vm.CompareCommitHash, vm.CompareLabelB, vm.CompareRefB = hash, hash, ""
				vm.CompareFiles = []model.FileChange{{Path: "compare.txt", Status: "M", Additions: 2}}
			})
		},
		CompareSelectRef: func(ref, label, hash string) {
			publish(func(vm *ViewModel) {
				vm.CompareRefB, vm.CompareLabelB, vm.CompareCommitHash = ref, label, hash
				vm.CompareFiles = []model.FileChange{{Path: "compare.txt", Status: "M", Additions: 2}}
			})
		},
		SelectCompareFile: func(path string) { compareFiles = append(compareFiles, path) },
		SwapCompare: func() {
			publish(func(vm *ViewModel) {
				vm.SelectedCommitHash, vm.CompareCommitHash = vm.CompareCommitHash, vm.SelectedCommitHash
				vm.CompareLabelA, vm.CompareLabelB = vm.CompareLabelB, vm.CompareLabelA
			})
		},
		ClearCompare: func() {
			publish(func(vm *ViewModel) { vm.CompareCommitHash, vm.CompareRefB = "", "" })
		},
	}
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 960, 600)
	point := func(label string) ui.Point {
		t.Helper()
		box, ok := tester.Find(label)
		if !ok {
			t.Fatalf("missing %q", label)
		}
		return box.Center()
	}
	click := func(label string) { tester.ClickAt(point(label)) }
	double := func(label string) {
		p := point(label)
		tester.ClickAt(p)
		tester.ClickCount(p, 2)
	}
	modified := func(label string, mod ui.Modifiers) {
		p := point(label)
		tester.Press(p, mod)
		tester.Release(p)
	}
	double("Repository client")
	if pickedRepo != vm.SelectedRepoPath || snapshot.Peek().ExpandedRepos[pickedRepo] {
		t.Fatal("repo double-click lost selection or failed to collapse")
	}
	double("README.md")
	double("parser.go")
	if staged != "README.md" || unstaged != "internal/diff/parser.go" {
		t.Fatalf("file double-click called stage(%q), unstage(%q)", staged, unstaged)
	}
	double("Branch feature")
	if branch != "feature" || snapshot.Peek().SelectedCommitHash != "1111111" || !tester.HasText("Master commit") {
		t.Fatal("ref double-click lost the selected tip or rebuilt the graph with one branch")
	}
	double("v5")
	if tag != "v5" {
		t.Fatal("tag double-click failed after selecting it")
	}
	double("Feature commit")
	if commit != "1111111" {
		t.Fatal("commit double-click failed after selection changed")
	}
	modified("Master commit", ui.Shift)
	if snapshot.Peek().CompareCommitHash != "2222222" || !tester.HasExactText("Comparing") ||
		!tester.HasExactText("A") || !tester.HasExactText("B") {
		t.Fatalf("graph modifier click failed to display both compare endpoints: hash %q, inspector %v, A %v, B %v",
			snapshot.Peek().CompareCommitHash, tester.HasExactText("Comparing"), tester.HasExactText("A"), tester.HasExactText("B"))
	}
	click("compare.txt")
	click("Swap ↔")
	if !slices.Equal(compareFiles, []string{"compare.txt"}) || snapshot.Peek().CompareCommitHash != "1111111" {
		t.Fatal("compare inspector did not route file selection or swap")
	}
	click("Clear")
	if tester.HasExactText("Comparing") {
		t.Fatal("Clear left the compare inspector mounted")
	}
	click("Branch feature")
	modified("Branch master", ui.Cmd)
	if next := snapshot.Peek(); next.CompareRefA != "refs/heads/feature" || next.CompareRefB != "refs/heads/master" ||
		!tester.HasText("Compare feature ↔ master") {
		t.Fatal("Cmd+click did not show the ref comparison")
	}
	tester.Key(0, ui.KeyEscape)
	if tester.HasExactText("Comparing") {
		t.Fatal("Escape left the compare inspector mounted")
	}
}

func TestSelectedFileActionsKeepSemanticGlyphsAndPointerStates(t *testing.T) {
	for _, p := range []theme.Palette{theme.Light(), theme.Dark()} {
		tester := ui.NewTester(func() {
			ui.Themed(p.UITheme()).Children(func() {
				ui.Column().Children(func() {
					for _, staged := range []bool{false, true} {
						path := "changed.go"
						if staged {
							path = "staged.go"
						}
						entry := fileTreeEntry{Label: path, Editable: true, File: model.FileChange{Path: path, Status: "M", Staged: staged}}
						fileChangeRow(func() theme.Palette { return p }, func() *ViewModel {
							return &ViewModel{FileTreeMode: true, SelectedFilePath: path, SelectedFileStaged: staged}
						}, entry, func() float32 { return 280 }, Actions{
							StageFile: func(string) {}, UnstageFile: func(string) {}, RequestDiscard: func(string) {},
						})
					}
				})
			})
		}, 280, 100)
		surface := p.FileSelectedBg.Over(p.BgCanvas)
		for _, label := range []string{"Stage changed.go", "Discard changed.go", "Unstage staged.go"} {
			box, ok := tester.Find(label)
			if !ok {
				t.Fatalf("missing selected action %q", label)
			}
			fg, hover := p.TextSecondary, p.BgHover
			if strings.HasPrefix(label, "Discard") {
				fg, hover = p.Removed, p.DangerBg
			}
			img := tester.Image()
			seen := false
			for y := int(box.Y); y < int(box.Y+box.H); y++ {
				for x := int(box.X); x < int(box.X+box.W); x++ {
					pixel := img.RGBAAt(x, y)
					seen = seen || (pixel.R == fg.R && pixel.G == fg.G && pixel.B == fg.B)
				}
			}
			if !seen {
				t.Errorf("dark=%v %q glyph did not render with its semantic foreground", p.Dark, label)
			}
			x, y := int(box.Center().X), int(box.Y)+2
			tester.MoveTo(box.Center())
			assertPaintColor(t, tester, x, y, hover.Over(surface), label+" hovered")
			tester.Press(box.Center(), 0)
			assertPaintColor(t, tester, x, y, p.BgPressed.Over(surface), label+" pressed")
			tester.Release(box.Center())
			tester.MoveTo(ui.Point{})
		}
	}
}

func TestExplorerAndInspectorHoverAndNavigatorToggle(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.DarkMode = false
	vm.Branches = []model.BranchInfo{{Name: "topic/hover", FullRef: "refs/heads/topic/hover"}}
	p := theme.ForAppearance(vm.DarkMode)
	tester := ui.NewTester(func() { Root(vm, Actions{}) }, 960, 600)
	for _, label := range []string{"Local Changes", "Collapse topic", "Branch topic/hover"} {
		box, ok := tester.Find(label)
		if !ok {
			t.Fatalf("missing explorer row %q", label)
		}
		spot := ui.Point{X: box.X + box.W - 16, Y: box.Center().Y}
		tester.MoveTo(spot)
		assertPaintColor(t, tester, int(spot.X), int(spot.Y), p.BgHover.Over(p.BgPane), label+" hovered")
	}
	tab, ok := tester.Find("Changes")
	if !ok {
		t.Fatal("missing Changes inspector tab")
	}
	tester.MoveTo(tab.Center())
	assertPaintColor(t, tester, int(tab.X)-4, int(tab.Center().Y), p.BgElevated, "active inspector tab hovered")
	if err := tester.Click("Toggle Repo Navigator"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tester.Find("Filter branches and tags"); ok {
		t.Fatal("repo navigator remained visible")
	}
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

func TestLiveRootToastUnmount(t *testing.T) {
	vm := sampleViewModel()
	vm.Toast = &ToastMessage{ID: 1, Kind: ToastSuccess, Text: "Branch pushed."}
	snapshot := ui.NewSignal(&vm)
	dismiss := func() {
		next := *snapshot.Peek()
		next.Toast = nil
		snapshot.Set(&next)
	}
	tester := ui.NewTester(func() { LiveRoot(snapshot, Actions{DismissToast: dismiss}, nil) }, 960, 600)
	assertGone := func(text string) {
		t.Helper()
		tester.Frame()
		if tester.HasText(text) {
			t.Fatalf("toast %q remains mounted", text)
		}
		if node, ok := tester.AccessNamed("Dismiss"); ok {
			t.Fatalf("toast dismiss remains mounted: %+v", node)
		}
	}
	if !tester.HasExactText(vm.Toast.Text) {
		t.Fatal("success toast is missing")
	}
	dismiss() // The controller's auto-dismiss clears Toast through the same signal.
	assertGone(vm.Toast.Text)
	for _, toast := range []ToastMessage{
		{ID: 2, Kind: ToastError, Text: "Could not push branch.", Detail: "Remote denied the request"},
		{ID: 3, Kind: ToastWarn, Text: "Batch pull finished.", BatchReport: true},
	} {
		next := *snapshot.Peek()
		next.Toast = &toast
		snapshot.Set(&next)
		tester.Frame()
		if !tester.HasExactText(toast.Text) {
			t.Fatalf("toast %q is missing", toast.Text)
		}
		v6Click(t, tester, "Dismiss")
		assertGone(toast.Text)
	}
}

func v22AppConfig() *config.Config {
	cfg := config.Default()
	cfg.External = config.ExternalConfig{
		Editor: "Antigravity IDE", ExtraEditors: []string{"Visual Studio Code", "antigravity ide", " Visual Studio Code "},
		GitGUI: "Tower", Terminal: "Ghostty",
	}
	return cfg
}

func TestConfiguredAppLabelsAndActions(t *testing.T) {
	vm := sampleViewModel()
	vm.Config = v22AppConfig()
	vm.CurrentDiff = &model.FileDiff{Path: vm.SelectedFilePath, IsBinary: true, Status: "M"}
	vm.OperationState = model.RepoOperationState{Kind: model.OpRebase, InProgress: true}
	snapshot := ui.NewSignal(&vm)
	var tool workspace.ExternalTool
	var app, file string
	var openTab *SettingsTab
	set := func(f func(*ViewModel)) {
		next := *snapshot.Peek()
		f(&next)
		snapshot.Set(&next)
	}
	act := Actions{
		OpenExternal:     func(v workspace.ExternalTool) { tool = v },
		OpenExternalApp:  func(v string) { app = v },
		OpenFileExternal: func(path string) { file = path },
		OpenSettings: func(tab SettingsTab) {
			openTab = &tab
			set(func(vm *ViewModel) { vm.SettingsOpen, vm.SettingsTab = true, tab })
		},
		CloseSettings: func() { set(func(vm *ViewModel) { vm.SettingsOpen = false }) },
	}
	tester := ui.NewTester(func() { LiveRoot(snapshot, act, nil) }, 1440, 840)
	v6Click(t, tester, "Open In")
	for _, label := range []string{"Antigravity IDE", "Visual Studio Code", "Tower", "Ghostty", "lazygit", "Finder", "Configure Apps…"} {
		if !slices.Contains(tester.Menu(), label) {
			t.Errorf("launcher does not show %q (menu=%v)", label, tester.Menu())
		}
	}
	v6ChooseMenu(t, tester, "Visual Studio Code")
	if app != "Visual Studio Code" {
		t.Fatalf("additional editor = %q", app)
	}
	v6Click(t, tester, "Open In")
	v6ChooseMenu(t, tester, "Ghostty")
	if tool != workspace.ToolTerminal {
		t.Fatalf("terminal action = %q", tool)
	}
	v6Click(t, tester, "Open In")
	v6ChooseMenu(t, tester, "Tower")
	if tool != workspace.ToolGitGUI {
		t.Fatalf("Git GUI launcher action = %q", tool)
	}
	if _, ok := tester.AccessNamed("Open in Tower"); ok {
		t.Fatal("conflict banner should not duplicate Open in Tower button")
	}
	v6Click(t, tester, "Open in Antigravity IDE")
	if file != vm.SelectedFilePath {
		t.Fatalf("protection card opened %q, want %q", file, vm.SelectedFilePath)
	}
	v6RightClick(t, tester, "README.md")
	if !slices.Contains(tester.Menu(), "Open in Antigravity IDE") {
		t.Fatalf("file menu = %v", tester.Menu())
	}
	if err := tester.ChooseMenuItem("Open in Antigravity IDE"); err != nil || file != "README.md" {
		t.Fatalf("file opener = %q, %v", file, err)
	}
	v6RightClick(t, tester, "client")
	if menu := tester.Menu(); !slices.Contains(menu, "Open in Antigravity IDE") || !slices.Contains(menu, "Open in Tower") {
		t.Fatalf("repo menu = %v", menu)
	}
	tester.Key(0, ui.KeyEscape)

	v6Click(t, tester, "Open In")
	v6ChooseMenu(t, tester, "Configure Apps…")
	if openTab == nil || *openTab != SettingsWorkflowDiff || !tester.HasExactText("External apps (Open In)") {
		t.Fatal("Configure Apps did not open Workflow & Diff")
	}
	tester.Key(0, ui.KeyEscape)
	set(func(vm *ViewModel) {
		vm.MiddleTab, vm.SelectedCommitHash = TabHistory, "abcdef123"
		vm.OperationState = model.RepoOperationState{}
		vm.Config = v22AppConfig()
		vm.Config.External.Editor, vm.Config.External.GitGUI = "Zed", "GitKraken"
	})
	tester.Frame()
	for _, label := range []string{"Open repository in Zed", "Open repository in GitKraken"} {
		if _, ok := tester.AccessNamed(label); !ok {
			t.Errorf("missing history button %q after configuration change", label)
		}
	}
}

func TestV22NativeDiffAndSettingsLayout(t *testing.T) {
	var pngData bytes.Buffer
	canvas := image.NewRGBA(image.Rect(0, 0, 2, 2))
	canvas.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&pngData, canvas); err != nil {
		t.Fatal(err)
	}
	side := &model.ImageSide{Data: pngData.Bytes(), Format: "png", Width: 2, Height: 2, ByteSize: int64(pngData.Len())}
	for _, size := range [][2]int{{960, 600}, {1440, 840}} {
		for _, dark := range []bool{false, true} {
			for scale := 12; scale <= 18; scale++ {
				t.Run(fmt.Sprintf("%dx%d/dark=%t/ui=%d", size[0], size[1], dark, scale), func(t *testing.T) {
					vm := sampleViewModel()
					vm.Config = v22AppConfig()
					vm.DarkMode, vm.UIFontSize, vm.MonoFontSize = dark, scale, scale
					vm.InstalledApps = workspace.InstalledApps{
						Editors: []string{"Antigravity IDE", "Visual Studio Code", "Sublime Text", "Zed", "Xcode"},
						GitGUIs: []string{"Tower", "GitKraken"}, Terminals: []string{"Ghostty", "iTerm"},
					}
					hunks := slices.Clone(vm.CurrentDiff.Hunks)
					hunks[0].Lines = nil
					for i := range 90 {
						hunks[0].Lines = append(hunks[0].Lines, model.DiffLine{Kind: model.DiffContext, OldLine: i + 10, NewLine: i + 10, Text: "padding line"})
					}
					hunks = append(hunks, model.DiffHunk{Header: "@@ -120 +120 @@ next change", OldStart: 120, NewStart: 120,
						Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 120, Text: "Second hunk target"}}})
					vm.CurrentDiff.Hunks = hunks
					snapshot := ui.NewSignal(&vm)
					set := func(f func(*ViewModel)) {
						next := *snapshot.Peek()
						f(&next)
						snapshot.Set(&next)
					}
					var toggles, stages int
					act := Actions{
						ToggleIgnoreWhitespace: func() { toggles++; set(func(vm *ViewModel) { vm.IgnoreWhitespace = !vm.IgnoreWhitespace }) },
						StageHunk:              func(model.DiffHunk, bool) { stages++ },
					}
					tester := ui.NewTester(func() { LiveRoot(snapshot, act, nil) }, float32(size[0]), float32(size[1]))
					check := func(labels ...string) {
						t.Helper()
						for _, label := range labels {
							r, ok := tester.Find(label)
							if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > float32(size[0])+.1 || r.Y+r.H > float32(size[1])+.1 {
								t.Errorf("%q is missing or outside window: %+v", label, r)
							}
						}
					}
					check("Prev Change", "Next Change", "Ignore whitespace changes", "Show invisible characters", "Wrap lines", "Show fewer context lines", "Show more context lines", "Show entire file", "1/2", "Side-by-Side")
					breadcrumb, _ := tester.Find(vm.CurrentDiff.Path)
					for _, label := range []string{"1/2", "Next Change"} {
						r, _ := tester.Find(label)
						if r.Y < breadcrumb.Y+breadcrumb.H {
							t.Errorf("%s should be below the file header: %+v, breadcrumb=%+v", label, r, breadcrumb)
						}
					}
					for _, label := range []string{"Ignore whitespace changes", "Side-by-Side"} {
						r, _ := tester.Find(label)
						if r.Y < breadcrumb.Y || r.Y+r.H > breadcrumb.Y+breadcrumb.H {
							t.Errorf("%s should sit inside the file header row: %+v, breadcrumb=%+v", label, r, breadcrumb)
						}
					}
					v6Click(t, tester, "Next Change")
					check("2/2")
					if !tester.HasText("Second hunk target") {
						t.Fatal("next button did not scroll to the second hunk")
					}
					v6Click(t, tester, "Prev Change")
					check("1/2")
					if !tester.HasText("padding line") {
						t.Fatal("previous button did not scroll to the first hunk")
					}
					v6Click(t, tester, "Ignore whitespace changes")
					if toggles != 1 || !snapshot.Peek().IgnoreWhitespace {
						t.Fatal("whitespace toggle did not update")
					}

					set(func(vm *ViewModel) {
						vm.CurrentDiff = &model.FileDiff{Kind: model.DiffKindImage, Path: "graphics/cover.png", Status: "M",
							Image: &model.ImageDiff{Old: side, New: side, DiffPNG: pngData.Bytes(), TotalPixels: 4, ChangedPixels: 1, ChangedPercent: 25}}
					})
					awaitRendered(t, tester, "Onion Skin")
					check("Before", "After", "Side-by-Side", "Onion Skin", "Pixel Diff", "25.00% changed")
					v6Click(t, tester, "Onion Skin")
					check("After opacity", "After 50%", "Before image", "After image")
					v6Click(t, tester, "Pixel Diff")
					check("1 of 4 pixels changed", "Pixel difference image")

					set(func(vm *ViewModel) {
						vm.CurrentDiff = &model.FileDiff{Kind: model.DiffKindTable, Path: "config.csv", Status: "M", Hunks: hunks[:1],
							Table: &model.TableDiff{Sheets: []model.TableSheetDiff{
								{Name: "Untouched", Status: "="},
								{Name: "Items", Status: "M", HeaderMode: "mova", KeyColumn: "id", Modified: 1,
									Columns: []model.TableColumn{{Name: "Name", ColumnDesc: "string"}, {Name: "Qty"}, {Name: "New Field", Status: "A"}},
									Rows:    []model.TableRow{{Key: "101", OldRow: 5, NewRow: 5, Status: "M", Cells: []model.TableCell{{Old: "Before", New: "After", Changed: true}, {New: "1"}, {New: "2"}}}, {Key: "102", OldRow: 6, NewRow: 6, Status: "=", Cells: []model.TableCell{{New: "Unchanged row"}, {New: "1"}, {New: "2"}}}}},
							}}}
					})
					tester.Frame()
					check("Raw Text", "Items  ~", "Changed Only", "Mova 4-row", "Key: id", "Before", "After", "Name", "H2", "string")
					if tester.HasExactText("Unchanged row") {
						t.Fatal("changed-only table shows an unchanged row")
					}
					v6Click(t, tester, "Changed Only")
					check("Unchanged row")
					v6Click(t, tester, "Raw Text")
					check("Stage Hunk")
					v6Click(t, tester, "Stage Hunk")
					if stages != 1 {
						t.Fatal("raw view did not expose hunk staging")
					}

					set(func(vm *ViewModel) { vm.SettingsOpen, vm.SettingsTab = true, SettingsWorkflowDiff })
					tester.Frame()
					if panel, ok := tester.AccessByRole(ui.RoleDialog, "Settings"); ok {
						tester.Scroll(ui.Point{X: panel.Bounds.X + panel.Bounds.W - 30, Y: panel.Bounds.Y + panel.Bounds.H/2}, 0, 1200)
					}
					check("Default Editor", "Additional Editors", "Antigravity IDE", "Visual Studio Code", "Sublime Text")
					v6Click(t, tester, "Zed")
					field, ok := tester.AccessByRole(ui.RoleTextField, "Default Editor")
					if !ok || field.Value != "Zed" {
						t.Fatalf("quick pick did not set editor draft: %+v", field)
					}
				})
			}
		}
	}
}

func TestDeleteConfirmDialogsEnter(t *testing.T) {
	t.Run("discard-enter-and-cancel", func(t *testing.T) {
		vm := sampleViewModel()
		vm.DiscardConfirmPaths = []string{"cmd/grove-gui/views/diffview.go"}
		var confirmed, cancelled int
		tester := ui.NewTester(func() {
			Root(vm, Actions{
				ConfirmDiscard: func() { confirmed++ },
				CancelDiscard:  func() { cancelled++ },
			})
		}, 960, 600)
		tester.Key(0, ui.KeyEnter)
		if confirmed != 1 || cancelled != 0 {
			t.Fatalf("Enter on discard dialog: confirmed=%d cancelled=%d, want 1/0", confirmed, cancelled)
		}
		// Shift+Tab moves from Discard Changes to Cancel; Enter must cancel, not confirm.
		tester.Key(ui.Shift, ui.KeyTab)
		tester.Key(0, ui.KeyEnter)
		if confirmed != 1 || cancelled != 1 {
			t.Fatalf("Enter on focused Cancel: confirmed=%d cancelled=%d, want 1/1", confirmed, cancelled)
		}
	})

	t.Run("remove-worktree-enter", func(t *testing.T) {
		vm := sampleViewModel()
		vm.WorktreeModalOpen = true
		vm.WorktreeModalMode = "remove"
		vm.WorktreeTarget = &model.WorktreeInfo{Path: "/work/pineapple/wt", Branch: "feat/wt"}
		var calls int
		var gotForce bool
		tester := ui.NewTester(func() {
			Root(vm, Actions{
				ConfirmRemoveWorktree: func(force, _ bool) { calls++; gotForce = force },
			})
		}, 960, 600)
		tester.Key(0, ui.KeyEnter)
		if calls != 1 || gotForce {
			t.Fatalf("Enter on clean remove worktree: calls=%d force=%v", calls, gotForce)
		}

		vm.WorktreeTarget.IsDirty = true
		vm.WorktreeForceConfirm = true
		calls, gotForce = 0, false
		var closed int
		tester2 := ui.NewTester(func() {
			Root(vm, Actions{
				ConfirmRemoveWorktree: func(force, _ bool) { calls++; gotForce = force },
				CloseWorktreeModal:    func() { closed++ },
			})
		}, 960, 600)
		tester2.Key(0, ui.KeyEnter)
		if calls != 0 || closed != 0 {
			t.Fatalf("Enter before checking Force remove: calls=%d closed=%d", calls, closed)
		}
		tester2.Key(0, ui.KeySpace)
		tester2.Key(0, ui.KeyEnter)
		if calls != 1 || !gotForce {
			t.Fatalf("Space+Enter on Force remove: calls=%d force=%v", calls, gotForce)
		}
	})

	t.Run("action-delete-dialogs-enter", func(t *testing.T) {
		branch := model.BranchInfo{Name: "topic", FullRef: "refs/heads/topic"}
		tag := model.TagInfo{Name: "v1.0"}
		stash := model.StashItem{Ref: "stash@{0}", Message: "wip"}

		// Delete branch: safe Enter, then unmerged blocks Enter until Force checked.
		vm := sampleViewModel()
		vm.ActionDialog = &ActionDialog{ID: 1, Kind: ActionDeleteBranch, Target: branch, Base: branch.FullRef}
		snap := ui.NewSignal(&vm)
		var submitted []ActionInput
		var closed int
		tester := ui.NewTester(func() {
			LiveRoot(snap, Actions{
				SubmitActionDialog: func(_ uint64, in ActionInput) { submitted = append(submitted, in) },
				CloseActionDialog:  func() { closed++ },
			}, nil)
		}, 960, 600)
		tester.Key(0, ui.KeyEnter)
		if len(submitted) != 1 || submitted[0].Option || closed != 0 {
			t.Fatalf("Enter on safe delete branch: submitted=%+v closed=%d", submitted, closed)
		}

		unmerged := vm
		unmerged.ActionDialog = &ActionDialog{ID: 1, Kind: ActionDeleteBranch, Target: branch, Base: branch.FullRef, Unmerged: true}
		snap.Set(&unmerged)
		tester.Frame()
		tester.Key(0, ui.KeyEnter)
		if len(submitted) != 1 || closed != 0 {
			t.Fatalf("Enter before Force delete branch: submitted=%+v closed=%d", submitted, closed)
		}
		tester.Key(0, ui.KeySpace)
		tester.Key(0, ui.KeyEnter)
		if len(submitted) != 2 || !submitted[1].Option || submitted[1].DeleteRemote {
			t.Fatalf("Space+Enter on Force delete branch: submitted=%+v", submitted)
		}
		if _, found := tester.Find("Also delete remote branch"); found {
			t.Fatal("local-only branch unexpectedly showed remote branch checkbox")
		}

		// Delete branch with matching remote: shows checkbox, preserves selection across unmerged transition.
		remoteBranch := model.BranchInfo{Name: "feat/remote", FullRef: "refs/heads/feat/remote", Upstream: "origin/feat/remote", UpstreamRef: "refs/remotes/origin/feat/remote"}
		withRemote := vm
		withRemote.ActionDialog = &ActionDialog{ID: 10, Kind: ActionDeleteBranch, Target: remoteBranch, Base: remoteBranch.FullRef}
		snap.Set(&withRemote)
		tester.Frame()
		if err := tester.Click("Also delete remote branch 'origin/feat/remote'"); err != nil {
			t.Fatalf("click remote branch checkbox: %v", err)
		}
		tester.Key(0, ui.KeyEnter)
		if len(submitted) != 3 || submitted[2].Option || !submitted[2].DeleteRemote {
			t.Fatalf("Enter after remote branch toggle: submitted=%+v", submitted)
		}
		withRemoteUnmerged := withRemote
		withRemoteUnmerged.ActionDialog = &ActionDialog{ID: 10, Kind: ActionDeleteBranch, Target: remoteBranch, Base: remoteBranch.FullRef, Unmerged: true}
		snap.Set(&withRemoteUnmerged)
		tester.Frame()
		tester.Key(0, ui.KeySpace)
		tester.Key(0, ui.KeyEnter)
		if len(submitted) != 4 || !submitted[3].Option || !submitted[3].DeleteRemote {
			t.Fatalf("Space+Enter on unmerged remote branch: submitted=%+v", submitted)
		}

		// Delete tag: Enter confirms, and toggling remote checkbox + Enter confirms with Option=true.
		next := vm
		next.ActionDialog = &ActionDialog{ID: 2, Kind: ActionDeleteTag, Tag: tag}
		snap.Set(&next)
		tester.Frame()
		tester.Key(0, ui.KeyEnter)
		if len(submitted) != 5 || submitted[4].Option {
			t.Fatalf("Enter on delete tag: submitted=%+v", submitted)
		}
		if err := tester.Click("Also delete from origin"); err != nil {
			t.Fatalf("click remote tag checkbox: %v", err)
		}
		tester.Key(0, ui.KeyEnter)
		if len(submitted) != 6 || !submitted[5].Option {
			t.Fatalf("Enter after remote tag toggle: submitted=%+v", submitted)
		}

		// Drop stash: Enter confirms immediately.
		drop := vm
		drop.ActionDialog = &ActionDialog{ID: 3, Kind: ActionDropStash, Stash: stash}
		snap.Set(&drop)
		tester.Frame()
		tester.Key(0, ui.KeyEnter)
		if len(submitted) != 7 || closed != 0 {
			t.Fatalf("Enter on drop stash: submitted=%+v closed=%d", submitted, closed)
		}
	})
}

func TestWorkingFolderSelectDoubleClickAndBackspace(t *testing.T) {
	vm := sampleViewModel()
	snapshot := ui.NewSignal(&vm)
	var actions []string
	act := Actions{
		SelectFile: func(path string, staged bool) {
			next := *snapshot.Peek()
			next.SelectedFilePath, next.SelectedFileStaged = path, staged
			next.SelectedFolderPath, next.SelectedFolderStaged = "", false
			snapshot.Set(&next)
		},
		SelectFolder: func(dir string, staged bool) {
			next := *snapshot.Peek()
			next.SelectedFilePath, next.SelectedFileStaged, next.CurrentDiff = "", false, nil
			next.SelectedFolderPath, next.SelectedFolderStaged = dir, staged
			snapshot.Set(&next)
		},
		StageFolder:             func(dir string) { actions = append(actions, "stage:"+dir) },
		UnstageFolder:           func(dir string) { actions = append(actions, "unstage:"+dir) },
		RequestDiscard:          func(path string) { actions = append(actions, "discard-file:"+path) },
		RequestDiscardFolder:    func(dir string) { actions = append(actions, "discard-folder:"+dir) },
		OpenRemoveWorktreeModal: func(model.WorktreeInfo) { actions = append(actions, "remove-worktree") },
	}
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 960, 600)

	doubleClickLabel := func(label string) {
		t.Helper()
		r, ok := tester.Find(label)
		if !ok {
			t.Fatalf("missing %q", label)
		}
		pt := r.Center()
		tester.PressButton(pt, 0, 1)
		tester.ReleaseButton(pt, 0)
		tester.PressButton(pt, 0, 2)
		tester.ReleaseButton(pt, 0)
	}

	// Select unstaged folder: clears previous file selection, does not collapse, Backspace/Delete/⇧⌘D discard folder, ⌘S stages folder.
	if err := tester.Click("Folder cmd"); err != nil {
		t.Fatal(err)
	}
	cur := snapshot.Peek()
	if cur.SelectedFolderPath != "cmd" || cur.SelectedFolderStaged || cur.SelectedFilePath != "" {
		t.Fatalf("after clicking Folder cmd: folder=%q staged=%t file=%q", cur.SelectedFolderPath, cur.SelectedFolderStaged, cur.SelectedFilePath)
	}
	if !tester.HasExactText("diffview.go") {
		t.Fatal("clicking unstaged folder body unexpectedly collapsed it")
	}
	tester.Key(0, ui.KeyBackspace)
	tester.Key(0, ui.KeyDelete)
	tester.Key(ui.Cmd|ui.Shift, ui.KeyD)
	tester.Key(ui.Cmd, ui.KeyS)
	want := []string{"discard-folder:cmd", "discard-folder:cmd", "discard-folder:cmd", "stage:cmd"}
	if !slices.Equal(actions, want) {
		t.Fatalf("unstaged folder shortcuts = %v, want %v", actions, want)
	}

	// Double-click unstaged folder: stages folder without collapsing.
	actions = nil
	doubleClickLabel("Folder cmd")
	if !slices.Equal(actions, []string{"stage:cmd"}) {
		t.Fatalf("double-click unstaged folder = %v, want [stage:cmd]", actions)
	}
	if !tester.HasExactText("diffview.go") {
		t.Fatal("double-clicking unstaged folder collapsed it")
	}

	// Chevron still collapses; double-clicking collapsed folder stages without expanding.
	if err := tester.Click("Collapse folder cmd"); err != nil {
		t.Fatal(err)
	}
	if tester.HasExactText("diffview.go") {
		t.Fatal("chevron did not collapse unstaged folder")
	}
	actions = nil
	doubleClickLabel("Folder cmd")
	if !slices.Equal(actions, []string{"stage:cmd"}) {
		t.Fatalf("double-click collapsed unstaged folder = %v, want [stage:cmd]", actions)
	}
	if tester.HasExactText("diffview.go") {
		t.Fatal("double-clicking collapsed unstaged folder expanded it")
	}

	// Select & double-click staged folder: Backspace does not discard or remove worktree; ⌘S and double-click unstage without collapsing.
	actions = nil
	if err := tester.Click("Folder internal"); err != nil {
		t.Fatal(err)
	}
	cur = snapshot.Peek()
	if cur.SelectedFolderPath != "internal" || !cur.SelectedFolderStaged || cur.SelectedFilePath != "" {
		t.Fatalf("after clicking Folder internal: folder=%q staged=%t file=%q", cur.SelectedFolderPath, cur.SelectedFolderStaged, cur.SelectedFilePath)
	}
	if !tester.HasExactText("parser.go") {
		t.Fatal("clicking staged folder body unexpectedly collapsed it")
	}
	tester.Key(0, ui.KeyBackspace)
	tester.Key(ui.Cmd|ui.Shift, ui.KeyD)
	tester.Key(ui.Cmd, ui.KeyS)
	if !slices.Equal(actions, []string{"unstage:internal"}) {
		t.Fatalf("staged folder shortcuts = %v, want [unstage:internal]", actions)
	}
	actions = nil
	doubleClickLabel("Folder internal")
	if !slices.Equal(actions, []string{"unstage:internal"}) {
		t.Fatalf("double-click staged folder = %v, want [unstage:internal]", actions)
	}
	if !tester.HasExactText("parser.go") {
		t.Fatal("double-clicking staged folder collapsed it")
	}
}

func TestChangesMultiSelectKeyboardAndContextMenu(t *testing.T) {
	vm := sampleViewModel()
	vm.Changes = []model.FileChange{
		{Path: "cmd/a.go", Status: "M", Staged: false},
		{Path: "cmd/b.go", Status: "M", Staged: false},
		{Path: "README.md", Status: "M", Staged: false},
		{Path: "internal/x.go", Status: "M", Staged: true},
		{Path: "internal/y.go", Status: "M", Staged: true},
	}
	vm.SelectedFilePath, vm.SelectedFileStaged, vm.CurrentDiff = "", false, nil
	snapshot := ui.NewSignal(&vm)
	var actions []string
	var copiedLabels []string

	setSel := func(files, folders []string, staged bool, lead string) {
		next := *snapshot.Peek()
		next.SelectedFilePath, next.SelectedFileStaged = "", false
		next.SelectedFolderPath, next.SelectedFolderStaged = "", false
		next.SelectedChangeFiles, next.SelectedChangeFolders, next.SelectedChangeStaged = nil, nil, false
		if len(files) == 1 && len(folders) == 0 {
			next.SelectedFilePath, next.SelectedFileStaged = files[0], staged
		} else if len(files) == 0 && len(folders) == 1 {
			next.SelectedFolderPath, next.SelectedFolderStaged = folders[0], staged
		} else if len(files) > 0 || len(folders) > 0 {
			next.SelectedChangeFiles, next.SelectedChangeFolders, next.SelectedChangeStaged = slices.Clone(files), slices.Clone(folders), staged
			next.SelectedFilePath, next.SelectedFileStaged = lead, staged
		}
		snapshot.Set(&next)
	}
	act := Actions{
		SelectFile: func(path string, staged bool) {
			setSel([]string{path}, nil, staged, path)
		},
		SelectFolder: func(dir string, staged bool) {
			setSel(nil, []string{dir}, staged, "")
		},
		SetChangeSelection: setSel,
		StageFile:          func(path string) { actions = append(actions, "stage:"+path) },
		UnstageFile:        func(path string) { actions = append(actions, "unstage:"+path) },
		StageFiles:         func(paths []string) { actions = append(actions, "stage-many:"+strings.Join(paths, ",")) },
		UnstageFiles:       func(paths []string) { actions = append(actions, "unstage-many:"+strings.Join(paths, ",")) },
		StageFolder:        func(dir string) { actions = append(actions, "stage-dir:"+dir) },
		UnstageFolder:      func(dir string) { actions = append(actions, "unstage-dir:"+dir) },
		RequestDiscard:     func(path string) { actions = append(actions, "discard:"+path) },
		RequestDiscardFiles: func(paths []string, label string) {
			actions = append(actions, "discard-many:"+label+":"+strings.Join(paths, ","))
		},
		ShowCopied: func(label string) { copiedLabels = append(copiedLabels, label) },
	}
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 1100, 700)

	// Click an unstaged row, then Cmd+A selects all unstaged files & folders.
	if err := tester.Click("a.go"); err != nil {
		t.Fatal(err)
	}
	tester.Key(ui.Cmd, ui.KeyA)
	cur := snapshot.Peek()
	paths, staged, _ := cur.ResolveSelectedChangeFiles()
	if staged || !slices.Equal(paths, []string{"cmd/a.go", "cmd/b.go", "README.md"}) {
		t.Fatalf("after Unstaged Cmd+A: staged=%t paths=%v", staged, paths)
	}

	// Space, Cmd+S, Backspace, and Cmd+C operate on the multi-selection.
	tester.Key(0, ui.KeySpace)
	tester.Key(ui.Cmd, ui.KeyS)
	tester.Key(0, ui.KeyBackspace)
	tester.Command("copy")
	want := []string{
		"stage-many:cmd/a.go,cmd/b.go,README.md",
		"stage-many:cmd/a.go,cmd/b.go,README.md",
		"discard-many:Selected Files:cmd/a.go,cmd/b.go,README.md",
	}
	if !slices.Equal(actions, want) {
		t.Fatalf("multi-select actions = %v, want %v", actions, want)
	}
	if got := tester.Clipboard(); got != "cmd/a.go\ncmd/b.go\nREADME.md" {
		t.Fatalf("clipboard after Cmd+C = %q", got)
	}

	// Right-click inside multi-selection shows batch menu; right-click unselected file switches selection.
	if err := tester.RightClick("a.go"); err != nil {
		t.Fatal(err)
	}
	wantMenu := []string{"Stage 3 Files", "Discard 3 Files…", "-", "Copy Relative Paths"}
	if got := tester.Menu(); !slices.Equal(got, wantMenu) {
		t.Fatalf("batch context menu = %v, want %v", got, wantMenu)
	}
	tester.CloseMenu()

	// Cmd+Click toggles b.go out of selection; Shift+Click selects a range.
	if err := tester.Click("a.go"); err != nil {
		t.Fatal(err)
	}
	rB, ok := tester.Find("b.go")
	if !ok {
		t.Fatal("missing b.go")
	}
	tester.HoldModifiers(ui.Cmd)
	tester.ClickAt(rB.Center())
	tester.HoldModifiers(0)
	paths, _, _ = snapshot.Peek().ResolveSelectedChangeFiles()
	if !slices.Equal(paths, []string{"cmd/a.go", "cmd/b.go"}) {
		t.Fatalf("after Cmd+Click b.go: paths=%v", paths)
	}
	// Right-clicking unselected README.md switches selection to README.md and opens single-file menu.
	if err := tester.RightClick("README.md"); err != nil {
		t.Fatal(err)
	}
	if items := tester.Menu(); !slices.Contains(items, "Stage") || slices.Contains(items, "Stage 2 Files") {
		t.Fatalf("unselected right-click menu = %v", items)
	}
	if snapshot.Peek().SelectedFilePath != "README.md" || snapshot.Peek().HasMultiChangeSelection() {
		t.Fatalf("right-click did not switch selection to README.md: %+v", snapshot.Peek().SelectedChangeFiles)
	}
	tester.CloseMenu()

	// Keyboard arrows: Up/Down navigate, Shift+Up extends, Left collapses folder, Right expands folder.
	if err := tester.Click("Folder cmd"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyDown)
	if snapshot.Peek().SelectedFilePath != "cmd/a.go" {
		t.Fatalf("Down from Folder cmd selected %q, want cmd/a.go", snapshot.Peek().SelectedFilePath)
	}
	tester.Key(ui.Shift, ui.KeyDown)
	paths, _, _ = snapshot.Peek().ResolveSelectedChangeFiles()
	if !slices.Equal(paths, []string{"cmd/a.go", "cmd/b.go"}) {
		t.Fatalf("Shift+Down from a.go = %v, want [cmd/a.go cmd/b.go]", paths)
	}
	tester.Key(0, ui.KeyLeft)
	if snapshot.Peek().SelectedFolderPath != "cmd" {
		t.Fatalf("Left from child file selected folder=%q, want cmd", snapshot.Peek().SelectedFolderPath)
	}
	tester.Key(0, ui.KeyLeft)
	if tester.HasExactText("a.go") {
		t.Fatal("Left on expanded Folder cmd did not collapse it")
	}
	tester.Key(0, ui.KeyRight)
	if !tester.HasExactText("a.go") {
		t.Fatal("Right on collapsed Folder cmd did not expand it")
	}

	// Staged: click empty area below rows to focus Staged pane, then Edit->Select All selects all staged files.
	actions = nil
	setSel(nil, nil, false, "")
	rY, ok := tester.Find("y.go")
	if !ok {
		t.Fatal("missing y.go")
	}
	tester.ClickAt(ui.Point{X: rY.Center().X, Y: rY.Y + rY.H + 40})
	tester.Command("selectAll")
	paths, staged, _ = snapshot.Peek().ResolveSelectedChangeFiles()
	if !staged || !slices.Equal(paths, []string{"internal/x.go", "internal/y.go"}) {
		t.Fatalf("after Staged empty-space click + selectAll: staged=%t paths=%v", staged, paths)
	}
	tester.Key(0, ui.KeyBackspace)
	tester.Key(0, ui.KeySpace)
	if !slices.Equal(actions, []string{"unstage-many:internal/x.go,internal/y.go"}) {
		t.Fatalf("Staged multi-select Space/Backspace = %v, want only unstage-many", actions)
	}

	// Commit Subject text input keeps native Cmd+A without hijacking Changes selection.
	if err := tester.Click("Commit subject"); err != nil {
		t.Fatal(err)
	}
	tester.Type("hello")
	tester.Command("selectAll")
	if got := tester.TextInputState(); got.Start != 0 || got.End != len(got.Text) || got.End < 5 {
		t.Fatalf("Cmd+A in Commit subject did not select all text: %+v", got)
	}
}

func TestOtherListsKeyboardNavigationAndCopy(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.Commits = []model.CommitItem{
		{Hash: "1111111111111111111111111111111111111111", Subject: "First commit"},
		{Hash: "2222222222222222222222222222222222222222", Subject: "Second commit"},
	}
	vm.SelectedCommitHash = vm.Commits[0].Hash
	vm.Branches = []model.BranchInfo{
		{Name: "main", FullRef: "refs/heads/main", HeadSHA: vm.Commits[0].Hash, IsCurrent: true},
		{Name: "topic", FullRef: "refs/heads/topic", HeadSHA: vm.Commits[1].Hash},
	}
	vm.HighlightedRef = "refs/heads/main"
	vm.Groups = []GroupSection{{
		Name: "Work",
		Repos: []model.RepoSummary{
			{
				Name: "alpha", Path: "/tmp/alpha", Branch: "main",
				Worktrees: []model.WorktreeInfo{
					{Path: "/tmp/alpha", Branch: "main", IsMain: true},
					{Path: "/tmp/alpha-wt", Branch: "feat"},
				},
			},
			{Name: "beta", Path: "/tmp/beta", Branch: "main"},
		},
	}}
	vm.SelectedRepoPath = "/tmp/alpha"
	vm.SelectedWorktreePath = "/tmp/alpha"
	vm.ExpandedRepos = map[string]bool{}
	snapshot := ui.NewSignal(&vm)
	var toggledRepo string
	act := Actions{
		SelectCommit: func(hash string) {
			next := *snapshot.Peek()
			next.SelectedCommitHash = hash
			snapshot.Set(&next)
		},
		JumpToRef: func(ref, _ string) {
			next := *snapshot.Peek()
			next.HighlightedRef = ref
			snapshot.Set(&next)
		},
		SelectRepo: func(path string) {
			next := *snapshot.Peek()
			next.SelectedRepoPath, next.SelectedWorktreePath = path, path
			snapshot.Set(&next)
		},
		ToggleRepoExpand: func(path string) {
			toggledRepo = path
			next := *snapshot.Peek()
			next.ExpandedRepos = maps.Clone(next.ExpandedRepos)
			next.ExpandedRepos[path] = !next.ExpandedRepos[path]
			snapshot.Set(&next)
		},
	}
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 1280, 760)

	// Commit list: Down moves to Second commit; Cmd+C copies SHA.
	if err := tester.Click("First commit"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyDown)
	if snapshot.Peek().SelectedCommitHash != vm.Commits[1].Hash {
		t.Fatalf("Down in commit list = %q, want %q", snapshot.Peek().SelectedCommitHash, vm.Commits[1].Hash)
	}
	tester.Command("copy")
	if got := tester.Clipboard(); got != vm.Commits[1].Hash {
		t.Fatalf("Cmd+C in commit list copied %q, want %q", got, vm.Commits[1].Hash)
	}

	// Repo Explorer: Down moves to topic; Cmd+C copies ref name.
	if err := tester.Click("Branch main"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyDown)
	if snapshot.Peek().HighlightedRef != "refs/heads/topic" {
		t.Fatalf("Down in repo explorer = %q, want refs/heads/topic", snapshot.Peek().HighlightedRef)
	}
	tester.Command("copy")
	if got := tester.Clipboard(); got != "topic" {
		t.Fatalf("Cmd+C in repo explorer copied %q, want topic", got)
	}

	// Sidebar: Right expands alpha worktrees, Down moves to beta/worktree, Left collapses.
	if err := tester.Click("Repository alpha"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyRight)
	if toggledRepo != "/tmp/alpha" || !snapshot.Peek().ExpandedRepos["/tmp/alpha"] {
		t.Fatalf("Right on sidebar repo did not expand worktrees: toggled=%q expanded=%v", toggledRepo, snapshot.Peek().ExpandedRepos)
	}
	tester.Key(0, ui.KeyLeft)
	if snapshot.Peek().ExpandedRepos["/tmp/alpha"] {
		t.Fatal("Left on expanded sidebar repo did not collapse worktrees")
	}
	tester.Key(0, ui.KeyDown)
	if snapshot.Peek().SelectedRepoPath != "/tmp/beta" {
		t.Fatalf("Down in sidebar = %q, want /tmp/beta", snapshot.Peek().SelectedRepoPath)
	}
}

func TestTableDiffMovaHeadersWidthsAndInspector(t *testing.T) {
	oldLong := "Deals 150% fire damage to all enemies in a wide 6-meter cone and applies Burning for 4 seconds."
	newLong := "Deals 220% fire damage to all enemies in a wide 8-meter cone and applies Severe Burning for 6 seconds."
	sheet := model.TableSheetDiff{
		Name: "SkillConfig", Status: "M", HeaderMode: "mova", KeyColumn: "id", Modified: 1,
		Columns: []model.TableColumn{
			{Name: "id", ColumnDesc: "int\n编号\nall", HeaderRows: []string{"id", "int", "编号", "all"}, OldHeaderRows: []string{"id", "int", "编号", "all"}},
			{Name: "atk_ratio", ColumnDesc: "float\n攻击力加成\nclient", HeaderRows: []string{"atk_ratio", "float", "攻击力加成", "client"}, OldHeaderRows: []string{"atk_ratio", "float", "攻击力加成", "client"}},
			{Name: "desc_zh", ColumnDesc: "string\n技能详细描述\nclient", HeaderRows: []string{"desc_zh", "string", "技能详细描述", "client"}, OldHeaderRows: []string{"desc_zh", "string", "技能详细描述", "client"}},
			{Name: "unused_col", ColumnDesc: "int\n保留字段\nserver", HeaderRows: []string{"unused_col", "int", "保留字段", "server"}, OldHeaderRows: []string{"unused_col", "int", "保留字段", "server"}},
		},
		Rows: []model.TableRow{
			{Key: "1001", OldRow: 5, NewRow: 5, Status: "M", Cells: []model.TableCell{
				{Old: "1001", New: "1001"},
				{Old: "1.5", New: "2.2", Changed: true},
				{Old: oldLong, New: newLong, Changed: true},
				{Old: "0", New: "0"},
			}},
		},
	}

	// Verify content-aware initial column widths give long columns more width than compact ID columns.
	_, widths := computeTableColumnWidths(&sheet, []int{0, 1, 2, 3}, []*model.TableRow{&sheet.Rows[0]}, 12)
	if widths[2] <= widths[0]+100 {
		t.Fatalf("expected long desc_zh column to be much wider than id column: id=%v desc_zh=%v", widths[0], widths[2])
	}

	var copied []string
	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			tableSheetView(theme.Dark(), &sheet, ViewModel{}, Actions{
				ShowCopied: func(label string) { copied = append(copied, label) },
			})
		})
	}, 1200, 720)

	// All 4 Mova header rows + sticky subtitles + stacked Before/After are immediately visible.
	for _, want := range []string{"H2", "H3", "H4", "攻击力加成", "技能详细描述", "client", "server", "1.5", "2.2", "4-Row Header", "Changed Cols (2/4)"} {
		if !tester.HasText(want) {
			t.Fatalf("expected Mova table to show %q", want)
		}
	}

	// Toggling 4-Row Header hides H2/H3/H4 rows; toggling again restores them.
	if err := tester.Click("4-Row Header"); err != nil {
		t.Fatal(err)
	}
	if tester.HasExactText("H2") || tester.HasExactText("H4") {
		t.Fatal("toggling 4-Row Header off did not hide extra header rows")
	}
	if err := tester.Click("4-Row Header"); err != nil {
		t.Fatal(err)
	}
	if !tester.HasExactText("H4") {
		t.Fatal("toggling 4-Row Header back on did not restore H4")
	}

	// Toggling Changed Cols hides untouched columns (unused_col / 保留字段) while keeping changed ones.
	if err := tester.Click("Changed Cols (2/4)"); err != nil {
		t.Fatal(err)
	}
	if tester.HasText("unused_col") || tester.HasText("保留字段") {
		t.Fatal("Changed Cols did not hide unchanged column unused_col")
	}
	if !tester.HasText("atk_ratio") || !tester.HasText("desc_zh") {
		t.Fatal("Changed Cols hid a changed column")
	}

	// Clicking a modified cell opens the docked Cell Inspector with full 4-row header + Before/After + Copy buttons.
	if err := tester.Click(oldLong); err != nil {
		t.Fatalf("click modified long cell: %v", err)
	}
	for _, want := range []string{"H1: desc_zh", "H2: string", "H3: 技能详细描述", "H4: client", "Before", "After", "Copy Old", "Copy New"} {
		if !tester.HasText(want) {
			t.Fatalf("cell inspector missing %q", want)
		}
	}
	if err := tester.Click("Copy Old"); err != nil {
		t.Fatal(err)
	}
	if got := tester.Clipboard(); got != oldLong {
		t.Fatalf("Copy Old clipboard = %q, want %q", got, oldLong)
	}
	if err := tester.Click("Copy New"); err != nil {
		t.Fatal(err)
	}
	if got := tester.Clipboard(); got != newLong {
		t.Fatalf("Copy New clipboard = %q, want %q", got, newLong)
	}
	if err := tester.Click("Close cell inspector"); err != nil {
		t.Fatal(err)
	}
	if tester.HasText("Copy Old") {
		t.Fatal("Close cell inspector did not dismiss the inspector")
	}

	// First-frame row height regression: stacked modified rows must not overlap before scrolling.
	multi := model.TableSheetDiff{
		Name: "Loot", Status: "M", HeaderMode: "mova", HeaderNameRow: 2, KeyColumn: "id", Modified: 3,
		Columns: []model.TableColumn{
			{Name: "id", HeaderRows: []string{"all", "int", "id", "编号"}},
			{Name: "rewards", HeaderRows: []string{"all", "Array(LootConfig)", "rewards", "奖励"}},
		},
		Rows: []model.TableRow{
			{Key: "1", OldRow: 5, NewRow: 5, Status: "M", Cells: []model.TableCell{{Old: "1", New: "1"}, {Old: "old_row_1", New: "new_row_1", Changed: true}}},
			{Key: "2", OldRow: 6, NewRow: 6, Status: "M", Cells: []model.TableCell{{Old: "2", New: "2"}, {Old: "old_row_2", New: "new_row_2", Changed: true}}},
			{Key: "3", OldRow: 7, NewRow: 7, Status: "M", Cells: []model.TableCell{{Old: "3", New: "3"}, {Old: "old_row_3", New: "new_row_3", Changed: true}}},
		},
	}
	firstFrame := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			tableSheetView(theme.Dark(), &multi, ViewModel{}, Actions{})
		})
	}, 960, 600)
	if !firstFrame.HasText("H1") || !firstFrame.HasText("H2") || !firstFrame.HasText("H4") || !firstFrame.HasText("rewards") || !firstFrame.HasText("奖励") {
		t.Fatal("scope-first Mova table did not show H1/H2/H4 and field/description labels")
	}
	r1New, ok1 := firstFrame.Find("new_row_1")
	r2Old, ok2 := firstFrame.Find("old_row_2")
	r2New, ok3 := firstFrame.Find("new_row_2")
	r3Old, ok4 := firstFrame.Find("old_row_3")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("missing first-frame modified row bounds: %v %v %v %v", ok1, ok2, ok3, ok4)
	}
	if r1New.Y+r1New.H > r2Old.Y || r2New.Y+r2New.H > r3Old.Y {
		t.Fatalf("first-frame modified rows overlapped: r1New=%+v r2Old=%+v r2New=%+v r3Old=%+v", r1New, r2Old, r2New, r3Old)
	}

	// Regression: long unbroken cell values (no whitespace, e.g. '~'-delimited config arrays)
	// wrap to multiple lines inside the capped column width, so RowHeight(0) must measure the
	// wrapped height rather than the unbroken min-content width (which clips top & bottom).
	unbrokenHeader := "Array(VeryLongConfigLockConditionStructNameWithoutSpacesForTableWrapRegressionCheck)"
	unbroken1Old := "43_1~1200072~2202068~3203065~4205062~5205066~6204059~7200054~8201049~9200043~10200034"
	unbroken1New := "43_2~1200072~2202068~3203065~4205062~5205066~6204059~7200054~8201049~9200043~10200034"
	unbroken2Old := "43_3~1200072~2202068~3203065~4205062~5205066~6204059~7200054~8201049~9200043~10200034"
	unbroken2New := "43_4~1200072~2202068~3203065~4205062~5205066~6204059~7200054~8201049~9200043~10200034"
	unbrokenAdded := "43_9~1200072~2202068~3203065~4205062~5205066~6204059~7200054~8201049~9200043~10200034~11200055~12200066"
	unbrokenSheet := model.TableSheetDiff{
		Name: "Unlock", Status: "M", HeaderMode: "mova", HeaderNameRow: 0, KeyColumn: "id", Modified: 2, Added: 2,
		Columns: []model.TableColumn{
			{Name: "id", HeaderRows: []string{"all", "int", "id", "编号"}},
			{Name: "all (5)", HeaderRows: []string{"all (5)", unbrokenHeader, "unlock", "解锁条件"}},
		},
		Rows: []model.TableRow{
			{Key: "1", OldRow: 5, NewRow: 5, Status: "M", Cells: []model.TableCell{{Old: "1", New: "1"}, {Old: unbroken1Old, New: unbroken1New, Changed: true}}},
			{Key: "2", OldRow: 6, NewRow: 6, Status: "M", Cells: []model.TableCell{{Old: "2", New: "2"}, {Old: unbroken2Old, New: unbroken2New, Changed: true}}},
			{Key: "3", NewRow: 7, Status: "A", Cells: []model.TableCell{{New: "3", Changed: true}, {New: unbrokenAdded, Changed: true}}},
			{Key: "4", NewRow: 8, Status: "A", Cells: []model.TableCell{{New: "4", Changed: true}, {New: "tail_row", Changed: true}}},
		},
	}
	unbrokenFrame := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			tableSheetView(theme.Dark(), &unbrokenSheet, ViewModel{}, Actions{})
		})
	}, 960, 720)
	h2, okH2 := unbrokenFrame.Find(unbrokenHeader)
	h3, okH3 := unbrokenFrame.Find("unlock")
	h4, okH4 := unbrokenFrame.Find("解锁条件")
	u1Old, okU1Old := unbrokenFrame.Find(unbroken1Old)
	u1New, okU1New := unbrokenFrame.Find(unbroken1New)
	u2Old, okU2Old := unbrokenFrame.Find(unbroken2Old)
	u2New, okU2New := unbrokenFrame.Find(unbroken2New)
	u3Add, okU3Add := unbrokenFrame.Find(unbrokenAdded)
	u4Tail, okU4Tail := unbrokenFrame.Find("tail_row")
	if !okH2 || !okH3 || !okH4 || !okU1Old || !okU1New || !okU2Old || !okU2New || !okU3Add || !okU4Tail {
		t.Fatalf("missing unbroken row bounds: %v %v %v %v %v %v %v %v %v",
			okH2, okH3, okH4, okU1Old, okU1New, okU2Old, okU2New, okU3Add, okU4Tail)
	}
	// Each row's wrapped text must stay clear of the next row (at least cell padY*2 = 12 DIPs between adjacent rows).
	if h2.Y+h2.H+12 > h3.Y || h4.Y+h4.H+12 > u1Old.Y || u1New.Y+u1New.H+12 > u2Old.Y || u2New.Y+u2New.H+12 > u3Add.Y || u3Add.Y+u3Add.H+12 > u4Tail.Y {
		t.Fatalf("unbroken wrapped rows clipped/overlapped: h2=%+v h3=%+v h4=%+v u1Old=%+v u1New=%+v u2Old=%+v u2New=%+v u3Add=%+v u4Tail=%+v",
			h2, h3, h4, u1Old, u1New, u2Old, u2New, u3Add, u4Tail)
	}
}

func TestBranchDropPopoverFlowAndGuards(t *testing.T) {
	vm := sampleViewModel()
	vm.SelectedWorktree = &vm.SelectedRepo.Worktrees[0]
	vm.SelectedWorktreePath = vm.SelectedWorktree.Path
	vm.SelectedWorktree.Branch = "develop"
	vm.SelectedWorktree.IsDirty = false
	vm.Changes = nil
	vm.SelectedRepo.StagedCount, vm.SelectedRepo.UnstagedCount, vm.SelectedRepo.UntrackedCount = 0, 0, 0
	vm.SelectedRepo.Worktrees = append(vm.SelectedRepo.Worktrees, model.WorktreeInfo{
		Path: "/work/pineapple/wt-locked", Branch: "locked",
	})
	vm.Branches = []model.BranchInfo{
		{Name: "develop", FullRef: "refs/heads/develop", IsCurrent: true},
		{Name: "topic", FullRef: "refs/heads/topic"},
		{Name: "locked", FullRef: "refs/heads/locked"},
		{Name: "origin/main", FullRef: "refs/remotes/origin/main", IsRemote: true},
		{Name: "origin/dev", FullRef: "refs/remotes/origin/dev", IsRemote: true},
	}
	snap := ui.NewSignal(&vm)
	var merges, rebases [][2]string
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			MergeBranchInto:  func(src, dst string) { merges = append(merges, [2]string{src, dst}) },
			RebaseBranchOnto: func(src, onto string) { rebases = append(rebases, [2]string{src, onto}) },
		}, nil)
	}, 960, 600)

	findRow := func(label string) ui.Rect {
		t.Helper()
		r, ok := tester.Find(label)
		if !ok {
			t.Fatalf("missing row %q", label)
		}
		return r
	}

	dev := findRow("Branch develop")
	topic := findRow("Branch topic")
	locked := findRow("Branch locked")
	originMain := findRow("Branch origin/main")
	originDev := findRow("Branch origin/dev")

	// 1. Remote -> Remote drop is ignored (neither merge nor rebase is valid).
	tester.Drag(originMain.Center(), originDev.Center())
	if _, ok := tester.AccessByRole(ui.RolePopup, "Branch drop actions"); ok {
		t.Fatal("remote->remote drop should not open popover")
	}

	// 2. Local -> Local opens anchored popover beside target row, Escape dismisses.
	tester.Drag(dev.Center(), topic.Center())
	mergeRect, ok := tester.Find("Merge 'develop' into 'topic'")
	if !ok {
		t.Fatal("missing Merge action button in anchored popover")
	}
	if mergeRect.X < topic.X+topic.W {
		t.Fatalf("popover expected to open to the right of target row: merge=%+v target=%+v", mergeRect, topic)
	}
	if !tester.HasText("Switches to topic") {
		t.Fatal("expected inline switch hint on Merge row")
	}
	tester.Key(0, ui.KeyEscape)
	if _, ok := tester.AccessByRole(ui.RoleButton, "Merge 'develop' into 'topic'"); ok {
		t.Fatal("Escape did not close branch drop popover")
	}

	// 3. Keyboard shortcut 'R' triggers Rebase and closes popover.
	tester.Drag(dev.Center(), topic.Center())
	tester.Key(0, ui.KeyR)
	if len(rebases) != 1 || rebases[0] != [2]string{"refs/heads/develop", "refs/heads/topic"} {
		t.Fatalf("KeyR rebases = %+v", rebases)
	}
	if _, ok := tester.AccessByRole(ui.RoleButton, "Rebase 'develop' onto 'topic'"); ok {
		t.Fatal("popover stayed open after KeyR")
	}

	// 4. Arrow navigation (Down -> Down -> Enter) chooses Rebase; Down -> Enter chooses Merge.
	tester.Drag(dev.Center(), topic.Center())
	tester.Key(0, ui.KeyDown)
	tester.Key(0, ui.KeyEnter)
	if len(merges) != 1 || merges[0] != [2]string{"refs/heads/develop", "refs/heads/topic"} {
		t.Fatalf("Down+Enter merges = %+v", merges)
	}

	// 5. Remote -> Local disables Rebase ("Remote branch") and enables Merge.
	tester.Drag(originMain.Center(), topic.Center())
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Merge 'origin/main' into 'topic'"); !ok || btn.Disabled {
		t.Fatalf("remote->local Merge = %+v (ok=%v), want enabled", btn, ok)
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Rebase 'origin/main' onto 'topic'"); !ok || !btn.Disabled {
		t.Fatalf("remote->local Rebase = %+v (ok=%v), want disabled", btn, ok)
	}
	tester.Key(0, ui.KeyEscape)

	// 6. Local -> Remote disables Merge ("Remote branch") and enables Rebase.
	tester.Drag(dev.Center(), originMain.Center())
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Merge 'develop' into 'origin/main'"); !ok || !btn.Disabled {
		t.Fatalf("local->remote Merge = %+v (ok=%v), want disabled", btn, ok)
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Rebase 'develop' onto 'origin/main'"); !ok || btn.Disabled {
		t.Fatalf("local->remote Rebase = %+v (ok=%v), want enabled", btn, ok)
	}
	tester.Key(0, ui.KeyEscape)

	// 7. Worktree-held target disables Merge with short worktree basename.
	tester.Drag(dev.Center(), locked.Center())
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Merge 'develop' into 'locked'"); !ok || !btn.Disabled {
		t.Fatalf("worktree-held Merge = %+v (ok=%v), want disabled", btn, ok)
	}
	if !tester.HasText("Checked out in wt-locked") {
		t.Fatal("missing worktree basename hint for locked target")
	}
	tester.Key(0, ui.KeyEscape)

	// 8. Dirty working tree disables Merge (requires switch to topic) while keeping Rebase enabled (develop is current), and fits at 18px font.
	dirty := vm
	dirty.Changes = []model.FileChange{{Path: "dirty.go", Status: "M"}}
	dirty.UIFontSize = 18
	snap.Set(&dirty)
	tester.Frame()
	dev = findRow("Branch develop")
	topic = findRow("Branch topic")
	tester.Drag(dev.Center(), topic.Center())
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Merge 'develop' into 'topic'"); !ok || !btn.Disabled {
		t.Fatalf("dirty-tree Merge = %+v (ok=%v), want disabled", btn, ok)
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Rebase 'develop' onto 'topic'"); !ok || btn.Disabled {
		t.Fatalf("dirty-tree Rebase on current branch = %+v (ok=%v), want enabled", btn, ok)
	}
	if !tester.HasText("Commit or stash changes first") {
		t.Fatal("missing dirty working tree hint on Merge row")
	}
	rebaseRect, ok := tester.Find("Rebase 'develop' onto 'topic'")
	if !ok || rebaseRect.X+rebaseRect.W > 960 || rebaseRect.Y+rebaseRect.H > 600 {
		t.Fatalf("large-font popover clipped outside 960x600 window: %+v", rebaseRect)
	}
}

func TestMergeModalAndRememberedDialogDefaults(t *testing.T) {
	cfg := config.Default()
	cfg.UI.MergeStrategy = "no_ff"
	cfg.UI.CreateTagPush = true
	cfg.UI.SaveStashIncludeUntracked = true
	cfg.UI.NewBranchCheckout = false
	cfg.UI.CreateWorktreeNewBranch = false
	cfg.UI.GitFlowFinishDeleteBranch = false
	cfg.UI.GitFlowFinishCreateTag = false

	vm := sampleViewModel()
	vm.Config = cfg
	vm.MergeStrategy = model.MergeNoFF
	vm.UIFontSize = 18
	vm.SelectedWorktree = &vm.SelectedRepo.Worktrees[0]
	vm.SelectedWorktreePath = vm.SelectedWorktree.Path
	vm.SelectedWorktree.Branch = "develop"
	vm.SelectedWorktree.IsDirty = false
	vm.Changes = nil
	vm.SelectedRepo.StagedCount, vm.SelectedRepo.UnstagedCount, vm.SelectedRepo.UntrackedCount = 0, 0, 0
	vm.GitFlow = model.GitFlowConfig{Initialized: true, ProductionBranch: "main", DevelopBranch: "develop", ReleasePrefix: "release/", TagPrefix: "v"}
	vm.Branches = []model.BranchInfo{
		{Name: "develop", FullRef: "refs/heads/develop", IsCurrent: true},
		{Name: "topic", FullRef: "refs/heads/topic"},
	}

	snap := ui.NewSignal(&vm)
	var submitted ActionInput
	var worktreeNewBranch *bool
	worktreeBaseRef := "sentinel"
	publish := func(fn func(*ViewModel)) {
		next := *snap.Peek()
		fn(&next)
		snap.Set(&next)
	}
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			CloseActionDialog:  func() { publish(func(v *ViewModel) { v.ActionDialog = nil }) },
			SubmitActionDialog: func(_ uint64, in ActionInput) { submitted = in },
			CloseWorktreeModal: func() { publish(func(v *ViewModel) { v.WorktreeModalOpen = false }) },
			CreateWorktree: func(_, base, _ string, newBranch bool) {
				b := newBranch
				worktreeNewBranch = &b
				worktreeBaseRef = base
			},
		}, nil)
	}, 960, 600)

	// 1. MergeModal pre-selects remembered MergeNoFF, supports Enter submit, and fits at 18px font.
	publish(func(v *ViewModel) {
		v.ActionDialog = &ActionDialog{ID: 1, Kind: ActionMerge, Source: v.Branches[0], Target: v.Branches[1]}
	})
	tester.Frame()
	if !tester.HasText("Merge (--no-ff)") || !tester.HasText("Grove will switch to 'topic' before merging.") {
		t.Fatal("MergeModal did not pre-select MergeNoFF or show switch hint")
	}
	if r, ok := tester.Find("Merge (--no-ff)"); !ok || r.X+r.W > 960 || r.Y+r.H > 600 {
		t.Fatalf("MergeModal submit button clipped at 18px font: %+v", r)
	}
	tester.Key(0, ui.KeyEnter)
	if submitted.MergeStrategy != model.MergeNoFF {
		t.Fatalf("Enter in MergeModal submitted %+v, want MergeNoFF", submitted)
	}
	// Dirty tree disables non-FF-only merge into non-current branch, while FF-Only remains enabled.
	publish(func(v *ViewModel) { v.Changes = []model.FileChange{{Path: "dirty.go", Status: "M"}} })
	tester.Frame()
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Merge (--no-ff)"); !ok || !btn.Disabled {
		t.Fatalf("dirty switch Merge (--no-ff) = %+v (ok=%v), want disabled", btn, ok)
	}
	v6Click(t, tester, "Fast-Forward Only")
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Fast-Forward"); !ok || btn.Disabled {
		t.Fatalf("FF-Only into inactive branch with dirty tree = %+v (ok=%v), want enabled", btn, ok)
	}
	if !tester.HasText("Fast-forwards 'topic' without switching branches.") {
		t.Fatal("missing FF-Only no-switch note")
	}
	submitted = ActionInput{}
	v6Click(t, tester, "Fast-Forward")
	if submitted.MergeStrategy != model.MergeFFOnly {
		t.Fatalf("FF-Only submit = %+v, want MergeFFOnly", submitted)
	}

	// 2. CreateTagModal remembers CreateTagPush=true.
	publish(func(v *ViewModel) {
		v.Changes = nil
		v.ActionDialog = &ActionDialog{ID: 2, Kind: ActionCreateTag, Base: "refs/heads/develop"}
	})
	tester.Frame()
	if !tester.HasText("Create & Push") {
		t.Fatal("CreateTagModal did not restore remembered CreateTagPush=true")
	}
	v6Click(t, tester, "Tag name")
	tester.Type("v1.2.3")
	v6Click(t, tester, "Create & Push")
	if !submitted.Option || submitted.Text != "v1.2.3" {
		t.Fatalf("CreateTag submit = %+v, want Option=true", submitted)
	}

	// 3. NewBranch remembers NewBranchCheckout=false.
	publish(func(v *ViewModel) {
		v.ActionDialog = &ActionDialog{ID: 3, Kind: ActionNewBranch, Base: "refs/heads/develop"}
	})
	tester.Frame()
	v6Click(t, tester, "feature/my-branch")
	tester.Type("feat/remembered")
	v6Click(t, tester, "Create Branch")
	if submitted.Option || submitted.Text != "feat/remembered" {
		t.Fatalf("NewBranch submit = %+v, want Option=false", submitted)
	}

	// 4. SaveStash remembers SaveStashIncludeUntracked=true.
	publish(func(v *ViewModel) {
		v.ActionDialog = &ActionDialog{ID: 4, Kind: ActionSaveStash}
	})
	tester.Frame()
	v6Click(t, tester, "Stash")
	if !submitted.Option {
		t.Fatalf("SaveStash submit = %+v, want Option=true", submitted)
	}

	// 5. GitFlowFinish remembers DeleteBranch=false and CreateTag=false.
	publish(func(v *ViewModel) {
		v.ActionDialog = &ActionDialog{
			ID: 5, Kind: ActionGitFlowFinish, FlowKind: model.FlowRelease, FlowName: "1.0.0",
			Target: model.BranchInfo{Name: "release/1.0.0", FullRef: "refs/heads/release/1.0.0"},
		}
	})
	tester.Frame()
	v6Click(t, tester, "Finish Release")
	if submitted.Option || submitted.CreateTag {
		t.Fatalf("GitFlowFinish submit = %+v, want Option=false CreateTag=false", submitted)
	}

	// 6. CreateWorktree remembers CreateWorktreeNewBranch=false and hides ineffective Base Ref.
	publish(func(v *ViewModel) {
		v.ActionDialog = nil
		v.WorktreeModalOpen = true
		v.WorktreeModalMode = "create"
	})
	tester.Frame()
	if _, ok := tester.AccessByRole(ui.RoleTextField, "Base Ref"); ok {
		t.Fatal("Base Ref field should be hidden when CreateWorktreeNewBranch=false")
	}
	tester.Type("topic")
	tester.Key(0, ui.KeyEnter)
	if worktreeNewBranch == nil || *worktreeNewBranch || worktreeBaseRef != "" {
		t.Fatalf("CreateWorktree newBranch = %v, baseRef = %q, want false / empty", worktreeNewBranch, worktreeBaseRef)
	}
}

func TestMergeModalKeyboardDirtyDropAndProductionMenus(t *testing.T) {
	vm := sampleViewModel()
	vm.SelectedWorktree = &vm.SelectedRepo.Worktrees[0]
	vm.SelectedWorktreePath = vm.SelectedWorktree.Path
	vm.SelectedWorktree.Branch = "develop"
	vm.SelectedWorktree.IsDirty = false
	vm.Changes = nil
	vm.SelectedRepo.StagedCount, vm.SelectedRepo.UnstagedCount, vm.SelectedRepo.UntrackedCount = 0, 0, 0
	vm.Branches = []model.BranchInfo{
		{Name: "develop", FullRef: "refs/heads/develop", IsCurrent: true, Upstream: "origin/develop", UpstreamRef: "refs/remotes/origin/develop", Behind: 1},
		{Name: "topic", FullRef: "refs/heads/topic"},
		{Name: "origin/develop", FullRef: "refs/remotes/origin/develop", IsRemote: true},
	}
	snap := ui.NewSignal(&vm)
	var opened ActionDialog
	var submitted ActionInput
	publish := func(fn func(*ViewModel)) {
		next := *snap.Peek()
		fn(&next)
		snap.Set(&next)
	}
	splits := NewSplitState()
	act := Actions{
		OpenActionDialog: func(d ActionDialog) {
			d.ID = 1
			opened = d
			publish(func(v *ViewModel) { v.ActionDialog = &d })
		},
		CloseActionDialog:  func() { publish(func(v *ViewModel) { v.ActionDialog = nil }) },
		SubmitActionDialog: func(_ uint64, in ActionInput) { submitted = in },
		MergeBranchInto:    func(string, string) {},
		RebaseBranchOnto:   func(string, string) {},
		FastForwardBranch:  func(string) {},
		MergeBranch:        func(string, bool) {},
		RebaseBranch:       func(string) {},
		SetMergeStrategy: func(strategy model.MergeStrategy) {
			publish(func(v *ViewModel) { v.MergeStrategy = strategy })
		},
	}
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snap.Get, act)
		LiveRoot(snap, act, splits)
	}, 960, 600)
	tester.SetSystemMenus(true)

	// 1. Production right-click menus open ActionMerge for both current-branch upstream and non-current branch.
	v6RightClick(t, tester, "Branch develop")
	if err := tester.ChooseMenuItem("Merge 'origin/develop' into 'develop'…"); err != nil {
		t.Fatal(err)
	}
	if opened.Kind != ActionMerge || opened.Source.FullRef != "refs/remotes/origin/develop" || opened.Target.FullRef != "refs/heads/develop" {
		t.Fatalf("active branch merge menu opened %+v", opened)
	}
	if !tester.HasText("git default") || tester.HasExactText("--ff") {
		t.Fatal("MergeModal default badge should show 'git default' instead of '--ff'")
	}

	// 2. Consecutive arrow keys inside RadioGroup do not lose focus to dynamic confirm button rebuilds; Enter submits and Escape closes.
	v6Click(t, tester, "Default")
	tester.Key(0, ui.KeyDown)
	tester.Key(0, ui.KeyDown)
	if !tester.HasText("Fast-Forward") {
		t.Fatal("two consecutive Down keys did not reach Fast-Forward Only")
	}
	tester.Key(0, ui.KeyUp)
	tester.Key(0, ui.KeyEnter)
	if submitted.MergeStrategy != model.MergeNoFF {
		t.Fatalf("keyboard Up+Enter submitted %+v, want MergeNoFF", submitted)
	}
	tester.Key(0, ui.KeyEscape)
	if snap.Peek().ActionDialog != nil {
		t.Fatal("Escape did not close MergeModal")
	}

	// Non-current branch context menu opens ActionMerge targeting current branch.
	opened = ActionDialog{}
	v6RightClick(t, tester, "Branch topic")
	if err := tester.ChooseMenuItem("Merge 'topic' into 'develop'…"); err != nil {
		t.Fatal(err)
	}
	if opened.Kind != ActionMerge || opened.Source.FullRef != "refs/heads/topic" || opened.Target.FullRef != "refs/heads/develop" {
		t.Fatalf("non-current branch merge menu opened %+v", opened)
	}
	tester.Key(0, ui.KeyEscape)

	// 3. Dirty tree drag-drop with OpenActionDialog keeps Merge… enabled and 'M' opens MergeModal where FF-Only works.
	publish(func(v *ViewModel) { v.Changes = []model.FileChange{{Path: "dirty.go", Status: "M"}} })
	tester.Frame()
	dev, ok1 := tester.Find("Branch develop")
	topic, ok2 := tester.Find("Branch topic")
	if !ok1 || !ok2 {
		t.Fatal("missing branch rows")
	}
	tester.Drag(dev.Center(), topic.Center())
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Merge 'develop' into 'topic'"); !ok || btn.Disabled {
		t.Fatalf("dirty tree drag Merge… with modal = %+v (ok=%v), want enabled", btn, ok)
	}
	if !tester.HasText("Dirty tree — Fast-Forward Only") {
		t.Fatal("missing dirty-tree FF-Only hint in drag popover")
	}
	opened = ActionDialog{}
	tester.Key(0, ui.KeyM)
	if opened.Kind != ActionMerge || opened.Source.FullRef != "refs/heads/develop" || opened.Target.FullRef != "refs/heads/topic" {
		t.Fatalf("KeyM in dirty-tree drag popover opened %+v", opened)
	}
	tester.Key(0, ui.KeyEscape)

	// 4. Settings search for "FF-Only" matches "Default Merge Mode" in both content and tab search count.
	if got := settingsSearchCount(snap.Get, SettingsWorkflowDiff, "FF-Only"); got < 1 {
		t.Fatalf("settingsSearchCount(Workflow & Diff, FF-Only) = %d, want >= 1", got)
	}
	tester.Key(ui.Cmd, ui.KeyComma)
	v6Click(t, tester, "Workflow & Diff")
	v6Click(t, tester, "Filter settings")
	tester.Type("FF-Only")
	if !tester.HasExactText("Default Merge Mode") {
		t.Fatal("Settings search for 'FF-Only' did not match Default Merge Mode")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Key(0, ui.KeyEscape)

	// 5. Detached HEAD disables Fast-Forward alongside Merge and Rebase.
	publish(func(v *ViewModel) {
		v.Changes = nil
		wt := *v.SelectedWorktree
		wt.IsDetached = true
		wt.Branch = ""
		v.SelectedWorktree = &wt
		v.Branches = []model.BranchInfo{{Name: "topic", FullRef: "refs/heads/topic"}}
	})
	tester.Frame()
	tester.SetSystemMenus(false)
	v6RightClick(t, tester, "Branch topic")
	for _, label := range []string{"Fast-Forward 'HEAD' to 'topic'", "Merge 'topic' into 'HEAD'…", "Rebase 'HEAD' onto 'topic'…"} {
		if item, ok := tester.AccessByRole(ui.RoleMenuItem, label); !ok || !item.Disabled {
			t.Fatalf("detached HEAD item %q = %+v (ok=%v), want disabled", label, item, ok)
		}
	}
}

func TestConflictPreviewInMergeRebaseAndCommitModals(t *testing.T) {
	vm := sampleViewModel()
	vm.SelectedWorktree = &vm.SelectedRepo.Worktrees[0]
	vm.SelectedWorktreePath = vm.SelectedWorktree.Path
	vm.Branches = []model.BranchInfo{
		{Name: "develop", FullRef: "refs/heads/develop", IsCurrent: true},
		{Name: "topic", FullRef: "refs/heads/topic"},
	}
	snap := ui.NewSignal(&vm)
	publish := func(mutate func(*ViewModel)) {
		next := *snap.Peek()
		mutate(&next)
		snap.Set(&next)
	}
	var submitted ActionInput
	var submittedKind ActionKind
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			CloseActionDialog: func() { publish(func(v *ViewModel) { v.ActionDialog = nil }) },
			SubmitActionDialog: func(_ uint64, in ActionInput) {
				if d := snap.Peek().ActionDialog; d != nil {
					submittedKind = d.Kind
				}
				submitted = in
			},
		}, nil)
	}, 960, 600)

	// 1. MergeModal clean diverged merge switches to diverged warning when Fast-Forward Only is picked.
	publish(func(v *ViewModel) {
		v.ActionDialog = &ActionDialog{
			ID:     1,
			Kind:   ActionMerge,
			Source: v.Branches[1],
			Target: v.Branches[0],
			ConflictCheck: &model.ConflictCheckResult{
				Status:         model.ConflictCheckClean,
				CanFastForward: false,
			},
		}
	})
	tester.Frame()
	if !tester.HasText("Merge can be done without conflicts") {
		t.Fatal("MergeModal missing clean conflict preview")
	}
	v6Click(t, tester, "Fast-Forward Only")
	if !tester.HasText("Cannot fast-forward — branches have diverged") {
		t.Fatal("MergeModal did not update status for FF-Only on diverged branches")
	}

	// 2. RebaseModal shows conflicting commit + files and submits on click.
	publish(func(v *ViewModel) {
		v.ActionDialog = &ActionDialog{
			ID:     2,
			Kind:   ActionRebase,
			Source: v.Branches[0],
			Target: v.Branches[1],
			ConflictCheck: &model.ConflictCheckResult{
				Status:         model.ConflictCheckConflict,
				CommitCount:    2,
				ConflictCommit: "abc1234",
				ConflictFiles:  []string{"app.go", "main.go"},
			},
		}
	})
	tester.Frame()
	if !tester.HasText("Rebase will result in conflicts at abc1234 (2 files)") || !tester.HasText("app.go, main.go") {
		t.Fatal("RebaseModal missing conflict preview text or file list")
	}
	v6Click(t, tester, "Rebase")
	if submittedKind != ActionRebase {
		t.Fatalf("RebaseModal submit kind = %q, want %q", submittedKind, ActionRebase)
	}

	// 3. Cherry-Pick modal renders clean status and submits.
	publish(func(v *ViewModel) {
		v.ActionDialog = &ActionDialog{
			ID:     3,
			Kind:   ActionCherryPick,
			Commit: model.CommitItem{Hash: "1234567890ab", ShortHash: "1234567", Subject: "Pick me"},
			ConflictCheck: &model.ConflictCheckResult{
				Status: model.ConflictCheckClean,
			},
		}
	})
	tester.Frame()
	if !tester.HasText("Cherry-pick can be done without conflicts") {
		t.Fatal("Cherry-Pick modal missing clean conflict preview")
	}
	v6Click(t, tester, "Cherry-Pick")
	if submittedKind != ActionCherryPick {
		t.Fatalf("Cherry-Pick submit kind = %q, want %q", submittedKind, ActionCherryPick)
	}
	_ = submitted
}

func TestConflictBannerResolveBarAndInProgressStaging(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.OperationState = model.RepoOperationState{
		InProgress:    false,
		HasConflicts:  true,
		ConflictFiles: []string{"app.go"},
	}
	vm.Changes = []model.FileChange{
		{Path: "app.go", Status: "U", Staged: false},
		{Path: "other.go", Status: "M", Staged: false},
	}
	vm.SelectedFilePath = "app.go"
	vm.SelectedFileStaged = false
	vm.CurrentDiff = &model.FileDiff{
		Path: "app.go",
		Hunks: []model.DiffHunk{{
			Header:   "@@ -1,1 +1,3 @@",
			OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 3,
			Lines: []model.DiffLine{
				{Kind: model.DiffAddition, Text: "<<<<<<< HEAD", NewLine: 1},
				{Kind: model.DiffAddition, Text: "=======", NewLine: 2},
				{Kind: model.DiffAddition, Text: ">>>>>>> incoming", NewLine: 3},
			},
		}},
	}

	var switchedTab MiddleTab
	var skipped bool
	var resolvedPath string
	var resolvedKind model.ConflictResolution
	var stagedAll bool

	snap := ui.NewSignalFunc(&vm, nil)
	act := Actions{
		SetMiddleTab:    func(tab MiddleTab) { switchedTab = tab },
		SkipOperation:   func() { skipped = true },
		ResolveConflict: func(path string, res model.ConflictResolution) { resolvedPath, resolvedKind = path, res },
		StageAll:        func() { stagedAll = true },
	}
	tester := ui.NewTester(func() {
		LiveRoot(snap, act, NewSplitState())
	}, 1280, 760)
	tester.Frame()

	// 1. Non-in-progress conflict (!InProgress && HasConflicts) shows banner + View Conflicts, no Continue/Abort.
	if !tester.HasExactText("Unresolved conflicts") {
		t.Fatal("missing Unresolved conflicts banner for non-in-progress conflict")
	}
	if tester.HasExactText("Continue") || tester.HasExactText("Abort") {
		t.Fatal("non-in-progress conflict banner must not render Continue or Abort")
	}
	v6Click(t, tester, "View Conflicts")
	if switchedTab != TabChanges {
		t.Fatalf("View Conflicts switched to %v, want TabChanges", switchedTab)
	}

	// 2. Switch to TabChanges with Rebase conflict: 2-Way conflict viewer renders spatial
	// Use Ours… / Use Theirs… with confirmation, Marker Guard blocks Mark Resolved while markers remain,
	// no clickable inline [✓] on file row, Skip is inside ⋯ menu with confirmation, and Stage All still works.
	next := vm
	next.MiddleTab = TabChanges
	next.Changes = []model.FileChange{
		{Path: "app.go", Status: "U", ConflictCode: "UU", Staged: false},
		{Path: "other.go", Status: "M", Staged: false},
	}
	next.OperationState = model.RepoOperationState{
		Kind:           model.OpRebase,
		InProgress:     true,
		HasConflicts:   true,
		ConflictFiles:  []string{"app.go"},
		CurrentSHA:     "abc1234",
		CurrentSubject: "feat: rebase change",
		OursLabel:      "HEAD (onto 999aaaa)",
		TheirsLabel:    "abc1234 (replayed)",
	}
	next.CurrentDiff = &model.FileDiff{
		Path: "app.go",
		Conflict: &model.ConflictDiff{
			Code: "UU",
			Ours: model.ConflictSide{
				Label:    "HEAD (onto 999aaaa)",
				ShortSHA: "999aaaa",
				ByteSize: 24,
			},
			Theirs: model.ConflictSide{
				Label:    "abc1234 (replayed)",
				ShortSHA: "abc1234",
				ByteSize: 28,
			},
			Regions: []model.ConflictRegion{{Index: 1, StartRow: 0, EndRow: 0, OursLines: 1, TheirsLines: 1}},
			Rows: []model.ConflictAlignedRow{{
				Kind:        "conflict",
				RegionIndex: 1,
				Ours:        &model.ConflictCell{LineNum: 1, Text: "return 1"},
				Theirs:      &model.ConflictCell{LineNum: 1, Text: "return 2"},
			}},
			WorkingMarkers: 1,
		},
	}
	snap.Set(&next)
	tester.Frame()

	if !tester.HasExactText("Use Ours…") || !tester.HasExactText("Use Theirs…") || !tester.HasExactText("Mark Resolved") {
		t.Fatal("missing 2-Way conflict viewer actions on conflicted diff")
	}
	if tester.HasExactText("3-Way") {
		t.Fatal("3-Way toggle must never be rendered")
	}
	if tester.HasExactText("Stage Hunk") {
		t.Fatal("Stage Hunk must be hidden on conflicted diff")
	}
	if _, ok := tester.AccessNamed("Mark app.go as resolved"); ok {
		t.Fatal("conflicted file row must not have a clickable inline resolve button")
	}
	if entry, ok := tester.AccessNamed("Mark Resolved"); !ok || !entry.Disabled {
		t.Fatalf("Mark Resolved must be disabled when WorkingMarkers > 0: %+v", entry)
	}
	v6Click(t, tester, "Use Theirs…")
	v6Click(t, tester, "Use Theirs")
	if resolvedPath != "app.go" || resolvedKind != model.ConflictTheirs {
		t.Fatalf("ResolveConflict = (%q, %q), want (app.go, theirs)", resolvedPath, resolvedKind)
	}
	v6Click(t, tester, "More operation actions")
	v6ChooseMenu(t, tester, "Skip commit abc1234…")
	v6Click(t, tester, "Skip Commit")
	if !skipped {
		t.Fatal("Skip confirmation did not trigger SkipOperation")
	}
	v6Click(t, tester, "Stage with markers…")
	v6Click(t, tester, "Stage Anyway")
	if resolvedPath != "app.go" || resolvedKind != model.ConflictMarkResolved {
		t.Fatalf("Stage with markers = (%q, %q), want (app.go, resolved)", resolvedPath, resolvedKind)
	}
	v6Click(t, tester, "Stage All")
	if !stagedAll {
		t.Fatal("Stage All during in-progress conflict did not fire")
	}
}

func TestPushModalWorktreeDefaultsTargetsAndForcePush(t *testing.T) {
	vm := sampleViewModel()
	vm.UIFontSize, vm.MonoFontSize = 18, 18
	vm.DefaultRemote = "origin"
	vm.SelectedWorktree = &model.WorktreeInfo{Path: "/work/miwu/wt-review", Branch: "review", IsMain: false}
	vm.SelectedWorktreePath = "/work/miwu/wt-review"
	vm.Branches = []model.BranchInfo{
		{Name: "review", FullRef: "refs/heads/review", IsCurrent: true, Upstream: "origin/review", UpstreamRef: "refs/remotes/origin/review", Ahead: 0},
		{Name: "topic", FullRef: "refs/heads/topic", Ahead: 2},
		{Name: "origin/review", FullRef: "refs/remotes/origin/review", IsRemote: true},
		{Name: "origin/develop", FullRef: "refs/remotes/origin/develop", IsRemote: true},
		{Name: "upstream/review", FullRef: "refs/remotes/upstream/review", IsRemote: true},
	}
	vm.ActionDialog = &ActionDialog{ID: 1, Kind: ActionPush}
	snapshot := ui.NewSignal(&vm)
	var opened ActionDialog
	var submitted ActionInput
	var submitCount int
	var nextID uint64 = 1
	act := Actions{
		OpenActionDialog: func(d ActionDialog) {
			nextID++
			d.ID = nextID
			opened = d
			next := *snapshot.Peek()
			next.ActionDialog = &d
			snapshot.Set(&next)
		},
		CloseActionDialog: func() { next := *snapshot.Peek(); next.ActionDialog = nil; snapshot.Set(&next) },
		SubmitActionDialog: func(_ uint64, in ActionInput) {
			submitted = in
			submitCount++
		},
	}
	tester := ui.NewTester(func() { LiveRoot(snapshot, act, nil) }, 1100, 720)
	tester.SetSystemMenus(true)

	// 1. Defaults to selected worktree's branch and default target; fits at 18px font.
	if !tester.HasText("review") || !tester.HasText("origin/review") || !tester.HasText("default") {
		t.Fatal("PushModal did not default to active worktree branch and default target")
	}
	if tester.HasText("Rewrites remote history") {
		t.Fatal("Force push danger callout should stay hidden until armed")
	}
	if r, ok := tester.Find("Push"); !ok || r.X+r.W > 1100 || r.Y+r.H > 720 {
		t.Fatalf("PushModal submit button clipped at 18px font: %+v", r)
	}

	// 2. Switching Branch resets To to that branch's default target, and toggling options updates submit button & payload.
	v6Click(t, tester, "Push branch")
	v6ChooseMenu(t, tester, "topic")
	if !tester.HasText("origin/topic") || !tester.HasText("new (-u)") {
		t.Fatal("Switching branch in PushModal did not reset destination to origin/topic (new -u)")
	}
	v6Click(t, tester, "Push destination")
	v6ChooseMenu(t, tester, "origin/develop")
	v6Click(t, tester, "Push all tags")
	v6Click(t, tester, "Force push")
	if !tester.HasText("Force Push") || !tester.HasText("Rewrites remote history") {
		t.Fatal("Toggling Force push did not switch submit button label to Force Push and show warning")
	}
	v6Click(t, tester, "Force Push")
	if submitCount != 1 {
		t.Fatalf("submitCount = %d, want 1", submitCount)
	}
	opts := submitted.PushOptions
	if opts.Branch != "topic" || opts.Remote != "origin" || opts.RemoteBranch != "develop" || !opts.PushAllTags || !opts.ForceWithLease || opts.SetUpstream {
		t.Fatalf("submitted PushOptions = %+v", opts)
	}

	// 3. Reopening PushModal restores remembered PushAllTags while resetting Force push (never remembered).
	v6Click(t, tester, "Cancel")
	remembered := *snapshot.Peek()
	cfg := config.Default()
	cfg.UI.PushAllTags = true
	remembered.Config = cfg
	snapshot.Set(&remembered)
	tester.Frame()
	v6Click(t, tester, "Push")
	if opened.Kind != ActionPush {
		t.Fatalf("toolbar Push opened %+v, want ActionPush", opened)
	}
	if tester.HasText("Force Push") {
		t.Fatal("Force push must not persist across PushModal reopens")
	}
	tester.Key(0, ui.KeyEnter)
	if submitCount != 2 || !submitted.PushOptions.PushAllTags || submitted.PushOptions.ForceWithLease {
		t.Fatalf("reopened PushModal submitted count=%d opts=%+v, want count=2 PushAllTags=true ForceWithLease=false", submitCount, submitted.PushOptions)
	}

	// 4. Detached HEAD disables Push until user picks a local branch.
	detached := vm
	detached.SelectedWorktree = &model.WorktreeInfo{Path: "/work/miwu/wt-review", IsDetached: true}
	detached.Branches = []model.BranchInfo{
		{Name: "review", FullRef: "refs/heads/review"},
		{Name: "origin/review", FullRef: "refs/remotes/origin/review", IsRemote: true},
	}
	detached.ActionDialog = &ActionDialog{ID: nextID + 1, Kind: ActionPush}
	snapshot.Set(&detached)
	tester.Frame()
	if !tester.HasText("HEAD is detached") {
		t.Fatal("Detached HEAD warning missing in PushModal")
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Push"); !ok || !btn.Disabled {
		t.Fatalf("Push button should be disabled on detached HEAD until branch selected: %+v", btn)
	}
}
