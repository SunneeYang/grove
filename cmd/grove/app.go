package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
)

type repoRow struct {
	group string
	repo  *model.RepoSummary
	tree  *model.WorktreeInfo
	last  bool
}

func (r repoRow) repoPath() string {
	if r.repo == nil {
		return ""
	}
	return r.repo.Path
}

func (r repoRow) target() string {
	if r.tree != nil {
		if r.tree.IsPrunable {
			return ""
		}
		return r.tree.Path
	}
	return r.repoPath()
}

func (r repoRow) matches(other repoRow) bool {
	if r.group != other.group || r.repoPath() != other.repoPath() {
		return false
	}
	if r.tree == nil || other.tree == nil {
		return r.tree == nil && other.tree == nil
	}
	return r.tree.Path == other.tree.Path
}

type preview struct {
	path   string
	files  []model.FileChange
	file   int
	lines  []model.DiffLine
	offset int
	result model.FileDiff
	busy   bool
	err    error
}

type app struct {
	ctx      context.Context
	svc      services
	styles   Styles
	groups   []string
	group    string
	repos    []model.RepoSummary
	rows     []repoRow
	selected int
	expanded map[string]bool
	folded   map[string]bool
	health   map[string]model.HealthStatus

	width, height int
	dirtyOnly     bool
	searching     bool
	query         string
	focusDiff     bool
	preview       preview
	previewID     int
	cancelPreview context.CancelFunc

	dialog      *dialog
	busy        string
	notice      string
	fetchStream <-chan model.Event
}

type scanMsg struct {
	repos []model.RepoSummary
	err   error
}

type filesMsg struct {
	id    int
	files []model.FileChange
	err   error
}

type diffMsg struct {
	id     int
	result model.FileDiff
	lines  []model.DiffLine
	err    error
}

type actionMsg struct {
	repo   model.RepoSummary
	lines  []string
	err    error
	origin *dialog
}

type lazygitExited struct {
	path string
	err  error
}

type fetchEventMsg struct {
	stream   <-chan model.Event
	progress model.BatchProgress
}

type fetchDoneMsg struct {
	repos  []model.RepoSummary
	result model.BatchResult
	err    error
}

func newApp(ctx context.Context, cfg *config.Config, svc services, group string) *app {
	return &app{
		ctx: ctx, svc: svc, styles: NewStyles(),
		groups: slices.Clone(cfg.Groups.Order), group: group,
		width: 100, height: 30,
		expanded: make(map[string]bool), folded: make(map[string]bool),
		health: make(map[string]model.HealthStatus),
		busy:   "Scanning repositories…",
	}
}

func (m *app) Init() tea.Cmd {
	ctx, ws := m.ctx, m.svc.workspace
	return func() tea.Msg {
		repos, err := ws.ScanAll(ctx)
		return scanMsg{repos, err}
	}
}

func (m *app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(1, msg.Width), max(1, msg.Height)
		m.scrollDiff(0)
	case tea.KeyMsg:
		cmd = m.key(msg)
	case scanMsg:
		m.busy = ""
		if msg.err == nil {
			m.repos = msg.repos
			clear(m.health)
		}
		m.setNotice("", msg.err)
		m.rebuildRows()
		cmd = m.selectPreview(true)
	case filesMsg:
		if msg.id == m.previewID {
			p := &m.preview
			p.files, p.err, p.busy = msg.files, msg.err, false
			if p.err == nil && len(p.files) > 0 {
				p.file = 0
				cmd = m.loadDiff(false)
			}
		}
	case diffMsg:
		if msg.id == m.previewID {
			m.preview.result, m.preview.lines = msg.result, msg.lines
			m.preview.err, m.preview.busy = msg.err, false
		}
	case fetchEventMsg:
		if msg.stream == m.fetchStream {
			m.busy = fetchProgress(msg.progress)
			cmd = listenFetch(msg.stream)
		}
	case fetchDoneMsg:
		m.busy, m.fetchStream = "", nil
		m.repos = msg.repos
		m.setNotice(fetchSummary(msg.result), msg.err)
		var firstFailure string
		for _, item := range msg.result.Items {
			delete(m.health, item.RepoPath)
			if firstFailure == "" && item.Error != "" {
				firstFailure = terminalText(item.RepoName + ": " + item.Error)
			}
		}
		if firstFailure != "" {
			m.notice += " · " + firstFailure
		}
		m.rebuildRows()
		cmd = m.selectPreview(true)
	case lazygitExited:
		cmd = m.mutate(msg.path, "Refreshing repository…", nil, func(context.Context) ([]string, error) {
			return nil, msg.err
		})
	case actionMsg:
		m.busy = ""
		m.applyAction(msg)
		if msg.repo.Path != "" || m.preview.path != m.current().target() {
			cmd = m.selectPreview(true)
		}
	case externalErrorMsg:
		m.setNotice("", msg.err)
	case worktreesMsg:
		if m.dialog == msg.origin {
			m.dialog.loadTrees(msg.trees, msg.err)
		}
	case healthMsg:
		if m.dialog == msg.origin {
			m.dialog.loading, m.dialog.report, m.dialog.err = false, msg.report, msg.err
			if msg.report.Status != "" {
				m.health[msg.origin.repoPath] = msg.report.Status
			}
		}
	}
	return m, cmd
}

func (m *app) key(key tea.KeyMsg) tea.Cmd {
	if key.String() == "ctrl+c" {
		return tea.Quit
	}
	if m.dialog != nil {
		return m.dialogKey(key)
	}
	if m.searching {
		switch key.String() {
		case "esc":
			m.query, m.searching = "", false
		case "enter":
			m.searching = false
			return nil
		default:
			m.query = editInput(m.query, key)
		}
		m.rebuildRows()
		return m.selectPreview(false)
	}

	row := m.current()
	switch key.String() {
	case "q":
		return tea.Quit
	case "?":
		m.dialog = &dialog{kind: "help"}
	case "/":
		m.searching = true
	case "esc":
		m.query = ""
		m.rebuildRows()
		return m.selectPreview(false)
	case "d":
		m.dirtyOnly = !m.dirtyOnly
		m.rebuildRows()
		return m.selectPreview(false)
	case "tab":
		m.focusDiff = !m.focusDiff
	case "j", "down":
		return m.move(1)
	case "k", "up":
		return m.move(-1)
	case "pgdown":
		if m.focusDiff {
			m.scrollDiff(m.diffViewportHeight())
		}
	case "pgup":
		if m.focusDiff {
			m.scrollDiff(-m.diffViewportHeight())
		}
	case " ":
		if len(m.rows) != 0 && !m.focusDiff {
			if row.repo == nil {
				m.folded[row.group] = !m.folded[row.group]
			} else {
				m.expanded[row.repo.Path] = !m.expanded[row.repo.Path]
			}
			m.rebuildRows()
			return m.selectPreview(false)
		}
	case "n", "p", "L", "s", "c":
		if m.focusDiff && m.busy == "" {
			return m.diffKey(key.String(), row)
		}
	case "r":
		if m.busy == "" {
			m.busy, m.notice = "Scanning repositories…", ""
			m.stopPreview()
			return m.Init()
		}
	case "R":
		if row.repo != nil && m.busy == "" {
			return m.mutate(row.repo.Path, "Refreshing repository…", nil, nil)
		}
	case "F", "ctrl+f":
		if m.busy == "" && len(m.rows) > 0 {
			if key.String() == "F" && row.repo != nil {
				return m.fetch([]string{row.repo.Path})
			}
			var paths []string
			for _, repo := range m.repos {
				if repo.Group == row.group {
					paths = append(paths, repo.Path)
				}
			}
			return m.fetch(paths)
		}
	case "enter":
		if row.target() != "" && m.busy == "" {
			return m.lazygit(row)
		}
	case "f", "o":
		if path := row.target(); path != "" {
			tool := workspace.ToolGitGUI
			if key.String() == "o" {
				tool = workspace.ToolEditor
			}
			ctx, ws := m.ctx, m.svc.workspace
			return func() tea.Msg { return externalErrorMsg{ws.OpenExternal(ctx, path, tool)} }
		}
	case "w", "H":
		if row.repo != nil && m.busy == "" {
			if key.String() == "w" {
				return m.openWorktrees(row)
			}
			return m.openHealth(row.repo.Path)
		}
	default:
		n, err := strconv.Atoi(key.String())
		if err == nil && n >= 0 && n <= min(9, len(m.groups)) {
			m.group = ""
			if n > 0 {
				m.group = m.groups[n-1]
			}
			m.rebuildRows()
			return m.selectPreview(false)
		}
	}
	return nil
}

func editInput(value string, key tea.KeyMsg) string {
	switch key.Type {
	case tea.KeyBackspace, tea.KeyCtrlH:
		_, size := utf8.DecodeLastRuneInString(value)
		return value[:len(value)-size]
	case tea.KeyCtrlU:
		return ""
	case tea.KeySpace:
		return value + " "
	case tea.KeyRunes:
		if key.Alt {
			return value
		}
		return value + strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, string(key.Runes))
	default:
		return value
	}
}

func (m *app) current() repoRow {
	if len(m.rows) == 0 {
		return repoRow{}
	}
	return m.rows[m.selected]
}

func (m *app) rebuildRows() {
	previous := m.current()
	var rows []repoRow
	var lastGroup string
	for i := range m.repos {
		repo := &m.repos[i]
		if !m.matchesFilters(*repo) {
			continue
		}
		if len(rows) == 0 || lastGroup != repo.Group {
			lastGroup = repo.Group
			rows = append(rows, repoRow{group: repo.Group})
		}
		if m.folded[repo.Group] {
			continue
		}
		rows = append(rows, repoRow{group: repo.Group, repo: repo})
		if m.expanded[repo.Path] {
			for i := range repo.Worktrees {
				rows = append(rows, repoRow{group: repo.Group, repo: repo, tree: &repo.Worktrees[i], last: i == len(repo.Worktrees)-1})
			}
		}
	}
	m.rows = rows
	m.selected = 0
	for _, match := range []func(repoRow) bool{
		previous.matches,
		func(r repoRow) bool { return r.repo != nil && r.tree == nil && r.repoPath() == previous.repoPath() },
		func(r repoRow) bool { return r.repo != nil },
	} {
		if index := slices.IndexFunc(rows, match); index >= 0 {
			m.selected = index
			break
		}
	}
}

func fuzzyMatch(query, value string) bool {
	for _, char := range strings.ToLower(query) {
		index := strings.IndexRune(value, char)
		if index < 0 {
			return false
		}
		value = value[index+utf8.RuneLen(char):]
	}
	return true
}

func (m *app) matchesFilters(repo model.RepoSummary) bool {
	if !inGroup(m.group, repo.Group) || (m.dirtyOnly && !isDirty(repo)) {
		return false
	}
	fields := []string{repo.Group, repo.Name, repo.Branch}
	for _, tree := range repo.Worktrees {
		fields = append(fields, tree.Branch)
	}
	for _, term := range strings.Fields(m.query) {
		if !slices.ContainsFunc(fields, func(field string) bool { return fuzzyMatch(term, strings.ToLower(field)) }) {
			return false
		}
	}
	return true
}

func (m *app) move(delta int) tea.Cmd {
	if m.focusDiff {
		m.scrollDiff(delta)
	} else if len(m.rows) > 0 {
		m.selected = min(len(m.rows)-1, max(0, m.selected+delta))
		return m.selectPreview(false)
	}
	return nil
}

func (m *app) scrollDiff(delta int) {
	maxOffset := max(0, len(m.preview.lines)-m.diffViewportHeight())
	m.preview.offset = min(maxOffset, max(0, m.preview.offset+delta))
}

func (m *app) stopPreview() {
	if m.cancelPreview != nil {
		m.cancelPreview()
	}
	m.previewID++
}

func (m *app) previewContext() (context.Context, int) {
	m.stopPreview()
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelPreview = cancel
	return ctx, m.previewID
}

func (m *app) selectPreview(refresh bool) tea.Cmd {
	if m.busy != "" {
		return nil
	}
	path := m.current().target()
	if !refresh && path == m.preview.path {
		return nil
	}
	m.preview = preview{path: path}
	if path == "" {
		m.stopPreview()
		return nil
	}
	m.preview.busy = true
	ctx, id := m.previewContext()
	svc := m.svc.diff
	return func() tea.Msg {
		if err := requireCheckout(path); err != nil {
			return filesMsg{id: id, err: err}
		}
		files, err := svc.ListChanges(ctx, path)
		return filesMsg{id, files, err}
	}
}

func (m *app) loadDiff(force bool) tea.Cmd {
	p := &m.preview
	path, file := p.path, p.files[p.file]
	p.result, p.lines, p.offset, p.err, p.busy = model.FileDiff{}, nil, 0, nil, true
	ctx, id := m.previewContext()
	svc := m.svc.diff
	return func() tea.Msg {
		result, err := svc.GetFileDiff(ctx, path, file.Path, diff.DiffOptions{Staged: file.Staged, Force: force, Highlight: true})
		var lines []model.DiffLine
		for _, hunk := range result.Hunks {
			lines = append(lines, model.DiffLine{Kind: model.DiffMeta, Text: hunk.Header})
			lines = append(lines, hunk.Lines...)
		}
		result.Raw, result.Hunks = "", nil
		return diffMsg{id, result, lines, err}
	}
}

func (m *app) diffKey(key string, row repoRow) tea.Cmd {
	p := &m.preview
	if p.path == "" || len(p.files) == 0 {
		return nil
	}
	switch key {
	case "n", "p":
		index := p.file + 1
		if key == "p" {
			index = p.file - 1
		}
		if index >= 0 && index < len(p.files) {
			p.file = index
			return m.loadDiff(false)
		}
	case "L":
		if p.result.TooLarge && !p.result.IsBinary {
			return m.loadDiff(true)
		}
	case "s":
		file, path := p.files[p.file], p.path
		paths := []string{file.Path}
		if file.Status == "R" && file.OldPath != "" {
			paths = append(paths, file.OldPath)
		}
		svc := m.svc.diff
		return m.mutate(row.repoPath(), "Updating index…", nil, func(ctx context.Context) ([]string, error) {
			if err := requireCheckout(path); err != nil {
				return nil, err
			}
			if file.Staged {
				return []string{"Unstaged " + file.Path}, svc.UnstageFiles(ctx, path, paths)
			}
			return []string{"Staged " + file.Path}, svc.StageFiles(ctx, path, paths)
		})
	case "c":
		m.dialog = &dialog{kind: "commit", repoPath: row.repoPath(), target: p.path}
	}
	return nil
}

type externalErrorMsg struct{ err error }

func (m *app) lazygit(row repoRow) tea.Cmd {
	path, err := exec.LookPath("lazygit")
	if err != nil {
		for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
			path, err = exec.LookPath(filepath.Join(dir, "lazygit"))
			if err == nil {
				break
			}
		}
	}
	if err != nil {
		m.setNotice("", err)
		return nil
	}
	target, repoPath := row.target(), row.repoPath()
	if err := requireCheckout(target); err != nil {
		m.setNotice("Repository unavailable", err)
		return nil
	}
	cmd := exec.CommandContext(m.ctx, path)
	cmd.Dir = target
	m.busy, m.notice = "Running lazygit…", ""
	m.stopPreview()
	return tea.ExecProcess(cmd, func(err error) tea.Msg { return lazygitExited{repoPath, err} })
}

func requireCheckout(path string) error {
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		return fmt.Errorf("checkout %q: %w", path, err)
	}
	return nil
}

func (m *app) fetch(paths []string) tea.Cmd {
	ctx, svc := m.ctx, m.svc
	stream, unsubscribe := svc.bus.Subscribe(len(paths) + 1)
	m.fetchStream = stream
	m.busy, m.notice = "Fetching repositories…", ""
	m.stopPreview()
	return tea.Batch(listenFetch(stream), func() tea.Msg {
		defer unsubscribe()
		result, err := svc.workspace.BatchFetch(ctx, paths)
		return fetchDoneMsg{svc.workspace.GetCached(), result, err}
	})
}

func listenFetch(stream <-chan model.Event) tea.Cmd {
	return func() tea.Msg {
		for event := range stream {
			if event.Type == model.EventBatchProgress && event.Batch != nil {
				return fetchEventMsg{stream, *event.Batch}
			}
		}
		return nil
	}
}

func (m *app) mutate(repoPath, label string, origin *dialog, run func(context.Context) ([]string, error)) tea.Cmd {
	m.busy, m.notice = label, ""
	m.stopPreview()
	ctx, ws := m.ctx, m.svc.workspace
	return func() tea.Msg {
		result := actionMsg{origin: origin}
		if run != nil {
			result.lines, result.err = run(ctx)
		}
		repo, err := ws.RefreshRepo(ctx, repoPath)
		result.repo = repo
		result.err = errors.Join(result.err, err)
		return result
	}
}

func (m *app) applyAction(msg actionMsg) {
	if msg.repo.Path != "" {
		if index := slices.IndexFunc(m.repos, func(repo model.RepoSummary) bool { return repo.Path == msg.repo.Path }); index >= 0 {
			m.repos[index] = msg.repo
		}
		delete(m.health, msg.repo.Path)
		m.rebuildRows()
	}
	if msg.origin != nil && m.dialog == msg.origin {
		m.dialog.finish(msg)
		return
	}
	m.setNotice(strings.Join(msg.lines, " · "), msg.err)
}

func (m *app) setNotice(text string, err error) {
	m.notice = terminalText(text)
	if err != nil {
		if m.notice != "" {
			m.notice += " · "
		}
		m.notice += terminalText(err.Error())
	}
}

func (m *app) commit(d *dialog) tea.Cmd {
	message := strings.TrimSpace(d.input)
	if message == "" {
		d.err = errors.New("Enter a commit message")
		return nil
	}
	path, svc := d.target, m.svc.diff
	return m.mutate(d.repoPath, "Committing staged changes…", d, func(ctx context.Context) ([]string, error) {
		if err := requireCheckout(path); err != nil {
			return nil, err
		}
		hash, err := svc.Commit(ctx, path, diff.CommitOptions{Message: message})
		if err != nil {
			return nil, err
		}
		return []string{fmt.Sprintf("Committed %s", hash)}, nil
	})
}

func (m *app) createWorktree(d *dialog) tea.Cmd {
	branch := strings.TrimSpace(d.input)
	if branch == "" {
		d.err = errors.New("Enter a branch name")
		return nil
	}
	path, svc, newBranch := d.repoPath, m.svc.worktree, d.newBranch
	return m.mutate(path, "Creating worktree…", d, func(ctx context.Context) ([]string, error) {
		info, err := svc.Create(ctx, path, worktree.CreateOptions{Branch: branch, NewBranch: newBranch})
		if err != nil {
			return nil, err
		}
		return []string{"Created worktree at " + info.Path}, nil
	})
}

func (m *app) removeWorktree(d *dialog, tree model.WorktreeInfo) tea.Cmd {
	path, svc := d.repoPath, m.svc.worktree
	opts := worktree.RemoveOptions{Force: d.force, DeleteBranch: d.deleteBranch, DeleteOnlyIfMerged: true}
	return m.mutate(path, "Removing worktree…", d, func(ctx context.Context) ([]string, error) {
		err := svc.SafeRemove(ctx, path, tree.Path, opts)
		if err != nil {
			return nil, err
		}
		return []string{"Removed worktree at " + tree.Path}, nil
	})
}
