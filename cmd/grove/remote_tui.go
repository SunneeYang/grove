package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	groveapp "grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	remoteclient "grove/internal/remote/client"
	"grove/internal/remote/netscan"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	remoteserver "grove/internal/remote/server"
	remotessh "grove/internal/remote/ssh"
)

func localHostDisplayName() string {
	switch runtime.GOOS {
	case "darwin":
		return "This Mac"
	case "windows":
		return "This PC"
	default:
		if h, err := os.Hostname(); err == nil && strings.TrimSpace(h) != "" {
			return strings.TrimSpace(h)
		}
		return "This Computer"
	}
}

func hostIDOrLocal(hostID string) string {
	if hostID == "" {
		return groveapp.LocalHostID
	}
	return hostID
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

func (m *app) initHosts() {
	m.hosts = groveapp.NewHostManager()
	m.hostFolded = make(map[string]bool)
	m.hostCancels = make(map[string]context.CancelFunc)
	m.hostSessions = make(map[string]*remoteclient.Session)
	m.hostBuses = make(map[string]*eventbus.Bus)
	m.hostRetryInfo = make(map[string]string)
	m.remoteRepos = make(map[string][]model.RepoSummary)
	m.sshConsentDone = make(chan struct{})

	m.hosts.Register(&groveapp.HostSession{
		Meta: groveapp.HostMeta{
			ID:              groveapp.LocalHostID,
			Name:            localHostDisplayName(),
			Kind:            groveapp.HostKindLocal,
			OS:              runtime.GOOS,
			Arch:            runtime.GOARCH,
			PathSep:         string(filepath.Separator),
			Version:         groveSidecarVersion,
			ProtocolVersion: rpc.ProtocolVersion,
		},
		Status:   groveapp.HostOnline,
		Services: m.svc,
	})
	m.syncConfiguredHosts()
}

func (m *app) syncConfiguredHosts() {
	if m.hosts == nil || m.cfg == nil {
		return
	}
	want := make(map[string]config.HostConfig, len(m.cfg.Hosts))
	for _, hc := range m.cfg.Hosts {
		want[hc.ID] = hc
		existing, ok := m.hosts.Get(hc.ID)
		kind := groveapp.HostKind(strings.ToLower(strings.TrimSpace(hc.Kind)))
		addr := hc.Address
		if kind == groveapp.HostKindSSH {
			addr = hc.SSHTarget
		}
		if !ok {
			st := groveapp.HostOffline
			if hc.Enabled {
				st = groveapp.HostConnecting
			}
			m.hosts.Register(&groveapp.HostSession{
				Meta: groveapp.HostMeta{
					ID:      hc.ID,
					Name:    defaultText(hc.Name, hc.ID),
					Kind:    kind,
					PathSep: "/",
					Address: addr,
				},
				Status: st,
			})
		} else {
			m.hosts.Update(hc.ID, func(s *groveapp.HostSession) {
				s.Meta.Name = defaultText(hc.Name, hc.ID)
				s.Meta.Kind = kind
				s.Meta.Address = addr
				if !hc.Enabled {
					s.Status = groveapp.HostOffline
					s.LastError = ""
				} else if existing.Status == groveapp.HostOffline {
					s.Status = groveapp.HostConnecting
				}
			})
		}
	}
	for _, id := range m.hosts.IDs() {
		if id == groveapp.LocalHostID {
			continue
		}
		if _, ok := want[id]; !ok {
			m.disconnectRemoteHost(id)
			m.hosts.Remove(id)
			delete(m.remoteRepos, id)
			delete(m.hostFolded, id)
			delete(m.hostRetryInfo, id)
			m.invalidateHostCache(id)
		}
	}
}

func (m *app) hasRemoteHosts() bool {
	return m.hosts != nil && m.hosts.HasRemoteHosts()
}

func (m *app) isRemoteHost(hostID string) bool {
	hid := hostIDOrLocal(hostID)
	return hid != groveapp.LocalHostID
}

func (m *app) activeHostID() string {
	return hostIDOrLocal(m.active.hostID)
}

func (m *app) servicesForHost(hostID string) *groveapp.Services {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID {
		return m.svc
	}
	if m.hosts == nil {
		return nil
	}
	return m.hosts.Services(hid)
}

func (m *app) activeServices() *groveapp.Services {
	return m.servicesForHost(m.activeHostID())
}

func (m *app) busForHost(hostID string) *eventbus.Bus {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID {
		return m.bus
	}
	if b := m.hostBuses[hid]; b != nil {
		return b
	}
	return m.bus
}

func (m *app) hostMeta(hostID string) groveapp.HostMeta {
	hid := hostIDOrLocal(hostID)
	if m.hosts != nil {
		if sess, ok := m.hosts.Get(hid); ok {
			return sess.Meta
		}
	}
	return groveapp.HostMeta{
		ID:      groveapp.LocalHostID,
		Name:    localHostDisplayName(),
		Kind:    groveapp.HostKindLocal,
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		PathSep: string(filepath.Separator),
	}
}

func (m *app) hostPathSep(hostID string) string {
	if sep := m.hostMeta(hostID).PathSep; sep != "" {
		return sep
	}
	return "/"
}

func (m *app) hostDisplayName(hostID string) string {
	meta := m.hostMeta(hostID)
	return defaultText(meta.Name, meta.ID)
}

func (m *app) hostConfigByID(hostID string) (config.HostConfig, bool) {
	if m.cfg == nil {
		return config.HostConfig{}, false
	}
	for _, hc := range m.cfg.Hosts {
		if hc.ID == hostID {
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
	return m.remoteRepos[hid]
}

func (m *app) setHostRepos(hostID string, repos []model.RepoSummary) {
	hid := hostIDOrLocal(hostID)
	if hid == groveapp.LocalHostID {
		m.repos = repos
	} else {
		m.remoteRepos[hid] = repos
	}
	if m.hosts != nil {
		m.hosts.SetRepos(hid, repos)
	}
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
		return
	}
	prefix := hid + "\x00"
	for k := range m.health {
		if strings.HasPrefix(k, prefix) {
			delete(m.health, k)
		}
	}
}

// ── Background remote connectors & PeerHost lifecycle ─────────────────────────

type remoteHostStateMsg struct {
	hostID            string
	status            groveapp.HostStatus
	meta              *groveapp.HostMeta
	session           *remoteclient.Session
	svc               *groveapp.Services
	bus               *eventbus.Bus
	err               error
	retryIn           time.Duration
	rememberAutoStart bool
}

type remoteScanMsg struct {
	hostID string
	repos  []model.RepoSummary
	err    error
}

type remoteNetscanMsg struct {
	ifaces []netscan.LocalInterface
	err    error
}

type peerActionMsg struct {
	notice    string
	status    string
	err       error
	inviteURI string
	expiresAt time.Time
	paired    *peer.PairResult
	hostName  string
	origin    *dialog
}

func (m *app) startRemoteRuntime() tea.Cmd {
	var cmds []tea.Cmd
	if m.cfg != nil && m.cfg.RemoteServer.Enabled {
		cmds = append(cmds, m.syncPeerHostCmd(m.cfg.Clone()))
	}
	if m.cfg != nil && m.sendMsg != nil {
		for _, hc := range m.cfg.Hosts {
			if hc.Enabled {
				m.startRemoteHostConnector(hc)
			}
		}
	}
	return tea.Batch(cmds...)
}

func (m *app) startRemoteHostConnector(hc config.HostConfig) {
	if m.sendMsg == nil || hc.ID == "" || hc.ID == groveapp.LocalHostID {
		return
	}
	m.disconnectRemoteHost(hc.ID)

	hostCtx, cancel := context.WithCancel(m.ctx)
	m.hostCancels[hc.ID] = cancel
	m.hosts.SetStatus(hc.ID, groveapp.HostConnecting, "")
	delete(m.hostRetryInfo, hc.ID)

	send := m.sendMsg
	kind := strings.ToLower(strings.TrimSpace(hc.Kind))
	askPass := m.newRemoteAskPassHandler(hostCtx, send, hc.ID, defaultText(hc.Name, hc.ID))

	switch kind {
	case config.HostKindPeer:
		go m.runPeerConnector(hostCtx, hc, askPass, send)
	case config.HostKindSSH:
		go m.runSSHConnector(hostCtx, hc, askPass, send)
	default:
		m.hosts.SetStatus(hc.ID, groveapp.HostError, "unsupported host kind: "+hc.Kind)
	}
}

func (m *app) runPeerConnector(ctx context.Context, hc config.HostConfig, askPass remoteclient.AskPassHandler, send func(tea.Msg)) {
	_ = remoteclient.ReconnectLoop(ctx, remoteclient.ReconnectConfig{
		Connect: func(dialCtx context.Context) (*remoteclient.Session, *groveapp.Services, error) {
			store, err := peer.OpenStore(peerAuthDirOverride)
			if err != nil {
				return nil, nil, err
			}
			pc, err := peer.NewClient(store)
			if err != nil {
				return nil, nil, err
			}
			tlsConn, err := pc.Dial(dialCtx, hc.Address, hc.CertFingerprint)
			if err != nil {
				return nil, nil, err
			}
			rpcConn := rpc.NewConn(tlsConn)
			bus := eventbus.New()
			sess, svc, err := remoteclient.NewServices(rpcConn, remoteclient.ClientOptions{
				HostID:        hc.ID,
				HostName:      defaultText(hc.Name, hc.ID),
				HostKind:      groveapp.HostKindPeer,
				Address:       hc.Address,
				ClientVersion: groveSidecarVersion,
				Bus:           bus,
				AskPass:       askPass,
				OnWatcherChange: func(repoPath string) {
					send(watcherRepoMsg{hostID: hc.ID, path: repoPath})
				},
			})
			if err != nil {
				_ = rpcConn.Close()
				return nil, nil, err
			}
			return sess, svc, nil
		},
		OnConnected: func(sess *remoteclient.Session, svc *groveapp.Services) {
			meta := sess.Meta()
			send(remoteHostStateMsg{
				hostID:  hc.ID,
				status:  groveapp.HostOnline,
				meta:    &meta,
				session: sess,
				svc:     svc,
				bus:     sess.Bus(),
			})
		},
		OnDisconnected: func(err error, nextDelay time.Duration) {
			send(remoteHostStateMsg{
				hostID:  hc.ID,
				status:  groveapp.HostReconnecting,
				err:     err,
				retryIn: nextDelay,
			})
		},
	})
}

func (m *app) runSSHConnector(ctx context.Context, hc config.HostConfig, askPass remoteclient.AskPassHandler, send func(tea.Msg)) {
	send(remoteHostStateMsg{
		hostID: hc.ID,
		status: groveapp.HostBootstrapping,
	})
	prompter := &tuiSSHConsentPrompter{
		appCtx: ctx,
		done:   m.sshConsentDone,
		send:   send,
	}
	var boot *remotessh.Bootstrapper
	if m.sshBootstrapperFactory != nil {
		boot = m.sshBootstrapperFactory(hc, prompter)
	} else {
		boot = &remotessh.Bootstrapper{
			ClientVersion:  groveSidecarVersion,
			ClientProtocol: rpc.ProtocolVersion,
			Prompter:       prompter,
		}
	}
	res, err := boot.Connect(ctx, hc)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		st := groveapp.HostError
		if errors.Is(err, remotessh.ErrConsentDeclined) {
			st = groveapp.HostOffline
		}
		send(remoteHostStateMsg{
			hostID: hc.ID,
			status: st,
			err:    err,
		})
		return
	}
	rpcConn := rpc.NewConn(res.Pipe)
	bus := eventbus.New()
	sess, svc, err := remoteclient.NewServices(rpcConn, remoteclient.ClientOptions{
		HostID:        hc.ID,
		HostName:      defaultText(hc.Name, hc.ID),
		HostKind:      groveapp.HostKindSSH,
		Address:       hc.SSHTarget,
		Roots:         hc.Roots,
		ClientVersion: groveSidecarVersion,
		Bus:           bus,
		AskPass:       askPass,
		OnWatcherChange: func(repoPath string) {
			send(watcherRepoMsg{hostID: hc.ID, path: repoPath})
		},
	})
	if err != nil {
		_ = rpcConn.Close()
		send(remoteHostStateMsg{
			hostID: hc.ID,
			status: groveapp.HostError,
			err:    err,
		})
		return
	}
	meta := sess.Meta()
	send(remoteHostStateMsg{
		hostID:            hc.ID,
		status:            groveapp.HostOnline,
		meta:              &meta,
		session:           sess,
		svc:               svc,
		bus:               bus,
		rememberAutoStart: res.RememberAutoStart,
	})
	select {
	case <-sess.Done():
		if ctx.Err() != nil {
			return
		}
		send(remoteHostStateMsg{
			hostID: hc.ID,
			status: groveapp.HostError,
			err:    sess.Err(),
		})
	case <-ctx.Done():
		_ = sess.Close()
	}
}

func (m *app) disconnectRemoteHost(hostID string) {
	if cancel, ok := m.hostCancels[hostID]; ok {
		cancel()
		delete(m.hostCancels, hostID)
	}
	if sess, ok := m.hostSessions[hostID]; ok {
		if sess != nil {
			_ = sess.Close()
		}
		delete(m.hostSessions, hostID)
	}
	delete(m.hostBuses, hostID)
	if m.hosts != nil {
		m.hosts.Update(hostID, func(s *groveapp.HostSession) {
			s.Services = nil
			s.Status = groveapp.HostOffline
		})
	}
}

func (m *app) stopAllRemote() {
	m.closeSSHConsent()
	for id := range m.hostCancels {
		m.disconnectRemoteHost(id)
	}
	if m.peerHost != nil {
		_ = m.peerHost.Close()
		m.peerHost = nil
	}
}

func (m *app) applyRemoteHostState(msg remoteHostStateMsg) tea.Cmd {
	if m.hosts == nil {
		return nil
	}
	var cmds []tea.Cmd
	if msg.status == groveapp.HostOnline {
		delete(m.hostRetryInfo, msg.hostID)
		if old := m.hostSessions[msg.hostID]; old != nil && old != msg.session {
			_ = old.Close()
		}
		m.hostSessions[msg.hostID] = msg.session
		if msg.bus != nil {
			m.hostBuses[msg.hostID] = msg.bus
		}
		m.hosts.Update(msg.hostID, func(s *groveapp.HostSession) {
			if msg.meta != nil {
				s.Meta = *msg.meta
			}
			s.Status = groveapp.HostOnline
			s.LastError = ""
			s.Services = msg.svc
		})
		if msg.rememberAutoStart && m.cfg != nil {
			next := m.cfg.Clone()
			for i := range next.Hosts {
				if next.Hosts[i].ID == msg.hostID && !next.Hosts[i].AllowAutoStart {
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
					break
				}
			}
		}
		cmds = append(cmds, m.refreshHost(msg.hostID))
	} else {
		if msg.status == groveapp.HostReconnecting && msg.retryIn > 0 {
			m.hostRetryInfo[msg.hostID] = fmt.Sprintf("retrying in %ds…", max(1, int(msg.retryIn.Round(time.Second).Seconds())))
		} else {
			delete(m.hostRetryInfo, msg.hostID)
		}
		errText := ""
		if msg.err != nil {
			errText = msg.err.Error()
		}
		m.hosts.Update(msg.hostID, func(s *groveapp.HostSession) {
			s.Status = msg.status
			s.LastError = errText
			if msg.status != groveapp.HostOnline {
				s.Services = nil
			}
		})
	}
	m.rebuildRows()
	return tea.Batch(cmds...)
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
		ctx, ws := m.ctx, m.svc.Workspace
		return func() tea.Msg {
			repos, err := ws.ScanAll(ctx)
			return scanMsg{repos, err}
		}
	}
	svc := m.servicesForHost(hid)
	if svc == nil || svc.Workspace == nil {
		return m.reconnectHost(hid)
	}
	ctx, ws := m.ctx, svc.Workspace
	return func() tea.Msg {
		repos, err := ws.ScanAll(ctx)
		return remoteScanMsg{hostID: hid, repos: repos, err: err}
	}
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
		m.setNotice(defaultText(hc.Name, hc.ID)+" is disabled — enable it in Settings → Remote", nil)
		return nil
	}
	if m.sendMsg == nil {
		m.hosts.SetStatus(hid, groveapp.HostConnecting, "")
		m.rebuildRows()
		return nil
	}
	m.startRemoteHostConnector(hc)
	m.rebuildRows()
	m.setNotice("Reconnecting to "+defaultText(hc.Name, hc.ID)+"…", nil)
	return nil
}

func (m *app) hostStatusText(s *groveapp.HostSession) string {
	if s == nil {
		return ""
	}
	switch s.Status {
	case groveapp.HostConnecting:
		return "Connecting…"
	case groveapp.HostBootstrapping:
		return "Probing Linux server…"
	case groveapp.HostReconnecting:
		if info := m.hostRetryInfo[s.Meta.ID]; info != "" {
			return "Connection lost · " + info + "  [R] Retry"
		}
		return "Reconnecting…  [R] Retry"
	case groveapp.HostOffline:
		return "Offline · [R] Connect"
	case groveapp.HostError:
		if s.LastError != "" {
			return terminalText(s.LastError) + "  [R] Retry"
		}
		return "Connection error · [R] Retry"
	default:
		return ""
	}
}

func (m *app) peerActiveClientCount() int {
	if m.peerHost != nil {
		return len(m.peerHost.ActiveClients())
	}
	return m.peerClientsOverride
}

func (m *app) ensurePeerHost() (*remoteserver.PeerHost, error) {
	if m.peerHost != nil {
		return m.peerHost, nil
	}
	store, err := peer.OpenStore(peerAuthDirOverride)
	if err != nil {
		return nil, err
	}
	host, err := remoteserver.NewPeerHost(remoteserver.PeerHostConfig{
		Config:     m.cfg,
		Store:      store,
		Services:   m.svc,
		Bus:        m.bus,
		ServerName: localHostDisplayName(),
		Version:    groveSidecarVersion,
	})
	if err != nil {
		return nil, err
	}
	m.peerHost = host
	return host, nil
}

func (m *app) syncPeerHostCmd(cfg config.Config) tea.Cmd {
	return func() tea.Msg {
		if !cfg.RemoteServer.Enabled {
			if m.peerHost != nil {
				if err := m.peerHost.Stop(); err != nil {
					return peerActionMsg{err: err}
				}
			}
			return peerActionMsg{status: "Remote access server stopped"}
		}
		host, err := m.ensurePeerHost()
		if err != nil {
			return peerActionMsg{err: err}
		}
		_ = host.UpdateRoots(cfg.Roots)
		addrs := cfg.RemoteServer.ListenAddrs
		port := cfg.RemoteServer.Port
		if port <= 0 {
			port = config.DefaultRemoteServerPort
		}
		if len(addrs) == 0 {
			return peerActionMsg{err: errors.New("select at least one listen address in Settings → Remote")}
		}
		statuses, err := host.Reconfigure(addrs, port)
		if err != nil {
			return peerActionMsg{err: err}
		}
		active := 0
		for _, st := range statuses {
			if st.Active {
				active++
			}
		}
		return peerActionMsg{
			notice: fmt.Sprintf("Peer server listening on %d address(es)", active),
			status: fmt.Sprintf("Listening on %d address(es)", active),
		}
	}
}

func (m *app) applyRemoteConfigChanges(old, next *config.Config) tea.Cmd {
	var cmds []tea.Cmd
	if old == nil || !reflect.DeepEqual(old.RemoteServer, next.RemoteServer) || !slices.Equal(old.Roots, next.Roots) {
		if next.RemoteServer.Enabled || (old != nil && old.RemoteServer.Enabled) {
			cmds = append(cmds, m.syncPeerHostCmd(next.Clone()))
		}
	}
	if old == nil || !reflect.DeepEqual(old.Hosts, next.Hosts) {
		m.syncConfiguredHosts()
		if m.sendMsg != nil {
			oldByID := make(map[string]config.HostConfig)
			if old != nil {
				for _, h := range old.Hosts {
					oldByID[h.ID] = h
				}
			}
			for _, h := range next.Hosts {
				prev, existed := oldByID[h.ID]
				if !h.Enabled {
					m.disconnectRemoteHost(h.ID)
				} else if !existed || !reflect.DeepEqual(prev, h) {
					m.startRemoteHostConnector(h)
				}
			}
		}
		m.rebuildRows()
		m.syncActive()
	}
	return tea.Batch(cmds...)
}

// ── Remote AskPass bridge ─────────────────────────────────────────────────────

func (m *app) newRemoteAskPassHandler(hostCtx context.Context, send func(tea.Msg), hostID, hostName string) remoteclient.AskPassHandler {
	done := m.askPassDone
	return func(reqCtx context.Context, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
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
		send(askPassPromptMsg{
			ctx:      reqCtx,
			req:      req,
			reply:    reply,
			hostID:   hostID,
			hostName: hostName,
			action:   hostAction,
		})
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
	if scanFn == nil {
		scanFn = netscan.Scan
	}
	return func() tea.Msg {
		ifaces, err := scanFn()
		return remoteNetscanMsg{ifaces: ifaces, err: err}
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
}

func (m *app) applyPeerAction(msg peerActionMsg) tea.Cmd {
	if m.remoteSettings == nil {
		m.remoteSettings = &remoteSettingsState{}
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
	if msg.paired != nil {
		if msg.origin != nil && m.dialog == msg.origin {
			m.dialog = msg.origin.parent
		}
		if m.dialog != nil && m.dialog.kind == "settings" && m.dialog.settings != nil {
			s := m.dialog.settings
			name := strings.TrimSpace(msg.hostName)
			if name == "" {
				name = defaultText(msg.paired.ServerName, msg.paired.Address)
			}
			id := uniqueHostID(name, s.next.Hosts)
			s.next.Hosts = append(s.next.Hosts, config.HostConfig{
				ID:              id,
				Name:            name,
				Kind:            config.HostKindPeer,
				Enabled:         true,
				Address:         msg.paired.Address,
				CertFingerprint: msg.paired.ServerFingerprint,
			})
			m.remoteSettings.statusMsg = "Paired with " + name + " — press Ctrl+S to save & connect"
			m.remoteSettings.statusErr = false
		}
	}
	if msg.inviteURI != "" {
		return m.copyText(msg.inviteURI, "pairing invite")
	}
	return nil
}

func uniqueHostID(name string, existing []config.HostConfig) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == ' ' || r == '.':
			if b.Len() > 0 && b.String()[b.Len()-1] != '-' {
				b.WriteByte('-')
			}
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" || base == groveapp.LocalHostID {
		base = "remote-host"
	}
	taken := func(id string) bool {
		if id == groveapp.LocalHostID {
			return true
		}
		return slices.ContainsFunc(existing, func(h config.HostConfig) bool { return h.ID == id })
	}
	if !taken(base) {
		return base
	}
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if !taken(cand) {
			return cand
		}
	}
	return base + "-x"
}

func listenAddrMatchesIP(entry, ip string) bool {
	trimmed := strings.TrimSpace(entry)
	if trimmed == ip {
		return true
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil && host == ip {
		return true
	}
	return false
}

func (m *app) remoteSettingsFields(d *dialog, s *settingsState) []settingField {
	c := &s.next
	if c.RemoteServer.Port <= 0 {
		c.RemoteServer.Port = config.DefaultRemoteServerPort
	}
	if m.remoteSettings == nil {
		m.remoteSettings = &remoteSettingsState{}
	}

	var peerStatus remoteserver.PeerHostStatus
	if m.peerHost != nil {
		peerStatus = m.peerHost.Status()
	}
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

	fields := []settingField{
		{
			label:   "Allow remote connections",
			value:   strconv.FormatBool(c.RemoteServer.Enabled),
			choices: []string{"false", "true"},
			set: func(v string) error {
				c.RemoteServer.Enabled = v == "true"
				return nil
			},
		},
		{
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
		},
	}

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
			return listenAddrMatchesIP(a, iface.IP)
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
					return listenAddrMatchesIP(a, iface.IP)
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
		label: "Generate pairing invite",
		value: inviteVal,
		action: func() tea.Cmd {
			return m.generatePairingInviteCmd(s)
		},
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
					if m.peerHost != nil {
						m.peerHost.CancelPairingWindow()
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
				return func() tea.Msg {
					if m.peerHost == nil {
						return peerActionMsg{err: errors.New("peer server not initialized")}
					}
					if err := m.peerHost.RevokeClient(tc.Fingerprint); err != nil {
						return peerActionMsg{err: err}
					}
					return peerActionMsg{
						notice: "Revoked " + defaultText(tc.Name, tc.Fingerprint),
						status: "Revoked device " + defaultText(tc.Name, tc.Fingerprint),
					}
				}
			},
		})
	}

	// Remote Computers section.
	fields = append(fields,
		settingField{
			label:  "+ Add Peer computer…",
			value:  "grove-pair://",
			action: func() tea.Cmd { m.openAddPeerHostDialog(d, s); return nil },
		},
		settingField{
			label:  "+ Add Linux SSH host…",
			value:  "ssh",
			action: func() tea.Cmd { m.openAddSSHHostDialog(d, s); return nil },
		},
	)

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
			if m.hosts != nil {
				if hs, ok := m.hosts.Get(hc.ID); ok {
					stateStr = string(hs.Status)
				}
			}
		}
		fields = append(fields, settingField{
			label:  fmt.Sprintf("[%s] %s", tag, defaultText(hc.Name, hc.ID)),
			value:  stateStr,
			action: func() tea.Cmd { m.openRemoteHostActions(d, s, idx); return nil },
		})
	}

	return fields
}

func (m *app) generatePairingInviteCmd(s *settingsState) tea.Cmd {
	c := s.next
	if m.peerHost == nil || !m.peerHost.Status().Running {
		return func() tea.Msg {
			return peerActionMsg{err: errors.New("enable remote access and press Ctrl+S to start listening before generating an invite")}
		}
	}
	st := m.peerHost.Status()
	inviteAddr := ""
	for _, bs := range st.BindStatuses {
		if bs.Active && bs.Address != "" {
			inviteAddr = bs.Address
			break
		}
	}
	if inviteAddr == "" && len(c.RemoteServer.ListenAddrs) > 0 {
		port := c.RemoteServer.Port
		if port <= 0 {
			port = config.DefaultRemoteServerPort
		}
		if hp, _, err := netscan.ParseBindAddress(c.RemoteServer.ListenAddrs[0], port); err == nil {
			inviteAddr = hp
		}
	}
	if inviteAddr == "" {
		return func() tea.Msg {
			return peerActionMsg{err: errors.New("no active listen address available for pairing invite")}
		}
	}
	return func() tea.Msg {
		pw, err := m.peerHost.OpenPairingWindow(inviteAddr, peer.DefaultPairingTTL)
		if err != nil {
			return peerActionMsg{err: err}
		}
		return peerActionMsg{
			notice:    "Pairing invite generated (120s)",
			status:    "Pairing invite active for 120s — copied to clipboard",
			inviteURI: pw.InviteURI,
			expiresAt: pw.ExpiresAt,
		}
	}
}

func (m *app) openAddPeerHostDialog(parent *dialog, s *settingsState) {
	child := &dialog{
		kind:        "fields",
		title:       "Add Peer Computer",
		description: "Paste the grove-pair:// invite string generated on the other computer.",
		parent:      parent,
		fields: []inputField{
			{label: "Pairing Invite"},
			{label: "Display Name (opt.)"},
		},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if !c.require(0) {
			return nil
		}
		inviteURI := c.value(0)
		if _, err := peer.ParseInvite(inviteURI); err != nil {
			c.err = err
			return nil
		}
		displayName := c.value(1)
		ctx := m.ctx
		return func() tea.Msg {
			store, err := peer.OpenStore(peerAuthDirOverride)
			if err != nil {
				return peerActionMsg{origin: c, err: err}
			}
			pc, err := peer.NewClient(store)
			if err != nil {
				return peerActionMsg{origin: c, err: err}
			}
			res, err := pc.Pair(ctx, inviteURI, localHostDisplayName())
			if err != nil {
				return peerActionMsg{origin: c, err: err}
			}
			return peerActionMsg{
				origin:   c,
				notice:   "Paired with " + defaultText(displayName, res.ServerName),
				paired:   &res,
				hostName: displayName,
			}
		}
	}
	m.dialog = child
}

func (m *app) openAddSSHHostDialog(parent *dialog, s *settingsState) {
	child := &dialog{
		kind:        "fields",
		title:       "Add Linux SSH Host",
		description: "Connect to a Linux server over OpenSSH. Binary upload & service start require confirmation.",
		parent:      parent,
		fields: []inputField{
			{label: "Display Name"},
			{label: "SSH Target"},
			{label: "Roots (comma-sep)"},
			{label: "Remote Bin (opt.)"},
		},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if !c.require(1) {
			return nil
		}
		target := c.value(1)
		name := defaultText(c.value(0), target)
		hc := config.HostConfig{
			ID:        uniqueHostID(name, s.next.Hosts),
			Name:      name,
			Kind:      config.HostKindSSH,
			Enabled:   true,
			SSHTarget: target,
			Roots:     csvValues(c.value(2)),
			RemoteBin: c.value(3),
		}
		if err := remotessh.ValidateHostConfig(hc); err != nil {
			c.err = err
			return nil
		}
		s.next.Hosts = append(s.next.Hosts, hc)
		if m.remoteSettings != nil {
			m.remoteSettings.statusMsg = "Added SSH host " + name + " — press Ctrl+S to save & connect"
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
	toggleLabel := "Disable host"
	if !hc.Enabled {
		toggleLabel = "Enable host"
	}
	options := []string{toggleLabel, "Reconnect now", "Remove host"}
	m.dialog = &dialog{
		kind:   "settings-app",
		title:  defaultText(hc.Name, hc.ID),
		parent: parent,
		paths:  options,
		submit: func(picker *dialog) tea.Cmd {
			m.dialog = parent
			if idx >= len(s.next.Hosts) {
				return nil
			}
			switch picker.index {
			case 0:
				s.next.Hosts[idx].Enabled = !s.next.Hosts[idx].Enabled
			case 1:
				return m.reconnectHost(s.next.Hosts[idx].ID)
			case 2:
				removed := s.next.Hosts[idx].Name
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
	if m.peerHost != nil {
		ps := m.peerHost.Status()
		if ps.Running {
			desc := fmt.Sprintf("Listening (%d addr · %d connected) · %s",
				len(ps.BindStatuses), len(ps.ActiveClients), peer.ShortFingerprint(ps.ServerFP))
			lines = append(lines, st.HealthOK.Render(clip("● "+desc, w)))
		} else {
			lines = append(lines, st.Muted.Render(clip("○ Peer server off · "+peer.ShortFingerprint(ps.ServerFP), w)))
		}
		if ps.Pairing.Active {
			for _, line := range wrapText(terminalText(ps.Pairing.InviteURI), w) {
				lines = append(lines, st.Brand.Render(line))
			}
		}
	} else {
		lines = append(lines, st.Muted.Render("○ Peer server off"))
	}
	// Warn if any configured listen address is a wildcard bind.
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
}

func (p *tuiSSHConsentPrompter) ConfirmUpload(ctx context.Context, req remotessh.UploadConsentRequest) (bool, error) {
	if p == nil || p.send == nil {
		return false, remotessh.ErrConsentRequired
	}
	reply := make(chan bool, 1)
	p.send(sshConsentPromptMsg{ctx: ctx, kind: sshConsentUpload, upload: req, uploadReply: reply})
	select {
	case ok := <-reply:
		return ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	case <-p.appCtx.Done():
		return false, p.appCtx.Err()
	case <-p.done:
		return false, remotessh.ErrConsentDeclined
	}
}

func (p *tuiSSHConsentPrompter) ConfirmStart(ctx context.Context, req remotessh.StartConsentRequest) (remotessh.StartConsentDecision, error) {
	if p == nil || p.send == nil {
		return remotessh.StartConsentDecision{}, remotessh.ErrConsentRequired
	}
	reply := make(chan remotessh.StartConsentDecision, 1)
	p.send(sshConsentPromptMsg{ctx: ctx, kind: sshConsentStart, start: req, startReply: reply})
	select {
	case dec := <-reply:
		return dec, nil
	case <-ctx.Done():
		return remotessh.StartConsentDecision{}, ctx.Err()
	case <-p.appCtx.Done():
		return remotessh.StartConsentDecision{}, p.appCtx.Err()
	case <-p.done:
		return remotessh.StartConsentDecision{}, remotessh.ErrConsentDeclined
	}
}

func (p *tuiSSHConsentPrompter) ConfirmUpgrade(ctx context.Context, req remotessh.UpgradeConsentRequest) (remotessh.UpgradeDecision, error) {
	if p == nil || p.send == nil {
		return remotessh.UpgradeDecisionCancel, remotessh.ErrConsentRequired
	}
	reply := make(chan remotessh.UpgradeDecision, 1)
	p.send(sshConsentPromptMsg{ctx: ctx, kind: sshConsentUpgrade, upgrade: req, upgradeReply: reply})
	select {
	case dec := <-reply:
		return dec, nil
	case <-ctx.Done():
		return remotessh.UpgradeDecisionCancel, ctx.Err()
	case <-p.appCtx.Done():
		return remotessh.UpgradeDecisionCancel, p.appCtx.Err()
	case <-p.done:
		return remotessh.UpgradeDecisionCancel, remotessh.ErrConsentDeclined
	}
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

func cancelSSHConsentMsg(msg sshConsentPromptMsg) {
	if msg.uploadReply != nil {
		select {
		case msg.uploadReply <- false:
		default:
		}
	}
	if msg.startReply != nil {
		select {
		case msg.startReply <- remotessh.StartConsentDecision{Allowed: false}:
		default:
		}
	}
	if msg.upgradeReply != nil {
		select {
		case msg.upgradeReply <- remotessh.UpgradeDecisionCancel:
		default:
		}
	}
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
		if d.sshConsent != nil {
			c := d.sshConsent
			cancelSSHConsentMsg(sshConsentPromptMsg{
				uploadReply:  c.uploadReply,
				startReply:   c.startReply,
				upgradeReply: c.upgradeReply,
			})
			c.uploadReply, c.startReply, c.upgradeReply = nil, nil, nil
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
			if c.uploadReply != nil {
				select {
				case c.uploadReply <- true:
				default:
				}
				c.uploadReply = nil
			}
			m.popNextSSHConsent(d.parent)
		case "y":
			if c.upload.ManualCommand != "" {
				return m.copyText(c.upload.ManualCommand, "manual install command")
			}
		case "esc", "c", "C":
			if c.uploadReply != nil {
				select {
				case c.uploadReply <- false:
				default:
				}
				c.uploadReply = nil
			}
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
			dec := remotessh.StartConsentDecision{Allowed: true, Remember: d.checked(0)}
			if c.startReply != nil {
				select {
				case c.startReply <- dec:
				default:
				}
				c.startReply = nil
			}
			m.popNextSSHConsent(d.parent)
		case "esc":
			if c.startReply != nil {
				select {
				case c.startReply <- remotessh.StartConsentDecision{Allowed: false}:
				default:
				}
				c.startReply = nil
			}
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
			if c.upgradeReply != nil {
				select {
				case c.upgradeReply <- dec:
				default:
				}
				c.upgradeReply = nil
			}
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
			s.HealthOK.Render("✓ Ed25519 signature verified before writing"),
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
	for _, repo := range m.hostReposSlice(hostID) {
		if m.matchesFiltersForHost(meta, repo) {
			total++
			if isDirty(repo) {
				dirty++
			}
		}
	}
	return total, dirty
}

func (m *app) renderHostRow(row repoRow, selected bool, width int) string {
	rs, marker := rowStyle(m.styles, selected, m.focus == paneWorkspaces)
	sp := rs.RowSpace.Render(" ")
	hid := row.effectiveHostID()
	sess, _ := m.hosts.Get(hid)

	fold := GlyphFoldOpen
	if m.hostFolded[hid] {
		fold = GlyphFoldClosed
	}

	var statusDot string
	status := groveapp.HostOnline
	if sess != nil {
		status = sess.Status
	}
	switch status {
	case groveapp.HostOnline:
		statusDot = rs.HealthOK.Render("●")
	case groveapp.HostConnecting, groveapp.HostBootstrapping, groveapp.HostReconnecting:
		statusDot = rs.HealthWarn.Render("◌")
	case groveapp.HostError:
		statusDot = rs.HealthErr.Render("×")
	default:
		statusDot = rs.Muted.Render("○")
	}

	name := rs.RepoName.Render(terminalText(m.hostDisplayName(hid)))
	var rightParts []string
	if sess != nil && sess.IsVersionBehind(groveSidecarVersion) {
		if tag := shortVersionTag(sess.Meta.Version); tag != "" {
			rightParts = append(rightParts, rs.HealthWarn.Render(tag))
		}
	}
	switch status {
	case groveapp.HostConnecting, groveapp.HostBootstrapping, groveapp.HostReconnecting:
		rightParts = append(rightParts, rs.HealthWarn.Render("⟳"))
	default:
		total, dirty := m.hostRepoCounts(hid)
		if m.hostFolded[hid] && dirty > 0 {
			rightParts = append(rightParts, rs.Muted.Render(fmt.Sprintf("(%d·", total))+rs.UnstagedCount.Render(fmt.Sprintf("%d", dirty))+rs.Muted.Render(")"))
		} else {
			rightParts = append(rightParts, rs.Muted.Render(fmt.Sprintf("(%d)", total)))
		}
	}

	left := marker + rs.FoldGlyph.Render(fold) + sp + statusDot + sp + name
	right := strings.Join(rightParts, sp)
	return alignStyled(left, right, width, rs.RowSpace)
}

func (m *app) renderHostStatusRow(row repoRow, selected bool, width int) string {
	rs, marker := rowStyle(m.styles, selected, m.focus == paneWorkspaces)
	hid := row.effectiveHostID()
	st := rs.Muted
	if sess, ok := m.hosts.Get(hid); ok {
		switch sess.Status {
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
	return lipgloss.NewStyle().Foreground(tuiAccent).Render("[" + terminalText(m.hostDisplayName(hostID)) + "]")
}
