package views

import (
	"cmp"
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
	if field == focusCommits {
		s.commitSearchOpen.Set(true)
	}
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
	if c.keyName == "" {
		return ""
	}
	prefix := ""
	if c.mods&ui.Alt != 0 {
		prefix = "Alt+"
	}
	if c.mods&ui.Shift != 0 {
		prefix += "Shift+"
	}
	return prefix + "CmdOrCtrl+" + c.keyName
}

func (vm *ViewModel) ExternalMenuLabels() [3]string {
	apps := vm.externalApps()
	if vm.Config == nil {
		apps.Editor, apps.GitGUI, apps.Terminal = "", "", ""
	}
	return [3]string{
		"Open in " + cmp.Or(apps.Editor, "Editor"),
		"Open in " + cmp.Or(apps.GitGUI, "External Git GUI"),
		"Open in " + cmp.Or(apps.Terminal, "Terminal"),
	}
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
	openExternal := func(tool workspace.ExternalTool) func() {
		return func() {
			if act.OpenExternal != nil {
				act.OpenExternal(tool)
			}
		}
	}
	externalLabels := ui.Untrack(read).ExternalMenuLabels()
	commands := []WorkspaceCommand{
		{"App", "Settings…", ",", ui.Cmd, ui.KeyComma, func() { splits.toggleSettings(SettingsAppearance, act) }},
		{"File", "Refresh All Repositories", "R", ui.Cmd, ui.KeyR, act.RefreshAll},
		{"File", "Refresh Repository", "R", ui.Cmd | ui.Shift, ui.KeyR, act.RefreshSelected},
		{Menu: "File"},
		{Menu: "File", Label: "New Worktree…", Run: act.OpenCreateWorktreeModal},
		{Menu: "File"},
		{"File", externalLabels[0], "O", ui.Cmd | ui.Shift, ui.KeyO, openExternal(workspace.ToolEditor)},
		{Menu: "File", Label: externalLabels[1], Run: openExternal(workspace.ToolGitGUI)},
		{Menu: "File", Label: externalLabels[2], Run: openExternal(workspace.ToolTerminal)},
		{Menu: "File", Label: "Reveal in Finder", Run: openExternal(workspace.ToolFinder)},
		{"View", "Local Changes", "L", ui.Cmd | ui.Shift, ui.KeyL, func() { setTab(TabChanges) }},
		{"View", "All Commits", "H", ui.Cmd | ui.Shift, ui.KeyH, func() { setTab(TabHistory) }},
		{Menu: "View"},
		{"View", "Toggle Workspace Tree", "1", ui.Cmd, ui.Key1, func() { splits.Col1Visible.Set(!splits.Col1Visible.Get()) }},
		{"View", "Toggle Repo Navigator", "2", ui.Cmd, ui.Key2, func() { splits.Col2Visible.Set(!splits.Col2Visible.Get()) }},
		{Menu: "View"},
		{"View", "Toggle Side-by-Side Diff", "D", ui.Cmd, ui.KeyD, act.ToggleSideBySide},
		{Menu: "View", Label: "Toggle File Tree / Flat", Run: act.ToggleFileTreeMode},
		{Menu: "View"},
		{"View", "Search Commits / SHA", "F", ui.Cmd, ui.KeyF, func() {
			if vm := read(); vm.MiddleTab != TabHistory || vm.SelectedStash != nil {
				setTab(TabHistory)
			}
			splits.focusSearch(focusCommits)
		}},
		{"View", "Search Repositories", "K", ui.Cmd, ui.KeyK, func() {
			splits.Col1Visible.Set(true)
			splits.focusSearch(focusWorkspace)
		}},
		{"View", "Filter Branches", "B", ui.Cmd, ui.KeyB, func() {
			splits.Col2Visible.Set(true)
			splits.focusSearch(focusRefs)
		}},
		{Menu: "View"},
		{"View", "Increase Font Size", "=", ui.Cmd, ui.KeyEqual, act.IncreaseFontSize},
		{"View", "Decrease Font Size", "-", ui.Cmd, ui.KeyMinus, act.DecreaseFontSize},
		{"View", "Reset Font Size", "0", ui.Cmd, ui.Key0, act.ResetFontSizes},
		{mods: ui.Cmd | ui.Shift, key: ui.KeyEqual, Run: act.IncreaseFontSize},
		{"Repository", "Fetch", "F", ui.Cmd | ui.Shift, ui.KeyF, act.FetchSelected},
		{"Repository", "Pull", "P", ui.Cmd | ui.Shift, ui.KeyP, func() {
			if act.PullSelected != nil {
				act.PullSelected(read().defaultPullStrategy())
			}
		}},
		{"Repository", "Push", "P", ui.Cmd, ui.KeyP, act.Push},
		{Menu: "Repository"},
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
		{Menu: "Repository"},
		{"Repository", "Stash Changes…", "S", ui.Cmd | ui.Shift, ui.KeyS, openDialog(ActionSaveStash, "")},
		{"Repository", "Stage All", "A", ui.Cmd | ui.Shift, ui.KeyA, func() {
			if localChangesOpen(read()) {
				safeCall(act.StageAll)
			}
		}},
		{"Repository", "Unstage All", "U", ui.Cmd | ui.Shift, ui.KeyU, func() {
			if localChangesOpen(read()) {
				safeCall(act.UnstageAll)
			}
		}},
		{"Repository", "Commit", "Enter", ui.Cmd, ui.KeyEnter, func() {
			if read().CanCommit() {
				safeCall(act.Commit)
			}
		}},
		{Menu: "Repository"},
		{"Repository", "Create MR / PR", "M", ui.Cmd | ui.Shift, ui.KeyM, act.OpenMR},
		{Menu: "Repository"},
		{Menu: "Repository", Label: "Git LFS…", Run: act.OpenLFSModal},
		{"Repository", "Health Inspection…", "E", ui.Cmd | ui.Shift, ui.KeyE, act.OpenHealthModal},
		{"Branch", "New Branch…", "N", ui.Cmd, ui.KeyN, openDialog(ActionNewBranch, "HEAD")},
		{"Branch", "Create Tag…", "T", ui.Cmd, ui.KeyT, openDialog(ActionCreateTag, "HEAD")},
		{Menu: "Branch"},
		{Menu: "Branch", Label: "Push All Tags", Run: act.PushAllTags},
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
	return vm.OnboardingOpen || vm.ActionDialog != nil || vm.HealthModalOpen || vm.LFSModalOpen || vm.WorktreeModalOpen || len(vm.DiscardConfirmPaths) != 0
}

// WorkspaceShortcuts installs the window bindings. Focused controls handle their own input first.
func WorkspaceShortcuts(splits *SplitState, read func() *ViewModel, act Actions) {
	for _, command := range WorkspaceCommands(splits, read, act) {
		if command.mods != 0 {
			ui.Shortcut(command.mods, command.key, command.Run)
		}
	}
	ctx := ui.Current()
	handleDelete := func() {
		vm := read()
		if ctx.FocusTakesText() || workspaceModalOpen(vm) || splits.settingsOpen.Get() || vm.SettingsOpen ||
			actionsBlocked(vm) || vm.SelectedWorktreePath == "" {
			return
		}
		requestSelectionDelete(vm, act)
	}
	ui.Shortcut(0, ui.KeyBackspace, handleDelete)
	ui.Shortcut(0, ui.KeyDelete, handleDelete)
	ui.Shortcut(0, ui.KeyEscape, func() {
		vm := read()
		if vm.CompareCommitHash != "" && vm.SelectedStash == nil && !workspaceModalOpen(vm) &&
			!splits.settingsOpen.Get() && !vm.SettingsOpen && !ctx.FocusTakesText() {
			safeCall(act.ClearCompare)
		}
	})
}

func requestSelectionDelete(vm *ViewModel, act Actions) {
	if vm.SelectedStash != nil {
		if act.OpenActionDialog != nil {
			act.OpenActionDialog(ActionDialog{Kind: ActionDropStash, Stash: *vm.SelectedStash})
		}
		return
	}
	switch vm.MiddleTab {
	case TabChanges:
		if vm.SelectedFilePath != "" && !vm.SelectedFileStaged {
			for _, file := range vm.Changes {
				if file.Path == vm.SelectedFilePath && !file.Staged && !vm.IsConflicted(file) {
					if act.RequestDiscard != nil {
						act.RequestDiscard(file.Path)
					}
					return
				}
			}
		}
	case TabHistory:
		if strings.HasPrefix(vm.HighlightedRef, "refs/heads/") {
			for _, branch := range vm.Branches {
				if branch.FullRef == vm.HighlightedRef && !branch.IsRemote && !branch.IsCurrent &&
					branchWorktree(*vm, branch) == "" && act.OpenActionDialog != nil {
					act.OpenActionDialog(ActionDialog{Kind: ActionDeleteBranch, Target: branch, Base: branch.FullRef})
					break
				}
			}
			return
		}
		if name, ok := strings.CutPrefix(vm.HighlightedRef, "refs/tags/"); ok {
			for _, tag := range vm.Tags {
				if tag.Name == name && act.OpenActionDialog != nil {
					act.OpenActionDialog(ActionDialog{Kind: ActionDeleteTag, Tag: tag})
					break
				}
			}
			return
		}
	}
	if vm.SelectedWorktree != nil && !vm.SelectedWorktree.IsMain && act.OpenRemoveWorktreeModal != nil {
		act.OpenRemoveWorktreeModal(*vm.SelectedWorktree)
	}
}
