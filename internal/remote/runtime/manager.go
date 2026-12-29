package runtime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/remote/client"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

type hostRuntime struct {
	ctx    context.Context
	cancel context.CancelFunc
}

// Manager coordinates the local host, all configured Peer and SSH remote hosts,
// and the optional embedded PeerHost server behind one concurrency-safe API.
type Manager struct {
	remoteOnly          bool
	clientKeys          peer.KeyStore
	paused              bool
	clientVersion       string
	authStoreDir        string
	peerPollInterval    time.Duration
	callbacks           Callbacks
	bootstrapperFactory func() *ssh.Bootstrapper
	localWatcher        *workspace.RepoWatcher

	ctx    context.Context
	cancel context.CancelFunc

	// Lock hierarchy: peerOpMu -> peerStoreMu -> mu -> hosts.mu.
	// Callbacks are never invoked while holding any lock.
	peerOpMu    sync.Mutex
	peerStoreMu sync.Mutex
	peerStore   *peer.Store
	peerClient  *peer.Client

	mu                 sync.RWMutex
	cfg                config.Config
	localServices      *app.Services
	localBus           *eventbus.Bus
	hosts              *app.HostManager
	hostRuntimes       map[string]*hostRuntime
	remoteSessions     map[string]*client.Session
	hostBuses          map[string]*eventbus.Bus
	hostRetrySec       map[string]int
	relayTargets       map[string]relayTargetState
	relayOrder         map[string][]string
	relayParentSeq     map[string]relayParentSeqState
	relayPending       map[string]pendingRelayUpdate
	relayWorkCh        chan struct{}
	relayDialSem       chan struct{}
	hostsNotifyCh      chan struct{}
	hostsNotifyStarted bool
	peerHost           *server.PeerHost
	peerPollCancel     context.CancelFunc
	peerPollGen        uint64
	stopParentWatch    func() bool
	started            bool
	closed             bool

	wg sync.WaitGroup
}

// NewManager creates a multi-host runtime Manager with the local host first unless RemoteOnly is set.
// Network connections and the embedded PeerHost are not started until Start (or explicit action calls).
func NewManager(opts Options) *Manager {
	var cfg config.Config
	if opts.Config != nil {
		cfg = opts.Config.Clone()
	} else {
		cfg = config.Default().Clone()
	}

	clientVer := cmp.Or(strings.TrimSpace(opts.ClientVersion), server.DefaultVersion)
	pollInterval := opts.PeerStatusPollInterval
	if pollInterval <= 0 {
		pollInterval = defaultPeerStatusPollInterval
	}
	if opts.RemoteOnly {
		peerOnly(&cfg)
		opts.LocalServices, opts.LocalWatcher, opts.LocalBus = nil, nil, nil
	}
	localBus := opts.LocalBus
	if localBus == nil && !opts.RemoteOnly {
		localBus = eventbus.New()
	}

	ctx, cancel := context.WithCancel(context.Background())
	hosts := app.NewHostManager()
	if !opts.RemoteOnly {
		hosts.Register(&app.HostSession{
			Meta: app.HostMeta{
				ID:              app.LocalHostID,
				Name:            LocalHostDisplayName(),
				Kind:            app.HostKindLocal,
				OS:              runtime.GOOS,
				Arch:            runtime.GOARCH,
				PathSep:         string(filepath.Separator),
				Version:         clientVer,
				ProtocolVersion: rpc.ProtocolVersion,
			},
			Status:   app.HostOnline,
			Services: opts.LocalServices,
		})
	}
	m := &Manager{
		remoteOnly:          opts.RemoteOnly,
		clientKeys:          opts.ClientKeys,
		clientVersion:       clientVer,
		authStoreDir:        opts.AuthStoreDir,
		peerPollInterval:    pollInterval,
		callbacks:           opts.Callbacks,
		bootstrapperFactory: opts.BootstrapperFactory,
		localWatcher:        opts.LocalWatcher,
		ctx:                 ctx,
		cancel:              cancel,
		cfg:                 cfg,
		localServices:       opts.LocalServices,
		localBus:            localBus,
		hosts:               hosts,
		hostRuntimes:        make(map[string]*hostRuntime),
		remoteSessions:      make(map[string]*client.Session),
		hostBuses:           make(map[string]*eventbus.Bus),
		hostRetrySec:        make(map[string]int),
		relayTargets:        make(map[string]relayTargetState),
		relayOrder:          make(map[string][]string),
		relayParentSeq:      make(map[string]relayParentSeqState),
		relayPending:        make(map[string]pendingRelayUpdate),
		relayWorkCh:         make(chan struct{}, 1),
		relayDialSem:        make(chan struct{}, 4),
		hostsNotifyCh:       make(chan struct{}, 1),
	}

	for _, hc := range cfg.Hosts {
		m.registerConfiguredHostLocked(hc)
	}
	return m
}

// Start launches connectors for all configured enabled remote hosts and starts the
// embedded PeerHost when cfg.RemoteServer.Enabled is true. Safe to call once; subsequent calls are no-ops.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.closed || m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	if ctx != nil {
		m.stopParentWatch = context.AfterFunc(ctx, m.cancel)
	}
	if m.remoteOnly {
		m.goLocked(m.runRelayReconcileWorker)
	}
	cfg := m.cfg.Clone()
	for _, hc := range cfg.Hosts {
		if hc.Enabled {
			if _, running := m.hostRuntimes[hc.ID]; !running {
				m.startHostLocked(hc)
			}
		}
	}
	m.mu.Unlock()

	if cfg.RemoteServer.Enabled {
		_, _ = m.startOrReconfigurePeerServer(cfg.RemoteServer.Port, cfg.RemoteServer.ListenAddrs, false)
	}
}

// Close stops all remote host loops, closes active remote sessions, stops PeerHost
// and status pollers, and waits for all internal worker goroutines to exit. Idempotent and race-free.
// Note: OnHostsChanged callbacks run asynchronously on a coalesced dispatcher that is deliberately
// excluded from Close's wait group so callbacks may safely call Close; an already-running callback
// may finish shortly after Close returns.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.wg.Wait()
		return
	}
	m.closed = true
	stopWatch := m.stopParentWatch
	m.stopParentWatch = nil
	if m.peerPollCancel != nil {
		m.peerPollCancel()
		m.peerPollCancel = nil
	}
	for id, rt := range m.hostRuntimes {
		rt.cancel()
		delete(m.hostRuntimes, id)
	}
	sessions := make([]*client.Session, 0, len(m.remoteSessions))
	for id, sess := range m.remoteSessions {
		if sess != nil {
			sessions = append(sessions, sess)
		}
		delete(m.remoteSessions, id)
	}
	clear(m.hostBuses)
	clear(m.hostRetrySec)
	clear(m.relayTargets)
	clear(m.relayOrder)
	ph := m.peerHost
	m.peerHost = nil
	m.mu.Unlock()

	if stopWatch != nil {
		stopWatch()
	}
	m.cancel()
	for _, sess := range sessions {
		_ = sess.Close()
	}

	m.wg.Wait()

	if ph != nil {
		_ = ph.Close()
	}
	// Detach local host first so CloseAll never closes caller-owned LocalServices.
	m.hosts.Remove(app.LocalHostID)
	m.hosts.CloseAll()
}

// goLocked starts fn under m.wg while holding m.mu, returning false if Manager is closed.
func (m *Manager) goLocked(fn func()) bool {
	if m.closed {
		return false
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		fn()
	}()
	return true
}

// ── Local Host Integration ───────────────────────────────────────────────────

// SetLocalServices updates the local host Services reference and propagates any root changes
// to the embedded PeerHost if initialized.
func (m *Manager) SetLocalServices(svcs *app.Services, cfg *config.Config) {
	if m.remoteOnly {
		return
	}
	m.mu.Lock()
	m.localServices = svcs
	var (
		ph    *server.PeerHost
		roots []string
	)
	if cfg != nil {
		m.cfg.Roots = slices.Clone(cfg.Roots)
		roots = slices.Clone(cfg.Roots)
		ph = m.peerHost
	}
	m.mu.Unlock()

	m.hosts.Update(app.LocalHostID, func(s *app.HostSession) {
		s.Services = svcs
	})
	if ph != nil && cfg != nil {
		_ = ph.UpdateRoots(roots)
	}
}

// SetLocalRepos updates the local host's repository list inside HostManager and notifies listeners.
func (m *Manager) SetLocalRepos(repos []model.RepoSummary) {
	m.hosts.SetRepos(app.LocalHostID, repos)
	m.notifyHostsChanged()
}

// SetLocalHealth updates the local host's repository health map inside HostManager and notifies listeners.
func (m *Manager) SetLocalHealth(health map[string]model.HealthStatus) {
	cloned := maps.Clone(health)
	m.hosts.Update(app.LocalHostID, func(s *app.HostSession) {
		s.HealthStatus = cloned
	})
	m.notifyHostsChanged()
}

// SetLocalOperations updates the local host's in-progress repository operations map and notifies listeners.
func (m *Manager) SetLocalOperations(ops map[string]model.RepoOperationKind) {
	cloned := maps.Clone(ops)
	m.hosts.Update(app.LocalHostID, func(s *app.HostSession) {
		s.RepoOperations = cloned
	})
	m.notifyHostsChanged()
}

// ── Config Synchronization ───────────────────────────────────────────────────

// SyncConfig diffs old vs new Hosts, Roots, and RemoteServer settings: starts added/enabled hosts,
// stops removed/disabled hosts, reconnects hosts whose connection parameters changed, and starts,
// reconfigures, or stops the embedded PeerHost as needed.
func (m *Manager) SyncConfig(cfg *config.Config) {
	m.syncConfig(cfg, false)
}

// SyncConfigPreservingRemoteServer behaves like SyncConfig while keeping the runtime's
// entire RemoteServer state (Enabled, Port, ListenAddrs, RelaySSHHosts) untouched, for UIs
// whose PeerHost listener and relay switches are controlled exclusively via immediate actions.
func (m *Manager) SyncConfigPreservingRemoteServer(cfg *config.Config) {
	m.syncConfig(cfg, true)
}

func (m *Manager) syncConfig(cfg *config.Config, preserveRemoteServer bool) {
	if cfg == nil {
		return
	}
	next := cfg.Clone()
	if m.remoteOnly {
		peerOnly(&next)
	}

	var (
		sessionsToClose  []*client.Session
		relayCloseIDs    []string
		relayChanged     bool
		relayBroadcast   bool
		hostsChanged     bool
		rootsChanged     bool
		remoteSrvChanged bool
		peerHostRef      *server.PeerHost
		oldRemoteEnabled bool
		nextRemoteServer = next.RemoteServer
		nextRoots        = slices.Clone(next.Roots)
	)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	old := m.cfg
	if preserveRemoteServer {
		next.RemoteServer = old.RemoteServer
		next.RemoteServer.ListenAddrs = slices.Clone(old.RemoteServer.ListenAddrs)
		nextRemoteServer = next.RemoteServer
	}
	oldRemoteEnabled = old.RemoteServer.Enabled
	rootsChanged = !slices.Equal(old.Roots, next.Roots)
	remoteSrvChanged = !remoteServerConfigEqual(old.RemoteServer, next.RemoteServer)
	relayChanged = old.RemoteServer.RelaySSHHosts != next.RemoteServer.RelaySSHHosts
	peerHostRef = m.peerHost

	oldByID := make(map[string]config.HostConfig, len(old.Hosts))
	for _, h := range old.Hosts {
		oldByID[h.ID] = h
	}
	newByID := make(map[string]config.HostConfig, len(next.Hosts))
	for _, h := range next.Hosts {
		newByID[h.ID] = h
	}

	m.cfg = next

	// Remove hosts deleted from config.
	for id, prev := range oldByID {
		if _, exists := newByID[id]; !exists {
			if sess := m.stopHostLocked(id); sess != nil {
				sessionsToClose = append(sessionsToClose, sess)
			}
			if childSessions, hadChildren := m.stopRelayedChildrenLocked(id, true); hadChildren {
				sessionsToClose = append(sessionsToClose, childSessions...)
			}
			if strings.EqualFold(strings.TrimSpace(prev.Kind), config.HostKindSSH) {
				relayCloseIDs = append(relayCloseIDs, id)
				relayBroadcast = true
			}
			m.hosts.Remove(id)
			delete(m.hostRetrySec, id)
			delete(m.hostBuses, id)
			hostsChanged = true
		}
	}

	// Add or reconcile configured hosts.
	for _, hc := range next.Hosts {
		if hc.ID == "" || hc.ID == app.LocalHostID {
			continue
		}
		isSSH := strings.EqualFold(strings.TrimSpace(hc.Kind), config.HostKindSSH)
		prev, existed := oldByID[hc.ID]
		if !existed {
			m.registerConfiguredHostLocked(hc)
			if hc.Enabled {
				m.startHostLocked(hc)
			}
			if isSSH {
				relayBroadcast = true
			}
			hostsChanged = true
			continue
		}

		kind := app.HostKind(strings.ToLower(strings.TrimSpace(hc.Kind)))
		addr := hostDisplayAddress(hc)
		name := cmp.Or(strings.TrimSpace(hc.Name), hc.ID)
		m.hosts.Update(hc.ID, func(s *app.HostSession) {
			s.Meta.Name = name
			s.Meta.Kind = kind
			s.Meta.Address = addr
		})

		if !hc.Enabled {
			if prev.Enabled || m.hostRuntimes[hc.ID] != nil || m.remoteSessions[hc.ID] != nil || len(m.relayOrder[hc.ID]) > 0 {
				if sess := m.stopHostLocked(hc.ID); sess != nil {
					sessionsToClose = append(sessionsToClose, sess)
				}
				if childSessions, _ := m.stopRelayedChildrenLocked(hc.ID, true); len(childSessions) > 0 {
					sessionsToClose = append(sessionsToClose, childSessions...)
				}
				wasSSH := strings.EqualFold(strings.TrimSpace(prev.Kind), config.HostKindSSH)
				if isSSH || wasSSH {
					relayCloseIDs = append(relayCloseIDs, hc.ID)
					relayBroadcast = true
				}
				delete(m.hostRetrySec, hc.ID)
				delete(m.hostBuses, hc.ID)
				m.hosts.Update(hc.ID, func(s *app.HostSession) {
					s.Services = nil
					s.Status = app.HostOffline
					s.LastError = ""
					s.Repos = nil
				})
				hostsChanged = true
			}
		} else if !prev.Enabled || hostConnectionChanged(prev, hc) {
			if sess := m.stopHostLocked(hc.ID); sess != nil {
				sessionsToClose = append(sessionsToClose, sess)
			}
			if childSessions, _ := m.stopRelayedChildrenLocked(hc.ID, false); len(childSessions) > 0 {
				sessionsToClose = append(sessionsToClose, childSessions...)
			}
			wasSSH := strings.EqualFold(strings.TrimSpace(prev.Kind), config.HostKindSSH)
			if isSSH || wasSSH {
				relayCloseIDs = append(relayCloseIDs, hc.ID)
				relayBroadcast = true
			}
			delete(m.hostRetrySec, hc.ID)
			delete(m.hostBuses, hc.ID)
			m.hosts.Update(hc.ID, func(s *app.HostSession) {
				s.Services = nil
				s.Status = app.HostConnecting
				s.LastError = ""
			})
			m.startHostLocked(hc)
			hostsChanged = true
		} else if prev.Name != hc.Name {
			if isSSH {
				relayBroadcast = true
			}
			hostsChanged = true
		}
	}
	if !hostsChanged && !hostOrderEqual(old.Hosts, next.Hosts) {
		hostsChanged = true
		relayBroadcast = true
	}
	m.mu.Unlock()

	for _, sess := range sessionsToClose {
		_ = sess.Close()
	}

	if rootsChanged && peerHostRef != nil {
		_ = peerHostRef.UpdateRoots(nextRoots)
	}
	if remoteSrvChanged {
		if nextRemoteServer.Enabled {
			_, _ = m.startOrReconfigurePeerServer(nextRemoteServer.Port, nextRemoteServer.ListenAddrs, false)
		} else if oldRemoteEnabled || peerHostRef != nil {
			_, _ = m.stopPeerServer(false)
		}
	}
	if relayChanged && !nextRemoteServer.RelaySSHHosts {
		m.closePeerRelaySessions("")
	} else {
		for _, rid := range relayCloseIDs {
			m.closePeerRelaySessions(rid)
		}
	}
	if relayChanged || relayBroadcast {
		m.broadcastRelayHosts()
	}
	if hostsChanged {
		m.notifyHostsChanged()
	}
}

// ── Host Queries & Routing ───────────────────────────────────────────────────

// ServicesForHost returns the active app.Services for hostID (empty or "local" routes to LocalServices).
func (m *Manager) ServicesForHost(hostID string) *app.Services {
	hid := FormatHostIDOrLocal(hostID)
	if hid == app.LocalHostID {
		m.mu.RLock()
		svcs := m.localServices
		m.mu.RUnlock()
		return svcs
	}
	return m.hosts.Services(hid)
}

// BusForHost returns the eventbus for hostID, falling back to LocalBus if the remote host is not connected.
func (m *Manager) BusForHost(hostID string) *eventbus.Bus {
	hid := FormatHostIDOrLocal(hostID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	if hid == app.LocalHostID {
		return m.localBus
	}
	if b := m.hostBuses[hid]; b != nil {
		return b
	}
	return m.localBus
}

// HostMeta returns metadata for hostID, falling back to local host metadata if unknown.
func (m *Manager) HostMeta(hostID string) app.HostMeta {
	hid := FormatHostIDOrLocal(hostID)
	if sess, ok := m.hosts.Get(hid); ok {
		return sess.Meta
	}
	if m.remoteOnly {
		return app.HostMeta{}
	}
	return app.HostMeta{
		ID:              app.LocalHostID,
		Name:            LocalHostDisplayName(),
		Kind:            app.HostKindLocal,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		PathSep:         string(filepath.Separator),
		Version:         m.clientVersion,
		ProtocolVersion: rpc.ProtocolVersion,
	}
}

// HostPathSep returns the remote or local filesystem path separator for hostID.
func (m *Manager) HostPathSep(hostID string) string {
	hid := FormatHostIDOrLocal(hostID)
	if sep := m.HostMeta(hid).PathSep; sep != "" {
		return sep
	}
	if m.remoteOnly {
		return ""
	}
	if hid == app.LocalHostID {
		return string(filepath.Separator)
	}
	return "/"
}

// HostConfig returns a cloned config.HostConfig for a configured remote hostID.
func (m *Manager) HostConfig(hostID string) (config.HostConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.hostConfigLocked(hostID)
}

// HasRemoteHosts reports whether any remote hosts are currently registered.
func (m *Manager) HasRemoteHosts() bool {
	return m.hosts.HasRemoteHosts()
}

// IsRemoteHost reports whether hostID refers to a non-local host.
func (m *Manager) IsRemoteHost(hostID string) bool {
	return FormatHostIDOrLocal(hostID) != app.LocalHostID
}

// Snapshots returns immutable snapshots of all hosts, always Local first followed by configured host order.
func (m *Manager) Snapshots() []HostSnapshot {
	m.mu.RLock()
	configured := make([]config.HostConfig, len(m.cfg.Hosts))
	for i, h := range m.cfg.Hosts {
		configured[i] = cloneHostConfig(h)
	}
	retryCopy := maps.Clone(m.hostRetrySec)
	relayOrderCopy := make(map[string][]string, len(m.relayOrder))
	for pid, rids := range m.relayOrder {
		relayOrderCopy[pid] = slices.Clone(rids)
	}
	m.mu.RUnlock()

	out := make([]HostSnapshot, 0, 1+len(configured))
	if localSess, ok := m.hosts.Get(app.LocalHostID); ok {
		out = append(out, m.buildSnapshot(localSess, config.HostConfig{}, 0))
	}
	for _, hc := range configured {
		if hc.ID == "" || hc.ID == app.LocalHostID {
			continue
		}
		if sess, ok := m.hosts.Get(hc.ID); ok {
			out = append(out, m.buildSnapshot(sess, hc, retryCopy[hc.ID]))
		}
		if !hc.Enabled {
			continue
		}
		for _, rid := range relayOrderCopy[hc.ID] {
			if rsess, ok := m.hosts.Get(rid); ok {
				out = append(out, m.buildSnapshot(rsess, config.HostConfig{}, retryCopy[rid]))
			}
		}
	}
	return out
}

// Snapshot returns an immutable snapshot for hostID (empty normalizes to LocalHostID).
func (m *Manager) Snapshot(hostID string) (HostSnapshot, bool) {
	hid := FormatHostIDOrLocal(hostID)
	sess, ok := m.hosts.Get(hid)
	if !ok {
		return HostSnapshot{}, false
	}
	m.mu.RLock()
	hc, _ := m.hostConfigLocked(hid)
	retrySec := m.hostRetrySec[hid]
	m.mu.RUnlock()
	return m.buildSnapshot(sess, hc, retrySec), true
}

func (m *Manager) buildSnapshot(sess *app.HostSession, hc config.HostConfig, retrySec int) HostSnapshot {
	isLocal := sess.Meta.ID == app.LocalHostID
	versionBehind := !isLocal && sess.IsVersionBehind(m.clientVersion)
	return HostSnapshot{
		Meta:           sess.Meta,
		Config:         cloneHostConfig(hc),
		Status:         sess.Status,
		LastError:      sess.LastError,
		RetryInSec:     retrySec,
		VersionBehind:  versionBehind,
		Repos:          cloneRepoSummaries(sess.Repos),
		ScanGen:        sess.ScanGen,
		HealthStatus:   maps.Clone(sess.HealthStatus),
		RepoOperations: maps.Clone(sess.RepoOperations),
		IsLocal:        isLocal,
	}
}

// ── Host Lifecycle Actions ───────────────────────────────────────────────────

// RefreshHost scans all repositories and in-progress Git operations on hostID, updates
// HostManager, and notifies OnHostsChanged.
func (m *Manager) RefreshHost(ctx context.Context, hostID string) ([]model.RepoSummary, error) {
	hid := FormatHostIDOrLocal(hostID)
	svcs := m.ServicesForHost(hid)
	if svcs == nil || svcs.Workspace == nil {
		if hid == app.LocalHostID {
			return nil, errors.New("local workspace service is not initialized")
		}
		return nil, fmt.Errorf("host %q is not connected", hid)
	}
	if ctx == nil {
		ctx = m.ctx
	}
	repos, err := svcs.Workspace.ScanAll(ctx)
	if err != nil {
		return nil, err
	}
	var ops map[string]model.RepoOperationKind
	if svcs.Branch != nil {
		ops = app.ScanRepoOperations(ctx, svcs.Branch, repos, max(1, svcs.ScanConcurrency))
	}
	updated := false
	m.hosts.Update(hid, func(s *app.HostSession) {
		if hid != app.LocalHostID && s.Services != svcs {
			return
		}
		s.Repos = cloneRepoSummaries(repos)
		s.ScanGen++
		if ops != nil {
			s.RepoOperations = ops
		}
		updated = true
	})
	if updated {
		m.notifyHostsChanged()
	}
	return cloneRepoSummaries(repos), nil
}

// FetchHost runs BatchFetch across all visible discovered repositories on hostID.
func (m *Manager) FetchHost(ctx context.Context, hostID string) (model.BatchResult, error) {
	hid := FormatHostIDOrLocal(hostID)
	svcs := m.ServicesForHost(hid)
	if svcs == nil || svcs.Workspace == nil {
		return model.BatchResult{}, fmt.Errorf("host %q is not connected", hid)
	}
	if ctx == nil {
		ctx = m.ctx
	}
	m.mu.RLock()
	cfg := m.cfg.Clone()
	m.mu.RUnlock()

	var (
		paths     []string
		hadSource bool
	)
	if sess, ok := m.hosts.Get(hid); ok && len(sess.Repos) > 0 {
		hadSource = true
		visible := app.FilterVisibleRepos(hid, sess.Repos, &cfg)
		paths = make([]string, 0, len(visible))
		for _, r := range visible {
			paths = append(paths, r.Path)
		}
	}
	if !hadSource {
		if cached := svcs.Workspace.GetCached(); len(cached) > 0 {
			hadSource = true
			visible := app.FilterVisibleRepos(hid, cached, &cfg)
			paths = make([]string, 0, len(visible))
			for _, r := range visible {
				paths = append(paths, r.Path)
			}
		}
	}
	if !hadSource {
		locs, err := svcs.Workspace.Discover(ctx)
		if err != nil {
			return model.BatchResult{}, err
		}
		paths = make([]string, 0, len(locs))
		for _, loc := range locs {
			if app.RepoHidden(hid, model.RepoSummary{Path: loc.Path, Name: loc.Name, Group: loc.Group}, &cfg) {
				continue
			}
			paths = append(paths, loc.Path)
		}
	}
	if len(paths) == 0 {
		return model.BatchResult{Operation: "fetch"}, nil
	}
	return svcs.Workspace.BatchFetch(ctx, paths)
}

// ReconnectHost cancels any existing connection loop for hostID and starts a fresh connection.
func (m *Manager) ReconnectHost(hostID string) { m.reconnect(hostID, nil) }

func (m *Manager) reconnect(hostID string, expected *client.Session) {
	hid := FormatHostIDOrLocal(hostID)
	if hid == app.LocalHostID {
		return
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	hc, ok := m.hostConfigLocked(hid)
	if !ok {
		rel, isRelay := m.relayTargets[hid]
		if !isRelay || m.paused || (expected != nil && m.remoteSessions[hid] != expected) {
			m.mu.Unlock()
			return
		}
		parentHC, parentOK := m.hostConfigLocked(rel.parentID)
		if !parentOK || !parentHC.Enabled {
			m.mu.Unlock()
			return
		}
		parentSess := m.remoteSessions[rel.parentID]
		if parentSess == nil {
			parentID := rel.parentID
			m.mu.Unlock()
			m.reconnect(parentID, nil)
			return
		}
		if !rel.info.Online || !slices.Contains(parentSess.Hello().Capabilities, rpc.CapabilityRelay) {
			m.mu.Unlock()
			return
		}
		rel.denied = false
		m.relayTargets[hid] = rel
		oldSess := m.stopHostLocked(hid)
		delete(m.hostRetrySec, hid)
		delete(m.hostBuses, hid)
		m.hosts.Update(hid, func(s *app.HostSession) {
			s.Services = nil
			s.Status = app.HostConnecting
			s.LastError = ""
		})
		m.startRelayedHostLocked(hid, parentHC, rel.parentName, rel.info)
		m.mu.Unlock()
		if oldSess != nil {
			_ = oldSess.Close()
		}
		m.notifyHostsChanged()
		return
	}
	if !hc.Enabled || m.paused || (expected != nil && m.remoteSessions[hid] != expected) {
		m.mu.Unlock()
		return
	}
	oldSess := m.stopHostLocked(hid)
	childSessions, _ := m.stopRelayedChildrenLocked(hid, false)
	isSSH := strings.EqualFold(strings.TrimSpace(hc.Kind), config.HostKindSSH)
	delete(m.hostRetrySec, hid)
	delete(m.hostBuses, hid)
	m.hosts.Update(hid, func(s *app.HostSession) {
		s.Services = nil
		s.Status = app.HostConnecting
		s.LastError = ""
	})
	m.startHostLocked(hc)
	m.mu.Unlock()

	if oldSess != nil {
		_ = oldSess.Close()
	}
	for _, cs := range childSessions {
		_ = cs.Close()
	}
	if isSSH {
		m.closePeerRelaySessions(hid)
		m.broadcastRelayHosts()
	}
	m.notifyHostsChanged()
}

// DisconnectHost stops any active connection or reconnect loop for hostID and marks it offline.
func (m *Manager) DisconnectHost(hostID string) {
	hid := FormatHostIDOrLocal(hostID)
	if hid == app.LocalHostID {
		return
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	oldSess := m.stopHostLocked(hid)
	childSessions, _ := m.stopRelayedChildrenLocked(hid, false)
	isSSH := m.isDirectSSHHostLocked(hid)
	delete(m.hostRetrySec, hid)
	delete(m.hostBuses, hid)
	m.hosts.Update(hid, func(s *app.HostSession) {
		s.Services = nil
		s.Status = app.HostOffline
		s.LastError = ""
	})
	m.mu.Unlock()

	if oldSess != nil {
		_ = oldSess.Close()
	}
	for _, cs := range childSessions {
		_ = cs.Close()
	}
	if isSSH {
		m.closePeerRelaySessions(hid)
		m.broadcastRelayHosts()
	}
	m.notifyHostsChanged()
}

// ── Internal Remote Host Lifecycle Helpers ───────────────────────────────────

func (m *Manager) registerConfiguredHostLocked(hc config.HostConfig) {
	if hc.ID == "" || hc.ID == app.LocalHostID {
		return
	}
	kind := app.HostKind(strings.ToLower(strings.TrimSpace(hc.Kind)))
	osName := ""
	if kind == app.HostKindSSH {
		osName = "linux"
	}
	status := app.HostOffline
	if hc.Enabled {
		status = app.HostConnecting
	}
	m.hosts.Register(&app.HostSession{
		Meta: app.HostMeta{
			ID:      hc.ID,
			Name:    cmp.Or(strings.TrimSpace(hc.Name), hc.ID),
			Kind:    kind,
			OS:      osName,
			PathSep: "/",
			Address: hostDisplayAddress(hc),
		},
		Status: status,
	})
}

func (m *Manager) stopHostLocked(hostID string) *client.Session {
	if rt, ok := m.hostRuntimes[hostID]; ok {
		rt.cancel()
		delete(m.hostRuntimes, hostID)
	}
	sess := m.remoteSessions[hostID]
	delete(m.remoteSessions, hostID)
	return sess
}

func (m *Manager) startHostLocked(hc config.HostConfig) {
	if m.paused || m.closed || hc.ID == "" || hc.ID == app.LocalHostID {
		return
	}
	if old, ok := m.hostRuntimes[hc.ID]; ok {
		old.cancel()
		delete(m.hostRuntimes, hc.ID)
	}
	hostCtx, cancel := context.WithCancel(m.ctx)
	rt := &hostRuntime{ctx: hostCtx, cancel: cancel}
	m.hostRuntimes[hc.ID] = rt
	hcCopy := cloneHostConfig(hc)
	kind := strings.ToLower(strings.TrimSpace(hcCopy.Kind))

	m.goLocked(func() {
		switch kind {
		case config.HostKindPeer:
			m.runPeerHostLoop(hostCtx, rt, hcCopy)
		case config.HostKindSSH:
			m.runSSHHostLoop(hostCtx, rt, hcCopy)
		default:
			m.setRemoteHostStatusIfCurrent(hcCopy.ID, rt, app.HostError, "unsupported host kind: "+hcCopy.Kind, 0)
		}
	})
}

func (m *Manager) onRemoteHostConnected(connectCtx context.Context, hostID string, rt *hostRuntime, sess *client.Session, svcs *app.Services) error {
	var oldSess *client.Session
	hostCtx := rt.ctx

	m.mu.Lock()
	err := cmp.Or(connectCtx.Err(), hostCtx.Err(), sess.Conn().Err())
	if m.closed || err != nil || m.hostRuntimes[hostID] != rt {
		m.mu.Unlock()
		_ = sess.Close()
		return cmp.Or(err, context.Canceled)
	}
	if prev := m.remoteSessions[hostID]; prev != nil && prev != sess {
		oldSess = prev
	}
	m.remoteSessions[hostID] = sess
	m.hostBuses[hostID] = sess.Bus()
	delete(m.hostRetrySec, hostID)

	meta := sess.Meta()
	isSSH := m.isDirectSSHHostLocked(hostID)
	_, _, isRelay := ParseRelayHostID(hostID)
	m.hosts.Update(hostID, func(s *app.HostSession) {
		s.Meta = meta
		s.Status = app.HostOnline
		s.LastError = ""
		s.Services = svcs
		s.ScanGen = 0
	})

	// Subscribe to forwarded remote events for this session.
	events, unsub := sess.Bus().Subscribe(64)
	startedForwarder := m.goLocked(func() {
		defer unsub()
		for {
			select {
			case <-hostCtx.Done():
				return
			case <-sess.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				if ev.Type == model.EventRepoUpdated {
					repos := svcs.Workspace.GetCached()
					updated := false
					m.hosts.Update(hostID, func(s *app.HostSession) {
						if s.Services != svcs {
							return
						}
						s.Repos = cloneRepoSummaries(repos)
						updated = true
					})
					if updated {
						m.notifyHostsChanged()
					}
				}
			}
		}
	})
	m.mu.Unlock()

	if !startedForwarder {
		unsub()
	}
	if oldSess != nil {
		_ = oldSess.Close()
	}
	if isSSH {
		if oldSess != nil {
			m.closePeerRelaySessions(hostID)
		}
		m.broadcastRelayHosts()
	}
	if m.remoteOnly && !isRelay {
		if slices.Contains(sess.Hello().Capabilities, rpc.CapabilityRelay) {
			initialSeq, initial := sess.SetRelayHostsHandler(func(seq uint64, hosts []rpc.RelayHostInfo) {
				m.enqueueRelayHosts(hostID, sess, seq, meta.Name, hosts)
			})
			m.reconcileRelayHosts(hostID, sess, initialSeq, meta.Name, initial, nil)
		} else {
			m.reconcileRelayHosts(hostID, sess, 0, meta.Name, nil, nil)
		}
	}
	m.notifyHostsChanged()

	// Perform initial scan for this host (updates Repos & RepoOperations).
	m.scanRemoteHost(hostCtx, hostID, svcs)
	return nil
}

func (m *Manager) onRemoteHostDisconnected(hostID string, rt *hostRuntime, status app.HostStatus, err error, nextDelay time.Duration) {
	var oldSess *client.Session
	retrySec := 0
	if status == app.HostReconnecting && nextDelay > 0 {
		retrySec = max(1, int(nextDelay.Round(time.Second).Seconds()))
	}
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}

	m.mu.Lock()
	if m.closed || m.hostRuntimes[hostID] != rt {
		m.mu.Unlock()
		return
	}
	oldSess = m.remoteSessions[hostID]
	delete(m.remoteSessions, hostID)
	delete(m.hostBuses, hostID)
	childSessions, _ := m.stopRelayedChildrenLocked(hostID, false)
	isSSH := m.isDirectSSHHostLocked(hostID)
	if retrySec > 0 {
		m.hostRetrySec[hostID] = retrySec
	} else {
		delete(m.hostRetrySec, hostID)
	}
	m.hosts.Update(hostID, func(s *app.HostSession) {
		s.Services = nil
		s.ScanGen = 0
		s.Status = status
		s.LastError = errMsg
	})
	m.mu.Unlock()

	if oldSess != nil {
		_ = oldSess.Close()
	}
	for _, cs := range childSessions {
		_ = cs.Close()
	}
	if isSSH {
		m.closePeerRelaySessions(hostID)
		m.broadcastRelayHosts()
	}
	m.notifyHostsChanged()
}

func (m *Manager) setRemoteHostStatusIfCurrent(hostID string, rt *hostRuntime, status app.HostStatus, lastErr string, retrySec int) {
	m.mu.Lock()
	if m.closed || (rt != nil && m.hostRuntimes[hostID] != rt) {
		m.mu.Unlock()
		return
	}
	if retrySec > 0 {
		m.hostRetrySec[hostID] = retrySec
	} else {
		delete(m.hostRetrySec, hostID)
	}
	changed := m.hosts.Update(hostID, func(s *app.HostSession) {
		s.Status = status
		s.LastError = lastErr
		if status != app.HostOnline {
			s.Services = nil
		}
	})
	m.mu.Unlock()

	if changed {
		m.notifyHostsChanged()
	}
}

func (m *Manager) scanRemoteHost(ctx context.Context, hostID string, svcs *app.Services) {
	if svcs == nil || svcs.Workspace == nil {
		return
	}
	repos, err := svcs.Workspace.ScanAll(workspace.WithSharedScanCache(gitexec.WithBackground(ctx)))
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		updated := false
		m.hosts.Update(hostID, func(s *app.HostSession) {
			if s.Services != svcs {
				return
			}
			s.LastError = err.Error()
			updated = true
		})
		if updated {
			m.notifyHostsChanged()
		}
		return
	}
	var ops map[string]model.RepoOperationKind
	if svcs.Branch != nil {
		ops = app.ScanRepoOperations(ctx, svcs.Branch, repos, max(1, svcs.ScanConcurrency))
	}
	updated := false
	m.hosts.Update(hostID, func(s *app.HostSession) {
		if s.Services != svcs {
			return
		}
		s.Repos = cloneRepoSummaries(repos)
		s.ScanGen++
		if ops != nil {
			s.RepoOperations = ops
		}
		updated = true
	})
	if updated {
		m.notifyHostsChanged()
	}
}

func (m *Manager) makeAskPass(hostID, hostName string) client.AskPassHandler {
	cb := m.callbacks.AskPass
	if cb == nil {
		return nil
	}
	return func(ctx context.Context, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
		return cb(ctx, hostID, hostName, hostAction, req)
	}
}

func (m *Manager) onWatcherChange(hostID, repoPath string) {
	m.forwardRelayWatcher(hostID, repoPath)
	if m.callbacks.OnRepoChanged != nil {
		m.callbacks.OnRepoChanged(hostID, repoPath)
	}
}

func (m *Manager) notifyHostsChanged() {
	if m.callbacks.OnHostsChanged == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	if !m.hostsNotifyStarted {
		m.hostsNotifyStarted = true
		// Deliberately not tracked in m.wg so an OnHostsChanged callback that synchronously
		// calls Manager.Close() can complete m.wg.Wait() without waiting on itself.
		go m.runHostsNotifyWorker()
	}
	m.mu.Unlock()

	select {
	case m.hostsNotifyCh <- struct{}{}:
	default:
	}
}

func (m *Manager) runHostsNotifyWorker() {
	cb := m.callbacks.OnHostsChanged
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.hostsNotifyCh:
			m.mu.RLock()
			closed := m.closed
			m.mu.RUnlock()
			if closed {
				return
			}
			cb(m.Snapshots())
		}
	}
}

func (m *Manager) notifyPeerServerChanged(status server.PeerHostStatus) {
	cb := m.callbacks.OnPeerServerChanged
	if cb == nil {
		return
	}
	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		return
	}
	cb(status)
}

func (m *Manager) persistAutoStart(hostID string) {
	changed := false
	m.mu.Lock()
	for i := range m.cfg.Hosts {
		if m.cfg.Hosts[i].ID == hostID {
			if !m.cfg.Hosts[i].AllowAutoStart {
				m.cfg.Hosts[i].AllowAutoStart = true
				changed = true
			}
			break
		}
	}
	m.mu.Unlock()

	if changed && m.callbacks.OnPersistAutoStart != nil {
		m.callbacks.OnPersistAutoStart(hostID)
	}
}

func (m *Manager) hostConfigLocked(hostID string) (config.HostConfig, bool) {
	for _, h := range m.cfg.Hosts {
		if h.ID == hostID {
			return cloneHostConfig(h), true
		}
	}
	return config.HostConfig{}, false
}

func hostDisplayAddress(hc config.HostConfig) string {
	if strings.EqualFold(strings.TrimSpace(hc.Kind), config.HostKindSSH) {
		return hc.SSHTarget
	}
	return hc.Address
}

func hostConnectionChanged(a, b config.HostConfig) bool {
	return !strings.EqualFold(strings.TrimSpace(a.Kind), strings.TrimSpace(b.Kind)) ||
		a.Address != b.Address ||
		a.CertFingerprint != b.CertFingerprint ||
		a.SSHTarget != b.SSHTarget ||
		!slices.Equal(a.Roots, b.Roots) ||
		a.RemoteBin != b.RemoteBin ||
		a.UploadSource != b.UploadSource
}

func hostOrderEqual(a, b []config.HostConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID {
			return false
		}
	}
	return true
}

func remoteServerConfigEqual(a, b config.RemoteServerConfig) bool {
	return a.Enabled == b.Enabled &&
		a.Port == b.Port &&
		slices.Equal(a.ListenAddrs, b.ListenAddrs)
}

var errPeerOnly = errors.New("remote-only runtime supports managed Peer clients only")

func peerOnly(cfg *config.Config) {
	cfg.RemoteServer = config.RemoteServerConfig{}
	cfg.Roots = nil
	cfg.Hosts = slices.DeleteFunc(cfg.Hosts, func(h config.HostConfig) bool {
		return h.Kind != config.HostKindPeer || h.ID == "" || FormatHostIDOrLocal(h.ID) == app.LocalHostID
	})
}

// Pause detaches connectors, including heartbeat and retry timers, keeping cached repos.
func (m *Manager) Pause() {
	m.mu.Lock()
	if m.closed || m.paused {
		m.mu.Unlock()
		return
	}
	m.paused = true
	for id := range m.hostRuntimes {
		if sess := m.stopHostLocked(id); sess != nil {
			m.goLocked(func() { _ = sess.Close() })
		}
		delete(m.hostBuses, id)
		delete(m.hostRetrySec, id)
		m.hosts.Update(id, func(s *app.HostSession) { s.Services = nil; s.ScanGen = 0; s.Status = app.HostOffline })
	}
	m.mu.Unlock()
	m.notifyHostsChanged()
}

// ResumeNow skips any remaining backoff and probes existing sessions immediately.
func (m *Manager) ResumeNow() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.paused = false
	if !m.started {
		return
	}
	for _, hc := range m.cfg.Hosts {
		if !hc.Enabled {
			continue
		}
		sess := m.remoteSessions[hc.ID]
		if sess == nil {
			m.startHostLocked(hc)
			continue
		}
		m.goLocked(func() {
			ctx, cancel := context.WithTimeout(m.ctx, 3*time.Second)
			defer cancel()
			if sess.Conn().Call(ctx, rpc.MethodSessionPing, nil, nil) != nil {
				m.reconnect(hc.ID, sess)
			}
		})
	}
	for rid, rel := range m.relayTargets {
		parentSess := m.remoteSessions[rel.parentID]
		if rel.denied || !rel.info.Online || parentSess == nil || !slices.Contains(parentSess.Hello().Capabilities, rpc.CapabilityRelay) || m.hostRuntimes[rid] != nil {
			continue
		}
		if parentHC, ok := m.hostConfigLocked(rel.parentID); ok && parentHC.Enabled {
			m.startRelayedHostLocked(rid, parentHC, rel.parentName, rel.info)
		}
	}
}
