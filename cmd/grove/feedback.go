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
	summary, detail, command, repo string
	at                             time.Time
	batch                          bool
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
	d := &errorDetail{detail: err.Error(), repo: m.active.target(), at: time.Now()}
	var git *gitexec.GitError
	if errors.As(err, &git) {
		d.command = strings.Join(git.Cmd, " ")
		d.repo = git.Dir
		text = defaultText(text, strings.TrimSpace(git.Stderr))
	}
	d.summary = terminalText(strings.TrimSpace(strings.SplitN(defaultText(text, d.detail), "\n", 2)[0]))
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
		switch k {
		case "y":
			return m.copyText(m.lastErr.detail, "error details")
		case "d":
			m.lastErr, m.dialog = nil, nil
		default:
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

func (m *app) errorRows(w int) []string {
	d := m.lastErr
	if d == nil {
		return nil
	}
	lines := wrapText(d.summary, w)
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
		return "Error Details", "", m.errorRows(w), d.index, "[y] Copy · [d] Dismiss · [Esc] Close"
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
	switch {
	case m.busy != "":
		return m.styles.Brand.Background(tuiAccentSubtle).Render(" " + clip("⠋ "+terminalText(m.busy), max(0, w-2)) + " ")
	case m.lastErr != nil:
		const suffix = " · [!] Details"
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
	if m.busy != "" || m.watchLoads[loadKey] ||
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
		repo, err := ws.RefreshRepo(gitexec.WithBackground(ctx), path)
		return watcherRefreshMsg{hostID: hid, path: path, loads: id, repo: repo, err: err}
	}
}
