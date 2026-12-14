package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/remote/netscan"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	remoteruntime "grove/internal/remote/runtime"
	remoteserver "grove/internal/remote/server"
	remotessh "grove/internal/remote/ssh"
)

func setRenderProfile(t *testing.T, mode string) {
	t.Helper()
	prevProfile := lipgloss.ColorProfile()
	prevDark := lipgloss.HasDarkBackground()
	t.Cleanup(func() {
		lipgloss.SetColorProfile(prevProfile)
		lipgloss.SetHasDarkBackground(prevDark)
	})
	switch mode {
	case "dark":
		lipgloss.SetColorProfile(termenv.TrueColor)
		lipgloss.SetHasDarkBackground(true)
	case "light":
		lipgloss.SetColorProfile(termenv.TrueColor)
		lipgloss.SetHasDarkBackground(false)
	case "no-color":
		lipgloss.SetColorProfile(termenv.Ascii)
		lipgloss.SetHasDarkBackground(false)
	}
}

func waitUntilTUI(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, desc)
}

func TestRemoteTUISingleHostZeroDegradation(t *testing.T) {
	_, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })
	if m.hasRemoteHosts() {
		t.Fatal("expected hasRemoteHosts() == false when len(cfg.Hosts) == 0")
	}
	if len(m.rows) == 0 || m.rows[0].isHost() {
		t.Fatalf("single-host mode rendered a Host row: %+v", m.rows)
	}
	localName := remoteruntime.LocalHostDisplayName()
	localNeedle := string([]rune(localName)[:min(len([]rune(localName)), 10)])
	for _, profile := range []string{"dark", "light", "no-color"} {
		setRenderProfile(t, profile)
		m.styles = NewStyles()
		for _, sz := range [][2]int{{80, 24}, {100, 30}, {140, 40}} {
			m.width, m.height = sz[0], sz[1]
			view := m.View()
			assertViewSize(t, view, sz[0], sz[1])
			plain := ansi.Strip(view)
			if strings.Contains(plain, localNeedle) {
				t.Fatalf("single-host %s %dx%d leaked Host header %q:\n%s", profile, sz[0], sz[1], localName, plain)
			}
			if profile == "no-color" && strings.Contains(view, "\x1b[") {
				t.Fatalf("NO_COLOR mode emitted ANSI escapes at %dx%d", sz[0], sz[1])
			}
		}
	}
}

func TestRemoteTUIMultiHostTreeIsolationGeometryAndKeys(t *testing.T) {
	prevAuthDir := peerAuthDirOverride
	peerAuthDirOverride = filepath.Join(t.TempDir(), "multi-host-auth")
	t.Cleanup(func() { peerAuthDirOverride = prevAuthDir })

	w, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })

	// Configure win-dev as online with older version (0.4.0 -> v0.4↑) and an identical-path repo + Windows path repo.
	winShared := model.RepoSummary{
		Name: "app", Path: "/work/app", Group: "alpha", Branch: "win-branch", HeadSHA: "22222222",
		UnstagedCount: 2, WorktreeCount: 2,
		Worktrees: []model.WorktreeInfo{
			{Path: "/work/app", Branch: "win-branch", IsMain: true, HeadSHA: "22222222"},
			{Path: `D:\work\app-wt`, Branch: "feat/win", HeadSHA: "33333333"},
		},
	}
	winNative := model.RepoSummary{
		Name: "unity-client", Path: `D:\work\unity-client`, Group: "game", Branch: "dev", HeadSHA: "44444444",
	}
	localShared := model.RepoSummary{
		Name: "app", Path: "/work/app", Group: "alpha", Branch: "local-branch", HeadSHA: "11111111",
		StagedCount: 1, WorktreeCount: 2,
		Worktrees: []model.WorktreeInfo{
			{Path: "/work/app", Branch: "local-branch", IsMain: true, HeadSHA: "11111111"},
			{Path: "/work/app-wt", Branch: "feat/local", HeadSHA: "55555555"},
		},
	}
	otherOnlyRepo := model.RepoSummary{
		Name: "solo", Path: "/srv/solo", Group: "other", Branch: "main", HeadSHA: "66666666",
	}

	m.cfg.Hosts = []config.HostConfig{
		{ID: "win-dev", Name: "win-dev", Kind: config.HostKindPeer, Enabled: false, Address: "100.64.0.12:29418"},
		{ID: "build-01", Name: "build-01", Kind: config.HostKindPeer, Enabled: true, Address: "127.0.0.1:1"},
		{ID: "other-box", Name: "other-box", Kind: config.HostKindPeer, Enabled: false, Address: "100.64.0.19:29418"},
	}
	m.remoteMgr.SyncConfig(m.cfg)
	// Mark synthetic online hosts enabled in UI config after SyncConfig so no real dials occur.
	m.cfg.Hosts[0].Enabled = true
	m.cfg.Hosts[2].Enabled = true
	m.setHostRepos(groveapp.LocalHostID, append(m.repos, localShared))

	localHostSnap, _ := m.remoteMgr.Snapshot(groveapp.LocalHostID)
	m.Update(remoteHostsChangedMsg{
		snapshots: []remoteruntime.HostSnapshot{
			localHostSnap,
			{
				Meta: groveapp.HostMeta{
					ID:      "win-dev",
					Name:    "win-dev",
					Kind:    groveapp.HostKindPeer,
					OS:      "windows",
					PathSep: `\`,
					Version: "0.4.0",
				},
				Config:        m.cfg.Hosts[0],
				Status:        groveapp.HostOnline,
				VersionBehind: true,
				Repos:         []model.RepoSummary{winShared, winNative},
			},
			{
				Meta: groveapp.HostMeta{
					ID:      "build-01",
					Name:    "build-01",
					Kind:    groveapp.HostKindPeer,
					PathSep: "/",
				},
				Config:     m.cfg.Hosts[1],
				Status:     groveapp.HostReconnecting,
				RetryInSec: 4,
			},
			{
				Meta: groveapp.HostMeta{
					ID:      "other-box",
					Name:    "other-box",
					Kind:    groveapp.HostKindPeer,
					PathSep: "/",
					Version: groveSidecarVersion,
				},
				Config: m.cfg.Hosts[2],
				Status: groveapp.HostOnline,
				Repos:  []model.RepoSummary{otherOnlyRepo},
			},
		},
	})

	// Simulate 2 active clients connected to this computer's PeerHost via OnPeerServerChanged msg.
	m.Update(peerServerStatusMsg{
		seq: 1,
		status: remoteserver.PeerHostStatus{
			Running: true,
			ActiveClients: []peer.ActiveClient{
				{Fingerprint: "aa", Name: "laptop-1"},
				{Fingerprint: "bb", Name: "laptop-2"},
			},
		},
	})
	m.rebuildRows()

	// Verify single "other" group header was auto-omitted on other-box.
	for _, r := range m.rows {
		if r.effectiveHostID() == "other-box" && r.isGroup() {
			t.Fatalf("expected single 'other' group to be auto-omitted on other-box, got row %+v", r)
		}
	}

	// Render & geometry matrix across 80x24, 100x30, 140x40 and Dark / Light / NO_COLOR.
	localName := remoteruntime.LocalHostDisplayName()
	localNeedle := string([]rune(localName)[:min(len([]rune(localName)), 10)])
	for _, profile := range []string{"dark", "light", "no-color"} {
		setRenderProfile(t, profile)
		m.styles = NewStyles()
		for _, sz := range [][2]int{{80, 24}, {100, 30}, {140, 40}} {
			m.width, m.height = sz[0], sz[1]
			m.focus = paneWorkspaces
			view := m.View()
			assertViewSize(t, view, sz[0], sz[1])
			plain := ansi.Strip(view)
			assertContains(t, plain, localNeedle, "win-dev", "v0.4↑", "build-01", "⟳", "Remote · 2")
			if profile == "no-color" && strings.Contains(view, "\x1b[") {
				t.Fatalf("NO_COLOR mode emitted ANSI escapes at %dx%d", sz[0], sz[1])
			}
		}
	}

	// Identical-path cache, expand, fold, health, and diffCache isolation (local:/work/app vs win-dev:/work/app).
	storeRepoSnapshot(&m.repoCache, repoStateKey(groveapp.LocalHostID, "/work/app"), repoStateKey(groveapp.LocalHostID, "/work/app"), repoData{branch: "local-branch", head: "1111"})
	storeRepoSnapshot(&m.repoCache, repoStateKey("win-dev", "/work/app"), repoStateKey("win-dev", "/work/app"), repoData{branch: "win-branch", head: "2222"})
	localSnap, okL := m.repoCache.Get(repoStateKey(groveapp.LocalHostID, "/work/app"), repoStateKey(groveapp.LocalHostID, "/work/app"))
	winSnap, okW := m.repoCache.Get(repoStateKey("win-dev", "/work/app"), repoStateKey("win-dev", "/work/app"))
	if !okL || !okW || localSnap.Branch != "local-branch" || winSnap.Branch != "win-branch" {
		t.Fatalf("identical-path repoCache collision: local=%+v(%v) win=%+v(%v)", localSnap, okL, winSnap, okW)
	}
	m.invalidateHostCache("win-dev")
	if _, ok := m.repoCache.Get(repoStateKey("win-dev", "/work/app"), ""); ok {
		t.Fatal("win-dev cache entry not invalidated")
	}
	if _, ok := m.repoCache.Get(repoStateKey(groveapp.LocalHostID, "/work/app"), ""); !ok {
		t.Fatal("invalidating win-dev evicted local:/work/app entry")
	}

	// Identical-path DiffCacheKey isolation.
	kLocal := groveapp.MakeHostDiffCacheKey(groveapp.RepoKey{HostID: groveapp.LocalHostID, Path: "/work/app"}, "commits", "aaa", "", "", "main.go", false, "", nil, false, false)
	kWin := groveapp.MakeHostDiffCacheKey(groveapp.RepoKey{HostID: "win-dev", Path: "/work/app"}, "commits", "aaa", "", "", "main.go", false, "", nil, false, false)
	if kLocal == kWin {
		t.Fatal("DiffCacheKey collided for identical path on two hosts")
	}

	// Expand only win-dev:/work/app without expanding local:/work/app.
	m.expanded[repoStateKey("win-dev", "/work/app")] = true
	m.rebuildRows()
	var localWT, winWT int
	for _, r := range m.rows {
		if r.tree != nil {
			if r.effectiveHostID() == groveapp.LocalHostID && r.repoPath() == "/work/app" {
				localWT++
			}
			if r.effectiveHostID() == "win-dev" && r.repoPath() == "/work/app" {
				winWT++
			}
		}
	}
	if localWT != 0 || winWT != 2 {
		t.Fatalf("expand isolation failed: localWT=%d winWT=%d", localWT, winWT)
	}

	// Host collapse/expand with Space & Enter, plus mouse click on Host fold glyph.
	winHostIdx := -1
	for i, r := range m.rows {
		if r.isHost() && r.effectiveHostID() == "win-dev" {
			winHostIdx = i
			break
		}
	}
	if winHostIdx < 0 {
		t.Fatal("win-dev Host row not found")
	}
	m.focus = paneWorkspaces
	m.selected = winHostIdx
	keys(t, m, " ")
	if !m.hostFolded["win-dev"] {
		t.Fatal("Space on Host row did not collapse win-dev")
	}
	keys(t, m, "enter")
	if m.hostFolded["win-dev"] {
		t.Fatal("Enter on collapsed Host row did not expand win-dev")
	}

	// Mouse click on Host row fold glyph toggles collapse.
	m.width, m.height = 140, 40
	layout := m.layoutRects()
	inner := layout.panes[paneWorkspaces].inner()
	start := m.listStart(viewportRepos, m.selected, len(m.rows), inner.h)
	clickY := inner.y + (m.selected - start)
	m.Update(tea.MouseMsg{X: inner.x + 2, Y: clickY, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !m.hostFolded["win-dev"] {
		t.Fatal("mouse click on Host fold glyph did not collapse win-dev")
	}

	// Verify create-tree path preview uses remotepath.Join with Windows separator for win-dev.
	d := &dialog{
		kind:     "create-tree",
		hostID:   "win-dev",
		repoPath: `D:\work\unity-client`,
		fields:   []inputField{{label: "Branch", value: "feat/ui"}},
	}
	_, _, lines, _, _ := m.dialogContent(d, 60)
	joined := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(joined, `D:\work\unity-client-feat-ui`) {
		t.Fatalf("Windows create-tree preview wrong:\n%s", joined)
	}

	// Key dispatch 'R' on Host row triggers reconnect via remoteMgr (does not get swallowed by repoKey).
	buildIdx := -1
	for i, r := range m.rows {
		if r.isHost() && r.effectiveHostID() == "build-01" {
			buildIdx = i
			break
		}
	}
	if buildIdx < 0 {
		t.Fatal("build-01 Host row not found")
	}
	m.selected = buildIdx
	keys(t, m, "R")
	if snap, ok := m.hostSnapshot("build-01"); !ok || (snap.Status != groveapp.HostConnecting && snap.Status != groveapp.HostReconnecting) {
		t.Fatalf("R on build-01 Host row did not trigger reconnect: %+v", snap)
	}
	_ = w
}

func TestRemoteTUIPaletteMultiHostAndEndToEndRPC(t *testing.T) {
	prevAuthDir := peerAuthDirOverride
	peerAuthDirOverride = filepath.Join(t.TempDir(), "tui-client-auth")
	t.Cleanup(func() { peerAuthDirOverride = prevAuthDir })

	localWS := newTestWorkspace(t)
	remoteWS := newTestWorkspace(t)
	// Write a distinct file on remoteWS so we can verify RPC routing end-to-end.
	writeFile(t, remoteWS.dirty, "remote_only.txt", "from remote\n")

	// Start a real loopback PeerHost via remoteruntime.Manager for remoteWS.
	remoteMgr := remoteruntime.NewManager(remoteruntime.Options{
		Config:        remoteWS.cfg,
		LocalServices: remoteWS.svc,
		LocalBus:      remoteWS.bus,
		ClientVersion: groveSidecarVersion,
		AuthStoreDir:  filepath.Join(t.TempDir(), "remote-srv-auth"),
	})
	t.Cleanup(remoteMgr.Close)
	if _, err := remoteMgr.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"}); err != nil {
		t.Fatalf("remoteMgr.SetPeerServerEnabled: %v", err)
	}
	pw, err := remoteMgr.GeneratePairingInvite("", 30*time.Second)
	if err != nil {
		t.Fatalf("remoteMgr.GeneratePairingInvite: %v", err)
	}

	m := newApp(t.Context(), localWS.cfg, localWS.svc, localWS.bus, "")
	t.Cleanup(func() { m.stopAllRemote() })
	m.width, m.height = 120, 34
	drain(t, m, m.Init())

	pairedHC, err := m.remoteMgr.PairPeer(t.Context(), pw.InviteURI, "Win Dev", nil)
	if err != nil {
		t.Fatalf("PairPeer: %v", err)
	}
	pairedHC.ID = "win-dev"
	m.cfg.Hosts = []config.HostConfig{
		pairedHC,
		{ID: "offline-box", Name: "Offline Box", Kind: config.HostKindSSH, Enabled: false, SSHTarget: "dev@off"},
	}
	m.remoteMgr.SyncConfig(m.cfg)
	waitUntilTUI(t, 5*time.Second, "win-dev online with 2 scanned repos", func() bool {
		snap, ok := m.remoteMgr.Snapshot("win-dev")
		return ok && snap.Status == groveapp.HostOnline && len(snap.Repos) == 2
	})
	m.Update(remoteHostsChangedMsg{snapshots: m.remoteMgr.Snapshots()})

	if len(m.hostReposSlice("win-dev")) != 2 {
		t.Fatalf("expected 2 remote repos scanned over RPC, got %d", len(m.hostReposSlice("win-dev")))
	}

	// Open Ctrl+K palette and fuzzy-match remote host name "windev".
	drain(t, m, special(m, tea.KeyCtrlK))
	keys(t, m, "windev")
	actions := filterActions(m.paletteActions(), m.dialog.query)
	foundRemote := false
	for _, a := range actions {
		if a.hostID == "win-dev" && strings.Contains(a.detail, "[Win Dev]") {
			foundRemote = true
			break
		}
	}
	if !foundRemote {
		t.Fatalf("palette did not match remote host repos with [Win Dev] badge: %+v", actions)
	}
	for _, a := range actions {
		if a.hostID == "offline-box" {
			t.Fatalf("offline host unexpectedly included in palette: %+v", a)
		}
	}

	// Select remote dirty-repo via palette and confirm operations route to remoteSvc!
	keys(t, m, "esc")
	drain(t, m, special(m, tea.KeyCtrlK))
	keys(t, m, "dirty-repo Win Dev", "enter")
	if m.activeHostID() != "win-dev" || m.active.repoPath() != remoteWS.dirty {
		t.Fatalf("palette did not activate win-dev dirty-repo: host=%q path=%q", m.activeHostID(), m.active.repoPath())
	}
	// Remote changes must include remote_only.txt (not present on localWS).
	foundRemoteFile := false
	for _, ch := range m.data.changes {
		if ch.Path == "remote_only.txt" {
			foundRemoteFile = true
			break
		}
	}
	if !foundRemoteFile {
		t.Fatalf("expected remote_only.txt loaded via RPC from win-dev, got %+v", m.data.changes)
	}

	// Open In on remote Peer host must hide Finder/Editor/lazygit and show Copy Remote Path.
	var clipboard bytes.Buffer
	m.output = &clipboard
	keys(t, m, "o")
	items := m.openInItems()
	var labels []string
	for _, it := range items {
		labels = append(labels, it.label)
	}
	if len(labels) == 0 || labels[0] != "Copy Remote Path" {
		t.Fatalf("remote Peer open-in items = %q, want Copy Remote Path first", labels)
	}
	for _, forbidden := range []string{"lazygit", "Finder", "Explorer", "Cursor", "Open SSH Terminal"} {
		for _, lbl := range labels {
			if lbl == forbidden {
				t.Fatalf("remote Peer open-in leaked local/SSH item %q in %q", forbidden, labels)
			}
		}
	}
	keys(t, m, "1")
	if !strings.HasPrefix(clipboard.String(), "\x1b]52;c;") || m.toast.text != "Copied remote path" {
		t.Fatalf("Copy Remote Path failed: out=%q toast=%q", clipboard.String(), m.toast.text)
	}

	// Switch host kind to SSH in snapshot and verify Open SSH Terminal appears in Open In.
	snaps := m.remoteMgr.Snapshots()
	for i := range snaps {
		if snaps[i].Meta.ID == "win-dev" {
			snaps[i].Meta.Kind = groveapp.HostKindSSH
		}
	}
	m.Update(remoteHostsChangedMsg{snapshots: snaps})
	sshItems := m.openInItems()
	hasSSHTerm := false
	for _, it := range sshItems {
		if it.label == "Open SSH Terminal" {
			hasSSHTerm = true
		}
	}
	if !hasSSHTerm {
		t.Fatalf("SSH host open-in missing Open SSH Terminal: %+v", sshItems)
	}
}

func TestRemoteTUISettingsTabNICToggleManualBindAndPeerHost(t *testing.T) {
	prevAuthDir := peerAuthDirOverride
	peerAuthDirOverride = filepath.Join(t.TempDir(), "tui-peer-auth")
	t.Cleanup(func() { peerAuthDirOverride = prevAuthDir })

	w, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })
	m.configPath = w.configPath
	m.width, m.height = 110, 36
	var clipboard bytes.Buffer
	m.output = &clipboard

	m.netscanFunc = func() ([]netscan.LocalInterface, error) {
		return []netscan.LocalInterface{
			{IP: "100.64.0.12", InterfaceName: "utun4", Kind: netscan.NetKindTailscale, Label: "Tailscale · utun4"},
			{IP: "192.168.1.25", InterfaceName: "en0", Kind: netscan.NetKindLAN, Label: "LAN · en0"},
			{IP: "127.0.0.1", InterfaceName: "lo0", Kind: netscan.NetKindLoopback, Label: "Loopback · lo0"},
		}, nil
	}

	// Open Settings -> Hosts & Roots (tab 0; also reachable via ']' twice from Appearance).
	drain(t, m, m.openSettings(settingsAppearance))
	keys(t, m, "]", "]")
	if m.dialog == nil || m.dialog.kind != "settings" || m.dialog.settings.tab != settingsHosts {
		t.Fatalf("expected settingsHosts tab (0), got %+v", m.dialog)
	}
	m.dialog.settings.rail = false
	s := m.dialog.settings

	findField := func(match func(settingField) bool) int {
		t.Helper()
		for i, f := range m.settingsFields(s) {
			if match(f) {
				return i
			}
		}
		return -1
	}

	// Progressive disclosure: Remote Computers appear above Peer sharing, and Peer sharing is collapsed when Off.
	addPeerIdx := findField(func(f settingField) bool { return f.label == "+ Add Peer computer…" })
	allowIdx := findField(func(f settingField) bool { return f.label == "Allow remote connections" })
	if addPeerIdx < 0 || allowIdx < 0 || addPeerIdx >= allowIdx {
		t.Fatalf("expected Remote Computers above Allow remote connections: addPeer=%d allow=%d", addPeerIdx, allowIdx)
	}
	if portIdx := findField(func(f settingField) bool { return f.label == "Listen port" }); portIdx >= 0 {
		t.Fatalf("Listen port should be collapsed when Peer sharing is Off (idx=%d)", portIdx)
	}
	if nicIdx := findField(func(f settingField) bool { return strings.HasPrefix(f.label, "100.64.0.12") }); nicIdx >= 0 {
		t.Fatalf("NIC toggles should be collapsed when Peer sharing is Off (idx=%d)", nicIdx)
	}

	// Toggle Allow remote connections ON -> expands Listen port, NICs, Invite, etc.
	s.index = allowIdx
	keys(t, m, " ")
	if !s.next.RemoteServer.Enabled {
		t.Fatal("Space did not enable RemoteServer")
	}

	// Render Settings -> Hosts & Roots at 80x24, 110x36, and 160x48 without geometry overflow.
	tsIdx := findField(func(f settingField) bool { return strings.HasPrefix(f.label, "100.64.0.12") })
	if tsIdx < 0 {
		t.Fatalf("Tailscale NIC missing after enabling Peer sharing: %+v", m.settingsFields(s))
	}
	s.index = tsIdx
	for _, sz := range [][2]int{{80, 24}, {110, 36}, {160, 48}} {
		m.width, m.height = sz[0], sz[1]
		view := m.View()
		assertViewSize(t, view, sz[0], sz[1])
		plain := ansi.Strip(view)
		assertContains(t, plain, "Hosts", "Allow remote connections", "100.64.0.12")
	}
	m.width, m.height = 110, 36

	// Toggle Tailscale NIC on and off.
	s.index = tsIdx
	keys(t, m, " ")
	if len(s.next.RemoteServer.ListenAddrs) != 1 || s.next.RemoteServer.ListenAddrs[0] != "100.64.0.12" {
		t.Fatalf("NIC toggle failed: %v", s.next.RemoteServer.ListenAddrs)
	}
	keys(t, m, " ") // uncheck Tailscale
	if len(s.next.RemoteServer.ListenAddrs) != 0 {
		t.Fatalf("NIC uncheck failed: %v", s.next.RemoteServer.ListenAddrs)
	}

	// Add manual bind address "0.0.0.0" -> wildcard warning, then replace with ephemeral "127.0.0.1:0".
	manualIdx := findField(func(f settingField) bool { return f.label == "Add manual bind address…" })
	if manualIdx < 0 {
		t.Fatal("Add manual bind address field not found")
	}
	s.index = manualIdx
	keys(t, m, "enter", "0.0.0.0", "enter")
	if !strings.Contains(strings.Join(s.next.RemoteServer.ListenAddrs, ","), "0.0.0.0") {
		t.Fatalf("manual bind address not added: %v", s.next.RemoteServer.ListenAddrs)
	}
	// Scroll to bottom so summary warning is in viewport.
	s.index = len(m.settingsFields(s)) - 1
	if !strings.Contains(ansi.Strip(m.View()), "Wildcard bind") {
		t.Fatalf("expected wildcard warning in Hosts & Roots tab:\n%s", ansi.Strip(m.View()))
	}

	// Replace with 127.0.0.1:0 so PeerHost starts cleanly on an ephemeral port.
	s.next.RemoteServer.ListenAddrs = []string{"127.0.0.1:0"}
	drain(t, m, special(m, tea.KeyCtrlS))
	if m.dialog != nil {
		t.Fatalf("settings dialog did not close on save: err=%v", m.dialog.err)
	}
	if !m.remoteMgr.PeerServerStatus().Running {
		t.Fatalf("embedded PeerHost did not start on save: %+v", m.remoteMgr.PeerServerStatus())
	}

	// Re-open Hosts & Roots tab, generate pairing invite, pair a real peer.Client, and revoke it!
	drain(t, m, m.openSettings(settingsHosts))
	s = m.dialog.settings
	genIdx := findField(func(f settingField) bool { return f.label == "Generate pairing invite" })
	if genIdx < 0 {
		t.Fatal("Generate pairing invite field not found")
	}
	s.index = genIdx
	keys(t, m, "enter")
	ps := m.remoteMgr.PeerServerStatus()
	if !ps.Pairing.Active || !strings.HasPrefix(ps.Pairing.InviteURI, "grove-pair://") {
		t.Fatalf("pairing window did not open: %+v", ps.Pairing)
	}
	if !strings.Contains(clipboard.String(), "\x1b]52;c;") {
		t.Fatal("pairing invite was not copied to clipboard")
	}

	// Pair a real peer.Client against our embedded PeerHost!
	clientStore, err := peer.OpenStore(filepath.Join(t.TempDir(), "remote-client-auth"))
	if err != nil {
		t.Fatal(err)
	}
	pc, err := peer.NewClient(clientStore)
	if err != nil {
		t.Fatal(err)
	}
	pairRes, err := pc.Pair(t.Context(), ps.Pairing.InviteURI, "Test Laptop")
	if err != nil {
		t.Fatalf("PeerHost Pair failed: %v", err)
	}
	if len(m.remoteMgr.PeerServerStatus().TrustedClients) != 1 {
		t.Fatalf("expected 1 trusted client, got %d", len(m.remoteMgr.PeerServerStatus().TrustedClients))
	}

	// Revoke the paired client from Settings -> Hosts & Roots.
	revokeIdx := findField(func(f settingField) bool { return strings.HasPrefix(f.label, "Revoke device:") })
	if revokeIdx < 0 {
		t.Fatalf("Revoke device row missing from fields: %+v", m.settingsFields(s))
	}
	s.index = revokeIdx
	keys(t, m, "enter")
	if len(m.remoteMgr.PeerServerStatus().TrustedClients) != 0 {
		t.Fatalf("Revoke did not remove client %s", pairRes.ClientFingerprint)
	}

	// Test adding Linux SSH host rejects '-' prefix target.
	addSSHIdx := findField(func(f settingField) bool { return f.label == "+ Add Linux SSH host…" })
	if addSSHIdx < 0 {
		t.Fatal("+ Add Linux SSH host field missing")
	}
	s.index = addSSHIdx
	keys(t, m, "enter")
	if m.dialog == nil || m.dialog.title != "Add Linux SSH Host" {
		t.Fatalf("expected Add Linux SSH Host dialog, got %+v", m.dialog)
	}
	keys(t, m, "Bad Host")
	drain(t, m, special(m, tea.KeyTab))
	keys(t, m, "-oProxyCommand=evil", "enter")
	if m.dialog == nil || m.dialog.err == nil {
		t.Fatal("Add Linux SSH Host allowed '-' prefixed ssh_target")
	}

	m.quit()
	if m.remoteMgr.PeerServerStatus().Running {
		t.Fatal("quit() did not close embedded PeerHost")
	}
}

func TestRemoteTUISSHConsentDialogsAndRemoteAskPass(t *testing.T) {
	_, m := appFixture(t, "")
	m.width, m.height = 100, 30
	msgs := make(chan tea.Msg, 8)
	send := func(msg tea.Msg) { msgs <- msg }

	prompter := &tuiSSHConsentPrompter{
		appCtx: t.Context(),
		done:   m.sshConsentDone,
		send:   send,
	}

	// 1. SSH Upload consent dialog (confirm & cancel).
	uploadCh := make(chan bool, 1)
	go func() {
		ok, _ := prompter.ConfirmUpload(t.Context(), remotessh.UploadConsentRequest{
			HostID:        "build-01",
			HostName:      "Linux Build Server",
			SSHTarget:     "dev@build-01",
			Arch:          "amd64",
			NewVersion:    "0.5.0",
			Source:        "https://github.com/grove/releases/v0.5.0",
			Destination:   "~/.grove/bin/grove-v0.5.0",
			ManualCommand: "curl -fsSL https://example.invalid/grove | tar -xz",
		})
		uploadCh <- ok
	}()
	m.Update(<-msgs)
	view := m.View()
	assertViewSize(t, view, 100, 30)
	assertContains(t, ansi.Strip(view), "SSH Binary Upload", "Linux Build Server", "linux/amd64", "~/.grove/bin/grove-v0.5.0", "SHA-256")
	keys(t, m, "enter")
	if ok := <-uploadCh; !ok {
		t.Fatal("expected upload confirmation == true on Enter")
	}

	// Cancel upload shows manual command notice.
	go func() {
		ok, _ := prompter.ConfirmUpload(t.Context(), remotessh.UploadConsentRequest{
			HostName:      "Linux Build Server",
			SSHTarget:     "dev@build-01",
			Arch:          "arm64",
			NewVersion:    "0.5.0",
			Destination:   "~/.grove/bin/grove-v0.5.0",
			ManualCommand: "manual-install-cmd",
		})
		uploadCh <- ok
	}()
	m.Update(<-msgs)
	keys(t, m, "esc")
	if ok := <-uploadCh; ok {
		t.Fatal("expected upload confirmation == false on Esc")
	}
	if !strings.Contains(m.toast.text, "manual-install-cmd") {
		t.Fatalf("expected manual command in toast after cancel, got %q", m.toast.text)
	}

	// 2. SSH Start consent dialog with Remember toggle.
	startCh := make(chan remotessh.StartConsentDecision, 1)
	go func() {
		dec, _ := prompter.ConfirmStart(t.Context(), remotessh.StartConsentRequest{
			HostName:        "Linux Build Server",
			SSHTarget:       "dev@build-01",
			Version:         "0.5.0",
			Command:         "~/.grove/bin/grove-v0.5.0 remote-serve --stdio",
			Lifecycle:       "Exits automatically when the SSH connection closes.",
			UseDaemonBridge: false,
		})
		startCh <- dec
	}()
	m.Update(<-msgs)
	assertContains(t, ansi.Strip(m.View()), "Start Remote Grove Service", "Remember for this host", "remote-serve --stdio")
	keys(t, m, " ", "enter")
	dec := <-startCh
	if !dec.Allowed || !dec.Remember {
		t.Fatalf("expected Allowed=true Remember=true, got %+v", dec)
	}

	// 3. SSH Upgrade dialog: self-managed daemon ([U] Upload & Restart vs [C] Continue old).
	upgCh := make(chan remotessh.UpgradeDecision, 1)
	go func() {
		d, _ := prompter.ConfirmUpgrade(t.Context(), remotessh.UpgradeConsentRequest{
			HostName:         "Linux Build Server",
			SSHTarget:        "dev@build-01",
			Arch:             "amd64",
			OldVersion:       "0.4.0",
			NewVersion:       "0.5.0",
			DaemonRunning:    true,
			DaemonManaged:    remotessh.DaemonManagedSelf,
			CanRestartDaemon: true,
			Destination:      "~/.grove/bin/grove-v0.5.0",
		})
		upgCh <- d
	}()
	m.Update(<-msgs)
	assertContains(t, ansi.Strip(m.View()), "Older Remote Grove Detected", "[U] Upload & Restart", "[C] Continue with old version")
	keys(t, m, "U")
	if got := <-upgCh; got != remotessh.UpgradeDecisionUpgradeRestart {
		t.Fatalf("upgrade decision = %q, want %q", got, remotessh.UpgradeDecisionUpgradeRestart)
	}

	// 4. SSH Upgrade dialog: systemd-managed daemon ([B] Bypass systemd with stdio vs [C] Continue old).
	go func() {
		d, _ := prompter.ConfirmUpgrade(t.Context(), remotessh.UpgradeConsentRequest{
			HostName:            "Linux Build Server",
			SSHTarget:           "dev@build-01",
			Arch:                "amd64",
			OldVersion:          "0.4.0",
			NewVersion:          "0.5.0",
			DaemonRunning:       true,
			DaemonManaged:       remotessh.DaemonManagedSystemd,
			BypassSystemdDaemon: true,
		})
		upgCh <- d
	}()
	m.Update(<-msgs)
	assertContains(t, ansi.Strip(m.View()), "Managed by systemd", "[B] Bypass systemd with stdio", "[C] Continue with old version")
	keys(t, m, "B")
	if got := <-upgCh; got != remotessh.UpgradeDecisionBypassSystemd {
		t.Fatalf("systemd upgrade decision = %q, want %q", got, remotessh.UpgradeDecisionBypassSystemd)
	}

	// 5. Remote-tagged AskPass overlay shows [HostName · Action] badge and encrypted-only notice.
	askHandler := m.newRemoteAskPassHandler(t.Context(), send)
	askResCh := make(chan gitexec.AskPassResponse, 1)
	go func() {
		resp, _ := askHandler(t.Context(), "build-01", "Linux Build Server", "git fetch", gitexec.AskPassRequest{
			Prompt:   "Password for 'https://git.example.invalid':",
			Kind:     gitexec.AskPassHTTPSSecret,
			IsSecret: true,
		})
		askResCh <- resp
	}()
	m.Update(<-msgs)
	keys(t, m, "r3m0t3-tok")
	askPlain := ansi.Strip(m.View())
	assertContains(t, askPlain, "[Linux Build Server · git fetch]", "Sent encrypted to remote host only", "••••••••••")
	if strings.Contains(askPlain, "r3m0t3-tok") {
		t.Fatal("remote AskPass view leaked plaintext secret")
	}
	keys(t, m, "enter")
	resp := <-askResCh
	if resp.Cancelled || resp.Value != "r3m0t3-tok" {
		t.Fatalf("unexpected remote AskPass response: %+v", resp)
	}
}

type fakeCLISSHRunner struct {
	mu           sync.Mutex
	hasBinary    bool
	version      string
	remoteCfg    *config.Config
	startCalled  bool
	uploadCalled bool
}

func (f *fakeCLISSHRunner) Run(ctx context.Context, _ string, args []string, stdin io.Reader) (remotessh.CommandResult, error) {
	cmd := ""
	if len(args) > 0 {
		cmd = args[len(args)-1]
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	if cmd == "uname -sm" {
		return remotessh.CommandResult{Stdout: []byte("Linux x86_64\n")}, nil
	}
	if strings.Contains(cmd, "BIN:%s") {
		if f.hasBinary {
			return remotessh.CommandResult{Stdout: []byte("BIN:/home/dev/.grove/bin/grove-v0.5.0\n")}, nil
		}
		return remotessh.CommandResult{}, nil
	}
	if strings.Contains(cmd, "--protocol-info") {
		if !f.hasBinary {
			return remotessh.CommandResult{}, errors.New("not found")
		}
		info := rpc.ProtocolInfo{
			Version:         f.version,
			ProtocolVersion: rpc.ProtocolVersion,
			Roots:           f.remoteCfg.Roots,
		}
		b, _ := json.Marshal(info)
		return remotessh.CommandResult{Stdout: b}, nil
	}
	if stdin != nil {
		f.uploadCalled = true
	}
	return remotessh.CommandResult{}, errors.New("unexpected SSH command: " + cmd)
}

func (f *fakeCLISSHRunner) Start(ctx context.Context, _ string, _ []string) (*remotessh.SessionPipe, error) {
	f.mu.Lock()
	f.startCalled = true
	remoteCfg := f.remoteCfg
	f.mu.Unlock()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	srvBus := eventbus.New()
	srvSvc := groveapp.NewServices(remoteCfg, srvBus)
	handler, err := remoteserver.NewHandler(remoteserver.Config{
		AppConfig:  remoteCfg,
		Services:   srvSvc,
		Bus:        srvBus,
		ServerName: "linux-box",
		Version:    groveSidecarVersion,
	})
	if err != nil {
		srvSvc.Close()
		return nil, err
	}
	rwc := &pairRWC{r: inR, w: outW}
	srvCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer srvSvc.Close()
		defer handler.Close()
		_ = handler.ServeConn(srvCtx, rwc)
		_ = outW.Close()
	}()
	return remotessh.NewSessionPipe(outR, inW, nil, func() error {
		<-done
		return nil
	}, func() error {
		cancel()
		return rwc.Close()
	}), nil
}

func TestCLIHostSSHFailsClosedAndExecutesWhenAutoStartAllowed(t *testing.T) {
	remoteWS := newTestWorkspace(t)

	// 1. Fail closed when consent is required (allow_auto_start = false OR binary missing).
	for _, tc := range []struct {
		name           string
		hasBinary      bool
		allowAutoStart bool
	}{
		{name: "missing_binary_fails_closed", hasBinary: false, allowAutoStart: true},
		{name: "auto_start_disabled_fails_closed", hasBinary: true, allowAutoStart: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeCLISSHRunner{
				hasBinary: tc.hasBinary,
				version:   groveSidecarVersion,
				remoteCfg: remoteWS.cfg,
			}
			prevFactory := cliSSHBootstrapperFactory
			cliSSHBootstrapperFactory = func(config.HostConfig) *remotessh.Bootstrapper {
				return &remotessh.Bootstrapper{
					ClientVersion:  groveSidecarVersion,
					ClientProtocol: rpc.ProtocolVersion,
					Runner:         runner,
				}
			}
			t.Cleanup(func() { cliSSHBootstrapperFactory = prevFactory })

			clientCfg := config.Default()
			clientCfg.Roots = []string{t.TempDir()}
			clientCfg.Hosts = []config.HostConfig{{
				ID:             "linux-box",
				Name:           "Linux Box",
				Kind:           config.HostKindSSH,
				Enabled:        true,
				SSHTarget:      "dev@linux-box",
				AllowAutoStart: tc.allowAutoStart,
			}}
			cfgPath := filepath.Join(t.TempDir(), "cli-ssh.toml")
			if err := config.Save(cfgPath, clientCfg); err != nil {
				t.Fatal(err)
			}

			var out bytes.Buffer
			err := run(t.Context(), []string{"status", "--host", "linux-box", "--config", cfgPath}, &out)
			if !errors.Is(err, remotessh.ErrConsentRequired) {
				t.Fatalf("expected ErrConsentRequired, got %v", err)
			}
			if !strings.Contains(err.Error(), "allow_auto_start") {
				t.Fatalf("error not actionable: %v", err)
			}
			if runner.startCalled || runner.uploadCalled {
				t.Fatalf("fail-closed violation: startCalled=%v uploadCalled=%v", runner.startCalled, runner.uploadCalled)
			}
		})
	}

	// 2. When allow_auto_start = true and compatible remote binary exists, CLI commands succeed over SSH RPC!
	runner := &fakeCLISSHRunner{
		hasBinary: true,
		version:   groveSidecarVersion,
		remoteCfg: remoteWS.cfg,
	}
	prevFactory := cliSSHBootstrapperFactory
	cliSSHBootstrapperFactory = func(config.HostConfig) *remotessh.Bootstrapper {
		return &remotessh.Bootstrapper{
			ClientVersion:  groveSidecarVersion,
			ClientProtocol: rpc.ProtocolVersion,
			Runner:         runner,
		}
	}
	t.Cleanup(func() { cliSSHBootstrapperFactory = prevFactory })

	clientCfg := config.Default()
	clientCfg.Roots = []string{t.TempDir()}
	clientCfg.Hosts = []config.HostConfig{{
		ID:             "linux-box",
		Name:           "Linux Box",
		Kind:           config.HostKindSSH,
		Enabled:        true,
		SSHTarget:      "dev@linux-box",
		Roots:          remoteWS.cfg.Roots,
		AllowAutoStart: true,
	}}
	cfgPath := filepath.Join(t.TempDir(), "cli-ssh-ok.toml")
	if err := config.Save(cfgPath, clientCfg); err != nil {
		t.Fatal(err)
	}

	statusOut := invoke(t, cfgPath, "status", "--host", "linux-box")
	assertContains(t, statusOut, "dirty-repo", "clean-repo", "S1 U1 ?1")

	dirtyOut := invoke(t, cfgPath, "dirty", "--host=linux-box")
	assertContains(t, dirtyOut, "dirty-repo")
	if strings.Contains(dirtyOut, "clean-repo") {
		t.Fatalf("clean-repo should not appear in SSH dirty output:\n%s", dirtyOut)
	}

	healthOut := invoke(t, cfgPath, "health", "--host", "linux-box", "alpha")
	assertContains(t, healthOut, "dirty-repo", "core.untrackedCache")

	cleanOut := invoke(t, cfgPath, "clean", "--host", "linux-box", "--dry-run", "alpha")
	assertContains(t, cleanOut, "◆ dirty-repo", "Dry run · planned actions")
}

func TestRemoteTUIToggleRelayUpdatesLiveManagerAndRevokesSessions(t *testing.T) {
	_, m := appFixture(t, "")
	m.width, m.height = 110, 36
	m.cfg.RemoteServer.Enabled = true
	m.cfg.RemoteServer.ListenAddrs = []string{"127.0.0.1:0"}
	m.cfg.RemoteServer.RelaySSHHosts = false
	m.cfg.Hosts = []config.HostConfig{{
		ID:             "dev",
		Name:           "Linux Dev",
		Kind:           config.HostKindSSH,
		Enabled:        true,
		SSHTarget:      "dev@linux-dev",
		AllowAutoStart: true,
	}}
	m.remoteMgr = remoteruntime.NewManager(remoteruntime.Options{
		Config:                 m.cfg,
		LocalServices:          m.svc,
		LocalBus:               m.bus,
		ClientVersion:          "0.7.0",
		AuthStoreDir:           filepath.Join(t.TempDir(), "auth-tui-relay"),
		PeerStatusPollInterval: time.Hour,
	})
	t.Cleanup(func() { m.remoteMgr.Close() })

	st, err := m.remoteMgr.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"})
	if err != nil || !st.Running {
		t.Fatalf("start PeerHost: status=%+v err=%v", st, err)
	}
	listenAddr := st.BindStatuses[0].Address

	m.netscanFunc = func() ([]netscan.LocalInterface, error) {
		return []netscan.LocalInterface{{IP: "127.0.0.1", InterfaceName: "lo0", Kind: netscan.NetKindLoopback, Label: "Loopback"}}, nil
	}

	// Initially relay is OFF -> ListRelayHosts must be empty.
	if got := m.remoteMgr.ListRelayHosts(); len(got) != 0 {
		t.Fatalf("expected empty ListRelayHosts when disabled, got %+v", got)
	}

	toggleRelayInTUI := func(want bool, alsoMutateHost bool) {
		t.Helper()
		drain(t, m, m.openSettings(settingsHosts))
		m.dialog.settings.rail = false
		s := m.dialog.settings
		idx := -1
		for i, f := range m.settingsFields(s) {
			if f.label == "Relay SSH hosts to paired devices" {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.Fatalf("relay setting field missing: %+v", m.settingsFields(s))
		}
		s.index = idx
		keys(t, m, " ")
		if s.next.RemoteServer.RelaySSHHosts != want {
			t.Fatalf("space toggle gave RelaySSHHosts=%v, want %v", s.next.RemoteServer.RelaySSHHosts, want)
		}
		if alsoMutateHost {
			s.next.Hosts[0].Name = "Linux Dev Renamed"
		}
		drain(t, m, special(m, tea.KeyCtrlS))
		if m.dialog != nil {
			t.Fatalf("settings dialog stayed open: err=%v", m.dialog.err)
		}
	}

	// 1. Toggle relay ON via TUI -> ListRelayHosts immediately advertises "dev" without restarting listener.
	toggleRelayInTUI(true, false)
	if got := m.remoteMgr.ListRelayHosts(); len(got) != 1 || got[0].ID != "dev" {
		t.Fatalf("ListRelayHosts after TUI enable = %+v, want [dev]", got)
	}
	if cur := m.remoteMgr.PeerServerStatus(); !cur.Running || len(cur.BindStatuses) == 0 || cur.BindStatuses[0].Address != listenAddr {
		t.Fatalf("toggling relay alone unexpectedly restarted listener: before=%s after=%+v", listenAddr, cur.BindStatuses)
	}

	// 2. Toggle relay OFF via TUI together with a host rename -> live Manager must stop advertising immediately.
	toggleRelayInTUI(false, true)
	if got := m.remoteMgr.ListRelayHosts(); len(got) != 0 {
		t.Fatalf("ListRelayHosts after TUI disable = %+v, want empty", got)
	}

	// 3. Toggle relay ON then OFF together with a listener change -> hostsOnly must preserve RelaySSHHosts=false!
	toggleRelayInTUI(true, false)
	if got := m.remoteMgr.ListRelayHosts(); len(got) != 1 {
		t.Fatalf("expected relay re-enabled, got %+v", got)
	}
	old := m.cfg.Clone()
	next := m.cfg.Clone()
	next.RemoteServer.RelaySSHHosts = false
	next.RemoteServer.ListenAddrs = []string{"127.0.0.1:0"}
	next.RemoteServer.Port = 29419
	next.Hosts[0].Name = "Linux Dev Renamed 2"
	cmd := m.applyRemoteConfigChanges(&old, &next)
	drain(t, m, cmd)
	if got := m.remoteMgr.ListRelayHosts(); len(got) != 0 {
		t.Fatalf("ListRelayHosts after combined listener+host+relay-off save = %+v, want empty", got)
	}
}

func TestRemoteTUIDisabledHostHiddenFromMainList(t *testing.T) {
	_, m := appFixture(t, "")
	m.cfg.Hosts = []config.HostConfig{
		{
			ID:          "prod",
			Name:        "Linux Prod",
			Kind:        config.HostKindSSH,
			Enabled:     true,
			SSHTarget:   "ops@linux-prod",
			HiddenRepos: []string{"/srv/prod-hidden"},
		},
		{
			ID:          "dev",
			Name:        "Linux Dev",
			Kind:        config.HostKindSSH,
			Enabled:     false,
			SSHTarget:   "dev@linux-dev",
			HiddenRepos: []string{"/srv/dev-hidden"},
		},
	}
	m.remoteMgr = remoteruntime.NewManager(remoteruntime.Options{
		Config:                 m.cfg,
		LocalServices:          m.svc,
		LocalBus:               m.bus,
		ClientVersion:          "0.7.0",
		AuthStoreDir:           filepath.Join(t.TempDir(), "auth-tui-disabled"),
		PeerStatusPollInterval: time.Hour,
	})
	t.Cleanup(func() { m.remoteMgr.Close() })
	m.hostSnapshots = m.remoteMgr.Snapshots()
	m.rebuildRows()

	// 1. Mixed hosts: enabled host stays visible, disabled host is hidden from main list, scope, and Hidden drawer.
	if !m.hasRemoteHosts() {
		t.Fatal("enabled remote host should keep multi-host main UI active")
	}
	visible := m.allHostSnapshots()
	if len(visible) != 2 || visible[1].Meta.ID != "prod" {
		t.Fatalf("allHostSnapshots = %+v, want [local, prod]", visible)
	}
	if scopes := m.scopeHostIDs(); !slices.Equal(scopes, []string{"", groveapp.LocalHostID, "prod"}) {
		t.Fatalf("scopeHostIDs = %v, want [\"\", local, prod]", scopes)
	}
	hidden := m.hiddenEntriesForScope()
	if len(hidden) != 1 || hidden[0].HostID != "prod" || hidden[0].Value != "/srv/prod-hidden" {
		t.Fatalf("hiddenEntriesForScope leaked disabled host: %+v", hidden)
	}

	// 2. Stale callback carrying Enabled=true/HostOnline for disabled "dev" must not restore it.
	staleDev := remoteruntime.HostSnapshot{
		Meta:   groveapp.HostMeta{ID: "dev", Name: "Linux Dev", Kind: groveapp.HostKindSSH},
		Config: config.HostConfig{ID: "dev", Name: "Linux Dev", Kind: config.HostKindSSH, Enabled: true},
		Status: groveapp.HostOnline,
		Repos:  []model.RepoSummary{{Name: "leaked", Path: "/srv/leaked"}},
	}
	staleSnaps := append(slices.Clone(m.hostSnapshots), staleDev)
	m.Update(remoteHostsChangedMsg{seq: 0, snapshots: staleSnaps})
	if scopes := m.scopeHostIDs(); slices.Contains(scopes, "dev") {
		t.Fatalf("stale seq=0 callback restored disabled dev into scopeHostIDs: %v", scopes)
	}
	if got := m.hostReposSlice("dev"); len(got) != 0 {
		t.Fatalf("hostReposSlice(dev) leaked repos for disabled host: %+v", got)
	}

	// 3. Delayed manager seq callback after applyRemoteConfigChanges disabling "prod" must not restore "prod".
	preDisableSeq := m.hostEventSeq.Add(1)
	oldCfg := m.cfg.Clone()
	nextCfg := m.cfg.Clone()
	nextCfg.Hosts[0].Enabled = false
	m.cfg = &nextCfg
	m.applyRemoteConfigChanges(&oldCfg, &nextCfg)
	if m.hasRemoteHosts() {
		t.Fatal("disabling last enabled host should hide remote main UI")
	}
	staleProd := remoteruntime.HostSnapshot{
		Meta:   groveapp.HostMeta{ID: "prod", Name: "Linux Prod", Kind: groveapp.HostKindSSH},
		Config: config.HostConfig{ID: "prod", Name: "Linux Prod", Kind: config.HostKindSSH, Enabled: true},
		Status: groveapp.HostOnline,
	}
	m.Update(remoteHostsChangedMsg{seq: preDisableSeq, snapshots: []remoteruntime.HostSnapshot{m.hostSnapshots[0], staleProd}})
	if m.hasRemoteHosts() || len(m.allHostSnapshots()) != 1 {
		t.Fatalf("delayed pre-disable callback restored prod: hasRemote=%v visible=%+v", m.hasRemoteHosts(), m.allHostSnapshots())
	}

	// 4. Settings still lists disabled hosts, and host actions hide Reconnect/Upgrade/Disconnect/Fetch.
	drain(t, m, m.openSettings(settingsHosts))
	parent := m.dialog
	s := parent.settings
	found := false
	for _, f := range m.settingsFields(s) {
		if f.label == "[SSH] Linux Dev" && f.value == "disabled" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("disabled host missing from Settings -> Hosts & Roots: %+v", m.settingsFields(s))
	}
	m.openRemoteHostActions(parent, s, 1)
	for _, forbidden := range []string{"Reconnect now", "Disconnect", "Fetch all repos", "Test SSH connection", "Upgrade remote binary"} {
		if slices.Contains(m.dialog.paths, forbidden) {
			t.Fatalf("disabled host action menu offered %q: %v", forbidden, m.dialog.paths)
		}
	}
	for _, required := range []string{"Edit host…", "Enable host", "Remove host"} {
		if !slices.Contains(m.dialog.paths, required) {
			t.Fatalf("disabled host action menu missing %q: %v", required, m.dialog.paths)
		}
	}

	// Draft-disabled host (enabled in live m.cfg, toggled off in unsaved draft) must also hide connection actions.
	m.cfg.Hosts[0].Enabled = true
	s.next.Hosts[0].Enabled = false
	m.openRemoteHostActions(parent, s, 0)
	if slices.Contains(m.dialog.paths, "Reconnect now") || slices.Contains(m.dialog.paths, "Upgrade remote binary") {
		t.Fatalf("draft-disabled host action menu offered reconnect/upgrade: %v", m.dialog.paths)
	}

	// Draft-only enabled host (disabled in live m.cfg, toggled on in unsaved draft without Ctrl+S)
	// must NOT expose runtime actions including Test SSH connection or Disconnect.
	m.cfg.Hosts[1].Enabled = false
	s.next.Hosts[1].Enabled = true
	m.openRemoteHostActions(parent, s, 1)
	for _, forbidden := range []string{"Reconnect now", "Disconnect", "Fetch all repos", "Test SSH connection", "Upgrade remote binary"} {
		if slices.Contains(m.dialog.paths, forbidden) {
			t.Fatalf("draft-only enabled host action menu offered %q before Ctrl+S save: %v", forbidden, m.dialog.paths)
		}
	}
	s.next.Hosts[1].Enabled = false

	// 5. Direct upgradeHost / openSSHTerminal / CLI dialHostForCLI must refuse disabled host.
	m.active = repoRow{hostID: "dev", repo: &model.RepoSummary{Path: "/srv/app"}}
	if cmd := m.upgradeHost("dev"); cmd != nil {
		t.Fatal("upgradeHost(disabled) returned non-nil command")
	}
	if cmd := m.openSSHTerminal(); cmd != nil {
		t.Fatal("openSSHTerminal(disabled) returned non-nil command")
	}
	cliCfg := config.Default()
	cliCfg.Hosts = []config.HostConfig{{
		ID:             "dev",
		Name:           "Linux Dev",
		Kind:           config.HostKindSSH,
		Enabled:        false,
		SSHTarget:      "dev@linux-dev",
		AllowAutoStart: true,
	}}
	if _, _, err := dialHostForCLI(context.Background(), cliCfg, "dev", eventbus.New()); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("dialHostForCLI(disabled) = %v, want disabled error", err)
	}
}
