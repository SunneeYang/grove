package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"grove/internal/core/model"
)

const splitWidth = 110

func (s Styles) renderBranch(branch string, detached bool, head string) string {
	if detached {
		return s.BranchDetached.Render("@" + head[:min(8, len(head))])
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

func (m *app) View() string {
	header := m.header()
	s := m.styles
	if m.height < 5 {
		return strings.Join(header[:min(m.height, len(header))], "\n")
	}
	rule := s.HeaderRule.Render(strings.Repeat("─", m.width))
	height := m.bodyHeight()
	var body string
	switch {
	case m.dialog != nil:
		body = m.dialogView(m.width, height)
	case m.width >= splitWidth:
		left := max(54, m.width*52/100)
		repos := m.workspaceView(left, height)
		preview := m.previewView(m.width-left-1, height)
		divider := s.PaneDivider
		if m.focusDiff {
			divider = s.PaneDividerActive
		}
		divCol := strings.Repeat(divider.Render(GlyphPaneDivider)+"\n", height-1) + divider.Render(GlyphPaneDivider)
		body = lipgloss.JoinHorizontal(lipgloss.Top, repos, divCol, preview)
	case m.focusDiff:
		body = m.previewView(m.width, height)
	default:
		body = m.workspaceView(m.width, height)
	}
	header = append(header, rule, body, rule, m.footer())
	return strings.Join(header, "\n")
}

func (m *app) bodyHeight() int {
	return max(1, m.height-len(m.header())-3)
}

func (m *app) header() []string {
	s := m.styles
	tabs := []string{s.Brand.Render("◆ grove")}
	for index, group := range append([]string{""}, m.groups[:min(9, len(m.groups))]...) {
		label := fmt.Sprintf("%d:%s", index, terminalText(defaultText(group, "All")))
		if group == m.group {
			tabs = append(tabs, s.TabActive.Render(label))
		} else {
			tabs = append(tabs, s.TabInactive.Render(label))
		}
	}
	var repos, dirty, trees int
	for _, repo := range m.repos {
		if inGroup(m.group, repo.Group) {
			repos++
			trees += repo.WorktreeCount
			if isDirty(repo) {
				dirty++
			}
		}
	}
	dirtyText := s.HeaderMeta.Render(fmt.Sprintf("%d dirty", dirty))
	if dirty > 0 {
		dirtyText = s.UnstagedCount.Render(fmt.Sprintf("%d dirty", dirty))
	}
	sep := s.KeyHintSep.Render(" · ")
	meta := s.HeaderMeta.Render(fmt.Sprintf("%d repos", repos)) + sep + dirtyText
	if trees > repos {
		meta += sep + s.WorktreeBadge.Render(fmt.Sprintf("%d wt", trees))
	} else {
		meta += sep + s.HeaderMeta.Render(fmt.Sprintf("%d wt", trees))
	}
	if m.group != "" && !containsGroup(m.groups, m.group) {
		meta += " " + s.FilterBadge.Render("["+terminalText(m.group)+"]")
	}
	if m.dirtyOnly {
		meta += " " + s.FilterBadge.Render("[Dirty]")
	}
	if m.query != "" {
		meta += " " + s.FilterBadge.Render("[/"+terminalText(m.query)+"]")
	}
	left, right := strings.Join(tabs, "  "), meta
	if m.busy != "" {
		right += sep + s.FilterBadge.Render(m.busy)
	} else if m.notice != "" {
		right += sep + s.HeaderMeta.Render(m.notice)
	}
	margin := ""
	if m.width >= 20 {
		margin = " "
	}
	inner := m.width - 2*len(margin)
	if space := inner - lipgloss.Width(left) - lipgloss.Width(right); space >= 2 {
		return []string{margin + left + strings.Repeat(" ", space) + right + margin}
	}
	if m.height <= 5 {
		return []string{clip(margin+left+"  "+right, m.width)}
	}
	return []string{margin + clip(left, inner), margin + clip(right, inner)}
}

func containsGroup(groups []string, group string) bool {
	for _, value := range groups[:min(9, len(groups))] {
		if value == group {
			return true
		}
	}
	return false
}

type keyHint struct{ key, label string }

var listHints = []keyHint{
	{"j/k", "move"}, {"Tab", "diff"}, {"Enter", "lazygit"}, {"Space", "expand"},
	{"/", "search"}, {"d", "dirty"}, {"w", "worktrees"}, {"H", "health"},
	{"F", "fetch"}, {"r", "refresh"}, {"f", "Fork"}, {"o", "Cursor"}, {"0–9", "group"},
}
var diffHints = []keyHint{
	{"j/k", "scroll"}, {"n/p", "file"}, {"s", "stage"}, {"c", "commit"}, {"L", "load diff"}, {"Tab", "repos"},
}
var globalHints = []keyHint{{"?", "help"}, {"q", "quit"}}

func (m *app) footer() string {
	s := m.styles
	margin := ""
	if m.width >= 20 {
		margin = " "
	}
	inner := max(1, m.width-2*len(margin))
	if m.searching {
		prompt := s.FilterBadge.Render("/ filter ") + terminalText(m.query) + s.SelectionBar.Render("█")
		hint := s.RenderKeyHint("Enter", "apply") + s.KeyHintSep.Render(" · ") + s.RenderKeyHint("Esc", "clear")
		if space := inner - lipgloss.Width(prompt) - lipgloss.Width(hint); space >= 2 {
			return margin + prompt + strings.Repeat(" ", space) + hint
		}
		return margin + clip(prompt, inner)
	}
	if m.dialog != nil {
		hints := []keyHint{{"Esc", "close"}, {"Ctrl+C", "quit"}}
		return margin + fitHints(s, hints, nil, inner)
	}
	hints := listHints
	if m.focusDiff {
		hints = diffHints
	}
	return margin + fitHints(s, hints, globalHints, inner)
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

func (m *app) workspaceView(width, height int) string {
	if len(m.rows) == 0 {
		notice := "No matching repositories."
		if m.busy != "" {
			notice = m.busy
		}
		return pane([]string{" " + m.styles.Muted.Render(notice)}, width, height)
	}
	start := visibleStart(m.selected, len(m.rows), height)
	lines := make([]string, 0, height)
	for i := start; i < min(len(m.rows), start+height); i++ {
		lines = append(lines, m.workspaceRow(m.rows[i], i == m.selected, width))
	}
	return pane(lines, width, height)
}

func (m *app) workspaceRow(row repoRow, selected bool, width int) string {
	rs := m.styles
	if selected {
		rs = rs.WithRowBg(tuiSelectedBg)
	}
	sp := rs.RowSpace.Render(" ")
	marker := sp
	if selected {
		if m.focusDiff {
			marker = rs.SelectionBarDim.Render(GlyphSelectBar)
		} else {
			marker = rs.SelectionBar.Render(GlyphSelectBar)
		}
	}
	marker += sp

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

func pane(lines []string, width, height int) string {
	rendered := make([]string, height)
	for i := range rendered {
		if i < len(lines) {
			rendered[i] = fit(lines[i], width)
		} else {
			rendered[i] = strings.Repeat(" ", width)
		}
	}
	return strings.Join(rendered, "\n")
}

func fileListHeight(count, height int) int {
	return min(count, 5, max(0, (height-2)/3))
}

func (m *app) diffViewportHeight() int {
	height := m.bodyHeight()
	return max(1, height-fileListHeight(len(m.preview.files), height)-2)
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

func (m *app) previewView(width, height int) string {
	p := m.preview
	s := m.styles
	pad := ""
	inner := width
	if width >= 20 {
		pad = " "
		inner = width - 1
	}

	titleStyle := s.DiffHeader
	focusPrefix := ""
	focusHint := s.Muted.Render("Tab focus")
	if m.focusDiff {
		titleStyle = s.DiffHeaderActive
		focusPrefix = s.SelectionBar.Render("▸ ")
		focusHint = s.RenderKeyHint("n/p", "file") + s.KeyHintSep.Render(" · ") + s.RenderKeyHint("s", "stage")
	}

	headerLine := func(title string) string {
		left := focusPrefix + titleStyle.Render(title)
		if space := inner - lipgloss.Width(left) - lipgloss.Width(focusHint) - 1; space >= 2 {
			return pad + left + strings.Repeat(" ", space) + focusHint
		}
		return pad + clip(left, inner)
	}

	if p.path == "" {
		return pane([]string{
			headerLine("Changes"),
			pad + s.Muted.Render("Select a repository or active worktree."),
		}, width, height)
	}
	if len(p.files) == 0 {
		detail := s.HealthOK.Render(GlyphHealthOK) + " " + s.Muted.Render("Working tree is clean.")
		if p.err != nil {
			detail = s.HealthErr.Render(terminalText(p.err.Error()))
		} else if p.busy {
			detail = s.Muted.Render("Loading changes…")
		}
		return pane([]string{headerLine("Changes · " + terminalText(filepath.Base(p.path))), pad + detail}, width, height)
	}

	f := p.files[p.file]
	lines := []string{headerLine(fmt.Sprintf("Changes · %d/%d · %s", p.file+1, len(p.files), terminalText(filepath.Base(p.path))))}

	fileRows := fileListHeight(len(p.files), height)
	start := visibleStart(p.file, len(p.files), fileRows)
	for i := start; i < min(len(p.files), start+fileRows); i++ {
		file := p.files[i]
		active := p.file == i
		rs := s
		if active {
			rs = s.WithRowBg(tuiSelectedBg)
		}
		sp := rs.RowSpace.Render(" ")
		marker := sp
		if active {
			if m.focusDiff {
				marker = rs.SelectionBar.Render(GlyphSelectBar)
			} else {
				marker = rs.SelectionBarDim.Render(GlyphSelectBar)
			}
		}
		area := rs.Muted.Render("worktree")
		if file.Staged {
			area = rs.StagedCount.Render("staged")
		} else if file.Status == "?" {
			area = rs.UntrackedCount.Render("untracked")
		}
		right := fitRightStyled(area, 9, rs.RowSpace) + sp
		if delta := rs.fileDelta(file); delta != "" {
			right = delta + sp + right
		}
		leftPrefix := marker + sp + rs.RenderFileStatus(file.Status) + sp
		pathBudget := max(1, inner-lipgloss.Width(leftPrefix)-lipgloss.Width(right)-1)
		pathStyle := rs.RepoRow
		if active {
			pathStyle = rs.RepoName
		}
		row := leftPrefix + fitStyled(pathStyle.Render(terminalText(file.Path)), pathBudget, rs.RowSpace) + sp + right
		lines = append(lines, pad+fitStyled(row, inner, rs.RowSpace))
	}

	// Active file header bar (tinted strip separating file list from code diff).
	bar := s.WithRowBg(tuiHunkHeaderBg)
	bsp := bar.RowSpace.Render(" ")
	areaText := "worktree"
	areaStyle := bar.Muted
	if f.Staged {
		areaText = "staged"
		areaStyle = bar.StagedCount
	} else if f.Status == "?" {
		areaText = "untracked"
		areaStyle = bar.UntrackedCount
	}
	barRight := areaStyle.Render(areaText) + bsp
	if stats := bar.fileDelta(f); stats != "" {
		barRight = stats + bsp + bar.Muted.Render("·") + bsp + barRight
	}
	barLeftPrefix := bar.RowSpace.Render("  ") + bar.RenderFileStatus(f.Status) + bsp
	labelBudget := max(1, inner-lipgloss.Width(barLeftPrefix)-lipgloss.Width(barRight)-1)
	barLine := barLeftPrefix + fitStyled(bar.RepoName.Render(terminalText(f.Path)), labelBudget, bar.RowSpace) + bsp + barRight
	lines = append(lines, pad+fitStyled(barLine, inner, bar.RowSpace))

	switch {
	case p.err != nil:
		lines = append(lines, pad+s.HealthErr.Render(terminalText(p.err.Error())))
	case p.busy:
		lines = append(lines, pad+s.Muted.Render("Loading diff…"))
	case p.result.IsBinary:
		for _, nl := range diffNotice(s, inner, height-len(lines), "◈ Binary file · "+FormatBytes(p.result.FileBytes)) {
			lines = append(lines, pad+nl)
		}
	case p.result.Truncated || p.result.TooLarge:
		for _, nl := range diffNotice(s, inner, height-len(lines), fmt.Sprintf("◈ Diff collapsed · %s / %d lines · L to load",
			FormatBytes(p.result.FileBytes), p.result.TotalLines)) {
			lines = append(lines, pad+nl)
		}
	case len(p.lines) == 0:
		lines = append(lines, pad+s.Muted.Render("No textual changes."))
	default:
		available := max(0, height-len(lines))
		offset := min(p.offset, max(0, len(p.lines)-available))
		for _, line := range p.lines[offset:min(len(p.lines), offset+available)] {
			line.Text = terminalText(line.Text)
			if line.Kind == model.DiffMeta {
				line.Text = clip(line.Text, inner)
			}
			if len(line.Tokens) > 0 {
				tokens := make([]model.HighlightToken, len(line.Tokens))
				for i, token := range line.Tokens {
					token.Text = terminalText(token.Text)
					tokens[i] = token
				}
				line.Tokens = tokens
			}
			lines = append(lines, pad+s.RenderDiffLine(line, inner))
		}
	}
	return pane(lines, width, height)
}

func diffNotice(s Styles, width, height int, notice string) []string {
	if width < 10 || height < 3 {
		return []string{clip(notice, width)}
	}
	body := clip(notice, width-s.DiffNotice.GetHorizontalFrameSize())
	return strings.Split(s.DiffNotice.Render(body), "\n")
}

func (m *app) dialogView(width, height int) string {
	s, d := m.styles, m.dialog
	// Lipgloss Width includes padding but excludes borders.
	frameW := min(76, width-2)
	frame := s.ModalFrame.Width(frameW)
	contentWidth := frameW - frame.GetHorizontalPadding()
	dividers := 2
	capacity := height - frame.GetVerticalFrameSize() - 2 - dividers
	if contentWidth < 12 || capacity < 2 {
		dividers = 0
		capacity = height - frame.GetVerticalFrameSize() - 2
	}
	if contentWidth < 12 || capacity < 2 {
		frame = lipgloss.NewStyle()
		contentWidth, capacity, dividers = width, max(1, height-2), 0
	}
	title, lines, active, hint := m.dialogContent(d, contentWidth)
	if d.err != nil {
		lines = append(lines, s.HealthErr.Render(GlyphHealthErr+" "+terminalText(d.err.Error())))
		if active < 0 {
			active = len(lines) - 1
		}
	}
	if m.busy != "" {
		hint = m.busy
	}
	if d.confirm && len(lines) > 0 {
		path := strings.Split(ansi.Hardwrap(lines[0], contentWidth, true), "\n")
		lines = append(path, lines[1:]...)
	}
	start := visibleStart(max(0, active), len(lines), capacity)
	if d.kind == "results" || d.kind == "help" {
		start = min(d.index, max(0, len(lines)-capacity))
	}
	rule := s.ModalRule.Render(strings.Repeat("─", max(0, contentWidth)))
	body := []string{clip(s.ModalTitle.Render(title), contentWidth)}
	if dividers > 0 {
		body = append(body, rule)
	}
	for _, line := range lines[start:min(len(lines), start+capacity)] {
		body = append(body, clip(line, contentWidth))
	}
	if dividers > 0 {
		body = append(body, rule)
	}
	body = append(body, clip(renderModalHint(s, hint), contentWidth))
	if len(body) > height {
		body = body[:height]
	}
	box := frame.Render(strings.Join(body, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}

func renderModalHint(s Styles, hint string) string {
	if !strings.Contains(hint, " ") {
		return s.Muted.Render(hint)
	}
	segments := strings.Split(hint, " · ")
	parts := make([]string, 0, len(segments))
	for _, seg := range segments {
		key, desc, ok := strings.Cut(seg, " ")
		if ok && key != "" && desc != "" {
			parts = append(parts, s.RenderKeyHint(key, desc))
		} else {
			parts = append(parts, s.Muted.Render(seg))
		}
	}
	return strings.Join(parts, s.KeyHintSep.Render(" · "))
}

var helpEntries = []keyHint{
	{"j/k or ↑/↓", "Move through repos and worktrees"},
	{"Enter", "Open lazygit in this terminal"},
	{"Space", "Expand a group or show worktrees"},
	{"w", "Create or remove a worktree"},
	{"f / o", "Open in Fork / Cursor"},
	{"d / /", "Toggle dirty repos / search"},
	{"F / Ctrl+F", "Fetch selected repo / group"},
	{"r / R", "Refresh workspace / selected repo"},
	{"H", "Health and maintenance"},
	{"0–9", "Switch group"},
	{"Tab", "Switch between repositories and diff"},
	{"j/k / PgUp/PgDn", "Scroll the diff"},
	{"n/p", "Select the next / previous changed file"},
	{"s / c", "Stage or unstage file / commit staged changes"},
	{"L", "Load collapsed text diff"},
	{"q / Ctrl+C", "Quit"},
}

var helpLines = make([]string, len(helpEntries))

func (m *app) dialogContent(d *dialog, contentWidth int) (title string, lines []string, active int, hint string) {
	s := m.styles
	switch d.kind {
	case "worktrees":
		title = "Worktrees · " + terminalText(filepath.Base(d.repoPath))
		if d.loading {
			return title, []string{s.Muted.Render("Loading worktrees…")}, -1, "Esc close"
		}
		if d.confirm {
			tree := d.trees[d.index]
			lines = []string{
				terminalText(tree.Path),
				s.treeStatus(tree),
				"",
				checkLabel(s, d.force, "Force removal (F)"),
			}
			if tree.IsDirty {
				lines = append(lines, s.HealthWarn.Render(GlyphHealthWarn+" Force discards uncommitted changes."))
			}
			if tree.IsMerged && !tree.IsDetached {
				lines = append(lines, checkLabel(s, d.deleteBranch, "Delete merged branch (b)"))
			}
			return "Confirm worktree removal", lines, -1, "Enter remove · Esc back"
		}
		for i, tree := range d.trees {
			active := d.index == i
			rs := s
			if active {
				rs = s.WithRowBg(tuiSelectedBg)
			}
			sp := rs.RowSpace.Render(" ")
			status := rs.treeStatus(tree)
			path := rs.Muted.Render(terminalText(tree.Path))
			label := status + sp + sp + path
			lines = append(lines, cursorLine(s, label, active, contentWidth))
		}
		return title, lines, d.index, "j/k select · Enter remove · c create · Esc close"
	case "create":
		mode := "New branch from the default branch"
		if !d.newBranch {
			mode = "Existing local branch"
		}
		return "Create worktree", []string{
			s.Muted.Render("Mode    ") + s.RepoRow.Render(mode),
			s.Muted.Render("Branch  ") + s.RepoName.Render(terminalText(d.input)) + s.SelectionBar.Render("█"),
		}, 1, "Tab switch mode · Enter create · Esc back"
	case "commit":
		return "Commit staged changes", []string{
			s.Muted.Render("Target   ") + s.Branch.Render(terminalText(d.target)),
			s.Muted.Render("Message  ") + s.RepoName.Render(terminalText(d.input)) + s.SelectionBar.Render("█"),
		}, 1, "Enter commit · Esc close"
	case "health":
		title = "Health · " + terminalText(filepath.Base(d.repoPath))
		if d.loading {
			return title, []string{s.Muted.Render("Checking repository…")}, -1, "Esc close"
		}
		report := d.report
		statusText := s.renderHealthLabel(report.Status)
		objStr := s.RepoName.Render(FormatBytes(report.GitObjectsBytes))
		lfsStr := s.RepoName.Render(FormatBytes(report.LFSBytes))
		prunableStr := s.Muted.Render(fmt.Sprintf("%d prunable worktrees", report.PrunableWorktrees))
		if report.PrunableWorktrees > 0 {
			prunableStr = s.HealthWarn.Render(fmt.Sprintf("%d prunable worktrees", report.PrunableWorktrees))
		}
		refsStr := s.Muted.Render(fmt.Sprintf("%d cleanable refs", len(report.CleanableRefs)))
		if len(report.CleanableRefs) > 0 {
			refsStr = s.HealthWarn.Render(fmt.Sprintf("%d cleanable refs", len(report.CleanableRefs)))
		}
		perfStr := s.HealthOK.Render("✓ optimal")
		if len(report.MissingPerfConfig) > 0 {
			perfStr = s.HealthWarn.Render(strings.Join(report.MissingPerfConfig, ", "))
		}
		sep := s.KeyHintSep.Render("  ·  ")
		lines = []string{
			statusText + sep + s.Muted.Render(".git/objects ") + objStr + sep + s.Muted.Render(".git/lfs ") + lfsStr,
			prunableStr + sep + refsStr,
			s.Muted.Render("Missing perf config: ") + perfStr,
		}
		if report.Status == model.HealthError {
			return title, lines, -1, "Esc close"
		}
		lines = append(lines, "")
		start := len(lines)
		for i, choice := range d.maintenanceChoices() {
			active := d.index == i
			rs := s
			if active {
				rs = s.WithRowBg(tuiSelectedBg)
			}
			lines = append(lines, cursorLine(s, checkLabel(rs, *choice.value, choice.label), active, contentWidth))
		}
		lines = append(lines, s.Muted.Render("Safe: heads, remotes, tags, stash, Orca and archive refs are protected."))
		return title, lines, start + d.index, "j/k select · Space toggle · Enter run · Esc close"
	case "help":
		rendered := make([]string, 0, len(helpEntries))
		for _, entry := range helpEntries {
			rendered = append(rendered, fit(s.KeyHintKey.Render(entry.key), 18)+s.KeyHintDesc.Render(entry.label))
		}
		return "Keyboard shortcuts", rendered, -1, "j/k scroll · Esc close"
	default:
		return "Result", d.results, -1, "j/k scroll · Esc close"
	}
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

func cursorLine(s Styles, text string, active bool, width int) string {
	if active {
		rs := s.WithRowBg(tuiSelectedBg)
		return fitStyled(rs.SelectionBar.Render(GlyphSelectBar)+rs.RowSpace.Render(" ")+text, width, rs.RowSpace)
	}
	return "  " + text
}
