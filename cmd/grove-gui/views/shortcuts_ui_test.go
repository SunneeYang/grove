package views

import (
	"maps"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"grove/internal/config"
	"grove/internal/core/model"
)

func TestForkParityShortcutBehaviors(t *testing.T) {
	vm := sampleViewModel()
	vm.Config = config.Default()
	vm.MiddleTab = TabHistory
	vm.SelectedFilePath = "cmd/grove-gui/views/diffview.go"
	vm.SelectedFileStaged = false
	vm.Changes = []model.FileChange{
		{Path: "cmd/grove-gui/views/diffview.go", Status: "M", Staged: false},
		{Path: "internal/diff/parser.go", Status: "M", Staged: true},
		{Path: "conflict.go", Status: "UU", Staged: false},
	}
	vm.OperationState.ConflictFiles = []string{"conflict.go"}

	snapshot := ui.NewSignal(&vm)
	update := func(edit func(*ViewModel)) {
		next := *snapshot.Peek()
		edit(&next)
		snapshot.Set(&next)
	}

	var calls []string
	act := Actions{
		SetMiddleTab: func(tab MiddleTab) {
			calls = append(calls, "tab:"+string(rune('0'+tab)))
			update(func(vm *ViewModel) {
				vm.MiddleTab = tab
				vm.SelectedStash = nil
			})
		},
		JumpToRef:      func(ref, hash string) { calls = append(calls, "jump:"+ref+":"+hash) },
		StageFile:      func(path string) { calls = append(calls, "stage:"+path) },
		UnstageFile:    func(path string) { calls = append(calls, "unstage:"+path) },
		RequestDiscard: func(path string) { calls = append(calls, "discard:"+path) },
		IncreaseFontSize: func() { calls = append(calls, "inc_font") },
		OpenActionDialog: func(d ActionDialog) { calls = append(calls, "dialog:"+string(d.Kind)) },
	}

	splits := NewSplitState()
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 1100, 700)

	// ⌘1 switches from History to Local Changes; pressing ⌘1 again focuses Commit Subject.
	tester.Key(ui.Cmd, ui.Key1)
	tester.Frame()
	if snapshot.Peek().MiddleTab != TabChanges {
		t.Fatal("⌘1 did not switch to Local Changes")
	}
	if tester.Focused("Commit subject") {
		t.Fatal("first ⌘1 switch should not focus Commit subject yet")
	}
	tester.Key(ui.Cmd, ui.Key1)
	tester.Frame()
	if !tester.Focused("Commit subject") {
		t.Fatal("second ⌘1 on Local Changes did not focus Commit subject")
	}

	// ⌘S and ⇧⌘D must NOT fire while Commit Subject (a text input) has focus.
	calls = nil
	tester.Key(ui.Cmd, ui.KeyS)
	tester.Key(ui.Cmd|ui.Shift, ui.KeyD)
	if len(calls) != 0 {
		t.Fatalf("⌘S / ⇧⌘D fired while Commit subject focused: %v", calls)
	}

	// ⌘2 switches to All Commits; pressing ⌘2 again calls JumpToRef("HEAD", ""); ⌘0 also calls JumpToRef("HEAD", "").
	calls = nil
	tester.Key(ui.Cmd, ui.Key2)
	tester.Frame()
	if snapshot.Peek().MiddleTab != TabHistory {
		t.Fatal("⌘2 did not switch to All Commits")
	}
	calls = nil
	tester.Key(ui.Cmd, ui.Key2)
	if !slices.Equal(calls, []string{"jump:HEAD:"}) {
		t.Fatalf("second ⌘2 on All Commits = %v, want [jump:HEAD:]", calls)
	}
	calls = nil
	tester.Key(ui.Cmd, ui.Key0)
	if !slices.Equal(calls, []string{"jump:HEAD:"}) {
		t.Fatalf("⌘0 = %v, want [jump:HEAD:]", calls)
	}

	// ⌘S and ⇧⌘D must NOT fire outside Local Changes (e.g. All Commits).
	calls = nil
	tester.Key(ui.Cmd, ui.KeyS)
	tester.Key(ui.Cmd|ui.Shift, ui.KeyD)
	if len(calls) != 0 {
		t.Fatalf("⌘S / ⇧⌘D fired on All Commits: %v", calls)
	}

	// ⇧⌘C switches from History to Local Changes and focuses Commit Subject.
	tester.Key(ui.Cmd|ui.Shift, ui.KeyC)
	tester.Frame()
	if snapshot.Peek().MiddleTab != TabChanges || !tester.Focused("Commit subject") {
		t.Fatalf("⇧⌘C tab=%v focused=%v, want TabChanges + focused Commit subject", snapshot.Peek().MiddleTab, tester.Focused("Commit subject"))
	}

	// Move focus off Commit subject by clicking a non-text control, then test ⌘S and ⇧⌘D on unstaged/staged/conflicted/stash.
	v6Click(t, tester, "Local Changes")
	tester.Frame()

	// Unstaged file: ⌘S stages; ⇧⌘D discards.
	calls = nil
	tester.Key(ui.Cmd, ui.KeyS)
	if !slices.Equal(calls, []string{"stage:cmd/grove-gui/views/diffview.go"}) {
		t.Fatalf("⌘S on unstaged file = %v", calls)
	}
	calls = nil
	tester.Key(ui.Cmd|ui.Shift, ui.KeyD)
	if !slices.Equal(calls, []string{"discard:cmd/grove-gui/views/diffview.go"}) {
		t.Fatalf("⇧⌘D on unstaged file = %v", calls)
	}

	// Staged file: ⌘S unstages; ⇧⌘D does nothing.
	update(func(vm *ViewModel) {
		vm.SelectedFilePath = "internal/diff/parser.go"
		vm.SelectedFileStaged = true
	})
	tester.Frame()
	calls = nil
	tester.Key(ui.Cmd, ui.KeyS)
	tester.Key(ui.Cmd|ui.Shift, ui.KeyD)
	if !slices.Equal(calls, []string{"unstage:internal/diff/parser.go"}) {
		t.Fatalf("⌘S / ⇧⌘D on staged file = %v, want only unstage", calls)
	}

	// Conflicted file: neither ⌘S nor ⇧⌘D fires.
	update(func(vm *ViewModel) {
		vm.SelectedFilePath = "conflict.go"
		vm.SelectedFileStaged = false
	})
	tester.Frame()
	calls = nil
	tester.Key(ui.Cmd, ui.KeyS)
	tester.Key(ui.Cmd|ui.Shift, ui.KeyD)
	if len(calls) != 0 {
		t.Fatalf("⌘S / ⇧⌘D fired on conflicted file: %v", calls)
	}

	// Viewing a stash: ⌘S and ⇧⌘D do not fire; ⌘1 returns to Local Changes.
	update(func(vm *ViewModel) {
		vm.SelectedFilePath = "cmd/grove-gui/views/diffview.go"
		vm.SelectedStash = &model.StashItem{Ref: "stash@{0}", Message: "wip"}
	})
	tester.Frame()
	calls = nil
	tester.Key(ui.Cmd, ui.KeyS)
	tester.Key(ui.Cmd|ui.Shift, ui.KeyD)
	if len(calls) != 0 {
		t.Fatalf("⌘S / ⇧⌘D fired while viewing stash: %v", calls)
	}
	tester.Key(ui.Cmd, ui.Key1)
	tester.Frame()
	if snapshot.Peek().SelectedStash != nil {
		t.Fatal("⌘1 while viewing stash did not return to Local Changes")
	}

	// Live ⇧⌘= implicit alias works by default, stops when increase_font is rebound, and yields when another command binds ⇧⌘=.
	calls = nil
	tester.Key(ui.Cmd|ui.Shift, ui.KeyEqual)
	if !slices.Equal(calls, []string{"inc_font"}) {
		t.Fatalf("default ⇧⌘= alias = %v, want [inc_font]", calls)
	}
	update(func(vm *ViewModel) {
		cfg := vm.Config.Clone()
		cfg.Shortcuts = map[string]string{CmdIncreaseFont: "Alt+CmdOrCtrl+="}
		vm.Config = &cfg
	})
	tester.Frame()
	calls = nil
	tester.Key(ui.Cmd|ui.Shift, ui.KeyEqual)
	if len(calls) != 0 {
		t.Fatalf("rebound increase_font still fired ⇧⌘= alias: %v", calls)
	}
	update(func(vm *ViewModel) {
		cfg := vm.Config.Clone()
		cfg.Shortcuts = map[string]string{CmdCreateTag: "Shift+CmdOrCtrl+="}
		vm.Config = &cfg
	})
	tester.Frame()
	calls = nil
	tester.Key(ui.Cmd|ui.Shift, ui.KeyEqual)
	if !slices.Equal(calls, []string{"dialog:" + string(ActionCreateTag)}) {
		t.Fatalf("command claiming ⇧⌘= got %v, want [dialog:create_tag]", calls)
	}
}

func TestLiveShortcutCustomizationAndTooltips(t *testing.T) {
	vm := sampleViewModel()
	vm.Config = config.Default()
	snapshot := ui.NewSignal(&vm)
	setShortcuts := func(overrides map[string]string) {
		next := *snapshot.Peek()
		cfg := next.Config.Clone()
		cfg.Shortcuts = maps.Clone(overrides)
		next.Config = &cfg
		snapshot.Set(&next)
	}

	var fetches int
	act := Actions{
		FetchSelected: func() { fetches++ },
	}
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 1100, 700)

	// Default state: Toggle Workspace Tree has no shortcut suffix; Fetch has (⇧⌘F) and fires on ⇧⌘F.
	if info, ok := tester.AccessNamed("Toggle Workspace Tree"); !ok || info.Description != "Toggle Workspace Tree" {
		t.Fatalf("default Toggle Workspace Tree tooltip = %q (ok=%t)", info.Description, ok)
	}
	if info, ok := tester.AccessNamed("Fetch"); !ok || info.Description != "Fetch (⇧⌘F)" {
		t.Fatalf("default Fetch tooltip = %q (ok=%t)", info.Description, ok)
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyF)
	if fetches != 1 {
		t.Fatalf("default ⇧⌘F fetches = %d, want 1", fetches)
	}

	// Rebind Fetch -> ⌥⌘9 and bind Toggle Workspace Tree -> ⌥⌘1 live.
	setShortcuts(map[string]string{
		CmdFetch:               "Alt+CmdOrCtrl+9",
		CmdToggleWorkspaceTree: "Alt+CmdOrCtrl+1",
		CmdToggleSideBySide:    "Alt+CmdOrCtrl+D",
	})
	tester.Frame()

	if info, ok := tester.AccessNamed("Toggle Workspace Tree"); !ok || info.Description != "Toggle Workspace Tree (⌥⌘1)" {
		t.Fatalf("rebound Toggle Workspace Tree tooltip = %q (ok=%t)", info.Description, ok)
	}
	if info, ok := tester.AccessNamed("Fetch"); !ok || info.Description != "Fetch (⌥⌘9)" {
		t.Fatalf("rebound Fetch tooltip = %q (ok=%t)", info.Description, ok)
	}
	// Old ⇧⌘F must stop firing; new ⌥⌘9 must fire; new ⌥⌘1 must toggle workspace tree.
	tester.Key(ui.Cmd|ui.Shift, ui.KeyF)
	if fetches != 1 {
		t.Fatalf("old ⇧⌘F still fired after rebind: fetches=%d", fetches)
	}
	tester.Key(ui.Cmd|ui.Alt, ui.Key9)
	if fetches != 2 {
		t.Fatalf("new ⌥⌘9 did not fire Fetch: fetches=%d", fetches)
	}
	tester.Key(ui.Cmd|ui.Alt, ui.Key1)
	tester.Frame()
	if splits.Col1Visible.Peek() {
		t.Fatal("custom ⌥⌘1 did not toggle workspace tree closed")
	}
	tester.Key(ui.Cmd|ui.Alt, ui.Key1)
	tester.Frame()
	if !splits.Col1Visible.Peek() {
		t.Fatal("custom ⌥⌘1 did not toggle workspace tree open")
	}

	// Settings keycap reflects live rebound shortcut and disappears when unbound.
	tester.Key(ui.Cmd, ui.KeyComma)
	tester.Frame()
	v6Click(t, tester, "Workflow & Diff")
	tester.Frame()
	if !tester.HasExactText("⌥⌘D") {
		t.Fatal("Workflow & Diff Settings keycap did not update to ⌥⌘D")
	}
	setShortcuts(map[string]string{
		CmdFetch:            "",
		CmdToggleSideBySide: "",
	})
	tester.Frame()
	if tester.HasExactText("⌥⌘D") || tester.HasExactText("⌘D") {
		t.Fatal("unbound Toggle Side-by-Side Diff still rendered a keycap in Workflow & Diff Settings")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if info, ok := tester.AccessNamed("Fetch"); !ok || info.Description != "Fetch" {
		t.Fatalf("unbound Fetch tooltip = %q (ok=%t)", info.Description, ok)
	}
	tester.Key(ui.Cmd|ui.Alt, ui.Key9)
	tester.Key(ui.Cmd|ui.Shift, ui.KeyF)
	if fetches != 2 {
		t.Fatalf("unbound Fetch still fired: fetches=%d", fetches)
	}
}

func TestSettingsKeyboardShortcutsUI(t *testing.T) {
	vm := sampleViewModel()
	vm.Config = config.Default()
	vm.GlobalHotkeyError = "Shortcut already registered by another app."
	snapshot := ui.NewSignal(&vm)
	update := func(edit func(*ViewModel)) {
		next := *snapshot.Peek()
		edit(&next)
		snapshot.Set(&next)
	}

	var (
		setCalls     [][2]string
		resetCalls   []string
		resetAll     int
		pauseCalls   []bool
		fontDecrease int
	)
	act := Actions{
		SetShortcut: func(id, accel string) {
			setCalls = append(setCalls, [2]string{id, accel})
			update(func(vm *ViewModel) {
				cfg := vm.Config.Clone()
				spec, ok := ShortcutDef(id)
				if !ok {
					return
				}
				if accel == spec.Default {
					delete(cfg.Shortcuts, id)
				} else {
					if cfg.Shortcuts == nil {
						cfg.Shortcuts = make(map[string]string)
					}
					cfg.Shortcuts[id] = accel
				}
				vm.Config = &cfg
			})
		},
		ResetShortcut: func(id string) {
			resetCalls = append(resetCalls, id)
			update(func(vm *ViewModel) {
				cfg := vm.Config.Clone()
				delete(cfg.Shortcuts, id)
				vm.Config = &cfg
			})
		},
		ResetAllShortcuts: func() {
			resetAll++
			update(func(vm *ViewModel) {
				cfg := vm.Config.Clone()
				cfg.Shortcuts = nil
				vm.Config = &cfg
			})
		},
		PauseGlobalHotkey: func(paused bool) { pauseCalls = append(pauseCalls, paused) },
		DecreaseFontSize:  func() { fontDecrease++ },
	}

	splits := NewSplitState()
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 1100, 760)
	settingsOpen := func() bool { _, ok := tester.AccessByRole(ui.RoleDialog, "Settings"); return ok }

	// Open Settings directly to Keyboard Shortcuts.
	tester.Key(ui.Cmd, ui.KeySlash)
	tester.Frame()
	if !settingsOpen() || splits.settingsTab.Peek() != SettingsShortcuts {
		t.Fatal("⌘/ did not open Settings to Keyboard Shortcuts")
	}

	// GlobalHotkeyError renders inline warning in the Global Hotkey card.
	if !tester.HasText("Shortcut already registered by another app.") {
		t.Fatal("GlobalHotkeyError inline warning is not rendered")
	}
	// Reset All is disabled when there are no overrides.
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Reset All"); !ok || !btn.Disabled {
		t.Fatalf("Reset All without overrides = %+v (ok=%t), want disabled", btn, ok)
	}

	// With empty filter (where Esc normally closes Settings), Esc while recording stops recording WITHOUT closing Settings.
	v6Click(t, tester, "Show / Hide Grove")
	tester.Frame()
	if !slices.Equal(pauseCalls, []bool{true}) {
		t.Fatalf("PauseGlobalHotkey on start recording = %v, want [true]", pauseCalls)
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !settingsOpen() {
		t.Fatal("Esc while recording with empty filter closed Settings")
	}
	if !slices.Equal(pauseCalls, []bool{true, false}) {
		t.Fatalf("PauseGlobalHotkey after Esc = %v, want [true false]", pauseCalls)
	}
	pauseCalls = nil

	// Filter to "Fetch" so its recorder is scrolled into view cleanly.
	v6Click(t, tester, "Filter settings")
	tester.Type("Fetch")
	tester.Frame()

	// Start recording on Fetch -> PauseGlobalHotkey(true).
	v6Click(t, tester, "Fetch")
	tester.Frame()
	if !slices.Equal(pauseCalls, []bool{true}) {
		t.Fatalf("PauseGlobalHotkey on start recording = %v, want [true]", pauseCalls)
	}

	// While recording: conflicting Grove command (⌘1) refused with "Used by Local Changes",
	// reserved system key (⌘C) refused with "Reserved by Copy", and modal shortcuts (⌘, / ⌘/ / ⌘-) are suppressed.
	tester.Key(ui.Cmd, ui.Key1)
	tester.Frame()
	if !tester.HasText("Used by Local Changes") {
		t.Fatalf("conflict refusal missing; Fetch field = %+v", func() ui.AccessInfo { a, _ := tester.AccessNamed("Fetch"); return a }())
	}
	tester.Key(ui.Cmd, ui.KeyC)
	tester.Frame()
	if !tester.HasText("Reserved by Copy") {
		t.Fatalf("reserved refusal missing; Fetch field = %+v", func() ui.AccessInfo { a, _ := tester.AccessNamed("Fetch"); return a }())
	}
	tester.Key(ui.Cmd, ui.KeyComma)
	tester.Key(ui.Cmd, ui.KeySlash)
	tester.Key(ui.Cmd, ui.KeyMinus)
	tester.Frame()
	if !settingsOpen() || fontDecrease != 0 {
		t.Fatalf("modal shortcuts fired while recording: open=%t fontDecrease=%d", settingsOpen(), fontDecrease)
	}
	if len(setCalls) != 0 {
		t.Fatalf("refused shortcuts called SetShortcut: %v", setCalls)
	}

	// Esc while recording stops recording WITHOUT clearing query or closing Settings.
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !settingsOpen() {
		t.Fatal("Esc while recording closed Settings")
	}
	if !slices.Equal(pauseCalls, []bool{true, false}) {
		t.Fatalf("PauseGlobalHotkey after Esc = %v, want [true false]", pauseCalls)
	}

	// Record a valid new shortcut (⌥⌘9) -> calls SetShortcut and unpauses global hotkey.
	v6Click(t, tester, "Fetch")
	tester.Key(ui.Cmd|ui.Alt, ui.Key9)
	tester.Frame()
	if !slices.Equal(setCalls, [][2]string{{CmdFetch, "Alt+CmdOrCtrl+9"}}) {
		t.Fatalf("SetShortcut after recording ⌥⌘9 = %v", setCalls)
	}
	if !slices.Equal(pauseCalls, []bool{true, false, true, false}) {
		t.Fatalf("PauseGlobalHotkey after record = %v, want [true false true false]", pauseCalls)
	}

	// Search filter matches live customized shortcut text ("⌥⌘9").
	v6Click(t, tester, "Filter settings")
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("⌥⌘9")
	tester.Frame()
	if _, ok := tester.AccessNamed("Fetch"); !ok {
		t.Fatal("search filter did not match customized shortcut text ⌥⌘9")
	}
	if _, ok := tester.AccessNamed("Commit & Push"); ok {
		t.Fatal("search filter for ⌥⌘9 unexpectedly showed Commit & Push")
	}

	// Backspace while recording clears to unbound ("").
	v6Click(t, tester, "Fetch")
	tester.Key(0, ui.KeyBackspace)
	tester.Frame()
	if len(setCalls) != 2 || setCalls[1] != ([2]string{CmdFetch, ""}) {
		t.Fatalf("Backspace did not clear Fetch to unbound: %v", setCalls)
	}

	// Filter by command name and test per-row Reset.
	v6Click(t, tester, "Filter settings")
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("Fetch")
	tester.Frame()
	v6Click(t, tester, "Reset Fetch")
	tester.Frame()
	if !slices.Equal(resetCalls, []string{CmdFetch}) {
		t.Fatalf("per-row Reset calls = %v, want [fetch]", resetCalls)
	}
	if got := ResolveShortcutsFor(snapshot.Peek()).Accelerator(CmdFetch); got != "Shift+CmdOrCtrl+F" {
		t.Fatalf("Fetch after Reset = %q, want default Shift+CmdOrCtrl+F", got)
	}

	// Rebind again and verify Reset All clears all overrides.
	v6Click(t, tester, "Fetch")
	tester.Key(ui.Cmd|ui.Alt, ui.Key9)
	tester.Frame()
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Reset All"); !ok || btn.Disabled {
		t.Fatalf("Reset All with override = %+v (ok=%t), want enabled", btn, ok)
	}
	v6Click(t, tester, "Reset All")
	tester.Frame()
	if resetAll != 1 || ResolveShortcutsFor(snapshot.Peek()).HasOverrides() {
		t.Fatalf("Reset All failed: calls=%d hasOverrides=%t", resetAll, ResolveShortcutsFor(snapshot.Peek()).HasOverrides())
	}
}

func TestSettingsModalShortcutsSurviveDynamicOnRerun(t *testing.T) {
	vm := sampleViewModel()
	vm.Config = config.Default()
	snapshot := ui.NewSignal(&vm)
	update := func(edit func(*ViewModel)) {
		next := *snapshot.Peek()
		edit(&next)
		snapshot.Set(&next)
	}

	var fontDecrease, fetches int
	act := Actions{
		SetShortcut: func(id, accel string) {
			update(func(vm *ViewModel) {
				cfg := vm.Config.Clone()
				if cfg.Shortcuts == nil {
					cfg.Shortcuts = make(map[string]string)
				}
				cfg.Shortcuts[id] = accel
				vm.Config = &cfg
			})
		},
		DecreaseFontSize: func() { fontDecrease++ },
		FetchSelected:    func() { fetches++ },
	}

	splits := NewSplitState()
	tester := ui.NewTester(func() {
		WorkspaceShortcuts(splits, snapshot.Get, act)
		LiveRoot(snapshot, act, splits)
	}, 1100, 760)
	settingsOpen := func() bool { _, ok := tester.AccessByRole(ui.RoleDialog, "Settings"); return ok }

	// Open Settings to Keyboard Shortcuts and confirm no separate REFERENCE header remains.
	tester.Key(ui.Cmd, ui.KeySlash)
	tester.Frame()
	if !settingsOpen() || splits.settingsTab.Peek() != SettingsShortcuts {
		t.Fatal("⌘/ did not open Settings to Keyboard Shortcuts")
	}
	if tester.HasExactText("REFERENCE") {
		t.Fatal("Settings sidebar still renders REFERENCE header")
	}

	// Filter and rebind Fetch -> ⌥⌘9 while Settings stays open, triggering ui.DynamicOn re-run.
	v6Click(t, tester, "Filter settings")
	tester.Type("Fetch")
	tester.Frame()
	v6Click(t, tester, "Fetch")
	tester.Key(ui.Cmd|ui.Alt, ui.Key9)
	tester.Frame()

	// Without closing or reopening Settings, modal shortcuts (⌘-, ⌘/, ⌘,) must still work.
	tester.Key(ui.Cmd, ui.KeyMinus)
	tester.Frame()
	if fontDecrease != 1 {
		t.Fatalf("⌘- after in-Settings rebind: fontDecrease = %d, want 1", fontDecrease)
	}

	v6Click(t, tester, "Appearance")
	tester.Frame()
	if splits.settingsTab.Peek() != SettingsAppearance {
		t.Fatalf("tab = %v, want SettingsAppearance", splits.settingsTab.Peek())
	}
	tester.Key(ui.Cmd, ui.KeySlash)
	tester.Frame()
	if !settingsOpen() || splits.settingsTab.Peek() != SettingsShortcuts {
		t.Fatalf("⌘/ after in-Settings rebind: open=%t tab=%v, want open on SettingsShortcuts", settingsOpen(), splits.settingsTab.Peek())
	}

	tester.Key(ui.Cmd, ui.KeyComma)
	tester.Frame()
	if settingsOpen() {
		t.Fatal("⌘, after in-Settings rebind did not close Settings")
	}

	// Newly bound workspace shortcut must also fire after DynamicOn re-run.
	tester.Key(ui.Cmd|ui.Alt, ui.Key9)
	if fetches != 1 {
		t.Fatalf("⌥⌘9 after DynamicOn re-run: fetches = %d, want 1", fetches)
	}
}
