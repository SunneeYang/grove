package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	goRuntime "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/history"
	"grove/internal/core/model"
	"grove/internal/remote/client"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	"grove/internal/remote/runtime"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

func TestSingleHopSSHRelayEndToEnd(t *testing.T) {
	if goRuntime.GOOS == "windows" {
		t.Skip("Linux SSH relay integration uses POSIX local temp git repos")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// 1. Simulated Linux SSH host with a real temp Git repository.
	linuxRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linuxRepo := filepath.Join(linuxRoot, "srv", "linux-app")
	initGitRepo(t, linuxRepo)
	writeTestFile(t, linuxRepo, "README.md", "hello from linux\n")

	linuxCfg := config.Default()
	linuxCfg.Roots = []string{linuxRoot}
	linuxBus := eventbus.New()
	linuxSvcs := app.NewServices(linuxCfg, linuxBus)
	defer linuxSvcs.Close()

	// Wrap Branch.Pull so we can trigger a real server AskPass prompt from Linux during Mobile's Pull.
	var triggerLinuxAskPass atomic.Bool
	var linuxHandler *server.Handler
	var askPassGotValue atomic.Value
	origBranch := linuxSvcs.Branch
	linuxSvcs.Branch = &askPassHookBranchService{
		BranchService: origBranch,
		onPull: func(callCtx context.Context) error {
			if !triggerLinuxAskPass.Load() || linuxHandler == nil {
				return nil
			}
			resp, err := linuxHandler.AskPassHandler()(callCtx, gitexec.AskPassRequest{
				Prompt:   "Password for 'https://git.internal':",
				Kind:     gitexec.AskPassHTTPSSecret,
				IsSecret: true,
			})
			if err != nil {
				return err
			}
			askPassGotValue.Store(resp.Value)
			return nil
		},
	}

	linuxHandler, err = server.NewHandler(server.Config{
		AppConfig:   linuxCfg,
		Services:    linuxSvcs,
		Bus:         linuxBus,
		LockedRoots: false,
		ServerName:  "linux-dev",
		Version:     "0.7.0",
	})
	if err != nil {
		t.Fatalf("NewHandler(linux): %v", err)
	}
	defer linuxHandler.Close()

	sshRunner := &fakeSSHRunner{
		remoteVersion:  "0.7.0",
		remoteProtocol: rpc.ProtocolVersion,
		handler:        linuxHandler,
	}
	defer sshRunner.wait()

	// 2. Mac host (middleman): owns a local repo, connects to Linux via SSH, also has BOTH an
	// ENABLED Peer host and a DISABLED SSH host configured (neither may ever be relayed).
	macRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	macRepo := filepath.Join(macRoot, "mac-work", "mac-app")
	initGitRepo(t, macRepo)

	macCfg := config.Default()
	macCfg.Roots = []string{macRoot}
	macCfg.Hosts = []config.HostConfig{
		{
			ID:             "dev",
			Name:           "Linux Dev",
			Kind:           config.HostKindSSH,
			Enabled:        true,
			SSHTarget:      "dev@linux-dev",
			AllowAutoStart: true,
		},
		{
			ID:             "ssh-disabled",
			Name:           "Disabled SSH",
			Kind:           config.HostKindSSH,
			Enabled:        false,
			SSHTarget:      "dev@disabled-box",
			AllowAutoStart: true,
		},
		{
			ID:              "other-peer",
			Name:            "Other Enabled Peer",
			Kind:            config.HostKindPeer,
			Enabled:         true,
			Address:         "127.0.0.1:29499",
			CertFingerprint: "sha256:" + strings.Repeat("aa", 32),
		},
	}
	macBus := eventbus.New()
	macSvcs := app.NewServices(macCfg, macBus)
	defer macSvcs.Close()

	var macAskPassCalls atomic.Int32
	macMgr := runtime.NewManager(runtime.Options{
		Config:                 macCfg,
		LocalServices:          macSvcs,
		LocalBus:               macBus,
		ClientVersion:          "0.7.0",
		AuthStoreDir:           filepath.Join(t.TempDir(), "auth-mac"),
		PeerStatusPollInterval: 50 * time.Millisecond,
		Callbacks: runtime.Callbacks{
			AskPass: func(_ context.Context, _, _, _ string, _ gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
				macAskPassCalls.Add(1)
				return gitexec.AskPassResponse{Value: "wrong-mac-secret"}, nil
			},
		},
		BootstrapperFactory: func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: sshRunner, ClientVersion: "0.7.0"}
		},
	})
	defer macMgr.Close()
	macMgr.Start(ctx)

	// Wait until Mac's SSH connection to Linux Dev is online.
	waitUntil(t, 5*time.Second, "Mac connected to Linux Dev", func() bool {
		snap, ok := macMgr.Snapshot("dev")
		return ok && snap.Status == app.HostOnline && len(snap.Repos) == 1
	})

	// Start Mac's PeerHost (relay_ssh_hosts defaults to false).
	st, err := macMgr.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"})
	if err != nil || !st.Running {
		t.Fatalf("Mac SetPeerServerEnabled: status=%+v err=%v", st, err)
	}
	pw, err := macMgr.GeneratePairingInvite("", time.Minute)
	if err != nil {
		t.Fatalf("Mac GeneratePairingInvite: %v", err)
	}

	// 3. Mobile client (RemoteOnly) pairs with Mac.
	var (
		watcherMu      sync.Mutex
		watcherHits    []string
		mobileAskCalls atomic.Int32
	)
	mobileMgr := runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		RemoteOnly:    true,
		ClientVersion: "0.7.0",
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-mobile"),
		Callbacks: runtime.Callbacks{
			OnRepoChanged: func(hostID, repoPath string) {
				watcherMu.Lock()
				watcherHits = append(watcherHits, hostID+"|"+repoPath)
				watcherMu.Unlock()
			},
			AskPass: func(_ context.Context, hostID, hostName, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
				mobileAskCalls.Add(1)
				if hostAction != "Pull" || !strings.Contains(req.Prompt, "git.internal") {
					return gitexec.AskPassResponse{Cancelled: true}, nil
				}
				return gitexec.AskPassResponse{Value: "mobile-relay-token"}, nil
			},
		},
	})
	defer mobileMgr.Close()
	mobileMgr.Start(ctx)

	pairedMac, err := mobileMgr.PairPeer(ctx, pw.InviteURI, "Work Mac", nil)
	if err != nil {
		t.Fatalf("Mobile PairPeer: %v", err)
	}
	mobileCfg := config.Default()
	mobileCfg.Hosts = []config.HostConfig{pairedMac}
	mobileMgr.SyncConfig(mobileCfg)

	// Wait for Mobile to connect to Mac.
	waitUntil(t, 5*time.Second, "Mobile connected to Mac", func() bool {
		snap, ok := mobileMgr.Snapshot(pairedMac.ID)
		return ok && snap.Status == app.HostOnline && len(snap.Repos) == 1
	})

	// 3a. Relay is OFF by default: Mobile MUST see only Mac (0 relayed hosts).
	if snaps := mobileMgr.Snapshots(); len(snaps) != 1 {
		t.Fatalf("with relay disabled, expected 1 host on Mobile, got %d: %+v", len(snaps), snaps)
	}

	// Also pair a Desktop (non-RemoteOnly) peer client to verify Desktop does NOT auto-discover relay hosts.
	pwDesk, err := macMgr.GeneratePairingInvite("", time.Minute)
	if err != nil {
		t.Fatalf("Mac GeneratePairingInvite(desktop): %v", err)
	}
	deskMgr := runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		ClientVersion: "0.7.0",
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-desk"),
	})
	defer deskMgr.Close()
	deskMgr.Start(ctx)
	pairedDeskMac, err := deskMgr.PairPeer(ctx, pwDesk.InviteURI, "Work Mac", nil)
	if err != nil {
		t.Fatalf("Desktop PairPeer: %v", err)
	}
	deskCfg := config.Default()
	deskCfg.Hosts = []config.HostConfig{pairedDeskMac}
	deskMgr.SyncConfig(deskCfg)
	waitUntil(t, 5*time.Second, "Desktop connected to Mac", func() bool {
		snap, ok := deskMgr.Snapshot(pairedDeskMac.ID)
		return ok && snap.Status == app.HostOnline
	})

	// 4. Enable single-hop SSH relay on Mac.
	macMgr.SetPeerRelayEnabled(true)

	// Verify ListRelayHosts and ResolveRelayHost only expose enabled direct SSH host "dev",
	// never enabled Peer ("other-peer"), disabled SSH ("ssh-disabled"), or nested "relay:..." IDs.
	if list := macMgr.ListRelayHosts(); len(list) != 1 || list[0].ID != "dev" || !list[0].Online {
		t.Fatalf("ListRelayHosts = %+v, want only online 'dev'", list)
	}
	for _, forbidden := range []string{"other-peer", "ssh-disabled", "relay:mac:dev", "local"} {
		if _, err := macMgr.ResolveRelayHost(forbidden); !errors.Is(err, rpc.ErrPermissionDenied) {
			t.Fatalf("ResolveRelayHost(%q) = %v, want ErrPermissionDenied", forbidden, err)
		}
	}

	relayID := runtime.RelayHostID(pairedMac.ID, "dev")
	waitUntil(t, 5*time.Second, "Mobile discovers and connects to relayed Linux Dev", func() bool {
		snap, ok := mobileMgr.Snapshot(relayID)
		return ok && snap.Status == app.HostOnline && len(snap.Repos) == 1 && snap.Repos[0].Path == linuxRepo
	})

	// Verify metadata and ordering (Mac first, then relayed dev).
	snaps := mobileMgr.Snapshots()
	if len(snaps) != 2 || snaps[0].Meta.ID != pairedMac.ID || snaps[1].Meta.ID != relayID {
		t.Fatalf("Mobile snapshots order = %+v, want [%s, %s]", snaps, pairedMac.ID, relayID)
	}
	if snaps[1].Meta.Kind != app.HostKindSSH || snaps[1].Meta.RelayParentID != pairedMac.ID || snaps[1].Meta.RelayParentName != "Work Mac" {
		t.Fatalf("relayed host meta = %+v", snaps[1].Meta)
	}

	// Desktop peer client must NOT auto-add relayed hosts.
	time.Sleep(150 * time.Millisecond)
	if dsnaps := deskMgr.Snapshots(); len(dsnaps) != 2 { // local + Work Mac only
		t.Fatalf("Desktop should not auto-discover relayed hosts, got %d snapshots", len(dsnaps))
	}

	// 5. Operate on Linux repo through Mobile -> Mac -> Linux relay (read + write + path traversal block).
	relaySvcs := mobileMgr.ServicesForHost(relayID)
	if relaySvcs == nil {
		t.Fatal("nil ServicesForHost for online relayed host")
	}
	if err := relaySvcs.Diff.StageFiles(ctx, linuxRepo, []string{"README.md"}); err != nil {
		t.Fatalf("relayed StageFiles: %v", err)
	}
	if _, err := relaySvcs.Diff.Commit(ctx, linuxRepo, diff.CommitOptions{Message: "Committed via Mac relay"}); err != nil {
		t.Fatalf("relayed Commit: %v", err)
	}
	commits, err := relaySvcs.History.ListCommits(ctx, linuxRepo, history.CommitQuery{Limit: 10})
	if err != nil || len(commits) < 2 || commits[0].Subject != "Committed via Mac relay" {
		t.Fatalf("relayed ListCommits = %+v err=%v", commits, err)
	}

	// Path traversal / outside-root attempt MUST be rejected with ErrPermissionDenied.
	if _, err := relaySvcs.Workspace.RefreshRepo(ctx, "/etc/passwd"); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("outside-root RefreshRepo = %v, want ErrPermissionDenied", err)
	}
	if _, err := relaySvcs.Workspace.RefreshRepo(ctx, linuxRoot+"/../etc/passwd"); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("traversal RefreshRepo = %v, want ErrPermissionDenied", err)
	}

	// 6. Watcher event forwarded from Linux -> Mac -> Mobile.
	linuxHandler.NotifyWatcherChange(linuxRepo)
	waitUntil(t, 3*time.Second, "watcher event forwarded to Mobile", func() bool {
		watcherMu.Lock()
		defer watcherMu.Unlock()
		for _, h := range watcherHits {
			if h == relayID+"|"+linuxRepo {
				return true
			}
		}
		return false
	})

	// 7. AskPass prompt routes Linux -> Mac -> Mobile (and NEVER to Mac's local AskPass).
	triggerLinuxAskPass.Store(true)
	if _, err := relaySvcs.Branch.Pull(ctx, linuxRepo, model.PullMerge); err != nil {
		t.Fatalf("relayed Pull with AskPass: %v", err)
	}
	triggerLinuxAskPass.Store(false)
	if got, _ := askPassGotValue.Load().(string); got != "mobile-relay-token" {
		t.Fatalf("Linux AskPass got %q, want %q", got, "mobile-relay-token")
	}
	if mobileAskCalls.Load() != 1 || macAskPassCalls.Load() != 0 {
		t.Fatalf("AskPass calls mobile=%d mac=%d, want 1 and 0", mobileAskCalls.Load(), macAskPassCalls.Load())
	}

	// 8. Active SSH ReconnectHost (WITHOUT prior Disconnect) must revoke Mobile's stale relay session
	// and cleanly rebind Mobile to the new SSH session (no fake-online / rpc connection closed).
	oldRelaySvcs := mobileMgr.ServicesForHost(relayID)
	macMgr.ReconnectHost("dev")
	waitUntil(t, 5*time.Second, "old Mobile relay session revoked on active SSH ReconnectHost", func() bool {
		_, err := oldRelaySvcs.Workspace.RefreshRepo(ctx, linuxRepo)
		return err != nil
	})
	waitUntil(t, 5*time.Second, "Mobile rebinds cleanly after active SSH ReconnectHost", func() bool {
		snap, ok := mobileMgr.Snapshot(relayID)
		if !ok || snap.Status != app.HostOnline {
			return false
		}
		svcs := mobileMgr.ServicesForHost(relayID)
		if svcs == nil || svcs == oldRelaySvcs {
			return false
		}
		_, err := svcs.Workspace.RefreshRepo(ctx, linuxRepo)
		return err == nil
	})

	// 8b. Disconnect + Reconnect SSH host on Mac marks relayed host offline on Mobile and restores it.
	macMgr.DisconnectHost("dev")
	waitUntil(t, 5*time.Second, "relayed host offline on Mobile after Mac SSH disconnect", func() bool {
		snap, ok := mobileMgr.Snapshot(relayID)
		return ok && snap.Status == app.HostOffline
	})
	macMgr.ReconnectHost("dev")
	waitUntil(t, 5*time.Second, "relayed host back online on Mobile after Mac SSH reconnect", func() bool {
		snap, ok := mobileMgr.Snapshot(relayID)
		return ok && snap.Status == app.HostOnline
	})

	// 8c. Mobile Pause() -> ResumeNow() cleanly tears down and restores relayed host.
	mobileMgr.Pause()
	waitUntil(t, 5*time.Second, "relayed host offline on Mobile Pause", func() bool {
		snap, ok := mobileMgr.Snapshot(relayID)
		return ok && snap.Status == app.HostOffline
	})
	mobileMgr.ResumeNow()
	waitUntil(t, 5*time.Second, "relayed host restored on Mobile ResumeNow", func() bool {
		snap, ok := mobileMgr.Snapshot(relayID)
		if !ok || snap.Status != app.HostOnline {
			return false
		}
		svcs := mobileMgr.ServicesForHost(relayID)
		if svcs == nil {
			return false
		}
		_, err := svcs.Workspace.RefreshRepo(ctx, linuxRepo)
		return err == nil
	})

	// 9. Toggling relay OFF on Mac closes existing relay RPC sessions (existing proxy fails) and removes host.
	liveRelaySvcs := mobileMgr.ServicesForHost(relayID)
	macMgr.SetPeerRelayEnabled(false)
	waitUntil(t, 5*time.Second, "relayed host removed from Mobile when relay disabled", func() bool {
		_, ok := mobileMgr.Snapshot(relayID)
		return !ok && len(mobileMgr.Snapshots()) == 1
	})
	if _, err := liveRelaySvcs.Workspace.ScanAll(ctx); err == nil {
		t.Fatal("existing relay Services proxy still succeeded after SetPeerRelayEnabled(false)")
	}
}

func TestRelayConcurrentMacAndMobileAskPassIsolation(t *testing.T) {
	if goRuntime.GOOS == "windows" {
		t.Skip("Linux SSH relay integration uses POSIX local temp git repos")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	linuxRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linuxRepo := filepath.Join(linuxRoot, "srv", "shared-app")
	initGitRepo(t, linuxRepo)

	linuxCfg := config.Default()
	linuxCfg.Roots = []string{linuxRoot}
	linuxBus := eventbus.New()
	linuxSvcs := app.NewServices(linuxCfg, linuxBus)
	defer linuxSvcs.Close()

	// Barrier ensures Mac's Pull (PullRebase) and Mobile's relayed Pull (PullFFOnly)
	// are simultaneously in-flight on the same SSH conn, verifying exact per-caller routing.
	var (
		linuxHandler *server.Handler
		arrived      atomic.Int32
		bothArrived  = make(chan struct{})
		gotMu        sync.Mutex
		gotByStrat   = make(map[model.PullStrategy]gitexec.AskPassResponse)
		cancelMobile atomic.Bool
	)
	origBranch := linuxSvcs.Branch
	linuxSvcs.Branch = &askPassHookBranchService{
		BranchService: origBranch,
		onPullStrategy: func(callCtx context.Context, strategy model.PullStrategy) error {
			if arrived.Add(1) == 2 {
				close(bothArrived)
			}
			select {
			case <-bothArrived:
			case <-callCtx.Done():
				return callCtx.Err()
			}
			resp, err := linuxHandler.AskPassHandler()(callCtx, gitexec.AskPassRequest{
				Prompt:   "Password for 'https://concurrent.internal':",
				Kind:     gitexec.AskPassHTTPSSecret,
				IsSecret: true,
			})
			if err != nil {
				return err
			}
			gotMu.Lock()
			gotByStrat[strategy] = resp
			gotMu.Unlock()
			return nil
		},
	}

	linuxHandler, err = server.NewHandler(server.Config{
		AppConfig:   linuxCfg,
		Services:    linuxSvcs,
		Bus:         linuxBus,
		LockedRoots: false,
		ServerName:  "linux-dev",
		Version:     "0.7.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer linuxHandler.Close()

	sshRunner := &fakeSSHRunner{remoteVersion: "0.7.0", remoteProtocol: rpc.ProtocolVersion, handler: linuxHandler}
	defer sshRunner.wait()

	macCfg := config.Default()
	macCfg.Roots = []string{t.TempDir()}
	macCfg.RemoteServer.RelaySSHHosts = true
	macCfg.Hosts = []config.HostConfig{{
		ID: "dev", Name: "Linux Dev", Kind: config.HostKindSSH, Enabled: true, SSHTarget: "dev@linux-dev", AllowAutoStart: true,
	}}
	macBus := eventbus.New()
	macSvcs := app.NewServices(macCfg, macBus)
	defer macSvcs.Close()

	macMgr := runtime.NewManager(runtime.Options{
		Config:                 macCfg,
		LocalServices:          macSvcs,
		LocalBus:               macBus,
		ClientVersion:          "0.7.0",
		AuthStoreDir:           filepath.Join(t.TempDir(), "auth-mac-ap"),
		PeerStatusPollInterval: time.Hour,
		Callbacks: runtime.Callbacks{
			AskPass: func(_ context.Context, _, _, _ string, _ gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
				return gitexec.AskPassResponse{Value: "mac-local-secret"}, nil
			},
		},
		BootstrapperFactory: func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: sshRunner, ClientVersion: "0.7.0"}
		},
	})
	defer macMgr.Close()
	macMgr.Start(ctx)
	waitUntil(t, 5*time.Second, "Mac SSH online", func() bool {
		s, ok := macMgr.Snapshot("dev")
		return ok && s.Status == app.HostOnline
	})
	if _, err := macMgr.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	pw, err := macMgr.GeneratePairingInvite("", time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	mobileMgr := runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		RemoteOnly:    true,
		ClientVersion: "0.7.0",
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-mobile-ap"),
		Callbacks: runtime.Callbacks{
			AskPass: func(_ context.Context, _, _, _ string, _ gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
				if cancelMobile.Load() {
					return gitexec.AskPassResponse{Cancelled: true}, nil
				}
				return gitexec.AskPassResponse{Value: "mobile-relay-secret"}, nil
			},
		},
	})
	defer mobileMgr.Close()
	mobileMgr.Start(ctx)
	pairedMac, err := mobileMgr.PairPeer(ctx, pw.InviteURI, "Work Mac", nil)
	if err != nil {
		t.Fatal(err)
	}
	mCfg := config.Default()
	mCfg.Hosts = []config.HostConfig{pairedMac}
	mobileMgr.SyncConfig(mCfg)

	relayID := runtime.RelayHostID(pairedMac.ID, "dev")
	waitUntil(t, 5*time.Second, "Mobile relay online", func() bool {
		s, ok := mobileMgr.Snapshot(relayID)
		return ok && s.Status == app.HostOnline
	})

	runPair := func(runCtx context.Context) {
		t.Helper()
		pairCtx, pairCancel := context.WithTimeout(runCtx, 5*time.Second)
		defer pairCancel()
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := macMgr.ServicesForHost("dev").Branch.Pull(pairCtx, linuxRepo, model.PullRebase); err != nil {
				pairCancel()
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := mobileMgr.ServicesForHost(relayID).Branch.Pull(pairCtx, linuxRepo, model.PullFFOnly); err != nil {
				pairCancel()
				errs <- err
			}
		}()
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent Pull failed: %v", err)
		}
	}

	// 1. Both respond: Mac (PullRebase) MUST get mac-local-secret and Mobile (PullFFOnly) MUST get mobile-relay-secret.
	runPair(ctx)
	gotMu.Lock()
	macResp := gotByStrat[model.PullRebase]
	mobResp := gotByStrat[model.PullFFOnly]
	gotMu.Unlock()
	if macResp.Value != "mac-local-secret" || macResp.Cancelled {
		t.Fatalf("Mac PullRebase AskPass = %+v, want mac-local-secret", macResp)
	}
	if mobResp.Value != "mobile-relay-secret" || mobResp.Cancelled {
		t.Fatalf("Mobile PullFFOnly AskPass = %+v, want mobile-relay-secret", mobResp)
	}

	// 2. Mobile cancels its AskPass prompt while Mac responds concurrently: only Mobile is cancelled!
	arrived.Store(0)
	bothArrived = make(chan struct{})
	gotMu.Lock()
	clear(gotByStrat)
	gotMu.Unlock()
	cancelMobile.Store(true)
	runPair(ctx)
	gotMu.Lock()
	macResp = gotByStrat[model.PullRebase]
	mobResp = gotByStrat[model.PullFFOnly]
	gotMu.Unlock()
	if macResp.Value != "mac-local-secret" || macResp.Cancelled {
		t.Fatalf("Mac AskPass affected by Mobile cancel: %+v", macResp)
	}
	if !mobResp.Cancelled || mobResp.Value != "" {
		t.Fatalf("Mobile cancelled AskPass = %+v, want Cancelled=true", mobResp)
	}
}

func TestRelayClientRejectsOldMacDirectHelloAndIgnoresStaleRelaySeq(t *testing.T) {
	// 1. Simulated old Mac ignores TargetHostID and returns empty TargetHostID + darwin roots.
	c1, c2 := net.Pipe()
	mux := rpc.NewMux()
	mux.Handle(rpc.MethodSessionHello, func(_ context.Context, _ *rpc.Request) (any, error) {
		return rpc.HelloResponse{
			ProtocolVersion: rpc.ProtocolVersion,
			ServerVersion:   "0.6.0",
			HostOS:          "darwin",
			PathSep:         "/",
			Hostname:        "Old Mac",
			Roots:           []string{"/Users/mac/work"},
		}, nil
	})
	srvConn := rpc.NewConn(c2, rpc.WithMux(mux))
	defer srvConn.Close()

	cliConn := rpc.NewConn(c1)
	defer cliConn.Close()
	_, _, err := client.NewServices(cliConn, client.ClientOptions{
		HostID:       "relay:mac:dev",
		HostKind:     app.HostKindSSH,
		TargetHostID: "dev",
	})
	if !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("old Mac response without TargetHostID echo = %v, want ErrPermissionDenied", err)
	}

	// 2. Out-of-order TopicRelayHosts with older server Seq is dropped by client.Session.
	d1, d2 := net.Pipe()
	mux2 := rpc.NewMux()
	mux2.Handle(rpc.MethodSessionHello, func(_ context.Context, _ *rpc.Request) (any, error) {
		return rpc.HelloResponse{
			ProtocolVersion: rpc.ProtocolVersion,
			ServerVersion:   "0.7.0",
			HostOS:          "darwin",
			PathSep:         "/",
			Hostname:        "New Mac",
			Capabilities:    []string{rpc.CapabilityRelay},
			RelayHosts:      []rpc.RelayHostInfo{{ID: "dev", Name: "Dev v5", Online: true}},
			RelayHostsSeq:   5,
		}, nil
	})
	srv2 := rpc.NewConn(d2, rpc.WithMux(mux2))
	defer srv2.Close()
	cli2 := rpc.NewConn(d1)
	defer cli2.Close()

	sess, _, err := client.NewServices(cli2, client.ClientOptions{
		HostID:               "mac",
		HostKind:             app.HostKindPeer,
		EnableRelayDiscovery: true,
	})
	if err != nil {
		t.Fatalf("NewServices(mac): %v", err)
	}
	defer sess.Close()

	updates := make(chan []rpc.RelayHostInfo, 4)
	seq0, initial := sess.SetRelayHostsHandler(func(_ uint64, hosts []rpc.RelayHostInfo) {
		updates <- hosts
	})
	if seq0 == 0 || len(initial) != 1 || initial[0].Name != "Dev v5" {
		t.Fatalf("initial relay hosts = (seq=%d, %+v), want (seq>0, [Dev v5])", seq0, initial)
	}

	// Stale seq=3 MUST be dropped; newer seq=6 MUST be delivered.
	if err := srv2.Notify(rpc.TopicRelayHosts, rpc.RelayHostsEvent{
		Seq:   3,
		Hosts: []rpc.RelayHostInfo{{ID: "dev", Name: "Stale v3", Online: false}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv2.Notify(rpc.TopicRelayHosts, rpc.RelayHostsEvent{
		Seq:   6,
		Hosts: []rpc.RelayHostInfo{{ID: "dev", Name: "Fresh v6", Online: false}},
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-updates:
		if len(got) != 1 || got[0].Name != "Fresh v6" {
			t.Fatalf("expected Fresh v6 (stale v3 dropped), got %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Fresh v6 relay hosts update")
	}

	// 3. Early stale TopicRelayHosts (seq=3) arriving BEFORE newer Hello (seq=5) MUST NOT override Hello.
	for _, tc := range []struct {
		name      string
		eventSeq  uint64
		eventList []rpc.RelayHostInfo
		helloSeq  uint64
		helloList []rpc.RelayHostInfo
		wantCount int
		wantName  string
	}{
		{
			name:      "newer-hello-beats-early-stale-event",
			eventSeq:  3,
			eventList: []rpc.RelayHostInfo{{ID: "dev", Name: "Stale Dev", Online: true}},
			helloSeq:  5,
			helloList: nil,
			wantCount: 0,
		},
		{
			name:      "newer-early-event-beats-older-hello",
			eventSeq:  5,
			eventList: []rpc.RelayHostInfo{{ID: "dev", Name: "Fresh Early", Online: true}},
			helloSeq:  3,
			helloList: nil,
			wantCount: 1,
			wantName:  "Fresh Early",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p1, p2 := net.Pipe()
			eventProcessed := make(chan struct{}, 1)
			var srvRef *rpc.Conn
			m := rpc.NewMux()
			m.Handle(rpc.MethodSessionHello, func(_ context.Context, _ *rpc.Request) (any, error) {
				// Push TopicRelayHosts and deterministically wait until client processed it BEFORE returning Hello!
				_ = srvRef.Notify(rpc.TopicRelayHosts, rpc.RelayHostsEvent{Seq: tc.eventSeq, Hosts: tc.eventList})
				select {
				case <-eventProcessed:
				case <-time.After(2 * time.Second):
					return nil, errors.New("early TopicRelayHosts event was not processed before Hello")
				}
				return rpc.HelloResponse{
					ProtocolVersion: rpc.ProtocolVersion,
					ServerVersion:   "0.7.0",
					HostOS:          "darwin",
					PathSep:         "/",
					Hostname:        "New Mac",
					Capabilities:    []string{rpc.CapabilityRelay},
					RelayHosts:      tc.helloList,
					RelayHostsSeq:   tc.helloSeq,
				}, nil
			})
			srvRef = rpc.NewConn(p2, rpc.WithMux(m))
			defer srvRef.Close()
			cli := rpc.NewConn(p1)
			defer cli.Close()

			s, _, err := client.NewServices(cli, client.ClientOptions{
				HostID:               "mac",
				HostKind:             app.HostKindPeer,
				EnableRelayDiscovery: true,
				OnRelayHostsChanged: func([]rpc.RelayHostInfo) {
					select {
					case eventProcessed <- struct{}{}:
					default:
					}
				},
			})
			if err != nil {
				t.Fatalf("NewServices: %v", err)
			}
			defer s.Close()
			_, got := s.SetRelayHostsHandler(func(uint64, []rpc.RelayHostInfo) {})
			if len(got) != tc.wantCount || (tc.wantCount == 1 && got[0].Name != tc.wantName) {
				t.Fatalf("got initial relay hosts = %+v, want count=%d name=%q", got, tc.wantCount, tc.wantName)
			}
		})
	}
}

func TestRelaySyncConfigKindSwitchAndPeerStatusCallbackReentry(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// 1. OnPeerServerChanged synchronously calling PeerServerStatus / RevokePairedClient must NOT deadlock peerOpMu.
	cfg := config.Default()
	cfg.Roots = []string{t.TempDir()}
	cfg.RemoteServer.RelaySSHHosts = true
	cfg.Hosts = []config.HostConfig{{
		ID: "dev", Name: "Linux Dev", Kind: config.HostKindSSH, Enabled: true, SSHTarget: "dev@linux-dev", AllowAutoStart: true,
	}}
	bus := eventbus.New()
	svcs := app.NewServices(cfg, bus)
	defer svcs.Close()

	// Inject a fake SSH runner so Start() NEVER invokes the developer machine's real /usr/bin/ssh.
	dummyHandler, err := server.NewHandler(server.Config{
		AppConfig:   cfg,
		Services:    svcs,
		Bus:         bus,
		LockedRoots: false,
		ServerName:  "dummy-linux",
		Version:     "0.7.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dummyHandler.Close()
	dummyRunner := &fakeSSHRunner{remoteVersion: "0.7.0", remoteProtocol: rpc.ProtocolVersion, handler: dummyHandler}
	defer dummyRunner.wait()

	var (
		mgr     *runtime.Manager
		reenter atomic.Bool
		doneCB  = make(chan struct{}, 4)
	)
	mgr = runtime.NewManager(runtime.Options{
		Config:                 cfg,
		LocalServices:          svcs,
		LocalBus:               bus,
		ClientVersion:          "0.7.0",
		AuthStoreDir:           filepath.Join(t.TempDir(), "auth-reentry"),
		PeerStatusPollInterval: time.Hour,
		Callbacks: runtime.Callbacks{
			OnPeerServerChanged: func(st server.PeerHostStatus) {
				if reenter.CompareAndSwap(false, true) && mgr != nil {
					_ = mgr.PeerServerStatus()
					_, _ = mgr.RevokePairedClient("sha256:" + strings.Repeat("00", 32))
					doneCB <- struct{}{}
				}
			},
		},
		BootstrapperFactory: func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: dummyRunner, ClientVersion: "0.7.0"}
		},
	})
	defer mgr.Close()
	mgr.Start(ctx)

	doneStart := make(chan error, 1)
	go func() {
		_, err := mgr.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"})
		doneStart <- err
	}()
	select {
	case err := <-doneStart:
		if err != nil {
			t.Fatalf("SetPeerServerEnabled: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock in OnPeerServerChanged re-entry")
	}
	select {
	case <-doneCB:
	case <-time.After(2 * time.Second):
		t.Fatal("OnPeerServerChanged callback did not run")
	}

	// 2. Switching an SSH host to Peer via SyncConfig removes it from ListRelayHosts().
	if list := mgr.ListRelayHosts(); len(list) != 1 || list[0].ID != "dev" {
		t.Fatalf("expected dev in ListRelayHosts before kind switch, got %+v", list)
	}
	next := cfg.Clone()
	next.Hosts[0] = config.HostConfig{
		ID:              "dev",
		Name:            "Now Peer",
		Kind:            config.HostKindPeer,
		Enabled:         true,
		Address:         "127.0.0.1:29498",
		CertFingerprint: "sha256:" + strings.Repeat("bb", 32),
	}
	mgr.SyncConfig(&next)
	if list := mgr.ListRelayHosts(); len(list) != 0 {
		t.Fatalf("SSH->Peer kind switch left host in ListRelayHosts: %+v", list)
	}

	// 3. Parent Peer downgrading (no CapabilityRelay) clears previously discovered relayed children on reconnect.
	store, err := peer.OpenStore(filepath.Join(t.TempDir(), "downgrade-store"))
	if err != nil {
		t.Fatal(err)
	}
	var advertiseRelay atomic.Bool
	advertiseRelay.Store(true)
	var relayTargetHelloCalls atomic.Int32
	var activeMux *rpc.Mux
	srv, err := peer.NewServer(peer.ServerConfig{
		Store:      store,
		ServerName: "Switchable Mac",
		OnConn: func(cctx context.Context, conn net.Conn, _ peer.TrustedClient) {
			c := rpc.NewConn(conn, rpc.WithMux(activeMux))
			defer c.Close()
			select {
			case <-cctx.Done():
			case <-c.Done():
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	activeMux = rpc.NewMux()
	activeMux.Handle(rpc.MethodSessionHello, func(_ context.Context, req *rpc.Request) (any, error) {
		var p rpc.HelloRequest
		_ = json.Unmarshal(req.Params, &p)
		if p.TargetHostID != "" {
			relayTargetHelloCalls.Add(1)
			return nil, rpc.ErrPermissionDenied
		}
		if advertiseRelay.Load() {
			return rpc.HelloResponse{
				ProtocolVersion: rpc.ProtocolVersion,
				ServerVersion:   "0.7.0",
				HostOS:          "darwin",
				PathSep:         "/",
				Hostname:        "Switchable Mac",
				Capabilities:    []string{rpc.CapabilityRelay},
				RelayHosts:      []rpc.RelayHostInfo{{ID: "dev", Name: "Linux Dev", Online: true}},
				RelayHostsSeq:   1,
			}, nil
		}
		return rpc.HelloResponse{
			ProtocolVersion: rpc.ProtocolVersion,
			ServerVersion:   "0.6.0",
			HostOS:          "darwin",
			PathSep:         "/",
			Hostname:        "Switchable Mac",
		}, nil
	})
	activeMux.Handle(rpc.MethodSessionPing, func(_ context.Context, _ *rpc.Request) (any, error) { return struct{}{}, nil })
	activeMux.Handle(server.MethodWorkspaceScanAll, func(_ context.Context, _ *rpc.Request) (any, error) { return []model.RepoSummary{}, nil })

	statuses, err := srv.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) == 0 || !statuses[0].Active {
		t.Fatalf("start downgrade peer.Server: %+v %v", statuses, err)
	}
	defer srv.Stop()
	pw, err := srv.PairingWindow().Open(statuses[0].Address, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	mob := runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		RemoteOnly:    true,
		ClientVersion: "0.7.0",
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-mob-dg"),
	})
	defer mob.Close()
	mob.Start(ctx)
	paired, err := mob.PairPeer(ctx, pw.InviteURI, "Switchable Mac", nil)
	if err != nil {
		t.Fatal(err)
	}
	mCfg := config.Default()
	mCfg.Hosts = []config.HostConfig{paired}
	mob.SyncConfig(mCfg)

	rid := runtime.RelayHostID(paired.ID, "dev")
	// Relay target Hello returns ErrPermissionDenied -> Mobile must stop retrying and settle to HostOffline,
	// and ResumeNow() without a new advertisement must NOT auto-redial the denied target!
	waitUntil(t, 5*time.Second, "Mobile discovers relay target and settles to HostOffline on ErrPermissionDenied", func() bool {
		s, ok := mob.Snapshot(rid)
		return ok && s.Status == app.HostOffline
	})
	callsBeforeResume := relayTargetHelloCalls.Load()
	mob.ResumeNow()
	time.Sleep(150 * time.Millisecond)
	if after := relayTargetHelloCalls.Load(); after != callsBeforeResume {
		t.Fatalf("ResumeNow redialed ErrPermissionDenied target without fresh advertisement: before=%d after=%d", callsBeforeResume, after)
	}

	// Now downgrade parent (remove CapabilityRelay) and reconnect -> stale relayed child MUST be purged!
	advertiseRelay.Store(false)
	mob.ReconnectHost(paired.ID)
	waitUntil(t, 5*time.Second, "stale relayed child purged after parent reconnects without CapabilityRelay", func() bool {
		parent, pok := mob.Snapshot(paired.ID)
		_, rok := mob.Snapshot(rid)
		return pok && parent.Status == app.HostOnline && !rok
	})
}

func TestRelayOnHostsChangedDisconnectParentDoesNotDeadlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	store, err := peer.OpenStore(filepath.Join(t.TempDir(), "disconnect-cb-store"))
	if err != nil {
		t.Fatal(err)
	}
	var (
		connMu     sync.Mutex
		parentConn *rpc.Conn
		connReady  = make(chan struct{}, 1)
	)
	mux := rpc.NewMux()
	mux.Handle(rpc.MethodSessionHello, func(_ context.Context, _ *rpc.Request) (any, error) {
		return rpc.HelloResponse{
			ProtocolVersion: rpc.ProtocolVersion,
			ServerVersion:   "0.7.0",
			HostOS:          "darwin",
			PathSep:         "/",
			Hostname:        "Mac",
			Capabilities:    []string{rpc.CapabilityRelay},
			RelayHostsSeq:   1,
		}, nil
	})
	mux.Handle(rpc.MethodSessionPing, func(_ context.Context, _ *rpc.Request) (any, error) { return struct{}{}, nil })
	mux.Handle(server.MethodWorkspaceScanAll, func(_ context.Context, _ *rpc.Request) (any, error) { return []model.RepoSummary{}, nil })

	srv, err := peer.NewServer(peer.ServerConfig{
		Store:      store,
		ServerName: "Mac",
		OnConn: func(cctx context.Context, conn net.Conn, _ peer.TrustedClient) {
			c := rpc.NewConn(conn, rpc.WithMux(mux))
			defer c.Close()
			connMu.Lock()
			parentConn = c
			connMu.Unlock()
			select {
			case connReady <- struct{}{}:
			default:
			}
			select {
			case <-cctx.Done():
			case <-c.Done():
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := srv.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) == 0 || !statuses[0].Active {
		t.Fatalf("start peer.Server: %+v %v", statuses, err)
	}
	defer srv.Stop()
	pw, err := srv.PairingWindow().Open(statuses[0].Address, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	var (
		mob          *runtime.Manager
		parentID     atomic.Value
		disconnected atomic.Bool
		cbDone       = make(chan struct{}, 1)
	)
	mob = runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		RemoteOnly:    true,
		ClientVersion: "0.7.0",
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-cb-disc"),
		Callbacks: runtime.Callbacks{
			OnHostsChanged: func(snaps []runtime.HostSnapshot) {
				pid, _ := parentID.Load().(string)
				if pid == "" || mob == nil {
					return
				}
				for _, s := range snaps {
					if s.Meta.RelayParentID == pid && disconnected.CompareAndSwap(false, true) {
						mob.DisconnectHost(pid)
						cbDone <- struct{}{}
						return
					}
				}
			},
		},
	})
	defer mob.Close()
	mob.Start(ctx)

	paired, err := mob.PairPeer(ctx, pw.InviteURI, "Mac", nil)
	if err != nil {
		t.Fatal(err)
	}
	parentID.Store(paired.ID)
	mCfg := config.Default()
	mCfg.Hosts = []config.HostConfig{paired}
	mob.SyncConfig(mCfg)

	waitUntil(t, 5*time.Second, "parent online", func() bool {
		s, ok := mob.Snapshot(paired.ID)
		return ok && s.Status == app.HostOnline
	})
	<-connReady

	// Push TopicRelayHosts event over parent RPC connection: OnHostsChanged will synchronously call DisconnectHost(parentID).
	// The peer may close the connection on receipt before Notify observes writeLoop's done signal, so ErrConnClosed is acceptable
	// as long as the callback actually runs below.
	connMu.Lock()
	pc := parentConn
	connMu.Unlock()
	notifyErr := pc.Notify(rpc.TopicRelayHosts, rpc.RelayHostsEvent{
		Seq:   2,
		Hosts: []rpc.RelayHostInfo{{ID: "dev", Name: "Linux Dev", Online: false}},
	})
	if notifyErr != nil && !errors.Is(notifyErr, rpc.ErrConnClosed) {
		t.Fatalf("Notify TopicRelayHosts: %v", notifyErr)
	}

	select {
	case <-cbDone:
	case <-time.After(3 * time.Second):
		if !disconnected.Load() && notifyErr != nil {
			t.Fatalf("Notify TopicRelayHosts: %v", notifyErr)
		}
		t.Fatal("deadlock: OnHostsChanged synchronously calling DisconnectHost(parentID) did not return")
	}
	waitUntil(t, 3*time.Second, "parent marked offline after callback disconnect", func() bool {
		s, ok := mob.Snapshot(paired.ID)
		return ok && s.Status == app.HostOffline
	})
}

func TestRelayOnHostsChangedSyncCloseDoesNotDeadlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	store, err := peer.OpenStore(filepath.Join(t.TempDir(), "close-cb-store"))
	if err != nil {
		t.Fatal(err)
	}
	var (
		connMu     sync.Mutex
		parentConn *rpc.Conn
		connReady  = make(chan struct{}, 1)
	)
	mux := rpc.NewMux()
	mux.Handle(rpc.MethodSessionHello, func(_ context.Context, _ *rpc.Request) (any, error) {
		return rpc.HelloResponse{
			ProtocolVersion: rpc.ProtocolVersion,
			ServerVersion:   "0.7.0",
			HostOS:          "darwin",
			PathSep:         "/",
			Hostname:        "Mac",
			Capabilities:    []string{rpc.CapabilityRelay},
			RelayHostsSeq:   1,
		}, nil
	})
	mux.Handle(rpc.MethodSessionPing, func(_ context.Context, _ *rpc.Request) (any, error) { return struct{}{}, nil })
	mux.Handle(server.MethodWorkspaceScanAll, func(_ context.Context, _ *rpc.Request) (any, error) { return []model.RepoSummary{}, nil })

	srv, err := peer.NewServer(peer.ServerConfig{
		Store:      store,
		ServerName: "Mac",
		OnConn: func(cctx context.Context, conn net.Conn, _ peer.TrustedClient) {
			c := rpc.NewConn(conn, rpc.WithMux(mux))
			defer c.Close()
			connMu.Lock()
			parentConn = c
			connMu.Unlock()
			select {
			case connReady <- struct{}{}:
			default:
			}
			select {
			case <-cctx.Done():
			case <-c.Done():
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := srv.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) == 0 || !statuses[0].Active {
		t.Fatalf("start peer.Server: %+v %v", statuses, err)
	}
	defer srv.Stop()
	pw, err := srv.PairingWindow().Open(statuses[0].Address, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	var (
		mob        *runtime.Manager
		parentID   atomic.Value
		closedOnce atomic.Bool
		closeDone  = make(chan struct{}, 1)
	)
	mob = runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		RemoteOnly:    true,
		ClientVersion: "0.7.0",
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-cb-close"),
		Callbacks: runtime.Callbacks{
			OnHostsChanged: func(snaps []runtime.HostSnapshot) {
				pid, _ := parentID.Load().(string)
				if pid == "" || mob == nil {
					return
				}
				for _, s := range snaps {
					if s.Meta.RelayParentID == pid && closedOnce.CompareAndSwap(false, true) {
						mob.Close()
						closeDone <- struct{}{}
						return
					}
				}
			},
		},
	})
	mob.Start(ctx)

	paired, err := mob.PairPeer(ctx, pw.InviteURI, "Mac", nil)
	if err != nil {
		mob.Close()
		t.Fatal(err)
	}
	parentID.Store(paired.ID)
	mCfg := config.Default()
	mCfg.Hosts = []config.HostConfig{paired}
	mob.SyncConfig(mCfg)

	waitUntil(t, 5*time.Second, "parent online", func() bool {
		s, ok := mob.Snapshot(paired.ID)
		return ok && s.Status == app.HostOnline
	})
	<-connReady

	// OnHostsChanged synchronously calls mob.Close() on receipt, which can close the peer connection before Notify observes
	// writeLoop's done signal; ErrConnClosed is acceptable as long as closeDone fires below.
	connMu.Lock()
	pc := parentConn
	connMu.Unlock()
	notifyErr := pc.Notify(rpc.TopicRelayHosts, rpc.RelayHostsEvent{
		Seq:   2,
		Hosts: []rpc.RelayHostInfo{{ID: "dev", Name: "Linux Dev", Online: false}},
	})
	if notifyErr != nil && !errors.Is(notifyErr, rpc.ErrConnClosed) {
		mob.Close()
		t.Fatalf("Notify TopicRelayHosts: %v", notifyErr)
	}

	select {
	case <-closeDone:
	case <-time.After(3 * time.Second):
		if !closedOnce.Load() && notifyErr != nil {
			mob.Close()
			t.Fatalf("Notify TopicRelayHosts: %v", notifyErr)
		}
		t.Fatal("deadlock: OnHostsChanged synchronously calling Manager.Close() did not return")
	}
}

func TestRelayCoalescedOfflineOnlineClearsDeniedAndBurstPairingSucceeds(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	// 1. Coalesced offline -> online clears denied while continuous-online duplicates preserve denied.
	store, err := peer.OpenStore(filepath.Join(t.TempDir(), "coalesce-store"))
	if err != nil {
		t.Fatal(err)
	}
	var (
		connMu         sync.Mutex
		parentConn     *rpc.Conn
		connReady      = make(chan struct{}, 1)
		targetAttempts atomic.Int32
	)
	mux := rpc.NewMux()
	mux.Handle(rpc.MethodSessionHello, func(_ context.Context, req *rpc.Request) (any, error) {
		var p rpc.HelloRequest
		_ = json.Unmarshal(req.Params, &p)
		if p.TargetHostID != "" {
			if targetAttempts.Add(1) == 1 {
				return nil, rpc.ErrPermissionDenied
			}
			return rpc.HelloResponse{
				ProtocolVersion: rpc.ProtocolVersion,
				ServerVersion:   "0.7.0",
				HostOS:          "linux",
				PathSep:         "/",
				Hostname:        "Linux Dev",
				TargetHostID:    p.TargetHostID,
				Roots:           []string{"/work"},
			}, nil
		}
		return rpc.HelloResponse{
			ProtocolVersion: rpc.ProtocolVersion,
			ServerVersion:   "0.7.0",
			HostOS:          "darwin",
			PathSep:         "/",
			Hostname:        "Mac",
			Capabilities:    []string{rpc.CapabilityRelay},
			RelayHosts:      []rpc.RelayHostInfo{{ID: "dev", Name: "Linux Dev", Online: true}},
			RelayHostsSeq:   1,
		}, nil
	})
	mux.Handle(rpc.MethodSessionPing, func(_ context.Context, _ *rpc.Request) (any, error) { return struct{}{}, nil })
	mux.Handle(server.MethodWorkspaceScanAll, func(_ context.Context, _ *rpc.Request) (any, error) { return []model.RepoSummary{}, nil })

	srv, err := peer.NewServer(peer.ServerConfig{
		Store:      store,
		ServerName: "Mac",
		OnConn: func(cctx context.Context, conn net.Conn, _ peer.TrustedClient) {
			c := rpc.NewConn(conn, rpc.WithMux(mux))
			defer c.Close()
			connMu.Lock()
			if parentConn == nil {
				parentConn = c
			}
			connMu.Unlock()
			select {
			case connReady <- struct{}{}:
			default:
			}
			select {
			case <-cctx.Done():
			case <-c.Done():
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := srv.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) == 0 || !statuses[0].Active {
		t.Fatalf("start peer.Server: %+v %v", statuses, err)
	}
	defer srv.Stop()
	pw, err := srv.PairingWindow().Open(statuses[0].Address, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	mob := runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		RemoteOnly:    true,
		ClientVersion: "0.7.0",
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-coalesce"),
	})
	defer mob.Close()
	mob.Start(ctx)
	paired, err := mob.PairPeer(ctx, pw.InviteURI, "Mac", nil)
	if err != nil {
		t.Fatal(err)
	}
	mCfg := config.Default()
	mCfg.Hosts = []config.HostConfig{paired}
	mob.SyncConfig(mCfg)

	rid := runtime.RelayHostID(paired.ID, "dev")
	waitUntil(t, 5*time.Second, "initial denied settles offline", func() bool {
		s, ok := mob.Snapshot(rid)
		return ok && s.Status == app.HostOffline && targetAttempts.Load() == 1
	})
	<-connReady
	connMu.Lock()
	pc := parentConn
	connMu.Unlock()

	// Continuous-online update (seq=2) must NOT redial a denied target.
	if err := pc.Notify(rpc.TopicRelayHosts, rpc.RelayHostsEvent{
		Seq:   2,
		Hosts: []rpc.RelayHostInfo{{ID: "dev", Name: "Linux Dev Renamed", Online: true}},
	}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, "renamed applied", func() bool {
		s, ok := mob.Snapshot(rid)
		return ok && s.Meta.Name == "Linux Dev Renamed"
	})
	if got := targetAttempts.Load(); got != 1 {
		t.Fatalf("continuous-online duplicate redialed denied target: attempts=%d, want 1", got)
	}

	// Rapid back-to-back offline (seq=3) + online (seq=4) MUST clear denied even if coalesced!
	if err := pc.Notify(rpc.TopicRelayHosts, rpc.RelayHostsEvent{
		Seq:   3,
		Hosts: []rpc.RelayHostInfo{{ID: "dev", Name: "Linux Dev", Online: false}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := pc.Notify(rpc.TopicRelayHosts, rpc.RelayHostsEvent{
		Seq:   4,
		Hosts: []rpc.RelayHostInfo{{ID: "dev", Name: "Linux Dev Back", Online: true}},
	}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "rapid offline->online clears denied and connects", func() bool {
		s, ok := mob.Snapshot(rid)
		return ok && s.Status == app.HostOnline && targetAttempts.Load() >= 2
	})

	// 2. Burst of 20 online relay targets + pairing a second client from the same loopback IP must succeed under default limits.
	burstHosts := make([]rpc.RelayHostInfo, 20)
	for i := range burstHosts {
		burstHosts[i] = rpc.RelayHostInfo{ID: fmt.Sprintf("node-%02d", i), Name: fmt.Sprintf("Node %02d", i), Online: true}
	}
	if err := pc.Notify(rpc.TopicRelayHosts, rpc.RelayHostsEvent{Seq: 5, Hosts: burstHosts}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 8*time.Second, "all 20 burst relay hosts online", func() bool {
		online := 0
		for i := range burstHosts {
			if s, ok := mob.Snapshot(runtime.RelayHostID(paired.ID, burstHosts[i].ID)); ok && s.Status == app.HostOnline {
				online++
			}
		}
		return online == 20
	})
	pw2, err := srv.PairingWindow().Open(statuses[0].Address, time.Minute)
	if err != nil {
		t.Fatalf("open 2nd pairing window after burst: %v", err)
	}
	mob2 := runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		RemoteOnly:    true,
		ClientVersion: "0.7.0",
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-burst-2"),
	})
	defer mob2.Close()
	if _, err := mob2.PairPeer(ctx, pw2.InviteURI, "Second Phone", nil); err != nil {
		t.Fatalf("pairing second device after 20-relay burst failed: %v", err)
	}
}

func TestSyncConfigPreservingRemoteServerNeverRestartsOrReenables(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linuxCfg := config.Default()
	linuxCfg.Roots = []string{root}
	linuxBus := eventbus.New()
	linuxSvcs := app.NewServices(linuxCfg, linuxBus)
	defer linuxSvcs.Close()
	linuxHandler, err := server.NewHandler(server.Config{
		AppConfig:   linuxCfg,
		Services:    linuxSvcs,
		Bus:         linuxBus,
		LockedRoots: false,
		ServerName:  "linux-dev",
		Version:     "0.7.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer linuxHandler.Close()
	sshRunner := &fakeSSHRunner{remoteVersion: "0.7.0", remoteProtocol: rpc.ProtocolVersion, handler: linuxHandler}
	defer sshRunner.wait()

	macCfg := config.Default()
	macCfg.Roots = []string{root}
	macCfg.RemoteServer.Enabled = true
	macCfg.RemoteServer.ListenAddrs = []string{"127.0.0.1:0"}
	macCfg.RemoteServer.RelaySSHHosts = true
	macCfg.Hosts = []config.HostConfig{{
		ID: "dev", Name: "Linux Dev", Kind: config.HostKindSSH, Enabled: true, SSHTarget: "dev@linux-dev", AllowAutoStart: true,
	}}
	macBus := eventbus.New()
	macSvcs := app.NewServices(macCfg, macBus)
	defer macSvcs.Close()
	macMgr := runtime.NewManager(runtime.Options{
		Config:                 macCfg,
		LocalServices:          macSvcs,
		LocalBus:               macBus,
		ClientVersion:          "0.7.0",
		AuthStoreDir:           filepath.Join(t.TempDir(), "auth-preserve"),
		PeerStatusPollInterval: time.Hour,
		BootstrapperFactory: func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: sshRunner, ClientVersion: "0.7.0"}
		},
	})
	defer macMgr.Close()
	macMgr.Start(ctx)
	waitUntil(t, 5*time.Second, "Mac SSH and PeerHost online", func() bool {
		s, ok := macMgr.Snapshot("dev")
		return ok && s.Status == app.HostOnline && macMgr.PeerServerStatus().Running
	})

	// 1. Capture a stale config snapshot with Enabled=true and RelaySSHHosts=true BEFORE disabling relay.
	staleEnabledCfg := macCfg.Clone()
	staleEnabledCfg.Roots = []string{t.TempDir()}
	macMgr.SetPeerRelayEnabled(false)
	if _, err := macMgr.ResolveRelayHost("dev"); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied immediately after disable, got %v", err)
	}

	// Hammer SyncConfigPreservingRemoteServer concurrently while probing ResolveRelayHost("dev").
	stopProbe := make(chan struct{})
	var leaked atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopProbe:
				return
			default:
				if _, err := macMgr.ResolveRelayHost("dev"); err == nil {
					leaked.Store(true)
				}
			}
		}
	}()
	for range 50 {
		macMgr.SyncConfigPreservingRemoteServer(&staleEnabledCfg)
	}
	close(stopProbe)
	wg.Wait()
	if leaked.Load() {
		t.Fatal("SyncConfigPreservingRemoteServer transiently re-authorized revoked relay host")
	}
	if list := macMgr.ListRelayHosts(); len(list) != 0 {
		t.Fatalf("ListRelayHosts = %+v after SyncConfigPreservingRemoteServer, want empty", list)
	}

	// 2. Re-enable relay preference, then stop PeerHost sharing completely ("Share This Computer" = OFF).
	// A stale SyncConfigPreservingRemoteServer with Enabled=true MUST NOT restart the PeerHost listener!
	macMgr.SetPeerRelayEnabled(true)
	if _, err := macMgr.SetPeerServerEnabled(false, 0, nil); err != nil {
		t.Fatalf("SetPeerServerEnabled(false): %v", err)
	}
	if st := macMgr.PeerServerStatus(); st.Running {
		t.Fatalf("PeerHost did not stop: %+v", st)
	}
	for range 10 {
		macMgr.SyncConfigPreservingRemoteServer(&staleEnabledCfg)
		if st := macMgr.PeerServerStatus(); st.Running {
			t.Fatalf("SyncConfigPreservingRemoteServer restarted stopped PeerHost: %+v", st)
		}
	}
}

func TestRelayLateDeniedHelloDoesNotClobberCoalescedTransition(t *testing.T) {
	for _, variant := range []string{"offline", "removed"} {
		t.Run(variant, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()

			store, err := peer.OpenStore(filepath.Join(t.TempDir(), "late-deny-"+variant))
			if err != nil {
				t.Fatal(err)
			}
			var (
				connMu             sync.Mutex
				parentConn         *rpc.Conn
				connReady          = make(chan struct{}, 1)
				firstHelloEntered  = make(chan struct{})
				releaseFirstDenied = make(chan struct{})
				releaseOnce        sync.Once
				releaseFirst       = func() { releaseOnce.Do(func() { close(releaseFirstDenied) }) }
				targetAttempts     atomic.Int32
			)
			mux := rpc.NewMux()
			mux.Handle(rpc.MethodSessionHello, func(reqCtx context.Context, req *rpc.Request) (any, error) {
				var p rpc.HelloRequest
				_ = json.Unmarshal(req.Params, &p)
				if p.TargetHostID != "" {
					if targetAttempts.Add(1) == 1 {
						close(firstHelloEntered)
						select {
						case <-releaseFirstDenied:
						case <-reqCtx.Done():
						}
						return nil, rpc.ErrPermissionDenied
					}
					return rpc.HelloResponse{
						ProtocolVersion: rpc.ProtocolVersion,
						ServerVersion:   "0.7.0",
						HostOS:          "linux",
						PathSep:         "/",
						Hostname:        "Linux Dev Recovered",
						TargetHostID:    p.TargetHostID,
						Roots:           []string{"/work"},
					}, nil
				}
				return rpc.HelloResponse{
					ProtocolVersion: rpc.ProtocolVersion,
					ServerVersion:   "0.7.0",
					HostOS:          "darwin",
					PathSep:         "/",
					Hostname:        "Mac",
					Capabilities:    []string{rpc.CapabilityRelay},
					RelayHosts:      []rpc.RelayHostInfo{{ID: "dev", Name: "Linux Dev", Online: true}},
					RelayHostsSeq:   1,
				}, nil
			})
			mux.Handle(rpc.MethodSessionPing, func(_ context.Context, _ *rpc.Request) (any, error) { return struct{}{}, nil })
			mux.Handle(server.MethodWorkspaceScanAll, func(_ context.Context, _ *rpc.Request) (any, error) { return []model.RepoSummary{}, nil })

			srv, err := peer.NewServer(peer.ServerConfig{
				Store:      store,
				ServerName: "Mac",
				OnConn: func(cctx context.Context, conn net.Conn, _ peer.TrustedClient) {
					c := rpc.NewConn(conn, rpc.WithMux(mux))
					defer c.Close()
					connMu.Lock()
					if parentConn == nil {
						parentConn = c
					}
					connMu.Unlock()
					select {
					case connReady <- struct{}{}:
					default:
					}
					select {
					case <-cctx.Done():
					case <-c.Done():
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			statuses, err := srv.Start([]string{"127.0.0.1:0"}, 0)
			if err != nil || len(statuses) == 0 || !statuses[0].Active {
				t.Fatalf("start peer.Server: %+v %v", statuses, err)
			}
			defer srv.Stop()
			defer releaseFirst()
			pw, err := srv.PairingWindow().Open(statuses[0].Address, time.Minute)
			if err != nil {
				t.Fatal(err)
			}

			mob := runtime.NewManager(runtime.Options{
				Config:        config.Default(),
				RemoteOnly:    true,
				ClientVersion: "0.7.0",
				AuthStoreDir:  filepath.Join(t.TempDir(), "auth-late-deny-"+variant),
			})
			defer mob.Close()
			mob.Start(ctx)
			paired, err := mob.PairPeer(ctx, pw.InviteURI, "Mac", nil)
			if err != nil {
				t.Fatal(err)
			}
			mCfg := config.Default()
			mCfg.Hosts = []config.HostConfig{paired}
			mob.SyncConfig(mCfg)

			// Wait until 1st target Hello is actively in flight (NOT yet returned ErrPermissionDenied).
			select {
			case <-firstHelloEntered:
			case <-time.After(5 * time.Second):
				t.Fatal("1st target Hello never started")
			}
			<-connReady
			connMu.Lock()
			pc := parentConn
			connMu.Unlock()

			// While 1st Hello is still in flight, rapidly push intermediate offline/removed (seq=2) + online (seq=3).
			var midHosts []rpc.RelayHostInfo
			if variant == "offline" {
				midHosts = []rpc.RelayHostInfo{{ID: "dev", Name: "Linux Dev", Online: false}}
			}
			if err := pc.Notify(rpc.TopicRelayHosts, rpc.RelayHostsEvent{Seq: 2, Hosts: midHosts}); err != nil {
				t.Fatal(err)
			}
			if err := pc.Notify(rpc.TopicRelayHosts, rpc.RelayHostsEvent{
				Seq:   3,
				Hosts: []rpc.RelayHostInfo{{ID: "dev", Name: "Linux Dev Recovered", Online: true}},
			}); err != nil {
				t.Fatal(err)
			}

			rid := runtime.RelayHostID(paired.ID, "dev")
			// Wait for the replacement runtime to connect cleanly (2nd Hello), then release the late 1st ErrPermissionDenied!
			waitUntil(t, 5*time.Second, "replacement runtime online with new name", func() bool {
				s, ok := mob.Snapshot(rid)
				return ok && s.Meta.Name == "Linux Dev Recovered" && s.Status == app.HostOnline && targetAttempts.Load() >= 2
			})
			releaseFirst()
			time.Sleep(150 * time.Millisecond)

			// Late ErrPermissionDenied from the replaced 1st runtime MUST be ignored; host stays Online!
			snap, ok := mob.Snapshot(rid)
			if !ok || snap.Status != app.HostOnline {
				t.Fatalf("late ErrPermissionDenied clobbered recovered relay host: ok=%v status=%v", ok, snap.Status)
			}
		})
	}
}

func TestRelayPhoneConnectedFirstThenMacEnablesAndReconnectsDev(t *testing.T) {
	if goRuntime.GOOS == "windows" {
		t.Skip("Linux SSH relay integration uses POSIX local temp git repos")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	// 1. Simulated Linux SSH host with a real temp Git repository.
	linuxRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linuxRepo := filepath.Join(linuxRoot, "srv", "late-dev-app")
	initGitRepo(t, linuxRepo)

	linuxCfg := config.Default()
	linuxCfg.Roots = []string{linuxRoot}
	linuxBus := eventbus.New()
	linuxSvcs := app.NewServices(linuxCfg, linuxBus)
	defer linuxSvcs.Close()
	linuxHandler, err := server.NewHandler(server.Config{
		AppConfig:   linuxCfg,
		Services:    linuxSvcs,
		Bus:         linuxBus,
		LockedRoots: false,
		ServerName:  "linux-dev",
		Version:     "0.7.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer linuxHandler.Close()
	sshRunner := &fakeSSHRunner{remoteVersion: "0.7.0", remoteProtocol: rpc.ProtocolVersion, handler: linuxHandler}
	defer sshRunner.wait()

	// 2. Mac starts with relay ON, PeerHost running, and "dev" DISABLED (enabled = false).
	macRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	macCfg := config.Default()
	macCfg.Roots = []string{macRoot}
	macCfg.RemoteServer.Enabled = true
	macCfg.RemoteServer.ListenAddrs = []string{"127.0.0.1:0"}
	macCfg.RemoteServer.RelaySSHHosts = true
	macCfg.Hosts = []config.HostConfig{{
		ID:             "dev",
		Name:           "Linux Dev",
		Kind:           config.HostKindSSH,
		Enabled:        false,
		SSHTarget:      "dev@linux-dev",
		AllowAutoStart: true,
	}}
	macBus := eventbus.New()
	macSvcs := app.NewServices(macCfg, macBus)
	defer macSvcs.Close()
	macMgr := runtime.NewManager(runtime.Options{
		Config:                 macCfg,
		LocalServices:          macSvcs,
		LocalBus:               macBus,
		ClientVersion:          "0.7.0",
		AuthStoreDir:           filepath.Join(t.TempDir(), "auth-mac-late"),
		PeerStatusPollInterval: time.Hour,
		BootstrapperFactory: func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: sshRunner, ClientVersion: "0.7.0"}
		},
	})
	defer macMgr.Close()
	macMgr.Start(ctx)
	waitUntil(t, 5*time.Second, "Mac PeerHost running", func() bool {
		return macMgr.PeerServerStatus().Running
	})

	// 3. Mobile pairs and connects to Mac FIRST (while dev is disabled).
	pw, err := macMgr.GeneratePairingInvite("", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	mob := runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		RemoteOnly:    true,
		ClientVersion: "0.7.0",
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-mob-late"),
	})
	defer mob.Close()
	mob.Start(ctx)
	pairedMac, err := mob.PairPeer(ctx, pw.InviteURI, "Work Mac", nil)
	if err != nil {
		t.Fatal(err)
	}
	mobCfg := config.Default()
	mobCfg.Hosts = []config.HostConfig{pairedMac}
	mob.SyncConfig(mobCfg)

	waitUntil(t, 5*time.Second, "Mobile connected to Mac first", func() bool {
		s, ok := mob.Snapshot(pairedMac.ID)
		return ok && s.Status == app.HostOnline
	})
	var initialConnectedAt time.Time
	waitUntil(t, 5*time.Second, "Mac records active mobile client", func() bool {
		clients := macMgr.PeerServerStatus().ActiveClients
		if len(clients) == 1 && !clients[0].ConnectedAt.IsZero() {
			initialConnectedAt = clients[0].ConnectedAt
			return true
		}
		return false
	})
	checkParentUnchanged := func(step string) {
		t.Helper()
		clients := macMgr.PeerServerStatus().ActiveClients
		if len(clients) != 1 || !clients[0].ConnectedAt.Equal(initialConnectedAt) {
			t.Fatalf("%s: parent Mac peer connection changed: got %+v, want ConnectedAt=%v", step, clients, initialConnectedAt)
		}
	}
	if snaps := mob.Snapshots(); len(snaps) != 1 {
		t.Fatalf("expected only Mac on Mobile while dev disabled, got %+v", snaps)
	}

	// ReconnectHost on a disabled host must be a no-op (cannot bypass enabled=false).
	macMgr.ReconnectHost("dev")
	if s, ok := macMgr.Snapshot("dev"); !ok || s.Status != app.HostOffline || !s.IsDisabled() || macMgr.ServicesForHost("dev") != nil {
		t.Fatalf("disabled dev was unexpectedly connected by ReconnectHost: ok=%v snap=%+v", ok, s)
	}

	// 4. Mac NOW enables dev (while Mobile stays connected to Mac without reconnecting!).
	enabledCfg := macCfg.Clone()
	enabledCfg.Hosts[0].Enabled = true
	macMgr.SyncConfigPreservingRemoteServer(&enabledCfg)

	relayID := runtime.RelayHostID(pairedMac.ID, "dev")
	var firstScanGen uint64
	waitUntil(t, 6*time.Second, "already-connected Mobile discovers newly enabled dev and its repo", func() bool {
		s, ok := mob.Snapshot(relayID)
		if ok && s.Status == app.HostOnline && s.ScanGen > 0 && len(s.Repos) == 1 && s.Repos[0].Path == linuxRepo {
			firstScanGen = s.ScanGen
			return true
		}
		return false
	})
	checkParentUnchanged("after enable")

	// 5. Mac disconnects, a second repo appears on Linux while disconnected, then Mac reconnects dev ->
	//    Mobile must refresh from the new session and discover both repos without reconnecting to Mac.
	macMgr.DisconnectHost("dev")
	waitUntil(t, 5*time.Second, "Mobile sees dev offline after Mac disconnect", func() bool {
		s, ok := mob.Snapshot(relayID)
		return ok && s.Status == app.HostOffline
	})
	linuxRepo2 := filepath.Join(linuxRoot, "srv", "late-dev-app-2")
	initGitRepo(t, linuxRepo2)
	macMgr.ReconnectHost("dev")
	waitUntil(t, 6*time.Second, "Mobile sees dev back online with both repos after Mac reconnect", func() bool {
		s, ok := mob.Snapshot(relayID)
		if !ok || s.Status != app.HostOnline || s.ScanGen == 0 || len(s.Repos) != 2 {
			return false
		}
		paths := []string{s.Repos[0].Path, s.Repos[1].Path}
		return slices.Contains(paths, linuxRepo) && slices.Contains(paths, linuxRepo2)
	})
	if firstScanGen == 0 {
		t.Fatal("expected non-zero ScanGen after initial relay scan")
	}
	checkParentUnchanged("after reconnect")

	// 6. Mac disables dev -> dev disappears from Mobile; re-enabling brings it back on the same Mac connection.
	disabledCfg := enabledCfg.Clone()
	disabledCfg.Hosts[0].Enabled = false
	macMgr.SyncConfigPreservingRemoteServer(&disabledCfg)
	waitUntil(t, 5*time.Second, "Mobile removes dev after Mac disables it", func() bool {
		_, ok := mob.Snapshot(relayID)
		return !ok && len(mob.Snapshots()) == 1
	})
	checkParentUnchanged("after disable")

	macMgr.SyncConfigPreservingRemoteServer(&enabledCfg)
	waitUntil(t, 6*time.Second, "Mobile rediscovers dev after Mac re-enables it", func() bool {
		s, ok := mob.Snapshot(relayID)
		return ok && s.Status == app.HostOnline && len(s.Repos) == 2
	})
	checkParentUnchanged("after re-enable")

	// 7. Disabling the parent Peer on Mobile must remove cached relayed child hosts (not leave stale offline children).
	mobDisabledCfg := mobCfg.Clone()
	mobDisabledCfg.Hosts[0].Enabled = false
	mob.SyncConfig(&mobDisabledCfg)
	waitUntil(t, 5*time.Second, "Mobile clears relayed children when parent Peer is disabled", func() bool {
		if _, ok := mob.Snapshot(relayID); ok {
			return false
		}
		snaps := mob.Snapshots()
		return len(snaps) == 1 && snaps[0].Meta.ID == pairedMac.ID && snaps[0].IsDisabled()
	})
}

type askPassHookBranchService struct {
	app.BranchService
	onPull         func(ctx context.Context) error
	onPullStrategy func(ctx context.Context, strategy model.PullStrategy) error
}

func (s *askPassHookBranchService) Pull(ctx context.Context, repoPath string, strategy model.PullStrategy) (model.BranchOpResult, error) {
	if s.onPullStrategy != nil {
		return model.BranchOpResult{}, s.onPullStrategy(ctx, strategy)
	}
	if s.onPull != nil {
		return model.BranchOpResult{}, s.onPull(ctx)
	}
	return s.BranchService.Pull(ctx, repoPath, strategy)
}
