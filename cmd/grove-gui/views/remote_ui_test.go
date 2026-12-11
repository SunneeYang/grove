package views

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/remote/netscan"
	"grove/internal/remote/peer"
	"grove/internal/remote/ssh"
)

func testFingerprint(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func testPairingInvite(t *testing.T, addr, seed string) (uri, fp string) {
	t.Helper()
	fp = testFingerprint(seed)
	secret := make([]byte, 16)
	for i := range secret {
		secret[i] = byte(i + 1)
	}
	u, err := peer.FormatInvite(addr, fp, secret)
	if err != nil {
		t.Fatalf("FormatInvite: %v", err)
	}
	return u, fp
}

func TestSidebarSingleHostZeroDegradation(t *testing.T) {
	vm := sampleViewModel()
	vm.Hosts = nil
	nodes := flattenSidebar(vm)
	for _, n := range nodes {
		if n.kind == sidebarHost || n.kind == sidebarHostStatus {
			t.Fatalf("unexpected host node in single-host mode: %+v", n)
		}
	}

	// Single local HostSection also produces zero sidebarHost rows.
	vm.Hosts = []HostSection{
		{
			Meta:   app.HostMeta{ID: app.LocalHostID, Name: "This Mac", Kind: app.HostKindLocal, OS: "darwin"},
			Status: app.HostOnline,
			Groups: vm.Groups,
		},
	}
	nodesOne := flattenSidebar(vm)
	for _, n := range nodesOne {
		if n.kind == sidebarHost || n.kind == sidebarHostStatus {
			t.Fatalf("unexpected host node when len(Hosts)==1: %+v", n)
		}
	}
	if len(nodesOne) != len(nodes) {
		t.Fatalf("single-host node count = %d, want %d", len(nodesOne), len(nodes))
	}
}

func TestMultiHostFourLevelSidebarAndPathIsolation(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			localRepo := model.RepoSummary{
				Name: "app", Path: "/work/app", Group: "core", Branch: "main",
				WorktreeCount: 2,
				Worktrees: []model.WorktreeInfo{
					{Path: "/work/app", Branch: "main", IsMain: true},
					{Path: "/work/app-wt", Branch: "feat/local"},
				},
			}
			winRepo := model.RepoSummary{
				Name: "app", Path: "/work/app", Group: "other", Branch: "win-dev",
				StagedCount: 1, WorktreeCount: 2,
				Worktrees: []model.WorktreeInfo{
					{Path: "/work/app", Branch: "win-dev", IsMain: true},
					{Path: `C:\work\app-wt`, Branch: "feat/win"},
				},
			}

			vm := sampleViewModel()
			vm.DarkMode = dark
			vm.SelectedHostID = "win-ws"
			vm.SelectedRepoPath = "/work/app"
			vm.SelectedWorktreePath = "/work/app"
			vm.SelectedRepo = &winRepo
			vm.ExpandedRepos = map[string]bool{
				HostScopedKey("win-ws", "/work/app"): true,
			}
			vm.Hosts = []HostSection{
				{
					Meta:      app.HostMeta{ID: app.LocalHostID, Name: "This Mac", Kind: app.HostKindLocal, OS: "darwin"},
					Status:    app.HostOnline,
					Groups:    []GroupSection{{Name: "core", Repos: []model.RepoSummary{localRepo}}},
					RepoCount: 1,
				},
				{
					Meta:          app.HostMeta{ID: "win-ws", Name: "Windows Workstation", Kind: app.HostKindPeer, OS: "windows", Version: "0.4.0"},
					Status:        app.HostOnline,
					VersionBehind: true,
					Groups:        []GroupSection{{Name: "other", Repos: []model.RepoSummary{winRepo}}},
					RepoCount:     1,
					DirtyCount:    1,
				},
				{
					Meta:           app.HostMeta{ID: "linux-01", Name: "Linux Build Server", Kind: app.HostKindSSH, OS: "linux", Version: "0.4.2"},
					Status:         app.HostReconnecting,
					RetryInSeconds: 4,
					LastError:      "connection lost",
					VersionBehind:  true,
				},
			}
			vm.RemoteServer.ActiveClientCount = 2

			// Identical-path isolation: only win-ws:/work/app is expanded, NOT local:/work/app.
			if vm.IsRepoExpanded(app.LocalHostID, "/work/app") {
				t.Fatal("local:/work/app should not be expanded when only win-ws:/work/app is expanded")
			}
			if !vm.IsRepoExpanded("win-ws", "/work/app") {
				t.Fatal("win-ws:/work/app should be expanded")
			}
			if vm.IsSelectedRepo(app.LocalHostID, "/work/app") {
				t.Fatal("local:/work/app should not be selected when win-ws:/work/app is selected")
			}
			if !vm.IsSelectedRepo("win-ws", "/work/app") {
				t.Fatal("win-ws:/work/app should be selected")
			}

			nodes := flattenSidebar(vm)
			var hostCount, statusCount, winOtherGroup int
			for _, n := range nodes {
				if n.kind == sidebarHost {
					hostCount++
				}
				if n.kind == sidebarHostStatus {
					statusCount++
				}
				if n.kind == sidebarGroup && n.hostID == "win-ws" && n.group.name == "other" {
					winOtherGroup++
				}
			}
			if hostCount != 3 {
				t.Fatalf("hostCount = %d, want 3", hostCount)
			}
			if statusCount != 1 {
				t.Fatalf("statusCount = %d, want 1", statusCount)
			}
			if winOtherGroup != 0 {
				t.Fatalf("single 'other' group under host should be auto-omitted, got %d", winOtherGroup)
			}

			state := ui.NewSignal(&vm)
			var upgradedHost, retriedHost string
			act := Actions{
				UpgradeHost:   func(id string) { upgradedHost = id },
				ReconnectHost: func(id string) { retriedHost = id },
			}
			tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1440, 840)

			for _, want := range []string{
				"This Mac",
				"Windows Workstation",
				"Linux Build Server",
				"v0.4.0 ↑",
				"Reconnecting in 4s…",
				"Remote · 2",
			} {
				if !tester.HasText(want) {
					t.Fatalf("[%s] missing text %q", name, want)
				}
			}

			v6Click(t, tester, "Upgrade Linux Build Server")
			if upgradedHost != "linux-01" {
				t.Fatalf("upgradedHost = %q, want linux-01", upgradedHost)
			}
			v6Click(t, tester, "Retry connection to Linux Build Server")
			if retriedHost != "linux-01" {
				t.Fatalf("retriedHost = %q, want linux-01", retriedHost)
			}

			// Command palette aggregates online hosts with [HostName] badge.
			items, _ := buildCommandPaletteItems(&vm, NewSplitState(), state.Get, act)
			foundWin := false
			for _, it := range items {
				if it.ID == "repo:win-ws:/work/app" && strings.Contains(it.Detail, "[Windows Workstation]") {
					foundWin = true
					break
				}
			}
			if !foundWin {
				t.Fatal("command palette missing remote repo entry with [Windows Workstation] badge")
			}
		})
	}
}

func TestSettingsRemoteTabLightAndDark(t *testing.T) {
	inviteURI, serverFP := testPairingInvite(t, "100.64.0.12:29418", "server-fp")
	clientFP := testFingerprint("client-fp")

	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		t.Run(mode, func(t *testing.T) {
			cfg := config.Default()
			cfg.Roots = []string{"/work"}
			cfg.RemoteServer = config.RemoteServerConfig{
				Enabled:     true,
				Port:        29418,
				ListenAddrs: []string{"100.64.0.12", "0.0.0.0"},
			}
			cfg.Hosts = []config.HostConfig{
				{ID: "win-dev", Name: "Win Dev", Kind: config.HostKindPeer, Enabled: true, Address: "100.64.0.99:29418", CertFingerprint: testFingerprint("win")},
				{ID: "build-01", Name: "Build 01", Kind: config.HostKindSSH, Enabled: true, SSHTarget: "dev@build-01"},
			}

			vm := sampleViewModel()
			vm.DarkMode = dark
			vm.SettingsOpen = true
			vm.SettingsTab = SettingsRemote
			vm.Config = cfg
			vm.RemoteServer = RemoteServerState{
				Supported:   true,
				Running:     true,
				ServerFP:    serverFP,
				Port:        29418,
				ListenAddrs: []string{"100.64.0.12", "0.0.0.0"},
				Interfaces: []netscan.LocalInterface{
					{IP: "100.64.0.12", InterfaceName: "utun4", Kind: netscan.NetKindTailscale, Label: "Tailscale · utun4"},
					{IP: "192.168.1.5", InterfaceName: "en0", Kind: netscan.NetKindLAN, Label: "LAN · en0"},
					{IP: "127.0.0.1", InterfaceName: "lo0", Kind: netscan.NetKindLoopback, Label: "Loopback · lo0"},
				},
				BindStatuses: []peer.BindStatus{
					{Address: "100.64.0.12:29418", Active: true},
					{Address: "192.168.1.5:29418", Active: false, Error: "address not available"},
				},
				TrustedClients: []peer.TrustedClient{
					{Name: "MacBook Pro", Fingerprint: clientFP, LastRemoteIP: "100.64.0.22", LastSeenAt: time.Now().Add(-2 * time.Minute)},
				},
				ActiveClients: []peer.ActiveClient{
					{Name: "MacBook Pro", Fingerprint: clientFP, RemoteIP: "100.64.0.22", ConnCount: 1},
				},
				ActiveClientCount: 1,
				Pairing: peer.PairingWindowState{
					Active:    true,
					InviteURI: inviteURI,
					ExpiresAt: time.Now().Add(118 * time.Second),
				},
				PairingRemaining: 118,
			}

			state := ui.NewSignal(&vm)
			var (
				revokedFP string
				addOpened bool
				rescanned bool
			)
			act := Actions{
				RescanRemoteInterfaces: func() { rescanned = true },
				RevokePairedClient:     func(fp string) { revokedFP = fp },
				OpenAddComputer:        func(AddComputerMode) { addOpened = true },
				CancelPairingInvite:    func() {},
				CopyText:               func(string, string) {},
			}

			tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1440, 840)
			panel, ok := tester.AccessByRole(ui.RoleDialog, "Settings")
			if !ok {
				t.Fatal("Settings dialog not rendered")
			}

			for _, want := range []string{
				"THIS COMPUTER · REMOTE ACCESS",
				"Listening · 1 connected",
				"100.64.0.12",
				"Tailscale · utun4",
				"192.168.1.5",
				"Binding 0.0.0.0 exposes the TLS port on all interfaces",
			} {
				if !tester.HasText(want) {
					t.Fatalf("[%s] missing SettingsRemote text %q", mode, want)
				}
			}

			v6Click(t, tester, "Rescan")
			if !rescanned {
				t.Fatal("Rescan button did not trigger RescanRemoteInterfaces")
			}

			scrollSettings := func(dy float32) {
				tester.Scroll(ui.Point{X: panel.Bounds.X + panel.Bounds.W - 30, Y: panel.Bounds.Y + panel.Bounds.H/2}, 0, dy)
			}
			scrollSettings(360)
			for _, want := range []string{"01:58", "Copy Invite", "MacBook Pro"} {
				if !tester.HasText(want) {
					t.Fatalf("[%s] missing pairing/paired text %q", mode, want)
				}
			}
			tester.SetClipboard("")
			v6Click(t, tester, "Copy Invite")
			if got := tester.Clipboard(); got != inviteURI {
				t.Fatalf("clipboard = %q, want %q", got, inviteURI)
			}
			v6Click(t, tester, "Revoke MacBook Pro")
			if revokedFP != clientFP {
				t.Fatalf("revokedFP = %q, want %q", revokedFP, clientFP)
			}

			scrollSettings(400)
			for _, want := range []string{"REMOTE COMPUTERS", "Win Dev", "Build 01"} {
				if !tester.HasText(want) {
					t.Fatalf("[%s] missing remote computers text %q", mode, want)
				}
			}
			v6Click(t, tester, "+ Add Computer")
			if !addOpened {
				t.Fatal("+ Add Computer did not invoke OpenAddComputer")
			}
		})
	}
}

func TestAddComputerModalBothTabs(t *testing.T) {
	inviteURI, _ := testPairingInvite(t, "100.64.0.12:29418", "peer-test")

	vm := sampleViewModel()
	vm.AddComputer = &AddComputerModal{
		ID:   1,
		Open: true,
		Mode: AddComputerPeer,
	}
	state := ui.NewSignal(&vm)
	var (
		pairedURI  string
		pairedName string
		probedSSH  config.HostConfig
	)
	act := Actions{
		CloseAddComputer: func() {
			next := *state.Peek()
			next.AddComputer = nil
			state.Set(&next)
		},
		PairPeerHost: func(uri, name string) {
			pairedURI, pairedName = uri, name
		},
		ProbeSSHHost: func(hc config.HostConfig) {
			probedSSH = hc
		},
	}

	tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1280, 800)
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Add Computer"); !ok {
		t.Fatal("Add Computer modal not rendered")
	}

	// Tab 1: Paste invite URI -> live verified preview + Pair & Connect enabled.
	v6Click(t, tester, "Pairing Invite")
	tester.Type(inviteURI)
	if !tester.HasText("Verified Invite") || !tester.HasText("100.64.0.12:29418") {
		t.Fatal("live parsed invite preview not shown")
	}
	v6Click(t, tester, "Display Name")
	tester.Type("Windows Box")
	v6Click(t, tester, "Pair & Connect")
	if pairedURI != inviteURI || pairedName != "Windows Box" {
		t.Fatalf("PairPeerHost got (%q, %q)", pairedURI, pairedName)
	}

	// Switch to Tab 2: Linux Server (SSH)
	v6Click(t, tester, "Linux Server (SSH)")
	v6Click(t, tester, "SSH Target")
	tester.Type("-oProxyCommand=evil")
	if !tester.HasText("must not start with '-'") {
		t.Fatal("expected live validation error for '-' prefixed SSH target")
	}
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Probe Server"); !ok || !btn.Disabled {
		t.Fatalf("Probe Server must be disabled on invalid target, ok=%v disabled=%v", ok, btn.Disabled)
	}

	// Replace with valid SSH target via fresh modal
	next := *state.Peek()
	next.AddComputer = &AddComputerModal{
		ID:          2,
		Open:        true,
		Mode:        AddComputerSSH,
		Name:        "Build Server",
		SSHTarget:   "dev@build-01",
		RemoteRoots: "/home/dev/work",
	}
	state.Set(&next)
	tester.Frame()
	v6Click(t, tester, "Probe Server")
	if probedSSH.SSHTarget != "dev@build-01" || probedSSH.Name != "Build Server" || len(probedSSH.Roots) != 1 {
		t.Fatalf("ProbeSSHHost got %+v", probedSSH)
	}
}

func TestSSHConsentModalAllThreeModesAndRemoteAskPass(t *testing.T) {
	vm := sampleViewModel()
	state := ui.NewSignal(&vm)
	var lastID uint64
	var lastResp SSHConsentResponse
	act := Actions{
		SubmitSSHConsent: func(id uint64, resp SSHConsentResponse) {
			lastID, lastResp = id, resp
			next := *state.Peek()
			next.SSHConsent = nil
			state.Set(&next)
		},
	}

	tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1280, 800)

	// Mode 1: Upload consent
	next := *state.Peek()
	next.SSHConsent = &SSHConsentModal{
		ID:   10,
		Kind: SSHConsentUpload,
		UploadReq: ssh.UploadConsentRequest{
			HostName:    "Build 01",
			SSHTarget:   "dev@build-01",
			Arch:        "amd64",
			NewVersion:  "0.5.0",
			Source:      "GitHub Release HTTPS",
			Destination: "~/.grove/bin/grove-v0.5.0",
		},
	}
	state.Set(&next)
	tester.Frame()
	if !tester.HasText("Linux (amd64)") || !tester.HasText("~/.grove/bin/grove-v0.5.0") {
		t.Fatal("Upload consent modal missing details")
	}
	v6Click(t, tester, "Upload & Start Service")
	if lastID != 10 || !lastResp.Allowed {
		t.Fatalf("upload consent got id=%d resp=%+v", lastID, lastResp)
	}

	// Mode 2: Start consent + Remember
	next = *state.Peek()
	next.SSHConsent = &SSHConsentModal{
		ID:   11,
		Kind: SSHConsentStart,
		StartReq: ssh.StartConsentRequest{
			HostName:  "Build 01",
			SSHTarget: "dev@build-01",
			Command:   "~/.grove/bin/grove-v0.5.0 remote-serve --stdio",
			Lifecycle: "Exits automatically when the SSH connection closes.",
		},
	}
	state.Set(&next)
	tester.Frame()
	v6Click(t, tester, "Remember auto-start for this host")
	v6Click(t, tester, "Allow & Connect")
	if lastID != 11 || !lastResp.Allowed || !lastResp.Remember {
		t.Fatalf("start consent got id=%d resp=%+v", lastID, lastResp)
	}

	// Mode 3a: Upgrade self-managed daemon
	next = *state.Peek()
	next.SSHConsent = &SSHConsentModal{
		ID:   12,
		Kind: SSHConsentUpgrade,
		UpgradeReq: ssh.UpgradeConsentRequest{
			HostName:         "Build 01",
			OldVersion:       "0.4.0",
			NewVersion:       "0.5.0",
			DaemonRunning:    true,
			CanRestartDaemon: true,
		},
	}
	state.Set(&next)
	tester.Frame()
	v6Click(t, tester, "Upload v0.5.0 & Restart Service")
	if lastID != 12 || lastResp.UpgradeDecision != ssh.UpgradeDecisionUpgradeRestart {
		t.Fatalf("upgrade consent got id=%d resp=%+v", lastID, lastResp)
	}

	// Mode 3b: Upgrade systemd bypass
	next = *state.Peek()
	next.SSHConsent = &SSHConsentModal{
		ID:   13,
		Kind: SSHConsentUpgrade,
		UpgradeReq: ssh.UpgradeConsentRequest{
			HostName:            "Build 01",
			OldVersion:          "0.4.0",
			NewVersion:          "0.5.0",
			DaemonRunning:       true,
			BypassSystemdDaemon: true,
		},
	}
	state.Set(&next)
	tester.Frame()
	v6Click(t, tester, "Upload v0.5.0 & Bypass systemd")
	if lastID != 13 || lastResp.UpgradeDecision != ssh.UpgradeDecisionBypassSystemd {
		t.Fatalf("systemd bypass consent got id=%d resp=%+v", lastID, lastResp)
	}

	// Remote-tagged AskPassModal
	next = *state.Peek()
	next.AskPassPrompt = &AskPassPrompt{
		ID:           99,
		Prompt:       "Password for 'https://github.com':",
		Kind:         gitexec.AskPassHTTPSSecret,
		IsSecret:     true,
		RemoteHost:   "Linux Build Server",
		RemoteAction: "git fetch",
	}
	state.Set(&next)
	tester.Frame()
	for _, want := range []string{
		"Linux Build Server · git fetch",
		"Sent encrypted to remote host only — never stored locally.",
	} {
		if !tester.HasText(want) {
			t.Fatalf("remote AskPass modal missing %q", want)
		}
	}
}
