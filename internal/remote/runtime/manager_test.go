package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	goruntime "runtime"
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
	"grove/internal/core/model"
	"grove/internal/remote/rpc"
	"grove/internal/remote/runtime"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func initGitRepo(t *testing.T, repoDir string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_DATE", "2000-01-01T00:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2000-01-01T00:00:00Z")

	for _, d := range []string{".git/objects", ".git/refs/heads"} {
		if err := os.MkdirAll(filepath.Join(repoDir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, repoDir, ".git/HEAD", "ref: refs/heads/main\n")
	writeTestFile(t, repoDir, ".git/config", "[core]\n\trepositoryformatversion = 0\n\tbare = false\n[user]\n\tname = Grove Test\n\temail = test@example.invalid\n")
	writeTestFile(t, repoDir, "README.md", "hello grove\n")

	cfg := config.Default()
	cfg.Roots = []string{filepath.Dir(repoDir)}
	svc := app.NewServices(cfg, eventbus.New())
	defer svc.Close()

	if err := svc.Diff.StageFiles(t.Context(), repoDir, []string{"README.md"}); err != nil {
		t.Fatalf("StageFiles: %v", err)
	}
	if _, err := svc.Diff.Commit(t.Context(), repoDir, diff.CommitOptions{Message: "Initial commit"}); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if _, err := svc.Branch.CreateBranch(t.Context(), repoDir, "feature/runtime", "", false); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, desc)
}

func TestPeerEndToEndPairingDiscoveryAndRevocation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// Create a real temp Git repository on Manager A.
	rootA, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repoA := filepath.Join(rootA, "work", "alpha-repo")
	initGitRepo(t, repoA)
	writeTestFile(t, repoA, "README.md", "hello grove\nmodified line\n")

	cfgA := config.Default()
	cfgA.Roots = []string{rootA}
	busA := eventbus.New()
	svcsA := app.NewServices(cfgA, busA)
	defer svcsA.Close()

	var peerEventsA atomic.Int32
	mgrA := runtime.NewManager(runtime.Options{
		Config:                 cfgA,
		LocalServices:          svcsA,
		LocalBus:               busA,
		AuthStoreDir:           filepath.Join(t.TempDir(), "auth-a"),
		PeerStatusPollInterval: 50 * time.Millisecond,
		Callbacks: runtime.Callbacks{
			OnPeerServerChanged: func(_ server.PeerHostStatus) {
				peerEventsA.Add(1)
			},
		},
	})
	defer mgrA.Close()
	mgrA.Start(ctx)

	// Start PeerHost on 127.0.0.1:0.
	stA, err := mgrA.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"})
	if err != nil {
		t.Fatalf("SetPeerServerEnabled(true): %v", err)
	}
	if !stA.Running || len(stA.BindStatuses) != 1 || !stA.BindStatuses[0].Active {
		t.Fatalf("unexpected PeerHost status: %+v", stA)
	}

	// Generate pairing invite and validate via re-exported helper.
	pw, err := mgrA.GeneratePairingInvite("", 30*time.Second)
	if err != nil {
		t.Fatalf("GeneratePairingInvite: %v", err)
	}
	if !pw.Active || pw.InviteURI == "" {
		t.Fatalf("expected active pairing window, got %+v", pw)
	}
	parsed, err := runtime.ParseInvite(pw.InviteURI)
	if err != nil {
		t.Fatalf("ParseInvite: %v", err)
	}
	if parsed.Address != stA.BindStatuses[0].Address {
		t.Fatalf("parsed.Address = %q, want %q", parsed.Address, stA.BindStatuses[0].Address)
	}

	// Manager B pairs with Manager A, syncs config, connects over mTLS 1.3.
	cfgB := config.Default()
	cfgB.Roots = []string{t.TempDir()}
	busB := eventbus.New()
	svcsB := app.NewServices(cfgB, busB)
	defer svcsB.Close()

	var hostUpdatesB atomic.Int32
	mgrB := runtime.NewManager(runtime.Options{
		Config:        cfgB,
		LocalServices: svcsB,
		LocalBus:      busB,
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-b"),
		Callbacks: runtime.Callbacks{
			OnHostsChanged: func(_ []runtime.HostSnapshot) {
				hostUpdatesB.Add(1)
			},
		},
	})
	defer mgrB.Close()
	mgrB.Start(ctx)

	pairedHost, err := mgrB.PairPeer(ctx, pw.InviteURI, "Workstation A", nil)
	if err != nil {
		t.Fatalf("PairPeer: %v", err)
	}
	if pairedHost.ID != "workstation-a" || pairedHost.Kind != config.HostKindPeer || !pairedHost.Enabled {
		t.Fatalf("unexpected pairedHost: %+v", pairedHost)
	}
	if pairedHost.CertFingerprint != parsed.Fingerprint {
		t.Fatalf("CertFingerprint = %q, want %q", pairedHost.CertFingerprint, parsed.Fingerprint)
	}
	if strings.Contains(pairedHost.Address, "s=") || strings.Contains(pairedHost.CertFingerprint, "s=") {
		t.Fatalf("secret leaked into HostConfig: %+v", pairedHost)
	}

	// SyncConfig starts connection to Workstation A.
	nextCfgB := cfgB.Clone()
	nextCfgB.Hosts = []config.HostConfig{pairedHost}
	mgrB.SyncConfig(&nextCfgB)

	waitUntil(t, 5*time.Second, "Manager B online with discovered repo", func() bool {
		snap, ok := mgrB.Snapshot(pairedHost.ID)
		return ok && snap.Status == app.HostOnline && len(snap.Repos) == 1 && snap.Repos[0].Path == repoA
	})
	if hostUpdatesB.Load() == 0 {
		t.Fatal("expected OnHostsChanged callback on Manager B")
	}

	// Verify ServicesForHost reads branches and diff from Manager A's repo.
	remoteSvcs := mgrB.ServicesForHost(pairedHost.ID)
	if remoteSvcs == nil {
		t.Fatal("ServicesForHost returned nil for online host")
	}
	branches, err := remoteSvcs.Branch.ListBranches(ctx, repoA)
	if err != nil {
		t.Fatalf("remote ListBranches: %v", err)
	}
	if !slices.ContainsFunc(branches, func(b model.BranchInfo) bool { return b.Name == "feature/runtime" }) {
		t.Fatalf("expected branch feature/runtime in %+v", branches)
	}
	changes, err := remoteSvcs.Diff.ListChanges(ctx, repoA)
	if err != nil {
		t.Fatalf("remote ListChanges: %v", err)
	}
	if !slices.ContainsFunc(changes, func(c model.FileChange) bool { return c.Path == "README.md" }) {
		t.Fatalf("expected README.md change in %+v", changes)
	}
	fileDiff, err := remoteSvcs.Diff.GetFileDiff(ctx, repoA, "README.md", diff.DiffOptions{})
	if err != nil || len(fileDiff.Hunks) == 0 {
		t.Fatalf("remote GetFileDiff: hunks=%d err=%v", len(fileDiff.Hunks), err)
	}

	// Verify RefreshHost and ConnectOneShot work against the Peer host.
	refreshed, err := mgrB.RefreshHost(ctx, pairedHost.ID)
	if err != nil || len(refreshed) != 1 {
		t.Fatalf("RefreshHost: len=%d err=%v", len(refreshed), err)
	}
	oneShotSvcs, oneShotMeta, oneShotClose, err := mgrB.ConnectOneShot(ctx, pairedHost)
	if err != nil {
		t.Fatalf("ConnectOneShot(peer): %v", err)
	}
	if oneShotMeta.ID != pairedHost.ID || oneShotMeta.Kind != app.HostKindPeer {
		t.Fatalf("unexpected oneShotMeta: %+v", oneShotMeta)
	}
	if oneShotRepos, err := oneShotSvcs.Workspace.Discover(ctx); err != nil || len(oneShotRepos) != 1 {
		oneShotClose()
		t.Fatalf("oneShot Discover: %+v err=%v", oneShotRepos, err)
	}
	oneShotClose()

	// Verify Manager A sees the paired trusted client, then revokes it.
	waitUntil(t, 3*time.Second, "Manager A records trusted client", func() bool {
		return len(mgrA.PeerServerStatus().TrustedClients) == 1
	})
	clientFP := mgrA.PeerServerStatus().TrustedClients[0].Fingerprint
	revokedStatus, err := mgrA.RevokePairedClient(clientFP)
	if err != nil {
		t.Fatalf("RevokePairedClient: %v", err)
	}
	if len(revokedStatus.TrustedClients) != 0 {
		t.Fatalf("expected 0 trusted clients after revoke, got %+v", revokedStatus.TrustedClients)
	}

	// Manager B must disconnect cleanly and clear live services.
	waitUntil(t, 5*time.Second, "Manager B disconnects after revocation", func() bool {
		snap, ok := mgrB.Snapshot(pairedHost.ID)
		return ok && snap.Status != app.HostOnline && mgrB.ServicesForHost(pairedHost.ID) == nil
	})

	// CancelPairingInvite & stop PeerHost cleanly.
	_, _ = mgrA.GeneratePairingInvite("", 30*time.Second)
	cancelled := mgrA.CancelPairingInvite()
	if cancelled.Pairing.Active {
		t.Fatal("expected pairing window inactive after CancelPairingInvite")
	}
	stopped, err := mgrA.SetPeerServerEnabled(false, 0, nil)
	if err != nil || stopped.Running {
		t.Fatalf("SetPeerServerEnabled(false): running=%v err=%v", stopped.Running, err)
	}
	if peerEventsA.Load() < 2 {
		t.Fatalf("expected multiple OnPeerServerChanged callbacks, got %d", peerEventsA.Load())
	}
}

func TestMultiHostIsolationAndSyncConfigLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// Spin up a PeerHost serving a real repo so we can test identical path isolation
	// between Local host and Remote host as well as full SyncConfig add/disable/remove lifecycle.
	rootA, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sharedPath := filepath.Join(rootA, "work", "same-path-repo")
	initGitRepo(t, sharedPath)

	cfgA := config.Default()
	cfgA.Roots = []string{rootA}
	svcsA := app.NewServices(cfgA, eventbus.New())
	defer svcsA.Close()

	mgrA := runtime.NewManager(runtime.Options{
		Config:        cfgA,
		LocalServices: svcsA,
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-srv"),
	})
	defer mgrA.Close()
	mgrA.Start(ctx)

	if _, err := mgrA.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"}); err != nil {
		t.Fatalf("start PeerHost A: %v", err)
	}
	pw, err := mgrA.GeneratePairingInvite("", 30*time.Second)
	if err != nil {
		t.Fatalf("GeneratePairingInvite: %v", err)
	}

	cfgB := config.Default()
	cfgB.Roots = []string{t.TempDir()}
	svcsB := app.NewServices(cfgB, eventbus.New())
	defer svcsB.Close()

	mgrB := runtime.NewManager(runtime.Options{
		Config:        cfgB,
		LocalServices: svcsB,
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-cli"),
	})
	defer mgrB.Close()
	mgrB.Start(ctx)

	// Populate local host with a repo that has the EXACT same path as remote host's repo.
	mgrB.SetLocalRepos([]model.RepoSummary{{Path: sharedPath, Name: "local-copy", Branch: "local-branch"}})
	mgrB.SetLocalHealth(map[string]model.HealthStatus{sharedPath: model.HealthWarn})
	mgrB.SetLocalOperations(map[string]model.RepoOperationKind{sharedPath: model.OpRebase})

	hc, err := mgrB.PairPeer(ctx, pw.InviteURI, "Peer Alpha", nil)
	if err != nil {
		t.Fatalf("PairPeer: %v", err)
	}

	// 1. Add host via SyncConfig.
	cfg1 := cfgB.Clone()
	cfg1.Hosts = []config.HostConfig{hc}
	mgrB.SyncConfig(&cfg1)

	if !mgrB.HasRemoteHosts() || !mgrB.IsRemoteHost(hc.ID) || mgrB.IsRemoteHost("") || mgrB.IsRemoteHost(app.LocalHostID) {
		t.Fatal("unexpected HasRemoteHosts/IsRemoteHost state")
	}

	waitUntil(t, 5*time.Second, "Peer Alpha online with repo", func() bool {
		snap, ok := mgrB.Snapshot(hc.ID)
		return ok && snap.Status == app.HostOnline && len(snap.Repos) == 1
	})

	// Verify Local is first, followed by configured host order, and identical paths are isolated.
	snaps := mgrB.Snapshots()
	if len(snaps) != 2 || !snaps[0].IsLocal || snaps[0].Meta.ID != app.LocalHostID || snaps[1].Meta.ID != hc.ID {
		t.Fatalf("unexpected Snapshots order: %+v", snaps)
	}
	if snaps[0].Repos[0].Branch != "local-branch" || snaps[1].Repos[0].Branch != "main" {
		t.Fatalf("identical path state leaked across hosts: local=%+v remote=%+v", snaps[0].Repos, snaps[1].Repos)
	}
	if snaps[0].HealthStatus[sharedPath] != model.HealthWarn || snaps[1].HealthStatus[sharedPath] == model.HealthWarn {
		t.Fatalf("health status leaked across hosts: local=%v remote=%v", snaps[0].HealthStatus, snaps[1].HealthStatus)
	}
	if snaps[0].RepoOperations[sharedPath] != model.OpRebase || snaps[1].RepoOperations[sharedPath] == model.OpRebase {
		t.Fatalf("operations leaked across hosts: local=%v remote=%v", snaps[0].RepoOperations, snaps[1].RepoOperations)
	}

	// Verify immutability of HostSnapshot copies.
	snaps[0].Repos[0].Branch = "mutated"
	snaps[0].HealthStatus[sharedPath] = model.HealthError
	localSnap, _ := mgrB.Snapshot(app.LocalHostID)
	if localSnap.Repos[0].Branch != "local-branch" || localSnap.HealthStatus[sharedPath] != model.HealthWarn {
		t.Fatal("HostSnapshot mutation leaked into Manager internal state")
	}

	// 2. Disable host via SyncConfig -> disconnects and clears repos.
	cfg2 := cfg1.Clone()
	cfg2.Hosts[0].Enabled = false
	mgrB.SyncConfig(&cfg2)

	disabledSnap, ok := mgrB.Snapshot(hc.ID)
	if !ok || disabledSnap.Status != app.HostOffline || mgrB.ServicesForHost(hc.ID) != nil || len(disabledSnap.Repos) != 0 {
		t.Fatalf("expected offline cleared host after disable, got %+v", disabledSnap)
	}

	// 3. Re-enable host via SyncConfig -> reconnects.
	cfg3 := cfg2.Clone()
	cfg3.Hosts[0].Enabled = true
	mgrB.SyncConfig(&cfg3)

	waitUntil(t, 5*time.Second, "Peer Alpha reconnected", func() bool {
		snap, ok := mgrB.Snapshot(hc.ID)
		return ok && snap.Status == app.HostOnline && len(snap.Repos) == 1
	})

	// 4. Remove host via SyncConfig -> unregistered completely.
	cfg4 := cfg3.Clone()
	cfg4.Hosts = nil
	mgrB.SyncConfig(&cfg4)

	if mgrB.HasRemoteHosts() {
		t.Fatal("expected HasRemoteHosts=false after removing all remote hosts")
	}
	if _, ok := mgrB.Snapshot(hc.ID); ok {
		t.Fatal("removed host still returned by Snapshot")
	}
	if len(mgrB.Snapshots()) != 1 || !mgrB.Snapshots()[0].IsLocal {
		t.Fatalf("expected only Local snapshot remaining, got %+v", mgrB.Snapshots())
	}
}

type fakeSSHRunner struct {
	mu             sync.Mutex
	remoteVersion  string
	remoteProtocol int
	handler        *server.Handler
	start          func(context.Context) *ssh.SessionPipe
	runCommands    []string
	startCommands  []string
	wg             sync.WaitGroup
}

func (f *fakeSSHRunner) Run(ctx context.Context, _ string, args []string, _ io.Reader) (ssh.CommandResult, error) {
	if err := ctx.Err(); err != nil {
		return ssh.CommandResult{}, err
	}
	cmd := ""
	if len(args) > 0 {
		cmd = args[len(args)-1]
	}
	f.mu.Lock()
	f.runCommands = append(f.runCommands, cmd)
	ver := f.remoteVersion
	proto := f.remoteProtocol
	f.mu.Unlock()

	switch {
	case strings.Contains(cmd, "uname -sm"):
		return ssh.CommandResult{Stdout: []byte("Linux x86_64\n")}, nil
	case strings.Contains(cmd, "command -v grove") || strings.Contains(cmd, "grove.sock"):
		return ssh.CommandResult{Stdout: []byte("BIN:/usr/local/bin/grove\n")}, nil
	case strings.Contains(cmd, "--protocol-info"):
		payload, _ := json.Marshal(rpc.ProtocolInfo{
			Version:         ver,
			ProtocolVersion: proto,
		})
		return ssh.CommandResult{Stdout: payload}, nil
	default:
		return ssh.CommandResult{}, nil
	}
}

func (f *fakeSSHRunner) Start(ctx context.Context, _ string, args []string) (*ssh.SessionPipe, error) {
	if f.start != nil {
		return f.start(ctx), nil
	}
	cmd := ""
	if len(args) > 0 {
		cmd = args[len(args)-1]
	}
	f.mu.Lock()
	f.startCommands = append(f.startCommands, cmd)
	h := f.handler
	f.mu.Unlock()

	cClient, cServer := net.Pipe()
	serveCtx, cancelServe := context.WithCancel(ctx)
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		_ = h.ServeConn(serveCtx, cServer)
	}()
	stop := func() error {
		cancelServe()
		_ = cServer.Close()
		return nil
	}
	return ssh.NewSessionPipe(cClient, cClient, strings.NewReader(""), stop, stop), nil
}

func (f *fakeSSHRunner) wait() {
	f.wg.Wait()
}

type mockSSHPrompter struct {
	mu              sync.Mutex
	startCalls      int
	upgradeCalls    int
	uploadCalls     int
	startDecision   ssh.StartConsentDecision
	upgradeDecision ssh.UpgradeDecision
	uploadAllowed   bool
}

func (p *mockSSHPrompter) ConfirmUpload(_ context.Context, _ ssh.UploadConsentRequest) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.uploadCalls++
	return p.uploadAllowed, nil
}

func (p *mockSSHPrompter) ConfirmStart(_ context.Context, _ ssh.StartConsentRequest) (ssh.StartConsentDecision, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startCalls++
	return p.startDecision, nil
}

func (p *mockSSHPrompter) ConfirmUpgrade(_ context.Context, _ ssh.UpgradeConsentRequest) (ssh.UpgradeDecision, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.upgradeCalls++
	return p.upgradeDecision, nil
}

func TestSSHFlowProbeConsentPersistUpgradeAndOneShot(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	remoteRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remoteRepo := filepath.Join(remoteRoot, "srv", "linux-repo")
	initGitRepo(t, remoteRepo)

	remoteCfg := config.Default()
	remoteCfg.Roots = []string{remoteRoot}
	h, err := server.NewHandler(server.Config{
		AppConfig:   remoteCfg,
		LockedRoots: false,
		ServerName:  "linux-build-01",
		Version:     "0.5.0",
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	defer h.Close()

	runner := &fakeSSHRunner{
		remoteVersion:  "0.5.0",
		remoteProtocol: rpc.ProtocolVersion,
		handler:        h,
	}
	defer runner.wait()

	sshHost := config.HostConfig{
		ID:             "linux-build-01",
		Name:           "Linux Build 01",
		Kind:           config.HostKindSSH,
		Enabled:        true,
		SSHTarget:      "dev@linux-build-01",
		Roots:          []string{remoteRoot},
		AllowAutoStart: false,
	}

	// 1. ConnectOneShot MUST fail closed when SSHConsent is nil and AllowAutoStart is false.
	nonInteractiveMgr := runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		ClientVersion: "0.5.0",
		BootstrapperFactory: func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: runner}
		},
	})
	defer nonInteractiveMgr.Close()

	if _, _, _, err := nonInteractiveMgr.ConnectOneShot(ctx, sshHost); !errors.Is(err, ssh.ErrConsentRequired) {
		t.Fatalf("ConnectOneShot(nil SSHConsent) = %v, want ssh.ErrConsentRequired", err)
	}
	if len(runner.startCommands) != 0 {
		t.Fatalf("fail-closed ConnectOneShot must not start remote process, starts=%v", runner.startCommands)
	}

	// 2. Read-only ProbeSSH: zero starts, returns valid ProbeResult and PlanStartStdio.
	probe, plan, err := nonInteractiveMgr.ProbeSSH(ctx, sshHost)
	if err != nil {
		t.Fatalf("ProbeSSH: %v", err)
	}
	if probe.OS != "linux" || probe.Arch != "amd64" || plan.Action != ssh.PlanStartStdio || !plan.NeedsStartConsent {
		t.Fatalf("unexpected ProbeSSH result: probe=%+v plan=%+v", probe, plan)
	}
	if len(runner.startCommands) != 0 {
		t.Fatalf("ProbeSSH must be strictly read-only, starts=%v", runner.startCommands)
	}

	// 3. Interactive Manager with SSHConsent returning Remember=true triggers OnPersistAutoStart.
	prompter := &mockSSHPrompter{
		startDecision:   ssh.StartConsentDecision{Allowed: true, Remember: true},
		upgradeDecision: ssh.UpgradeDecisionContinueOld,
	}
	persistedCh := make(chan string, 2)
	cfg := config.Default()
	cfg.Hosts = []config.HostConfig{sshHost}

	mgr := runtime.NewManager(runtime.Options{
		Config:        cfg,
		ClientVersion: "0.5.0",
		Callbacks: runtime.Callbacks{
			SSHConsent: prompter,
			OnPersistAutoStart: func(hostID string) {
				persistedCh <- hostID
			},
		},
		BootstrapperFactory: func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: runner}
		},
	})
	defer mgr.Close()
	mgr.Start(ctx)

	select {
	case gotID := <-persistedCh:
		if gotID != sshHost.ID {
			t.Fatalf("OnPersistAutoStart got %q, want %q", gotID, sshHost.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for OnPersistAutoStart")
	}

	waitUntil(t, 5*time.Second, "SSH host online with discovered repo", func() bool {
		snap, ok := mgr.Snapshot(sshHost.ID)
		return ok && snap.Status == app.HostOnline && len(snap.Repos) == 1 && snap.Repos[0].Path == remoteRepo
	})

	prompter.mu.Lock()
	startCalls := prompter.startCalls
	prompter.mu.Unlock()
	if startCalls != 1 {
		t.Fatalf("expected 1 ConfirmStart call, got %d", startCalls)
	}
	updatedCfg, ok := mgr.HostConfig(sshHost.ID)
	if !ok || !updatedCfg.AllowAutoStart {
		t.Fatalf("expected AllowAutoStart persisted in Manager config, got %+v", updatedCfg)
	}

	// 4. UpgradeHost forces a fresh SSH probe/upgrade flow (simulate older remote binary 0.4.0 < 0.5.0).
	runner.mu.Lock()
	runner.remoteVersion = "0.4.0"
	runner.mu.Unlock()

	upgradeCtx, cancelUpgrade := context.WithCancel(ctx)
	err = mgr.UpgradeHost(upgradeCtx, sshHost.ID)
	cancelUpgrade()
	if err != nil {
		t.Fatalf("UpgradeHost: %v", err)
	}
	prompter.mu.Lock()
	upgradeCalls := prompter.upgradeCalls
	prompter.mu.Unlock()
	if upgradeCalls != 1 {
		t.Fatalf("expected 1 ConfirmUpgrade call during UpgradeHost, got %d", upgradeCalls)
	}
	upgraded := mgr.ServicesForHost(sshHost.ID)
	if upgraded == nil {
		t.Fatal("expected live ServicesForHost after UpgradeHost")
	}
	if _, err := upgraded.Workspace.ScanAll(ctx); err != nil {
		t.Fatalf("scan after upgrade context canceled: %v", err)
	}

	// 5. ConnectOneShot succeeds with AllowAutoStart=true when remote binary is compatible.
	runner.mu.Lock()
	runner.remoteVersion = "0.5.0"
	runner.mu.Unlock()

	autoHost := sshHost
	autoHost.AllowAutoStart = true
	dialCtx, cancelDial := context.WithCancel(ctx)
	svcs, meta, cleanup, err := nonInteractiveMgr.ConnectOneShot(dialCtx, autoHost)
	cancelDial()
	if err != nil {
		t.Fatalf("ConnectOneShot(ssh, AllowAutoStart=true): %v", err)
	}
	defer cleanup()
	if meta.Kind != app.HostKindSSH || meta.ID != sshHost.ID {
		t.Fatalf("unexpected SSH one-shot meta: %+v", meta)
	}
	repos, err := svcs.Workspace.Discover(ctx)
	if err != nil || len(repos) != 1 || repos[0].Path != remoteRepo {
		t.Fatalf("SSH one-shot Discover: %+v err=%v", repos, err)
	}
}

func TestHelpersRescanAndCleanCloseNoLeaks(t *testing.T) {
	// GenerateHostID
	existing := []config.HostConfig{
		{ID: "win-box"},
		{ID: "win-box-2"},
	}
	if got := runtime.GenerateHostID("Win Box!", existing); got != "win-box-3" {
		t.Fatalf("GenerateHostID collision = %q, want win-box-3", got)
	}
	if got := runtime.GenerateHostID("local", nil); got != "remote-host" {
		t.Fatalf("GenerateHostID(local) = %q, want remote-host", got)
	}
	if got := runtime.GenerateHostID("   ", nil); got != "remote-host" {
		t.Fatalf("GenerateHostID(blank) = %q, want remote-host", got)
	}
	if got := runtime.GenerateHostID("My MacBook Pro", nil); got != "my-macbook-pro" {
		t.Fatalf("GenerateHostID = %q, want my-macbook-pro", got)
	}

	// ListenAddrMatchesIP
	cases := []struct {
		entry, ip string
		want      bool
	}{
		{"192.168.1.5", "192.168.1.5", true},
		{"192.168.1.5:29418", "192.168.1.5", true},
		{"192.168.1.5:30000", "192.168.1.5", true},
		{"[::1]:29418", "::1", true},
		{"[::1]", "::1", true},
		{"::1", "::1", true},
		{"0.0.0.0:29418", "192.168.1.5", false},
		{"192.168.1.6:29418", "192.168.1.5", false},
		{"", "192.168.1.5", false},
	}
	for _, tc := range cases {
		if got := runtime.ListenAddrMatchesIP(tc.entry, tc.ip, config.DefaultRemoteServerPort); got != tc.want {
			t.Errorf("ListenAddrMatchesIP(%q, %q) = %v, want %v", tc.entry, tc.ip, got, tc.want)
		}
	}

	// FormatHostIDOrLocal, LocalHostDisplayName, ValidateSSHHostConfig
	if got := runtime.FormatHostIDOrLocal(""); got != app.LocalHostID {
		t.Fatalf("FormatHostIDOrLocal('') = %q, want %q", got, app.LocalHostID)
	}
	if got := runtime.FormatHostIDOrLocal("prod-1"); got != "prod-1" {
		t.Fatalf("FormatHostIDOrLocal('prod-1') = %q", got)
	}
	if runtime.LocalHostDisplayName() == "" {
		t.Fatal("LocalHostDisplayName returned empty string")
	}
	if err := runtime.ValidateSSHHostConfig(config.HostConfig{SSHTarget: "-oProxyCommand=evil"}); err == nil {
		t.Fatal("expected ValidateSSHHostConfig to reject leading '-' target")
	}
	if err := runtime.ValidateSSHHostConfig(config.HostConfig{SSHTarget: "dev@build-01"}); err != nil {
		t.Fatalf("ValidateSSHHostConfig valid target failed: %v", err)
	}

	// RescanInterfaces & clean Close() with zero goroutine leaks / idempotent concurrent Close.
	baseline := goruntime.NumGoroutine()

	mgr := runtime.NewManager(runtime.Options{
		Config:                 config.Default(),
		AuthStoreDir:           filepath.Join(t.TempDir(), "auth-leak"),
		PeerStatusPollInterval: 30 * time.Millisecond,
	})
	ifaces, err := mgr.RescanInterfaces()
	if err != nil {
		t.Fatalf("RescanInterfaces: %v", err)
	}
	_ = ifaces

	mgr.Start(t.Context())
	if _, err := mgr.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"}); err != nil {
		t.Fatalf("SetPeerServerEnabled: %v", err)
	}

	// Concurrent idempotent Close calls must not race or panic.
	var closeWG sync.WaitGroup
	for range 4 {
		closeWG.Add(1)
		go func() {
			defer closeWG.Done()
			mgr.Close()
		}()
	}
	closeWG.Wait()

	// Allow runtime scheduler a short window to reclaim exited goroutines.
	waitUntil(t, 2*time.Second, "goroutines return to baseline after Close", func() bool {
		return goruntime.NumGoroutine() <= baseline+2
	})
}

func addBareOrigin(t *testing.T, repoDir string) {
	t.Helper()
	bareDir := filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(filepath.Join(bareDir, "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bareDir, "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, bareDir, "HEAD", "ref: refs/heads/main\n")
	writeTestFile(t, bareDir, "config", "[core]\n\trepositoryformatversion = 0\n\tbare = true\n")
	gitCfgPath := filepath.Join(repoDir, ".git", "config")
	raw, err := os.ReadFile(gitCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, []byte("\n[remote \"origin\"]\n\turl = "+bareDir+"\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n")...)
	if err := os.WriteFile(gitCfgPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFetchHostVisibilityFilteringAndSyncConfigNoReconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	rootA, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keepRepo := filepath.Join(rootA, "group-a", "keep-repo")
	hiddenRepo := filepath.Join(rootA, "group-a", "hidden-repo")
	hiddenGroupRepo := filepath.Join(rootA, "group-b", "hidden-group-repo")
	hiddenPathDir := filepath.Join(rootA, "group-c", "secret-dir")
	hiddenPathRepo := filepath.Join(hiddenPathDir, "hidden-path-repo")

	for _, dir := range []string{keepRepo, hiddenRepo, hiddenGroupRepo, hiddenPathRepo} {
		initGitRepo(t, dir)
		addBareOrigin(t, dir)
	}

	cfgA := config.Default()
	cfgA.Roots = []string{rootA}
	svcsA := app.NewServices(cfgA, eventbus.New())
	defer svcsA.Close()

	mgrA := runtime.NewManager(runtime.Options{
		Config:        cfgA,
		LocalServices: svcsA,
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-srv"),
	})
	defer mgrA.Close()
	mgrA.Start(ctx)

	if _, err := mgrA.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"}); err != nil {
		t.Fatalf("SetPeerServerEnabled: %v", err)
	}
	pw, err := mgrA.GeneratePairingInvite("", 30*time.Second)
	if err != nil {
		t.Fatalf("GeneratePairingInvite: %v", err)
	}

	localRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	localKeep := filepath.Join(localRoot, "local-a", "local-keep")
	localHidden := filepath.Join(localRoot, "local-b", "local-hidden")
	for _, dir := range []string{localKeep, localHidden} {
		initGitRepo(t, dir)
		addBareOrigin(t, dir)
	}

	cfgB := config.Default()
	cfgB.Roots = []string{localRoot}
	// Configure local visibility filter in Manager config while workspace service itself sees both repos
	// to test FetchHost's Discover fallback filtering.
	svcsCfg := cfgB.Clone()
	svcsB := app.NewServices(&svcsCfg, eventbus.New())
	defer svcsB.Close()
	cfgB.Groups.HiddenDirs = []string{"local-b"}

	mgrB := runtime.NewManager(runtime.Options{
		Config:        cfgB,
		LocalServices: svcsB,
		AuthStoreDir:  filepath.Join(t.TempDir(), "auth-cli"),
	})
	defer mgrB.Close()
	mgrB.Start(ctx)

	// Verify Discover fallback filters hidden repos on local host.
	localRes, err := mgrB.FetchHost(ctx, app.LocalHostID)
	if err != nil {
		t.Fatalf("local FetchHost(Discover fallback): %v", err)
	}
	if len(localRes.Items) != 1 || localRes.Items[0].RepoPath != localKeep {
		t.Fatalf("local FetchHost items = %+v, want only %q", localRes.Items, localKeep)
	}

	hc, err := mgrB.PairPeer(ctx, pw.InviteURI, "Filter Peer", nil)
	if err != nil {
		t.Fatalf("PairPeer: %v", err)
	}
	hc.HiddenRepos = []string{hiddenRepo}
	hc.HiddenDirs = []string{"group-b", hiddenPathDir}

	cfg1 := cfgB.Clone()
	cfg1.Hosts = []config.HostConfig{hc}
	mgrB.SyncConfig(&cfg1)

	waitUntil(t, 5*time.Second, "Filter Peer online with 4 repos", func() bool {
		snap, ok := mgrB.Snapshot(hc.ID)
		return ok && snap.Status == app.HostOnline && len(snap.Repos) == 4
	})

	// FetchHost must skip HiddenRepos, group-name HiddenDirs, and path-prefix HiddenDirs.
	res, err := mgrB.FetchHost(ctx, hc.ID)
	if err != nil {
		t.Fatalf("remote FetchHost: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].RepoPath != keepRepo {
		t.Fatalf("remote FetchHost items = %+v, want only %q", res.Items, keepRepo)
	}

	// Updating only HiddenRepos/HiddenDirs/PinnedRepos/CollapsedGroups via SyncConfig must NOT reconnect.
	prevSvcs := mgrB.ServicesForHost(hc.ID)
	if prevSvcs == nil {
		t.Fatal("expected live ServicesForHost before SyncConfig")
	}
	cfg2 := cfg1.Clone()
	cfg2.Hosts[0].HiddenRepos = []string{hiddenRepo, keepRepo}
	cfg2.Hosts[0].PinnedRepos = []string{keepRepo}
	cfg2.Hosts[0].CollapsedGroups = []string{"group-a"}
	mgrB.SyncConfig(&cfg2)

	if curSvcs := mgrB.ServicesForHost(hc.ID); curSvcs != prevSvcs {
		t.Fatal("SyncConfig reconnected host when only visibility/pin/collapse metadata changed")
	}
	gotHC, ok := mgrB.HostConfig(hc.ID)
	if !ok {
		t.Fatal("HostConfig missing after SyncConfig")
	}
	if !slices.Equal(gotHC.HiddenRepos, cfg2.Hosts[0].HiddenRepos) ||
		!slices.Equal(gotHC.HiddenDirs, cfg2.Hosts[0].HiddenDirs) ||
		!slices.Equal(gotHC.PinnedRepos, cfg2.Hosts[0].PinnedRepos) ||
		!slices.Equal(gotHC.CollapsedGroups, cfg2.Hosts[0].CollapsedGroups) {
		t.Fatalf("HostConfig metadata not updated: %+v", gotHC)
	}
	// Mutating cloned slices must not leak into Manager config.
	gotHC.HiddenRepos[0] = "mutated"
	gotHC.PinnedRepos[0] = "mutated"
	gotHC.CollapsedGroups[0] = "mutated"
	againHC, _ := mgrB.HostConfig(hc.ID)
	if againHC.HiddenRepos[0] == "mutated" || againHC.PinnedRepos[0] == "mutated" || againHC.CollapsedGroups[0] == "mutated" {
		t.Fatal("cloneHostConfig leaked slice mutation into Manager")
	}

	// When all repos on the host are hidden, FetchHost returns empty result without calling BatchFetch.
	emptyRes, err := mgrB.FetchHost(ctx, hc.ID)
	if err != nil {
		t.Fatalf("FetchHost(all hidden): %v", err)
	}
	if emptyRes.Operation != "fetch" || len(emptyRes.Items) != 0 || emptyRes.Succeeded != 0 || emptyRes.Failed != 0 {
		t.Fatalf("FetchHost(all hidden) = %+v, want empty fetch result", emptyRes)
	}
}

func sshTestManager(t *testing.T, factory func() *ssh.Bootstrapper) (*runtime.Manager, config.HostConfig) {
	t.Helper()
	hc := config.HostConfig{ID: "linux", Kind: config.HostKindSSH, Enabled: true, SSHTarget: "linux", AllowAutoStart: true}
	cfg := config.Default()
	cfg.Hosts = []config.HostConfig{hc}
	mgr := runtime.NewManager(runtime.Options{Config: cfg, ClientVersion: "0.5.0", BootstrapperFactory: factory})
	t.Cleanup(mgr.Close)
	return mgr, hc
}

func sshTestPipe(ctx context.Context, hello func(), wait func() error) *ssh.SessionPipe {
	local, remote := net.Pipe()
	mux := rpc.NewMux()
	mux.Handle(rpc.MethodSessionHello, func(context.Context, *rpc.Request) (any, error) {
		hello()
		return rpc.HelloResponse{ProtocolVersion: rpc.ProtocolVersion}, nil
	})
	mux.Handle(server.MethodWorkspaceScanAll, func(context.Context, *rpc.Request) (any, error) {
		return []model.RepoSummary{}, nil
	})
	conn := rpc.NewConn(remote, rpc.WithMux(mux))
	context.AfterFunc(ctx, func() { _ = conn.Close() })
	return ssh.NewSessionPipe(local, local, nil, wait, conn.Close)
}

func TestDisconnectDoesNotOverwriteReconnect(t *testing.T) {
	closing, release, disconnected := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var starts atomic.Int32
	runner := &fakeSSHRunner{remoteVersion: "0.5.0", remoteProtocol: rpc.ProtocolVersion}
	runner.start = func(ctx context.Context) *ssh.SessionPipe {
		first := starts.Add(1) == 1
		return sshTestPipe(ctx, func() {}, func() error {
			if first {
				close(closing)
				<-release
			}
			return nil
		})
	}
	mgr, hc := sshTestManager(t, func() *ssh.Bootstrapper { return &ssh.Bootstrapper{Runner: runner} })
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	if err := mgr.UpgradeHost(t.Context(), hc.ID); err != nil {
		t.Fatal(err)
	}
	old := mgr.ServicesForHost(hc.ID)
	go func() {
		mgr.DisconnectHost(hc.ID)
		close(disconnected)
	}()
	select {
	case <-closing:
	case <-time.After(2 * time.Second):
		t.Fatal("old session did not enter Close")
	}
	mgr.ReconnectHost(hc.ID)
	waitUntil(t, 2*time.Second, "new session online", func() bool {
		svc := mgr.ServicesForHost(hc.ID)
		return svc != nil && svc != old
	})
	live := mgr.ServicesForHost(hc.ID)
	unblock()
	<-disconnected
	snap, ok := mgr.Snapshot(hc.ID)
	if !ok || snap.Status != app.HostOnline || mgr.ServicesForHost(hc.ID) != live {
		t.Fatalf("stale disconnect overwrote new session: %+v", snap)
	}
	if _, err := live.Workspace.ScanAll(t.Context()); err != nil {
		t.Fatalf("new session unusable: %v", err)
	}
}

// Cancel on the first handoff check after the server has answered Hello.
type handoffContext struct {
	context.Context
	hello  atomic.Bool
	cancel context.CancelFunc
}

func (c *handoffContext) Err() error {
	if c.hello.Load() {
		c.cancel()
	}
	return c.Context.Err()
}

func TestSSHCancelAtHandoff(t *testing.T) {
	for _, path := range []string{"upgrade", "one-shot"} {
		t.Run(path, func(t *testing.T) {
			base, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx := &handoffContext{Context: base, cancel: cancel}
			var reaped atomic.Bool
			runner := &fakeSSHRunner{remoteVersion: "0.5.0", remoteProtocol: rpc.ProtocolVersion}
			runner.start = func(startCtx context.Context) *ssh.SessionPipe {
				return sshTestPipe(startCtx, func() { ctx.hello.Store(true) }, func() error {
					reaped.Store(true)
					return nil
				})
			}
			mgr, hc := sshTestManager(t, func() *ssh.Bootstrapper { return &ssh.Bootstrapper{Runner: runner} })
			var err error
			if path == "upgrade" {
				err = mgr.UpgradeHost(ctx, hc.ID)
			} else {
				var svc *app.Services
				var cleanup func()
				svc, _, cleanup, err = mgr.ConnectOneShot(ctx, hc)
				if cleanup != nil {
					defer cleanup()
				}
				if svc != nil || cleanup != nil {
					t.Fatal("returned a canceled session")
				}
			}
			snap, _ := mgr.Snapshot(hc.ID)
			if !errors.Is(err, context.Canceled) || !reaped.Load() || snap.Status == app.HostOnline || mgr.ServicesForHost(hc.ID) != nil {
				t.Fatalf("handoff: err=%v reaped=%t status=%s", err, reaped.Load(), snap.Status)
			}
		})
	}
}

func TestHostSnapshotIsDisabledIndependentOfStatus(t *testing.T) {
	directDisabled := runtime.HostSnapshot{
		Meta:   app.HostMeta{ID: "dev", Kind: app.HostKindSSH},
		Config: config.HostConfig{ID: "dev", Kind: config.HostKindSSH, Enabled: false},
		Status: app.HostOnline,
	}
	if !directDisabled.IsDisabled() {
		t.Fatal("expected disabled direct host to report IsDisabled regardless of Status")
	}
	localSnap := runtime.HostSnapshot{IsLocal: true, Meta: app.HostMeta{ID: app.LocalHostID}}
	if localSnap.IsDisabled() {
		t.Fatal("local snapshot must not report IsDisabled")
	}
	relaySnap := runtime.HostSnapshot{
		Meta:   app.HostMeta{ID: runtime.RelayHostID("mac", "dev"), RelayParentID: "mac"},
		Status: app.HostOffline,
	}
	if relaySnap.IsDisabled() {
		t.Fatal("relayed host snapshot must not report IsDisabled")
	}
	emptyCfgSnap := runtime.HostSnapshot{
		Meta:   app.HostMeta{ID: "dev"},
		Status: app.HostOffline,
	}
	if emptyCfgSnap.IsDisabled() {
		t.Fatal("snapshot with empty Config.ID must not report IsDisabled")
	}
}

func TestUpgradeHostDisabledAndConcurrentDisable(t *testing.T) {
	t.Run("already-disabled", func(t *testing.T) {
		var starts atomic.Int32
		runner := &fakeSSHRunner{remoteVersion: "0.7.0", remoteProtocol: rpc.ProtocolVersion}
		runner.start = func(ctx context.Context) *ssh.SessionPipe {
			starts.Add(1)
			return sshTestPipe(ctx, func() {}, func() error { return nil })
		}
		mgr, hc := sshTestManager(t, func() *ssh.Bootstrapper { return &ssh.Bootstrapper{Runner: runner} })
		disabledCfg := config.Default()
		hc.Enabled = false
		disabledCfg.Hosts = []config.HostConfig{hc}
		mgr.SyncConfig(disabledCfg)

		err := mgr.UpgradeHost(t.Context(), hc.ID)
		if err == nil || !strings.Contains(err.Error(), "disabled") {
			t.Fatalf("UpgradeHost(disabled) = %v, want disabled error", err)
		}
		if starts.Load() != 0 || mgr.ServicesForHost(hc.ID) != nil {
			t.Fatalf("disabled UpgradeHost started SSH or left live services: starts=%d live=%v", starts.Load(), mgr.ServicesForHost(hc.ID) != nil)
		}
	})

	t.Run("disabled-during-connect", func(t *testing.T) {
		enteredHello, releaseHello := make(chan struct{}), make(chan struct{})
		var reaped atomic.Bool
		runner := &fakeSSHRunner{remoteVersion: "0.7.0", remoteProtocol: rpc.ProtocolVersion}
		runner.start = func(ctx context.Context) *ssh.SessionPipe {
			return sshTestPipe(ctx, func() {
				select {
				case <-enteredHello:
				default:
					close(enteredHello)
				}
				<-releaseHello
			}, func() error {
				reaped.Store(true)
				return nil
			})
		}
		mgr, hc := sshTestManager(t, func() *ssh.Bootstrapper { return &ssh.Bootstrapper{Runner: runner} })
		unblock := sync.OnceFunc(func() { close(releaseHello) })
		defer unblock()

		done := make(chan error, 1)
		go func() {
			done <- mgr.UpgradeHost(t.Context(), hc.ID)
		}()

		select {
		case <-enteredHello:
		case <-time.After(3 * time.Second):
			t.Fatal("UpgradeHost did not reach SSH Hello")
		}

		disabledCfg := config.Default()
		hcDisabled := hc
		hcDisabled.Enabled = false
		disabledCfg.Hosts = []config.HostConfig{hcDisabled}
		mgr.SyncConfig(disabledCfg)
		unblock()

		select {
		case err := <-done:
			if err == nil {
				t.Fatal("UpgradeHost succeeded after concurrent disable")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("UpgradeHost did not finish after concurrent disable")
		}

		snap, ok := mgr.Snapshot(hc.ID)
		if !ok || !snap.IsDisabled() || snap.Status != app.HostOffline || mgr.ServicesForHost(hc.ID) != nil || !reaped.Load() {
			t.Fatalf("concurrent disable leaked upgraded session: ok=%v snap=%+v live=%v reaped=%v",
				ok, snap, mgr.ServicesForHost(hc.ID) != nil, reaped.Load())
		}
	})

	t.Run("disabled-while-old-session-closes", func(t *testing.T) {
		closing, releaseClose := make(chan struct{}), make(chan struct{})
		var starts atomic.Int32
		runner := &fakeSSHRunner{remoteVersion: "0.7.0", remoteProtocol: rpc.ProtocolVersion}
		runner.start = func(ctx context.Context) *ssh.SessionPipe {
			first := starts.Add(1) == 1
			return sshTestPipe(ctx, func() {}, func() error {
				if first {
					select {
					case <-closing:
					default:
						close(closing)
					}
					<-releaseClose
				}
				return nil
			})
		}
		mgr, hc := sshTestManager(t, func() *ssh.Bootstrapper { return &ssh.Bootstrapper{Runner: runner} })
		unblock := sync.OnceFunc(func() { close(releaseClose) })
		defer unblock()

		if err := mgr.UpgradeHost(t.Context(), hc.ID); err != nil {
			t.Fatalf("initial UpgradeHost: %v", err)
		}
		runner.mu.Lock()
		runsBefore := len(runner.runCommands)
		runner.mu.Unlock()

		done := make(chan error, 1)
		go func() {
			done <- mgr.UpgradeHost(t.Context(), hc.ID)
		}()

		select {
		case <-closing:
		case <-time.After(3 * time.Second):
			t.Fatal("second UpgradeHost did not start closing old session")
		}

		// Disable while old session Close() is blocked, then release Close().
		disabledCfg := config.Default()
		hcDisabled := hc
		hcDisabled.Enabled = false
		disabledCfg.Hosts = []config.HostConfig{hcDisabled}
		mgr.SyncConfig(disabledCfg)
		unblock()

		select {
		case err := <-done:
			if err == nil {
				t.Fatal("UpgradeHost succeeded after disable during old session close")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("UpgradeHost did not finish after releasing old session close")
		}

		runner.mu.Lock()
		runsAfter := len(runner.runCommands)
		runner.mu.Unlock()
		if runsAfter != runsBefore || starts.Load() != 1 || mgr.ServicesForHost(hc.ID) != nil {
			t.Fatalf("UpgradeHost invoked SSH after disable during old session close: runs=%d->%d starts=%d live=%v",
				runsBefore, runsAfter, starts.Load(), mgr.ServicesForHost(hc.ID) != nil)
		}
	})

	t.Run("caller-canceled-while-old-session-closes", func(t *testing.T) {
		closing, releaseClose := make(chan struct{}), make(chan struct{})
		var starts atomic.Int32
		runner := &fakeSSHRunner{remoteVersion: "0.7.0", remoteProtocol: rpc.ProtocolVersion}
		runner.start = func(ctx context.Context) *ssh.SessionPipe {
			first := starts.Add(1) == 1
			return sshTestPipe(ctx, func() {}, func() error {
				if first {
					select {
					case <-closing:
					default:
						close(closing)
					}
					<-releaseClose
				}
				return nil
			})
		}
		mgr, hc := sshTestManager(t, func() *ssh.Bootstrapper { return &ssh.Bootstrapper{Runner: runner} })
		unblock := sync.OnceFunc(func() { close(releaseClose) })
		defer unblock()

		// Already-canceled caller must fail before stopping an active session.
		if err := mgr.UpgradeHost(t.Context(), hc.ID); err != nil {
			t.Fatalf("initial UpgradeHost: %v", err)
		}
		initialSvc := mgr.ServicesForHost(hc.ID)
		canceledCtx, cancelNow := context.WithCancel(t.Context())
		cancelNow()
		if err := mgr.UpgradeHost(canceledCtx, hc.ID); !errors.Is(err, context.Canceled) {
			t.Fatalf("pre-canceled UpgradeHost = %v, want context.Canceled", err)
		}
		if mgr.ServicesForHost(hc.ID) != initialSvc {
			t.Fatal("pre-canceled UpgradeHost tore down healthy session")
		}

		runner.mu.Lock()
		runsBefore := len(runner.runCommands)
		runner.mu.Unlock()

		// Cancel ONLY the caller's request while old session Close() is blocked (host stays enabled).
		reqCtx, cancelReq := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- mgr.UpgradeHost(reqCtx, hc.ID)
		}()

		select {
		case <-closing:
		case <-time.After(3 * time.Second):
			t.Fatal("second UpgradeHost did not start closing old session")
		}

		cancelReq()
		unblock()

		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("caller-canceled UpgradeHost = %v, want context.Canceled", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("caller-canceled UpgradeHost did not return")
		}

		runner.mu.Lock()
		runsAfter := len(runner.runCommands)
		runner.mu.Unlock()
		snap, ok := mgr.Snapshot(hc.ID)
		if !ok || snap.Status != app.HostError || snap.LastError == "" || mgr.ServicesForHost(hc.ID) != nil {
			t.Fatalf("caller-canceled UpgradeHost left invalid host state: ok=%v status=%s err=%q live=%v",
				ok, snap.Status, snap.LastError, mgr.ServicesForHost(hc.ID) != nil)
		}
		if runsAfter != runsBefore || starts.Load() != 1 {
			t.Fatalf("caller-canceled UpgradeHost still probed/started SSH: runs=%d->%d starts=%d",
				runsBefore, runsAfter, starts.Load())
		}

		// Subsequent manual ReconnectHost must recover back to HostOnline.
		mgr.ReconnectHost(hc.ID)
		waitUntil(t, 3*time.Second, "manual reconnect recovers after canceled upgrade", func() bool {
			s, ok := mgr.Snapshot(hc.ID)
			return ok && s.Status == app.HostOnline && mgr.ServicesForHost(hc.ID) != nil
		})
	})
}

func TestConnectOneShotRejectsDisabledHost(t *testing.T) {
	var starts atomic.Int32
	runner := &fakeSSHRunner{remoteVersion: "0.7.0", remoteProtocol: rpc.ProtocolVersion}
	runner.start = func(ctx context.Context) *ssh.SessionPipe {
		starts.Add(1)
		return sshTestPipe(ctx, func() {}, func() error { return nil })
	}
	mgr := runtime.NewManager(runtime.Options{
		Config:        config.Default(),
		ClientVersion: "0.7.0",
		BootstrapperFactory: func() *ssh.Bootstrapper {
			return &ssh.Bootstrapper{Runner: runner}
		},
	})
	defer mgr.Close()

	disabledSSH := config.HostConfig{
		ID:             "dev",
		Kind:           config.HostKindSSH,
		Enabled:        false,
		SSHTarget:      "dev@linux-dev",
		AllowAutoStart: true,
	}
	if _, _, _, err := mgr.ConnectOneShot(t.Context(), disabledSSH); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("ConnectOneShot(disabled SSH) = %v, want disabled error", err)
	}
	if starts.Load() != 0 {
		t.Fatalf("ConnectOneShot(disabled SSH) started %d processes", starts.Load())
	}

	disabledPeer := config.HostConfig{
		ID:              "mac-peer",
		Kind:            config.HostKindPeer,
		Enabled:         false,
		Address:         "127.0.0.1:29418",
		CertFingerprint: "sha256:" + strings.Repeat("aa", 32),
	}
	if _, _, _, err := mgr.ConnectOneShot(t.Context(), disabledPeer); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("ConnectOneShot(disabled Peer) = %v, want disabled error", err)
	}
}
