package runtime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/remote/client"
	"grove/internal/remote/netscan"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

// RescanInterfaces inspects active local network interfaces for Peer server binding.
func (m *Manager) RescanInterfaces() ([]netscan.LocalInterface, error) {
	return netscan.Scan()
}

// PeerServerStatus returns the current status of the embedded PeerHost (or store metadata when stopped).
func (m *Manager) PeerServerStatus() server.PeerHostStatus {
	if m.remoteOnly {
		return server.PeerHostStatus{}
	}
	m.mu.RLock()
	ph := m.peerHost
	m.mu.RUnlock()
	if ph != nil {
		return ph.Status()
	}
	store, _, err := m.ensurePeerStore()
	if err != nil {
		return server.PeerHostStatus{}
	}
	fp, _ := store.ServerFingerprint()
	return server.PeerHostStatus{
		ServerFP:       fp,
		TrustedClients: store.ListTrusted(),
	}
}

// SetPeerServerEnabled starts or stops the embedded PeerHost server and emits OnPeerServerChanged.
func (m *Manager) SetPeerServerEnabled(enabled bool, port int, listenAddrs []string) (server.PeerHostStatus, error) {
	if m.remoteOnly {
		return server.PeerHostStatus{}, errPeerOnly
	}
	if !enabled {
		m.mu.Lock()
		m.cfg.RemoteServer.Enabled = false
		if port > 0 && port <= 65535 {
			m.cfg.RemoteServer.Port = port
		}
		if listenAddrs != nil {
			m.cfg.RemoteServer.ListenAddrs = slices.Clone(listenAddrs)
		}
		m.mu.Unlock()
		return m.stopPeerServer(true)
	}
	return m.startOrReconfigurePeerServer(port, listenAddrs, true)
}

// ReconfigurePeerServer validates and updates listen addresses and port on the embedded PeerHost.
func (m *Manager) ReconfigurePeerServer(port int, listenAddrs []string) (server.PeerHostStatus, error) {
	if m.remoteOnly {
		return server.PeerHostStatus{}, errPeerOnly
	}
	if port < 0 || port > 65535 {
		return m.PeerServerStatus(), errors.New("port must be between 1 and 65535")
	}
	defaultPort := port
	if defaultPort == 0 {
		defaultPort = config.DefaultRemoteServerPort
	}
	cleaned, err := cleanBindAddresses(listenAddrs, defaultPort)
	if err != nil {
		return m.PeerServerStatus(), err
	}

	m.mu.Lock()
	m.cfg.RemoteServer.Port = defaultPort
	m.cfg.RemoteServer.ListenAddrs = slices.Clone(cleaned)
	enabled := m.cfg.RemoteServer.Enabled
	ph := m.peerHost
	m.mu.Unlock()

	shouldRun := enabled || (ph != nil && ph.Status().Running)

	if !shouldRun {
		st := m.PeerServerStatus()
		m.notifyPeerServerChanged(st)
		return st, nil
	}
	return m.startOrReconfigurePeerServer(port, cleaned, true)
}

// GeneratePairingInvite opens a single-use pairing window on the running PeerHost.
func (m *Manager) GeneratePairingInvite(addr string, ttl time.Duration) (peer.PairingWindowState, error) {
	m.mu.RLock()
	ph := m.peerHost
	defaultPort := cmp.Or(m.cfg.RemoteServer.Port, config.DefaultRemoteServerPort)
	m.mu.RUnlock()

	if ph == nil {
		return peer.PairingWindowState{}, errors.New("peer server is not running")
	}
	st := ph.Status()
	if !st.Running {
		return peer.PairingWindowState{}, errors.New("peer server is not running")
	}

	inviteAddr, err := resolveInviteAddress(addr, defaultPort, st.BindStatuses)
	if err != nil {
		return peer.PairingWindowState{}, err
	}
	if ttl <= 0 {
		ttl = peer.DefaultPairingTTL
	}
	pw, err := ph.OpenPairingWindow(inviteAddr, ttl)
	if err != nil {
		return peer.PairingWindowState{}, err
	}
	nextStatus := ph.Status()
	nextStatus.Pairing = pw
	m.notifyPeerServerChanged(nextStatus)
	return pw, nil
}

// CancelPairingInvite immediately closes and wipes any active pairing window.
func (m *Manager) CancelPairingInvite() server.PeerHostStatus {
	m.mu.RLock()
	ph := m.peerHost
	m.mu.RUnlock()
	if ph != nil {
		ph.CancelPairingWindow()
	}
	st := m.PeerServerStatus()
	m.notifyPeerServerChanged(st)
	return st
}

// RevokePairedClient revokes fingerprint from the trust store and immediately disconnects live sessions.
func (m *Manager) RevokePairedClient(fingerprint string) (server.PeerHostStatus, error) {
	if m.remoteOnly {
		return server.PeerHostStatus{}, errPeerOnly
	}
	m.peerOpMu.Lock()
	m.mu.RLock()
	ph := m.peerHost
	m.mu.RUnlock()

	var err error
	if ph != nil {
		err = ph.RevokeClient(fingerprint)
	} else if store, _, storeErr := m.ensurePeerStore(); storeErr == nil {
		err = store.Revoke(fingerprint)
	} else {
		err = storeErr
	}
	st := m.PeerServerStatus()
	m.peerOpMu.Unlock()

	if err == nil {
		m.notifyPeerServerChanged(st)
	}
	return st, err
}

var ErrClientIdentity = peer.ErrClientIdentity

// PairPeer parses inviteURI, verifies the remote server's TLS certificate fingerprint before
// sending the one-time secret, and returns a ready-to-save HostConfig with no secret material.
func (m *Manager) PairPeer(ctx context.Context, inviteURI, displayName string, existing []config.HostConfig) (config.HostConfig, error) {
	m.mu.RLock()
	blocked := m.paused || m.closed
	m.mu.RUnlock()
	if blocked {
		return config.HostConfig{}, context.Canceled
	}
	parsed, err := peer.ParseInvite(inviteURI)
	if err != nil {
		return config.HostConfig{}, err
	}
	_, cl, err := m.ensurePeerStore()
	if err != nil {
		return config.HostConfig{}, err
	}
	if ctx == nil {
		ctx = m.ctx
	}
	res, err := cl.Pair(ctx, inviteURI, LocalHostDisplayName())
	if err != nil {
		return config.HostConfig{}, err
	}

	name := strings.TrimSpace(displayName)
	if name == "" {
		name = cmp.Or(strings.TrimSpace(res.ServerName), parsed.Address)
	}
	if existing == nil {
		m.mu.RLock()
		existing = slices.Clone(m.cfg.Hosts)
		m.mu.RUnlock()
	}
	id := GenerateHostID(name, existing)
	return config.HostConfig{
		ID:              id,
		Name:            name,
		Kind:            config.HostKindPeer,
		Enabled:         true,
		Address:         res.Address,
		CertFingerprint: res.ServerFingerprint,
	}, nil
}

// ── Internal PeerHost & Peer Connector Implementation ────────────────────────

func (m *Manager) ensurePeerStore() (*peer.Store, *peer.Client, error) {
	m.peerStoreMu.Lock()
	defer m.peerStoreMu.Unlock()

	if m.peerStore != nil && m.peerClient != nil {
		return m.peerStore, m.peerClient, nil
	}
	if m.remoteOnly && !filepath.IsAbs(m.authStoreDir) {
		return nil, nil, errors.New("absolute peer store directory required")
	}
	store, err := peer.OpenStoreWithKeys(m.authStoreDir, m.clientKeys)
	if err != nil {
		return nil, nil, err
	}
	cl, err := peer.NewClient(store)
	if err != nil {
		return nil, nil, err
	}
	m.peerStore = store
	m.peerClient = cl
	return store, cl, nil
}

func (m *Manager) ensurePeerHost() (*server.PeerHost, error) {
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return nil, context.Canceled
	}
	if m.peerHost != nil {
		ph := m.peerHost
		m.mu.RUnlock()
		return ph, nil
	}
	cfg := m.cfg.Clone()
	localSvcs := m.localServices
	localBus := m.localBus
	watcher := m.localWatcher
	m.mu.RUnlock()

	store, _, err := m.ensurePeerStore()
	if err != nil {
		return nil, err
	}

	var fallbackAskPass gitexec.AskPassHandler
	if m.callbacks.AskPass != nil {
		cb := m.callbacks.AskPass
		fallbackAskPass = func(ctx context.Context, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
			return cb(ctx, app.LocalHostID, LocalHostDisplayName(), "", req)
		}
	}

	ph, err := server.NewPeerHost(server.PeerHostConfig{
		Config:          &cfg,
		Store:           store,
		Services:        localSvcs,
		Bus:             localBus,
		Watcher:         watcher,
		ServerName:      LocalHostDisplayName(),
		Version:         m.clientVersion,
		FallbackAskPass: fallbackAskPass,
		RelayProvider:   m,
	})
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = ph.Close()
		return nil, context.Canceled
	}
	if m.peerHost != nil {
		existing := m.peerHost
		m.mu.Unlock()
		_ = ph.Close()
		return existing, nil
	}
	m.peerHost = ph
	m.mu.Unlock()
	return ph, nil
}

func (m *Manager) startOrReconfigurePeerServer(port int, listenAddrs []string, updateConfig bool) (server.PeerHostStatus, error) {
	m.peerOpMu.Lock()
	if port < 0 || port > 65535 {
		st := m.PeerServerStatus()
		m.peerOpMu.Unlock()
		return st, errors.New("port must be between 1 and 65535")
	}
	defaultPort := port
	if defaultPort == 0 {
		defaultPort = config.DefaultRemoteServerPort
	}
	cleaned, err := cleanBindAddresses(listenAddrs, defaultPort)
	if err != nil {
		st := m.PeerServerStatus()
		m.peerOpMu.Unlock()
		return st, err
	}
	if len(cleaned) == 0 {
		if ifaces, scanErr := netscan.Scan(); scanErr == nil && len(ifaces) > 0 {
			cleaned = []string{ifaces[0].IP}
		}
	}
	if len(cleaned) == 0 {
		st := m.PeerServerStatus()
		m.peerOpMu.Unlock()
		return st, errors.New("select at least one local listen address before enabling remote access")
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.peerOpMu.Unlock()
		return server.PeerHostStatus{}, context.Canceled
	}
	if updateConfig {
		m.cfg.RemoteServer.Enabled = true
		m.cfg.RemoteServer.Port = defaultPort
		m.cfg.RemoteServer.ListenAddrs = slices.Clone(cleaned)
	}
	roots := slices.Clone(m.cfg.Roots)
	m.mu.Unlock()

	ph, err := m.ensurePeerHost()
	if err != nil {
		st := m.PeerServerStatus()
		m.peerOpMu.Unlock()
		return st, err
	}
	_ = ph.UpdateRoots(roots)

	statuses, startErr := ph.Reconfigure(cleaned, defaultPort)
	st := ph.Status()
	st.BindStatuses = statuses
	if startErr == nil {
		m.startPeerStatusPoller(st)
	} else {
		m.stopPeerStatusPoller()
	}
	m.peerOpMu.Unlock()

	m.notifyPeerServerChanged(st)
	return st, startErr
}

func (m *Manager) stopPeerServer(notify bool) (server.PeerHostStatus, error) {
	m.peerOpMu.Lock()
	m.stopPeerStatusPoller()

	m.mu.RLock()
	ph := m.peerHost
	m.mu.RUnlock()

	var stopErr error
	if ph != nil {
		stopErr = ph.Stop()
	}
	st := m.PeerServerStatus()
	m.peerOpMu.Unlock()

	if notify {
		m.notifyPeerServerChanged(st)
	}
	return st, stopErr
}

func (m *Manager) startPeerStatusPoller(initial server.PeerHostStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.peerPollCancel != nil {
		return
	}
	pollCtx, cancel := context.WithCancel(m.ctx)
	m.peerPollGen++
	gen := m.peerPollGen
	m.peerPollCancel = cancel
	interval := m.peerPollInterval

	m.goLocked(func() {
		defer func() {
			m.mu.Lock()
			if m.peerPollGen == gen {
				m.peerPollCancel = nil
			}
			m.mu.Unlock()
		}()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		last := initial
		for {
			select {
			case <-pollCtx.Done():
				return
			case <-ticker.C:
				m.mu.RLock()
				ph := m.peerHost
				m.mu.RUnlock()
				if ph == nil {
					return
				}
				cur := ph.Status()
				if cur.Pairing.Active || !peerHostStatusEqual(last, cur) {
					last = cur
					m.notifyPeerServerChanged(cur)
				}
				if !cur.Running {
					return
				}
			}
		}
	})
}

func (m *Manager) stopPeerStatusPoller() {
	m.mu.Lock()
	if m.peerPollCancel != nil {
		m.peerPollCancel()
		m.peerPollCancel = nil
	}
	m.mu.Unlock()
}

func (m *Manager) runPeerHostLoop(ctx context.Context, rt *hostRuntime, hc config.HostConfig) {
	_, cl, err := m.ensurePeerStore()
	if err != nil {
		m.setRemoteHostStatusIfCurrent(hc.ID, rt, app.HostError, err.Error(), 0)
		return
	}

	_ = client.ReconnectLoop(ctx, client.ReconnectConfig{
		Connect: func(dialCtx context.Context) (*client.Session, *app.Services, error) {
			m.setRemoteHostStatusIfCurrent(hc.ID, rt, app.HostConnecting, "", 0)
			tlsConn, err := cl.Dial(dialCtx, hc.Address, hc.CertFingerprint)
			if err != nil {
				return nil, nil, err
			}
			rpcConn := rpc.NewConn(tlsConn)
			stop := context.AfterFunc(dialCtx, func() { _ = rpcConn.Close() })
			defer stop()
			hostBus := eventbus.New()
			hostName := cmp.Or(strings.TrimSpace(hc.Name), hc.ID)
			sess, svcs, err := client.NewServices(rpcConn, client.ClientOptions{
				HostID:               hc.ID,
				HostName:             hostName,
				HostKind:             app.HostKindPeer,
				Address:              hc.Address,
				ClientVersion:        m.clientVersion,
				ClientName:           LocalHostDisplayName(),
				Roots:                hc.Roots,
				EnableRelayDiscovery: m.remoteOnly,
				Bus:                  hostBus,
				OnWatcherChange: func(repoPath string) {
					m.onWatcherChange(hc.ID, repoPath)
				},
				AskPass: m.makeAskPass(hc.ID, hostName),
			})
			if err != nil {
				_ = rpcConn.Close()
				return nil, nil, err
			}
			return sess, svcs, nil
		},
		OnConnected: func(sess *client.Session, svcs *app.Services) {
			m.onRemoteHostConnected(ctx, hc.ID, rt, sess, svcs)
		},
		OnDisconnected: func(err error, nextDelay time.Duration) {
			m.onRemoteHostDisconnected(hc.ID, rt, app.HostReconnecting, err, nextDelay)
		},
	})
}

func cleanBindAddresses(addrs []string, defaultPort int) ([]string, error) {
	cleaned := make([]string, 0, len(addrs))
	for _, raw := range addrs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, _, err := netscan.ParseBindAddress(trimmed, defaultPort); err != nil {
			return nil, err
		}
		if !slices.Contains(cleaned, trimmed) {
			cleaned = append(cleaned, trimmed)
		}
	}
	return cleaned, nil
}

func resolveInviteAddress(addr string, defaultPort int, bindStatuses []peer.BindStatus) (string, error) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		for _, bs := range bindStatuses {
			if bs.Active && bs.Address != "" {
				trimmed = bs.Address
				break
			}
		}
	}
	if trimmed == "" {
		return "", errors.New("no active listen address available for pairing invite")
	}

	hostPort, isWildcard, err := netscan.ParseBindAddress(trimmed, defaultPort)
	if err != nil {
		return "", err
	}
	host, portStr, _ := net.SplitHostPort(hostPort)
	if portStr == "0" {
		// Substitute actual OS-bound port when caller passes an ephemeral :0 address.
		for _, bs := range bindStatuses {
			if !bs.Active || bs.Address == "" {
				continue
			}
			if host == "" || ListenAddrMatchesIP(bs.Address, host, defaultPort) {
				hostPort = bs.Address
				host, portStr, _ = net.SplitHostPort(hostPort)
				break
			}
		}
	}
	if isWildcard {
		if ifaces, scanErr := netscan.Scan(); scanErr == nil && len(ifaces) > 0 {
			if portStr == "" || portStr == "0" {
				portStr = fmt.Sprintf("%d", defaultPort)
			}
			hostPort = net.JoinHostPort(ifaces[0].IP, portStr)
		}
	}
	return hostPort, nil
}

func peerHostStatusEqual(a, b server.PeerHostStatus) bool {
	return a.Running == b.Running &&
		a.ServerFP == b.ServerFP &&
		a.Pairing == b.Pairing &&
		slices.Equal(a.BindStatuses, b.BindStatuses) &&
		slices.Equal(a.ActiveClients, b.ActiveClients) &&
		slices.Equal(a.TrustedClients, b.TrustedClients)
}
