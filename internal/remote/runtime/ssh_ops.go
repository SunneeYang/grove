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
	"grove/internal/remote/client"
	"grove/internal/remote/rpc"
	"grove/internal/remote/ssh"
)

// ProbeSSH performs a strictly read-only inspection of a Linux SSH host and returns the
// probe details along with the resulting BootstrapPlan. Never writes files or starts remote services.
func (m *Manager) ProbeSSH(ctx context.Context, hc config.HostConfig) (ssh.ProbeResult, ssh.BootstrapPlan, error) {
	if m.remoteOnly {
		return ssh.ProbeResult{}, ssh.BootstrapPlan{}, errPeerOnly
	}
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
	if m.remoteOnly {
		return errPeerOnly
	}
	initialHC, ok := m.HostConfig(hostID)
	if !ok {
		return fmt.Errorf("host %q not found in configuration", hostID)
	}
	if !strings.EqualFold(strings.TrimSpace(initialHC.Kind), config.HostKindSSH) {
		return fmt.Errorf("host %q is not an SSH host", hostID)
	}
	if !initialHC.Enabled {
		return fmt.Errorf("host %q is disabled; enable it before upgrading", hostID)
	}
	if err := ssh.ValidateHostConfig(initialHC); err != nil {
		return err
	}
	if ctx == nil {
		ctx = m.ctx
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return context.Canceled
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	hc, ok := m.hostConfigLocked(hostID)
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("host %q not found in configuration", hostID)
	}
	if !strings.EqualFold(strings.TrimSpace(hc.Kind), config.HostKindSSH) {
		m.mu.Unlock()
		return fmt.Errorf("host %q is not an SSH host", hostID)
	}
	if !hc.Enabled {
		m.mu.Unlock()
		return fmt.Errorf("host %q is disabled; enable it before upgrading", hostID)
	}
	if hc.SSHTarget != initialHC.SSHTarget || hc.RemoteBin != initialHC.RemoteBin ||
		hc.UploadSource != initialHC.UploadSource || !slices.Equal(hc.Roots, initialHC.Roots) {
		if err := ssh.ValidateHostConfig(hc); err != nil {
			m.mu.Unlock()
			return err
		}
	}
	oldSess := m.stopHostLocked(hostID)
	delete(m.hostRetrySec, hostID)
	delete(m.hostBuses, hostID)
	hostCtx, cancel := context.WithCancel(m.ctx)
	rt := &hostRuntime{ctx: hostCtx, cancel: cancel}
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
	m.closePeerRelaySessions(hostID)
	m.broadcastRelayHosts()
	m.notifyHostsChanged()

	if err := cmp.Or(hostCtx.Err(), ctx.Err()); err != nil {
		m.finishSSHConnectError(hostID, rt, err)
		return err
	}
	bs := m.newBootstrapper(m.callbacks.SSHConsent)
	sess, err := m.connectSSHHost(ctx, rt, hc, bs)
	if err != nil {
		return err
	}

	// Continue monitoring the upgraded SSH session for disconnects/reconnects.
	m.mu.Lock()
	if m.closed || m.hostRuntimes[hostID] != rt || hostCtx.Err() != nil {
		m.mu.Unlock()
		_ = sess.Close()
		return context.Canceled
	}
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
	if m.remoteOnly {
		return nil, app.HostMeta{}, nil, errPeerOnly
	}
	if !hc.Enabled {
		return nil, app.HostMeta{}, nil, fmt.Errorf("host %q is disabled; enable it before connecting", hc.ID)
	}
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
		sess, svcs, err := m.handshakeSSH(ctx, hc, res, true)
		if err != nil {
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

func (m *Manager) finishSSHConnectError(hostID string, rt *hostRuntime, err error) {
	if rt.ctx.Err() != nil {
		return
	}
	status := app.HostError
	if errors.Is(err, ssh.ErrConsentDeclined) || errors.Is(err, ssh.ErrInvalidTarget) {
		status = app.HostOffline
	}
	m.setRemoteHostStatusIfCurrent(hostID, rt, status, err.Error(), 0)
}

func (m *Manager) connectSSHHost(ctx context.Context, rt *hostRuntime, hc config.HostConfig, bs *ssh.Bootstrapper) (*client.Session, error) {
	if err := cmp.Or(rt.ctx.Err(), ctx.Err()); err != nil {
		m.finishSSHConnectError(hc.ID, rt, err)
		return nil, err
	}
	var (
		connectCtx    context.Context
		connectCancel context.CancelFunc
	)
	if deadline, ok := ctx.Deadline(); ok {
		connectCtx, connectCancel = context.WithDeadline(rt.ctx, deadline)
	} else {
		connectCtx, connectCancel = context.WithCancel(rt.ctx)
	}
	defer connectCancel()
	if ctx != rt.ctx {
		stopCallerWatch := context.AfterFunc(ctx, connectCancel)
		defer stopCallerWatch()
	}
	if err := cmp.Or(rt.ctx.Err(), ctx.Err(), connectCtx.Err()); err != nil {
		m.finishSSHConnectError(hc.ID, rt, err)
		return nil, err
	}
	res, err := bs.Connect(connectCtx, hc)
	var sess *client.Session
	var svcs *app.Services
	if err == nil {
		sess, svcs, err = m.handshakeSSH(connectCtx, hc, res, false)
	}
	if err == nil {
		err = m.onRemoteHostConnected(ctx, hc.ID, rt, sess, svcs)
	}
	if err != nil {
		m.finishSSHConnectError(hc.ID, rt, err)
		return nil, err
	}
	return sess, nil
}

func (m *Manager) handshakeSSH(ctx context.Context, hc config.HostConfig, res *ssh.ConnectResult, oneShot bool) (*client.Session, *app.Services, error) {
	stopWatch := context.AfterFunc(ctx, func() { _ = res.Pipe.Close() })
	if res.RememberAutoStart {
		m.persistAutoStart(hc.ID)
	}
	hostName := cmp.Or(strings.TrimSpace(hc.Name), hc.ID)
	opts := client.ClientOptions{
		HostID:        hc.ID,
		HostName:      hostName,
		HostKind:      app.HostKindSSH,
		Address:       hc.SSHTarget,
		ClientVersion: m.clientVersion,
		ClientName:    LocalHostDisplayName(),
		Roots:         hc.Roots,
		AskPass:       m.makeAskPass(hc.ID, hostName),
	}
	if oneShot {
		opts.Bus = m.localBus
	} else {
		opts.OnWatcherChange = func(repoPath string) { m.onWatcherChange(hc.ID, repoPath) }
	}
	rpcConn := rpc.NewConn(res.Pipe)
	sess, svcs, err := client.NewServices(rpcConn, opts)
	// A racing cancellation may already own the pipe even if Hello succeeded.
	if !stopWatch() || ctx.Err() != nil {
		err = cmp.Or(ctx.Err(), context.Canceled)
	} else if err == nil && oneShot {
		err = rpcConn.Err()
	}
	if err != nil {
		if sess != nil {
			_ = sess.Close()
		} else {
			_ = rpcConn.Close()
		}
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

			var err error
			sess, err = m.connectSSHHost(ctx, rt, hc, bs)
			if err != nil {
				return
			}
			backoff = client.DefaultInitialBackoff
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
