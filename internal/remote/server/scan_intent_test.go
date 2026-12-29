package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/remote/client"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

func installServerCountingGit(t *testing.T, logPath string) string {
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

func countServerStatusCalls(t *testing.T, logPath, repoPath string) int {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	wantDir := ""
	if repoPath != "" {
		wantDir = repoPath
		if realDir, err := filepath.EvalSymlinks(repoPath); err == nil {
			wantDir = realDir
		}
	}
	count := 0
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		dir, args, ok := strings.Cut(line, "\t")
		if !ok || !strings.Contains(args, "status --porcelain") {
			continue
		}
		if wantDir != "" {
			if realDir, err := filepath.EvalSymlinks(dir); err == nil {
				dir = realDir
			}
			if dir != wantDir {
				continue
			}
		}
		count++
	}
	return count
}

func isolateScanCacheEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_OPTIONAL_LOCKS", "0")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
}

func boolPtr(v bool) *bool { return &v }

func connectPipeClient(t *testing.T, h *server.Handler) *rpc.Conn {
	t.Helper()
	c1, c2 := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = h.ServeConn(t.Context(), c2)
	}()
	conn := rpc.NewConn(c1)
	t.Cleanup(func() {
		_ = conn.Close()
		<-done
	})
	return conn
}

func TestRemoteScanIntentExplicitBackgroundTrueAndFalse(t *testing.T) {
	isolateScanCacheEnv(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(root, "alpha")
	seedGitRepo(t, repo)

	logPath := filepath.Join(t.TempDir(), "git.log")
	wrapper := installServerCountingGit(t, logPath)

	cfg := config.Default()
	cfg.Roots = []string{root}
	cfg.Git.Source = config.GitSourceCustom
	cfg.Git.GitPath = wrapper

	bus := eventbus.New()
	svcs := app.NewServices(cfg, bus)
	t.Cleanup(svcs.Close)

	h, err := server.NewHandler(server.Config{
		AppConfig:   cfg,
		Services:    svcs,
		Bus:         bus,
		LockedRoots: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	connA := connectPipeClient(t, h)
	connB := connectPipeClient(t, h)
	var hello rpc.HelloResponse
	for _, conn := range []*rpc.Conn{connA, connB} {
		if err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
			ProtocolVersion: rpc.ProtocolVersion,
			ClientVersion:   "0.9.0",
		}, &hello); err != nil {
			t.Fatal(err)
		}
	}

	// 1. First background ScanAll populates shared cache (1 status call).
	var repos []model.RepoSummary
	if err := connA.Call(t.Context(), server.MethodWorkspaceScanAll, server.WorkspaceScanAllReq{Background: boolPtr(true)}, &repos); err != nil {
		t.Fatal(err)
	}
	if got := countServerStatusCalls(t, logPath, repo); got != 1 {
		t.Fatalf("first background ScanAll calls = %d, want 1", got)
	}

	// 2. Second peer's background ScanAll and RefreshRepo within 1s reuse same-instance cache (0 extra calls).
	if err := connB.Call(t.Context(), server.MethodWorkspaceScanAll, server.WorkspaceScanAllReq{Background: boolPtr(true)}, &repos); err != nil {
		t.Fatal(err)
	}
	var opRes server.OpResult[model.RepoSummary]
	if err := connB.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.WorkspaceRefreshRepoReq{
		RepoPath:   repo,
		Background: boolPtr(true),
	}, &opRes); err != nil || opRes.Err != nil {
		t.Fatalf("background RefreshRepo: err=%v opErr=%v", err, opRes.Err)
	}
	if got := countServerStatusCalls(t, logPath, repo); got != 1 {
		t.Fatalf("background reuse within 1s should make 0 extra calls, got %d", got)
	}

	// 3. Explicit background: false ALWAYS runs fresh even after a pure working-tree edit (unchanged .git stamp).
	writeTestFile(t, repo, "untracked.txt", "pure working tree edit\n")
	if err := connB.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.WorkspaceRefreshRepoReq{
		RepoPath:   repo,
		Background: boolPtr(false),
	}, &opRes); err != nil || opRes.Err != nil {
		t.Fatalf("foreground RefreshRepo: err=%v opErr=%v", err, opRes.Err)
	}
	if opRes.Value.UntrackedCount != 1 {
		t.Fatalf("explicit background:false RefreshRepo missed pure working-tree edit: %+v", opRes.Value)
	}
	if got := countServerStatusCalls(t, logPath, repo); got != 2 {
		t.Fatalf("explicit background:false RefreshRepo calls = %d, want 2", got)
	}

	writeTestFile(t, repo, "untracked2.txt", "second working tree edit\n")
	if err := connA.Call(t.Context(), server.MethodWorkspaceScanAll, server.WorkspaceScanAllReq{Background: boolPtr(false)}, &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].UntrackedCount != 2 {
		t.Fatalf("explicit background:false ScanAll missed pure working-tree edit: %+v", repos)
	}
	if got := countServerStatusCalls(t, logPath, repo); got != 3 {
		t.Fatalf("explicit background:false ScanAll calls = %d, want 3", got)
	}

	// 4. Metadata change (commit) invalidates cache immediately even for background: true.
	if err := svcs.Diff.StageFiles(t.Context(), repo, []string{"untracked.txt", "untracked2.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svcs.Diff.Commit(t.Context(), repo, diff.CommitOptions{Message: "commit untracked"}); err != nil {
		t.Fatal(err)
	}
	if err := connA.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.WorkspaceRefreshRepoReq{
		RepoPath:   repo,
		Background: boolPtr(true),
	}, &opRes); err != nil || opRes.Err != nil {
		t.Fatalf("post-commit background RefreshRepo: err=%v opErr=%v", err, opRes.Err)
	}
	if opRes.Value.UntrackedCount != 0 {
		t.Fatalf("post-commit background RefreshRepo returned stale result: %+v", opRes.Value)
	}
	if got := countServerStatusCalls(t, logPath, repo); got != 4 {
		t.Fatalf("post-commit background RefreshRepo calls = %d, want 4", got)
	}

	// 5. Same-instance 1s window expires -> rescans fresh past 1s.
	time.Sleep(1100 * time.Millisecond)
	if err := connA.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.WorkspaceRefreshRepoReq{
		RepoPath:   repo,
		Background: boolPtr(true),
	}, &opRes); err != nil || opRes.Err != nil {
		t.Fatalf("post-window background RefreshRepo: err=%v opErr=%v", err, opRes.Err)
	}
	if got := countServerStatusCalls(t, logPath, repo); got != 5 {
		t.Fatalf("post-1s window background RefreshRepo calls = %d, want 5", got)
	}
}

func TestRemoteScanIntentLegacyClientWatcherReHelloAndLockedRoots(t *testing.T) {
	isolateScanCacheEnv(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	subA := filepath.Join(root, "sub-a")
	subB := filepath.Join(root, "sub-b")
	repoA := filepath.Join(subA, "repo-a")
	repoB := filepath.Join(subB, "repo-b")
	seedGitRepo(t, repoA)
	seedGitRepo(t, repoB)

	logPath := filepath.Join(t.TempDir(), "git.log")
	wrapper := installServerCountingGit(t, logPath)

	cfg := config.Default()
	cfg.Roots = []string{root}
	cfg.Git.Source = config.GitSourceCustom
	cfg.Git.GitPath = wrapper

	bus := eventbus.New()
	svcs := app.NewServices(cfg, bus)
	t.Cleanup(svcs.Close)

	h, err := server.NewHandler(server.Config{
		AppConfig:   cfg,
		Services:    svcs,
		Bus:         bus,
		LockedRoots: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	// Seed fresh server cache for both repos before legacy client connects.
	if _, err := svcs.Workspace.ScanAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	legacyConn := connectPipeClient(t, h)
	var watcherEvents atomic.Int32
	var repoEvents atomic.Int32
	watcherCh := make(chan string, 8)
	legacyConn.OnEvent(func(topic string, payload json.RawMessage) {
		switch topic {
		case rpc.TopicWatcher:
			var we server.WatcherEvent
			if json.Unmarshal(payload, &we) == nil {
				watcherEvents.Add(1)
				watcherCh <- we.RepoPath
			}
		case rpc.TopicEvent:
			repoEvents.Add(1)
		}
	})

	var hello rpc.HelloResponse
	if err := legacyConn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		ClientVersion:   "0.7.0",
	}, &hello); err != nil {
		t.Fatal(err)
	}

	// 1. First legacy ScanAll(nil) reuses fresh server cache within 1s (0 git status calls).
	var repos []model.RepoSummary
	if err := legacyConn.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 2 {
		t.Fatalf("legacy first ScanAll len = %d, want 2", len(repos))
	}
	if got := countServerStatusCalls(t, logPath, ""); got != 0 {
		t.Fatalf("legacy first ScanAll should reuse cache within 1s, calls = %d", got)
	}

	// 2. Second legacy ScanAll(nil) in the same session defaults to fresh (2 status calls).
	if err := legacyConn.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &repos); err != nil {
		t.Fatal(err)
	}
	if got := countServerStatusCalls(t, logPath, ""); got != 2 {
		t.Fatalf("legacy second ScanAll must run fresh, calls = %d, want 2", got)
	}

	// 3. Legacy RefreshRepo on non-watched repoB runs fresh (+1).
	var opRes server.OpResult[model.RepoSummary]
	if err := legacyConn.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: repoB}, &opRes); err != nil || opRes.Err != nil {
		t.Fatalf("legacy non-watched RefreshRepo: err=%v opErr=%v", err, opRes.Err)
	}
	if got := countServerStatusCalls(t, logPath, repoB); got != 2 {
		t.Fatalf("legacy non-watched RefreshRepo(repoB) calls = %d, want 2", got)
	}

	// 4. NotifyWatcherChange(repoA) authorizes exactly ONE legacy RefreshRepo(repoA) within 1s.
	h.NotifyWatcherChange(repoA)
	select {
	case p := <-watcherCh:
		if p != repoA {
			t.Fatalf("TopicWatcher path = %q, want %q", p, repoA)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing TopicWatcher event")
	}

	beforeA := countServerStatusCalls(t, logPath, repoA)
	if err := legacyConn.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: repoA}, &opRes); err != nil || opRes.Err != nil {
		t.Fatalf("legacy watcher-matched RefreshRepo: err=%v opErr=%v", err, opRes.Err)
	}
	if got := countServerStatusCalls(t, logPath, repoA); got != beforeA {
		raw, _ := os.ReadFile(logPath)
		t.Fatalf("legacy watcher-matched first RefreshRepo should reuse cache: got %d, want %d\nlog:\n%s", got, beforeA, string(raw))
	}

	// Second legacy RefreshRepo(repoA) within 1s runs fresh!
	if err := legacyConn.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: repoA}, &opRes); err != nil || opRes.Err != nil {
		t.Fatalf("legacy second RefreshRepo: err=%v opErr=%v", err, opRes.Err)
	}
	if got := countServerStatusCalls(t, logPath, repoA); got != beforeA+1 {
		t.Fatalf("legacy second RefreshRepo must run fresh: got %d, want %d", got, beforeA+1)
	}

	// 5. Re-Hello clears pending watched paths, so subsequent legacy RefreshRepo runs fresh.
	h.NotifyWatcherChange(repoA)
	<-watcherCh
	if err := legacyConn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		ClientVersion:   "0.7.0",
		Roots:           []string{subA},
	}, &hello); err != nil {
		t.Fatal(err)
	}
	// After re-Hello restricted to subA, repoA is allowed and repoB is denied (locked subset preserved!).
	if err := legacyConn.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: repoB}, &opRes); err == nil {
		t.Fatal("locked-roots subset must deny repoB after re-Hello to subA")
	}
	beforeReHelloA := countServerStatusCalls(t, logPath, repoA)
	if err := legacyConn.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: repoA}, &opRes); err != nil || opRes.Err != nil {
		t.Fatalf("post-re-Hello RefreshRepo(repoA): err=%v opErr=%v", err, opRes.Err)
	}
	if got := countServerStatusCalls(t, logPath, repoA); got != beforeReHelloA+1 {
		t.Fatalf("re-Hello must clear pending watcher reuse: got %d, want %d", got, beforeReHelloA+1)
	}

	// 6. Legacy watcher authorization expires past 1s -> runs fresh.
	h.NotifyWatcherChange(repoA)
	<-watcherCh
	time.Sleep(1100 * time.Millisecond)
	beforeExpiredA := countServerStatusCalls(t, logPath, repoA)
	if err := legacyConn.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: repoA}, &opRes); err != nil || opRes.Err != nil {
		t.Fatalf("post-expiry RefreshRepo(repoA): err=%v opErr=%v", err, opRes.Err)
	}
	if got := countServerStatusCalls(t, logPath, repoA); got != beforeExpiredA+1 {
		t.Fatalf("expired legacy watcher reuse must run fresh: got %d, want %d", got, beforeExpiredA+1)
	}

	// Verify TopicEvent was forwarded and TopicWatcher did not loop.
	if repoEvents.Load() == 0 {
		t.Fatal("expected TopicEvent notifications to be preserved")
	}
	if watcherEvents.Load() != 3 {
		t.Fatalf("unexpected TopicWatcher count = %d, want 3 (no loop)", watcherEvents.Load())
	}
}

func TestRemoteWireCompatNewClientToOldHandler(t *testing.T) {
	// Simulate an older remote server whose ScanAll ignores params and whose
	// RefreshRepo decodes strictly into server.RepoPathReq (no Background field).
	var scanAllSawParams atomic.Bool
	var refreshSawPath atomic.Value

	mux := rpc.NewMux()
	mux.Handle(rpc.MethodSessionHello, func(_ context.Context, _ *rpc.Request) (any, error) {
		return rpc.HelloResponse{
			ProtocolVersion: rpc.ProtocolVersion,
			ServerVersion:   "0.7.0",
			HostOS:          runtime.GOOS,
			HostArch:        runtime.GOARCH,
			PathSep:         string(os.PathSeparator),
			Hostname:        "old-server",
			Roots:           []string{"/srv"},
		}, nil
	})
	mux.Handle(server.MethodWorkspaceScanAll, func(_ context.Context, req *rpc.Request) (any, error) {
		if len(req.Params) > 0 {
			scanAllSawParams.Store(true)
		}
		return []model.RepoSummary{{ID: "/srv/repo", Path: "/srv/repo", Name: "repo"}}, nil
	})
	mux.Handle(server.MethodWorkspaceRefreshRepo, func(_ context.Context, req *rpc.Request) (any, error) {
		var p server.RepoPathReq
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		refreshSawPath.Store(p.RepoPath)
		return server.OpResult[model.RepoSummary]{
			Value: model.RepoSummary{ID: p.RepoPath, Path: p.RepoPath, Name: "repo"},
		}, nil
	})

	cClient, cServer := net.Pipe()
	srvConn := rpc.NewConn(cServer, rpc.WithMux(mux))
	t.Cleanup(func() { _ = srvConn.Close() })

	clConn := rpc.NewConn(cClient)
	_, svcs, err := client.NewServices(clConn, client.ClientOptions{
		HostID:   "old-host",
		HostName: "Old Host",
		HostKind: app.HostKindPeer,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svcs.Close)

	bgCtx := workspace.WithSharedScanCache(gitexec.WithBackground(t.Context()))
	repos, err := svcs.Workspace.ScanAll(bgCtx)
	if err != nil || len(repos) != 1 || repos[0].Path != "/srv/repo" {
		t.Fatalf("new-to-old ScanAll(bg) = (%+v, %v)", repos, err)
	}
	if !scanAllSawParams.Load() {
		t.Fatal("expected new WorkspaceProxy.ScanAll to send explicit background param")
	}
	repo, err := svcs.Workspace.RefreshRepo(t.Context(), "/srv/repo")
	if err != nil || repo.Path != "/srv/repo" {
		t.Fatalf("new-to-old RefreshRepo(fg) = (%+v, %v)", repo, err)
	}
	if got, _ := refreshSawPath.Load().(string); got != "/srv/repo" {
		t.Fatalf("old handler decoded repo_path = %q, want /srv/repo", got)
	}
}
