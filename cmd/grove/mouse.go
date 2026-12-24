package main

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"grove/internal/core/model"
)

type rect struct{ x, y, w, h int }

func (r rect) contains(x, y int) bool {
	return x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h
}

func (r rect) inner() rect {
	return rect{r.x + 1, r.y + 1, max(0, r.w-2), max(0, r.h-2)}
}

type cockpitLayout struct {
	panes [3]rect
	rail  bool
}

func (m *app) layoutRects() cockpitLayout {
	w, h := m.width, max(0, m.height-2)
	var layout cockpitLayout
	if m.zoom || w < narrowWidth {
		layout.panes[m.focus] = rect{0, 1, w, h}
		return layout
	}
	x := 0
	if w >= wideWidth {
		for p, size := range []int{clamp(w*22/100, 28, 34), clamp(w*18/100, 24, 28)} {
			if !m.hidden[p] {
				layout.panes[p] = rect{x, 1, size, h}
				x += size
			}
		}
	} else if !m.hidden[m.rail] {
		x = clamp(w*27/100, 26, 32)
		layout.panes[m.rail] = rect{0, 1, x, h}
		layout.rail = true
	}
	layout.panes[paneStage] = rect{x, 1, w - x, h}
	return layout
}

type stageLayout struct {
	graph, files, diff rect
	summary            rect
	metadata           bool
}

func (m *app) stageRects(r rect) stageLayout {
	var layout stageLayout
	if r.h < 1 || r.w < 1 || m.active.target() == "" {
		return layout
	}
	prefix := 0
	if m.hasConflictBanner() {
		prefix++
	}
	if m.stage.mode == stageStash {
		prefix++
	}
	r.y, r.h = r.y+prefix, r.h-prefix
	if r.h < 1 {
		return layout
	}
	s := &m.stage
	layout.metadata = s.mode == stageCommits && s.metadata && s.b.sha == ""
	if m.zoom {
		switch s.focus {
		case stageGraph:
			layout.graph = r
		case stageFiles:
			layout.files = r
		case stageDiff:
			layout.diff = r
		}
		return layout
	}
	fileLimit := 5
	split := m.width >= narrowWidth && r.w >= 78
	if s.mode == stageCommits {
		percent := 54
		if m.width >= wideWidth {
			percent = 52
		} else if m.width < narrowWidth {
			percent, split = 58, false
		}
		graphH := min(max(1, r.h-3), max(6, r.h*percent/100))
		if r.h <= 22 {
			graphH, fileLimit = min(graphH, max(5, r.h-11)), 3
			if r.h <= 20 {
				fileLimit = 2
			}
		}
		layout.graph = rect{r.x, r.y, r.w, graphH}
		layout.summary = rect{r.x, r.y + graphH + 1, r.w, 1}
		r.y, r.h = r.y+graphH+2, r.h-graphH-2
	}
	switch {
	case r.h < 1:
	case layout.metadata:
		layout.diff = r
	case split && r.w >= 40:
		fileW := clamp(r.w*32/100, 24, 34)
		layout.files = rect{r.x, r.y, fileW, r.h}
		layout.diff = rect{r.x + fileW + 1, r.y, r.w - fileW - 1, r.h}
	case r.h < 4 || m.width < narrowWidth && s.mode == stageCommits && s.focus != stageGraph:
		if s.focus == stageFiles {
			layout.files = r
		} else {
			layout.diff = r
		}
	default:
		fileH := min(max(2, len(s.fileRows())), fileLimit, r.h-3)
		layout.files = rect{r.x, r.y, r.w, fileH}
		layout.diff = rect{r.x, r.y + fileH + 1, r.w, r.h - fileH - 1}
	}
	return layout
}

type clickState struct {
	area, index int
	dialog      *dialog
	at          time.Time
}

func (m *app) doubleClick(area, index int) bool {
	last := m.lastClick
	now := time.Now()
	if last.area == area && last.index == index && last.dialog == m.dialog && now.Sub(last.at) < 350*time.Millisecond {
		m.lastClick = clickState{}
		return true
	}
	m.lastClick = clickState{area, index, m.dialog, now}
	return false
}

type listViewport struct {
	start     int
	scrolling bool
}

const (
	viewportRepos = iota
	viewportRefs
	viewportGraph
	viewportFiles
	viewportSemantic
	viewportCount
)

func (m *app) listStart(area, index, count, capacity int) int {
	view := m.viewports[area]
	if view.scrolling {
		return clamp(view.start, 0, max(0, count-capacity))
	}
	return visibleStart(index, count, capacity)
}

func (m *app) mouseList(area, index, count, capacity, row, wheel int) (int, bool) {
	if count == 0 || capacity < 1 || row < 0 || row >= capacity {
		return index, false
	}
	start := m.listStart(area, index, count, capacity)
	if wheel != 0 {
		start = clamp(start+wheel, 0, max(0, count-capacity))
		m.viewports[area] = listViewport{start, true}
		return index, false
	}
	if start+row >= count {
		return index, false
	}
	return start + row, true
}

func (m *app) handleMouse(msg tea.MouseMsg) tea.Cmd {
	wheel, hwheel, motion := 0, 0, false
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		wheel = -3
	case tea.MouseButtonWheelDown:
		wheel = 3
	case tea.MouseButtonWheelLeft:
		hwheel = -8
	case tea.MouseButtonWheelRight:
		hwheel = 8
	case tea.MouseButtonLeft:
		switch msg.Action {
		case tea.MouseActionPress:
		case tea.MouseActionMotion:
			motion = true
		default:
			return nil
		}
	default:
		return nil
	}
	x, y := msg.X, msg.Y
	if motion {
		if m.dialog != nil {
			return nil
		}
		return m.scrubMinimap(x, y)
	}
	if m.dialog != nil {
		if hwheel != 0 {
			return nil
		}
		return m.mouseDialog(x, y, wheel)
	}
	if hwheel != 0 || (wheel != 0 && msg.Shift) {
		r := m.layoutRects().panes[paneStage].inner()
		inDiff := r.contains(x, y)
		if inDiff {
			parts := m.stageRects(r)
			inDiff = parts.diff.contains(x, y) && !parts.metadata
		}
		if wheel != 0 && msg.Shift && inDiff {
			if wheel < 0 {
				hwheel = -8
			} else {
				hwheel = 8
			}
			wheel = 0
		}
		if hwheel != 0 {
			if !inDiff {
				return nil
			}
			s := &m.stage
			if _, ok := s.file(); !ok {
				return nil
			}
			switch {
			case s.showTable():
				step := 1
				if hwheel < 0 {
					step = -1
				}
				s.colOffset = clamp(s.colOffset+step, 0, max(0, len(s.tableCols)-1))
			case s.textDiff() && !s.showSemantic():
				m.setDiffHorizontal(s.horizontal + hwheel)
			}
			return nil
		}
	}
	if y == 0 && wheel == 0 && m.activeBusy() == "" {
		slotW := lipgloss.Width(m.statusSlot())
		rightEdge := m.width - slotW - 3
		if updateW := lipgloss.Width(m.topBarUpdateBadge()); updateW > 0 {
			updateStart := rightEdge - updateW
			if x >= updateStart && x < rightEdge {
				m.openUpdateDialog()
				return nil
			}
			rightEdge = updateStart - 2
		}
		if remoteW := lipgloss.Width(m.topBarRemoteBadge()); remoteW > 0 {
			remoteStart := rightEdge - remoteW
			if x >= remoteStart && x < rightEdge {
				return m.openSettings(settingsHosts)
			}
		}
		if slotW+1 < m.width && x >= m.width-slotW-1 {
			if m.lastErr != nil {
				m.openFeedback()
				return nil
			}
			if m.toast.text != "" {
				m.toast.text = ""
				return nil
			}
			if m.active.target() != "" {
				return m.key(syntheticKey("\\"))
			}
		} else if m.active.target() != "" && x >= 1 && x < m.width-slotW-2 {
			m.dialog = &dialog{kind: "palette"}
			return nil
		}
	}
	layout := m.layoutRects()
	for p, r := range layout.panes {
		if !r.contains(x, y) {
			continue
		}
		pane := paneFocus(p)
		if wheel == 0 {
			m.searching = false
			if y == r.y && layout.rail && pane == m.rail {
				if x-r.x < 13 {
					pane = paneWorkspaces
				} else {
					pane = paneRefs
				}
				m.jumpFocus(pane)
				return nil
			}
			if y == r.y && pane == paneStage && !m.zoom && m.width >= narrowWidth && m.active.target() != "" {
				if comp := ansi.Strip(m.stageCompanionTab()); comp != "" {
					title, _, _ := m.stageTitle()
					prefixW := lipgloss.Width("╭─ [3] " + title)
					compStart := r.x + prefixW + 3
					if x >= compStart && x < compStart+lipgloss.Width(strings.TrimPrefix(comp, " │ ")) {
						return m.key(syntheticKey("\\"))
					}
				}
			}
			m.jumpFocus(pane)
		}
		inner := r.inner()
		if !inner.contains(x, y) {
			return nil
		}
		row := y - inner.y
		switch pane {
		case paneWorkspaces:
			if selected, ok := m.mouseList(viewportRepos, m.selected, len(m.rows), inner.h, row, wheel); ok {
				m.selected = selected
				cur := m.rows[selected]
				col := x - inner.x
				foldCol := 2
				if m.hasRemoteHosts() && m.hostScope == "" && !cur.isHost() {
					foldCol = 3
				}
				if cur.isPinnedHeader() {
					return nil
				}
				if cur.isHiddenHeader() {
					if col == 2 || m.doubleClick(viewportRepos, selected) {
						return m.workspaceKey(" ")
					}
					return nil
				}
				if cur.isHiddenItem() {
					if m.doubleClick(viewportRepos, selected) {
						return m.workspaceKey("enter")
					}
					return nil
				}
				if cur.isHost() {
					if col == 2 || m.doubleClick(viewportRepos, selected) {
						return m.workspaceKey(" ")
					}
					return nil
				}
				if cur.isHostStatus() {
					if m.doubleClick(viewportRepos, selected) {
						return m.workspaceKey("R")
					}
					return nil
				}
				if cur.isGroup() && col == foldCol {
					return m.workspaceKey(" ")
				}
				if cur.repo != nil && cur.tree == nil && !cur.pinned && repoHasWorktrees(*cur.repo) && col == foldCol {
					return m.workspaceKey(" ")
				}
				if m.doubleClick(viewportRepos, selected) {
					return m.workspaceKey("enter")
				}
			}
		case paneRefs:
			rows := m.refRows()
			if selected, ok := m.mouseList(viewportRefs, min(m.refIndex, len(rows)-1), len(rows), inner.h, row, wheel); ok {
				m.refIndex = selected
				cur := rows[selected]
				col := x - inner.x
				switch cur.kind {
				case "changes", "commits":
					return m.refsKey("enter")
				case "section", "remote", "branch-dir":
					if col <= 4+cur.depth*2 {
						return m.refsKey(" ")
					}
				}
				if m.doubleClick(viewportRefs, selected) {
					if cur.kind == "branch" || cur.kind == "tag" {
						return m.refsKey(" ")
					}
					return m.refsKey("enter")
				}
			}
		case paneStage:
			return m.mouseStage(inner, x, y, wheel)
		}
	}
	return nil
}

func (m *app) scrubMinimap(x, y int) tea.Cmd {
	r := m.layoutRects().panes[paneStage].inner()
	diffRect := m.stageRects(r).diff
	if !diffRect.contains(x, y) {
		return nil
	}
	file, ok := m.stage.file()
	if !ok {
		return nil
	}
	header, _ := m.diffHeader(file, diffRect.w)
	layout := m.textDiffLayout(diffRect.w, diffRect.h, len(header))
	dx, dy := x-diffRect.x, y-diffRect.y
	if layout.minimap && dx == layout.codeW && dy >= layout.y && dy < layout.y+layout.h {
		row := dy - layout.y
		m.setPatchOffset(row * max(0, m.patchLineCount()-layout.h) / max(1, layout.h-1))
	}
	return nil
}

type bracketAction struct{ label, key string }

func clickBracketAction(line string, col int, actions []bracketAction) (string, bool) {
	plain := ansi.Strip(line)
	for _, action := range actions {
		before, _, ok := strings.Cut(plain, action.label)
		start := lipgloss.Width(before)
		if ok && col >= start && col < start+lipgloss.Width(action.label) {
			return action.key, true
		}
	}
	return "", false
}

func (m *app) mouseStage(inner rect, x, y, wheel int) tea.Cmd {
	parts, s := m.stageRects(inner), &m.stage
	if wheel == 0 && m.activeBusy() == "" {
		topY := inner.y
		if m.hasConflictBanner() {
			if y == topY {
				open := "[o] " + m.openInLabel()
				if key, ok := clickBracketAction(m.conflictBanner(inner.w), x-inner.x, []bracketAction{
					{"[C] Continue", "C"}, {"[K] Skip", "K"}, {"[A] Abort", "A"},
					{"[m] Ours", "m"}, {"[t] Theirs", "t"}, {"[Space] Resolve", "space"},
					{"[E] lazygit", "E"}, {open, "o"}, {"[o] Open In", "o"},
				}); ok {
					return m.key(syntheticKey(key))
				}
				return nil
			}
			topY++
		}
		if s.mode == stageStash && y == topY {
			if key, ok := clickBracketAction(m.stashBar(inner.w), x-inner.x, []bracketAction{
				{"[Space] Apply", "space"}, {"[g] Pop", "g"}, {"[d] Drop", "d"}, {"[Esc] Close", "esc"},
			}); ok {
				return m.key(syntheticKey(key))
			}
			return nil
		}
	}
	switch {
	case parts.graph.contains(x, y):
		if wheel == 0 {
			s.focus = stageGraph
		}
		count := len(s.commits)
		if s.more {
			count++
		}
		if i, ok := m.mouseList(viewportGraph, s.cursor, count, parts.graph.h, y-parts.graph.y, wheel); ok {
			if i == len(s.commits) {
				if m.activeBusy() == "" && !s.graphBusy {
					return m.loadGraph(true)
				}
				return nil
			}
			changed := i != s.cursor
			s.cursor, s.selectSHA = i, ""
			if m.doubleClick(viewportGraph, i) {
				return m.graphKey(" ")
			}
			if changed && s.b.sha == "" {
				return m.inspect()
			}
		}
	case parts.files.contains(x, y):
		if wheel == 0 {
			s.focus = stageFiles
		}
		row, capacity := y-parts.files.y, m.fileListHeight(parts.files.h)
		if wheel == 0 && row >= capacity && len(s.fileRows()) > 0 && m.activeBusy() == "" {
			summary := m.stagedSummary(parts.files.w)
			if row-capacity >= len(summary) {
				return nil
			}
			if key, ok := clickBracketAction(summary[row-capacity], x-parts.files.x, []bracketAction{
				{"[c] Commit", "c"}, {"[s] Stash", "s"},
			}); ok {
				return m.key(syntheticKey(key))
			}
			return nil
		}
		if i, ok := m.mouseList(viewportFiles, s.fileCursor, len(s.fileRows()), capacity, row, wheel); ok {
			rows := s.fileRows()
			if wheel == 0 && m.activeBusy() == "" && s.mode == stageChanges && rows[i].header {
				col := x - parts.files.x
				if rows[i].staged && col >= parts.files.w-4 {
					return m.fileAction("u", rows[i], model.FileChange{}, false)
				}
				if !rows[i].staged {
					if col >= parts.files.w-3 {
						return m.fileAction("D", rows[i], model.FileChange{}, false)
					}
					if col >= parts.files.w-7 {
						return m.fileAction("a", rows[i], model.FileChange{}, false)
					}
				}
			}
			changed := i != s.fileCursor
			s.fileCursor = i
			if m.doubleClick(viewportFiles, i) {
				return m.fileKey("enter")
			}
			if changed {
				return m.loadPatch(false)
			}
		}
	case parts.diff.contains(x, y):
		if wheel == 0 {
			s.focus = stageDiff
		}
		if parts.metadata {
			s.metadataOffset = clamp(s.metadataOffset+wheel, 0, max(0, len(m.styledMetadataLines(max(1, parts.diff.w)))-parts.diff.h))
		} else {
			return m.mouseDiff(parts.diff, x-parts.diff.x, y-parts.diff.y, wheel)
		}
	case wheel == 0 && parts.summary.contains(x, y):
		if s.b.sha != "" {
			if key, ok := clickBracketAction(m.inspectorSummary(inner.w), x-inner.x, []bracketAction{
				{"[X] Swap ↔", "X"}, {"[Esc] Clear", "esc"},
			}); ok {
				if key == "X" {
					s.focus = stageGraph
				}
				return m.key(syntheticKey(key))
			}
			return nil
		}
		if x-inner.x < 18 {
			return m.stageKey("i")
		}
	}
	return nil
}

func (m *app) mouseDiff(r rect, x, y, wheel int) tea.Cmd {
	s := &m.stage
	file, ok := s.file()
	if !ok {
		return nil
	}
	header, buttons := m.diffHeader(file, r.w)
	if wheel == 0 {
		for _, b := range buttons {
			if y == b.y && x >= b.x && x < b.x+b.w {
				return m.patchKey(b.key)
			}
		}
	}
	switch {
	case s.showImage():
		return nil
	case s.showTable():
		if wheel != 0 {
			s.tableCursor = clamp(s.tableCursor+wheel, 0, max(0, len(s.tableRows)-1))
			return nil
		}
		if y == len(header) && s.tableSheet() != nil && !s.patch.Table.TooLarge && s.patch.Table.Error == "" {
			_, cols := m.tableTabs(r.w)
			if x < len(cols) && cols[x] >= 0 {
				s.selectSheet(cols[x])
			}
		}
		return nil
	case s.showSemantic():
		if s.patch.SemanticData.FormattingOnly {
			return nil
		}
		entries := s.semanticEntries()
		row := y - len(header)
		if wheel != 0 {
			row = max(0, row)
		}
		if i, ok := m.mouseList(viewportSemantic, s.semanticCursor, len(entries), r.h-len(header), row, wheel); ok {
			m.viewports[viewportSemantic] = listViewport{start: i - row, scrolling: true}
			s.semanticCursor = i
			if m.doubleClick(viewportSemantic, i) {
				return m.semanticKey("enter")
			}
		}
		return nil
	case s.isLFS() && !s.raw || s.patch.TooLarge || s.patch.Truncated:
		if wheel == 0 && m.doubleClick(8, y) {
			return m.patchKey("enter")
		}
		return nil
	}
	layout := m.textDiffLayout(r.w, r.h, len(header))
	drawerStart := layout.y - len(layout.drawer)
	if y >= drawerStart && y < layout.y {
		row := layout.drawer[y-drawerStart]
		if wheel != 0 {
			s.scrollMoves(wheel, len(layout.drawer))
		} else if row.line == nil {
			m.toggleMove(row.move)
		}
		return nil
	}
	if wheel != 0 {
		m.setPatchOffset(clamp(layout.start+wheel, 0, max(0, m.patchLineCount()-layout.h)))
		return nil
	}
	if y < layout.y {
		return nil
	}
	row := y - layout.y
	if layout.minimap && x == layout.codeW {
		m.setPatchOffset(row * max(0, m.patchLineCount()-layout.h) / max(1, layout.h-1))
		return nil
	}
	m.expandGap(layout.start + row)
	return nil
}

func syntheticKey(k string) tea.KeyMsg {
	switch strings.ToLower(k) {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "ctrl+r", "^r":
		return tea.KeyMsg{Type: tea.KeyCtrlR}
	case "ctrl+s", "^s":
		return tea.KeyMsg{Type: tea.KeyCtrlS}
	case "ctrl+p", "^p":
		return tea.KeyMsg{Type: tea.KeyCtrlP}
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

func (m *app) mouseDialog(x, y, wheel int) tea.Cmd {
	d := m.dialog
	layout := m.dialogLayout(m.width, m.height)
	if !layout.contains(x, y) {
		if wheel == 0 {
			if d.settings != nil && d.settings.edit != nil && m.activeBusy() == "" {
				d.settings.edit = nil
			}
			return m.dialogKey(syntheticKey("esc"))
		}
		return nil
	}
	if (m.activeBusy() != "" && d.kind != "askpass" && !isSSHConsentDialog(d)) || d.loading {
		return nil
	}
	if wheel != 0 {
		if d.kind == "settings" && d.settings.edit == nil {
			d.settings.rail = false
		}
		key := "down"
		if wheel < 0 {
			key = "up"
		}
		for range 3 {
			if cmd := m.dialogKey(syntheticKey(key)); cmd != nil {
				return cmd
			}
		}
		return nil
	}
	col := x - layout.x - 3
	if y == layout.y+layout.h-2 {
		return m.mouseModalHint(wholeHints(layout.hint, layout.w-6), col)
	}
	row := y - layout.y - 1
	if row < 0 || row >= len(layout.lines) || col < 0 || col >= layout.w-6 {
		return nil
	}
	i := layout.start + row
	switch d.kind {
	case "palette":
		if i >= 2 {
			count := len(filterActions(m.paletteActions(), d.query))
			start, _ := m.paletteWindow(d, count)
			return m.mouseChoice(start+i-2, count, false)
		}
	case "open-in":
		return m.mouseChoice(i, len(m.openInItems()), true)
	case "host-scope":
		return m.mouseChoice(i, len(m.scopeHostIDs()), true)
	case "batch-report":
		return m.mouseChoice(i, len(m.lastBatch), false)
	case "settings":
		return m.mouseSettings(d, i, col, layout.w-6)
	case "onboarding":
		if d.settings.edit == nil {
			switch i {
			case 2:
				return m.dialogKey(syntheticKey("."))
			case 3:
				return m.dialogKey(syntheticKey("a"))
			case 4:
				return m.dialogKey(syntheticKey("p"))
			case 5:
				return m.dialogKey(syntheticKey("s"))
			default:
				if i >= 7 && i-7 < len(d.settings.next.Roots)+len(d.settings.next.Hosts) {
					d.settings.index = i - 7
				}
			}
		}
	case "commit":
		switch {
		case i == 1 || i == 2:
			d.field = 0
		case i >= 3 && i <= 6:
			d.field = 1
		case i == 7:
			d.field = 2
			return m.dialogKey(syntheticKey("space"))
		}
	case "pull":
		return m.mouseChoice(i, 4, false)
	case "batch":
		return m.mouseChoice(i, 2, false)
	case "checkout-commit":
		return m.mouseChoice(i-1, len(d.branches)+1, false)
	case "reset":
		return m.mouseChoice(i-1, 3, false)
	case "flow":
		return m.mouseChoice(i-1, len(d.flowOptions()), false)
	case "health":
		if i >= 3 && i-3 < len(d.maintenanceChoices()) {
			d.index = i - 3
			return m.dialogKey(syntheticKey("space"))
		}
	case "lfs":
		if i == 0 && d.lfs.Enabled {
			if d.locks == (col < lipgloss.Width("Tracked & Files  ")) {
				return m.dialogKey(tea.KeyMsg{Type: tea.KeyTab})
			}
		} else if d.locks {
			return m.mouseChoice(i-1, len(d.lfsLocks), false)
		} else {
			return m.mouseChoice(i-3, len(d.lfsFiles), false)
		}
	case "worktrees":
		return m.mouseChoice(i, len(d.trees), false)
	case "settings-app":
		return m.mouseChoice(i, len(d.paths), true)
	case "table-format":
		return m.mouseChoice(i, len(tableFormats), true)
	case "table-key":
		if sheet := m.stage.tableSheet(); sheet != nil {
			return m.mouseChoice(i, len(sheet.Columns)+2, false)
		}
	case "remote-host":
		line := strings.TrimSpace(ansi.Strip(layout.lines[row]))
		for j, field := range d.fields {
			if strings.HasPrefix(line, field.label+" ") || line == field.label {
				d.field = j
				return nil
			}
		}
		for j, dir := range d.remoteRoots {
			if strings.Contains(line, dir) {
				d.field = len(d.fields)
				d.rootCursor = j
				return nil
			}
		}
	default:
		line := strings.TrimSpace(ansi.Strip(layout.lines[row]))
		for j, field := range d.fields {
			if strings.HasPrefix(line, field.label+" ") || line == field.label {
				d.field = j
				return nil
			}
		}
		for j, toggle := range d.toggles {
			if strings.Contains(line, toggle.label) {
				d.field = len(d.fields) + j
				t := &d.toggles[j]
				t.checked, d.err = !t.checked, nil
				return nil
			}
		}
	}
	return nil
}

func (m *app) mouseChoice(index, count int, instant bool) tea.Cmd {
	if index >= 0 && index < count {
		m.dialog.index = index
		if instant || m.doubleClick(9, index) {
			return m.dialogKey(syntheticKey("enter"))
		}
	}
	return nil
}

func (m *app) mouseModalHint(hint string, col int) tea.Cmd {
	for _, part := range strings.Split(hint, " · ") {
		w := lipgloss.Width(part)
		if col >= 0 && col < w {
			keys := strings.Fields(part)
			if len(keys) == 0 {
				return nil
			}
			key := strings.Trim(keys[0], "[]")
			switch key {
			case "Enter/^S":
				return m.dialogKey(syntheticKey("ctrl+s"))
			case "^P":
				return m.dialogKey(syntheticKey("ctrl+p"))
			case "Enter", "Esc", "Ctrl+S", "Space", "y", "d", "r", "a", ".", "c", "D", "n":
				return m.dialogKey(syntheticKey(key))
			}
			return nil
		}
		col -= w + 3
	}
	return nil
}

func (m *app) mouseSettings(d *dialog, row, col, w int) tea.Cmd {
	s := d.settings
	if s.edit != nil {
		return nil
	}
	capacity := m.settingsCapacity()
	if d.err != nil {
		capacity = max(0, capacity-1)
	}
	if w+6 >= 62 {
		if col < 18 {
			_, rowTab := settingsNavRows(s.tab, capacity, m.styles)
			if row >= 0 && row < len(rowTab) && rowTab[row] >= 0 {
				setSettingsTab(s, rowTab[row])
				s.rail = false
				return m.onSettingsTabEntered(s.tab)
			}
			return nil
		}
		col, w = col-19, w-19
	} else {
		if row == 0 {
			for i, name := range compactSettingsTabs {
				if col >= 0 && col < len(name)+2 {
					setSettingsTab(s, i)
					return m.onSettingsTabEntered(s.tab)
				}
				col -= len(name) + 3
			}
			return nil
		}
		row, capacity = row-2, max(0, capacity-2)
	}
	fields := m.settingsFields(s)
	_, _, lineFields := m.settingsFieldRows(s, w, max(0, capacity))
	if row < 0 || row >= len(lineFields) {
		return nil
	}
	index := lineFields[row]
	if index < 0 || index >= len(fields) {
		return nil
	}
	s.rail, s.index = false, index
	if s.tab == settingsAppearance && fields[index].label == "Theme" {
		pill := col - settingsLabelWidth(s.tab, w) - 1
		for _, mode := range appearanceModes {
			if pill >= 0 && pill < len(mode)+4 {
				return m.setAppearance(mode)
			}
			pill -= len(mode) + 6
		}
	} else if len(fields[index].choices) > 0 || m.doubleClick(10, index) {
		return m.dialogKey(syntheticKey("enter"))
	}
	return nil
}
