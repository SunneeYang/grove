package views

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"grove/internal/config"
)

func TestShortcutDefaultsValidUniqueAndRoundTrip(t *testing.T) {
	defs := ShortcutDefs()
	if len(defs) != 43 {
		t.Fatalf("len(ShortcutDefs()) = %d, want 43", len(defs))
	}
	resolved := ResolveShortcuts(nil)
	if len(resolved.Warnings) != 0 {
		t.Fatalf("defaults produced warnings: %v", resolved.Warnings)
	}
	if resolved.HasOverrides() {
		t.Fatal("default resolution reported HasOverrides() == true")
	}

	seen := make(map[ui.KeyShortcut]string)
	for _, spec := range defs {
		k := resolved.Binding(spec.ID)
		acc := resolved.Accelerator(spec.ID)
		if spec.Default == "" {
			if !k.IsZero() || acc != "" || resolved.Display(spec.ID) != "" {
				t.Errorf("%s: unbound default resolved to %v / %q", spec.ID, k, acc)
			}
			continue
		}
		if acc != spec.Default {
			t.Errorf("%s: PortableAccelerator round-trip = %q, want %q", spec.ID, acc, spec.Default)
		}
		if !isRecordableShortcut(k) {
			t.Errorf("%s: default %q is not recordable", spec.ID, spec.Default)
		}
		if reserved, ok := IsReservedShortcut(k); ok {
			t.Errorf("%s: default %q conflicts with reserved %q", spec.ID, spec.Default, reserved)
		}
		if prev, dup := seen[k]; dup {
			t.Errorf("duplicate default %q shared by %s and %s", spec.Default, prev, spec.ID)
		}
		seen[k] = spec.ID
	}
}

func TestIsReservedShortcut(t *testing.T) {
	for _, tc := range []struct {
		accel string
		want  bool
	}{
		{"CmdOrCtrl+C", true},
		{"CmdOrCtrl+V", true},
		{"CmdOrCtrl+X", true},
		{"CmdOrCtrl+Z", true},
		{"Shift+CmdOrCtrl+Z", true},
		{"Alt+Shift+CmdOrCtrl+V", true},
		{"CmdOrCtrl+A", true},
		{"CmdOrCtrl+Q", true},
		{"CmdOrCtrl+W", true},
		{"CmdOrCtrl+H", true},
		{"Alt+CmdOrCtrl+H", true},
		{"CmdOrCtrl+M", true},
		{"Shift+CmdOrCtrl+L", false},
		{"Alt+CmdOrCtrl+G", false},
	} {
		k, err := ui.ParseKeyShortcut(tc.accel)
		if err != nil {
			t.Fatalf("ParseKeyShortcut(%q): %v", tc.accel, err)
		}
		name, ok := IsReservedShortcut(k)
		if ok != tc.want || (tc.want && name == "") {
			t.Errorf("IsReservedShortcut(%q) = (%q, %t), want %t", tc.accel, name, ok, tc.want)
		}
	}
}

func TestResolveShortcutsOverridesSwapsAndConflicts(t *testing.T) {
	// Valid swap succeeds cleanly with zero warnings.
	swapped := ResolveShortcuts(map[string]string{
		CmdLocalChanges: "CmdOrCtrl+2",
		CmdAllCommits:   "CmdOrCtrl+1",
	})
	if len(swapped.Warnings) != 0 {
		t.Fatalf("swap produced warnings: %v", swapped.Warnings)
	}
	if swapped.Accelerator(CmdLocalChanges) != "CmdOrCtrl+2" || swapped.Accelerator(CmdAllCommits) != "CmdOrCtrl+1" {
		t.Fatalf("swap resolved to %q and %q", swapped.Accelerator(CmdLocalChanges), swapped.Accelerator(CmdAllCommits))
	}
	if !swapped.IsOverridden(CmdLocalChanges) || !swapped.HasOverrides() {
		t.Fatal("swapped shortcuts should be marked overridden")
	}

	// Explicit unbind, binding an unbound default, and TooltipWithShortcut.
	custom := ResolveShortcuts(map[string]string{
		CmdPull:           "",
		CmdToggleFileTree: "F5",
	})
	if len(custom.Warnings) != 0 {
		t.Fatalf("custom overrides produced warnings: %v", custom.Warnings)
	}
	if custom.Accelerator(CmdPull) != "" || !custom.IsOverridden(CmdPull) {
		t.Fatalf("explicit unbind failed: accel=%q overridden=%t", custom.Accelerator(CmdPull), custom.IsOverridden(CmdPull))
	}
	if got := custom.TooltipWithShortcut("Pull", CmdPull); got != "Pull" {
		t.Errorf("TooltipWithShortcut(unbound) = %q, want %q", got, "Pull")
	}
	if got := custom.TooltipWithShortcut("Toggle Tree", CmdToggleFileTree); got != "Toggle Tree (F5)" {
		t.Errorf("TooltipWithShortcut(F5) = %q, want %q", got, "Toggle Tree (F5)")
	}
	if custom.Signature() == ResolveShortcuts(nil).Signature() {
		t.Error("Signature did not change after overrides")
	}

	// Tolerant load: unknown ID, invalid syntax, non-recordable key, reserved key — while keeping valid overrides.
	tolerant := ResolveShortcuts(map[string]string{
		"nonexistent_cmd": "CmdOrCtrl+9",
		CmdFetch:          "Bogus+Key",
		CmdPull:           "Shift+A",
		CmdPush:           "CmdOrCtrl+C",
		CmdCreateTag:      "Alt+CmdOrCtrl+9",
	})
	if len(tolerant.Warnings) != 4 {
		t.Fatalf("expected 4 warnings, got %d: %v", len(tolerant.Warnings), tolerant.Warnings)
	}
	if tolerant.Accelerator(CmdFetch) != "Shift+CmdOrCtrl+F" ||
		tolerant.Accelerator(CmdPull) != "Shift+CmdOrCtrl+L" ||
		tolerant.Accelerator(CmdPush) != "Shift+CmdOrCtrl+P" {
		t.Fatalf("invalid overrides did not fall back to defaults")
	}
	if tolerant.Accelerator(CmdCreateTag) != "Alt+CmdOrCtrl+9" {
		t.Fatalf("valid override broken by bad entries: got %q", tolerant.Accelerator(CmdCreateTag))
	}

	// Conflict where colliding override's own default is already taken by another valid override -> unbind!
	conflict := ResolveShortcuts(map[string]string{
		CmdFetch: "CmdOrCtrl+1",        // collides with default local_changes
		CmdPull:  "Shift+CmdOrCtrl+F",  // validly claims fetch's default
	})
	if len(conflict.Warnings) != 1 {
		t.Fatalf("expected 1 warning, got %v", conflict.Warnings)
	}
	if conflict.Accelerator(CmdLocalChanges) != "CmdOrCtrl+1" {
		t.Errorf("local_changes = %q, want CmdOrCtrl+1", conflict.Accelerator(CmdLocalChanges))
	}
	if conflict.Accelerator(CmdPull) != "Shift+CmdOrCtrl+F" {
		t.Errorf("pull = %q, want Shift+CmdOrCtrl+F", conflict.Accelerator(CmdPull))
	}
	if conflict.Accelerator(CmdFetch) != "" {
		t.Errorf("fetch = %q, want unbound because default was taken by pull", conflict.Accelerator(CmdFetch))
	}

	// Collision on an unbound-by-default command reports "reverted to default (unbound)".
	unboundConflict := ResolveShortcuts(map[string]string{
		CmdToggleWorkspaceTree: "CmdOrCtrl+1",
	})
	if len(unboundConflict.Warnings) != 1 || !strings.Contains(unboundConflict.Warnings[0], "reverted to default (unbound)") {
		t.Fatalf("unbound-default collision warning = %v, want 'reverted to default (unbound)'", unboundConflict.Warnings)
	}
	if unboundConflict.Accelerator(CmdToggleWorkspaceTree) != "" {
		t.Errorf("toggle_workspace_tree = %q, want unbound", unboundConflict.Accelerator(CmdToggleWorkspaceTree))
	}

	// OwnerOf excludes self and finds other owners.
	k1 := conflict.Binding(CmdLocalChanges)
	if owner, ok := conflict.OwnerOf(k1, CmdLocalChanges); ok || owner != "" {
		t.Errorf("OwnerOf excluding self = (%q, %t), want empty", owner, ok)
	}
	if owner, ok := conflict.OwnerOf(k1, CmdFetch); !ok || owner != "Local Changes" {
		t.Errorf("OwnerOf = (%q, %t), want Local Changes", owner, ok)
	}
}

func TestIncreaseFontShiftEqualAlias(t *testing.T) {
	hasShiftEqual := func(overrides map[string]string) bool {
		cfg := config.Default()
		cfg.Shortcuts = overrides
		vm := &ViewModel{Config: cfg}
		cmds := WorkspaceCommands(NewSplitState(), func() *ViewModel { return vm }, Actions{})
		return slices.ContainsFunc(cmds, func(c WorkspaceCommand) bool {
			return c.ID == CmdIncreaseFont && c.Menu == "" && c.mods == (ui.Cmd|ui.Shift) && c.key == ui.KeyEqual
		})
	}
	if !hasShiftEqual(nil) {
		t.Fatal("default keymap should include Shift+Cmd+= implicit alias")
	}
	if hasShiftEqual(map[string]string{CmdIncreaseFont: "Alt+CmdOrCtrl+="}) {
		t.Fatal("rebound increase_font should suppress Shift+Cmd+= implicit alias")
	}
	if hasShiftEqual(map[string]string{CmdGlobalToggleWindow: "Shift+CmdOrCtrl+="}) {
		t.Fatal("global hotkey claiming Shift+Cmd+= should suppress implicit alias")
	}
	if msg := ResolveShortcuts(map[string]string{"bad": "CmdOrCtrl+9"}).Warnings; len(msg) == 0 || !strings.Contains(msg[0], "bad") {
		t.Fatalf("unexpected warning: %v", msg)
	}
}

func TestResolveShortcutsCacheIsolatesCallerMutations(t *testing.T) {
	overrides := map[string]string{CmdToggleFileTree: "F5"}
	first := ResolveShortcuts(overrides)
	if first.Accelerator(CmdToggleFileTree) != "F5" {
		t.Fatalf("first accel = %q, want F5", first.Accelerator(CmdToggleFileTree))
	}
	overrides[CmdToggleFileTree] = "F6"
	second := ResolveShortcuts(overrides)
	if second.Accelerator(CmdToggleFileTree) != "F6" {
		t.Fatalf("cache missed mutated caller map: got %q, want F6", second.Accelerator(CmdToggleFileTree))
	}
}

func TestResolveShortcutsForRevisionFastPath(t *testing.T) {
	cfgA := config.Default()
	cfgA.Shortcuts = map[string]string{CmdToggleFileTree: "F5", CmdPull: ""}
	vmA := &ViewModel{Config: cfgA, ShortcutsRevision: 1}

	first := ResolveShortcutsFor(vmA)
	second := ResolveShortcutsFor(vmA)
	if first.Accelerator(CmdToggleFileTree) != "F5" || second.Signature() != first.Signature() {
		t.Fatalf("revision fast-path mismatch: %q vs %q", first.Accelerator(CmdToggleFileTree), second.Accelerator(CmdToggleFileTree))
	}

	// Distinct Config pointers with the same ShortcutsRevision must not collide.
	cfgB := config.Default()
	cfgB.Shortcuts = map[string]string{CmdToggleFileTree: "F6"}
	vmB := &ViewModel{Config: cfgB, ShortcutsRevision: 1}
	if got := ResolveShortcutsFor(vmB).Accelerator(CmdToggleFileTree); got != "F6" {
		t.Fatalf("same revision with different Config collided: got %q, want F6", got)
	}

	// Bumping ShortcutsRevision with updated Config resolves fresh overrides.
	cfgA2 := cfgA.Clone()
	cfgA2.Shortcuts = map[string]string{CmdToggleFileTree: "F7"}
	vmA2 := &ViewModel{Config: &cfgA2, ShortcutsRevision: 2}
	if got := ResolveShortcutsFor(vmA2).Accelerator(CmdToggleFileTree); got != "F7" {
		t.Fatalf("bumped revision did not refresh cache: got %q, want F7", got)
	}

	// Zero ShortcutsRevision still checks map contents via ResolveShortcuts.
	vmZero := &ViewModel{Config: cfgA}
	if got := ResolveShortcutsFor(vmZero).Accelerator(CmdToggleFileTree); got != "F5" {
		t.Fatalf("zero revision fallback got %q, want F5", got)
	}
}
