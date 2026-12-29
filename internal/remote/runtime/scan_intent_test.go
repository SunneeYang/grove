package runtime_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/remote/rpc"
	"grove/internal/remote/runtime"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

func installRuntimeCountingGit(t *testing.T, logPath string) string {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("counting git wrapper requires POSIX sh")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "git")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nprintf '%%s\\t%%s\\n' \"$PWD\" \"$*\" >> %q\nexec %q \"$@\"\n", logPath, realGit)
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func countRuntimeStatusCalls(t *testing.T, logPath string) int {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		if strings.Contains(line, "status --porcelain") {
			count++
		}
	}
	return count
}

func TestRuntimeAutoConnectBackgroundAndManualRefreshFresh(t *testing.T) {
	t.Setenv("GIT_OPTIONAL_LOCKS", "0")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	rootA, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repoA := filepath.Join(rootA, "work", "alpha-repo")
	initGitRepo(t, repoA)

	logPath := filepath.Join(t.TempDir(), "git.log")
	wrapper := installRuntimeCountingGit(t, logPath)

	cfgA := config.Default()
	cfgA.Roots = []string{rootA}
	cfgA.Git.Source = config.GitSourceCustom
	cfgA.Git.GitPath = wrapper
	busA := eventbus.New()
	svcsA := app.NewServices(cfgA, busA)
	defer svcsA.Close()

	mgrA := runtime.NewManager(runtime.Options{
		Config:                 cfgA,
		LocalServices:          svcsA,
		LocalBus:               busA,
		AuthStoreDir:           filepath.Join(t.TempDir(), "auth-a"),
		PeerStatusPollInterval: 50 * time.Millisecond,
	})
	defer mgrA.Close()
	mgrA.Start(ctx)

	stA, err := mgrA.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"})
	if err != nil || !stA.Running {
		t.Fatalf("SetPeerServerEnabled: %+v err=%v", stA, err)
	}
	pw, err := mgrA.GeneratePairingInvite("", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	mgrB := runtime.NewManager(runtime.Options{
		Config:       config.Default(),
		RemoteOnly:   true,
		AuthStoreDir: filepath.Join(t.TempDir(), "auth-b"),
	})
	defer mgrB.Close()
	mgrB.Start(ctx)

	paired, err := mgrB.PairPeer(ctx, pw.InviteURI, "Host A", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Pre-warm Host A's local scan cache immediately before Manager B connects so
	// Manager B's automatic scanRemoteHost reuses Host A's fresh cache within 1s.
	if _, err := svcsA.Workspace.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	cfgB := config.Default()
	cfgB.Hosts = []config.HostConfig{paired}
	mgrB.SyncConfig(cfgB)

	waitUntil(t, 5*time.Second, "Manager B automatic initial scan", func() bool {
		snap, ok := mgrB.Snapshot(paired.ID)
		return ok && snap.Status == app.HostOnline && snap.ScanGen >= 1 && len(snap.Repos) == 1
	})
	if got := countRuntimeStatusCalls(t, logPath); got != 0 {
		t.Fatalf("automatic connect scanRemoteHost should reuse Host A's fresh cache, calls = %d, want 0", got)
	}

	// Pure working-tree edit on Host A (unchanged .git stamp): manual RefreshHost must
	// run fresh (explicit background=false) and immediately observe UntrackedCount == 1.
	writeTestFile(t, repoA, "manual-check.txt", "fresh edit\n")
	repos, err := mgrB.RefreshHost(ctx, paired.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].UntrackedCount != 1 {
		t.Fatalf("manual RefreshHost missed pure working-tree edit: %+v", repos)
	}
	if got := countRuntimeStatusCalls(t, logPath); got != 1 {
		t.Fatalf("manual RefreshHost status calls = %d, want 1", got)
	}
}

func TestRelayPropagatesScanIntentAndLegacyRelayWatcher(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("Linux SSH relay integration uses POSIX local temp git repos")
	}
	t.Setenv("GIT_OPTIONAL_LOCKS", "0")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// 1. Simulated Linux SSH host with counting custom git wrapper.
	linuxRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linuxRepo := filepath.Join(linuxRoot, "srv", "linux-app")
	initGitRepo(t, linuxRepo)

	logPath := filepath.Join(t.TempDir(), "linux-git.log")
	wrapper := installRuntimeCountingGit(t, logPath)

	linuxCfg := config.Default()
	linuxCfg.Roots = []string{linuxRoot}
	linuxCfg.Git.Source = config.GitSourceCustom
	linuxCfg.Git.GitPath = wrapper
	linuxBus := eventbus.New()
	linuxSvcs := app.NewServices(linuxCfg, linuxBus)
	defer linuxSvcs.Close()

	linuxHandler, err := server.NewHandler(server.Config{
		AppConfig:   linuxCfg,
		Services:    linuxSvcs,
		Bus:         linuxBus,
		LockedRoots: false,
		ServerName:  "linux-dev",
		Version:     "0.9.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer linuxHandler.Close()

	sshRunner := &fakeSSHRunner{
		remoteVersion:  "0.9.0",
		remoteProtocol: rpc.ProtocolVersion,
		handler:        linuxHandler,
	}
	defer sshRunner.wait()

	// 2. Mac middleman connected to Linux via SSH and relaying to peers.
	macRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	macCfg := config.Default()
	macCfg.Roots = []string{macRoot}
	macCfg.RemoteServer.RelaySSHHosts = true
	macCfg.Hosts = []config.HostConfig{{
		ID:             "dev",
		Name:           "Linux Dev",
		Kind:           config.HostKindSSH,
		Enabled:        true,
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
		ClientVersion:          "0.9.0",
		AuthStoreDir:           filepath.Join(t.TempDir(), "auth-mac"),
		PeerStatusPollInterval: 50 * time.Millisecond,
		BootstrapperFactory: func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: sshRunner, ClientVersion: "0.9.0"}
		},
	})
	defer macMgr.Close()
	macMgr.Start(ctx)

	waitUntil(t, 5*time.Second, "Mac connected to Linux Dev", func() bool {
		snap, ok := macMgr.Snapshot("dev")
		return ok && snap.Status == app.HostOnline && len(snap.Repos) == 1
	})

	st, err := macMgr.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"})
	if err != nil || !st.Running {
		t.Fatalf("Mac SetPeerServerEnabled: %+v err=%v", st, err)
	}
	pw, err := macMgr.GeneratePairingInvite("", time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	// 3. Remote-only client connects to Mac and discovers relayed Linux Dev.
	mobileMgr := runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		RemoteOnly:    true,
		ClientVersion: "0.9.0",
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-mobile"),
	})
	defer mobileMgr.Close()
	mobileMgr.Start(ctx)

	pairedMac, err := mobileMgr.PairPeer(ctx, pw.InviteURI, "Work Mac", nil)
	if err != nil {
		t.Fatal(err)
	}
	mobileCfg := config.Default()
	mobileCfg.Hosts = []config.HostConfig{pairedMac}
	mobileMgr.SyncConfig(mobileCfg)

	relayedID := runtime.RelayHostID(pairedMac.ID, "dev")
	waitUntil(t, 5*time.Second, "Mobile connected to relayed Linux Dev", func() bool {
		snap, ok := mobileMgr.Snapshot(relayedID)
		return ok && snap.Status == app.HostOnline && snap.ScanGen >= 1 && len(snap.Repos) == 1
	})
	relayedSvcs := mobileMgr.ServicesForHost(relayedID)
	if relayedSvcs == nil {
		t.Fatal("missing relayed services")
	}

	// Warm Linux cache right now, then reset log.
	if _, err := linuxSvcs.Workspace.RefreshRepo(ctx, linuxRepo); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. Relayed background RefreshRepo propagates background=true all the way to Linux -> 0 status calls.
	bgCtx := workspace.WithSharedScanCache(gitexec.WithBackground(ctx))
	if _, err := relayedSvcs.Workspace.RefreshRepo(bgCtx, linuxRepo); err != nil {
		t.Fatal(err)
	}
	if got := countRuntimeStatusCalls(t, logPath); got != 0 {
		t.Fatalf("relayed background RefreshRepo should hit Linux fresh cache, calls = %d, want 0", got)
	}

	// 5. Pure working-tree edit on Linux: relayed foreground RefreshRepo propagates background=false -> runs fresh!
	writeTestFile(t, linuxRepo, "relay-fresh.txt", "relay edit\n")
	freshRepo, err := relayedSvcs.Workspace.RefreshRepo(ctx, linuxRepo)
	if err != nil {
		t.Fatal(err)
	}
	if freshRepo.UntrackedCount != 1 {
		t.Fatalf("relayed foreground RefreshRepo missed pure working-tree edit: %+v", freshRepo)
	}
	if got := countRuntimeStatusCalls(t, logPath); got != 1 {
		t.Fatalf("relayed foreground RefreshRepo calls = %d, want 1", got)
	}

	// 6. Direct legacy relay session against a Handler backed by macMgr as RelayProvider:
	// NotifyRelayWatcherChange authorizes 1 inferred background RefreshRepo within 1s; 2nd call runs fresh.
	relayHandler, err := server.NewHandler(server.Config{
		AppConfig:     macCfg,
		Services:      macSvcs,
		Bus:           macBus,
		LockedRoots:   true,
		RelayProvider: macMgr,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer relayHandler.Close()

	c1, c2 := net.Pipe()
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = relayHandler.ServeConn(ctx, c2)
	}()
	legacyRelay := rpc.NewConn(c1)
	defer func() {
		_ = legacyRelay.Close()
		<-serveDone
	}()
	var hello rpc.HelloResponse
	if err := legacyRelay.Call(ctx, rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		ClientVersion:   "0.7.0",
		TargetHostID:    "dev",
	}, &hello); err != nil {
		t.Fatal(err)
	}

	// Refresh Linux cache to keep within 1s, then trigger NotifyRelayWatcherChange.
	if _, err := linuxSvcs.Workspace.RefreshRepo(ctx, linuxRepo); err != nil {
		t.Fatal(err)
	}
	beforeLegacy := countRuntimeStatusCalls(t, logPath)
	relayHandler.NotifyRelayWatcherChange("dev", linuxRepo)

	var opRes server.OpResult[model.RepoSummary]
	if err := legacyRelay.Call(ctx, server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: linuxRepo}, &opRes); err != nil || opRes.Err != nil {
		t.Fatalf("legacy relay watcher RefreshRepo #1: err=%v opErr=%v", err, opRes.Err)
	}
	if got := countRuntimeStatusCalls(t, logPath); got != beforeLegacy {
		t.Fatalf("legacy relay watcher RefreshRepo #1 should reuse Linux cache: got %d, want %d", got, beforeLegacy)
	}

	// Second legacy relay RefreshRepo runs fresh (+1 on Linux).
	if err := legacyRelay.Call(ctx, server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: linuxRepo}, &opRes); err != nil || opRes.Err != nil {
		t.Fatalf("legacy relay watcher RefreshRepo #2: err=%v opErr=%v", err, opRes.Err)
	}
	if got := countRuntimeStatusCalls(t, logPath); got != beforeLegacy+1 {
		t.Fatalf("legacy relay watcher RefreshRepo #2 must run fresh: got %d, want %d", got, beforeLegacy+1)
	}
}
