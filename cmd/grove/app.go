package main

import (
	"cmp"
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
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	groveapp "grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/eventbus"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/remote/netscan"
	remoteruntime "grove/internal/remote/runtime"
	remoteserver "grove/internal/remote/server"
	"grove/internal/updater"
)

type paneFocus int

const (
	paneWorkspaces paneFocus = iota
	paneRefs
	paneStage
)

type repoRow struct {
	hostID      string
	hostRow     bool
	hostInfo    string
	pinnedHdr   bool
	pinned      bool
	hiddenHdr   bool
	hiddenEntry *groveapp.HiddenEntry
	count       int
	group       string
	repo        *model.RepoSummary
	tree        *model.WorktreeInfo
	last        bool
}

func (r repoRow) effectiveHostID() string {
	return hostIDOrLocal(r.hostID)
}

func (r repoRow) isHost() bool         { return r.hostRow }
func (r repoRow) isHostStatus() bool   { return r.hostInfo != "" }
func (r repoRow) isPinnedHeader() bool { return r.pinnedHdr }
func (r repoRow) isHiddenHeader() bool { return r.hiddenHdr }
func (r repoRow) isHiddenItem() bool   { return r.hiddenEntry != nil }
func (r repoRow) isGroup() bool {
	return !r.hostRow && r.hostInfo == "" && !r.pinnedHdr && !r.hiddenHdr && r.hiddenEntry == nil && r.repo == nil && r.group != ""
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
	if r.pinnedHdr != other.pinnedHdr || r.pinned != other.pinned || r.hiddenHdr != other.hiddenHdr {
		return false
	}
	if (r.hiddenEntry == nil) != (other.hiddenEntry == nil) {
		return false
	}
	if r.hiddenEntry != nil {
		return *r.hiddenEntry == *other.hiddenEntry
	}
	return r.effectiveHostID() == other.effectiveHostID() && r.hostRow == other.hostRow && r.hostInfo == other.hostInfo &&
		r.group == other.group && r.repoPath() == other.repoPath() && r.target() == other.target() &&
		(r.tree == nil) == (other.tree == nil)
}

func repoHasWorktrees(repo model.RepoSummary) bool {
	return repo.WorktreeCount > 1 || len(repo.Worktrees) > 1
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
	ctx            context.Context
	cfg            *config.Config
	svc            *groveapp.Services
	bus            *eventbus.Bus
	styles         Styles
	output         io.Writer
	width, height  int
	focus, rail    paneFocus
	hidden         [2]bool
	zoom           bool
	diffModeManual bool

	groups               []string
	group                string
	repos                []model.RepoSummary
	rows                 []repoRow
	selected             int
	expanded, folded     map[string]bool
	health               map[string]model.HealthStatus
	dirtyOnly, multiOnly bool
	hostScope            string
	hiddenDrawerOpen     bool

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
	repoBusy     map[string]string
	fetchStream  <-chan model.Event

	configPath    string
	configSaver   *groveapp.ConfigSaver
	configRev     uint64
	systemDark    bool
	watchCoord    *groveapp.WatcherCoordinator
	watchLoads    map[string]bool
	watchLoadsID  int
	watchCtx      context.Context
	watchCancel   context.CancelFunc
	toast         toast
	toastTimer    func(int) tea.Cmd
	lastErr       *errorDetail
	lastBatch     []model.BatchItemResult
	lastBatchHost string
	apps          *workspace.InstalledApps
	appsBusy      bool
	askPassDone   chan struct{}
	askPassOnce   sync.Once
	askPassQueue  []askPassPromptMsg
	gitAuth       gitAuthState
	gitAuthGen    int
	sshDir        string
	lastClick     clickState
	viewports     [viewportCount]listViewport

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

	updateMu             sync.Mutex
	updateChecker        updateChecker
	updateSched          *updater.Scheduler
	updatePolicy         string
	updateSchedulerArmed bool
	updateStartupDelay   time.Duration
	updateCheckInterval  time.Duration
	updateReqSeq         uint64
	updateManualActive   bool
	updateManualPending  bool
	updateDialogOpen     bool
	availableUpdate      *updater.AvailableUpdate
	updateDismissed      string
	openURLFn            func(context.Context, string) error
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
type batchHostTarget struct {
	hostID string
	paths  []string
}

type fetchDoneMsg struct {
	hostID    string
	repos     []model.RepoSummary
	hostRepos map[string][]model.RepoSummary
	result    model.BatchResult
	err       error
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
		repoBusy:    make(map[string]string),
		configSaver: groveapp.NewConfigSaver(),
		watchCoord:  groveapp.NewWatcherCoordinator(nil, groveapp.WatcherEchoWindow),
		toastTimer:  expireToast,
		askPassDone: make(chan struct{}),
	}
	m.initHosts()
	m.resetStage()
	if cfg.NeedsOnboarding() {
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
		if !m.diffModeManual && m.cfg.UI.DiffMode == config.DiffAuto {
			m.setSplit(m.defaultSplitForWidth())
		}
		m.clampDiffHorizontal()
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
			if !m.isRepoBusy(hid, msg.path) {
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
				m.stage.mode, m.stage.focus = stageChanges, stageFiles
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
		if len(msg.hostRepos) > 0 {
			for hid, repos := range msg.hostRepos {
				hid = hostIDOrLocal(hid)
				for _, repo := range repos {
					m.repoCache.InvalidateRepo(repoStateKey(hid, repo.Path))
				}
				m.mergeBatchReposForHost(hid, repos)
				if hid == groveapp.LocalHostID {
					m.watchRepos()
				}
			}
		} else {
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
		m.busy = ""
		cmd = m.mutateHost(groveapp.LocalHostID, msg.path, "Refreshing repository…", nil, func(context.Context) ([]string, error) { return nil, msg.err })
	case actionMsg:
		hid := hostIDOrLocal(msg.hostID)
		repoPath := defaultText(msg.repoPath, msg.repo.Path)
		if repoPath != "" {
			delete(m.repoBusy, repoStateKey(hid, repoPath))
		} else {
			m.busy = ""
		}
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
	case updateCheckMsg:
		m.applyUpdateCheck(msg)
	case updateURLOpenedMsg:
		m.setNotice("Opened release page", nil)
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
	case conflictCheckMsg:
		if m.dialog == msg.origin {
			m.dialog.conflictLoading = false
			if msg.err == nil {
				res := msg.result
				m.dialog.conflictResult = &res
			}
		}
	}
	if wasBusy == "" && m.busy != "" {
		m.invalidateWatchLoads()
	}
	if m.activeBusy() == "" && m.toast.text != "" && !m.toast.armed && m.toastTimer != nil {
		m.toast.armed = true
		cmd = tea.Batch(cmd, m.toastTimer(m.toast.id))
	}
	m.syncUpdateDialogState()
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
		if m.activeBusy() == "" {
			m.dialog = &dialog{kind: "open-in"}
		}
	case "ctrl+k", ":":
		m.dialog = &dialog{kind: "palette"}
	case ",":
		return m.openSettings(settingsHosts)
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
		m.clampDiffHorizontal()
	case "esc":
		if m.zoom {
			m.zoom = false
			m.clampDiffHorizontal()
			return nil
		}
		if m.focus == paneStage {
			return m.stageEscape()
		}
		return m.applySearch("")
	case "/":
		m.searching = true
	case "ctrl+r":
		if m.anyBusy() {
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
		if m.activeBusy() != "" || m.active.target() == "" {
			return nil
		}
		return m.repoKey(k)
	case "K":
		if m.canSkipOperation() && !(m.focus == paneStage && m.stage.focus == stageDiff && m.stage.showTable()) {
			if m.activeBusy() != "" || m.active.target() == "" {
				return nil
			}
			return m.repoKey(k)
		}
		fallthrough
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
			if m.refIndex < len(rows) && (rows[m.refIndex].kind == "tag" || (rows[m.refIndex].kind == "branch" && !rows[m.refIndex].branch.IsRemote)) {
				return m.refAction("P", rows[m.refIndex])
			}
		}
		return m.openPush("")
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
			if m.data.op.HasConflicts || len(m.data.op.ConflictFiles) > 0 {
				m.setNotice("Resolve all conflicts before continuing.", nil)
				return nil
			}
			return m.branchAction("Continuing operation…", nil, func(ctx context.Context) (model.BranchOpResult, error) {
				return svc.Branch.ContinueOperation(ctx, path)
			})
		}
		return m.stageKey(k)
	case "K":
		if m.canSkipOperation() {
			expKind, expSHA := m.data.op.Kind, m.data.op.CurrentSHA
			desc := "Drop the current commit from the sequence and continue?"
			if expSHA != "" {
				commitDesc := expSHA
				if m.data.op.CurrentSubject != "" {
					commitDesc += " · " + terminalText(m.data.op.CurrentSubject)
				}
				desc = "Skip commit " + commitDesc + " and continue? This drops the commit from the sequence."
			}
			d := &dialog{kind: "confirm", title: "Skip Commit", description: desc, destructive: true}
			d.submit = func(d *dialog) tea.Cmd {
				return m.branchAction("Skipping commit…", d, func(ctx context.Context) (model.BranchOpResult, error) {
					liveOp, opErr := svc.Branch.OperationState(ctx, path)
					if opErr != nil {
						return model.BranchOpResult{}, fmt.Errorf("verify operation state: %w", opErr)
					}
					if !liveOp.InProgress || liveOp.Kind != expKind || liveOp.CurrentSHA != expSHA {
						return model.BranchOpResult{}, fmt.Errorf("operation state changed; refreshed — please review again")
					}
					return svc.Branch.SkipOperation(ctx, path)
				})
			}
			m.dialog = d
		}
		return nil
	case "A":
		if m.data.op.InProgress {
			expKind, expSHA := m.data.op.Kind, m.data.op.CurrentSHA
			repoLabel := defaultText(m.active.repo.Name, path)
			desc := fmt.Sprintf("Abort %s in %s? Unresolved conflict edits may be lost.", expKind, repoLabel)
			m.openConfirm("Abort "+string(expKind), desc, true, "", func(ctx context.Context, _ bool) (string, error) {
				liveOp, opErr := svc.Branch.OperationState(ctx, path)
				if opErr != nil {
					return "", fmt.Errorf("verify operation state: %w", opErr)
				}
				if !liveOp.InProgress || liveOp.Kind != expKind || liveOp.CurrentSHA != expSHA {
					return "", fmt.Errorf("operation state changed; refreshed — please review again")
				}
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

func (m *app) hasConflictBanner() bool {
	return m.data.op.InProgress || m.data.op.HasConflicts
}

func (m *app) canSkipOperation() bool {
	return m.data.op.InProgress && (m.data.op.Kind == model.OpRebase || m.data.op.Kind == model.OpCherryPick || m.data.op.Kind == model.OpRevert)
}

func (m *app) isConflictedFile(f model.FileChange) bool {
	return f.ConflictCode != "" || strings.Contains(f.Status, "U") || f.Status == "AA" || f.Status == "DD" || slices.Contains(m.data.op.ConflictFiles, f.Path)
}

func openMRURL(ctx context.Context, url string) error {
	return workspace.OpenURL(ctx, url)
}

func (m *app) guardOperation() bool {
	if !m.data.op.InProgress && !m.data.op.HasConflicts {
		return false
	}
	if m.data.op.InProgress {
		m.setNotice("Finish or abort the current Git operation first.", nil)
	} else {
		m.setNotice("Resolve existing conflicts first.", nil)
	}
	return true
}

func (m *app) stopLoads() {
	m.repoLoad.stop()
	m.stage.graphLoad.stop()
	m.stage.previewLoad.stop()
}

func (m *app) quit() tea.Cmd {
	m.stopUpdateScheduler()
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
	repos := m.visibleHostRepos(hid)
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
	prevSplit := m.stage.split
	m.stage = newStage()
	if m.diffModeManual {
		m.stage.split = prevSplit
	} else {
		m.stage.split = m.defaultSplitForWidth()
	}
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

func (m *app) batchTargets(targets []batchHostTarget, pull bool) tea.Cmd {
	if len(targets) == 0 {
		m.setNotice("No matching repositories.", nil)
		return nil
	}
	if len(targets) == 1 {
		return m.batchForHost(targets[0].hostID, targets[0].paths, pull)
	}
	type resolvedTarget struct {
		hostID string
		ws     groveapp.WorkspaceService
		paths  []string
	}
	var resolved []resolvedTarget
	for _, t := range targets {
		hid := hostIDOrLocal(t.hostID)
		svc := m.servicesForHost(hid)
		if svc == nil || svc.Workspace == nil || len(t.paths) == 0 {
			continue
		}
		resolved = append(resolved, resolvedTarget{hostID: hid, ws: svc.Workspace, paths: slices.Clone(t.paths)})
	}
	if len(resolved) == 0 {
		m.setNotice("No online repositories to sync.", nil)
		return nil
	}
	if m.anyBusy() {
		return nil
	}
	if len(resolved) == 1 {
		return m.batchForHost(resolved[0].hostID, resolved[0].paths, pull)
	}
	ctx := m.ctx
	m.busy = "Fetching repositories…"
	if pull {
		m.busy = "Pulling repositories…"
	}
	return func() tea.Msg {
		op := "fetch"
		if pull {
			op = "pull"
		}
		agg := model.BatchResult{Operation: op}
		hostRepos := make(map[string][]model.RepoSummary, len(resolved))
		var errs []error
		for _, rt := range resolved {
			var (
				res model.BatchResult
				err error
			)
			if pull {
				res, err = rt.ws.BatchPullFF(ctx, rt.paths)
			} else {
				res, err = rt.ws.BatchFetch(ctx, rt.paths)
			}
			agg.Succeeded += res.Succeeded
			agg.Skipped += res.Skipped
			agg.Failed += res.Failed
			agg.Items = append(agg.Items, res.Items...)
			if err != nil {
				errs = append(errs, err)
			}
			hostRepos[rt.hostID] = rt.ws.GetCached()
		}
		return fetchDoneMsg{hostID: resolved[0].hostID, hostRepos: hostRepos, result: agg, err: errors.Join(errs...)}
	}
}

func (m *app) batchForHost(hostID string, paths []string, pull bool) tea.Cmd {
	if len(paths) == 0 {
		m.setNotice("No matching repositories.", nil)
		return nil
	}
	if m.anyBusy() {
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
	if m.anyBusy() {
		return nil
	}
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

func (m *app) activeBusy() string {
	if m.busy != "" {
		return m.busy
	}
	if repoPath := m.active.repoPath(); repoPath != "" {
		return m.repoBusy[repoStateKey(m.activeHostID(), repoPath)]
	}
	return ""
}

func (m *app) isRepoBusy(hostID, repoPath string) bool {
	if m.busy != "" {
		return true
	}
	if repoPath == "" {
		return false
	}
	return m.repoBusy[repoStateKey(hostIDOrLocal(hostID), repoPath)] != ""
}

func (m *app) anyBusy() bool {
	return m.busy != "" || len(m.repoBusy) > 0
}

func (m *app) mutateHost(hostID, repoPath, label string, origin *dialog, run func(context.Context) ([]string, error)) tea.Cmd {
	hid := hostIDOrLocal(hostID)
	if m.isRepoBusy(hid, repoPath) {
		return nil
	}
	svc := m.servicesForHost(hid)
	if svc == nil || svc.Workspace == nil {
		m.setNotice("Host "+m.hostDisplayName(hid)+" is offline.", nil)
		return nil
	}
	if repoPath != "" {
		if m.repoBusy == nil {
			m.repoBusy = make(map[string]string)
		}
		m.repoBusy[repoStateKey(hid, repoPath)] = label
	} else {
		m.busy = label
	}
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
	summary := strings.Join(msg.lines, " · ")
	if msg.err == nil && msg.repo.Ahead > 0 && strings.HasPrefix(strings.ToLower(summary), "pull") {
		summary = fmt.Sprintf("Pulled · %d ahead — press P to push", msg.repo.Ahead)
	}
	m.setNotice(summary, msg.err)
	if msg.err != nil && msg.origin == nil && m.dialog == nil &&
		m.lastErr != nil && m.lastErr.diag.Presentation == groveapp.ErrorPresentationDialog &&
		hostIDOrLocal(msg.hostID) == m.activeHostID() &&
		(msg.repoPath == "" || msg.repoPath == m.active.repoPath()) {
		m.openFeedback()
	}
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
	collect := func(hid string) {
		for _, repo := range m.visibleHostRepos(hid) {
			if repo.Group != "" && !slices.Contains(groups, repo.Group) {
				groups = append(groups, repo.Group)
			}
		}
	}
	if !m.hasRemoteHosts() {
		collect(groveapp.LocalHostID)
		return groups
	}
	if m.hostScope != "" {
		collect(m.hostScope)
		return groups
	}
	collect(groveapp.LocalHostID)
	for _, snap := range m.allHostSnapshots() {
		if !snap.IsLocal {
			collect(snap.Meta.ID)
		}
	}
	return groups
}

func (m *app) visibleHostRepos(hostID string) []model.RepoSummary {
	hid := hostIDOrLocal(hostID)
	return groveapp.FilterVisibleRepos(hid, m.hostReposSlice(hid), m.cfg)
}

func (m *app) repoSortMode() string {
	if m.cfg != nil && m.cfg.UI.RepoSort == config.RepoSortActive {
		return config.RepoSortActive
	}
	return config.RepoSortGroup
}

func (m *app) repoOpsForHost(hostID string) map[string]model.RepoOperationKind {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID && len(m.localOps) > 0 {
		return m.localOps
	}
	if snap, ok := m.hostSnapshot(hid); ok && len(snap.RepoOperations) > 0 {
		return snap.RepoOperations
	}
	return nil
}

func (m *app) scopeHostIDs() []string {
	if !m.hasRemoteHosts() {
		return nil
	}
	ids := []string{""}
	seen := map[string]bool{}
	for _, snap := range m.allHostSnapshots() {
		hid := hostIDOrLocal(snap.Meta.ID)
		if !seen[hid] {
			seen[hid] = true
			ids = append(ids, hid)
		}
	}
	if m.cfg != nil {
		for _, hc := range m.cfg.Hosts {
			if !hc.Enabled {
				continue
			}
			hid := strings.TrimSpace(hc.ID)
			if hid != "" && hid != groveapp.LocalHostID && !seen[hid] {
				seen[hid] = true
				ids = append(ids, hid)
			}
		}
	}
	return ids
}

func (m *app) setHostScope(hostID string) {
	if !m.hasRemoteHosts() {
		m.hostScope = ""
		return
	}
	hostID = strings.TrimSpace(hostID)
	if hostID != "" && !slices.Contains(m.scopeHostIDs(), hostID) {
		return
	}
	if m.hostScope == hostID {
		return
	}
	m.hostScope = hostID
	m.rebuildRows()
	if hostID == "" {
		m.setNotice("Host scope: All Hosts", nil)
	} else {
		m.setNotice("Host scope: "+m.hostDisplayName(hostID), nil)
	}
}

func (m *app) hiddenEntriesForScope() []groveapp.HiddenEntry {
	if m.cfg == nil {
		return nil
	}
	if m.hasRemoteHosts() && m.hostScope != "" {
		if m.hostScope != groveapp.LocalHostID {
			if hc, ok := m.hostConfigByID(m.hostScope); ok && !hc.Enabled {
				return nil
			}
		}
		return groveapp.HiddenEntriesForHost(m.hostScope, m.cfg)
	}
	entries := groveapp.HiddenEntriesForHost(groveapp.LocalHostID, m.cfg)
	if m.hasRemoteHosts() {
		for _, hc := range m.cfg.Hosts {
			if !hc.Enabled || hc.ID == "" || hc.ID == groveapp.LocalHostID {
				continue
			}
			entries = append(entries, groveapp.HiddenEntriesForHost(hc.ID, m.cfg)...)
		}
	}
	return entries
}

func (m *app) hydrateCollapseState() {
	if m.cfg == nil {
		return
	}
	if m.hostFolded == nil {
		m.hostFolded = make(map[string]bool)
	}
	if m.folded == nil {
		m.folded = make(map[string]bool)
	}
	clear(m.hostFolded)
	clear(m.folded)
	for _, hid := range m.cfg.Groups.CollapsedHosts {
		if hid = strings.TrimSpace(hid); hid != "" {
			m.hostFolded[hid] = true
		}
	}
	for _, g := range m.cfg.Groups.CollapsedGroups {
		if g = strings.TrimSpace(g); g != "" {
			m.folded[groupFoldKey(groveapp.LocalHostID, g)] = true
		}
	}
	for _, hc := range m.cfg.Hosts {
		if hc.ID == "" || hc.ID == groveapp.LocalHostID {
			continue
		}
		for _, g := range hc.CollapsedGroups {
			if g = strings.TrimSpace(g); g != "" {
				m.folded[groupFoldKey(hc.ID, g)] = true
			}
		}
	}
}

func (m *app) persistSidebarConfig(next config.Config) error {
	if err := next.Validate(); err != nil {
		m.configError(err)
		return err
	}
	if m.configPath != "" {
		if m.configSaver == nil {
			m.configSaver = groveapp.NewConfigSaver()
		}
		rev := m.configSaver.NextRevision()
		m.configRev = rev
		if err := m.configSaver.Save(rev, m.configPath, &next); err != nil {
			m.configError(err)
			return err
		}
	}
	m.cfg = &next
	return nil
}

func (m *app) persistCollapseState() {
	if m.cfg == nil {
		return
	}
	next := m.cfg.Clone()
	var collapsedHosts []string
	for hid, folded := range m.hostFolded {
		if folded && strings.TrimSpace(hid) != "" {
			collapsedHosts = append(collapsedHosts, strings.TrimSpace(hid))
		}
	}
	slices.Sort(collapsedHosts)
	next.Groups.CollapsedHosts = collapsedHosts

	var localGroups []string
	remoteGroups := make(map[string][]string)
	for key, folded := range m.folded {
		if !folded {
			continue
		}
		if hid, grp, ok := strings.Cut(key, "\x00"); ok {
			if grp = strings.TrimSpace(grp); grp != "" {
				remoteGroups[hid] = append(remoteGroups[hid], grp)
			}
		} else if grp = strings.TrimSpace(key); grp != "" {
			localGroups = append(localGroups, grp)
		}
	}
	slices.Sort(localGroups)
	next.Groups.CollapsedGroups = localGroups
	for i := range next.Hosts {
		groups := remoteGroups[next.Hosts[i].ID]
		slices.Sort(groups)
		next.Hosts[i].CollapsedGroups = groups
	}
	_ = m.persistSidebarConfig(next)
}

func (m *app) toggleRepoSort() {
	if m.cfg == nil {
		return
	}
	next := m.cfg.Clone()
	if m.repoSortMode() == config.RepoSortActive {
		next.UI.RepoSort = config.RepoSortGroup
	} else {
		next.UI.RepoSort = config.RepoSortActive
	}
	if err := m.persistSidebarConfig(next); err != nil {
		return
	}
	m.rebuildRows()
	if next.UI.RepoSort == config.RepoSortActive {
		m.setNotice("Sort: Active first", nil)
	} else {
		m.setNotice("Sort: By group", nil)
	}
}

func (m *app) togglePinRow(row repoRow) {
	if row.repo == nil || m.cfg == nil {
		return
	}
	hid := row.effectiveHostID()
	repoPath := strings.TrimSpace(row.repoPath())
	if repoPath == "" {
		return
	}
	next := m.cfg.Clone()
	var list *[]string
	if hid == groveapp.LocalHostID {
		list = &next.Groups.PinnedRepos
	} else {
		idx := slices.IndexFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == hid })
		if idx < 0 {
			return
		}
		list = &next.Hosts[idx].PinnedRepos
	}
	before := len(*list)
	*list = slices.DeleteFunc(*list, func(v string) bool {
		return strings.TrimSpace(v) == repoPath ||
			groveapp.RepoPinned(groveapp.LocalHostID, repoPath, &config.Config{Groups: config.GroupsConfig{PinnedRepos: []string{v}}})
	})
	pinned := false
	if len(*list) == before {
		*list = append(*list, repoPath)
		pinned = true
	}
	if err := m.persistSidebarConfig(next); err != nil {
		return
	}
	if m.remoteMgr != nil {
		m.remoteMgr.SyncConfig(m.cfg)
	}
	m.rebuildRows()
	if pinned {
		m.setNotice("Pinned "+row.repo.Name, nil)
	} else {
		m.setNotice("Unpinned "+row.repo.Name, nil)
	}
}

func hostVisibilityList(cfg *config.Config, hostID string, isDir bool) (*[]string, bool) {
	if cfg == nil {
		return nil, false
	}
	if hostID == groveapp.LocalHostID {
		if isDir {
			return &cfg.Groups.HiddenDirs, true
		}
		return &cfg.Groups.HiddenRepos, true
	}
	idx := slices.IndexFunc(cfg.Hosts, func(h config.HostConfig) bool { return h.ID == hostID })
	if idx < 0 {
		return nil, false
	}
	if isDir {
		return &cfg.Hosts[idx].HiddenDirs, true
	}
	return &cfg.Hosts[idx].HiddenRepos, true
}

func (m *app) hideRow(row repoRow) {
	if m.cfg == nil {
		return
	}
	hid := row.effectiveHostID()
	var (
		value string
		label string
		isDir bool
	)
	switch {
	case row.repo != nil:
		value = strings.TrimSpace(row.repoPath())
		label = defaultText(row.repo.Name, remotepath.Base(value))
	case row.isGroup():
		value = strings.TrimSpace(row.group)
		label = value
		isDir = true
	default:
		return
	}
	if value == "" {
		return
	}
	prevCfg := m.cfg.Clone()
	next := m.cfg.Clone()
	list, ok := hostVisibilityList(&next, hid, isDir)
	if !ok {
		return
	}
	for _, existing := range *list {
		if strings.TrimSpace(existing) == value {
			return
		}
	}
	*list = append(*list, value)
	if err := m.persistSidebarConfig(next); err != nil {
		return
	}
	if hid == groveapp.LocalHostID {
		m.rebuildLocalWorkspaceForVisibility(&prevCfg, m.cfg)
		m.repos = groveapp.FilterVisibleRepos(groveapp.LocalHostID, m.repos, m.cfg)
		m.setHostRepos(groveapp.LocalHostID, m.repos)
		m.watchRepos()
	}
	if m.remoteMgr != nil {
		m.remoteMgr.SyncConfig(m.cfg)
	}
	m.syncActive()
	m.rebuildRows()
	m.setNotice("Hidden "+label, nil)
}

func (m *app) unhideEntry(entry groveapp.HiddenEntry) tea.Cmd {
	if m.cfg == nil {
		return nil
	}
	hid := hostIDOrLocal(entry.HostID)
	val := strings.TrimSpace(entry.Value)
	if val == "" {
		return nil
	}
	prevCfg := m.cfg.Clone()
	next := m.cfg.Clone()
	list, ok := hostVisibilityList(&next, hid, entry.IsDir)
	if !ok {
		return nil
	}
	before := len(*list)
	*list = slices.DeleteFunc(*list, func(v string) bool { return strings.TrimSpace(v) == val })
	if len(*list) == before {
		return nil
	}
	if err := m.persistSidebarConfig(next); err != nil {
		return nil
	}
	var cmd tea.Cmd
	if hid == groveapp.LocalHostID {
		m.rebuildLocalWorkspaceForVisibility(&prevCfg, m.cfg)
		cmd = m.refreshHost(groveapp.LocalHostID)
	}
	if m.remoteMgr != nil {
		m.remoteMgr.SyncConfig(m.cfg)
	}
	if len(m.hiddenEntriesForScope()) == 0 {
		m.hiddenDrawerOpen = false
	}
	m.rebuildRows()
	m.setNotice("Unhid "+defaultText(strings.TrimSpace(entry.Label), val), nil)
	return cmd
}

func (m *app) rebuildLocalWorkspaceForVisibility(prevCfg, nextCfg *config.Config) {
	if m.svc == nil {
		return
	}
	live := nextCfg.Clone()
	if err := live.Normalize(); err != nil {
		return
	}
	oldSvc := m.svc
	nextSvc, changes := groveapp.RebuildServices(oldSvc, prevCfg, &live, m.bus)
	if !changes.Workspace {
		nextSvc.CloseReplaced(oldSvc)
		return
	}
	if nextSvc.Workspace != nil {
		nextSvc.Workspace.SetGroupOrder(live.Groups.Order)
	}
	m.svc = nextSvc
	if m.remoteMgr != nil {
		m.remoteMgr.SetLocalServices(nextSvc, &live)
	}
	oldSvc.CloseReplaced(nextSvc)
}

func (m *app) collapseAllWorkspaces() {
	scope := ""
	if m.hasRemoteHosts() {
		scope = m.hostScope
	}
	collapseHost := func(hid string) {
		if scope != "" && hid != scope {
			return
		}
		for _, r := range m.visibleHostRepos(hid) {
			if r.Group != "" {
				m.folded[groupFoldKey(hid, r.Group)] = true
			}
		}
	}
	collapseHost(groveapp.LocalHostID)
	if m.hasRemoteHosts() {
		for _, snap := range m.allHostSnapshots() {
			if !snap.IsLocal {
				collapseHost(snap.Meta.ID)
			}
		}
	}
	for key := range m.expanded {
		if scope == "" || repoKeyHostID(key) == scope {
			delete(m.expanded, key)
		}
	}
	m.persistCollapseState()
	m.rebuildRows()
}

func (m *app) expandAllWorkspaces() {
	scope := ""
	if m.hasRemoteHosts() {
		scope = m.hostScope
	}
	if scope == "" {
		clear(m.hostFolded)
		clear(m.folded)
	} else {
		delete(m.hostFolded, scope)
		for key := range m.folded {
			if groupFoldKeyHostID(key) == scope {
				delete(m.folded, key)
			}
		}
	}
	m.persistCollapseState()
	m.rebuildRows()
}

func repoKeyHostID(key string) string {
	if hid, _, ok := strings.Cut(key, "\x00"); ok {
		return hid
	}
	return groveapp.LocalHostID
}

func groupFoldKeyHostID(key string) string {
	if hid, _, ok := strings.Cut(key, "\x00"); ok {
		return hid
	}
	return groveapp.LocalHostID
}

func (m *app) buildMatchedHostRepos(hid string, meta groveapp.HostMeta) []model.RepoSummary {
	visible := m.visibleHostRepos(hid)
	if len(visible) == 0 {
		return nil
	}
	var matched []model.RepoSummary
	for _, repo := range visible {
		if !m.matchesFiltersForHost(meta, repo) {
			continue
		}
		if st := m.health[repoStateKey(hid, repo.Path)]; st != "" {
			repo.HealthStatus = st
		}
		matched = append(matched, repo)
	}
	return matched
}

func (m *app) appendGroupSections(rows []repoRow, hid string, sections []groveapp.RepoGroupSection, omitSingleOther bool) []repoRow {
	for si := range sections {
		sec := &sections[si]
		if !omitSingleOther {
			rows = append(rows, repoRow{hostID: hid, group: sec.Name})
			if m.folded[groupFoldKey(hid, sec.Name)] {
				continue
			}
		}
		for ri := range sec.Repos {
			repo := &sec.Repos[ri]
			rows = append(rows, repoRow{hostID: hid, group: sec.Name, repo: repo})
			if repoHasWorktrees(*repo) && m.expanded[repoStateKey(hid, repo.Path)] {
				for j := range repo.Worktrees {
					rows = append(rows, repoRow{
						hostID: hid, group: sec.Name, repo: repo,
						tree: &repo.Worktrees[j], last: j == len(repo.Worktrees)-1,
					})
				}
			}
		}
	}
	return rows
}

func (m *app) rebuildRows() {
	previous := m.current()
	var rows []repoRow
	multiHost := m.hasRemoteHosts()
	sortActive := m.repoSortMode() == config.RepoSortActive
	scope := ""
	if multiHost {
		scope = m.hostScope
	}

	// 1. Pinned section at top (scoped to active Host Scope, visibility, and filters).
	type pinnedItem struct {
		hostID string
		repo   model.RepoSummary
		rank   int
	}
	var pinned []pinnedItem
	collectPinned := func(hid string, matched []model.RepoSummary) {
		ops := m.repoOpsForHost(hid)
		for _, r := range matched {
			if groveapp.RepoPinned(hid, r.Path, m.cfg) {
				pinned = append(pinned, pinnedItem{
					hostID: hid,
					repo:   r,
					rank:   groveapp.RepoActivityRank(r, lookupOp(ops, hid, r.Path)),
				})
			}
		}
	}

	if !multiHost {
		localMatched := m.buildMatchedHostRepos(groveapp.LocalHostID, m.hostMeta(groveapp.LocalHostID))
		collectPinned(groveapp.LocalHostID, localMatched)
		if len(pinned) > 0 {
			if sortActive && len(pinned) > 1 {
				slices.SortStableFunc(pinned, func(a, b pinnedItem) int { return cmp.Compare(b.rank, a.rank) })
			}
			rows = append(rows, repoRow{pinnedHdr: true, count: len(pinned)})
			for i := range pinned {
				rows = append(rows, repoRow{hostID: pinned[i].hostID, group: pinned[i].repo.Group, repo: &pinned[i].repo, pinned: true})
			}
		}
		sections := groveapp.BuildRepoGroupsWithSort(localMatched, groveapp.FilterAll, "", sortActive, m.repoOpsForHost(groveapp.LocalHostID), groveapp.LocalHostID)
		rows = m.appendGroupSections(rows, groveapp.LocalHostID, sections, false)
	} else {
		snaps := m.allHostSnapshots()
		matchedByHost := make([][]model.RepoSummary, len(snaps))
		for i, snap := range snaps {
			hid := hostIDOrLocal(snap.Meta.ID)
			if scope != "" && hid != scope {
				continue
			}
			matchedByHost[i] = m.buildMatchedHostRepos(hid, snap.Meta)
			collectPinned(hid, matchedByHost[i])
		}
		if len(pinned) > 0 {
			if sortActive && len(pinned) > 1 {
				slices.SortStableFunc(pinned, func(a, b pinnedItem) int { return cmp.Compare(b.rank, a.rank) })
			}
			rows = append(rows, repoRow{pinnedHdr: true, count: len(pinned)})
			for i := range pinned {
				rows = append(rows, repoRow{hostID: pinned[i].hostID, group: pinned[i].repo.Group, repo: &pinned[i].repo, pinned: true})
			}
		}

		filtered := m.group != "" || m.dirtyOnly || m.multiOnly || m.queries[0] != ""
		for i, snap := range snaps {
			hid := hostIDOrLocal(snap.Meta.ID)
			if scope != "" && hid != scope {
				continue
			}
			matched := matchedByHost[i]
			if scope == "" {
				hostNameMatch := m.queries[0] != "" && (groveapp.FuzzyMatch(snap.Meta.Name, m.queries[0]) || groveapp.FuzzyMatch(hid, m.queries[0]))
				if filtered && len(matched) == 0 && !hostNameMatch {
					continue
				}
				rows = append(rows, repoRow{hostID: hid, hostRow: true})
				if m.hostFolded[hid] {
					continue
				}
			}
			if snap.Status != groveapp.HostOnline {
				if statusText := m.hostStatusText(snap); statusText != "" {
					rows = append(rows, repoRow{hostID: hid, hostInfo: statusText})
				}
			}
			sections := groveapp.BuildRepoGroupsWithSort(matched, groveapp.FilterAll, "", sortActive, m.repoOpsForHost(hid), hid)
			omitSingleOther := len(sections) == 1 && (sections[0].Name == "" || strings.EqualFold(sections[0].Name, "other"))
			rows = m.appendGroupSections(rows, hid, sections, omitSingleOther)
		}
	}

	// 2. Collapsible Hidden (N) drawer at bottom (scoped to active Host Scope).
	hiddenEntries := m.hiddenEntriesForScope()
	if len(hiddenEntries) > 0 {
		rows = append(rows, repoRow{hiddenHdr: true, count: len(hiddenEntries)})
		if m.hiddenDrawerOpen {
			for i := range hiddenEntries {
				rows = append(rows, repoRow{hostID: hiddenEntries[i].HostID, hiddenEntry: &hiddenEntries[i]})
			}
		}
	} else {
		m.hiddenDrawerOpen = false
	}

	m.rows, m.selected = rows, 0
	for _, match := range []func(repoRow) bool{
		previous.matches,
		func(r repoRow) bool {
			return previous.isHiddenItem() && r.isHiddenHeader()
		},
		func(r repoRow) bool {
			return r.repo != nil && r.tree == nil && !r.pinned && r.effectiveHostID() == previous.effectiveHostID() && r.repoPath() == previous.repoPath()
		},
		func(r repoRow) bool { return r.repo != nil },
	} {
		if i := slices.IndexFunc(rows, match); i >= 0 {
			m.selected = i
			break
		}
	}
}

func lookupOp(ops map[string]model.RepoOperationKind, hostID, repoPath string) model.RepoOperationKind {
	if len(ops) == 0 {
		return model.OpNone
	}
	if op, ok := ops[groveapp.RepoKey{HostID: hostIDOrLocal(hostID), Path: repoPath}.String()]; ok {
		return op
	}
	return ops[repoPath]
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
		case row.isPinnedHeader() || row.isHostStatus():
			return nil
		case row.isHiddenHeader():
			m.hiddenDrawerOpen = !m.hiddenDrawerOpen
		case row.isHiddenItem():
			return m.unhideEntry(*row.hiddenEntry)
		case row.isHost():
			m.hostFolded[hid] = !m.hostFolded[hid]
			m.persistCollapseState()
		case row.isGroup():
			m.folded[groupFoldKey(hid, row.group)] = !m.folded[groupFoldKey(hid, row.group)]
			m.persistCollapseState()
		case row.repo != nil && !row.pinned && repoHasWorktrees(*row.repo):
			key := repoStateKey(hid, row.repoPath())
			m.expanded[key] = !m.expanded[key]
		default:
			return nil
		}
		m.rebuildRows()
	case "enter":
		switch {
		case row.isPinnedHeader():
			return nil
		case row.isHiddenHeader():
			m.hiddenDrawerOpen = !m.hiddenDrawerOpen
			m.rebuildRows()
			return nil
		case row.isHiddenItem():
			return m.unhideEntry(*row.hiddenEntry)
		case row.isHost():
			m.hostFolded[hid] = !m.hostFolded[hid]
			m.persistCollapseState()
			m.rebuildRows()
			return nil
		case row.isHostStatus():
			return m.reconnectHost(hid)
		case row.isGroup():
			m.folded[groupFoldKey(hid, row.group)] = !m.folded[groupFoldKey(hid, row.group)]
			m.persistCollapseState()
			m.rebuildRows()
			return nil
		}
		return m.activate(row, true)
	case "*":
		target := row
		if target.repo == nil {
			target = m.active
		}
		m.togglePinRow(target)
	case "s":
		m.toggleRepoSort()
	case "x":
		if row.repo != nil || row.isGroup() {
			m.hideRow(row)
		}
	case "-":
		m.collapseAllWorkspaces()
	case "+", "=":
		m.expandAllWorkspaces()
	case "@":
		m.openHostScopePicker()
	case "r":
		if row.isHost() || row.isHostStatus() {
			if hid == groveapp.LocalHostID && m.anyBusy() {
				return nil
			}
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
		if m.activeBusy() == "" {
			if row.isHost() {
				return m.fetchHost(hid)
			}
			if m.hasRemoteHosts() && m.hostScope != "" && row.repo == nil {
				return m.fetchHost(m.hostScope)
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
		m.openBatchDialog()
	}
	return nil
}

func (m *app) openBatchDialog() {
	var targets []batchHostTarget
	var allPaths []string
	collectHost := func(hid string) {
		meta := m.hostMeta(hid)
		var paths []string
		for _, repo := range m.visibleHostRepos(hid) {
			if m.matchesFiltersForHost(meta, repo) {
				paths = append(paths, repo.Path)
			}
		}
		if len(paths) > 0 {
			targets = append(targets, batchHostTarget{hostID: hid, paths: paths})
			allPaths = append(allPaths, paths...)
		}
	}
	batchHost := groveapp.LocalHostID
	switch {
	case !m.hasRemoteHosts():
		collectHost(groveapp.LocalHostID)
	case m.hostScope != "":
		batchHost = m.hostScope
		collectHost(m.hostScope)
	default:
		for _, snap := range m.allHostSnapshots() {
			if snap.IsLocal || snap.Status == groveapp.HostOnline {
				collectHost(snap.Meta.ID)
			}
		}
		if len(targets) == 1 {
			batchHost = targets[0].hostID
		} else {
			batchHost = ""
		}
	}
	m.dialog = &dialog{kind: "batch", hostID: batchHost, paths: allPaths, batchTargets: targets}
}
