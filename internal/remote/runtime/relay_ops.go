package runtime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/remote/client"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

const relayHostIDPrefix = "relay:"

type relayTargetState struct {
	parentID   string
	parentName string
	parentSess *client.Session
	info       rpc.RelayHostInfo
	denied     bool
}

type pendingRelayUpdate struct {
	sess       *client.Session
	seq        uint64
	parentName string
	hosts      []rpc.RelayHostInfo
	sawOffline map[string]bool
}

type relayParentSeqState struct {
	sess    *client.Session
	seq     uint64
	applied bool
}

// RelayHostID builds a stable single-hop relayed host ID scoped to its parent Peer host.
func RelayHostID(parentID, targetID string) string {
	return relayHostIDPrefix + parentID + ":" + targetID
}

// ParseRelayHostID decodes a single-hop relayed host ID into (parentID, targetID, true).
func ParseRelayHostID(hostID string) (parentID, targetID string, ok bool) {
	rest, found := strings.CutPrefix(hostID, relayHostIDPrefix)
	if !found {
		return "", "", false
	}
	parentID, targetID, found = strings.Cut(rest, ":")
	if !found || parentID == "" || targetID == "" || strings.Contains(targetID, ":") {
		return "", "", false
	}
	return parentID, targetID, true
}

// SetPeerRelayEnabled toggles single-hop SSH host relaying on the embedded PeerHost.
func (m *Manager) SetPeerRelayEnabled(enabled bool) {
	if m.remoteOnly {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.cfg.RemoteServer.RelaySSHHosts = enabled
	ph := m.peerHost
	m.mu.Unlock()

	if ph != nil {
		if !enabled {
			ph.Handler().CloseRelaySessions("")
		}
		ph.Handler().NotifyRelayHostsChanged()
	}
}

// ListRelayHosts implements server.RelayProvider, returning only direct enabled SSH hosts
// when single-hop SSH relay is enabled on this Manager.
func (m *Manager) ListRelayHosts() []rpc.RelayHostInfo {
	if m.remoteOnly {
		return nil
	}
	m.mu.RLock()
	if m.closed || !m.cfg.RemoteServer.RelaySSHHosts {
		m.mu.RUnlock()
		return nil
	}
	out := make([]rpc.RelayHostInfo, 0, len(m.cfg.Hosts))
	for _, hc := range m.cfg.Hosts {
		if !hc.Enabled || hc.ID == "" || hc.ID == app.LocalHostID || strings.Contains(hc.ID, ":") {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(hc.Kind), config.HostKindSSH) {
			continue
		}
		info := rpc.RelayHostInfo{
			ID:      hc.ID,
			Name:    cmp.Or(strings.TrimSpace(hc.Name), hc.ID),
			OS:      "linux",
			PathSep: "/",
			Status:  string(app.HostOffline),
		}
		if sess, ok := m.hosts.Get(hc.ID); ok && sess.Meta.Kind == app.HostKindSSH {
			info.OS = cmp.Or(sess.Meta.OS, "linux")
			info.Arch = sess.Meta.Arch
			info.PathSep = cmp.Or(sess.Meta.PathSep, "/")
			info.Version = sess.Meta.Version
			info.Status = string(sess.Status)
			info.Online = sess.Status == app.HostOnline && sess.Services != nil
		}
		out = append(out, info)
	}
	m.mu.RUnlock()
	return out
}

// ResolveRelayHost implements server.RelayProvider, resolving a single connected direct SSH host.
func (m *Manager) ResolveRelayHost(targetID string) (server.RelayTarget, error) {
	if m.remoteOnly {
		return server.RelayTarget{}, fmt.Errorf("%w: relay unsupported on remote-only client", rpc.ErrPermissionDenied)
	}
	tid := strings.TrimSpace(targetID)
	if tid == "" || tid == app.LocalHostID || strings.Contains(tid, ":") {
		return server.RelayTarget{}, fmt.Errorf("%w: invalid relay target %q", rpc.ErrPermissionDenied, targetID)
	}

	m.mu.RLock()
	if m.closed || !m.cfg.RemoteServer.RelaySSHHosts {
		m.mu.RUnlock()
		return server.RelayTarget{}, fmt.Errorf("%w: SSH host relay is disabled", rpc.ErrPermissionDenied)
	}
	hc, ok := m.hostConfigLocked(tid)
	if !ok || !hc.Enabled || !strings.EqualFold(strings.TrimSpace(hc.Kind), config.HostKindSSH) {
		m.mu.RUnlock()
		return server.RelayTarget{}, fmt.Errorf("%w: host %q is not an enabled SSH host", rpc.ErrPermissionDenied, tid)
	}
	clSess := m.remoteSessions[tid]
	bus := m.hostBuses[tid]
	// Follow lock hierarchy mu -> hosts.mu so host session, services, bus, and SSH identity are read atomically.
	hostSess, hostOK := m.hosts.Get(tid)
	m.mu.RUnlock()

	if !hostOK || hostSess.Meta.Kind != app.HostKindSSH || hostSess.Status != app.HostOnline || hostSess.Services == nil || clSess == nil {
		return server.RelayTarget{}, fmt.Errorf("SSH host %q is not connected on %s", cmp.Or(strings.TrimSpace(hc.Name), tid), LocalHostDisplayName())
	}

	roots := slices.Clone(clSess.Hello().Roots)
	if len(roots) == 0 {
		return server.RelayTarget{}, fmt.Errorf("%w: SSH host %q has no authorized roots", rpc.ErrPermissionDenied, tid)
	}
	return server.RelayTarget{
		ID:               tid,
		Name:             cmp.Or(strings.TrimSpace(hc.Name), hostSess.Meta.Name, tid),
		OS:               cmp.Or(hostSess.Meta.OS, "linux"),
		Arch:             hostSess.Meta.Arch,
		PathSep:          cmp.Or(hostSess.Meta.PathSep, "/"),
		Version:          hostSess.Meta.Version,
		DaemonManaged:    hostSess.Meta.DaemonManaged,
		Roots:            roots,
		Services:         hostSess.Services,
		Bus:              bus,
		ResolveToolchain: clSess.Toolchain,
		IsValid: func() bool {
			m.mu.RLock()
			defer m.mu.RUnlock()
			if m.closed || !m.cfg.RemoteServer.RelaySSHHosts {
				return false
			}
			curHC, ok := m.hostConfigLocked(tid)
			if !ok || !curHC.Enabled || !strings.EqualFold(strings.TrimSpace(curHC.Kind), config.HostKindSSH) {
				return false
			}
			return m.remoteSessions[tid] == clSess
		},
	}, nil
}

func (m *Manager) isDirectSSHHostLocked(hostID string) bool {
	hc, ok := m.hostConfigLocked(hostID)
	return ok && strings.EqualFold(strings.TrimSpace(hc.Kind), config.HostKindSSH)
}

func (m *Manager) broadcastRelayHosts() {
	if m.remoteOnly {
		return
	}
	m.mu.RLock()
	ph := m.peerHost
	closed := m.closed
	m.mu.RUnlock()
	if closed || ph == nil {
		return
	}
	ph.Handler().NotifyRelayHostsChanged()
}

func (m *Manager) closePeerRelaySessions(targetID string) {
	if m.remoteOnly {
		return
	}
	m.mu.RLock()
	ph := m.peerHost
	m.mu.RUnlock()
	if ph != nil {
		ph.Handler().CloseRelaySessions(targetID)
	}
}

func (m *Manager) forwardRelayWatcher(hostID, repoPath string) {
	if m.remoteOnly || hostID == "" || repoPath == "" {
		return
	}
	m.mu.RLock()
	ph := m.peerHost
	relayOn := !m.closed && m.cfg.RemoteServer.RelaySSHHosts
	m.mu.RUnlock()
	if relayOn && ph != nil {
		ph.Handler().NotifyRelayWatcherChange(hostID, repoPath)
	}
}

// ── Mobile / RemoteOnly Client-Side Relay Discovery & Lifecycle ──────────────

func (m *Manager) enqueueRelayHosts(parentID string, expectedSess *client.Session, seq uint64, parentName string, advertised []rpc.RelayHostInfo) {
	if !m.remoteOnly {
		return
	}
	m.mu.Lock()
	if m.closed || expectedSess == nil || m.remoteSessions[parentID] != expectedSess {
		m.mu.Unlock()
		return
	}
	if cur, ok := m.relayPending[parentID]; ok && cur.sess == expectedSess && seq <= cur.seq {
		m.mu.Unlock()
		return
	}
	onlineNow := make(map[string]bool, len(advertised))
	for _, info := range advertised {
		tid := strings.TrimSpace(info.ID)
		if tid != "" && info.Online {
			onlineNow[tid] = true
		}
	}
	var sawOffline map[string]bool
	if cur, ok := m.relayPending[parentID]; ok && cur.sess == expectedSess {
		if len(cur.sawOffline) > 0 {
			sawOffline = make(map[string]bool, len(cur.sawOffline))
			for tid := range cur.sawOffline {
				sawOffline[tid] = true
			}
		}
		for _, prevInfo := range cur.hosts {
			tid := strings.TrimSpace(prevInfo.ID)
			if tid != "" && (!prevInfo.Online || !onlineNow[tid]) {
				if sawOffline == nil {
					sawOffline = make(map[string]bool)
				}
				sawOffline[tid] = true
			}
		}
	}
	for _, rid := range m.relayOrder[parentID] {
		if _, tid, ok := ParseRelayHostID(rid); ok && !onlineNow[tid] {
			if sawOffline == nil {
				sawOffline = make(map[string]bool)
			}
			sawOffline[tid] = true
		}
	}
	for _, info := range advertised {
		tid := strings.TrimSpace(info.ID)
		if tid != "" && !info.Online {
			if sawOffline == nil {
				sawOffline = make(map[string]bool)
			}
			sawOffline[tid] = true
		}
	}
	m.relayPending[parentID] = pendingRelayUpdate{
		sess:       expectedSess,
		seq:        seq,
		parentName: parentName,
		hosts:      slices.Clone(advertised),
		sawOffline: sawOffline,
	}
	m.mu.Unlock()

	select {
	case m.relayWorkCh <- struct{}{}:
	default:
	}
}

func (m *Manager) runRelayReconcileWorker() {
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.relayWorkCh:
			for {
				m.mu.Lock()
				if m.closed || len(m.relayPending) == 0 {
					m.mu.Unlock()
					break
				}
				batch := m.relayPending
				m.relayPending = make(map[string]pendingRelayUpdate)
				m.mu.Unlock()

				for parentID, upd := range batch {
					m.reconcileRelayHosts(parentID, upd.sess, upd.seq, upd.parentName, upd.hosts, upd.sawOffline)
				}
			}
		}
	}
}

func (m *Manager) reconcileRelayHosts(parentID string, expectedSess *client.Session, seq uint64, parentName string, advertised []rpc.RelayHostInfo, sawOffline map[string]bool) {
	if !m.remoteOnly {
		return
	}
	var (
		sessionsToClose []*client.Session
		changed         bool
	)

	m.mu.Lock()
	if m.closed || expectedSess == nil || m.remoteSessions[parentID] != expectedSess {
		m.mu.Unlock()
		return
	}
	if cur, ok := m.relayParentSeq[parentID]; ok && cur.sess == expectedSess && cur.applied && seq <= cur.seq {
		m.mu.Unlock()
		return
	}
	parentHC, ok := m.hostConfigLocked(parentID)
	if !ok || !parentHC.Enabled {
		m.mu.Unlock()
		return
	}
	m.relayParentSeq[parentID] = relayParentSeqState{sess: expectedSess, seq: seq, applied: true}
	parentLabel := cmp.Or(strings.TrimSpace(parentHC.Name), strings.TrimSpace(parentName), parentID)

	desired := make(map[string]rpc.RelayHostInfo, len(advertised))
	order := make([]string, 0, len(advertised))
	for _, info := range advertised {
		tid := strings.TrimSpace(info.ID)
		if tid == "" || tid == app.LocalHostID || strings.Contains(tid, ":") {
			continue
		}
		rid := RelayHostID(parentID, tid)
		if _, dup := desired[rid]; dup {
			continue
		}
		info.ID = tid
		desired[rid] = info
		order = append(order, rid)
	}

	// Remove relayed hosts no longer advertised by parentID.
	prevOrder := m.relayOrder[parentID]
	for _, rid := range prevOrder {
		if _, keep := desired[rid]; !keep {
			if sess := m.stopHostLocked(rid); sess != nil {
				sessionsToClose = append(sessionsToClose, sess)
			}
			delete(m.relayTargets, rid)
			delete(m.hostRetrySec, rid)
			delete(m.hostBuses, rid)
			m.hosts.Remove(rid)
			changed = true
		}
	}

	// Add or update advertised relayed hosts.
	for _, rid := range order {
		info := desired[rid]
		prev, existed := m.relayTargets[rid]
		// Preserve permission-denied suppression across continuous-online re-advertisements on the same parent session;
		// clear it when the parent session changes or the target went offline/removed in between.
		keepDenied := existed && prev.denied && prev.parentSess == expectedSess && prev.info.Online && info.Online && !sawOffline[info.ID]
		m.relayTargets[rid] = relayTargetState{
			parentID:   parentID,
			parentName: parentLabel,
			parentSess: expectedSess,
			info:       info,
			denied:     keepDenied,
		}
		displayName := cmp.Or(strings.TrimSpace(info.Name), info.ID)
		viaAddr := "via " + parentLabel

		if !existed {
			status := app.HostOffline
			if info.Online && !m.paused {
				status = app.HostConnecting
			}
			m.hosts.Register(&app.HostSession{
				Meta: app.HostMeta{
					ID:              rid,
					Name:            displayName,
					Kind:            app.HostKindSSH,
					OS:              cmp.Or(info.OS, "linux"),
					Arch:            info.Arch,
					PathSep:         cmp.Or(info.PathSep, "/"),
					Version:         info.Version,
					Address:         viaAddr,
					RelayParentID:   parentID,
					RelayParentName: parentLabel,
				},
				Status: status,
			})
			changed = true
		} else if prev.info.Name != info.Name || prev.parentName != parentLabel {
			m.hosts.Update(rid, func(s *app.HostSession) {
				s.Meta.Name = displayName
				s.Meta.Address = viaAddr
				s.Meta.RelayParentName = parentLabel
			})
			changed = true
		}

		if info.Online {
			if sawOffline[info.ID] && (m.hostRuntimes[rid] != nil || m.remoteSessions[rid] != nil) {
				// Target went offline or was removed in a coalesced intermediate event;
				// replace the prior runtime/session so a late failure from its handshake is discarded.
				if sess := m.stopHostLocked(rid); sess != nil {
					sessionsToClose = append(sessionsToClose, sess)
				}
				delete(m.hostRetrySec, rid)
				delete(m.hostBuses, rid)
				m.hosts.Update(rid, func(s *app.HostSession) {
					s.Services = nil
					s.ScanGen = 0
					s.Status = app.HostOffline
					s.LastError = ""
				})
				changed = true
			}
			if !keepDenied && !m.paused && m.hostRuntimes[rid] == nil {
				m.hosts.Update(rid, func(s *app.HostSession) {
					s.Status = app.HostConnecting
					s.LastError = ""
				})
				m.startRelayedHostLocked(rid, parentHC, parentLabel, info)
				changed = true
			}
		} else if m.hostRuntimes[rid] != nil || m.remoteSessions[rid] != nil || (existed && prev.info.Online) {
			if sess := m.stopHostLocked(rid); sess != nil {
				sessionsToClose = append(sessionsToClose, sess)
			}
			delete(m.hostRetrySec, rid)
			delete(m.hostBuses, rid)
			m.hosts.Update(rid, func(s *app.HostSession) {
				s.Services = nil
				s.Status = app.HostOffline
				s.LastError = ""
			})
			changed = true
		}
	}

	if !slices.Equal(prevOrder, order) {
		if len(order) == 0 {
			delete(m.relayOrder, parentID)
		} else {
			m.relayOrder[parentID] = order
		}
		changed = true
	}
	m.mu.Unlock()

	for _, sess := range sessionsToClose {
		_ = sess.Close()
	}
	if changed {
		m.notifyHostsChanged()
	}
}

func (m *Manager) stopRelayedChildrenLocked(parentID string, remove bool) ([]*client.Session, bool) {
	delete(m.relayParentSeq, parentID)
	delete(m.relayPending, parentID)
	rids := slices.Clone(m.relayOrder[parentID])
	if len(rids) == 0 {
		return nil, false
	}
	var sessions []*client.Session
	for _, rid := range rids {
		if sess := m.stopHostLocked(rid); sess != nil {
			sessions = append(sessions, sess)
		}
		delete(m.hostRetrySec, rid)
		delete(m.hostBuses, rid)
		if remove {
			delete(m.relayTargets, rid)
			m.hosts.Remove(rid)
		} else {
			m.hosts.Update(rid, func(s *app.HostSession) {
				s.Services = nil
				s.Status = app.HostOffline
				s.LastError = ""
			})
		}
	}
	if remove {
		delete(m.relayOrder, parentID)
	}
	return sessions, true
}

func (m *Manager) startRelayedHostLocked(rid string, parentHC config.HostConfig, parentLabel string, info rpc.RelayHostInfo) {
	if m.paused || m.closed || rid == "" {
		return
	}
	if old, ok := m.hostRuntimes[rid]; ok {
		old.cancel()
		delete(m.hostRuntimes, rid)
	}
	hostCtx, cancel := context.WithCancel(m.ctx)
	rt := &hostRuntime{ctx: hostCtx, cancel: cancel}
	m.hostRuntimes[rid] = rt
	parentCopy := cloneHostConfig(parentHC)
	infoCopy := info

	m.goLocked(func() {
		m.runRelayedHostLoop(hostCtx, rt, rid, parentCopy, parentLabel, infoCopy)
	})
}

func (m *Manager) runRelayedHostLoop(ctx context.Context, rt *hostRuntime, rid string, parentHC config.HostConfig, parentLabel string, info rpc.RelayHostInfo) {
	_, cl, err := m.ensurePeerStore()
	if err != nil {
		m.setRemoteHostStatusIfCurrent(rid, rt, app.HostError, err.Error(), 0)
		return
	}
	displayName := cmp.Or(strings.TrimSpace(info.Name), info.ID)
	viaAddr := "via " + parentLabel

	_ = client.ReconnectLoop(ctx, client.ReconnectConfig{
		Connect: func(dialCtx context.Context) (*client.Session, *app.Services, error) {
			m.setRemoteHostStatusIfCurrent(rid, rt, app.HostConnecting, "", 0)
			if m.relayDialSem != nil {
				select {
				case m.relayDialSem <- struct{}{}:
					defer func() { <-m.relayDialSem }()
				case <-dialCtx.Done():
					return nil, nil, dialCtx.Err()
				}
			}
			tlsConn, err := cl.Dial(dialCtx, parentHC.Address, parentHC.CertFingerprint)
			if err != nil {
				return nil, nil, err
			}
			rpcConn := rpc.NewConn(tlsConn)
			stop := context.AfterFunc(dialCtx, func() { _ = rpcConn.Close() })
			defer stop()
			hostBus := eventbus.New()
			sess, svcs, err := client.NewServices(rpcConn, client.ClientOptions{
				HostID:          rid,
				HostName:        displayName,
				HostKind:        app.HostKindSSH,
				Address:         viaAddr,
				ClientVersion:   m.clientVersion,
				ClientName:      LocalHostDisplayName(),
				TargetHostID:    info.ID,
				RelayParentID:   parentHC.ID,
				RelayParentName: parentLabel,
				Bus:             hostBus,
				OnWatcherChange: func(repoPath string) {
					m.onWatcherChange(rid, repoPath)
				},
				AskPass: m.makeAskPass(rid, displayName),
			})
			if err != nil {
				_ = rpcConn.Close()
				return nil, nil, err
			}
			return sess, svcs, nil
		},
		OnConnected: func(sess *client.Session, svcs *app.Services) {
			_ = m.onRemoteHostConnected(ctx, rid, rt, sess, svcs)
		},
		OnDisconnected: func(err error, nextDelay time.Duration) {
			if errors.Is(err, rpc.ErrPermissionDenied) {
				// Stop retrying until the parent Peer advertises a fresh authorization for this target.
				m.mu.Lock()
				var oldSess *client.Session
				if !m.closed && m.hostRuntimes[rid] == rt {
					oldSess = m.stopHostLocked(rid)
					if rel, ok := m.relayTargets[rid]; ok {
						rel.denied = true
						m.relayTargets[rid] = rel
					}
					delete(m.hostRetrySec, rid)
					delete(m.hostBuses, rid)
					m.hosts.Update(rid, func(s *app.HostSession) {
						s.Services = nil
						s.ScanGen = 0
						s.Status = app.HostOffline
						s.LastError = ""
					})
				}
				m.mu.Unlock()
				if oldSess != nil {
					_ = oldSess.Close()
				}
				m.notifyHostsChanged()
				return
			}
			m.onRemoteHostDisconnected(rid, rt, app.HostReconnecting, err, nextDelay)
		},
	})
}
