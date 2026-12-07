package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/views"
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
)

func testRoot(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func gitFixture(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitexec.NewRunner(1).Run(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(out)
}

func writeFixture(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func initRepo(t *testing.T, root, name string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, path, "init", "-b", "main")
	gitFixture(t, path, "config", "user.email", "grove@example.test")
	gitFixture(t, path, "config", "user.name", "Grove Test")
	gitFixture(t, path, "config", "core.hooksPath", os.DevNull)
	writeFixture(t, path, "code.go", "package sample\n\nconst value = 1\n")
	gitFixture(t, path, "add", "code.go")
	gitFixture(t, path, "commit", "-m", "Initial commit")
	return path
}

type stateHarness struct {
	*Controller
	act     views.Actions
	changed <-chan struct{}
	dirty   <-chan int
}

func testController(t *testing.T, cfg *config.Config) *stateHarness {
	t.Helper()
	bus := eventbus.New()
	runner := gitexec.NewRunner(8)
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

func (h *stateHarness) await(t *testing.T, step string, matches func(views.ViewModel) bool) views.ViewModel {
	t.Helper()
	timeout := time.NewTimer(8 * time.Second)
	defer timeout.Stop()
	for {
		vm := h.Snapshot()
		if matches(vm) {
			return vm
		}
		select {
		case <-h.changed:
		case <-timeout.C:
			t.Fatalf("%s: busy=%q, repos=%d, selected=%q, files=%v, commits=%d, toast=%+v",
				step, vm.BusyMessage, vm.TotalRepos, vm.SelectedWorktreePath, vm.Changes, len(vm.Commits), vm.Toast)
		}
	}
}

func (h *stateHarness) scan(t *testing.T, count int) views.ViewModel {
	t.Helper()
	h.act.RefreshAll()
	return h.await(t, "startup scan", func(vm views.ViewModel) bool {
		return !vm.Scanning && !vm.LastScanAt.IsZero() && vm.TotalRepos == count
	})
}

func repoIn(vm views.ViewModel, path string) *model.RepoSummary {
	for _, group := range vm.Groups {
		for _, repo := range group.Repos {
			if repo.Path == path {
				return &repo
			}
		}
	}
	return nil
}

func visiblePaths(vm views.ViewModel) []string {
	var paths []string
	for _, group := range vm.Groups {
		for _, repo := range group.Repos {
			paths = append(paths, repo.Path)
		}
	}
	return paths
}

func TestWorkspaceScanFiltersSelectionAndFocus(t *testing.T) {
	root := testRoot(t)
	alpha, beta := initRepo(t, root, "client/alpha"), initRepo(t, root, "server/beta")
	linked := filepath.Join(root, "linked")
	gitFixture(t, alpha, "worktree", "add", "-b", "review-track", linked)
	writeFixture(t, linked, "only-linked", "linked change\n")
	gitFixture(t, beta, "config", "core.untrackedCache", "false")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	vm := h.scan(t, 2)
	if vm.DirtyRepos != 1 || len(vm.Groups) != 2 || vm.Groups[0].DirtyCount != 1 {
		t.Fatalf("startup snapshot is missing linked-worktree dirtiness: %+v", vm.Groups)
	}
	select {
	case dirty := <-h.dirty:
		if dirty != 1 {
			t.Fatalf("dirty count callback = %d", dirty)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing dirty count callback")
	}
	beforeBeta := repoIn(vm, beta).ScannedAt
	h.act.SelectRepo(beta)
	h.act.OpenHealthModal()
	h.await(t, "health result", func(vm views.ViewModel) bool {
		return vm.HealthReport != nil && vm.HealthReport.Status == model.HealthWarn
	})
	h.act.CloseHealthModal()

	for _, tc := range []struct {
		filter views.FilterMode
		want   []string
	}{
		{views.FilterAll, []string{alpha, beta}},
		{views.FilterDirty, []string{alpha}},
		{views.FilterMultiWT, []string{alpha}},
		{views.FilterHealth, []string{beta}},
	} {
		h.act.SetFilter(tc.filter)
		if got := visiblePaths(h.Snapshot()); !slices.Equal(got, tc.want) {
			t.Fatalf("filter %v returned %v, want %v", tc.filter, got, tc.want)
		}
	}
	h.act.SetFilter(views.FilterAll)
	h.act.SetSearch("CLIENT rvt")
	if got := visiblePaths(h.Snapshot()); !slices.Equal(got, []string{alpha}) {
		t.Fatalf("group and worktree branch search returned %v", got)
	}
	h.act.SetSearch("")
	h.act.ToggleGroup("client")
	h.act.ToggleRepoExpand(alpha)
	h.act.SelectWorktree(alpha, linked)
	vm = h.await(t, "linked worktree changes", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == linked && hasFile(vm.Changes, "only-linked", false)
	})
	if vm.SelectedRepo.Path != alpha || vm.SelectedWorktree.Branch != "review-track" {
		t.Fatalf("wrong worktree selection: %+v", vm.SelectedWorktree)
	}
	vm.CollapsedGroups["client"] = false
	vm.ExpandedRepos[alpha] = false
	vm.SelectedRepo.Worktrees[0].Path = "modified snapshot"
	vm.SelectedWorktree.Branch = "modified snapshot"
	unchanged := h.Snapshot()
	if !unchanged.CollapsedGroups["client"] || !unchanged.ExpandedRepos[alpha] ||
		unchanged.SelectedRepo.Worktrees[0].Path != alpha || unchanged.SelectedWorktree.Branch != "review-track" {
		t.Fatal("snapshot aliases controller state")
	}

	writeFixture(t, linked, "after-focus", "more changes\n")
	writeFixture(t, beta, "stay-unscanned", "changed in another repository\n")
	h.OnWindowFocus()
	vm = h.await(t, "focus refresh", func(vm views.ViewModel) bool {
		return !vm.Scanning && hasFile(vm.Changes, "after-focus", false)
	})
	if repo := repoIn(vm, beta); repo.UntrackedCount != 0 || !repo.ScannedAt.Equal(beforeBeta) {
		t.Fatalf("focus refreshed the unselected repository: %+v", repo)
	}
	if !vm.SelectedRepo.ScannedAt.After(unchanged.SelectedRepo.ScannedAt) {
		t.Fatal("focus did not refresh the selected repository")
	}
	h.act.SelectRepo(alpha)
	if vm := h.Snapshot(); vm.SelectedWorktreePath != alpha || !vm.SelectedWorktree.IsMain {
		t.Fatalf("repo click did not select the main checkout: %+v", vm.SelectedWorktree)
	}
	release := make(chan struct{})
	h.change(func() {
		h.writeLocked(alpha, "Wait for first repository", func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-release:
				return nil
			}
		}, nil)
	})
	h.act.SelectRepo(beta)
	h.OnWindowFocus()
	close(release)
	h.await(t, "focus refresh queued behind another repository write", func(vm views.ViewModel) bool {
		return !vm.Scanning && vm.SelectedRepo.ScannedAt.After(beforeBeta) && vm.SelectedRepo.UntrackedCount == 1
	})
}

func TestChangesDiffAndWrites(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "app")
	writeFixture(t, repo, "code.go", "package sample\n\nconst value = 2\n")
	writeFixture(t, repo, "large.txt", strings.Repeat("large diff line\n", 200))
	cfg := config.Default()
	cfg.Roots = []string{root}
	cfg.Diff.MaxFileBytes = 256
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	waitChanges := func(step, file string, staged bool) views.ViewModel {
		t.Helper()
		return h.await(t, step, func(vm views.ViewModel) bool {
			return vm.BusyMessage == "" && hasFile(vm.Changes, file, staged)
		})
	}
	waitChanges("initial diff files", "large.txt", false)
	h.act.SelectFile("large.txt", false)
	h.await(t, "large diff protection", func(vm views.ViewModel) bool {
		return !vm.DiffLoading && vm.CurrentDiff != nil && vm.CurrentDiff.TooLarge
	})
	h.act.ForceLoadDiff()
	h.await(t, "forced diff", func(vm views.ViewModel) bool {
		return !vm.DiffLoading && vm.CurrentDiff != nil && !vm.CurrentDiff.Truncated && len(vm.CurrentDiff.Hunks) > 0
	})

	h.act.SelectFile("code.go", false)
	vm := h.await(t, "highlighted diff", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && vm.CurrentDiff.Path == "code.go" && len(vm.CurrentDiff.Hunks) > 0
	})
	hunk := vm.CurrentDiff.Hunks[0]
	added := slices.IndexFunc(hunk.Lines, func(line model.DiffLine) bool { return line.Kind == model.DiffAddition })
	if added < 0 || len(hunk.Lines[added].Tokens) == 0 {
		t.Fatal("expected Chroma tokens on added Go line")
	}
	token := hunk.Lines[added].Tokens[0].Text
	hunk.Lines[added].Tokens[0].Text = "modified snapshot"
	if h.Snapshot().CurrentDiff.Hunks[0].Lines[added].Tokens[0].Text != token {
		t.Fatal("diff tokens alias mutable snapshot data")
	}
	h.act.StageHunk(hunk, false)
	waitChanges("stage hunk", "code.go", true)
	h.act.SelectFile("code.go", true)
	vm = h.await(t, "staged diff", func(vm views.ViewModel) bool {
		return vm.SelectedFileStaged && vm.CurrentDiff != nil && len(vm.CurrentDiff.Hunks) > 0
	})
	h.act.StageHunk(vm.CurrentDiff.Hunks[0], true)
	waitChanges("unstage hunk", "code.go", false)
	h.act.StageFile("code.go")
	waitChanges("stage file", "code.go", true)
	h.act.UnstageFile("code.go")
	waitChanges("unstage file", "code.go", false)
	h.act.StageAll()
	waitChanges("stage all", "large.txt", true)
	h.act.UnstageAll()
	waitChanges("unstage all", "large.txt", false)
	h.act.RequestDiscard("large.txt")
	if h.Snapshot().DiscardConfirmPath != "large.txt" {
		t.Fatal("discard did not ask for confirmation")
	}
	h.act.CancelDiscard()
	if _, err := os.Stat(filepath.Join(repo, "large.txt")); err != nil {
		t.Fatal(err)
	}
	h.act.RequestDiscard("large.txt")
	h.act.ConfirmDiscard()
	vm = waitChanges("discard", "code.go", false)
	if hasFile(vm.Changes, "large.txt", false) {
		t.Fatal("discarded file is still in the change list")
	}
	h.act.StageAll()
	waitChanges("stage for commit", "code.go", true)
	h.act.SetCommitMessage("Review code changes")
	h.act.Commit()
	h.await(t, "commit", func(vm views.ViewModel) bool {
		return !vm.Committing && vm.DirtyRepos == 0 && vm.CommitMessage == "" && vm.Toast != nil && vm.Toast.Kind == views.ToastSuccess
	})
	if subject := gitFixture(t, repo, "log", "-1", "--format=%s"); subject != "Review code changes" {
		t.Fatalf("Git commit subject = %q", subject)
	}
}

func TestHistoryPagesSearchAndCommitDiff(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "history")
	for i := 1; i <= commitPageSize; i++ {
		gitFixture(t, repo, "commit", "--allow-empty", "-m", fmt.Sprintf("Page commit %03d", i))
	}
	writeFixture(t, repo, "code.go", "package sample\n\nconst value = 3\n")
	gitFixture(t, repo, "commit", "-am", "Unique review update")
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.act.SetMiddleTab(views.TabHistory)
	vm := h.await(t, "first 200 commits", func(vm views.ViewModel) bool {
		return len(vm.Commits) == commitPageSize && vm.HasMoreCommits
	})
	if vm.Commits[0].Subject != "Unique review update" {
		t.Fatalf("newest history item = %+v", vm.Commits[0])
	}
	h.act.LoadMoreCommits()
	vm = h.await(t, "second page", func(vm views.ViewModel) bool {
		return len(vm.Commits) == commitPageSize+2 && !vm.HasMoreCommits
	})
	if vm.Commits[len(vm.Commits)-1].Subject != "Initial commit" {
		t.Fatal("pagination missed the first commit")
	}
	h.act.SetCommitSearch("unique REVIEW")
	vm = h.await(t, "filtered log", func(vm views.ViewModel) bool { return len(vm.Commits) == 1 && !vm.HasMoreCommits })
	h.act.SelectCommit(vm.Commits[0].Hash)
	h.await(t, "commit files", func(vm views.ViewModel) bool { return hasFile(vm.CommitFiles, "code.go", false) })
	h.act.SelectCommitFile("code.go")
	h.await(t, "commit diff", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && vm.CurrentDiff.Path == "code.go" && strings.Contains(vm.CurrentDiff.Raw, "value = 3")
	})
	h.act.SetCommitSearch("author:Grove Test")
	h.await(t, "history author search", func(vm views.ViewModel) bool { return len(vm.Commits) == commitPageSize && vm.HasMoreCommits })
	h.act.SetCommitSearch("path:code.go")
	h.await(t, "history path search", func(vm views.ViewModel) bool { return len(vm.Commits) == 2 && !vm.HasMoreCommits })
}

func TestBranchReviewAndLocalBatch(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "app")
	remote := filepath.Join(t.TempDir(), "origin.git")
	gitFixture(t, root, "init", "--bare", remote)
	gitFixture(t, repo, "remote", "add", "origin", remote)
	gitFixture(t, repo, "push", "-u", "origin", "main")
	linked := filepath.Join(t.TempDir(), "review")
	gitFixture(t, repo, "worktree", "add", "-b", "review", linked)
	linked, err := filepath.EvalSymlinks(linked)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, linked, "code.go", "package sample\n\nconst value = 4\n")
	gitFixture(t, linked, "commit", "-am", "Review update")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	vm := h.scan(t, 1)
	tester := ui.NewTester(func() { views.Root(vm, h.act) }, 960, 600)
	if !tester.HasText("1 repositories · 0 dirty · 0 warnings") || !tester.HasText("app") {
		t.Fatal("root did not render live repository status")
	}
	if err := tester.Click("app"); err != nil || h.Snapshot().SelectedRepoPath != repo {
		t.Fatalf("root failed to select repository: %v", err)
	}
	h.act.SelectWorktree(repo, linked)
	h.act.SetMiddleTab(views.TabBranch)
	h.await(t, "branch changes", func(vm views.ViewModel) bool {
		return vm.BranchBase == "main" && hasFile(vm.BranchChanges, "code.go", false)
	})
	h.act.SelectFile("code.go", false)
	h.await(t, "branch worktree diff", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && strings.Contains(vm.CurrentDiff.Raw, "value = 4")
	})
	h.act.Push()
	h.await(t, "push worktree branch to local bare repository", func(vm views.ViewModel) bool {
		return !vm.Pushing && vm.Toast != nil && vm.Toast.Kind == views.ToastSuccess
	})
	gitFixture(t, remote, "show-ref", "--verify", "refs/heads/review")
	h.act.BatchFetch("other")
	h.await(t, "batch fetch group", func(vm views.ViewModel) bool {
		return !vm.BatchRunning && vm.LastBatch != nil && vm.LastBatch.Succeeded == 1 &&
			vm.BatchProgress.Completed == 1 && vm.BatchProgress.Total == 1
	})
	h.act.BatchPullFF("")
	h.await(t, "batch fast-forward pull", func(vm views.ViewModel) bool {
		return !vm.BatchRunning && vm.LastBatch != nil && vm.LastBatch.Operation == "pull" && vm.LastBatch.Succeeded == 1
	})
}

func TestStaleReadsAreCanceled(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "requests")
	writeFixture(t, repo, "older.go", "package older\n")
	writeFixture(t, repo, "newer.go", "package newer\n")
	gitFixture(t, repo, "commit", "--allow-empty", "-m", "Newest result")

	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	t.Setenv("GROVE_TEST_GIT", git)
	t.Setenv("GROVE_TEST_WAIT_DIR", shim)
	script := `#!/bin/sh
actual_git="$GROVE_TEST_GIT"
case " $* " in
  *" status "*" -- older.go "*) read_kind=diff ;;
  *" log "*" --grep=Initial "*) read_kind=history ;;
esac
if [ -n "$read_kind" ]; then
  : > "$GROVE_TEST_WAIT_DIR/$read_kind.started"
  while [ ! -e "$GROVE_TEST_WAIT_DIR/release" ]; do sleep 0.02; done
fi
exec "$actual_git" "$@"
`
	if err := os.WriteFile(filepath.Join(shim, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.await(t, "ready for diff requests", func(vm views.ViewModel) bool { return len(vm.Changes) == 2 })
	h.act.SelectFile("older.go", false)
	waitForMarker(t, shim, "diff.started")
	h.act.SelectFile("newer.go", false)
	h.await(t, "new diff wins", func(vm views.ViewModel) bool { return vm.CurrentDiff != nil && vm.CurrentDiff.Path == "newer.go" })
	h.act.SetMiddleTab(views.TabHistory)
	h.act.SetCommitSearch("Initial")
	waitForMarker(t, shim, "history.started")
	h.act.SetCommitSearch("Newest")
	vm := h.await(t, "new history search wins", func(vm views.ViewModel) bool {
		return len(vm.Commits) == 1 && vm.Commits[0].Subject == "Newest result"
	})
	writeFixture(t, shim, "release", "")
	if vm.Toast != nil || vm.DiffLoading {
		t.Fatalf("canceled reads affected current selection: %+v", vm.Toast)
	}
}

func waitForMarker(t *testing.T, dir, name string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("Git request did not reach %s", name)
}

func TestHealthDryRunAndWorktreeConfirmation(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "health")
	gitFixture(t, repo, "update-ref", "refs/codex/preview", "HEAD")
	gitFixture(t, repo, "update-ref", "refs/orca/protected", "HEAD")
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.act.OpenHealthModal()
	vm := h.await(t, "health report", func(vm views.ViewModel) bool {
		return vm.HealthModalOpen && !vm.HealthLoading && vm.HealthReport != nil
	})
	if !slices.Equal(vm.HealthReport.CleanableRefs, []string{"refs/codex/preview"}) || vm.WarnRepos != 1 {
		t.Fatalf("unexpected health report: %+v", vm.HealthReport)
	}
	vm.HealthReport.CleanableRefCounts["refs/codex/"] = 99
	if h.Snapshot().HealthReport.CleanableRefCounts["refs/codex/"] != 1 {
		t.Fatal("health ref count map aliases the controller")
	}
	h.act.UpdateMaintenanceOpts(model.MaintenanceOptions{DryRun: true, CleanAgentRefs: true})
	h.act.RunMaintenance()
	vm = h.await(t, "maintenance dry run", func(vm views.ViewModel) bool { return !vm.MaintenanceRunning && vm.MaintenanceResult != nil })
	if !vm.MaintenanceResult.DryRun || !slices.Equal(vm.MaintenanceResult.DeletedRefs, []string{"refs/codex/preview"}) {
		t.Fatalf("unexpected maintenance preview: %+v", vm.MaintenanceResult)
	}
	gitFixture(t, repo, "show-ref", "--verify", "refs/codex/preview", "refs/orca/protected")
	h.act.CloseHealthModal()

	linked := filepath.Join(t.TempDir(), "review")
	h.act.OpenCreateWorktreeModal()
	h.act.CreateWorktree("feature", "main", linked, true)
	vm = h.await(t, "create worktree", func(vm views.ViewModel) bool {
		return !vm.WorktreeModalOpen && vm.SelectedRepo.WorktreeCount == 2
	})
	var linkedInfo model.WorktreeInfo
	for _, wt := range vm.SelectedRepo.Worktrees {
		if wt.Branch == "feature" {
			linkedInfo = wt
		}
	}
	writeFixture(t, linkedInfo.Path, "uncommitted", "keep until explicitly confirmed\n")
	h.act.OpenRemoveWorktreeModal(linkedInfo)
	h.act.ConfirmRemoveWorktree(true, true)
	vm = h.await(t, "dirty worktree refusal", func(vm views.ViewModel) bool {
		return vm.WorktreeModalOpen && vm.WorktreeForceConfirm && vm.WorktreeError != ""
	})
	if _, err := os.Stat(filepath.Join(vm.WorktreeTarget.Path, "uncommitted")); err != nil {
		t.Fatal(err)
	}
	h.act.ConfirmRemoveWorktree(true, true)
	h.await(t, "force remove worktree", func(vm views.ViewModel) bool {
		return !vm.WorktreeModalOpen && vm.SelectedRepo.WorktreeCount == 1
	})
	if _, err := os.Stat(linked); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists after confirmation: %v", err)
	}
	if branch := gitFixture(t, repo, "branch", "--list", "feature"); branch != "" {
		t.Fatalf("merged worktree branch still exists: %s", branch)
	}
}

func TestRequestGenerationRejectsCompletedStaleResult(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Controller{ctx: ctx, cancel: cancel}
	t.Cleanup(cancel)
	started := make(chan struct{})
	release := make(chan struct{})
	var req request
	c.change(func() {
		loadLocked(c, &req, func(ctx context.Context) (string, error) {
			close(started)
			<-ctx.Done()
			<-release
			return "stale", nil
		}, func(result string, _ error) { c.vm.SearchQuery = result })
	})
	<-started
	current := make(chan struct{})
	c.change(func() {
		loadLocked(c, &req, func(context.Context) (string, error) {
			return "current", nil
		}, func(result string, _ error) {
			c.vm.SearchQuery = result
			close(current)
		})
	})
	<-current
	close(release)
	c.jobs.Wait()
	if got := c.Snapshot().SearchQuery; got != "current" {
		t.Fatalf("stale completion overwrote current result: %q", got)
	}
}

func TestHistoryBranchScopeAndCommitDetail(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "history")
	parent := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "switch", "-c", "topic")
	gitFixture(t, repo, "commit", "--allow-empty", "-m", "Topic change", "-m", "First paragraph.\n\nSecond paragraph.")
	topic := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "switch", "main")
	gitFixture(t, repo, "commit", "--allow-empty", "-m", "Main change")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.act.SetMiddleTab(views.TabHistory)
	vm := h.await(t, "all branch history", func(vm views.ViewModel) bool {
		return vm.HistoryAllBranches && len(vm.Commits) == 3 && !vm.BranchesLoading
	})
	if vm.CommitMaxLanes < 2 {
		t.Fatalf("diverged tips require two lanes: %+v", vm.Commits)
	}
	h.act.SelectCommit(topic)
	vm = h.await(t, "full commit detail", func(vm views.ViewModel) bool {
		return vm.SelectedCommitDetail != nil && strings.Contains(vm.SelectedCommitDetail.Body, "Second paragraph.")
	})
	if want := []string{parent}; !slices.Equal(vm.SelectedCommitDetail.Parents, want) {
		t.Errorf("parents: %v, want %v", vm.SelectedCommitDetail.Parents, want)
	}
	h.act.ToggleHistoryAllBranches()
	vm = h.await(t, "current branch history", func(vm views.ViewModel) bool {
		return !vm.HistoryAllBranches && len(vm.Commits) == 2 && vm.SelectedCommitDetail == nil
	})
	if vm.Commits[0].Subject != "Main change" || vm.Commits[0].Graph == nil || !vm.Commits[0].Graph.IsHead {
		t.Fatalf("current branch tip: %+v", vm.Commits[0])
	}
	h.act.SetHistoryBranch("refs/heads/topic")
	h.await(t, "topic branch history", func(vm views.ViewModel) bool {
		return vm.HistoryBranchRef == "refs/heads/topic" && len(vm.Commits) == 2 && vm.Commits[0].Hash == topic
	})
}

func TestHistorySortInspectorAndTags(t *testing.T) {
	root := testRoot(t)
	t.Setenv("GIT_AUTHOR_DATE", "2020-01-01T12:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T12:00:00Z")
	repo := initRepo(t, root, "history")
	gitFixture(t, repo, "tag", "v1")
	gitFixture(t, repo, "branch", "side")
	commit := func(day, subject string) {
		t.Helper()
		t.Setenv("GIT_COMMITTER_DATE", "2020-01-"+day+"T12:00:00Z")
		gitFixture(t, repo, "commit", "--allow-empty", "-m", subject)
	}
	commit("02", "main one")
	commit("04", "main two")
	gitFixture(t, repo, "switch", "side")
	commit("03", "side one")
	commit("05", "side two")
	sideTip := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "tag", "-a", "v2", "-m", "Release two")
	gitFixture(t, repo, "switch", "main")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-06T12:00:00Z")
	gitFixture(t, repo, "merge", "--no-ff", "-m", "merge", "-m", "Message body.", "side")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.act.SetHistoryBranch("") // Explorer's All Commits row.
	vm := h.await(t, "initial history and refs", func(vm views.ViewModel) bool {
		return len(vm.Commits) == 6 && !vm.BranchesLoading
	})
	if vm.HistorySortOrder != model.SortByDate || vm.InspectorTab != views.TabInspectorChanges || vm.Commits[2].Subject != "main two" {
		t.Fatalf("date-order defaults: order=%q tab=%v third commit=%q", vm.HistorySortOrder, vm.InspectorTab, vm.Commits[2].Subject)
	}
	if len(vm.Tags) != 2 || vm.Tags[0].Name != "v2" || vm.Tags[1].Name != "v1" {
		t.Fatalf("tag creator date order: %+v", vm.Tags)
	}
	if merge := vm.Commits[0]; !merge.HasBody || merge.Body != "" {
		t.Errorf("log body metadata: %+v", merge)
	}
	h.act.SetHistorySortOrder(model.SortByTopo)
	vm = h.await(t, "topological graph", func(vm views.ViewModel) bool {
		return vm.HistorySortOrder == model.SortByTopo && len(vm.Commits) == 6
	})
	if vm.Commits[2].Subject != "side one" || vm.Commits[2].Graph == nil || vm.CommitMaxLanes < 2 {
		t.Fatalf("topological commit and graph: %+v", vm.Commits[2])
	}
	h.act.SelectCommit(vm.Commits[0].Hash)
	h.act.SetCommitInspectorTab(views.TabInspectorCommit)
	vm = h.await(t, "full detail in Commit tab", func(vm views.ViewModel) bool {
		return vm.InspectorTab == views.TabInspectorCommit && vm.SelectedCommitDetail != nil && vm.SelectedCommitDetail.Body != ""
	})
	if !vm.SelectedCommitDetail.HasBody || vm.SelectedCommitDetail.Graph == nil {
		t.Errorf("selected detail lost graph or body metadata: %+v", vm.SelectedCommitDetail)
	}
	h.act.SetCommitInspectorTab(views.TabInspectorChanges)
	if vm := h.Snapshot(); vm.InspectorTab != views.TabInspectorChanges || vm.SelectedCommitHash == "" {
		t.Errorf("switching inspector tabs lost selection or tab: %+v", vm.SelectedCommitDetail)
	}
	h.act.SetHistoryBranch("refs/tags/v2")
	h.await(t, "annotated tag resolves to its commit", func(vm views.ViewModel) bool {
		return vm.HistoryBranchRef == "refs/tags/v2" && vm.SelectedCommitHash == sideTip && len(vm.Commits) == 1
	})
	h.act.SetHistoryBranch("")
	h.await(t, "all commits clear ref filter", func(vm views.ViewModel) bool {
		return vm.HistoryAllBranches && vm.HistoryBranchRef == "" && len(vm.Commits) == 6
	})
}

func TestFetchAndPullStrategies(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "sync")
	remote, peer := filepath.Join(t.TempDir(), "origin.git"), filepath.Join(t.TempDir(), "peer")
	gitFixture(t, root, "init", "--bare", remote)
	gitFixture(t, repo, "remote", "add", "origin", remote)
	gitFixture(t, repo, "push", "-u", "origin", "main")
	gitFixture(t, root, "clone", "-b", "main", remote, peer)
	gitFixture(t, peer, "config", "user.email", "peer@example.test")
	gitFixture(t, peer, "config", "user.name", "Peer")
	remoteCommit := func(name string) string {
		writeFixture(t, peer, name+".txt", name+"\n")
		gitFixture(t, peer, "add", name+".txt")
		gitFixture(t, peer, "commit", "-m", name)
		gitFixture(t, peer, "push", "origin", "main")
		return gitFixture(t, peer, "rev-parse", "HEAD")
	}
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.await(t, "initial branches", func(vm views.ViewModel) bool { return !vm.BranchesLoading && len(vm.Branches) > 0 })

	h.act.FetchSelected()
	h.await(t, "initial fetch", func(vm views.ViewModel) bool {
		return !vm.SyncRunning && !vm.BranchesLoading && vm.Toast != nil && vm.Toast.Text == "Fetched remotes."
	})
	gitFixture(t, repo, "update-ref", "refs/remotes/origin/stale", "HEAD")
	want := remoteCommit("fast-forward")
	h.act.FetchSelected()
	h.await(t, "fetch reflects ahead/behind", func(vm views.ViewModel) bool {
		return !vm.SyncRunning && !vm.BranchesLoading && vm.SelectedRepo.Behind == 1 &&
			!slices.ContainsFunc(vm.Branches, func(b model.BranchInfo) bool { return b.Name == "origin/stale" })
	})
	h.act.PullSelected(model.PullFFOnly)
	h.await(t, "fast-forward pull", func(vm views.ViewModel) bool {
		return !vm.SyncRunning && !vm.BranchesLoading && vm.SelectedRepo.HeadSHA == want
	})
	h.act.PullRepo(filepath.Join(root, "no-longer-in-workspace"), model.PullFFOnly)
	if vm := h.Snapshot(); vm.SyncRunning || vm.SelectedRepo.Path != repo {
		t.Fatalf("a stale sidebar action changed the active repository: %+v", vm.SelectedRepo)
	}
	want = remoteCommit("upstream-fast-forward")
	h.act.FetchRepo(repo)
	h.await(t, "upstream ready to fast-forward", func(vm views.ViewModel) bool {
		return !vm.SyncRunning && !vm.BranchesLoading && vm.SelectedRepo.Behind == 1
	})
	h.act.FastForwardUpstream()
	h.await(t, "fast-forward to existing upstream", func(vm views.ViewModel) bool {
		return !vm.SyncRunning && !vm.BranchesLoading && vm.SelectedRepo.HeadSHA == want
	})

	for _, strategy := range []model.PullStrategy{model.PullRebase, model.PullMerge} {
		t.Run(string(strategy), func(t *testing.T) {
			want := remoteCommit("remote-" + string(strategy))
			file := "local-" + string(strategy) + ".txt"
			writeFixture(t, repo, file, "local\n")
			gitFixture(t, repo, "add", file)
			gitFixture(t, repo, "commit", "-m", file)
			old := gitFixture(t, repo, "rev-parse", "HEAD")
			h.act.PullSelected(strategy)
			h.await(t, "pull resolved", func(vm views.ViewModel) bool {
				return !vm.SyncRunning && !vm.BranchesLoading && vm.SelectedRepo.HeadSHA != old &&
					vm.Toast != nil && vm.Toast.Text == "Pulled current branch."
			})
			parents := strings.Fields(gitFixture(t, repo, "show", "-s", "--format=%P", "HEAD"))
			if strategy == model.PullMerge {
				if !slices.Equal(parents, []string{old, want}) {
					t.Fatalf("merge parents: %v; want %s and %s", parents, old, want)
				}
			} else if !slices.Equal(parents, []string{want}) {
				t.Fatalf("rebase parents: %v; want %s", parents, want)
			}
		})
	}
}

func TestBranchActionsAndConflictRecovery(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "branches")
	gitFixture(t, repo, "switch", "-c", "side")
	writeFixture(t, repo, "side.txt", "side\n")
	gitFixture(t, repo, "add", "side.txt")
	gitFixture(t, repo, "commit", "-m", "Side commit")
	side := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "switch", "main")
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	settled := func(vm views.ViewModel) bool { return !vm.SyncRunning && !vm.BranchesLoading && vm.BusyMessage == "" }
	h.await(t, "branches loaded", settled)

	h.act.OpenBranchModal("switch")
	h.act.SwitchBranch("refs/heads/side")
	h.await(t, "switched to side via modal", func(vm views.ViewModel) bool {
		return settled(vm) && !vm.BranchModalOpen && vm.SelectedRepo.Branch == "side"
	})
	h.act.SwitchBranch("refs/heads/main")
	h.await(t, "switched to main", func(vm views.ViewModel) bool {
		return settled(vm) && vm.SelectedRepo.Branch == "main"
	})
	h.act.FastForwardBranch("refs/heads/side")
	h.await(t, "fast-forwarded main", func(vm views.ViewModel) bool {
		return settled(vm) && vm.SelectedRepo.HeadSHA == side
	})

	gitFixture(t, repo, "switch", "-c", "merge-target")
	gitFixture(t, repo, "commit", "--allow-empty", "-m", "Clean merge target")
	gitFixture(t, repo, "switch", "main")
	h.act.MergeBranch("refs/heads/merge-target", true)
	h.await(t, "created merge commit", func(vm views.ViewModel) bool {
		return settled(vm) && vm.Toast != nil && vm.Toast.Text == "Merge complete."
	})
	if got := strings.Fields(gitFixture(t, repo, "show", "-s", "--format=%P", "HEAD")); len(got) != 2 {
		t.Errorf("no-ff merge has parents %v", got)
	}
	gitFixture(t, repo, "switch", "-c", "onto")
	gitFixture(t, repo, "commit", "--allow-empty", "-m", "Clean rebase target")
	onto := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "switch", "main")
	gitFixture(t, repo, "commit", "--allow-empty", "-m", "Local change to replay")
	h.act.RebaseBranch("refs/heads/onto")
	h.await(t, "rebased current branch", func(vm views.ViewModel) bool {
		return settled(vm) && vm.Toast != nil && vm.Toast.Text == "Rebase complete."
	})
	if got := gitFixture(t, repo, "rev-parse", "HEAD^"); got != onto {
		t.Errorf("rebased parent %s, want %s", got, onto)
	}

	gitFixture(t, repo, "switch", "-c", "conflict")
	writeFixture(t, repo, "code.go", "package sample\nconst value = 10\n")
	gitFixture(t, repo, "commit", "-am", "Conflicting side")
	gitFixture(t, repo, "switch", "main")
	writeFixture(t, repo, "code.go", "package sample\nconst value = 20\n")
	gitFixture(t, repo, "commit", "-am", "Conflicting current")
	before := gitFixture(t, repo, "rev-parse", "HEAD")

	h.act.OpenBranchModal("ff")
	h.act.FastForwardBranch("refs/heads/conflict")
	h.await(t, "fast-forward divergence", func(vm views.ViewModel) bool {
		return settled(vm) && strings.Contains(vm.BranchModalError, "use Merge or Rebase")
	})
	for _, tc := range []struct {
		action string
		kind   model.RepoOperationKind
		run    func()
	}{
		{"merge", model.OpMerge, func() { h.act.MergeBranch("refs/heads/conflict", false) }},
		{"rebase", model.OpRebase, func() { h.act.RebaseBranch("refs/heads/conflict") }},
	} {
		t.Run(tc.action, func(t *testing.T) {
			h.act.SetBranchModalAction(tc.action)
			tc.run()
			h.await(t, "reported "+tc.action+" conflict", func(vm views.ViewModel) bool {
				return settled(vm) && vm.OperationState.InProgress && vm.OperationState.HasConflicts &&
					vm.OperationState.Kind == tc.kind && slices.Equal(vm.OperationState.ConflictFiles, []string{"code.go"}) &&
					strings.Contains(vm.BranchModalError, "unresolved conflicts") &&
					(tc.kind != model.OpRebase || (vm.RebaseStep == 1 && vm.RebaseTotal == 1))
			})
			h.act.AbortOperation()
			h.await(t, "aborted "+tc.action, func(vm views.ViewModel) bool {
				return settled(vm) && !vm.OperationState.InProgress && vm.SelectedRepo.HeadSHA == before
			})
			if status := gitFixture(t, repo, "status", "--porcelain"); status != "" {
				t.Errorf("abort left modifications: %q", status)
			}
		})
	}
	h.act.CloseBranchModal()
	h.act.CherryPickCommit("refs/heads/conflict")
	h.await(t, "cherry-pick sidebar badge and banner", func(vm views.ViewModel) bool {
		return settled(vm) && vm.RepoOperations[repo] == branch.OpCherryPick &&
			vm.OperationState.Kind == branch.OpCherryPick && vm.OperationState.HasConflicts
	})
	writeFixture(t, repo, "code.go", "package sample\nconst value = 30\n")
	gitFixture(t, repo, "add", "code.go")
	h.act.RefreshSelected()
	h.await(t, "resolved cherry-pick", func(vm views.ViewModel) bool {
		return settled(vm) && vm.OperationState.Kind == branch.OpCherryPick && !vm.OperationState.HasConflicts
	})
	h.act.ContinueOperation()
	h.await(t, "continued cherry-pick", func(vm views.ViewModel) bool {
		return settled(vm) && !vm.OperationState.InProgress && vm.SelectedRepo.HeadSHA != before
	})
}

func TestFontAdjustmentPersistsLatestAndResets(t *testing.T) {
	cfg := config.Default()
	cfg.UI = config.UIConfig{FontSize: 15, MonoFontSize: 18}
	h := testController(t, cfg)
	if vm := h.Snapshot(); vm.UIFontSize != 15 || vm.MonoFontSize != 18 {
		t.Fatalf("initial fonts %d/%d", vm.UIFontSize, vm.MonoFontSize)
	}
	h.act.IncreaseFontSize()
	h.act.AdjustUIFontSize(10)
	h.act.AdjustMonoFontSize(-30)
	if vm := h.Snapshot(); vm.UIFontSize != 18 || vm.MonoFontSize != 10 {
		t.Fatalf("clamped independent fonts %d/%d", vm.UIFontSize, vm.MonoFontSize)
	}
	h.act.DecreaseFontSize()
	h.act.ResetFontSizes()
	h.act.AdjustMonoFontSize(3)
	h.Close()
	got, err := config.Load(h.cfgPath)
	if err != nil || got.UI != (config.UIConfig{FontSize: 12, MonoFontSize: 15}) {
		t.Fatalf("saved fonts = %+v, %v", got, err)
	}
	if cfg.UI != (config.UIConfig{FontSize: 15, MonoFontSize: 18}) {
		t.Fatal("controller mutated the config shared with services")
	}
}

func TestV4BranchAndCommitActions(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "operations")
	base := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "branch", "ff-target")
	gitFixture(t, repo, "branch", "merge-target")
	gitFixture(t, repo, "switch", "-c", "source")
	writeFixture(t, repo, "source.txt", "source\n")
	gitFixture(t, repo, "add", "source.txt")
	gitFixture(t, repo, "commit", "-m", "Source change")
	source := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "switch", "-c", "onto", base)
	gitFixture(t, repo, "commit", "--allow-empty", "-m", "New base")
	onto := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "switch", "main")
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	settled := func(vm views.ViewModel) bool { return !vm.BranchesLoading && vm.BusyMessage == "" }
	h.await(t, "branch list", settled)
	run := func(d views.ActionDialog, in views.ActionInput, success string) {
		t.Helper()
		h.act.OpenActionDialog(d)
		opened := h.Snapshot().ActionDialog
		if opened == nil {
			t.Fatalf("could not open %s", d.Kind)
		}
		h.act.SubmitActionDialog(opened.ID, in)
		h.await(t, success, func(vm views.ViewModel) bool {
			return settled(vm) && vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == success
		})
	}
	local := func(name string) model.BranchInfo {
		return model.BranchInfo{Name: name, FullRef: "refs/heads/" + name}
	}
	run(views.ActionDialog{Kind: views.ActionNewBranch, Base: base}, views.ActionInput{Text: "temporary"}, "Created branch.")
	run(views.ActionDialog{Kind: views.ActionRenameBranch, Target: local("temporary")}, views.ActionInput{Text: "renamed"}, "Renamed branch.")
	run(views.ActionDialog{Kind: views.ActionDeleteBranch, Target: local("renamed")}, views.ActionInput{}, "Deleted branch.")
	run(views.ActionDialog{Kind: views.ActionCreateTag, Base: source}, views.ActionInput{Text: "v4-test"}, "Created tag.")
	if got := gitFixture(t, repo, "rev-parse", "refs/tags/v4-test"); got != source {
		t.Fatalf("tag points to %s, want %s", got, source)
	}
	writeFixture(t, repo, "code.go", "dirty\n")
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionBranchDrop, Source: local("source"), Target: local("merge-target")})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{DropAction: "merge"})
	h.await(t, "dirty checkout error", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog != nil && strings.Contains(vm.ActionDialog.Error, "uncommitted changes")
	})
	h.act.CloseActionDialog()
	run(views.ActionDialog{Kind: views.ActionBranchDrop, Source: local("source"), Target: local("ff-target")},
		views.ActionInput{DropAction: "ff"}, "Fast-forward complete.")
	if got := gitFixture(t, repo, "branch", "--show-current"); got != "main" {
		t.Fatalf("inactive fast-forward checked out %s", got)
	}
	if got := gitFixture(t, repo, "rev-parse", "ff-target"); got != source {
		t.Fatalf("fast-forward target = %s, want %s", got, source)
	}
	writeFixture(t, repo, "code.go", "package sample\n\nconst value = 1\n")
	run(views.ActionDialog{Kind: views.ActionBranchDrop, Source: local("source"), Target: local("merge-target")},
		views.ActionInput{DropAction: "merge", Option: true}, "Merge complete.")
	if got := gitFixture(t, repo, "show", "-s", "--format=%P", "merge-target"); got != base+" "+source {
		t.Fatalf("unexpected merge parents %q", got)
	}
	run(views.ActionDialog{Kind: views.ActionBranchDrop, Source: local("source"), Target: local("onto")},
		views.ActionInput{DropAction: "rebase"}, "Rebase complete.")
	if got := gitFixture(t, repo, "rev-parse", "source^"); got != onto {
		t.Fatalf("rebased parent = %s, want %s", got, onto)
	}
	h.act.SwitchBranch("refs/heads/main")
	h.await(t, "main checkout", func(vm views.ViewModel) bool { return settled(vm) && vm.SelectedRepo.Branch == "main" })
	h.act.CherryPickCommit(source)
	picked := h.await(t, "cherry-picked commit", func(vm views.ViewModel) bool {
		return settled(vm) && vm.Toast != nil && vm.Toast.Text == "Cherry-picked commit."
	}).SelectedRepo.HeadSHA
	h.act.RevertCommit(picked)
	h.await(t, "reverted commit", func(vm views.ViewModel) bool {
		return settled(vm) && vm.Toast != nil && vm.Toast.Text == "Reverted commit."
	})
	run(views.ActionDialog{Kind: views.ActionReset, Commit: model.CommitItem{Hash: base}},
		views.ActionInput{ResetMode: model.ResetMixed}, "Reset branch.")
	if got := gitFixture(t, repo, "rev-parse", "HEAD"); got != base {
		t.Fatalf("reset HEAD = %s, want %s", got, base)
	}
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionDeleteBranch, Target: local("source")})
	id := h.Snapshot().ActionDialog.ID
	h.act.SubmitActionDialog(id, views.ActionInput{})
	h.await(t, "safe delete refused", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog != nil && vm.ActionDialog.Unmerged
	})
	h.act.SubmitActionDialog(id, views.ActionInput{})
	if vm := h.Snapshot(); vm.BusyMessage != "" || vm.ActionDialog == nil {
		t.Fatal("unmerged deletion proceeded without explicit force")
	}
	h.act.SubmitActionDialog(id, views.ActionInput{Option: true})
	h.await(t, "force deleted branch", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && !slices.ContainsFunc(vm.Branches, func(b model.BranchInfo) bool { return b.Name == "source" })
	})
}

func TestV4StashPreviewAndFileHistory(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "stashes")
	writeFixture(t, repo, "other.txt", "base\n")
	gitFixture(t, repo, "add", "other.txt")
	gitFixture(t, repo, "commit", "-m", "Other file")
	writeFixture(t, repo, "code.go", "package sample\nconst newCode = 5\n")
	writeFixture(t, repo, "other.txt", "modified\n")
	writeFixture(t, repo, "extra.txt", "untracked\n")
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.await(t, "loaded working changes", func(vm views.ViewModel) bool { return !vm.BranchesLoading && len(vm.Changes) == 3 })
	save := func(d views.ActionDialog, input views.ActionInput) {
		t.Helper()
		h.act.OpenActionDialog(d)
		h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, input)
	}
	save(views.ActionDialog{Kind: views.ActionSaveStash, File: "code.go"}, views.ActionInput{Text: "partial"})
	vm := h.await(t, "partial stash", func(vm views.ViewModel) bool {
		return vm.ActionDialog == nil && len(vm.Stashes) == 1 && len(vm.Changes) == 2
	})
	partial := vm.Stashes[0]
	h.act.SelectStash(partial)
	h.await(t, "preview partial stash", func(vm views.ViewModel) bool {
		return vm.SelectedStash != nil && !vm.StashFilesLoading && len(vm.StashFiles) == 1 && vm.StashFiles[0].Path == "code.go"
	})
	h.act.SelectCommitFile("code.go")
	h.await(t, "stash diff", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && vm.CurrentDiff.Path == "code.go" && len(vm.CurrentDiff.Hunks) > 0
	})
	h.act.FileHistory("code.go")
	h.await(t, "file history", func(vm views.ViewModel) bool {
		return vm.MiddleTab == views.TabHistory && vm.CommitFileFilter == "code.go" && vm.HistoryAllBranches &&
			vm.HistoryBranchRef == "" && vm.SelectedStash == nil &&
			slices.ContainsFunc(vm.Commits, func(c model.CommitItem) bool { return c.Subject == "Initial commit" }) &&
			!slices.ContainsFunc(vm.Commits, func(c model.CommitItem) bool { return c.Subject == "Other file" })
	})
	h.act.ClearCommitFileFilter()
	h.await(t, "clear file history", func(vm views.ViewModel) bool {
		return vm.CommitFileFilter == "" && slices.ContainsFunc(vm.Commits, func(c model.CommitItem) bool { return c.Subject == "Other file" })
	})
	h.act.ApplyStash(partial)
	h.await(t, "applied stash without dropping", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && len(vm.Stashes) == 1 && len(vm.Changes) == 3
	})
	save(views.ActionDialog{Kind: views.ActionSaveStash}, views.ActionInput{Text: "full", Option: true})
	vm = h.await(t, "full stash including untracked", func(vm views.ViewModel) bool {
		return vm.ActionDialog == nil && vm.BusyMessage == "" && len(vm.Stashes) == 2
	})
	h.act.SelectStash(vm.Stashes[0])
	h.await(t, "full stash preview", func(vm views.ViewModel) bool { return len(vm.StashFiles) == 3 })
	h.act.SelectCommitFile("extra.txt")
	h.await(t, "untracked stash diff", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && vm.CurrentDiff.Path == "extra.txt" && len(vm.CurrentDiff.Hunks) > 0
	})
	h.act.PopStash(vm.Stashes[0])
	vm = h.await(t, "popped stash", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && len(vm.Stashes) == 1 && len(vm.Changes) == 3 && vm.SelectedStash == nil
	})
	save(views.ActionDialog{Kind: views.ActionDropStash, Stash: vm.Stashes[0]}, views.ActionInput{})
	h.await(t, "dropped stash", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && !vm.BranchesLoading && vm.ActionDialog == nil && len(vm.Stashes) == 0
	})
}
