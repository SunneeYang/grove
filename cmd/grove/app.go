package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/eventbus"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/remote/netscan"
	remoteruntime "grove/internal/remote/runtime"
	remoteserver "grove/internal/remote/server"
)

type paneFocus int

const (
	paneWorkspaces paneFocus = iota
	paneRefs
	paneStage
)

type repoRow struct {
	hostID   string
	hostRow  bool
	hostInfo string
	group    string
	repo     *model.RepoSummary
	tree     *model.WorktreeInfo
	last     bool
}

func (r repoRow) effectiveHostID() string {
	return hostIDOrLocal(r.hostID)
}

func (r repoRow) isHost() bool       { return r.hostRow }
func (r repoRow) isHostStatus() bool { return r.hostInfo != "" }
func (r repoRow) isGroup() bool      { return !r.hostRow && r.hostInfo == "" && r.repo == nil && r.group != "" }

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
	return r.effectiveHostID() == other.effectiveHostID() && r.hostRow == other.hostRow && r.hostInfo == other.hostInfo &&
		r.group == other.group && r.repoPath() == other.repoPath() && r.target() == other.target() &&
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
	svc           *groveapp.Services
	bus           *eventbus.Bus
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
	repoCache    groveapp.WorktreeCache
	refIndex     int
	refFold      map[string]bool
	refCache     refRowsCache
	showTags     bool
	stage        stageState
	searching    bool
	queries      [4]string
	dialog       *dialog
	busy         string
	fetchStream  <-chan model.Event

	configPath   string
	configSaver  *groveapp.ConfigSaver
	configRev    uint64
	systemDark   bool
	watchCoord   *groveapp.WatcherCoordinator
	watchLoads   map[string]bool
	watchLoadsID int
	watchCtx     context.Context
	watchCancel  context.CancelFunc
	toast        toast
	toastTimer   func(int) tea.Cmd
	lastErr       *errorDetail
	lastBatch     []model.BatchItemResult
	lastBatchHost string
	apps         *workspace.InstalledApps
	appsBusy     bool
	askPassDone  chan struct{}
	askPassOnce  sync.Once
	askPassQueue []askPassPromptMsg
	gitAuth      gitAuthState
	gitAuthGen   int
	sshDir       string
	lastClick    clickState
	viewports    [viewportCount]listViewport

	remoteMgr           *remoteruntime.Manager
	hostSnapshots       []remoteruntime.HostSnapshot
	hostEventSeq        atomic.Uint64
	appliedHostSeq      uint64
	hostFolded          map[string]bool
	localOps            map[string]model.RepoOperationKind
	sendMsg             atomic.Pointer[func(tea.Msg)]
	peerStatus          remoteserver.PeerHostStatus
	peerEventSeq        atomic.Uint64
	appliedPeerSeq      uint64
	peerClientsOverride int
	remoteSettings      *remoteSettingsState
	netscanFunc         func() ([]netscan.LocalInterface, error)
	sshConsentDone      chan struct{}
	sshConsentOnce      sync.Once
	sshConsentQueue     []sshConsentPromptMsg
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
	hostID      string
	path        string
	repoPath    string
	checkoutErr bool
	data        repoData
}

type tagsMsg struct {
	id     int
	hostID string
	path   string
	tags   []model.TagInfo
	err    error
}

type actionMsg struct {
	hostID   string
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
	hostID string
	repos  []model.RepoSummary
	result model.BatchResult
	err    error
}

func newApp(ctx context.Context, cfg *config.Config, svc *groveapp.Services, bus *eventbus.Bus, group string) *app {
	if bus == nil {
		bus = eventbus.New()
	}
	m := &app{
		ctx: ctx, cfg: cfg, svc: svc, bus: bus, styles: NewStyles(), output: io.Discard,
		groups: slices.Clone(cfg.Groups.Order), group: group, width: 100, height: 30,
		expanded: make(map[string]bool), folded: make(map[string]bool), refFold: make(map[string]bool),
		health: make(map[string]model.HealthStatus), watchLoads: make(map[string]bool),
		configSaver: groveapp.NewConfigSaver(),
		watchCoord:  groveapp.NewWatcherCoordinator(nil, groveapp.WatcherEchoWindow),
		toastTimer:  expireToast,
		askPassDone: make(chan struct{}),
	}
	m.initHosts()
	m.resetStage()
	if len(cfg.Roots) == 0 && len(cfg.Hosts) == 0 {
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
	ctx, ws := m.ctx, m.svc.Workspace
	scanCmd := func() tea.Msg {
		repos, err := ws.ScanAll(ctx)
		return scanMsg{repos, err}
	}
	if remoteCmd := m.startRemoteRuntime(); remoteCmd != nil {
		return tea.Batch(scanCmd, remoteCmd)
	}
	return scanCmd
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
	case askPassPromptMsg:
		m.openAskPass(msg)
	case sshConsentPromptMsg:
		m.openSSHConsent(msg)
	case remoteHostsChangedMsg:
		cmd = m.applyHostsSnapshot(msg)
	case peerServerStatusMsg:
		m.applyPeerServerStatus(msg)
	case persistAutoStartMsg:
		m.persistAutoStart(msg.hostID)
	case remoteScanMsg:
		cmd = m.applyRemoteScan(msg)
	case remoteNetscanMsg:
		m.applyRemoteNetscan(msg)
	case peerActionMsg:
		cmd = m.applyPeerAction(msg)
	case gitAuthMsg:
		m.applyGitAuth(msg)
	case authActionMsg:
		cmd = m.applyAuthAction(msg)
	case watcherRepoMsg:
		cmd = m.refreshWatchedRepoHost(msg.hostID, msg.path)
	case watcherRefreshMsg:
		if msg.loads == m.watchLoadsID {
			hid := hostIDOrLocal(msg.hostID)
			delete(m.watchLoads, repoStateKey(hid, msg.path))
			if m.busy == "" {
				m.setNotice("", msg.err)
				m.repoCache.InvalidateRepo(repoStateKey(hid, msg.path))
				if m.replaceRepoForHost(hid, msg.repo, false) && msg.err == nil && hid == m.activeHostID() && msg.path == m.active.repoPath() {
					cmd = m.loadRepo()
				}
			}
		}
	case scanMsg:
		m.busy = ""
		if msg.err == nil {
			m.invalidateHostCache(groveapp.LocalHostID)
			m.setHostRepos(groveapp.LocalHostID, msg.repos)
			m.watchRepos()
			m.clearHostHealth(groveapp.LocalHostID)
			m.rebuildRows()
			m.syncActive()
			if m.active.target() == "" {
				cmd = m.activate(m.current(), false)
			} else {
				cmd = m.loadRepo()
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
			hid := hostIDOrLocal(msg.hostID)
			enteredConflict := msg.data.op.HasConflicts && !m.data.op.HasConflicts
			prevTags := m.data.tags
			m.data = msg.data
			if m.tagsLoadedID == msg.id || !msg.checkoutErr {
				m.data.tags = prevTags
			}
			targetKey, repoKey := repoStateKey(hid, msg.path), repoStateKey(hid, msg.repoPath)
			if msg.data.err == nil && msg.data.changeErr == nil {
				storeRepoSnapshot(&m.repoCache, targetKey, repoKey, m.data)
			} else if msg.checkoutErr {
				m.repoCache.InvalidateRepo(targetKey)
			}
			if hid == groveapp.LocalHostID && msg.repoPath != "" {
				m.syncLocalOperation(msg.repoPath, msg.data.op)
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
			m.repoCache.PutTags(repoStateKey(msg.hostID, msg.path), msg.tags)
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
		if msg.err != nil && msg.rev == m.configRev {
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
		hid := hostIDOrLocal(msg.hostID)
		for _, repo := range msg.repos {
			m.repoCache.InvalidateRepo(repoStateKey(hid, repo.Path))
		}
		for _, item := range msg.result.Items {
			if !item.Skipped && item.Error == "" && item.RepoPath != "" {
				m.repoCache.InvalidateRepo(repoStateKey(hid, item.RepoPath))
				if hid == groveapp.LocalHostID {
					m.suppressWatcher(item.RepoPath)
				}
			}
		}
		m.mergeBatchReposForHost(hid, msg.repos)
		if hid == groveapp.LocalHostID {
			m.watchRepos()
		}
		m.finishBatch(msg)
		cmd = m.loadRepo()
	case lazygitReady:
		if msg.err != nil {
			m.busy = ""
			m.setNotice("", msg.err)
		} else {
			cmd = tea.ExecProcess(msg.cmd, func(err error) tea.Msg { return lazygitExited{msg.path, err} })
		}
	case lazygitExited:
		cmd = m.mutateHost(groveapp.LocalHostID, msg.path, "Refreshing repository…", nil, func(context.Context) ([]string, error) { return nil, msg.err })
	case actionMsg:
		m.busy = ""
		hid := hostIDOrLocal(msg.hostID)
		repoPath := defaultText(msg.repoPath, msg.repo.Path)
		if repoPath != "" {
			m.repoCache.InvalidateRepo(repoStateKey(hid, repoPath))
			if msg.write && hid == groveapp.LocalHostID {
				m.suppressWatcher(repoPath)
			}
		}
		m.applyAction(msg)
		if hid == m.activeHostID() && msg.repo.Path == m.active.repoPath() && msg.repo.Path != "" {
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
				m.health[repoStateKey(msg.origin.hostID, msg.origin.repoPath)] = msg.report.Status
				if hostIDOrLocal(msg.origin.hostID) == groveapp.LocalHostID {
					m.syncLocalHealth()
				}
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
		m.repoCache.Clear()
		m.stopLoads()
		cmds := []tea.Cmd{m.refreshHost(groveapp.LocalHostID)}
		for _, snap := range m.allHostSnapshots() {
			if !snap.IsLocal && snap.Status == groveapp.HostOnline {
				cmds = append(cmds, m.refreshHost(snap.Meta.ID))
			}
		}
		return tea.Batch(cmds...)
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
		if k == "R" && m.focus == paneWorkspaces && (m.current().isHost() || m.current().isHostStatus()) {
			return m.workspaceKey(k)
		}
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
	svc, path := m.activeServices(), m.active.target()
	if svc == nil {
		m.setNotice("Host "+m.hostDisplayName(m.activeHostID())+" is offline.", nil)
		return nil
	}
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
		m.dialog = &dialog{kind: "pull", hostID: m.activeHostID()}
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
			return svc.Diff.Push(ctx, path, opts)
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
			url, err := svc.Diff.BuildMRURL(ctx, path, "")
			if err == nil {
				err = openMRURL(ctx, url)
			}
			return externalErrorMsg{err}
		}
	case "C":
		if m.data.op.InProgress {
			return m.branchAction("Continuing operation…", nil, func(ctx context.Context) (model.BranchOpResult, error) {
				return svc.Branch.ContinueOperation(ctx, path)
			})
		}
		return m.stageKey(k)
	case "A":
		if m.data.op.InProgress {
			m.openConfirm("Abort "+string(m.data.op.Kind), "Abort the current Git operation?", true, "", func(ctx context.Context, _ bool) (string, error) {
				return "Operation aborted", svc.Branch.AbortOperation(ctx, path)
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
	return workspace.OpenURL(ctx, url)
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
	m.closeAskPass()
	m.stopAllRemote()
	m.stopLoads()
	m.invalidateWatchLoads()
	if m.watchCoord != nil {
		m.watchCoord.Close()
	}
	if m.svc != nil {
		m.svc.Close()
	}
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
	hid := old.effectiveHostID()
	repos := m.hostReposSlice(hid)
	for i := range repos {
		r := &repos[i]
		if r.Path != old.repo.Path {
			continue
		}
		m.active = repoRow{hostID: hid, group: r.Group, repo: r}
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

func snapshotToRepoData(s *groveapp.WorktreeSnapshot) repoData {
	return repoData{
		branches: s.Branches,
		tags:     s.Tags,
		stashes:  s.Stashes,
		changes:  s.Changes,
		head:     s.Head,
		branch:   s.Branch,
		dirty:    s.Dirty,
		op:       s.Operation,
		progress: branch.RebaseProgress{Step: s.RebaseStep, Total: s.RebaseTotal},
		flow:     s.Flow,
		lfs:      s.LFS,
	}
}

func storeRepoSnapshot(c *groveapp.WorktreeCache, target, repoPath string, d repoData) {
	s := c.TouchOrCreate(target, repoPath)
	if s == nil {
		return
	}
	s.Branches = d.branches
	s.Tags = d.tags
	s.Stashes = d.stashes
	s.Changes = d.changes
	s.Head = d.head
	s.Branch = d.branch
	s.Dirty = d.dirty
	s.Operation = d.op
	s.RebaseStep = d.progress.Step
	s.RebaseTotal = d.progress.Total
	s.Flow = d.flow
	s.LFS = d.lfs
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
	hid := row.effectiveHostID()
	svc := m.servicesForHost(hid)
	if svc == nil {
		m.setNotice("Host "+m.hostDisplayName(hid)+" is offline.", nil)
		return nil
	}
	ctx, id := m.repoLoad.start(m.ctx)
	repoPath := row.repoPath()
	head, branchName := row.repo.HeadSHA, row.repo.Branch
	if row.tree != nil {
		head, branchName = row.tree.HeadSHA, row.tree.Branch
	}
	prevHead := m.data.head
	if cached, ok := m.repoCache.Get(repoStateKey(hid, path), repoStateKey(hid, repoPath)); ok && (cached.Head == head || m.data.head == "") {
		m.data = snapshotToRepoData(cached)
	}
	repoCmd := func() tea.Msg {
		var d repoData
		if err := requireCheckout(ctx, svc.Workspace, path); err != nil {
			d.err = err
			return repoMsg{id: id, hostID: hid, path: path, repoPath: repoPath, checkoutErr: true, data: d}
		}
		snap := groveapp.LoadRepoSnapshot(ctx, groveapp.RepoLoaderServices{
			Branch:  svc.Branch,
			Stash:   svc.Stash,
			Diff:    svc.Diff,
			GitFlow: svc.GitFlow,
			LFS:     svc.LFS,
		}, path)
		d = repoData{
			branches:  snap.Branches,
			stashes:   snap.Stashes,
			changes:   snap.Changes,
			changeErr: snap.ChangeErr,
			head:      head,
			branch:    branchName,
			dirty:     len(snap.Changes) > 0 || snap.ChangeErr != nil,
			op:        snap.Operation,
			progress:  snap.Progress,
			flow:      snap.Flow,
			lfs:       snap.LFS,
			err:       snap.Err,
		}
		return repoMsg{id: id, hostID: hid, path: path, repoPath: repoPath, data: d}
	}
	tagsCmd := func() tea.Msg {
		if err := requireCheckout(ctx, svc.Workspace, path); err != nil {
			return tagsMsg{id: id, hostID: hid, path: path, err: err}
		}
		tags, err := groveapp.LoadRepoTags(ctx, svc.Branch, path)
		return tagsMsg{id: id, hostID: hid, path: path, tags: tags, err: err}
	}
	if prevHead != head && m.queries[2] == "" && m.stage.filePath == "" {
		m.stage.selectSHA = head
	}
	return tea.Batch(repoCmd, tagsCmd, m.loadGraph(false))
}

func (m *app) batch(paths []string, pull bool) tea.Cmd {
	return m.batchForHost(m.activeHostID(), paths, pull)
}

func (m *app) batchForHost(hostID string, paths []string, pull bool) tea.Cmd {
	if len(paths) == 0 {
		m.setNotice("No matching repositories.", nil)
		return nil
	}
	hid := hostIDOrLocal(hostID)
	svc := m.servicesForHost(hid)
	if svc == nil || svc.Workspace == nil {
		m.setNotice("Host "+m.hostDisplayName(hid)+" is offline.", nil)
		return nil
	}
	ctx := m.ctx
	stream, unsubscribe := m.busForHost(hid).Subscribe(len(paths) + 1)
	m.fetchStream = stream
	m.busy = "Fetching repositories…"
	run := svc.Workspace.BatchFetch
	if pull {
		m.busy = "Pulling repositories…"
		run = svc.Workspace.BatchPullFF
	}
	return tea.Batch(listenFetch(stream), func() tea.Msg {
		defer unsubscribe()
		result, err := run(ctx, paths)
		return fetchDoneMsg{hostID: hid, repos: svc.Workspace.GetCached(), result: result, err: err}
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
	if m.isRemoteHost(m.activeHostID()) {
		m.setNotice("lazygit is only available for local repositories.", nil)
		return nil
	}
	target, repoPath, ctx, ws := m.active.target(), m.active.repoPath(), m.ctx, m.svc.Workspace
	m.busy = "Opening lazygit…"
	return func() tea.Msg {
		if err := requireCheckout(ctx, ws, target); err != nil {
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

func requireCheckout(ctx context.Context, ws groveapp.WorkspaceService, path string) error {
	if path == "" {
		return fmt.Errorf("checkout %q: %w", path, os.ErrNotExist)
	}
	if ws == nil {
		return fmt.Errorf("checkout %q: workspace service unavailable", path)
	}
	exists, err := ws.CheckPathExists(ctx, path)
	if err != nil {
		return fmt.Errorf("checkout %q: %w", path, err)
	}
	if !exists {
		return fmt.Errorf("checkout %q: %w", path, os.ErrNotExist)
	}
	return nil
}

func (m *app) mutate(repoPath, label string, origin *dialog, run func(context.Context) ([]string, error)) tea.Cmd {
	hid := m.activeHostID()
	if origin != nil && origin.hostID != "" {
		hid = origin.hostID
	}
	return m.mutateHost(hid, repoPath, label, origin, run)
}

func (m *app) mutateHost(hostID, repoPath, label string, origin *dialog, run func(context.Context) ([]string, error)) tea.Cmd {
	hid := hostIDOrLocal(hostID)
	svc := m.servicesForHost(hid)
	if svc == nil || svc.Workspace == nil {
		m.setNotice("Host "+m.hostDisplayName(hid)+" is offline.", nil)
		return nil
	}
	m.busy = label
	ctx, ws := m.ctx, svc.Workspace
	isWrite := run != nil
	return func() tea.Msg {
		result := actionMsg{hostID: hid, repoPath: repoPath, origin: origin, write: isWrite}
		if run != nil {
			result.lines, result.err = run(ctx)
		}
		repo, err := ws.RefreshRepo(ctx, repoPath)
		result.repo, result.err = repo, errors.Join(result.err, err)
		return result
	}
}

func (m *app) repoAction(label string, origin *dialog, run func(context.Context) (string, error)) tea.Cmd {
	hid, path := m.activeHostID(), m.active.target()
	svc := m.servicesForHost(hid)
	if svc == nil || svc.Workspace == nil {
		m.setNotice("Host "+m.hostDisplayName(hid)+" is offline.", nil)
		return nil
	}
	ws := svc.Workspace
	return m.mutateHost(hid, m.active.repoPath(), label, origin, func(ctx context.Context) ([]string, error) {
		if err := requireCheckout(ctx, ws, path); err != nil {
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
	m.replaceRepoForHost(msg.hostID, msg.repo, true)
	if msg.origin != nil && m.dialog == msg.origin {
		m.dialog.finish(msg)
	}
	m.setNotice(strings.Join(msg.lines, " · "), msg.err)
}

func (m *app) mergeBatchRepos(refreshed []model.RepoSummary) {
	m.mergeBatchReposForHost(groveapp.LocalHostID, refreshed)
}

func (m *app) mergeBatchReposForHost(hostID string, refreshed []model.RepoSummary) {
	hid := hostIDOrLocal(hostID)
	repos := m.hostReposSlice(hid)
	byPath := make(map[string]int, len(repos))
	for i, repo := range repos {
		byPath[repo.Path] = i
	}
	for _, repo := range refreshed {
		if i, ok := byPath[repo.Path]; ok {
			repos[i] = repo
		}
		delete(m.health, repoStateKey(hid, repo.Path))
	}
	if hid == groveapp.LocalHostID {
		m.syncLocalHealth()
	}
	m.setHostRepos(hid, repos)
	m.rebuildRows()
	m.syncActive()
}

func (m *app) replaceRepo(repo model.RepoSummary, allowNew bool) bool {
	return m.replaceRepoForHost(groveapp.LocalHostID, repo, allowNew)
}

func (m *app) replaceRepoForHost(hostID string, repo model.RepoSummary, allowNew bool) bool {
	if repo.Path == "" {
		return false
	}
	hid := hostIDOrLocal(hostID)
	repos := m.hostReposSlice(hid)
	if i := slices.IndexFunc(repos, func(r model.RepoSummary) bool { return r.Path == repo.Path }); i >= 0 {
		repos[i] = repo
	} else if allowNew {
		repos = append(repos, repo)
	} else {
		return false
	}
	m.setHostRepos(hid, repos)
	delete(m.health, repoStateKey(hid, repo.Path))
	if hid == groveapp.LocalHostID {
		m.syncLocalHealth()
	}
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
	collect := func(repos []model.RepoSummary) {
		for _, repo := range repos {
			if repo.Group != "" && !slices.Contains(groups, repo.Group) {
				groups = append(groups, repo.Group)
			}
		}
	}
	collect(m.repos)
	for _, snap := range m.allHostSnapshots() {
		if !snap.IsLocal {
			collect(snap.Repos)
		}
	}
	return groups
}

func (m *app) rebuildRows() {
	previous := m.current()
	var rows []repoRow
	if !m.hasRemoteHosts() {
		var lastGroup string
		for i := range m.repos {
			repo := &m.repos[i]
			if !m.matchesFilters(*repo) {
				continue
			}
			if len(rows) == 0 || lastGroup != repo.Group {
				lastGroup = repo.Group
				rows = append(rows, repoRow{hostID: groveapp.LocalHostID, group: repo.Group})
			}
			if m.folded[repo.Group] {
				continue
			}
			rows = append(rows, repoRow{hostID: groveapp.LocalHostID, group: repo.Group, repo: repo})
			if m.expanded[repo.Path] {
				for j := range repo.Worktrees {
					rows = append(rows, repoRow{hostID: groveapp.LocalHostID, group: repo.Group, repo: repo, tree: &repo.Worktrees[j], last: j == len(repo.Worktrees)-1})
				}
			}
		}
	} else {
		filtered := m.group != "" || m.dirtyOnly || m.multiOnly || m.queries[0] != ""
		for _, snap := range m.allHostSnapshots() {
			hid := snap.Meta.ID
			repos := m.hostReposSlice(hid)
			var matched []int
			onlyOther := true
			for i := range repos {
				if m.matchesFiltersForHost(snap.Meta, repos[i]) {
					matched = append(matched, i)
					if repos[i].Group != "" && repos[i].Group != "other" {
						onlyOther = false
					}
				}
			}
			hostNameMatch := m.queries[0] != "" && (groveapp.FuzzyMatch(snap.Meta.Name, m.queries[0]) || groveapp.FuzzyMatch(hid, m.queries[0]))
			if filtered && len(matched) == 0 && !hostNameMatch {
				continue
			}
			rows = append(rows, repoRow{hostID: hid, hostRow: true})
			if m.hostFolded[hid] {
				continue
			}
			if snap.Status != groveapp.HostOnline {
				if statusText := m.hostStatusText(snap); statusText != "" {
					rows = append(rows, repoRow{hostID: hid, hostInfo: statusText})
				}
			}
			var lastGroup string
			firstInHost := true
			for _, idx := range matched {
				repo := &repos[idx]
				if !onlyOther {
					if firstInHost || lastGroup != repo.Group {
						firstInHost = false
						lastGroup = repo.Group
						rows = append(rows, repoRow{hostID: hid, group: repo.Group})
					}
					if m.folded[groupFoldKey(hid, repo.Group)] {
						continue
					}
				}
				rows = append(rows, repoRow{hostID: hid, group: repo.Group, repo: repo})
				if m.expanded[repoStateKey(hid, repo.Path)] {
					for j := range repo.Worktrees {
						rows = append(rows, repoRow{hostID: hid, group: repo.Group, repo: repo, tree: &repo.Worktrees[j], last: j == len(repo.Worktrees)-1})
					}
				}
			}
		}
	}
	m.rows, m.selected = rows, 0
	for _, match := range []func(repoRow) bool{
		previous.matches,
		func(r repoRow) bool {
			return r.repo != nil && r.tree == nil && r.effectiveHostID() == previous.effectiveHostID() && r.repoPath() == previous.repoPath()
		},
		func(r repoRow) bool { return r.repo != nil },
	} {
		if i := slices.IndexFunc(rows, match); i >= 0 {
			m.selected = i
			break
		}
	}
}

func (m *app) matchesFilters(repo model.RepoSummary) bool {
	return m.matchesFiltersForHost(m.hostMeta(groveapp.LocalHostID), repo)
}

func (m *app) matchesFiltersForHost(meta groveapp.HostMeta, repo model.RepoSummary) bool {
	if !inGroup(m.group, repo.Group) || m.dirtyOnly && !isDirty(repo) || m.multiOnly && repo.WorktreeCount < 2 {
		return false
	}
	fields := []string{repo.Group, repo.Name, repo.Branch}
	if meta.ID != "" && meta.ID != groveapp.LocalHostID {
		fields = append(fields, meta.Name, meta.ID)
	}
	for _, tree := range repo.Worktrees {
		fields = append(fields, tree.Branch, tree.Path)
	}
	for _, term := range strings.Fields(m.queries[0]) {
		if !slices.ContainsFunc(fields, func(field string) bool { return groveapp.FuzzyMatch(field, term) }) {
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
	hid := row.effectiveHostID()
	switch k {
	case " ":
		if len(m.rows) == 0 {
			return nil
		}
		switch {
		case row.isHost():
			m.hostFolded[hid] = !m.hostFolded[hid]
		case row.isHostStatus():
			return nil
		case row.repo == nil:
			m.folded[groupFoldKey(hid, row.group)] = !m.folded[groupFoldKey(hid, row.group)]
		default:
			key := repoStateKey(hid, row.repoPath())
			m.expanded[key] = !m.expanded[key]
		}
		m.rebuildRows()
	case "enter":
		switch {
		case row.isHost():
			m.hostFolded[hid] = !m.hostFolded[hid]
			m.rebuildRows()
			return nil
		case row.isHostStatus():
			return m.reconnectHost(hid)
		case row.repo == nil && row.group != "":
			m.folded[groupFoldKey(hid, row.group)] = !m.folded[groupFoldKey(hid, row.group)]
			m.rebuildRows()
			return nil
		}
		return m.activate(row, true)
	case "r":
		if row.isHost() || row.isHostStatus() {
			return m.refreshHost(hid)
		}
	case "R":
		if row.isHost() || row.isHostStatus() {
			return m.reconnectHost(hid)
		}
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
		if m.busy == "" {
			if row.isHost() {
				return m.fetchHost(hid)
			}
			if m.active.target() != "" {
				return m.batch([]string{m.active.repoPath()}, false)
			}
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
		batchHost := hid
		if len(m.rows) == 0 {
			batchHost = m.activeHostID()
		}
		meta := m.hostMeta(batchHost)
		var paths []string
		for _, repo := range m.hostReposSlice(batchHost) {
			if m.matchesFiltersForHost(meta, repo) {
				paths = append(paths, repo.Path)
			}
		}
		m.dialog = &dialog{kind: "batch", hostID: batchHost, paths: paths}
	}
	return nil
}
