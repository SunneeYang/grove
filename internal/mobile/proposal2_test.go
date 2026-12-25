package mobile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"grove/internal/app"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/history"
	"grove/internal/core/model"
	"grove/internal/remote/runtime"
)

func TestPeerHistoryAutoLoadAndFilter(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()

	// Select in newPeerFixture must auto-load initial History without calling a.History.
	s := c.Snapshot()
	if len(s.Graph) == 0 || s.Graph[0].Hash != s.Target.Head || s.Graph[0].Graph == nil {
		t.Fatalf("expected auto-loaded history with HEAD first, got len=%d target=%v", len(s.Graph), s.Target)
	}

	// Build diverged commits on side and main.
	f.git("checkout", "--", "a")
	f.git("switch", "-c", "side")
	f.put("side.txt", "side\n")
	f.git("add", "side.txt")
	f.git("commit", "-m", "side-only-marker")
	f.git("switch", "main")
	f.put("main.txt", "main\n")
	f.git("add", "main.txt")
	f.git("commit", "-m", "main-only-marker")
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)

	hasSubject := func(items []model.CommitItem, sub string) bool {
		return slices.ContainsFunc(items, func(it model.CommitItem) bool { return it.Subject == sub })
	}
	if !hasSubject(s.Graph, "main-only-marker") || !hasSubject(s.Graph, "side-only-marker") {
		t.Fatalf("all-branches history missing expected commits: %d", len(s.Graph))
	}

	// CurrentBranchOnly excludes commits only on side.
	a.FilterHistory(s.Target, HistoryFilter{CurrentBranchOnly: true})
	s = idle(t, c, false)
	if !s.HistoryFilter.CurrentBranchOnly || !hasSubject(s.Graph, "main-only-marker") || hasSubject(s.Graph, "side-only-marker") {
		t.Fatalf("CurrentBranchOnly filter failed: filter=%+v count=%d", s.HistoryFilter, len(s.Graph))
	}

	// Search across all branches finds side-only-marker.
	a.FilterHistory(s.Target, HistoryFilter{Search: "side-only-marker", CurrentBranchOnly: false})
	s = idle(t, c, false)
	if len(s.Graph) != 1 || s.Graph[0].Subject != "side-only-marker" {
		t.Fatalf("search all branches got %d commits", len(s.Graph))
	}

	// Search with CurrentBranchOnly yields 0 matches cleanly (non-nil empty slice).
	a.FilterHistory(s.Target, HistoryFilter{Search: "side-only-marker", CurrentBranchOnly: true})
	s = idle(t, c, false)
	if len(s.Graph) != 0 || s.Graph == nil {
		t.Fatalf("expected empty non-nil graph, got %#v", s.Graph)
	}

	// Pagination preserves active HistoryFilter.
	runner := gitexec.NewRunner(1)
	defer runner.Close()
	var commits strings.Builder
	for i := range 205 {
		fmt.Fprintf(&commits, "commit refs/heads/bulk\ncommitter Test <test@example.invalid> %d +0000\ndata 16\npaginated-needle\n\n", 1700000000+i)
	}
	if _, err := runner.RunWithStdin(t.Context(), f.repo, []byte(commits.String()), "fast-import", "--quiet"); err != nil {
		t.Fatal(err)
	}
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	a.FilterHistory(s.Target, HistoryFilter{Search: "paginated-needle", CurrentBranchOnly: false})
	s = idle(t, c, false)
	if !s.More || len(s.Graph) != 200 {
		t.Fatalf("filtered page 1: len=%d more=%v", len(s.Graph), s.More)
	}
	a.History(s.Target, true)
	s = idle(t, c, false)
	if s.More || len(s.Graph) != 205 {
		t.Fatalf("filtered page 2: len=%d more=%v", len(s.Graph), s.More)
	}

	// Selecting another target resets HistoryFilter and auto-loads history.
	wt := filepath.Join(filepath.Dir(f.repo), "wt-filter")
	a.CreateWorktree(s.Target, "side", wt, false)
	s = idle(t, c, false)
	a.Select(app.RepoKey{HostID: f.key.HostID, Path: wt})
	s = idle(t, c, false)
	if s.HistoryFilter != (HistoryFilter{}) || len(s.Graph) == 0 {
		t.Fatalf("target change did not reset filter or auto-load history: filter=%+v len=%d", s.HistoryFilter, len(s.Graph))
	}
}

func TestPeerHeadMessageAndAmendZeroStaged(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()
	s := c.Snapshot()

	if s.HeadMessage != "base" {
		t.Fatalf("initial HeadMessage = %q, want %q", s.HeadMessage, "base")
	}

	a.Stage(s.Target, "a", false)
	s = idle(t, c, false)
	fullMsg := "feat: multiline subject\n\nbody line 1\nbody line 2"
	a.Commit(s.Target, fullMsg, false, false)
	s = idle(t, c, false)
	if s.HeadMessage != fullMsg || len(s.Changes) != 0 || s.Repo.Ahead != 1 {
		t.Fatalf("unexpected state after commit: HeadMessage=%q changes=%d ahead=%d", s.HeadMessage, len(s.Changes), s.Repo.Ahead)
	}

	// Amend with 0 staged files succeeds and updates HeadMessage.
	amendedMsg := fullMsg + "\nbody line 3"
	a.Commit(s.Target, amendedMsg, true, false)
	s = idle(t, c, false)
	if s.HeadMessage != amendedMsg || s.Repo.Ahead != 1 {
		t.Fatalf("amend with 0 staged failed: HeadMessage=%q ahead=%d", s.HeadMessage, s.Repo.Ahead)
	}
	if got := strings.TrimSpace(f.git("log", "-1", "--format=%B")); got != amendedMsg {
		t.Fatalf("git HEAD message = %q, want %q", got, amendedMsg)
	}
}

func TestPeerStashesAndStashAndSwitch(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()

	f.put("untracked.txt", "draft\n")
	f.git("branch", "other")
	a.Refresh(f.key.HostID)
	s := idle(t, c, false)

	// Save tracked only keeps untracked.txt in worktree.
	a.SaveStash(s.Target, "wip tracked", false)
	s = idle(t, c, false)
	if len(s.Stashes) != 1 || s.Stashes[0].Message != "wip tracked" {
		t.Fatalf("unexpected stashes after SaveStash: %+v", s.Stashes)
	}
	if _, err := os.Stat(filepath.Join(f.repo, "untracked.txt")); err != nil {
		t.Fatalf("tracked-only stash removed untracked file: %v", err)
	}

	// ApplyStash restores tracked edit while keeping stash entry.
	a.ApplyStash(s.Target, 0)
	s = idle(t, c, false)
	if len(s.Stashes) != 1 || f.git("diff", "--name-only") != "a" {
		t.Fatalf("ApplyStash failed: stashes=%d diff=%q", len(s.Stashes), f.git("diff", "--name-only"))
	}

	// Stale stash drop rejected if stash list changed externally.
	stale := s.Target
	f.git("stash", "push", "-m", "external")
	a.DropStash(stale, 0)
	s = idle(t, c, true)
	if len(s.Stashes) != 2 {
		t.Fatalf("stale DropStash dropped external stash: %+v", s.Stashes)
	}

	// Drop both stashes cleanly.
	a.DropStash(s.Target, 0)
	s = idle(t, c, false)
	a.DropStash(s.Target, 0)
	s = idle(t, c, false)
	if len(s.Stashes) != 0 {
		t.Fatalf("expected 0 stashes after drops, got %d", len(s.Stashes))
	}

	// SaveStash with includeUntracked=true stashes both tracked and untracked.
	f.put("a", "modified again\n")
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	a.SaveStash(s.Target, "wip all", true)
	s = idle(t, c, false)
	if len(s.Stashes) != 1 || len(s.Changes) != 0 {
		t.Fatalf("SaveStash includeUntracked failed: stashes=%d changes=%d", len(s.Stashes), len(s.Changes))
	}
	if _, err := os.Stat(filepath.Join(f.repo, "untracked.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected untracked.txt stashed away, stat err=%v", err)
	}

	// PopStash restores both tracked and untracked and removes stash.
	a.PopStash(s.Target, 0)
	s = idle(t, c, false)
	if len(s.Stashes) != 0 || len(s.Changes) != 2 {
		t.Fatalf("PopStash failed: stashes=%d changes=%d", len(s.Stashes), len(s.Changes))
	}

	// Dirty Switch fails crisply; StashAndSwitch stashes and switches cleanly.
	a.Switch(s.Target, "other")
	s = idle(t, c, true)
	if s.Target.Branch != "main" {
		t.Fatalf("dirty Switch changed branch to %q", s.Target.Branch)
	}
	a.StashAndSwitch(s.Target, "other", false)
	s = idle(t, c, false)
	if s.Target.Branch != "other" || len(s.Changes) != 0 || len(s.Stashes) != 1 {
		t.Fatalf("StashAndSwitch(reapply=false) failed: branch=%q changes=%d stashes=%d", s.Target.Branch, len(s.Changes), len(s.Stashes))
	}

	// Reapply=true stashes, switches, pops cleanly, and leaves existing stash untouched.
	f.put("carry.txt", "carry across branch\n")
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	a.StashAndSwitch(s.Target, "main", true)
	s = idle(t, c, false)
	if s.Target.Branch != "main" || len(s.Changes) != 1 || len(s.Stashes) != 1 {
		t.Fatalf("StashAndSwitch(reapply=true) failed: branch=%q changes=%d stashes=%d", s.Target.Branch, len(s.Changes), len(s.Stashes))
	}
	if data, err := os.ReadFile(filepath.Join(f.repo, "carry.txt")); err != nil || string(data) != "carry across branch\n" {
		t.Fatalf("reapplied carry.txt = %q, err = %v", data, err)
	}
}

func TestPeerDiscardHunkAndUntrackedDiscard(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()

	mid := strings.Repeat("ctx\n", 12)
	f.put("a", "old1\n"+mid+"old2\n")
	f.git("add", "a")
	f.git("commit", "-m", "two-hunk base")
	f.put("a", "new1\n"+mid+"new2\n")
	f.put("scratch.txt", "temp content\n")
	a.Refresh(f.key.HostID)
	s := idle(t, c, false)

	// DiscardHunk removes only hunk 0 while leaving hunk 1 intact.
	a.ShowFile(s.Target, File{Path: "a"}, Options{})
	s = idle(t, c, false)
	if s.Diff == nil || len(s.Diff.Hunks) != 2 {
		t.Fatalf("expected 2 hunks, got %+v", s.Diff)
	}
	a.DiscardHunk(s.Target, s.File, 0)
	s = idle(t, c, false)
	data, err := os.ReadFile(filepath.Join(f.repo, "a"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "old1\n"+mid+"new2\n" {
		t.Fatalf("DiscardHunk did not discard only hunk 0: %q", string(data))
	}

	// DiscardHunk rejects staged files.
	a.Stage(s.Target, "a", false)
	s = idle(t, c, false)
	a.ShowFile(s.Target, File{Path: "a", Staged: true}, Options{})
	s = idle(t, c, false)
	a.DiscardHunk(s.Target, s.File, 0)
	s = idle(t, c, true)

	// Untracked Discard rejects externally modified file (digest safety), then succeeds after refresh.
	f.put("scratch.txt", "modified externally\n")
	a.Discard(s.Target, "scratch.txt")
	s = idle(t, c, true)
	if _, err := os.Stat(filepath.Join(f.repo, "scratch.txt")); err != nil {
		t.Fatalf("stale untracked Discard removed modified file: %v", err)
	}
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	a.Discard(s.Target, "scratch.txt")
	s = idle(t, c, false)
	if _, err := os.Stat(filepath.Join(f.repo, "scratch.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("untracked Discard did not remove scratch.txt: %v", err)
	}
}

func TestPeerPublishNewBranchAndEmptyRemote(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()

	// New branch without upstream can publish via Commit+Push (push -u).
	f.git("checkout", "--", "a")
	f.git("switch", "-c", "feat/publish")
	f.put("pub.txt", "hello\n")
	a.Refresh(f.key.HostID)
	s := idle(t, c, false)
	if s.Upstream != "" || !s.CanPush {
		t.Fatalf("expected new branch with origin remote to be pushable: upstream=%q canPush=%v", s.Upstream, s.CanPush)
	}
	a.Stage(s.Target, "pub.txt", false)
	s = idle(t, c, false)
	a.Commit(s.Target, "publish via commit", false, true)
	s = idle(t, c, false)
	if s.Upstream != "origin/feat/publish" || s.Repo.Ahead != 0 || f.git("rev-parse", "origin/feat/publish") != s.Target.Head {
		t.Fatalf("Commit+Push did not publish new branch: upstream=%q ahead=%d", s.Upstream, s.Repo.Ahead)
	}

	// Standalone Push on another new branch publishes with -u.
	f.git("switch", "-c", "feat/publish2")
	f.put("pub2.txt", "hello2\n")
	f.git("add", "pub2.txt")
	f.git("commit", "-m", "publish standalone")
	a.Refresh(f.key.HostID)
	s = idle(t, c, false)
	if s.Upstream != "" || !s.CanPush {
		t.Fatalf("expected feat/publish2 pushable: upstream=%q canPush=%v", s.Upstream, s.CanPush)
	}
	a.Push(s.Target)
	s = idle(t, c, false)
	if s.Upstream != "origin/feat/publish2" || f.git("rev-parse", "origin/feat/publish2") != s.Target.Head {
		t.Fatalf("Push did not publish feat/publish2: upstream=%q", s.Upstream)
	}

	// Empty-remote repo must keep CanPush=false.
	cf := newCompactFixture(t)
	cs := cf.Snapshot()
	if cs.CanPush {
		t.Fatal("repo without any remote should have CanPush=false")
	}
	cf.Actions().Push(cs.Target)
	idle(t, cf.Controller, true)
}

func TestPeerPullStrategiesAndRemoteSwitch(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()

	f.git("checkout", "--", "a")
	bare := f.git("remote", "get-url", "origin")

	// Helper clone to push commits and a remote-only branch to origin.
	cloneDir := filepath.Join(t.TempDir(), "clone")
	runner := gitexec.NewRunner(1)
	defer runner.Close()
	runIn := func(dir string, args ...string) {
		t.Helper()
		if _, err := runner.Run(t.Context(), dir, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	runIn(filepath.Dir(cloneDir), "clone", bare, cloneDir)
	runIn(cloneDir, "config", "user.name", "Other Dev")
	runIn(cloneDir, "config", "user.email", "other@example.invalid")

	// Push a remote-only branch and a commit on main.
	runIn(cloneDir, "switch", "-c", "remote-only")
	if err := os.WriteFile(filepath.Join(cloneDir, "remote.txt"), []byte("remote\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runIn(cloneDir, "add", "remote.txt")
	runIn(cloneDir, "commit", "-m", "remote branch commit")
	runIn(cloneDir, "push", "-u", "origin", "remote-only")
	runIn(cloneDir, "switch", "main")
	if err := os.WriteFile(filepath.Join(cloneDir, "r1.txt"), []byte("r1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runIn(cloneDir, "add", "r1.txt")
	runIn(cloneDir, "commit", "-m", "remote main 1")
	runIn(cloneDir, "push", "origin", "main")

	// Diverge local main and test Pull(PullRebase).
	f.put("l1.txt", "l1\n")
	f.git("add", "l1.txt")
	f.git("commit", "-m", "local main 1")
	a.Refresh(f.key.HostID)
	s := idle(t, c, false)
	a.Fetch(s.Target)
	s = idle(t, c, false)
	a.Pull(s.Target, model.PullRebase)
	s = idle(t, c, false)
	if s.Repo.Behind != 0 || s.Repo.Ahead != 1 || f.git("log", "-1", "--format=%s") != "local main 1" {
		t.Fatalf("PullRebase failed: ahead=%d behind=%d head=%q", s.Repo.Ahead, s.Repo.Behind, f.git("log", "-1", "--format=%s"))
	}

	// Diverge again and test Pull(PullMerge).
	if err := os.WriteFile(filepath.Join(cloneDir, "r2.txt"), []byte("r2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runIn(cloneDir, "add", "r2.txt")
	runIn(cloneDir, "commit", "-m", "remote main 2")
	runIn(cloneDir, "push", "origin", "main")
	a.Fetch(s.Target)
	s = idle(t, c, false)
	a.Pull(s.Target, model.PullMerge)
	s = idle(t, c, false)
	if s.Repo.Behind != 0 || len(strings.Fields(f.git("rev-list", "--parents", "-n", "1", "HEAD"))) != 3 {
		t.Fatalf("PullMerge did not create merge commit: behind=%d", s.Repo.Behind)
	}

	// Switch to remote-only branch tracks it locally.
	a.Switch(s.Target, "origin/remote-only")
	s = idle(t, c, false)
	if s.Target.Branch != "remote-only" || s.Upstream != "origin/remote-only" {
		t.Fatalf("remote branch switch failed: branch=%q upstream=%q", s.Target.Branch, s.Upstream)
	}

	// Switching to a branch checked out in another worktree fails with a worktree error.
	wt := filepath.Join(filepath.Dir(f.repo), "wt-main")
	a.CreateWorktree(s.Target, "main", wt, false)
	s = idle(t, c, false)
	a.Switch(s.Target, "main")
	s = idle(t, c, true)
	if !strings.Contains(s.Error, "worktree") {
		t.Fatalf("expected worktree error on Switch, got %q", s.Error)
	}
}

func TestPeerCommitActions(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()

	baseHash := f.git("rev-parse", "HEAD")
	f.git("checkout", "--", "a")
	f.put("second.txt", "second\n")
	f.git("add", "second.txt")
	f.git("commit", "-m", "second commit")
	secondHash := f.git("rev-parse", "HEAD")

	a.Refresh(f.key.HostID)
	s := idle(t, c, false)

	// CreateBranchAt creates branch at baseHash (not HEAD) without switching.
	a.CreateBranchAt(s.Target, "from-base", baseHash)
	s = idle(t, c, false)
	if s.Target.Branch != "main" || f.git("rev-parse", "from-base") != baseHash {
		t.Fatalf("CreateBranchAt failed: branch=%q ref=%s want=%s", s.Target.Branch, f.git("rev-parse", "from-base"), baseHash)
	}

	// CheckoutCommit detaches HEAD to baseHash and disables CanPush.
	a.CheckoutCommit(s.Target, baseHash)
	s = idle(t, c, false)
	if !s.Repo.Detached || s.Target.Head != baseHash || s.CanPush {
		t.Fatalf("CheckoutCommit failed: detached=%v head=%s canPush=%v", s.Repo.Detached, s.Target.Head, s.CanPush)
	}

	// Switch back to from-base, check conflicts for CherryPick, then CherryPick secondHash onto it.
	a.Switch(s.Target, "from-base")
	s = idle(t, c, false)
	a.CheckConflicts(s.Target, model.ConflictCheckRequest{Kind: model.ConflictCheckCherryPick, CommitHash: secondHash})
	s = waitState(t, c, func(st State) bool {
		return !st.ConflictCheckLoading && st.ConflictCheck != nil &&
			st.ConflictCheckRequest != nil && st.ConflictCheckRequest.CommitHash == secondHash
	})
	if s.ConflictCheck.Status != model.ConflictCheckClean {
		t.Fatalf("CheckConflicts(cherry-pick) = %+v, want Clean", s.ConflictCheck)
	}
	a.CherryPick(s.Target, secondHash)
	s = idle(t, c, false)
	if _, err := os.Stat(filepath.Join(f.repo, "second.txt")); err != nil {
		t.Fatalf("CherryPick did not apply second.txt: %v", err)
	}
	pickedHash := s.Target.Head

	// Revert the cherry-picked commit removes second.txt.
	a.Revert(s.Target, pickedHash)
	s = idle(t, c, false)
	if _, err := os.Stat(filepath.Join(f.repo, "second.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Revert did not remove second.txt: %v", err)
	}
}

type hookWorkspaceService struct {
	app.WorkspaceService
	mu         sync.Mutex
	calls      int
	blockOn    int
	entered    chan struct{}
	release    chan struct{}
}

func (w *hookWorkspaceService) arm(callNum int) (entered, release chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = 0
	w.blockOn = callNum
	w.entered = make(chan struct{})
	w.release = make(chan struct{})
	return w.entered, w.release
}

func (w *hookWorkspaceService) RefreshRepo(ctx context.Context, repoPath string) (model.RepoSummary, error) {
	w.mu.Lock()
	w.calls++
	var entered, release chan struct{}
	if w.blockOn > 0 && w.calls == w.blockOn {
		entered, release = w.entered, w.release
		w.blockOn = 0
	}
	w.mu.Unlock()
	if entered != nil {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return model.RepoSummary{}, ctx.Err()
		}
	}
	return w.WorkspaceService.RefreshRepo(ctx, repoPath)
}

type hookHistoryService struct {
	app.HistoryService
	mu         sync.Mutex
	listHook   func(ctx context.Context, q history.CommitQuery) ([]model.CommitItem, error, bool)
	detailHook func(ctx context.Context, hash string) (model.CommitItem, error, bool)
	listCalls  []history.CommitQuery
}

func (h *hookHistoryService) ListCommits(ctx context.Context, repoPath string, query history.CommitQuery) ([]model.CommitItem, error) {
	h.mu.Lock()
	h.listCalls = append(h.listCalls, query)
	fn := h.listHook
	h.mu.Unlock()
	if fn != nil {
		if items, err, handled := fn(ctx, query); handled {
			return items, err
		}
	}
	return h.HistoryService.ListCommits(ctx, repoPath, query)
}

func (h *hookHistoryService) GetCommitDetail(ctx context.Context, repoPath, commitHash string) (model.CommitItem, error) {
	h.mu.Lock()
	fn := h.detailHook
	h.mu.Unlock()
	if fn != nil {
		if item, err, handled := fn(ctx, commitHash); handled {
			return item, err
		}
	}
	return h.HistoryService.GetCommitDetail(ctx, repoPath, commitHash)
}

type hookStashService struct {
	app.StashService
	mu      sync.Mutex
	listErr error
}

func (s *hookStashService) List(ctx context.Context, repoPath string) ([]model.StashItem, error) {
	s.mu.Lock()
	err := s.listErr
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.StashService.List(ctx, repoPath)
}

func TestTOCTOUUntrackedDiscardBlockedWhileRefreshRepoBlocks(t *testing.T) {
	f := newCompactFixture(t)
	wsHook := &hookWorkspaceService{WorkspaceService: f.service.Workspace}
	f.service.Workspace = wsHook

	f.put("scratch.txt", []byte("original untracked\n"))
	s := f.reload(t)

	// Block on the write-boundary RefreshRepo (2nd call inside writeScoped).
	entered, release := wsHook.arm(2)
	f.Actions().Discard(s.Target, "scratch.txt")
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("RefreshRepo did not block as expected")
	}

	// Rewrite untracked file while RefreshRepo is blocked (HEAD stays unchanged).
	f.put("scratch.txt", []byte("brand-new-secret\n"))
	close(release)

	s = idle(t, f.Controller, true)
	if s.Error != errStale.Error() {
		t.Fatalf("expected errStale, got %q", s.Error)
	}
	data, err := os.ReadFile(filepath.Join(f.repo, "scratch.txt"))
	if err != nil || string(data) != "brand-new-secret\n" {
		t.Fatalf("TOCTOU Discard deleted or altered rewritten untracked file: data=%q err=%v", data, err)
	}
}

func TestTOCTOUStashDropBlockedWhileRefreshRepoBlocks(t *testing.T) {
	f := newCompactFixture(t)
	wsHook := &hookWorkspaceService{WorkspaceService: f.service.Workspace}
	f.service.Workspace = wsHook

	f.put("init.txt", []byte("first edit\n"))
	f.git("stash", "push", "-m", "old-stash")
	s := f.reload(t)
	if len(s.Stashes) != 1 || s.Stashes[0].Message != "old-stash" {
		t.Fatalf("expected old-stash, got %+v", s.Stashes)
	}

	// Block on the write-boundary RefreshRepo (2nd call inside writeScoped).
	entered, release := wsHook.arm(2)
	f.Actions().DropStash(s.Target, 0)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("RefreshRepo did not block as expected")
	}

	// Push a brand-new stash while RefreshRepo is blocked (HEAD stays unchanged).
	f.put("init.txt", []byte("second edit\n"))
	f.git("stash", "push", "-m", "brand-new-stash")
	close(release)

	s = idle(t, f.Controller, true)
	if s.Error != errStale.Error() {
		t.Fatalf("expected errStale, got %q", s.Error)
	}
	if len(s.Stashes) != 2 || s.Stashes[0].Message != "brand-new-stash" || s.Stashes[1].Message != "old-stash" {
		t.Fatalf("TOCTOU DropStash mutated stashes: %+v", s.Stashes)
	}
}

func TestHistoryFilterFailureBlocksPaginationAndPreservesSameHeadInFlight(t *testing.T) {
	f := newCompactFixture(t)
	histHook := &hookHistoryService{HistoryService: f.service.History}
	f.service.History = histHook

	runner := gitexec.NewRunner(1)
	defer runner.Close()
	var commits strings.Builder
	for i := range 205 {
		fmt.Fprintf(&commits, "commit refs/heads/bulk-a\ncommitter Test <test@example.invalid> %d +0000\ndata 8\nneedle-a\n\n", 1700000000+i)
	}
	if _, err := runner.RunWithStdin(t.Context(), f.repo, []byte(commits.String()), "fast-import", "--quiet"); err != nil {
		t.Fatal(err)
	}
	s := f.reload(t)
	a := f.Actions()

	// Filter A succeeds with 200 commits and More=true.
	a.FilterHistory(s.Target, HistoryFilter{Search: "needle-a"})
	s = idle(t, f.Controller, false)
	if len(s.Graph) != 200 || !s.More {
		t.Fatalf("Filter A expected 200+more, got len=%d more=%v", len(s.Graph), s.More)
	}

	// Filter B fails on page 1 -> Graph must be cleared, More=false, and pagination blocked.
	histHook.mu.Lock()
	histHook.listHook = func(_ context.Context, q history.CommitQuery) ([]model.CommitItem, error, bool) {
		if q.Search == "needle-b" {
			return nil, errors.New("filter B failed"), true
		}
		return nil, nil, false
	}
	histHook.mu.Unlock()

	a.FilterHistory(s.Target, HistoryFilter{Search: "needle-b"})
	s = idle(t, f.Controller, true)
	if s.Graph != nil || s.More {
		t.Fatalf("failed Filter B retained stale Graph/More: len=%d more=%v", len(s.Graph), s.More)
	}

	histHook.mu.Lock()
	callsBefore := len(histHook.listCalls)
	histHook.mu.Unlock()
	a.History(s.Target, true)
	time.Sleep(50 * time.Millisecond)
	histHook.mu.Lock()
	callsAfter := len(histHook.listCalls)
	histHook.mu.Unlock()
	if callsAfter != callsBefore {
		t.Fatalf("pagination was not blocked after Filter B failure (extra calls=%d)", callsAfter-callsBefore)
	}

	// In-flight filtered History must NOT be canceled by an unrelated same-HEAD background refresh.
	entered, release := make(chan struct{}), make(chan struct{})
	histHook.mu.Lock()
	histHook.listHook = func(ctx context.Context, q history.CommitQuery) ([]model.CommitItem, error, bool) {
		if q.Search == "needle-a" && q.Skip == 0 {
			close(entered)
			select {
			case <-release:
				return nil, nil, false
			case <-ctx.Done():
				return nil, ctx.Err(), true
			}
		}
		return nil, nil, false
	}
	histHook.mu.Unlock()

	a.FilterHistory(s.Target, HistoryFilter{Search: "needle-a"})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("FilterHistory did not enter ListCommits")
	}

	// Mutate working tree (same HEAD) and trigger background watch refresh.
	f.put("watch-note.txt", []byte("changed\n"))
	f.repoChanged(app.LocalHostID, f.repo)
	waitState(t, f.Controller, func(s State) bool {
		return slices.ContainsFunc(s.Changes, func(ch Change) bool { return ch.Path == "watch-note.txt" })
	})
	close(release)

	s = idle(t, f.Controller, false)
	if len(s.Graph) != 200 || !s.More {
		t.Fatalf("same-HEAD watch refresh canceled or corrupted in-flight FilterHistory: len=%d more=%v err=%q", len(s.Graph), s.More, s.Error)
	}
}

func TestLoadingCommitSHAClearsOnRejectErrorAndCancel(t *testing.T) {
	f := newCompactFixture(t)
	histHook := &hookHistoryService{HistoryService: f.service.History}
	f.service.History = histHook
	a := f.Actions()
	s := f.Snapshot()
	hash := s.Graph[0].Hash

	// 1. Cancel clears LoadingCommitSHA.
	entered, release := make(chan struct{}), make(chan struct{})
	histHook.mu.Lock()
	histHook.detailHook = func(ctx context.Context, h string) (model.CommitItem, error, bool) {
		if h == hash {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return model.CommitItem{}, ctx.Err(), true
			}
		}
		return model.CommitItem{}, nil, false
	}
	histHook.mu.Unlock()

	a.Detail(s.Target, hash)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Detail did not start")
	}
	if got := f.Snapshot().LoadingCommitSHA; got != hash {
		t.Fatalf("LoadingCommitSHA = %q, want %q", got, hash)
	}
	a.Detail(s.Target, "")
	close(release)
	s = idle(t, f.Controller, false)
	if s.LoadingCommitSHA != "" {
		t.Fatalf("LoadingCommitSHA not cleared on cancel: %q", s.LoadingCommitSHA)
	}

	// 2. Error clears LoadingCommitSHA.
	histHook.mu.Lock()
	histHook.detailHook = func(_ context.Context, _ string) (model.CommitItem, error, bool) {
		return model.CommitItem{}, errors.New("boom detail"), true
	}
	histHook.mu.Unlock()
	a.Detail(s.Target, hash)
	s = idle(t, f.Controller, true)
	if s.LoadingCommitSHA != "" || !strings.Contains(s.Error, "boom detail") {
		t.Fatalf("LoadingCommitSHA not cleared on error: sha=%q err=%q", s.LoadingCommitSHA, s.Error)
	}

	// 3. Unknown hash rejection leaves LoadingCommitSHA empty.
	a.Detail(s.Target, "0000000000000000000000000000000000000000")
	if got := f.Snapshot().LoadingCommitSHA; got != "" {
		t.Fatalf("rejected Detail set LoadingCommitSHA = %q", got)
	}

	// 4. Offline (paused) rejection leaves LoadingCommitSHA empty.
	f.Pause()
	a.Detail(s.Target, hash)
	if got := f.Snapshot().LoadingCommitSHA; got != "" {
		t.Fatalf("offline Detail set LoadingCommitSHA = %q", got)
	}
}

func TestCanAmendAndVerifiedHeadMessage(t *testing.T) {
	f := newPeerFixture(t)
	c, a := f.Controller, f.Actions()

	// Synced branch (Ahead==0) must have CanAmend=false.
	s := c.Snapshot()
	if s.CanAmend {
		t.Fatalf("synced branch (Ahead=%d) should have CanAmend=false", s.Repo.Ahead)
	}

	// After 1 unpushed commit (Ahead==1, Behind==0), CanAmend=true.
	a.Stage(s.Target, "a", false)
	s = idle(t, c, false)
	a.Commit(s.Target, "unpushed commit\n\ndetails here", false, false)
	s = idle(t, c, false)
	if !s.CanAmend || s.HeadMessage != "unpushed commit\n\ndetails here" || s.HeadMessageError != "" {
		t.Fatalf("expected CanAmend=true and verified HeadMessage, got amend=%v msg=%q err=%q", s.CanAmend, s.HeadMessage, s.HeadMessageError)
	}

	// HeadMessage must NEVER fall back to Graph[0].Subject when GetCommitDetail fails; RefreshHeadMessage recovers it.
	cf := newCompactFixture(t)
	histHook := &hookHistoryService{HistoryService: cf.service.History}
	cf.service.History = histHook
	histHook.mu.Lock()
	histHook.detailHook = func(_ context.Context, _ string) (model.CommitItem, error, bool) {
		return model.CommitItem{}, errors.New("head detail rpc failed"), true
	}
	histHook.mu.Unlock()

	cs := cf.reload(t)
	if len(cs.Graph) == 0 {
		t.Fatal("expected Graph to load even when HeadMessage fails")
	}
	if cs.HeadMessage != "" || !strings.Contains(cs.HeadMessageError, "head detail rpc failed") {
		t.Fatalf("HeadMessage fell back or hid error: msg=%q err=%q", cs.HeadMessage, cs.HeadMessageError)
	}

	histHook.mu.Lock()
	histHook.detailHook = nil
	histHook.mu.Unlock()
	cf.Actions().RefreshHeadMessage(cs.Target)
	cs = waitState(t, cf.Controller, func(s State) bool { return s.HeadMessage == "initial" && s.HeadMessageError == "" })
	if cs.HeadMessage != "initial" || cs.HeadMessageError != "" {
		t.Fatalf("RefreshHeadMessage did not recover: msg=%q err=%q", cs.HeadMessage, cs.HeadMessageError)
	}
}

func TestPrunableWorktreeAmbiguousRemoteAndInvalidSelect(t *testing.T) {
	// Unit-test validateSwitchTarget and otherBranch with prunable worktree and ambiguous remote short name.
	w := write{
		path: "/repo",
		State: State{
			Repo: model.RepoSummary{
				Path:   "/repo",
				Branch: "main",
				Worktrees: []model.WorktreeInfo{
					{Path: "/repo", Branch: "main", IsMain: true},
					{Path: "/repo-gone", Branch: "topic", IsPrunable: true},
					{Path: "/repo-live", Branch: "busy", IsPrunable: false},
				},
			},
			Branches: []model.BranchInfo{
				{Name: "main", FullRef: "refs/heads/main", IsCurrent: true},
				{Name: "topic", FullRef: "refs/heads/topic"},
				{Name: "busy", FullRef: "refs/heads/busy"},
				{Name: "remotes/origin/feat", FullRef: "refs/remotes/origin/feat", IsRemote: true},
				{Name: "remotes/origin/topic", FullRef: "refs/remotes/origin/topic", IsRemote: true},
			},
		},
	}

	// Prunable worktree must NOT block topic.
	if !w.otherBranch("topic") {
		t.Fatal("prunable worktree blocked otherBranch(topic)")
	}
	if got, err := w.validateSwitchTarget("topic"); err != nil || got != "refs/heads/topic" {
		t.Fatalf("prunable worktree blocked validateSwitchTarget(topic): got=%q err=%v", got, err)
	}
	// Live worktree MUST block busy.
	if w.otherBranch("busy") {
		t.Fatal("live worktree did not block otherBranch(busy)")
	}
	if _, err := w.validateSwitchTarget("busy"); err == nil || !strings.Contains(err.Error(), "/repo-live") {
		t.Fatalf("expected live worktree error, got %v", err)
	}
	// Ambiguous remote branch (Name="remotes/origin/feat", FullRef="refs/remotes/origin/feat") derives local "feat" via CheckoutLocalName.
	for _, input := range []string{"origin/feat", "remotes/origin/feat", "refs/remotes/origin/feat"} {
		if got, err := w.validateSwitchTarget(input); err != nil || got != "refs/remotes/origin/feat" {
			t.Fatalf("validateSwitchTarget(%q) = %q, %v; want refs/remotes/origin/feat", input, got, err)
		}
	}
	// Remote branch whose derived local name collides with existing local branch "topic" is caught accurately.
	if _, err := w.validateSwitchTarget("origin/topic"); err == nil || !strings.Contains(err.Error(), "topic") {
		t.Fatalf("expected existing local branch collision for origin/topic, got %v", err)
	}

	// Invalid Select and prunable worktree Select must report Error (not silent no-op).
	f := newCompactFixture(t)
	a := f.Actions()
	a.Select(app.RepoKey{HostID: app.LocalHostID, Path: "/nonexistent/repo"})
	s := f.Snapshot()
	if s.Error == "" {
		t.Fatal("invalid Select silently ignored instead of reporting Error")
	}

	// Inject a prunable worktree entry in host snapshot and verify Select reports error.
	f.mu.Lock()
	f.state.Error = ""
	f.state.Hosts = []runtime.HostSnapshot{{
		Meta: app.HostMeta{ID: app.LocalHostID},
		Repos: []model.RepoSummary{{
			Path: f.repo,
			Worktrees: []model.WorktreeInfo{{
				Path:       "/repo/prunable-wt",
				Branch:     "stale-wt",
				IsPrunable: true,
			}},
		}},
	}}
	f.mu.Unlock()
	a.Select(app.RepoKey{HostID: app.LocalHostID, Path: "/repo/prunable-wt"})
	s = f.Snapshot()
	if !strings.Contains(s.Error, "no longer available") {
		t.Fatalf("prunable worktree Select did not report clear error: %q", s.Error)
	}
}

func TestStashErrorEmptyBareRemoteAndCurrentBranchSHA(t *testing.T) {
	f := newCompactFixture(t)

	// 1. Stash.List error surfaces in State.StashError instead of silently masking as empty.
	stashHook := &hookStashService{StashService: f.service.Stash, listErr: errors.New("stash list failed")}
	f.service.Stash = stashHook
	s := f.reload(t)
	if !strings.Contains(s.StashError, "stash list failed") || len(s.Stashes) != 0 || len(s.Graph) == 0 {
		t.Fatalf("expected StashError surfaced without breaking reload: stashErr=%q stashes=%d graph=%d", s.StashError, len(s.Stashes), len(s.Graph))
	}
	stashHook.mu.Lock()
	stashHook.listErr = nil
	stashHook.mu.Unlock()

	// 2. Empty bare origin remote (0 tracking refs yet) keeps CanPush=false with clear PushDisabledReason.
	bare := filepath.Join(t.TempDir(), "empty-origin.git")
	f.git("init", "--bare", bare)
	f.git("remote", "add", "origin", bare)
	s = f.reload(t)
	if s.CanPush || s.PushDisabledReason == "" {
		t.Fatalf("empty bare remote should disable push with reason: canPush=%v reason=%q", s.CanPush, s.PushDisabledReason)
	}
	f.Actions().Push(s.Target)
	idle(t, f.Controller, true)

	// Once origin has a tracking ref, CanPush=true and PushDisabledReason clears.
	f.git("push", "-u", "origin", "main")
	f.mu.Lock()
	f.state.Error = ""
	f.mu.Unlock()
	s = f.reload(t)
	if !s.CanPush || s.PushDisabledReason != "" {
		t.Fatalf("expected push enabled after initial push: canPush=%v reason=%q", s.CanPush, s.PushDisabledReason)
	}

	// 3. Under CurrentBranchOnly, searching a SHA that exists only on another branch must NOT leak.
	baseHash := f.git("rev-parse", "HEAD")
	f.git("switch", "-c", "side-sha")
	f.put("side-sha.txt", []byte("side\n"))
	f.git("add", "side-sha.txt")
	f.git("commit", "-m", "commit only on side-sha")
	sideHash := f.git("rev-parse", "HEAD")
	f.git("switch", "main")
	f.put("main-sha.txt", []byte("main\n"))
	f.git("add", "main-sha.txt")
	f.git("commit", "-m", "commit on main")

	s = f.reload(t)
	a := f.Actions()
	a.FilterHistory(s.Target, HistoryFilter{Search: sideHash[:8], CurrentBranchOnly: true})
	s = idle(t, f.Controller, false)
	if len(s.Graph) != 0 {
		t.Fatalf("unreachable SHA %s from side-sha leaked into CurrentBranchOnly: %+v", sideHash[:8], s.Graph)
	}

	// Searching an ancestor SHA reachable from main still succeeds under CurrentBranchOnly.
	a.FilterHistory(s.Target, HistoryFilter{Search: baseHash[:8], CurrentBranchOnly: true})
	s = idle(t, f.Controller, false)
	if len(s.Graph) != 1 || s.Graph[0].Hash != baseHash {
		t.Fatalf("reachable ancestor SHA %s missing under CurrentBranchOnly: %+v", baseHash[:8], s.Graph)
	}
}

func TestTOCTOUCommitRejectsExtraStagedFileWhileRefreshRepoBlocks(t *testing.T) {
	f := newCompactFixture(t)
	wsHook := &hookWorkspaceService{WorkspaceService: f.service.Workspace}
	f.service.Workspace = wsHook

	f.put("init.txt", []byte("reviewed change\n"))
	f.git("add", "init.txt")
	s := f.reload(t)
	beforeHead := f.git("rev-parse", "HEAD")

	entered, release := wsHook.arm(2)
	f.Actions().Commit(s.Target, "reviewed commit", false, false)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("RefreshRepo did not block before Commit")
	}

	// Desktop stages an extra unreviewed file while RefreshRepo blocks (same HEAD).
	f.put("secret.txt", []byte("do not commit\n"))
	f.git("add", "secret.txt")
	close(release)

	s = idle(t, f.Controller, true)
	if s.Error != errStale.Error() {
		t.Fatalf("expected errStale, got %q", s.Error)
	}
	if f.git("rev-parse", "HEAD") != beforeHead {
		t.Fatal("TOCTOU Commit committed unreviewed extra staged file")
	}
}

func TestTOCTOUStageAllRejectsModifiedFileWhileRefreshRepoBlocks(t *testing.T) {
	f := newCompactFixture(t)
	wsHook := &hookWorkspaceService{WorkspaceService: f.service.Workspace}
	f.service.Workspace = wsHook

	f.put("init.txt", []byte("reviewed edit\n"))
	s := f.reload(t)

	entered, release := wsHook.arm(2)
	f.Actions().StageAll(s.Target, false)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("RefreshRepo did not block before StageAll")
	}

	// Desktop modifies the working-tree file while RefreshRepo blocks (same HEAD).
	f.put("init.txt", []byte("unreviewed edit\n"))
	close(release)

	s = idle(t, f.Controller, true)
	if s.Error != errStale.Error() {
		t.Fatalf("expected errStale, got %q", s.Error)
	}
	if staged := f.git("diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("TOCTOU StageAll staged unreviewed modification: %q", staged)
	}
}

func TestCurrentBranchSHAReachabilityOver200SameAuthorSubject(t *testing.T) {
	f := newCompactFixture(t)
	baseHead := f.git("rev-parse", "HEAD")

	// Fast-import 205 commits on main and 1 unreachable commit on side, all with identical author & subject.
	runner := gitexec.NewRunner(1)
	defer runner.Close()
	var buf strings.Builder
	for i := range 205 {
		fmt.Fprintf(&buf, "commit refs/heads/main\nauthor Test <same@example.invalid> %d +0000\ncommitter Test <same@example.invalid> %d +0000\ndata 8\nsame-msg\n", 1700000000+i, 1700000000+i)
		if i == 0 {
			fmt.Fprintf(&buf, "from %s\n", baseHead)
		}
		fmt.Fprintf(&buf, "M 100644 inline f.txt\ndata %d\nline-%d\n\n", len(fmt.Sprintf("line-%d\n", i)), i)
	}
	fmt.Fprintf(&buf, "commit refs/heads/other-branch\nauthor Test <same@example.invalid> %d +0000\ncommitter Test <same@example.invalid> %d +0000\ndata 8\nsame-msg\nfrom %s\nM 100644 inline other.txt\ndata 6\nother\n\n", 1700009999, 1700009999, baseHead)
	if _, err := runner.RunWithStdin(t.Context(), f.repo, []byte(buf.String()), "fast-import", "--quiet"); err != nil {
		t.Fatal(err)
	}
	f.git("reset", "--hard", "refs/heads/main")
	sideHash := f.git("rev-parse", "refs/heads/other-branch")
	oldestMainSameMsg := f.git("rev-parse", "HEAD~204")

	s := f.reload(t)
	a := f.Actions()

	// Unreachable commit on other-branch MUST NOT be falsely admitted even with >200 matching author/subject commits on main.
	a.FilterHistory(s.Target, HistoryFilter{Search: sideHash[:8], CurrentBranchOnly: true})
	s = idle(t, f.Controller, false)
	if len(s.Graph) != 0 {
		t.Fatalf("unreachable SHA %s leaked despite >200 same-author/subject commits: %+v", sideHash[:8], s.Graph)
	}

	// Reachable commit beyond index 200 on main MUST still be found via paginated probe.
	a.FilterHistory(s.Target, HistoryFilter{Search: oldestMainSameMsg[:8], CurrentBranchOnly: true})
	s = idle(t, f.Controller, false)
	if len(s.Graph) != 1 || s.Graph[0].Hash != oldestMainSameMsg {
		t.Fatalf("reachable commit %s beyond 200 commits was not found: len=%d", oldestMainSameMsg[:8], len(s.Graph))
	}
}

func TestFilteredPaginationUsesRawCursorNoDuplicates(t *testing.T) {
	f := newCompactFixture(t)
	histHook := &hookHistoryService{HistoryService: f.service.History}
	f.service.History = histHook

	// Build deterministic synthetic commits: raw page 1 has 1 unreachable SHA match + 199 reachable commits (+ 1 lookahead),
	// raw page 2 has 5 more reachable commits.
	unreachableHash := "deadbeef00000000000000000000000000000000"
	reachable := make([]model.CommitItem, 204)
	for i := range reachable {
		reachable[i] = model.CommitItem{
			Hash:    fmt.Sprintf("11111111%032d", i),
			Subject: fmt.Sprintf("mentions deadbeef #%d", i),
			Email:   "dev@example.invalid",
		}
	}
	allRaw := append([]model.CommitItem{{
		Hash:    unreachableHash,
		Subject: "unrelated-branch-only",
		Email:   "dev@example.invalid",
	}}, reachable...)

	var seenSkips []int
	histHook.mu.Lock()
	histHook.listHook = func(_ context.Context, q history.CommitQuery) ([]model.CommitItem, error, bool) {
		if q.Search == "unrelated-branch-only" {
			// Probe for unreachable commit on current branch finds nothing.
			return []model.CommitItem{}, nil, true
		}
		if q.Search == "deadbeef" && !q.AllBranches {
			seenSkips = append(seenSkips, q.Skip)
			start := min(q.Skip, len(allRaw))
			end := min(start+q.Limit, len(allRaw))
			return slices.Clone(allRaw[start:end]), nil, true
		}
		return nil, nil, false
	}
	histHook.mu.Unlock()

	s := f.Snapshot()
	a := f.Actions()
	a.FilterHistory(s.Target, HistoryFilter{Search: "deadbeef", CurrentBranchOnly: true})
	s = idle(t, f.Controller, false)
	if len(s.Graph) != 199 || !s.More {
		t.Fatalf("page 1 expected 199 visible + More=true, got len=%d more=%v", len(s.Graph), s.More)
	}

	a.History(s.Target, true)
	s = idle(t, f.Controller, false)
	if s.More || len(s.Graph) != 204 {
		t.Fatalf("page 2 expected 204 visible + More=false, got len=%d more=%v", len(s.Graph), s.More)
	}
	if !slices.Equal(seenSkips, []int{0, 200}) {
		t.Fatalf("pagination skips = %v, want [0 200] (raw cursor)", seenSkips)
	}
	seen := make(map[string]bool, len(s.Graph))
	for _, it := range s.Graph {
		if seen[it.Hash] {
			t.Fatalf("duplicate commit hash %s across pages", it.Hash)
		}
		seen[it.Hash] = true
	}
}

func TestStaleDetailRejectionPreservesInFlightAndExplicitCancelDropsLateResponse(t *testing.T) {
	f := newCompactFixture(t)
	f.put("second.txt", []byte("two\n"))
	f.git("add", "second.txt")
	f.git("commit", "-m", "second")
	s := f.reload(t)

	histHook := &hookHistoryService{HistoryService: f.service.History}
	f.service.History = histHook
	hashA, hashB := s.Graph[0].Hash, s.Graph[1].Hash

	entered, release := make(chan struct{}), make(chan struct{})
	histHook.mu.Lock()
	histHook.detailHook = func(_ context.Context, h string) (model.CommitItem, error, bool) {
		if h == hashA {
			close(entered)
			<-release
			// Return a late valid response ignoring ctx cancellation to verify detailID drop.
			return model.CommitItem{Hash: hashA, Subject: "second"}, nil, true
		}
		return model.CommitItem{}, nil, false
	}
	histHook.mu.Unlock()

	a := f.Actions()
	staleTarget := s.Target
	a.Detail(staleTarget, hashA)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Detail A did not start")
	}

	// Detail A bumped Target.Version via loadFile; calling Detail with staleTarget must NOT clear A's LoadingCommitSHA!
	a.Detail(staleTarget, hashB)
	if got := f.Snapshot().LoadingCommitSHA; got != hashA {
		t.Fatalf("stale Detail rejection cleared in-flight A LoadingCommitSHA: got %q, want %q", got, hashA)
	}

	// Explicit cancel with current target clears LoadingCommitSHA and drops A's late response.
	a.Detail(f.Snapshot().Target, "")
	if got := f.Snapshot().LoadingCommitSHA; got != "" {
		t.Fatalf("explicit cancel did not clear LoadingCommitSHA: %q", got)
	}
	close(release)
	s = idle(t, f.Controller, false)
	if s.Commit != nil || s.LoadingCommitSHA != "" {
		t.Fatalf("late canceled Detail A leaked into state: commit=%v sha=%q", s.Commit, s.LoadingCommitSHA)
	}
}

func TestSelectWhileBusyReturnsErrorSynchronously(t *testing.T) {
	f := newCompactFixture(t)
	wsHook := &hookWorkspaceService{WorkspaceService: f.service.Workspace}
	f.service.Workspace = wsHook

	// Block writeScoped on RefreshRepo so Busy != "".
	entered, release := wsHook.arm(1)
	a := f.Actions()
	s0 := f.Snapshot()
	a.Fetch(s0.Target)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Fetch did not start")
	}

	err := a.Select(app.RepoKey{HostID: app.LocalHostID, Path: f.repo})
	if err == nil {
		t.Fatal("Select while Busy returned nil error")
	}
	if cur := f.Snapshot(); cur.Busy != "Fetch" || cur.Error != "" {
		t.Fatalf("rejected busy Select mutated active state: busy=%q err=%q", cur.Busy, cur.Error)
	}
	close(release)
	idle(t, f.Controller, false)

	// Missing repo returns non-nil error synchronously.
	if err := a.Select(app.RepoKey{HostID: app.LocalHostID, Path: "/missing"}); err == nil {
		t.Fatal("Select for missing repo returned nil")
	}
}

func TestAllBranchesInFlightRefreshedOnOtherBranchMove(t *testing.T) {
	f := newCompactFixture(t)
	histHook := &hookHistoryService{HistoryService: f.service.History}
	f.service.History = histHook

	entered := make(chan struct{})
	canceled := make(chan struct{})
	var calls int
	histHook.mu.Lock()
	histHook.listHook = func(ctx context.Context, q history.CommitQuery) ([]model.CommitItem, error, bool) {
		if q.AllBranches && q.Skip == 0 {
			calls++
			if calls == 1 {
				close(entered)
				<-ctx.Done()
				close(canceled)
				return nil, ctx.Err(), true
			}
		}
		return nil, nil, false
	}
	histHook.mu.Unlock()

	a := f.Actions()
	a.History(f.Snapshot().Target, false)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("all-branches History did not enter ListCommits")
	}

	// Advance another branch (same main HEAD) and trigger watcher refresh.
	runner := gitexec.NewRunner(1)
	defer runner.Close()
	baseHead := f.git("rev-parse", "HEAD")
	stream := fmt.Sprintf("commit refs/heads/side-moved\ncommitter Test <t@example.invalid> 1700001000 +0000\ndata 10\nside-moved\nfrom %s\n\n", baseHead)
	if _, err := runner.RunWithStdin(t.Context(), f.repo, []byte(stream), "fast-import", "--quiet"); err != nil {
		t.Fatal(err)
	}
	f.repoChanged(app.LocalHostID, f.repo)

	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("stale in-flight all-branches History was not canceled when another branch moved")
	}

	s := idle(t, f.Controller, false)
	if !slices.ContainsFunc(s.Graph, func(c model.CommitItem) bool { return c.Subject == "side-moved" }) {
		t.Fatalf("refreshed all-branches Graph missing side-moved commit: %+v", s.Graph)
	}
}

func TestBranchCollidingWithTagNameSwitchAndDelete(t *testing.T) {
	f := newCompactFixture(t)
	f.git("branch", "topic")
	f.git("tag", "topic")
	s := f.reload(t)
	a := f.Actions()

	// Git reports disambiguated short name "heads/topic" when tag "topic" also exists.
	var topicBranch *model.BranchInfo
	for i := range s.Branches {
		if s.Branches[i].FullRef == "refs/heads/topic" {
			topicBranch = &s.Branches[i]
			break
		}
	}
	if topicBranch == nil || topicBranch.Name != "heads/topic" {
		t.Fatalf("expected disambiguated branch Name=heads/topic, got %+v", topicBranch)
	}

	// Switch using disambiguated short name succeeds.
	a.Switch(s.Target, topicBranch.Name)
	s = idle(t, f.Controller, false)
	if s.Target.Branch != "topic" {
		t.Fatalf("Switch(heads/topic) failed: branch=%q", s.Target.Branch)
	}

	// Switch back to main using FullRef succeeds.
	a.Switch(s.Target, "refs/heads/main")
	s = idle(t, f.Controller, false)
	if s.Target.Branch != "main" {
		t.Fatalf("Switch(refs/heads/main) failed: branch=%q", s.Target.Branch)
	}

	// DeleteBranch using disambiguated short name "heads/topic" deletes branch while preserving tag.
	a.DeleteBranch(s.Target, "heads/topic")
	s = idle(t, f.Controller, false)
	if slices.ContainsFunc(s.Branches, func(b model.BranchInfo) bool { return b.FullRef == "refs/heads/topic" }) {
		t.Fatal("DeleteBranch(heads/topic) did not delete refs/heads/topic")
	}
	if f.git("tag", "-l", "topic") != "topic" {
		t.Fatal("DeleteBranch deleted tag topic instead of local branch")
	}
}

type reorderBranchService struct {
	app.BranchService
	mu      sync.Mutex
	reverse bool
}

func (r *reorderBranchService) ListBranches(ctx context.Context, repoPath string) ([]model.BranchInfo, error) {
	items, err := r.BranchService.ListBranches(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	rev := r.reverse
	r.mu.Unlock()
	if rev {
		slices.Reverse(items)
	}
	return items, nil
}

func TestLiteralRefsHeadsBranchExactMatchBothOrders(t *testing.T) {
	// 1. Unit verification in BOTH slice orders: [topic, refs/heads/topic] and [refs/heads/topic, topic].
	bTopic := model.BranchInfo{Name: "topic", FullRef: "refs/heads/topic"}
	bLiteral := model.BranchInfo{Name: "refs/heads/topic", FullRef: "refs/heads/refs/heads/topic"}
	bMain := model.BranchInfo{Name: "main", FullRef: "refs/heads/main", IsCurrent: true}

	for _, tc := range []struct {
		name     string
		branches []model.BranchInfo
	}{
		{"topic-first", []model.BranchInfo{bMain, bTopic, bLiteral}},
		{"literal-first", []model.BranchInfo{bMain, bLiteral, bTopic}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := write{path: "/repo", State: State{Branches: tc.branches}}
			if got, ok := w.findLocalBranch("refs/heads/topic"); !ok || got.FullRef != "refs/heads/topic" {
				t.Fatalf("findLocalBranch(refs/heads/topic) = %+v, %v", got, ok)
			}
			if got, ok := w.findLocalBranch("refs/heads/refs/heads/topic"); !ok || got.FullRef != "refs/heads/refs/heads/topic" {
				t.Fatalf("findLocalBranch(refs/heads/refs/heads/topic) = %+v, %v", got, ok)
			}
			if got, ok := w.findLocalBranch("topic"); !ok || got.FullRef != "refs/heads/topic" {
				t.Fatalf("findLocalBranch(topic) = %+v, %v", got, ok)
			}
			if _, ok := w.findLocalBranch("refs/heads/missing"); ok {
				t.Fatal("findLocalBranch(refs/heads/missing) unexpectedly matched")
			}
			if got, err := w.validateSwitchTarget("refs/heads/topic"); err != nil || got != "refs/heads/topic" {
				t.Fatalf("validateSwitchTarget(refs/heads/topic) = %q, %v", got, err)
			}
			if got, err := w.validateSwitchTarget("refs/heads/refs/heads/topic"); err != nil || got != "refs/heads/refs/heads/topic" {
				t.Fatalf("validateSwitchTarget(refs/heads/refs/heads/topic) = %q, %v", got, err)
			}
		})
	}

	// 2. End-to-end real Git Switch & DeleteBranch in BOTH slice orders.
	for _, reverseOrder := range []bool{false, true} {
		name := "normal-order"
		if reverseOrder {
			name = "reverse-order"
		}
		t.Run(name, func(t *testing.T) {
			f := newCompactFixture(t)
			brHook := &reorderBranchService{BranchService: f.service.Branch, reverse: reverseOrder}
			f.service.Branch = brHook

			f.git("branch", "topic")
			f.git("branch", "refs/heads/topic")
			s := f.reload(t)
			a := f.Actions()

			// Switch to literal "refs/heads/topic" via its exact FullRef.
			a.Switch(s.Target, "refs/heads/refs/heads/topic")
			s = idle(t, f.Controller, false)
			if s.Target.Branch != "refs/heads/topic" {
				t.Fatalf("Switch(refs/heads/refs/heads/topic) landed on %q", s.Target.Branch)
			}

			// Switch to "topic" via its exact FullRef.
			a.Switch(s.Target, "refs/heads/topic")
			s = idle(t, f.Controller, false)
			if s.Target.Branch != "topic" {
				t.Fatalf("Switch(refs/heads/topic) landed on %q", s.Target.Branch)
			}

			// Switch back to main, delete ONLY literal "refs/heads/topic" — "topic" must survive!
			a.Switch(s.Target, "refs/heads/main")
			s = idle(t, f.Controller, false)
			a.DeleteBranch(s.Target, "refs/heads/refs/heads/topic")
			s = idle(t, f.Controller, false)
			if slices.ContainsFunc(s.Branches, func(b model.BranchInfo) bool { return b.FullRef == "refs/heads/refs/heads/topic" }) {
				t.Fatal("literal branch refs/heads/refs/heads/topic was not deleted")
			}
			if !slices.ContainsFunc(s.Branches, func(b model.BranchInfo) bool { return b.FullRef == "refs/heads/topic" }) {
				t.Fatal("DeleteBranch(refs/heads/refs/heads/topic) deleted the wrong branch (refs/heads/topic)!")
			}

			// Recreate literal branch, delete ONLY "topic" — literal branch must survive!
			f.git("branch", "refs/heads/topic")
			s = f.reload(t)
			a.DeleteBranch(s.Target, "refs/heads/topic")
			s = idle(t, f.Controller, false)
			if slices.ContainsFunc(s.Branches, func(b model.BranchInfo) bool { return b.FullRef == "refs/heads/topic" }) {
				t.Fatal("refs/heads/topic was not deleted")
			}
			if !slices.ContainsFunc(s.Branches, func(b model.BranchInfo) bool { return b.FullRef == "refs/heads/refs/heads/topic" }) {
				t.Fatal("DeleteBranch(refs/heads/topic) deleted the wrong branch (refs/heads/refs/heads/topic)!")
			}
		})
	}
}

func TestPushWithOptionsBranchTargetTagsAndForce(t *testing.T) {
	f := newPeerFixture(t)
	a := f.Actions()

	f.git("branch", "topic")
	f.git("tag", "v4.0.0")
	a.Refresh(f.key.HostID)
	s := idle(t, f.Controller, false)

	// Push non-current branch `topic` to `origin/release` with PushAllTags=true.
	a.PushWithOptions(s.Target, diff.PushOptions{
		Remote:       "origin",
		Branch:       "topic",
		RemoteBranch: "release",
		PushAllTags:  true,
	})
	s = idle(t, f.Controller, false)
	if s.Error != "" {
		t.Fatalf("PushWithOptions failed: %s", s.Error)
	}
	if got := f.git("ls-remote", "origin", "refs/heads/release"); !strings.Contains(got, "refs/heads/release") {
		t.Fatalf("expected origin/release on remote, got %q", got)
	}
	if got := f.git("ls-remote", "origin", "refs/tags/v4.0.0"); !strings.Contains(got, "refs/tags/v4.0.0") {
		t.Fatalf("expected tag v4.0.0 on remote, got %q", got)
	}

	// Amend `main` and force-with-lease push.
	f.put("amended.txt", "amended\n")
	f.git("add", "amended.txt")
	f.git("commit", "--amend", "--no-edit")
	a.Refresh(f.key.HostID)
	s = idle(t, f.Controller, false)
	a.PushWithOptions(s.Target, diff.PushOptions{
		Remote:         "origin",
		Branch:         "main",
		ForceWithLease: true,
	})
	s = idle(t, f.Controller, false)
	if s.Error != "" {
		t.Fatalf("PushWithOptions force-with-lease failed: %s", s.Error)
	}
}
