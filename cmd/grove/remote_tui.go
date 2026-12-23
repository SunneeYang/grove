package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	groveapp "grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/remote/netscan"
	"grove/internal/remote/peer"
	remoteruntime "grove/internal/remote/runtime"
	remoteserver "grove/internal/remote/server"
	remotessh "grove/internal/remote/ssh"
)

func hostIDOrLocal(hostID string) string {
	return remoteruntime.FormatHostIDOrLocal(hostID)
}

// repoStateKey namespaces cache/UI state keys per host while keeping local paths
// bare so legacy local-only key lookups remain 100% compatible.
func repoStateKey(hostID, path string) string {
	if path == "" {
		return ""
	}
	if hostID == "" || hostID == groveapp.LocalHostID {
		return path
	}
	return groveapp.RepoKey{HostID: hostID, Path: path}.String()
}

func groupFoldKey(hostID, group string) string {
	if hostID == "" || hostID == groveapp.LocalHostID {
		return group
	}
	return hostID + "\x00" + group
}

func isRemoteAbsPath(p string) bool {
	return strings.HasPrefix(p, "/") || remotepath.IsWindowsPath(p)
}

// ── Manager Initialization & Callbacks ────────────────────────────────────────

func (m *app) setSendMsg(fn func(tea.Msg)) {
	if fn == nil {
		m.sendMsg.Store(nil)
		return
	}
	m.sendMsg.Store(&fn)
}

func (m *app) hasSendMsg() bool {
	fn := m.sendMsg.Load()
	return fn != nil && *fn != nil
}

// postMsg delivers asynchronous runtime events to Bubble Tea without blocking
// callers that may be executing synchronously inside Update().
func (m *app) postMsg(msg tea.Msg) {
	if fn := m.sendMsg.Load(); fn != nil && *fn != nil {
		send := *fn
		go send(msg)
	}
}

func (m *app) initHosts() {
	m.hostFolded = make(map[string]bool)
	m.localOps = make(map[string]model.RepoOperationKind)
	m.sshConsentDone = make(chan struct{})
	m.remoteMgr = remoteruntime.NewManager(remoteruntime.Options{
		Config:        m.cfg,
		LocalServices: m.svc,
		LocalBus:      m.bus,
		ClientVersion: groveSidecarVersion,
		AuthStoreDir:  peerAuthDirOverride,
		Callbacks: remoteruntime.Callbacks{
			OnHostsChanged: func(snapshots []remoteruntime.HostSnapshot) {
				seq := m.hostEventSeq.Add(1)
				m.postMsg(remoteHostsChangedMsg{seq: seq, snapshots: snapshots})
			},
			OnRepoChanged: func(hostID, repoPath string) {
				m.postMsg(watcherRepoMsg{hostID: hostID, path: repoPath})
			},
			OnPeerServerChanged: func(status remoteserver.PeerHostStatus) {
				seq := m.peerEventSeq.Add(1)
				m.postMsg(peerServerStatusMsg{seq: seq, status: status})
			},
			OnPersistAutoStart: func(hostID string) {
				m.postMsg(persistAutoStartMsg{hostID: hostID})
			},
			AskPass: m.remoteAskPassFunc(),
			SSHConsent: &tuiSSHConsentPrompter{
				appCtx: m.ctx,
				done:   m.sshConsentDone,
				send:   m.postMsg,
				ready:  m.hasSendMsg,
			},
		},
	})
	m.hostSnapshots = m.remoteMgr.Snapshots()
	m.hydrateCollapseState()
}

// ── Host Queries & Routing (delegated to remoteMgr) ───────────────────────────

func (m *app) isHostDisabledOrRemoved(snap remoteruntime.HostSnapshot) bool {
	if snap.IsLocal || snap.Meta.RelayParentID != "" {
		return false
	}
	if m.cfg != nil && snap.Meta.ID != "" && snap.Meta.ID != groveapp.LocalHostID {
		idx := slices.IndexFunc(m.cfg.Hosts, func(h config.HostConfig) bool { return h.ID == snap.Meta.ID })
		if idx < 0 {
			return true
		}
		return !m.cfg.Hosts[idx].Enabled
	}
	return snap.IsDisabled()
}

func (m *app) allHostSnapshots() []remoteruntime.HostSnapshot {
	raw := m.hostSnapshots
	if len(raw) == 0 && m.remoteMgr != nil {
		raw = m.remoteMgr.Snapshots()
	}
	if len(raw) == 0 {
		return nil
	}
	out := make([]remoteruntime.HostSnapshot, 0, len(raw))
	for _, snap := range raw {
		if !m.isHostDisabledOrRemoved(snap) {
			out = append(out, snap)
		}
	}
	return out
}

func (m *app) hostSnapshot(hostID string) (remoteruntime.HostSnapshot, bool) {
	hid := hostIDOrLocal(hostID)
	if i := slices.IndexFunc(m.hostSnapshots, func(s remoteruntime.HostSnapshot) bool { return s.Meta.ID == hid }); i >= 0 {
		return m.hostSnapshots[i], true
	}
	if m.remoteMgr != nil {
		return m.remoteMgr.Snapshot(hid)
	}
	return remoteruntime.HostSnapshot{}, false
}

func (m *app) hasRemoteHosts() bool {
	return slices.ContainsFunc(m.allHostSnapshots(), func(s remoteruntime.HostSnapshot) bool {
		return !s.IsLocal && s.Meta.ID != groveapp.LocalHostID
	})
}

func (m *app) isRemoteHost(hostID string) bool {
	if m.remoteMgr != nil {
		return m.remoteMgr.IsRemoteHost(hostID)
	}
	return hostIDOrLocal(hostID) != groveapp.LocalHostID
}

func (m *app) activeHostID() string                { return hostIDOrLocal(m.active.hostID) }
func (m *app) activeServices() *groveapp.Services  { return m.servicesForHost(m.activeHostID()) }
func (m *app) hostDisplayName(hostID string) string {
	meta := m.hostMeta(hostID)
	return defaultText(meta.Name, meta.ID)
}

func (m *app) servicesForHost(hostID string) *groveapp.Services {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID && m.svc != nil {
		return m.svc
	}
	if hc, ok := m.hostConfigByID(hid); ok && !hc.Enabled {
		return nil
	}
	if m.remoteMgr != nil {
		return m.remoteMgr.ServicesForHost(hid)
	}
	return nil
}

func (m *app) busForHost(hostID string) *eventbus.Bus {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID && m.bus != nil {
		return m.bus
	}
	if m.remoteMgr != nil {
		return m.remoteMgr.BusForHost(hid)
	}
	return m.bus
}

func (m *app) hostMeta(hostID string) groveapp.HostMeta {
	hid := hostIDOrLocal(hostID)
	if snap, ok := m.hostSnapshot(hid); ok {
		return snap.Meta
	}
	if m.remoteMgr != nil {
		return m.remoteMgr.HostMeta(hid)
	}
	return groveapp.HostMeta{ID: groveapp.LocalHostID, Name: remoteruntime.LocalHostDisplayName(), Kind: groveapp.HostKindLocal, PathSep: "/"}
}

func (m *app) hostPathSep(hostID string) string {
	hid := hostIDOrLocal(hostID)
	if snap, ok := m.hostSnapshot(hid); ok && snap.Meta.PathSep != "" {
		return snap.Meta.PathSep
	}
	if m.remoteMgr != nil {
		return m.remoteMgr.HostPathSep(hid)
	}
	return "/"
}

func (m *app) hostConfigByID(hostID string) (config.HostConfig, bool) {
	if m.cfg != nil {
		if i := slices.IndexFunc(m.cfg.Hosts, func(h config.HostConfig) bool { return h.ID == hostID }); i >= 0 {
			hc := m.cfg.Hosts[i]
			hc.Roots = slices.Clone(hc.Roots)
			hc.HiddenRepos = slices.Clone(hc.HiddenRepos)
			hc.HiddenDirs = slices.Clone(hc.HiddenDirs)
			hc.PinnedRepos = slices.Clone(hc.PinnedRepos)
			hc.CollapsedGroups = slices.Clone(hc.CollapsedGroups)
			return hc, true
		}
	}
	if m.remoteMgr != nil {
		if hc, ok := m.remoteMgr.HostConfig(hostID); ok {
			return hc, true
		}
	}
	return config.HostConfig{}, false
}

func (m *app) hostReposSlice(hostID string) []model.RepoSummary {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID {
		return m.repos
	}
	if hc, ok := m.hostConfigByID(hid); ok && !hc.Enabled {
		return nil
	}
	for i := range m.hostSnapshots {
		if m.hostSnapshots[i].Meta.ID == hid {
			return m.hostSnapshots[i].Repos
		}
	}
	return nil
}

func (m *app) setHostRepos(hostID string, repos []model.RepoSummary) {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID {
		m.repos = repos
		if m.remoteMgr != nil {
			m.remoteMgr.SetLocalRepos(repos)
		}
	}
	for i := range m.hostSnapshots {
		if m.hostSnapshots[i].Meta.ID == hid {
			m.hostSnapshots[i].Repos = repos
			break
		}
	}
}

func (m *app) syncLocalHealth() {
	if m.remoteMgr == nil {
		return
	}
	localHealth := make(map[string]model.HealthStatus)
	for k, v := range m.health {
		if !strings.ContainsRune(k, '\x00') {
			localHealth[k] = v
		}
	}
	m.remoteMgr.SetLocalHealth(localHealth)
}

func (m *app) syncLocalOperation(repoPath string, op model.RepoOperationState) {
	if m.remoteMgr == nil || repoPath == "" {
		return
	}
	if m.localOps == nil {
		m.localOps = make(map[string]model.RepoOperationKind)
	}
	prev, had := m.localOps[repoPath]
	var next model.RepoOperationKind
	if op.InProgress {
		next = op.Kind
	} else if op.HasConflicts {
		next = model.OpConflict
	}
	if next != model.OpNone {
		if had && prev == next {
			return
		}
		m.localOps[repoPath] = next
	} else {
		if !had {
			return
		}
		delete(m.localOps, repoPath)
	}
	m.remoteMgr.SetLocalOperations(m.localOps)
}

func (m *app) invalidateHostCache(hostID string) {
	hid := hostIDOrLocal(hostID)
	if hid != groveapp.LocalHostID {
		m.repoCache.InvalidateHost(hid)
		return
	}
	for _, repo := range m.repos {
		m.repoCache.InvalidateRepo(repo.Path)
	}
}

func (m *app) clearHostHealth(hostID string) {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID {
		for k := range m.health {
			if !strings.ContainsRune(k, '\x00') {
				delete(m.health, k)
			}
		}
		m.syncLocalHealth()
		return
	}
	prefix := hid + "\x00"
	for k := range m.health {
		if strings.HasPrefix(k, prefix) {
			delete(m.health, k)
		}
	}
}

func (m *app) pruneRemovedHostUIState() {
	visible := m.allHostSnapshots()
	active := make(map[string]bool, len(visible))
	for _, snap := range visible {
		active[snap.Meta.ID] = true
	}
	if m.hostScope != "" && (!m.hasRemoteHosts() || !active[m.hostScope]) {
		m.hostScope = ""
	}
	for id := range m.hostFolded {
		if id != groveapp.LocalHostID && !active[id] {
			delete(m.hostFolded, id)
			m.invalidateHostCache(id)
			m.clearHostHealth(id)
		}
	}
	for key := range m.folded {
		if hid := groupFoldKeyHostID(key); hid != groveapp.LocalHostID && !active[hid] {
			delete(m.folded, key)
		}
	}
}

// ── Bubble Tea Messages & Runtime Lifecycle ───────────────────────────────────

type remoteHostsChangedMsg struct {
	seq       uint64
	snapshots []remoteruntime.HostSnapshot
}

type peerServerStatusMsg struct {
	seq    uint64
	status remoteserver.PeerHostStatus
}

type persistAutoStartMsg struct {
	hostID string
}

type remoteScanMsg struct {
	hostID string
	repos  []model.RepoSummary
	err    error
}

type remoteNetscanMsg struct {
	ifaces     []netscan.LocalInterface
	err        error
	peerStatus *remoteserver.PeerHostStatus
}

type peerActionMsg struct {
	notice     string
	status     string
	err        error
	inviteURI  string
	expiresAt  time.Time
	pairedHost *config.HostConfig
	peerStatus *remoteserver.PeerHostStatus
	origin     *dialog
}

func (m *app) startRemoteRuntime() tea.Cmd {
	if m.remoteMgr == nil || m.cfg == nil {
		return nil
	}
	hasEnabledHosts := slices.ContainsFunc(m.cfg.Hosts, func(h config.HostConfig) bool { return h.Enabled })
	if !m.cfg.RemoteServer.Enabled && !hasEnabledHosts {
		return nil
	}
	mgr, ctx := m.remoteMgr, m.ctx
	return func() tea.Msg {
		mgr.Start(ctx)
		return nil
	}
}

func (m *app) stopAllRemote() {
	m.closeSSHConsent()
	if m.remoteMgr != nil {
		m.remoteMgr.Close()
	}
	m.peerStatus = remoteserver.PeerHostStatus{}
}

func (m *app) applyHostsSnapshot(msg remoteHostsChangedMsg) tea.Cmd {
	if msg.seq > 0 && msg.seq <= m.appliedHostSeq {
		return nil
	}
	if msg.seq > 0 {
		m.appliedHostSeq = msg.seq
	}

	snapshots := msg.snapshots
	if msg.seq > 0 && m.remoteMgr != nil {
		snapshots = m.remoteMgr.Snapshots()
	}

	prevRepos := make(map[string][]model.RepoSummary, len(m.hostSnapshots))
	for _, snap := range m.hostSnapshots {
		if !snap.IsLocal && !m.isHostDisabledOrRemoved(snap) {
			prevRepos[snap.Meta.ID] = snap.Repos
		}
	}

	activeHost := m.activeHostID()
	reloadActive := false
	for _, snap := range snapshots {
		if snap.IsLocal || m.isHostDisabledOrRemoved(snap) {
			continue
		}
		if !reflect.DeepEqual(prevRepos[snap.Meta.ID], snap.Repos) {
			m.invalidateHostCache(snap.Meta.ID)
			m.clearHostHealth(snap.Meta.ID)
			if snap.Meta.ID == activeHost {
				reloadActive = true
			}
		}
	}

	m.hostSnapshots = snapshots
	m.pruneRemovedHostUIState()
	m.rebuildRows()
	m.syncActive()

	if reloadActive && m.active.target() != "" && m.servicesForHost(activeHost) != nil {
		return m.loadRepo()
	}
	return nil
}

func (m *app) applyPeerServerStatus(msg peerServerStatusMsg) {
	if msg.seq > 0 && msg.seq < m.appliedPeerSeq {
		return
	}
	if msg.seq > 0 {
		m.appliedPeerSeq = msg.seq
	}
	m.peerStatus = msg.status
}

func (m *app) persistAutoStart(hostID string) {
	if m.cfg == nil {
		return
	}
	next := m.cfg.Clone()
	for i := range next.Hosts {
		if next.Hosts[i].ID == hostID && !next.Hosts[i].AllowAutoStart {
			next.Hosts[i].AllowAutoStart = true
			m.cfg = &next
			if m.configPath != "" {
				if m.configSaver == nil {
					m.configSaver = groveapp.NewConfigSaver()
				}
				rev := m.configSaver.NextRevision()
				m.configRev = rev
				_ = m.configSaver.Save(rev, m.configPath, &next)
			}
			return
		}
	}
}

func (m *app) applyRemoteScan(msg remoteScanMsg) tea.Cmd {
	if msg.err != nil {
		m.setNotice(m.hostDisplayName(msg.hostID)+": "+msg.err.Error(), msg.err)
		return nil
	}
	m.invalidateHostCache(msg.hostID)
	m.setHostRepos(msg.hostID, msg.repos)
	m.clearHostHealth(msg.hostID)
	m.rebuildRows()
	m.syncActive()
	if m.active.target() != "" && m.activeHostID() == msg.hostID {
		return m.loadRepo()
	}
	return nil
}

func (m *app) refreshHost(hostID string) tea.Cmd {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID {
		if m.svc == nil || m.svc.Workspace == nil {
			return nil
		}
		m.busy = "Scanning repositories…"
		m.invalidateHostCache(groveapp.LocalHostID)
		ctx, mgr, ws := m.ctx, m.remoteMgr, m.svc.Workspace
		return func() tea.Msg {
			if mgr != nil {
				repos, err := mgr.RefreshHost(ctx, groveapp.LocalHostID)
				return scanMsg{repos, err}
			}
			repos, err := ws.ScanAll(ctx)
			return scanMsg{repos, err}
		}
	}
	if m.remoteMgr == nil || m.servicesForHost(hid) == nil {
		return m.reconnectHost(hid)
	}
	ctx, mgr := m.ctx, m.remoteMgr
	return func() tea.Msg {
		repos, err := mgr.RefreshHost(ctx, hid)
		return remoteScanMsg{hostID: hid, repos: repos, err: err}
	}
}

func (m *app) fetchHost(hostID string) tea.Cmd {
	if m.anyBusy() {
		return nil
	}
	hid := hostIDOrLocal(hostID)
	svc := m.servicesForHost(hid)
	if m.remoteMgr == nil || svc == nil || svc.Workspace == nil {
		m.setNotice("Host "+m.hostDisplayName(hid)+" is offline.", nil)
		return nil
	}
	ctx, mgr := m.ctx, m.remoteMgr
	stream, unsubscribe := m.busForHost(hid).Subscribe(16)
	m.fetchStream = stream
	m.busy = "Fetching " + m.hostDisplayName(hid) + "…"
	return tea.Batch(listenFetch(stream), func() tea.Msg {
		defer unsubscribe()
		result, err := mgr.FetchHost(ctx, hid)
		return fetchDoneMsg{hostID: hid, repos: svc.Workspace.GetCached(), result: result, err: err}
	})
}

func (m *app) reconnectHost(hostID string) tea.Cmd {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID {
		return m.refreshHost(hid)
	}
	hc, ok := m.hostConfigByID(hid)
	if !ok {
		m.setNotice("Host "+hid+" is not in configuration", nil)
		return nil
	}
	if !hc.Enabled {
		m.setNotice(defaultText(hc.Name, hc.ID)+" is disabled — enable it in Settings → Hosts & Roots", nil)
		return nil
	}
	if m.remoteMgr != nil {
		m.remoteMgr.ReconnectHost(hid)
		m.hostSnapshots = m.remoteMgr.Snapshots()
	}
	m.rebuildRows()
	m.setNotice("Reconnecting to "+defaultText(hc.Name, hc.ID)+"…", nil)
	return nil
}

func (m *app) disconnectHost(hostID string) tea.Cmd {
	hid := hostIDOrLocal(hostID)
	if !m.isRemoteHost(hid) || m.remoteMgr == nil {
		return nil
	}
	m.remoteMgr.DisconnectHost(hid)
	m.hostSnapshots = m.remoteMgr.Snapshots()
	m.rebuildRows()
	m.setNotice("Disconnected "+m.hostDisplayName(hid), nil)
	return nil
}

func (m *app) upgradeHost(hostID string) tea.Cmd {
	hid := hostIDOrLocal(hostID)
	if m.remoteMgr == nil {
		return nil
	}
	hc, ok := m.hostConfigByID(hid)
	if !ok {
		m.setNotice("Host "+hid+" is not in configuration", nil)
		return nil
	}
	if !hc.Enabled {
		m.setNotice(defaultText(hc.Name, hc.ID)+" is disabled — enable it in Settings → Hosts & Roots", nil)
		return nil
	}
	ctx, mgr, name := m.ctx, m.remoteMgr, m.hostDisplayName(hid)
	return func() tea.Msg {
		if err := mgr.UpgradeHost(ctx, hid); err != nil {
			return peerActionMsg{err: err}
		}
		return peerActionMsg{notice: "Upgraded " + name, status: "Upgraded " + name}
	}
}

func (m *app) probeSSHHost(hc config.HostConfig) tea.Cmd {
	if m.remoteMgr == nil {
		return nil
	}
	ctx, mgr := m.ctx, m.remoteMgr
	return func() tea.Msg {
		probe, plan, err := mgr.ProbeSSH(ctx, hc)
		if err != nil {
			return peerActionMsg{err: err}
		}
		summary := fmt.Sprintf("SSH OK (%s/%s)", defaultText(probe.OS, "linux"), defaultText(probe.Arch, "amd64"))
		remoteVer := defaultText(probe.DaemonVersion, probe.DiskVersion)
		if remoteVer != "" {
			summary += " · remote v" + strings.TrimPrefix(remoteVer, "v")
		} else if plan.NeedsUploadConsent {
			summary += " · grove binary not installed"
		}
		return peerActionMsg{notice: summary, status: summary}
	}
}

func (m *app) applyRemoteConfigChanges(old, next *config.Config) tea.Cmd {
	if m.remoteMgr == nil || next == nil {
		return nil
	}
	listenerChanged := old == nil ||
		old.RemoteServer.Enabled != next.RemoteServer.Enabled ||
		old.RemoteServer.Port != next.RemoteServer.Port ||
		!slices.Equal(old.RemoteServer.ListenAddrs, next.RemoteServer.ListenAddrs)
	relayChanged := old == nil || old.RemoteServer.RelaySSHHosts != next.RemoteServer.RelaySSHHosts
	hostsChanged := old == nil || !reflect.DeepEqual(old.Hosts, next.Hosts)
	rootsChanged := old == nil || !slices.Equal(old.Roots, next.Roots)

	// Revoke relay access immediately before any listener or network operations.
	if relayChanged && !next.RemoteServer.RelaySSHHosts {
		m.remoteMgr.SetPeerRelayEnabled(false)
	}

	var cmds []tea.Cmd
	if listenerChanged {
		if hostsChanged || rootsChanged {
			hostsOnly := next.Clone()
			if old != nil {
				hostsOnly.RemoteServer = old.RemoteServer
				hostsOnly.RemoteServer.ListenAddrs = slices.Clone(old.RemoteServer.ListenAddrs)
			} else {
				hostsOnly.RemoteServer = config.RemoteServerConfig{}
			}
			hostsOnly.RemoteServer.RelaySSHHosts = next.RemoteServer.RelaySSHHosts
			m.remoteMgr.SyncConfig(&hostsOnly)
		} else if relayChanged && next.RemoteServer.RelaySSHHosts {
			m.remoteMgr.SetPeerRelayEnabled(true)
		}
		prevEnabled := old != nil && old.RemoteServer.Enabled
		rs := next.RemoteServer
		addrs := slices.Clone(rs.ListenAddrs)
		mgr := m.remoteMgr
		cmds = append(cmds, func() tea.Msg {
			var (
				st  remoteserver.PeerHostStatus
				err error
			)
			if rs.Enabled != prevEnabled {
				st, err = mgr.SetPeerServerEnabled(rs.Enabled, rs.Port, addrs)
			} else {
				st, err = mgr.ReconfigurePeerServer(rs.Port, addrs)
			}
			if err != nil {
				return peerActionMsg{err: err, peerStatus: &st}
			}
			if !rs.Enabled {
				if prevEnabled {
					return peerActionMsg{status: "Remote access server stopped", peerStatus: &st}
				}
				return peerActionMsg{peerStatus: &st}
			}
			active := 0
			for _, bs := range st.BindStatuses {
				if bs.Active {
					active++
				}
			}
			return peerActionMsg{
				notice:     fmt.Sprintf("Peer server listening on %d address(es)", active),
				status:     fmt.Sprintf("Listening on %d address(es)", active),
				peerStatus: &st,
			}
		})
	} else if hostsChanged || rootsChanged {
		m.remoteMgr.SyncConfig(next)
	} else if relayChanged && next.RemoteServer.RelaySSHHosts {
		m.remoteMgr.SetPeerRelayEnabled(true)
	}

	if hostsChanged {
		m.appliedHostSeq = m.hostEventSeq.Load()
		m.hostSnapshots = m.remoteMgr.Snapshots()
		m.pruneRemovedHostUIState()
		m.rebuildRows()
		m.syncActive()
	}
	return tea.Batch(cmds...)
}

func (m *app) currentPeerStatus() remoteserver.PeerHostStatus {
	if m.remoteMgr != nil && (m.peerStatus.Running || m.peerStatus.ServerFP != "") {
		return m.remoteMgr.PeerServerStatus()
	}
	return m.peerStatus
}

func (m *app) peerActiveClientCount() int {
	if len(m.peerStatus.ActiveClients) > 0 {
		return len(m.peerStatus.ActiveClients)
	}
	return m.peerClientsOverride
}

func (m *app) hostStatusText(snap remoteruntime.HostSnapshot) string {
	switch snap.Status {
	case groveapp.HostConnecting:
		return "Connecting…"
	case groveapp.HostBootstrapping:
		return "Probing Linux server…"
	case groveapp.HostReconnecting:
		if snap.RetryInSec > 0 {
			return fmt.Sprintf("Connection lost · retrying in %ds…  [R] Retry", snap.RetryInSec)
		}
		return "Reconnecting…  [R] Retry"
	case groveapp.HostOffline:
		return "Offline · [R] Connect"
	case groveapp.HostError:
		if snap.LastError != "" {
			return terminalText(snap.LastError) + "  [R] Retry"
		}
		return "Connection error · [R] Retry"
	default:
		return ""
	}
}

// ── Remote AskPass bridge ─────────────────────────────────────────────────────

func (m *app) remoteAskPassFunc() remoteruntime.AskPassFunc {
	handler := m.newRemoteAskPassHandler(m.ctx, m.postMsg)
	return func(reqCtx context.Context, hostID, hostName, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
		if !m.hasSendMsg() {
			return gitexec.AskPassResponse{Cancelled: true}, nil
		}
		return handler(reqCtx, hostID, hostName, hostAction, req)
	}
}

func (m *app) newRemoteAskPassHandler(hostCtx context.Context, send func(tea.Msg)) remoteruntime.AskPassFunc {
	done := m.askPassDone
	return func(reqCtx context.Context, hostID, hostName, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
		if send == nil {
			return gitexec.AskPassResponse{Cancelled: true}, nil
		}
		select {
		case <-reqCtx.Done():
			return gitexec.AskPassResponse{Cancelled: true}, nil
		case <-hostCtx.Done():
			return gitexec.AskPassResponse{Cancelled: true}, nil
		case <-done:
			return gitexec.AskPassResponse{Cancelled: true}, nil
		default:
		}
		reply := make(chan gitexec.AskPassResponse, 1)
		send(askPassPromptMsg{ctx: reqCtx, req: req, reply: reply, hostID: hostID, hostName: hostName, action: hostAction})
		select {
		case resp := <-reply:
			return resp, nil
		case <-reqCtx.Done():
			return gitexec.AskPassResponse{Cancelled: true}, nil
		case <-hostCtx.Done():
			return gitexec.AskPassResponse{Cancelled: true}, nil
		case <-done:
			return gitexec.AskPassResponse{Cancelled: true}, nil
		}
	}
}

// ── Open SSH Terminal for Linux SSH hosts ─────────────────────────────────────

func (m *app) openSSHTerminal() tea.Cmd {
	hc, ok := m.hostConfigByID(m.activeHostID())
	if !ok || strings.ToLower(strings.TrimSpace(hc.Kind)) != config.HostKindSSH {
		m.setNotice("SSH terminal is only available for Linux SSH hosts.", nil)
		return nil
	}
	if !hc.Enabled {
		m.setNotice(defaultText(hc.Name, hc.ID)+" is disabled — enable it in Settings → Hosts & Roots", nil)
		return nil
	}
	if err := remotessh.ValidateTarget(hc.SSHTarget); err != nil {
		m.setNotice("", err)
		return nil
	}
	targetPath := m.active.target()
	quoted := "'" + strings.ReplaceAll(targetPath, "'", `'\''`) + "'"
	remoteCmd := fmt.Sprintf("cd %s && exec ${SHELL:-sh} -l", quoted)
	cmd := exec.CommandContext(m.ctx, "ssh", "-t", "--", hc.SSHTarget, remoteCmd)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			return externalErrorMsg{err}
		}
		return nil
	})
}

// ── Settings → Remote state, fields, and modals ───────────────────────────────

type remoteSettingsState struct {
	loaded    bool
	loading   bool
	ifaces    []netscan.LocalInterface
	scanErr   error
	statusMsg string
	statusErr bool
}

func (m *app) loadRemoteSettings() tea.Cmd {
	if m.remoteSettings == nil {
		m.remoteSettings = &remoteSettingsState{}
	}
	m.remoteSettings.loading = true
	scanFn := m.netscanFunc
	mgr := m.remoteMgr
	return func() tea.Msg {
		var (
			ifaces []netscan.LocalInterface
			err    error
		)
		if scanFn != nil {
			ifaces, err = scanFn()
		} else if mgr != nil {
			ifaces, err = mgr.RescanInterfaces()
		}
		var ps *remoteserver.PeerHostStatus
		if mgr != nil {
			st := mgr.PeerServerStatus()
			ps = &st
		}
		return remoteNetscanMsg{ifaces: ifaces, err: err, peerStatus: ps}
	}
}

func (m *app) applyRemoteNetscan(msg remoteNetscanMsg) {
	if m.remoteSettings == nil {
		m.remoteSettings = &remoteSettingsState{}
	}
	m.remoteSettings.loaded = true
	m.remoteSettings.loading = false
	m.remoteSettings.ifaces = msg.ifaces
	m.remoteSettings.scanErr = msg.err
	if msg.peerStatus != nil {
		m.peerStatus = *msg.peerStatus
	}
}

func (m *app) applyPeerAction(msg peerActionMsg) tea.Cmd {
	if m.remoteSettings == nil {
		m.remoteSettings = &remoteSettingsState{}
	}
	if msg.peerStatus != nil {
		m.peerStatus = *msg.peerStatus
	}
	if msg.err != nil {
		m.remoteSettings.statusMsg = msg.err.Error()
		m.remoteSettings.statusErr = true
		if msg.origin != nil && m.dialog == msg.origin {
			msg.origin.err = msg.err
		}
		m.setNotice("", msg.err)
		return nil
	}
	if msg.status != "" {
		m.remoteSettings.statusMsg = msg.status
		m.remoteSettings.statusErr = false
	}
	if msg.notice != "" {
		m.setNotice(msg.notice, nil)
	}
	if msg.pairedHost != nil {
		if msg.origin != nil && m.dialog == msg.origin {
			m.dialog = msg.origin.parent
		}
		if m.dialog != nil && (m.dialog.kind == "settings" || m.dialog.kind == "onboarding") && m.dialog.settings != nil {
			s := m.dialog.settings
			hc := *msg.pairedHost
			hc.ID = remoteruntime.GenerateHostID(defaultText(hc.Name, hc.ID), s.next.Hosts)
			s.next.Hosts = append(s.next.Hosts, hc)
			if m.dialog.kind == "onboarding" {
				s.index = len(s.next.Roots) + len(s.next.Hosts) - 1
			}
			m.remoteSettings.statusMsg = "Paired with " + defaultText(hc.Name, hc.ID) + " — press Ctrl+S to save & connect"
			m.remoteSettings.statusErr = false
		}
	}
	if msg.inviteURI != "" {
		return m.copyText(msg.inviteURI, "pairing invite")
	}
	return nil
}

func (m *app) remoteSettingsFields(d *dialog, s *settingsState) []settingField {
	c := &s.next
	if c.RemoteServer.Port <= 0 {
		c.RemoteServer.Port = config.DefaultRemoteServerPort
	}
	if m.remoteSettings == nil {
		m.remoteSettings = &remoteSettingsState{}
	}

	// Remote Computers section (placed above Peer sharing).
	fields := []settingField{
		{
			section: "Remote computers",
			label:   "+ Add Peer computer…",
			value:   "grove-pair://",
			action:  func() tea.Cmd { m.openAddPeerHostDialog(d, s); return nil },
		},
		{
			label:  "+ Add Linux SSH host…",
			value:  "ssh",
			action: func() tea.Cmd { m.openAddSSHHostDialog(d, s); return nil },
		},
	}

	for i := range c.Hosts {
		idx := i
		hc := c.Hosts[idx]
		tag := "Peer"
		if strings.ToLower(hc.Kind) == config.HostKindSSH {
			tag = "SSH"
		}
		stateStr := "disabled"
		if hc.Enabled {
			stateStr = "enabled"
			if snap, ok := m.hostSnapshot(hc.ID); ok {
				stateStr = string(snap.Status)
			}
		}
		fields = append(fields, settingField{
			label:  fmt.Sprintf("[%s] %s", tag, defaultText(hc.Name, hc.ID)),
			value:  stateStr,
			action: func() tea.Cmd { m.openRemoteHostActions(d, s, idx); return nil },
		})
	}

	// Share This Computer (Peer mTLS) — collapsed to a single toggle when Off.
	fields = append(fields, settingField{
		section: "Share this computer (Peer mTLS)",
		label:   "Allow remote connections",
		value:   strconv.FormatBool(c.RemoteServer.Enabled),
		choices: []string{"false", "true"},
		set: func(v string) error {
			c.RemoteServer.Enabled = v == "true"
			return nil
		},
	})
	if !c.RemoteServer.Enabled {
		return fields
	}

	peerStatus := m.currentPeerStatus()
	bindErrByIP := make(map[string]string)
	for _, bs := range peerStatus.BindStatuses {
		if !bs.Active && bs.Error != "" {
			if host, _, err := net.SplitHostPort(bs.Address); err == nil {
				bindErrByIP[host] = bs.Error
			} else {
				bindErrByIP[bs.Address] = bs.Error
			}
		}
	}

	fields = append(fields, settingField{
		label: "Listen port",
		value: strconv.Itoa(c.RemoteServer.Port),
		set: func(v string) error {
			p, err := strconv.Atoi(v)
			if err != nil || p < 1 || p > 65535 {
				return errors.New("Port must be between 1 and 65535")
			}
			c.RemoteServer.Port = p
			return nil
		},
	}, settingField{
		label:   "Relay SSH hosts to paired devices",
		value:   strconv.FormatBool(c.RemoteServer.RelaySSHHosts),
		choices: []string{"false", "true"},
		set: func(v string) error {
			c.RemoteServer.RelaySSHHosts = v == "true"
			return nil
		},
	})

	nicHint := fmt.Sprintf("%d found", len(m.remoteSettings.ifaces))
	if m.remoteSettings.loading {
		nicHint = "Scanning…"
	}
	fields = append(fields, settingField{
		label:  "Rescan network interfaces",
		value:  nicHint,
		action: func() tea.Cmd { return m.loadRemoteSettings() },
	})

	scannedIPs := make(map[string]bool, len(m.remoteSettings.ifaces))
	for _, iface := range m.remoteSettings.ifaces {
		iface := iface
		scannedIPs[iface.IP] = true
		selected := slices.ContainsFunc(c.RemoteServer.ListenAddrs, func(a string) bool {
			return remoteruntime.ListenAddrMatchesIP(a, iface.IP, c.RemoteServer.Port)
		})
		label := iface.IP + " (" + iface.Label + ")"
		if errMsg := bindErrByIP[iface.IP]; errMsg != "" {
			label += " ▲"
		}
		fields = append(fields, settingField{
			label:   label,
			value:   strconv.FormatBool(selected),
			choices: []string{"false", "true"},
			set: func(v string) error {
				want := v == "true"
				c.RemoteServer.ListenAddrs = slices.DeleteFunc(c.RemoteServer.ListenAddrs, func(a string) bool {
					return remoteruntime.ListenAddrMatchesIP(a, iface.IP, c.RemoteServer.Port)
				})
				if want {
					c.RemoteServer.ListenAddrs = append(c.RemoteServer.ListenAddrs, iface.IP)
				}
				return nil
			},
		})
	}

	// Manual listen addresses not represented by a scanned interface.
	for _, addr := range slices.Clone(c.RemoteServer.ListenAddrs) {
		addr := addr
		hostOnly := addr
		if h, _, err := net.SplitHostPort(addr); err == nil {
			hostOnly = h
		}
		if scannedIPs[hostOnly] {
			continue
		}
		fields = append(fields, settingField{
			label:   addr + " (Manual)",
			value:   "true",
			choices: []string{"false", "true"},
			set: func(v string) error {
				if v == "false" {
					c.RemoteServer.ListenAddrs = slices.DeleteFunc(c.RemoteServer.ListenAddrs, func(a string) bool {
						return a == addr
					})
				}
				return nil
			},
		})
	}

	fields = append(fields, settingField{
		label: "Add manual bind address…",
		value: "",
		action: func() tea.Cmd {
			s.edit = &settingEdit{
				label: "Manual bind address (IP or IP:port)",
				apply: func(raw string) error {
					if raw == "" {
						return errors.New("Enter an IP or IP:port")
					}
					_, isWildcard, err := netscan.ParseBindAddress(raw, c.RemoteServer.Port)
					if err != nil {
						return err
					}
					if !slices.Contains(c.RemoteServer.ListenAddrs, raw) {
						c.RemoteServer.ListenAddrs = append(c.RemoteServer.ListenAddrs, raw)
					}
					if isWildcard {
						m.remoteSettings.statusMsg = "Warning: 0.0.0.0 / :: exposes the TLS port on all interfaces"
						m.remoteSettings.statusErr = true
					}
					return nil
				},
			}
			return nil
		},
	})

	// Pairing invite actions.
	inviteVal := "120s window"
	if peerStatus.Pairing.Active {
		rem := max(0, int(time.Until(peerStatus.Pairing.ExpiresAt).Seconds()))
		inviteVal = fmt.Sprintf("active %02d:%02d", rem/60, rem%60)
	}
	fields = append(fields, settingField{
		label:  "Generate pairing invite",
		value:  inviteVal,
		action: func() tea.Cmd { return m.generatePairingInviteCmd(s) },
	})
	if peerStatus.Pairing.Active {
		fields = append(fields,
			settingField{
				label:  "Copy active pairing invite",
				value:  "OSC52",
				action: func() tea.Cmd { return m.copyText(peerStatus.Pairing.InviteURI, "pairing invite") },
			},
			settingField{
				label: "Cancel pairing window",
				value: "",
				action: func() tea.Cmd {
					if m.remoteMgr != nil {
						m.peerStatus = m.remoteMgr.CancelPairingInvite()
					}
					m.remoteSettings.statusMsg = "Pairing window cancelled"
					m.remoteSettings.statusErr = false
					return nil
				},
			},
		)
	}

	// Paired devices list with instant revoke.
	activeFPs := make(map[string]bool, len(peerStatus.ActiveClients))
	for _, ac := range peerStatus.ActiveClients {
		activeFPs[ac.Fingerprint] = true
	}
	for _, tc := range peerStatus.TrustedClients {
		tc := tc
		val := peer.ShortFingerprint(tc.Fingerprint)
		if activeFPs[tc.Fingerprint] {
			val = "● " + val
		}
		fields = append(fields, settingField{
			label: "Revoke device: " + defaultText(tc.Name, "client"),
			value: val,
			action: func() tea.Cmd {
				mgr := m.remoteMgr
				fp, name := tc.Fingerprint, defaultText(tc.Name, tc.Fingerprint)
				return func() tea.Msg {
					if mgr == nil {
						return peerActionMsg{err: errors.New("peer server not initialized")}
					}
					st, err := mgr.RevokePairedClient(fp)
					if err != nil {
						return peerActionMsg{err: err, peerStatus: &st}
					}
					return peerActionMsg{
						notice:     "Revoked " + name,
						status:     "Revoked device " + name,
						peerStatus: &st,
					}
				}
			},
		})
	}

	return fields
}

func (m *app) generatePairingInviteCmd(s *settingsState) tea.Cmd {
	mgr := m.remoteMgr
	ps := m.currentPeerStatus()
	if mgr == nil || !ps.Running {
		return func() tea.Msg {
			return peerActionMsg{err: errors.New("enable remote access and press Ctrl+S to start listening before generating an invite")}
		}
	}
	addr := ""
	if len(ps.BindStatuses) == 0 && len(s.next.RemoteServer.ListenAddrs) > 0 {
		addr = s.next.RemoteServer.ListenAddrs[0]
	}
	return func() tea.Msg {
		pw, err := mgr.GeneratePairingInvite(addr, peer.DefaultPairingTTL)
		if err != nil {
			return peerActionMsg{err: err}
		}
		st := mgr.PeerServerStatus()
		return peerActionMsg{
			notice:     "Pairing invite generated (120s)",
			status:     "Pairing invite active for 120s — copied to clipboard",
			inviteURI:  pw.InviteURI,
			expiresAt:  pw.ExpiresAt,
			peerStatus: &st,
		}
	}
}

func parseRemoteRoots(raw string) []string {
	normalized := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\n", ",")
	var out []string
	for part := range strings.SplitSeq(normalized, ",") {
		part = strings.Trim(part, " ")
		if part == "" || slices.Contains(out, part) {
			continue
		}
		out = append(out, part)
	}
	return out
}

func validateRemoteRoots(roots []string) error {
	for _, dir := range roots {
		for _, r := range dir {
			if r < 0x20 || r == 0x7f {
				return errors.New("Remote directories must not contain control characters")
			}
		}
	}
	return nil
}

func collectRemoteRoots(list []string, draft string) ([]string, error) {
	var out []string
	for _, r := range list {
		r = strings.Trim(r, " ")
		if r == "" || slices.Contains(out, r) {
			continue
		}
		out = append(out, r)
	}
	for _, r := range parseRemoteRoots(draft) {
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	if err := validateRemoteRoots(out); err != nil {
		return nil, err
	}
	return out, nil
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func (m *app) remoteHostKey(d *dialog, key tea.KeyMsg) tea.Cmd {
	k := key.String()
	if (k == "enter" || k == "ctrl+s") && d.submit != nil {
		return d.submit(d)
	}
	slots := len(d.fields)
	if len(d.remoteRoots) > 0 {
		slots++
	}
	switch k {
	case "tab":
		d.field = (d.field + 1) % max(1, slots)
		return nil
	case "shift+tab":
		d.field = (d.field + max(1, slots) - 1) % max(1, slots)
		return nil
	}
	if d.field == len(d.fields) && len(d.remoteRoots) > 0 {
		if idx, ok := listMove(k, d.rootCursor, len(d.remoteRoots), 6); ok {
			d.rootCursor = idx
			return nil
		}
		switch k {
		case "d", "x", "backspace", "delete":
			d.remoteRoots = slices.Delete(d.remoteRoots, d.rootCursor, d.rootCursor+1)
			d.rootCursor = clamp(d.rootCursor, 0, max(0, len(d.remoteRoots)-1))
			if len(d.remoteRoots) == 0 {
				d.field = d.rootField
			}
			d.err = nil
		case "e":
			selected := d.remoteRoots[d.rootCursor]
			d.remoteRoots = slices.Delete(d.remoteRoots, d.rootCursor, d.rootCursor+1)
			d.rootCursor = clamp(d.rootCursor, 0, max(0, len(d.remoteRoots)-1))
			if cur := strings.Trim(d.fields[d.rootField].value, " "); cur != "" {
				d.fields[d.rootField].value = cur + ", " + selected
			} else {
				d.fields[d.rootField].value = selected
			}
			d.field = d.rootField
			d.err = nil
		}
		return nil
	}
	if d.field == d.rootField && k == "ctrl+a" {
		raw := d.fields[d.rootField].value
		next, err := collectRemoteRoots(d.remoteRoots, raw)
		if err != nil {
			d.err = err
			return nil
		}
		d.remoteRoots = next
		d.fields[d.rootField].value = ""
		d.rootCursor = max(0, len(d.remoteRoots)-1)
		d.err = nil
		return nil
	}
	if d.field >= 0 && d.field < len(d.fields) {
		if d.field == d.rootField && key.Type == tea.KeyRunes && strings.ContainsAny(string(key.Runes), "\r\n") {
			normalized := strings.ReplaceAll(strings.ReplaceAll(string(key.Runes), "\r\n", "\n"), "\n", ", ")
			d.fields[d.field].value = editInput(d.fields[d.field].value, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(normalized)})
		} else {
			d.fields[d.field].value = editInput(d.fields[d.field].value, key)
		}
		d.err = nil
	}
	return nil
}

func (m *app) remoteHostContent(d *dialog, w int) (string, string, []string, int, string) {
	s := m.styles
	var lines []string
	active := 0
	if d.description != "" {
		lines = append(lines, wrapText(terminalText(d.description), w)...)
	}
	inputBg := lipgloss.NewStyle().Foreground(tuiTextPrimary).Background(tuiBgInput)
	cursorSt := lipgloss.NewStyle().Foreground(tuiAccent).Background(tuiBgInput).Bold(true)
	for i, f := range d.fields {
		labelW := min(20, max(12, w/3))
		inputW := max(1, w-labelW-1)
		value := terminalText(f.value)
		var display string
		if d.field == i {
			active = len(lines)
			if excess := lipgloss.Width(value) - inputW + 1; excess > 0 {
				value = ansi.TruncateLeft(value, excess, "")
			}
			pad := max(0, inputW-lipgloss.Width(value)-1)
			display = inputBg.Render(value) + cursorSt.Render("█") + inputBg.Render(strings.Repeat(" ", pad))
		} else {
			display = inputBg.Render(fit(value, inputW))
		}
		lines = append(lines, fit(s.Muted.Render(f.label), labelW)+" "+display)
		if i == d.rootField {
			if len(d.remoteRoots) == 0 {
				lines = append(lines, s.Muted.Render("  Dirs: (empty = all shared / default roots; comma/newline or ^A)"))
			} else {
				lines = append(lines, s.GroupHeader.Render(fmt.Sprintf("  Remote Directories (%d)", len(d.remoteRoots))))
				listFocused := d.field == len(d.fields)
				for ri, dir := range d.remoteRoots {
					selected := listFocused && ri == d.rootCursor
					if selected {
						active = len(lines)
					}
					rs, mark := rowStyle(s, selected, listFocused)
					lines = append(lines, fitStyled(mark+rs.RepoRow.Render(terminalText(dir)), w, rs.RowSpace))
				}
			}
		}
	}
	hint := "Tab next field · Enter save · Esc cancel"
	if d.field == d.rootField {
		hint = "^A add dir · Tab next · Enter save · Esc cancel"
	} else if d.field == len(d.fields) && len(d.remoteRoots) > 0 {
		hint = "j/k select · e edit · d remove · Tab fields · Enter save"
	}
	return d.title, d.context, lines, active, hint
}

func (m *app) openAddPeerHostDialog(parent *dialog, s *settingsState) {
	child := &dialog{
		kind:        "remote-host",
		title:       "Add Peer Computer",
		description: "Paste the grove-pair:// invite string. Remote dirs are optional (empty = all shared roots).",
		parent:      parent,
		rootField:   2,
		fields: []inputField{
			{label: "Pairing Invite"},
			{label: "Display Name (opt.)"},
			{label: "Add Remote Dir"},
		},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if !c.require(0) {
			return nil
		}
		inviteURI := c.value(0)
		if _, err := remoteruntime.ParseInvite(inviteURI); err != nil {
			c.err = err
			return nil
		}
		roots, err := collectRemoteRoots(c.remoteRoots, c.fields[c.rootField].value)
		if err != nil {
			c.err = err
			return nil
		}
		displayName := c.value(1)
		if hasControlChars(displayName) {
			c.err = errors.New("Display name must not contain control characters")
			return nil
		}
		existing := slices.Clone(s.next.Hosts)
		ctx, mgr := m.ctx, m.remoteMgr
		return func() tea.Msg {
			if mgr == nil {
				return peerActionMsg{origin: c, err: errors.New("remote runtime not initialized")}
			}
			hc, err := mgr.PairPeer(ctx, inviteURI, displayName, existing)
			if err != nil {
				return peerActionMsg{origin: c, err: err}
			}
			hc.Roots = slices.Clone(roots)
			return peerActionMsg{
				origin:     c,
				notice:     "Paired with " + defaultText(hc.Name, hc.ID),
				pairedHost: &hc,
			}
		}
	}
	m.dialog = child
}

func (m *app) openEditPeerHostDialog(parent *dialog, s *settingsState, idx int) {
	if idx < 0 || idx >= len(s.next.Hosts) {
		return
	}
	hc := s.next.Hosts[idx]
	child := &dialog{
		kind:        "remote-host",
		title:       "Edit Peer Computer",
		context:     defaultText(hc.Address, hc.ID),
		description: "Limit to directories inside this computer's shared roots (empty = all shared roots).",
		parent:      parent,
		rootField:   1,
		remoteRoots: slices.Clone(hc.Roots),
		fields: []inputField{
			{label: "Display Name", value: hc.Name},
			{label: "Add Remote Dir"},
		},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if idx >= len(s.next.Hosts) {
			m.dialog = parent
			return nil
		}
		name := defaultText(c.value(0), s.next.Hosts[idx].ID)
		if hasControlChars(name) {
			c.err = errors.New("Display name must not contain control characters")
			return nil
		}
		roots, err := collectRemoteRoots(c.remoteRoots, c.fields[c.rootField].value)
		if err != nil {
			c.err = err
			return nil
		}
		s.next.Hosts[idx].Name = name
		s.next.Hosts[idx].Roots = slices.Clone(roots)
		if m.remoteSettings != nil {
			m.remoteSettings.statusMsg = "Updated " + name + " — press Ctrl+S to save & reconnect"
			m.remoteSettings.statusErr = false
		}
		m.dialog = parent
		return nil
	}
	m.dialog = child
}

func (m *app) openAddSSHHostDialog(parent *dialog, s *settingsState) {
	child := &dialog{
		kind:        "remote-host",
		title:       "Add Linux SSH Host",
		description: "Connect to a Linux server over OpenSSH. Binary upload & service start require confirmation.",
		parent:      parent,
		rootField:   2,
		fields: []inputField{
			{label: "Display Name"},
			{label: "SSH Target"},
			{label: "Add Remote Dir"},
			{label: "Remote Bin (opt.)"},
		},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if !c.require(1) {
			return nil
		}
		roots, err := collectRemoteRoots(c.remoteRoots, c.fields[c.rootField].value)
		if err != nil {
			c.err = err
			return nil
		}
		target := c.value(1)
		name := defaultText(c.value(0), target)
		hc := config.HostConfig{
			ID:        remoteruntime.GenerateHostID(name, s.next.Hosts),
			Name:      name,
			Kind:      config.HostKindSSH,
			Enabled:   true,
			SSHTarget: target,
			Roots:     roots,
			RemoteBin: c.value(3),
		}
		if err := remoteruntime.ValidateSSHHostConfig(hc); err != nil {
			c.err = err
			return nil
		}
		s.next.Hosts = append(s.next.Hosts, hc)
		if parent != nil && parent.kind == "onboarding" {
			s.index = len(s.next.Roots) + len(s.next.Hosts) - 1
		}
		if m.remoteSettings != nil {
			m.remoteSettings.statusMsg = "Added SSH host " + name + " — press Ctrl+S to save & connect"
			m.remoteSettings.statusErr = false
		}
		m.dialog = parent
		return nil
	}
	m.dialog = child
}

func (m *app) openEditSSHHostDialog(parent *dialog, s *settingsState, idx int) {
	if idx < 0 || idx >= len(s.next.Hosts) {
		return
	}
	hc := s.next.Hosts[idx]
	child := &dialog{
		kind:        "remote-host",
		title:       "Edit Linux SSH Host",
		context:     hc.ID,
		description: "Edit SSH target and remote scan directories (empty = reuse server roots).",
		parent:      parent,
		rootField:   2,
		remoteRoots: slices.Clone(hc.Roots),
		fields: []inputField{
			{label: "Display Name", value: hc.Name},
			{label: "SSH Target", value: hc.SSHTarget},
			{label: "Add Remote Dir"},
			{label: "Remote Bin (opt.)", value: hc.RemoteBin},
		},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if idx >= len(s.next.Hosts) {
			m.dialog = parent
			return nil
		}
		if !c.require(1) {
			return nil
		}
		roots, err := collectRemoteRoots(c.remoteRoots, c.fields[c.rootField].value)
		if err != nil {
			c.err = err
			return nil
		}
		target := c.value(1)
		name := defaultText(c.value(0), target)
		updated := s.next.Hosts[idx]
		updated.Name = name
		updated.SSHTarget = target
		updated.Roots = slices.Clone(roots)
		updated.RemoteBin = c.value(3)
		if err := remoteruntime.ValidateSSHHostConfig(updated); err != nil {
			c.err = err
			return nil
		}
		s.next.Hosts[idx] = updated
		if m.remoteSettings != nil {
			m.remoteSettings.statusMsg = "Updated SSH host " + name + " — press Ctrl+S to save & reconnect"
			m.remoteSettings.statusErr = false
		}
		m.dialog = parent
		return nil
	}
	m.dialog = child
}

func (m *app) openRemoteHostActions(parent *dialog, s *settingsState, idx int) {
	if idx < 0 || idx >= len(s.next.Hosts) {
		return
	}
	hc := s.next.Hosts[idx]
	isSSH := strings.EqualFold(strings.TrimSpace(hc.Kind), config.HostKindSSH)
	toggleLabel := "Disable host"
	if !hc.Enabled {
		toggleLabel = "Enable host"
	}
	liveEnabledFor := func(id string) bool {
		live, ok := m.hostConfigByID(id)
		return ok && live.Enabled
	}
	activeEnabled := hc.Enabled && liveEnabledFor(hc.ID)
	options := []string{"Edit host…", toggleLabel}
	if activeEnabled {
		options = append(options, "Reconnect now", "Disconnect", "Fetch all repos")
		if isSSH {
			options = append(options, "Test SSH connection", "Upgrade remote binary")
		}
	}
	options = append(options, "Remove host")

	m.dialog = &dialog{
		kind:   "settings-app",
		title:  defaultText(hc.Name, hc.ID),
		parent: parent,
		paths:  options,
		submit: func(picker *dialog) tea.Cmd {
			m.dialog = parent
			if idx >= len(s.next.Hosts) || picker.index < 0 || picker.index >= len(options) {
				return nil
			}
			cur := s.next.Hosts[idx]
			switch options[picker.index] {
			case "Edit host…":
				if isSSH {
					m.openEditSSHHostDialog(parent, s, idx)
				} else {
					m.openEditPeerHostDialog(parent, s, idx)
				}
				return nil
			case toggleLabel:
				s.next.Hosts[idx].Enabled = !s.next.Hosts[idx].Enabled
			case "Reconnect now":
				if !cur.Enabled || !liveEnabledFor(cur.ID) {
					m.setNotice(defaultText(cur.Name, cur.ID)+" is disabled — enable it and press Ctrl+S to save", nil)
					return nil
				}
				return m.reconnectHost(cur.ID)
			case "Disconnect":
				if !cur.Enabled || !liveEnabledFor(cur.ID) {
					m.setNotice(defaultText(cur.Name, cur.ID)+" is disabled — enable it and press Ctrl+S to save", nil)
					return nil
				}
				return m.disconnectHost(cur.ID)
			case "Fetch all repos":
				if !cur.Enabled || !liveEnabledFor(cur.ID) {
					m.setNotice(defaultText(cur.Name, cur.ID)+" is disabled — enable it and press Ctrl+S to save", nil)
					return nil
				}
				return m.fetchHost(cur.ID)
			case "Test SSH connection":
				if !cur.Enabled || !liveEnabledFor(cur.ID) {
					m.setNotice(defaultText(cur.Name, cur.ID)+" is disabled — enable it and press Ctrl+S to save", nil)
					return nil
				}
				return m.probeSSHHost(cur)
			case "Upgrade remote binary":
				if !cur.Enabled || !liveEnabledFor(cur.ID) {
					m.setNotice(defaultText(cur.Name, cur.ID)+" is disabled — enable it and press Ctrl+S to save", nil)
					return nil
				}
				return m.upgradeHost(cur.ID)
			case "Remove host":
				removed := cur.Name
				s.next.Hosts = slices.Delete(s.next.Hosts, idx, idx+1)
				s.index = max(0, s.index-1)
				if m.remoteSettings != nil {
					m.remoteSettings.statusMsg = "Removed " + removed + " — press Ctrl+S to save"
					m.remoteSettings.statusErr = false
				}
			}
			return nil
		},
	}
}

func (m *app) remoteSettingsSummaryLines(s *settingsState, w int) []string {
	st := m.styles
	lines := []string{"", st.GroupHeader.Render("REMOTE STATUS")}
	ps := m.currentPeerStatus()
	if ps.Running {
		desc := fmt.Sprintf("Listening (%d addr · %d connected) · %s",
			len(ps.BindStatuses), len(ps.ActiveClients), peer.ShortFingerprint(ps.ServerFP))
		lines = append(lines, st.HealthOK.Render(clip("● "+desc, w)))
	} else if ps.ServerFP != "" {
		lines = append(lines, st.Muted.Render(clip("○ Peer server off · "+peer.ShortFingerprint(ps.ServerFP), w)))
	} else {
		lines = append(lines, st.Muted.Render("○ Peer server off"))
	}
	if ps.Pairing.Active {
		for _, line := range wrapText(terminalText(ps.Pairing.InviteURI), w) {
			lines = append(lines, st.Brand.Render(line))
		}
	}
	for _, raw := range s.next.RemoteServer.ListenAddrs {
		if _, wc, err := netscan.ParseBindAddress(raw, max(1, s.next.RemoteServer.Port)); err == nil && wc {
			lines = append(lines, st.HealthWarn.Render(clip("▲ Wildcard bind ("+raw+") exposes TLS on all interfaces.", w)))
			break
		}
	}
	if m.remoteSettings != nil {
		if m.remoteSettings.scanErr != nil {
			lines = append(lines, st.HealthErr.Render(clip("✕ Interface scan: "+m.remoteSettings.scanErr.Error(), w)))
		}
		if m.remoteSettings.statusMsg != "" {
			style := st.HealthOK
			prefix := "✓ "
			if m.remoteSettings.statusErr {
				style = st.HealthWarn
				prefix = "▲ "
			}
			lines = append(lines, style.Render(clip(prefix+terminalText(m.remoteSettings.statusMsg), w)))
		}
	}
	return lines
}

// ── SSH Interactive Consent & Upgrade Prompter + Dialogs ──────────────────────

type sshConsentKind string

const (
	sshConsentUpload  sshConsentKind = "ssh-upload"
	sshConsentStart   sshConsentKind = "ssh-start"
	sshConsentUpgrade sshConsentKind = "ssh-upgrade"
)

type sshConsentPromptMsg struct {
	ctx     context.Context
	kind    sshConsentKind
	upload  remotessh.UploadConsentRequest
	start   remotessh.StartConsentRequest
	upgrade remotessh.UpgradeConsentRequest

	uploadReply  chan bool
	startReply   chan remotessh.StartConsentDecision
	upgradeReply chan remotessh.UpgradeDecision
}

type sshConsentState struct {
	kind         sshConsentKind
	upload       remotessh.UploadConsentRequest
	start        remotessh.StartConsentRequest
	upgrade      remotessh.UpgradeConsentRequest
	uploadReply  chan bool
	startReply   chan remotessh.StartConsentDecision
	upgradeReply chan remotessh.UpgradeDecision
}

type tuiSSHConsentPrompter struct {
	appCtx context.Context
	done   chan struct{}
	send   func(tea.Msg)
	ready  func() bool
}

func (p *tuiSSHConsentPrompter) canPrompt() bool {
	return p != nil && p.send != nil && (p.ready == nil || p.ready())
}

func awaitConsent[T any](ctx context.Context, p *tuiSSHConsentPrompter, zero T, msg sshConsentPromptMsg, reply <-chan T) (T, error) {
	if !p.canPrompt() {
		return zero, remotessh.ErrConsentRequired
	}
	p.send(msg)
	select {
	case v := <-reply:
		return v, nil
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-p.appCtx.Done():
		return zero, p.appCtx.Err()
	case <-p.done:
		return zero, remotessh.ErrConsentDeclined
	}
}

func (p *tuiSSHConsentPrompter) ConfirmUpload(ctx context.Context, req remotessh.UploadConsentRequest) (bool, error) {
	reply := make(chan bool, 1)
	return awaitConsent(ctx, p, false, sshConsentPromptMsg{ctx: ctx, kind: sshConsentUpload, upload: req, uploadReply: reply}, reply)
}

func (p *tuiSSHConsentPrompter) ConfirmStart(ctx context.Context, req remotessh.StartConsentRequest) (remotessh.StartConsentDecision, error) {
	reply := make(chan remotessh.StartConsentDecision, 1)
	return awaitConsent(ctx, p, remotessh.StartConsentDecision{}, sshConsentPromptMsg{ctx: ctx, kind: sshConsentStart, start: req, startReply: reply}, reply)
}

func (p *tuiSSHConsentPrompter) ConfirmUpgrade(ctx context.Context, req remotessh.UpgradeConsentRequest) (remotessh.UpgradeDecision, error) {
	reply := make(chan remotessh.UpgradeDecision, 1)
	return awaitConsent(ctx, p, remotessh.UpgradeDecisionCancel, sshConsentPromptMsg{ctx: ctx, kind: sshConsentUpgrade, upgrade: req, upgradeReply: reply}, reply)
}

func (m *app) openSSHConsent(msg sshConsentPromptMsg) {
	if msg.ctx != nil && msg.ctx.Err() != nil {
		cancelSSHConsentMsg(msg)
		return
	}
	if m.dialog != nil && isSSHConsentDialog(m.dialog) {
		m.sshConsentQueue = append(m.sshConsentQueue, msg)
		return
	}
	m.dialog = m.newSSHConsentDialog(msg, m.dialog)
}

func isSSHConsentDialog(d *dialog) bool {
	return d != nil && (d.kind == string(sshConsentUpload) || d.kind == string(sshConsentStart) || d.kind == string(sshConsentUpgrade))
}

func (m *app) newSSHConsentDialog(msg sshConsentPromptMsg, parent *dialog) *dialog {
	d := &dialog{
		kind:    string(msg.kind),
		parent:  parent,
		warning: true,
		sshConsent: &sshConsentState{
			kind:         msg.kind,
			upload:       msg.upload,
			start:        msg.start,
			upgrade:      msg.upgrade,
			uploadReply:  msg.uploadReply,
			startReply:   msg.startReply,
			upgradeReply: msg.upgradeReply,
		},
	}
	if msg.kind == sshConsentStart {
		d.toggles = []dialogToggle{{label: "Remember for this host", key: " ", checked: false}}
	}
	return d
}

func sendConsentReply[T any](ch *chan T, v T) {
	if ch == nil || *ch == nil {
		return
	}
	select {
	case *ch <- v:
	default:
	}
	*ch = nil
}

func cancelSSHConsentMsg(msg sshConsentPromptMsg) {
	sendConsentReply(&msg.uploadReply, false)
	sendConsentReply(&msg.startReply, remotessh.StartConsentDecision{Allowed: false})
	sendConsentReply(&msg.upgradeReply, remotessh.UpgradeDecisionCancel)
}

func (m *app) popNextSSHConsent(parent *dialog) {
	for len(m.sshConsentQueue) > 0 {
		next := m.sshConsentQueue[0]
		m.sshConsentQueue = m.sshConsentQueue[1:]
		if next.ctx != nil && next.ctx.Err() != nil {
			cancelSSHConsentMsg(next)
			continue
		}
		m.dialog = m.newSSHConsentDialog(next, parent)
		return
	}
	m.dialog = parent
}

func (m *app) closeSSHConsent() {
	m.sshConsentOnce.Do(func() {
		if m.sshConsentDone != nil {
			close(m.sshConsentDone)
		}
	})
	for d := m.dialog; d != nil; d = d.parent {
		if c := d.sshConsent; c != nil {
			sendConsentReply(&c.uploadReply, false)
			sendConsentReply(&c.startReply, remotessh.StartConsentDecision{Allowed: false})
			sendConsentReply(&c.upgradeReply, remotessh.UpgradeDecisionCancel)
		}
	}
	for _, queued := range m.sshConsentQueue {
		cancelSSHConsentMsg(queued)
	}
	m.sshConsentQueue = nil
}

func (m *app) sshConsentKey(d *dialog, key tea.KeyMsg) tea.Cmd {
	c := d.sshConsent
	if c == nil {
		m.dialog = d.parent
		return nil
	}
	k := key.String()
	switch c.kind {
	case sshConsentUpload:
		switch k {
		case "enter", "u", "U":
			sendConsentReply(&c.uploadReply, true)
			m.popNextSSHConsent(d.parent)
		case "y":
			if c.upload.ManualCommand != "" {
				return m.copyText(c.upload.ManualCommand, "manual install command")
			}
		case "esc", "c", "C":
			sendConsentReply(&c.uploadReply, false)
			manual := c.upload.ManualCommand
			m.popNextSSHConsent(d.parent)
			if manual != "" {
				m.setNotice("Upload cancelled · manual: "+manual, nil)
			}
		}
	case sshConsentStart:
		switch k {
		case " ", "r", "R":
			if len(d.toggles) > 0 {
				d.toggles[0].checked = !d.toggles[0].checked
			}
		case "enter":
			sendConsentReply(&c.startReply, remotessh.StartConsentDecision{Allowed: true, Remember: d.checked(0)})
			m.popNextSSHConsent(d.parent)
		case "esc":
			sendConsentReply(&c.startReply, remotessh.StartConsentDecision{Allowed: false})
			m.popNextSSHConsent(d.parent)
		}
	case sshConsentUpgrade:
		choices := sshUpgradeDecisions(c.upgrade)
		if idx, ok := listMove(k, d.index, len(choices), 4); ok {
			d.index = idx
			return nil
		}
		var dec remotessh.UpgradeDecision
		switch k {
		case "u", "U":
			if !c.upgrade.BypassSystemdDaemon {
				dec = remotessh.UpgradeDecisionUpgradeRestart
			}
		case "b", "B":
			if c.upgrade.BypassSystemdDaemon {
				dec = remotessh.UpgradeDecisionBypassSystemd
			}
		case "c", "C":
			dec = remotessh.UpgradeDecisionContinueOld
		case "enter":
			if d.index >= 0 && d.index < len(choices) {
				dec = choices[d.index]
			}
		case "esc":
			dec = remotessh.UpgradeDecisionCancel
		}
		if dec != "" {
			sendConsentReply(&c.upgradeReply, dec)
			m.popNextSSHConsent(d.parent)
		}
	}
	return nil
}

func sshUpgradeDecisions(req remotessh.UpgradeConsentRequest) []remotessh.UpgradeDecision {
	if req.BypassSystemdDaemon {
		return []remotessh.UpgradeDecision{
			remotessh.UpgradeDecisionBypassSystemd,
			remotessh.UpgradeDecisionContinueOld,
		}
	}
	return []remotessh.UpgradeDecision{
		remotessh.UpgradeDecisionUpgradeRestart,
		remotessh.UpgradeDecisionContinueOld,
	}
}

func (m *app) sshConsentContent(d *dialog, w int) (string, string, []string, int, string) {
	s := m.styles
	c := d.sshConsent
	if c == nil {
		return "SSH Confirmation", "", nil, 0, "Esc cancel"
	}
	switch c.kind {
	case sshConsentUpload:
		req := c.upload
		hostLabel := defaultText(req.HostName, req.SSHTarget)
		verLine := "v" + strings.TrimPrefix(req.NewVersion, "v")
		if req.OldVersion != "" {
			verLine = "v" + strings.TrimPrefix(req.OldVersion, "v") + " → " + verLine
		}
		lines := []string{
			s.RepoName.Render(terminalText(req.SSHTarget)) + "  " + s.Muted.Render("linux/"+defaultText(req.Arch, "amd64")+" · "+verLine),
			"",
			s.Muted.Render("Source  ") + clip(terminalText(req.Source), max(1, w-8)),
			s.Muted.Render("Dest    ") + clip(terminalText(req.Destination), max(1, w-8)),
			s.HealthOK.Render("✓ SHA-256 checksum verified over HTTPS before writing"),
		}
		if req.ManualCommand != "" {
			lines = append(lines, "", s.Muted.Render("Manual install ([y] copy):"))
			for _, ln := range wrapText(terminalText(req.ManualCommand), w) {
				lines = append(lines, s.Muted.Render(ln))
			}
		}
		return "SSH Binary Upload", hostLabel, lines, 0, "Enter/U upload · y copy manual · Esc cancel"

	case sshConsentStart:
		req := c.start
		hostLabel := defaultText(req.HostName, req.SSHTarget)
		lines := []string{
			s.RepoName.Render(terminalText(req.SSHTarget)) + "  " + s.Muted.Render("v"+strings.TrimPrefix(req.Version, "v")),
			"",
			s.Muted.Render("Command "),
		}
		for _, ln := range wrapText(terminalText(req.Command), w) {
			lines = append(lines, "  "+ln)
		}
		if req.UseDaemonBridge && req.SocketPath != "" {
			lines = append(lines, s.Muted.Render("Socket  ")+clip(terminalText(req.SocketPath), max(1, w-8)))
		}
		if req.Lifecycle != "" {
			lines = append(lines, "")
			for _, ln := range wrapText(terminalText(req.Lifecycle), w) {
				lines = append(lines, s.Muted.Render(ln))
			}
		}
		lines = append(lines, "", checkLabel(s, d.checked(0), "Remember for this host"))
		return "Start Remote Grove Service", hostLabel, lines, len(lines) - 1, "Enter allow · Space remember · Esc cancel"

	case sshConsentUpgrade:
		req := c.upgrade
		hostLabel := defaultText(req.HostName, req.SSHTarget)
		lines := []string{
			s.RepoName.Render(terminalText(req.SSHTarget)) + "  " + s.Muted.Render("linux/"+defaultText(req.Arch, "amd64")),
			s.HealthWarn.Render(fmt.Sprintf("Remote v%s  →  Local v%s", strings.TrimPrefix(req.OldVersion, "v"), strings.TrimPrefix(req.NewVersion, "v"))),
		}
		if req.DaemonRunning {
			managed := defaultText(req.DaemonManaged, "self")
			lines = append(lines, s.Muted.Render("Running daemon ("+managed+")"))
		}
		if req.BypassSystemdDaemon {
			lines = append(lines, s.HealthWarn.Render("▲ Managed by systemd — cannot restart automatically."))
		} else {
			lines = append(lines, s.Muted.Render("Dest: "+clip(terminalText(req.Destination), max(1, w-6))))
		}
		lines = append(lines, "")

		var labels []string
		var hint string
		if req.BypassSystemdDaemon {
			labels = []string{
				"[B] Bypass systemd with stdio (v" + strings.TrimPrefix(req.NewVersion, "v") + ")",
				"[C] Continue with old version (v" + strings.TrimPrefix(req.OldVersion, "v") + ")",
			}
			hint = "B bypass · C continue old · Enter select · Esc cancel"
		} else {
			labels = []string{
				"[U] Upload & Restart (v" + strings.TrimPrefix(req.NewVersion, "v") + ")",
				"[C] Continue with old version (v" + strings.TrimPrefix(req.OldVersion, "v") + ")",
			}
			hint = "U upgrade & restart · C continue old · Enter select · Esc cancel"
		}
		active := len(lines) + d.index
		lines = append(lines, stringChoices(labels, d.index, w, s)...)
		return "Older Remote Grove Detected", hostLabel, lines, active, hint
	}
	return "SSH Confirmation", "", nil, 0, "Esc cancel"
}

// ── Host row rendering helpers ────────────────────────────────────────────────

func shortVersionTag(ver string) string {
	v := strings.TrimSpace(strings.TrimPrefix(ver, "v"))
	if v == "" {
		return ""
	}
	parts := strings.Split(v, ".")
	if len(parts) >= 2 {
		return "v" + parts[0] + "." + parts[1] + "↑"
	}
	return "v" + v + "↑"
}

func (m *app) hostRepoCounts(hostID string) (total, dirty int) {
	meta := m.hostMeta(hostID)
	for _, repo := range m.visibleHostRepos(hostID) {
		if m.matchesFiltersForHost(meta, repo) {
			total++
			if isDirty(repo) {
				dirty++
			}
		}
	}
	return total, dirty
}

func hostStatusDot(rs Styles, status groveapp.HostStatus) string {
	switch status {
	case groveapp.HostOnline:
		return rs.HealthOK.Render("●")
	case groveapp.HostConnecting, groveapp.HostBootstrapping, groveapp.HostReconnecting:
		return rs.HealthWarn.Render("◌")
	case groveapp.HostError:
		return rs.HealthErr.Render("×")
	default:
		return rs.Muted.Render("○")
	}
}

func (m *app) hostKindTag(hostID string) string {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID {
		return string(groveapp.HostKindLocal)
	}
	if kind := strings.ToLower(strings.TrimSpace(string(m.hostMeta(hid).Kind))); kind != "" {
		return kind
	}
	if hc, ok := m.hostConfigByID(hid); ok {
		if kind := strings.ToLower(strings.TrimSpace(hc.Kind)); kind != "" {
			return kind
		}
	}
	return string(groveapp.HostKindPeer)
}

func (m *app) hostScopeBadge(maxWidth int) string {
	if !m.hasRemoteHosts() || maxWidth < 5 {
		return ""
	}
	if m.hostScope == "" {
		n := max(0, len(m.scopeHostIDs())-1)
		if n > 0 {
			badge := fmt.Sprintf("[@All · %dh]", n)
			if cellWidth(badge) <= maxWidth {
				return badge
			}
			compact := fmt.Sprintf("[@%dh]", n)
			if cellWidth(compact) <= maxWidth {
				return compact
			}
		}
		if cellWidth("[@All]") <= maxWidth {
			return "[@All]"
		}
		return ""
	}
	nameW := min(11, maxWidth-3)
	if nameW < 2 {
		return ""
	}
	return "[@" + clip(terminalText(m.hostDisplayName(m.hostScope)), nameW) + "]"
}

func renderRepoDirtyCount(rs Styles, total, dirty int, showZeroDirty bool) string {
	if dirty > 0 {
		return rs.Muted.Render(fmt.Sprintf("%d·", total)) + rs.UnstagedCount.Render(fmt.Sprintf("%d", dirty))
	}
	if showZeroDirty {
		return rs.Muted.Render(fmt.Sprintf("%d·0", total))
	}
	return rs.Muted.Render(fmt.Sprintf("%d", total))
}

func (m *app) openHostScopePicker() {
	ids := m.scopeHostIDs()
	if len(ids) <= 2 {
		return
	}
	idx := slices.Index(ids, m.hostScope)
	if idx < 0 {
		idx = 0
	}
	m.dialog = &dialog{kind: "host-scope", index: idx}
}

func (m *app) hostScopeKey(d *dialog, k string) tea.Cmd {
	ids := m.scopeHostIDs()
	if len(ids) <= 2 {
		return m.closeDialog(d)
	}
	d.index = clamp(d.index, 0, len(ids)-1)
	if index, ok := listMove(k, d.index, len(ids), 8); ok {
		d.index = index
		return nil
	}
	switch k {
	case "q":
		return m.closeDialog(d)
	case "0":
		m.dialog = nil
		m.setHostScope("")
	case "enter", " ":
		m.dialog = nil
		m.setHostScope(ids[d.index])
	}
	return nil
}

func (m *app) hostScopeContent(d *dialog, w int) (string, string, []string, int, string) {
	ids := m.scopeHostIDs()
	if len(ids) == 0 {
		return "Host Scope", "", []string{m.styles.Muted.Render("No remote hosts configured.")}, 0, "Esc/q close"
	}
	d.index = clamp(d.index, 0, len(ids)-1)

	type hostItem struct {
		id    string
		total int
		dirty int
	}
	hostCount := max(0, len(ids)-1)
	items := make([]hostItem, 0, len(ids))
	items = append(items, hostItem{})
	totalRepos, totalDirty := 0, 0
	for _, hid := range ids[1:] {
		t, dr := m.hostRepoCounts(hid)
		totalRepos += t
		totalDirty += dr
		items = append(items, hostItem{id: hid, total: t, dirty: dr})
	}
	items[0].total, items[0].dirty = totalRepos, totalDirty

	lines := choiceRows(items, d.index, w, m.styles, func(rs Styles, item hostItem) string {
		sp := rs.RowSpace.Render(" ")
		check := rs.RowSpace.Render(" ")
		if m.hostScope == item.id {
			check = rs.HealthOK.Render("✓")
		}
		if item.id == "" {
			left := check + sp + rs.Brand.Render("◆") + sp + rs.RepoName.Render("All Hosts") + sp + rs.Muted.Render(fmt.Sprintf("(%d hosts)", hostCount))
			right := renderRepoDirtyCount(rs, item.total, item.dirty, true)
			return alignStyled(left, right, w-2, rs.RowSpace)
		}
		status := groveapp.HostOffline
		if item.id == groveapp.LocalHostID {
			status = groveapp.HostOnline
		}
		if snap, ok := m.hostSnapshot(item.id); ok {
			status = snap.Status
		}
		dot := hostStatusDot(rs, status)
		name := rs.RepoName.Render(terminalText(m.hostDisplayName(item.id)))
		kind := rs.Muted.Render(fmt.Sprintf("%-5s", m.hostKindTag(item.id)))
		counts := renderRepoDirtyCount(rs, item.total, item.dirty, false)
		if pad := 5 - cellWidth(counts); pad > 0 {
			counts = rs.RowSpace.Render(spaces(pad)) + counts
		}
		return alignStyled(check+sp+dot+sp+name, kind+sp+counts, w-2, rs.RowSpace)
	})

	ctx := fmt.Sprintf("%d/%d · %dh", d.index+1, len(ids), hostCount)
	return "Host Scope", ctx, lines, d.index, "j/k move · Enter select · 0 all · Esc/q close"
}

func (m *app) renderHostRow(row repoRow, selected bool, width int) string {
	rs, marker := rowStyle(m.styles, selected, m.focus == paneWorkspaces)
	sp := rs.RowSpace.Render(" ")
	hid := row.effectiveHostID()
	snap, ok := m.hostSnapshot(hid)

	fold := GlyphFoldOpen
	if m.hostFolded[hid] {
		fold = GlyphFoldClosed
	}

	status := groveapp.HostOnline
	if ok {
		status = snap.Status
	}
	statusDot := hostStatusDot(rs, status)

	nameStyle := rs.RepoName
	if m.isRemoteHost(hid) {
		nameStyle = rs.HostRemoteAccent
	}
	name := nameStyle.Render(terminalText(m.hostDisplayName(hid)))
	var rightParts []string
	if ok && snap.VersionBehind {
		if tag := shortVersionTag(snap.Meta.Version); tag != "" {
			rightParts = append(rightParts, rs.HealthWarn.Render(tag))
		}
	}
	switch status {
	case groveapp.HostConnecting, groveapp.HostBootstrapping, groveapp.HostReconnecting:
		rightParts = append(rightParts, rs.HealthWarn.Render("⟳"))
	default:
		total, dirty := m.hostRepoCounts(hid)
		countStr := rs.Muted.Render(fmt.Sprintf("%d", total))
		if dirty > 0 {
			countStr += sp + rs.UnstagedCount.Render(fmt.Sprintf("●%d", dirty))
		}
		rightParts = append(rightParts, countStr)
	}

	left := marker + rs.FoldGlyph.Render(fold) + sp + statusDot + sp + name
	right := strings.Join(rightParts, sp)
	return alignStyled(left, right, width, rs.RowSpace)
}

func (m *app) renderHostStatusRow(row repoRow, selected bool, width int) string {
	rs, marker := rowStyle(m.styles, selected, m.focus == paneWorkspaces)
	hid := row.effectiveHostID()
	st := rs.Muted
	if snap, ok := m.hostSnapshot(hid); ok {
		switch snap.Status {
		case groveapp.HostError:
			st = rs.HealthErr
		case groveapp.HostConnecting, groveapp.HostBootstrapping, groveapp.HostReconnecting:
			st = rs.HealthWarn
		}
	}
	return fitStyled(marker+rs.RowSpace.Render(" ")+st.Render(terminalText(row.hostInfo)), width, rs.RowSpace)
}

func (m *app) topBarRemoteBadge() string {
	n := m.peerActiveClientCount()
	if n <= 0 {
		return ""
	}
	return m.styles.HealthOK.Render(fmt.Sprintf("● Remote · %d", n))
}

func (m *app) hostBadgeInline(hostID string) string {
	if !m.isRemoteHost(hostID) {
		return ""
	}
	return m.styles.HostRemoteBadge.Render("[" + terminalText(m.hostDisplayName(hostID)) + "]")
}
