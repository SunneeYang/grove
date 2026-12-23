package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	groveapp "grove/internal/app"
	"grove/internal/config"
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

const spaceBuf = "                                                                                                                                                                                                                                                                "

func spaces(n int) string {
	if n <= 0 {
		return ""
	}
	if n <= len(spaceBuf) {
		return spaceBuf[:n]
	}
	return strings.Repeat(" ", n)
}

func cellWidth(s string) int {
	if !strings.ContainsRune(s, '\n') {
		return ansi.StringWidth(s)
	}
	w := 0
	for line := range strings.SplitSeq(s, "\n") {
		w = max(w, ansi.StringWidth(line))
	}
	return w
}

func clip(text string, width int) string {
	return ansi.Truncate(text, max(0, width), "…")
}

func fit(text string, width int) string {
	if width <= 0 {
		return ""
	}
	w := cellWidth(text)
	if w > width {
		text = ansi.Truncate(text, width, "…")
		w = cellWidth(text)
	}
	if pad := width - w; pad > 0 {
		return text + spaces(pad)
	}
	return text
}

func fitStyled(text string, width int, sp lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	w := cellWidth(text)
	if w > width {
		text = ansi.Truncate(text, width, sp.Foreground(tuiTextMuted).Render("…"))
		w = cellWidth(text)
	}
	if pad := width - w; pad > 0 {
		text += sp.Render(spaces(pad))
	}
	return text
}

func fitRightStyled(text string, width int, sp lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	w := cellWidth(text)
	if w > width {
		text = ansi.Truncate(text, width, sp.Foreground(tuiTextMuted).Render("…"))
		w = cellWidth(text)
	}
	if pad := width - w; pad > 0 {
		return sp.Render(spaces(pad)) + text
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
	sepW := cellWidth(sep)

	var tailStr string
	tailW := 0
	if len(tail) > 0 {
		parts := make([]string, 0, len(tail))
		for _, h := range tail {
			parts = append(parts, s.RenderKeyHint(h.key, h.label))
		}
		candidate := strings.Join(parts, sep)
		if w := cellWidth(candidate); w <= width {
			tailStr = candidate
			tailW = w
		}
	}

	leftBudget := width
	if tailStr != "" {
		leftBudget = width - tailW - 2
	}

	var leftParts []string
	used := 0
	for _, h := range primary {
		rendered := s.RenderKeyHint(h.key, h.label)
		w := cellWidth(rendered)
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
		return ""
	}
	if tailStr == "" {
		return leftStr
	}
	if leftStr == "" {
		return spaces(width-tailW) + tailStr
	}
	gap := max(2, width-used-tailW)
	return leftStr + spaces(gap) + tailStr
}

func (m *app) groupCounts(group string) (total, dirty int) {
	return m.groupCountsForHost(groveapp.LocalHostID, group)
}

func (m *app) groupCountsForHost(hostID, group string) (total, dirty int) {
	meta := m.hostMeta(hostID)
	for _, repo := range m.visibleHostRepos(hostID) {
		if repo.Group == group && m.matchesFiltersForHost(meta, repo) {
			total++
			if isDirty(repo) {
				dirty++
			}
		}
	}
	return total, dirty
}

func (m *app) isActiveRow(row repoRow) bool {
	if row.repo == nil || m.active.target() == "" {
		return false
	}
	if row.effectiveHostID() != m.active.effectiveHostID() {
		return false
	}
	if row.tree != nil {
		return m.active.tree != nil && row.tree.Path == m.active.tree.Path
	}
	if m.active.tree == nil {
		return row.repo.Path == m.active.repoPath()
	}
	return !m.expanded[repoStateKey(row.effectiveHostID(), row.repo.Path)] && row.repo.Path == m.active.repoPath()
}

func (m *app) workspaceRow(row repoRow, selected bool, width int) string {
	if row.isHost() {
		return m.renderHostRow(row, selected, width)
	}
	if row.isHostStatus() {
		return m.renderHostStatusRow(row, selected, width)
	}
	rs, marker := rowStyle(m.styles, selected, m.focus == paneWorkspaces)
	sp := rs.RowSpace.Render(" ")
	active := m.isActiveRow(row)
	hid := row.effectiveHostID()
	multiHost := m.hasRemoteHosts()
	nested := multiHost && m.hostScope == ""
	hostIndent := ""
	if nested {
		hostIndent = rs.RowSpace.Render(" ")
	}

	var text string
	switch {
	case row.isPinnedHeader():
		text = rs.SelectionBar.Render(GlyphPin) + sp + rs.GroupHeader.Render("Pinned") + sp + rs.Muted.Render(fmt.Sprintf("(%d)", row.count))
	case row.isHiddenHeader():
		fold := GlyphFoldClosed
		if m.hiddenDrawerOpen {
			fold = GlyphFoldOpen
		}
		text = rs.FoldGlyph.Render(fold) + sp + rs.GroupHeader.Render("Hidden") + sp + rs.Muted.Render(fmt.Sprintf("(%d)", row.count))
	case row.isHiddenItem():
		entry := row.hiddenEntry
		kind := "repo"
		if entry.IsDir {
			kind = "dir"
		}
		left := rs.RowSpace.Render("  ") + rs.Muted.Render("["+kind+"]") + sp + rs.RepoRow.Render(terminalText(entry.Label))
		if nested {
			left += sp + rs.Muted.Render("["+terminalText(m.hostDisplayName(hid))+"]")
		}
		right := ""
		if width >= 28 {
			right = rs.Muted.Render("unhide")
		}
		return alignStyled(marker+left, right, width, rs.RowSpace)
	case row.repo == nil:
		foldKey := groupFoldKey(hid, row.group)
		fold := GlyphFoldOpen
		if m.folded[foldKey] {
			fold = GlyphFoldClosed
		}
		total, dirty := m.groupCountsForHost(hid, row.group)
		count := rs.Muted.Render(fmt.Sprintf("(%d)", total))
		if m.folded[foldKey] && dirty > 0 {
			count = rs.Muted.Render(fmt.Sprintf("(%d · ", total)) + rs.UnstagedCount.Render(fmt.Sprintf("%d dirty", dirty)) + rs.Muted.Render(")")
		}
		text = hostIndent + rs.FoldGlyph.Render(fold) + sp + rs.GroupHeader.Render(terminalText(row.group)) + sp + count
	case row.tree != nil:
		prefix := hostIndent + rs.RowSpace.Render("  ") + rs.RenderWorktreeRail(row.last) + sp
		avail := max(0, width-cellWidth(marker+prefix)-1)
		treeStyles := rs
		if active {
			treeStyles.Branch = rs.SelectionBar
		}
		text = prefix + treeStyles.treeStatusFit(*row.tree, avail)
	default:
		repo := row.repo
		repoKey := repoStateKey(hid, repo.Path)
		var prefix string
		if row.pinned {
			prefix = rs.SelectionBar.Render(GlyphPin) + sp
		} else {
			fold := " "
			if repoHasWorktrees(*repo) {
				fold = GlyphFoldClosed
				if m.expanded[repoKey] {
					fold = GlyphFoldOpen
				}
			}
			prefix = hostIndent + rs.FoldGlyph.Render(fold) + sp
		}
		status := m.health[repoKey]
		if status == "" {
			status = repo.HealthStatus
		}
		var health string
		if status == model.HealthWarn || status == model.HealthError {
			health = sp + rs.RenderHealthDot(status)
		}
		rowW := max(0, width-cellWidth(health))
		counts := rs.RenderGitStatus(repo.StagedCount, repo.UnstagedCount, repo.UntrackedCount)
		upstream := rs.RenderAheadBehind(repo.Ahead, repo.Behind)
		trees := ""
		if !row.pinned {
			trees = rs.RenderWorktreeBadge(repo.WorktreeCount)
		}
		nameStyle := rs.RepoName
		if active {
			nameStyle = rs.SelectionBar
		}
		nameLabel := terminalText(repo.Name)
		if row.pinned && nested {
			nameLabel += " [" + terminalText(m.hostDisplayName(hid)) + "]"
		}
		name := nameStyle.Render(nameLabel)
		branch := rs.renderBranch(repo.Branch, repo.Detached, repo.HeadSHA)
		available := rowW - cellWidth(marker+prefix) - 1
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
			telemetry := make([]string, 0, 3)
			for _, part := range []string{counts, upstream, trees} {
				if part != "" {
					telemetry = append(telemetry, part)
				}
			}
			text = prefix + alignStyled(name+sp+branch, strings.Join(telemetry, sp), max(0, available), rs.RowSpace)
		}
		return fitStyled(marker+text, rowW, rs.RowSpace) + health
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
		if maxWidth > 0 {
			badges = append(badges, s.UnstagedCount.Render("●"))
		} else {
			badges = append(badges, s.UnstagedCount.Render("● dirty"))
		}
	}
	if tree.IsMerged && !tree.IsMain {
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
		branchBudget := maxWidth - cellWidth(badgeStr) - 2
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

func clamp(n, low, high int) int { return max(low, min(high, n)) }

func alignBar(left, right string, w int) string {
	return alignStyled(left, right, w, lipgloss.NewStyle())
}

func alignStyled(left, right string, w int, style lipgloss.Style) string {
	if right == "" {
		return fitStyled(left, w, style)
	}
	rw := cellWidth(right)
	if rw >= w {
		return fitStyled(left, w, style)
	}
	return fitStyled(left, w-rw-1, style) + style.Render(" ") + right
}

func fillLines(lines []string, w, h int) []string {
	if h <= 0 {
		return nil
	}
	result := make([]string, h)
	blank := spaces(w)
	for i := range result {
		if i < len(lines) {
			result[i] = fit(lines[i], w)
		} else {
			result[i] = blank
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
	marker := "▌"
	if lipgloss.ColorProfile() == termenv.Ascii {
		marker = "▏"
	}
	return s, s.SelectionBarDim.Render(marker) + s.RowSpace.Render(" ")
}

func (m *app) View() string {
	w, h := m.width, m.height
	lines := []string{fit(m.topBar(), w)}
	if h > 1 {
		if h > 2 {
			lines = append(lines, fillLines(strings.Split(m.cockpit(), "\n"), w, h-2)...)
		}
		lines = append(lines, fit(m.footer(), w))
	}
	base := strings.Join(lines, "\n")
	if m.dialog == nil || h < 3 {
		return base
	}
	dim := lipgloss.NewStyle().Foreground(tuiBackdropFg).Background(tuiBackdropBg)
	return compositeModal(base, m.dialogView(w, h), w, h, dim)
}

func compositeModal(base, modal string, w, h int, dimStyle lipgloss.Style) string {
	if w < 1 || h < 1 {
		return ""
	}
	baseLines := strings.Split(ansi.Strip(base), "\n")
	var modalLines []string
	if modal != "" {
		modalLines = strings.Split(modal, "\n")
	}
	modalW := min(w, cellWidth(modal))
	top, left := max(0, (h-len(modalLines))/2), (w-modalW)/2
	out := make([]string, h)
	for y := range out {
		plain := ""
		if y < len(baseLines) {
			plain = ansi.Truncate(terminalText(baseLines[y]), w, "")
		}
		plain = fit(plain, w)
		if y < top || y >= top+len(modalLines) {
			out[y] = dimStyle.Render(plain)
			continue
		}
		middle := fit(modalLines[y-top], modalW)
		leftText := ansi.Truncate(plain, left, "")
		rightW := w - left - modalW
		end := left + modalW
		rightText := ansi.TruncateLeft(plain, end, "")
		// TruncateLeft retains a cluster that straddles its boundary.
		rw := cellWidth(rightText)
		for rw > rightW {
			end++
			rightText = ansi.TruncateLeft(plain, end, "")
			rw = cellWidth(rightText)
		}
		leftText += spaces(left - cellWidth(leftText))
		rightText = spaces(rightW-rw) + rightText
		out[y] = dimStyle.Render(leftText) + middle + dimStyle.Render(rightText)
	}
	return strings.Join(out, "\n")
}

func (m *app) cockpit() string {
	layout := m.layoutRects()
	var panes []string
	for p, r := range layout.panes {
		if r.w > 0 && r.h > 0 {
			panes = append(panes, m.renderPane(paneFocus(p), r.w, r.h, layout.rail && paneFocus(p) == m.rail, m.width < narrowWidth))
		}
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, panes...)
}

func (m *app) activeRemoteHostBadge() string {
	if m.active.repo == nil {
		return ""
	}
	return m.hostBadgeInline(m.active.effectiveHostID())
}

func (m *app) renderPane(p paneFocus, w, h int, rail, crumb bool) string {
	var left, leftSuffix, right, bottom string
	var lines, workspaceTags []string
	focused := m.focus == p
	switch p {
	case paneWorkspaces:
		repos, dirty := 0, 0
		if !m.hasRemoteHosts() {
			for _, repo := range m.visibleHostRepos(groveapp.LocalHostID) {
				if m.matchesFilters(repo) {
					repos++
					if isDirty(repo) {
						dirty++
					}
				}
			}
		} else if m.hostScope != "" {
			repos, dirty = m.hostRepoCounts(m.hostScope)
		} else {
			for _, snap := range m.allHostSnapshots() {
				t, d := m.hostRepoCounts(snap.Meta.ID)
				repos += t
				dirty += d
			}
		}
		counts := m.styles.Muted.Render(fmt.Sprintf("%d", repos))
		if dirty > 0 {
			counts += " " + m.styles.UnstagedCount.Render(fmt.Sprintf("●%d", dirty))
		}
		if m.hasRemoteHosts() && !rail && !crumb {
			left = "Repos"
			// Append separated counts when wide enough to keep >=11 cells for the right host-scope badge.
			if w-9-len("[1] Repos")-(cellWidth(counts)+1) >= 11 {
				leftSuffix = " " + counts
			}
		} else {
			left = "Workspaces"
			leftSuffix = " " + counts
		}
		if m.repoSortMode() == config.RepoSortActive {
			workspaceTags = append(workspaceTags, "[Active]")
		}
		if m.group != "" {
			workspaceTags = append(workspaceTags, "["+terminalText(m.group)+"]")
		}
		if m.dirtyOnly {
			workspaceTags = append(workspaceTags, "[Dirty]")
		}
		if m.multiOnly {
			workspaceTags = append(workspaceTags, "[WT]")
		}
		if m.queries[0] != "" {
			workspaceTags = append(workspaceTags, "/"+terminalText(m.queries[0]))
		}
		if len(m.rows) > 0 {
			bottom = fmt.Sprintf("%d/%d", m.selected+1, len(m.rows))
		}
		lines = m.workspaceLines(w-2, h-2)
	case paneRefs:
		left = "Refs"
		if hb := m.activeRemoteHostBadge(); hb != "" {
			leftSuffix = " " + hb
		}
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
	} else if p == paneStage {
		right = m.stageTitleStyledRight(focused)
	} else {
		right = rightStyle.Render(right)
	}
	if rail {
		left = m.paneBadge(paneWorkspaces, false) + " " + paneTitleStyle(m.focus == paneWorkspaces).Render("Repos") +
			m.styles.TabInactive.Render(" │ ") + m.paneBadge(paneRefs, false) + " " + paneTitleStyle(m.focus == paneRefs).Render("Refs")
		right = ""
		if p == paneRefs {
			if hb := m.activeRemoteHostBadge(); hb != "" {
				right = hb
			}
		} else if p == paneWorkspaces && m.hasRemoteHosts() && m.hostScope != "" {
			scopeStyle := m.styles.FilterBadge
			if m.isRemoteHost(m.hostScope) {
				scopeStyle = m.styles.HostRemoteBadge
			}
			right = scopeStyle.Render("[@" + terminalText(m.hostDisplayName(m.hostScope)) + "]")
		}
	} else if crumb {
		labels := []string{"Repos", "Refs", "Stage"}
		labels[p] = left
		crumbs := make([]string, 3)
		for i, label := range labels {
			pane := paneFocus(i)
			title := ""
			if label != "" {
				title = " " + paneTitleStyle(m.focus == pane).Render(label)
			}
			crumbs[i] = m.paneBadge(pane, true) + title
			if pane == p && leftSuffix != "" {
				crumbs[i] += leftSuffix
			}
		}
		left = strings.Join(crumbs, m.styles.TabInactive.Render(" › "))
	} else {
		title := ""
		if left != "" {
			title = " " + paneTitleStyle(focused).Render(left)
		}
		left = m.paneBadge(p, focused && lipgloss.ColorProfile() == termenv.Ascii) + title + leftSuffix
		if p == paneStage {
			left += m.stageCompanionTab()
		}
	}
	if p == paneWorkspaces && !rail && !m.zoom {
		maxRight := w - 9 - cellWidth(left)
		var tags []string
		used := 0
		if badge := m.hostScopeBadge(maxRight); badge != "" {
			styledBadge := rightStyle.Render(badge)
			if m.hostScope != "" && m.isRemoteHost(m.hostScope) {
				styledBadge = m.styles.HostRemoteBadge.Render(badge)
			}
			tags = append(tags, styledBadge)
			used = cellWidth(badge)
		}
		for _, tag := range workspaceTags {
			need := cellWidth(tag)
			if len(tags) > 0 {
				need++
			}
			if used+need > maxRight {
				break
			}
			tags = append(tags, rightStyle.Render(tag))
			used += need
		}
		right = strings.Join(tags, " ")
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
		if hb := m.hostBadgeInline(m.active.effectiveHostID()); hb != "" {
			left += "  " + hb
		}
		name := terminalText(r.Name)
		if m.width >= narrowWidth && r.Group != "" {
			name = terminalText(r.Group) + " / " + name
		}
		branchName, head, detached := r.Branch, r.HeadSHA, r.Detached
		if t := m.active.tree; t != nil {
			branchName, head, detached = t.Branch, t.HeadSHA, t.IsDetached
		}
		left += "  " + s.RepoName.Render(name) + s.Muted.Render(" › ") + s.renderBranch(branchName, detached, head)
		if m.active.tree != nil && !m.active.tree.IsMain {
			left += " " + s.WorktreeBadge.Render("[wt]")
		}
		if op := m.data.op; op.InProgress || op.HasConflicts {
			kind := strings.ToUpper(string(op.Kind))
			if op.InProgress && len(op.ConflictFiles) == 0 && !op.HasConflicts {
				label := "✓ " + kind + " READY"
				if m.data.progress.Total > 0 {
					label += fmt.Sprintf(" %d/%d", m.data.progress.Step, m.data.progress.Total)
				}
				left += "  " + lipgloss.NewStyle().Foreground(tuiHealthOK).Background(tuiAddedBg).Bold(true).Render(" "+label+" ")
			} else {
				label := "▲ CONFLICT"
				if op.InProgress && kind != "" {
					label = "▲ CONFLICT: " + kind
				}
				if op.InProgress && m.data.progress.Total > 0 {
					label += fmt.Sprintf(" %d/%d", m.data.progress.Step, m.data.progress.Total)
				} else if len(op.ConflictFiles) > 0 {
					label += fmt.Sprintf(" (%d)", len(op.ConflictFiles))
				}
				left += "  " + lipgloss.NewStyle().Foreground(tuiConflictFg).Background(tuiConflictBg).Bold(true).Render(" "+label+" ")
			}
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
			status := m.health[repoStateKey(m.active.effectiveHostID(), r.Path)]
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
	if m.focus == paneWorkspaces {
		if badge := m.hostScopeBadge(14); badge != "" {
			scopeStyle := s.FilterBadge
			if m.hostScope != "" && m.isRemoteHost(m.hostScope) {
				scopeStyle = s.HostRemoteBadge
			}
			left += "  " + scopeStyle.Render(badge)
		}
	}
	if m.focus == paneWorkspaces && m.repoSortMode() == config.RepoSortActive {
		left += "  " + s.FilterBadge.Render("[Active]")
	}
	if m.focus == paneWorkspaces && m.group != "" {
		left += "  " + s.FilterBadge.Render("["+terminalText(m.group)+"]")
	}
	right := m.statusSlot() + " "
	if updateBadge := m.topBarUpdateBadge(); updateBadge != "" {
		right = updateBadge + "  " + right
	}
	if remoteBadge := m.topBarRemoteBadge(); remoteBadge != "" {
		right = remoteBadge + "  " + right
	}
	return onSurface(alignBar(left, right, m.width), tuiBgPane)
}

func (m *app) footer() string {
	s, w := m.styles, m.width
	if m.searching {
		scope := []string{"Repos", "Refs", "Commits", "Files"}[m.queryIndex()]
		if m.semanticSearch() {
			scope = "Semantic"
		} else if m.diffSearch() {
			scope = "Diff"
		}
		return onSurface(alignBar(s.Brand.Render(" /["+scope+"] ")+terminalText(m.query())+s.SelectionBar.Render("█"),
			fitHints(s, []keyHint{{"Enter", "apply"}, {"Esc", "clear"}}, nil, w), w), tuiBgPane)
	}
	var hints []keyHint
	switch {
	case m.data.op.InProgress || m.data.op.HasConflicts:
		if m.data.op.InProgress {
			if !m.data.op.HasConflicts && len(m.data.op.ConflictFiles) == 0 {
				hints = append(hints, keyHint{"C", "continue"})
			}
			if m.canSkipOperation() {
				hints = append(hints, keyHint{"K", "skip"})
			}
			hints = append(hints, keyHint{"A", "abort"})
		}
		if m.data.op.HasConflicts {
			hints = append(hints, keyHint{"m", "ours"}, keyHint{"t", "theirs"}, keyHint{"Space", "resolve"})
			if m.showConflictView() && m.canShowConflictTwoWay() {
				hints = append(hints, keyHint{"v", "2-way/summary"})
			}
		}
		hints = append(hints, keyHint{"E", "lazygit"}, keyHint{"o", m.openInLabel()}, keyHint{"Tab", "inspect"})
	case m.focus == paneWorkspaces:
		cur := m.current()
		switch {
		case cur.isHost() || cur.isHostStatus():
			hints = []keyHint{{"j/k", "move"}, {"Enter/Space", "fold"}, {"r", "refresh host"}, {"R", "reconnect"}, {"@", "scope"}, {"/", "search"}}
		case cur.isHiddenHeader():
			hints = []keyHint{{"j/k", "move"}, {"Enter/Space", "toggle hidden"}, {"/", "search"}}
		case cur.isHiddenItem():
			hints = []keyHint{{"j/k", "move"}, {"Enter/Space", "unhide"}, {"/", "search"}}
		default:
			hints = []keyHint{{"j/k", "move"}, {"Enter", "open"}, {"Space", "expand"}, {"*", "pin"}, {"s", "sort"}, {"x", "hide"}, {"-/+", "fold all"}}
			if m.hasRemoteHosts() {
				hints = append(hints, keyHint{"@", "scope"})
			}
			hints = append(hints, keyHint{"w", "worktrees"}, keyHint{"d", "dirty"}, keyHint{"g", "group"}, keyHint{"f", "fetch"}, keyHint{"B", "batch"}, keyHint{"/", "search"})
		}
	case m.focus == paneRefs:
		hints = []keyHint{{"j/k", "move"}, {"Space", "checkout"}, {"Enter", "jump"}, {"M", "merge"}, {"r", "rebase"}, {"f", "ff"}, {"n", "branch"}, {"T", "tag"}, {"R", "rename"}, {"d", "del"}}
	case m.stage.focus == stageDiff:
		hints = m.diffHints()
	case m.stage.mode == stageStash:
		hints = []keyHint{{"j/k", "move"}, {"Tab", "files/diff"}, {"Space", "apply"}, {"g", "pop"}, {"d", "drop"}, {"Esc", "back"}}
	case m.stage.mode == stageChanges:
		hints = []keyHint{{"j/k", "move"}, {"Space", "stage"}, {"a", "all"}, {"c", "commit"}, {"A", "amend"}, {"d", "discard"}, {"D", "discard all"}, {"s", "stash"}, {"`", "tree"}, {"Tab", "diff"}}
	case m.stage.b.sha != "":
		hints = []keyHint{{"j/k", "move"}, {"Enter", "files"}, {"X", "swap A↔B"}, {"Esc", "clear compare"}, {"z", "zoom"}}
	case m.stage.focus == stageFiles:
		hints = []keyHint{{"j/k", "move"}, {"Enter", "diff"}, {"h", "hist"}, {"`", "tree/flat"}, {"i", "commit"}, {"z", "zoom"}}
	default:
		hints = []keyHint{{"j/k", "move"}, {"Enter", "files"}, {"Space", "checkout"}, {"v", "compare"}, {"g", "reset"}, {"C", "pick"}, {"t", "revert"}, {"T", "tag"}, {"s", "sort"}, {"z", "zoom"}}
	}
	tail := []keyHint{{"^K", "palette"}, {",", "settings"}, {"?", "help"}, {"q", "quit"}}
	if w < 120 {
		tail = []keyHint{{"^K", "cmd"}, {",", "prefs"}, {"?", "help"}, {"q", "quit"}}
	}
	if w < narrowWidth {
		tail = []keyHint{{":", "cmd"}, {",", "prefs"}, {"?", ""}, {"q", ""}}
	}
	for len(tail) > 2 && cellWidth(fitHints(s, nil, tail, max(0, w-2))) == 0 {
		tail = tail[1:]
	}
	return onSurface(fit(" "+fitHints(s, hints, tail, max(0, w-2)), w), tuiBgPane)
}

func (m *app) diffHints() []keyHint {
	s := &m.stage
	switch {
	case s.mode == stageCommits && s.metadata && s.b.sha == "":
		return []keyHint{{"j/k", "scroll"}, {"y", "copy SHA"}, {"i", "changes"}, {"Tab", "graph"}}
	case s.isLFS():
		if s.raw {
			return []keyHint{{"j/k", "scroll"}, {"w", "pointer card"}, {"Tab", "files"}}
		}
		return []keyHint{{"Enter", "pull LFS file"}, {"L", "manage LFS"}, {"w", "show raw pointer"}, {"z", "zoom"}}
	case s.showSemantic():
		return []keyHint{{"j/k", "key"}, {"/", "filter"}, {"Enter", "jump"}, {"y", "copy path"}, {"t", "text"}}
	case s.showTable():
		hints := []keyHint{{"j/k", "row"}, {"←/→", "cols"}, {"{/}", "sheet"}, {"d", "changed"}, {"f", "format"}, {"K", "key"}, {"Enter", "full cell"}, {"y", "copy"}}
		if s.hasRawTable() {
			hints = append(hints, keyHint{"t", "raw"})
		}
		return hints
	case s.showImage():
		mode := "pixel diff"
		if s.pixelDiff {
			mode = "side-by-side"
		}
		return []keyHint{{"v", mode}, {"o", "open in"}, {"z", "zoom"}, {"Tab", "files"}}
	case s.patch.TooLarge || s.patch.Truncated:
		return []keyHint{{"Enter", "load diff"}, {"o", "open in"}, {"Tab", "files"}}
	case s.movesOpen:
		return []keyHint{{"j/k", "select move"}, {"Enter", "compare"}, {"m", "close drawer"}, {"Tab", "files"}}
	}
	hints := []keyHint{{"j/k", "scroll"}, {"{/}", "hunk"}}
	if s.mode == stageChanges && len(s.visibleHunks) > 0 {
		f, _ := s.file()
		if f.Staged {
			hints = append(hints, keyHint{"Space", "unstage hunk"})
		} else {
			hints = append(hints, keyHint{"Space", "stage hunk"})
			if f.Status != "?" {
				hints = append(hints, keyHint{"d", "discard hunk"})
			}
		}
	}
	if s.diffQuery != "" {
		hints = append(hints, keyHint{"n/N", "match"}, keyHint{"Esc", "clear"})
	} else {
		hints = append(hints, keyHint{"/", "find"})
	}
	if len(s.visibleHunks) > 0 {
		hints = append(hints, keyHint{"y", "copy"})
	}
	if s.hasRawTable() {
		hints = append(hints, keyHint{"t", "table"})
	} else if s.hasSemantic() {
		hints = append(hints, keyHint{"t", "semantic"})
	}
	if st := s.patch.Structure; st != nil && st.Mode == "structural" {
		hints = append(hints, keyHint{"f", "fmt"}, keyHint{"I", "cmt"})
	}
	hints = append(hints, keyHint{"w", "ws"})
	if len(s.moves()) > 0 {
		hints = append(hints, keyHint{"m", "moved"})
	}
	if len(s.activeGaps()) > 0 || len(s.expandedGaps) > 0 || s.fullFile {
		hints = append(hints, keyHint{"e/+/-", "context"})
	}
	return append(hints, keyHint{"V", "split"}, keyHint{"←/→", "pan"}, keyHint{"^", "reset"}, keyHint{"z", "zoom"}, keyHint{"Tab", "files"})
}

func (m *app) workspaceLines(w, h int) []string {
	if h <= 0 {
		return nil
	}
	if len(m.rows) == 0 {
		return []string{m.styles.Muted.Render(" " + defaultText(m.busy, "No matching repositories."))}
	}
	start := m.listStart(viewportRepos, m.selected, len(m.rows), h)
	lines := make([]string, 0, h)
	for i := start; i < min(len(m.rows), start+h); i++ {
		lines = append(lines, m.workspaceRow(m.rows[i], i == m.selected, w))
	}
	return lines
}

type refRow struct {
	kind, key, name, display, ref, group string
	count, depth                         int
	branch                               model.BranchInfo
	stash                                model.StashItem
}

type refRowsCache struct {
	valid       bool
	target      string
	query       string
	showTags    bool
	branchesPtr *model.BranchInfo
	branchesLen int
	tagsPtr     *model.TagInfo
	tagsLen     int
	stashesPtr  *model.StashItem
	stashesLen  int
	changesPtr  *model.FileChange
	changesLen  int
	refFold     map[string]bool
	rows        []refRow
}

func sliceHead[T any](s []T) (*T, int) {
	if len(s) == 0 {
		return nil, 0
	}
	return &s[0], len(s)
}

func appendBranchTreeRows(rows []refRow, branches []model.BranchInfo, prefix, keyPrefix string, baseDepth int, query string, folded map[string]bool) []refRow {
	for _, row := range groveapp.BuildBranchTreeRows(branches, prefix, keyPrefix, baseDepth, query, folded, true) {
		if row.IsDir {
			rows = append(rows, refRow{kind: "branch-dir", key: row.Key, name: row.Label, count: row.Count, depth: row.Depth})
			continue
		}
		rows = append(rows, refRow{
			kind: "branch", ref: row.Key, name: row.Branch.Name,
			display: row.Label, depth: row.Depth, branch: row.Branch,
		})
	}
	return rows
}

func (m *app) refRows() []refRow {
	target := m.active.target()
	if target == "" {
		return nil
	}
	cacheTarget := repoStateKey(m.activeHostID(), target)
	d := &m.data
	bPtr, bLen := sliceHead(d.branches)
	tPtr, tLen := sliceHead(d.tags)
	sPtr, sLen := sliceHead(d.stashes)
	cPtr, cLen := sliceHead(d.changes)
	c := &m.refCache
	if c.valid &&
		c.target == cacheTarget &&
		c.query == m.queries[1] &&
		c.showTags == m.showTags &&
		c.branchesPtr == bPtr && c.branchesLen == bLen &&
		c.tagsPtr == tPtr && c.tagsLen == tLen &&
		c.stashesPtr == sPtr && c.stashesLen == sLen &&
		c.changesPtr == cPtr && c.changesLen == cLen &&
		maps.Equal(c.refFold, m.refFold) {
		return c.rows
	}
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
	addSection("Branches", len(local))
	if query != "" || !m.refFold["Branches"] {
		rows = appendBranchTreeRows(rows, local, "", "branch-dir:", 0, query, m.refFold)
	}
	addSection("Remotes", remoteCount)
	if query != "" || !m.refFold["Remotes"] {
		for _, name := range order {
			key := "remote:" + name
			rows = append(rows, refRow{kind: "remote", name: name, key: key, count: len(remote[name])})
			if query != "" || !m.refFold[key] {
				rows = appendBranchTreeRows(rows, remote[name], name+"/", "remote-dir:"+name+":", 1, query, m.refFold)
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
			return row.kind == "section" || row.kind == "remote" || row.kind == "branch-dir" ||
				(row.kind == "commits" || row.kind == "changes") && !strings.Contains(strings.ToLower(row.name), query)
		})
	}
	var foldSnap map[string]bool
	if len(m.refFold) > 0 {
		foldSnap = maps.Clone(m.refFold)
	}
	*c = refRowsCache{
		valid:       true,
		target:      cacheTarget,
		query:       m.queries[1],
		showTags:    m.showTags,
		branchesPtr: bPtr, branchesLen: bLen,
		tagsPtr: tPtr, tagsLen: tLen,
		stashesPtr: sPtr, stashesLen: sLen,
		changesPtr: cPtr, changesLen: cLen,
		refFold: foldSnap,
		rows:    rows,
	}
	return rows
}

func (m *app) refLines(rows []refRow, w, h int) []string {
	if h <= 0 {
		return nil
	}
	if len(rows) == 0 {
		message := "Open a repository."
		if m.active.target() != "" {
			message = "No matching refs."
		}
		return []string{m.styles.Muted.Render(" " + message)}
	}
	var lines []string
	selected := min(m.refIndex, len(rows)-1)
	start := m.listStart(viewportRefs, selected, len(rows), h)
	for i := start; i < min(len(rows), start+h); i++ {
		r := rows[i]
		rs, mark := rowStyle(m.styles, i == selected, m.focus == paneRefs)
		label, right := terminalText(r.name), ""
		labelStyle := rs.RepoRow
		switch r.kind {
		case "section", "remote", "branch-dir":
			fold := GlyphFoldOpen
			if m.refFold[r.key] {
				fold = GlyphFoldClosed
			}
			indent := ""
			switch r.kind {
			case "remote":
				indent = "  "
			case "branch-dir":
				indent = strings.Repeat("  ", r.depth+1)
			}
			label = indent + fold + " " + label
			labelStyle = rs.GroupHeader
			right = rs.Muted.Render(fmt.Sprintf("(%d)", r.count))
		case "changes":
			label = "≡ " + label
			if r.count > 0 {
				right = rs.UnstagedCount.Render(fmt.Sprint(r.count))
			}
			if m.stage.mode == stageChanges {
				labelStyle = rs.SelectionBar
			}
		case "commits":
			label = "● " + label
			if m.stage.mode == stageCommits {
				labelStyle = rs.SelectionBar
			}
		case "branch":
			display := terminalText(defaultText(r.display, r.name))
			indent := strings.Repeat("  ", r.depth)
			prefix := indent + "  "
			if r.branch.IsCurrent {
				prefix = indent + "✓ "
				labelStyle = rs.SelectionBar
			}
			label = prefix + display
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
	if m.activeBusy() != "" {
		return nil
	}
	r := rows[m.refIndex]
	switch k {
	case " ", "enter":
		switch r.kind {
		case "section", "remote", "branch-dir":
			m.refFold[r.key] = !m.refFold[r.key]
		case "more-tags":
			m.showTags = true
		case "changes":
			return m.showStage(stageChanges)
		case "commits":
			return m.showStage(stageCommits)
		case "branch":
			if k == " " {
				return m.checkoutBranch(r)
			}
			return m.resolveRef(r, false)
		case "tag":
			if k == " " {
				return m.checkoutDetached(r.ref, r.name, "Tag")
			}
			return m.resolveRef(r, false)
		case "stash":
			if k == " " {
				return m.applyStash("apply", r.stash)
			}
			if m.stage.mode != stageStash {
				m.stage.previous = m.stage.mode
			}
			m.stage.stash = r.stash
			return m.showStage(stageStash)
		}
	case "y":
		switch r.kind {
		case "branch", "tag":
			return m.copyText(r.name, "ref "+r.name)
		case "stash":
			return m.copyText(r.stash.Ref, r.stash.Ref)
		}
	case "J", "v":
		return m.resolveRef(r, k == "v")
	case "M", "r", "f", "n", "T", "R", "d", "g", "P", "U":
		return m.refAction(k, r)
	}
	return nil
}

func (m *app) resolveRef(r refRow, compare bool) tea.Cmd {
	if r.ref == "" {
		return nil
	}
	activeSvc := m.activeServices()
	if activeSvc == nil || activeSvc.Branch == nil {
		return nil
	}
	ctx, svc, path := m.ctx, activeSvc.Branch, m.active.target()
	id := m.repoLoad.id
	return func() tea.Msg {
		sha, err := svc.ResolveRefSHA(ctx, path, r.ref)
		return resolvedMsg{id: id, sha: sha, name: r.name, compare: compare, err: err}
	}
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
