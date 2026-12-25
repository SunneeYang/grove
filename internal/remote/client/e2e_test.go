package client_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/history"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
	"grove/internal/remote/client"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

type e2eEnv struct {
	root        string
	outsideRoot string
	repo        string
	sess        *client.Session
	svc         *app.Services
	handler     *server.Handler
	serverBus   *eventbus.Bus
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func initTestRepo(t *testing.T, repoDir string) string {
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
	writeFile(t, repoDir, ".git/HEAD", "ref: refs/heads/main\n")
	writeFile(t, repoDir, ".git/config", "[core]\n\trepositoryformatversion = 0\n\tbare = false\n[user]\n\tname = Grove E2E\n\temail = e2e@example.invalid\n")
	large := "package p\n\n" + strings.Repeat("var number = 100\n", 560)
	writeFile(t, repoDir, "large.go", large)
	writeFile(t, repoDir, "base.txt", "line1\nline2\n")

	cfg := config.Default()
	cfg.Roots = []string{filepath.Dir(repoDir)}
	svc := app.NewServices(cfg, eventbus.New())
	defer svc.Close()
	if err := svc.Diff.StageFiles(t.Context(), repoDir, []string{"large.go", "base.txt"}); err != nil {
		t.Fatal(err)
	}
	hash, err := svc.Diff.Commit(t.Context(), repoDir, diff.CommitOptions{Message: "Initial commit"})
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func newPipeE2E(t *testing.T, onWatcher func(string), askPass client.AskPassHandler) e2eEnv {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(root, "alpha", "demo-repo")
	initTestRepo(t, repo)

	cfg := config.Default()
	cfg.Roots = []string{root}
	serverBus := eventbus.New()
	h, err := server.NewHandler(server.Config{
		AppConfig:   cfg,
		Bus:         serverBus,
		LockedRoots: true,
		ServerName:  "pipe-host",
	})
	if err != nil {
		t.Fatal(err)
	}

	cClient, cServer := net.Pipe()
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = h.ServeConn(t.Context(), cServer)
	}()

	rpcConn := rpc.NewConn(cClient)
	sess, svc, err := client.NewServices(rpcConn, client.ClientOptions{
		HostID:          "pipe-1",
		HostName:        "Pipe Host",
		HostKind:        app.HostKindSSH,
		OnWatcherChange: onWatcher,
		AskPass:         askPass,
	})
	if err != nil {
		t.Fatalf("NewServices(pipe): %v", err)
	}
	t.Cleanup(func() {
		svc.Close()
		_ = h.Close()
		<-serveDone
	})
	return e2eEnv{root: root, outsideRoot: outside, repo: repo, sess: sess, svc: svc, handler: h, serverBus: serverBus}
}

func newPeerMTLSE2E(t *testing.T, onWatcher func(string), askPass client.AskPassHandler) e2eEnv {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(root, "alpha", "demo-repo")
	initTestRepo(t, repo)

	cfg := config.Default()
	cfg.Roots = []string{root}
	serverBus := eventbus.New()

	serverStore, err := peer.OpenStore(filepath.Join(t.TempDir(), "server-auth"))
	if err != nil {
		t.Fatal(err)
	}
	clientStore, err := peer.OpenStore(filepath.Join(t.TempDir(), "client-auth"))
	if err != nil {
		t.Fatal(err)
	}

	host, err := server.NewPeerHost(server.PeerHostConfig{
		Config:     cfg,
		Store:      serverStore,
		Bus:        serverBus,
		ServerName: "peer-host",
	})
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := host.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) != 1 || !statuses[0].Active {
		t.Fatalf("PeerHost.Start: %+v err=%v", statuses, err)
	}
	addr := statuses[0].Address

	// Complete real mTLS 1.3 single-use invite pairing first, then trusted reconnect!
	pw, err := host.OpenPairingWindow(addr, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := peer.NewClient(clientStore)
	if err != nil {
		t.Fatal(err)
	}
	pairRes, err := pc.Pair(t.Context(), pw.InviteURI, "test-client")
	if err != nil {
		t.Fatalf("peer.Pair: %v", err)
	}
	tlsConn, err := pc.Dial(t.Context(), pairRes.Address, pairRes.ServerFingerprint)
	if err != nil {
		t.Fatalf("peer.Dial trusted reconnect: %v", err)
	}

	rpcConn := rpc.NewConn(tlsConn)
	sess, svc, err := client.NewServices(rpcConn, client.ClientOptions{
		HostID:          "peer-1",
		HostName:        pairRes.ServerName,
		HostKind:        app.HostKindPeer,
		Address:         pairRes.Address,
		OnWatcherChange: onWatcher,
		AskPass:         askPass,
	})
	if err != nil {
		t.Fatalf("NewServices(peer): %v", err)
	}
	t.Cleanup(func() {
		svc.Close()
		_ = host.Close()
	})
	return e2eEnv{root: root, outsideRoot: outside, repo: repo, sess: sess, svc: svc, handler: host.Handler(), serverBus: serverBus}
}

func TestE2ERemoteServicesOverPipeAndPeerMTLS(t *testing.T) {
	transports := []struct {
		name  string
		setup func(t *testing.T, onWatcher func(string), askPass client.AskPassHandler) e2eEnv
	}{
		{name: "net_pipe", setup: newPipeE2E},
		{name: "peer_mtls", setup: newPeerMTLSE2E},
	}

	for _, tc := range transports {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			watcherCh := make(chan string, 4)
			env := tc.setup(t, func(repoPath string) {
				select {
				case watcherCh <- repoPath:
				default:
				}
			}, nil)

			// HostMeta & Toolchain.
			meta := env.sess.Meta()
			if meta.ProtocolVersion != rpc.ProtocolVersion || meta.OS == "" || meta.PathSep == "" {
				t.Fatalf("unexpected HostMeta: %+v", meta)
			}
			tcInfo, err := env.sess.Toolchain(ctx)
			if err != nil || tcInfo.GitVersion == "" {
				t.Fatalf("Toolchain: %+v err=%v", tcInfo, err)
			}

			// 1. Workspace scan, discover, cache, CheckPathExists, OpenExternal local denial.
			repos, err := env.svc.Workspace.ScanAll(ctx)
			if err != nil || len(repos) != 1 || repos[0].Name != "demo-repo" {
				t.Fatalf("ScanAll: repos=%+v err=%v", repos, err)
			}
			if cached := env.svc.Workspace.GetCached(); len(cached) != 1 || cached[0].Path != env.repo {
				t.Fatalf("GetCached = %+v", cached)
			}
			locs, err := env.svc.Workspace.Discover(ctx)
			if err != nil || len(locs) != 1 {
				t.Fatalf("Discover: %+v err=%v", locs, err)
			}
			if ok, err := env.svc.Workspace.CheckPathExists(ctx, env.repo); err != nil || !ok {
				t.Fatalf("CheckPathExists(repo) = %v, %v", ok, err)
			}
			if ok, err := env.svc.Workspace.CheckPathExists(ctx, filepath.Join(env.root, "missing")); err != nil || ok {
				t.Fatalf("CheckPathExists(missing) = %v, %v", ok, err)
			}
			if _, err := env.svc.Workspace.CheckPathExists(ctx, env.outsideRoot); !errors.Is(err, rpc.ErrPermissionDenied) {
				t.Fatalf("CheckPathExists(outside) = %v, want ErrPermissionDenied", err)
			}
			if err := env.svc.Workspace.OpenExternal(ctx, env.repo, workspace.ToolFinder); !errors.Is(err, client.ErrRemoteUnsupported) {
				t.Fatalf("OpenExternal = %v, want ErrRemoteUnsupported", err)
			}
			if err := env.svc.Workspace.OpenExternalApp(ctx, env.repo, "Cursor"); !errors.Is(err, client.ErrRemoteUnsupported) {
				t.Fatalf("OpenExternalApp = %v, want ErrRemoteUnsupported", err)
			}

			// 2. Diff: two-phase streaming PublishPreview + Stage/Unstage/Commit.
			origBytes, err := os.ReadFile(filepath.Join(env.repo, "large.go"))
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, env.repo, "large.go", strings.ReplaceAll(string(origBytes), "100", "200"))

			changes, err := env.svc.Diff.ListChanges(ctx, env.repo)
			if err != nil || !slices.ContainsFunc(changes, func(c model.FileChange) bool { return c.Path == "large.go" }) {
				t.Fatalf("ListChanges: %+v err=%v", changes, err)
			}

			var previewCount atomic.Int32
			var previewDiff model.FileDiff
			finalDiff, err := env.svc.Diff.GetFileDiff(ctx, env.repo, "large.go", diff.DiffOptions{
				Highlight: true,
				PublishPreview: func(p model.FileDiff) {
					previewCount.Add(1)
					previewDiff = p
				},
			})
			if err != nil {
				t.Fatalf("GetFileDiff streaming: %v", err)
			}
			if previewCount.Load() == 0 || len(previewDiff.Hunks) == 0 {
				t.Fatalf("expected streamed preview before final diff, count=%d hunks=%d", previewCount.Load(), len(previewDiff.Hunks))
			}
			if len(finalDiff.Hunks) == 0 || len(finalDiff.NewLines) == 0 {
				t.Fatalf("expected enhanced final diff, hunks=%d newLines=%d", len(finalDiff.Hunks), len(finalDiff.NewLines))
			}

			// Stage, unstage, re-stage, commit.
			if err := env.svc.Diff.StageFiles(ctx, env.repo, []string{"large.go"}); err != nil {
				t.Fatalf("StageFiles: %v", err)
			}
			if err := env.svc.Diff.UnstageFiles(ctx, env.repo, []string{"large.go"}); err != nil {
				t.Fatalf("UnstageFiles: %v", err)
			}
			if err := env.svc.Diff.StageFiles(ctx, env.repo, []string{"large.go"}); err != nil {
				t.Fatalf("re-StageFiles: %v", err)
			}
			commitHash, err := env.svc.Diff.Commit(ctx, env.repo, diff.CommitOptions{Message: "Update large.go"})
			if err != nil || commitHash == "" {
				t.Fatalf("Commit: hash=%q err=%v", commitHash, err)
			}

			// 3. History.
			commits, err := env.svc.History.ListCommits(ctx, env.repo, history.CommitQuery{Limit: 10})
			if err != nil || len(commits) < 2 {
				t.Fatalf("ListCommits: len=%d err=%v", len(commits), err)
			}
			detail, err := env.svc.History.GetCommitDetail(ctx, env.repo, commitHash)
			if err != nil || detail.Subject != "Update large.go" {
				t.Fatalf("GetCommitDetail: %+v err=%v", detail, err)
			}
			cFiles, err := env.svc.History.GetCommitFiles(ctx, env.repo, commitHash)
			if err != nil || len(cFiles) != 1 || cFiles[0].Path != "large.go" {
				t.Fatalf("GetCommitFiles: %+v err=%v", cFiles, err)
			}

			// 4. Branch ops + ALL 5 error restorations.
			// 4a. ErrBranchNotMerged: create unmerged branch with a commit, switch back, delete force=false.
			if _, err := env.svc.Branch.CreateBranch(ctx, env.repo, "unmerged-feat", "", true); err != nil {
				t.Fatalf("CreateBranch: %v", err)
			}
			writeFile(t, env.repo, "feat.txt", "unmerged\n")
			if err := env.svc.Diff.StageFiles(ctx, env.repo, []string{"feat.txt"}); err != nil {
				t.Fatal(err)
			}
			if _, err := env.svc.Diff.Commit(ctx, env.repo, diff.CommitOptions{Message: "feat commit"}); err != nil {
				t.Fatal(err)
			}
			if _, err := env.svc.Branch.Switch(ctx, env.repo, "main"); err != nil {
				t.Fatalf("Switch main: %v", err)
			}
			checkRes, err := env.svc.Branch.CheckConflicts(ctx, env.repo, model.ConflictCheckRequest{
				Kind:      model.ConflictCheckMerge,
				SourceRef: "unmerged-feat",
				TargetRef: "main",
			})
			if err != nil || checkRes.Status != model.ConflictCheckClean || !checkRes.CanFastForward {
				t.Fatalf("CheckConflicts over RPC = %+v, err=%v", checkRes, err)
			}
			if _, err := env.svc.Branch.DeleteBranch(ctx, env.repo, "unmerged-feat", false, ""); !errors.Is(err, branch.ErrBranchNotMerged) {
				t.Fatalf("DeleteBranch(force=false) = %v, want ErrBranchNotMerged", err)
			}

			// 4b. ErrDirtyWorkingTree: dirty repo + MergeBranchInto another branch.
			writeFile(t, env.repo, "base.txt", "dirty change\n")
			if _, err := env.svc.Branch.MergeBranchInto(ctx, env.repo, "main", "unmerged-feat", false); !errors.Is(err, branch.ErrDirtyWorkingTree) {
				t.Fatalf("MergeBranchInto(dirty) = %v, want ErrDirtyWorkingTree", err)
			}

			// 5. Stash save, list, get files, pop (cleans up dirty change).
			if _, err := env.svc.Stash.Save(ctx, env.repo, stash.SaveOptions{Message: "wip"}); err != nil {
				t.Fatalf("Stash.Save: %v", err)
			}
			stashes, err := env.svc.Stash.List(ctx, env.repo)
			if err != nil || len(stashes) != 1 {
				t.Fatalf("Stash.List: %+v err=%v", stashes, err)
			}
			sFiles, err := env.svc.Stash.GetFiles(ctx, env.repo, stashes[0].Ref)
			if err != nil || len(sFiles) == 0 {
				t.Fatalf("Stash.GetFiles: %+v err=%v", sFiles, err)
			}
			if err := env.svc.Stash.Drop(ctx, env.repo, stashes[0].Ref); err != nil {
				t.Fatalf("Stash.Drop: %v", err)
			}

			// 4c. *gitexec.GitError restoration: switch to non-existent branch.
			_, err = env.svc.Branch.Switch(ctx, env.repo, "definitely-no-such-branch")
			var gitErr *gitexec.GitError
			if !errors.As(err, &gitErr) || gitErr.ExitCode == 0 {
				t.Fatalf("Switch(missing) = %v (%T), want *gitexec.GitError", err, err)
			}

			// 4d. context.Canceled restoration.
			canceledCtx, cancelNow := context.WithCancel(ctx)
			cancelNow()
			if _, err := env.svc.Branch.ListBranches(canceledCtx, env.repo); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled ListBranches = %v, want context.Canceled", err)
			}

			// 6. Worktree: Create inside root, Create outside root rejected, SafeRemove ErrWorktreeDirty + Force.
			wtTarget := filepath.Join(env.root, "alpha", "demo-repo-wt1")
			wt, err := env.svc.Worktree.Create(ctx, env.repo, worktree.CreateOptions{
				Branch:     "wt-branch",
				NewBranch:  true,
				TargetPath: wtTarget,
			})
			if err != nil || wt.Path != wtTarget {
				t.Fatalf("Worktree.Create: %+v err=%v", wt, err)
			}
			if _, err := env.svc.Worktree.Create(ctx, env.repo, worktree.CreateOptions{
				Branch:     "wt-escape",
				NewBranch:  true,
				TargetPath: filepath.Join(env.outsideRoot, "wt-escape"),
			}); !errors.Is(err, rpc.ErrPermissionDenied) {
				t.Fatalf("Worktree.Create outside root = %v, want ErrPermissionDenied", err)
			}
			wts, err := env.svc.Worktree.List(ctx, env.repo)
			if err != nil || len(wts) != 2 {
				t.Fatalf("Worktree.List: %+v err=%v", wts, err)
			}
			// Make worktree dirty -> SafeRemove(Force=false) restores ErrWorktreeDirty!
			writeFile(t, wtTarget, "dirty.txt", "uncommitted\n")
			if err := env.svc.Worktree.SafeRemove(ctx, env.repo, wtTarget, worktree.RemoveOptions{Force: false}); !errors.Is(err, worktree.ErrWorktreeDirty) {
				t.Fatalf("SafeRemove(dirty, Force=false) = %v, want ErrWorktreeDirty", err)
			}
			if err := env.svc.Worktree.SafeRemove(ctx, env.repo, wtTarget, worktree.RemoveOptions{Force: true, DeleteBranch: true}); err != nil {
				t.Fatalf("SafeRemove(Force=true): %v", err)
			}

			// 7. Health & GitFlow.
			gfCfg, err := env.svc.GitFlow.Detect(ctx, env.repo)
			if err != nil || gfCfg.FeaturePrefix == "" {
				t.Fatalf("GitFlow.Detect: %+v err=%v", gfCfg, err)
			}
			if kind, short, ok := env.svc.GitFlow.MatchBranch(gfCfg, "feature/login"); !ok || kind != model.FlowFeature || short != "login" {
				t.Fatalf("GitFlow.MatchBranch = %v %q %v", kind, short, ok)
			}
			hReport, err := env.svc.Health.CheckRepo(ctx, env.repo)
			if err != nil || hReport.RepoName != "demo-repo" {
				t.Fatalf("Health.CheckRepo: %+v err=%v", hReport, err)
			}
			mRes, err := env.svc.Health.RunMaintenance(ctx, env.repo, model.MaintenanceOptions{DryRun: true, PackRefs: true})
			if err != nil || !mRes.DryRun || len(mRes.Steps) == 0 {
				t.Fatalf("Health.RunMaintenance: %+v err=%v", mRes, err)
			}

			// 8. LFS presence via app.CheckLFSDiffPresence over remote LFSService!
			const oid = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
			ptrText := "version https://git-lfs.github.com/spec/v1\noid sha256:" + oid + "\nsize 2048\n"
			ptrDiff := func(path string) model.FileDiff {
				return model.FileDiff{
					Path: path,
					Hunks: []model.DiffHunk{{
						OldStart: 1, NewStart: 1,
						Lines: []model.DiffLine{
							{Kind: model.DiffAddition, Text: "version https://git-lfs.github.com/spec/v1"},
							{Kind: model.DiffAddition, Text: "oid sha256:" + oid},
							{Kind: model.DiffAddition, Text: "size 2048"},
						},
					}},
				}
			}
			writeFile(t, env.repo, "assets/ptr.bin", ptrText)
			writeFile(t, env.repo, "assets/full.bin", "actual binary payload")
			if got := app.CheckLFSDiffPresence(ctx, env.svc.LFS, env.repo, ptrDiff("assets/ptr.bin")); got != app.LFSLocalPointer {
				t.Fatalf("remote CheckLFSDiffPresence(ptr) = %v, want LFSLocalPointer", got)
			}
			if got := app.CheckLFSDiffPresence(ctx, env.svc.LFS, env.repo, ptrDiff("assets/full.bin")); got != app.LFSLocalDownloaded {
				t.Fatalf("remote CheckLFSDiffPresence(full) = %v, want LFSLocalDownloaded", got)
			}

			// 9. Auth proxy read-only vs denied writes.
			if _, err := env.svc.Auth.GetGlobalIdentity(ctx); err != nil {
				t.Fatalf("Auth.GetGlobalIdentity: %v", err)
			}
			if err := env.svc.Auth.SetGlobalIdentity(ctx, struct{ Name, Email string }{Name: "x"}); !errors.Is(err, rpc.ErrPermissionDenied) {
				t.Fatalf("Auth.SetGlobalIdentity = %v, want ErrPermissionDenied", err)
			}

			// 10. Eventbus & Watcher forwarding.
			evCh, unsub := env.sess.Bus().Subscribe(8)
			defer unsub()
			env.serverBus.Publish(model.Event{Type: model.EventRepoUpdated, At: time.Now(), RepoPath: env.repo})
			select {
			case gotEv := <-evCh:
				if gotEv.Type != model.EventRepoUpdated || gotEv.RepoPath != env.repo {
					t.Fatalf("unexpected forwarded event: %+v", gotEv)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for forwarded eventbus event")
			}

			env.handler.NotifyWatcherChange(env.repo)
			select {
			case gotPath := <-watcherCh:
				if gotPath != env.repo {
					t.Fatalf("watcher path = %q, want %q", gotPath, env.repo)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for forwarded watcher change")
			}
		})
	}
}

func TestCheckedRemovalNeverFallsBackToLegacyPath(t *testing.T) {
	local, remote := net.Pipe()
	mux := rpc.NewMux()
	mux.Handle(rpc.MethodSessionHello, func(context.Context, *rpc.Request) (any, error) {
		return rpc.HelloResponse{ProtocolVersion: rpc.ProtocolVersion}, nil
	})
	var calls atomic.Int32
	mux.Handle(server.MethodWorktreeSafeRemove, func(context.Context, *rpc.Request) (any, error) {
		calls.Add(1)
		return struct{}{}, nil
	})
	legacy := rpc.NewConn(remote, rpc.WithMux(mux))
	defer legacy.Close()
	sess, svc, err := client.NewServices(rpc.NewConn(local), client.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	err = svc.Worktree.SafeRemove(t.Context(), "/repo", "/wt", worktree.RemoveOptions{ExpectedBranch: "other", ExpectedHead: "123"})
	if err == nil || !strings.Contains(err.Error(), "Update Grove") || calls.Load() != 0 {
		t.Fatalf("unsafe legacy removal: %v, calls %d", err, calls.Load())
	}
	if err := svc.Worktree.SafeRemove(t.Context(), "/repo", "/wt", worktree.RemoveOptions{}); err != nil || calls.Load() != 1 {
		t.Fatalf("legacy desktop removal broken: %v, calls %d", err, calls.Load())
	}
}

func TestAskPassCausalGuardAndValidNetworkOp(t *testing.T) {
	cClient, cServer := net.Pipe()
	defer cClient.Close()
	defer cServer.Close()

	var serverConn *rpc.Conn
	allowPrompt := make(chan uint64, 1)
	releaseFetch := make(chan struct{})
	releaseScan := make(chan struct{})

	mux := rpc.NewMux()
	mux.Handle(rpc.MethodSessionHello, func(_ context.Context, _ *rpc.Request) (any, error) {
		return rpc.HelloResponse{
			ProtocolVersion: rpc.ProtocolVersion,
			ServerVersion:   "0.5.0",
			HostOS:          "linux",
			HostArch:        "amd64",
			PathSep:         "/",
			Hostname:        "askpass-host",
		}, nil
	})
	mux.Handle(server.MethodWorkspaceFetch, func(ctx context.Context, req *rpc.Request) (any, error) {
		id, _ := rpc.RequestIDFromContext(ctx)
		allowPrompt <- id
		<-releaseFetch
		return struct{}{}, nil
	})
	mux.Handle(server.MethodWorkspaceScanAll, func(ctx context.Context, _ *rpc.Request) (any, error) {
		id, _ := rpc.RequestIDFromContext(ctx)
		allowPrompt <- id
		<-releaseScan
		return []model.RepoSummary{}, nil
	})

	serverConn = rpc.NewConn(cServer, rpc.WithMux(mux))
	defer serverConn.Close()

	var askPassCalls atomic.Int32
	var mu sync.Mutex
	var gotAction string
	var gotPrompt gitexec.AskPassRequest

	clientConn := rpc.NewConn(cClient)
	sess, svc, err := client.NewServices(clientConn, client.ClientOptions{
		HostID:   "askpass-test",
		HostKind: app.HostKindSSH,
		AskPass: func(_ context.Context, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
			askPassCalls.Add(1)
			mu.Lock()
			gotAction = hostAction
			gotPrompt = req
			mu.Unlock()
			return gitexec.AskPassResponse{Value: "s3cr3t-token"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// 1. Unsolicited askpass.Prompt (no active request) MUST be rejected with ErrPermissionDenied.
	var resp rpc.AskPassPromptResponse
	err = serverConn.Call(t.Context(), rpc.MethodAskPassPrompt, rpc.AskPassPromptRequest{
		ParentRequestID: 99999,
		HostAction:      "Fetch",
		Prompt:          "Password:",
		Kind:            gitexec.AskPassHTTPSSecret,
		IsSecret:        true,
	}, &resp)
	if !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("unsolicited askpass = %v, want ErrPermissionDenied", err)
	}
	if askPassCalls.Load() != 0 {
		t.Fatal("UI AskPass callback must NOT be invoked for unsolicited prompt")
	}

	// 2. askpass.Prompt bound to a NON-network RPC (workspace.ScanAll) MUST be rejected!
	scanDone := make(chan error, 1)
	go func() {
		_, err := svc.Workspace.ScanAll(t.Context())
		scanDone <- err
	}()
	scanReqID := <-allowPrompt
	err = serverConn.Call(t.Context(), rpc.MethodAskPassPrompt, rpc.AskPassPromptRequest{
		ParentRequestID: scanReqID,
		HostAction:      "Scan",
		Prompt:          "Password:",
		Kind:            gitexec.AskPassHTTPSSecret,
		IsSecret:        true,
	}, &resp)
	close(releaseScan)
	if scanErr := <-scanDone; scanErr != nil {
		t.Fatalf("ScanAll failed: %v", scanErr)
	}
	if !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("non-network askpass = %v, want ErrPermissionDenied", err)
	}
	if askPassCalls.Load() != 0 {
		t.Fatal("UI AskPass callback must NOT be invoked for non-network RPC")
	}

	// 3. Valid askpass.Prompt causally bound to an in-flight network RPC (workspace.Fetch) SUCCEEDS!
	fetchDone := make(chan error, 1)
	go func() {
		fetchDone <- svc.Workspace.Fetch(t.Context(), "/repo")
	}()
	fetchReqID := <-allowPrompt
	err = serverConn.Call(t.Context(), rpc.MethodAskPassPrompt, rpc.AskPassPromptRequest{ParentRequestID: fetchReqID, HostAction: "Push"}, &resp)
	if !errors.Is(err, rpc.ErrPermissionDenied) || askPassCalls.Load() != 0 {
		t.Fatal("allowed action spoofing")
	}
	err = serverConn.Call(t.Context(), rpc.MethodAskPassPrompt, rpc.AskPassPromptRequest{
		ParentRequestID: fetchReqID,
		HostAction:      "Fetch",
		Prompt:          "Password for 'https://github.com':",
		Kind:            gitexec.AskPassHTTPSSecret,
		IsSecret:        true,
	}, &resp)
	close(releaseFetch)
	if fetchErr := <-fetchDone; fetchErr != nil {
		t.Fatalf("Fetch failed: %v", fetchErr)
	}
	if err != nil {
		t.Fatalf("valid network askpass failed: %v", err)
	}
	if resp.Value != "s3cr3t-token" || resp.Cancelled {
		t.Fatalf("unexpected askpass response: %+v", resp)
	}
	if askPassCalls.Load() != 1 {
		t.Fatalf("askPassCalls = %d, want 1", askPassCalls.Load())
	}
	mu.Lock()
	if gotAction != "Fetch" || !gotPrompt.IsSecret || gotPrompt.Kind != gitexec.AskPassHTTPSSecret {
		t.Fatalf("unexpected callback args: action=%q prompt=%+v", gotAction, gotPrompt)
	}
	mu.Unlock()
}

type askPassTriggerWorkspace struct {
	app.WorkspaceService
	onFetch func(ctx context.Context) error
}

func (w *askPassTriggerWorkspace) Fetch(ctx context.Context, _ string) error {
	return w.onFetch(ctx)
}

func TestServerAskPassReverseBridgeEndToEnd(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(root, "repo")
	initTestRepo(t, repo)

	cfg := config.Default()
	cfg.Roots = []string{root}
	baseSvc := app.NewServices(cfg, eventbus.New())
	defer baseSvc.Close()

	var h *server.Handler
	var gotResp gitexec.AskPassResponse
	var gotErr error
	wrapped := *baseSvc
	wrapped.Workspace = &askPassTriggerWorkspace{
		WorkspaceService: baseSvc.Workspace,
		onFetch: func(ctx context.Context) error {
			gotResp, gotErr = h.AskPassHandler()(ctx, gitexec.AskPassRequest{
				Prompt:   "Password for 'https://git.example.com':",
				Kind:     gitexec.AskPassHTTPSSecret,
				IsSecret: true,
			})
			return gotErr
		},
	}

	var err error
	h, err = server.NewHandler(server.Config{
		AppConfig:   cfg,
		Services:    &wrapped,
		LockedRoots: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Without any active network op, server AskPass bridge returns Cancelled=true safely.
	idleResp, err := h.AskPassHandler()(t.Context(), gitexec.AskPassRequest{Prompt: "Password:", Kind: gitexec.AskPassHTTPSSecret, IsSecret: true})
	if err != nil || !idleResp.Cancelled {
		t.Fatalf("idle AskPassHandler = %+v err=%v, want Cancelled=true", idleResp, err)
	}

	cClient, cServer := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = h.ServeConn(t.Context(), cServer)
	}()

	var gotAction string
	sess, svc, err := client.NewServices(rpc.NewConn(cClient), client.ClientOptions{
		HostID:   "bridge-test",
		HostKind: app.HostKindPeer,
		AskPass: func(_ context.Context, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
			gotAction = hostAction
			return gitexec.AskPassResponse{Value: "bridge-secret"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = sess.Close()
		<-done
	}()

	if err := svc.Workspace.Fetch(t.Context(), repo); err != nil {
		t.Fatalf("Fetch with AskPass bridge: %v", err)
	}
	if gotErr != nil || gotResp.Cancelled || gotResp.Value != "bridge-secret" || gotAction != "Fetch" {
		t.Fatalf("bridge result = %+v err=%v action=%q", gotResp, gotErr, gotAction)
	}
}

func TestHeartbeatDisconnectAndReconnectLoop(t *testing.T) {
	// Verify exponential backoff progression 1s -> 2s -> 4s -> 8s -> 16s -> 30s -> 30s.
	want := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second,
		30 * time.Second,
	}
	var cur time.Duration
	for i, w := range want {
		cur = client.NextBackoff(cur, 0, 0)
		if cur != w {
			t.Fatalf("step %d: NextBackoff = %v, want %v", i, cur, w)
		}
	}

	// Verify heartbeat timeout triggers OnDisconnect once.
	cClient, cServer := net.Pipe()
	defer cClient.Close()
	defer cServer.Close()

	mux := rpc.NewMux()
	mux.Handle(rpc.MethodSessionHello, func(_ context.Context, _ *rpc.Request) (any, error) {
		return rpc.HelloResponse{ProtocolVersion: rpc.ProtocolVersion, ServerVersion: "0.5.0"}, nil
	})
	mux.Handle(rpc.MethodSessionPing, func(ctx context.Context, _ *rpc.Request) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	serverConn := rpc.NewConn(cServer, rpc.WithMux(mux))
	defer serverConn.Close()

	disconnected := make(chan error, 2)
	sess, _, err := client.NewServices(rpc.NewConn(cClient), client.ClientOptions{
		HeartbeatInterval: 40 * time.Millisecond,
		HeartbeatTimeout:  40 * time.Millisecond,
		OnDisconnect: func(err error) {
			disconnected <- err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-disconnected:
		if err == nil {
			t.Fatal("expected non-nil disconnect error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for heartbeat disconnect")
	}
	<-sess.Done()

	// Verify ReconnectLoop retries, connects, and exits cleanly on ctx cancel.
	loopCtx, cancelLoop := context.WithCancel(t.Context())
	var attempts atomic.Int32
	var connected atomic.Int32
	err = client.ReconnectLoop(loopCtx, client.ReconnectConfig{
		InitialBackoff: 10 * time.Millisecond,
		MaxBackoff:     40 * time.Millisecond,
		Connect: func(ctx context.Context) (*client.Session, *app.Services, error) {
			n := attempts.Add(1)
			if n < 3 {
				return nil, nil, errors.New("dial failed")
			}
			p1, p2 := net.Pipe()
			m := rpc.NewMux()
			m.Handle(rpc.MethodSessionHello, func(_ context.Context, _ *rpc.Request) (any, error) {
				return rpc.HelloResponse{ProtocolVersion: rpc.ProtocolVersion, ServerVersion: "0.5.0"}, nil
			})
			m.Handle(rpc.MethodSessionPing, func(_ context.Context, _ *rpc.Request) (any, error) {
				return struct{}{}, nil
			})
			sc := rpc.NewConn(p2, rpc.WithMux(m))
			t.Cleanup(func() { _ = sc.Close() })
			return client.NewServices(rpc.NewConn(p1), client.ClientOptions{
				HeartbeatInterval: time.Second,
				HeartbeatTimeout:  time.Second,
			})
		},
		OnConnected: func(_ *client.Session, _ *app.Services) {
			connected.Add(1)
			cancelLoop()
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ReconnectLoop = %v, want context.Canceled", err)
	}
	if attempts.Load() != 3 || connected.Load() != 1 {
		t.Fatalf("attempts=%d connected=%d, want 3 and 1", attempts.Load(), connected.Load())
	}
}

func TestRefreshLinkedWorktreeDeduplicatesAndPreservesFlags(t *testing.T) {
	ctx := t.Context()
	env := newPipeE2E(t, nil, nil)

	runner := gitexec.NewRunner(1)
	defer runner.Close()
	wtPath := filepath.Join(env.outsideRoot, "demo-linked-wt")
	if _, err := runner.Run(ctx, env.repo, "worktree", "add", "-b", "feat/flags", wtPath); err != nil {
		t.Fatalf("git worktree add: %v", err)
	}

	repos, err := env.svc.Workspace.ScanAll(ctx)
	if err != nil {
		t.Fatalf("ScanAll: %v", err)
	}
	if len(repos) != 1 || len(repos[0].Worktrees) != 2 {
		t.Fatalf("initial ScanAll = %+v, want 1 repo with 2 worktrees", repos)
	}

	// Commit an unmerged change inside the outside linked worktree and lock it.
	writeFile(t, wtPath, "unmerged.txt", "hello\n")
	if err := env.svc.Diff.StageFiles(ctx, wtPath, []string{"unmerged.txt"}); err != nil {
		t.Fatalf("StageFiles: %v", err)
	}
	newHash, err := env.svc.Diff.Commit(ctx, wtPath, diff.CommitOptions{Message: "unmerged worktree commit"})
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if _, err := runner.Run(ctx, env.repo, "worktree", "lock", wtPath); err != nil {
		t.Fatalf("git worktree lock: %v", err)
	}

	refreshed, err := env.svc.Workspace.RefreshRepo(ctx, wtPath)
	if err != nil {
		t.Fatalf("RefreshRepo(wtPath): %v", err)
	}
	if refreshed.HeadSHA != newHash {
		t.Fatalf("refreshed HeadSHA = %q, want %q", refreshed.HeadSHA, newHash)
	}

	cached := env.svc.Workspace.GetCached()
	if len(cached) != 1 {
		t.Fatalf("expected deduplicated single top-level cached repo, got %d: %+v", len(cached), cached)
	}
	var gotWT *model.WorktreeInfo
	for i := range cached[0].Worktrees {
		if cached[0].Worktrees[i].Path == wtPath {
			gotWT = &cached[0].Worktrees[i]
			break
		}
	}
	if gotWT == nil {
		t.Fatalf("linked worktree %q missing from cached parent repo: %+v", wtPath, cached[0].Worktrees)
	}
	if gotWT.HeadSHA != newHash || gotWT.IsMerged || !gotWT.Locked {
		t.Fatalf("cached linked worktree lost metadata: head=%q(want %q) IsMerged=%v Locked=%v",
			gotWT.HeadSHA, newHash, gotWT.IsMerged, gotWT.Locked)
	}
}

func TestRefreshReusedWorktreePathAsIndependentRepo(t *testing.T) {
	ctx := t.Context()
	env := newPipeE2E(t, nil, nil)

	runner := gitexec.NewRunner(1)
	defer runner.Close()
	reusedPath := filepath.Join(env.root, "alpha", "reused-slot")
	if _, err := runner.Run(ctx, env.repo, "worktree", "add", "-b", "feat/temp", reusedPath); err != nil {
		t.Fatalf("git worktree add: %v", err)
	}

	repos, err := env.svc.Workspace.ScanAll(ctx)
	if err != nil {
		t.Fatalf("ScanAll: %v", err)
	}
	if len(repos) != 1 || len(repos[0].Worktrees) != 2 {
		t.Fatalf("initial ScanAll = %+v, want 1 repo with 2 worktrees", repos)
	}

	// Remove the linked worktree and create a brand-new independent Git repo at the exact same path.
	if _, err := runner.Run(ctx, env.repo, "worktree", "remove", "--force", reusedPath); err != nil {
		t.Fatalf("git worktree remove: %v", err)
	}
	initTestRepo(t, reusedPath)

	refreshed, err := env.svc.Workspace.RefreshRepo(ctx, reusedPath)
	if err != nil {
		t.Fatalf("RefreshRepo(reusedPath): %v", err)
	}
	if len(refreshed.Worktrees) != 1 || !refreshed.Worktrees[0].IsMain || refreshed.Worktrees[0].Path != reusedPath {
		t.Fatalf("expected RefreshRepo to report independent main repo, got %+v", refreshed.Worktrees)
	}

	cached := env.svc.Workspace.GetCached()
	if len(cached) != 2 {
		t.Fatalf("expected 2 independent top-level repos after path reuse, got %d: %+v", len(cached), cached)
	}
	var foundIndependent, staleChild bool
	for _, r := range cached {
		if r.Path == reusedPath {
			foundIndependent = true
		}
		if r.Path == env.repo {
			for _, wt := range r.Worktrees {
				if !wt.IsMain && wt.Path == reusedPath {
					staleChild = true
				}
			}
			if r.WorktreeCount != 1 {
				t.Fatalf("old parent WorktreeCount = %d, want 1", r.WorktreeCount)
			}
		}
	}
	if !foundIndependent || staleChild {
		t.Fatalf("reused path cache state invalid: foundIndependent=%v staleChild=%v cached=%+v", foundIndependent, staleChild, cached)
	}
}
