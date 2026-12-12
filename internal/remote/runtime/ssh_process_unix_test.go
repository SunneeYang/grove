//go:build unix

package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"grove/internal/remote/client"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

// The real execRunner launches this test binary in place of the SSH server.
func TestSSHChild(t *testing.T) {
	marker := os.Getenv("GROVE_TEST_SSH_MARKER")
	if marker == "" {
		return
	}
	for {
		req, err := rpc.ReadFrame(os.Stdin)
		if err != nil {
			os.Exit(1)
		}
		res := rpc.Frame{Type: rpc.FrameResponse, ID: req.ID}
		switch req.Method {
		case rpc.MethodSessionHello:
			if err := os.WriteFile(marker, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
				os.Exit(1)
			}
			if strings.HasSuffix(marker, "hold") {
				time.Sleep(time.Minute)
			}
			res.Result, _ = json.Marshal(rpc.HelloResponse{ProtocolVersion: rpc.ProtocolVersion})
		case rpc.MethodSessionPing:
			if err := os.WriteFile(marker+".ping", nil, 0600); err != nil {
				os.Exit(1)
			}
		case server.MethodWorkspaceScanAll:
			res.Result = json.RawMessage("[]")
		default:
			os.Exit(1)
		}
		if rpc.WriteFrame(os.Stdout, res) != nil {
			os.Exit(1)
		}
	}
}

func TestSSHProcessLifecycle(t *testing.T) {
	dir := t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GROVE_TEST_SSH_BIN", bin)
	script := filepath.Join(dir, "ssh")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
case "$*" in
  *"uname -sm"*) echo Linux x86_64 ;;
  *"command -v grove"*) echo BIN:/usr/bin/grove ;;
  *--protocol-info*) echo '{"version":"0.5.0","protocol_version":1}' ;;
  *--stdio*) exec "$GROVE_TEST_SSH_BIN" -test.run='^TestSSHChild$' ;;
  *) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	factory := func() *ssh.Bootstrapper { return &ssh.Bootstrapper{SSHBin: script} }
	childPID := func(t *testing.T, marker string) int {
		var pid int
		waitUntil(t, 4*time.Second, "child Hello", func() bool {
			b, _ := os.ReadFile(marker)
			pid, _ = strconv.Atoi(string(b))
			return pid > 0
		})
		return pid
	}
	assertReaped := func(t *testing.T, pid int) {
		t.Helper()
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Fatalf("SSH process %d was not reaped: %v", pid, err)
		}
	}
	for _, path := range []string{"upgrade", "one-shot", "reconnect"} {
		t.Run("cancel-"+path, func(t *testing.T) {
			marker := filepath.Join(dir, path+"-hold")
			t.Setenv("GROVE_TEST_SSH_MARKER", marker)
			mgr, hc := sshTestManager(t, factory)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				switch path {
				case "upgrade":
					done <- mgr.UpgradeHost(ctx, hc.ID)
				case "one-shot":
					_, _, cleanup, err := mgr.ConnectOneShot(ctx, hc)
					if cleanup != nil {
						cleanup()
					}
					done <- err
				case "reconnect":
					mgr.ReconnectHost(hc.ID)
					<-ctx.Done()
					mgr.DisconnectHost(hc.ID)
					mgr.Close()
					done <- nil
				}
			}()
			pid := childPID(t, marker)
			cancel()
			select {
			case err := <-done:
				if path != "reconnect" && !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("canceled Hello did not return promptly")
			}
			assertReaped(t, pid)
		})
	}

	mgr, hc := sshTestManager(t, factory)
	upgrade := filepath.Join(dir, "upgrade")
	oneShot := filepath.Join(dir, "one-shot")
	t.Setenv("GROVE_TEST_SSH_MARKER", upgrade)
	ctx, cancel := context.WithCancel(t.Context())
	err = mgr.UpgradeHost(ctx, hc.ID)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GROVE_TEST_SSH_MARKER", oneShot)
	ctx, cancel = context.WithCancel(t.Context())
	svc, _, cleanup, err := mgr.ConnectOneShot(ctx, hc)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	upgradePID, oneShotPID := childPID(t, upgrade), childPID(t, oneShot)
	if !testing.Short() {
		waitUntil(t, client.DefaultHeartbeatInterval+3*time.Second, "both child heartbeats", func() bool {
			_, upErr := os.Stat(upgrade + ".ping")
			_, oneErr := os.Stat(oneShot + ".ping")
			return upErr == nil && oneErr == nil
		})
	}
	live := mgr.ServicesForHost(hc.ID)
	if live == nil {
		t.Fatal("upgrade lost its session")
	}
	if _, err := live.Workspace.ScanAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Workspace.ScanAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	mgr.DisconnectHost(hc.ID)
	cleanup()
	assertReaped(t, upgradePID)
	assertReaped(t, oneShotPID)
}
