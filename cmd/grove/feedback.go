package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	groveapp "grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
)

type toast struct {
	id    int
	text  string
	armed bool
}

type toastExpireMsg struct{ id int }

func expireToast(id int) tea.Cmd {
	return tea.Tick(3500*time.Millisecond, func(time.Time) tea.Msg { return toastExpireMsg{id} })
}

type errorDetail struct {
	summary, hint, detail, command, repo string
	hostID, targetBranch, dest           string
	diag                                 groveapp.GitErrorDiagnosis
	actions                              []groveapp.GitErrorAction
	selected                             int
	showDetails                          bool
	at                                   time.Time
	batch                                bool
}

func (m *app) currentBranchUpstream() string {
	for _, b := range m.data.branches {
		if !b.IsRemote && b.IsCurrent {
			return b.Upstream
		}
	}
	return ""
}

func (m *app) initialErrorActionIndex(actions []groveapp.GitErrorAction) int {
	if len(actions) == 0 {
		return -1
	}
	rebaseIdx, mergeIdx := -1, -1
	for i, a := range actions {
		switch a.Kind {
		case groveapp.ErrorActionPullRebase:
			rebaseIdx = i
		case groveapp.ErrorActionPullMerge:
			mergeIdx = i
		}
	}
	if rebaseIdx >= 0 && mergeIdx >= 0 {
		pref := ""
		if m.cfg != nil {
			pref = m.cfg.UI.PullStrategy
		}
		switch pref {
		case "merge":
			return mergeIdx
		case "ff_only", "ff-only":
			return -1
		default:
			return rebaseIdx
		}
	}
	return 0
}

func (m *app) setNotice(text string, err error) {
	if err == nil {
		if text != "" {
			m.toast.id++
			m.toast.text = terminalText(text)
			m.toast.armed = false
		}
		return
	}
	upstream := m.currentBranchUpstream()
	diag := groveapp.DiagnoseGitError(err).ForBranchContext(m.data.branch, upstream)
	d := &errorDetail{
		hint:         terminalText(diag.Hint),
		detail:       defaultText(diag.Detail, err.Error()),
		repo:         m.active.target(),
		hostID:       m.activeHostID(),
		targetBranch: diag.TargetBranch,
		dest:         defaultText(diag.TargetDestination(), upstream),
		diag:         diag,
		actions:      diag.Actions,
		selected:     m.initialErrorActionIndex(diag.Actions),
		showDetails:  diag.ExpandDetail || len(diag.Actions) == 0,
		at:           time.Now(),
	}
	var git *gitexec.GitError
	if errors.As(err, &git) {
		d.command = strings.Join(git.Cmd, " ")
		d.repo = git.Dir
	}
	summary := diag.Summary
	if text != "" {
		if diag.Kind != "" && !strings.Contains(strings.ToLower(text), strings.ToLower(diag.Summary)) {
			summary = text + " · " + diag.Summary
		} else {
			summary = text
		}
	}
	d.summary = terminalText(strings.TrimSpace(strings.SplitN(defaultText(summary, d.detail), "\n", 2)[0]))
	m.lastErr = d
}

func (m *app) finishBatch(msg fetchDoneMsg) {
	r := msg.result
	m.lastBatch = nil
	m.lastBatchHost = hostIDOrLocal(msg.hostID)
	if m.lastErr != nil && m.lastErr.batch {
		m.lastErr = nil
	}
	for _, skipped := range []bool{false, true} {
		for _, item := range r.Items {
			if item.Skipped == skipped && (skipped || item.Error != "") {
				m.lastBatch = append(m.lastBatch, item)
			}
		}
	}
	if len(m.lastBatch) > 0 {
		m.lastErr = &errorDetail{summary: fmt.Sprintf("Sync · %d failed · %d skipped", r.Failed, r.Skipped), at: time.Now(), batch: true}
		m.openFeedback()
	} else if msg.err != nil {
		m.setNotice("", msg.err)
	} else {
		action := "Fetch"
		if r.Operation == "pull" {
			action = "Pull"
		}
		m.setNotice(fmt.Sprintf("%s complete · %d succeeded", action, r.Succeeded), nil)
	}
}

func (m *app) openFeedback() {
	switch {
	case m.lastErr != nil && !m.lastErr.batch:
		m.dialog = &dialog{kind: "error-details"}
	case len(m.lastBatch) > 0:
		m.dialog = &dialog{kind: "batch-report"}
	}
}

func (m *app) feedbackKey(d *dialog, k string) tea.Cmd {
	if d.kind == "error-details" {
		if m.lastErr == nil {
			m.dialog = nil
			return nil
		}
		switch k {
		case "1", "2", "3":
			idx := int(k[0] - '1')
			if idx >= 0 && idx < len(m.lastErr.actions) {
				m.lastErr.selected = idx
			}
		case "enter":
			if m.lastErr.selected >= 0 && m.lastErr.selected < len(m.lastErr.actions) {
				return m.runErrorAction(m.lastErr.selected)
			}
		case "tab":
			m.lastErr.showDetails = !m.lastErr.showDetails
			d.index = 0
		case "y":
			text := m.lastErr.detail
			if m.lastErr.hint != "" {
				text = m.lastErr.summary + "\n" + m.lastErr.hint + "\n\n" + text
			}
			return m.copyText(text, "error details")
		case "d":
			m.lastErr, m.dialog = nil, nil
		default:
			if len(m.lastErr.actions) > 0 && !m.lastErr.showDetails {
				if k == "j" || k == "down" {
					if m.lastErr.selected < 0 {
						m.lastErr.selected = 0
					} else {
						m.lastErr.selected = min(len(m.lastErr.actions)-1, m.lastErr.selected+1)
					}
					return nil
				}
				if k == "k" || k == "up" {
					if m.lastErr.selected < 0 {
						m.lastErr.selected = 0
					} else {
						m.lastErr.selected = max(0, m.lastErr.selected-1)
					}
					return nil
				}
			}
			d.index, _ = listMove(k, d.index, len(m.errorRows(max(1, min(74, m.width-4)-6))), 8)
		}
		return nil
	}
	switch k {
	case "d":
		if m.lastErr != nil && m.lastErr.batch {
			m.lastErr = nil
		}
		m.dialog = nil
	case "enter":
		if d.index >= len(m.lastBatch) {
			return nil
		}
		path := m.lastBatch[d.index].RepoPath
		hid := hostIDOrLocal(m.lastBatchHost)
		repos := m.hostReposSlice(hid)
		i := slices.IndexFunc(repos, func(repo model.RepoSummary) bool { return repo.Path == path })
		if i < 0 {
			return nil
		}
		m.dialog = nil
		m.group, m.queries[0], m.dirtyOnly, m.multiOnly = "", "", false, false
		repo := &repos[i]
		m.hostFolded[hid] = false
		m.folded[groupFoldKey(hid, repo.Group)] = false
		m.rebuildRows()
		if j := slices.IndexFunc(m.rows, func(r repoRow) bool { return r.tree == nil && r.effectiveHostID() == hid && r.repoPath() == path }); j >= 0 {
			m.selected = j
		}
		return m.activate(repoRow{hostID: hid, repo: repo, group: repo.Group}, true)
	default:
		d.index, _ = listMove(k, d.index, len(m.lastBatch), 8)
	}
	return nil
}

func (m *app) runErrorAction(idx int) tea.Cmd {
	if m.lastErr == nil || idx < 0 || idx >= len(m.lastErr.actions) {
		return nil
	}
	errInfo := m.lastErr
	action := errInfo.actions[idx]
	m.dialog, m.lastErr = nil, nil

	if action.Kind == groveapp.ErrorActionOpenGitAuth {
		return m.openSettings(settingsGitAuth)
	}
	if errInfo.hostID != "" && m.activeHostID() != errInfo.hostID ||
		errInfo.repo != "" && m.active.target() != errInfo.repo {
		m.setNotice("Repository changed — switch back before running "+action.Label, nil)
		return nil
	}
	if errInfo.targetBranch != "" &&
		(action.Kind == groveapp.ErrorActionPull || action.Kind == groveapp.ErrorActionPullRebase || action.Kind == groveapp.ErrorActionPullMerge) &&
		m.data.branch != "" && m.data.branch != errInfo.targetBranch {
		m.setNotice("Branch changed — switch back to "+errInfo.targetBranch+" first", nil)
		return nil
	}
	switch action.Kind {
	case groveapp.ErrorActionPull:
		m.dialog = &dialog{kind: "pull", hostID: m.activeHostID()}
		return nil
	case groveapp.ErrorActionPullRebase, groveapp.ErrorActionPullMerge:
		if m.guardOperation() {
			return nil
		}
		svc, path := m.activeServices(), m.active.target()
		if svc == nil || svc.Branch == nil || path == "" {
			return nil
		}
		strategy := model.PullRebase
		label := "Pulling (Rebase)…"
		if action.Kind == groveapp.ErrorActionPullMerge {
			strategy = model.PullMerge
			label = "Pulling (Merge)…"
		}
		return m.branchAction(label, nil, func(ctx context.Context) (model.BranchOpResult, error) {
			return svc.Branch.Pull(ctx, path, strategy)
		})
	case groveapp.ErrorActionFetch:
		if m.active.repoPath() == "" {
			return nil
		}
		return m.batch([]string{m.active.repoPath()}, false)
	case groveapp.ErrorActionStash:
		m.openStash("")
		return nil
	case groveapp.ErrorActionViewConflicts:
		m.focus = paneStage
		m.stage.mode = stageChanges
		m.stage.focus = stageFiles
		return nil
	case groveapp.ErrorActionOpenLFS:
		return m.openLFS()
	case groveapp.ErrorActionNewBranch:
		return m.newBranch("HEAD", m.data.branch)
	case groveapp.ErrorActionPush:
		return m.runDirectPush()
	}
	return nil
}

func (m *app) errorRows(w int) []string {
	d := m.lastErr
	if d == nil {
		return nil
	}
	lines := wrapText(d.summary, w)
	if ref := defaultText(d.targetBranch, m.data.branch); ref != "" && d.dest != "" {
		lines = append(lines, m.styles.Brand.Render(terminalText(ref+" → "+d.dest)))
	}
	if d.hint != "" {
		for _, line := range wrapText(d.hint, w) {
			lines = append(lines, m.styles.HealthWarn.Render(line))
		}
	}
	if len(d.actions) > 0 {
		lines = append(lines, "")
		pref := ""
		if m.cfg != nil {
			pref = m.cfg.UI.PullStrategy
		}
		for i, a := range d.actions {
			if i > 0 && a.Secondary && !d.actions[i-1].Secondary {
				lines = append(lines, m.styles.Muted.Render(strings.Repeat("─", min(w, 42))))
			}
			marker := "  ○"
			if i == d.selected {
				marker = "▸ ●"
			}
			title := fmt.Sprintf("%s [%d] %s", marker, i+1, a.Label)
			if (a.Kind == groveapp.ErrorActionPullRebase && (pref == "" || pref == "rebase")) ||
				(a.Kind == groveapp.ErrorActionPullMerge && pref == "merge") {
				title += " (Default)"
			}
			if a.CommandHint != "" {
				title += "  " + a.CommandHint
			}
			if i == d.selected {
				lines = append(lines, m.styles.Brand.Bold(true).Render(clip(title, w)))
			} else {
				lines = append(lines, clip(title, w))
			}
			if a.Description != "" {
				for _, dl := range wrapText("      "+a.Description, w) {
					lines = append(lines, m.styles.Muted.Render(dl))
				}
			}
		}
		if d.selected < 0 {
			lines = append(lines, m.styles.HealthWarn.Render("Press 1-"+fmt.Sprint(len(d.actions))+" or j/k to select a strategy, then Enter."))
		}
	}

	lines = append(lines, "")
	if !d.showDetails {
		toggle := "▸ [Tab] Technical details"
		if d.command != "" {
			toggle += " · " + clip(terminalText(d.command), max(8, w-len(toggle)-3))
		}
		lines = append(lines, m.styles.Muted.Render(toggle))
		return lines
	}
	lines = append(lines, m.styles.Muted.Render("▾ [Tab] Technical details"))
	if d.repo != "" {
		lines = append(lines, wrapText("Repository  "+terminalText(d.repo), w)...)
	}
	if d.command != "" {
		lines = append(lines, wrapText("Command     "+terminalText(d.command), w)...)
	}
	lines = append(lines, d.at.Format(time.DateTime), "")
	for _, line := range strings.Split(d.detail, "\n") {
		lines = append(lines, wrapText(terminalText(strings.TrimSuffix(line, "\r")), w)...)
	}
	return lines
}

func (m *app) feedbackContent(d *dialog, w int) (string, string, []string, int, string) {
	if d.kind == "error-details" {
		title := "Error Details"
		var footer []string
		if m.lastErr != nil && len(m.lastErr.actions) > 0 {
			title = "Recovery Options"
			footer = append(footer, "[j/k · 1-"+fmt.Sprint(min(3, len(m.lastErr.actions)))+"] Select")
			if m.lastErr.selected >= 0 && m.lastErr.selected < len(m.lastErr.actions) {
				footer = append(footer, "[Enter] "+m.lastErr.actions[m.lastErr.selected].Label)
			}
			footer = append(footer, "[Tab] Details")
		}
		footer = append(footer, "[y] Copy", "[d] Dismiss", "[Esc] Close")
		ctx := ""
		if m.lastErr != nil && m.lastErr.repo != "" {
			ctx = remotepath.Base(m.lastErr.repo)
		}
		return title, ctx, m.errorRows(w), d.index, strings.Join(footer, " · ")
	}
	rows := choiceRows(m.lastBatch, d.index, w, m.styles, func(s Styles, item model.BatchItemResult) string {
		glyph := s.HealthErr.Render("✕")
		if item.Skipped {
			glyph = s.HealthWarn.Render("○")
		}
		name := defaultText(item.RepoName, remotepath.Base(item.RepoPath))
		return glyph + " " + terminalText(name) + " · " + terminalText(defaultText(item.Error, item.Output))
	})
	if d.index < len(m.lastBatch) {
		item := m.lastBatch[d.index]
		rows = append(rows, "", m.styles.Muted.Render(terminalText(item.RepoPath)))
		rows = append(rows, wrapText(terminalText(defaultText(item.Error, item.Output)), w)...)
	}
	return "Batch Sync Report", fmt.Sprintf("%d need attention", len(m.lastBatch)), rows, d.index, "[Enter] Open repo · [d] Dismiss · [Esc] Close"
}

func (m *app) copyText(value, label string) tea.Cmd {
	out := m.output
	return func() tea.Msg {
		_, err := fmt.Fprintf(out, "\x1b]52;c;%s\x07", base64.StdEncoding.EncodeToString([]byte(value)))
		return clipboardMsg{short: label, err: err}
	}
}

func (m *app) statusSlot() string {
	w := max(0, m.width*2/5)
	busy := m.activeBusy()
	switch {
	case busy != "":
		return m.styles.Brand.Background(tuiAccentSubtle).Render(" " + clip("⠋ "+terminalText(busy), max(0, w-2)) + " ")
	case m.lastErr != nil:
		suffix := " · [!] Details"
		if len(m.lastErr.actions) > 0 {
			suffix = " · [!] Fix/Details"
		}
		label := "✕ " + clip(m.lastErr.summary, max(0, w-lipgloss.Width("✕ "+suffix)))
		if w >= lipgloss.Width("✕ "+suffix)+1 {
			label += suffix
		}
		return m.styles.HealthErr.Bold(true).Background(tuiRemovedBg).Render(" " + clip(label, w) + " ")
	case m.toast.text != "":
		return lipgloss.NewStyle().Foreground(tuiToastFg).Background(tuiToastBg).
			Render(" " + clip("✓ "+m.toast.text, w) + " ")
	default:
		label := m.stageName()
		if m.stage.b.sha != "" && m.stage.mode == stageCommits {
			label = "Compare A↔B"
		}
		return m.styles.Brand.Background(tuiAccentSubtle).Render(" " + label + " ")
	}
}

type watcherRepoMsg struct {
	hostID string
	path   string
}

type watcherRefreshMsg struct {
	hostID string
	path   string
	loads  int
	repo   model.RepoSummary
	err    error
}

func (m *app) setWatcher(w groveapp.RepoSetter) {
	if m.watchCoord != nil {
		m.watchCoord.Close()
	}
	m.watchCoord = groveapp.NewWatcherCoordinator(w, groveapp.WatcherEchoWindow)
}

func (m *app) suppressWatcher(path string) {
	if m.watchCoord == nil {
		m.watchCoord = groveapp.NewWatcherCoordinator(nil, groveapp.WatcherEchoWindow)
	}
	m.watchCoord.Suppress(path, 0)
}

func (m *app) watchRepos() {
	if m.watchCoord != nil {
		m.watchCoord.QueueRepos(m.repos, false)
	}
}

func (m *app) invalidateWatchLoads() {
	if m.watchCancel != nil {
		m.watchCancel()
		m.watchCancel, m.watchCtx = nil, nil
	}
	m.watchLoadsID++
	clear(m.watchLoads)
}

func (m *app) refreshWatchedRepo(path string) tea.Cmd {
	return m.refreshWatchedRepoHost(groveapp.LocalHostID, path)
}

func (m *app) refreshWatchedRepoHost(hostID, path string) tea.Cmd {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID && m.watchCoord != nil && m.watchCoord.IsSuppressed(path) {
		return nil
	}
	loadKey := repoStateKey(hid, path)
	repos := m.hostReposSlice(hid)
	if m.isRepoBusy(hid, path) || m.watchLoads[loadKey] ||
		!slices.ContainsFunc(repos, func(repo model.RepoSummary) bool { return repo.Path == path }) {
		return nil
	}
	svc := m.servicesForHost(hid)
	if svc == nil || svc.Workspace == nil {
		return nil
	}
	if m.watchCtx == nil {
		m.watchCtx, m.watchCancel = context.WithCancel(m.ctx)
	}
	m.watchLoads[loadKey] = true
	ctx, ws, id := m.watchCtx, svc.Workspace, m.watchLoadsID
	return func() tea.Msg {
		repo, err := ws.RefreshRepo(workspace.WithSharedScanCache(gitexec.WithBackground(ctx)), path)
		return watcherRefreshMsg{hostID: hid, path: path, loads: id, repo: repo, err: err}
	}
}
