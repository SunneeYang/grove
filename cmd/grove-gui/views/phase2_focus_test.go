package views

import (
	"testing"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	"github.com/egoist/mygo/ui"
)

func TestPhase2ActivePaneFocusHierarchy(t *testing.T) {
	vm := sampleViewModel()
	vm.DarkMode = false
	vm.MiddleTab = TabChanges
	vm.ExpandedRepos = map[string]bool{}
	vm.SelectedWorktreePath = vm.SelectedRepoPath
	vm.SelectedFilePath = "cmd/grove-gui/views/diffview.go"
	vm.SelectedFileStaged = false
	vm.Branches = []model.BranchInfo{
		{Name: "main", FullRef: "refs/heads/main", HeadSHA: "aaaa1111bbbb2222", IsCurrent: true},
		{Name: "feature", FullRef: "refs/heads/feature", HeadSHA: "cccc3333dddd4444"},
	}
	vm.Commits = []model.CommitItem{
		{Hash: "aaaa1111bbbb2222", ShortHash: "aaaa111", Subject: "Active commit", Author: "Alice", Date: time.Now(), Graph: &model.CommitGraphRow{Lane: 0, IsHead: true}},
		{Hash: "cccc3333dddd4444", ShortHash: "cccc333", Subject: "Second commit", Author: "Bob", Date: time.Now(), Graph: &model.CommitGraphRow{Lane: 0}},
	}
	vm.SelectedCommitHash = vm.Commits[0].Hash
	vm.HighlightedRef = "refs/heads/main"
	vm.Stashes = []model.StashItem{{Ref: "stash@{0}", Branch: "main", Message: "WIP stash", Date: time.Now()}}

	snapshot := ui.NewSignal(&vm)
	act := Actions{
		SelectRepo: func(path string) {
			next := *snapshot.Peek()
			next.SelectedRepoPath = path
			next.SelectedWorktreePath = path
			snapshot.Set(&next)
		},
		SelectFile: func(path string, staged bool) {
			next := *snapshot.Peek()
			next.SelectedFilePath = path
			next.SelectedFileStaged = staged
			snapshot.Set(&next)
		},
		JumpToRef: func(ref, hash string) {
			next := *snapshot.Peek()
			next.HighlightedRef = ref
			next.MiddleTab = TabHistory
			if hash != "" {
				next.SelectedCommitHash = hash
			}
			snapshot.Set(&next)
		},
		SelectCommit: func(hash string) {
			next := *snapshot.Peek()
			next.SelectedCommitHash = hash
			snapshot.Set(&next)
		},
	}

	tester := ui.NewTester(func() {
		LiveRoot(snapshot, act, NewSplitState())
	}, 1440, 840)

	p := theme.Light()
	repoRow, ok := tester.AccessNamed("Repository " + vm.SelectedRepo.Name)
	if !ok {
		t.Fatal("missing selected repository row")
	}
	branchRow, ok := tester.AccessNamed("Branch main")
	if !ok {
		t.Fatal("missing current branch row")
	}
	fileText, ok := tester.Find("diffview.go")
	if !ok {
		t.Fatal("missing selected file row")
	}

	repoSampleX, repoSampleY := int(repoRow.Bounds.X+repoRow.Bounds.W)-6, int(repoRow.Bounds.Y)+2
	branchSampleX, branchSampleY := int(branchRow.Bounds.X+branchRow.Bounds.W)-12, int(branchRow.Bounds.Y)+2
	fileSampleX, fileSampleY := int(fileText.X)-24, int(fileText.Center().Y)

	// Cold start: nothing focused yet, so all three panes show inactive selection.
	assertPaintColor(t, tester, repoSampleX, repoSampleY, p.BgSelectedInactive.Over(p.BgSidebar), "cold-start sidebar repo")
	assertPaintColor(t, tester, branchSampleX, branchSampleY, p.BgSelectedInactive.Over(p.BgPane), "cold-start explorer branch")
	assertPaintColor(t, tester, fileSampleX, fileSampleY, p.BgSelectedInactive.Over(p.BgPane), "cold-start changes file")

	// Clicking the repository focuses Workspace sidebar; explorer and changes stay inactive.
	if err := tester.Click("Repository " + vm.SelectedRepo.Name); err != nil {
		t.Fatalf("click repo: %v", err)
	}
	tester.MoveTo(ui.Point{})
	assertPaintColor(t, tester, repoSampleX, repoSampleY, p.BgSelected.Over(p.BgSidebar), "focused sidebar repo")
	assertPaintColor(t, tester, branchSampleX, branchSampleY, p.BgSelectedInactive.Over(p.BgPane), "unfocused explorer branch")
	assertPaintColor(t, tester, fileSampleX, fileSampleY, p.BgSelectedInactive.Over(p.BgPane), "unfocused changes file")

	// Clicking the file focuses Changes; sidebar steps down to BgSelectedInactive.
	if err := tester.Click("diffview.go"); err != nil {
		t.Fatalf("click file: %v", err)
	}
	tester.MoveTo(ui.Point{})
	assertPaintColor(t, tester, repoSampleX, repoSampleY, p.BgSelectedInactive.Over(p.BgSidebar), "unfocused sidebar repo")
	assertPaintColor(t, tester, branchSampleX, branchSampleY, p.BgSelectedInactive.Over(p.BgPane), "unfocused explorer branch")
	assertPaintColor(t, tester, fileSampleX, fileSampleY, p.FileSelectedBg.Over(p.BgPane), "focused changes file")

	// Window losing active appearance dims even the focused pane.
	tester.SetWindowActive(false)
	assertPaintColor(t, tester, fileSampleX, fileSampleY, p.BgSelectedInactive.Over(p.BgPane), "inactive window changes file")
	tester.SetWindowActive(true)
	assertPaintColor(t, tester, fileSampleX, fileSampleY, p.FileSelectedBg.Over(p.BgPane), "reactivated window changes file")

	// Clicking Branch main focuses Repo Explorer and opens History; History stays inactive until clicked.
	if err := tester.Click("Branch main"); err != nil {
		t.Fatalf("click branch: %v", err)
	}
	tester.MoveTo(ui.Point{})
	commitText, ok := tester.Find(vm.Commits[0].Subject)
	if !ok {
		t.Fatal("missing selected commit row in history")
	}
	commitSampleX, commitSampleY := int(commitText.X+commitText.W)+12, int(commitText.Center().Y)
	assertPaintColor(t, tester, branchSampleX, branchSampleY, p.BgSelected.Over(p.BgPane), "focused explorer branch")
	assertPaintColor(t, tester, commitSampleX, commitSampleY, p.BgSelectedInactive.Over(p.BgCanvas), "unfocused history commit")
	assertPaintColor(t, tester, repoSampleX, repoSampleY, p.BgSelectedInactive.Over(p.BgSidebar), "unfocused sidebar repo")

	// Clicking the commit focuses History; Repo Explorer steps down to BgSelectedInactive.
	if err := tester.Click(vm.Commits[0].Subject); err != nil {
		t.Fatalf("click commit: %v", err)
	}
	tester.MoveTo(ui.Point{})
	assertPaintColor(t, tester, commitSampleX, commitSampleY, p.BgSelected.Over(p.BgCanvas), "focused history commit")
	assertPaintColor(t, tester, branchSampleX, branchSampleY, p.BgSelectedInactive.Over(p.BgPane), "unfocused explorer branch after history focus")

	// Compare endpoints keep their CompareBg tint even while another pane has focus.
	next := *snapshot.Peek()
	next.CompareCommitHash = vm.Commits[1].Hash
	next.CompareRefA = "refs/heads/main"
	next.CompareRefB = "refs/heads/feature"
	snapshot.Set(&next)
	tester.Frame()
	if err := tester.Click("Repository " + vm.SelectedRepo.Name); err != nil {
		t.Fatalf("click repo during compare: %v", err)
	}
	tester.MoveTo(ui.Point{})
	assertPaintColor(t, tester, branchSampleX, branchSampleY, p.CompareBg.Over(p.BgPane), "compare endpoint branch while sidebar focused")
	assertPaintColor(t, tester, commitSampleX, commitSampleY, p.CompareBg.Over(p.BgCanvas), "compare endpoint commit while sidebar focused")
}

func TestPhase2VibrancyPassThroughLightAndDark(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			vm := sampleViewModel()
			vm.DarkMode = dark
			p := theme.ForAppearance(dark)
			splits := NewSplitState()
			tester := ui.NewTester(func() {
				Root(vm, Actions{}, splits)
			}, 1280, 760)

			// Pick an empty spot inside the Workspace sidebar below the repo rows
			// and an empty spot inside Repo Explorer.
			sidebarX, sidebarY := 24, 700
			explorerX, explorerY := int(splits.WorkspaceWidth.Get())+24, 700

			// Non-vibrant default: sidebar uses opaque BgSidebar.
			assertPaintColor(t, tester, sidebarX, sidebarY, p.BgSidebar, name+" opaque sidebar")
			assertPaintColor(t, tester, explorerX, explorerY, p.BgPane, name+" opaque repo explorer")

			// Enable macOS vibrancy: sidebar passes through transparently while explorer stays opaque.
			tester.SetVibrancy(true)
			img := tester.Image()
			if got := img.RGBAAt(sidebarX, sidebarY); got.A != 0 {
				t.Fatalf("%s vibrant sidebar pixel = %+v, want transparent alpha 0", name, got)
			}
			assertPaintColor(t, tester, explorerX, explorerY, p.BgPane, name+" vibrant repo explorer stays opaque")

			// Layout sanity check: key chrome and panes still have positive bounds.
			for _, label := range []string{"REPOS", "Filter repositories", "Local Changes", "Filter files"} {
				r, ok := tester.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 {
					t.Fatalf("%s vibrant missing/collapsed %q: %+v", name, label, r)
				}
			}

			// Disable vibrancy: cleanly restores opaque BgSidebar.
			tester.SetVibrancy(false)
			assertPaintColor(t, tester, sidebarX, sidebarY, p.BgSidebar, name+" restored opaque sidebar")
		})
	}
}

func TestPhase2WorktreeRemoveRevealAndClick(t *testing.T) {
	vm := sampleViewModel()
	vm.DarkMode = false
	repo := vm.Groups[0].Repos[0]
	repo.Worktrees = []model.WorktreeInfo{
		{Path: repo.Path, Branch: "main", IsMain: true},
		{Path: "/work/wt-feature", Branch: "feat/craft", IsDirty: true},
	}
	repo.WorktreeCount = 2
	vm.Groups[0].Repos[0] = repo
	vm.SelectedRepo = &repo
	vm.SelectedRepoPath = repo.Path
	vm.SelectedWorktreePath = repo.Path
	vm.ExpandedRepos = map[string]bool{repo.Path: true}

	snapshot := ui.NewSignal(&vm)
	var removed []model.WorktreeInfo
	act := Actions{
		SelectWorktree: func(repoPath, wtPath string) {
			next := *snapshot.Peek()
			next.SelectedRepoPath = repoPath
			next.SelectedWorktreePath = wtPath
			snapshot.Set(&next)
		},
		OpenRemoveWorktreeModal: func(wt model.WorktreeInfo) {
			removed = append(removed, wt)
		},
	}

	tester := ui.NewTester(func() {
		LiveRoot(snapshot, act, NewSplitState())
	}, 1280, 760)
	p := theme.Light()

	hasDangerPixel := func(box ui.Rect) bool {
		img := tester.Image()
		for y := int(box.Y); y < int(box.Y+box.H); y++ {
			for x := int(box.X); x < int(box.X+box.W); x++ {
				px := img.RGBAAt(x, y)
				if px.R == p.Removed.R && px.G == p.Removed.G && px.B == p.Removed.B {
					return true
				}
			}
		}
		return false
	}

	// Accessible even at rest, but visually hidden (Opacity 0) so no permanent red noise.
	removeBtn, ok := tester.AccessNamed("Remove worktree")
	if !ok || removeBtn.Bounds.W <= 0 || removeBtn.Bounds.H <= 0 {
		t.Fatalf("missing accessible Remove worktree button: %+v (ok=%v)", removeBtn, ok)
	}
	if hasDangerPixel(removeBtn.Bounds) {
		t.Fatal("Remove worktree red glyph should be hidden at rest on unselected/unhovered row")
	}

	// Hovering the worktree row reveals the button after the 110ms transition and allows clicking it.
	if err := tester.Hover("feat/craft"); err != nil {
		t.Fatalf("hover worktree row: %v", err)
	}
	tester.Advance(150 * time.Millisecond)
	if !hasDangerPixel(removeBtn.Bounds) {
		t.Fatal("Remove worktree glyph did not reveal on worktree row hover")
	}
	if err := tester.Click("Remove worktree"); err != nil {
		t.Fatalf("click Remove worktree on hover: %v", err)
	}
	if len(removed) != 1 || removed[0].Path != "/work/wt-feature" {
		t.Fatalf("removed on hover = %+v, want /work/wt-feature", removed)
	}

	// Moving pointer away hides it again; selecting the worktree row keeps it revealed and clickable.
	tester.MoveTo(ui.Point{})
	tester.Advance(150 * time.Millisecond)
	if hasDangerPixel(removeBtn.Bounds) {
		t.Fatal("Remove worktree glyph stayed visible after hover left unselected row")
	}
	if err := tester.Click("feat/craft"); err != nil {
		t.Fatalf("select worktree row: %v", err)
	}
	tester.MoveTo(ui.Point{})
	tester.Advance(150 * time.Millisecond)
	if !hasDangerPixel(removeBtn.Bounds) {
		t.Fatal("Remove worktree glyph should remain visible on selected worktree row")
	}
	if err := tester.Click("Remove worktree"); err != nil {
		t.Fatalf("click Remove worktree on selected row: %v", err)
	}
	if len(removed) != 2 || removed[1].Path != "/work/wt-feature" {
		t.Fatalf("removed on selection = %+v, want second /work/wt-feature click", removed)
	}
}

func TestPhase2TooltipTruncatedAndFileTreeToggle(t *testing.T) {
	vm := sampleViewModel()
	vm.DarkMode = false
	vm.MiddleTab = TabHistory
	vm.FileTreeMode = true
	shortSubject := "Short msg"
	vm.Commits = []model.CommitItem{
		{Hash: "aaaa1111bbbb2222", ShortHash: "aaaa111", Subject: shortSubject, Author: "Alice", Date: time.Now(), Graph: &model.CommitGraphRow{Lane: 0, IsHead: true}},
	}
	vm.SelectedCommitHash = vm.Commits[0].Hash
	snapshot := ui.NewSignal(&vm)

	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			ToggleFileTreeMode: func() {
				next := *snapshot.Peek()
				next.FileTreeMode = !next.FileTreeMode
				snapshot.Set(&next)
			},
		}, NewSplitState())
	}, 1440, 840)

	// Hovering a short non-truncated commit subject should NOT spawn a duplicate tooltip.
	countText := func(want string) int {
		n := 0
		for _, txt := range tester.Texts() {
			if txt == want {
				n++
			}
		}
		return n
	}
	before := countText(shortSubject)
	if err := tester.Hover(shortSubject); err != nil {
		t.Fatalf("hover short commit subject: %v", err)
	}
	tester.Advance(time.Second)
	if got := countText(shortSubject); got != before {
		t.Fatalf("short commit subject spawned redundant tooltip: count %d -> %d", before, got)
	}

	// Switch to Changes tab and verify directional Tree/Flat toggle tooltip + active tint.
	next := *snapshot.Peek()
	next.MiddleTab = TabChanges
	snapshot.Set(&next)
	tester.Frame()

	treeBtn, ok := tester.AccessNamed("Tree")
	if !ok || !treeBtn.Selected || treeBtn.Description != "Switch to flat file list" {
		t.Fatalf("Tree toggle = %+v (ok=%v), want selected with 'Switch to flat file list'", treeBtn, ok)
	}
	p := theme.Light()
	assertPaintColor(t, tester, int(treeBtn.Bounds.X)+2, int(treeBtn.Bounds.Y)+2, p.AccentSubtle.Over(p.BgPane), "Tree toggle active tint")

	if err := tester.Click("Tree"); err != nil {
		t.Fatalf("click Tree toggle: %v", err)
	}
	flatBtn, ok := tester.AccessNamed("Flat")
	if !ok || flatBtn.Selected || flatBtn.Description != "Switch to folder tree" {
		t.Fatalf("Flat toggle = %+v (ok=%v), want unselected with 'Switch to folder tree'", flatBtn, ok)
	}
}
