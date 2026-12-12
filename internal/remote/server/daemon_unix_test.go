//go:build unix

package server_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grove/internal/config"
	"grove/internal/remote/server"
)

func requireDaemonRefusal(t *testing.T, path, reason string) {
	t.Helper()
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	// A regression that starts the daemon should fail the test without hanging.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := server.ServeDaemon(ctx, nil, path); err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("ServeDaemon error = %v, want %q", err, reason)
	}
	if after, err := os.Lstat(path); err != nil || !os.SameFile(before, after) {
		t.Fatalf("ServeDaemon did not preserve %q: %v", path, err)
	}
}

func TestServeDaemonPreservesNonSocket(t *testing.T) {
	for _, kind := range []string{"file", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			path := daemonSocketPath(t, "")
			target := path
			if kind == "symlink" {
				target += ".target"
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			requireDaemonRefusal(t, path, "non-socket")
			if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
				t.Fatalf("read original file = %q, %v", data, err)
			}
		})
	}
}

func TestServeDaemonPreservesLiveSocket(t *testing.T) {
	path := daemonSocketPath(t, "")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	requireDaemonRefusal(t, path, "already running")
}

func TestServeDaemonPreservesDatagramSocket(t *testing.T) {
	path := daemonSocketPath(t, "")
	conn, err := net.ListenPacket("unixgram", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// A stream probe fails with a protocol mismatch, not ECONNREFUSED.
	requireDaemonRefusal(t, path, "probe daemon socket")
}

func serveTestSocket(t *testing.T, path string) func() {
	t.Helper()
	cfg := config.Default()
	cfg.Roots = []string{filepath.Dir(path)}
	cancel, done := startTestDaemon(t, cfg, path)
	return func() {
		t.Helper()
		cancel()
		waitForDaemonExit(t, done)
	}
}

func TestServeDaemonParentPermissions(t *testing.T) {
	for _, tc := range []struct {
		subdir string
		want   os.FileMode
	}{{"", 0o755}, {"run", 0o700}} {
		path := daemonSocketPath(t, tc.subdir)
		dir := filepath.Dir(path)
		if tc.subdir == "" {
			if err := os.Chmod(dir, tc.want); err != nil {
				t.Fatal(err)
			}
		}
		stop := serveTestSocket(t, path)
		stop()
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != tc.want {
			t.Fatalf("parent %q = %v, %v, want mode %o", dir, info, err, tc.want)
		}
	}
}

func TestServeDaemonReplacesStaleSocket(t *testing.T) {
	path := daemonSocketPath(t, "")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatal(err)
	}
	stop := serveTestSocket(t, path)
	stop()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket was not cleaned up: %v", err)
	}
}

func TestServeDaemonPreservesReplacementOnShutdown(t *testing.T) {
	for _, kind := range []string{"file", "socket"} {
		t.Run(kind, func(t *testing.T) {
			path := daemonSocketPath(t, "")
			stop := serveTestSocket(t, path)
			if err := os.Rename(path, path+".old"); err != nil {
				t.Fatal(err)
			}
			if kind == "file" {
				if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				ln, err := net.Listen("unix", path)
				if err != nil {
					t.Fatal(err)
				}
				defer ln.Close()
			}
			replacement, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			stop()
			if cur, err := os.Lstat(path); err != nil || !os.SameFile(replacement, cur) {
				t.Fatalf("replacement lost on shutdown: %v", err)
			}
		})
	}
}
