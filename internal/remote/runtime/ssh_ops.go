package runtime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/remote/client"
	"grove/internal/remote/rpc"
	"grove/internal/remote/ssh"
)

// ProbeSSH performs a strictly read-only inspection of a Linux SSH host and returns the
// probe details along with the resulting BootstrapPlan. Never writes files or starts remote services.
func (m *Manager) ProbeSSH(ctx context.Context, hc config.HostConfig) (ssh.ProbeResult, ssh.BootstrapPlan, error) {
	if err := ssh.ValidateHostConfig(hc); err != nil {
		return ssh.ProbeResult{}, ssh.BootstrapPlan{}, err
	}
	if ctx == nil {
		ctx = m.ctx
	}
	bs := m.newBootstrapper(nil)
	probe, err := bs.Probe(ctx, hc)
	if err != nil {
		return ssh.ProbeResult{}, ssh.BootstrapPlan{}, err
	}
	plan := ssh.Plan(probe, m.clientVersion, rpc.ProtocolVersion, hc.AllowAutoStart, hc.Roots...)
	return probe, plan, nil
}

// UpgradeHost forces a fresh SSH probe/upgrade/connect flow for a configured Linux SSH host.
func (m *Manager) UpgradeHost(ctx context.Context, hostID string) error {
	hc, ok := m.HostConfig(hostID)
	if !ok {
		return fmt.Errorf("host %q not found in configuration", hostID)
	}
	if !strings.EqualFold(strings.TrimSpace(hc.Kind), config.HostKindSSH) {
		return fmt.Errorf("host %q is not an SSH host", hostID)
	}
	if err := ssh.ValidateHostConfig(hc); err != nil {
		return err
	}
	if ctx == nil {
		ctx = m.ctx
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return context.Canceled
	}
	oldSess := m.stopHostLocked(hostID)
	delete(m.hostRetrySec, hostID)
	delete(m.hostBuses, hostID)
	hostCtx, cancel := context.WithCancel(m.ctx)
	rt := &hostRuntime{cancel: cancel}
	m.hostRuntimes[hostID] = rt
	m.hosts.Update(hostID, func(s *app.HostSession) {
		s.Services = nil
		s.Status = app.HostBootstrapping
		s.LastError = ""
	})
	m.mu.Unlock()

	if oldSess != nil {
		_ = oldSess.Close()
	}
	m.notifyHostsChanged()

	connectCtx, connectCancel := context.WithCancel(hostCtx)
	stopWatch := context.AfterFunc(ctx, connectCancel)
	bs := m.newBootstrapper(m.callbacks.SSHConsent)
	res, err := bs.Connect(connectCtx, hc)
	stopWatch()
	connectCancel()
	if err != nil {
		if hostCtx.Err() == nil {
			status := app.HostError
			if errors.Is(err, ssh.ErrConsentDeclined) || errors.Is(err, ssh.ErrInvalidTarget) {
				status = app.HostOffline
			}
			m.setRemoteHostStatusIfCurrent(hostID, rt, status, err.Error(), 0)
		}
		return err
	}
	if res.RememberAutoStart {
		m.persistAutoStart(hostID)
	}

	sess, svcs, err := m.handshakeSSH(hc, res.Pipe)
	if err != nil {
		if hostCtx.Err() == nil {
			m.setRemoteHostStatusIfCurrent(hostID, rt, app.HostError, err.Error(), 0)
		}
		return err
	}
	if !m.onRemoteHostConnected(hostCtx, hostID, rt, sess, svcs) {
		return context.Canceled
	}

	// Continue monitoring the upgraded SSH session for disconnects/reconnects.
	m.mu.Lock()
	started := m.goLocked(func() {
		m.monitorAndReconnectSSH(hostCtx, rt, hc, bs, sess)
	})
	m.mu.Unlock()
	if !started {
		_ = sess.Close()
		return context.Canceled
	}
	return nil
}

// ConnectOneShot opens a single direct RPC connection for CLI `--host <id>` (supporting both Peer and SSH).
// For SSH hosts, if consent is required and Callbacks.SSHConsent is nil, it fails closed with ssh.ErrConsentRequired.
func (m *Manager) ConnectOneShot(ctx context.Context, hc config.HostConfig) (*app.Services, app.HostMeta, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	kind := strings.ToLower(strings.TrimSpace(hc.Kind))
	hostName := cmp.Or(strings.TrimSpace(hc.Name), hc.ID)

	switch kind {
	case config.HostKindPeer:
		if strings.TrimSpace(hc.Address) == "" {
			return nil, app.HostMeta{}, nil, fmt.Errorf("peer host %q is missing address", hc.ID)
		}
		if strings.TrimSpace(hc.CertFingerprint) == "" {
			return nil, app.HostMeta{}, nil, fmt.Errorf("peer host %q is missing cert_fingerprint", hc.ID)
		}
		_, cl, err := m.ensurePeerStore()
		if err != nil {
			return nil, app.HostMeta{}, nil, fmt.Errorf("open peer auth store: %w", err)
		}
		tlsConn, err := cl.Dial(ctx, hc.Address, hc.CertFingerprint)
		if err != nil {
			return nil, app.HostMeta{}, nil, fmt.Errorf("connect to peer host %q (%s): %w", hc.ID, hc.Address, err)
		}
		rpcConn := rpc.NewConn(tlsConn)
		sess, svcs, err := client.NewServices(rpcConn, client.ClientOptions{
			HostID:        hc.ID,
			HostName:      hostName,
			HostKind:      app.HostKindPeer,
			Address:       hc.Address,
			Roots:         hc.Roots,
			ClientVersion: m.clientVersion,
			ClientName:    LocalHostDisplayName(),
			Bus:           m.localBus,
			AskPass:       m.makeAskPass(hc.ID, hostName),
		})
		if err != nil {
			_ = rpcConn.Close()
			return nil, app.HostMeta{}, nil, fmt.Errorf("handshake with peer host %q: %w", hc.ID, err)
		}
		cleanup := func() { _ = sess.Close() }
		return svcs, sess.Meta(), cleanup, nil

	case config.HostKindSSH:
		if err := ssh.ValidateHostConfig(hc); err != nil {
			return nil, app.HostMeta{}, nil, err
		}
		bs := m.newBootstrapper(m.callbacks.SSHConsent)
		res, err := bs.Connect(ctx, hc)
		if err != nil {
			return nil, app.HostMeta{}, nil, err
		}
		if res.RememberAutoStart {
			m.persistAutoStart(hc.ID)
		}
		rpcConn := rpc.NewConn(res.Pipe)
		sess, svcs, err := client.NewServices(rpcConn, client.ClientOptions{
			HostID:        hc.ID,
			HostName:      hostName,
			HostKind:      app.HostKindSSH,
			Address:       hc.SSHTarget,
			Roots:         hc.Roots,
			ClientVersion: m.clientVersion,
			ClientName:    LocalHostDisplayName(),
			Bus:           m.localBus,
			AskPass:       m.makeAskPass(hc.ID, hostName),
		})
		if err != nil {
			_ = rpcConn.Close()
			return nil, app.HostMeta{}, nil, fmt.Errorf("handshake with ssh host %q: %w", hc.ID, err)
		}
		cleanup := func() { _ = sess.Close() }
		return svcs, sess.Meta(), cleanup, nil

	default:
		return nil, app.HostMeta{}, nil, fmt.Errorf("unsupported host kind %q for host %q", hc.Kind, hc.ID)
	}
}

// ── Internal SSH Host Loop ───────────────────────────────────────────────────

func (m *Manager) newBootstrapper(prompter ssh.ConsentPrompter) *ssh.Bootstrapper {
	if m.bootstrapperFactory != nil {
		bs := m.bootstrapperFactory()
		if bs != nil {
			if bs.ClientVersion == "" {
				bs.ClientVersion = m.clientVersion
			}
			if bs.ClientProtocol <= 0 {
				bs.ClientProtocol = rpc.ProtocolVersion
			}
			// Always enforce caller-specified prompter so nil SSHConsent fails closed.
			bs.Prompter = prompter
			return bs
		}
	}
	return &ssh.Bootstrapper{
		ClientVersion:  m.clientVersion,
		ClientProtocol: rpc.ProtocolVersion,
		Prompter:       prompter,
	}
}

func (m *Manager) handshakeSSH(hc config.HostConfig, pipe *ssh.SessionPipe) (*client.Session, *app.Services, error) {
	rpcConn := rpc.NewConn(pipe)
	hostBus := eventbus.New()
	hostName := cmp.Or(strings.TrimSpace(hc.Name), hc.ID)
	sess, svcs, err := client.NewServices(rpcConn, client.ClientOptions{
		HostID:        hc.ID,
		HostName:      hostName,
		HostKind:      app.HostKindSSH,
		Address:       hc.SSHTarget,
		ClientVersion: m.clientVersion,
		ClientName:    LocalHostDisplayName(),
		Roots:         hc.Roots,
		Bus:           hostBus,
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
}

func (m *Manager) runSSHHostLoop(ctx context.Context, rt *hostRuntime, hc config.HostConfig) {
	bs := m.newBootstrapper(m.callbacks.SSHConsent)
	m.sshConnectAndMonitorLoop(ctx, rt, hc, bs, nil)
}

func (m *Manager) monitorAndReconnectSSH(ctx context.Context, rt *hostRuntime, hc config.HostConfig, bs *ssh.Bootstrapper, initialSess *client.Session) {
	m.sshConnectAndMonitorLoop(ctx, rt, hc, bs, initialSess)
}

func (m *Manager) sshConnectAndMonitorLoop(ctx context.Context, rt *hostRuntime, hc config.HostConfig, bs *ssh.Bootstrapper, sess *client.Session) {
	backoff := client.DefaultInitialBackoff
	for {
		if ctx.Err() != nil {
			if sess != nil {
				_ = sess.Close()
			}
			return
		}

		if sess == nil {
			m.setRemoteHostStatusIfCurrent(hc.ID, rt, app.HostBootstrapping, "", 0)

			// Refresh latest HostConfig so AllowAutoStart updates take effect immediately.
			if latest, ok := m.HostConfig(hc.ID); ok {
				hc = latest
			}

			res, err := bs.Connect(ctx, hc)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				status := app.HostError
				if errors.Is(err, ssh.ErrConsentDeclined) || errors.Is(err, ssh.ErrInvalidTarget) {
					status = app.HostOffline
				}
				m.setRemoteHostStatusIfCurrent(hc.ID, rt, status, err.Error(), 0)
				return
			}
			if res.RememberAutoStart {
				m.persistAutoStart(hc.ID)
			}

			var svcs *app.Services
			sess, svcs, err = m.handshakeSSH(hc, res.Pipe)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				m.setRemoteHostStatusIfCurrent(hc.ID, rt, app.HostError, err.Error(), 0)
				return
			}

			backoff = client.DefaultInitialBackoff
			if !m.onRemoteHostConnected(ctx, hc.ID, rt, sess, svcs) {
				return
			}
		}

		select {
		case <-sess.Done():
			discErr := sess.Err()
			sess = nil
			if ctx.Err() != nil {
				return
			}
			allowRetry := hc.AllowAutoStart
			if latest, ok := m.HostConfig(hc.ID); ok {
				allowRetry = latest.AllowAutoStart
			}
			if !allowRetry {
				if discErr == nil {
					discErr = errors.New("disconnected")
				}
				m.onRemoteHostDisconnected(hc.ID, rt, app.HostOffline, discErr, 0)
				return
			}
			m.onRemoteHostDisconnected(hc.ID, rt, app.HostReconnecting, discErr, backoff)
			timer := time.NewTimer(backoff)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return
			}
			backoff = client.NextBackoff(backoff, client.DefaultInitialBackoff, client.DefaultMaxBackoff)

		case <-ctx.Done():
			_ = sess.Close()
			return
		}
	}
}
