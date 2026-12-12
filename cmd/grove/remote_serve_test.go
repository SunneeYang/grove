package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

func TestRemoteServeProtocolInfoAndArgs(t *testing.T) {
	w := newTestWorkspace(t)
	sockPath := filepath.Join(t.TempDir(), "grove.sock")

	out := invoke(t, w.configPath, "remote-serve", "--protocol-info", "--socket", sockPath)
	var info rpc.ProtocolInfo
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("unmarshal --protocol-info JSON %q: %v", out, err)
	}
	if info.ProtocolVersion != rpc.ProtocolVersion {
		t.Fatalf("ProtocolVersion = %d, want %d", info.ProtocolVersion, rpc.ProtocolVersion)
	}
	if info.Version != groveSidecarVersion {
		t.Fatalf("Version = %q, want %q", info.Version, groveSidecarVersion)
	}
	if info.SocketPath != sockPath {
		t.Fatalf("SocketPath = %q, want %q", info.SocketPath, sockPath)
	}
	if len(info.Roots) != 1 || info.Roots[0] != w.cfg.Roots[0] {
		t.Fatalf("Roots = %v, want %v", info.Roots, w.cfg.Roots)
	}

	// Arg validation checks.
	for _, bad := range [][]string{
		{"remote-serve"},
		{"remote-serve", "--stdio", "--daemon"},
		{"remote-serve", "--stdio", "extra"},
		{"remote-serve", "--stdio", "--host", "peer1"},
		{"remote-serve", "--unknown"},
		{"serve", "--stdio", "--host", "peer1"},
		{"status", "--host"},
		{"status", "--socket", "/tmp/x"},
		{"status", "--listen", "127.0.0.1:29418"},
		{"--host", "peer1"},
	} {
		var buf bytes.Buffer
		if err := run(t.Context(), bad, &buf); err == nil {
			t.Errorf("grove %v succeeded unexpectedly", bad)
		}
	}

	// Repeatable --listen parses cleanly.
	opts, err := parseArgs([]string{"remote-serve", "--listen", "127.0.0.1:29418", "--listen=127.0.0.1:29419"})
	if err != nil {
		t.Fatalf("parseArgs repeatable --listen: %v", err)
	}
	if len(opts.listenAddrs) != 2 || opts.listenAddrs[0] != "127.0.0.1:29418" || opts.listenAddrs[1] != "127.0.0.1:29419" {
		t.Fatalf("listenAddrs = %v", opts.listenAddrs)
	}
}

func TestCLIHostRemotePeerCommands(t *testing.T) {
	w := newTestWorkspace(t)

	serverStore, err := peer.OpenStore(filepath.Join(t.TempDir(), "server-auth"))
	if err != nil {
		t.Fatal(err)
	}
	clientAuthDir := filepath.Join(t.TempDir(), "client-auth")
	clientStore, err := peer.OpenStore(clientAuthDir)
	if err != nil {
		t.Fatal(err)
	}

	host, err := server.NewPeerHost(server.PeerHostConfig{
		Config:     w.cfg,
		Store:      serverStore,
		ServerName: "remote-cli-host",
		Version:    groveSidecarVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	statuses, err := host.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) != 1 || !statuses[0].Active {
		t.Fatalf("PeerHost.Start: %+v err=%v", statuses, err)
	}
	addr := statuses[0].Address

	pw, err := host.OpenPairingWindow(addr, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := peer.NewClient(clientStore)
	if err != nil {
		t.Fatal(err)
	}
	pairRes, err := pc.Pair(t.Context(), pw.InviteURI, "cli-test")
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}

	// Write a client config with EMPTY local roots and a configured Peer host.
	clientCfg := config.Default()
	clientCfg.Roots = []string{t.TempDir()}
	clientCfg.Hosts = []config.HostConfig{{
		ID:              "win-box",
		Name:            "Windows Box",
		Kind:            config.HostKindPeer,
		Enabled:         true,
		Address:         pairRes.Address,
		CertFingerprint: pairRes.ServerFingerprint,
	}}
	clientCfgPath := filepath.Join(t.TempDir(), "client-grove.toml")
	if err := config.Save(clientCfgPath, clientCfg); err != nil {
		t.Fatal(err)
	}

	prevOverride := peerAuthDirOverride
	peerAuthDirOverride = clientAuthDir
	t.Cleanup(func() { peerAuthDirOverride = prevOverride })

	statusOut := invoke(t, clientCfgPath, "status", "--host", "win-box")
	assertContains(t, statusOut, "dirty-repo", "clean-repo", "S1 U1 ?1")

	dirtyOut := invoke(t, clientCfgPath, "dirty", "--host=win-box")
	assertContains(t, dirtyOut, "dirty-repo")
	if strings.Contains(dirtyOut, "clean-repo") {
		t.Fatalf("clean-repo should not appear in remote dirty output:\n%s", dirtyOut)
	}

	healthOut := invoke(t, clientCfgPath, "health", "--host", "win-box", "alpha")
	assertContains(t, healthOut, "dirty-repo", "core.untrackedCache")

	cleanOut := invoke(t, clientCfgPath, "clean", "--host", "win-box", "--dry-run", "alpha")
	assertContains(t, cleanOut, "◆ dirty-repo", "Dry run · planned actions")

	// Unknown host returns an error.
	var errOut bytes.Buffer
	if err := run(t.Context(), []string{"status", "--host", "no-such-host", "--config", clientCfgPath}, &errOut); err == nil {
		t.Fatal("expected error for unknown --host")
	}
}

func TestRemoteServeDaemonAndStdioBridge(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket daemon tests run on unix")
	}
	w := newTestWorkspace(t)
	dir, err := os.MkdirTemp("/tmp", "grv-*")
	if err != nil {
		dir = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	}
	sockPath := filepath.Join(dir, "run", "grove.sock")
	if len(sockPath) >= 100 {
		t.Fatalf("unix socket path too long (%d bytes): %q", len(sockPath), sockPath)
	}

	daemonCtx, cancelDaemon := context.WithCancel(t.Context())
	defer cancelDaemon()
	daemonDone := make(chan error, 1)
	go func() {
		var out, errBuf bytes.Buffer
		opts, err := parseArgs([]string{"remote-serve", "--daemon", "--socket", sockPath, "--config", w.configPath})
		if err != nil {
			daemonDone <- err
			return
		}
		daemonDone <- runRemoteServe(daemonCtx, opts, bytes.NewReader(nil), &out, &errBuf)
	}()

	deadline := time.After(5 * time.Second)
	for {
		select {
		case err := <-daemonDone:
			t.Fatalf("remote-serve --daemon exited before listening: %v", err)
		case <-deadline:
			t.Fatal("timed out waiting for remote-serve --daemon socket")
		case <-time.After(20 * time.Millisecond):
		}
		if c, err := net.DialTimeout("unix", sockPath, 100*time.Millisecond); err == nil {
			_ = c.Close()
			break
		}
	}

	// Pipe stdio into `runRemoteServe --stdio --socket <sockPath>` which bridges to the warm daemon.
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	stdioDone := make(chan error, 1)
	go func() {
		opts, err := parseArgs([]string{"remote-serve", "--stdio", "--socket", sockPath, "--config", w.configPath})
		if err != nil {
			stdioDone <- err
			return
		}
		stdioDone <- runRemoteServe(t.Context(), opts, inR, outW, io.Discard)
		_ = outW.Close()
	}()

	rwc := &pairRWC{r: outR, w: inW}
	conn := rpc.NewConn(rwc)
	var hello rpc.HelloResponse
	if err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{ProtocolVersion: rpc.ProtocolVersion}, &hello); err != nil {
		t.Fatalf("stdio bridged hello: %v", err)
	}
	var repos []model.RepoSummary
	if err := conn.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &repos); err != nil {
		t.Fatalf("stdio bridged scan: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos via bridged daemon, got %d", len(repos))
	}

	var shutResp rpc.DaemonShutdownResponse
	if err := conn.Call(t.Context(), rpc.MethodDaemonShutdown, rpc.DaemonShutdownRequest{Reason: "test"}, &shutResp); err != nil {
		t.Fatalf("daemon.Shutdown: %v", err)
	}
	if !shutResp.Accepted {
		t.Fatal("expected Accepted=true")
	}

	select {
	case err := <-daemonDone:
		if err != nil {
			t.Fatalf("remote-serve --daemon exited with error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for daemon exit")
	}
	_ = conn.Close()
	<-stdioDone
}

type pairRWC struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (p *pairRWC) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *pairRWC) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pairRWC) Close() error {
	_ = p.w.Close()
	return p.r.Close()
}
