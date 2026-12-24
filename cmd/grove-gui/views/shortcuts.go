package views

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/internal/config"
	"grove/internal/core/workspace"
	"grove/internal/updater"
)

const (
	focusWorkspace = "workspace"
	focusRefs      = "refs"
	focusCommits   = "commits"
	focusCommit    = "commit"
)

// Stable Command IDs persisted under [shortcuts] in config.toml.
const (
	CmdLocalChanges        = "local_changes"
	CmdAllCommits          = "all_commits"
	CmdShowHead            = "show_head"
	CmdCommandPalette      = "command_palette"
	CmdSearchRepos         = "search_repos"
	CmdFilterBranches      = "filter_branches"
	CmdSearchCommits       = "search_commits"
	CmdToggleSideBySide    = "toggle_side_by_side"
	CmdToggleFileTree      = "toggle_file_tree"
	CmdToggleWorkspaceTree = "toggle_workspace_tree"
	CmdToggleRepoNav       = "toggle_repo_nav"
	CmdIncreaseFont        = "increase_font"
	CmdDecreaseFont        = "decrease_font"
	CmdResetFont           = "reset_font"

	CmdRefreshRepo  = "refresh_repo"
	CmdRefreshAll   = "refresh_all"
	CmdFetch        = "fetch"
	CmdFetchAll     = "fetch_all"
	CmdPull         = "pull"
	CmdPullAll      = "pull_all"
	CmdPush         = "push"
	CmdStashChanges = "stash_changes"

	CmdFocusCommit     = "focus_commit"
	CmdStageToggleFile = "stage_toggle_file"
	CmdStageAll        = "stage_all"
	CmdUnstageAll      = "unstage_all"
	CmdDiscardFile     = "discard_file"
	CmdCommit          = "commit"
	CmdCommitAndPush   = "commit_and_push"

	CmdNewBranch        = "new_branch"
	CmdCreateTag        = "create_tag"
	CmdPushAllTags      = "push_all_tags"
	CmdNewWorktree      = "new_worktree"
	CmdCreateMR         = "create_mr"
	CmdGitLFS           = "git_lfs"
	CmdHealthInspection = "health_inspection"

	CmdOpenEditor   = "open_editor"
	CmdOpenGitGUI   = "open_git_gui"
	CmdOpenTerminal = "open_terminal"
	CmdRevealFinder = "reveal_finder"

	CmdSettings           = "settings"
	CmdCheckForUpdates    = "check_for_updates"
	CmdKeyboardShortcuts  = "keyboard_shortcuts"
	CmdGlobalToggleWindow = "global_toggle_window"
)

// ShortcutSpec describes one customizable Command or the Global Hotkey.
type ShortcutSpec struct {
	ID      string
	Section string
	Menu    string
	Label   string
	Default string
	Global  bool
}

var shortcutDefs = []ShortcutSpec{
	// Navigation & View
	{ID: CmdLocalChanges, Section: "Navigation & View", Menu: "View", Label: "Local Changes", Default: "CmdOrCtrl+1"},
	{ID: CmdAllCommits, Section: "Navigation & View", Menu: "View", Label: "All Commits", Default: "CmdOrCtrl+2"},
	{ID: CmdShowHead, Section: "Navigation & View", Menu: "View", Label: "Show HEAD", Default: "CmdOrCtrl+0"},
	{ID: CmdCommandPalette, Section: "Navigation & View", Menu: "View", Label: "Command Palette…", Default: "CmdOrCtrl+K"},
	{ID: CmdSearchRepos, Section: "Navigation & View", Menu: "View", Label: "Search Repositories", Default: "CmdOrCtrl+P"},
	{ID: CmdFilterBranches, Section: "Navigation & View", Menu: "View", Label: "Filter Branches", Default: "CmdOrCtrl+B"},
	{ID: CmdSearchCommits, Section: "Navigation & View", Menu: "View", Label: "Search Commits / SHA", Default: "CmdOrCtrl+F"},
	{ID: CmdToggleSideBySide, Section: "Navigation & View", Menu: "View", Label: "Toggle Side-by-Side Diff", Default: "CmdOrCtrl+D"},
	{ID: CmdToggleFileTree, Section: "Navigation & View", Menu: "View", Label: "Toggle File Tree / Flat", Default: ""},
	{ID: CmdToggleWorkspaceTree, Section: "Navigation & View", Menu: "View", Label: "Toggle Workspace Tree", Default: ""},
	{ID: CmdToggleRepoNav, Section: "Navigation & View", Menu: "View", Label: "Toggle Repo Navigator", Default: ""},
	{ID: CmdIncreaseFont, Section: "Navigation & View", Menu: "View", Label: "Increase Font Size", Default: "CmdOrCtrl+="},
	{ID: CmdDecreaseFont, Section: "Navigation & View", Menu: "View", Label: "Decrease Font Size", Default: "CmdOrCtrl+-"},
	{ID: CmdResetFont, Section: "Navigation & View", Menu: "View", Label: "Reset Font Size", Default: "Alt+CmdOrCtrl+0"},

	// Git Sync & Refresh
	{ID: CmdRefreshRepo, Section: "Git Sync & Refresh", Menu: "File", Label: "Refresh Repository", Default: "CmdOrCtrl+R"},
	{ID: CmdRefreshAll, Section: "Git Sync & Refresh", Menu: "File", Label: "Refresh All Repositories", Default: "Shift+CmdOrCtrl+R"},
	{ID: CmdFetch, Section: "Git Sync & Refresh", Menu: "Repository", Label: "Fetch", Default: "Shift+CmdOrCtrl+F"},
	{ID: CmdFetchAll, Section: "Git Sync & Refresh", Menu: "Repository", Label: "Fetch All Repositories", Default: "Alt+Shift+CmdOrCtrl+F"},
	{ID: CmdPull, Section: "Git Sync & Refresh", Menu: "Repository", Label: "Pull", Default: "Shift+CmdOrCtrl+L"},
	{ID: CmdPullAll, Section: "Git Sync & Refresh", Menu: "Repository", Label: "Pull All Repositories (FF)", Default: "Alt+Shift+CmdOrCtrl+L"},
	{ID: CmdPush, Section: "Git Sync & Refresh", Menu: "Repository", Label: "Push", Default: "Shift+CmdOrCtrl+P"},
	{ID: CmdStashChanges, Section: "Git Sync & Refresh", Menu: "Repository", Label: "Stash Changes…", Default: "Shift+CmdOrCtrl+H"},

	// Changes & Committing
	{ID: CmdFocusCommit, Section: "Changes & Committing", Menu: "Repository", Label: "Commit Message", Default: "Shift+CmdOrCtrl+C"},
	{ID: CmdStageToggleFile, Section: "Changes & Committing", Menu: "Repository", Label: "Stage / Unstage Selected File", Default: "CmdOrCtrl+S"},
	{ID: CmdStageAll, Section: "Changes & Committing", Menu: "Repository", Label: "Stage All", Default: "Alt+Shift+CmdOrCtrl+S"},
	{ID: CmdUnstageAll, Section: "Changes & Committing", Menu: "Repository", Label: "Unstage All", Default: "Shift+CmdOrCtrl+U"},
	{ID: CmdDiscardFile, Section: "Changes & Committing", Menu: "Repository", Label: "Discard Selected File", Default: "Shift+CmdOrCtrl+D"},
	{ID: CmdCommit, Section: "Changes & Committing", Menu: "Repository", Label: "Commit", Default: "CmdOrCtrl+Enter"},
	{ID: CmdCommitAndPush, Section: "Changes & Committing", Menu: "Repository", Label: "Commit & Push", Default: "Shift+CmdOrCtrl+Enter"},

	// Branch, Tag & Repository Tools
	{ID: CmdNewBranch, Section: "Branch, Tag & Repository Tools", Menu: "Branch", Label: "New Branch…", Default: "Shift+CmdOrCtrl+B"},
	{ID: CmdCreateTag, Section: "Branch, Tag & Repository Tools", Menu: "Branch", Label: "Create Tag…", Default: "Shift+CmdOrCtrl+G"},
	{ID: CmdPushAllTags, Section: "Branch, Tag & Repository Tools", Menu: "Branch", Label: "Push All Tags", Default: ""},
	{ID: CmdNewWorktree, Section: "Branch, Tag & Repository Tools", Menu: "File", Label: "New Worktree…", Default: ""},
	{ID: CmdCreateMR, Section: "Branch, Tag & Repository Tools", Menu: "Repository", Label: "Create MR / PR", Default: "Shift+CmdOrCtrl+M"},
	{ID: CmdGitLFS, Section: "Branch, Tag & Repository Tools", Menu: "Repository", Label: "Git LFS…", Default: ""},
	{ID: CmdHealthInspection, Section: "Branch, Tag & Repository Tools", Menu: "Repository", Label: "Health Inspection…", Default: "Shift+CmdOrCtrl+E"},

	// External Tools
	{ID: CmdOpenEditor, Section: "External Tools", Menu: "File", Label: "Open in Editor", Default: "Shift+CmdOrCtrl+O"},
	{ID: CmdOpenGitGUI, Section: "External Tools", Menu: "File", Label: "Open in External Git GUI", Default: ""},
	{ID: CmdOpenTerminal, Section: "External Tools", Menu: "File", Label: "Open in Terminal", Default: "Ctrl+CmdOrCtrl+T"},
	{ID: CmdRevealFinder, Section: "External Tools", Menu: "File", Label: "Reveal in " + workspace.FileManagerName(), Default: "Ctrl+CmdOrCtrl+O"},

	// App, Help & Global
	{ID: CmdSettings, Section: "App & Help", Menu: "App", Label: "Settings…", Default: "CmdOrCtrl+,"},
	{ID: CmdCheckForUpdates, Section: "App & Help", Menu: "App", Label: "Check for Updates…", Default: ""},
	{ID: CmdKeyboardShortcuts, Section: "App & Help", Menu: "Help", Label: "Keyboard Shortcuts", Default: "CmdOrCtrl+/"},
	{ID: CmdGlobalToggleWindow, Section: "Global", Label: "Show / Hide Grove", Default: "Alt+CmdOrCtrl+G", Global: true},
}

var shortcutDefByID = func() map[string]ShortcutSpec {
	m := make(map[string]ShortcutSpec, len(shortcutDefs))
	for _, spec := range shortcutDefs {
		m[spec.ID] = spec
	}
	return m
}()

var defaultBindings = func() map[string]ui.KeyShortcut {
	m := make(map[string]ui.KeyShortcut, len(shortcutDefs))
	for _, spec := range shortcutDefs {
		if spec.Default == "" {
			continue
		}
		k, err := ui.ParseKeyShortcut(spec.Default)
		if err != nil {
			panic("invalid default shortcut for " + spec.ID + ": " + err.Error())
		}
		m[spec.ID] = k
	}
	return m
}()

var reservedShortcuts = map[ui.KeyShortcut]string{
	{Mods: ui.Cmd, Key: ui.KeyC}:                     "Copy",
	{Mods: ui.Cmd, Key: ui.KeyV}:                     "Paste",
	{Mods: ui.Cmd, Key: ui.KeyX}:                     "Cut",
	{Mods: ui.Cmd, Key: ui.KeyZ}:                     "Undo",
	{Mods: ui.Cmd | ui.Shift, Key: ui.KeyZ}:          "Redo",
	{Mods: ui.Cmd | ui.Alt | ui.Shift, Key: ui.KeyV}: "Paste and Match Style",
	{Mods: ui.Cmd, Key: ui.KeyA}:                     "Select All",
	{Mods: ui.Cmd, Key: ui.KeyQ}:                     "Quit",
	{Mods: ui.Cmd, Key: ui.KeyW}:                     "Close Window",
	{Mods: ui.Cmd, Key: ui.KeyH}:                     "Hide Grove",
	{Mods: ui.Cmd | ui.Alt, Key: ui.KeyH}:            "Hide Others",
	{Mods: ui.Cmd, Key: ui.KeyM}:                     "Minimize",
}

// ShortcutDefs returns the canonical list of customizable commands in display order.
func ShortcutDefs() []ShortcutSpec {
	return slices.Clone(shortcutDefs)
}

// ShortcutDef looks up a command specification by stable Command ID.
func ShortcutDef(id string) (ShortcutSpec, bool) {
	spec, ok := shortcutDefByID[id]
	return spec, ok
}

// PortableAccelerator formats k in portable CmdOrCtrl+... syntax matching ui.ParseKeyShortcut.
func PortableAccelerator(k ui.KeyShortcut) string {
	if k.IsZero() {
		return ""
	}
	name := ui.KeyShortcut{Key: k.Key}.Accelerator()
	if name == "" {
		return ""
	}
	if len(name) == 1 {
		name = strings.ToUpper(name)
	}
	mods := k.Mods & (ui.Super | ui.Ctrl | ui.Alt | ui.Shift)
	var parts []string
	if ui.Super != ui.Cmd && mods&ui.Super != 0 {
		parts = append(parts, "Super")
	}
	if ui.Ctrl != ui.Cmd && mods&ui.Ctrl != 0 {
		parts = append(parts, "Ctrl")
	}
	if mods&ui.Alt != 0 {
		parts = append(parts, "Alt")
	}
	if mods&ui.Shift != 0 {
		parts = append(parts, "Shift")
	}
	if mods&ui.Cmd != 0 {
		parts = append(parts, "CmdOrCtrl")
	}
	parts = append(parts, name)
	return strings.Join(parts, "+")
}

func isRecordableShortcut(k ui.KeyShortcut) bool {
	if k.IsZero() || (ui.KeyShortcut{Key: k.Key}).Accelerator() == "" {
		return false
	}
	return (k.Key >= ui.KeyF1 && k.Key <= ui.KeyF12) || k.Mods&(ui.Super|ui.Ctrl|ui.Alt) != 0
}

// CanonicalShortcut validates and formats a portable accelerator ("" is a valid explicit unbind).
func CanonicalShortcut(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	k, err := ui.ParseKeyShortcut(raw)
	if err != nil || !isRecordableShortcut(k) {
		return "", false
	}
	if _, reserved := IsReservedShortcut(k); reserved {
		return "", false
	}
	return PortableAccelerator(k), true
}

// IsReservedShortcut reports whether k is reserved by a fixed system/edit/window menu item.
func IsReservedShortcut(k ui.KeyShortcut) (string, bool) {
	k.Mods &= ui.Super | ui.Ctrl | ui.Alt | ui.Shift
	name, ok := reservedShortcuts[k]
	return name, ok
}

// ResolvedShortcuts holds the effective, conflict-free shortcut table after applying overrides.
type ResolvedShortcuts struct {
	bindings     map[string]ui.KeyShortcut
	accelerators map[string]string
	overridden   map[string]bool
	signature    string
	Warnings     []string
}

type shortcutsRevCache struct {
	rev      uint64
	cfg      *config.Config
	resolved ResolvedShortcuts
}

var (
	defaultResolvedShortcuts = resolveShortcutsUncached(nil)
	shortcutsRevFastCache    atomic.Pointer[shortcutsRevCache]
	shortcutsCacheMu         sync.RWMutex
	shortcutsCacheOverrides  map[string]string
	shortcutsCacheResolved   ResolvedShortcuts
)

// ResolveShortcutsFor resolves the active shortcuts from a ViewModel snapshot.
func ResolveShortcutsFor(vm *ViewModel) ResolvedShortcuts {
	if vm == nil || vm.Config == nil || len(vm.Config.Shortcuts) == 0 {
		return defaultResolvedShortcuts
	}
	if rev := vm.ShortcutsRevision; rev != 0 {
		if hit := shortcutsRevFastCache.Load(); hit != nil && hit.rev == rev && hit.cfg == vm.Config {
			return hit.resolved
		}
		res := ResolveShortcuts(vm.Config.Shortcuts)
		shortcutsRevFastCache.Store(&shortcutsRevCache{rev: rev, cfg: vm.Config, resolved: res})
		return res
	}
	return ResolveShortcuts(vm.Config.Shortcuts)
}

// ResolveShortcuts tolerantly merges user overrides over the Fork-aligned defaults.
// Two-pass resolution allows swaps (e.g. A<->B) while reverting colliding overrides.
func ResolveShortcuts(overrides map[string]string) ResolvedShortcuts {
	if len(overrides) == 0 {
		return defaultResolvedShortcuts
	}
	shortcutsCacheMu.RLock()
	if maps.Equal(shortcutsCacheOverrides, overrides) {
		res := shortcutsCacheResolved
		shortcutsCacheMu.RUnlock()
		return res
	}
	shortcutsCacheMu.RUnlock()

	res := resolveShortcutsUncached(overrides)
	cloned := maps.Clone(overrides)
	shortcutsCacheMu.Lock()
	shortcutsCacheOverrides = cloned
	shortcutsCacheResolved = res
	shortcutsCacheMu.Unlock()
	return res
}

func resolveShortcutsUncached(overrides map[string]string) ResolvedShortcuts {
	effective := make(map[string]ui.KeyShortcut, len(shortcutDefs))
	fromOverride := make(map[string]bool, len(shortcutDefs))
	var warnings []string

	if len(overrides) > 0 {
		var unknown []string
		for id := range overrides {
			if _, ok := shortcutDefByID[id]; !ok {
				unknown = append(unknown, id)
			}
		}
		slices.Sort(unknown)
		for _, id := range unknown {
			warnings = append(warnings, fmt.Sprintf("Unknown shortcut command %q ignored.", id))
		}
	}

	// Pass 1: validate individual overrides and build tentative effective bindings.
	for _, spec := range shortcutDefs {
		def := defaultBindings[spec.ID]
		effective[spec.ID] = def
		raw, ok := overrides[spec.ID]
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			effective[spec.ID] = ui.KeyShortcut{}
			fromOverride[spec.ID] = !def.IsZero()
			continue
		}
		k, err := ui.ParseKeyShortcut(trimmed)
		if err != nil || !isRecordableShortcut(k) {
			warnings = append(warnings, fmt.Sprintf("%s: invalid shortcut %q, using default.", spec.Label, raw))
			continue
		}
		if reserved, isReserved := IsReservedShortcut(k); isReserved {
			warnings = append(warnings, fmt.Sprintf("%s: %q is reserved by %s, using default.", spec.Label, raw, reserved))
			continue
		}
		effective[spec.ID] = k
		fromOverride[spec.ID] = k != def
	}

	// Pass 2: detect duplicate bindings after applying all overrides so swaps succeed.
	owners := make(map[ui.KeyShortcut][]string, len(shortcutDefs))
	for _, spec := range shortcutDefs {
		if k := effective[spec.ID]; !k.IsZero() {
			owners[k] = append(owners[k], spec.ID)
		}
	}
	var reverted []string
	for _, spec := range shortcutDefs {
		k := effective[spec.ID]
		if k.IsZero() || len(owners[k]) <= 1 || !fromOverride[spec.ID] {
			continue
		}
		reverted = append(reverted, spec.ID)
		effective[spec.ID] = ui.KeyShortcut{}
	}
	if len(reverted) > 0 {
		occupied := make(map[ui.KeyShortcut]string, len(shortcutDefs))
		for _, spec := range shortcutDefs {
			if k := effective[spec.ID]; !k.IsZero() {
				occupied[k] = spec.ID
			}
		}
		for _, id := range reverted {
			spec := shortcutDefByID[id]
			def := defaultBindings[id]
			if !def.IsZero() && occupied[def] == "" {
				effective[id] = def
				occupied[def] = id
				warnings = append(warnings, fmt.Sprintf("%s: duplicate shortcut %q reverted to default.", spec.Label, overrides[id]))
			} else if def.IsZero() {
				effective[id] = ui.KeyShortcut{}
				warnings = append(warnings, fmt.Sprintf("%s: duplicate shortcut %q reverted to default (unbound).", spec.Label, overrides[id]))
			} else {
				effective[id] = ui.KeyShortcut{}
				warnings = append(warnings, fmt.Sprintf("%s: duplicate shortcut %q unbound because default is already in use.", spec.Label, overrides[id]))
			}
		}
	}

	accelerators := make(map[string]string, len(shortcutDefs))
	overridden := make(map[string]bool)
	var sig strings.Builder
	for i, spec := range shortcutDefs {
		k := effective[spec.ID]
		acc := PortableAccelerator(k)
		accelerators[spec.ID] = acc
		if k != defaultBindings[spec.ID] {
			overridden[spec.ID] = true
		}
		if i > 0 {
			sig.WriteByte(';')
		}
		sig.WriteString(spec.ID)
		sig.WriteByte('=')
		sig.WriteString(acc)
	}
	return ResolvedShortcuts{
		bindings:     effective,
		accelerators: accelerators,
		overridden:   overridden,
		signature:    sig.String(),
		Warnings:     warnings,
	}
}

func (r ResolvedShortcuts) Binding(id string) ui.KeyShortcut { return r.bindings[id] }
func (r ResolvedShortcuts) Accelerator(id string) string     { return r.accelerators[id] }
func (r ResolvedShortcuts) Display(id string) string         { return r.bindings[id].String() }
func (r ResolvedShortcuts) IsOverridden(id string) bool      { return r.overridden[id] }
func (r ResolvedShortcuts) HasOverrides() bool               { return len(r.overridden) > 0 }
func (r ResolvedShortcuts) Signature() string                { return r.signature }

// OwnerOf reports which command (other than excludeID) currently holds k.
func (r ResolvedShortcuts) OwnerOf(k ui.KeyShortcut, excludeID string) (string, bool) {
	if k.IsZero() {
		return "", false
	}
	k.Mods &= ui.Super | ui.Ctrl | ui.Alt | ui.Shift
	for _, spec := range shortcutDefs {
		if spec.ID != excludeID && r.bindings[spec.ID] == k {
			return spec.Label, true
		}
	}
	return "", false
}

// TooltipWithShortcut appends " (<display>)" when id has an active shortcut.
func (r ResolvedShortcuts) TooltipWithShortcut(base, id string) string {
	if d := r.Display(id); d != "" {
		return base + " (" + d + ")"
	}
	return base
}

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

func (s *SplitState) focusCommitSubject() {
	target := searchFocus{focusCommit, s.visibleColumns()}
	if s.focusTarget.Peek() == target {
		s.focusTarget.Set(searchFocus{})
		ui.Flush()
	}
	s.focusTarget.Set(target)
}

func (s *SplitState) focusTakesText() bool {
	return s != nil && s.ctx != nil && s.ctx.FocusTakesText()
}

type WorkspaceCommand struct {
	ID, Menu, Label string
	accel           string
	mods            ui.Modifiers
	key             ui.Key
	Run             func()
}

func (c WorkspaceCommand) Accelerator() string { return c.accel }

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
	return workspaceCommands(splits, read, act, nil)
}

func workspaceCommands(splits *SplitState, read func() *ViewModel, act Actions, ctx *ui.Context) []WorkspaceCommand {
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
	focusTakesText := func() bool {
		if ctx != nil {
			return ctx.FocusTakesText()
		}
		return splits.focusTakesText()
	}
	initial := ui.Untrack(read)
	externalLabels := initial.ExternalMenuLabels()
	resolved := ResolveShortcutsFor(initial)

	cmd := func(id string, run func(), labelOverride ...string) WorkspaceCommand {
		spec := shortcutDefByID[id]
		label := spec.Label
		if len(labelOverride) > 0 && labelOverride[0] != "" {
			label = labelOverride[0]
		}
		k := resolved.Binding(id)
		return WorkspaceCommand{
			ID:    id,
			Menu:  spec.Menu,
			Label: label,
			accel: resolved.Accelerator(id),
			mods:  k.Mods,
			key:   k.Key,
			Run:   run,
		}
	}

	commands := []WorkspaceCommand{
		cmd(CmdSettings, func() { splits.toggleSettings(SettingsHosts, act) }),
		cmd(CmdCheckForUpdates, func() {
			if vm := read(); vm != nil && vm.Update.Snapshot.Status == updater.StatusReadyToRestart {
				safeCall(act.RequestRestartToUpdate)
				return
			}
			safeCall(act.CheckForUpdates)
		}, initial.UpdateMenuLabel()),

		cmd(CmdRefreshRepo, act.RefreshSelected),
		cmd(CmdRefreshAll, act.RefreshAll),
		{Menu: "File"},
		cmd(CmdNewWorktree, act.OpenCreateWorktreeModal),
		{Menu: "File"},
		cmd(CmdOpenEditor, openExternal(workspace.ToolEditor), externalLabels[0]),
		cmd(CmdOpenGitGUI, openExternal(workspace.ToolGitGUI), externalLabels[1]),
		cmd(CmdOpenTerminal, openExternal(workspace.ToolTerminal), externalLabels[2]),
		cmd(CmdRevealFinder, openExternal(workspace.ToolFinder)),

		cmd(CmdLocalChanges, func() {
			if vm := read(); vm.MiddleTab == TabChanges && vm.SelectedStash == nil {
				if vm.SelectedWorktreePath != "" {
					splits.focusCommitSubject()
				}
				return
			}
			setTab(TabChanges)
		}),
		cmd(CmdAllCommits, func() {
			if vm := read(); vm.MiddleTab == TabHistory && vm.SelectedStash == nil {
				if vm.SelectedWorktreePath != "" && !actionsBlocked(vm) && act.JumpToRef != nil {
					act.JumpToRef("HEAD", "")
				}
				return
			}
			setTab(TabHistory)
		}),
		cmd(CmdShowHead, func() {
			if vm := read(); vm.SelectedWorktreePath != "" && !actionsBlocked(vm) && act.JumpToRef != nil {
				act.JumpToRef("HEAD", "")
			}
		}),
		{Menu: "View"},
		cmd(CmdToggleWorkspaceTree, func() { splits.Col1Visible.Set(!splits.Col1Visible.Get()) }),
		cmd(CmdToggleRepoNav, func() { splits.Col2Visible.Set(!splits.Col2Visible.Get()) }),
		{Menu: "View"},
		cmd(CmdToggleSideBySide, act.ToggleSideBySide),
		cmd(CmdToggleFileTree, act.ToggleFileTreeMode),
		{Menu: "View"},
		cmd(CmdCommandPalette, func() {
			if splits != nil && splits.commandPalette != nil {
				splits.commandPalette.Open.Set(!splits.commandPalette.Open.Peek())
			}
		}),
		cmd(CmdSearchCommits, func() {
			if vm := read(); vm.MiddleTab != TabHistory || vm.SelectedStash != nil {
				setTab(TabHistory)
			}
			splits.focusSearch(focusCommits)
		}),
		cmd(CmdSearchRepos, func() {
			splits.Col1Visible.Set(true)
			splits.focusSearch(focusWorkspace)
		}),
		cmd(CmdFilterBranches, func() {
			splits.Col2Visible.Set(true)
			splits.focusSearch(focusRefs)
		}),
		{Menu: "View"},
		cmd(CmdIncreaseFont, act.IncreaseFontSize),
		cmd(CmdDecreaseFont, act.DecreaseFontSize),
		cmd(CmdResetFont, act.ResetFontSizes),

		cmd(CmdFetch, act.FetchSelected),
		cmd(CmdPull, func() {
			if act.PullSelected != nil {
				act.PullSelected(read().defaultPullStrategy())
			}
		}),
		cmd(CmdPush, func() {
			if act.OpenActionDialog != nil {
				act.OpenActionDialog(ActionDialog{Kind: ActionPush})
			} else {
				safeCall(act.Push)
			}
		}),
		{Menu: "Repository"},
		cmd(CmdFetchAll, func() {
			if act.BatchFetch != nil {
				act.BatchFetch("")
			}
		}),
		cmd(CmdPullAll, func() {
			if act.BatchPullFF != nil {
				act.BatchPullFF("")
			}
		}),
		{Menu: "Repository"},
		cmd(CmdStashChanges, openDialog(ActionSaveStash, "")),
		cmd(CmdFocusCommit, func() {
			vm := read()
			if vm.MiddleTab != TabChanges || vm.SelectedStash != nil {
				setTab(TabChanges)
			}
			if vm.SelectedWorktreePath != "" {
				splits.focusCommitSubject()
			}
		}),
		cmd(CmdStageToggleFile, func() {
			if focusTakesText() {
				return
			}
			stageSelectedChanges(read(), act)
		}),
		cmd(CmdStageAll, func() {
			if localChangesEditable(read()) {
				safeCall(act.StageAll)
			}
		}),
		cmd(CmdUnstageAll, func() {
			if localChangesEditable(read()) {
				safeCall(act.UnstageAll)
			}
		}),
		cmd(CmdDiscardFile, func() {
			if focusTakesText() {
				return
			}
			discardSelectedChanges(read(), act)
		}),
		cmd(CmdCommit, func() {
			if read().CanCommit() {
				safeCall(act.Commit)
			}
		}),
		cmd(CmdCommitAndPush, func() {
			if read().CanCommit() {
				safeCall(act.CommitAndPush)
			}
		}),
		{Menu: "Repository"},
		cmd(CmdCreateMR, act.OpenMR),
		{Menu: "Repository"},
		cmd(CmdGitLFS, act.OpenLFSModal),
		cmd(CmdHealthInspection, act.OpenHealthModal),

		cmd(CmdNewBranch, openDialog(ActionNewBranch, "HEAD")),
		cmd(CmdCreateTag, openDialog(ActionCreateTag, "HEAD")),
		{Menu: "Branch"},
		cmd(CmdPushAllTags, act.PushAllTags),

		cmd(CmdKeyboardShortcuts, func() { splits.toggleSettings(SettingsShortcuts, act) }),
	}

	// Keep implicit Shift+Cmd+= zoom-in alias only when increase_font uses its default and nothing claims Cmd+Shift+=.
	shiftEqual := ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyEqual}
	if resolved.Binding(CmdIncreaseFont) == (ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyEqual}) {
		if _, taken := resolved.OwnerOf(shiftEqual, ""); !taken {
			commands = append(commands, WorkspaceCommand{
				ID: CmdIncreaseFont, mods: shiftEqual.Mods, key: shiftEqual.Key, Run: act.IncreaseFontSize,
			})
		}
	}

	for i, command := range commands {
		if command.Menu != "" && command.Label == "" {
			continue
		}
		id, menu, mods, key, run := command.ID, command.Menu, command.mods, command.key, command.Run
		commands[i].Run = func() {
			vm := read()
			settingsOpen := splits.settingsOpen.Get() || vm.SettingsOpen
			if splits.conflictConfirmOpen() {
				return
			}
			if splits.commandPaletteOpen() && id != CmdCommandPalette {
				return
			}
			if !workspaceModalOpen(vm) && settingsOpen && mods == ui.Cmd && key == ui.KeyS {
				safeCall(splits.saveSettings)
				return
			}
			settingsKey := id == CmdIncreaseFont || id == CmdDecreaseFont || id == CmdResetFont || id == CmdToggleSideBySide
			if !workspaceModalOpen(vm) && (!settingsOpen ||
				menu == "App" || menu == "Help" || settingsKey) {
				if id == CmdSettings && settingsOpen {
					splits.closeSettings(act)
					return
				}
				safeCall(run)
			}
		}
	}
	return commands
}

func localChangesOpen(vm *ViewModel) bool {
	return vm.MiddleTab == TabChanges && vm.SelectedStash == nil && vm.SelectedWorktreePath != "" && !actionsBlocked(vm)
}

func localChangesEditable(vm *ViewModel) bool {
	return vm.MiddleTab == TabChanges && vm.SelectedStash == nil && vm.SelectedWorktreePath != "" && !changesWriteBlocked(vm)
}

func workspaceModalOpen(vm *ViewModel) bool {
	return vm.OnboardingOpen || vm.ActionDialog != nil || (vm.RecoveryDialog != nil && vm.RecoveryDialog.Open) ||
		vm.HealthModalOpen || vm.LFSModalOpen ||
		vm.WorktreeModalOpen || len(vm.DiscardConfirmPaths) != 0 || vm.AskPassPrompt != nil ||
		(vm.AddComputer != nil && vm.AddComputer.Open && !vm.SettingsOpen) || vm.SSHConsent != nil ||
		vm.Update.ModalOpen
}

func (s *SplitState) commandPaletteOpen() bool {
	return s != nil && s.commandPalette != nil && s.commandPalette.Open.Peek()
}

func (s *SplitState) conflictConfirmOpen() bool {
	return s != nil && s.conflictConfirm != nil && s.conflictConfirm.Peek() != nil
}

// WorkspaceShortcuts installs the window bindings. Focused controls handle their own input first.
func WorkspaceShortcuts(splits *SplitState, read func() *ViewModel, act Actions) {
	WorkspaceShortcutsFor(splits, read, read, act)
}

// WorkspaceShortcutsFor separates reactive shortcut signature tracking (watch) from
// on-demand command execution state reads (read).
func WorkspaceShortcutsFor(splits *SplitState, watch, read func() *ViewModel, act Actions) {
	ctx := ui.Current()
	if splits != nil {
		splits.ctx = ctx
		ui.OnCleanup(func() {
			if splits.ctx == ctx {
				splits.ctx = nil
			}
		})
	}
	ui.DynamicOn(func() string {
		return ResolveShortcutsFor(watch()).Signature()
	}, func(string) {
		// Anchor shortcuts to a live child node so DynamicOn's staging group isn't retired out from under them.
		ui.Box().Style(s.Position(s.Absolute), s.Width(0), s.Height(0)).Children(func() {
			for _, command := range workspaceCommands(splits, read, act, ctx) {
				if command.key != ui.KeyUnknown {
					ui.Shortcut(command.mods, command.key, command.Run)
				}
			}
		})
	})
	handleDelete := func() {
		vm := read()
		if ctx.FocusTakesText() || workspaceModalOpen(vm) || splits.conflictConfirmOpen() || splits.commandPaletteOpen() || splits.settingsOpen.Get() || vm.SettingsOpen ||
			actionsBlocked(vm) || vm.SelectedWorktreePath == "" {
			return
		}
		requestSelectionDelete(vm, act)
	}
	ui.Shortcut(0, ui.KeyBackspace, handleDelete)
	ui.Shortcut(0, ui.KeyDelete, handleDelete)
	ui.Shortcut(ui.Cmd, ui.KeyC, func() {
		vm := read()
		if ctx.FocusTakesText() || workspaceModalOpen(vm) || splits.conflictConfirmOpen() || splits.commandPaletteOpen() || splits.settingsOpen.Get() || vm.SettingsOpen {
			return
		}
		if vm.SelectedStash != nil {
			if vm.SelectedFilePath != "" {
				ctx.WriteClipboard(vm.SelectedFilePath)
				if act.ShowCopied != nil {
					act.ShowCopied("relative path")
				}
			}
			return
		}
		switch vm.MiddleTab {
		case TabChanges:
			if paths, _, _ := vm.ResolveSelectedChangeFiles(); len(paths) > 0 {
				label := "relative path"
				if len(paths) > 1 {
					label = fmt.Sprintf("%d relative paths", len(paths))
				}
				ctx.WriteClipboard(strings.Join(paths, "\n"))
				if act.ShowCopied != nil {
					act.ShowCopied(label)
				}
			}
		case TabHistory:
			if vm.SelectedCommitHash != "" {
				ctx.WriteClipboard(vm.SelectedCommitHash)
				if act.ShowCommitCopied != nil {
					act.ShowCommitCopied(shortHash(vm.SelectedCommitHash, 7))
				}
			}
		}
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		vm := read()
		if vm.CompareCommitHash != "" && vm.SelectedStash == nil && !workspaceModalOpen(vm) && !splits.conflictConfirmOpen() &&
			!splits.commandPaletteOpen() && !splits.settingsOpen.Get() && !vm.SettingsOpen && !ctx.FocusTakesText() {
			safeCall(act.ClearCompare)
		}
	})
	conflictNavAllowed := func() (*ViewModel, bool) {
		vm := read()
		if ctx.FocusTakesText() || workspaceModalOpen(vm) || splits.conflictConfirmOpen() || splits.commandPaletteOpen() || splits.settingsOpen.Get() || vm.SettingsOpen {
			return vm, false
		}
		return vm, true
	}
	ui.Shortcut(ui.Alt, ui.KeyUp, func() {
		if _, ok := conflictNavAllowed(); ok && splits != nil && splits.conflictStepRegion != nil {
			splits.conflictStepRegion(-1)
		}
	})
	ui.Shortcut(ui.Alt, ui.KeyDown, func() {
		if _, ok := conflictNavAllowed(); ok && splits != nil && splits.conflictStepRegion != nil {
			splits.conflictStepRegion(1)
		}
	})
	ui.Shortcut(0, ui.KeyF7, func() {
		if vm, ok := conflictNavAllowed(); ok && vm.MiddleTab == TabChanges && vm.SelectedStash == nil {
			selectAdjacentConflictFile(vm, act, 1)
		}
	})
	ui.Shortcut(ui.Shift, ui.KeyF7, func() {
		if vm, ok := conflictNavAllowed(); ok && vm.MiddleTab == TabChanges && vm.SelectedStash == nil {
			selectAdjacentConflictFile(vm, act, -1)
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
		if vm.HasMultiChangeSelection() {
			discardSelectedChanges(vm, act)
			return
		}
		if vm.FileTreeMode && vm.SelectedFolderPath != "" {
			if !vm.SelectedFolderStaged && vm.HasFolderChanges(vm.SelectedFolderPath, false) && act.RequestDiscardFolder != nil {
				act.RequestDiscardFolder(vm.SelectedFolderPath)
			}
			return
		}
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
