package views

import (
	"slices"
	"strings"
	"testing"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	"github.com/egoist/mygo/ui"
)

func TestPhase3WorktreeContextMenu(t *testing.T) {
	vm := sampleViewModel()
	cfg := config.Default()
	cfg.External.Editor = "Cursor"
	cfg.External.Terminal = "Ghostty"
	cfg.External.GitGUI = "Fork"
	vm.Config = cfg
	snapshot := ui.NewSignal(&vm)

	var events []string
	var removed model.WorktreeInfo
	act := Actions{
		SelectRepo: func(repoPath string) {
			events = append(events, "select-repo:"+repoPath)
		},
		SelectWorktree: func(repoPath, wtPath string) {
			events = append(events, "select-wt:"+wtPath)
		},
		OpenExternal: func(tool workspace.ExternalTool) {
			events = append(events, "open:"+string(tool))
		},
		ShowCopied: func(label string) {
			events = append(events, "copied:"+label)
		},
		OpenRemoveWorktreeModal: func(wt model.WorktreeInfo) {
			removed = wt
			events = append(events, "remove:"+wt.Path)
		},
	}

	tester := ui.NewTester(func() {
		LiveRoot(snapshot, act, NewSplitState())
	}, 1280, 800)

	// Non-main worktree row exposes Open/Finder/Copy Path/Remove items and triggers callbacks.
	v6RightClick(t, tester, "fix/old-ref")
	wantMenu := []string{
		"Open in Cursor",
		"Open in Ghostty",
		"Open in Fork",
		"Reveal in Finder",
		"-",
		"Copy Worktree Path",
		"-",
		"Remove Worktree…",
	}
	if got := tester.Menu(); !slices.Equal(got, wantMenu) {
		t.Fatalf("worktree context menu = %v, want %v", got, wantMenu)
	}
	if err := tester.ChooseMenuItem("Open in Cursor"); err != nil {
		t.Fatal(err)
	}
	v6RightClick(t, tester, "fix/old-ref")
	if err := tester.ChooseMenuItem("Open in Ghostty"); err != nil {
		t.Fatal(err)
	}
	v6RightClick(t, tester, "fix/old-ref")
	if err := tester.ChooseMenuItem("Open in Fork"); err != nil {
		t.Fatal(err)
	}
	v6RightClick(t, tester, "fix/old-ref")
	if err := tester.ChooseMenuItem("Reveal in Finder"); err != nil {
		t.Fatal(err)
	}
	v6RightClick(t, tester, "fix/old-ref")
	if err := tester.ChooseMenuItem("Copy Worktree Path"); err != nil {
		t.Fatal(err)
	}
	if got := tester.Clipboard(); got != "/work/pineapple/client-wt-old" {
		t.Fatalf("copied worktree path = %q, want /work/pineapple/client-wt-old", got)
	}
	v6RightClick(t, tester, "fix/old-ref")
	if err := tester.ChooseMenuItem("Remove Worktree…"); err != nil {
		t.Fatal(err)
	}

	wantEvents := []string{
		"select-wt:/work/pineapple/client-wt-old", "open:editor",
		"select-wt:/work/pineapple/client-wt-old", "open:terminal",
		"select-wt:/work/pineapple/client-wt-old", "open:git_gui",
		"select-wt:/work/pineapple/client-wt-old", "open:finder",
		"copied:worktree path",
		"remove:/work/pineapple/client-wt-old",
	}
	if !slices.Equal(events, wantEvents) {
		t.Fatalf("worktree context menu events = %v, want %v", events, wantEvents)
	}
	if removed.Path != "/work/pineapple/client-wt-old" {
		t.Fatalf("removed worktree = %+v", removed)
	}

	// Main worktree row omits Remove Worktree….
	v6RightClick(t, tester, "main")
	if menu := tester.Menu(); slices.Contains(menu, "Remove Worktree…") {
		t.Fatalf("main worktree menu should not include Remove Worktree…: %v", menu)
	}
	tester.CloseMenu()

	// Prunable worktree row disables Open/Finder actions while keeping Copy Worktree Path and Remove Worktree….
	events = nil
	v6RightClick(t, tester, "chore/stale")
	if menu := tester.Menu(); !slices.Contains(menu, "Copy Worktree Path") {
		t.Fatalf("prunable worktree menu = %v, want Copy Worktree Path", menu)
	}
	if err := tester.ChooseMenuItem("Open in Cursor"); err == nil {
		t.Fatal("expected Open in Cursor to be disabled on prunable worktree")
	}
	v6RightClick(t, tester, "chore/stale")
	if err := tester.ChooseMenuItem("Reveal in Finder"); err == nil {
		t.Fatal("expected Reveal in Finder to be disabled on prunable worktree")
	}
	v6RightClick(t, tester, "chore/stale")
	if err := tester.ChooseMenuItem("Copy Worktree Path"); err != nil {
		t.Fatalf("Copy Worktree Path on prunable worktree: %v", err)
	}
	if got := tester.Clipboard(); got != "/work/pineapple/client-wt-gone" {
		t.Fatalf("prunable clipboard = %q", got)
	}
	if !slices.Equal(events, []string{"copied:worktree path"}) {
		t.Fatalf("prunable events = %v", events)
	}
}

func TestPhase3ChangesMultiSelectBatchBar(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.FileTreeMode = false
	vm.Changes = []model.FileChange{
		{Path: "a.go", Status: "M", Staged: false},
		{Path: "b.go", Status: "M", Staged: false},
		{Path: "c.go", Status: "M", Staged: true},
		{Path: "d.go", Status: "A", Staged: true},
	}
	vm.SelectedFilePath = "a.go"
	vm.SelectedFileStaged = false
	snapshot := ui.NewSignal(&vm)

	var actions []string
	var clearCalls int
	act := Actions{
		StageFiles: func(paths []string) {
			actions = append(actions, "stage:"+strings.Join(paths, ","))
		},
		UnstageFiles: func(paths []string) {
			actions = append(actions, "unstage:"+strings.Join(paths, ","))
		},
		RequestDiscardFiles: func(paths []string, label string) {
			actions = append(actions, "discard:"+label+":"+strings.Join(paths, ","))
		},
		SetChangeSelection: func(files, folders []string, staged bool, lead string) {
			if len(files) == 0 && len(folders) == 0 {
				clearCalls++
			}
			next := *snapshot.Peek()
			next.SelectedChangeFiles = slices.Clone(files)
			next.SelectedChangeFolders = slices.Clone(folders)
			next.SelectedChangeStaged = staged
			if len(files) == 0 && len(folders) == 0 {
				next.SelectedFilePath = ""
			}
			snapshot.Set(&next)
		},
	}

	tester := ui.NewTester(func() {
		LiveRoot(snapshot, act, NewSplitState())
	}, 1280, 800)

	// Hidden on single-file selection.
	if tester.HasText("selected") || tester.HasExactText("Discard…") {
		t.Fatalf("batch bar should be hidden for single selection, texts=%v", tester.Texts())
	}

	// Selecting 2 unstaged files reveals the batch bar with Stage 2, Discard…, and Clear selection.
	unstagedMulti := *snapshot.Peek()
	unstagedMulti.SelectedChangeFiles = []string{"a.go", "b.go"}
	unstagedMulti.SelectedChangeStaged = false
	snapshot.Set(&unstagedMulti)
	tester.Frame()

	if !tester.HasExactText("2 selected") || !tester.HasExactText("Stage 2") || !tester.HasExactText("Discard…") {
		t.Fatalf("missing unstaged batch bar controls, texts=%v", tester.Texts())
	}
	v6Click(t, tester, "Stage 2")
	v6Click(t, tester, "Discard…")

	// Switching to 2 staged files shows Unstage 2 and hides Discard….
	stagedMulti := *snapshot.Peek()
	stagedMulti.SelectedChangeFiles = []string{"c.go", "d.go"}
	stagedMulti.SelectedChangeStaged = true
	snapshot.Set(&stagedMulti)
	tester.Frame()

	if !tester.HasExactText("2 selected") || !tester.HasExactText("Unstage 2") || tester.HasExactText("Discard…") {
		t.Fatalf("unexpected staged batch bar controls, texts=%v", tester.Texts())
	}
	v6Click(t, tester, "Unstage 2")

	// Clicking Clear selection clears multi-selection and hides the bar.
	v6Click(t, tester, "Clear selection")
	tester.Frame()

	if clearCalls != 1 {
		t.Fatalf("clearCalls = %d, want 1", clearCalls)
	}
	if tester.HasText("selected") || tester.HasExactText("Unstage 2") {
		t.Fatalf("batch bar should hide after clear, texts=%v", tester.Texts())
	}

	wantActions := []string{
		"stage:a.go,b.go",
		"discard:Selected Files:a.go,b.go",
		"unstage:c.go,d.go",
	}
	if !slices.Equal(actions, wantActions) {
		t.Fatalf("batch bar actions = %v, want %v", actions, wantActions)
	}
}

func TestPhase3AmendAutoFillAndPreserveInput(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabChanges
	vm.DarkMode = false
	vm.CommitSubject = ""
	vm.CommitDescription = ""
	vm.Commits = []model.CommitItem{
		{
			Hash:    "aaaa1111bbbb2222cccc3333dddd4444eeee5555",
			Subject: "feat: previous commit",
			Body:    "Detailed body line 1\nDetailed body line 2",
			Graph:   &model.CommitGraphRow{IsHead: true},
		},
		{
			Hash:    "9999888877776666555544443333222211110000",
			Subject: "chore: older commit",
		},
	}
	snapshot := ui.NewSignal(&vm)

	var gotSubject, gotDescription string
	var amendStates []bool
	act := Actions{
		SetAmend: func(v bool) {
			amendStates = append(amendStates, v)
			next := *snapshot.Peek()
			next.Amend = v
			snapshot.Set(&next)
		},
		SetCommitSubject: func(s string) {
			gotSubject = s
			next := *snapshot.Peek()
			next.CommitSubject = s
			next.InputEdits.CommitSubject = NextInputEdit()
			snapshot.Set(&next)
		},
		SetCommitDescription: func(d string) {
			gotDescription = d
			next := *snapshot.Peek()
			next.CommitDescription = d
			next.InputEdits.CommitDescription = NextInputEdit()
			snapshot.Set(&next)
		},
	}

	tester := ui.NewTester(func() {
		LiveRoot(snapshot, act, NewSplitState())
	}, 1280, 800)

	// Checking Amend with empty inputs auto-fills HEAD subject and body and displays amber Amending HEAD badge.
	v6Click(t, tester, "Amend")
	tester.Frame()

	if gotSubject != "feat: previous commit" {
		t.Fatalf("auto-filled subject = %q, want %q", gotSubject, "feat: previous commit")
	}
	if gotDescription != "Detailed body line 1\nDetailed body line 2" {
		t.Fatalf("auto-filled description = %q", gotDescription)
	}
	if !tester.HasExactText("Amending HEAD") {
		t.Fatal("expected Amending HEAD badge in commit context strip")
	}
	badgeRect, ok := tester.Find("Amending HEAD")
	if !ok {
		t.Fatal("Amending HEAD badge not found")
	}
	p := theme.ForAppearance(vm.DarkMode)
	if !hasPixelColor(tester, badgeRect, p.Modified) {
		t.Errorf("Amending HEAD badge did not render with amber color %v", p.Modified)
	}
	// Staged badge still visible alongside Amending HEAD when staged files exist.
	if !tester.HasExactText("1 staged") {
		t.Fatal("expected staged count badge to remain visible alongside Amending HEAD")
	}

	// Unchecking Amend hides Amending HEAD.
	v6Click(t, tester, "Amend")
	tester.Frame()
	if tester.HasExactText("Amending HEAD") {
		t.Fatal("Amending HEAD should hide when Amend is unchecked")
	}

	// Checking Amend with existing typed text preserves user input.
	gotSubject, gotDescription = "", ""
	custom := *snapshot.Peek()
	custom.CommitSubject = "wip: custom draft"
	custom.CommitDescription = ""
	custom.InputEdits.CommitSubject = NextInputEdit()
	custom.InputEdits.CommitDescription = NextInputEdit()
	snapshot.Set(&custom)
	tester.Frame()

	v6Click(t, tester, "Amend")
	tester.Frame()

	if gotSubject != "" || gotDescription != "" {
		t.Fatalf("expected existing draft to be preserved, got subject=%q desc=%q", gotSubject, gotDescription)
	}
	if snapshot.Peek().CommitSubject != "wip: custom draft" {
		t.Fatalf("snapshot subject overwritten: %q", snapshot.Peek().CommitSubject)
	}
	if !slices.Equal(amendStates, []bool{true, false, true}) {
		t.Fatalf("amendStates = %v, want [true false true]", amendStates)
	}
}

func TestPhase3HistoryContextMenuSelectableDetailAndFooterReclaim(t *testing.T) {
	vm := sampleViewModel()
	vm.MiddleTab = TabHistory
	vm.InspectorTab = TabInspectorCommit
	vm.HasMoreCommits = false
	headCommit := model.CommitItem{
		Hash:      "aaaa1111bbbb2222cccc3333dddd4444eeee5555",
		ShortHash: "aaaa111",
		Author:    "Alice",
		Email:     "alice@example.com",
		Date:      time.Now().Add(-1 * time.Hour),
		Subject:   "feat: head commit",
		Body:      "Body paragraph for selection copy",
		Refs:      []string{"HEAD -> develop"},
		Graph:     &model.CommitGraphRow{IsHead: true},
	}
	olderCommit := model.CommitItem{
		Hash:      "1111222233334444555566667777888899990000",
		ShortHash: "1111222",
		Author:    "Bob",
		Email:     "bob@example.com",
		Date:      time.Now().Add(-3 * time.Hour),
		Subject:   "fix: older commit",
	}
	vm.Commits = []model.CommitItem{headCommit, olderCommit}
	vm.SelectedCommitHash = headCommit.Hash
	vm.SelectedCommitDetail = &headCommit
	snapshot := ui.NewSignal(&vm)

	var activated model.CommitItem
	var compared string
	var loadedMore bool
	act := Actions{
		ActivateCommit:      func(c model.CommitItem) { activated = c },
		CompareSelectCommit: func(hash string) { compared = hash },
		LoadMoreCommits:     func() { loadedMore = true },
	}

	tester := ui.NewTester(func() {
		LiveRoot(snapshot, act, NewSplitState())
	}, 1360, 860)

	// When !HasMoreCommits and commits > 0: header shows tabular count badge and bottom footer bar is hidden.
	if !tester.HasExactText("2 commits") {
		t.Fatalf("expected '2 commits' badge in history header, texts=%v", tester.Texts())
	}
	if tester.HasText("Showing 2 commits") || tester.HasExactText("Load More") {
		t.Fatalf("bottom history footer should be hidden when !HasMoreCommits, texts=%v", tester.Texts())
	}

	// Commit row context menu exposes Checkout Commit… and Compare with Selected.
	v6RightClick(t, tester, "fix: older commit")
	menu := tester.Menu()
	for _, want := range []string{"Checkout Commit…", "Compare with Selected"} {
		if !slices.Contains(menu, want) {
			t.Fatalf("commit context menu missing %q: %v", want, menu)
		}
	}
	if err := tester.ChooseMenuItem("Compare with Selected"); err != nil {
		t.Fatal(err)
	}
	if compared != olderCommit.Hash {
		t.Fatalf("CompareSelectCommit = %q, want %q", compared, olderCommit.Hash)
	}

	v6RightClick(t, tester, "fix: older commit")
	if err := tester.ChooseMenuItem("Checkout Commit…"); err != nil {
		t.Fatal(err)
	}
	if activated.Hash != olderCommit.Hash {
		t.Fatalf("ActivateCommit = %q, want %q", activated.Hash, olderCommit.Hash)
	}

	// Compare with Selected is disabled when right-clicking the already-selected commit itself.
	v6RightClick(t, tester, "feat: head commit")
	if err := tester.ChooseMenuItem("Compare with Selected"); err == nil {
		t.Fatal("expected Compare with Selected to be disabled on the currently selected commit")
	}
	tester.CloseMenu()

	// Commit Detail card text is selectable and copyable via Cmd+A / Cmd+C.
	if err := tester.Click("Body paragraph for selection copy"); err != nil {
		t.Fatalf("click commit detail body: %v", err)
	}
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Key(ui.Cmd, ui.KeyC)
	clip := tester.Clipboard()
	for _, part := range []string{headCommit.Subject, headCommit.Body, headCommit.Author, headCommit.Hash} {
		if !strings.Contains(clip, part) {
			t.Errorf("copied commit detail %q missing %q", clip, part)
		}
	}

	// When HasMoreCommits is true: header shows "2+ commits" and bottom "Load More" bar is rendered and clickable.
	more := *snapshot.Peek()
	more.HasMoreCommits = true
	snapshot.Set(&more)
	tester.Frame()

	if !tester.HasExactText("2+ commits") {
		t.Fatalf("expected '2+ commits' badge when HasMoreCommits, texts=%v", tester.Texts())
	}
	if !tester.HasExactText("Load More") {
		t.Fatal("expected Load More button when HasMoreCommits is true")
	}
	v6Click(t, tester, "Load More")
	if !loadedMore {
		t.Fatal("expected LoadMoreCommits callback")
	}
}
