package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
)

type paneFocus int

const (
	paneWorkspaces paneFocus = iota
	paneRefs
	paneStage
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
	return r.group == other.group && r.repoPath() == other.repoPath() && r.target() == other.target() &&
		(r.tree == nil) == (other.tree == nil)
}

type repoData struct {
	branches     []model.BranchInfo
	tags         []model.TagInfo
	stashes      []model.StashItem
	changes      []model.FileChange
	changeErr    error
	head, branch string
	dirty        bool
	op           model.RepoOperationState
	progress     branch.RebaseProgress
	flow         model.GitFlowConfig
	lfs          model.LFSStatus
	err          error
}

type app struct {
	ctx           context.Context
	cfg           *config.Config
	svc           services
	styles        Styles
	output        io.Writer
	width, height int
	focus, rail   paneFocus
	hidden        [2]bool
	zoom          bool

	groups               []string
	group                string
	repos                []model.RepoSummary
	rows                 []repoRow
	selected             int
	expanded, folded     map[string]bool
	health               map[string]model.HealthStatus
	dirtyOnly, multiOnly bool

	active       repoRow
	data         repoData
	repoLoad     request
	tagsLoadedID int
	repoCache    repoCache
	refIndex     int
	refFold      map[string]bool
	showTags     bool
	stage        stageState
	searching    bool
	queries      [4]string
	dialog       *dialog
	busy         string
	fetchStream  <-chan model.Event

	configPath           string
	configWrites         configWrites
	systemDark           bool
	watcher              *workspace.RepoWatcher
	watchLoads           map[string]bool
	watchLoadsID         int
	watchCtx             context.Context
	watchCancel          context.CancelFunc
	suppressWatcherUntil map[string]time.Time
	watchSyncMu          sync.Mutex
	watchSyncNext        []model.RepoSummary
	watchSyncPending     bool
	watchSyncActive      bool
	toast                toast
	toastTimer   func(int) tea.Cmd
	lastErr      *errorDetail
	lastBatch    []model.BatchItemResult
	apps         *workspace.InstalledApps
	appsBusy     bool
	lastClick    clickState
	viewports    [viewportCount]listViewport
}

type request struct {
	id     int
	cancel context.CancelFunc
}

func (r *request) stop() {
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.id++
}

func (r *request) start(parent context.Context) (context.Context, int) {
	r.stop()
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	return ctx, r.id
}

type scanMsg struct {
	repos []model.RepoSummary
	err   error
}

type repoMsg struct {
	id          int
	path        string
	repoPath    string
	checkoutErr bool
	data        repoData
}

type tagsMsg struct {
	id   int
	path string
	tags []model.TagInfo
	err  error
}

type actionMsg struct {
	repoPath string
	repo     model.RepoSummary
	lines    []string
	err      error
	origin   *dialog
	write    bool
}

type externalErrorMsg struct{ err error }
type lazygitReady struct {
	cmd  *exec.Cmd
	path string
	err  error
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
	m := &app{
		ctx: ctx, cfg: cfg, svc: svc, styles: NewStyles(), output: io.Discard,
		groups: slices.Clone(cfg.Groups.Order), group: group, width: 100, height: 30,
		expanded: make(map[string]bool), folded: make(map[string]bool), refFold: make(map[string]bool),
		health: make(map[string]model.HealthStatus), watchLoads: make(map[string]bool),
		suppressWatcherUntil: make(map[string]time.Time),
		toastTimer:           expireToast,
	}
	m.resetStage()
	if len(cfg.Roots) == 0 {
		m.dialog = &dialog{kind: "onboarding", settings: &settingsState{next: cfg.Clone()}}
	} else {
		m.busy = "Scanning repositories…"
	}
	return m
}

func (m *app) Init() tea.Cmd {
	if m.dialog != nil && m.dialog.kind == "onboarding" {
		return nil
	}
	ctx, ws := m.ctx, m.svc.workspace
	return func() tea.Msg {
		repos, err := ws.ScanAll(ctx)
		return scanMsg{repos, err}
	}
}

func (m *app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	wasBusy := m.busy
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(1, msg.Width), max(1, msg.Height)
	case tea.KeyMsg:
		if m.dialog == nil {
			clear(m.viewports[:])
		}
		cmd = m.key(msg)
	case tea.MouseMsg:
		cmd = m.handleMouse(msg)
	case toastExpireMsg:
		if m.toast.id == msg.id {
			m.toast.text = ""
		}
	case installedAppsMsg:
		m.apps, m.appsBusy = &msg.apps, false
	case watcherRepoMsg:
		cmd = m.refreshWatchedRepo(msg.path)
	case watcherRefreshMsg:
		if msg.loads == m.watchLoadsID {
			delete(m.watchLoads, msg.path)
			if m.busy == "" {
				m.setNotice("", msg.err)
				m.repoCache.invalidateRepo(msg.path)
				if m.replaceRepo(msg.repo, false) && msg.err == nil && msg.path == m.active.repoPath() {
					cmd = m.loadRepo()
				}
			}
		}
	case scanMsg:
		m.busy = ""
		if msg.err == nil {
			m.repoCache.clear()
			m.repos = msg.repos
			watchCmd := m.watchRepos()
			clear(m.health)
			m.rebuildRows()
			m.syncActive()
			if m.active.target() == "" {
				cmd = tea.Batch(watchCmd, m.activate(m.current(), false))
			} else {
				cmd = tea.Batch(watchCmd, m.loadRepo())
			}
		}
		if msg.err != nil {
			m.setNotice("", msg.err)
		} else if i := slices.IndexFunc(m.repos, func(repo model.RepoSummary) bool { return repo.LastError != "" }); i >= 0 {
			repo := m.repos[i]
			m.setNotice(repo.Name+": "+repo.LastError, errors.New(repo.LastError))
			m.lastErr.repo = repo.Path
		}
	case repoMsg:
		if msg.id == m.repoLoad.id {
			enteredConflict := msg.data.op.HasConflicts && !m.data.op.HasConflicts
			prevTags := m.data.tags
			m.data = msg.data
			if m.tagsLoadedID == msg.id || !msg.checkoutErr {
				m.data.tags = prevTags
			}
			if msg.data.err == nil && msg.data.changeErr == nil {
				m.repoCache.put(msg.path, msg.repoPath, m.data)
			} else if msg.checkoutErr {
				delete(m.repoCache.entries, msg.path)
			}
			m.setNotice("", errors.Join(msg.data.err, msg.data.changeErr))
			if enteredConflict {
				if m.dialog != nil && m.dialog.kind == "results" {
					m.dialog = nil
				}
				m.jumpFocus(paneStage)
			}
			switch m.stage.mode {
			case stageChanges:
				cmd = m.inspect()
			case stageStash:
				index := slices.IndexFunc(m.data.stashes, func(st model.StashItem) bool { return st.Hash == m.stage.stash.Hash })
				if index >= 0 {
					m.stage.stash = m.data.stashes[index]
					cmd = m.inspect()
				} else if m.data.err == nil {
					cmd = m.showStage(m.stage.previous)
				}
			}
		}
	case tagsMsg:
		if msg.id == m.repoLoad.id {
			if msg.err != nil {
				m.setNotice("", msg.err)
				break
			}
			m.tagsLoadedID = msg.id
			prevRows := m.refRows()
			m.data.tags = msg.tags
			m.repoCache.putTags(msg.path, msg.tags)
			m.syncRefIndex(prevRows)
		}
	case graphMsg:
		cmd = m.applyGraph(msg)
		if msg.id == m.stage.graphLoad.id {
			m.setNotice("", msg.err)
		}
	case inspectorMsg:
		if msg.id == m.stage.previewLoad.id {
			m.setNotice("", msg.err)
		}
		cmd = m.applyInspector(msg)
	case diffConfigMsg:
		if msg.err != nil && msg.id == m.configWrites.id {
			m.configError(msg.err)
		}
	case patchPreviewMsg:
		m.applyPatchPreview(msg)
	case patchMsg:
		m.applyPatch(msg)
		if msg.id == m.stage.previewLoad.id {
			m.setNotice("", msg.err)
		}
	case resolvedMsg:
		if msg.id != m.repoLoad.id {
			break
		}
		if msg.err == nil {
			if msg.compare {
				cmd = m.markCompare(msg.sha, msg.name)
			} else {
				m.stage.mode, m.stage.focus = stageCommits, stageGraph
				m.jumpFocus(paneStage)
				m.stage.filePath, m.queries[2], m.stage.selectSHA = "", "", msg.sha
				cmd = m.loadGraph(false)
			}
		} else {
			m.setNotice("", msg.err)
		}
	case fetchEventMsg:
		if msg.stream == m.fetchStream {
			action := "Fetching"
			if msg.progress.Operation == "pull" {
				action = "Pulling"
			}
			m.busy = fmt.Sprintf("%s %d/%d…", action, msg.progress.Completed, msg.progress.Total)
			cmd = listenFetch(msg.stream)
		}
	case fetchDoneMsg:
		m.busy, m.fetchStream = "", nil
		for _, repo := range msg.repos {
			m.repoCache.invalidateRepo(repo.Path)
		}
		for _, item := range msg.result.Items {
			if !item.Skipped && item.Error == "" && item.RepoPath != "" {
				m.repoCache.invalidateRepo(item.RepoPath)
				m.suppressWatcher(item.RepoPath)
			}
		}
		m.mergeBatchRepos(msg.repos)
		watchCmd := m.watchRepos()
		m.finishBatch(msg)
		cmd = tea.Batch(watchCmd, m.loadRepo())
	case lazygitReady:
		if msg.err != nil {
			m.busy = ""
			m.setNotice("", msg.err)
		} else {
			cmd = tea.ExecProcess(msg.cmd, func(err error) tea.Msg { return lazygitExited{msg.path, err} })
		}
	case lazygitExited:
		cmd = m.mutate(msg.path, "Refreshing repository…", nil, func(context.Context) ([]string, error) { return nil, msg.err })
	case actionMsg:
		m.busy = ""
		repoPath := defaultText(msg.repoPath, msg.repo.Path)
		if repoPath != "" {
			m.repoCache.invalidateRepo(repoPath)
			if msg.write {
				m.suppressWatcher(repoPath)
			}
		}
		m.applyAction(msg)
		if msg.repo.Path == m.active.repoPath() && msg.repo.Path != "" {
			cmd = m.loadRepo()
		}
	case externalErrorMsg:
		m.setNotice("", msg.err)
	case clipboardMsg:
		if msg.err != nil {
			m.setNotice("", msg.err)
		} else {
			m.setNotice("Copied "+msg.short, nil)
		}
	case worktreesMsg:
		if m.dialog == msg.origin {
			m.dialog.loadTrees(msg.trees, msg.err)
			m.setNotice("", msg.err)
		}
	case healthMsg:
		if m.dialog == msg.origin {
			m.dialog.loading, m.dialog.report, m.dialog.err = false, msg.report, msg.err
			m.setNotice("", msg.err)
			if msg.report.Status != "" {
				m.health[msg.origin.repoPath] = msg.report.Status
			}
		}
	case checkoutMsg:
		if m.dialog == msg.origin {
			m.setNotice("", msg.err)
		}
		cmd = m.applyCheckout(msg)
	case amendSubjectMsg:
		if m.dialog == msg.origin && msg.origin.checked(0) && msg.origin.value(0) == "" && msg.origin.value(1) == "" {
			msg.origin.fields[0].value = msg.subject
			msg.origin.fields[1].value = msg.body
			msg.origin.err = msg.err
			m.setNotice("", msg.err)
		}
	case lfsDialogMsg:
		if m.dialog == msg.origin && msg.id == msg.origin.loadID {
			m.setNotice("", msg.err)
		}
		cmd = m.applyLFSDialog(msg)
	}
	if wasBusy == "" && m.busy != "" {
		m.invalidateWatchLoads()
	}
	if m.busy == "" && m.toast.text != "" && !m.toast.armed && m.toastTimer != nil {
		m.toast.armed = true
		cmd = tea.Batch(cmd, m.toastTimer(m.toast.id))
	}
	return m, cmd
}

func (m *app) key(key tea.KeyMsg) tea.Cmd {
	k := key.String()
	if k == "ctrl+c" {
		return m.quit()
	}
	if m.dialog != nil {
		return m.dialogKey(key)
	}
	if m.searching {
		switch k {
		case "enter":
			m.searching = false
		case "esc":
			m.searching = false
			return m.applySearch("")
		default:
			return m.applySearch(editInput(m.query(), key))
		}
		return nil
	}
	switch k {
	case "q":
		return m.quit()
	case "o":
		if m.busy == "" {
			m.dialog = &dialog{kind: "open-in"}
		}
	case "ctrl+k", ":":
		m.dialog = &dialog{kind: "palette"}
	case ",":
		return m.openSettings(settingsAppearance)
	case "!":
		m.openFeedback()
	case "?":
		m.dialog = &dialog{kind: "help"}
	case "1", "2", "3":
		m.jumpFocus(paneFocus(k[0] - '1'))
	case "[", "]":
		target := paneWorkspaces
		if k == "]" {
			target = paneRefs
		}
		switch {
		case m.width < narrowWidth:
			m.jumpFocus(target)
		case m.width < wideWidth && m.rail != target:
			m.hidden[target], m.rail = false, target
			if m.focus != paneStage {
				m.jumpFocus(target)
			}
		default:
			m.hidden[target] = !m.hidden[target]
			if m.hidden[target] && m.focus == target {
				m.jumpFocus(paneStage)
			}
		}
	case "\\":
		if m.active.target() != "" {
			if m.stage.mode == stageChanges {
				return m.showStage(stageCommits)
			}
			return m.showStage(stageChanges)
		}
	case "z":
		m.zoom = !m.zoom
	case "esc":
		if m.zoom {
			m.zoom = false
			return nil
		}
		if m.focus == paneStage {
			return m.stageEscape()
		}
		return m.applySearch("")
	case "/":
		m.searching = true
	case "ctrl+r":
		if m.busy != "" {
			return nil
		}
		m.busy = "Scanning repositories…"
		m.repoCache.clear()
		m.stopLoads()
		return m.Init()
	case "tab", "shift+tab":
		delta := 1
		if k == "shift+tab" {
			delta = -1
		}
		if m.focus == paneStage {
			m.cycleStage(delta)
			return nil
		}
		m.cyclePane(delta)
	case "h", "l", "left", "right":
		return m.horizontal(k)
	case "R", "F", "p", "P", "S", "H", "L", "G", "E", "O", "C", "A":
		if m.busy != "" || m.active.target() == "" {
			return nil
		}
		return m.repoKey(k)
	default:
		switch m.focus {
		case paneWorkspaces:
			return m.workspaceKey(k)
		case paneRefs:
			return m.refsKey(k)
		case paneStage:
			return m.stageKey(k)
		}
	}
	return nil
}

func (m *app) jumpFocus(pane paneFocus) {
	m.focus = pane
	if pane != paneStage {
		m.hidden[pane], m.rail = false, pane
	}
}

func (m *app) cyclePane(delta int) {
	for range 3 {
		next := paneFocus((int(m.focus) + delta + 3) % 3)
		m.focus = next
		if next == paneStage || !m.hidden[next] {
			m.jumpFocus(next)
			return
		}
	}
}

func (m *app) horizontal(k string) tea.Cmd {
	left := k == "h" || k == "left"
	if m.focus == paneStage {
		if m.stage.focus == stageFiles && k == "h" {
			if _, ok := m.stage.file(); ok {
				return m.fileHistory()
			}
		}
		if m.stage.focus == stageDiff && (k == "left" || k == "right") {
			return m.patchKey(k)
		}
		if m.stage.focus == stageDiff && left {
			m.stage.focus = stageFiles
			return nil
		}
		if m.stage.focus == stageFiles && !left {
			m.stage.focus = stageDiff
			return nil
		}
	}
	delta := 1
	if left {
		delta = -1
	}
	m.cyclePane(delta)
	return nil
}

func (m *app) cycleStage(delta int) {
	if m.stage.mode != stageCommits {
		if m.stage.focus == stageFiles {
			m.stage.focus = stageDiff
		} else {
			m.stage.focus = stageFiles
		}
		return
	}
	if m.stage.metadata && m.stage.b.sha == "" {
		if m.stage.focus == stageGraph {
			m.stage.focus = stageDiff
		} else {
			m.stage.focus = stageGraph
		}
		return
	}
	m.stage.focus = stageFocus((int(m.stage.focus) + delta + 3) % 3)
}

func (m *app) repoKey(k string) tea.Cmd {
	svc, path := m.svc, m.active.target()
	switch k {
	case "R":
		if m.focus == paneRefs {
			rows := m.refRows()
			if m.refIndex < len(rows) && rows[m.refIndex].kind == "branch" && !rows[m.refIndex].branch.IsRemote {
				return m.refAction("R", rows[m.refIndex])
			}
		}
		return m.mutate(m.active.repoPath(), "Refreshing repository…", nil, nil)
	case "F":
		return m.batch([]string{m.active.repoPath()}, false)
	case "p":
		m.dialog = &dialog{kind: "pull"}
	case "P":
		if m.focus == paneRefs {
			rows := m.refRows()
			if m.refIndex < len(rows) && rows[m.refIndex].kind == "tag" {
				return m.refAction("P", rows[m.refIndex])
			}
		}
		if m.guardOperation() {
			return nil
		}
		branches := m.data.branches
		return m.repoAction("Pushing…", nil, func(ctx context.Context) (string, error) {
			opts := diffPushOptions(branches)
			return svc.diff.Push(ctx, path, opts)
		})
	case "S":
		if m.focus == paneStage && m.stage.mode == stageChanges {
			if file, ok := m.stage.file(); ok {
				m.openStash(file.Path)
				return nil
			}
		}
		m.openStash("")
	case "H":
		return m.openHealth(m.active.repoPath())
	case "L":
		return m.openLFS()
	case "G":
		return m.openFlow()
	case "E":
		return m.lazygit()
	case "O":
		ctx := m.ctx
		return func() tea.Msg {
			url, err := svc.diff.BuildMRURL(ctx, path, "")
			if err == nil {
				err = openMRURL(ctx, url)
			}
			return externalErrorMsg{err}
		}
	case "C":
		if m.data.op.InProgress {
			return m.branchAction("Continuing operation…", nil, func(ctx context.Context) (model.BranchOpResult, error) {
				return svc.branch.ContinueOperation(ctx, path)
			})
		}
		return m.stageKey(k)
	case "A":
		if m.data.op.InProgress {
			m.openConfirm("Abort "+string(m.data.op.Kind), "Abort the current Git operation?", true, "", func(ctx context.Context, _ bool) (string, error) {
				return "Operation aborted", svc.branch.AbortOperation(ctx, path)
			})
			return nil
		}
		if m.focus == paneStage && m.stage.mode == stageChanges {
			return m.openCommit(true)
		}
	}
	return nil
}

func openMRURL(ctx context.Context, url string) error {
	for _, name := range []string{"open", "xdg-open"} {
		if path, err := exec.LookPath(name); err == nil {
			return exec.CommandContext(ctx, path, url).Run()
		}
	}
	return errors.New("open merge request URL: neither open nor xdg-open found on PATH")
}

func (m *app) guardOperation() bool {
	if !m.data.op.InProgress {
		return false
	}
	m.setNotice("Finish or abort the current Git operation first.", nil)
	return true
}

func (m *app) stopLoads() {
	m.repoLoad.stop()
	m.stage.graphLoad.stop()
	m.stage.previewLoad.stop()
}

func (m *app) quit() tea.Cmd {
	m.stopLoads()
	return tea.Quit
}

func (m *app) current() repoRow {
	if m.selected < 0 || m.selected >= len(m.rows) {
		return repoRow{}
	}
	return m.rows[m.selected]
}

func (m *app) syncActive() {
	old := m.active
	if old.repo == nil {
		return
	}
	for i := range m.repos {
		r := &m.repos[i]
		if r.Path != old.repo.Path {
			continue
		}
		m.active = repoRow{group: r.Group, repo: r}
		if old.tree != nil {
			for j := range r.Worktrees {
				if r.Worktrees[j].Path == old.tree.Path && !r.Worktrees[j].IsPrunable {
					m.active.tree = &r.Worktrees[j]
					break
				}
			}
		}
		return
	}
	m.active = repoRow{}
	m.data = repoData{}
	m.resetStage()
}

func (m *app) activate(row repoRow, jump bool) tea.Cmd {
	if row.target() == "" {
		return nil
	}
	m.active, m.data = row, repoData{}
	m.resetStage()
	m.refIndex, m.showTags = 1, false
	clear(m.refFold)
	clear(m.queries[1:])
	if jump {
		m.jumpFocus(paneStage)
	}
	return m.loadRepo()
}

func (m *app) resetStage() {
	m.stopLoads()
	graphLoad, previewLoad := m.stage.graphLoad, m.stage.previewLoad
	m.stage = newStage()
	m.stage.split = m.cfg.UI.DiffMode == config.DiffSideBySide
	m.stage.flat = !m.cfg.UI.FileTreeMode
	if m.cfg.UI.HistorySort == "topo" {
		m.stage.sort = model.SortByTopo
	}
	m.stage.graphLoad, m.stage.previewLoad = graphLoad, previewLoad
}

const repoCacheCapacity = 16

type repoCacheEntry struct {
	repoPath string
	used     uint64
	data     repoData
}

type repoCache struct {
	clock   uint64
	entries map[string]*repoCacheEntry
}

func (c *repoCache) get(target string) (repoData, bool) {
	if c.entries == nil || target == "" {
		return repoData{}, false
	}
	entry, ok := c.entries[target]
	if !ok {
		return repoData{}, false
	}
	c.clock++
	entry.used = c.clock
	return entry.data, true
}

func (c *repoCache) put(target, repoPath string, data repoData) {
	if target == "" {
		return
	}
	if c.entries == nil {
		c.entries = make(map[string]*repoCacheEntry, repoCacheCapacity)
	}
	entry := c.entries[target]
	if entry == nil {
		if len(c.entries) >= repoCacheCapacity {
			var oldest string
			for k, item := range c.entries {
				if oldest == "" || item.used < c.entries[oldest].used {
					oldest = k
				}
			}
			delete(c.entries, oldest)
		}
		entry = &repoCacheEntry{}
		c.entries[target] = entry
	}
	if repoPath != "" {
		entry.repoPath = repoPath
	}
	data.err, data.changeErr = nil, nil
	entry.data = data
	c.clock++
	entry.used = c.clock
}

func (c *repoCache) putTags(target string, tags []model.TagInfo) {
	if c.entries == nil || target == "" {
		return
	}
	if entry, ok := c.entries[target]; ok {
		entry.data.tags = tags
		c.clock++
		entry.used = c.clock
	}
}

func (c *repoCache) invalidateRepo(repoPath string) {
	if c.entries == nil || repoPath == "" {
		return
	}
	for target, entry := range c.entries {
		if target == repoPath || entry.repoPath == repoPath {
			delete(c.entries, target)
		}
	}
}

func (c *repoCache) clear() {
	clear(c.entries)
}

func refRowMatches(a, b refRow) bool {
	if a.kind != b.kind {
		return false
	}
	switch a.kind {
	case "section", "remote":
		return a.key == b.key
	case "branch", "tag":
		return a.ref == b.ref
	case "stash":
		return a.stash.Hash == b.stash.Hash && a.stash.Ref == b.stash.Ref
	case "changes", "commits", "more-tags":
		return true
	default:
		return a.name == b.name
	}
}

func (m *app) syncRefIndex(prev []refRow) {
	next := m.refRows()
	if len(next) == 0 {
		m.refIndex = 0
		return
	}
	if m.refIndex >= 0 && m.refIndex < len(prev) {
		wanted := prev[m.refIndex]
		if i := slices.IndexFunc(next, func(r refRow) bool { return refRowMatches(r, wanted) }); i >= 0 {
			m.refIndex = i
			return
		}
	}
	m.refIndex = clamp(m.refIndex, 0, len(next)-1)
}

func (m *app) loadRepo() tea.Cmd {
	path, row := m.active.target(), m.active
	if path == "" {
		return nil
	}
	ctx, id := m.repoLoad.start(m.ctx)
	svc := m.svc
	repoPath := row.repoPath()
	head, branchName := row.repo.HeadSHA, row.repo.Branch
	if row.tree != nil {
		head, branchName = row.tree.HeadSHA, row.tree.Branch
	}
	prevHead := m.data.head
	if cached, ok := m.repoCache.get(path); ok && (cached.head == head || m.data.head == "") {
		m.data = cached
	}
	repoCmd := func() tea.Msg {
		var d repoData
		if err := requireCheckout(path); err != nil {
			d.err = err
			return repoMsg{id: id, path: path, repoPath: repoPath, checkoutErr: true, data: d}
		}
		d.head, d.branch = head, branchName
		bgCtx := gitexec.WithBackground(ctx)
		var (
			wg        sync.WaitGroup
			branchErr error
			stashErr  error
			opErr     error
			flowErr   error
			lfsErr    error
		)
		wg.Go(func() { d.branches, branchErr = svc.branch.ListBranches(ctx, path) })
		wg.Go(func() { d.stashes, stashErr = svc.stash.List(ctx, path) })
		wg.Go(func() { d.op, d.progress, opErr = svc.branch.OperationStateWithProgress(ctx, path) })
		wg.Go(func() { d.flow, flowErr = svc.gitflow.Detect(bgCtx, path) })
		wg.Go(func() { d.lfs, lfsErr = svc.lfs.Status(bgCtx, path) })
		wg.Go(func() { d.changes, d.changeErr = svc.diff.ListChanges(ctx, path) })
		wg.Wait()
		d.err = errors.Join(branchErr, stashErr, opErr, flowErr, lfsErr)
		d.dirty = len(d.changes) > 0 || d.changeErr != nil
		return repoMsg{id: id, path: path, repoPath: repoPath, data: d}
	}
	tagsCmd := func() tea.Msg {
		if err := requireCheckout(path); err != nil {
			return tagsMsg{id: id, path: path, err: err}
		}
		tags, err := svc.branch.ListTags(gitexec.WithBackground(ctx), path, math.MaxInt32)
		return tagsMsg{id: id, path: path, tags: tags, err: err}
	}
	if prevHead != head && m.queries[2] == "" && m.stage.filePath == "" {
		m.stage.selectSHA = head
	}
	return tea.Batch(repoCmd, tagsCmd, m.loadGraph(false))
}

func (m *app) batch(paths []string, pull bool) tea.Cmd {
	if len(paths) == 0 {
		m.setNotice("No matching repositories.", nil)
		return nil
	}
	ctx, svc := m.ctx, m.svc
	stream, unsubscribe := svc.bus.Subscribe(len(paths) + 1)
	m.fetchStream = stream
	m.busy = "Fetching repositories…"
	run := svc.workspace.BatchFetch
	if pull {
		m.busy = "Pulling repositories…"
		run = svc.workspace.BatchPullFF
	}
	return tea.Batch(listenFetch(stream), func() tea.Msg {
		defer unsubscribe()
		result, err := run(ctx, paths)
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

func (m *app) lazygit() tea.Cmd {
	target, repoPath, ctx := m.active.target(), m.active.repoPath(), m.ctx
	m.busy = "Opening lazygit…"
	return func() tea.Msg {
		if err := requireCheckout(target); err != nil {
			return lazygitReady{err: err}
		}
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
			return lazygitReady{err: err}
		}
		cmd := exec.CommandContext(ctx, path)
		cmd.Dir = target
		return lazygitReady{cmd: cmd, path: repoPath}
	}
}

func requireCheckout(path string) error {
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		return fmt.Errorf("checkout %q: %w", path, err)
	}
	return nil
}

func (m *app) mutate(repoPath, label string, origin *dialog, run func(context.Context) ([]string, error)) tea.Cmd {
	m.busy = label
	ctx, ws := m.ctx, m.svc.workspace
	isWrite := run != nil
	return func() tea.Msg {
		result := actionMsg{repoPath: repoPath, origin: origin, write: isWrite}
		if run != nil {
			result.lines, result.err = run(ctx)
		}
		repo, err := ws.RefreshRepo(ctx, repoPath)
		result.repo, result.err = repo, errors.Join(result.err, err)
		return result
	}
}

func (m *app) repoAction(label string, origin *dialog, run func(context.Context) (string, error)) tea.Cmd {
	path := m.active.target()
	return m.mutate(m.active.repoPath(), label, origin, func(ctx context.Context) ([]string, error) {
		if err := requireCheckout(path); err != nil {
			return nil, err
		}
		output, err := run(ctx)
		if output == "" && err == nil {
			output = strings.TrimSuffix(label, "…") + " complete"
		}
		if output == "" {
			return nil, err
		}
		return []string{terminalText(output)}, err
	})
}

func (m *app) branchAction(label string, origin *dialog, run func(context.Context) (model.BranchOpResult, error)) tea.Cmd {
	return m.repoAction(label, origin, func(ctx context.Context) (string, error) {
		result, err := run(ctx)
		if err != nil {
			return "", err
		}
		return defaultText(result.Output, result.Operation+" "+result.Target), nil
	})
}

func (m *app) applyAction(msg actionMsg) {
	m.replaceRepo(msg.repo, true)
	if msg.origin != nil && m.dialog == msg.origin {
		m.dialog.finish(msg)
	}
	m.setNotice(strings.Join(msg.lines, " · "), msg.err)
}

func (m *app) mergeBatchRepos(refreshed []model.RepoSummary) {
	byPath := make(map[string]int, len(m.repos))
	for i, repo := range m.repos {
		byPath[repo.Path] = i
	}
	for _, repo := range refreshed {
		if i, ok := byPath[repo.Path]; ok {
			m.repos[i] = repo
		}
		delete(m.health, repo.Path)
	}
	m.rebuildRows()
	m.syncActive()
}

func (m *app) replaceRepo(repo model.RepoSummary, allowNew bool) bool {
	if repo.Path == "" {
		return false
	}
	if i := slices.IndexFunc(m.repos, func(r model.RepoSummary) bool { return r.Path == repo.Path }); i >= 0 {
		m.repos[i] = repo
	} else if allowNew {
		m.repos = append(m.repos, repo)
	} else {
		return false
	}
	delete(m.health, repo.Path)
	m.rebuildRows()
	m.syncActive()
	return true
}

func editInput(value string, key tea.KeyMsg) string {
	switch key.Type {
	case tea.KeyBackspace, tea.KeyCtrlH:
		_, size := utf8.DecodeLastRuneInString(value)
		return value[:len(value)-size]
	case tea.KeyCtrlW:
		trimmed := strings.TrimRightFunc(value, unicode.IsSpace)
		i := strings.LastIndexFunc(trimmed, unicode.IsSpace)
		if i < 0 {
			return ""
		}
		return trimmed[:i+1]
	case tea.KeyCtrlU:
		return ""
	case tea.KeySpace:
		return value + " "
	case tea.KeyRunes:
		if !key.Alt {
			return value + strings.Map(func(r rune) rune {
				if unicode.IsControl(r) {
					return -1
				}
				return r
			}, string(key.Runes))
		}
	}
	return value
}

func (m *app) queryIndex() int {
	if m.focus == paneStage && m.stage.mode != stageCommits {
		return 3
	}
	return int(m.focus)
}

func (m *app) semanticSearch() bool {
	return m.focus == paneStage && m.stage.focus == stageDiff && m.stage.showSemantic()
}

func (m *app) diffSearch() bool {
	s := &m.stage
	return m.focus == paneStage && s.focus == stageDiff && s.textDiff() && !s.showSemantic() &&
		!(s.mode == stageCommits && s.metadata && s.b.sha == "") && !s.patch.TooLarge && !s.patch.Truncated
}

func (m *app) query() string {
	if m.semanticSearch() {
		return m.stage.semanticQuery
	}
	if m.diffSearch() {
		return m.stage.diffQuery
	}
	return m.queries[m.queryIndex()]
}

func (m *app) applySearch(query string) tea.Cmd {
	if m.semanticSearch() {
		m.stage.semanticQuery, m.stage.semanticCursor = query, 0
		return nil
	}
	if m.diffSearch() {
		m.stage.diffQuery = query
		m.rebuildDiffMatches(true)
		return nil
	}
	index := m.queryIndex()
	if m.queries[index] == query {
		return nil
	}
	m.queries[index] = query
	switch index {
	case 0:
		m.rebuildRows()
	case 1:
		m.refIndex = 0
	case 2:
		m.stage.selectSHA = ""
		return m.loadGraph(false)
	case 3:
		return m.filterFiles(nil)
	}
	return nil
}

func (m *app) groupOptions() []string {
	groups := slices.Clone(m.groups)
	for _, repo := range m.repos {
		if repo.Group != "" && !slices.Contains(groups, repo.Group) {
			groups = append(groups, repo.Group)
		}
	}
	return groups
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
			for j := range repo.Worktrees {
				rows = append(rows, repoRow{group: repo.Group, repo: repo, tree: &repo.Worktrees[j], last: j == len(repo.Worktrees)-1})
			}
		}
	}
	m.rows, m.selected = rows, 0
	for _, match := range []func(repoRow) bool{
		previous.matches,
		func(r repoRow) bool { return r.repo != nil && r.tree == nil && r.repoPath() == previous.repoPath() },
		func(r repoRow) bool { return r.repo != nil },
	} {
		if i := slices.IndexFunc(rows, match); i >= 0 {
			m.selected = i
			break
		}
	}
}

func fuzzyMatch(query, value string) bool {
	value = strings.ToLower(value)
	for _, char := range strings.ToLower(query) {
		i := strings.IndexRune(value, char)
		if i < 0 {
			return false
		}
		value = value[i+utf8.RuneLen(char):]
	}
	return true
}

func (m *app) matchesFilters(repo model.RepoSummary) bool {
	if !inGroup(m.group, repo.Group) || m.dirtyOnly && !isDirty(repo) || m.multiOnly && repo.WorktreeCount < 2 {
		return false
	}
	fields := []string{repo.Group, repo.Name, repo.Branch}
	for _, tree := range repo.Worktrees {
		fields = append(fields, tree.Branch, tree.Path)
	}
	for _, term := range strings.Fields(m.queries[0]) {
		if !slices.ContainsFunc(fields, func(field string) bool { return fuzzyMatch(term, field) }) {
			return false
		}
	}
	return true
}

func listMove(key string, index, count, page int) (int, bool) {
	switch key {
	case "j", "down":
		index++
	case "k", "up":
		index--
	case "pgdown":
		index += max(1, page)
	case "pgup":
		index -= max(1, page)
	case "<", "home":
		index = 0
	case ">", "end":
		index = count - 1
	default:
		return index, false
	}
	return min(max(0, index), max(0, count-1)), true
}

func (m *app) workspaceKey(k string) tea.Cmd {
	if index, ok := listMove(k, m.selected, len(m.rows), m.height-4); ok {
		m.selected = index
		return nil
	}
	row := m.current()
	switch k {
	case " ":
		if len(m.rows) == 0 {
			return nil
		}
		if row.repo == nil {
			m.folded[row.group] = !m.folded[row.group]
		} else {
			m.expanded[row.repoPath()] = !m.expanded[row.repoPath()]
		}
		m.rebuildRows()
	case "enter":
		if row.repo == nil && row.group != "" {
			m.folded[row.group] = !m.folded[row.group]
			m.rebuildRows()
			return nil
		}
		return m.activate(row, true)
	case "g", "0":
		oldGroup := m.group
		m.group = ""
		if k == "g" {
			groups := m.groupOptions()
			index := slices.Index(groups, oldGroup) + 1
			if index < len(groups) {
				m.group = groups[index]
			}
		}
		m.rebuildRows()
	case "f":
		if m.busy == "" && m.active.target() != "" {
			return m.batch([]string{m.active.repoPath()}, false)
		}
	case "d":
		m.dirtyOnly = !m.dirtyOnly
		m.rebuildRows()
	case "W":
		m.multiOnly = !m.multiOnly
		m.rebuildRows()
	case "w":
		if row.repo != nil {
			return m.openWorktrees(row)
		}
	case "B":
		var paths []string
		for _, repo := range m.repos {
			if m.matchesFilters(repo) {
				paths = append(paths, repo.Path)
			}
		}
		m.dialog = &dialog{kind: "batch", paths: paths}
	}
	return nil
}
