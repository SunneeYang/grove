package runtime

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strings"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/remote/netscan"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	"grove/internal/remote/ssh"
)

// IsPermissionDenied reports whether err is a remote RPC permission-denied error.
func IsPermissionDenied(err error) bool {
	return errors.Is(err, rpc.ErrPermissionDenied)
}

// LocalHostDisplayName returns a friendly name for this machine (hostname trimmed of ".local",
// falling back to an OS-appropriate label).
func LocalHostDisplayName() string {
	if h, err := os.Hostname(); err == nil {
		h = strings.TrimSpace(h)
		h = strings.TrimSuffix(h, ".local")
		if h != "" {
			return h
		}
	}
	switch runtime.GOOS {
	case "darwin":
		return "This Mac"
	case "windows":
		return "This PC"
	default:
		return "This Computer"
	}
}

// GenerateHostID derives a unique, URL-safe, lowercase host ID from name that does not collide
// with app.LocalHostID or any ID in existing.
func GenerateHostID(name string, existing []config.HostConfig) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" || base == app.LocalHostID {
		base = "remote-host"
	}

	taken := make(map[string]bool, len(existing)+1)
	taken[app.LocalHostID] = true
	for _, h := range existing {
		taken[h.ID] = true
	}
	if !taken[base] {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if !taken[cand] {
			return cand
		}
	}
}

// ListenAddrMatchesIP reports whether a configured listen_addrs entry (bare IP, bracketed IPv6,
// or ip:port) targets the given IP address.
func ListenAddrMatchesIP(entry, ip string, defaultPort int) bool {
	trimmed := strings.TrimSpace(entry)
	targetIP := strings.TrimSpace(ip)
	if trimmed == "" || targetIP == "" {
		return false
	}
	if trimmed == targetIP {
		return true
	}
	if defaultPort <= 0 {
		defaultPort = config.DefaultRemoteServerPort
	}

	var host string
	if hp, _, err := netscan.ParseBindAddress(trimmed, defaultPort); err == nil {
		if h, _, splitErr := net.SplitHostPort(hp); splitErr == nil {
			host = h
		}
	} else if h, _, splitErr := net.SplitHostPort(trimmed); splitErr == nil {
		host = h
	} else {
		host = strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
	}

	if host == targetIP {
		return true
	}
	a, errA := netip.ParseAddr(host)
	b, errB := netip.ParseAddr(targetIP)
	if errA == nil && errB == nil {
		return a.Unmap() == b.Unmap()
	}
	return false
}

// FormatHostIDOrLocal normalizes an empty hostID to app.LocalHostID.
func FormatHostIDOrLocal(hostID string) string {
	if strings.TrimSpace(hostID) == "" {
		return app.LocalHostID
	}
	return hostID
}

// ParseInvite parses and strictly validates a grove-pair:// pairing URI.
func ParseInvite(raw string) (peer.ParsedInvite, error) {
	return peer.ParseInvite(raw)
}

// ValidateSSHHostConfig validates SSH target, remote_bin, and upload_source fields.
func ValidateSSHHostConfig(hc config.HostConfig) error {
	return ssh.ValidateHostConfig(hc)
}

func cloneHostConfig(hc config.HostConfig) config.HostConfig {
	hc.Roots = slices.Clone(hc.Roots)
	hc.HiddenRepos = slices.Clone(hc.HiddenRepos)
	hc.HiddenDirs = slices.Clone(hc.HiddenDirs)
	hc.PinnedRepos = slices.Clone(hc.PinnedRepos)
	hc.CollapsedGroups = slices.Clone(hc.CollapsedGroups)
	return hc
}

func cloneRepoSummaries(repos []model.RepoSummary) []model.RepoSummary {
	if repos == nil {
		return nil
	}
	out := make([]model.RepoSummary, len(repos))
	for i, r := range repos {
		r.Worktrees = slices.Clone(r.Worktrees)
		out[i] = r
	}
	return out
}
