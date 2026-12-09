package views

import (
	"slices"
	"strings"
	"testing"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	"github.com/egoist/mygo/ui"
)

func TestPhase2PullSplitChevronDisabledDuringOperation(t *testing.T) {
	vm := sampleViewModel()
	vm.Branches = []model.BranchInfo{{Name: "feat/wt-cache", IsCurrent: true, Behind: 2}}
	snapshot := ui.NewSignal(&vm)
	var pulled []model.PullStrategy
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			PullSelected: func(strategy model.PullStrategy) { pulled = append(pulled, strategy) },
		}, NewSplitState())
	}, 1280, 800)

	p := theme.ForAppearance(vm.DarkMode)
	pullBtn, ok := tester.AccessNamed("Pull ↓2")
	if !ok || pullBtn.Disabled || pullBtn.Bounds.H != p.ToolbarHeight-8 {
		t.Fatalf("Pull button = %+v (ok=%v), want enabled height %.1f", pullBtn, ok, p.ToolbarHeight-8)
	}
	chev, ok := tester.AccessNamed("Pull options")
	if !ok || chev.Disabled || chev.Bounds.H != p.ToolbarHeight-8 {
		t.Fatalf("Pull options chevron = %+v (ok=%v), want enabled height %.1f", chev, ok, p.ToolbarHeight-8)
	}
	if chev.Bounds.X < pullBtn.Bounds.X+pullBtn.Bounds.W {
		t.Fatalf("Pull options overlaps Pull: pull=%+v chev=%+v", pullBtn.Bounds, chev.Bounds)
	}

	// Active conflict/operation must disable both Pull and Pull options chevron.
	blocked := vm
	blocked.OperationState = model.RepoOperationState{Kind: model.OpMerge, InProgress: true}
	snapshot.Set(&blocked)
	tester.Frame()

	if btn, ok := tester.AccessNamed("Pull ↓2"); !ok || !btn.Disabled {
		t.Fatalf("Pull during operation = %+v (ok=%v), want disabled", btn, ok)
	}
	if btn, ok := tester.AccessNamed("Pull options"); !ok || !btn.Disabled {
		t.Fatalf("Pull options during operation = %+v (ok=%v), want disabled", btn, ok)
	}
	if len(pulled) != 0 {
		t.Fatalf("unexpected pull calls: %v", pulled)
	}
}

func TestPhase2StatusCapsuleFocusesWorkspaceAndHealthAlertIndependent(t *testing.T) {
	vm := sampleViewModel()
	repo := *vm.SelectedRepo
	repo.HealthStatus = model.HealthWarn
	vm.SelectedRepo = &repo
	snapshot := ui.NewSignal(&vm)
	splits := NewSplitState()
	splits.Col1Visible.Set(false)

	var healthClicks int
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			OpenHealthModal: func() { healthClicks++ },
		}, splits)
	}, 1440, 840)

	shortcutDisplay := ResolveShortcutsFor(&vm).Display(CmdCommandPalette)
	if shortcutDisplay != "" && !tester.HasExactText(shortcutDisplay) {
		t.Errorf("wide window capsule missing shortcut badge %q", shortcutDisplay)
	}
	if info, ok := tester.AccessNamed("Switch repository"); !ok || !strings.Contains(info.Description, " — click or press "+shortcutDisplay+" for Command Palette") {
		t.Errorf("capsule tooltip = %q (ok=%v), want Command Palette hint", info.Description, ok)
	}

	// Clicking health alert must trigger OpenHealthModal without opening Command Palette or workspace tree.
	v6Click(t, tester, "Repository health warning")
	if healthClicks != 1 {
		t.Fatalf("health alert clicks = %d, want 1", healthClicks)
	}
	if splits.Col1Visible.Peek() || splits.commandPalette.Open.Peek() {
		t.Fatal("health alert click unexpectedly opened workspace tree or Command Palette")
	}

	// Clicking the interactive status capsule opens the Command Palette.
	v6Click(t, tester, "Switch repository")
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("status capsule click did not open Command Palette")
	}
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Command Palette"); !ok {
		t.Fatal("Command Palette dialog not mounted after status capsule click")
	}
	if healthClicks != 1 {
		t.Fatalf("status capsule click triggered health alert: clicks=%d", healthClicks)
	}

	// Dismissing with Escape and clicking capsule again re-opens the Command Palette.
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if splits.commandPalette.Open.Peek() {
		t.Fatal("Escape did not close Command Palette")
	}
	v6Click(t, tester, "Switch repository")
	if !splits.commandPalette.Open.Peek() {
		t.Fatal("second status capsule click did not re-open Command Palette")
	}

	// Narrow window hides the trailing shortcut badge to keep capsule compact.
	narrow := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{}, NewSplitState())
	}, 960, 600)
	if shortcutDisplay != "" && narrow.HasExactText(shortcutDisplay) {
		t.Errorf("narrow window capsule should hide shortcut badge %q", shortcutDisplay)
	}
}

func TestPhase2CommitDockContextCounterAndSplitMenu(t *testing.T) {
	vm := sampleViewModel()
	vm.DarkMode = false
	vm.CommitSubject = "feat: split commit button"
	snapshot := ui.NewSignal(&vm)
	var commits, commitAndPushes int
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			Commit:        func() { commits++ },
			CommitAndPush: func() { commitAndPushes++ },
		}, NewSplitState())
	}, 1280, 800)

	p := theme.ForAppearance(vm.DarkMode)

	// Target branch and staged count badge are visible in the commit dock context strip.
	if !tester.HasExactText("1 staged") {
		t.Fatal("commit dock missing '1 staged' badge")
	}
	subjectBox, ok := tester.Find("Commit subject")
	if !ok {
		t.Fatal("missing Commit subject input")
	}
	stagedBadge, ok := tester.Find("1 staged")
	if !ok || stagedBadge.Y >= subjectBox.Y {
		t.Fatalf("staged badge = %+v should appear above Commit subject %+v", stagedBadge, subjectBox)
	}
	if !tester.HasExactText("feat/wt-cache") {
		t.Fatal("commit dock missing target branch name")
	}

	// Primary Commit and Commit options chevron share exact height p.SearchHeight.
	commitBtn, ok := tester.AccessByRole(ui.RoleButton, "Commit")
	if !ok || commitBtn.Disabled || commitBtn.Bounds.H != p.SearchHeight {
		t.Fatalf("Commit button = %+v (ok=%v), want enabled height %.1f", commitBtn, ok, p.SearchHeight)
	}
	optsBtn, ok := tester.AccessNamed("Commit options")
	if !ok || optsBtn.Disabled || optsBtn.Bounds.H != p.SearchHeight {
		t.Fatalf("Commit options button = %+v (ok=%v), want enabled height %.1f", optsBtn, ok, p.SearchHeight)
	}

	// Opening Commit options menu and choosing Commit & Push triggers CommitAndPush.
	v6Click(t, tester, "Commit options")
	if !tester.HasExactText("Commit & Push") {
		t.Fatal("Commit options menu missing 'Commit & Push'")
	}
	v6Click(t, tester, "Commit & Push")
	if commitAndPushes != 1 || commits != 0 {
		t.Fatalf("after Commit & Push: commits=%d commitAndPushes=%d, want 0/1", commits, commitAndPushes)
	}

	// Subject length > 72 renders danger counter; detached + 0 staged shows Detached HEAD + No staged files.
	detached := vm
	wt := *vm.SelectedWorktree
	wt.Branch = ""
	wt.IsDetached = true
	detached.SelectedWorktree = &wt
	detached.Changes = []model.FileChange{{Path: "README.md", Status: "M", Staged: false}}
	detached.CommitSubject = strings.Repeat("a", 75)
	detached.InputEdits.CommitSubject++
	snapshot.Set(&detached)
	tester.Frame()

	if !tester.HasExactText("Detached HEAD") {
		t.Fatal("detached worktree missing 'Detached HEAD' badge in commit dock")
	}
	if !tester.HasExactText("No staged files") {
		t.Fatal("zero staged files missing 'No staged files' indicator in commit dock")
	}
	counterBox, ok := tester.Find("75")
	if !ok {
		t.Fatal("subject length counter '75' missing")
	}
	if !hasPixelColor(tester, counterBox, p.Danger) {
		t.Errorf("subject counter '75' did not render in danger color %v", p.Danger)
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Commit"); !ok || !btn.Disabled {
		t.Fatalf("Commit with no staged files = %+v (ok=%v), want disabled", btn, ok)
	}
	if btn, ok := tester.AccessNamed("Commit options"); !ok || !btn.Disabled {
		t.Fatalf("Commit options with no staged files = %+v (ok=%v), want disabled", btn, ok)
	}
}

func TestPhase2StageAllUnstageAllAndSettingsToggle(t *testing.T) {
	vm := sampleViewModel()
	snapshot := ui.NewSignal(&vm)
	var stages, unstages, wsToggles int
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, Actions{
			StageAll:               func() { stages++ },
			UnstageAll:             func() { unstages++ },
			ToggleIgnoreWhitespace: func() { wsToggles++ },
		}, splits)
	}, 1280, 800)

	v6Click(t, tester, "Stage All")
	v6Click(t, tester, "Unstage All")
	if stages != 1 || unstages != 1 {
		t.Fatalf("bulk buttons fired: stage=%d unstage=%d, want 1/1", stages, unstages)
	}

	// Verify filtered tooltip text updates when FileFilter is active.
	filtered := vm
	filtered.FileFilter = "parser"
	filtered.InputEdits.FileFilter++
	snapshot.Set(&filtered)
	tester.Frame()
	if !tester.HasExactText("1/3") {
		t.Fatalf("expected file filter count '1/3', texts=%v", tester.Texts())
	}

	// Open Settings Tools & Diff tab and toggle Ignore Whitespace.
	splits.openSettings(SettingsToolsDiff, Actions{})
	tester.Frame()
	toggle, ok := tester.AccessByRole(ui.RoleButton, "Ignore Whitespace")
	if !ok || toggle.Disabled {
		t.Fatalf("Ignore Whitespace toggle = %+v (ok=%v), want enabled", toggle, ok)
	}
	if slices.Contains(tester.Texts(), "Ignore Whitespace") {
		v6Click(t, tester, "Ignore Whitespace")
	}
	if wsToggles != 1 {
		t.Fatalf("Ignore Whitespace toggles = %d, want 1", wsToggles)
	}
}
