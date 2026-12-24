package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	groveapp "grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
)

type paletteAction struct {
	category, label, key, scope    string
	detail, target, subtarget, kw string
	hostID                        string
}

func pal(category, label, key, scope string) paletteAction {
	return paletteAction{category: category, label: label, key: key, scope: scope}
}

func (m *app) paletteActions() []paletteAction {
	var actions []paletteAction
	if m.active.target() != "" {
		if m.data.op.InProgress {
			actions = append(actions,
				pal("Repo", "Continue Git operation", "C", ""))
			if m.canSkipOperation() {
				actions = append(actions, pal("Repo", "Skip current commit", "K", ""))
			}
			actions = append(actions,
				pal("Repo", "Abort Git operation", "A", ""))
		}
		if m.stage.mode == stageChanges {
			if f, ok := m.stage.file(); ok && m.isConflictedFile(f) {
				actions = append(actions,
					pal("Conflict", "Accept Ours (Current)", "m", "files"),
					pal("Conflict", "Accept Theirs (Incoming)", "t", "files"),
					pal("Conflict", "Mark Conflict Resolved", "Space", "files"),
				)
			}
		}
		actions = append(actions,
			pal("Repo", "Refresh repository", "R", "refresh"),
			pal("Repo", "Fetch repository", "f", "fetch"),
			pal("Repo", "Choose pull strategy", "p", ""),
			pal("Repo", "Push branch", "P", "push"),
			pal("Repo", "Save stash", "S", "save-stash"),
			pal("Tools", "Health maintenance", "H", ""),
			pal("Tools", "Manage Git LFS", "L", ""),
			pal("Tools", "Git Flow", "G", ""),
		)
		if !m.isRemoteHost(m.activeHostID()) {
			actions = append(actions, pal("Tools", "Open lazygit", "E", ""))
		}
		actions = append(actions,
			pal("Tools", "Open MR / PR in browser", "O", ""),
			pal("View", "Toggle Local Changes / All Commits", "\\", ""),
			pal("View", "Show Local Changes", "", "changes"),
			pal("View", "Show All Commits", "", "commits"),
			pal("Diff", "Toggle file tree / flat list", "`", "files"),
			pal("Diff", "Show file history", "h", "file-history"),
			pal("Branch", "Create branch", "", "new-branch"),
			pal("Branch", "Create tag", "", "new-tag"),
		)
		refs := m.refRows()
		if m.refIndex < len(refs) {
			ref := refs[m.refIndex]
			if ref.kind == "branch" || ref.kind == "tag" {
				actions = append(actions,
					pal("Branch", "Checkout selected ref", "Space", "refs"),
					pal("Branch", "Jump to selected ref in graph", "Enter", "refs"),
					pal("Branch", "Mark selected ref for comparison", "v", "refs"),
					pal("Branch", "Delete selected ref", "d", "refs"),
				)
				if ref.kind == "branch" {
					actions = append(actions,
						pal("Branch", "Merge selected branch", "M", "refs"),
						pal("Branch", "Rebase onto selected branch", "r", "refs"),
						pal("Branch", "Fast-forward to selected branch", "f", "refs"),
					)
					if !ref.branch.IsRemote {
						actions = append(actions,
							pal("Branch", "Push selected branch", "P", "refs"),
							pal("Branch", "Rename selected branch", "R", "refs"),
						)
					}
				} else {
					actions = append(actions, pal("Branch", "Push selected tag", "P", "refs"))
				}
			} else if ref.kind == "stash" {
				actions = append(actions,
					pal("Repo", "Apply selected stash", "Space", "refs"),
					pal("Repo", "Apply & delete (pop) selected stash", "g", "refs"),
					pal("Repo", "Drop selected stash", "d", "refs"),
				)
			}
			actions = append(actions, pal("Branch", "Push all tags", "U", "refs"))
		}
		if m.stage.mode == stageCommits && m.selectedCommit().Hash != "" {
			actions = append(actions,
				pal("View", "Focus commit files", "Enter", "graph"),
				pal("Repo", "Checkout selected commit", "Space", "graph"),
				pal("Branch", "Mark commit for comparison", "v", "graph"),
				pal("View", "Toggle commit metadata", "i", "graph"),
				pal("View", "Toggle history sort", "s", "graph"),
				pal("Branch", "Reset branch to commit", "g", "graph"),
				pal("Repo", "Cherry-pick commit", "C", "graph"),
				pal("Repo", "Revert commit", "t", "graph"),
				pal("Branch", "Create tag on commit", "T", "graph"),
				pal("Repo", "Copy commit SHA", "y", "graph"),
			)
			if m.stage.b.sha != "" {
				actions = append(actions, pal("Branch", "Swap comparison sides", "X", "graph"))
			}
		}
		if _, ok := m.stage.file(); ok {
			actions = append(actions, m.diffActions()...)
		}
		switch m.stage.mode {
		case stageChanges:
			actions = append(actions,
				pal("Repo", "Commit changes", "c", "files"),
				pal("Repo", "Amend last commit", "A", "files"),
				pal("Diff", "Toggle stage / unstage all", "a", "files"),
				pal("Diff", "Unstage all files", "u", "files"),
				pal("Diff", "Discard all unstaged changes", "D", "files"),
				pal("Diff", "Discard selected unstaged changes", "d", "files"),
				pal("Diff", "Stage or unstage selected file or folder", "Space", "files"),
				pal("Diff", "Stash all changes", "s", "files"),
				pal("Diff", "Stash selected file", "S", "files"),
			)
			if m.stage.textDiff() && !m.stage.showSemantic() && len(m.stage.visibleHunks) > 0 {
				actions = append(actions, pal("Diff", "Stage or unstage hunk", "Space", "diff"))
				if f, ok := m.stage.file(); ok && !f.Staged && f.Status != "?" {
					actions = append(actions, pal("Diff", "Discard active hunk", "d", "diff"))
				}
			}
		case stageStash:
			actions = append(actions,
				pal("Repo", "Apply stash", "Space", "files"),
				pal("Repo", "Apply & delete (pop) stash", "g", "files"),
				pal("Repo", "Drop stash", "d", "files"),
			)
		}
	}
	if m.hasAnyRepos() {
		actions = append(actions,
			pal("Repo", "Batch fetch / fast-forward pull", "B", "workspace"),
			pal("Tools", "Worktree manager", "w", "worktrees"),
			pal("View", "Pin / unpin selected repository", "*", "workspace"),
			pal("View", "Toggle sort: group / activity", "s", "workspace"),
			pal("View", "Hide selected repository or group", "x", "workspace"),
			pal("View", "Collapse all workspace groups", "-", "workspace"),
			pal("View", "Expand all workspace groups", "+", "workspace"),
			pal("View", "Filter dirty repositories", "d", "workspace"),
			pal("View", "Filter multi-worktree repositories", "W", "workspace"),
		)
	}
	if m.hasRemoteHosts() {
		actions = append(actions,
			pal("View", "Switch host scope", "@", "workspace"),
			paletteAction{category: "Host", label: "Scope: All Hosts", scope: "host-scope", target: "", kw: "host scope all hosts"},
		)
		for _, hid := range m.scopeHostIDs() {
			if hid == "" {
				continue
			}
			name := m.hostDisplayName(hid)
			actions = append(actions, paletteAction{
				category: "Host", label: "Scope: " + name, detail: hid,
				scope: "host-scope", target: hid, kw: "host scope focus " + name + " " + hid,
			})
		}
	}
	if m.lastErr != nil && !m.lastErr.batch {
		actions = append(actions, pal("App", "Show error details", "!", ""))
	}
	if len(m.lastBatch) > 0 {
		actions = append(actions, pal("Repo", "Show last batch sync report", "!", "batch-report"))
	}
	up := m.notifiableUpdate()
	if up == nil && m.updateManualPending {
		up = m.availableUpdate
	}
	if up != nil {
		ver := formatUpdateVersion(up.Version)
		actions = append(actions, paletteAction{
			category: "App",
			label:    fmt.Sprintf("View Update Details (%s)", ver),
			detail:   "↑ Update",
			scope:    "view-update",
			kw:       "update upgrade release notes version " + ver,
		})
	}
	actions = append(actions,
		pal("Repo", "Rescan workspaces", "Ctrl+R", ""),
		pal("View", "Focus Workspaces", "1", ""),
		pal("View", "Focus Refs", "2", ""),
		pal("View", "Focus Main Stage", "3", ""),
		pal("View", "Toggle Workspaces rail", "[", ""),
		pal("View", "Toggle Refs rail", "]", ""),
		pal("View", "Zoom focused pane", "z", ""),
		pal("View", "Cycle workspace group", "g", "workspace"),
		pal("View", "Show all workspace groups", "0", "workspace"),
		pal("View", "Search focused pane", "/", ""),
		pal("Tools", "Open In…", "o", ""),
		pal("App", "Settings", ",", ""),
		paletteAction{category: "App", label: "Check for Updates", scope: "check-updates", kw: "update upgrade version release check"},
		pal("App", "Use system appearance", "", "system"),
		pal("App", "Use light appearance", "", "light"),
		pal("App", "Use dark appearance", "", "dark"),
		pal("App", "Keyboard shortcuts", "?", ""),
		pal("App", "Quit Grove", "q", ""),
	)
	return append(actions, m.paletteTargets()...)
}

func (m *app) hasAnyRepos() bool {
	if len(m.visibleHostRepos(groveapp.LocalHostID)) > 0 {
		return true
	}
	for _, snap := range m.allHostSnapshots() {
		if !snap.IsLocal && len(m.visibleHostRepos(snap.Meta.ID)) > 0 {
			return true
		}
	}
	return false
}

func (m *app) paletteTargets() []paletteAction {
	var out []paletteAction
	addHostRepos := func(hostID, hostName string, isRemote bool, repos []model.RepoSummary) {
		for _, repo := range repos {
			if repo.Path == "" {
				continue
			}
			branch := defaultText(repo.Branch, "–")
			if repo.Detached {
				branch = "@" + shortSHA(repo.HeadSHA)
			}
			detail := branch
			if repo.Group != "" {
				detail = repo.Group + " · " + branch
			}
			kw := "repo repository switch " + repo.Group + " " + branch
			if isRemote {
				detail += " [" + hostName + "]"
				kw += " " + hostName + " " + hostID
			}
			out = append(out, paletteAction{
				category: "Repo", label: repo.Name, detail: detail, scope: "select-repo", target: repo.Path,
				hostID: hostID, kw: kw,
			})
			for _, wt := range repo.Worktrees {
				if wt.IsMain || wt.IsPrunable || wt.Path == "" {
					continue
				}
				wtBranch := defaultText(wt.Branch, "@"+shortSHA(wt.HeadSHA))
				wtBase := remotepath.Base(wt.Path)
				wtDetail := wtBase
				wtKW := "worktree wt " + repo.Name + " " + wtBranch + " " + wtBase
				if isRemote {
					wtDetail += " [" + hostName + "]"
					wtKW += " " + hostName + " " + hostID
				}
				out = append(out, paletteAction{
					category: "WT", label: repo.Name + " / " + wtBranch, detail: wtDetail,
					scope: "select-worktree", target: repo.Path, subtarget: wt.Path,
					hostID: hostID, kw: wtKW,
				})
			}
		}
	}
	if !m.hasRemoteHosts() {
		addHostRepos(groveapp.LocalHostID, "", false, m.visibleHostRepos(groveapp.LocalHostID))
	} else {
		for _, snap := range m.allHostSnapshots() {
			if snap.Status != groveapp.HostOnline {
				continue
			}
			hid := snap.Meta.ID
			addHostRepos(hid, defaultText(snap.Meta.Name, hid), !snap.IsLocal, m.visibleHostRepos(hid))
		}
	}
	for _, b := range m.data.branches {
		if b.IsRemote && strings.HasSuffix(b.FullRef, "/HEAD") {
			continue
		}
		detail := "Jump"
		if b.IsCurrent {
			detail = "Current"
		} else if b.IsRemote {
			detail = "Remote"
		}
		// Omit "checkout" from jump keywords so "checkout <name>" ranks Checkout first.
		out = append(out, paletteAction{
			category: "Branch", label: b.Name, detail: detail, scope: "jump-branch", target: b.FullRef, subtarget: b.Name,
			kw: "branch jump ref " + b.Name,
		})
		if !b.IsCurrent && !b.IsRemote {
			out = append(out, paletteAction{
				category: "Branch", label: "Checkout " + b.Name, detail: "Switch", scope: "checkout-branch",
				target: b.FullRef, subtarget: b.Name, kw: "checkout switch branch " + b.Name,
			})
		}
	}
	return out
}

func (m *app) diffActions() []paletteAction {
	s := &m.stage
	if s.mode == stageCommits && s.metadata && s.b.sha == "" {
		return nil
	}
	var out []paletteAction
	add := func(label, key string) { out = append(out, pal("Diff", label, key, "diff")) }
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
			if groveapp.TableMaxHeaderRows(s.tableSheet()) > 1 {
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
		add("Find in diff", "/")
		if len(s.visibleHunks) > 0 {
			add("Copy active hunk code", "y")
		}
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
		if len(s.expandedGaps) > 0 || s.fullFile {
			add("Collapse expanded context gaps", "-")
		}
	}
	return out
}

func filterActions(actions []paletteAction, query string) []paletteAction {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return actions
	}
	var prefix, exact, fuzzy []paletteAction
	for _, action := range actions {
		label := strings.ToLower(action.label)
		catLabel := strings.ToLower(action.category + " " + action.label)
		haystack := catLabel
		if action.detail != "" {
			haystack += " " + strings.ToLower(action.detail)
		}
		if action.kw != "" {
			haystack += " " + strings.ToLower(action.kw)
		}
		switch {
		case strings.HasPrefix(label, query) || query == action.key:
			prefix = append(prefix, action)
		case strings.Contains(haystack, query):
			exact = append(exact, action)
		case groveapp.FuzzyMatch(catLabel, query) || (action.hostID != "" && action.hostID != groveapp.LocalHostID && groveapp.FuzzyMatch(haystack, query)):
			fuzzy = append(fuzzy, action)
		}
	}
	slices.SortStableFunc(fuzzy, func(a, b paletteAction) int { return len(a.label) - len(b.label) })
	return slices.Concat(prefix, exact, fuzzy)
}

func (m *app) paletteKey(d *dialog, key tea.KeyMsg) tea.Cmd {
	k := key.String()
	actions := filterActions(m.paletteActions(), d.query)
	switch {
	case k == "enter":
		if d.index < len(actions) {
			return m.runPaletteAction(actions[d.index])
		}
	case k == "ctrl+n" || k == "ctrl+j":
		d.index, _ = listMove("down", d.index, len(actions), 8)
	case k == "ctrl+p" || k == "ctrl+k":
		d.index, _ = listMove("up", d.index, len(actions), 8)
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
		if m.activeBusy() == "" && m.active.target() != "" {
			return m.mutate(m.active.repoPath(), "Refreshing repository…", nil, nil)
		}
	case "fetch":
		if m.activeBusy() == "" && m.active.target() != "" {
			return m.batch([]string{m.active.repoPath()}, false)
		}
	case "push":
		if m.focus == paneRefs {
			m.jumpFocus(paneStage)
		}
		return m.repoKey("P")
	case "save-stash":
		if m.activeBusy() == "" && m.active.target() != "" {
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
	case "check-updates":
		return m.checkForUpdatesManual()
	case "view-update":
		m.openUpdateDialog()
	case "host-scope":
		m.setHostScope(action.target)
	case "select-repo":
		hid := hostIDOrLocal(action.hostID)
		repos := m.visibleHostRepos(hid)
		if i := slices.IndexFunc(repos, func(r model.RepoSummary) bool { return r.Path == action.target }); i >= 0 {
			repo := &repos[i]
			m.group, m.queries[0], m.dirtyOnly, m.multiOnly = "", "", false, false
			if m.hasRemoteHosts() && m.hostScope != "" && m.hostScope != hid {
				m.hostScope = hid
			}
			m.hostFolded[hid] = false
			m.folded[groupFoldKey(hid, repo.Group)] = false
			m.rebuildRows()
			if j := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.tree == nil && !r.pinned && r.effectiveHostID() == hid && r.repoPath() == repo.Path }); j >= 0 {
				m.selected = j
			}
			return m.activate(repoRow{hostID: hid, group: repo.Group, repo: repo}, true)
		}
	case "select-worktree":
		hid := hostIDOrLocal(action.hostID)
		repos := m.visibleHostRepos(hid)
		if i := slices.IndexFunc(repos, func(r model.RepoSummary) bool { return r.Path == action.target }); i >= 0 {
			repo := &repos[i]
			if wtIdx := slices.IndexFunc(repo.Worktrees, func(wt model.WorktreeInfo) bool { return wt.Path == action.subtarget && !wt.IsPrunable }); wtIdx >= 0 {
				m.group, m.queries[0], m.dirtyOnly, m.multiOnly = "", "", false, false
				if m.hasRemoteHosts() && m.hostScope != "" && m.hostScope != hid {
					m.hostScope = hid
				}
				m.hostFolded[hid] = false
				m.folded[groupFoldKey(hid, repo.Group)], m.expanded[repoStateKey(hid, repo.Path)] = false, true
				m.rebuildRows()
				if j := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.tree != nil && r.effectiveHostID() == hid && r.tree.Path == action.subtarget }); j >= 0 {
					m.selected = j
				}
				return m.activate(repoRow{hostID: hid, group: repo.Group, repo: repo, tree: &repo.Worktrees[wtIdx]}, true)
			}
		}
	case "jump-branch":
		return m.resolveRef(refRow{kind: "branch", ref: action.target, name: action.subtarget}, false)
	case "checkout-branch":
		if i := slices.IndexFunc(m.data.branches, func(b model.BranchInfo) bool { return b.FullRef == action.target }); i >= 0 {
			b := m.data.branches[i]
			return m.checkoutBranch(refRow{kind: "branch", ref: b.FullRef, name: b.Name, branch: b})
		}
	case "system", "light", "dark":
		return m.setAppearance(action.scope)
	default:
		return m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	}
	return nil
}

func (m *app) paletteWindow(d *dialog, count int) (start, end int) {
	maxH := min(18, m.height-4)
	chrome := 3
	if maxH >= 5 {
		chrome = 4
	}
	capacity := max(0, maxH-chrome-2)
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
		labelStyle := rs.RepoRow
		if action.scope == "view-update" {
			labelStyle = rs.SelectionBar
		}
		left := rs.Muted.Render(fit(action.category, 7)) + labelStyle.Render(terminalText(action.label))
		right := ""
		if action.key != "" {
			right = rs.KeyHintKey.Render(action.key)
		} else if action.detail != "" {
			detailStyle := rs.Muted
			if action.scope == "view-update" {
				detailStyle = rs.SelectionBar
			}
			right = detailStyle.Render(terminalText(action.detail))
		}
		return alignStyled(left, right, w-2, rs.RowSpace)
	})...)
	if len(actions) == 0 {
		lines = append(lines, s.Muted.Render("No matching commands or targets."))
	}
	return "◆ Command Palette", "", lines, d.index - start + 2, "↑/↓ ^N/^P select · Enter run · Esc close"
}

type openInItem struct {
	label, hint string
	tool        workspace.ExternalTool
	action      string
}

func (m *app) openInLabel() string {
	if m.isRemoteHost(m.activeHostID()) {
		return "Remote Actions"
	}
	if m.cfg != nil {
		return terminalText(defaultText(strings.TrimSpace(m.cfg.External.GitGUI), "Open In"))
	}
	return "Open In"
}

func (m *app) openInFile() string {
	if m.isRemoteHost(m.activeHostID()) {
		return ""
	}
	s := &m.stage
	file, ok := s.file()
	if m.focus == paneStage && s.focus == stageDiff && ok && filepath.IsLocal(file.Path) &&
		(s.showImage() || s.showTable() || s.hasRawTable()) {
		return filepath.Join(m.active.target(), file.Path)
	}
	return ""
}

func (m *app) openInItems() []openInItem {
	if m.isRemoteHost(m.activeHostID()) {
		items := []openInItem{{label: "Copy Remote Path", hint: m.hostDisplayName(m.activeHostID()), action: "copy-remote"}}
		if m.hostMeta(m.activeHostID()).Kind == groveapp.HostKindSSH {
			items = append(items, openInItem{label: "Open SSH Terminal", hint: "SSH", action: "ssh-term"})
		}
		items = append(items,
			openInItem{label: "Open MR / PR in Browser", action: "mr"},
			openInItem{label: "Remote Settings…", action: "remote-settings"},
		)
		return items
	}
	cfg := m.cfg.External
	items := []openInItem{{label: defaultText(cfg.Editor, "Default Editor"), hint: "Default Editor", tool: workspace.ToolEditor}}
	for _, name := range cfg.ExtraEditors {
		if name = strings.TrimSpace(name); name != "" {
			items = append(items, openInItem{label: name, hint: "Editor"})
		}
	}
	if m.openInFile() != "" {
		items = append(items, openInItem{label: "Open File in Default App", hint: "File", tool: workspace.ToolFinder})
	}
	items = append(items, openInItem{label: "lazygit", hint: "Git TUI"})
	if cfg.GitGUI != "" {
		items = append(items, openInItem{label: cfg.GitGUI, hint: "Git GUI", tool: workspace.ToolGitGUI})
	}
	if cfg.Terminal != "" {
		items = append(items, openInItem{label: cfg.Terminal, hint: "Terminal", tool: workspace.ToolTerminal})
	}
	return append(items,
		openInItem{label: workspace.FileManagerName(), tool: workspace.ToolFinder},
		openInItem{label: "Copy Path", action: "copy"},
		openInItem{label: "Open MR / PR in Browser", action: "mr"},
		openInItem{label: "Configure Apps…", action: "settings-tools"},
	)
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
	switch item.action {
	case "settings-tools":
		return m.openSettings(settingsWorkflow)
	case "remote-settings":
		return m.openSettings(settingsHosts)
	}
	if m.active.target() == "" {
		m.setNotice("Select a repository or worktree first.", nil)
		return nil
	}
	switch item.action {
	case "mr":
		return m.repoKey("O")
	case "copy":
		return m.copyText(m.active.target(), "path")
	case "copy-remote":
		return m.copyText(m.active.target(), "remote path")
	case "ssh-term":
		return m.openSSHTerminal()
	}
	if item.hint == "Git TUI" {
		return m.lazygit()
	}
	ctx, svc, path := m.ctx, m.svc.External, m.active.target()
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
