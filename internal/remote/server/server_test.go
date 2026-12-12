package server_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

func seedGitRepo(t *testing.T, repoDir string) {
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
	writeTestFile(t, repoDir, ".git/config", "[core]\n\trepositoryformatversion = 0\n\tbare = false\n[user]\n\tname = Grove Test\n\temail = grove@example.invalid\n")
	writeTestFile(t, repoDir, "README.md", "hello\n")

	cfg := config.Default()
	cfg.Roots = []string{filepath.Dir(repoDir)}
	svc := app.NewServices(cfg, eventbus.New())
	defer svc.Close()
	if err := svc.Diff.StageFiles(t.Context(), repoDir, []string{"README.md"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Diff.Commit(t.Context(), repoDir, diff.CommitOptions{Message: "init"}); err != nil {
		t.Fatal(err)
	}
}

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

func startPipeHandler(t *testing.T, cfg server.Config) (*rpc.Conn, *server.Handler) {
	t.Helper()
	h, err := server.NewHandler(cfg)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	c1, c2 := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = h.ServeConn(t.Context(), c2)
	}()
	conn := rpc.NewConn(c1)
	t.Cleanup(func() {
		_ = conn.Close()
		_ = h.Close()
		<-done
	})
	return conn, h
}

func TestHelloProtocolAndRootsLocking(t *testing.T) {
	rootA, _ := filepath.EvalSymlinks(t.TempDir())
	rootB, _ := filepath.EvalSymlinks(t.TempDir())
	seedGitRepo(t, filepath.Join(rootA, "repo-a"))
	seedGitRepo(t, filepath.Join(rootB, "repo-b"))

	// 1. Protocol mismatch is rejected.
	cfgA := config.Default()
	cfgA.Roots = []string{rootA}
	conn, _ := startPipeHandler(t, server.Config{AppConfig: cfgA, LockedRoots: true})

	var hello rpc.HelloResponse
	err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{ProtocolVersion: 999}, &hello)
	if !errors.Is(err, rpc.ErrProtocolMismatch) {
		t.Fatalf("expected ErrProtocolMismatch, got %v", err)
	}

	// 2. LockedRoots=true (Peer mode) rejects client Hello.Roots outside server roots,
	// and preserves server roots when Hello.Roots is empty.
	err = conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		ClientVersion:   "0.5.0",
		Roots:           []string{rootB},
	}, &hello)
	if !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("locked hello outside root = %v, want ErrPermissionDenied", err)
	}
	err = conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		ClientVersion:   "0.5.0",
	}, &hello)
	if err != nil {
		t.Fatalf("locked hello empty roots: %v", err)
	}
	if len(hello.Roots) != 1 || hello.Roots[0] != rootA {
		t.Fatalf("locked hello roots = %v, want [%s]", hello.Roots, rootA)
	}
	var repos []model.RepoSummary
	if err := conn.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &repos); err != nil {
		t.Fatalf("scan locked: %v", err)
	}
	if len(repos) != 1 || repos[0].Name != "repo-a" {
		t.Fatalf("locked scan got %+v, want only repo-a", repos)
	}

	// 3. LockedRoots=false (SSH stdio mode) allows non-empty client Hello.Roots.
	conn2, _ := startPipeHandler(t, server.Config{AppConfig: cfgA, LockedRoots: false})
	var hello2 rpc.HelloResponse
	err = conn2.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		ClientVersion:   "0.5.0",
		Roots:           []string{rootB},
	}, &hello2)
	if err != nil {
		t.Fatalf("unlocked hello: %v", err)
	}
	if len(hello2.Roots) != 1 || hello2.Roots[0] != rootB {
		t.Fatalf("unlocked hello roots = %v, want [%s]", hello2.Roots, rootB)
	}
	var repos2 []model.RepoSummary
	if err := conn2.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &repos2); err != nil {
		t.Fatalf("scan unlocked: %v", err)
	}
	if len(repos2) != 1 || repos2[0].Name != "repo-b" {
		t.Fatalf("unlocked scan got %+v, want only repo-b", repos2)
	}
}

func TestSecurityExclusionsAndPathGuard(t *testing.T) {
	allowedRoot, _ := filepath.EvalSymlinks(t.TempDir())
	outsideRoot, _ := filepath.EvalSymlinks(t.TempDir())
	allowedRepo := filepath.Join(allowedRoot, "allowed-repo")
	outsideRepo := filepath.Join(outsideRoot, "secret-repo")
	seedGitRepo(t, allowedRepo)
	seedGitRepo(t, outsideRepo)

	cfg := config.Default()
	cfg.Roots = []string{allowedRoot}
	conn, _ := startPipeHandler(t, server.Config{AppConfig: cfg, LockedRoots: true})

	var hello rpc.HelloResponse
	if err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{ProtocolVersion: rpc.ProtocolVersion}, &hello); err != nil {
		t.Fatal(err)
	}

	// Forbidden external-launch & auth write/keychain methods must return ErrPermissionDenied.
	denied := []string{
		server.MethodWorkspaceOpenExternal,
		server.MethodWorkspaceOpenExternalApp,
		server.MethodWorkspaceRevealInFileManager,
		server.MethodWorkspaceOpenURL,
		server.MethodAuthSetGlobalIdentity,
		server.MethodAuthGetCredentialHelper,
		server.MethodAuthEnsureCredentialHelper,
		server.MethodAuthCheckHTTPSCredential,
		server.MethodAuthSaveHTTPSCredential,
		server.MethodAuthDeleteHTTPSCredential,
	}
	for _, m := range denied {
		err := conn.Call(t.Context(), m, map[string]any{}, nil)
		if !errors.Is(err, rpc.ErrPermissionDenied) {
			t.Errorf("method %s: got %v, want ErrPermissionDenied", m, err)
		}
	}

	// Read-only session.Toolchain & auth.GetGlobalIdentity succeed.
	var tc server.WireToolchainInfo
	if err := conn.Call(t.Context(), server.MethodSessionToolchain, nil, &tc); err != nil {
		t.Fatalf("session.Toolchain: %v", err)
	}
	if tc.GitVersion == "" {
		t.Fatalf("expected non-empty GitVersion, got %+v", tc)
	}
	var id map[string]any
	if err := conn.Call(t.Context(), server.MethodAuthGetGlobalIdentity, nil, &id); err != nil {
		t.Fatalf("auth.GetGlobalIdentity: %v", err)
	}

	// Path escape outside roots rejected on existing & missing paths.
	if err := conn.Call(t.Context(), server.MethodDiffListChanges, server.RepoPathReq{RepoPath: outsideRepo}, nil); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("outside repo ListChanges = %v, want ErrPermissionDenied", err)
	}
	if err := conn.Call(t.Context(), server.MethodWorkspaceCheckPathExists, server.PathReq{Path: filepath.Join(outsideRoot, "nope")}, nil); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("outside CheckPathExists = %v, want ErrPermissionDenied", err)
	}
	// Missing path INSIDE allowed root returns exists=false cleanly (no permission error).
	var existsResp server.ExistsResp
	if err := conn.Call(t.Context(), server.MethodWorkspaceCheckPathExists, server.PathReq{Path: filepath.Join(allowedRoot, "missing")}, &existsResp); err != nil {
		t.Fatalf("inside missing CheckPathExists = %v", err)
	}
	if existsResp.Exists {
		t.Fatal("expected exists=false for missing path inside root")
	}

	// Relative file path traversal rejected.
	for _, bad := range []string{"../escape", "/etc/passwd", `a\b`} {
		err := conn.Call(t.Context(), server.MethodDiffGetFileDiff, server.GetFileDiffReq{
			RepoPath: allowedRepo,
			FilePath: bad,
		}, nil)
		if !errors.Is(err, rpc.ErrPermissionDenied) {
			t.Errorf("bad filePath %q: got %v, want ErrPermissionDenied", bad, err)
		}
	}

	// worktree.Create outside allowed roots rejected.
	err := conn.Call(t.Context(), server.MethodWorktreeCreate, server.WorktreeCreateReq{
		RepoPath: allowedRepo,
		Opts: worktree.CreateOptions{
			Branch:     "wt-escape",
			NewBranch:  true,
			TargetPath: filepath.Join(outsideRoot, "escaped-wt"),
		},
	}, nil)
	if !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("worktree.Create outside roots = %v, want ErrPermissionDenied", err)
	}
}

func TestDetectDaemonManaged(t *testing.T) {
	t.Setenv("INVOCATION_ID", "")
	t.Setenv("NOTIFY_SOCKET", "")
	if got := server.DetectDaemonManaged(); got != "self" {
		t.Fatalf("DetectDaemonManaged() = %q, want self", got)
	}
	t.Setenv("INVOCATION_ID", "unit-123")
	if got := server.DetectDaemonManaged(); got != "systemd" {
		t.Fatalf("DetectDaemonManaged(INVOCATION_ID) = %q, want systemd", got)
	}
	t.Setenv("INVOCATION_ID", "")
	t.Setenv("NOTIFY_SOCKET", "/run/systemd/notify")
	if got := server.DetectDaemonManaged(); got != "systemd" {
		t.Fatalf("DetectDaemonManaged(NOTIFY_SOCKET) = %q, want systemd", got)
	}
}

func daemonSocketPath(t *testing.T, subdir string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "grv-*")
	if err != nil {
		dir = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	}
	path := filepath.Join(dir, subdir, "grove.sock")
	if len(path) >= 100 {
		t.Fatalf("unix socket path too long (%d bytes): %q", len(path), path)
	}
	return path
}

func startTestDaemon(t *testing.T, cfg *config.Config, sockPath string) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	daemonErr := make(chan error, 1)
	go func() {
		daemonErr <- server.ServeDaemon(ctx, cfg, sockPath)
	}()

	deadline := time.After(5 * time.Second)
	for {
		select {
		case err := <-daemonErr:
			t.Fatalf("ServeDaemon exited before listening: %v", err)
		case <-deadline:
			t.Fatal("timed out waiting for daemon to listen with socket mode 0600")
		case <-time.After(20 * time.Millisecond):
			// The path can accept connections before ServeDaemon records its identity.
			if info, err := os.Lstat(sockPath); err != nil || info.Mode().Perm() != 0o600 {
				continue
			}
			if c, err := net.DialTimeout("unix", sockPath, 100*time.Millisecond); err == nil {
				_ = c.Close()
				return cancel, daemonErr
			}
		}
	}
}

func waitForDaemonExit(t *testing.T, daemonErr <-chan error) {
	t.Helper()
	select {
	case err := <-daemonErr:
		if err != nil {
			t.Fatalf("ServeDaemon returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ServeDaemon to exit")
	}
}

func TestUnixSocketDaemonBridgeAndShutdown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket daemon tests run on unix")
	}
	rootA, _ := filepath.EvalSymlinks(t.TempDir())
	rootB, _ := filepath.EvalSymlinks(t.TempDir())
	seedGitRepo(t, filepath.Join(rootA, "daemon-repo"))
	seedGitRepo(t, filepath.Join(rootB, "standalone-repo"))

	sockPath := daemonSocketPath(t, "run")
	sockDir := filepath.Dir(sockPath)

	cfg := config.Default()
	cfg.Roots = []string{rootA}
	_, daemonErr := startTestDaemon(t, cfg, sockPath)

	// Verify 0700 dir and 0600 socket permissions.
	if info, err := os.Stat(sockDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("socket dir = %v (err=%v), want 0700", info, err)
	}
	if info, err := os.Stat(sockPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket file = %v (err=%v), want 0600", info, err)
	}

	// 1. BridgeOrServeStdio with empty requestedRoots bridges transparently to warm daemon.
	bClient, bServer := net.Pipe()
	bridgeDone := make(chan struct{})
	go func() {
		defer close(bridgeDone)
		_ = server.BridgeOrServeStdio(t.Context(), cfg, bServer, sockPath, nil)
	}()
	rpcBridge := rpc.NewConn(bClient)
	var hello rpc.HelloResponse
	if err := rpcBridge.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{ProtocolVersion: rpc.ProtocolVersion}, &hello); err != nil {
		t.Fatalf("bridged hello: %v", err)
	}
	var repos []model.RepoSummary
	if err := rpcBridge.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &repos); err != nil {
		t.Fatalf("bridged scan: %v", err)
	}
	if len(repos) != 1 || repos[0].Name != "daemon-repo" {
		t.Fatalf("bridged scan = %+v, want daemon-repo", repos)
	}

	// 2. BridgeOrServeStdio with requestedRoots NOT covered by daemon falls back to standalone.
	sClient, sServer := net.Pipe()
	standaloneDone := make(chan struct{})
	go func() {
		defer close(standaloneDone)
		_ = server.BridgeOrServeStdio(t.Context(), cfg, sServer, sockPath, []string{rootB})
	}()
	rpcStandalone := rpc.NewConn(sClient)
	var helloS rpc.HelloResponse
	if err := rpcStandalone.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		Roots:           []string{rootB},
	}, &helloS); err != nil {
		t.Fatalf("standalone hello: %v", err)
	}
	var reposS []model.RepoSummary
	if err := rpcStandalone.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &reposS); err != nil {
		t.Fatalf("standalone scan: %v", err)
	}
	if len(reposS) != 1 || reposS[0].Name != "standalone-repo" {
		t.Fatalf("standalone scan = %+v, want standalone-repo", reposS)
	}
	_ = rpcStandalone.Close()
	<-standaloneDone

	// 3. Graceful daemon.Shutdown via bridged connection returns Accepted=true and removes socket.
	var shutResp rpc.DaemonShutdownResponse
	if err := rpcBridge.Call(t.Context(), rpc.MethodDaemonShutdown, rpc.DaemonShutdownRequest{Reason: "upgrade"}, &shutResp); err != nil {
		t.Fatalf("daemon.Shutdown: %v", err)
	}
	if !shutResp.Accepted {
		t.Fatal("expected daemon.Shutdown Accepted=true")
	}

	waitForDaemonExit(t, daemonErr)

	_ = rpcBridge.Close()
	<-bridgeDone

	if _, err := os.Stat(sockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket file still exists after graceful shutdown: err=%v", err)
	}
}

func TestPeerHostLifecycle(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	seedGitRepo(t, filepath.Join(root, "peer-repo"))

	cfg := config.Default()
	cfg.Roots = []string{root}

	store, err := peer.OpenStore(filepath.Join(t.TempDir(), "server-auth"))
	if err != nil {
		t.Fatal(err)
	}
	host, err := server.NewPeerHost(server.PeerHostConfig{
		Config:     cfg,
		Store:      store,
		ServerName: "test-peer-host",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	statuses, err := host.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) != 1 || !statuses[0].Active {
		t.Fatalf("PeerHost.Start: statuses=%+v err=%v", statuses, err)
	}
	boundAddr := statuses[0].Address

	st := host.Status()
	if !st.Running || !strings.HasPrefix(st.ServerFP, "sha256:") {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Open & cancel pairing window.
	pw, err := host.OpenPairingWindow(boundAddr, 30*time.Second)
	if err != nil || !pw.Active || !strings.HasPrefix(pw.InviteURI, "grove-pair://") {
		t.Fatalf("OpenPairingWindow: %+v err=%v", pw, err)
	}
	host.CancelPairingWindow()
	if host.Status().Pairing.Active {
		t.Fatal("pairing window still active after cancel")
	}

	// Stop and restart cleanly (supports GUI Settings -> Remote toggle).
	if err := host.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if host.Status().Running {
		t.Fatal("expected Running=false after Stop")
	}
	statuses2, err := host.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses2) != 1 || !statuses2[0].Active {
		t.Fatalf("restart Start: statuses=%+v err=%v", statuses2, err)
	}
}

func TestLockedRootsSubsetMultiDirAndRevocation(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	rootA := filepath.Join(base, "root-a")
	rootB := filepath.Join(base, "root-b")
	outside := filepath.Join(base, "outside")

	subA1 := filepath.Join(rootA, "team-a")
	subA2 := filepath.Join(rootA, "team-b")
	subASibling := filepath.Join(rootA, "team-c")
	subB := filepath.Join(rootB, "proj")

	repoA1 := filepath.Join(subA1, "repo-a1")
	repoA2 := filepath.Join(subA2, "repo-a2")
	repoSibling := filepath.Join(subASibling, "repo-sibling")
	repoB := filepath.Join(subB, "repo-b")
	repoOutside := filepath.Join(outside, "repo-outside")

	for _, r := range []string{repoA1, repoA2, repoSibling, repoB, repoOutside} {
		seedGitRepo(t, r)
	}

	escapeLink := filepath.Join(rootA, "escape-link")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatal(err)
	}
	danglingLink := filepath.Join(rootA, "dangling-link")
	if err := os.Symlink(filepath.Join(outside, "nope"), danglingLink); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Roots = []string{rootA, rootB}
	conn, h := startPipeHandler(t, server.Config{AppConfig: cfg, LockedRoots: true})

	// 1. Multiple valid subset roots succeed and narrow HelloResponse.Roots, ScanAll, and Discover.
	var hello rpc.HelloResponse
	err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		Roots:           []string{subA1, subB},
	}, &hello)
	if err != nil {
		t.Fatalf("subset hello: %v", err)
	}
	if len(hello.Roots) != 2 || hello.Roots[0] != subA1 || hello.Roots[1] != subB {
		t.Fatalf("subset hello.Roots = %v, want [%s %s]", hello.Roots, subA1, subB)
	}

	var scanned []model.RepoSummary
	if err := conn.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &scanned); err != nil {
		t.Fatalf("subset ScanAll: %v", err)
	}
	gotNames := map[string]bool{}
	for _, r := range scanned {
		gotNames[r.Name] = true
	}
	if len(scanned) != 2 || !gotNames["repo-a1"] || !gotNames["repo-b"] {
		t.Fatalf("subset ScanAll = %+v, want only repo-a1 and repo-b", scanned)
	}

	var discovered []workspace.RepoLocation
	if err := conn.Call(t.Context(), server.MethodWorkspaceDiscover, nil, &discovered); err != nil {
		t.Fatalf("subset Discover: %v", err)
	}
	discNames := map[string]bool{}
	for _, loc := range discovered {
		discNames[loc.Name] = true
	}
	if len(discovered) != 2 || !discNames["repo-a1"] || !discNames["repo-b"] {
		t.Fatalf("subset Discover = %+v, want only repo-a1 and repo-b", discovered)
	}

	// Excluded sibling repo under server root is blocked by the session's narrowed guard.
	if err := conn.Call(t.Context(), server.MethodDiffListChanges, server.RepoPathReq{RepoPath: repoSibling}, nil); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("excluded sibling ListChanges = %v, want ErrPermissionDenied", err)
	}
	// Allowed repo inside subset succeeds.
	var changes []model.FileChange
	if err := conn.Call(t.Context(), server.MethodDiffListChanges, server.RepoPathReq{RepoPath: repoB}, &changes); err != nil {
		t.Fatalf("allowed subset repoB ListChanges: %v", err)
	}

	// 2. Reject Hello with ErrPermissionDenied if ANY requested root escapes server roots.
	escapeAttempts := []struct {
		name  string
		roots []string
	}{
		{"mixed valid and outside", []string{subA1, outside}},
		{"dotdot traversal", []string{filepath.Join(rootA, "..", "outside")}},
		{"symlink outside", []string{escapeLink}},
		{"dangling symlink", []string{danglingLink}},
	}
	for _, tc := range escapeAttempts {
		t.Run("escape/"+tc.name, func(t *testing.T) {
			c, _ := startPipeHandler(t, server.Config{AppConfig: cfg, LockedRoots: true})
			var resp rpc.HelloResponse
			err := c.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
				ProtocolVersion: rpc.ProtocolVersion,
				Roots:           tc.roots,
			}, &resp)
			if !errors.Is(err, rpc.ErrPermissionDenied) {
				t.Fatalf("Hello(%v) = %v, want ErrPermissionDenied", tc.roots, err)
			}
		})
	}

	// 3. Revoking rootB via UpdateRoots immediately blocks repoB on the already-narrowed session.
	if err := h.UpdateRoots([]string{rootA}); err != nil {
		t.Fatalf("UpdateRoots: %v", err)
	}
	if err := conn.Call(t.Context(), server.MethodDiffListChanges, server.RepoPathReq{RepoPath: repoB}, nil); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("revoked repoB ListChanges = %v, want ErrPermissionDenied", err)
	}
	if err := conn.Call(t.Context(), server.MethodWorkspaceCheckPathExists, server.PathReq{Path: filepath.Join(subB, "missing")}, nil); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("revoked CheckPathExists = %v, want ErrPermissionDenied", err)
	}
	if err := conn.Call(t.Context(), server.MethodWorktreeCreate, server.WorktreeCreateReq{
		RepoPath: repoA1,
		Opts: worktree.CreateOptions{
			Branch:     "wt-revoked",
			NewBranch:  true,
			TargetPath: filepath.Join(subB, "wt-revoked"),
		},
	}, nil); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("worktree.Create into revoked root = %v, want ErrPermissionDenied", err)
	}
	// Non-revoked subset root remains accessible, and ScanAll filters out revoked rootB.
	if err := conn.Call(t.Context(), server.MethodDiffListChanges, server.RepoPathReq{RepoPath: repoA1}, &changes); err != nil {
		t.Fatalf("remaining repoA1 ListChanges: %v", err)
	}
	var scannedAfter []model.RepoSummary
	if err := conn.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &scannedAfter); err != nil {
		t.Fatalf("ScanAll after revoke: %v", err)
	}
	if len(scannedAfter) != 1 || scannedAfter[0].Name != "repo-a1" {
		t.Fatalf("ScanAll after revoke = %+v, want only repo-a1", scannedAfter)
	}

	// 4. Leading "~/" expands against server home dir before subset validation.
	t.Setenv("HOME", base)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", base)
	}
	connTilde, _ := startPipeHandler(t, server.Config{AppConfig: cfg, LockedRoots: true})
	var helloTilde rpc.HelloResponse
	if err := connTilde.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		Roots:           []string{"~/root-a/team-a", "~/root-a/team-b"},
	}, &helloTilde); err != nil {
		t.Fatalf("tilde subset hello: %v", err)
	}
	if len(helloTilde.Roots) != 2 || helloTilde.Roots[0] != subA1 || helloTilde.Roots[1] != subA2 {
		t.Fatalf("tilde subset hello.Roots = %v, want [%s %s]", helloTilde.Roots, subA1, subA2)
	}

	// 5. Empty p.Roots keeps existing behavior and tracks live server roots.
	connDefault, hDefault := startPipeHandler(t, server.Config{AppConfig: cfg, LockedRoots: true})
	var helloDef rpc.HelloResponse
	if err := connDefault.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
	}, &helloDef); err != nil {
		t.Fatalf("default hello: %v", err)
	}
	if len(helloDef.Roots) != 2 || helloDef.Roots[0] != rootA || helloDef.Roots[1] != rootB {
		t.Fatalf("default hello.Roots = %v, want [%s %s]", helloDef.Roots, rootA, rootB)
	}
	if err := hDefault.UpdateRoots([]string{rootA}); err != nil {
		t.Fatalf("default UpdateRoots: %v", err)
	}
	if err := connDefault.Call(t.Context(), server.MethodDiffListChanges, server.RepoPathReq{RepoPath: repoB}, nil); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("default session revoked repoB = %v, want ErrPermissionDenied", err)
	}
}
