package views

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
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
				"This computer",
				"Share this computer",
				"Listening",
				"1 active",
				"01:58",
				"Copy Invite",
				"Binding 0.0.0.0 exposes the TLS port on all interfaces",
			} {
				if !tester.HasText(want) {
					t.Fatalf("[%s] missing Hosts & Roots text %q", mode, want)
				}
			}

			scrollSettings := func(dy float32) {
				tester.Scroll(ui.Point{X: panel.Bounds.X + panel.Bounds.W - 30, Y: panel.Bounds.Y + panel.Bounds.H/2}, 0, dy)
			}

			tester.SetClipboard("")
			v6Click(t, tester, "Copy Invite")
			if got := tester.Clipboard(); got != inviteURI {
				t.Fatalf("clipboard = %q, want %q", got, inviteURI)
			}

			// Expand Network & port disclosure
			scrollSettings(220)
			v6Click(t, tester, "Network & port")
			scrollSettings(220)
			for _, want := range []string{"100.64.0.12", "Tailscale · utun4", "192.168.1.5"} {
				if !tester.HasText(want) {
					t.Fatalf("[%s] missing Network & port text %q", mode, want)
				}
			}
			v6Click(t, tester, "Rescan")
			if !rescanned {
				t.Fatal("Rescan button did not trigger RescanRemoteInterfaces")
			}

			// Collapse Network & port, expand Paired devices
			scrollSettings(-220)
			v6Click(t, tester, "Network & port")
			scrollSettings(240)
			v6Click(t, tester, "Paired devices")
			scrollSettings(140)
			if !tester.HasText("MacBook Pro") {
				t.Fatalf("[%s] missing paired client MacBook Pro", mode)
			}
			v6Click(t, tester, "Revoke MacBook Pro")
			if revokedFP != clientFP {
				t.Fatalf("revokedFP = %q, want %q", revokedFP, clientFP)
			}

			scrollSettings(400)
			for _, want := range []string{"Remote computers", "Win Dev", "Build 01"} {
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
	if untracked := tester.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads in TestAddComputerModalBothTabs: %v", untracked)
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

	// Mode 3b: Upgrade systemd bypass at large UI font size (buttons must stay inside dialog bounds)
	next = *state.Peek()
	next.UIFontSize = 17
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
	if panel, ok := tester.Find("Upgrade Remote Grove Server"); ok {
		for _, label := range []string{"Cancel", "Continue with v0.4.0", "Upload v0.5.0 & Bypass systemd"} {
			btn, ok := tester.Find(label)
			if !ok {
				t.Fatalf("missing upgrade footer button %q", label)
			}
			if btn.X < panel.X || btn.X+btn.W > panel.X+panel.W {
				t.Fatalf("upgrade footer button %q %+v overflows dialog panel %+v", label, btn, panel)
			}
		}
	}
	v6Click(t, tester, "Upload v0.5.0 & Bypass systemd")
	if lastID != 13 || lastResp.UpgradeDecision != ssh.UpgradeDecisionBypassSystemd {
		t.Fatalf("systemd bypass consent got id=%d resp=%+v", lastID, lastResp)
	}

	// Remote-tagged AskPassModal
	next = *state.Peek()
	next.UIFontSize = 0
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
	if untracked := tester.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads in SSH consent / AskPass modals: %v", untracked)
	}
}

func TestAddComputerModalPeerMultiRoots(t *testing.T) {
	inviteURI, _ := testPairingInvite(t, "100.64.0.12:29418", "peer-multi-roots")

	for _, dark := range []bool{false, true} {
		modeName := "light"
		if dark {
			modeName = "dark"
		}
		t.Run(modeName, func(t *testing.T) {
			vm := sampleViewModel()
			vm.DarkMode = dark
			vm.AddComputer = &AddComputerModal{
				ID:   1,
				Open: true,
				Mode: AddComputerPeer,
			}
			state := ui.NewSignal(&vm)

			var (
				gotURI   string
				gotName  string
				gotRoots []string
			)
			act := Actions{
				PairPeerHostWithRoots: func(uri, name string, roots []string) {
					gotURI, gotName, gotRoots = uri, name, slices.Clone(roots)
				},
			}

			tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1280, 800)
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads on Add Peer modal: %v", modeName, untracked)
			}

			v6Click(t, tester, "Pairing Invite")
			tester.Type(inviteURI)
			v6Click(t, tester, "Display Name")
			tester.Type("Windows Box")

			// Add first root explicitly via + Add.
			v6Click(t, tester, "Remote Roots")
			tester.Type(`D:\work`)
			v6Click(t, tester, "+ Add")
			if !tester.HasText(`D:\work`) {
				t.Fatalf("[%s] added root D:\\work not rendered", modeName)
			}

			// Leave uncommitted comma-separated POSIX + tilde paths in draft and submit directly.
			v6Click(t, tester, "Remote Roots")
			tester.Type(`/srv/repos, ~/projects, D:\work`)
			v6Click(t, tester, "Pair & Connect")

			wantRoots := []string{`D:\work`, "/srv/repos", "~/projects"}
			if gotURI != inviteURI || gotName != "Windows Box" || !slices.Equal(gotRoots, wantRoots) {
				t.Fatalf("[%s] PairPeerHostWithRoots got (%q, %q, %v), want (%q, %q, %v)",
					modeName, gotURI, gotName, gotRoots, inviteURI, "Windows Box", wantRoots)
			}
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads after Add Peer interactions: %v", modeName, untracked)
			}
		})
	}
}

func TestEditPeerComputerModalMultiRoots(t *testing.T) {
	for _, dark := range []bool{false, true} {
		modeName := "light"
		if dark {
			modeName = "dark"
		}
		t.Run(modeName, func(t *testing.T) {
			vm := sampleViewModel()
			vm.DarkMode = dark
			vm.AddComputer = &AddComputerModal{
				ID:         5,
				Open:       true,
				Mode:       AddComputerPeer,
				EditHostID: "win-peer",
				Name:       "Old Win Box",
				Address:    "100.64.0.12:29418",
				Roots:      []string{`D:\work`, `E:\games`},
			}
			state := ui.NewSignal(&vm)

			var (
				savedID    string
				savedName  string
				savedRoots []string
			)
			act := Actions{
				SavePeerHost: func(hostID, displayName string, roots []string) {
					savedID, savedName, savedRoots = hostID, displayName, slices.Clone(roots)
				},
			}

			tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1280, 800)
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads on Edit Peer modal: %v", modeName, untracked)
			}
			if _, ok := tester.AccessByRole(ui.RoleDialog, "Edit Computer"); !ok {
				t.Fatalf("[%s] Edit Computer dialog not rendered", modeName)
			}
			if _, ok := tester.AccessNamed("Pairing Invite"); ok {
				t.Fatalf("[%s] Pairing Invite must not be shown in Edit Peer mode", modeName)
			}
			for _, want := range []string{"Peer Address", "100.64.0.12:29418", `D:\work`, `E:\games`} {
				if !tester.HasText(want) {
					t.Fatalf("[%s] Edit Peer modal missing %q", modeName, want)
				}
			}
			if btn, ok := tester.AccessByRole(ui.RoleButton, "Save Changes"); !ok || btn.Disabled {
				t.Fatalf("[%s] Save Changes must be enabled without invite, ok=%v disabled=%v", modeName, ok, btn.Disabled)
			}

			// Rename, remove D:\work, and add F:\code.
			v6Click(t, tester, "Display Name")
			tester.Key(ui.Cmd, ui.KeyA)
			tester.Type("Renamed Win")
			v6Click(t, tester, `Remove directory D:\work`)
			v6Click(t, tester, "Remote Roots")
			tester.Type(`F:\code`)
			v6Click(t, tester, "+ Add")
			v6Click(t, tester, "Save Changes")

			wantRoots := []string{`E:\games`, `F:\code`}
			if savedID != "win-peer" || savedName != "Renamed Win" || !slices.Equal(savedRoots, wantRoots) {
				t.Fatalf("[%s] SavePeerHost got (%q, %q, %v), want (%q, %q, %v)",
					modeName, savedID, savedName, savedRoots, "win-peer", "Renamed Win", wantRoots)
			}
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads after Edit Peer interactions: %v", modeName, untracked)
			}
		})
	}
}

func TestAddAndEditSSHComputerModalMultiRoots(t *testing.T) {
	for _, dark := range []bool{false, true} {
		modeName := "light"
		if dark {
			modeName = "dark"
		}
		t.Run(modeName, func(t *testing.T) {
			vm := sampleViewModel()
			vm.DarkMode = dark
			vm.AddComputer = &AddComputerModal{
				ID:   10,
				Open: true,
				Mode: AddComputerSSH,
			}
			state := ui.NewSignal(&vm)

			var probed config.HostConfig
			act := Actions{
				ProbeSSHHost: func(hc config.HostConfig) {
					probed = hc
				},
			}

			tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1280, 800)
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads on Add SSH modal: %v", modeName, untracked)
			}

			v6Click(t, tester, "SSH Display Name")
			tester.Type("Linux Build")
			v6Click(t, tester, "SSH Target")
			tester.Type("dev@build-01")
			v6Click(t, tester, "Remote Roots")
			tester.Type("/srv/repos, ~/work, /srv/repos")
			v6Click(t, tester, "+ Add")
			v6Click(t, tester, "Remote Roots")
			tester.Type("/opt/code")
			v6Click(t, tester, "Probe Server")

			wantAdd := []string{"/srv/repos", "~/work", "/opt/code"}
			if probed.Name != "Linux Build" || probed.SSHTarget != "dev@build-01" || !slices.Equal(probed.Roots, wantAdd) {
				t.Fatalf("[%s] Add SSH ProbeSSHHost got %+v, want roots %v", modeName, probed, wantAdd)
			}

			// Switch to Edit SSH modal with pre-populated roots.
			next := *state.Peek()
			next.AddComputer = &AddComputerModal{
				ID:         11,
				Open:       true,
				Mode:       AddComputerSSH,
				EditHostID: "build-01",
				Name:       "Linux Build",
				SSHTarget:  "dev@build-01",
				Roots:      []string{"/srv/a", "/srv/b"},
			}
			state.Set(&next)
			tester.Frame()

			v6Click(t, tester, "Remove directory /srv/a")
			v6Click(t, tester, "Remote Roots")
			tester.Type("/srv/c")
			v6Click(t, tester, "Save & Probe")

			wantEdit := []string{"/srv/b", "/srv/c"}
			if probed.ID != "build-01" || !slices.Equal(probed.Roots, wantEdit) {
				t.Fatalf("[%s] Edit SSH ProbeSSHHost got %+v, want ID=build-01 roots=%v", modeName, probed, wantEdit)
			}
			if untracked := tester.Untracked(); len(untracked) > 0 {
				t.Fatalf("[%s] untracked signal reads after SSH modal interactions: %v", modeName, untracked)
			}
		})
	}
}

func TestAddComputerModalRejectsControlCharRoots(t *testing.T) {
	vm := sampleViewModel()
	vm.AddComputer = &AddComputerModal{
		ID:         20,
		Open:       true,
		Mode:       AddComputerPeer,
		EditHostID: "win-peer",
		Name:       "Win Peer",
		Address:    "100.64.0.12:29418",
		Roots:      []string{"/srv/bad\x07dir"},
	}
	state := ui.NewSignal(&vm)
	var saved bool
	act := Actions{
		SavePeerHost: func(string, string, []string) { saved = true },
	}
	tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1280, 800)
	v6Click(t, tester, "Save Changes")
	if saved {
		t.Fatal("SavePeerHost must not run when roots contain control characters")
	}
	if !tester.HasText("control characters") {
		t.Fatal("expected inline control characters validation error")
	}

	// Verify SSH also rejects control characters in roots.
	var probed bool
	act.ProbeSSHHost = func(config.HostConfig) { probed = true }
	next := *state.Peek()
	next.AddComputer = &AddComputerModal{
		ID:        21,
		Open:      true,
		Mode:      AddComputerSSH,
		SSHTarget: "dev@build-01",
		Roots:     []string{"/srv/bad\x7fdir"},
	}
	state.Set(&next)
	tester.Frame()
	v6Click(t, tester, "Probe Server")
	if probed {
		t.Fatal("ProbeSSHHost must not run when roots contain control characters")
	}
	if !tester.HasText("control characters") {
		t.Fatal("expected inline control characters validation error on SSH modal")
	}
	if untracked := tester.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads: %v", untracked)
	}
}

func TestSettingsWorkspaceHiddenDirectories(t *testing.T) {
	for _, dark := range []bool{false, true} {
		modeName := "light"
		if dark {
			modeName = "dark"
		}
		t.Run(modeName, func(t *testing.T) {
			cfg := config.Default()
			cfg.Roots = []string{"/work"}
			vm := sampleViewModel()
			vm.DarkMode = dark
			vm.SettingsOpen = true
			vm.SettingsTab = SettingsWorkspace
			vm.Config = cfg
			state := ui.NewSignal(&vm)

			var (
				savedCfg    config.Config
				savedTab    SettingsTab
				savedRescan bool
				saveCount   int
			)
			act := Actions{
				SaveConfig: func(next config.Config, tab SettingsTab, rescan bool) error {
					savedCfg, savedTab, savedRescan = next, tab, rescan
					saveCount++
					return nil
				},
			}

			tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1440, 840)
			panel, ok := tester.AccessByRole(ui.RoleDialog, "Settings")
			if !ok {
				t.Fatalf("[%s] Settings dialog not rendered", modeName)
			}
			tester.Scroll(ui.Point{X: panel.Bounds.X + panel.Bounds.W - 30, Y: panel.Bounds.Y + panel.Bounds.H/2}, 0, 400)
			v6Click(t, tester, "Hidden items & group order")
			tester.Scroll(ui.Point{X: panel.Bounds.X + panel.Bounds.W - 30, Y: panel.Bounds.Y + panel.Bounds.H/2}, 0, 400)
			if !tester.HasText("Hidden Directories") {
				t.Fatalf("[%s] Hidden Directories field not rendered in SettingsHosts", modeName)
			}
			v6Click(t, tester, "Hidden Directories")
			tester.Type("archive, ~/work/legacy")
			v6Click(t, tester, "Save & Rescan")

			want := []string{"archive", "~/work/legacy"}
			if saveCount != 1 || savedTab != SettingsHosts || !savedRescan || !slices.Equal(savedCfg.Groups.HiddenDirs, want) {
				t.Fatalf("[%s] SaveConfig got count=%d tab=%v rescan=%v hiddenDirs=%v, want rescan=true hiddenDirs=%v",
					modeName, saveCount, savedTab, savedRescan, savedCfg.Groups.HiddenDirs, want)
			}
		})
	}
}

func TestSettingsShareThisComputerCollapsedWhenOff(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/work"}
	vm := sampleViewModel()
	vm.SettingsOpen = true
	vm.SettingsTab = SettingsHosts
	vm.Config = cfg
	vm.RemoteServer = RemoteServerState{
		Supported: true,
		Running:   false,
		Port:      29418,
		Interfaces: []netscan.LocalInterface{
			{IP: "100.64.0.12", InterfaceName: "utun4", Kind: netscan.NetKindTailscale, Label: "Tailscale · utun4"},
		},
	}
	state := ui.NewSignal(&vm)
	var relayToggled []bool
	act := Actions{
		ToggleRemoteServer: func(enabled bool) {
			next := *state.Peek()
			nc := next.Config.Clone()
			nc.RemoteServer.Enabled = enabled
			next.Config = &nc
			next.RemoteServer.Running = enabled
			state.Set(&next)
		},
		TogglePeerRelay: func(enabled bool) {
			relayToggled = append(relayToggled, enabled)
			next := *state.Peek()
			nc := next.Config.Clone()
			nc.RemoteServer.RelaySSHHosts = enabled
			next.Config = &nc
			next.RemoteServer.RelaySSHHosts = enabled
			state.Set(&next)
		},
	}

	tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1440, 840)
	if !tester.HasText("Share this computer") || !tester.HasText("Off") {
		t.Fatal("Share this computer compact row missing when off")
	}
	for _, hidden := range []string{"Listening Port", "Local Network Interfaces", "Manual Bind Address", "Generate Pairing Invite", "Network & port", "Paired devices", "Relay connected SSH hosts"} {
		if tester.HasText(hidden) {
			t.Fatalf("Share this computer should collapse %q when off", hidden)
		}
	}

	v6Click(t, tester, "Allow remote connections")
	for _, shown := range []string{"Listening", "Generate Pairing Invite", "Relay connected SSH hosts", "Network & port", "Paired devices"} {
		if !tester.HasText(shown) {
			t.Fatalf("Share this computer missing %q after turning on", shown)
		}
	}
	v6Click(t, tester, "Relay connected SSH hosts")
	if len(relayToggled) != 1 || !relayToggled[0] {
		t.Fatalf("TogglePeerRelay got %v, want [true]", relayToggled)
	}
}

func TestSettingsHostsInPaneMasterDetailNoStackedModal(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/work"}
	cfg.Hosts = []config.HostConfig{
		{ID: "build-01", Name: "Build 01", Kind: config.HostKindSSH, Enabled: true, SSHTarget: "dev@build-01", Roots: []string{"/srv/work"}, HiddenRepos: []string{"/srv/work/legacy"}},
	}
	vm := sampleViewModel()
	vm.SettingsOpen = true
	vm.SettingsTab = SettingsHosts
	vm.Config = cfg
	vm.Hosts = []HostSection{
		{Meta: app.HostMeta{ID: app.LocalHostID, Name: "This Computer", Kind: app.HostKindLocal}, Status: app.HostOnline},
		{Meta: app.HostMeta{ID: "build-01", Name: "Build 01", Kind: app.HostKindSSH, OS: "linux", Version: "0.5.0"}, Status: app.HostOnline, VersionBehind: true},
	}
	vm.HiddenEntries = []app.HiddenEntry{
		{HostID: "build-01", Value: "/srv/work/legacy", Label: "legacy", IsDir: false},
	}
	state := ui.NewSignal(&vm)
	var (
		reconnected string
		unhid       app.HiddenEntry
		savedCfg    config.Config
	)
	act := Actions{
		OpenAddComputer: func(mode AddComputerMode) {
			next := *state.Peek()
			next.AddComputer = &AddComputerModal{ID: 1, Open: true, Mode: mode}
			state.Set(&next)
		},
		OpenEditComputer: func(hostID string) {
			next := *state.Peek()
			next.AddComputer = &AddComputerModal{
				ID: 2, Open: true, Mode: AddComputerSSH, EditHostID: hostID,
				Name: "Build 01", SSHTarget: "dev@build-01", Roots: []string{"/srv/work"},
			}
			state.Set(&next)
		},
		CloseAddComputer: func() {
			next := *state.Peek()
			next.AddComputer = nil
			state.Set(&next)
		},
		CloseSettings: func() {
			next := *state.Peek()
			next.SettingsOpen = false
			next.AddComputer = nil
			state.Set(&next)
		},
		ReconnectHost: func(hostID string) { reconnected = hostID },
		UnhideEntry:   func(e app.HiddenEntry) { unhid = e },
		SaveConfig: func(c config.Config, _ SettingsTab, _ bool) error {
			savedCfg = c
			next := *state.Peek()
			next.Config = &c
			next.SettingsSaved++
			state.Set(&next)
			return nil
		},
	}

	tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1440, 840)

	// 1. Add Computer drills in-pane with zero stacked dialog.
	v6Click(t, tester, "+ Add Computer")
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Add Computer"); ok {
		t.Fatal("Add Computer opened a stacked dialog over Settings instead of in-pane detail")
	}
	if !tester.HasText("← Hosts & Roots") || !tester.HasText("Add computer") {
		t.Fatal("in-pane Add computer breadcrumb missing")
	}
	// Escape pops detail back to Hosts & Roots without closing Settings.
	tester.Key(0, ui.KeyEscape)
	if !state.Peek().SettingsOpen || state.Peek().AddComputer != nil {
		t.Fatalf("Escape in detail closed Settings or kept detail open: open=%v detail=%v", state.Peek().SettingsOpen, state.Peek().AddComputer)
	}

	// 2. Edit Computer drills in-pane, exposes Reconnect, Auto-start, and per-host Hidden entries.
	v6Click(t, tester, "Edit build-01")
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Edit Computer"); ok {
		t.Fatal("Edit Computer opened a stacked dialog over Settings instead of in-pane detail")
	}
	if !tester.HasText("← Hosts & Roots") || !tester.HasText("Build 01") {
		t.Fatal("in-pane Edit host breadcrumb missing")
	}
	v6Click(t, tester, "Reconnect")
	if reconnected != "build-01" {
		t.Fatalf("Reconnect = %q, want build-01", reconnected)
	}
	panel, _ := tester.AccessByRole(ui.RoleDialog, "Settings")
	tester.Scroll(ui.Point{X: panel.Bounds.X + panel.Bounds.W - 30, Y: panel.Bounds.Y + panel.Bounds.H/2}, 0, 500)
	v6Click(t, tester, "Auto-start remote service")
	if len(savedCfg.Hosts) != 1 || !savedCfg.Hosts[0].AllowAutoStart {
		t.Fatalf("Auto-start toggle did not persist AllowAutoStart: %+v", savedCfg.Hosts)
	}
	if !tester.HasText("Hidden on this host") || !tester.HasText("legacy") {
		t.Fatal("per-host Hidden on this host section missing")
	}
	v6Click(t, tester, "Unhide legacy")
	if unhid.HostID != "build-01" || unhid.Value != "/srv/work/legacy" {
		t.Fatalf("UnhideEntry = %+v, want build-01 /srv/work/legacy", unhid)
	}
	v6Click(t, tester, "Back to Hosts & Roots")
	if state.Peek().AddComputer != nil {
		t.Fatal("Back to Hosts & Roots did not pop detail view")
	}

	// 3. Disabled host keeps Hidden on this host in Settings detail even when workspace vm.HiddenEntries is empty,
	//    shows Disabled status, and labels primary save action "Save Changes" (not "Save & Probe").
	disabledVM := *state.Peek()
	disabledCfg := disabledVM.Config.Clone()
	disabledCfg.Hosts[0].Enabled = false
	disabledVM.Config = &disabledCfg
	disabledVM.Hosts = disabledVM.Hosts[:1]
	disabledVM.HiddenEntries = nil
	state.Set(&disabledVM)
	tester.Frame()
	if !tester.HasText("Disabled") {
		t.Fatal("disabled host badge missing in Settings -> Hosts & Roots")
	}
	v6Click(t, tester, "Edit build-01")
	if !tester.HasText("Save Changes") || tester.HasText("Save & Probe") {
		t.Fatal("disabled SSH host edit button must be labeled Save Changes, not Save & Probe")
	}
	panel, _ = tester.AccessByRole(ui.RoleDialog, "Settings")
	tester.Scroll(ui.Point{X: panel.Bounds.X + panel.Bounds.W - 30, Y: panel.Bounds.Y + panel.Bounds.H/2}, 0, 500)
	if !tester.HasText("Hidden on this host") || !tester.HasText("legacy") {
		t.Fatal("disabled host Hidden on this host section missing from Settings detail")
	}
}

func TestRemoteRootsHelpersCrossPlatform(t *testing.T) {
	roots := ui.NewSignalFunc([]string(nil), slices.Equal)
	appendRemoteRoots(roots, " /srv/repos , ~/work\r\nD:\\work\n/srv/repos, ")
	want := []string{"/srv/repos", "~/work", `D:\work`}
	if got := roots.Peek(); !slices.Equal(got, want) {
		t.Fatalf("appendRemoteRoots = %v, want %v", got, want)
	}

	draft := ui.NewSignal(`E:\games, ~/work, /opt/code`)
	got := collectRemoteRoots(roots, draft)
	wantCollected := []string{"/srv/repos", "~/work", `D:\work`, `E:\games`, "/opt/code"}
	if !slices.Equal(got, wantCollected) {
		t.Fatalf("collectRemoteRoots = %v, want %v", got, wantCollected)
	}
	if err := validateRemoteRoots(got); err != nil {
		t.Fatalf("validateRemoteRoots valid paths: %v", err)
	}
	for _, bad := range []string{"/srv/a\x00b", "/srv/a\x1fb", "/srv/a\x7fb", "\t/srv/a"} {
		if err := validateRemoteRoots([]string{bad}); err == nil {
			t.Fatalf("validateRemoteRoots(%q) = nil, want error", bad)
		}
	}
}
