package views

import (
	"slices"
	"strings"
	"testing"

	"grove/internal/config"
	"grove/internal/core/model"

	"github.com/egoist/mygo/ui"
)

func TestPhase3CommandPaletteOpenFilterAndExecute(t *testing.T) {
	vm := sampleViewModel()
	vm.Config = config.Default()
	vm.Branches = []model.BranchInfo{
		{Name: "develop", FullRef: "refs/heads/develop", IsCurrent: true, HeadSHA: "1111111"},
		{Name: "feat/palette", FullRef: "refs/heads/feat/palette", HeadSHA: "2222222"},
		{Name: "origin/release", FullRef: "refs/remotes/origin/release", IsRemote: true, HeadSHA: "3333333"},
	}
	snapshot := ui.NewSignal(&vm)

	var (
		selectedRepos     []string
		selectedWorktrees [][2]string
		jumpedRefs        [][2]string
		activatedBranches []string
		fetches           int
		appearances       []string
	)
	act := Actions{
		SelectRepo:     func(path string) { selectedRepos = append(selectedRepos, path) },
		SelectWorktree: func(repoPath, wtPath string) { selectedWorktrees = append(selectedWorktrees, [2]string{repoPath, wtPath}) },
		JumpToRef:      func(ref, sha string) { jumpedRefs = append(jumpedRefs, [2]string{ref, sha}) },
		ActivateRef:    func(b model.BranchInfo) { activatedBranches = append(activatedBranches, b.Name) },
		FetchSelected:  func() { fetches++ },
		SetAppearance:  func(mode string) { appearances = append(appearances, mode) },
	}

	splits := NewSplitState()
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 1280, 800)

	// Cmd+K opens the Command Palette and focuses its search input.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("Cmd+K did not open Command Palette")
	}
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Command Palette"); !ok {
		t.Fatal("Command Palette dialog missing after Cmd+K")
	}
	if !tester.TextInputState().Active {
		t.Fatal("Command Palette search input did not receive focus")
	}

	// Fuzzy-filter repository and select via Enter.
	tester.Type("assets")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if splits.commandPalette.Open.Peek() {
		t.Fatal("Command Palette did not close after choosing repository")
	}
	if !slices.Equal(selectedRepos, []string{"/work/miwu/assets"}) {
		t.Fatalf("SelectRepo = %v, want [/work/miwu/assets]", selectedRepos)
	}

	// Fuzzy-filter linked worktree (prunable worktree must be excluded) and select via click.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("chore/stale")
	tester.Frame()
	if !tester.HasText("No matching commands or targets") {
		t.Fatalf("prunable worktree unexpectedly matched: texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()

	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("wt-old")
	tester.Frame()
	v6Click(t, tester, "client / fix/old-ref")
	if !slices.Equal(selectedWorktrees, [][2]string{{"/work/pineapple/client", "/work/pineapple/client-wt-old"}}) {
		t.Fatalf("SelectWorktree = %v, want [[/work/pineapple/client /work/pineapple/client-wt-old]]", selectedWorktrees)
	}

	// Fuzzy-filter branch -> JumpToRef via Enter.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("origin/release")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if !slices.Equal(jumpedRefs, [][2]string{{"refs/remotes/origin/release", "3333333"}}) {
		t.Fatalf("JumpToRef = %v, want [[refs/remotes/origin/release 3333333]]", jumpedRefs)
	}

	// Fuzzy-filter Checkout <local branch> -> ActivateRef via Enter.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("checkout feat/palette")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if !slices.Equal(activatedBranches, []string{"feat/palette"}) {
		t.Fatalf("ActivateRef = %v, want [feat/palette]", activatedBranches)
	}

	// Fuzzy-filter workspace command ("Fetch") -> executes FetchSelected; Command Palette itself excluded.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("Command Palette")
	tester.Frame()
	if !tester.HasText("No matching commands or targets") {
		t.Fatalf("Command Palette command should be excluded from palette items: texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()

	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("Repository Fetch")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if fetches != 1 {
		t.Fatalf("FetchSelected calls = %d, want 1", fetches)
	}

	// Appearance quick switch -> calls SetAppearance("dark").
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("Appearance: Dark")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if !slices.Equal(appearances, []string{"dark"}) {
		t.Fatalf("SetAppearance = %v, want [dark]", appearances)
	}
}

func TestPhase3StatusCapsuleOpensCommandPaletteAndFallback(t *testing.T) {
	vm := sampleViewModel()
	vm.Config = config.Default()
	snapshot := ui.NewSignal(&vm)
	splits := NewSplitState()

	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{}, splits)
	}, 1440, 840)

	v6Click(t, tester, "Switch repository")
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("clicking Status Capsule did not open Command Palette")
	}
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Command Palette"); !ok {
		t.Fatal("Command Palette dialog not visible after clicking Status Capsule")
	}

	// Fallback when splits.commandPalette is nil still focuses workspace search.
	fallbackSplits := NewSplitState()
	fallbackSplits.commandPalette = nil
	fallbackSplits.Col1Visible.Set(false)
	fallbackTester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{}, fallbackSplits)
	}, 1440, 840)
	v6Click(t, fallbackTester, "Switch repository")
	if !fallbackSplits.Col1Visible.Peek() || !fallbackTester.Focused("Filter repositories") {
		t.Fatal("Status Capsule fallback did not open and focus workspace search")
	}
}

func TestPhase3CommandPaletteGuardsWorkspaceShortcutsBehindModal(t *testing.T) {
	vm := sampleViewModel()
	vm.Config = config.Default()
	vm.CompareCommitHash = "abc1234"
	snapshot := ui.NewSignal(&vm)

	var fetches, discards, clearCompares int
	act := Actions{
		FetchSelected:  func() { fetches++ },
		RequestDiscard: func(string) { discards++ },
		ClearCompare:   func() { clearCompares++ },
	}
	splits := NewSplitState()
	cmds := WorkspaceCommands(splits, snapshot.Get, act)
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 1280, 800)

	// Open Command Palette via Cmd+K.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("Cmd+K did not open Command Palette")
	}

	// Programmatic WorkspaceCommands other than CmdCommandPalette are blocked while palette is open.
	var paletteCmd WorkspaceCommand
	for _, c := range cmds {
		switch c.ID {
		case CmdFetch:
			c.Run()
		case CmdCommandPalette:
			paletteCmd = c
		}
	}
	if fetches != 0 {
		t.Fatalf("Fetch ran while Command Palette open: fetches=%d", fetches)
	}

	// Backspace/Delete/Cmd+C/Escape must not trigger background discard or clear-compare.
	tester.Key(0, ui.KeyBackspace)
	tester.Key(0, ui.KeyDelete)
	tester.Key(ui.Cmd, ui.KeyC)
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if discards != 0 || clearCompares != 0 {
		t.Fatalf("background shortcuts fired while palette open: discards=%d clearCompares=%d", discards, clearCompares)
	}
	if splits.commandPalette.Open.Peek() {
		t.Fatal("Escape did not close Command Palette")
	}

	// CmdCommandPalette command itself toggles open -> closed cleanly.
	paletteCmd.Run()
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("CmdCommandPalette Run did not open palette")
	}
	paletteCmd.Run()
	if splits.commandPalette.Open.Peek() {
		t.Fatal("CmdCommandPalette Run did not close open palette")
	}
}

func TestPhase3CommandPaletteDeduplicatesDuplicateReposAndBranches(t *testing.T) {
	vm := sampleViewModel()
	dupRepo := vm.Groups[0].Repos[0]
	sameNameRepo := dupRepo
	sameNameRepo.Path = "/work/other/client"
	vm.Groups = append(vm.Groups, GroupSection{
		Name:  "dup",
		Repos: []model.RepoSummary{dupRepo, sameNameRepo, {Name: "empty-path"}},
	})
	vm.Branches = []model.BranchInfo{
		{Name: "main", FullRef: "refs/heads/main", HeadSHA: "aaa"},
		{Name: "main", FullRef: "refs/heads/main", HeadSHA: "bbb"}, // exact duplicate FullRef
		{Name: "main", FullRef: "refs/remotes/origin/main", IsRemote: true, HeadSHA: "ccc"},
		{Name: "no-fullref"},
		{Name: "no-fullref"}, // duplicate fallback ref
		{},                   // completely empty
	}
	snapshot := ui.NewSignal(&vm)
	splits := NewSplitState()

	items, _ := buildCommandPaletteItems(&vm, splits, snapshot.Get, Actions{})
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		if it.ID == "" {
			t.Fatalf("found empty item ID: %+v", it)
		}
		if seen[it.ID] {
			t.Fatalf("duplicate item ID %q in palette items", it.ID)
		}
		seen[it.ID] = true
	}
	if !seen["repo:/work/pineapple/client"] || !seen["repo:/work/other/client"] {
		t.Fatalf("same-name repos with different paths should both be present")
	}
	if !seen["branch:refs/heads/main"] || !seen["checkout:refs/heads/main"] || !seen["branch:refs/remotes/origin/main"] {
		t.Fatalf("expected branch and checkout items to be present")
	}

	// Opening the actual mounted command.Palette must not panic.
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, Actions{})
		LiveRoot(snapshot, Actions{}, splits)
	}, 1280, 800)
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("palette failed to open with duplicate inputs")
	}
}

func TestPhase3CommandPaletteShortcutCustomizable(t *testing.T) {
	resolved := ResolveShortcuts(map[string]string{
		CmdCommandPalette: "Alt+CmdOrCtrl+K",
	})
	if len(resolved.Warnings) != 0 {
		t.Fatalf("override warnings = %v, want none", resolved.Warnings)
	}
	if got := resolved.Accelerator(CmdCommandPalette); got != "Alt+CmdOrCtrl+K" {
		t.Fatalf("Accelerator(CmdCommandPalette) = %q, want Alt+CmdOrCtrl+K", got)
	}

	vm := sampleViewModel()
	cfg := config.Default()
	cfg.Shortcuts = map[string]string{CmdCommandPalette: "Alt+CmdOrCtrl+K"}
	vm.Config = cfg
	snapshot := ui.NewSignal(&vm)
	splits := NewSplitState()

	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, Actions{})
		LiveRoot(snapshot, Actions{}, splits)
	}, 1440, 840)

	// Capsule badge and tooltip reflect the customized shortcut.
	wantDisplay := resolved.Display(CmdCommandPalette)
	if !tester.HasExactText(wantDisplay) {
		t.Fatalf("capsule did not show rebound Command Palette keycap %q", wantDisplay)
	}
	if info, ok := tester.AccessNamed("Switch repository"); !ok || !strings.Contains(info.Description, wantDisplay) {
		t.Fatalf("capsule tooltip = %q (ok=%v), want %q", info.Description, ok, wantDisplay)
	}

	// Default Cmd+K no longer opens palette; custom Alt+Cmd+K opens it.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	if splits.commandPalette.Open.Peek() {
		t.Fatal("default Cmd+K opened palette after override")
	}
	tester.Key(ui.Cmd|ui.Alt, ui.KeyK)
	tester.Frame()
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("rebound Alt+Cmd+K did not open Command Palette")
	}
}
