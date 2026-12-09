package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"grove/internal/core/workspace"
)

type paletteAction struct{ category, label, key, scope string }

func (m *app) paletteActions() []paletteAction {
	var actions []paletteAction
	if m.active.target() != "" {
		if m.data.op.InProgress {
			actions = append(actions,
				paletteAction{"Repo", "Continue Git operation", "C", ""},
				paletteAction{"Repo", "Abort Git operation", "A", ""})
		}
		actions = append(actions, []paletteAction{
			{"Repo", "Refresh repository", "R", "refresh"},
			{"Repo", "Fetch repository", "f", "fetch"},
			{"Repo", "Choose pull strategy", "p", ""},
			{"Repo", "Push branch", "P", "push"},
			{"Repo", "Save stash", "S", "save-stash"},
			{"Tools", "Health maintenance", "H", ""},
			{"Tools", "Manage Git LFS", "L", ""},
			{"Tools", "Git Flow", "G", ""},
			{"Tools", "Open lazygit", "E", ""},
			{"Tools", "Open MR / PR in browser", "O", ""},
			{"View", "Show Local Changes", "", "changes"},
			{"View", "Show All Commits", "", "commits"},
			{"Diff", "Toggle file tree / flat list", "`", "files"},
			{"Diff", "Show file history", "h", "file-history"},
			{"Branch", "Create branch", "", "new-branch"},
			{"Branch", "Create tag", "", "new-tag"},
		}...)
		refs := m.refRows()
		if m.refIndex < len(refs) {
			ref := refs[m.refIndex]
			if ref.kind == "branch" || ref.kind == "tag" {
				actions = append(actions, []paletteAction{
					{"Branch", "Checkout selected ref", "Space", "refs"},
					{"Branch", "Jump to selected ref in graph", "Enter", "refs"},
					{"Branch", "Mark selected ref for comparison", "v", "refs"},
					{"Branch", "Delete selected ref", "d", "refs"},
				}...)
				if ref.kind == "branch" {
					actions = append(actions, []paletteAction{
						{"Branch", "Merge selected branch", "M", "refs"},
						{"Branch", "Rebase onto selected branch", "r", "refs"},
						{"Branch", "Fast-forward to selected branch", "f", "refs"},
					}...)
					if !ref.branch.IsRemote {
						actions = append(actions, paletteAction{"Branch", "Rename selected branch", "R", "refs"})
					}
				} else {
					actions = append(actions, paletteAction{"Branch", "Push selected tag", "P", "refs"})
				}
			} else if ref.kind == "stash" {
				actions = append(actions, []paletteAction{
					{"Repo", "Apply selected stash", "Space", "refs"},
					{"Repo", "Pop selected stash", "g", "refs"},
					{"Repo", "Drop selected stash", "d", "refs"},
				}...)
			}
			actions = append(actions, paletteAction{"Branch", "Push all tags", "U", "refs"})
		}
		if m.stage.mode == stageCommits && m.selectedCommit().Hash != "" {
			actions = append(actions, []paletteAction{
				{"View", "Focus commit files", "Enter", "graph"},
				{"Repo", "Checkout selected commit", "Space", "graph"},
				{"Branch", "Mark commit for comparison", "v", "graph"},
				{"View", "Toggle commit metadata", "i", "graph"},
				{"View", "Toggle history sort", "s", "graph"},
				{"Branch", "Reset branch to commit", "g", "graph"},
				{"Repo", "Cherry-pick commit", "C", "graph"},
				{"Repo", "Revert commit", "t", "graph"},
				{"Branch", "Create tag on commit", "T", "graph"},
				{"Repo", "Copy commit SHA", "y", "graph"},
			}...)
			if m.stage.b.sha != "" {
				actions = append(actions, paletteAction{"Branch", "Swap comparison sides", "X", "graph"})
			}
		}
		if _, ok := m.stage.file(); ok {
			actions = append(actions, m.diffActions()...)
		}
		switch m.stage.mode {
		case stageChanges:
			actions = append(actions, []paletteAction{
				{"Repo", "Commit changes", "c", "files"},
				{"Repo", "Amend last commit", "A", "files"},
				{"Diff", "Toggle stage / unstage all", "a", "files"},
				{"Diff", "Unstage all files", "u", "files"},
				{"Diff", "Discard all unstaged changes", "D", "files"},
				{"Diff", "Discard selected unstaged changes", "d", "files"},
				{"Diff", "Stage or unstage selected file or folder", "Space", "files"},
				{"Diff", "Stash all changes", "s", "files"},
				{"Diff", "Stash selected file", "S", "files"},
			}...)
			if m.stage.textDiff() && !m.stage.showSemantic() && len(m.stage.visibleHunks) > 0 {
				actions = append(actions, paletteAction{"Diff", "Stage or unstage hunk", "Space", "diff"})
			}
		case stageStash:
			actions = append(actions, []paletteAction{
				{"Repo", "Apply stash", "Space", "files"},
				{"Repo", "Pop stash", "g", "files"},
				{"Repo", "Drop stash", "d", "files"},
			}...)
		}
	}
	if len(m.repos) > 0 {
		actions = append(actions, []paletteAction{
			{"Repo", "Batch fetch / fast-forward pull", "B", "workspace"},
			{"Tools", "Worktree manager", "w", "worktrees"},
			{"View", "Filter dirty repositories", "d", "workspace"},
			{"View", "Filter multi-worktree repositories", "W", "workspace"},
		}...)
	}
	if m.lastErr != nil && !m.lastErr.batch {
		actions = append(actions, paletteAction{"App", "Show error details", "!", ""})
	}
	if len(m.lastBatch) > 0 {
		actions = append(actions, paletteAction{"Repo", "Show last batch sync report", "!", "batch-report"})
	}
	return append(actions, []paletteAction{
		{"Repo", "Rescan workspaces", "Ctrl+R", ""},
		{"View", "Focus Workspaces", "1", ""},
		{"View", "Focus Refs", "2", ""},
		{"View", "Focus Main Stage", "3", ""},
		{"View", "Toggle Workspaces rail", "[", ""},
		{"View", "Toggle Refs rail", "]", ""},
		{"View", "Zoom focused pane", "z", ""},
		{"View", "Cycle workspace group", "g", "workspace"},
		{"View", "Show all workspace groups", "0", "workspace"},
		{"View", "Search focused pane", "/", ""},
		{"Tools", "Open In…", "o", ""},
		{"App", "Settings", ",", ""},
		{"App", "Use system appearance", "", "system"},
		{"App", "Use light appearance", "", "light"},
		{"App", "Use dark appearance", "", "dark"},
		{"App", "Keyboard shortcuts", "?", ""},
		{"App", "Quit Grove", "q", ""},
	}...)
}

func (m *app) diffActions() []paletteAction {
	s := &m.stage
	if s.mode == stageCommits && s.metadata && s.b.sha == "" {
		return nil
	}
	var out []paletteAction
	add := func(label, key string) { out = append(out, paletteAction{"Diff", label, key, "diff"}) }
	if s.hasSemantic() {
		add("Toggle semantic key-path view", "t")
	}
	if s.hasRawTable() {
		add("Toggle table / raw diff", "t")
	}
	switch {
	case s.isLFS():
		add("Toggle raw LFS pointer", "w")
		if !s.raw {
			add("Pull selected LFS file", "Enter")
		}
	case s.showImage():
		add("Toggle image pixel diff", "v")
	case s.showTable():
		if s.tableSheet() != nil && !s.patch.Table.TooLarge && s.patch.Table.Error == "" {
			add("Toggle changed-only table rows", "d")
			add("Toggle changed-only table columns", "D")
			if tuiTableMaxHeaderRows(s.tableSheet()) > 1 {
				add("Toggle multi-row table headers", "m")
			}
			add("Choose table format", "f")
			add("Choose table key columns", "K")
		}
	case s.showSemantic():
		add("Filter semantic keys and values", "/")
		add("Copy semantic key path", "y")
	case s.textDiff():
		if s.patch.TooLarge || s.patch.Truncated {
			add("Load collapsed diff", "Enter")
			break
		}
		add("Toggle split / unified diff", "V")
		add("Toggle ignore whitespace", "w")
		if st := s.patch.Structure; st != nil && st.Mode == "structural" {
			add("Toggle hide formatting hunks", "f")
			add("Toggle ignore comment hunks", "I")
		}
		if len(s.moves()) > 0 {
			add("Inspect moved code blocks", "m")
		}
		if len(s.activeGaps()) > 0 {
			add("Expand nearest context gap", "e")
			add("Expand all context gaps", "+")
		}
		if len(s.expandedGaps) > 0 {
			add("Collapse expanded context gaps", "-")
		}
	}
	return out
}

func filterActions(actions []paletteAction, query string) []paletteAction {
	query = strings.ToLower(strings.TrimSpace(query))
	var exact, fuzzy []paletteAction
	for _, action := range actions {
		label := strings.ToLower(action.category + " " + action.label)
		if strings.Contains(label, query) || query == action.key {
			exact = append(exact, action)
		} else if fuzzyMatch(query, label) {
			fuzzy = append(fuzzy, action)
		}
	}
	slices.SortStableFunc(fuzzy, func(a, b paletteAction) int { return len(a.label) - len(b.label) })
	return append(exact, fuzzy...)
}

func (m *app) paletteKey(d *dialog, key tea.KeyMsg) tea.Cmd {
	k := key.String()
	actions := filterActions(m.paletteActions(), d.query)
	switch {
	case k == "enter":
		if d.index < len(actions) {
			return m.runPaletteAction(actions[d.index])
		}
	case k == "up" || k == "down" || k == "pgup" || k == "pgdown" || k == "home" || k == "end" ||
		d.query == "" && (k == "j" || k == "k") && !key.Paste:
		d.index, _ = listMove(k, d.index, len(actions), 8)
	default:
		d.query, d.index = editInput(d.query, key), 0
	}
	return nil
}

func (m *app) runPaletteAction(action paletteAction) tea.Cmd {
	m.dialog = nil
	k := action.key
	switch k {
	case "Space":
		k = " "
	case "Enter":
		k = "enter"
	case "Ctrl+R":
		return m.key(tea.KeyMsg{Type: tea.KeyCtrlR})
	}
	switch action.scope {
	case "workspace":
		m.jumpFocus(paneWorkspaces)
		return m.workspaceKey(k)
	case "worktrees":
		row := m.current()
		if row.repo == nil {
			row = m.active
		}
		if row.repo != nil {
			return m.openWorktrees(row)
		}
	case "refs":
		m.jumpFocus(paneRefs)
		return m.refsKey(k)
	case "graph", "files", "diff":
		m.jumpFocus(paneStage)
		m.stage.focus = map[string]stageFocus{"graph": stageGraph, "files": stageFiles, "diff": stageDiff}[action.scope]
		if k == "/" {
			return m.key(syntheticKey(k))
		}
		return m.stageKey(k)
	case "file-history":
		m.jumpFocus(paneStage)
		return m.fileHistory()
	case "refresh":
		if m.busy == "" && m.active.target() != "" {
			return m.mutate(m.active.repoPath(), "Refreshing repository…", nil, nil)
		}
	case "fetch":
		if m.busy == "" && m.active.target() != "" {
			return m.batch([]string{m.active.repoPath()}, false)
		}
	case "push":
		if m.focus == paneRefs {
			m.jumpFocus(paneStage)
		}
		return m.repoKey("P")
	case "save-stash":
		if m.busy == "" && m.active.target() != "" {
			m.openStash("")
		}
	case "changes":
		return m.showStage(stageChanges)
	case "commits":
		return m.showStage(stageCommits)
	case "new-branch":
		return m.newBranch("HEAD", m.data.branch)
	case "new-tag":
		return m.newTag("HEAD", m.data.branch)
	case "batch-report":
		m.dialog = &dialog{kind: "batch-report"}
	case "system", "light", "dark":
		return m.setAppearance(action.scope)
	default:
		return m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	}
	return nil
}

func (m *app) paletteWindow(d *dialog, count int) (start, end int) {
	capacity := max(0, min(18, m.height-4)-5)
	start = visibleStart(d.index, count, capacity)
	return start, min(count, start+capacity)
}

func (m *app) paletteContent(d *dialog, w int) (string, string, []string, int, string) {
	s := m.styles
	all := m.paletteActions()
	actions := filterActions(all, d.query)
	count := fmt.Sprintf("%d/%d", len(actions), len(all))
	lines := []string{onSurface(alignBar(s.Brand.Render("◆ ")+terminalText(d.query)+"█", s.Muted.Render(count), w), tuiBgInput),
		s.ModalRule.Render(strings.Repeat("─", w))}
	start, end := m.paletteWindow(d, len(actions))
	lines = append(lines, choiceRows(actions[start:end], d.index-start, w, s, func(rs Styles, action paletteAction) string {
		return alignStyled(rs.Muted.Render(fit(action.category, 7))+rs.RepoRow.Render(action.label),
			rs.KeyHintKey.Render(action.key), w-2, rs.RowSpace)
	})...)
	if len(actions) == 0 {
		lines = append(lines, s.Muted.Render("No matching actions."))
	}
	return "◆ Command Palette", "", lines, d.index - start + 2, "↑/↓ select · Enter run · Esc close"
}

type openInItem struct {
	label, hint string
	tool        workspace.ExternalTool
}

func (m *app) openInLabel() string {
	if m.cfg != nil {
		return terminalText(defaultText(strings.TrimSpace(m.cfg.External.GitGUI), "Open In"))
	}
	return "Open In"
}

func (m *app) openInFile() string {
	s := &m.stage
	file, ok := s.file()
	if m.focus == paneStage && s.focus == stageDiff && ok && filepath.IsLocal(file.Path) &&
		(s.showImage() || s.showTable() || s.hasRawTable()) {
		return filepath.Join(m.active.target(), file.Path)
	}
	return ""
}

func (m *app) openInItems() []openInItem {
	cfg := m.cfg.External
	items := []openInItem{{defaultText(cfg.Editor, "Default Editor"), "Default Editor", workspace.ToolEditor}}
	for _, name := range cfg.ExtraEditors {
		if name = strings.TrimSpace(name); name != "" {
			items = append(items, openInItem{name, "Editor", ""})
		}
	}
	if m.openInFile() != "" {
		items = append(items, openInItem{"Open File in Default App", "File", workspace.ToolFinder})
	}
	items = append(items, openInItem{"lazygit", "Git TUI", ""})
	if cfg.GitGUI != "" {
		items = append(items, openInItem{cfg.GitGUI, "Git GUI", workspace.ToolGitGUI})
	}
	if cfg.Terminal != "" {
		items = append(items, openInItem{cfg.Terminal, "Terminal", workspace.ToolTerminal})
	}
	return append(items, openInItem{"Finder", "", workspace.ToolFinder}, openInItem{"Copy Path", "", ""},
		openInItem{"Open MR / PR in Browser", "", ""}, openInItem{"Configure Apps…", "", ""})
}

func (m *app) openInKey(d *dialog, k string) tea.Cmd {
	items := m.openInItems()
	if index, ok := listMove(k, d.index, len(items), 8); ok {
		d.index = index
		return nil
	}
	i := d.index
	if number, err := strconv.Atoi(k); err == nil && len(k) == 1 && number >= 1 && number <= 9 {
		i = number - 1
	} else if k != "enter" {
		return nil
	}
	if i >= len(items) {
		return nil
	}
	item := items[i]
	m.dialog = nil
	switch {
	case i == len(items)-1:
		return m.openSettings(settingsTools)
	case m.active.target() == "":
		m.setNotice("Select a repository or worktree first.", nil)
	case i == len(items)-2:
		return m.repoKey("O")
	case i == len(items)-3:
		return m.copyText(m.active.target(), "path")
	case item.hint == "Git TUI":
		return m.lazygit()
	default:
		ctx, svc, path := m.ctx, m.svc.workspace, m.active.target()
		if item.hint == "File" {
			path = m.openInFile()
		}
		return func() tea.Msg {
			if item.tool != "" {
				return externalErrorMsg{svc.OpenExternal(ctx, path, item.tool)}
			}
			return externalErrorMsg{svc.OpenExternalApp(ctx, path, item.label)}
		}
	}
	return nil
}

func (m *app) openInContent(d *dialog, w int) (string, string, []string, int, string) {
	items := m.openInItems()
	lines := make([]string, len(items))
	for i, item := range items {
		s, marker := rowStyle(m.styles, i == d.index, true)
		key := "    "
		if i < 9 {
			key = s.KeyHintKey.Render(fmt.Sprintf("[%d]", i+1)) + " "
		}
		lines[i] = alignStyled(marker+key+s.RepoRow.Render(terminalText(item.label)), s.Muted.Render(item.hint), w, s.RowSpace)
	}
	return "Open In", m.active.target(), lines, d.index, "1–9 launch · j/k select · Enter open · Esc close"
}
