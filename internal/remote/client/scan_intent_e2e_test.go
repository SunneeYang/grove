package client_test

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/workspace"
	"grove/internal/remote/client"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

func installClientE2ECountingGit(t *testing.T, logPath string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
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

func countClientE2EStatusCalls(t *testing.T, logPath string) int {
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

func TestWorkspaceProxyCarriesBackgroundIntentEndToEnd(t *testing.T) {
	t.Setenv("GIT_OPTIONAL_LOCKS", "0")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	root, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(root, "alpha", "demo-repo")
	initTestRepo(t, repo)

	logPath := filepath.Join(t.TempDir(), "git.log")
	wrapper := installClientE2ECountingGit(t, logPath)

	cfg := config.Default()
	cfg.Roots = []string{root}
	cfg.Git.Source = config.GitSourceCustom
	cfg.Git.GitPath = wrapper

	bus := eventbus.New()
	serverSvcs := app.NewServices(cfg, bus)
	t.Cleanup(serverSvcs.Close)

	h, err := server.NewHandler(server.Config{
		AppConfig:   cfg,
		Services:    serverSvcs,
		Bus:         bus,
		LockedRoots: true,
		ServerName:  "intent-host",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	connect := func(id string) *app.Services {
		t.Helper()
		cClient, cServer := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = h.ServeConn(t.Context(), cServer)
		}()
		conn := rpc.NewConn(cClient)
		_, svcs, err := client.NewServices(conn, client.ClientOptions{
			HostID:   id,
			HostName: id,
			HostKind: app.HostKindPeer,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			svcs.Close()
			<-done
		})
		return svcs
	}

	peerA := connect("peer-a")
	peerB := connect("peer-b")

	bgCtx := workspace.WithSharedScanCache(gitexec.WithBackground(t.Context()))

	// 1. Peer A runs background ScanAll -> 1 git status call on server.
	if _, err := peerA.Workspace.ScanAll(bgCtx); err != nil {
		t.Fatal(err)
	}
	if got := countClientE2EStatusCalls(t, logPath); got != 1 {
		t.Fatalf("Peer A background ScanAll status calls = %d, want 1", got)
	}

	// 2. Peer B runs background ScanAll & background RefreshRepo within 1s -> 0 extra git status calls.
	if _, err := peerB.Workspace.ScanAll(bgCtx); err != nil {
		t.Fatal(err)
	}
	if _, err := peerB.Workspace.RefreshRepo(bgCtx, repo); err != nil {
		t.Fatal(err)
	}
	if got := countClientE2EStatusCalls(t, logPath); got != 1 {
		t.Fatalf("Peer B background reuse should make 0 extra calls, got %d", got)
	}

	// 3. Pure working-tree edit (unchanged .git metadata stamp): foreground RefreshRepo sends
	// explicit background=false and observes the edit immediately.
	writeFile(t, repo, "pure-edit.txt", "working tree only\n")
	refreshed, err := peerB.Workspace.RefreshRepo(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.UntrackedCount != 1 {
		t.Fatalf("foreground RefreshRepo missed pure working-tree edit: %+v", refreshed)
	}
	if got := countClientE2EStatusCalls(t, logPath); got != 2 {
		t.Fatalf("foreground RefreshRepo status calls = %d, want 2", got)
	}

	// 4. Foreground ScanAll also sends explicit background=false and runs fresh.
	writeFile(t, repo, "pure-edit-2.txt", "second edit\n")
	repos, err := peerA.Workspace.ScanAll(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].UntrackedCount != 2 {
		t.Fatalf("foreground ScanAll missed pure working-tree edit: %+v", repos)
	}
	if got := countClientE2EStatusCalls(t, logPath); got != 3 {
		t.Fatalf("foreground ScanAll status calls = %d, want 3", got)
	}
}
