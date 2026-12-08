package views

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"grove/internal/core/workspace"
)

const (
	focusWorkspace = "workspace"
	focusRefs      = "refs"
	focusCommits   = "commits"
)

// DynamicOn mounts the next column layout before removing the old one.
type searchFocus struct {
	field   string
	columns [2]bool
}

func (s *SplitState) visibleColumns() [2]bool {
	return [2]bool{s.Col1Visible.Get(), s.Col2Visible.Get()}
}

func (s *SplitState) focusSearch(field string) {
	s.focusTarget.Set(searchFocus{field, s.visibleColumns()})
}

type WorkspaceCommand struct {
	Menu, Label string
	keyName     string
	mods        ui.Modifiers
	key         ui.Key
	Run         func()
}

func (c WorkspaceCommand) Accelerator() string {
	prefix := ""
	if c.mods&ui.Alt != 0 {
		prefix = "Alt+"
	}
	if c.mods&ui.Shift != 0 {
		prefix += "Shift+"
	}
	return prefix + "CmdOrCtrl+" + c.keyName
}

// WorkspaceCommands supplies the same handlers to the native menus and the window.
func WorkspaceCommands(splits *SplitState, read func() *ViewModel, act Actions) []WorkspaceCommand {
	setTab := func(tab MiddleTab) {
		if act.SetMiddleTab != nil {
			act.SetMiddleTab(tab)
		}
	}
	openDialog := func(kind ActionKind, base string) func() {
		return func() {
			vm := read()
			if act.OpenActionDialog != nil && vm.SelectedWorktreePath != "" && !actionsBlocked(vm) &&
				(kind != ActionSaveStash || len(vm.Changes) > 0) {
				act.OpenActionDialog(ActionDialog{Kind: kind, Base: base})
			}
		}
	}
	commands := []WorkspaceCommand{
		{"App", "Settings…", ",", ui.Cmd, ui.KeyComma, func() { splits.toggleSettings(SettingsAppearance, act) }},
		{"Repository", "Fetch", "F", ui.Cmd | ui.Shift, ui.KeyF, act.FetchSelected},
		{"Repository", "Pull", "P", ui.Cmd | ui.Shift, ui.KeyP, func() {
			if act.PullSelected != nil {
				act.PullSelected(read().defaultPullStrategy())
			}
		}},
		{"Repository", "Fetch All Repositories", "F", ui.Cmd | ui.Shift | ui.Alt, ui.KeyF, func() {
			if act.BatchFetch != nil {
				act.BatchFetch("")
			}
		}},
		{"Repository", "Pull All Repositories (FF)", "P", ui.Cmd | ui.Shift | ui.Alt, ui.KeyP, func() {
			if act.BatchPullFF != nil {
				act.BatchPullFF("")
			}
		}},
		{"Repository", "Push", "P", ui.Cmd, ui.KeyP, act.Push},
		{"Repository", "Stash Changes…", "S", ui.Cmd | ui.Shift, ui.KeyS, openDialog(ActionSaveStash, "")},
		{"Repository", "New Branch…", "N", ui.Cmd, ui.KeyN, openDialog(ActionNewBranch, "HEAD")},
		{"Repository", "Create Tag…", "T", ui.Cmd, ui.KeyT, openDialog(ActionCreateTag, "HEAD")},
		{"Repository", "Refresh Repository", "R", ui.Cmd | ui.Shift, ui.KeyR, act.RefreshSelected},
		{"Repository", "Refresh All", "R", ui.Cmd, ui.KeyR, act.RefreshAll},
		{"Repository", "Health Inspection…", "E", ui.Cmd | ui.Shift, ui.KeyE, act.OpenHealthModal},
		{"Repository", "Open in Editor", "O", ui.Cmd | ui.Shift, ui.KeyO, func() {
			if act.OpenExternal != nil {
				act.OpenExternal(workspace.ToolEditor)
			}
		}},
		{"Repository", "Create MR / PR", "M", ui.Cmd | ui.Shift, ui.KeyM, act.OpenMR},
		{"View", "Local Changes", "L", ui.Cmd | ui.Shift, ui.KeyL, func() { setTab(TabChanges) }},
		{"View", "All Commits", "H", ui.Cmd | ui.Shift, ui.KeyH, func() { setTab(TabHistory) }},
		{"View", "Toggle Workspace Tree", "1", ui.Cmd, ui.Key1, func() { splits.Col1Visible.Set(!splits.Col1Visible.Get()) }},
		{"View", "Toggle Repo Navigator", "2", ui.Cmd, ui.Key2, func() { splits.Col2Visible.Set(!splits.Col2Visible.Get()) }},
		{"View", "Toggle Side-by-Side Diff", "D", ui.Cmd, ui.KeyD, act.ToggleSideBySide},
		{"View", "Search Commits / SHA", "F", ui.Cmd, ui.KeyF, func() {
			if vm := read(); vm.MiddleTab != TabHistory || vm.SelectedStash != nil {
				setTab(TabHistory)
			}
			splits.focusSearch(focusCommits)
		}},
		{"View", "Filter Branches", "B", ui.Cmd, ui.KeyB, func() {
			splits.Col2Visible.Set(true)
			splits.focusSearch(focusRefs)
		}},
		{"View", "Increase Font Size", "=", ui.Cmd, ui.KeyEqual, act.IncreaseFontSize},
		{"View", "Decrease Font Size", "-", ui.Cmd, ui.KeyMinus, act.DecreaseFontSize},
		{"View", "Reset Font Size", "0", ui.Cmd, ui.Key0, act.ResetFontSizes},
		{"", "", "", ui.Cmd | ui.Shift, ui.KeyEqual, act.IncreaseFontSize},
		{"", "", "", ui.Cmd, ui.KeyK, func() {
			splits.Col1Visible.Set(true)
			splits.focusSearch(focusWorkspace)
		}},
		{"", "", "", ui.Cmd, ui.KeyEnter, func() {
			vm := read()
			if localChangesOpen(vm) && !vm.Committing && strings.TrimSpace(vm.CommitMessage) != "" && (vm.Amend || hasStagedChanges(vm)) {
				safeCall(act.Commit)
			}
		}},
		{"", "", "", ui.Cmd | ui.Shift, ui.KeyA, func() {
			if localChangesOpen(read()) {
				safeCall(act.StageAll)
			}
		}},
		{"", "", "", ui.Cmd | ui.Shift, ui.KeyU, func() {
			if localChangesOpen(read()) {
				safeCall(act.UnstageAll)
			}
		}},
		{"Help", "Keyboard Shortcuts", "/", ui.Cmd, ui.KeySlash, func() { splits.toggleSettings(SettingsShortcuts, act) }},
	}
	for i, command := range commands {
		commands[i].Run = func() {
			vm := read()
			settingsKey := command.key == ui.KeyEqual || command.key == ui.KeyMinus || command.key == ui.Key0 || command.key == ui.KeyD
			if !workspaceModalOpen(vm) && (!(splits.settingsOpen.Get() || vm.SettingsOpen) ||
				command.Menu == "App" || command.Menu == "Help" || settingsKey) {
				if command.Menu == "App" && (splits.settingsOpen.Get() || vm.SettingsOpen) {
					splits.closeSettings(act)
					return
				}
				safeCall(command.Run)
			}
		}
	}
	return commands
}

func localChangesOpen(vm *ViewModel) bool {
	return vm.MiddleTab == TabChanges && vm.SelectedStash == nil && vm.SelectedWorktreePath != "" && !actionsBlocked(vm)
}

func workspaceModalOpen(vm *ViewModel) bool {
	return vm.ActionDialog != nil || vm.HealthModalOpen || vm.LFSModalOpen || vm.WorktreeModalOpen || vm.DiscardConfirmPath != ""
}

// WorkspaceShortcuts installs the window bindings. Focused controls handle their own input first.
func WorkspaceShortcuts(splits *SplitState, read func() *ViewModel, act Actions) {
	for _, command := range WorkspaceCommands(splits, read, act) {
		ui.Shortcut(command.mods, command.key, command.Run)
	}
	ctx := ui.Current()
	ui.Shortcut(0, ui.KeyEscape, func() {
		vm := read()
		if vm.CompareCommitHash != "" && vm.SelectedStash == nil && !workspaceModalOpen(vm) &&
			!splits.settingsOpen.Get() && !vm.SettingsOpen && !ctx.FocusTakesText() {
			safeCall(act.ClearCompare)
		}
	})
}
