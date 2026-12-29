package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/health"
	"grove/internal/core/highlight"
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

func installGUICountingGit(t *testing.T, logPath, hook string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("counting git wrapper requires POSIX sh")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "git")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nprintf '%%s\\t%%s\\n' \"$PWD\" \"$*\" >> %q\n%s\nexec %q \"$@\"\n", logPath, hook, realGit)
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func countGUIStatusCallsByRepo(t *testing.T, logPath, repoPath string) int {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	wantDir := repoPath
	if realDir, err := filepath.EvalSymlinks(repoPath); err == nil {
		wantDir = realDir
	}
	count := 0
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		dir, args, ok := strings.Cut(line, "\t")
		if !ok || !strings.Contains(args, "status --porcelain=v2 --branch -z") {
			continue
		}
		if realDir, err := filepath.EvalSymlinks(dir); err == nil {
			dir = realDir
		}
		if dir == wantDir {
			count++
		}
	}
	return count
}

func testControllerWithRunner(t *testing.T, cfg *config.Config, runner *gitexec.Runner) *stateHarness {
	t.Helper()
	bus := eventbus.New()
	wts := worktree.NewService(runner, cfg)
	hl := highlight.NewDefault()
	changed := make(chan struct{}, 1)
	dirty := make(chan int, 32)
	c := NewController(cfg, bus, workspace.NewService(runner, cfg, bus, wts), wts,
		diff.NewService(runner, cfg, hl), history.NewService(runner, cfg, hl), health.NewService(runner, cfg, bus), branch.NewService(runner, bus),
		stash.NewService(runner, cfg, hl), filepath.Join(t.TempDir(), "config.toml"),
		func() {
			select {
			case changed <- struct{}{}:
			default:
			}
		}, func(count int) { dirty <- count })
	t.Cleanup(c.Close)
	return &stateHarness{Controller: c, act: c.Actions(), changed: changed, dirty: dirty}
}

func TestFocusOverlapAndSequentialCompletionReuse(t *testing.T) {
	// Isolate shared scan cache and prevent cold -race exec jitter from triggering Fix 2 optional-lock drift.
	t.Setenv("GIT_OPTIONAL_LOCKS", "0")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	root := testRoot(t)
	alpha := initRepo(t, root, "client/alpha")
	beta := initRepo(t, root, "server/beta")

	logDir := t.TempDir()
	logPath := filepath.Join(logDir, "git.log")
	slowFlag := filepath.Join(logDir, "slow")
	hook := fmt.Sprintf("case \"$*\" in *\"status --porcelain\"*) if [ -f %q ]; then sleep 0.15; fi ;; esac", slowFlag)
	wrapper := installGUICountingGit(t, logPath, hook)

	cfg := config.Default()
	cfg.Roots = []string{root}
	cfg.Git.Source = config.GitSourceCustom
	cfg.Git.GitPath = wrapper
	runner := gitexec.NewRunnerWithOptions(4, gitexec.RunnerOptions{
		GitSource:     config.GitSourceCustom,
		CustomGitPath: wrapper,
	})
	t.Cleanup(runner.Close)

	h := testControllerWithRunner(t, cfg, runner)
	h.scan(t, 2)
	h.act.SelectRepo(alpha)
	h.await(t, "alpha selected", func(vm views.ViewModel) bool {
		return vm.SelectedRepoPath == alpha && vm.SelectedWorktreePath == alpha && !vm.BranchesLoading
	})

	waitFocusSettled := func(step string, extra func(views.ViewModel) bool) {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			h.mu.Lock()
			busy := h.focusScanRunning || len(h.silentRefreshes) > 0
			h.mu.Unlock()
			vm := h.Snapshot()
			if !busy && (extra == nil || extra(vm)) {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for focus settle (%s)", step)
	}

	// 1. Overlapping focus pass: silent refresh on selected alpha + ScanAll on focus coalesce to 1 status call on alpha.
	if err := os.WriteFile(slowFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, beta, "overlap-edit.txt", "beta edit\n")
	h.change(func() { h.lastFocusScan = time.Time{} })
	h.OnWindowFocus()
	waitFocusSettled("overlap", func(vm views.ViewModel) bool {
		r := repoIn(vm, beta)
		return r != nil && r.UntrackedCount == 1
	})
	if got := countGUIStatusCallsByRepo(t, logPath, alpha); got != 1 {
		raw, _ := os.ReadFile(logPath)
		t.Fatalf("overlap focus status calls on selected alpha = %d, want 1\nlog:\n%s", got, string(raw))
	}
	if got := countGUIStatusCallsByRepo(t, logPath, beta); got != 1 {
		t.Fatalf("overlap focus status calls on unselected beta = %d, want 1", got)
	}

	// 2. Sequential completion within the same focus pass: silent refresh completes before ScanAll starts,
	// and scanOnFocusLocked reuses that pass's fresh result via WithSameInstanceReuseSince(focusStartedAt).
	_ = os.Remove(slowFlag)
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, beta, "seq-edit.txt", "beta edit 2\n")
	focusStartedAt := time.Now()
	h.change(func() {
		h.lastFocusScan = time.Time{}
		h.refreshHostRepoSilentlyWithFocusLocked(app.LocalHostID, alpha, true, focusStartedAt)
	})
	waitFocusSettled("sequential silent refresh", nil)
	if got := countGUIStatusCallsByRepo(t, logPath, alpha); got != 1 {
		t.Fatalf("silent refresh status calls on alpha = %d, want 1", got)
	}
	h.change(func() {
		h.scanOnFocusLocked(focusStartedAt)
	})
	waitFocusSettled("sequential scanOnFocus", func(vm views.ViewModel) bool {
		r := repoIn(vm, beta)
		return r != nil && r.UntrackedCount == 2
	})
	if got := countGUIStatusCallsByRepo(t, logPath, alpha); got != 1 {
		t.Fatalf("sequential focus ScanAll re-scanned alpha: calls = %d, want 1", got)
	}
	if got := countGUIStatusCallsByRepo(t, logPath, beta); got != 1 {
		t.Fatalf("sequential focus ScanAll status calls on beta = %d, want 1", got)
	}

	// 3. A subsequent OnWindowFocus captures a newer focusStartedAt and refreshes pure working-tree edits on alpha.
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, alpha, "later-edit.txt", "alpha edit\n")
	h.change(func() { h.lastFocusScan = time.Time{} })
	h.OnWindowFocus()
	waitFocusSettled("subsequent focus", func(vm views.ViewModel) bool {
		r := repoIn(vm, alpha)
		return r != nil && r.UntrackedCount == 1
	})
	if got := countGUIStatusCallsByRepo(t, logPath, alpha); got != 1 {
		t.Fatalf("subsequent focus status calls on alpha = %d, want 1", got)
	}
}

func TestWatcherLocalAndPeerHostTwoPeersDeduplication(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires Darwin kqueue RepoWatcher")
	}
	t.Setenv("GIT_OPTIONAL_LOCKS", "0")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	root := testRoot(t)
	repo := initRepo(t, root, "shared/repo")

	logPath := filepath.Join(t.TempDir(), "git.log")
	wrapper := installGUICountingGit(t, logPath, "")

	cfg := config.Default()
	cfg.Roots = []string{root}
	cfg.Git.Source = config.GitSourceCustom
	cfg.Git.GitPath = wrapper

	bus := eventbus.New()
	svcs := app.NewServices(cfg, bus)
	t.Cleanup(svcs.Close)

	// Start local 250ms RepoWatcher matching GUI timing.
	localUpdated := make(chan model.RepoSummary, 8)
	var localWatchCalls atomic.Int32
	localWatcher, err := workspace.NewRepoWatcher(250*time.Millisecond, func(changedPath string) {
		if changedPath != repo {
			return
		}
		localWatchCalls.Add(1)
		bgCtx := workspace.WithSharedScanCache(gitexec.WithBackground(t.Context()))
		if r, err := svcs.Workspace.RefreshRepo(bgCtx, changedPath); err == nil {
			localUpdated <- r
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(localWatcher.Close)

	// Start PeerHost sharing the exact same app.Services (and its own 300ms RepoWatcher).
	serverStore, err := peer.OpenStore(filepath.Join(t.TempDir(), "server-auth"))
	if err != nil {
		t.Fatal(err)
	}
	host, err := server.NewPeerHost(server.PeerHostConfig{
		Config:     cfg,
		Store:      serverStore,
		Services:   svcs,
		Bus:        bus,
		ServerName: "local-peer-host",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	statuses, err := host.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) != 1 || !statuses[0].Active {
		t.Fatalf("PeerHost.Start: %+v err=%v", statuses, err)
	}
	addr := statuses[0].Address

	connectPeer := func(name string) (*app.Services, chan model.RepoSummary, *atomic.Int32) {
		t.Helper()
		clientStore, err := peer.OpenStore(filepath.Join(t.TempDir(), "client-"+name))
		if err != nil {
			t.Fatal(err)
		}
		pw, err := host.OpenPairingWindow(addr, 30*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		pc, err := peer.NewClient(clientStore)
		if err != nil {
			t.Fatal(err)
		}
		pairRes, err := pc.Pair(t.Context(), pw.InviteURI, name)
		if err != nil {
			t.Fatal(err)
		}
		tlsConn, err := pc.Dial(t.Context(), pairRes.Address, pairRes.ServerFingerprint)
		if err != nil {
			t.Fatal(err)
		}
		rpcConn := rpc.NewConn(tlsConn)
		updates := make(chan model.RepoSummary, 8)
		var watchCalls atomic.Int32
		var peerSvcs *app.Services
		_, peerSvcs, err = client.NewServices(rpcConn, client.ClientOptions{
			HostID:   "peer-" + name,
			HostName: name,
			HostKind: app.HostKindPeer,
			OnWatcherChange: func(changedPath string) {
				if changedPath != repo {
					return
				}
				watchCalls.Add(1)
				go func() {
					bgCtx := workspace.WithSharedScanCache(gitexec.WithBackground(t.Context()))
					if r, err := peerSvcs.Workspace.RefreshRepo(bgCtx, changedPath); err == nil {
						updates <- r
					}
				}()
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(peerSvcs.Close)
		return peerSvcs, updates, &watchCalls
	}

	peerA, peerAUpdates, peerAWatches := connectPeer("peer-a")
	peerB, peerBUpdates, peerBWatches := connectPeer("peer-b")

	// Initial scan registers repo with both watchers.
	repos, err := svcs.Workspace.ScanAll(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	localWatcher.SetRepos(repos)
	if _, err := peerA.Workspace.ScanAll(workspace.WithSharedScanCache(gitexec.WithBackground(t.Context()))); err != nil {
		t.Fatal(err)
	}
	if _, err := peerB.Workspace.ScanAll(workspace.WithSharedScanCache(gitexec.WithBackground(t.Context()))); err != nil {
		t.Fatal(err)
	}

	// Reset git invocation log, then stage a file so both 250ms local watcher and 300ms PeerHost watcher fire.
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, repo, "watched.txt", "trigger\n")
	gitFixture(t, repo, "add", "watched.txt")

	waitStaged := func(name string, ch chan model.RepoSummary) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case r := <-ch:
				if r.StagedCount == 1 {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %s to observe StagedCount=1", name)
			}
		}
	}
	waitStaged("local", localUpdated)
	waitStaged("peerA", peerAUpdates)
	waitStaged("peerB", peerBUpdates)

	// Settle >500ms to prove no notification loop.
	time.Sleep(600 * time.Millisecond)

	if got := countGUIStatusCallsByRepo(t, logPath, repo); got != 1 {
		t.Fatalf("local 250ms + PeerHost 300ms + 2 peers triggered %d git status calls, want 1", got)
	}
	if localWatchCalls.Load() != 1 || peerAWatches.Load() != 1 || peerBWatches.Load() != 1 {
		t.Fatalf("unexpected watcher counts (loop?): local=%d peerA=%d peerB=%d",
			localWatchCalls.Load(), peerAWatches.Load(), peerBWatches.Load())
	}
}
