package main

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"grove/internal/core/diff"
	"grove/internal/core/model"
)

const (
	narrowWidth = 96
	wideWidth   = 132
)

func (s Styles) renderBranch(branch string, detached bool, head string) string {
	if detached {
		return s.BranchDetached.Render("@" + terminalText(head[:min(8, len(head))]))
	}
	return s.Branch.Render(terminalText(defaultText(branch, "–")))
}

func clip(text string, width int) string {
	return ansi.Truncate(text, max(0, width), "…")
}

func fit(text string, width int) string {
	text = clip(text, width)
	return text + strings.Repeat(" ", max(0, width-lipgloss.Width(text)))
}

func fitStyled(text string, width int, sp lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(text) > width {
		text = ansi.Truncate(text, width, sp.Foreground(tuiTextMuted).Render("…"))
	}
	if pad := width - lipgloss.Width(text); pad > 0 {
		text += sp.Render(strings.Repeat(" ", pad))
	}
	return text
}

func fitRightStyled(text string, width int, sp lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(text) > width {
		text = ansi.Truncate(text, width, sp.Foreground(tuiTextMuted).Render("…"))
	}
	if pad := width - lipgloss.Width(text); pad > 0 {
		return sp.Render(strings.Repeat(" ", pad)) + text
	}
	return text
}

func visibleStart(index, count, capacity int) int {
	return min(max(0, index-capacity/2), max(0, count-capacity))
}

// fitHints lays out complete key-description pairs without mid-word truncation,
// anchoring tail hints (e.g. ? help · q quit) on the right when space allows.
func fitHints(s Styles, primary, tail []keyHint, width int) string {
	sep := s.KeyHintSep.Render(" · ")
	sepW := lipgloss.Width(sep)

	var tailStr string
	if len(tail) > 0 {
		parts := make([]string, 0, len(tail))
		for _, h := range tail {
			parts = append(parts, s.RenderKeyHint(h.key, h.label))
		}
		candidate := strings.Join(parts, sep)
		if lipgloss.Width(candidate) <= width {
			tailStr = candidate
		}
	}

	leftBudget := width
	if tailStr != "" {
		leftBudget = width - lipgloss.Width(tailStr) - 2
	}

	var leftParts []string
	used := 0
	for _, h := range primary {
		rendered := s.RenderKeyHint(h.key, h.label)
		w := lipgloss.Width(rendered)
		add := w
		if len(leftParts) > 0 {
			add += sepW
		}
		if used+add > leftBudget {
			break
		}
		leftParts = append(leftParts, rendered)
		used += add
	}

	leftStr := strings.Join(leftParts, sep)
	if leftStr == "" && tailStr == "" {
		if len(primary) > 0 {
			return clip(s.RenderKeyHint(primary[0].key, primary[0].label), width)
		}
		return ""
	}
	if tailStr == "" {
		return leftStr
	}
	if leftStr == "" {
		return tailStr
	}
	gap := max(2, width-lipgloss.Width(leftStr)-lipgloss.Width(tailStr))
	return leftStr + strings.Repeat(" ", gap) + tailStr
}

func (m *app) groupCount(group string) int {
	n := 0
	for _, repo := range m.repos {
		if repo.Group == group && m.matchesFilters(repo) {
			n++
		}
	}
	return n
}

func (m *app) workspaceRow(row repoRow, selected bool, width int) string {
	rs, marker := rowStyle(m.styles, selected, m.focus == paneWorkspaces)
	sp := rs.RowSpace.Render(" ")

	var text string
	switch {
	case row.repo == nil:
		fold := GlyphFoldOpen
		if m.folded[row.group] {
			fold = GlyphFoldClosed
		}
		count := rs.Muted.Render(fmt.Sprintf("(%d)", m.groupCount(row.group)))
		text = rs.FoldGlyph.Render(fold) + sp + rs.GroupHeader.Render(terminalText(row.group)) + sp + count
	case row.tree != nil:
		prefix := rs.RowSpace.Render("  ") + rs.RenderWorktreeRail(row.last) + sp
		avail := max(0, width-lipgloss.Width(marker+prefix)-1)
		text = prefix + rs.treeStatusFit(*row.tree, avail)
	default:
		repo := row.repo
		fold := " "
		if len(repo.Worktrees) > 0 {
			fold = GlyphFoldClosed
			if m.expanded[repo.Path] {
				fold = GlyphFoldOpen
			}
		}
		status := m.health[repo.Path]
		if status == "" {
			status = repo.HealthStatus
		}
		prefix := rs.FoldGlyph.Render(fold) + sp + rs.RenderHealthDot(status) + sp
		counts := rs.RenderGitStatus(repo.StagedCount, repo.UnstagedCount, repo.UntrackedCount)
		upstream := rs.RenderAheadBehind(repo.Ahead, repo.Behind)
		trees := rs.RenderWorktreeBadge(repo.WorktreeCount)
		name := rs.RepoName.Render(terminalText(repo.Name))
		branch := rs.renderBranch(repo.Branch, repo.Detached, repo.HeadSHA)
		available := width - lipgloss.Width(marker+prefix) - 1
		if available >= 34 {
			const statW, upW, wtW = 9, 6, 4
			textW := available - (statW + upW + wtW + 3)
			nameW := max(6, (textW-1)*58/100)
			branchW := max(4, textW-1-nameW)
			text = prefix +
				fitStyled(name, nameW, rs.RowSpace) + sp +
				fitStyled(branch, branchW, rs.RowSpace) + sp +
				fitRightStyled(counts, statW, rs.RowSpace) + sp +
				fitRightStyled(upstream, upW, rs.RowSpace) + sp +
				fitRightStyled(trees, wtW, rs.RowSpace)
		} else {
			var parts []string
			for _, part := range []string{name, branch, counts, upstream, trees} {
				if part != "" {
					parts = append(parts, part)
				}
			}
			text = prefix + strings.Join(parts, sp)
		}
	}
	return fitStyled(marker+text, width, rs.RowSpace)
}

func (s Styles) treeStatus(tree model.WorktreeInfo) string {
	return s.treeStatusFit(tree, 0)
}

func (s Styles) treeStatusFit(tree model.WorktreeInfo, maxWidth int) string {
	sp := s.RowSpace.Render(" ")
	var badges []string
	if tree.IsMain {
		badges = append(badges, s.WorktreeBadge.Render("main"))
	}
	if tree.IsDirty {
		badges = append(badges, s.UnstagedCount.Render("● dirty"))
	}
	if tree.IsMerged {
		badges = append(badges, s.WorktreeMerged.Render("merged"))
	}
	if tree.IsPrunable {
		badges = append(badges, s.WorktreePrunable.Render("prunable"))
	}
	if tree.Locked {
		badges = append(badges, s.Muted.Render("locked"))
	}
	branch := s.renderBranch(tree.Branch, tree.IsDetached, tree.HeadSHA)
	if len(badges) == 0 {
		if maxWidth > 0 {
			return fitStyled(branch, maxWidth, s.RowSpace)
		}
		return branch
	}
	badgeStr := strings.Join(badges, sp)
	if maxWidth > 0 {
		branchBudget := maxWidth - lipgloss.Width(badgeStr) - 2
		if branchBudget >= 6 {
			return fitStyled(branch, branchBudget, s.RowSpace) + s.RowSpace.Render("  ") + badgeStr
		}
	}
	return branch + sp + badgeStr
}

func (s Styles) fileDelta(file model.FileChange) string {
	var parts []string
	if file.Additions > 0 {
		parts = append(parts, s.StagedCount.Render(fmt.Sprintf("+%d", file.Additions)))
	}
	if file.Deletions > 0 {
		parts = append(parts, s.HealthErr.Render(fmt.Sprintf("-%d", file.Deletions)))
	}
	return strings.Join(parts, s.RowSpace.Render(" "))
}

func (s Styles) renderHealthLabel(status model.HealthStatus) string {
	dot := s.RenderHealthDot(status)
	switch status {
	case model.HealthOK:
		return dot + " " + s.HealthOK.Bold(true).Render(string(status))
	case model.HealthWarn:
		return dot + " " + s.HealthWarn.Bold(true).Render(string(status))
	case model.HealthError:
		return dot + " " + s.HealthErr.Bold(true).Render(string(status))
	default:
		return dot + " " + s.Muted.Render(string(status))
	}
}

func checkLabel(s Styles, checked bool, label string) string {
	sp := s.RowSpace.Render(" ")
	if checked {
		return s.CheckOn.Render("[✓]") + sp + s.RepoRow.Render(label)
	}
	return s.CheckOff.Render("[ ]") + sp + s.RepoRow.Render(label)
}

type keyHint struct{ key, label string }

var globalHints = []keyHint{{"?", "help"}, {"q", "quit"}}

func clamp(n, low, high int) int { return max(low, min(high, n)) }

func alignBar(left, right string, w int) string {
	return alignStyled(left, right, w, lipgloss.NewStyle())
}

func alignStyled(left, right string, w int, style lipgloss.Style) string {
	if right == "" || lipgloss.Width(right) >= w {
		return fitStyled(left, w, style)
	}
	return fitStyled(left, w-lipgloss.Width(right)-1, style) + style.Render(" ") + right
}

func fillLines(lines []string, w, h int) []string {
	if h <= 0 {
		return nil
	}
	result := make([]string, h)
	for i := range result {
		if i < len(lines) {
			result[i] = fit(lines[i], w)
		} else {
			result[i] = strings.Repeat(" ", max(0, w))
		}
	}
	return result
}

func rowStyle(s Styles, selected, focused bool) (Styles, string) {
	if !selected {
		return s, "  "
	}
	if focused {
		s = s.WithRowBg(tuiSelectedBg)
		return s, s.SelectionBar.Render("▌") + s.RowSpace.Render(" ")
	}
	s = s.WithRowBg(tuiSelectedBgDim)
	return s, s.SelectionBarDim.Render("▌") + s.RowSpace.Render(" ")
}

func (m *app) View() string {
	if m.height <= 1 {
		return clip(m.topBar(), m.width)
	}
	bodyH := m.height - 2
	lines := []string{fit(m.topBar(), m.width)}
	if bodyH > 0 {
		body := m.cockpit(bodyH)
		if m.dialog != nil {
			body = m.dialogView(m.width, bodyH)
		}
		lines = append(lines, fillLines(strings.Split(body, "\n"), m.width, bodyH)...)
	}
	lines = append(lines, fit(m.footer(), m.width))
	return strings.Join(lines, "\n")
}

func (m *app) cockpit(h int) string {
	w := m.width
	if m.zoom || w < narrowWidth {
		return m.renderPane(m.focus, w, h, false, w < narrowWidth)
	}
	var panes []string
	if w >= wideWidth {
		for _, item := range []struct {
			p     paneFocus
			width int
		}{
			{paneWorkspaces, clamp(m.width*22/100, 28, 34)}, {paneRefs, clamp(m.width*18/100, 24, 28)},
		} {
			if m.hidden[item.p] {
				continue
			}
			panes = append(panes, m.renderPane(item.p, item.width, h, false, false))
			w -= item.width
		}
	} else if !m.hidden[m.rail] {
		size := clamp(w*27/100, 26, 32)
		panes = append(panes, m.renderPane(m.rail, size, h, true, false))
		w -= size
	}
	panes = append(panes, m.renderPane(paneStage, w, h, false, false))
	return lipgloss.JoinHorizontal(lipgloss.Top, panes...)
}

func (m *app) renderPane(p paneFocus, w, h int, rail, crumb bool) string {
	var left, right, bottom string
	var lines []string
	focused := m.focus == p
	switch p {
	case paneWorkspaces:
		left = "Workspaces"
		repos, dirty := 0, 0
		for _, repo := range m.repos {
			if m.matchesFilters(repo) {
				repos++
				if isDirty(repo) {
					dirty++
				}
			}
		}
		left += fmt.Sprintf(" (%d · %d)", repos, dirty)
		if m.dirtyOnly {
			right = "[Dirty]"
		}
		if m.multiOnly {
			right = strings.TrimSpace(right + " [WT]")
		}
		if m.group != "" && right == "" {
			right = "[" + terminalText(m.group) + "]"
		}
		if m.queries[0] != "" {
			right = strings.TrimSpace(right + " /" + terminalText(m.queries[0]))
		}
		if len(m.rows) > 0 {
			bottom = fmt.Sprintf("%d/%d", m.selected+1, len(m.rows))
		}
		lines = m.workspaceLines(w-2, h-2)
	case paneRefs:
		left = "Refs"
		if m.queries[1] != "" {
			right = "/" + terminalText(m.queries[1])
		}
		rows := m.refRows()
		if len(rows) > 0 {
			bottom = fmt.Sprintf("%d/%d", min(m.refIndex+1, len(rows)), len(rows))
		}
		lines = m.refLines(rows, w-2, h-2)
	case paneStage:
		left, right, bottom = m.stageTitle()
		lines = m.stageLines(w-2, h-2)
	}
	rightStyle := m.styles.PaneDivider
	if focused {
		rightStyle = m.styles.PaneDividerActive
	}
	if p == paneRefs && right == "" {
		right = m.capabilities()
	} else {
		right = rightStyle.Render(right)
	}
	if rail {
		left = m.paneBadge(paneWorkspaces, false) + " " + paneTitleStyle(m.focus == paneWorkspaces).Render("Repos") +
			m.styles.TabInactive.Render(" │ ") + m.paneBadge(paneRefs, false) + " " + paneTitleStyle(m.focus == paneRefs).Render("Refs")
		right = ""
	} else if crumb {
		labels := []string{"Repos", "Refs", "Stage"}
		labels[p] = left
		crumbs := make([]string, 3)
		for i, label := range labels {
			pane := paneFocus(i)
			crumbs[i] = m.paneBadge(pane, true) + " " + paneTitleStyle(m.focus == pane).Render(label)
		}
		left = strings.Join(crumbs, m.styles.TabInactive.Render(" › "))
	} else {
		left = m.paneBadge(p, false) + " " + paneTitleStyle(focused).Render(left)
	}
	if m.zoom {
		right = rightStyle.Render("[ZOOM]")
	}
	return renderPaneFrame(left, right, bottom, lines, w, h, focused)
}

func (m *app) paneBadge(p paneFocus, star bool) string {
	label := fmt.Sprintf("[%d]", p+1)
	style := m.styles.Muted
	if p == m.focus || m.width >= narrowWidth && m.width < wideWidth && p == m.rail {
		style = m.styles.Brand
		if star {
			label = "★" + label
		}
	}
	return style.Render(label)
}

func (m *app) capabilities() string {
	var parts []string
	if m.data.flow.Initialized {
		parts = append(parts, m.styles.Brand.Render("Flow"))
	}
	if m.data.lfs.Enabled {
		badge := m.styles.Muted.Render("LFS")
		if m.data.lfs.PointerCount > 0 {
			badge = m.styles.HealthWarn.Render(fmt.Sprintf("LFS ○%d", m.data.lfs.PointerCount))
		}
		parts = append(parts, badge)
	}
	return strings.Join(parts, " · ")
}

func (m *app) topBar() string {
	s := m.styles
	left := s.Brand.Render(" ◆ grove")
	if r := m.active.repo; r != nil {
		name := terminalText(r.Name)
		if m.width >= narrowWidth && r.Group != "" {
			name = terminalText(r.Group) + " / " + name
		}
		branchName, head, detached := r.Branch, r.HeadSHA, r.Detached
		if t := m.active.tree; t != nil {
			branchName, head, detached = t.Branch, t.HeadSHA, t.IsDetached
		}
		left += "  " + s.RepoName.Render(name) + " › " + s.renderBranch(branchName, detached, head)
		if m.active.tree != nil && !m.active.tree.IsMain {
			left += " " + s.WorktreeBadge.Render("[wt]")
		}
		if op := m.data.op; op.InProgress {
			label := "▲ CONFLICT: " + strings.ToUpper(string(op.Kind))
			if m.data.progress.Total > 0 {
				label += fmt.Sprintf(" %d/%d", m.data.progress.Step, m.data.progress.Total)
			} else if len(op.ConflictFiles) > 0 {
				label += fmt.Sprintf(" (%d)", len(op.ConflictFiles))
			}
			left += "  " + lipgloss.NewStyle().Foreground(tuiConflictFg).Background(tuiConflictBg).Bold(true).Render(label)
		} else {
			ahead, behind := r.Ahead, r.Behind
			if m.active.target() != r.Path {
				ahead, behind = 0, 0
				for _, b := range m.data.branches {
					if b.IsCurrent {
						ahead, behind = b.Ahead, b.Behind
						break
					}
				}
			}
			if ab := s.RenderAheadBehind(ahead, behind); ab != "" {
				left += "  " + ab
			}
			if caps := m.capabilities(); caps != "" {
				left += "  " + caps
			}
			status := m.health[r.Path]
			if status == "" {
				status = r.HealthStatus
			}
			switch status {
			case model.HealthWarn:
				left += "  " + s.HealthWarn.Render("▲ Warn")
			case model.HealthError:
				left += "  " + s.HealthErr.Render("✕ Err")
			}
		}
	}
	right := m.stageName()
	if m.stage.b.sha != "" && m.stage.mode == stageCommits {
		right = "Compare A↔B"
	}
	right = s.Brand.Render("[" + right + "]")
	if m.busy != "" || m.notice != "" {
		right = s.HeaderMeta.Render(clip(defaultText(m.busy, m.notice), max(1, m.width*2/5)))
	}
	if m.focus == paneWorkspaces && m.group != "" {
		left += "  " + s.FilterBadge.Render("["+terminalText(m.group)+"]")
	}
	return alignBar(left, right+" ", m.width)
}

func (m *app) footer() string {
	s, w := m.styles, m.width
	if m.searching {
		scope := []string{"Repos", "Refs", "Commits", "Files"}[m.queryIndex()]
		return alignBar(s.Brand.Render(" /["+scope+"] ")+terminalText(m.query())+s.SelectionBar.Render("█"),
			fitHints(s, []keyHint{{"Enter", "apply"}, {"Esc", "clear"}}, nil, w), w)
	}
	if m.dialog != nil {
		return " " + fitHints(s, []keyHint{{"Esc", "close"}, {"Ctrl+C", "quit"}}, nil, max(0, w-1))
	}
	var hints []keyHint
	switch {
	case m.data.op.InProgress:
		hints = []keyHint{{"C", "continue"}, {"A", "abort"}, {"E", "lazygit"}, {"f", "Fork"}, {"Tab", "inspect"}}
	case m.focus == paneWorkspaces:
		hints = []keyHint{{"j/k", "move"}, {"Enter", "open"}, {"Space", "expand"}, {"w", "worktrees"}, {"d", "dirty"}, {"g", "group"}, {"B", "batch"}, {"/", "search"}}
	case m.focus == paneRefs:
		hints = []keyHint{{"j/k", "move"}, {"Enter", "checkout"}, {"J", "jump"}, {"m", "merge"}, {"b", "rebase"}, {"n", "branch"}, {"t", "tag"}, {"v", "compare"}, {"D", "del"}}
	case m.stage.mode == stageStash:
		hints = []keyHint{{"j/k", "move"}, {"Tab", "files/diff"}, {"a", "apply"}, {"p", "pop"}, {"x", "drop"}, {"V", "split"}, {"Esc", "back"}}
	case m.stage.focus == stageDiff:
		if !m.stage.raw && (m.stage.oldPtr != nil || m.stage.newPtr != nil) {
			hints = []keyHint{{"Enter", "pull LFS file"}, {"L", "manage LFS"}, {"w", "show raw pointer"}, {"z", "zoom"}}
			break
		}
		hints = []keyHint{{"j/k", "scroll"}, {"V", "split"}, {"Enter", "load"}, {"z", "zoom"}, {"Tab", "files"}}
		if m.stage.mode == stageChanges {
			hints = append(hints[:1], []keyHint{{"{/}", "hunk"}, {"Space", "stage hunk"}, {"V", "split"}, {"c", "commit"}, {"z", "zoom"}, {"Tab", "files"}}...)
		}
	case m.stage.mode == stageChanges:
		hints = []keyHint{{"j/k", "move"}, {"Space", "stage"}, {"a", "all"}, {"u", "unstage"}, {"c", "commit"}, {"x", "discard"}, {"s", "stash"}, {"h", "hist"}, {"Tab", "diff"}}
	case m.stage.b.sha != "":
		hints = []keyHint{{"j/k", "move"}, {"Tab", "files"}, {"X", "swap A↔B"}, {"Esc", "clear compare"}, {"z", "zoom"}}
	case m.stage.focus == stageFiles:
		hints = []keyHint{{"j/k", "move"}, {"Enter", "diff"}, {"h", "hist"}, {"T", "tree/flat"}, {"i", "commit"}, {"z", "zoom"}}
	default:
		hints = []keyHint{{"j/k", "move"}, {"Tab", "files"}, {"Enter", "checkout"}, {"v", "compare"}, {"s", "sort"}, {"C", "pick"}, {"V", "revert"}, {"X", "reset"}, {"z", "zoom"}}
	}
	return " " + fitHints(s, hints, globalHints, max(0, w-2))
}

func (m *app) workspaceLines(w, h int) []string {
	if h <= 0 {
		return nil
	}
	if len(m.rows) == 0 {
		return []string{m.styles.Muted.Render(" " + defaultText(m.busy, "No matching repositories."))}
	}
	start := visibleStart(m.selected, len(m.rows), h)
	lines := make([]string, 0, h)
	for i := start; i < min(len(m.rows), start+h); i++ {
		lines = append(lines, m.workspaceRow(m.rows[i], i == m.selected, w))
	}
	return lines
}

type refRow struct {
	kind, key, name, ref, group string
	count                       int
	branch                      model.BranchInfo
	stash                       model.StashItem
}

func (m *app) refRows() []refRow {
	if m.active.target() == "" {
		return nil
	}
	d := &m.data
	rows := []refRow{{kind: "changes", name: "Local Changes", count: len(d.changes)}, {kind: "commits", name: "All Commits"}}
	addSection := func(name string, n int) {
		rows = append(rows, refRow{kind: "section", key: name, name: name, count: n})
	}
	query := strings.ToLower(m.queries[1])
	var local []model.BranchInfo
	remote := make(map[string][]model.BranchInfo)
	var order []string
	remoteCount := 0
	for _, b := range d.branches {
		if b.IsRemote {
			r := strings.TrimPrefix(b.FullRef, "refs/remotes/")
			if strings.HasSuffix(r, "/HEAD") {
				continue
			}
			name, _, _ := strings.Cut(r, "/")
			if _, exists := remote[name]; !exists {
				order = append(order, name)
			}
			remote[name] = append(remote[name], b)
			remoteCount++
		} else {
			local = append(local, b)
		}
	}
	addBranch := func(b model.BranchInfo) {
		if query != "" && !strings.Contains(strings.ToLower(b.Name), query) {
			return
		}
		rows = append(rows, refRow{kind: "branch", ref: b.FullRef, name: b.Name, branch: b})
	}
	addSection("Branches", len(local))
	if query != "" || !m.refFold["Branches"] {
		for _, b := range local {
			addBranch(b)
		}
	}
	addSection("Remotes", remoteCount)
	if query != "" || !m.refFold["Remotes"] {
		for _, name := range order {
			key := "remote:" + name
			rows = append(rows, refRow{kind: "remote", name: name, key: key, count: len(remote[name])})
			if query != "" || !m.refFold[key] {
				for _, b := range remote[name] {
					addBranch(b)
				}
			}
		}
	}
	addSection("Tags", len(d.tags))
	if query != "" || !m.refFold["Tags"] {
		for i, tag := range d.tags {
			if query == "" && !m.showTags && i >= 50 {
				rows = append(rows, refRow{kind: "more-tags", name: fmt.Sprintf("Show all %d tags…", len(d.tags))})
				break
			}
			if query == "" || strings.Contains(strings.ToLower(tag.Name), query) {
				rows = append(rows, refRow{kind: "tag", ref: "refs/tags/" + tag.Name, name: tag.Name})
			}
		}
	}
	addSection("Stashes", len(d.stashes))
	if query != "" || !m.refFold["Stashes"] {
		for _, st := range d.stashes {
			full := st.Ref + " " + st.Message
			if query == "" || strings.Contains(strings.ToLower(full), query) {
				rows = append(rows, refRow{kind: "stash", name: full, stash: st})
			}
		}
	}
	if query != "" {
		rows = slices.DeleteFunc(rows, func(row refRow) bool {
			return row.kind == "section" || row.kind == "remote" ||
				(row.kind == "commits" || row.kind == "changes") && !strings.Contains(strings.ToLower(row.name), query)
		})
	}
	return rows
}

func (m *app) refLines(rows []refRow, w, h int) []string {
	if h <= 0 {
		return nil
	}
	if len(rows) == 0 {
		message := "Select a repository to inspect refs."
		if m.active.target() != "" {
			message = "No matching refs."
		}
		return []string{m.styles.Muted.Render(" " + message)}
	}
	var lines []string
	selected := min(m.refIndex, len(rows)-1)
	start := visibleStart(selected, len(rows), h)
	for i := start; i < min(len(rows), start+h); i++ {
		r := rows[i]
		rs, mark := rowStyle(m.styles, i == selected, m.focus == paneRefs)
		label, right := terminalText(r.name), ""
		labelStyle := rs.RepoRow
		switch r.kind {
		case "section", "remote":
			fold := GlyphFoldOpen
			if m.refFold[r.key] {
				fold = GlyphFoldClosed
			}
			if r.kind == "remote" {
				fold = "  " + fold
			}
			label = fold + " " + label
			labelStyle = rs.GroupHeader
			right = rs.Muted.Render(fmt.Sprintf("(%d)", r.count))
		case "changes":
			label = "≡ " + label
			right = rs.UnstagedCount.Render(fmt.Sprint(r.count))
			if m.stage.mode == stageChanges {
				labelStyle = rs.SelectionBar
			}
		case "commits":
			label = "● " + label
			if m.stage.mode == stageCommits {
				labelStyle = rs.SelectionBar
			}
		case "branch":
			prefix := "  "
			if r.branch.IsCurrent {
				prefix = "✓ "
				labelStyle = rs.SelectionBar
			}
			label = prefix + label
			right = rs.RenderAheadBehind(r.branch.Ahead, r.branch.Behind)
		case "tag":
			label = "◇ " + label
			labelStyle = rs.RepoRow.Foreground(tuiTagFg)
			if i != selected {
				labelStyle = labelStyle.Background(tuiTagBg)
			}
			mark += rs.RowSpace.Render("  ")
		case "stash":
			label = "  ▫ " + label
		}
		lines = append(lines, alignStyled(mark+labelStyle.Render(label), right, w, rs.RowSpace))
	}
	return lines
}

type resolvedMsg struct {
	id        int
	sha, name string
	compare   bool
	err       error
}

func (m *app) refsKey(k string) tea.Cmd {
	rows := m.refRows()
	if len(rows) == 0 {
		return nil
	}
	m.refIndex = min(m.refIndex, len(rows)-1)
	if index, ok := listMove(k, m.refIndex, len(rows), m.height-4); ok {
		m.refIndex = index
		return nil
	}
	if m.busy != "" {
		return nil
	}
	r := rows[m.refIndex]
	switch k {
	case " ", "enter":
		switch r.kind {
		case "section", "remote":
			m.refFold[r.key] = !m.refFold[r.key]
		case "more-tags":
			m.showTags = true
		default:
			if k != "enter" {
				return nil
			}
			switch r.kind {
			case "changes":
				return m.showStage(stageChanges)
			case "commits":
				return m.showStage(stageCommits)
			case "branch":
				return m.checkoutBranch(r)
			case "tag":
				return m.checkoutDetached(r.ref, r.name, "Tag")
			case "stash":
				if m.stage.mode != stageStash {
					m.stage.previous = m.stage.mode
				}
				m.stage.stash = r.stash
				return m.showStage(stageStash)
			}
		}
	case "J", "v":
		if r.ref == "" {
			return nil
		}
		ctx, svc, path := m.ctx, m.svc.branch, m.active.target()
		id := m.repoLoad.id
		return func() tea.Msg {
			sha, err := svc.ResolveRefSHA(ctx, path, r.ref)
			return resolvedMsg{id: id, sha: sha, name: r.name, compare: k == "v", err: err}
		}
	case "m", "b", "M", "n", "t", "e", "D", "u", "U":
		return m.refAction(k, r)
	}
	return nil
}

func diffPushOptions(branches []model.BranchInfo) diff.PushOptions {
	for _, b := range branches {
		if b.IsCurrent {
			remote, _, _ := strings.Cut(b.Upstream, "/")
			return diff.PushOptions{Remote: remote, Branch: strings.TrimPrefix(b.FullRef, "refs/heads/")}
		}
	}
	return diff.PushOptions{}
}
