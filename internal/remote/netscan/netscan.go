package netscan

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// NetKind classifies a local network interface address.
type NetKind string

const (
	NetKindTailscale NetKind = "tailscale"
	NetKindLAN       NetKind = "lan"
	NetKindLoopback  NetKind = "loopback"
	NetKindOther     NetKind = "other"
)

// LocalInterface describes a bindable local network address discovered on this host.
type LocalInterface struct {
	IP            string
	InterfaceName string
	Kind          NetKind
	Label         string
	IsIPv6        bool
}

var (
	tailscaleCGNATPrefix = netip.MustParsePrefix("100.64.0.0/10")
	tailscaleIPv6Prefix  = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

type rawInterface struct {
	name  string
	flags net.Flags
	addrs []net.Addr
}

// Scan inspects active local network interfaces and returns bindable addresses
// sorted deterministically: Tailscale -> LAN -> Loopback -> Other, IPv4 before IPv6, then IP.
func Scan() ([]LocalInterface, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list network interfaces: %w", err)
	}
	raw := make([]rawInterface, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		raw = append(raw, rawInterface{
			name:  iface.Name,
			flags: iface.Flags,
			addrs: addrs,
		})
	}
	return scanInterfaces(raw), nil
}

func scanInterfaces(ifaces []rawInterface) []LocalInterface {
	type dedupKey struct {
		ip   string
		name string
	}
	seen := make(map[dedupKey]struct{})
	var out []LocalInterface

	for _, iface := range ifaces {
		if iface.flags&net.FlagUp == 0 {
			continue
		}
		for _, a := range iface.addrs {
			addr, ok := extractAddr(a)
			if !ok || !isBindableAddr(addr) {
				continue
			}
			ipStr := addr.String()
			key := dedupKey{ip: ipStr, name: iface.name}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}

			kind := classifyAddr(addr, iface.name)
			out = append(out, LocalInterface{
				IP:            ipStr,
				InterfaceName: iface.name,
				Kind:          kind,
				Label:         formatLabel(kind, iface.name),
				IsIPv6:        addr.Is6(),
			})
		}
	}

	slices.SortFunc(out, func(a, b LocalInterface) int {
		if c := cmp.Compare(kindOrder(a.Kind), kindOrder(b.Kind)); c != 0 {
			return c
		}
		if a.IsIPv6 != b.IsIPv6 {
			if !a.IsIPv6 {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(a.IP, b.IP); c != 0 {
			return c
		}
		return cmp.Compare(a.InterfaceName, b.InterfaceName)
	})
	return out
}

func extractAddr(a net.Addr) (netip.Addr, bool) {
	var ip net.IP
	switch v := a.(type) {
	case *net.IPNet:
		ip = v.IP
	case *net.IPAddr:
		ip = v.IP
	default:
		return netip.Addr{}, false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return netip.Addr{}, false
	}
	return addr.Unmap().WithZone(""), true
}

func isBindableAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	if addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return false
	}
	return true
}

func classifyAddr(addr netip.Addr, ifaceName string) NetKind {
	if addr.IsLoopback() {
		return NetKindLoopback
	}
	if tailscaleCGNATPrefix.Contains(addr) || tailscaleIPv6Prefix.Contains(addr) {
		return NetKindTailscale
	}
	lower := strings.ToLower(ifaceName)
	if strings.HasPrefix(lower, "tailscale") || strings.HasPrefix(lower, "wg") {
		return NetKindTailscale
	}
	if addr.IsPrivate() {
		return NetKindLAN
	}
	return NetKindOther
}

func kindOrder(k NetKind) int {
	switch k {
	case NetKindTailscale:
		return 0
	case NetKindLAN:
		return 1
	case NetKindLoopback:
		return 2
	default:
		return 3
	}
}

func formatLabel(kind NetKind, ifaceName string) string {
	var prefix string
	switch kind {
	case NetKindTailscale:
		prefix = "Tailscale"
	case NetKindLAN:
		prefix = "LAN"
	case NetKindLoopback:
		prefix = "Loopback"
	default:
		prefix = "Other"
	}
	if ifaceName == "" {
		return prefix
	}
	return prefix + " · " + ifaceName
}

// ParseBindAddress normalizes a bare IP ("100.64.0.12", "::1"), bracketed IPv6 ("[::1]"),
// or host:port ("192.168.1.5:29418", "[::1]:29418", ":29418") into a host:port string.
// Wildcard binds ("0.0.0.0", "::", ":port") are flagged via isWildcard = true.
func ParseBindAddress(raw string, defaultPort int) (hostPort string, isWildcard bool, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, errors.New("bind address is empty")
	}

	// Bare IP (IPv4 or unbracketed IPv6 like "::1" or "::").
	if addr, parseErr := netip.ParseAddr(s); parseErr == nil {
		if defaultPort < 1 || defaultPort > 65535 {
			return "", false, fmt.Errorf("invalid default port %d", defaultPort)
		}
		addr = addr.Unmap()
		return net.JoinHostPort(addr.String(), strconv.Itoa(defaultPort)), addr.IsUnspecified(), nil
	}

	// Bracketed IPv6 without a port, e.g. "[::1]".
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		inner := s[1 : len(s)-1]
		addr, parseErr := netip.ParseAddr(inner)
		if parseErr != nil {
			return "", false, fmt.Errorf("invalid IPv6 bind address %q", raw)
		}
		if defaultPort < 1 || defaultPort > 65535 {
			return "", false, fmt.Errorf("invalid default port %d", defaultPort)
		}
		addr = addr.Unmap()
		return net.JoinHostPort(addr.String(), strconv.Itoa(defaultPort)), addr.IsUnspecified(), nil
	}

	host, portStr, splitErr := net.SplitHostPort(s)
	if splitErr != nil {
		return "", false, fmt.Errorf("invalid bind address %q: %w", raw, splitErr)
	}
	port, portErr := parsePort(portStr)
	if portErr != nil {
		return "", false, fmt.Errorf("invalid port in bind address %q: %w", raw, portErr)
	}

	if host == "" {
		return ":" + strconv.Itoa(port), true, nil
	}

	addr, parseErr := netip.ParseAddr(host)
	if parseErr != nil {
		return "", false, fmt.Errorf("invalid IP in bind address %q", raw)
	}
	addr = addr.Unmap()
	return net.JoinHostPort(addr.String(), strconv.Itoa(port)), addr.IsUnspecified(), nil
}

func parsePort(s string) (int, error) {
	if s == "" {
		return 0, errors.New("port is empty")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("port must be numeric")
		}
	}
	p, err := strconv.Atoi(s)
	if err != nil || p < 0 || p > 65535 {
		return 0, errors.New("port out of range 0..65535")
	}
	return p, nil
}
