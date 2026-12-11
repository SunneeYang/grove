package ssh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"grove/internal/config"
	"grove/internal/remote/rpc"
)

const (
	DaemonManagedSelf    = "self"
	DaemonManagedSystemd = "systemd"
)

var (
	ErrNonLinuxHost    = errors.New("non-Linux host")
	ErrUnsupportedArch = errors.New("unsupported Linux architecture")
)

// NonLinuxHostError is returned when probing a macOS, Windows, or other non-Linux SSH host.
type NonLinuxHostError struct {
	OS string
}

func (e *NonLinuxHostError) Error() string {
	return fmt.Sprintf("SSH mode only supports Linux hosts (detected %q); for macOS/Windows use Peer mode in Settings → Remote", e.OS)
}

func (e *NonLinuxHostError) Is(target error) bool {
	return target == ErrNonLinuxHost
}

// ProbeResult captures read-only inspection results for a remote Linux host.
type ProbeResult struct {
	OS             string
	Arch           string
	ResolvedBin    string
	DiskVersion    string
	DiskProtocol   int
	DaemonRunning  bool
	DaemonVersion  string
	DaemonProtocol int
	DaemonManaged  string // "self" | "systemd" | ""
	DaemonRoots    []string
	SocketPath     string
	RequestedRoots []string
}

var probeSSHOpts = []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}

// Probe performs a strictly read-only inspection of a remote Linux host using the default SSH runner.
func Probe(ctx context.Context, cfg config.HostConfig, clientVersion string) (ProbeResult, error) {
	b := &Bootstrapper{
		ClientVersion:  clientVersion,
		ClientProtocol: rpc.ProtocolVersion,
	}
	return b.Probe(ctx, cfg)
}

// Probe performs strictly read-only inspection of cfg (ZERO file writes, ZERO service starts).
func (b *Bootstrapper) Probe(ctx context.Context, cfg config.HostConfig) (ProbeResult, error) {
	if err := ValidateHostConfig(cfg); err != nil {
		return ProbeResult{}, err
	}
	clientVer, err := validateVersionToken(b.ClientVersion)
	if err != nil {
		return ProbeResult{}, err
	}

	// Step 1: check OS and architecture via read-only `uname -sm`.
	args, err := sshArgs(probeSSHOpts, cfg.SSHTarget, "uname -sm")
	if err != nil {
		return ProbeResult{}, err
	}
	res, err := b.runner().Run(ctx, b.sshBin(), args, nil)
	if err != nil {
		return ProbeResult{}, formatSSHError("probe uname", err, res.Stderr)
	}
	hostOS, arch, err := parseUnameSM(string(res.Stdout))
	if err != nil {
		return ProbeResult{}, err
	}

	result := ProbeResult{
		OS:             hostOS,
		Arch:           arch,
		RequestedRoots: slices.Clone(cfg.Roots),
	}

	// Step 2: discover candidate binaries (priority order) and check ~/.grove/run/grove.sock (read-only).
	candidates, sockPath, err := b.discoverCandidates(ctx, cfg, clientVer)
	if err != nil {
		return ProbeResult{}, err
	}

	// Step 3: probe each candidate via `remote-serve --protocol-info`; highest semver wins.
	var bestBin string
	var bestInfo rpc.ProtocolInfo
	haveBest := false
	for _, cand := range candidates {
		info, ok := b.probeBinaryProtocolInfo(ctx, cfg.SSHTarget, cand, "")
		if !ok {
			continue
		}
		if !haveBest || CompareSemver(info.Version, bestInfo.Version) > 0 {
			bestBin = cand
			bestInfo = info
			haveBest = true
		}
	}

	if haveBest {
		result.ResolvedBin = bestBin
		result.DiskVersion = bestInfo.Version
		result.DiskProtocol = bestInfo.ProtocolVersion
	}

	// Step 4: if ~/.grove/run/grove.sock exists, query the running daemon status.
	if sockPath != "" && bestBin != "" {
		if dInfo, ok := b.probeBinaryProtocolInfo(ctx, cfg.SSHTarget, bestBin, sockPath); ok {
			result.DaemonRunning = true
			result.DaemonVersion = dInfo.Version
			result.DaemonProtocol = dInfo.ProtocolVersion
			result.DaemonManaged = normalizeDaemonManaged(dInfo.DaemonManaged)
			result.DaemonRoots = slices.Clone(dInfo.Roots)
			result.SocketPath = sockPath
			if dInfo.SocketPath != "" {
				result.SocketPath = dInfo.SocketPath
			}
		}
	}

	return result, nil
}

func (b *Bootstrapper) discoverCandidates(ctx context.Context, cfg config.HostConfig, clientVer string) ([]string, string, error) {
	if pinned := strings.TrimSpace(cfg.RemoteBin); pinned != "" {
		sockCmd := `if [ -S "$HOME/.grove/run/grove.sock" ]; then printf 'SOCK:%s\n' "$HOME/.grove/run/grove.sock"; fi`
		args, err := sshArgs(probeSSHOpts, cfg.SSHTarget, sockCmd)
		if err != nil {
			return nil, "", err
		}
		res, err := b.runner().Run(ctx, b.sshBin(), args, nil)
		if err != nil {
			return nil, "", formatSSHError("probe socket", err, res.Stderr)
		}
		_, sockPath := parseDiscoveryOutput(string(res.Stdout))
		return []string{pinned}, sockPath, nil
	}

	// Strictly read-only discovery in priority order:
	// 1) ~/.grove/bin/grove-v<CLIENT_VER>
	// 2) command -v grove
	// 3) cached ~/.grove/bin/grove-v*
	// plus socket presence check for ~/.grove/run/grove.sock.
	discoverCmd := fmt.Sprintf(
		`if [ -x "$HOME/.grove/bin/grove-v%s" ]; then printf 'BIN:%%s\n' "$HOME/.grove/bin/grove-v%s"; fi; `+
			`p=$(command -v grove 2>/dev/null || true); if [ -n "$p" ] && [ -x "$p" ]; then printf 'BIN:%%s\n' "$p"; fi; `+
			`for f in "$HOME/.grove/bin"/grove-v*; do [ -x "$f" ] && printf 'BIN:%%s\n' "$f"; done; `+
			`if [ -S "$HOME/.grove/run/grove.sock" ]; then printf 'SOCK:%%s\n' "$HOME/.grove/run/grove.sock"; fi`,
		clientVer, clientVer,
	)
	args, err := sshArgs(probeSSHOpts, cfg.SSHTarget, discoverCmd)
	if err != nil {
		return nil, "", err
	}
	res, err := b.runner().Run(ctx, b.sshBin(), args, nil)
	if err != nil {
		return nil, "", formatSSHError("discover remote grove binaries", err, res.Stderr)
	}
	cands, sockPath := parseDiscoveryOutput(string(res.Stdout))
	return cands, sockPath, nil
}

func (b *Bootstrapper) probeBinaryProtocolInfo(ctx context.Context, target, binPath, socketPath string) (rpc.ProtocolInfo, bool) {
	remoteCmd := shellQuotePath(binPath) + " remote-serve --protocol-info"
	if socketPath != "" {
		remoteCmd += " --socket " + shellQuotePath(socketPath)
	}
	args, err := sshArgs(probeSSHOpts, target, remoteCmd)
	if err != nil {
		return rpc.ProtocolInfo{}, false
	}
	res, err := b.runner().Run(ctx, b.sshBin(), args, nil)
	if err != nil {
		return rpc.ProtocolInfo{}, false
	}
	info, err := parseProtocolInfoOutput(res.Stdout)
	if err != nil {
		return rpc.ProtocolInfo{}, false
	}
	if info.Version == "" && info.ProtocolVersion == 0 {
		return rpc.ProtocolInfo{}, false
	}
	return info, true
}

// parseProtocolInfoOutput decodes rpc.ProtocolInfo from remote stdout, tolerating
// leading or trailing non-JSON shell/JumpServer warnings (e.g. locale or MOTD lines).
func parseProtocolInfoOutput(out []byte) (rpc.ProtocolInfo, error) {
	trimmed := bytes.TrimSpace(out)
	var info rpc.ProtocolInfo
	firstErr := json.Unmarshal(trimmed, &info)
	if firstErr == nil {
		return info, nil
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") || !strings.HasSuffix(line, "}") {
			continue
		}
		var cand rpc.ProtocolInfo
		if err := json.Unmarshal([]byte(line), &cand); err == nil && (cand.Version != "" || cand.ProtocolVersion != 0) {
			return cand, nil
		}
	}
	return rpc.ProtocolInfo{}, firstErr
}

func parseUnameSM(out string) (string, string, error) {
	var firstPair []string
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		if f[0] == "Linux" {
			return mapLinuxArch(f[1])
		}
		if len(firstPair) == 0 {
			firstPair = f
		}
	}
	if len(firstPair) == 2 {
		return "", "", &NonLinuxHostError{OS: firstPair[0]}
	}
	fields := strings.Fields(out)
	if len(fields) < 2 {
		return "", "", fmt.Errorf("unexpected uname -sm output: %q", strings.TrimSpace(out))
	}
	if fields[0] != "Linux" {
		return "", "", &NonLinuxHostError{OS: fields[0]}
	}
	return mapLinuxArch(fields[1])
}

func mapLinuxArch(raw string) (string, string, error) {
	switch raw {
	case "x86_64", "amd64":
		return "linux", "amd64", nil
	case "aarch64", "arm64":
		return "linux", "arm64", nil
	default:
		return "", "", fmt.Errorf("%w: %q", ErrUnsupportedArch, raw)
	}
}

func parseDiscoveryOutput(out string) ([]string, string) {
	seen := make(map[string]struct{})
	var bins []string
	var sock string
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "BIN:"):
			p := strings.TrimSpace(strings.TrimPrefix(line, "BIN:"))
			if p == "" {
				continue
			}
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				bins = append(bins, p)
			}
		case strings.HasPrefix(line, "SOCK:"):
			if sock == "" {
				sock = strings.TrimSpace(strings.TrimPrefix(line, "SOCK:"))
			}
		}
	}
	return bins, sock
}

func normalizeDaemonManaged(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case DaemonManagedSystemd:
		return DaemonManagedSystemd
	case DaemonManagedSelf, "":
		return DaemonManagedSelf
	default:
		return strings.TrimSpace(v)
	}
}

func formatSSHError(op string, err error, stderr []byte) error {
	msg := strings.TrimSpace(string(stderr))
	if msg != "" {
		return fmt.Errorf("%s: %w: %s", op, err, msg)
	}
	return fmt.Errorf("%s: %w", op, err)
}
