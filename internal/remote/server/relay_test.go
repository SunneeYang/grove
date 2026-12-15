package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/model"
	"grove/internal/core/worktree"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

type stubRelayProvider struct {
	mu      sync.Mutex
	hosts   []rpc.RelayHostInfo
	resolve func(targetID string) (server.RelayTarget, error)
}

func (p *stubRelayProvider) ListRelayHosts() []rpc.RelayHostInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.hosts)
}

func (p *stubRelayProvider) ResolveRelayHost(targetID string) (server.RelayTarget, error) {
	if p.resolve != nil {
		return p.resolve(targetID)
	}
	return server.RelayTarget{}, rpc.ErrPermissionDenied
}

type stubRelayWorkspaceService struct {
	app.WorkspaceService
	mu         sync.Mutex
	refreshed  []string
	scanResult []model.RepoSummary
}

func (s *stubRelayWorkspaceService) ScanAll(_ context.Context) ([]model.RepoSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.scanResult), nil
}

func (s *stubRelayWorkspaceService) RefreshRepo(_ context.Context, path string) (model.RepoSummary, error) {
	s.mu.Lock()
	s.refreshed = append(s.refreshed, path)
	s.mu.Unlock()
	return model.RepoSummary{Path: path, Name: filepath.Base(path)}, nil
}

type stubRelayWorktreeService struct {
	app.WorktreeService
	mu            sync.Mutex
	listResult    []model.WorktreeInfo
	onList        func(repoPath string)
	createTargets []string
	createdPath   string
	removedPaths  []string
}

func (s *stubRelayWorktreeService) List(_ context.Context, repoPath string) ([]model.WorktreeInfo, error) {
	s.mu.Lock()
	hook := s.onList
	res := slices.Clone(s.listResult)
	s.mu.Unlock()
	if hook != nil {
		hook(repoPath)
	}
	return res, nil
}

func (s *stubRelayWorktreeService) Create(_ context.Context, _ string, opts worktree.CreateOptions) (model.WorktreeInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.createTargets = append(s.createTargets, opts.TargetPath)
	p := opts.TargetPath
	if p == "" {
		p = s.createdPath
	}
	return model.WorktreeInfo{Path: p, Branch: opts.Branch}, nil
}

func (s *stubRelayWorktreeService) SafeRemove(_ context.Context, _, wtPath string, _ worktree.RemoveOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removedPaths = append(s.removedPaths, wtPath)
	return nil
}

type unsupportedReviewDiffService struct {
	app.DiffService
}

var _ diff.Reviewer = (*unsupportedReviewDiffService)(nil)

func (s *unsupportedReviewDiffService) ReviewChanges(_ context.Context, _ string, _ diff.ReviewOptions) (diff.Review, error) {
	return diff.Review{}, errors.ErrUnsupported
}

func dialPipeToHandler(t *testing.T, h *server.Handler) *rpc.Conn {
	t.Helper()
	conn, _ := dialPipeToHandlerWithDone(t, h)
	return conn
}

func dialPipeToHandlerWithDone(t *testing.T, h *server.Handler) (*rpc.Conn, <-chan struct{}) {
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
	return conn, done
}

func TestRelayWorktreeMapConcurrentReadWriteAndSafeRemoveCleanup(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	ws := &stubRelayWorkspaceService{}
	wt := &stubRelayWorktreeService{
		listResult: []model.WorktreeInfo{
			{Path: "/work/app", IsMain: true},
			{Path: "/linked/app-wt", Branch: "feat"},
		},
		createdPath: "/linked/app-wt2",
	}
	targetSvcs := &app.Services{Workspace: ws, Worktree: wt}
	provider := &stubRelayProvider{
		resolve: func(targetID string) (server.RelayTarget, error) {
			return server.RelayTarget{
				ID:       targetID,
				Name:     "Linux Dev",
				OS:       "linux",
				PathSep:  "/",
				Roots:    []string{"/work"},
				Services: targetSvcs,
			}, nil
		},
	}

	cfg := config.Default()
	cfg.Roots = []string{root}
	conn, h := startPipeHandler(t, server.Config{
		AppConfig:     cfg,
		LockedRoots:   true,
		RelayProvider: provider,
	})

	var hello rpc.HelloResponse
	if err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		TargetHostID:    "dev",
	}, &hello); err != nil {
		t.Fatalf("relay Hello: %v", err)
	}
	if hello.TargetHostID != "dev" {
		t.Fatalf("hello.TargetHostID = %q, want dev", hello.TargetHostID)
	}

	// Populate known worktrees including an outside-root linked worktree.
	var wts []model.WorktreeInfo
	if err := conn.Call(t.Context(), server.MethodWorktreeList, server.RepoPathReq{RepoPath: "/work/app"}, &wts); err != nil {
		t.Fatalf("Worktree.List: %v", err)
	}

	// Hammer concurrent allowRepo reads (RefreshRepo + NotifyRelayWatcherChange) against Worktree.List / Create writes under -race.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 40 {
				var sum model.RepoSummary
				_ = conn.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: "/linked/app-wt"}, &sum)
				h.NotifyRelayWatcherChange("dev", "/linked/app-wt")
			}
		}()
	}
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 40 {
				var list []model.WorktreeInfo
				_ = conn.Call(t.Context(), server.MethodWorktreeList, server.RepoPathReq{RepoPath: "/work/app"}, &list)
			}
		}()
	}
	wg.Wait()

	// SafeRemove must immediately revoke access to the removed outside-root worktree without waiting for a rescan.
	if err := conn.Call(t.Context(), server.MethodWorktreeSafeRemove, server.WorktreeSafeRemoveReq{
		RepoPath:     "/work/app",
		WorktreePath: "/linked/app-wt",
	}, nil); err != nil {
		t.Fatalf("Worktree.SafeRemove: %v", err)
	}
	var sum model.RepoSummary
	if err := conn.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: "/linked/app-wt"}, &sum); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("removed worktree RefreshRepo = %v, want ErrPermissionDenied", err)
	}
}

func TestRelayHelloRevokedDuringResolve(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	ws := &stubRelayWorkspaceService{scanResult: []model.RepoSummary{{Path: "/work/app", Name: "app"}}}
	entered := make(chan struct{})
	release := make(chan struct{})
	var valid atomic.Bool
	valid.Store(true)

	provider := &stubRelayProvider{
		resolve: func(targetID string) (server.RelayTarget, error) {
			close(entered)
			<-release
			return server.RelayTarget{
				ID:       targetID,
				Name:     "Linux Dev",
				OS:       "linux",
				PathSep:  "/",
				Roots:    []string{"/work"},
				Services: &app.Services{Workspace: ws},
				IsValid:  valid.Load,
			}, nil
		},
	}

	cfg := config.Default()
	cfg.Roots = []string{root}
	conn, h := startPipeHandler(t, server.Config{
		AppConfig:     cfg,
		LockedRoots:   true,
		RelayProvider: provider,
	})

	helloErrCh := make(chan error, 1)
	go func() {
		var hello rpc.HelloResponse
		helloErrCh <- conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
			ProtocolVersion: rpc.ProtocolVersion,
			TargetHostID:    "dev",
		}, &hello)
	}()

	<-entered
	valid.Store(false)
	h.CloseRelaySessions("")
	close(release)

	err := <-helloErrCh
	if !errors.Is(err, rpc.ErrPermissionDenied) && !errors.Is(err, rpc.ErrConnClosed) {
		t.Fatalf("revoked Hello = %v, want ErrPermissionDenied or ErrConnClosed", err)
	}

	// Connection must close and reject subsequent ScanAll.
	select {
	case <-conn.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("revoked relay session connection did not close")
	}
	var repos []model.RepoSummary
	if err := conn.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &repos); err == nil {
		t.Fatalf("ScanAll unexpectedly succeeded after revoked Hello: %+v", repos)
	}
}

func TestRelayHelloSerializationPreHelloGateAndReNegotiation(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	subA := filepath.Join(root, "sub-a")
	subB := filepath.Join(root, "sub-b")
	seedGitRepo(t, filepath.Join(subA, "local-a"))
	seedGitRepo(t, filepath.Join(subB, "local-b"))

	relayWS := &stubRelayWorkspaceService{scanResult: []model.RepoSummary{{Path: "/work/linux-only", Name: "linux-only"}}}
	provider := &stubRelayProvider{
		resolve: func(targetID string) (server.RelayTarget, error) {
			return server.RelayTarget{
				ID:       targetID,
				Name:     "Linux Dev",
				OS:       "linux",
				PathSep:  "/",
				Roots:    []string{"/work"},
				Services: &app.Services{Workspace: relayWS},
			}, nil
		},
	}

	cfg := config.Default()
	cfg.Roots = []string{root}
	h, err := server.NewHandler(server.Config{
		AppConfig:     cfg,
		LockedRoots:   true,
		RelayProvider: provider,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 1. Business RPC before Hello MUST fail with ErrPermissionDenied.
	conn0 := dialPipeToHandler(t, h)
	var preRepos []model.RepoSummary
	if err := conn0.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &preRepos); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("pre-Hello ScanAll = %v, want ErrPermissionDenied", err)
	}

	// 2. Concurrent first Hello (direct subset vs relay): strictly ONE wins, the other gets ErrPermissionDenied,
	// and subsequent ScanAll MUST match the winning mode.
	for range 12 {
		conn := dialPipeToHandler(t, h)
		var (
			wg      sync.WaitGroup
			dirResp rpc.HelloResponse
			relResp rpc.HelloResponse
			dirErr  error
			relErr  error
		)
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			dirErr = conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
				ProtocolVersion: rpc.ProtocolVersion,
				Roots:           []string{subA},
			}, &dirResp)
		}()
		go func() {
			defer wg.Done()
			<-start
			relErr = conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
				ProtocolVersion: rpc.ProtocolVersion,
				TargetHostID:    "dev",
			}, &relResp)
		}()
		close(start)
		wg.Wait()

		switch {
		case dirErr == nil && errors.Is(relErr, rpc.ErrPermissionDenied):
			var repos []model.RepoSummary
			if err := conn.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &repos); err != nil {
				t.Fatalf("direct winner ScanAll: %v", err)
			}
			if len(repos) != 1 || repos[0].Name != "local-a" {
				t.Fatalf("direct winner ScanAll = %+v, want local-a", repos)
			}
		case relErr == nil && errors.Is(dirErr, rpc.ErrPermissionDenied):
			if relResp.TargetHostID != "dev" {
				t.Fatalf("relay winner missing TargetHostID echo: %+v", relResp)
			}
			var repos []model.RepoSummary
			if err := conn.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &repos); err != nil {
				t.Fatalf("relay winner ScanAll: %v", err)
			}
			if len(repos) != 1 || repos[0].Path != "/work/linux-only" {
				t.Fatalf("relay winner ScanAll = %+v, want /work/linux-only", repos)
			}
		default:
			t.Fatalf("concurrent Hello violated mutual exclusion: dirErr=%v relErr=%v", dirErr, relErr)
		}
		_ = conn.Close()
	}

	// 3. Same-target relay re-Hello succeeds; switching target or passing custom Roots is denied.
	connRel := dialPipeToHandler(t, h)
	var hello rpc.HelloResponse
	if err := connRel.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		TargetHostID:    "dev",
		Roots:           []string{"/etc"},
	}, &hello); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("relay Hello with custom Roots = %v, want ErrPermissionDenied", err)
	}
	if err := connRel.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		TargetHostID:    "dev",
	}, &hello); err != nil {
		t.Fatalf("relay Hello: %v", err)
	}
	if err := connRel.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		TargetHostID:    "dev",
		Capabilities:    []string{rpc.CapabilitySlimWire},
	}, &hello); err != nil {
		t.Fatalf("same-target relay re-Hello: %v", err)
	}
	if err := connRel.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		TargetHostID:    "other",
	}, &hello); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("relay target switch = %v, want ErrPermissionDenied", err)
	}

	// 4. Direct re-Hello narrows subset and refuses widening back out to sibling root.
	connDir := dialPipeToHandler(t, h)
	if err := connDir.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		Roots:           []string{subA},
	}, &hello); err != nil {
		t.Fatalf("direct subset Hello: %v", err)
	}
	if err := connDir.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		Roots:           []string{subB},
	}, &hello); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("direct re-Hello widening to sibling = %v, want ErrPermissionDenied", err)
	}
}

func TestRelayEventForwarderNeverLeaksHostBus(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	hostBus := eventbus.New()
	targetBus := eventbus.New()
	ws := &stubRelayWorkspaceService{}

	provider := &stubRelayProvider{
		resolve: func(targetID string) (server.RelayTarget, error) {
			return server.RelayTarget{
				ID:       targetID,
				Name:     "Linux Dev",
				OS:       "linux",
				PathSep:  "/",
				Roots:    []string{"/work"},
				Services: &app.Services{Workspace: ws},
				Bus:      targetBus,
			}, nil
		},
	}

	cfg := config.Default()
	cfg.Roots = []string{root}
	conn, _ := startPipeHandler(t, server.Config{
		AppConfig:     cfg,
		Bus:           hostBus,
		LockedRoots:   true,
		RelayProvider: provider,
	})

	events := make(chan model.Event, 8)
	conn.OnEvent(func(topic string, payload json.RawMessage) {
		if topic != rpc.TopicEvent {
			return
		}
		var we rpc.WireEvent
		if json.Unmarshal(payload, &we) == nil {
			events <- we.Decode()
		}
	})

	var hello rpc.HelloResponse
	if err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		TargetHostID:    "dev",
	}, &hello); err != nil {
		t.Fatalf("relay Hello: %v", err)
	}

	// Publish on Mac hostBus (must NOT be forwarded to relay session) and on Linux targetBus (MUST arrive).
	hostBus.Publish(model.Event{Type: model.EventRepoUpdated, RepoPath: filepath.Join(root, "mac-repo")})
	targetBus.Publish(model.Event{Type: model.EventRepoUpdated, RepoPath: "/work/linux-repo"})

	select {
	case ev := <-events:
		if ev.RepoPath != "/work/linux-repo" {
			t.Fatalf("forwarded event RepoPath = %q, want /work/linux-repo (leaked host bus)", ev.RepoPath)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for targetBus event on relay session")
	}
}

func TestRelayPOSIXPathsWorktreeSemanticsReviewFallbackAndMaxSessions(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	ws := &stubRelayWorkspaceService{}
	wt := &stubRelayWorktreeService{createdPath: "/work/custom-template-wt"}
	targetSvcs := &app.Services{
		Workspace: ws,
		Worktree:  wt,
		Diff:      &unsupportedReviewDiffService{},
	}

	var emptyRoots atomic.Bool
	var winSep atomic.Bool
	provider := &stubRelayProvider{
		resolve: func(targetID string) (server.RelayTarget, error) {
			roots := []string{"/work"}
			if emptyRoots.Load() {
				roots = nil
			}
			sep := "/"
			if winSep.Load() {
				sep = `\`
			}
			return server.RelayTarget{
				ID:       targetID,
				Name:     "Linux Dev",
				OS:       "linux",
				PathSep:  sep,
				Roots:    roots,
				Services: targetSvcs,
			}, nil
		},
	}

	cfg := config.Default()
	cfg.Roots = []string{root}
	h, err := server.NewHandler(server.Config{
		AppConfig:        cfg,
		LockedRoots:      true,
		RelayProvider:    provider,
		MaxRelaySessions: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 1. Empty roots on relay target fails closed during Hello.
	emptyRoots.Store(true)
	cEmpty := dialPipeToHandler(t, h)
	var hello rpc.HelloResponse
	if err := cEmpty.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		TargetHostID:    "dev",
	}, &hello); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("empty-roots relay Hello = %v, want ErrPermissionDenied", err)
	}
	_ = cEmpty.Close()
	emptyRoots.Store(false)

	// 2. Normal POSIX relay session: backslash filename and trailing space are preserved verbatim.
	c1, c1Done := dialPipeToHandlerWithDone(t, h)
	if err := c1.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		TargetHostID:    "dev",
	}, &hello); err != nil {
		t.Fatalf("relay Hello: %v", err)
	}

	for _, rawPath := range []string{`/work/a\b`, `/work/repo `} {
		var res server.OpResult[model.RepoSummary]
		if err := c1.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: rawPath}, &res); err != nil {
			t.Fatalf("RefreshRepo(%q): %v", rawPath, err)
		}
		if res.Value.Path != rawPath {
			t.Fatalf("POSIX path rewritten: got %q, want %q", res.Value.Path, rawPath)
		}
	}

	// Control char and traversal must be rejected.
	for _, bad := range []string{"/work/bad\x00path", "/work/../etc/passwd", "relative/path"} {
		var sum model.RepoSummary
		if err := c1.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: bad}, &sum); !errors.Is(err, rpc.ErrPermissionDenied) {
			t.Fatalf("RefreshRepo(%q) = %v, want ErrPermissionDenied", bad, err)
		}
	}

	// 3. Worktree.Create: empty TargetPath passes through as "" so Linux applies its own worktree_template;
	// relative TargetPath resolves against repoPath and rejects escaping roots.
	var created model.WorktreeInfo
	if err := c1.Call(t.Context(), server.MethodWorktreeCreate, server.WorktreeCreateReq{
		RepoPath: "/work/app",
		Opts:     worktree.CreateOptions{Branch: "feat/x", TargetPath: ""},
	}, &created); err != nil {
		t.Fatalf("Worktree.Create(empty): %v", err)
	}
	if err := c1.Call(t.Context(), server.MethodWorktreeCreate, server.WorktreeCreateReq{
		RepoPath: "/work/app",
		Opts:     worktree.CreateOptions{Branch: "feat/y", TargetPath: "../app-y"},
	}, &created); err != nil {
		t.Fatalf("Worktree.Create(relative): %v", err)
	}
	if err := c1.Call(t.Context(), server.MethodWorktreeCreate, server.WorktreeCreateReq{
		RepoPath: "/work/app",
		Opts:     worktree.CreateOptions{Branch: "feat/evil", TargetPath: "../../etc/evil"},
	}, &created); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("Worktree.Create(escape) = %v, want ErrPermissionDenied", err)
	}
	wt.mu.Lock()
	gotTargets := slices.Clone(wt.createTargets)
	wt.mu.Unlock()
	if !slices.Equal(gotTargets, []string{"", "/work/app-y"}) {
		t.Fatalf("forwarded Worktree.Create targets = %q, want [\"\" \"/work/app-y\"]", gotTargets)
	}

	// 4. ReviewChanges returning errors.ErrUnsupported remaps to rpc.ErrMethodNotFound.
	var review diff.Review
	if err := c1.Call(t.Context(), server.MethodDiffReviewChanges, server.ReviewChangesReq{
		RepoPath: "/work/app",
	}, &review); !errors.Is(err, rpc.ErrMethodNotFound) {
		t.Fatalf("ReviewChanges ErrUnsupported = %v, want rpc.ErrMethodNotFound", err)
	}

	// 5. MaxRelaySessions=1 blocks a 2nd relay session while direct Peer session still succeeds.
	c2 := dialPipeToHandler(t, h)
	if err := c2.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		TargetHostID:    "dev",
	}, &hello); err == nil {
		t.Fatal("2nd relay session should be rejected by MaxRelaySessions=1")
	}
	cDirect := dialPipeToHandler(t, h)
	if err := cDirect.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
	}, &hello); err != nil {
		t.Fatalf("direct Peer Hello should still succeed when relay slots are full: %v", err)
	}
	_ = c1.Close()
	<-c1Done

	// 6. Non-POSIX target PathSep fails closed on repo access.
	winSep.Store(true)
	cWin := dialPipeToHandler(t, h)
	if err := cWin.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		TargetHostID:    "dev",
	}, &hello); err != nil {
		t.Fatalf("winSep Hello: %v", err)
	}
	var sum model.RepoSummary
	if err := cWin.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: "/work/app"}, &sum); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("non-POSIX relay RefreshRepo = %v, want ErrPermissionDenied", err)
	}
}

func TestRelayCloseTargetADoesNotAbortTargetBHandshake(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	wsB := &stubRelayWorkspaceService{scanResult: []model.RepoSummary{{Path: "/work/b", Name: "b"}}}
	enteredB := make(chan struct{})
	releaseB := make(chan struct{})

	provider := &stubRelayProvider{
		resolve: func(targetID string) (server.RelayTarget, error) {
			if targetID == "B" {
				close(enteredB)
				<-releaseB
			}
			return server.RelayTarget{
				ID:       targetID,
				Name:     "Linux " + targetID,
				OS:       "linux",
				PathSep:  "/",
				Roots:    []string{"/work"},
				Services: &app.Services{Workspace: wsB},
				IsValid:  func() bool { return true },
			}, nil
		},
	}

	cfg := config.Default()
	cfg.Roots = []string{root}
	connB, h := startPipeHandler(t, server.Config{
		AppConfig:     cfg,
		LockedRoots:   true,
		RelayProvider: provider,
	})

	errCh := make(chan error, 1)
	go func() {
		var hello rpc.HelloResponse
		errCh <- connB.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
			ProtocolVersion: rpc.ProtocolVersion,
			TargetHostID:    "B",
		}, &hello)
	}()

	<-enteredB
	// Closing target A must NOT abort concurrent valid handshake for target B.
	h.CloseRelaySessions("A")
	close(releaseB)

	if err := <-errCh; err != nil {
		t.Fatalf("target B Hello failed after CloseRelaySessions(A): %v", err)
	}
	var repos []model.RepoSummary
	if err := connB.Call(t.Context(), server.MethodWorkspaceScanAll, nil, &repos); err != nil || len(repos) != 1 || repos[0].Path != "/work/b" {
		t.Fatalf("target B ScanAll after CloseRelaySessions(A) = %+v err=%v", repos, err)
	}
}

func TestRelaySafeRemovePurgesAllEntriesAndBlocksStaleList(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	ws := &stubRelayWorkspaceService{}
	staleEntered := make(chan struct{})
	releaseStale := make(chan struct{})
	var blockNextList atomic.Bool

	wt := &stubRelayWorktreeService{
		listResult: []model.WorktreeInfo{
			{Path: "/work/app", IsMain: true},
			{Path: "/linked/wt-a", Branch: "feat-a"},
			{Path: "/linked/wt-b", Branch: "feat-b"},
		},
		onList: func(_ string) {
			if blockNextList.CompareAndSwap(true, false) {
				close(staleEntered)
				<-releaseStale
			}
		},
	}
	provider := &stubRelayProvider{
		resolve: func(targetID string) (server.RelayTarget, error) {
			return server.RelayTarget{
				ID:       targetID,
				Name:     "Linux Dev",
				OS:       "linux",
				PathSep:  "/",
				Roots:    []string{"/work"},
				Services: &app.Services{Workspace: ws, Worktree: wt},
			}, nil
		},
	}

	cfg := config.Default()
	cfg.Roots = []string{root}
	conn, _ := startPipeHandler(t, server.Config{
		AppConfig:     cfg,
		LockedRoots:   true,
		RelayProvider: provider,
	})

	var hello rpc.HelloResponse
	if err := conn.Call(t.Context(), rpc.MethodSessionHello, rpc.HelloRequest{
		ProtocolVersion: rpc.ProtocolVersion,
		TargetHostID:    "dev",
	}, &hello); err != nil {
		t.Fatalf("relay Hello: %v", err)
	}

	// Populate knownWorktrees from BOTH main repo and outside-root linked wt-b (both include /linked/wt-a).
	var wts []model.WorktreeInfo
	if err := conn.Call(t.Context(), server.MethodWorktreeList, server.RepoPathReq{RepoPath: "/work/app"}, &wts); err != nil {
		t.Fatalf("Worktree.List(app): %v", err)
	}
	if err := conn.Call(t.Context(), server.MethodWorktreeList, server.RepoPathReq{RepoPath: "/linked/wt-b"}, &wts); err != nil {
		t.Fatalf("Worktree.List(wt-b): %v", err)
	}

	// Start a stale Worktree.List BEFORE SafeRemove that will finish AFTER SafeRemove.
	blockNextList.Store(true)
	staleDone := make(chan error, 1)
	go func() {
		var list []model.WorktreeInfo
		staleDone <- conn.Call(t.Context(), server.MethodWorktreeList, server.RepoPathReq{RepoPath: "/work/app"}, &list)
	}()
	<-staleEntered

	// Remove /linked/wt-a via /work/app; must purge /linked/wt-a from ALL entries (both /work/app and /linked/wt-b).
	if err := conn.Call(t.Context(), server.MethodWorktreeSafeRemove, server.WorktreeSafeRemoveReq{
		RepoPath:     "/work/app",
		WorktreePath: "/linked/wt-a",
	}, nil); err != nil {
		t.Fatalf("SafeRemove(wt-a): %v", err)
	}

	// Immediately after SafeRemove, /linked/wt-a must be denied (not left alive under /linked/wt-b!).
	var res server.OpResult[model.RepoSummary]
	if err := conn.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: "/linked/wt-a"}, &res); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("RefreshRepo(wt-a) immediately after SafeRemove = %v, want ErrPermissionDenied", err)
	}

	// Now let the pre-removal Worktree.List complete: it MUST NOT re-inject /linked/wt-a!
	close(releaseStale)
	if err := <-staleDone; err != nil {
		t.Fatalf("stale Worktree.List failed: %v", err)
	}
	if err := conn.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: "/linked/wt-a"}, &res); !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("RefreshRepo(wt-a) after stale pre-removal List = %v, want ErrPermissionDenied", err)
	}
	// Sibling /linked/wt-b must remain authorized.
	if err := conn.Call(t.Context(), server.MethodWorkspaceRefreshRepo, server.RepoPathReq{RepoPath: "/linked/wt-b"}, &res); err != nil {
		t.Fatalf("RefreshRepo(wt-b) should remain allowed: %v", err)
	}
}
