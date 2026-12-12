//go:build unix

package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"grove/internal/config"
	"grove/internal/core/workspace"
	"grove/internal/remote/rpc"
)

// DefaultSocketPath returns ~/.grove/run/grove.sock.
func DefaultSocketPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, ".grove", "run", "grove.sock"), nil
}

// ServeDaemon listens on a local Unix domain socket (default ~/.grove/run/grove.sock,
// new dirs 0700, socket 0600) sharing one warm *app.Services and OS RepoWatcher across clients.
// Graceful shutdown via ctx cancellation or daemon.Shutdown stops accepting new connections,
// drains active RPCs up to 5s, removes the socket, and exits cleanly.
func ServeDaemon(ctx context.Context, cfg *config.Config, socketPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(socketPath) == "" {
		var err error
		socketPath, err = DefaultSocketPath()
		if err != nil {
			return err
		}
	}
	dir := filepath.Dir(socketPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create daemon socket dir %q: %w", dir, err)
	}

	// Detect an already-running daemon vs stale socket file.
	if info, statErr := os.Lstat(socketPath); statErr == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("refusing to replace non-socket %q", socketPath)
		}
		probe, dialErr := net.DialTimeout("unix", socketPath, 300*time.Millisecond)
		if dialErr == nil {
			_ = probe.Close()
			return fmt.Errorf("grove daemon already running on %s", socketPath)
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) {
			return fmt.Errorf("probe daemon socket %q: %w", socketPath, dialErr)
		}
		if err := removeOwnSocket(socketPath, info); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove stale socket %q: %w", socketPath, err)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("inspect daemon socket %q: %w", socketPath, statErr)
	}

	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("listen unix socket %q: %w", socketPath, err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	defer ln.Close()
	own, err := os.Lstat(socketPath)
	if err != nil {
		return fmt.Errorf("inspect new socket %q: %w", socketPath, err)
	}
	if own.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("daemon socket %q replaced after listen", socketPath)
	}
	defer removeOwnSocket(socketPath, own)
	if err := os.Chmod(socketPath, 0o600); err != nil {
		return fmt.Errorf("chmod unix socket %q: %w", socketPath, err)
	}

	shutdownCh := make(chan struct{})
	var shutdownOnce sync.Once
	triggerShutdown := func() {
		shutdownOnce.Do(func() {
			_ = ln.Close()
			close(shutdownCh)
		})
	}

	h, err := NewHandler(Config{
		AppConfig:     cfg,
		LockedRoots:   true,
		DaemonManaged: DetectDaemonManaged(),
		OnShutdown: func(_ string) bool {
			triggerShutdown()
			return true
		},
	})
	if err != nil {
		return err
	}
	defer h.Close()

	if w, err := workspace.NewRepoWatcher(300*time.Millisecond, h.NotifyWatcherChange); err == nil && w != nil {
		h.SetWatcher(w)
		defer w.Close()
	}

	connCtx, cancelConns := context.WithCancel(context.Background())
	defer cancelConns()

	stopWatchCtx := context.AfterFunc(ctx, triggerShutdown)
	defer stopWatchCtx()

	var connWG sync.WaitGroup
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			connWG.Add(1)
			go func(nc net.Conn) {
				defer connWG.Done()
				_ = h.ServeConn(connCtx, nc)
			}(c)
		}
	}()

	<-shutdownCh
	<-acceptDone

	// Drain in-flight RPCs up to 5s while allowing daemon.Shutdown response frame to flush.
	drained := make(chan struct{})
	go func() {
		// Brief flush grace so the daemon.Shutdown caller receives its Accepted response
		// even when no other RPCs are in flight.
		time.Sleep(25 * time.Millisecond)
		h.WaitActiveRPCs()
		close(drained)
	}()

	timer := time.NewTimer(daemonDrainTimeout)
	select {
	case <-drained:
	case <-timer.C:
	}
	timer.Stop()

	cancelConns()
	_ = h.Close()
	connWG.Wait()
	return nil
}

func removeOwnSocket(path string, own os.FileInfo) error {
	cur, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if cur.Mode()&os.ModeSocket == 0 || !os.SameFile(own, cur) {
		return fmt.Errorf("socket path %q was replaced", path)
	}
	return os.Remove(path)
}

// BridgeOrServeStdio probes socketPath (default ~/.grove/run/grove.sock). If a live,
// protocol-compatible daemon is running whose roots cover requestedRoots (or requestedRoots
// is empty), it transparently bridges rw <-> unix socket via io.Copy; otherwise it serves
// standalone in-process over rw.
func BridgeOrServeStdio(ctx context.Context, cfg *config.Config, rw io.ReadWriteCloser, socketPath string, requestedRoots []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(socketPath) == "" {
		if def, err := DefaultSocketPath(); err == nil {
			socketPath = def
		}
	}

	if socketPath != "" && canBridgeDaemon(ctx, socketPath, requestedRoots) {
		sockConn, err := (&net.Dialer{Timeout: 500 * time.Millisecond}).DialContext(ctx, "unix", socketPath)
		if err == nil {
			return bridgeStreams(ctx, rw, sockConn)
		}
	}

	return serveStandalone(ctx, cfg, rw, requestedRoots)
}

func canBridgeDaemon(ctx context.Context, socketPath string, requestedRoots []string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	sockConn, err := (&net.Dialer{Timeout: 500 * time.Millisecond}).DialContext(probeCtx, "unix", socketPath)
	if err != nil {
		return false
	}
	rpcConn := rpc.NewConn(sockConn)
	defer rpcConn.Close()

	var hello rpc.HelloResponse
	err = rpcConn.Call(probeCtx, rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		ClientVersion:   DefaultVersion,
		ClientName:      "grove-stdio-bridge",
	}, &hello)
	if err != nil {
		return false
	}
	if hello.ProtocolVersion != rpc.ProtocolVersion {
		return false
	}
	return rootsCover(hello.Roots, requestedRoots)
}

func bridgeStreams(ctx context.Context, a, b io.ReadWriteCloser) error {
	var closeOnce sync.Once
	closeBoth := func() {
		closeOnce.Do(func() {
			_ = a.Close()
			_ = b.Close()
		})
	}
	stopCancel := context.AfterFunc(ctx, closeBoth)
	defer stopCancel()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(b, a)
		closeBoth()
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(a, b)
		closeBoth()
	}()
	wg.Wait()
	return nil
}
