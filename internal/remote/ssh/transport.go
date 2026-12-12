package ssh

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"grove/internal/config"
	"grove/internal/remote/rpc"
)

const defaultDaemonShutdownTimeout = 5 * time.Second

var steadyStateSSHOpts = []string{
	"-T",
	"-o", "ServerAliveInterval=15",
	"-o", "ServerAliveCountMax=3",
}

// Bootstrapper orchestrates read-only Linux SSH probing, consent gates,
// Ed25519-verified binary uploads, graceful daemon upgrades, and stdio RPC sessions.
type Bootstrapper struct {
	ClientVersion    string
	ClientProtocol   int
	Prompter         ConsentPrompter
	Runner           CommandRunner
	HTTPClient       *http.Client
	ReleasePublicKey ed25519.PublicKey
	ReleaseBaseURL   string
	CacheDir         string
	SSHBin           string
	ShutdownTimeout  time.Duration
}

// ConnectResult holds the active stdio RPC SessionPipe and metadata describing what Connect did.
type ConnectResult struct {
	Pipe              *SessionPipe
	Probe             ProbeResult
	Plan              BootstrapPlan
	BinaryPath        string
	Uploaded          bool
	RestartedDaemon   bool
	BypassedSystemd   bool
	UsedDaemonBridge  bool
	RememberAutoStart bool
}

// Connect probes the remote Linux host, enforces explicit user consent, performs any
// approved upload or graceful self-managed daemon restart, and opens the steady-state
// `grove remote-serve --stdio` RPC transport pipe.
// Roots are NEVER passed in shell args; the caller passes them in session.Hello.
func (b *Bootstrapper) Connect(ctx context.Context, cfg config.HostConfig) (*ConnectResult, error) {
	if err := ValidateHostConfig(cfg); err != nil {
		return nil, err
	}
	probe, err := b.Probe(ctx, cfg)
	if err != nil {
		return nil, err
	}

	plan := Plan(probe, b.ClientVersion, b.clientProtocol(), cfg.AllowAutoStart, cfg.Roots...)
	switch plan.Action {
	case PlanReuseRunning:
		return b.execReuseOrStart(ctx, cfg, probe, plan, true)
	case PlanStartStdio:
		return b.execReuseOrStart(ctx, cfg, probe, plan, false)
	case PlanRequireUpload:
		return b.execRequireUpload(ctx, cfg, probe, plan)
	case PlanOfferUpgrade:
		return b.execOfferUpgrade(ctx, cfg, probe, plan)
	default:
		return nil, fmt.Errorf("unsupported bootstrap plan action %q", plan.Action)
	}
}

func (b *Bootstrapper) execReuseOrStart(
	ctx context.Context,
	cfg config.HostConfig,
	probe ProbeResult,
	plan BootstrapPlan,
	bridge bool,
) (*ConnectResult, error) {
	socketPath := ""
	lifecycle := "Exits automatically when the SSH connection closes."
	if bridge {
		socketPath = probe.SocketPath
		lifecycle = "Bridges stdio to the already running remote Grove daemon socket."
	}
	cmdDisplay := remoteServeStdioCmd(plan.ResolvedBin, socketPath)

	var remember bool
	if plan.NeedsStartConsent {
		if b.Prompter == nil {
			return nil, ErrConsentRequired
		}
		dec, err := b.Prompter.ConfirmStart(ctx, StartConsentRequest{
			HostID:          cfg.ID,
			HostName:        cfg.Name,
			SSHTarget:       cfg.SSHTarget,
			Version:         plan.EffectiveVersion,
			Command:         cmdDisplay,
			Lifecycle:       lifecycle,
			UseDaemonBridge: bridge,
			SocketPath:      socketPath,
		})
		if err != nil {
			return nil, err
		}
		if !dec.Allowed {
			return nil, ErrConsentDeclined
		}
		remember = dec.Remember
	}

	pipe, err := b.openStdioSession(ctx, cfg.SSHTarget, plan.ResolvedBin, socketPath)
	if err != nil {
		return nil, err
	}
	return &ConnectResult{
		Pipe:              pipe,
		Probe:             probe,
		Plan:              plan,
		BinaryPath:        plan.ResolvedBin,
		UsedDaemonBridge:  bridge,
		RememberAutoStart: remember,
	}, nil
}

func (b *Bootstrapper) execRequireUpload(
	ctx context.Context,
	cfg config.HostConfig,
	probe ProbeResult,
	plan BootstrapPlan,
) (*ConnectResult, error) {
	// Upload consent is NEVER skipped by AllowAutoStart.
	if b.Prompter == nil {
		return nil, ErrConsentRequired
	}
	allowed, err := b.Prompter.ConfirmUpload(ctx, UploadConsentRequest{
		HostID:        cfg.ID,
		HostName:      cfg.Name,
		SSHTarget:     cfg.SSHTarget,
		Arch:          probe.Arch,
		OldVersion:    plan.EffectiveVersion,
		NewVersion:    plan.ClientVersion,
		Source:        b.describeUploadSource(cfg, probe.Arch),
		Destination:   plan.TargetUploadPath,
		ManualCommand: plan.ManualInstallCommand,
	})
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrConsentDeclined
	}

	binBytes, err := b.resolveArtifact(ctx, cfg, probe.Arch)
	if err != nil {
		return nil, err
	}
	newBin, _, err := b.uploadAndSelfCheck(ctx, cfg.SSHTarget, binBytes)
	if err != nil {
		return nil, err
	}

	// If an incompatible self-managed daemon was running, upgrade it gracefully after self-check passes.
	if probe.DaemonRunning && plan.CanRestartDaemon {
		newSock, err := b.restartSelfDaemon(ctx, cfg.SSHTarget, probe, newBin)
		if err != nil {
			return nil, err
		}
		pipe, err := b.openStdioSession(ctx, cfg.SSHTarget, newBin, newSock)
		if err != nil {
			return nil, err
		}
		return &ConnectResult{
			Pipe:             pipe,
			Probe:            probe,
			Plan:             plan,
			BinaryPath:       newBin,
			Uploaded:         true,
			RestartedDaemon:  true,
			UsedDaemonBridge: newSock != "",
		}, nil
	}

	pipe, err := b.openStdioSession(ctx, cfg.SSHTarget, newBin, "")
	if err != nil {
		return nil, err
	}
	return &ConnectResult{
		Pipe:            pipe,
		Probe:           probe,
		Plan:            plan,
		BinaryPath:      newBin,
		Uploaded:        true,
		BypassedSystemd: plan.BypassSystemdDaemon,
	}, nil
}

func (b *Bootstrapper) execOfferUpgrade(
	ctx context.Context,
	cfg config.HostConfig,
	probe ProbeResult,
	plan BootstrapPlan,
) (*ConnectResult, error) {
	// Upgrade consent is NEVER skipped by AllowAutoStart.
	if b.Prompter == nil {
		return nil, ErrConsentRequired
	}
	decision, err := b.Prompter.ConfirmUpgrade(ctx, UpgradeConsentRequest{
		HostID:              cfg.ID,
		HostName:            cfg.Name,
		SSHTarget:           cfg.SSHTarget,
		Arch:                probe.Arch,
		OldVersion:          plan.EffectiveVersion,
		NewVersion:          plan.ClientVersion,
		DaemonRunning:       probe.DaemonRunning,
		DaemonManaged:       probe.DaemonManaged,
		CanRestartDaemon:    plan.CanRestartDaemon,
		BypassSystemdDaemon: plan.BypassSystemdDaemon,
		Source:              b.describeUploadSource(cfg, probe.Arch),
		Destination:         plan.TargetUploadPath,
	})
	if err != nil {
		return nil, err
	}

	switch decision {
	case UpgradeDecisionCancel:
		return nil, ErrConsentDeclined

	case UpgradeDecisionContinueOld:
		socketPath := ""
		bridge := false
		if probe.DaemonRunning && probe.SocketPath != "" && rootsCovered(probe.DaemonRoots, cfg.Roots) {
			socketPath = probe.SocketPath
			bridge = true
		}
		pipe, err := b.openStdioSession(ctx, cfg.SSHTarget, plan.ResolvedBin, socketPath)
		if err != nil {
			return nil, err
		}
		return &ConnectResult{
			Pipe:             pipe,
			Probe:            probe,
			Plan:             plan,
			BinaryPath:       plan.ResolvedBin,
			UsedDaemonBridge: bridge,
		}, nil

	case UpgradeDecisionBypassSystemd:
		newBin, uploaded, err := b.ensureNewBinaryReady(ctx, cfg, probe)
		if err != nil {
			return nil, err
		}
		pipe, err := b.openStdioSession(ctx, cfg.SSHTarget, newBin, "")
		if err != nil {
			return nil, err
		}
		return &ConnectResult{
			Pipe:            pipe,
			Probe:           probe,
			Plan:            plan,
			BinaryPath:      newBin,
			Uploaded:        uploaded,
			BypassedSystemd: true,
		}, nil

	case UpgradeDecisionUpgradeRestart:
		if plan.BypassSystemdDaemon {
			return nil, ErrSystemdManaged
		}
		// Upload + self-check MUST pass before touching the running old daemon.
		newBin, uploaded, err := b.ensureNewBinaryReady(ctx, cfg, probe)
		if err != nil {
			return nil, err
		}
		if probe.DaemonRunning {
			newSock, err := b.restartSelfDaemon(ctx, cfg.SSHTarget, probe, newBin)
			if err != nil {
				return nil, err
			}
			pipe, err := b.openStdioSession(ctx, cfg.SSHTarget, newBin, newSock)
			if err != nil {
				return nil, err
			}
			return &ConnectResult{
				Pipe:             pipe,
				Probe:            probe,
				Plan:             plan,
				BinaryPath:       newBin,
				Uploaded:         uploaded,
				RestartedDaemon:  true,
				UsedDaemonBridge: newSock != "",
			}, nil
		}
		pipe, err := b.openStdioSession(ctx, cfg.SSHTarget, newBin, "")
		if err != nil {
			return nil, err
		}
		return &ConnectResult{
			Pipe:       pipe,
			Probe:      probe,
			Plan:       plan,
			BinaryPath: newBin,
			Uploaded:   uploaded,
		}, nil

	default:
		return nil, ErrConsentDeclined
	}
}

func (b *Bootstrapper) ensureNewBinaryReady(ctx context.Context, cfg config.HostConfig, probe ProbeResult) (string, bool, error) {
	// If disk already has an up-to-date compatible binary (e.g. running daemon was stale),
	// self-check it directly before restarting the daemon.
	if probe.ResolvedBin != "" &&
		probe.DiskProtocol == b.clientProtocol() &&
		CompareSemver(probe.DiskVersion, b.ClientVersion) >= 0 {
		if _, err := b.selfCheckRemoteBinary(ctx, cfg.SSHTarget, probe.ResolvedBin); err == nil {
			return probe.ResolvedBin, false, nil
		}
	}
	binBytes, err := b.resolveArtifact(ctx, cfg, probe.Arch)
	if err != nil {
		return "", false, err
	}
	newBin, _, err := b.uploadAndSelfCheck(ctx, cfg.SSHTarget, binBytes)
	if err != nil {
		return "", false, err
	}
	return newBin, true, nil
}

// restartSelfDaemon gracefully shuts down the old self-managed daemon via rpc.MethodDaemonShutdown
// (5s drain), launches the new daemon detached, and verifies its --protocol-info/socket.
func (b *Bootstrapper) restartSelfDaemon(ctx context.Context, target string, probe ProbeResult, newBin string) (string, error) {
	oldBin := probe.ResolvedBin
	if oldBin == "" {
		oldBin = newBin
	}
	if err := b.shutdownRunningDaemon(ctx, target, oldBin, probe.SocketPath); err != nil {
		return "", err
	}

	// Launch new daemon detached so SSH returns immediately.
	daemonCmd := "nohup " + shellQuotePath(newBin) + " remote-serve --daemon >/dev/null 2>&1 </dev/null &"
	args, err := sshArgs(probeSSHOpts, target, daemonCmd)
	if err != nil {
		return "", err
	}
	res, err := b.runner().Run(ctx, b.sshBin(), args, nil)
	if err != nil {
		return "", formatSSHError("start new remote daemon", err, res.Stderr)
	}

	// Verify the new daemon reports expected protocol/version via --protocol-info.
	sockToCheck := probe.SocketPath
	if sockToCheck == "" {
		sockToCheck = "~/.grove/run/grove.sock"
	}
	if info, ok := b.probeBinaryProtocolInfo(ctx, target, newBin, sockToCheck); ok {
		if info.ProtocolVersion == b.clientProtocol() && CompareSemver(info.Version, b.ClientVersion) >= 0 {
			if info.SocketPath != "" {
				return info.SocketPath, nil
			}
			return sockToCheck, nil
		}
	}
	// Fallback verification without --socket in case daemon binds asynchronously or uses default socket.
	info, err := b.selfCheckRemoteBinary(ctx, target, newBin)
	if err != nil {
		return "", fmt.Errorf("verify restarted daemon: %w", err)
	}
	if info.SocketPath != "" {
		return info.SocketPath, nil
	}
	return probe.SocketPath, nil
}

func (b *Bootstrapper) shutdownRunningDaemon(ctx context.Context, target, oldBin, socketPath string) error {
	shutdownCmd := remoteServeStdioCmd(oldBin, socketPath)
	args, err := sshArgs([]string{"-T"}, target, shutdownCmd)
	if err != nil {
		return err
	}
	pipe, err := b.runner().Start(ctx, b.sshBin(), args)
	if err != nil {
		return fmt.Errorf("open daemon shutdown channel: %w", err)
	}
	conn := rpc.NewConn(pipe)
	defer conn.Close()

	timeout := b.shutdownTimeout()
	drainCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var resp rpc.DaemonShutdownResponse
	callErr := conn.Call(drainCtx, rpc.MethodDaemonShutdown, rpc.DaemonShutdownRequest{
		Reason: "upgrade to v" + normalizeVersion(b.ClientVersion),
	}, &resp)
	if callErr != nil && !errors.Is(callErr, rpc.ErrConnClosed) {
		return fmt.Errorf("daemon shutdown RPC failed: %w", callErr)
	}
	if callErr == nil && !resp.Accepted {
		return errors.New("remote daemon declined shutdown request")
	}

	// Wait for the old daemon to finish draining and close the channel (up to shutdownTimeout).
	select {
	case <-conn.Done():
	case <-drainCtx.Done():
	}
	return nil
}

func (b *Bootstrapper) openStdioSession(ctx context.Context, target, binPath, socketPath string) (*SessionPipe, error) {
	remoteCmd := remoteServeStdioCmd(binPath, socketPath)
	args, err := sshArgs(steadyStateSSHOpts, target, remoteCmd)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The session outlives the dial. SessionPipe.Close owns process termination.
	pipe, err := b.runner().Start(context.WithoutCancel(ctx), b.sshBin(), args)
	if err != nil {
		return nil, fmt.Errorf("start remote-serve stdio session: %w", err)
	}
	return pipe, nil
}

func remoteServeStdioCmd(binPath, socketPath string) string {
	cmd := shellQuotePath(binPath) + " remote-serve --stdio"
	if strings.TrimSpace(socketPath) != "" {
		cmd += " --socket " + shellQuotePath(socketPath)
	}
	return cmd
}

func (b *Bootstrapper) runner() CommandRunner {
	if b.Runner != nil {
		return b.Runner
	}
	return execRunner{}
}

func (b *Bootstrapper) httpClient() *http.Client {
	if b.HTTPClient != nil {
		return b.HTTPClient
	}
	return defaultSecureHTTPClient()
}

func (b *Bootstrapper) releasePublicKey() ed25519.PublicKey {
	if len(b.ReleasePublicKey) > 0 {
		return b.ReleasePublicKey
	}
	return DefaultReleasePublicKey
}

func (b *Bootstrapper) releaseBaseURL() string {
	if strings.TrimSpace(b.ReleaseBaseURL) != "" {
		return b.ReleaseBaseURL
	}
	return DefaultReleaseBaseURL
}

func (b *Bootstrapper) sshBin() string {
	if strings.TrimSpace(b.SSHBin) != "" {
		return b.SSHBin
	}
	return "ssh"
}

func (b *Bootstrapper) clientProtocol() int {
	if b.ClientProtocol > 0 {
		return b.ClientProtocol
	}
	return rpc.ProtocolVersion
}

func (b *Bootstrapper) shutdownTimeout() time.Duration {
	if b.ShutdownTimeout > 0 {
		return b.ShutdownTimeout
	}
	return defaultDaemonShutdownTimeout
}
