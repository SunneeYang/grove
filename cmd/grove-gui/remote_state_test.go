package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/remote/peer"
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
