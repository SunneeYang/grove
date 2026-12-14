package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	remoteruntime "grove/internal/remote/runtime"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

func initTempGitRepo(t *testing.T, root, repoName, fileName, content string) string {
	t.Helper()
	dir := initRepo(t, root, repoName)
	writeFixture(t, dir, fileName, content)
	gitFixture(t, dir, "add", fileName)
	gitFixture(t, dir, "commit", "-m", "initial commit "+fileName)
	return dir
}

func waitForVM(t *testing.T, c *Controller, desc string, pred func(views.ViewModel) bool) views.ViewModel {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		vm := c.Snapshot()
		if pred(vm) {
			return vm
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; hosts=%+v selected=(%q, %q) commits=%d toast=%+v",
				desc, vm.Hosts, vm.SelectedHostID, vm.SelectedRepoPath, len(vm.Commits), vm.Toast)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestControllerPeerHostPairConnectAndIsolation(t *testing.T) {
	// 1. Create a real remote Git repo and spin up a loopback server.PeerHost.
	remoteRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("eval remoteRoot: %v", err)
	}
	remoteRepo := initTempGitRepo(t, remoteRoot, "shared-app", "remote.txt", "from remote host\n")

	remoteCfg := config.Default()
	remoteCfg.Roots = []string{remoteRoot}
	remoteBus := eventbus.New()
	remoteSvcs := app.NewServices(remoteCfg, remoteBus)
	t.Cleanup(remoteSvcs.Close)

	remoteAuthDir := filepath.Join(t.TempDir(), "remote-auth")
	remoteStore, err := peer.OpenStore(remoteAuthDir)
	if err != nil {
		t.Fatalf("OpenStore remote: %v", err)
	}
	peerHost, err := server.NewPeerHost(server.PeerHostConfig{
		Config:     remoteCfg,
		Store:      remoteStore,
		Services:   remoteSvcs,
		Bus:        remoteBus,
		ServerName: "Loopback Peer",
		Version:    server.DefaultVersion,
	})
	if err != nil {
		t.Fatalf("NewPeerHost: %v", err)
	}
	t.Cleanup(func() { _ = peerHost.Close() })

	statuses, err := peerHost.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) != 1 || !statuses[0].Active {
		t.Fatalf("PeerHost.Start = %+v, err=%v", statuses, err)
	}
	boundAddr := statuses[0].Address

	pairingState, err := peerHost.OpenPairingWindow(boundAddr, peer.DefaultPairingTTL)
	if err != nil || !pairingState.Active {
		t.Fatalf("OpenPairingWindow = %+v, err=%v", pairingState, err)
	}

	// 2. Create a real local Controller with its own local Git repo.
	localRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("eval localRoot: %v", err)
	}
	localRepo := initTempGitRepo(t, localRoot, "shared-app", "local.txt", "from local host\n")

	localCfg := config.Default()
	localCfg.Roots = []string{localRoot}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	localBus := eventbus.New()
	localSvcs := app.NewServices(localCfg, localBus)

	clientAuthDir := filepath.Join(t.TempDir(), "client-auth")
	ctrl := newControllerWithServices(localCfg, localBus, localSvcs, cfgPath, nil, nil, func(opts *remoteruntime.Options) {
		opts.AuthStoreDir = clientAuthDir
	})
	t.Cleanup(ctrl.Close)

	act := ctrl.Actions()
	act.RefreshAll()
	waitForVM(t, ctrl, "local repo scanned", func(vm views.ViewModel) bool {
		return !vm.Scanning && vm.TotalRepos == 1
	})

	// 3. Pair & connect to the loopback PeerHost via Controller action.
	act.OpenAddComputer(views.AddComputerPeer)
	act.PairPeerHost(pairingState.InviteURI, "Remote Workstation")

	vm := waitForVM(t, ctrl, "remote peer host online with repos", func(vm views.ViewModel) bool {
		if len(vm.Hosts) != 2 {
			return false
		}
		for _, h := range vm.Hosts {
			if h.Meta.ID != app.LocalHostID && h.Status == app.HostOnline && h.RepoCount == 1 {
				return true
			}
		}
		return false
	})

	if vm.TotalRepos != 2 {
		t.Fatalf("TotalRepos = %d, want 2 (1 local + 1 remote)", vm.TotalRepos)
	}

	// Verify secret was NEVER written into config.toml.
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.toml: %v", err)
	}
	if len(vm.Config.Hosts) != 1 || vm.Config.Hosts[0].CertFingerprint == "" {
		t.Fatalf("saved host config = %+v", vm.Config.Hosts)
	}
	if got := string(rawCfg); len(got) == 0 || !containsSubstr(got, "Remote Workstation") {
		t.Fatalf("config.toml missing saved remote host: %s", got)
	}

	remoteHostID := vm.Config.Hosts[0].ID

	// 4. Select remote repo and verify history loads over RPC without colliding with local repo.
	act.SelectHostRepo(remoteHostID, remoteRepo)
	vm = waitForVM(t, ctrl, "remote commit history loaded", func(vm views.ViewModel) bool {
		return vm.SelectedHostID == remoteHostID &&
			vm.SelectedRepoPath == remoteRepo &&
			len(vm.Commits) == 2 &&
			vm.Commits[0].Subject == "initial commit remote.txt"
	})

	// Select local repo and verify its commit history is independent.
	act.SelectHostRepo(app.LocalHostID, localRepo)
	waitForVM(t, ctrl, "local commit history loaded", func(vm views.ViewModel) bool {
		return vm.SelectedHostID == app.LocalHostID &&
			vm.SelectedRepoPath == localRepo &&
			len(vm.Commits) == 2 &&
			vm.Commits[0].Subject == "initial commit local.txt"
	})

	// 5. Verify embedded PeerHost toggle + pairing invite + cancel + SSH consent & remote AskPass wiring.
	act.SaveRemoteServer(29418, []string{"127.0.0.1:0"})
	act.ToggleRemoteServer(true)
	waitForVM(t, ctrl, "embedded peer host running", func(vm views.ViewModel) bool {
		return vm.RemoteServer.Running && vm.RemoteServer.ServerFP != ""
	})
	act.GeneratePairingInvite("")
	waitForVM(t, ctrl, "pairing invite active", func(vm views.ViewModel) bool {
		return vm.RemoteServer.Pairing.Active && vm.RemoteServer.Pairing.InviteURI != ""
	})
	act.CancelPairingInvite()
	waitForVM(t, ctrl, "pairing invite cancelled", func(vm views.ViewModel) bool {
		return !vm.RemoteServer.Pairing.Active
	})
	act.ToggleRemoteServer(false)
	waitForVM(t, ctrl, "embedded peer host stopped", func(vm views.ViewModel) bool {
		return !vm.RemoteServer.Running
	})

	// SSH Consent channel round-trip.
	consentDone := make(chan ssh.UpgradeDecision, 1)
	go func() {
		prompter := &guiSSHConsentPrompter{c: ctrl}
		dec, err := prompter.ConfirmUpgrade(context.Background(), ssh.UpgradeConsentRequest{
			HostName:   "Linux Build",
			OldVersion: "0.4.0",
			NewVersion: "0.5.0",
		})
		if err != nil {
			t.Errorf("ConfirmUpgrade error: %v", err)
		}
		consentDone <- dec
	}()
	vm = waitForVM(t, ctrl, "SSH consent modal visible", func(vm views.ViewModel) bool {
		return vm.SSHConsent != nil && vm.SSHConsent.Kind == views.SSHConsentUpgrade
	})
	act.SubmitSSHConsent(vm.SSHConsent.ID, views.SSHConsentResponse{
		Allowed:         true,
		UpgradeDecision: ssh.UpgradeDecisionUpgradeRestart,
	})
	if got := <-consentDone; got != ssh.UpgradeDecisionUpgradeRestart {
		t.Fatalf("SSH consent decision = %q, want %q", got, ssh.UpgradeDecisionUpgradeRestart)
	}

	// Remote AskPass context propagation round-trip.
	askPassDone := make(chan gitexec.AskPassResponse, 1)
	go func() {
		resp, err := ctrl.handleRemoteAskPass(context.Background(), remoteHostID, "Remote Workstation", "git fetch", gitexec.AskPassRequest{
			Prompt:   "Password:",
			Kind:     gitexec.AskPassHTTPSSecret,
			IsSecret: true,
		})
		if err != nil {
			t.Errorf("remote AskPass error: %v", err)
		}
		askPassDone <- resp
	}()
	vm = waitForVM(t, ctrl, "remote AskPass prompt visible", func(vm views.ViewModel) bool {
		return vm.AskPassPrompt != nil && vm.AskPassPrompt.RemoteHost == "Remote Workstation" && vm.AskPassPrompt.RemoteAction == "git fetch"
	})
	act.SubmitAskPass(vm.AskPassPrompt.ID, "secret-token")
	if resp := <-askPassDone; resp.Cancelled || resp.Value != "secret-token" {
		t.Fatalf("remote AskPass resp = %+v", resp)
	}

	// Disconnect, Reconnect, FetchHost, and RemoveRemoteHost round-trip via remoteruntime.Manager.
	act.DisconnectHost(remoteHostID)
	waitForVM(t, ctrl, "remote peer host disconnected", func(vm views.ViewModel) bool {
		for _, h := range vm.Hosts {
			if h.Meta.ID == remoteHostID {
				return h.Status == app.HostOffline
			}
		}
		return false
	})
	act.ReconnectHost(remoteHostID)
	waitForVM(t, ctrl, "remote peer host reconnected", func(vm views.ViewModel) bool {
		for _, h := range vm.Hosts {
			if h.Meta.ID == remoteHostID {
				return h.Status == app.HostOnline && h.RepoCount == 1
			}
		}
		return false
	})
	act.FetchHost(remoteHostID)
	waitForVM(t, ctrl, "remote host fetch completed", func(vm views.ViewModel) bool {
		return !vm.BatchRunning && vm.LastBatch != nil && vm.LastBatch.Operation == "fetch"
	})
	act.RemoveRemoteHost(remoteHostID)
	waitForVM(t, ctrl, "remote peer host removed", func(vm views.ViewModel) bool {
		return len(vm.Hosts) == 1 && vm.TotalRepos == 1
	})
}

func containsSubstr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func startLoopbackPeerHost(t *testing.T, roots []string, serverName string) (string, string) {
	t.Helper()
	remoteCfg := config.Default()
	remoteCfg.Roots = slices.Clone(roots)
	remoteBus := eventbus.New()
	remoteSvcs := app.NewServices(remoteCfg, remoteBus)
	t.Cleanup(remoteSvcs.Close)

	remoteStore, err := peer.OpenStore(filepath.Join(t.TempDir(), "remote-auth"))
	if err != nil {
		t.Fatalf("OpenStore remote: %v", err)
	}
	peerHost, err := server.NewPeerHost(server.PeerHostConfig{
		Config:     remoteCfg,
		Store:      remoteStore,
		Services:   remoteSvcs,
		Bus:        remoteBus,
		ServerName: serverName,
		Version:    server.DefaultVersion,
	})
	if err != nil {
		t.Fatalf("NewPeerHost: %v", err)
	}
	t.Cleanup(func() { _ = peerHost.Close() })

	statuses, err := peerHost.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) != 1 || !statuses[0].Active {
		t.Fatalf("PeerHost.Start = %+v, err=%v", statuses, err)
	}
	boundAddr := statuses[0].Address
	pairingState, err := peerHost.OpenPairingWindow(boundAddr, peer.DefaultPairingTTL)
	if err != nil || !pairingState.Active {
		t.Fatalf("OpenPairingWindow = %+v, err=%v", pairingState, err)
	}
	return boundAddr, pairingState.InviteURI
}

func TestControllerRemoteVisibilityPinScopeCollapseAndBatch(t *testing.T) {
	remoteRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remoteKeep := initTempGitRepo(t, filepath.Join(remoteRoot, "rgroup-a"), "remote-keep", "rk.txt", "rk\n")
	remoteHide := initTempGitRepo(t, filepath.Join(remoteRoot, "rgroup-b"), "remote-hide", "rh.txt", "rh\n")
	attachBareRemote(t, remoteKeep)
	attachBareRemote(t, remoteHide)
	_, inviteURI := startLoopbackPeerHost(t, []string{remoteRoot}, "Remote Peer")

	localRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	localKeep := initTempGitRepo(t, filepath.Join(localRoot, "lgroup"), "local-keep", "lk.txt", "lk\n")
	localHide := initTempGitRepo(t, filepath.Join(localRoot, "lgroup"), "local-hide", "lh.txt", "lh\n")
	attachBareRemote(t, localKeep)
	attachBareRemote(t, localHide)

	localCfg := config.Default()
	localCfg.Roots = []string{localRoot}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	localBus := eventbus.New()
	localSvcs := app.NewServices(localCfg, localBus)
	clientAuthDir := filepath.Join(t.TempDir(), "client-auth")
	ctrl := newControllerWithServices(localCfg, localBus, localSvcs, cfgPath, nil, nil, func(opts *remoteruntime.Options) {
		opts.AuthStoreDir = clientAuthDir
	})
	t.Cleanup(ctrl.Close)

	act := ctrl.Actions()
	act.RefreshAll()
	waitForVM(t, ctrl, "local repos scanned", func(vm views.ViewModel) bool {
		return !vm.Scanning && vm.TotalRepos == 2
	})

	act.PairPeerHost(inviteURI, "Remote Peer")
	vm := waitForVM(t, ctrl, "remote peer online with 2 repos", func(vm views.ViewModel) bool {
		return len(vm.Hosts) == 2 && vm.Hosts[1].Status == app.HostOnline && vm.Hosts[1].RepoCount == 2 && vm.TotalRepos == 4
	})
	remoteID := vm.Config.Hosts[0].ID

	// Select remoteHide then hide it -> clears selection, updates HostSection/TotalRepos/HiddenEntries.
	act.SelectHostRepo(remoteID, remoteHide)
	waitForVM(t, ctrl, "remoteHide selected", func(vm views.ViewModel) bool {
		return vm.SelectedHostID == remoteID && vm.SelectedRepoPath == remoteHide
	})
	act.HideRepo(remoteID, remoteHide)
	vm = waitForVM(t, ctrl, "remoteHide hidden", func(vm views.ViewModel) bool {
		return vm.TotalRepos == 3 && vm.SelectedRepoPath == "" && len(vm.HiddenEntries) == 1
	})
	if vm.Hosts[1].RepoCount != 1 {
		t.Fatalf("remote HostSection.RepoCount = %d, want 1", vm.Hosts[1].RepoCount)
	}

	// Unhide remote entry -> immediately reappears from cached snap.Repos.
	act.UnhideEntry(vm.HiddenEntries[0])
	vm = waitForVM(t, ctrl, "remoteHide unhidden immediately", func(vm views.ViewModel) bool {
		return vm.TotalRepos == 4 && len(vm.HiddenEntries) == 0 && vm.Hosts[1].RepoCount == 2
	})

	// Hide remote group "rgroup-b" and local repo localHide.
	act.HideDir(remoteID, "rgroup-b")
	act.HideRepo(app.LocalHostID, localHide)
	vm = waitForVM(t, ctrl, "remote dir and local repo hidden", func(vm views.ViewModel) bool {
		return vm.TotalRepos == 2 && len(vm.HiddenEntries) == 2
	})

	// Pin both visible repos and verify HostScope filters TotalRepos, PinnedRepos, HiddenEntries, and BatchFetch.
	act.TogglePinRepo(app.LocalHostID, localKeep)
	act.TogglePinRepo(remoteID, remoteKeep)
	vm = waitForVM(t, ctrl, "both hosts pinned", func(vm views.ViewModel) bool { return len(vm.PinnedRepos) == 2 })

	act.SetHostScope(remoteID)
	vm = ctrl.Snapshot()
	if vm.TotalRepos != 1 || len(vm.PinnedRepos) != 1 || vm.PinnedRepos[0].HostID != remoteID ||
		len(vm.HiddenEntries) != 1 || vm.HiddenEntries[0].HostID != remoteID {
		t.Fatalf("remote HostScope projection mismatch: total=%d pinned=%+v hidden=%+v", vm.TotalRepos, vm.PinnedRepos, vm.HiddenEntries)
	}
	act.BatchFetch("")
	vm = waitForVM(t, ctrl, "scoped remote batch fetch", func(vm views.ViewModel) bool {
		return !vm.BatchRunning && vm.LastBatch != nil && vm.LastBatch.Operation == "fetch"
	})
	if len(vm.LastBatch.Items) != 1 || vm.LastBatch.Items[0].RepoPath != remoteKeep {
		t.Fatalf("remote-scoped BatchFetch items = %+v, want only %q", vm.LastBatch.Items, remoteKeep)
	}

	// All-hosts scope BatchFetch fetches both visible repos and skips hidden ones.
	act.SetHostScope("")
	act.BatchFetch("")
	vm = waitForVM(t, ctrl, "all-hosts batch fetch skips hidden", func(vm views.ViewModel) bool {
		return !vm.BatchRunning && vm.LastBatch != nil && len(vm.LastBatch.Items) == 2
	})
	gotPaths := []string{vm.LastBatch.Items[0].RepoPath, vm.LastBatch.Items[1].RepoPath}
	if !slices.Contains(gotPaths, localKeep) || !slices.Contains(gotPaths, remoteKeep) {
		t.Fatalf("all-hosts BatchFetch items = %v, want [%q, %q]", gotPaths, localKeep, remoteKeep)
	}

	// Remote collapse persistence across fresh Controller reload.
	act.ToggleHost(remoteID)
	act.ToggleHostGroup(remoteID, "rgroup-a")
	ctrl.mu.Lock()
	ctrl.flushSettingsLocked()
	ctrl.mu.Unlock()

	reloadedCfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	bus2 := eventbus.New()
	svcs2 := app.NewServices(reloadedCfg, bus2)
	ctrl2 := newControllerWithServices(reloadedCfg, bus2, svcs2, cfgPath, nil, nil, func(opts *remoteruntime.Options) {
		opts.AuthStoreDir = clientAuthDir
	})
	t.Cleanup(ctrl2.Close)

	vm2 := ctrl2.Snapshot()
	if !vm2.CollapsedHosts[remoteID] || !vm2.IsGroupCollapsed(remoteID, "rgroup-a") {
		t.Fatalf("reloaded remote collapse state missing: hosts=%v groups=%v", vm2.CollapsedHosts, vm2.CollapsedGroups)
	}
}

func TestControllerPeerMultiDirectoryRootsAndSavePeerHost(t *testing.T) {
	baseDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dirA := filepath.Join(baseDir, "ws-a")
	dirB := filepath.Join(baseDir, "ws-b")
	repoA := initTempGitRepo(t, dirA, "repo-a", "a.txt", "a\n")
	repoB := initTempGitRepo(t, dirB, "repo-b", "b.txt", "b\n")

	boundAddr, inviteURI := startLoopbackPeerHost(t, []string{dirA, dirB}, "Multi-Root Peer")

	localCfg := config.Default()
	localCfg.Roots = []string{t.TempDir()}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	localBus := eventbus.New()
	localSvcs := app.NewServices(localCfg, localBus)
	clientAuthDir := filepath.Join(t.TempDir(), "client-auth")
	ctrl := newControllerWithServices(localCfg, localBus, localSvcs, cfgPath, nil, nil, func(opts *remoteruntime.Options) {
		opts.AuthStoreDir = clientAuthDir
	})
	t.Cleanup(ctrl.Close)

	act := ctrl.Actions()

	// Pair with subset root [dirA] -> only repoA should be discovered.
	act.OpenAddComputer(views.AddComputerPeer)
	act.PairPeerHostWithRoots(inviteURI, "Scoped Peer", []string{dirA, dirA, " "})
	vm := waitForVM(t, ctrl, "peer paired with dirA subset", func(vm views.ViewModel) bool {
		return len(vm.Hosts) == 2 && vm.Hosts[1].Status == app.HostOnline &&
			vm.Hosts[1].RepoCount == 1 && len(vm.Hosts[1].Groups) == 1 &&
			vm.Hosts[1].Groups[0].Repos[0].Path == repoA
	})
	remoteID := vm.Config.Hosts[0].ID
	if !slices.Equal(vm.Config.Hosts[0].Roots, []string{dirA}) {
		t.Fatalf("saved peer roots = %v, want [%q]", vm.Config.Hosts[0].Roots, dirA)
	}

	// OpenEditComputer populates read-only Address and structured Roots.
	act.OpenEditComputer(remoteID)
	editVM := ctrl.Snapshot()
	if editVM.AddComputer == nil || editVM.AddComputer.Address != boundAddr || !slices.Equal(editVM.AddComputer.Roots, []string{dirA}) {
		t.Fatalf("OpenEditComputer modal = %+v, want address=%q roots=[%q]", editVM.AddComputer, boundAddr, dirA)
	}

	// SavePeerHost updates display name + switches roots to [dirB], triggering reconnect to subset dirB.
	act.SavePeerHost(remoteID, "Renamed Peer", []string{dirB})
	vm = waitForVM(t, ctrl, "peer reconnected with dirB subset", func(vm views.ViewModel) bool {
		return vm.AddComputer == nil && len(vm.Hosts) == 2 && vm.Hosts[1].Status == app.HostOnline &&
			vm.Hosts[1].Meta.Name == "Renamed Peer" && vm.Hosts[1].RepoCount == 1 &&
			len(vm.Hosts[1].Groups) == 1 && vm.Hosts[1].Groups[0].Repos[0].Path == repoB
	})

	ctrl.mu.Lock()
	ctrl.flushSettingsLocked()
	ctrl.mu.Unlock()
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if len(loaded.Hosts) != 1 || loaded.Hosts[0].Name != "Renamed Peer" || !slices.Equal(loaded.Hosts[0].Roots, []string{dirB}) {
		t.Fatalf("persisted SavePeerHost config = %+v", loaded.Hosts)
	}

	// Clearing roots reconnects to all shared server roots [dirA, dirB], preserving name when empty.
	act.SavePeerHost(remoteID, "", nil)
	waitForVM(t, ctrl, "peer reconnected with all roots", func(vm views.ViewModel) bool {
		return len(vm.Hosts) == 2 && vm.Hosts[1].Status == app.HostOnline &&
			vm.Hosts[1].Meta.Name == "Renamed Peer" && vm.Hosts[1].RepoCount == 2
	})
}

func TestSSHTerminalCommand(t *testing.T) {
	wantRemote := "cd '/home/dev/my repo' && exec ${SHELL:-sh} -l"

	name, args := sshTerminalCommand("darwin", "Ghostty", "dev", "/home/dev/my repo")
	wantGhostty := []string{"-na", "Ghostty", "--args", "-e", "ssh", "-t", "--", "dev", wantRemote}
	if name != "open" || !slices.Equal(args, wantGhostty) {
		t.Fatalf("darwin Ghostty = %q %q, want open %q", name, args, wantGhostty)
	}

	name, args = sshTerminalCommand("darwin", "WezTerm", "dev", "/home/dev/my repo")
	wantWez := []string{"-na", "WezTerm", "--args", "start", "--", "ssh", "-t", "--", "dev", wantRemote}
	if name != "open" || !slices.Equal(args, wantWez) {
		t.Fatalf("darwin WezTerm = %q %q, want open %q", name, args, wantWez)
	}

	name, args = sshTerminalCommand("darwin", "iTerm", "dev", "/home/dev/my repo")
	if name != "osascript" || len(args) != 2 || !strings.Contains(args[1], `tell application "iTerm"`) || !strings.Contains(args[1], "create window with default profile command") {
		t.Fatalf("darwin iTerm = %q %q", name, args)
	}

	name, args = sshTerminalCommand("darwin", "", "dev", "/home/dev/my repo")
	if name != "osascript" || len(args) != 2 || !strings.Contains(args[1], `tell application "Terminal"`) {
		t.Fatalf("darwin fallback = %q %q", name, args)
	}

	name, args = sshTerminalCommand("windows", "Windows Terminal", "dev", "/home/dev/my repo")
	if name != "wt.exe" || !slices.Equal(args, []string{"ssh", "-t", "--", "dev", wantRemote}) {
		t.Fatalf("windows wt = %q %q", name, args)
	}

	name, args = sshTerminalCommand("linux", "Ghostty", "dev", "/home/dev/my repo")
	if name != "ghostty" || !slices.Equal(args, []string{"-e", "ssh", "-t", "--", "dev", wantRemote}) {
		t.Fatalf("linux ghostty = %q %q", name, args)
	}
}

type offlineSSHRunner struct{}

func (offlineSSHRunner) Run(_ context.Context, _ string, _ []string, _ io.Reader) (ssh.CommandResult, error) {
	return ssh.CommandResult{}, errors.New("offline test ssh stub")
}

func (offlineSSHRunner) Start(_ context.Context, _ string, _ []string) (*ssh.SessionPipe, error) {
	return nil, errors.New("offline test ssh stub")
}

func TestTogglePeerRelayOffDuringWorkspaceSaveStaysDisabled(t *testing.T) {
	ws1, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws2, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	authDir := filepath.Join(t.TempDir(), "auth")

	cfg := config.Default()
	cfg.Roots = []string{ws1}
	cfg.RemoteServer.Enabled = true
	cfg.RemoteServer.ListenAddrs = []string{"127.0.0.1:0"}
	cfg.RemoteServer.RelaySSHHosts = true
	cfg.Hosts = []config.HostConfig{{
		ID:             "dev",
		Name:           "Linux Dev",
		Kind:           config.HostKindSSH,
		Enabled:        true,
		SSHTarget:      "dev@linux-dev",
		AllowAutoStart: true,
	}}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	bus := eventbus.New()
	svcs := app.NewServices(cfg, bus)
	ctrl := newControllerWithServices(cfg, bus, svcs, cfgPath, nil, nil, func(opts *remoteruntime.Options) {
		opts.AuthStoreDir = authDir
		opts.PeerStatusPollInterval = time.Hour
		opts.BootstrapperFactory = func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: offlineSSHRunner{}, ClientVersion: "0.7.0"}
		}
	})
	t.Cleanup(ctrl.Close)

	waitForVM(t, ctrl, "peer server running with relay enabled", func(vm views.ViewModel) bool {
		return vm.RemoteServer.Running && vm.RemoteServer.RelaySSHHosts
	})
	if got := ctrl.remoteMgr.ListRelayHosts(); len(got) != 1 || got[0].ID != "dev" {
		t.Fatalf("initial ListRelayHosts = %+v, want [dev]", got)
	}

	act := ctrl.Actions()
	for i := range 5 {
		// Re-enable relay on iterations > 0 so we exercise the exact race multiple times.
		if i > 0 {
			act.TogglePeerRelay(true)
			if got := ctrl.remoteMgr.ListRelayHosts(); len(got) != 1 {
				t.Fatalf("iter %d: expected relay re-enabled, got %+v", i, got)
			}
		}

		// Capture stale draft with RelaySSHHosts=true, change local workspace root,
		// trigger SaveConfig(..., SettingsHosts, true), and immediately toggle relay OFF.
		staleDraft := ctrl.Snapshot().Config.Clone()
		if !staleDraft.RemoteServer.RelaySSHHosts {
			t.Fatalf("iter %d: expected stale draft to start with RelaySSHHosts=true", i)
		}
		if i%2 == 0 {
			staleDraft.Roots = []string{ws2}
		} else {
			staleDraft.Roots = []string{ws1, ws2}
		}

		if err := act.SaveConfig(staleDraft, views.SettingsHosts, true); err != nil {
			t.Fatalf("iter %d: SaveConfig failed: %v", i, err)
		}
		act.TogglePeerRelay(false)

		ctrl.mu.Lock()
		ctrl.flushSettingsLocked()
		ctrl.mu.Unlock()

		vm := ctrl.Snapshot()
		if vm.RemoteServer.RelaySSHHosts {
			t.Fatalf("iter %d: vm.RemoteServer.RelaySSHHosts reverted to true after workspace save", i)
		}
		if vm.Config.RemoteServer.RelaySSHHosts {
			t.Fatalf("iter %d: vm.Config.RemoteServer.RelaySSHHosts reverted to true after workspace save", i)
		}
		if got := ctrl.remoteMgr.ListRelayHosts(); len(got) != 0 {
			t.Fatalf("iter %d: runtime ListRelayHosts restored %+v after relay disabled", i, got)
		}
		loaded, err := config.Load(cfgPath)
		if err != nil {
			t.Fatalf("iter %d: config.Load: %v", i, err)
		}
		if loaded.RemoteServer.RelaySSHHosts {
			t.Fatalf("iter %d: on-disk config.toml reverted relay_ssh_hosts to true", i)
		}
		if !slices.Equal(loaded.Roots, staleDraft.Roots) {
			t.Fatalf("iter %d: saved Roots = %v, want %v", i, loaded.Roots, staleDraft.Roots)
		}
	}
}

func TestWorkspaceSaveDoesNotRestoreDisabledOrRemovedSSHHost(t *testing.T) {
	for _, action := range []string{"disable", "remove"} {
		t.Run(action, func(t *testing.T) {
			ws1, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ws2, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			cfgPath := filepath.Join(t.TempDir(), "config.toml")
			authDir := filepath.Join(t.TempDir(), "auth")

			cfg := config.Default()
			cfg.Roots = []string{ws1}
			cfg.RemoteServer.Enabled = true
			cfg.RemoteServer.ListenAddrs = []string{"127.0.0.1:0"}
			cfg.RemoteServer.RelaySSHHosts = true
			cfg.Hosts = []config.HostConfig{{
				ID:             "dev",
				Name:           "Linux Dev",
				Kind:           config.HostKindSSH,
				Enabled:        true,
				SSHTarget:      "dev@linux-dev",
				AllowAutoStart: true,
			}}
			if err := config.Save(cfgPath, cfg); err != nil {
				t.Fatal(err)
			}

			bus := eventbus.New()
			svcs := app.NewServices(cfg, bus)
			ctrl := newControllerWithServices(cfg, bus, svcs, cfgPath, nil, nil, func(opts *remoteruntime.Options) {
				opts.AuthStoreDir = authDir
				opts.PeerStatusPollInterval = time.Hour
				opts.BootstrapperFactory = func() *ssh.Bootstrapper {
					return &ssh.Bootstrapper{Runner: offlineSSHRunner{}, ClientVersion: "0.7.0"}
				}
			})
			t.Cleanup(ctrl.Close)

			waitForVM(t, ctrl, "peer server running with relay enabled", func(vm views.ViewModel) bool {
				return vm.RemoteServer.Running && vm.RemoteServer.RelaySSHHosts
			})
			if got := ctrl.remoteMgr.ListRelayHosts(); len(got) != 1 || got[0].ID != "dev" {
				t.Fatalf("initial ListRelayHosts = %+v, want [dev]", got)
			}

			act := ctrl.Actions()
			draft := ctrl.Snapshot().Config.Clone()
			draft.Roots = []string{ws2}
			if err := act.SaveConfig(draft, views.SettingsHosts, true); err != nil {
				t.Fatalf("SaveConfig: %v", err)
			}
			if action == "disable" {
				act.ToggleRemoteHostEnabled("dev", false)
			} else {
				act.RemoveRemoteHost("dev")
			}

			ctrl.mu.Lock()
			ctrl.flushSettingsLocked()
			ctrl.mu.Unlock()

			vm := ctrl.Snapshot()
			loaded, err := config.Load(cfgPath)
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			if !slices.Equal(loaded.Roots, []string{ws2}) {
				t.Fatalf("saved Roots = %v, want [%s]", loaded.Roots, ws2)
			}
			if action == "disable" {
				if len(vm.Config.Hosts) != 1 || vm.Config.Hosts[0].Enabled {
					t.Fatalf("VM restored disabled host: %+v", vm.Config.Hosts)
				}
				if len(loaded.Hosts) != 1 || loaded.Hosts[0].Enabled {
					t.Fatalf("disk config restored disabled host: %+v", loaded.Hosts)
				}
			} else {
				if len(vm.Config.Hosts) != 0 {
					t.Fatalf("VM restored removed host: %+v", vm.Config.Hosts)
				}
				if len(loaded.Hosts) != 0 {
					t.Fatalf("disk config restored removed host: %+v", loaded.Hosts)
				}
			}
			if got := ctrl.remoteMgr.ListRelayHosts(); len(got) != 0 {
				t.Fatalf("ListRelayHosts still advertises revoked host: %+v", got)
			}
			if _, err := ctrl.remoteMgr.ResolveRelayHost("dev"); !errors.Is(err, rpc.ErrPermissionDenied) {
				t.Fatalf("ResolveRelayHost(dev) = %v, want ErrPermissionDenied", err)
			}
		})
	}
}

func TestToggleRemoteServerOffDuringWorkspaceSaveNeverRestartsPeerHost(t *testing.T) {
	ws1, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws2, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	authDir := filepath.Join(t.TempDir(), "auth")

	cfg := config.Default()
	cfg.Roots = []string{ws1}
	cfg.RemoteServer.Enabled = true
	cfg.RemoteServer.ListenAddrs = []string{"127.0.0.1:0"}
	cfg.RemoteServer.RelaySSHHosts = true
	cfg.Hosts = []config.HostConfig{{
		ID:             "dev",
		Name:           "Linux Dev",
		Kind:           config.HostKindSSH,
		Enabled:        true,
		SSHTarget:      "dev@linux-dev",
		AllowAutoStart: true,
	}}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	bus := eventbus.New()
	svcs := app.NewServices(cfg, bus)
	ctrl := newControllerWithServices(cfg, bus, svcs, cfgPath, nil, nil, func(opts *remoteruntime.Options) {
		opts.AuthStoreDir = authDir
		opts.PeerStatusPollInterval = time.Hour
		opts.BootstrapperFactory = func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: offlineSSHRunner{}, ClientVersion: "0.7.0"}
		}
	})
	t.Cleanup(ctrl.Close)

	waitForVM(t, ctrl, "peer server running", func(vm views.ViewModel) bool {
		return vm.RemoteServer.Running && vm.RemoteServer.RelaySSHHosts
	})
	act := ctrl.Actions()

	draft := ctrl.Snapshot().Config.Clone()
	draft.Roots = []string{ws2}
	if err := act.SaveConfig(draft, views.SettingsHosts, true); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	act.ToggleRemoteServer(false)
	waitForVM(t, ctrl, "peer server stopped", func(vm views.ViewModel) bool {
		return !vm.RemoteServer.Busy && !vm.RemoteServer.Running
	})

	ctrl.mu.Lock()
	ctrl.flushSettingsLocked()
	ctrl.mu.Unlock()

	// Even a late general sync with an older enabled snapshot MUST NOT restart PeerHost.
	ctrl.remoteMgr.SyncConfigPreservingRemoteServer(&draft)

	if st := ctrl.remoteMgr.PeerServerStatus(); st.Running {
		t.Fatalf("PeerHost restarted after ToggleRemoteServer(false): %+v", st)
	}
	vm := ctrl.Snapshot()
	if vm.RemoteServer.Running || vm.Config.RemoteServer.Enabled {
		t.Fatalf("VM still reports sharing enabled: running=%v cfg.enabled=%v", vm.RemoteServer.Running, vm.Config.RemoteServer.Enabled)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loaded.RemoteServer.Enabled {
		t.Fatalf("disk config.toml reverted RemoteServer.Enabled to true")
	}
	if !slices.Equal(loaded.Roots, []string{ws2}) {
		t.Fatalf("saved Roots = %v, want [%s]", loaded.Roots, ws2)
	}
}

type gatedProbeSSHRunner struct {
	mu           sync.Mutex
	runs         atomic.Int32
	starts       atomic.Int32
	gateTarget   string
	entered      chan struct{}
	release      chan struct{}
	finished     chan struct{}
	ignoreCancel bool
}

func (r *gatedProbeSSHRunner) Run(ctx context.Context, _ string, args []string, _ io.Reader) (ssh.CommandResult, error) {
	cmd := ""
	if len(args) > 0 {
		cmd = args[len(args)-1]
	}
	r.mu.Lock()
	gateTarget, entered, release, finished, ignoreCancel := r.gateTarget, r.entered, r.release, r.finished, r.ignoreCancel
	r.mu.Unlock()
	gated := gateTarget != "" && slices.Contains(args, gateTarget)
	if !gated || !ignoreCancel {
		if err := ctx.Err(); err != nil {
			return ssh.CommandResult{}, err
		}
	}
	r.runs.Add(1)
	if strings.Contains(cmd, "uname -sm") {
		if gated {
			if entered != nil {
				select {
				case entered <- struct{}{}:
				default:
				}
			}
			if release != nil {
				if ignoreCancel {
					<-release
				} else {
					select {
					case <-release:
					case <-ctx.Done():
						return ssh.CommandResult{}, ctx.Err()
					}
				}
			}
		}
		return ssh.CommandResult{Stdout: []byte("Linux x86_64\n")}, nil
	}
	if strings.Contains(cmd, "command -v grove") || strings.Contains(cmd, "grove.sock") {
		return ssh.CommandResult{Stdout: []byte("BIN:/usr/local/bin/grove\n")}, nil
	}
	if strings.Contains(cmd, "--protocol-info") {
		if gated && finished != nil {
			select {
			case finished <- struct{}{}:
			default:
			}
		}
		return ssh.CommandResult{Stdout: []byte(`{"version":"0.7.0","protocol_version":1}`)}, nil
	}
	return ssh.CommandResult{}, nil
}

func (r *gatedProbeSSHRunner) Start(_ context.Context, _ string, _ []string) (*ssh.SessionPipe, error) {
	r.starts.Add(1)
	return nil, errors.New("offline test ssh stub")
}

func TestDisabledHostHiddenFromMainSidebarAndCannotReconnect(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfg := config.Default()
	cfg.Roots = []string{ws}
	cfg.Hosts = []config.HostConfig{{
		ID:          "dev",
		Name:        "Linux Dev",
		Kind:        config.HostKindSSH,
		Enabled:     true,
		SSHTarget:   "dev@linux-dev",
		Roots:       []string{"/srv/work"},
		HiddenRepos: []string{"/srv/work/secret"},
	}}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	probeRunner := &gatedProbeSSHRunner{}
	bus := eventbus.New()
	svcs := app.NewServices(cfg, bus)
	ctrl := newControllerWithServices(cfg, bus, svcs, cfgPath, nil, nil, func(opts *remoteruntime.Options) {
		opts.AuthStoreDir = filepath.Join(t.TempDir(), "auth-disabled")
		opts.PeerStatusPollInterval = time.Hour
		opts.BootstrapperFactory = func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: probeRunner, ClientVersion: "0.7.0"}
		}
	})
	t.Cleanup(ctrl.Close)

	act := ctrl.Actions()
	vm0 := ctrl.Snapshot()
	if len(vm0.Hosts) != 2 || vm0.Hosts[1].Meta.ID != "dev" {
		t.Fatalf("enabled host missing from main sidebar: %+v", vm0.Hosts)
	}

	// Select a repo on "dev" and scope to "dev", then disable it -> clears selection, scope, and workspace hidden list.
	ctrl.update(func() bool {
		repo := model.RepoSummary{Name: "api", Path: "/srv/work/api", Branch: "main"}
		ctrl.setHostTargetLocked("dev", &repo, repo.Path)
		return true
	})
	act.SetHostScope("dev")
	act.ToggleRemoteHostEnabled("dev", false)
	vm1 := ctrl.Snapshot()
	if len(vm1.Hosts) != 1 || vm1.Hosts[0].Meta.ID != app.LocalHostID {
		t.Fatalf("disabled host still visible in main sidebar: %+v", vm1.Hosts)
	}
	if vm1.HostScope != "" || vm1.SelectedHostID != app.LocalHostID || vm1.SelectedRepoPath != "" {
		t.Fatalf("disable did not clear scope/selection: scope=%q host=%q repo=%q", vm1.HostScope, vm1.SelectedHostID, vm1.SelectedRepoPath)
	}
	if len(vm1.HiddenEntries) != 0 {
		t.Fatalf("workspace HiddenEntries leaked disabled host entries: %+v", vm1.HiddenEntries)
	}
	if got := app.HiddenEntriesForHost("dev", vm1.Config); len(got) != 1 || got[0].Value != "/srv/work/secret" {
		t.Fatalf("Settings HiddenEntriesForHost(dev) lost disabled host hidden repo: %+v", got)
	}
	if len(vm1.Config.Hosts) != 1 || vm1.Config.Hosts[0].Enabled {
		t.Fatalf("disabled host missing from Config.Hosts: %+v", vm1.Config.Hosts)
	}

	// SetHostScope must reject a disabled host and keep workspace HiddenEntries empty.
	act.SetHostScope("dev")
	if vmScoped := ctrl.Snapshot(); vmScoped.HostScope != "" || len(vmScoped.HiddenEntries) != 0 {
		t.Fatalf("SetHostScope accepted disabled host: scope=%q hidden=%+v", vmScoped.HostScope, vmScoped.HiddenEntries)
	}

	// openRemoteExternal must reject a disabled SSH host.
	if err := ctrl.openRemoteExternal(context.Background(), "dev", "/srv/work/api", workspace.ToolTerminal, ""); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("openRemoteExternal(disabled) = %v, want disabled error", err)
	}

	// Editing a disabled SSH host via ProbeSSHHost must save without probing, re-enabling, or reconnecting.
	waitForVM(t, ctrl, "manager synced disabled dev", func(views.ViewModel) bool {
		snap, ok := ctrl.remoteMgr.Snapshot("dev")
		return ok && snap.IsDisabled() && snap.Status == app.HostOffline
	})
	runsBefore := probeRunner.runs.Load()
	startsBefore := probeRunner.starts.Load()
	act.OpenEditComputer("dev")
	edited := vm1.Config.Hosts[0]
	edited.Name = "Renamed Disabled Dev"
	edited.SSHTarget = "dev@renamed-disabled"
	edited.Enabled = true // caller bug must not re-enable a disabled host
	act.ProbeSSHHost(edited)
	vmEdited := waitForVM(t, ctrl, "disabled SSH edit saved", func(vm views.ViewModel) bool {
		return len(vm.Config.Hosts) == 1 && vm.Config.Hosts[0].Name == "Renamed Disabled Dev"
	})
	if vmEdited.Config.Hosts[0].Enabled {
		t.Fatal("editing disabled SSH host re-enabled it")
	}
	if len(vmEdited.Hosts) != 1 {
		t.Fatalf("editing disabled SSH host re-exposed it in sidebar: %+v", vmEdited.Hosts)
	}
	if probeRunner.runs.Load() != runsBefore || probeRunner.starts.Load() != startsBefore {
		t.Fatalf("editing disabled SSH host invoked SSH: runs=%d->%d starts=%d->%d",
			runsBefore, probeRunner.runs.Load(), startsBefore, probeRunner.starts.Load())
	}

	// ReconnectHost on a disabled host must be a no-op (never connects or re-exposes it).
	act.ReconnectHost("dev")
	if snap, ok := ctrl.remoteMgr.Snapshot("dev"); !ok || snap.Status != app.HostOffline || !snap.IsDisabled() {
		t.Fatalf("ReconnectHost bypassed disabled host: ok=%v snap=%+v", ok, snap)
	}
	if vm2 := ctrl.Snapshot(); len(vm2.Hosts) != 1 {
		t.Fatalf("disabled host reappeared in main sidebar after ReconnectHost: %+v", vm2.Hosts)
	}

	// Re-enabling "dev" brings it back into the main sidebar immediately.
	act.ToggleRemoteHostEnabled("dev", true)
	vm3 := ctrl.Snapshot()
	if len(vm3.Hosts) != 2 || vm3.Hosts[1].Meta.ID != "dev" {
		t.Fatalf("re-enabled host did not reappear in main sidebar: %+v", vm3.Hosts)
	}

	// Mid-probe disable: if user disables "dev" while ProbeSSHHost is in flight, the late callback keeps Enabled=false.
	entered, release := make(chan struct{}, 1), make(chan struct{})
	probeRunner.mu.Lock()
	probeRunner.gateTarget, probeRunner.entered, probeRunner.release = "dev@mid-probe-host", entered, release
	probeRunner.mu.Unlock()
	act.OpenEditComputer("dev")
	midEdit := vm3.Config.Hosts[0]
	midEdit.Name = "Mid-Probe Disabled"
	midEdit.SSHTarget = "dev@mid-probe-host"
	act.ProbeSSHHost(midEdit)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("ProbeSSHHost did not enter runner")
	}
	act.ToggleRemoteHostEnabled("dev", false)
	close(release)
	vmMid := waitForVM(t, ctrl, "mid-probe disable edit completes", func(vm views.ViewModel) bool {
		return len(vm.Config.Hosts) == 1 && vm.Config.Hosts[0].Name == "Mid-Probe Disabled"
	})
	if vmMid.Config.Hosts[0].Enabled || len(vmMid.Hosts) != 1 {
		t.Fatalf("late ProbeSSHHost callback re-enabled disabled host: enabled=%v hosts=%+v", vmMid.Config.Hosts[0].Enabled, vmMid.Hosts)
	}

	// Mid-probe removal: if user removes "dev" while ProbeSSHHost is in flight, the late callback must not recreate it.
	act.ToggleRemoteHostEnabled("dev", true)
	entered2, release2 := make(chan struct{}, 1), make(chan struct{})
	probeRunner.mu.Lock()
	probeRunner.gateTarget, probeRunner.entered, probeRunner.release = "dev@remove-probe-host", entered2, release2
	probeRunner.mu.Unlock()
	act.OpenEditComputer("dev")
	removeEdit := ctrl.Snapshot().Config.Hosts[0]
	removeEdit.Name = "Should Not Resurrect"
	removeEdit.SSHTarget = "dev@remove-probe-host"
	act.ProbeSSHHost(removeEdit)
	select {
	case <-entered2:
	case <-time.After(3 * time.Second):
		t.Fatal("second ProbeSSHHost did not enter runner")
	}
	act.RemoveRemoteHost("dev")
	close(release2)
	vmRemoved := waitForVM(t, ctrl, "mid-probe remove error surfaced", func(vm views.ViewModel) bool {
		return vm.AddComputer != nil && !vm.AddComputer.Busy && vm.AddComputer.Error != ""
	})
	if len(vmRemoved.Config.Hosts) != 0 {
		t.Fatalf("stale ProbeSSHHost recreated removed host: %+v", vmRemoved.Config.Hosts)
	}
}

func TestLateSSHProbeDoesNotOverwriteReplacedHost(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfg := config.Default()
	cfg.Roots = []string{ws}
	cfg.Hosts = []config.HostConfig{{
		ID:        "dev",
		Name:      "dev",
		Kind:      config.HostKindSSH,
		Enabled:   true,
		SSHTarget: "dev@initial",
		Roots:     []string{"/srv/work"},
	}}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	entered, release, finished := make(chan struct{}, 1), make(chan struct{}), make(chan struct{}, 1)
	unblock := sync.OnceFunc(func() { close(release) })
	probeRunner := &gatedProbeSSHRunner{
		gateTarget:   "dev@obsolete",
		entered:      entered,
		release:      release,
		finished:     finished,
		ignoreCancel: true,
	}
	bus := eventbus.New()
	svcs := app.NewServices(cfg, bus)
	ctrl := newControllerWithServices(cfg, bus, svcs, cfgPath, nil, nil, func(opts *remoteruntime.Options) {
		opts.AuthStoreDir = filepath.Join(t.TempDir(), "auth-replace")
		opts.PeerStatusPollInterval = time.Hour
		opts.BootstrapperFactory = func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: probeRunner, ClientVersion: "0.7.0"}
		}
	})
	closeCtrl := sync.OnceFunc(ctrl.Close)
	t.Cleanup(closeCtrl)
	// Defer unblock after registering closeCtrl so a failed assertion always unblocks
	// the gated runner before ctrl.Close() waits on ctrl.jobs.
	defer unblock()

	act := ctrl.Actions()
	act.OpenEditComputer("dev")
	obsolete := ctrl.Snapshot().Config.Hosts[0]
	obsolete.SSHTarget = "dev@obsolete"
	act.ProbeSSHHost(obsolete)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("obsolete ProbeSSHHost did not enter runner")
	}

	// Cancel edit modal, remove "dev", and add a replacement host reusing the same ID "dev".
	act.CloseAddComputer()
	act.RemoveRemoteHost("dev")
	act.OpenAddComputer(views.AddComputerSSH)
	act.ProbeSSHHost(config.HostConfig{
		Name:      "dev",
		Kind:      config.HostKindSSH,
		Enabled:   true,
		SSHTarget: "dev@replacement",
		Roots:     []string{"/srv/new"},
	})
	waitForVM(t, ctrl, "replacement dev saved", func(vm views.ViewModel) bool {
		return len(vm.Config.Hosts) == 1 && vm.Config.Hosts[0].ID == "dev" && vm.Config.Hosts[0].SSHTarget == "dev@replacement"
	})

	// Release the late obsolete probe, wait for its runner to finish, and drain all controller jobs
	// via closeCtrl so both in-memory state and persisted config are deterministically settled.
	unblock()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("obsolete ProbeSSHHost did not finish runner after unblock")
	}
	closeCtrl()

	vmAfter := ctrl.Snapshot()
	if len(vmAfter.Config.Hosts) != 1 || vmAfter.Config.Hosts[0].SSHTarget != "dev@replacement" || !slices.Equal(vmAfter.Config.Hosts[0].Roots, []string{"/srv/new"}) {
		t.Fatalf("late probe overwrote replacement host: %+v", vmAfter.Config.Hosts)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if len(loaded.Hosts) != 1 || loaded.Hosts[0].SSHTarget != "dev@replacement" || !slices.Equal(loaded.Hosts[0].Roots, []string{"/srv/new"}) {
		t.Fatalf("late probe overwrote persisted replacement host: %+v", loaded.Hosts)
	}
}

func TestStaleSelectHostRepoRejectedAfterDisable(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	localRepo := initTempGitRepo(t, ws, "local-app", "README.md", "local\n")
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfg := config.Default()
	cfg.Roots = []string{ws}
	cfg.Hosts = []config.HostConfig{{
		ID:        "dev",
		Name:      "Linux Dev",
		Kind:      config.HostKindSSH,
		Enabled:   true,
		SSHTarget: "dev@linux-dev",
		Roots:     []string{"/srv/work"},
	}}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	bus := eventbus.New()
	svcs := app.NewServices(cfg, bus)
	ctrl := newControllerWithServices(cfg, bus, svcs, cfgPath, nil, nil, func(opts *remoteruntime.Options) {
		opts.AuthStoreDir = filepath.Join(t.TempDir(), "auth-stale-select")
		opts.PeerStatusPollInterval = time.Hour
		opts.BootstrapperFactory = func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: offlineSSHRunner{}, ClientVersion: "0.7.0"}
		}
	})
	t.Cleanup(ctrl.Close)

	remoteRepo := model.RepoSummary{Name: "api", Path: "/srv/work/api", Branch: "main"}
	ctrl.update(func() bool {
		ctrl.repos = []model.RepoSummary{{Name: "local-app", Path: localRepo, Branch: "main"}}
		ctrl.hostSnapshots = []remoteruntime.HostSnapshot{
			{IsLocal: true, Meta: app.HostMeta{ID: app.LocalHostID, Kind: app.HostKindLocal}, Status: app.HostOnline, Repos: ctrl.repos},
			{Meta: app.HostMeta{ID: "dev", Name: "Linux Dev", Kind: app.HostKindSSH}, Config: cfg.Hosts[0], Status: app.HostOnline, Repos: []model.RepoSummary{remoteRepo}},
		}
		ctrl.vm.Hosts = ctrl.buildHostSectionsLocked()
		return true
	})

	act := ctrl.Actions()
	act.SelectHostRepo("dev", remoteRepo.Path)
	if vm := ctrl.Snapshot(); vm.SelectedHostID != "dev" || vm.SelectedRepoPath != remoteRepo.Path {
		t.Fatalf("expected enabled dev repo selection, got host=%q repo=%q", vm.SelectedHostID, vm.SelectedRepoPath)
	}

	// Disable dev: even while stale raw hostSnapshots still holds dev's repos, SelectHostRepo("dev", ...) must be rejected
	// and must not fall back to another host when an explicit hostID was passed.
	act.ToggleRemoteHostEnabled("dev", false)
	act.SelectHostRepo("dev", remoteRepo.Path)
	act.SelectHostRepo("dev", localRepo)
	vm := ctrl.Snapshot()
	if vm.SelectedHostID != app.LocalHostID || vm.SelectedRepoPath != "" {
		t.Fatalf("stale SelectHostRepo bypassed disabled host: host=%q repo=%q", vm.SelectedHostID, vm.SelectedRepoPath)
	}
}
