package netscan

import (
	"net"
	"testing"
)

func ipNet(cidr string) net.Addr {
	ip, network, err := net.ParseCIDR(cidr)
	if err != nil {
		panic(err)
	}
	return &net.IPNet{IP: ip, Mask: network.Mask}
}

func TestScanInterfacesClassificationFilteringAndSorting(t *testing.T) {
	input := []rawInterface{
		{
			name:  "en9",
			flags: 0, // down interface must be skipped
			addrs: []net.Addr{ipNet("192.168.1.99/24")},
		},
		{
			name:  "lo0",
			flags: net.FlagUp | net.FlagLoopback,
			addrs: []net.Addr{
				ipNet("::1/128"),
				ipNet("127.0.0.1/8"),
				ipNet("fe80::1/64"), // link-local skipped
			},
		},
		{
			name:  "en0",
			flags: net.FlagUp | net.FlagBroadcast,
			addrs: []net.Addr{
				ipNet("192.168.1.20/24"),
				ipNet("10.0.0.5/24"),
				ipNet("172.16.4.2/16"),
				ipNet("fd12:3456:789a::1/64"),
				ipNet("169.254.10.20/16"), // IPv4 link-local skipped
				ipNet("fe80::abcd/64"),    // IPv6 link-local skipped
				ipNet("224.0.0.251/32"),   // multicast skipped
				ipNet("ff02::1/128"),      // IPv6 multicast skipped
				ipNet("0.0.0.0/32"),       // unspecified skipped
				ipNet("::/128"),           // unspecified skipped
				ipNet("203.0.113.10/24"),  // public -> Other
				ipNet("2001:db8::1/64"),   // public IPv6 -> Other
				ipNet("172.32.0.1/16"),    // outside RFC1918 -> Other
				ipNet("100.128.0.1/16"),   // outside 100.64/10 -> Other
			},
		},
		{
			name:  "utun4",
			flags: net.FlagUp | net.FlagPointToPoint,
			addrs: []net.Addr{
				ipNet("100.64.0.12/32"),
				ipNet("fd7a:115c:a1e0::42/128"),
				ipNet("192.168.50.1/24"), // utun with LAN IP stays LAN
			},
		},
		{
			name:  "wg0",
			flags: net.FlagUp | net.FlagPointToPoint,
			addrs: []net.Addr{
				ipNet("10.88.0.2/24"), // wg* interface -> Tailscale
			},
		},
		{
			name:  "tailscale0",
			flags: net.FlagUp,
			addrs: []net.Addr{
				ipNet("100.100.1.2/32"),
			},
		},
	}

	got := scanInterfaces(input)
	want := []LocalInterface{
		{IP: "10.88.0.2", InterfaceName: "wg0", Kind: NetKindTailscale, Label: "Tailscale · wg0", IsIPv6: false},
		{IP: "100.100.1.2", InterfaceName: "tailscale0", Kind: NetKindTailscale, Label: "Tailscale · tailscale0", IsIPv6: false},
		{IP: "100.64.0.12", InterfaceName: "utun4", Kind: NetKindTailscale, Label: "Tailscale · utun4", IsIPv6: false},
		{IP: "fd7a:115c:a1e0::42", InterfaceName: "utun4", Kind: NetKindTailscale, Label: "Tailscale · utun4", IsIPv6: true},

		{IP: "10.0.0.5", InterfaceName: "en0", Kind: NetKindLAN, Label: "LAN · en0", IsIPv6: false},
		{IP: "172.16.4.2", InterfaceName: "en0", Kind: NetKindLAN, Label: "LAN · en0", IsIPv6: false},
		{IP: "192.168.1.20", InterfaceName: "en0", Kind: NetKindLAN, Label: "LAN · en0", IsIPv6: false},
		{IP: "192.168.50.1", InterfaceName: "utun4", Kind: NetKindLAN, Label: "LAN · utun4", IsIPv6: false},
		{IP: "fd12:3456:789a::1", InterfaceName: "en0", Kind: NetKindLAN, Label: "LAN · en0", IsIPv6: true},

		{IP: "127.0.0.1", InterfaceName: "lo0", Kind: NetKindLoopback, Label: "Loopback · lo0", IsIPv6: false},
		{IP: "::1", InterfaceName: "lo0", Kind: NetKindLoopback, Label: "Loopback · lo0", IsIPv6: true},

		{IP: "100.128.0.1", InterfaceName: "en0", Kind: NetKindOther, Label: "Other · en0", IsIPv6: false},
		{IP: "172.32.0.1", InterfaceName: "en0", Kind: NetKindOther, Label: "Other · en0", IsIPv6: false},
		{IP: "203.0.113.10", InterfaceName: "en0", Kind: NetKindOther, Label: "Other · en0", IsIPv6: false},
		{IP: "2001:db8::1", InterfaceName: "en0", Kind: NetKindOther, Label: "Other · en0", IsIPv6: true},
	}

	if len(got) != len(want) {
		t.Fatalf("got %d interfaces, want %d\ngot:  %#v\nwant: %#v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("index %d: got %#v, want %#v", i, got[i], want[i])
		}
	}
}

func TestScanLiveHost(t *testing.T) {
	ifaces, err := Scan()
	if err != nil {
		t.Fatalf("Scan() failed: %v", err)
	}
	for _, iface := range ifaces {
		if iface.IP == "" || iface.Label == "" {
			t.Errorf("unexpected empty fields in %#v", iface)
		}
	}
}

func TestParseBindAddress(t *testing.T) {
	tests := []struct {
		name        string
		raw         string
		defaultPort int
		wantAddr    string
		wantWild    bool
		wantErr     bool
	}{
		{name: "bare ipv4", raw: "100.64.0.12", defaultPort: 29418, wantAddr: "100.64.0.12:29418"},
		{name: "ipv4 with port", raw: "192.168.1.5:30000", defaultPort: 29418, wantAddr: "192.168.1.5:30000"},
		{name: "ipv4 ephemeral port", raw: "127.0.0.1:0", defaultPort: 29418, wantAddr: "127.0.0.1:0"},
		{name: "ipv4 wildcard bare", raw: "0.0.0.0", defaultPort: 29418, wantAddr: "0.0.0.0:29418", wantWild: true},
		{name: "ipv4 wildcard with port", raw: "0.0.0.0:29418", defaultPort: 29418, wantAddr: "0.0.0.0:29418", wantWild: true},
		{name: "bare ipv6 loopback", raw: "::1", defaultPort: 29418, wantAddr: "[::1]:29418"},
		{name: "bracketed ipv6 no port", raw: "[::1]", defaultPort: 29418, wantAddr: "[::1]:29418"},
		{name: "bracketed ipv6 with port", raw: "[::1]:29418", defaultPort: 29418, wantAddr: "[::1]:29418"},
		{name: "bare ipv6 wildcard", raw: "::", defaultPort: 29418, wantAddr: "[::]:29418", wantWild: true},
		{name: "bracketed ipv6 wildcard", raw: "[::]:29418", defaultPort: 29418, wantAddr: "[::]:29418", wantWild: true},
		{name: "empty host port wildcard", raw: ":29418", defaultPort: 29418, wantAddr: ":29418", wantWild: true},
		{name: "whitespace trimmed", raw: "  100.64.0.12  ", defaultPort: 29418, wantAddr: "100.64.0.12:29418"},
		{name: "empty string", raw: "   ", defaultPort: 29418, wantErr: true},
		{name: "invalid ip", raw: "not-an-ip:29418", defaultPort: 29418, wantErr: true},
		{name: "port out of range", raw: "127.0.0.1:70000", defaultPort: 29418, wantErr: true},
		{name: "non numeric port", raw: "127.0.0.1:ssh", defaultPort: 29418, wantErr: true},
		{name: "invalid default port", raw: "127.0.0.1", defaultPort: 0, wantErr: true},
		{name: "invalid bracketed ipv6", raw: "[not-v6]", defaultPort: 29418, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotAddr, gotWild, err := ParseBindAddress(tc.raw, tc.defaultPort)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseBindAddress(%q, %d) expected error, got (%q, %v)", tc.raw, tc.defaultPort, gotAddr, gotWild)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseBindAddress(%q, %d) unexpected error: %v", tc.raw, tc.defaultPort, err)
			}
			if gotAddr != tc.wantAddr || gotWild != tc.wantWild {
				t.Errorf("ParseBindAddress(%q, %d) = (%q, %v), want (%q, %v)", tc.raw, tc.defaultPort, gotAddr, gotWild, tc.wantAddr, tc.wantWild)
			}
		})
	}
}
