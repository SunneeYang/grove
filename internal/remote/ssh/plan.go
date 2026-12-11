package ssh

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// PlanAction identifies the bootstrap strategy selected for a probed Linux host.
type PlanAction string

const (
	PlanReuseRunning  PlanAction = "reuse_running"
	PlanStartStdio    PlanAction = "start_stdio"
	PlanOfferUpgrade  PlanAction = "offer_upgrade"
	PlanRequireUpload PlanAction = "require_upload"
)

// BootstrapPlan describes the concrete action and consent requirements derived from ProbeResult.
type BootstrapPlan struct {
	Action               PlanAction
	Reason               string
	ResolvedBin          string
	EffectiveVersion     string
	EffectiveProtocol    int
	ClientVersion        string
	ClientProtocol       int
	NeedsUploadConsent   bool
	NeedsStartConsent    bool
	NeedsUpgradeConsent  bool
	CanRestartDaemon     bool
	BypassSystemdDaemon  bool
	UseDaemonBridge      bool
	DaemonManaged        string
	SocketPath           string
	TargetUploadPath     string
	ManualInstallCommand string
}

// Plan chooses the bootstrap action from a read-only ProbeResult.
// Optional requestedRoots (or probe.RequestedRoots if omitted) are checked against
// probe.DaemonRoots before reusing a running daemon.
func Plan(probe ProbeResult, clientVersion string, clientProto int, allowAutoStart bool, requestedRoots ...string) BootstrapPlan {
	clientVer := normalizeVersion(clientVersion)
	targetPath := remoteBinPath(clientVer)
	roots := requestedRoots
	if len(roots) == 0 {
		roots = probe.RequestedRoots
	}

	base := BootstrapPlan{
		ResolvedBin:          probe.ResolvedBin,
		ClientVersion:        clientVer,
		ClientProtocol:       clientProto,
		DaemonManaged:        probe.DaemonManaged,
		SocketPath:           probe.SocketPath,
		TargetUploadPath:     targetPath,
		ManualInstallCommand: manualInstallCommand(clientVer, probe.Arch),
	}

	// 1. Evaluate an active daemon when its configured roots cover this session.
	if probe.DaemonRunning && probe.ResolvedBin != "" && rootsCovered(probe.DaemonRoots, roots) {
		isSystemd := strings.EqualFold(probe.DaemonManaged, DaemonManagedSystemd)
		if clientProto > 0 && probe.DaemonProtocol == clientProto {
			if CompareSemver(probe.DaemonVersion, clientVer) >= 0 {
				p := base
				p.Action = PlanReuseRunning
				p.Reason = fmt.Sprintf("reusable daemon v%s active on %s", normalizeVersion(probe.DaemonVersion), probe.SocketPath)
				p.EffectiveVersion = normalizeVersion(probe.DaemonVersion)
				p.EffectiveProtocol = probe.DaemonProtocol
				p.UseDaemonBridge = true
				p.NeedsStartConsent = !allowAutoStart
				return p
			}
			p := base
			p.Action = PlanOfferUpgrade
			p.Reason = fmt.Sprintf("running daemon v%s is older than client v%s", normalizeVersion(probe.DaemonVersion), clientVer)
			p.EffectiveVersion = normalizeVersion(probe.DaemonVersion)
			p.EffectiveProtocol = probe.DaemonProtocol
			p.NeedsUpgradeConsent = true
			p.NeedsUploadConsent = CompareSemver(probe.DiskVersion, clientVer) < 0 || probe.DiskProtocol != clientProto
			p.CanRestartDaemon = !isSystemd
			p.BypassSystemdDaemon = isSystemd
			return p
		}
		// Daemon running with incompatible protocol.
		p := base
		p.Action = PlanRequireUpload
		p.Reason = fmt.Sprintf("running daemon protocol %d is incompatible with client protocol %d", probe.DaemonProtocol, clientProto)
		p.EffectiveVersion = normalizeVersion(probe.DaemonVersion)
		p.EffectiveProtocol = probe.DaemonProtocol
		p.NeedsUploadConsent = true
		p.NeedsStartConsent = true
		p.CanRestartDaemon = !isSystemd
		p.BypassSystemdDaemon = isSystemd
		return p
	}

	// 2. No reusable daemon: evaluate best disk binary.
	if probe.ResolvedBin == "" {
		p := base
		p.Action = PlanRequireUpload
		p.Reason = "no compatible grove binary found on remote host"
		p.NeedsUploadConsent = true
		p.NeedsStartConsent = true
		return p
	}

	if clientProto <= 0 || probe.DiskProtocol != clientProto {
		p := base
		p.Action = PlanRequireUpload
		p.Reason = fmt.Sprintf("remote binary protocol %d is incompatible with client protocol %d", probe.DiskProtocol, clientProto)
		p.EffectiveVersion = normalizeVersion(probe.DiskVersion)
		p.EffectiveProtocol = probe.DiskProtocol
		p.NeedsUploadConsent = true
		p.NeedsStartConsent = true
		return p
	}

	if CompareSemver(probe.DiskVersion, clientVer) >= 0 {
		p := base
		p.Action = PlanStartStdio
		p.Reason = fmt.Sprintf("compatible grove v%s found at %s", normalizeVersion(probe.DiskVersion), probe.ResolvedBin)
		p.EffectiveVersion = normalizeVersion(probe.DiskVersion)
		p.EffectiveProtocol = probe.DiskProtocol
		p.NeedsStartConsent = !allowAutoStart
		return p
	}

	p := base
	p.Action = PlanOfferUpgrade
	p.Reason = fmt.Sprintf("remote binary v%s is older than client v%s", normalizeVersion(probe.DiskVersion), clientVer)
	p.EffectiveVersion = normalizeVersion(probe.DiskVersion)
	p.EffectiveProtocol = probe.DiskProtocol
	p.NeedsUpgradeConsent = true
	p.NeedsUploadConsent = true
	return p
}

// CompareSemver compares two semantic versions (tolerating optional leading 'v').
// Returns -1 if a < b, 0 if a == b, and +1 if a > b.
func CompareSemver(a, b string) int {
	pa, okA := parseSemver(a)
	pb, okB := parseSemver(b)
	if !okA && !okB {
		na, nb := normalizeVersion(a), normalizeVersion(b)
		if na < nb {
			return -1
		}
		if na > nb {
			return 1
		}
		return 0
	}
	if !okA {
		return -1
	}
	if !okB {
		return 1
	}
	for i := range 3 {
		if pa.core[i] < pb.core[i] {
			return -1
		}
		if pa.core[i] > pb.core[i] {
			return 1
		}
	}
	return comparePreRelease(pa.pre, pb.pre)
}

type semver struct {
	core [3]int
	pre  string
}

func parseSemver(s string) (semver, bool) {
	s = normalizeVersion(s)
	if s == "" {
		return semver{}, false
	}
	// Strip build metadata (+...)
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return semver{}, false
	}
	var sv semver
	sv.pre = pre
	for i, part := range parts {
		if part == "" {
			return semver{}, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return semver{}, false
		}
		sv.core[i] = n
	}
	return sv, true
}

func comparePreRelease(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1 // release > pre-release
	}
	if b == "" {
		return -1
	}
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	n := min(len(pa), len(pb))
	for i := range n {
		ia, errA := strconv.Atoi(pa[i])
		ib, errB := strconv.Atoi(pb[i])
		switch {
		case errA == nil && errB == nil:
			if ia < ib {
				return -1
			}
			if ia > ib {
				return 1
			}
		case errA == nil && errB != nil:
			return -1 // numeric identifiers have lower precedence than alphanumeric
		case errA != nil && errB == nil:
			return 1
		default:
			if pa[i] < pb[i] {
				return -1
			}
			if pa[i] > pb[i] {
				return 1
			}
		}
	}
	if len(pa) < len(pb) {
		return -1
	}
	if len(pa) > len(pb) {
		return 1
	}
	return 0
}

func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 0 && (v[0] == 'v' || v[0] == 'V') {
		v = v[1:]
	}
	return v
}

func remoteBinPath(ver string) string {
	return "~/.grove/bin/grove-v" + normalizeVersion(ver)
}

func rootsCovered(daemonRoots, requestedRoots []string) bool {
	if len(requestedRoots) == 0 {
		return true
	}
	if len(daemonRoots) == 0 {
		return false
	}
	cleanedDaemon := make([]string, 0, len(daemonRoots))
	for _, r := range daemonRoots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		cleanedDaemon = append(cleanedDaemon, path.Clean(r))
	}
	if len(cleanedDaemon) == 0 {
		return false
	}
	for _, req := range requestedRoots {
		req = strings.TrimSpace(req)
		if req == "" {
			continue
		}
		reqClean := path.Clean(req)
		matched := false
		for _, dr := range cleanedDaemon {
			if reqClean == dr || dr == "/" || strings.HasPrefix(reqClean, dr+"/") {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func manualInstallCommand(ver, arch string) string {
	if arch == "" {
		arch = "amd64"
	}
	v := normalizeVersion(ver)
	return fmt.Sprintf(
		"mkdir -p ~/.grove/bin && curl -fsSL %s/v%s/grove-cli-v%s-linux-%s.tar.gz | tar -xz -C ~/.grove/bin grove && mv ~/.grove/bin/grove ~/.grove/bin/grove-v%s && chmod 700 ~/.grove/bin/grove-v%s",
		DefaultReleaseBaseURL, v, v, arch, v, v,
	)
}
