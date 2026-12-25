package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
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
)

func v6Controller(t *testing.T, root, repo string, count int) *stateHarness {
	t.Helper()
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, count)
	h.act.SelectRepo(repo)
	h.await(t, "V6 repository selected", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == repo && !vm.GitFlowLoading && !vm.LFSStatusLoading && !vm.BranchesLoading
	})
	return h
}

func v6Submit(t *testing.T, h *stateHarness, dialog views.ActionDialog, input views.ActionInput) {
	t.Helper()
	h.act.OpenActionDialog(dialog)
	opened := h.Snapshot().ActionDialog
	if opened == nil || opened.Kind != dialog.Kind {
		t.Fatalf("opening %s got %+v", dialog.Kind, opened)
	}
	h.act.SubmitActionDialog(opened.ID, input)
}

func TestV6TagActions(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "tags")
	remote := filepath.Join(t.TempDir(), "origin.git")
	gitFixture(t, repo, "init", "--bare", remote)
	gitFixture(t, repo, "remote", "add", "origin", remote)
	h := v6Controller(t, root, repo, 1)
	created := func(text string) {
		h.await(t, text, func(vm views.ViewModel) bool {
			return vm.BusyMessage == "" && !vm.BranchesLoading && vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == text
		})
	}
	remoteTags := func() string { return gitFixture(t, remote, "tag", "--list") }
	create := views.ActionDialog{Kind: views.ActionCreateTag, Base: "HEAD"}
	v6Submit(t, h, create, views.ActionInput{Text: "v6", SecondaryText: "Release notes", Option: true})
	created("Created and pushed tag.")
	if kind := gitFixture(t, remote, "cat-file", "-t", "refs/tags/v6"); kind != "tag" ||
		gitFixture(t, remote, "tag", "--list", "v6", "--format=%(contents:subject)") != "Release notes" {
		t.Fatalf("remote tag is %s or lost annotation", kind)
	}
	v6Submit(t, h, create, views.ActionInput{Text: "single"})
	created("Created tag.")
	if kind := gitFixture(t, repo, "cat-file", "-t", "refs/tags/single"); kind != "commit" || remoteTags() != "v6" {
		t.Fatalf("lightweight local tag is %s, remote tags %q", kind, remoteTags())
	}
	h.act.PushTag("single")
	created("Pushed tag 'single'.")
	for _, name := range []string{"all-a", "all-b"} {
		v6Submit(t, h, create, views.ActionInput{Text: name})
		created("Created tag.")
	}
	h.act.PushAllTags()
	created("Pushed all tags.")
	if got := remoteTags(); got != "all-a\nall-b\nsingle\nv6" {
		t.Fatalf("after push all remote tags = %q", got)
	}
	remove := views.ActionDialog{Kind: views.ActionDeleteTag, Tag: model.TagInfo{Name: "single"}}
	v6Submit(t, h, remove, views.ActionInput{})
	created("Deleted tag.")
	if remoteTags() != "all-a\nall-b\nsingle\nv6" || gitFixture(t, repo, "tag", "--list", "single") != "" {
		t.Fatal("local deletion failed or removed a remote tag")
	}
	remove.Tag.Name = "v6"
	v6Submit(t, h, remove, views.ActionInput{Option: true})
	created("Deleted tag.")
	if remoteTags() != "all-a\nall-b\nsingle" || gitFixture(t, repo, "tag", "--list", "v6") != "" {
		t.Fatal("remote deletion did not remove both refs")
	}
}

func TestV6GitFlowActions(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "flow")
	h := v6Controller(t, root, repo, 1)
	settled := func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && !vm.GitFlowLoading && !vm.BranchesLoading && vm.ActionDialog == nil && vm.GitFlow.Initialized
	}
	cfg := model.GitFlowConfig{ProductionBranch: "main", DevelopBranch: "develop", FeaturePrefix: "feature/", ReleasePrefix: "release/", HotfixPrefix: "hotfix/", TagPrefix: "v"}
	v6Submit(t, h, views.ActionDialog{Kind: views.ActionGitFlowInit}, views.ActionInput{FlowConfig: cfg})
	h.await(t, "flow setup", settled)
	start := func(kind model.GitFlowKind, name string) string {
		t.Helper()
		v6Submit(t, h, views.ActionDialog{Kind: views.ActionGitFlowStart, FlowKind: kind}, views.ActionInput{Text: name})
		branch := string(kind) + "/" + name
		h.await(t, "checked out "+branch, func(vm views.ViewModel) bool { return settled(vm) && vm.SelectedRepo.Branch == branch })
		return branch
	}
	finish := func(kind model.GitFlowKind, topic, name string, tag bool) {
		t.Helper()
		head := gitFixture(t, repo, "rev-parse", "HEAD")
		h.OnWindowFocus()
		h.await(t, "external changes settled before finishing "+topic, func(vm views.ViewModel) bool {
			return vm.SelectedRepo.HeadSHA == head && !vm.SelectedWorktree.IsDirty && len(vm.Changes) == 0
		})
		v6Submit(t, h, views.ActionDialog{Kind: views.ActionGitFlowFinish, FlowKind: kind, FlowName: name,
			Target: model.BranchInfo{Name: topic, FullRef: "refs/heads/" + topic}},
			views.ActionInput{Option: true, CreateTag: tag, SecondaryText: "Release notes"})
	}
	for _, tc := range []struct {
		kind model.GitFlowKind
		name string
		tag  bool
	}{{model.FlowFeature, "profile", false}, {model.FlowRelease, "1.2.0", true}, {model.FlowHotfix, "1.2.1", false}} {
		topic := start(tc.kind, tc.name)
		file := string(tc.kind) + ".txt"
		writeFixture(t, repo, file, tc.name+"\n")
		gitFixture(t, repo, "add", "--", file)
		gitFixture(t, repo, "commit", "-m", "Change "+file)
		finish(tc.kind, topic, tc.name, tc.tag)
		h.await(t, "finished "+topic, func(vm views.ViewModel) bool { return settled(vm) && vm.SelectedRepo.Branch == "develop" })
		if got := gitFixture(t, repo, "branch", "--list", topic); got != "" {
			t.Errorf("topic not deleted: %q", got)
		}
		if got := gitFixture(t, repo, "show", "develop:"+file); got != tc.name {
			t.Errorf("develop %s = %q", file, got)
		}
		if tc.kind != model.FlowFeature {
			if got := gitFixture(t, repo, "show", "main:"+file); got != tc.name {
				t.Errorf("main %s = %q", file, got)
			}
		}
	}
	if tags := gitFixture(t, repo, "tag", "--list", "--format=%(refname:short) %(contents:subject)"); tags != "v1.2.0 Release notes" {
		t.Fatalf("flow tags = %q", tags)
	}
	topic := start(model.FlowFeature, "conflict")
	writeFixture(t, repo, "code.go", "conflict topic\n")
	gitFixture(t, repo, "commit", "-am", "Topic conflict")
	gitFixture(t, repo, "switch", "develop")
	writeFixture(t, repo, "code.go", "conflict base\n")
	gitFixture(t, repo, "commit", "-am", "Base conflict")
	finish(model.FlowFeature, topic, "conflict", false)
	h.await(t, "finish conflict hands off to banner", func(vm views.ViewModel) bool {
		return settled(vm) && vm.OperationState.HasConflicts && vm.OperationState.InProgress && vm.OperationState.Kind == model.OpMerge &&
			slices.Equal(vm.OperationState.ConflictFiles, []string{"code.go"}) && vm.Toast != nil &&
			vm.Toast.Kind == views.ToastWarn && strings.Contains(vm.Toast.Text, "Merge conflict while finishing")
	})
	h.act.AbortOperation()
	h.await(t, "aborted flow merge", func(vm views.ViewModel) bool { return settled(vm) && !vm.OperationState.InProgress })
}

func TestV6LFSActionsAndLazyLoads(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "assets")
	plain := initRepo(t, root, "plain")
	runner := gitexec.NewRunner(1)
	if _, err := runner.RunLFS(t.Context(), repo, "version"); errors.Is(err, exec.ErrNotFound) {
		t.Skip("git-lfs unavailable")
	} else if err != nil {
		t.Fatal(err)
	}
	actualLFS, err := exec.LookPath("git-lfs")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	t.Setenv("GROVE_TEST_LFS_BIN", actualLFS)
	t.Setenv("GROVE_TEST_LFS_CALLS", filepath.Join(shim, "calls"))
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$GROVE_TEST_LFS_CALLS"
if [ "$1" = "locks" ]; then
  printf '[{"id":"17","path":"sample.bin","owner":{"name":"Art"}}]\n'
  exit 0
fi
exec "$GROVE_TEST_LFS_BIN" "$@"
`
	if err := os.WriteFile(filepath.Join(shim, "git-lfs"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	h := v6Controller(t, root, repo, 2)
	// Suppress RepoWatcher 250ms debounce echoes from external gitFixture/writeFixture writes.
	h.watcher.Suppress(repo, time.Minute)
	workDone := func(vm views.ViewModel) bool {
		return !vm.LFSBusy && vm.BusyMessage == "" && !vm.LFSStatusLoading && !vm.LFSFilesLoading
	}
	awaitLFSFiles := func(step string, minFilesGen uint64, matches func(views.ViewModel) bool) views.ViewModel {
		t.Helper()
		return h.await(t, step, func(vm views.ViewModel) bool {
			if vm.LFSModalOpen && !vm.LFSFilesLoading && vm.LFSFilesError != "" {
				if _, curFilesGen := h.lfsGenerations(); curFilesGen >= minFilesGen {
					t.Fatalf("%s: LFS files load failed: %s", step, h.lfsDiagnostics(vm))
				}
			}
			return matches(vm)
		})
	}
	if vm := h.Snapshot(); !vm.LFSStatus.Installed || vm.LFSStatus.Enabled || vm.LFSFiles != nil {
		t.Fatalf("fresh repository LFS status = %+v", vm.LFSStatus)
	}
	gitFixture(t, repo, "config", "--unset", "core.hooksPath")
	h.act.LFSInstall()
	h.await(t, "repository-local LFS installation", func(vm views.ViewModel) bool {
		return workDone(vm) && vm.LFSStatus.Enabled && vm.Toast != nil && vm.Toast.Text == "Installed Git LFS for this repository."
	})
	h.act.LFSTrack("*.bin")
	h.await(t, "track .bin", func(vm views.ViewModel) bool {
		return workDone(vm) && vm.LFSStatus.Enabled && slices.Equal(vm.LFSStatus.TrackedPatterns, []string{"*.bin"})
	})
	remote := filepath.Join(t.TempDir(), "origin.git")
	gitFixture(t, repo, "init", "--bare", remote)
	gitFixture(t, repo, "remote", "add", "origin", remote)
	const file = "sample.bin"
	content := strings.Repeat("asset-data", 400)
	writeFixture(t, repo, file, content)
	gitFixture(t, repo, "add", ".")
	gitFixture(t, repo, "commit", "-m", "Store LFS asset")
	gitFixture(t, repo, "push", "-u", "origin", "main")
	pointer := gitFixture(t, repo, "show", "HEAD:"+file)
	writeFixture(t, repo, file, pointer+"\n")
	h.act.RefreshSelected()
	h.await(t, "pointer count on refresh", func(vm views.ViewModel) bool {
		return workDone(vm) && vm.LFSStatus.PointerCount == 1 && vm.LFSFiles == nil
	})
	readCalls := func() string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(shim, "calls"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if calls := readCalls(); !strings.Contains(calls, "ls-files\n") || strings.Contains(calls, "ls-files --json\n") || strings.Contains(calls, "ls-files -l -s\n") {
		t.Fatalf("refresh should request only LFS summaries, got %q", calls)
	}
	h.act.OpenLFSModal()
	_, openFilesGen := h.lfsGenerations()
	awaitLFSFiles("tracked file loaded on open", openFilesGen, func(vm views.ViewModel) bool {
		return workDone(vm) && vm.LFSModalOpen && len(vm.LFSFiles) == 1 && vm.LFSFiles[0].SizeBytes == int64(len(content)) && !vm.LFSFiles[0].Downloaded
	})
	if calls := readCalls(); !strings.Contains(calls, "ls-files --json\n") && !strings.Contains(calls, "ls-files -l -s\n") {
		t.Fatalf("opening the sheet did not request the LFS file details: %q", calls)
	}
	if strings.Contains(readCalls(), "locks --json\n") {
		t.Fatal("git lfs locks was called before selecting the Locks tab")
	}
	h.act.LFSLoadLocks()
	h.await(t, "locks loaded on demand", func(vm views.ViewModel) bool {
		return vm.LFSLocksLoaded && !vm.LFSLocksLoading && slices.Equal(vm.LFSLocks, []model.LFSLock{{ID: "17", Path: file, Owner: "Art"}})
	})
	h.act.LFSRefreshLocks()
	h.await(t, "explicit locks refresh", func(vm views.ViewModel) bool { return vm.LFSLocksLoaded && !vm.LFSLocksLoading })
	if strings.Count(readCalls(), "locks --json\n") != 2 {
		t.Fatal("expected a lock list request for each explicit load")
	}
	_, pullFilesGen := h.lfsGenerations()
	h.act.LFSPullFile(file)
	awaitLFSFiles("pull checked out the asset", pullFilesGen, func(vm views.ViewModel) bool {
		return workDone(vm) && vm.LFSStatus.PointerCount == 0 && len(vm.LFSFiles) == 1 && vm.LFSFiles[0].Downloaded &&
			vm.Toast != nil && vm.Toast.Text == "LFS pull complete."
	})
	got, err := os.ReadFile(filepath.Join(repo, file))
	if err != nil || string(got) != content {
		t.Fatalf("pulled file is not the expected asset: %v", err)
	}
	h.act.LFSPrune()
	h.await(t, "prune complete", func(vm views.ViewModel) bool {
		return workDone(vm) && vm.Toast != nil && vm.Toast.Text == "LFS prune complete."
	})
	h.act.LFSUntrack("*.bin")
	h.await(t, "untrack removed pattern", func(vm views.ViewModel) bool { return workDone(vm) && len(vm.LFSStatus.TrackedPatterns) == 0 })
	h.act.SelectRepo(plain)
	h.await(t, "selection discards prior repo's LFS results", func(vm views.ViewModel) bool {
		return vm.SelectedRepoPath == plain && workDone(vm) && !vm.LFSStatus.Enabled && !vm.LFSModalOpen && vm.LFSFiles == nil &&
			!vm.LFSLocksLoaded && vm.LFSLocks == nil
	})
	if strings.Count(readCalls(), "locks --json\n") != 2 {
		t.Fatal("refresh or selection unexpectedly fetched locks")
	}
}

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

func (h *stateHarness) lfsGenerations() (statusGen, filesGen uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lfsStatusRequest.generation, h.lfsFilesRequest.generation
}

func (h *stateHarness) lfsDiagnostics(vm views.ViewModel) string {
	statusGen, filesGen := h.lfsGenerations()
	return fmt.Sprintf("lfs={modalOpen=%t enabled=%t statusLoading=%t filesLoading=%t files=%d filesErr=%q statusGen=%d filesGen=%d}",
		vm.LFSModalOpen, vm.LFSStatus.Enabled, vm.LFSStatusLoading, vm.LFSFilesLoading, len(vm.LFSFiles), vm.LFSFilesError, statusGen, filesGen)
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
			t.Fatalf("%s: busy=%q, repos=%d, selected=%q, files=%v, commits=%d, toast=%+v, %s",
				step, vm.BusyMessage, vm.TotalRepos, vm.SelectedWorktreePath, vm.Changes, len(vm.Commits), vm.Toast, h.lfsDiagnostics(vm))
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
	writeFixture(t, beta, "after-focus", "changed in another repository\n")
	h.OnWindowFocus()
	vm = h.await(t, "focus refresh", func(vm views.ViewModel) bool {
		if vm.Scanning || vm.BusyMessage != "" {
			t.Fatal("focus refresh is blocking")
		}
		return repoIn(vm, beta).UntrackedCount == 1 && hasFile(vm.Changes, "after-focus", false)
	})
	if !repoIn(vm, beta).ScannedAt.After(beforeBeta) {
		t.Fatal("focus did not refresh the unselected repository")
	}
	beforeBeta = repoIn(vm, beta).ScannedAt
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
	writeFixture(t, beta, "after-queued-focus", "one more external edit\n")
	h.OnWindowFocus()
	close(release)
	h.await(t, "focus refresh queued behind another repository write", func(vm views.ViewModel) bool {
		return !vm.Scanning && vm.BusyMessage == "" && vm.SelectedRepo.ScannedAt.After(beforeBeta) && vm.SelectedRepo.UntrackedCount == 2
	})
}

func TestExternalGitRefreshesSelectedAndUnselectedRepositories(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires the Darwin metadata watcher")
	}
	root := testRoot(t)
	alpha, beta := initRepo(t, root, "alpha"), initRepo(t, root, "beta")
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 2)
	h.act.SelectRepo(alpha)
	h.await(t, "initial selection", func(vm views.ViewModel) bool {
		return len(vm.Branches) == 1 && len(vm.Commits) == 1
	})

	await := func(step string, matches func(views.ViewModel) bool) views.ViewModel {
		t.Helper()
		return h.await(t, step, func(vm views.ViewModel) bool {
			if vm.BusyMessage != "" || vm.Scanning {
				t.Fatal("external change started a blocking refresh")
			}
			return matches(vm)
		})
	}
	for _, repo := range []string{alpha, beta} {
		selected := repo == alpha
		writeFixture(t, repo, "code.go", "package sample\n\nconst value = 2\n")
		gitFixture(t, repo, "add", "code.go")
		await("external stage", func(vm views.ViewModel) bool {
			return repoIn(vm, repo).StagedCount == 1 && (!selected || hasFile(vm.Changes, "code.go", true))
		})
		gitFixture(t, repo, "switch", "-c", "agent/topic")
		gitFixture(t, repo, "branch", "--set-upstream-to=main", "agent/topic")
		await("external branch", func(vm views.ViewModel) bool {
			return repoIn(vm, repo).Branch == "agent/topic" && (!selected || slices.ContainsFunc(vm.Branches, func(b model.BranchInfo) bool {
				return b.Name == "agent/topic" && b.IsCurrent && b.Upstream == "main"
			}))
		})
		gitFixture(t, repo, "commit", "-m", "External commit")
		head := gitFixture(t, repo, "rev-parse", "HEAD")
		await("external commit", func(vm views.ViewModel) bool {
			summary := repoIn(vm, repo)
			return summary.HeadSHA == head && summary.StagedCount == 0 && summary.Ahead == 1 &&
				(!selected || len(vm.Commits) > 0 && vm.Commits[0].Hash == head && slices.ContainsFunc(vm.Branches, func(b model.BranchInfo) bool {
					return b.Name == "agent/topic" && b.Ahead == 1
				}))
		})
	}
	// An operation in an unselected repo still needs its sidebar badge.
	gitFixture(t, beta, "switch", "main")
	gitFixture(t, beta, "merge", "--no-ff", "--no-commit", "agent/topic")
	await("external merge starts", func(vm views.ViewModel) bool {
		return vm.SelectedRepoPath == alpha && vm.RepoOperations[beta] == model.OpMerge
	})
	gitFixture(t, beta, "merge", "--abort")
	await("external merge ends", func(vm views.ViewModel) bool { return vm.RepoOperations[beta] == model.OpNone })
	h.act.SelectRepo(beta)
	await("select externally updated repository", func(vm views.ViewModel) bool {
		return slices.ContainsFunc(vm.Commits, func(commit model.CommitItem) bool { return commit.Subject == "External commit" }) &&
			slices.ContainsFunc(vm.Branches, func(b model.BranchInfo) bool { return b.Name == "agent/topic" && b.Ahead == 1 })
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
	h.act.SetMiddleTab(views.TabChanges)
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
	if got := h.Snapshot().DiscardConfirmPaths; !slices.Equal(got, []string{"large.txt"}) {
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
	h.act.SetCommitSubject(" Review code changes  ")
	if got := h.Snapshot().CommitMessage; got != "Review code changes" {
		t.Fatalf("subject-only commit message = %q", got)
	}
	h.act.SetCommitDescription("  Explain the changes.\n\nInclude context.  ")
	h.act.SetCommitSubject("  ")
	h.act.SetAmend(true)
	h.act.Commit()
	if draft := h.Snapshot(); draft.CommitMessage != "" || draft.BusyMessage != "" || draft.Committing {
		t.Fatalf("blank subject accepted a commit: %+v", draft)
	}
	h.act.SetCommitSubject("Review code changes")
	draft := h.Snapshot()
	const wantMessage = "Review code changes\n\nExplain the changes.\n\nInclude context."
	if draft.CommitMessage != wantMessage {
		t.Fatalf("composed commit message = %q", draft.CommitMessage)
	}
	h.act.Commit()
	committed := h.await(t, "commit", func(vm views.ViewModel) bool {
		return !vm.Committing && vm.DirtyRepos == 0 && vm.CommitMessage == "" && vm.Toast != nil && vm.Toast.Kind == views.ToastSuccess
	})
	if committed.CommitSubject != "" || committed.CommitDescription != "" || committed.Amend ||
		committed.InputEdits.CommitSubject <= draft.InputEdits.CommitSubject || committed.InputEdits.CommitDescription <= draft.InputEdits.CommitDescription {
		t.Fatalf("successful commit did not reset both fields: %+v", committed)
	}
	if got := gitFixture(t, repo, "log", "-1", "--format=%B"); got != wantMessage {
		t.Fatalf("Git commit message = %q", got)
	}
}

func TestV20StageAndUnstageFolder(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "folders")
	for _, dir := range []string{"src/nested", "src-sibling"} {
		if err := os.MkdirAll(filepath.Join(repo, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	tracked, added, sibling := "src/tracked.txt", "src/nested/new.txt", "src-sibling/keep.txt"
	writeFixture(t, repo, tracked, "base\n")
	gitFixture(t, repo, "add", tracked)
	gitFixture(t, repo, "commit", "-m", "Add tracked folder file")
	for _, path := range []string{tracked, added, sibling} {
		writeFixture(t, repo, path, "changed\n")
	}
	h := v6Controller(t, root, repo, 1)
	h.act.SetMiddleTab(views.TabChanges)
	wait := func(step string, staged bool) {
		t.Helper()
		h.await(t, step, func(vm views.ViewModel) bool {
			return vm.BusyMessage == "" && hasFile(vm.Changes, tracked, staged) &&
				hasFile(vm.Changes, added, staged) && hasFile(vm.Changes, sibling, false)
		})
	}
	wait("load folder changes", false)
	h.act.StageFolder("src/")
	wait("stage folder changes", true)
	if got := gitFixture(t, repo, "diff", "--cached", "--name-only"); got != added+"\n"+tracked {
		t.Fatalf("staged files = %q", got)
	}
	h.act.UnstageFolder("src")
	wait("unstage folder changes", false)
	if got := gitFixture(t, repo, "diff", "--cached", "--name-only"); got != "" {
		t.Fatalf("still staged = %q", got)
	}

	writeFixture(t, repo, tracked, "base\n")
	renamed := "src-sibling/renamed.txt"
	gitFixture(t, repo, "mv", tracked, renamed)
	h.act.RefreshSelected()
	h.await(t, "load rename out of folder", func(vm views.ViewModel) bool {
		return slices.ContainsFunc(vm.Changes, func(f model.FileChange) bool {
			return f.Staged && f.Path == renamed && f.OldPath == tracked
		})
	})
	h.act.UnstageFolder("src")
	h.await(t, "unstage rename from source folder", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && hasFile(vm.Changes, tracked, false) && hasFile(vm.Changes, renamed, false)
	})
	if got := gitFixture(t, repo, "diff", "--cached", "--name-only"); got != "" {
		t.Fatalf("rename still staged = %q", got)
	}
}

func TestV20DiscardFolder(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "folders")
	for _, dir := range []string{"src/empty/nested", "src/ignored", "src-sibling"} {
		if err := os.MkdirAll(filepath.Join(repo, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	modified, staged := "src/modified.txt", "src/staged.txt"
	added, besideIgnored := "src/empty/nested/new.txt", "src/ignored/new.txt"
	ignored, sibling := "src/ignored/keep.ignore", "src-sibling/keep.txt"
	writeFixture(t, repo, ".gitignore", "*.ignore\n")
	writeFixture(t, repo, modified, "base\n")
	gitFixture(t, repo, "add", ".gitignore", modified)
	gitFixture(t, repo, "commit", "-m", "Add tracked folder file")
	writeFixture(t, repo, modified, "index\n")
	writeFixture(t, repo, staged, "index\n")
	gitFixture(t, repo, "add", modified, staged)
	for _, path := range []string{modified, added, besideIgnored, ignored, sibling} {
		writeFixture(t, repo, path, "changed\n")
	}
	h := v6Controller(t, root, repo, 1)
	h.act.SetMiddleTab(views.TabChanges)
	h.await(t, "load discard candidates", func(vm views.ViewModel) bool {
		return len(vm.Changes) == 6
	})
	assertConfirmation := func(label string, want ...string) {
		t.Helper()
		vm := h.Snapshot()
		if !slices.Equal(slices.Sorted(slices.Values(vm.DiscardConfirmPaths)), want) || vm.DiscardConfirmLabel != label {
			t.Fatalf("discard confirmation = %q %q, want %q %q", vm.DiscardConfirmLabel, vm.DiscardConfirmPaths, label, want)
		}
	}
	h.act.SetFileFilter("modified")
	h.act.RequestDiscardFolder("")
	assertConfirmation("Local Changes", sibling, added, besideIgnored, modified)
	h.act.CancelDiscard()
	assertConfirmation("")
	h.act.RequestDiscardFolder("src/")
	assertConfirmation("src", added, besideIgnored, modified)
	if got, err := os.ReadFile(filepath.Join(repo, modified)); err != nil || string(got) != "changed\n" {
		t.Fatalf("discard request changed the tracked file: %q, %v", got, err)
	}
	h.act.ConfirmDiscard()
	h.await(t, "discard only the folder's unstaged changes", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && len(vm.Changes) == 3 && hasFile(vm.Changes, sibling, false)
	})
	assertConfirmation("")
	for _, path := range []string{added, besideIgnored, "src/empty"} {
		if _, err := os.Stat(filepath.Join(repo, path)); !os.IsNotExist(err) {
			t.Errorf("discard left %q: %v", path, err)
		}
	}
	for path, want := range map[string]string{modified: "index\n", staged: "index\n", ignored: "changed\n", sibling: "changed\n"} {
		if got, err := os.ReadFile(filepath.Join(repo, path)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v, want %q", path, got, err, want)
		}
	}
}

func TestFolderSelectionAndDiscardFlow(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "folder-select")
	for _, dir := range []string{"src", "docs"} {
		if err := os.MkdirAll(filepath.Join(repo, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(t, repo, "src/app.go", "base\n")
	writeFixture(t, repo, "docs/readme.txt", "base\n")
	gitFixture(t, repo, "add", "src/app.go", "docs/readme.txt")
	gitFixture(t, repo, "commit", "-m", "Add initial files")

	writeFixture(t, repo, "src/staged.go", "staged\n")
	gitFixture(t, repo, "add", "src/staged.go")
	writeFixture(t, repo, "src/app.go", "changed\n")
	writeFixture(t, repo, "docs/readme.txt", "changed\n")

	h := v6Controller(t, root, repo, 1)
	h.act.SetMiddleTab(views.TabChanges)
	h.await(t, "load working tree changes", func(vm views.ViewModel) bool {
		return len(vm.Changes) == 3
	})

	// Select a file first, then switch selection to an unstaged folder.
	h.act.SelectFile("docs/readme.txt", false)
	h.await(t, "load file diff", func(vm views.ViewModel) bool {
		return vm.SelectedFilePath == "docs/readme.txt" && vm.CurrentDiff != nil
	})
	h.act.SelectFolder("src", false)
	vm := h.Snapshot()
	if vm.SelectedFilePath != "" || vm.CurrentDiff != nil || vm.SelectedFolderPath != "src" || vm.SelectedFolderStaged {
		t.Fatalf("after SelectFolder(src, false): file=%q diff=%v folder=%q staged=%t",
			vm.SelectedFilePath, vm.CurrentDiff != nil, vm.SelectedFolderPath, vm.SelectedFolderStaged)
	}

	// Discard the selected folder and ensure stale folder selection clears once emptied.
	h.act.RequestDiscardFolder(vm.SelectedFolderPath)
	vm = h.Snapshot()
	if vm.DiscardConfirmLabel != "src" || !slices.Equal(vm.DiscardConfirmPaths, []string{"src/app.go"}) {
		t.Fatalf("discard confirmation = %q %q, want src [src/app.go]", vm.DiscardConfirmLabel, vm.DiscardConfirmPaths)
	}
	h.act.ConfirmDiscard()
	h.await(t, "discard selected folder changes", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && len(vm.Changes) == 2 && !hasFile(vm.Changes, "src/app.go", false)
	})
	if vm := h.Snapshot(); vm.SelectedFolderPath != "" {
		t.Fatalf("stale SelectedFolderPath = %q after folder emptied", vm.SelectedFolderPath)
	}

	// Selecting staged folder clears when switching to flat mode.
	h.act.SelectFolder("src", true)
	if vm := h.Snapshot(); vm.SelectedFolderPath != "src" || !vm.SelectedFolderStaged {
		t.Fatalf("after SelectFolder(src, true): folder=%q staged=%t", vm.SelectedFolderPath, vm.SelectedFolderStaged)
	}
	h.act.ToggleFileTreeMode()
	if vm := h.Snapshot(); vm.FileTreeMode || vm.SelectedFolderPath != "" {
		t.Fatalf("after switching to flat mode: tree=%t folder=%q", vm.FileTreeMode, vm.SelectedFolderPath)
	}
}

func TestControllerMultiSelectBatchStageUnstageDiscard(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "multi-select")
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		writeFixture(t, repo, name, "base\n")
	}
	gitFixture(t, repo, "add", "a.txt", "b.txt", "c.txt")
	gitFixture(t, repo, "commit", "-m", "Add initial files")
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		writeFixture(t, repo, name, "changed\n")
	}

	h := v6Controller(t, root, repo, 1)
	h.act.SetMiddleTab(views.TabChanges)
	h.await(t, "load 3 unstaged files", func(vm views.ViewModel) bool {
		return len(vm.Changes) == 3
	})

	h.act.SetChangeSelection([]string{"a.txt", "b.txt"}, nil, false, "a.txt")
	h.await(t, "load lead file diff for multi-selection", func(vm views.ViewModel) bool {
		return slices.Equal(vm.SelectedChangeFiles, []string{"a.txt", "b.txt"}) && vm.SelectedFilePath == "a.txt" && vm.CurrentDiff != nil
	})

	// Batch stage selected files.
	h.act.StageFiles([]string{"a.txt", "b.txt"})
	h.await(t, "batch stage a.txt and b.txt", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && hasFile(vm.Changes, "a.txt", true) && hasFile(vm.Changes, "b.txt", true) && hasFile(vm.Changes, "c.txt", false)
	})
	if vm := h.Snapshot(); vm.HasMultiChangeSelection() {
		t.Fatalf("stale multi-selection after staging: %v", vm.SelectedChangeFiles)
	}

	// Batch unstage selected files.
	h.act.SetChangeSelection([]string{"a.txt", "b.txt"}, nil, true, "a.txt")
	h.act.UnstageFiles([]string{"a.txt", "b.txt"})
	h.await(t, "batch unstage a.txt and b.txt", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && hasFile(vm.Changes, "a.txt", false) && hasFile(vm.Changes, "b.txt", false)
	})

	// Batch discard selected files while leaving c.txt intact.
	h.act.RequestDiscardFiles([]string{"a.txt", "b.txt"}, "Selected Files")
	vm := h.Snapshot()
	if vm.DiscardConfirmLabel != "Selected Files" || !slices.Equal(vm.DiscardConfirmPaths, []string{"a.txt", "b.txt"}) {
		t.Fatalf("batch discard modal = %q %v", vm.DiscardConfirmLabel, vm.DiscardConfirmPaths)
	}
	h.act.ConfirmDiscard()
	h.await(t, "batch discard a.txt and b.txt", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && len(vm.Changes) == 1 && hasFile(vm.Changes, "c.txt", false)
	})
	if got, err := os.ReadFile(filepath.Join(repo, "c.txt")); err != nil || string(got) != "changed\n" {
		t.Fatalf("c.txt was unexpectedly modified: %q, %v", got, err)
	}
}

func TestCommitDraftResetsOnTargetSwitch(t *testing.T) {
	root := testRoot(t)
	first, second := initRepo(t, root, "first"), initRepo(t, root, "second")
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 2)
	h.act.SelectRepo(first)
	h.act.SetCommitMessage("Subject\n\nBody")
	h.act.SetAmend(true)
	draft := h.Snapshot()
	if draft.CommitSubject != "Subject" || draft.CommitDescription != "Body" || draft.CommitMessage != "Subject\n\nBody" {
		t.Fatalf("legacy action did not populate the composer: %+v", draft)
	}
	h.act.SelectRepo(second)
	vm := h.Snapshot()
	if vm.SelectedWorktreePath != second || vm.CommitSubject != "" || vm.CommitDescription != "" || vm.CommitMessage != "" || vm.Amend ||
		vm.InputEdits.CommitSubject <= draft.InputEdits.CommitSubject || vm.InputEdits.CommitDescription <= draft.InputEdits.CommitDescription {
		t.Fatalf("target switch did not reset the composer: %+v", vm)
	}
}

func TestRepositoryAndWorktreeHistoryLanding(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "app")
	base := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "switch", "-c", "active")
	commitFile := func(path, file, contents string) string {
		t.Helper()
		writeFixture(t, path, file, contents+"\n")
		gitFixture(t, path, "add", file)
		gitFixture(t, path, "commit", "-m", file, "-m", contents)
		return gitFixture(t, path, "rev-parse", "HEAD")
	}
	active := commitFile(repo, "active.txt", "active branch")
	linked := filepath.Join(root, "linked")
	gitFixture(t, repo, "worktree", "add", "-b", "review", linked)
	review := commitFile(linked, "review.txt", "review branch")
	second := initRepo(t, root, "second")
	gitFixture(t, second, "switch", "-c", "release")
	release := commitFile(second, "release.txt", "release branch")
	writeFixture(t, second, "local.txt", "uncommitted change\n")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	if got := h.Snapshot().MiddleTab; got != views.TabHistory {
		t.Fatalf("initial tab = %v, want All Commits", got)
	}
	h.scan(t, 2)
	awaitHead := func(path, ref, head, file, contents string) views.ViewModel {
		t.Helper()
		return h.await(t, "history landing for "+path, func(vm views.ViewModel) bool {
			return vm.MiddleTab == views.TabHistory && vm.SelectedWorktreePath == path && !vm.BranchesLoading &&
				vm.HighlightedRef == ref && vm.SelectedCommitHash == head && vm.ScrollToCommitHash == head &&
				vm.ScrollToCommitSeq > 0 && vm.SelectedCommitDetail != nil && vm.SelectedCommitDetail.Hash == head &&
				strings.TrimSpace(vm.SelectedCommitDetail.Body) == contents && !vm.CommitFilesLoading &&
				len(vm.CommitFiles) == 1 && vm.CommitFiles[0].Path == file && vm.SelectedFilePath == file &&
				!vm.DiffLoading && vm.CurrentDiff != nil && vm.CurrentDiff.Path == file && strings.Contains(vm.CurrentDiff.Raw, "+"+contents)
		})
	}
	h.act.SelectRepo(repo)
	vm := awaitHead(repo, "refs/heads/active", active, "active.txt", "active branch")
	if vm.Commits[0].Hash != review {
		t.Fatal("fixture must put another branch's commit before the active HEAD")
	}
	scroll := vm.ScrollToCommitSeq
	h.act.JumpToRef("refs/heads/main", base)
	h.await(t, "select a different branch", func(vm views.ViewModel) bool {
		return vm.HighlightedRef == "refs/heads/main" && vm.SelectedCommitHash == base && vm.ScrollToCommitSeq > scroll
	})
	newReview := commitFile(linked, "new-review.txt", "updated review branch")
	h.act.RefreshSelected()
	h.await(t, "history refresh preserves explicit branch selection", func(vm views.ViewModel) bool {
		return !vm.Scanning && !vm.BranchesLoading && commitIndex(vm.Commits, newReview) >= 0 &&
			vm.HighlightedRef == "refs/heads/main" && vm.SelectedCommitHash == base
	})
	h.act.SelectCommit(review)
	beforeRefresh := h.Snapshot()
	h.act.RefreshSelected()
	vm = h.await(t, "refresh after clicking a commit", func(vm views.ViewModel) bool {
		return !vm.Scanning && !vm.BranchesLoading && vm.LastScanAt.After(beforeRefresh.LastScanAt)
	})
	if vm.HighlightedRef != "" || vm.SelectedCommitHash != review {
		t.Fatalf("refresh changed the plain commit selection: highlighted ref %q, commit %q, want commit %q", vm.HighlightedRef, vm.SelectedCommitHash, review)
	}
	h.act.SelectWorktree(repo, linked)
	awaitHead(linked, "refs/heads/review", newReview, "new-review.txt", "updated review branch")
	h.act.SelectRepo(second)
	awaitHead(second, "refs/heads/release", release, "release.txt", "release branch")

	h.act.SetMiddleTab(views.TabChanges)
	h.await(t, "local changes after leaving history", func(vm views.ViewModel) bool {
		return vm.MiddleTab == views.TabChanges && hasFile(vm.Changes, "local.txt", false)
	})
	h.act.SelectFile("local.txt", false)
	h.await(t, "working tree diff", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && vm.CurrentDiff.Path == "local.txt" && strings.Contains(vm.CurrentDiff.Raw, "+uncommitted change")
	})
	h.act.SetMiddleTab(views.TabHistory)
	awaitHead(second, "refs/heads/release", release, "release.txt", "release branch")
}

func TestUnbornRepositoryHistoryLanding(t *testing.T) {
	root := testRoot(t)
	empty := filepath.Join(root, "empty")
	gitFixture(t, root, "init", "-b", "main", empty)
	orphan := initRepo(t, root, "orphan")
	tip := gitFixture(t, orphan, "rev-parse", "HEAD")
	gitFixture(t, orphan, "symbolic-ref", "HEAD", "refs/heads/unborn")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 2)
	h.act.SelectRepo(empty)
	h.await(t, "empty history finished loading", func(vm views.ViewModel) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return !vm.BranchesLoading && h.historyRequest.cancel == nil
	})
	if vm := h.Snapshot(); vm.MiddleTab != views.TabHistory || len(vm.Commits) != 0 || vm.SelectedCommitHash != "" ||
		vm.SelectedCommitDetail != nil || vm.CurrentDiff != nil || vm.Toast != nil {
		t.Fatalf("unexpected empty history: commits=%d selected=%q toast=%+v", len(vm.Commits), vm.SelectedCommitHash, vm.Toast)
	}
	h.act.SelectRepo(orphan)
	h.await(t, "unborn HEAD falls back to the first visible commit", func(vm views.ViewModel) bool {
		return vm.SelectedCommitHash == tip && vm.ScrollToCommitHash == tip &&
			vm.CurrentDiff != nil && vm.CurrentDiff.Path == "code.go" && vm.Toast == nil
	})
}

func TestHistoryPagesSearchAndCommitDiff(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "history")
	var old string
	for i := 1; i <= commitPageSize; i++ {
		gitFixture(t, repo, "commit", "--allow-empty", "-m", fmt.Sprintf("Page commit %03d", i))
		if i == 1 {
			old = gitFixture(t, repo, "rev-parse", "HEAD")
			gitFixture(t, repo, "branch", "old-tip", old)
		}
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
	if commitIndex(vm.Commits, old) >= 0 {
		t.Fatalf("SHA fixture %s was already on the first page", old)
	}
	for n := 1; n <= len(old); n++ {
		query := old[:n]
		h.act.SetCommitSearch(query)
		if n >= 4 {
			h.await(t, "SHA prefix "+query, func(vm views.ViewModel) bool {
				return vm.CommitSearch == query && commitIndex(vm.Commits, old) >= 0
			})
		}
	}
	h.act.SetCommitSearch(strings.ToUpper(old[:7]))
	h.await(t, "SHA searches past the first page", func(vm views.ViewModel) bool {
		return len(vm.Commits) == 1 && vm.Commits[0].Hash == old && vm.Commits[0].Graph != nil && !vm.HasMoreCommits
	})
	h.act.SetCommitSearch("")
	h.await(t, "reset SHA search", func(vm views.ViewModel) bool {
		return len(vm.Commits) == commitPageSize && vm.HasMoreCommits
	})
	h.act.LoadMoreCommits()
	vm = h.await(t, "second page", func(vm views.ViewModel) bool {
		return len(vm.Commits) == commitPageSize+2 && !vm.HasMoreCommits
	})
	if vm.Commits[len(vm.Commits)-1].Subject != "Initial commit" {
		t.Fatal("pagination missed the first commit")
	}
	h.act.SetMiddleTab(views.TabChanges)
	h.act.JumpToRef("refs/heads/old-tip", "")
	h.await(t, "ref jump extends the initial page", func(vm views.ViewModel) bool {
		return vm.SelectedCommitHash == old && vm.ScrollToCommitHash == old && len(vm.Commits) == commitPageSize+2
	})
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

func TestWorktreePushAndLocalBatch(t *testing.T) {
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
	if vm.TotalRepos != 1 || vm.DirtyRepos != 0 || !tester.HasExactText("app") {
		t.Fatal("root did not render live repository status")
	}
	if err := tester.Click("app"); err != nil || h.Snapshot().SelectedRepoPath != repo {
		t.Fatalf("root failed to select repository: %v", err)
	}
	h.act.SelectWorktree(repo, linked)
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

func TestFormatGitError(t *testing.T) {
	stderr := "\nhint: Check the remote configuration.\nfatal: Could not read from remote repository.\n\nPlease make sure you have the correct access rights.\n"
	err := fmt.Errorf("push failed: %w", &gitexec.GitError{
		Cmd: []string{"git", "push", "origin", "main"}, Dir: "/work/repo", ExitCode: 128, Stderr: stderr,
	})
	summary, detail := formatGitError(err)
	if summary != "Could not read from remote repository." || !strings.HasPrefix(detail, "git push origin main\n") || !strings.Contains(detail, stderr) {
		t.Fatalf("Git error summary = %q, detail = %q", summary, detail)
	}
	message := "git pull --ff-only failed: error: Branches diverged.\nTo continue, merge or rebase."
	if summary, detail := formatGitError(errors.New(message)); summary != "Branches diverged." || detail != message {
		t.Fatalf("multiline error summary = %q, detail = %q", summary, detail)
	}
}

func TestToastDismissal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		c := &Controller{ctx: ctx, cancel: cancel}
		defer c.Close()
		show := func(kind views.ToastKind, message string) *views.ToastMessage {
			t.Helper()
			c.change(func() { c.toastLocked(kind, message) })
			toast := c.Snapshot().Toast
			if toast == nil || toast.Text != message || toast.Kind != kind {
				t.Fatalf("toast = %+v, want %s", toast, message)
			}
			return toast
		}
		first := show(views.ToastSuccess, "Fetched remotes.")
		time.Sleep(toastDuration - time.Millisecond)
		if got := c.Snapshot().Toast; got == nil || got.ID != first.ID {
			t.Fatalf("success toast dismissed early: %+v", got)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if got := c.Snapshot().Toast; got != nil {
			t.Fatalf("success toast did not expire: %+v", got)
		}
		previous := show(views.ToastInfo, "Refreshing…")
		failure := show(views.ToastError, "Push failed.")
		time.Sleep(toastCardDuration - time.Millisecond)
		if got := c.Snapshot().Toast; got == nil || got.ID != failure.ID || failure.ID <= previous.ID {
			t.Fatalf("error toast expired early or reused an ID: %+v", got)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if got := c.Snapshot().Toast; got != nil {
			t.Fatalf("error toast did not auto-dismiss: %+v", got)
		}
		failure = show(views.ToastError, "Push failed again.")
		c.Actions().DismissToast()
		if c.Snapshot().Toast != nil {
			t.Fatal("dismiss did not remove the error toast")
		}
		c.change(func() {
			c.setToastLocked(views.ToastMessage{Kind: views.ToastWarn, Text: "Batch finished.", BatchReport: true})
		})
		time.Sleep(toastDuration)
		if got := c.Snapshot().Toast; got == nil || !got.BatchReport {
			t.Fatalf("batch report toast expired too early: %+v", got)
		}
		time.Sleep(toastCardDuration - toastDuration)
		synctest.Wait()
		if got := c.Snapshot().Toast; got != nil {
			t.Fatalf("batch report toast did not auto-dismiss: %+v", got)
		}
	})
}

func TestCancelOperation(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "cancel")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	t.Setenv("GROVE_TEST_GIT", git)
	t.Setenv("GROVE_TEST_WAIT_DIR", shim)
	script := `#!/bin/sh
if [ "$1" = fetch ] && [ ! -e "$GROVE_TEST_WAIT_DIR/release" ]; then
  : > "$GROVE_TEST_WAIT_DIR/fetch.started"
  exec sleep 30
fi
exec "$GROVE_TEST_GIT" "$@"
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
	for _, mode := range []struct {
		name  string
		start func()
		batch bool
	}{
		{"selected fetch", h.act.FetchSelected, false},
		{"batch fetch", func() { h.act.BatchFetch("") }, true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			mode.start()
			waitForMarker(t, shim, "fetch.started")
			if vm := h.Snapshot(); vm.BusyMessage == "" || vm.BatchRunning != mode.batch || vm.SyncRunning == mode.batch {
				t.Fatalf("expected active operation: busy=%q batch=%t sync=%t", vm.BusyMessage, vm.BatchRunning, vm.SyncRunning)
			}
			previous := h.Snapshot().Toast
			h.act.CancelOperation()
			h.await(t, "operation cancelled", func(vm views.ViewModel) bool {
				return vm.BusyMessage == "" && !vm.SyncRunning && !vm.BatchRunning && vm.Toast != nil &&
					(previous == nil || vm.Toast.ID > previous.ID) && vm.Toast.Kind == views.ToastInfo && vm.Toast.Text == "Operation cancelled."
			})
			if err := os.Remove(filepath.Join(shim, "fetch.started")); err != nil {
				t.Fatal(err)
			}
		})
	}
	writeFixture(t, shim, "release", "")
	h.act.FetchSelected()
	h.await(t, "fetch after cancellation", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && vm.Toast != nil && vm.Toast.Kind == views.ToastSuccess && vm.Toast.Text == "Fetched remotes."
	})
}

func TestStaleReadsAreCanceled(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "requests")
	writeFixture(t, repo, "older.go", "package older\n")
	gitFixture(t, repo, "add", "older.go")
	gitFixture(t, repo, "commit", "-m", "Add older")
	writeFixture(t, repo, "older.go", "package older\n// changed\n")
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
  *" diff "*" -- older.go "*|*" status "*" -- older.go "*) read_kind=diff ;;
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
	h.act.SetMiddleTab(views.TabChanges)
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

func TestAllBranchHistoryJumpAndCommitDetail(t *testing.T) {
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
		return len(vm.Commits) == 3 && !vm.BranchesLoading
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
	before := vm.ScrollToCommitSeq
	h.act.JumpToRef("refs/heads/topic", "")
	h.await(t, "topic tip centered in all-branch history", func(vm views.ViewModel) bool {
		return vm.HighlightedRef == "refs/heads/topic" && vm.SelectedCommitHash == topic && len(vm.Commits) == 3 &&
			vm.ScrollToCommitSeq > before && vm.ScrollToCommitHash == topic &&
			slices.ContainsFunc(vm.Commits, func(c model.CommitItem) bool { return c.Subject == "Main change" && c.Graph.IsHead })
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
	h.act.SetMiddleTab(views.TabHistory)
	vm := h.await(t, "initial history and refs", func(vm views.ViewModel) bool {
		return len(vm.Commits) == 6 && !vm.BranchesLoading && !vm.TagsLoading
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
		return vm.HistorySortOrder == model.SortByTopo && len(vm.Commits) == 6 && vm.Commits[2].Subject == "side one"
	})
	if vm.Commits[2].Subject != "side one" || vm.Commits[2].Graph == nil || vm.CommitMaxLanes < 2 {
		t.Fatalf("topological commit and graph: %+v", vm.Commits[2])
	}
	defer func() {
		h.Close()
		persisted, err := config.Load(h.cfgPath)
		if err != nil || persisted.UI.HistorySort != "topo" {
			t.Fatalf("persisted sort = %+v, err = %v", persisted, err)
		}
		reopened := testController(t, persisted)
		if reopened.Snapshot().HistorySortOrder != model.SortByTopo {
			t.Error("new controller lost the saved topological sort")
		}
	}()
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
	h.act.JumpToRef("refs/tags/v2", vm.Tags[0].HeadSHA)
	h.await(t, "annotated tag resolves to its commit", func(vm views.ViewModel) bool {
		return vm.HighlightedRef == "refs/tags/v2" && vm.SelectedCommitHash == sideTip && len(vm.Commits) == 6
	})
}

func TestSideBySideDefault(t *testing.T) {
	h := testController(t, config.Default())
	if !h.Snapshot().SideBySide {
		t.Fatal("new controller should start in Side-by-Side")
	}
	h.act.ToggleSideBySide()
	if h.Snapshot().SideBySide {
		t.Fatal("toggle should switch to Unified")
	}
}

func TestWorktreeSwitchHydratesCacheAndRefreshes(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "app")
	linked := filepath.Join(root, "review")
	gitFixture(t, repo, "worktree", "add", "-b", "review", linked)
	linked, err := filepath.EvalSymlinks(linked)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, linked, "cached.txt", "cached worktree change\n")
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectWorktree(repo, linked)
	h.await(t, "cache linked worktree", func(vm views.ViewModel) bool {
		return !vm.BranchesLoading && len(vm.Branches) != 0 && len(vm.Commits) == 1 && hasFile(vm.Changes, "cached.txt", false)
	})
	h.act.SelectRepo(repo)
	gitFixture(t, linked, "add", "cached.txt")
	gitFixture(t, linked, "commit", "-m", "External commit")
	writeFixture(t, linked, "fresh.txt", "new worktree change\n")

	h.change(func() {
		h.setTargetLocked(h.repoLocked(repo), linked)
		vm := &h.vm
		if len(vm.Commits) != 1 || !hasFile(vm.Changes, "cached.txt", false) || len(vm.Branches) == 0 ||
			h.historyRequest.cancel == nil || h.changesRequest.cancel == nil {
			t.Error("warm selection did not expose cached data while starting background reads")
		}
	})
	h.await(t, "refresh cached linked worktree", func(vm views.ViewModel) bool {
		return len(vm.Commits) == 2 && vm.Commits[0].Subject == "External commit" &&
			hasFile(vm.Changes, "fresh.txt", false) && !hasFile(vm.Changes, "cached.txt", false)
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

func TestFastForwardNonCurrentBranchToUpstream(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "repo")
	base := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "branch", "topic")
	gitFixture(t, repo, "switch", "-c", "support/main")
	gitFixture(t, repo, "commit", "--allow-empty", "-m", "Advance upstream")
	want := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "branch", "--set-upstream-to=support/main", "topic")
	gitFixture(t, repo, "switch", "main")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	vm := h.await(t, "local upstream ready", func(vm views.ViewModel) bool { return !vm.BranchesLoading && len(vm.Branches) == 3 })
	i := slices.IndexFunc(vm.Branches, func(b model.BranchInfo) bool { return b.Name == "topic" })
	if i < 0 || vm.Branches[i].Upstream != "support/main" || vm.Branches[i].UpstreamRef != "refs/heads/support/main" || vm.Branches[i].Behind != 1 {
		t.Fatalf("unexpected tracking state: %+v", vm.Branches)
	}
	h.act.FastForwardBranchTo("topic", vm.Branches[i].UpstreamRef)
	h.await(t, "non-current branch fast-forward", func(vm views.ViewModel) bool {
		return !vm.SyncRunning && !vm.BranchesLoading && vm.Toast != nil && vm.Toast.Text == "Fast-forward complete." &&
			slices.ContainsFunc(vm.Branches, func(b model.BranchInfo) bool { return b.Name == "topic" && !b.IsCurrent && b.Behind == 0 })
	})
	if got := gitFixture(t, repo, "rev-parse", "refs/heads/topic"); got != want {
		t.Errorf("topic = %q, want %q", got, want)
	}
	if got := gitFixture(t, repo, "symbolic-ref", "HEAD"); got != "refs/heads/main" || gitFixture(t, repo, "rev-parse", "HEAD") != base {
		t.Fatalf("fast-forward changed active checkout: %q", got)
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

	h.act.SwitchBranch("refs/heads/side")
	h.await(t, "switched to side", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.SelectedRepo.Branch == "side"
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

	h.act.FastForwardBranch("refs/heads/conflict")
	h.await(t, "fast-forward divergence", func(vm views.ViewModel) bool {
		return settled(vm) && vm.Toast != nil && vm.Toast.Kind == views.ToastError &&
			strings.Contains(vm.Toast.Text, "Not possible to fast-forward") && strings.Contains(vm.Toast.Detail, "use Merge or Rebase")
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
			tc.run()
			h.await(t, "reported "+tc.action+" conflict", func(vm views.ViewModel) bool {
				return settled(vm) && vm.OperationState.InProgress && vm.OperationState.HasConflicts &&
					vm.OperationState.Kind == tc.kind && slices.Equal(vm.OperationState.ConflictFiles, []string{"code.go"}) &&
					vm.Toast != nil && vm.Toast.Kind == views.ToastWarn && strings.Contains(vm.Toast.Detail, "unresolved conflicts") &&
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
	want := config.Default().UI
	want.MonoFontSize = 15
	want.FileTreeMode, want.ShowWorkspaceTree, want.ShowRepoNav = false, false, false
	want.StashSwitchReapply, want.NewBranchCheckout, want.CreateWorktreeNewBranch = false, false, false
	want.GitFlowFinishDeleteBranch, want.GitFlowFinishCreateTag = false, false
	if err != nil || got.UI != want {
		t.Fatalf("saved fonts = %+v, %v", got, err)
	}
	if cfg.UI != (config.UIConfig{FontSize: 15, MonoFontSize: 18}) {
		t.Fatal("controller mutated the config shared with services")
	}
}

func TestViewPreferencesPersistAndRestore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := config.Default()
		h := testController(t, cfg)
		tools := h.Snapshot().Config.Clone()
		tools.Diff.MaxFileLines = 42
		savedConfig := func() *config.Config {
			t.Helper()
			time.Sleep(layoutSaveDelay)
			synctest.Wait()
			saved, err := config.Load(h.cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			return saved
		}
		h.act.ToggleSideBySide()
		if vm := h.Snapshot(); vm.SideBySide || savedConfig().UI.DiffMode != config.DiffUnified {
			t.Fatal("diff toggle did not set and save unified mode")
		}
		h.act.SetDiffMode(true)
		if vm := h.Snapshot(); !vm.SideBySide || savedConfig().UI.DiffMode != config.DiffSideBySide {
			t.Fatal("explicit diff selection did not set and save side-by-side mode")
		}
		h.act.SetDiffMode(false)
		h.act.ToggleFileTreeMode()
		if vm := h.Snapshot(); vm.FileTreeMode || savedConfig().UI.FileTreeMode {
			t.Fatal("file tree toggle did not set and save flat mode")
		}
		if got := h.Snapshot().PullStrategy; got != model.PullRebase {
			t.Fatalf("initial pull strategy = %q", got)
		}
		for _, tc := range []struct {
			strategy model.PullStrategy
			mode     string
		}{{model.PullMerge, "merge"}, {model.PullRebase, "rebase"}, {model.PullFFOnly, "ff_only"}} {
			h.act.SetPullStrategy(tc.strategy)
			if vm := h.Snapshot(); vm.PullStrategy != tc.strategy || savedConfig().UI.PullStrategy != tc.mode {
				t.Fatalf("pull strategy %q did not apply and save as %q", tc.strategy, tc.mode)
			}
		}

		vm := h.Snapshot()
		splits := views.NewSplitStateFor(vm.Config.UI)
		tester := ui.NewTester(func() {
			views.WorkspaceShortcuts(splits, func() *views.ViewModel { return &vm }, h.act)
			views.LiveRoot(ui.NewSignal(&vm), h.act, splits)
		}, 1440, 840)
		splits.WorkspaceWidth.Set(321)
		splits.RepoNavWidth.Set(275)
		splits.ChangesWidth.Set(280)
		splits.ChangesUnstagedPct.Set(60)
		splits.CommitFilesWidth.Set(345)
		splits.HistoryTopPct.Set(65)
		tester.Frame()
		if err := tester.Click("Toggle Workspace Tree"); err != nil {
			t.Fatal(err)
		}
		if err := tester.Click("Toggle Repo Navigator"); err != nil {
			t.Fatal(err)
		}
		want := cfg.UI
		want.DiffMode, want.FileTreeMode = config.DiffUnified, false
		want.PullStrategy = "ff_only"
		want.ShowWorkspaceTree, want.ShowRepoNav = false, false
		want.WorkspaceWidth, want.RepoNavWidth = 321, 275
		want.ChangesWidth, want.CommitFilesWidth, want.HistoryTopPct = 280, 345, 65
		want.ChangesUnstagedPct = 60
		if saved := savedConfig(); saved.UI != want {
			t.Fatalf("layout after column shortcuts = %+v; want %+v", saved.UI, want)
		}

		// The Tools & Diff draft predates every live preference change.
		if err := h.act.SaveConfig(tools, views.SettingsToolsDiff, false); err != nil {
			t.Fatal(err)
		}
		saved := savedConfig()
		if saved.UI != want || saved.Diff.MaxFileLines != 42 {
			t.Fatalf("Tools & Diff saved %+v; want layout %+v and line limit 42", saved, want)
		}
		h.Close()
		restored := testController(t, saved).Snapshot()
		if restored.SideBySide || restored.FileTreeMode || restored.PullStrategy != model.PullFFOnly || restored.Config.UI != want {
			t.Fatalf("restored controller preferences = %+v", restored.Config.UI)
		}
		layout := views.NewSplitStateFor(restored.Config.UI)
		if layout.Col1Visible.Peek() || layout.Col2Visible.Peek() ||
			layout.WorkspaceWidth.Peek() != want.WorkspaceWidth || layout.RepoNavWidth.Peek() != want.RepoNavWidth ||
			layout.ChangesWidth.Peek() != want.ChangesWidth || layout.CommitFilesWidth.Peek() != want.CommitFilesWidth ||
			layout.HistoryTopPct.Peek() != want.HistoryTopPct || layout.ChangesUnstagedPct.Peek() != want.ChangesUnstagedPct {
			t.Fatal("restarted split state did not restore all layout preferences")
		}
	})
}

func TestLayoutDebounceAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := config.Default()
		h := testController(t, cfg)
		synctest.Wait()
		select {
		case <-h.changed:
		default:
		}
		vm := h.Snapshot()
		splits := views.NewSplitStateFor(cfg.UI)
		tester := ui.NewTester(func() { views.LiveRoot(ui.NewSignal(&vm), h.act, splits) }, 1440, 840)
		divider := func() ui.Point {
			t.Helper()
			d, ok := tester.AccessByRole(ui.RoleSplitter, "Divider")
			if !ok {
				t.Fatal("workspace divider is missing")
			}
			return d.Bounds.Center()
		}
		drag := func() {
			p := divider()
			tester.Drag(p, ui.Point{X: p.X + 40, Y: p.Y})
		}
		assertNoSave := func() {
			t.Helper()
			synctest.Wait()
			if _, err := os.Stat(h.cfgPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("saved during a drag: %v", err)
			}
		}
		drag()
		time.Sleep(layoutSaveDelay / 2)
		drag()
		time.Sleep(layoutSaveDelay / 2)
		assertNoSave()
		time.Sleep(layoutSaveDelay / 2)
		synctest.Wait()
		saved, err := config.Load(h.cfgPath)
		if err != nil || saved.UI.WorkspaceWidth != theme.WorkspaceWidth+80 {
			t.Fatalf("debounced save = %+v, %v", saved, err)
		}
		select {
		case <-h.changed:
			t.Fatal("saving the layout requested a snapshot redraw")
		default:
		}

		p := divider()
		tester.ClickAt(p)
		tester.ClickCount(p, 2)
		if splits.WorkspaceWidth.Peek() != theme.WorkspaceWidth {
			t.Fatal("double-click did not reset workspace width")
		}
		splits.ChangesUnstagedPct.Set(71)
		tester.Frame()
		h.Close()
		saved, err = config.Load(h.cfgPath)
		if err != nil || saved.UI.WorkspaceWidth != theme.WorkspaceWidth || saved.UI.ChangesUnstagedPct != 71 {
			t.Fatalf("close did not flush the reset: %+v, %v", saved, err)
		}
	})
}

func TestSettingsAppearanceFollowsSystemAndPersists(t *testing.T) {
	for _, mode := range []string{"system", "light", "dark"} {
		t.Run(mode, func(t *testing.T) {
			cfg := config.Default()
			cfg.UI.Appearance = "dark"
			h := testController(t, cfg)
			if !h.Snapshot().DarkMode {
				t.Fatal("initial dark override was ignored")
			}
			// Exercise rapid writes alongside typography changes.
			h.act.SetAppearance("light")
			h.act.SetAppearance("dark")
			h.act.AdjustUIFontSize(2)
			h.act.SetAppearance(mode)
			for _, systemDark := range []bool{true, false} {
				h.setSystemAppearance(systemDark)
				vm := h.Snapshot()
				wantDark := mode == "dark" || mode == "system" && systemDark
				if vm.AppearanceMode != mode || vm.Config.UI.Appearance != mode || vm.DarkMode != wantDark {
					t.Fatalf("%s with system dark=%v: effective dark=%v, mode=%q", mode, systemDark, vm.DarkMode, vm.AppearanceMode)
				}
			}
			h.act.SetAppearance("invalid")
			h.Close()
			saved, err := config.Load(h.cfgPath)
			if err != nil || saved.UI.Appearance != mode || saved.UI.FontSize != 14 {
				t.Fatalf("persisted %s: %+v, %v", mode, saved, err)
			}
			if cfg.UI.Appearance != "dark" || cfg.UI.FontSize != 12 {
				t.Fatal("the original configuration changed")
			}
		})
	}
}

func TestSettingsControllerOpensSwitchesAndCloses(t *testing.T) {
	h := testController(t, config.Default())
	if vm := h.Snapshot(); vm.SettingsOpen || vm.ConfigPath != h.cfgPath || vm.Config == nil {
		t.Fatalf("initial settings: open=%v, path=%q, config=%v", vm.SettingsOpen, vm.ConfigPath, vm.Config != nil)
	}
	h.act.OpenSettings(views.SettingsAppearance)
	if vm := h.Snapshot(); !vm.SettingsOpen || vm.SettingsTab != views.SettingsAppearance {
		t.Fatal("direct open did not select Appearance")
	}
	h.act.SetSettingsTab(views.SettingsWorkspace)
	if vm := h.Snapshot(); !vm.SettingsOpen || vm.SettingsTab != views.SettingsWorkspace {
		t.Fatal("navigation did not select Workspace")
	}
	h.act.OpenSettings(views.SettingsShortcuts)
	h.act.CloseSettings()
	if vm := h.Snapshot(); vm.SettingsOpen || vm.SettingsTab != views.SettingsShortcuts {
		t.Fatal("close did not preserve the selected tab")
	}
}

func TestSaveConfigReconfiguresServicesAndRescans(t *testing.T) {
	root, nextRoot := testRoot(t), testRoot(t)
	repo := initRepo(t, root, "first")
	nextRepo := initRepo(t, nextRoot, "second")
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.act.SetMiddleTab(views.TabChanges)
	invalid := h.Snapshot().Config.Clone()
	invalid.FetchConcurrency = 0
	if err := h.act.SaveConfig(invalid, views.SettingsWorkspace, true); err == nil {
		t.Fatal("invalid config accepted")
	}
	if _, err := os.Stat(h.cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid config touched the disk: %v", err)
	}

	tools := h.Snapshot().Config.Clone()
	tools.External.Editor = ""
	tools.Diff.MaxFileBytes = 1
	if err := h.act.SaveConfig(tools, views.SettingsToolsDiff, false); err != nil {
		t.Fatal(err)
	}
	toolsSaved := h.await(t, "tools saved without rescan", func(vm views.ViewModel) bool { return vm.SettingsSaved == 1 })
	if toolsSaved.Scanning || toolsSaved.SelectedRepoPath != repo || toolsSaved.Config.Diff.MaxFileBytes != 1 {
		t.Fatalf("save-only altered selection or missed diff limits: %+v", toolsSaved.Config)
	}
	h.act.OpenExternal(workspace.ToolEditor)
	h.await(t, "new external editor reaches the launcher", func(vm views.ViewModel) bool {
		return vm.Toast != nil && strings.Contains(vm.Toast.Text, "no application configured")
	})
	writeFixture(t, repo, "code.go", "package updated\n")
	h.act.RefreshSelected()
	h.await(t, "refresh loads changed file", func(vm views.ViewModel) bool {
		return !vm.Scanning && slices.ContainsFunc(vm.Changes, func(f model.FileChange) bool { return f.Path == "code.go" })
	})
	h.act.SelectFile("code.go", false)
	h.await(t, "new diff limit reaches the diff service", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && vm.CurrentDiff.TooLarge
	})

	next := h.Snapshot().Config.Clone()
	next.Roots = []string{nextRoot}
	if err := h.act.SaveConfig(next, views.SettingsWorkspace, true); err != nil {
		t.Fatal(err)
	}
	h.act.SetAppearance("dark")
	h.await(t, "rescan applied new roots and removed the old selection", func(vm views.ViewModel) bool {
		return vm.SettingsSaved == 2 && !vm.Scanning && vm.SelectedRepo == nil &&
			slices.Equal(visiblePaths(vm), []string{nextRepo})
	})
	h.Close()
	saved, err := config.Load(h.cfgPath)
	if err != nil || !slices.Equal(saved.Roots, []string{nextRoot}) || saved.External.Editor != "" || saved.UI.Appearance != "dark" {
		t.Fatalf("config after rescan and theme change = %+v, %v", saved, err)
	}
}

func TestSaveConfigDiskErrorKeepsLiveSettings(t *testing.T) {
	h := testController(t, config.Default())
	if err := os.Mkdir(h.cfgPath, 0o700); err != nil {
		t.Fatal(err)
	}
	draft := h.Snapshot().Config.Clone()
	draft.External.Editor = "Other"
	if err := h.act.SaveConfig(draft, views.SettingsToolsDiff, true); err != nil {
		t.Fatal(err)
	}
	vm := h.await(t, "save error", func(vm views.ViewModel) bool { return vm.SettingsError != "" })
	if vm.SettingsSaving || vm.SettingsSaved != 0 || vm.Scanning || vm.Config.External.Editor != "Cursor" {
		t.Fatalf("failed save altered live settings: %+v", vm.Config)
	}
}

func TestReorderGroupUsesCachedReposAndPersists(t *testing.T) {
	root := testRoot(t)
	alpha := initRepo(t, root, "alpha/project")
	beta := initRepo(t, root, "beta/project")
	other := initRepo(t, root, "standalone")
	cfg := config.Default()
	cfg.Roots = []string{root}
	cfg.Groups.Order = []string{"alpha", "other", "missing-z", "missing-a"}
	h := testController(t, cfg)
	initial := h.scan(t, 3)
	ws := h.services.Load().Workspace
	events, unsubscribe := h.bus.Subscribe(32)
	defer unsubscribe()
	assertOrder := func(want []string) {
		t.Helper()
		vm := h.Snapshot()
		if got := visiblePaths(vm); !slices.Equal(got, want) {
			t.Fatalf("reordered paths = %v, want %v", got, want)
		}
		if vm.Scanning || vm.LastScanAt != initial.LastScanAt || ws != h.services.Load().Workspace {
			t.Fatalf("reorder changed the workspace scan: scanning = %v, last scan = %v", vm.Scanning, vm.LastScanAt)
		}
		cached := ws.GetCached()
		if len(cached) != len(want) {
			t.Fatalf("cache has %d repositories, want %d", len(cached), len(want))
		}
		for i, repo := range cached {
			if repo.Path != want[i] || repo.ScannedAt != repoIn(initial, repo.Path).ScannedAt {
				t.Fatalf("cache after reorder at index %d = %+v", i, repo)
			}
		}
	}
	h.act.ReorderGroup("alpha", "other")
	assertOrder([]string{beta, other, alpha})
	h.act.ReorderGroup("alpha", "other")
	assertOrder([]string{beta, alpha, other})
	h.act.ReorderGroup("alpha", "alpha")
	h.act.ReorderGroup("", "other")
	h.act.ReorderGroup("beta", "missing-z")
	assertOrder([]string{beta, alpha, other})

	h.Close()
	select {
	case event := <-events:
		t.Fatalf("reorder unexpectedly published a workspace event: %+v", event)
	default:
	}
	saved, err := config.Load(h.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"beta", "alpha", "other", "missing-z", "missing-a"}; !slices.Equal(saved.Groups.Order, want) {
		t.Fatalf("saved group order = %v, want %v", saved.Groups.Order, want)
	}
	reloaded := testController(t, saved).scan(t, 3)
	if got := visiblePaths(reloaded); !slices.Equal(got, []string{beta, alpha, other}) {
		t.Fatalf("reloaded paths = %v", got)
	}
}

func TestSaveToolsSettingsKeepsLiveGroupOrder(t *testing.T) {
	root := testRoot(t)
	alpha := initRepo(t, root, "alpha/project")
	beta := initRepo(t, root, "beta/project")
	cfg := config.Default()
	cfg.Roots, cfg.Groups.Order = []string{root}, []string{"alpha", "beta"}
	h := testController(t, cfg)
	tools := h.scan(t, 2).Config.Clone()
	tools.External.Editor = "Zed"
	h.act.ReorderGroup("alpha", "beta")
	if err := h.act.SaveConfig(tools, views.SettingsToolsDiff, false); err != nil {
		t.Fatal(err)
	}
	live := h.await(t, "tools saved", func(vm views.ViewModel) bool { return vm.SettingsSaved == 1 })
	if got := visiblePaths(live); !slices.Equal(got, []string{beta, alpha}) {
		t.Fatalf("group order after saving tools settings = %v", got)
	}
	h.Close()
	saved, err := config.Load(h.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saved.Groups.Order, []string{"beta", "alpha"}) || saved.External.Editor != "Zed" {
		t.Fatalf("saved group order = %v, editor = %q", saved.Groups.Order, saved.External.Editor)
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
	h.act.MergeBranchInto("refs/heads/source", "refs/heads/merge-target")
	h.await(t, "dirty checkout error", func(vm views.ViewModel) bool {
		return settled(vm) && vm.Toast != nil && vm.Toast.Kind == views.ToastError &&
			strings.Contains(vm.Toast.Text+" "+vm.Toast.Detail, "uncommitted changes")
	})
	h.act.FastForwardBranchTo("ff-target", "refs/heads/source")
	h.await(t, "Fast-forward complete.", func(vm views.ViewModel) bool {
		return settled(vm) && vm.Toast != nil && vm.Toast.Text == "Fast-forward complete."
	})
	if got := gitFixture(t, repo, "branch", "--show-current"); got != "main" {
		t.Fatalf("inactive fast-forward checked out %s", got)
	}
	if got := gitFixture(t, repo, "rev-parse", "ff-target"); got != source {
		t.Fatalf("fast-forward target = %s, want %s", got, source)
	}
	writeFixture(t, repo, "code.go", "package sample\n\nconst value = 1\n")
	h.act.MergeBranchInto("refs/heads/source", "refs/heads/merge-target")
	h.await(t, "Merge complete.", func(vm views.ViewModel) bool {
		return settled(vm) && vm.Toast != nil && vm.Toast.Text == "Merge complete."
	})
	if got := gitFixture(t, repo, "rev-parse", "merge-target"); got != source {
		t.Fatalf("merged target = %s, want %s", got, source)
	}
	h.act.RebaseBranchOnto("refs/heads/source", "refs/heads/onto")
	h.await(t, "Rebase complete.", func(vm views.ViewModel) bool {
		return settled(vm) && vm.Toast != nil && vm.Toast.Text == "Rebase complete."
	})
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
	h.act.SetMiddleTab(views.TabChanges)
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
		return vm.MiddleTab == views.TabChanges && vm.SelectedStash != nil && !vm.StashFilesLoading && len(vm.StashFiles) == 1 && vm.StashFiles[0].Path == "code.go"
	})
	h.act.SelectCommitFile("code.go")
	h.await(t, "stash diff", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && vm.CurrentDiff.Path == "code.go" && len(vm.CurrentDiff.Hunks) > 0
	})
	h.act.FileHistory("code.go")
	h.await(t, "file history", func(vm views.ViewModel) bool {
		return vm.MiddleTab == views.TabHistory && vm.CommitFileFilter == "code.go" && vm.SelectedStash == nil &&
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

func TestCheckoutGesturesThroughLiveController(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "checkout")
	base := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "switch", "-c", "topic")
	writeFixture(t, repo, "code.go", "package sample\n\nconst value = 2\n")
	gitFixture(t, repo, "commit", "-am", "Topic implementation")
	tip := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "tag", "-a", "release", "-m", "Release topic", tip)
	gitFixture(t, repo, "switch", "main")
	gitFixture(t, repo, "remote", "add", "origin", filepath.Join(root, "unused.git"))
	gitFixture(t, repo, "update-ref", "refs/remotes/origin/tracked", tip)
	linked := filepath.Join(t.TempDir(), "linked")
	gitFixture(t, repo, "worktree", "add", "-b", "held", linked)
	linked, err := filepath.EvalSymlinks(linked)
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	settled := func(vm views.ViewModel) bool { return !vm.BranchesLoading && vm.BusyMessage == "" }
	vm := h.await(t, "refs ready", func(vm views.ViewModel) bool { return settled(vm) && len(vm.Tags) == 1 })
	snapshot := ui.NewSignal(&vm)
	tester := ui.NewTester(func() { views.LiveRoot(snapshot, h.act, views.NewSplitState()) }, 1100, 700)
	publish := func(step string, match func(views.ViewModel) bool) {
		t.Helper()
		next := h.await(t, step, match)
		snapshot.Set(&next)
		tester.Frame()
	}
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	doubleClick := func(label string, afterFirst func()) {
		t.Helper()
		r, ok := tester.Find(label)
		if !ok {
			t.Fatalf("no row %q in %v", label, tester.Texts())
		}
		tester.ClickAt(r.Center())
		afterFirst()
		tester.ClickCount(r.Center(), 2)
	}
	selected := func(hash string) func() {
		return func() {
			publish("first click selects and jumps", func(vm views.ViewModel) bool {
				return vm.SelectedCommitHash == hash && len(vm.Commits) >= 2
			})
		}
	}
	onBranch := func(name string) func(views.ViewModel) bool {
		return func(vm views.ViewModel) bool { return settled(vm) && vm.SelectedRepo.Branch == name }
	}
	doubleClick("Branch topic", selected(tip))
	publish("double-click switched cleanly", onBranch("topic"))
	doubleClick("Branch origin/tracked", selected(tip))
	publish("double-click created a tracking branch", onBranch("tracked"))
	if upstream := gitFixture(t, repo, "rev-parse", "--abbrev-ref", "@{upstream}"); upstream != "origin/tracked" {
		t.Fatalf("tracked upstream = %s", upstream)
	}
	gitFixture(t, repo, "switch", "topic")
	h.act.RefreshSelected()
	publish("selected topic again", onBranch("topic"))
	// Modify the file after the last refresh so Git itself reports the checkout conflict.
	writeFixture(t, repo, "code.go", "package sample\n\nconst value = 3\n")
	writeFixture(t, repo, "untracked.txt", "keep this in the stash\n")
	doubleClick("Branch main", selected(base))
	publish("dirty checkout fallback", func(vm views.ViewModel) bool {
		return vm.ActionDialog != nil && vm.ActionDialog.Kind == views.ActionStashSwitch
	})
	// Default has reapply enabled; uncheck to test stash-only switch and verify preference is remembered.
	if !tester.HasText("Stash & Reapply") {
		t.Fatal("expected default Stash & Reapply button when reapply checkbox is checked")
	}
	click("Reapply changes after switching")
	tester.Frame()
	click("Stash & Switch")
	publish("stash and switch completed", func(vm views.ViewModel) bool {
		return onBranch("main")(vm) && vm.ActionDialog == nil && len(vm.Stashes) == 1 && !vm.Config.UI.StashSwitchReapply
	})
	if status := gitFixture(t, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("checkout left a dirty worktree: %s", status)
	}
	if saved := gitFixture(t, repo, "show", "stash@{0}^3:untracked.txt"); saved != "keep this in the stash" {
		t.Fatalf("untracked data in stash = %q", saved)
	}
	// Now verify checking reapply carries edits across branch switch and drops the auto-stash.
	writeFixture(t, repo, "carry.txt", "reapply across switch\n")
	h.act.RefreshSelected()
	publish("dirty main before reapply switch", func(vm views.ViewModel) bool { return settled(vm) && len(vm.Changes) == 1 })
	doubleClick("Branch topic", selected(tip))
	publish("dirty checkout dialog remembers unchecked", func(vm views.ViewModel) bool {
		return vm.ActionDialog != nil && vm.ActionDialog.Kind == views.ActionStashSwitch
	})
	if !tester.HasText("Stash & Switch") {
		t.Fatal("expected remembered unchecked Stash & Switch button")
	}
	click("Reapply changes after switching")
	tester.Frame()
	click("Stash & Reapply")
	publish("stash and reapply completed", func(vm views.ViewModel) bool {
		return onBranch("topic")(vm) && vm.ActionDialog == nil && len(vm.Stashes) == 1 && len(vm.Changes) == 1 && vm.Config.UI.StashSwitchReapply
	})
	if data, err := os.ReadFile(filepath.Join(repo, "carry.txt")); err != nil || string(data) != "reapply across switch\n" {
		t.Fatalf("reapplied carry.txt = %q, err = %v", data, err)
	}
	// Cleanly test conflicting reapply: switch back to main with conflicting code.go edit.
	_ = os.Remove(filepath.Join(repo, "carry.txt"))
	writeFixture(t, repo, "code.go", "package sample\n\nconst value = 99\n")
	h.act.RefreshSelected()
	publish("dirty topic before conflicting reapply", func(vm views.ViewModel) bool { return settled(vm) && len(vm.Changes) == 1 })
	doubleClick("Branch main", selected(base))
	publish("conflict reapply dialog opens with remembered checked", func(vm views.ViewModel) bool {
		return vm.ActionDialog != nil && vm.ActionDialog.Kind == views.ActionStashSwitch
	})
	click("Stash & Reapply")
	publish("conflicting reapply reveals conflict and preserves stash", func(vm views.ViewModel) bool {
		return onBranch("main")(vm) && vm.ActionDialog == nil && vm.OperationState.HasConflicts &&
			vm.MiddleTab == views.TabChanges && vm.SelectedFilePath == "code.go" && len(vm.Stashes) == 2
	})
	gitFixture(t, repo, "reset", "--hard", "HEAD")
	gitFixture(t, repo, "stash", "drop", "stash@{0}")
	h.act.RefreshSelected()
	publish("cleaned up conflict state", func(vm views.ViewModel) bool { return settled(vm) && !vm.OperationState.HasConflicts })

	doubleClick("Branch held", selected(base))
	publish("held branch opens worktree dialog", func(vm views.ViewModel) bool {
		return vm.ActionDialog != nil && vm.ActionDialog.Kind == views.ActionJumpWorktree && vm.ActionDialog.WorktreePath == linked
	})
	click("Jump to Worktree")
	publish("linked worktree selected", func(vm views.ViewModel) bool {
		return settled(vm) && vm.SelectedWorktreePath == linked && vm.ActionDialog == nil && len(vm.Commits) >= 2
	})
	doubleClick("Topic implementation", selected(tip))
	publish("commit checkout offers branch choices at branch tip", func(vm views.ViewModel) bool {
		return vm.ActionDialog != nil && vm.ActionDialog.Kind == views.ActionCheckoutCommit &&
			vm.ActionDialog.Base == tip && len(vm.ActionDialog.Branches) == 2
	})
	if !tester.HasText("Checkout Branch") {
		t.Fatalf("expected Checkout Branch dialog at branch-tip commit, texts=%v", tester.Texts())
	}
	click("New Branch Here…")
	publish("new branch starts at the commit", func(vm views.ViewModel) bool {
		return vm.ActionDialog != nil && vm.ActionDialog.Kind == views.ActionNewBranch && vm.ActionDialog.Base == tip
	})
	click("Cancel")
	publish("cancel new branch", func(vm views.ViewModel) bool { return vm.ActionDialog == nil })
	// Confirming the branch choice switches to the selected branch instead of detached HEAD.
	doubleClick("Topic implementation", selected(tip))
	publish("reopen branch-tip checkout", func(vm views.ViewModel) bool {
		return vm.ActionDialog != nil && vm.ActionDialog.Kind == views.ActionCheckoutCommit && len(vm.ActionDialog.Branches) == 2
	})
	click("Checkout branch topic")
	tester.Frame()
	click("Checkout Branch")
	publish("checked out topic branch from commit row", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && !vm.SelectedWorktree.IsDetached && vm.SelectedWorktree.Branch == "topic"
	})
	// Remove extra refs on tip so linked worktree is on current-only branch 'topic'.
	gitFixture(t, repo, "branch", "-D", "tracked")
	gitFixture(t, repo, "update-ref", "-d", "refs/remotes/origin/tracked")
	h.act.RefreshSelected()
	publish("refreshed topic-only tip", func(vm views.ViewModel) bool {
		return settled(vm) && !slices.ContainsFunc(vm.Branches, func(b model.BranchInfo) bool {
			return b.Name == "tracked" || b.Name == "origin/tracked"
		})
	})
	doubleClick("Topic implementation", selected(tip))
	publish("double-clicking current-only branch tip toasts already on branch", func(vm views.ViewModel) bool {
		return vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == "Already on 'topic'"
	})
	doubleClick("release", selected(tip))
	publish("annotated tag checkout confirmation", func(vm views.ViewModel) bool {
		return vm.ActionDialog != nil && vm.ActionDialog.Kind == views.ActionCheckoutCommit && vm.ActionDialog.Base == "refs/tags/release"
	})
	click("Checkout (Detached HEAD)")
	publish("detached at tagged commit", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.SelectedWorktree.IsDetached && vm.SelectedWorktree.HeadSHA == tip
	})
}

func TestCompareCommitAndRefRanges(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "compare")
	base := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "switch", "-c", "topic")
	writeFixture(t, repo, "code.go", "package sample\n\nconst value = 2\n")
	writeFixture(t, repo, "extra.txt", "new file\n")
	gitFixture(t, repo, "add", "code.go", "extra.txt")
	gitFixture(t, repo, "commit", "-m", "Topic changes")
	tip := gitFixture(t, repo, "rev-parse", "HEAD")
	gitFixture(t, repo, "switch", "main")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.act.SetMiddleTab(views.TabHistory)
	h.await(t, "history ready", func(vm views.ViewModel) bool { return len(vm.Commits) == 2 })
	h.act.SelectCommit(base)
	h.act.CompareSelectCommit(tip)
	h.await(t, "range file list and first diff", func(vm views.ViewModel) bool {
		return vm.SelectedCommitHash == base && vm.CompareCommitHash == tip && len(vm.CompareFiles) == 2 &&
			vm.CurrentDiff != nil && strings.Contains(vm.CurrentDiff.Raw, "+const value = 2")
	})
	h.act.SelectCompareFile("extra.txt")
	vm := h.await(t, "selected second diff", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && vm.CurrentDiff.Path == "extra.txt" && strings.Contains(vm.CurrentDiff.Raw, "+new file")
	})
	h.act.RefreshSelected()
	h.await(t, "refresh preserves the range and selected diff", func(current views.ViewModel) bool {
		return !current.Scanning && current.LastScanAt.After(vm.LastScanAt) &&
			current.SelectedCommitHash == base && current.CompareCommitHash == tip &&
			current.CurrentDiff != nil && current.CurrentDiff.Path == "extra.txt"
	})
	h.act.SwapCompare()
	h.await(t, "swapped range reverses the selected patch", func(vm views.ViewModel) bool {
		return vm.SelectedCommitHash == tip && vm.CompareCommitHash == base && vm.CurrentDiff != nil &&
			vm.CurrentDiff.Path == "extra.txt" && strings.Contains(vm.CurrentDiff.Raw, "-new file")
	})
	h.act.ClearCompare()
	h.await(t, "inspect the swapped anchor", func(vm views.ViewModel) bool {
		return vm.CompareCommitHash == "" && vm.SelectedCommitHash == tip && len(vm.CompareFiles) == 0 && len(vm.CommitFiles) == 2
	})
	h.act.JumpToRef("refs/heads/main", "")
	h.act.CompareSelectRef("refs/heads/topic", "topic", tip[:7])
	h.await(t, "compare two branches after back-to-back clicks", func(vm views.ViewModel) bool {
		return vm.SelectedCommitHash == base && vm.CompareCommitHash == tip &&
			vm.CompareRefA == "refs/heads/main" && vm.CompareRefB == "refs/heads/topic" &&
			vm.CompareLabelA == "main" && vm.CompareLabelB == "topic" && vm.CurrentDiff != nil
	})
	h.act.CompareSelectCommit(tip)
	h.await(t, "clicking the existing target exits compare", func(vm views.ViewModel) bool {
		return vm.CompareCommitHash == "" && vm.SelectedCommitHash == base
	})
	h.act.CompareSelectCommit(tip)
	h.act.SelectCommit(tip)
	h.await(t, "plain click selects one commit", func(vm views.ViewModel) bool {
		return vm.CompareCommitHash == "" && vm.CompareRefA == "" && vm.SelectedCommitHash == tip
	})
}

func TestIgnoreWhitespaceReloadsAndPersists(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "space")
	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	writeFixture(t, repo, "code.go", "package sample\n\nconst  value  =  1\n")
	h.act.RefreshAll()
	h.await(t, "repository scan", func(vm views.ViewModel) bool {
		return !vm.Scanning && vm.TotalRepos == 1
	})
	h.act.SelectRepo(repo)
	h.act.SetMiddleTab(views.TabChanges)
	h.await(t, "working changes", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == repo && hasFile(vm.Changes, "code.go", false)
	})
	h.act.SelectFile("code.go", false)
	h.await(t, "original patch", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && len(vm.CurrentDiff.Hunks) == 1
	})
	h.act.ToggleIgnoreWhitespace()
	h.await(t, "filtered patch", func(vm views.ViewModel) bool {
		return vm.IgnoreWhitespace && vm.CurrentDiff != nil && len(vm.CurrentDiff.Hunks) == 0
	})
	h.Close()
	saved, err := config.Load(h.cfgPath)
	if err != nil || !saved.UI.IgnoreWhitespace {
		t.Fatalf("saved whitespace setting = %+v, %v", saved, err)
	}
}

func TestFirstLaunchRequiresWorkspaceBeforeScanning(t *testing.T) {
	for _, exists := range []bool{false, true} {
		t.Run(fmt.Sprintf("config exists=%v", exists), func(t *testing.T) {
			root := testRoot(t)
			initRepo(t, root, "first")
			path := filepath.Join(t.TempDir(), "nested", "config.toml")
			if exists {
				cfg := config.Default()
				cfg.Roots = nil
				if err := config.Save(path, cfg); err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := loadGUIConfig(path)
			if err != nil || len(cfg.Roots) != 0 {
				t.Fatalf("GUI first launch config = %+v, %v", cfg, err)
			}
			h := testController(t, cfg)
			h.mu.Lock()
			h.cfgPath = path
			h.mu.Unlock()
			h.act.RefreshAll()
			h.OnWindowFocus()
			h.act.OpenSettings(views.SettingsWorkspace)
			vm := h.Snapshot()
			if !vm.OnboardingOpen || vm.SettingsOpen || vm.Scanning || !vm.LastScanAt.IsZero() || vm.TotalRepos != 0 {
				t.Fatalf("onboarding did not defer scan: open=%v scanning=%v last=%v repos=%d", vm.OnboardingOpen, vm.Scanning, vm.LastScanAt, vm.TotalRepos)
			}
			if err := h.act.CompleteOnboarding(nil); err == nil {
				t.Fatal("onboarding accepted an empty selection")
			}
			if err := h.act.CompleteOnboarding([]string{root}); err != nil {
				t.Fatal(err)
			}
			h.await(t, "onboarding scan", func(vm views.ViewModel) bool {
				return !vm.OnboardingOpen && !vm.Scanning && !vm.LastScanAt.IsZero() && vm.TotalRepos == 1
			})
			saved, err := config.Load(path)
			if err != nil || !slices.Equal(saved.Roots, []string{root}) {
				t.Fatalf("saved config = %+v, %v", saved, err)
			}
		})
	}
}

func TestFirstLaunchRemoteOnlyOnboardingAndSkipOnRelaunch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remote-only", "config.toml")
	cfg, err := loadGUIConfig(path)
	if err != nil || !cfg.NeedsOnboarding() {
		t.Fatalf("fresh GUI config = %+v, %v", cfg, err)
	}
	h := testController(t, cfg)
	h.mu.Lock()
	h.cfgPath = path
	next := h.vm.Config.Clone()
	next.Hosts = append(next.Hosts, config.HostConfig{
		ID:        "linux-dev",
		Name:      "Linux Dev",
		Kind:      config.HostKindSSH,
		Enabled:   false,
		SSHTarget: "dev@linux-dev",
	})
	h.publishConfigLocked(&next)
	h.mu.Unlock()

	if err := h.act.CompleteOnboarding(nil); err != nil {
		t.Fatalf("remote-only CompleteOnboarding failed: %v", err)
	}
	h.await(t, "remote-only onboarding close", func(vm views.ViewModel) bool {
		return !vm.OnboardingOpen && !vm.SettingsSaving
	})
	reloaded, err := loadGUIConfig(path)
	if err != nil || len(reloaded.Roots) != 0 || len(reloaded.Hosts) != 1 || reloaded.NeedsOnboarding() {
		t.Fatalf("reloaded remote-only config = %+v, %v", reloaded, err)
	}
	relaunch := testController(t, reloaded)
	if relaunch.Snapshot().OnboardingOpen {
		t.Fatal("relaunching with remote-only config should skip onboarding")
	}
}

func TestProgressiveDiffKeepsRevisionAndRejectsCancelledEnhancement(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	changed := make(chan struct{}, 1)
	h := &stateHarness{Controller: &Controller{ctx: ctx, cancel: cancel, onChange: func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}}, changed: changed}
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	defer close(release)
	h.change(func() {
		h.loadDiffPhasesLocked("", func(ctx context.Context, publish func(model.FileDiff)) (model.FileDiff, error) {
			publish(model.FileDiff{Path: "old.go", Raw: "old preview"})
			started <- ctx
			<-release
			// Simulate a parser that finishes successfully after cancellation.
			return model.FileDiff{Path: "old.go", Raw: "stale enhanced result"}, nil
		})
	})
	var oldContext context.Context
	select {
	case oldContext = <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("old preview never published")
	}
	old := h.Snapshot()
	if old.DiffLoading || !old.DiffEnhancing || old.CurrentDiff == nil || old.CurrentDiff.Raw != "old preview" {
		t.Fatalf("first phase = %+v", old.CurrentDiff)
	}
	enhance := make(chan struct{})
	defer func() {
		select {
		case <-enhance:
		default:
			close(enhance)
		}
	}()
	h.change(func() {
		h.loadDiffPhasesLocked("", func(_ context.Context, publish func(model.FileDiff)) (model.FileDiff, error) {
			publish(model.FileDiff{Path: "new.go", Raw: "new preview"})
			<-enhance
			return model.FileDiff{Path: "new.go", Raw: "new enhanced result"}, nil
		})
	})
	if oldContext.Err() != context.Canceled {
		t.Fatal("switching diff did not cancel previous enhancement")
	}
	preview := h.await(t, "new raw preview", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && vm.CurrentDiff.Raw == "new preview"
	})
	close(enhance)
	final := h.await(t, "new enhanced diff", func(vm views.ViewModel) bool {
		return vm.CurrentDiff != nil && vm.CurrentDiff.Raw == "new enhanced result"
	})
	if final.DiffRevision != preview.DiffRevision || final.DiffEnhancing || final.DiffLoading || final.DiffRevision <= old.DiffRevision {
		t.Fatalf("preview/final revision = %d/%d, enhancing=%v loading=%v", preview.DiffRevision, final.DiffRevision, final.DiffEnhancing, final.DiffLoading)
	}
	release <- struct{}{}
	h.jobs.Wait()
	if vm := h.Snapshot(); vm.CurrentDiff == nil || vm.CurrentDiff.Raw != "new enhanced result" {
		t.Fatalf("stale enhancement overwrote the new selection: %+v", vm.CurrentDiff)
	}
}

func TestShortcutStartupWarningsAndPersistence(t *testing.T) {
	// Single invalid shortcut emits singular ToastWarn while keeping valid overrides and working controller.
	single := config.Default()
	single.Shortcuts = map[string]string{
		"unknown_cmd":       "CmdOrCtrl+9",
		views.CmdCreateTag:  "Alt+CmdOrCtrl+9",
	}
	h1 := testController(t, single)
	vm1 := h1.Snapshot()
	if vm1.Toast == nil || vm1.Toast.Kind != views.ToastWarn || !strings.Contains(vm1.Toast.Text, "A custom shortcut") || !strings.Contains(vm1.Toast.Detail, "unknown_cmd") {
		t.Fatalf("single bad shortcut startup toast = %+v", vm1.Toast)
	}
	if got := views.ResolveShortcutsFor(&vm1).Accelerator(views.CmdCreateTag); got != "Alt+CmdOrCtrl+9" {
		t.Fatalf("valid override lost on startup: %q", got)
	}
	h1.Close()

	// Multiple bad entries (unknown ID, invalid syntax, reserved CmdOrCtrl+C, duplicate) emit plural ToastWarn.
	multi := config.Default()
	multi.Shortcuts = map[string]string{
		"ghost_cmd":         "CmdOrCtrl+8",
		views.CmdFetch:      "Bogus+Key",
		views.CmdPush:       "CmdOrCtrl+C",
		views.CmdPull:       "CmdOrCtrl+1", // collides with default local_changes
		views.CmdCreateTag:  "Alt+CmdOrCtrl+9",
	}
	h2 := testController(t, multi)
	vm2 := h2.Snapshot()
	if vm2.Toast == nil || vm2.Toast.Kind != views.ToastWarn || !strings.Contains(vm2.Toast.Text, "Some custom shortcuts") {
		t.Fatalf("multiple bad shortcuts startup toast = %+v", vm2.Toast)
	}
	for _, needle := range []string{"ghost_cmd", "Bogus+Key", "Copy", "duplicate"} {
		if !strings.Contains(vm2.Toast.Detail, needle) {
			t.Errorf("startup warning detail missing %q:\n%s", needle, vm2.Toast.Detail)
		}
	}
	h2.Close()

	// Diff-only SetShortcut / ResetShortcut / ResetAllShortcuts persistence & survival across SaveConfig.
	cfg := config.Default()
	h := testController(t, cfg)
	flush := func() *config.Config {
		t.Helper()
		h.mu.Lock()
		h.flushSettingsLocked()
		h.mu.Unlock()
		loaded, err := config.Load(h.cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		return loaded
	}

	// Capture stale drafts for Workspace, Tools & Diff, and Health tabs before modifying shortcuts.
	wsDraft := h.Snapshot().Config.Clone()
	wsDraft.MaxScanDepth = 6
	toolsDraft := h.Snapshot().Config.Clone()
	toolsDraft.Diff.MaxFileLines = 777
	healthDraft := h.Snapshot().Config.Clone()
	healthDraft.Health.WarnGitMB = 4096

	// Invalid command ID, invalid syntax, reserved key, and duplicate binding are ignored cleanly.
	h.act.SetShortcut("not_a_command", "Alt+CmdOrCtrl+9")
	h.act.SetShortcut(views.CmdFetch, "Shift+A")
	h.act.SetShortcut(views.CmdFetch, "CmdOrCtrl+C")
	h.act.SetShortcut(views.CmdFetch, "CmdOrCtrl+1") // already owned by local_changes
	if len(h.Snapshot().Config.Shortcuts) != 0 {
		t.Fatalf("invalid or duplicate SetShortcut mutated config: %#v", h.Snapshot().Config.Shortcuts)
	}

	// Custom binding and explicit "" unbind persist diff-only.
	h.act.SetShortcut(views.CmdFetch, "Alt+CmdOrCtrl+9")
	h.act.SetShortcut(views.CmdPull, "")
	h.act.SetShortcut(views.CmdToggleWorkspaceTree, "Alt+CmdOrCtrl+1")
	want := map[string]string{
		views.CmdFetch:               "Alt+CmdOrCtrl+9",
		views.CmdPull:                "",
		views.CmdToggleWorkspaceTree: "Alt+CmdOrCtrl+1",
	}
	if loaded := flush(); !maps.Equal(loaded.Shortcuts, want) {
		t.Fatalf("persisted shortcuts = %#v, want %#v", loaded.Shortcuts, want)
	}

	// Saving from Workspace, Tools & Diff, and Health tabs with stale drafts must not clobber live shortcuts.
	for _, tc := range []struct {
		draft config.Config
		tab   views.SettingsTab
	}{
		{wsDraft, views.SettingsWorkspace},
		{toolsDraft, views.SettingsToolsDiff},
		{healthDraft, views.SettingsHealth},
	} {
		savedBefore := h.Snapshot().SettingsSaved
		if err := h.act.SaveConfig(tc.draft, tc.tab, false); err != nil {
			t.Fatalf("SaveConfig(tab=%d): %v", tc.tab, err)
		}
		h.await(t, "settings saved", func(vm views.ViewModel) bool { return vm.SettingsSaved > savedBefore })
		if got := flush().Shortcuts; !maps.Equal(got, want) {
			t.Fatalf("SaveConfig(tab=%d) clobbered shortcuts: got %#v, want %#v", tc.tab, got, want)
		}
	}

	// Setting a command back to its default removes its override key.
	h.act.SetShortcut(views.CmdFetch, "Shift+CmdOrCtrl+F")
	delete(want, views.CmdFetch)
	if loaded := flush(); !maps.Equal(loaded.Shortcuts, want) {
		t.Fatalf("restoring default via SetShortcut = %#v, want %#v", loaded.Shortcuts, want)
	}

	// ResetShortcut removes one key; ResetAllShortcuts clears the rest and omits [shortcuts] on disk.
	h.act.ResetShortcut(views.CmdPull)
	delete(want, views.CmdPull)
	if loaded := flush(); !maps.Equal(loaded.Shortcuts, want) {
		t.Fatalf("after ResetShortcut = %#v, want %#v", loaded.Shortcuts, want)
	}
	h.act.ResetAllShortcuts()
	if loaded := flush(); len(loaded.Shortcuts) != 0 {
		t.Fatalf("after ResetAllShortcuts = %#v, want empty", loaded.Shortcuts)
	}
	raw, err := os.ReadFile(h.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "[shortcuts]") {
		t.Fatalf("config file kept empty [shortcuts] section:\n%s", raw)
	}

	// Global hotkey error surfaces inline state + warning toast and clears both cleanly.
	h.SetGlobalHotkeyError("taken")
	if vm := h.Snapshot(); vm.GlobalHotkeyError != "taken" || vm.Toast == nil ||
		vm.Toast.Kind != views.ToastWarn || vm.Toast.Text != globalHotkeyErrorToastText {
		t.Fatalf("SetGlobalHotkeyError = %q, toast=%+v", vm.GlobalHotkeyError, vm.Toast)
	}
	h.SetGlobalHotkeyError("")
	if vm := h.Snapshot(); vm.GlobalHotkeyError != "" || vm.Toast != nil {
		t.Fatalf("SetGlobalHotkeyError(\"\") left error=%q toast=%+v", vm.GlobalHotkeyError, vm.Toast)
	}

	// Clearing GlobalHotkeyError must not dismiss an unrelated toast.
	h.SetGlobalHotkeyError("taken")
	h.change(func() { h.toastLocked(views.ToastInfo, "Unrelated notice") })
	h.SetGlobalHotkeyError("")
	if vm := h.Snapshot(); vm.GlobalHotkeyError != "" || vm.Toast == nil || vm.Toast.Text != "Unrelated notice" {
		t.Fatalf("clearing GlobalHotkeyError dismissed unrelated toast: error=%q toast=%+v", vm.GlobalHotkeyError, vm.Toast)
	}
}

func TestCommitAndPushOutcomes(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "app")
	remote := filepath.Join(t.TempDir(), "origin.git")
	gitFixture(t, root, "init", "--bare", remote)
	gitFixture(t, repo, "remote", "add", "origin", remote)
	gitFixture(t, repo, "push", "-u", "origin", "main")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.act.SetMiddleTab(views.TabChanges)

	stageAndDraft := func(file, content, subject string) {
		t.Helper()
		writeFixture(t, repo, file, content)
		gitFixture(t, repo, "add", file)
		h.act.RefreshSelected()
		h.await(t, "staged change "+file, func(vm views.ViewModel) bool {
			return vm.BusyMessage == "" && slices.ContainsFunc(vm.Changes, func(f model.FileChange) bool {
				return f.Path == file && f.Staged
			})
		})
		h.act.SetCommitSubject(subject)
		h.act.SetCommitDescription("details for " + subject)
	}

	// 1. Success: commits and pushes to bare remote, clears draft, reports push toast.
	stageAndDraft("ok.txt", "first\n", "Commit and push ok")
	h.act.CommitAndPush()
	vm := h.await(t, "commit and push succeeded", func(vm views.ViewModel) bool {
		return !vm.Committing && !vm.Pushing && vm.BusyMessage == "" &&
			vm.Toast != nil && vm.Toast.Kind == views.ToastSuccess && vm.Toast.Text == "Branch pushed."
	})
	headOK := gitFixture(t, repo, "rev-parse", "HEAD")
	remoteHead := gitFixture(t, remote, "rev-parse", "refs/heads/main")
	if headOK != remoteHead {
		t.Fatalf("remote HEAD = %s, want local HEAD %s", remoteHead, headOK)
	}
	if vm.CommitSubject != "" || vm.CommitDescription != "" {
		t.Fatalf("commit draft did not clear after CommitAndPush: %q / %q", vm.CommitSubject, vm.CommitDescription)
	}

	// 2. Commit fails (pre-commit hook rejects): does NOT push; local & remote HEAD stay unchanged.
		// Unset initRepo's core.hooksPath=/dev/null so the pre-commit hook executes.
		gitFixture(t, repo, "config", "--unset", "core.hooksPath")
		hookPath := filepath.Join(repo, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\necho 'hook blocked' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	stageAndDraft("blocked.txt", "blocked\n", "Should fail hook")
	h.act.CommitAndPush()
	vm = h.await(t, "commit failure hook banner", func(vm views.ViewModel) bool {
		return !vm.Committing && !vm.Pushing && vm.BusyMessage == "" &&
			vm.RecoveryDialog != nil && !vm.RecoveryDialog.Open &&
			vm.RecoveryDialog.Diagnosis.Kind == app.GitErrorHookFailed && vm.RecoveryDialog.Diagnosis.ExpandDetail
	})
	if got := gitFixture(t, repo, "rev-parse", "HEAD"); got != headOK {
		t.Fatalf("failed commit moved local HEAD to %s", got)
	}
	if got := gitFixture(t, remote, "rev-parse", "refs/heads/main"); got != headOK {
		t.Fatalf("failed commit pushed to remote: %s", got)
	}
	if vm.CommitSubject != "Should fail hook" {
		t.Fatalf("failed commit cleared draft: %q", vm.CommitSubject)
	}
	if err := os.Remove(hookPath); err != nil {
		t.Fatal(err)
	}

	// 3. Commit succeeds, push fails (remote diverged ahead): commit stays in Git, draft clears, RecoveryDialog opens.
	other := filepath.Join(t.TempDir(), "other")
	gitFixture(t, root, "clone", "-b", "main", remote, other)
	gitFixture(t, other, "config", "user.name", "Other")
	gitFixture(t, other, "config", "user.email", "other@example.com")
	writeFixture(t, other, "remote-only.txt", "ahead\n")
	gitFixture(t, other, "add", "remote-only.txt")
	gitFixture(t, other, "commit", "-m", "Remote ahead")
	gitFixture(t, other, "push", "origin", "main")
	remoteAhead := gitFixture(t, remote, "rev-parse", "refs/heads/main")

	h.act.DismissRecoveryNotice()
	h.act.CommitAndPush()
	vm = h.await(t, "push failure opens recovery dialog", func(vm views.ViewModel) bool {
		return !vm.Committing && !vm.Pushing && vm.BusyMessage == "" &&
			vm.RecoveryDialog != nil && vm.RecoveryDialog.Open
	})
	localAfter := gitFixture(t, repo, "rev-parse", "HEAD")
	if localAfter == headOK {
		t.Fatal("commit did not remain in local Git when push failed")
	}
	if got := gitFixture(t, repo, "log", "-1", "--format=%s"); got != "Should fail hook" {
		t.Fatalf("local commit subject = %q, want %q", got, "Should fail hook")
	}
	if got := gitFixture(t, remote, "rev-parse", "refs/heads/main"); got != remoteAhead {
		t.Fatalf("diverged remote changed unexpectedly: %s", got)
	}
	if vm.CommitSubject != "" || vm.CommitDescription != "" {
		t.Fatalf("commit draft did not clear after local commit succeeded and push failed: %q / %q", vm.CommitSubject, vm.CommitDescription)
	}
	if vm.RecoveryDialog.Diagnosis.Kind != app.GitErrorPushRemoteAhead ||
		len(vm.RecoveryDialog.Diagnosis.Actions) < 3 ||
		vm.RecoveryDialog.Diagnosis.Actions[0].Kind != app.ErrorActionPullRebase ||
		vm.RecoveryDialog.Diagnosis.Actions[1].Kind != app.ErrorActionPullMerge ||
		vm.RecoveryDialog.Diagnosis.Actions[2].Kind != app.ErrorActionFetch {
		t.Fatalf("unexpected recovery dialog diagnosis: %+v", vm.RecoveryDialog.Diagnosis)
	}

	// 4. Closing dialog keeps a Reopen Strip; reopening restores it; Pull (Rebase) yields PostPullNotice -> manual Push succeeds.
	dialogID := vm.RecoveryDialog.ID
	h.act.CloseRecoveryDialog()
	if got := h.Snapshot().RecoveryDialog; got == nil || got.Open || got.ID != dialogID {
		t.Fatalf("expected closed reopen strip, got %+v", got)
	}
	h.act.ReopenRecoveryDialog()
	if got := h.Snapshot().RecoveryDialog; got == nil || !got.Open || got.ID != dialogID {
		t.Fatalf("expected reopened dialog, got %+v", got)
	}
	h.act.RunRecoveryAction(dialogID, app.ErrorActionPullRebase)
	vm = h.await(t, "recovery pull rebase completed with post-pull push strip", func(vm views.ViewModel) bool {
		return !vm.SyncRunning && vm.BusyMessage == "" &&
			vm.PostPullNotice != nil && vm.PostPullNotice.Ahead > 0
	})
	h.act.PushPostPull(vm.PostPullNotice.ID)
	h.await(t, "push succeeds from post-pull notice", func(vm views.ViewModel) bool {
		return !vm.Pushing && !vm.SyncRunning && vm.BusyMessage == "" &&
			vm.PostPullNotice == nil &&
			vm.Toast != nil && vm.Toast.Kind == views.ToastSuccess && vm.Toast.Text == "Branch pushed."
	})
	if got := gitFixture(t, remote, "rev-parse", "refs/heads/main"); got != gitFixture(t, repo, "rev-parse", "HEAD") {
		t.Fatalf("remote HEAD = %s, want rebased local HEAD", got)
	}
}

func TestRenderSnapshotSharingRevisionsAndCaches(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg := config.Default()
	c := &Controller{
		ctx: ctx, cancel: cancel,
		vm: views.ViewModel{
			Config:          cfg,
			CollapsedGroups: make(map[string]bool),
			ExpandedRepos:   make(map[string]bool),
			RepoOperations:  make(map[string]model.RepoOperationKind),
			CommitsRevision: 1, DiffRevision: 1,
			SidebarRevision: 1, RefsRevision: 1, ChangesRevision: 1, ShortcutsRevision: 1,
		},
		repos: []model.RepoSummary{
			{Name: "alpha", Group: "core", Path: "/tmp/alpha", Branch: "main", UnstagedCount: 1},
			{Name: "beta", Group: "tools", Path: "/tmp/beta", Branch: "feat/UI"},
		},
		reposVersion: 1,
	}
	act := c.Actions()

	r1 := c.RenderSnapshot()
	r2 := c.RenderSnapshot()
	if len(r1.Groups) != 2 || len(r2.Groups) != 2 || &r1.Groups[0] != &r2.Groups[0] {
		t.Fatalf("RenderSnapshot did not reuse cached Groups slice")
	}

	// Copy-on-write maps isolate previous snapshots while bumping SidebarRevision.
	prevSidebar := r1.SidebarRevision
	act.ToggleGroup("core")
	r3 := c.RenderSnapshot()
	if r1.CollapsedGroups["core"] || !r3.CollapsedGroups["core"] || r3.SidebarRevision <= prevSidebar {
		t.Fatalf("ToggleGroup broke COW isolation or SidebarRevision: before=%v after=%v rev=%d->%d",
			r1.CollapsedGroups["core"], r3.CollapsedGroups["core"], prevSidebar, r3.SidebarRevision)
	}
	prevSidebar = r3.SidebarRevision
	act.ToggleRepoExpand("/tmp/alpha")
	r4 := c.RenderSnapshot()
	if r3.ExpandedRepos["/tmp/alpha"] || !r4.ExpandedRepos["/tmp/alpha"] || r4.SidebarRevision <= prevSidebar {
		t.Fatalf("ToggleRepoExpand broke COW isolation or SidebarRevision")
	}
	prevSidebar = r4.SidebarRevision
	c.change(func() { c.setRepoOperationLocked("/tmp/alpha", model.OpRebase) })
	r5 := c.RenderSnapshot()
	if r4.RepoOperations["/tmp/alpha"] != model.OpNone || r5.RepoOperations["/tmp/alpha"] != model.OpRebase || r5.SidebarRevision <= prevSidebar {
		t.Fatalf("setRepoOperationLocked broke COW isolation or SidebarRevision")
	}

	// Filter/search updates SidebarRevision and recomputes Groups via allocation-free fuzzyMatch.
	act.SetSearch("fui")
	r6 := c.RenderSnapshot()
	if len(r6.Groups) != 1 || r6.Groups[0].Repos[0].Name != "beta" || r6.SidebarRevision <= r5.SidebarRevision {
		t.Fatalf("SetSearch groups=%+v rev=%d->%d", r6.Groups, r5.SidebarRevision, r6.SidebarRevision)
	}

	// FileFilter & FileTreeMode bump ChangesRevision; Shortcuts bump ShortcutsRevision.
	prevChanges, prevShortcuts := r6.ChangesRevision, r6.ShortcutsRevision
	act.SetFileFilter("main.go")
	if got := c.RenderSnapshot().ChangesRevision; got <= prevChanges {
		t.Fatalf("SetFileFilter did not bump ChangesRevision (%d -> %d)", prevChanges, got)
	}
	act.SetShortcut(views.CmdToggleFileTree, "F5")
	if got := c.RenderSnapshot().ShortcutsRevision; got <= prevShortcuts {
		t.Fatalf("SetShortcut did not bump ShortcutsRevision (%d -> %d)", prevShortcuts, got)
	}

	// Bounded 16-entry LRU cache for commit files evicts oldest entry.
	c.mu.Lock()
	for i := range 17 {
		hash := fmt.Sprintf("hash-%02d", i)
		c.cacheCommitFilesLocked("/tmp/alpha", hash, []model.FileChange{{Path: hash}})
	}
	if _, ok := c.cachedCommitFilesLocked("/tmp/alpha", "hash-00"); ok {
		c.mu.Unlock()
		t.Fatal("commitFilesCache did not evict oldest entry past capacity 16")
	}
	if files, ok := c.cachedCommitFilesLocked("/tmp/alpha", "hash-16"); !ok || len(files) != 1 || files[0].Path != "hash-16" {
		c.mu.Unlock()
		t.Fatalf("commitFilesCache missed recent entry: ok=%v files=%+v", ok, files)
	}
	c.mu.Unlock()
}

func BenchmarkRenderSnapshot(b *testing.B) {
	ctx, cancel := context.WithCancel(b.Context())
	defer cancel()
	repos := make([]model.RepoSummary, 50)
	for i := range repos {
		repos[i] = model.RepoSummary{
			Name:          fmt.Sprintf("repo-%02d", i),
			Group:         fmt.Sprintf("group-%d", i/10),
			Path:          fmt.Sprintf("/workspace/group-%d/repo-%02d", i/10, i),
			Branch:        "main",
			UnstagedCount: i % 3,
			Worktrees: []model.WorktreeInfo{
				{Path: fmt.Sprintf("/workspace/group-%d/repo-%02d", i/10, i), Branch: "main", IsMain: true},
			},
		}
	}
	commits := make([]model.CommitItem, commitPageSize)
	for i := range commits {
		commits[i] = model.CommitItem{
			Hash:      fmt.Sprintf("%040x", i+1),
			ShortHash: fmt.Sprintf("%07x", i+1),
			Subject:   "Commit subject line",
			Parents:   []string{fmt.Sprintf("%040x", i)},
			Graph:     &model.CommitGraphRow{Lane: 0, ActiveLanes: 2, Passing: []model.GraphEdge{{FromLane: 1, ToLane: 1, Color: 1}}},
		}
	}
	lines := make([]model.DiffLine, 500)
	for i := range lines {
		lines[i] = model.DiffLine{
			Kind: model.DiffAddition,
			Text: "func example(ctx context.Context) error { return nil }",
			Tokens: []model.HighlightToken{
				{Text: "func", Type: "KeywordDeclaration"},
				{Text: " example", Type: "NameFunction"},
				{Text: "(ctx context.Context) error", Type: "Text"},
			},
		}
	}
	c := &Controller{
		ctx: ctx, cancel: cancel,
		repos:        repos,
		reposVersion: 1,
		vm: views.ViewModel{
			Config:          config.Default(),
			CollapsedGroups: map[string]bool{"group-0": false},
			ExpandedRepos:   map[string]bool{repos[0].Path: true},
			RepoOperations:  map[string]model.RepoOperationKind{},
			SelectedRepo:    &repos[0],
			Commits:         commits,
			CurrentDiff:     &model.FileDiff{Path: "big.go", Hunks: []model.DiffHunk{{Header: "@@ -1,500 +1,500 @@", Lines: lines}}},
			CommitsRevision: 1, DiffRevision: 1,
			SidebarRevision: 1, RefsRevision: 1, ChangesRevision: 1, ShortcutsRevision: 1,
		},
	}

	b.Run("RenderSnapshot", func(b *testing.B) {
		b.ReportAllocs()
		var vm views.ViewModel
		for range b.N {
			vm = c.RenderSnapshot()
		}
		_ = vm.TotalRepos
	})
	b.Run("Snapshot_DeepClone", func(b *testing.B) {
		b.ReportAllocs()
		var vm views.ViewModel
		for range b.N {
			vm = c.Snapshot()
		}
		_ = vm.TotalRepos
	})
}

func TestCommitAndPushSingleRefreshAndImmediateDraftClear(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "app")
	remote := filepath.Join(t.TempDir(), "origin.git")
	gitFixture(t, root, "init", "--bare", remote)
	gitFixture(t, repo, "remote", "add", "origin", remote)
	gitFixture(t, repo, "push", "-u", "origin", "main")

	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	t.Setenv("GROVE_TEST_GIT", git)
	t.Setenv("GROVE_TEST_WAIT_DIR", shim)
	script := `#!/bin/sh
if [ "$1" = "push" ] && [ ! -e "$GROVE_TEST_WAIT_DIR/release" ]; then
  : > "$GROVE_TEST_WAIT_DIR/push.started"
  while [ ! -e "$GROVE_TEST_WAIT_DIR/release" ]; do sleep 0.02; done
fi
exec "$GROVE_TEST_GIT" "$@"
`
	if err := os.WriteFile(filepath.Join(shim, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.act.SetMiddleTab(views.TabChanges)

	writeFixture(t, repo, "once.txt", "single refresh\n")
	gitFixture(t, repo, "add", "once.txt")
	h.act.RefreshSelected()
	h.await(t, "staged file ready", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && hasFile(vm.Changes, "once.txt", true) && vm.StagedChangeCount == 1
	})
	h.act.SetCommitSubject("Single refresh commit")
	h.act.SetCommitDescription("Draft must clear before push finishes")

	events, unsubscribe := h.bus.Subscribe(32)
	defer unsubscribe()

	h.act.CommitAndPush()
	waitForMarker(t, shim, "push.started")

	mid := h.await(t, "draft cleared and pushing before push completes", func(vm views.ViewModel) bool {
		return vm.Pushing && !vm.Committing && vm.BusyMessage == "Pushing…" &&
			vm.CommitSubject == "" && vm.CommitDescription == ""
	})
	if mid.Amend {
		t.Fatal("amend flag was not cleared right after commit")
	}
	select {
	case ev := <-events:
		if ev.Type == model.EventRepoUpdated {
			t.Fatalf("CommitAndPush triggered RefreshRepo before Push finished: %+v", ev)
		}
	default:
	}

	writeFixture(t, shim, "release", "")
	h.await(t, "commit and push completed", func(vm views.ViewModel) bool {
		return !vm.Pushing && !vm.Committing && vm.BusyMessage == "" &&
			vm.Toast != nil && vm.Toast.Text == "Branch pushed."
	})

	repoUpdates := 0
drain:
	for {
		select {
		case ev := <-events:
			if ev.Type == model.EventRepoUpdated && ev.RepoPath == repo {
				repoUpdates++
			}
		default:
			break drain
		}
	}
	if repoUpdates != 1 {
		t.Fatalf("CommitAndPush published %d EventRepoUpdated events, want 1", repoUpdates)
	}
}

func TestFilterChangeSelectionAndStagedChangeCount(t *testing.T) {
	c := &Controller{
		vm: views.ViewModel{
			OperationState: model.RepoOperationState{
				ConflictFiles: []string{"conflict/a.go"},
			},
		},
	}
	changes := []model.FileChange{
		{Path: "src/app/main.go", Status: "M", Staged: false},
		{Path: "src/app/util.go", Status: "M", Staged: false},
		{Path: "src/staged.go", Status: "A", Staged: true},
		{Path: "conflict/a.go", Status: "M", Staged: true},
		{Path: "conflict/uu.go", Status: "UU", Staged: false},
		{Path: "docs/readme.md", Status: "M", Staged: true},
	}

	c.mu.Lock()
	c.vm.Changes = changes
	c.updateStagedChangeCountLocked()
	stagedCount := c.vm.StagedChangeCount
	files, folders := c.filterChangeSelectionLocked(
		changes,
		[]string{"src/app/util.go", "", "src/app/main.go", "src/app/util.go", "src/staged.go", "conflict/uu.go", "missing.go"},
		[]string{"src/app/", "src", "src/", "conflict", "docs", "src/app/main.go", ""},
		false,
	)
	stagedFiles, stagedFolders := c.filterChangeSelectionLocked(
		changes,
		[]string{"src/staged.go", "conflict/a.go", "docs/readme.md", "src/app/main.go"},
		[]string{"src/", "conflict", "docs"},
		true,
	)
	// Clearing ConflictFiles updates StagedChangeCount to include conflict/a.go.
	c.vm.OperationState.ConflictFiles = nil
	c.updateStagedChangeCountLocked()
	stagedCountAfter := c.vm.StagedChangeCount
	c.mu.Unlock()

	if stagedCount != 2 {
		t.Fatalf("StagedChangeCount with conflict = %d, want 2", stagedCount)
	}
	if stagedCountAfter != 3 {
		t.Fatalf("StagedChangeCount after clearing conflict = %d, want 3", stagedCountAfter)
	}
	if want := []string{"src/app/util.go", "src/app/main.go"}; !slices.Equal(files, want) {
		t.Fatalf("unstaged validFiles = %v, want %v", files, want)
	}
	if want := []string{"src/app", "src"}; !slices.Equal(folders, want) {
		t.Fatalf("unstaged validFolders = %v, want %v", folders, want)
	}
	if want := []string{"src/staged.go", "docs/readme.md"}; !slices.Equal(stagedFiles, want) {
		t.Fatalf("staged validFiles = %v, want %v", stagedFiles, want)
	}
	if want := []string{"src", "docs"}; !slices.Equal(stagedFolders, want) {
		t.Fatalf("staged validFolders = %v, want %v", stagedFolders, want)
	}
}

func BenchmarkFilterChangeSelection2000(b *testing.B) {
	changes := make([]model.FileChange, 2000)
	files := make([]string, 2000)
	folders := make([]string, 200)
	for i := range changes {
		dir := fmt.Sprintf("pkg/mod%03d/sub", i%200)
		p := fmt.Sprintf("%s/file_%04d.go", dir, i)
		changes[i] = model.FileChange{Path: p, Status: "M", Staged: false}
		files[i] = p
		if i < 200 {
			folders[i] = dir
		}
	}
	c := &Controller{vm: views.ViewModel{Changes: changes}}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		vf, vd := c.filterChangeSelectionLocked(changes, files, folders, false)
		if len(vf) != 2000 || len(vd) != 200 {
			b.Fatalf("unexpected counts: %d, %d", len(vf), len(vd))
		}
	}
}

func TestImmutableDiffCacheAndIdlePrefetch(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "cache-repo")
	older := gitFixture(t, repo, "rev-parse", "HEAD")
	writeFixture(t, repo, "a.txt", "alpha line\n")
	writeFixture(t, repo, "b.txt", "beta line\n")
	gitFixture(t, repo, "add", "a.txt", "b.txt")
	gitFixture(t, repo, "commit", "-m", "Add a and b")
	newer := gitFixture(t, repo, "rev-parse", "HEAD")

	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	logPath := filepath.Join(shim, "git.log")
	t.Setenv("GROVE_TEST_GIT", git)
	t.Setenv("GROVE_TEST_GIT_LOG", logPath)
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$GROVE_TEST_GIT_LOG"
exec "$GROVE_TEST_GIT" "$@"
`
	if err := os.WriteFile(filepath.Join(shim, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))

	countGitCalls := func() int {
		t.Helper()
		raw, err := os.ReadFile(logPath)
		if errors.Is(err, os.ErrNotExist) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(raw), "\n")
	}

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	h.await(t, "initial commit and first file diff loaded", func(vm views.ViewModel) bool {
		return !vm.BranchesLoading && !vm.TagsLoading && vm.SelectedCommitHash == newer &&
			len(vm.CommitFiles) == 2 && vm.SelectedFilePath == "a.txt" &&
			!vm.DiffLoading && !vm.DiffEnhancing && vm.CurrentDiff != nil && vm.CurrentDiff.Path == "a.txt"
	})

	// Wait for idle 100ms prefetch to warm b.txt in diffCache.
	keyB := makeDiffCacheKey(repo, newer, "", "b.txt", false, "", nil, false, false)
	deadline := time.Now().Add(4 * time.Second)
	for {
		h.mu.Lock()
		cachedB := h.hasCachedDiffLocked(keyB)
		h.mu.Unlock()
		if cachedB {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("idle prefetch did not cache next commit file diff (b.txt)")
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Switching A -> B -> A hits diffCache synchronously with zero new git subprocesses.
	callsBeforeSwitch := countGitCalls()
	h.act.SelectCommitFile("b.txt")
	if vm := h.Snapshot(); vm.DiffLoading || vm.CurrentDiff == nil || vm.CurrentDiff.Path != "b.txt" || !strings.Contains(vm.CurrentDiff.Raw, "+beta line") {
		t.Fatalf("A->B did not hit diffCache synchronously: loading=%v diff=%+v", vm.DiffLoading, vm.CurrentDiff)
	}
	h.act.SelectCommitFile("a.txt")
	if vm := h.Snapshot(); vm.DiffLoading || vm.CurrentDiff == nil || vm.CurrentDiff.Path != "a.txt" || !strings.Contains(vm.CurrentDiff.Raw, "+alpha line") {
		t.Fatalf("B->A did not hit diffCache synchronously: loading=%v diff=%+v", vm.DiffLoading, vm.CurrentDiff)
	}
	if callsAfterSwitch := countGitCalls(); callsAfterSwitch != callsBeforeSwitch {
		t.Fatalf("A->B->A diffCache hits spawned %d git calls, want 0", callsAfterSwitch-callsBeforeSwitch)
	}

	// Since b.txt is already cached, the next idle prefetch warms older commit's file list into commitFilesCache.
	deadline = time.Now().Add(4 * time.Second)
	for {
		h.mu.Lock()
		cachedOlder := h.hasCachedCommitFilesLocked(repo, older)
		h.mu.Unlock()
		if cachedOlder {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("idle prefetch did not cache next commit's file list")
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Selecting the prefetched older commit resolves its CommitFiles synchronously without loading.
	h.act.SelectCommit(older)
	if vm := h.Snapshot(); vm.CommitFilesLoading || len(vm.CommitFiles) != 1 || vm.CommitFiles[0].Path != "code.go" {
		t.Fatalf("prefetched commit did not hydrate CommitFiles immediately: loading=%v files=%+v", vm.CommitFilesLoading, vm.CommitFiles)
	}

	// Verify bounded diffCache LRU eviction (16-entry cap & 16 MiB byte budget).
	h.mu.Lock()
	h.clearDiffCacheLocked()
	for i := range 17 {
		k := makeDiffCacheKey(repo, newer, "", fmt.Sprintf("f%02d.go", i), false, "", nil, false, false)
		h.cacheDiffLocked(k, &model.FileDiff{Path: k.Path, Raw: "diff"})
	}
	if h.diffCache.Len() != app.DiffCacheMaxEntries {
		h.mu.Unlock()
		t.Fatalf("diffCache len = %d, want %d", h.diffCache.Len(), app.DiffCacheMaxEntries)
	}
	if h.hasCachedDiffLocked(makeDiffCacheKey(repo, newer, "", "f00.go", false, "", nil, false, false)) {
		h.mu.Unlock()
		t.Fatal("diffCache did not evict oldest entry past 16-entry cap")
	}
	bigKey := makeDiffCacheKey(repo, newer, "", "big.txt", false, "", nil, false, false)
	h.cacheDiffLocked(bigKey, &model.FileDiff{Path: "big.txt", Raw: strings.Repeat("x", 10<<20)})
	bigKey2 := makeDiffCacheKey(repo, newer, "", "big2.txt", false, "", nil, false, false)
	h.cacheDiffLocked(bigKey2, &model.FileDiff{Path: "big2.txt", Raw: strings.Repeat("y", 10<<20)})
	if h.hasCachedDiffLocked(bigKey) || !h.hasCachedDiffLocked(bigKey2) || h.diffCache.Bytes() > app.DiffCacheMaxBytes {
		h.mu.Unlock()
		t.Fatalf("diffCache byte budget failed: has1=%v has2=%v bytes=%d", h.hasCachedDiffLocked(bigKey), h.hasCachedDiffLocked(bigKey2), h.diffCache.Bytes())
	}
	h.mu.Unlock()

	// Verify hydrateTargetLocked selects default history commit synchronously on returning to cached repo.
	second := initRepo(t, root, "second")
	h.scan(t, 2)
	h.act.SelectRepo(second)
	h.await(t, "select second repo", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == second && len(vm.Commits) == 1
	})
	h.act.SelectRepo(repo)
	h.await(t, "cache first repo", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == repo && vm.SelectedCommitHash == newer && len(vm.CommitFiles) == 2
	})
	h.act.SelectRepo(second)
	h.await(t, "return to second repo", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == second && len(vm.Commits) == 1
	})
	h.change(func() {
		h.setTargetLocked(h.repoLocked(repo), repo)
		if h.vm.SelectedCommitHash != newer || len(h.vm.CommitFiles) != 2 {
			t.Errorf("hydrateTargetLocked did not select default commit and hydrate commit files: commit=%q files=%d",
				h.vm.SelectedCommitHash, len(h.vm.CommitFiles))
		}
	})

	// Verify app.RebuildServices rebuilds Branch, GitFlow, and LFS on concurrency change.
	oldSvc := h.services.Load()
	nextCfg := h.Snapshot().Config.Clone()
	nextCfg.ScanConcurrency++
	rebuilt, _ := app.RebuildServices(oldSvc, h.Snapshot().Config, &nextCfg, h.bus)
	defer rebuilt.CloseReplaced(oldSvc)
	if rebuilt.Branch == oldSvc.Branch || rebuilt.GitFlow == oldSvc.GitFlow || rebuilt.LFS == oldSvc.LFS {
		t.Fatal("app.RebuildServices did not rebuild Branch/GitFlow/LFS on concurrency change")
	}
}

func TestDeleteBranchWithRemote(t *testing.T) {
	root := testRoot(t)
	remote := filepath.Join(t.TempDir(), "origin.git")
	gitFixture(t, root, "init", "--bare", "--initial-branch=main", remote)
	repo := initRepo(t, root, "remote-delete")
	gitFixture(t, repo, "remote", "add", "origin", remote)
	gitFixture(t, repo, "push", "-u", "origin", "main")
	gitFixture(t, repo, "switch", "-c", "feat/cleanup")
	gitFixture(t, repo, "push", "-u", "origin", "feat/cleanup")
	gitFixture(t, repo, "switch", "main")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	settled := func(vm views.ViewModel) bool { return !vm.BranchesLoading && vm.BusyMessage == "" }
	vm := h.await(t, "branches loaded", func(vm views.ViewModel) bool {
		return settled(vm) && slices.ContainsFunc(vm.Branches, func(b model.BranchInfo) bool {
			return !b.IsRemote && b.Name == "feat/cleanup"
		})
	})
	idx := slices.IndexFunc(vm.Branches, func(b model.BranchInfo) bool { return !b.IsRemote && b.Name == "feat/cleanup" })
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionDeleteBranch, Target: vm.Branches[idx], Base: vm.Branches[idx].FullRef})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{DeleteRemote: true})
	h.await(t, "local and remote branch deleted", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == "Deleted local and remote branch." &&
			!slices.ContainsFunc(vm.Branches, func(b model.BranchInfo) bool { return b.Name == "feat/cleanup" || b.Name == "origin/feat/cleanup" })
	})
	if got := gitFixture(t, remote, "for-each-ref", "--format=%(refname:short)", "refs/heads/feat/cleanup"); got != "" {
		t.Fatalf("remote branch survived GUI delete: %q", got)
	}
}

func attachBareRemote(t *testing.T, repoDir string) string {
	t.Helper()
	remote := filepath.Join(t.TempDir(), "origin.git")
	gitFixture(t, repoDir, "init", "--bare", "--initial-branch=main", remote)
	gitFixture(t, repoDir, "remote", "add", "origin", remote)
	gitFixture(t, repoDir, "push", "-u", "origin", "main")
	return remote
}

func TestSidebarHideUnhideAndBatchSkipsHidden(t *testing.T) {
	root := testRoot(t)
	keep := initRepo(t, filepath.Join(root, "alpha"), "keep")
	hideMe := initRepo(t, filepath.Join(root, "alpha"), "hide-me")
	dirRepo := initRepo(t, filepath.Join(root, "beta"), "dir-repo")
	for _, r := range []string{keep, hideMe, dirRepo} {
		attachBareRemote(t, r)
	}

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 3)

	// Select hideMe, then hide it -> selection clears, removed from Groups/Hosts/TotalRepos, added to HiddenEntries.
	h.act.SelectRepo(hideMe)
	h.await(t, "select hideMe", func(vm views.ViewModel) bool { return vm.SelectedRepoPath == hideMe })

	h.act.HideRepo(app.LocalHostID, hideMe)
	vm := h.await(t, "hideMe hidden", func(vm views.ViewModel) bool {
		return vm.TotalRepos == 2 && vm.SelectedRepoPath == "" && len(vm.HiddenEntries) == 1
	})
	if repoIn(vm, hideMe) != nil {
		t.Fatalf("hidden repo %q still present in Groups", hideMe)
	}
	if len(vm.Hosts) == 0 || vm.Hosts[0].RepoCount != 2 {
		t.Fatalf("local HostSection.RepoCount = %+v, want 2", vm.Hosts)
	}
	if vm.HiddenEntries[0].IsDir || vm.HiddenEntries[0].Value != hideMe {
		t.Fatalf("unexpected HiddenEntries after HideRepo: %+v", vm.HiddenEntries)
	}

	// Hide group "beta" -> dirRepo removed too.
	h.act.HideDir(app.LocalHostID, "beta")
	vm = h.await(t, "beta dir hidden", func(vm views.ViewModel) bool {
		return vm.TotalRepos == 1 && len(vm.HiddenEntries) == 2
	})
	if repoIn(vm, dirRepo) != nil || repoIn(vm, keep) == nil {
		t.Fatalf("unexpected visible repos after HideDir: %v", visiblePaths(vm))
	}

	// BatchFetch("") must strictly skip hidden repos and hidden dirs.
	h.act.BatchFetch("")
	vm = h.await(t, "batch fetch visible only", func(vm views.ViewModel) bool {
		return !vm.BatchRunning && vm.LastBatch != nil && vm.LastBatch.Operation == "fetch"
	})
	if len(vm.LastBatch.Items) != 1 || vm.LastBatch.Items[0].RepoPath != keep {
		t.Fatalf("BatchFetch items = %+v, want only %q", vm.LastBatch.Items, keep)
	}

	// Verify persistence to config.toml.
	h.mu.Lock()
	h.flushSettingsLocked()
	cfgPath := h.cfgPath
	h.mu.Unlock()
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if !slices.Contains(loaded.Groups.HiddenRepos, hideMe) || !slices.Contains(loaded.Groups.HiddenDirs, "beta") {
		t.Fatalf("persisted hidden lists mismatch: repos=%v dirs=%v", loaded.Groups.HiddenRepos, loaded.Groups.HiddenDirs)
	}

	// Unhide both entries -> local rescan restores all 3 repos.
	entries := slices.Clone(vm.HiddenEntries)
	for _, entry := range entries {
		h.act.UnhideEntry(entry)
	}
	vm = h.await(t, "all local repos restored after unhide", func(vm views.ViewModel) bool {
		return !vm.Scanning && vm.TotalRepos == 3 && len(vm.HiddenEntries) == 0
	})
	if repoIn(vm, hideMe) == nil || repoIn(vm, dirRepo) == nil {
		t.Fatalf("unhidden repos missing from Groups: %v", visiblePaths(vm))
	}
}

func TestSidebarPinRepoSortAndCollapsePersistence(t *testing.T) {
	root := testRoot(t)
	cleanA := initRepo(t, filepath.Join(root, "alpha"), "clean-a")
	dirtyA := initRepo(t, filepath.Join(root, "alpha"), "dirty-a")
	cleanB := initRepo(t, filepath.Join(root, "beta"), "clean-b")
	writeFixture(t, dirtyA, "dirty.txt", "modified\n")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 3)

	// Pin cleanA then dirtyA; verify PinnedRepos respects Filter and SearchQuery.
	h.act.TogglePinRepo(app.LocalHostID, cleanA)
	h.act.TogglePinRepo(app.LocalHostID, dirtyA)
	vm := h.await(t, "two pinned repos", func(vm views.ViewModel) bool { return len(vm.PinnedRepos) == 2 })
	if vm.PinnedRepos[0].Repo.Path != cleanA || vm.PinnedRepos[1].Repo.Path != dirtyA {
		t.Fatalf("unexpected PinnedRepos order in group sort: %+v", vm.PinnedRepos)
	}

	h.act.SetFilter(views.FilterDirty)
	vm = h.Snapshot()
	if len(vm.PinnedRepos) != 1 || vm.PinnedRepos[0].Repo.Path != dirtyA {
		t.Fatalf("PinnedRepos under FilterDirty = %+v, want only dirtyA", vm.PinnedRepos)
	}
	h.act.SetFilter(views.FilterAll)
	h.act.SetSearch("clean-a")
	vm = h.Snapshot()
	if len(vm.PinnedRepos) != 1 || vm.PinnedRepos[0].Repo.Path != cleanA {
		t.Fatalf("PinnedRepos under SearchQuery = %+v, want only cleanA", vm.PinnedRepos)
	}
	h.act.SetSearch("")

	// Switch to active sort -> dirtyA sorts first in both Groups and PinnedRepos.
	h.act.SetRepoSort(config.RepoSortActive)
	vm = h.Snapshot()
	if vm.RepoSort != config.RepoSortActive {
		t.Fatalf("RepoSort = %q, want %q", vm.RepoSort, config.RepoSortActive)
	}
	if len(vm.Groups) < 2 || vm.Groups[0].Name != "alpha" || vm.Groups[0].Repos[0].Path != dirtyA {
		t.Fatalf("Groups under active sort = %+v, want alpha with dirtyA first", vm.Groups)
	}
	if len(vm.PinnedRepos) != 2 || vm.PinnedRepos[0].Repo.Path != dirtyA {
		t.Fatalf("PinnedRepos under active sort = %+v, want dirtyA first", vm.PinnedRepos)
	}

	// CollapseAllSidebar collapses all visible groups and clears ExpandedRepos.
	h.act.ToggleRepoExpand(cleanB)
	h.act.CollapseAllSidebar()
	vm = h.Snapshot()
	if !vm.CollapsedGroups["alpha"] || !vm.CollapsedGroups["beta"] || len(vm.ExpandedRepos) != 0 {
		t.Fatalf("CollapseAllSidebar state: collapsed=%v expanded=%v", vm.CollapsedGroups, vm.ExpandedRepos)
	}

	// ExpandAllSidebar clears CollapsedHosts and CollapsedGroups.
	h.act.ToggleHost(app.LocalHostID)
	if !h.Snapshot().CollapsedHosts[app.LocalHostID] {
		t.Fatal("ToggleHost did not collapse local host")
	}
	h.act.ExpandAllSidebar()
	vm = h.Snapshot()
	if len(vm.CollapsedHosts) != 0 || len(vm.CollapsedGroups) != 0 {
		t.Fatalf("ExpandAllSidebar did not clear collapse maps: hosts=%v groups=%v", vm.CollapsedHosts, vm.CollapsedGroups)
	}

	// Collapse specific host & group, flush to config.toml, and reload in a fresh Controller.
	h.act.ToggleHost(app.LocalHostID)
	h.act.ToggleGroup("beta")
	h.mu.Lock()
	h.flushSettingsLocked()
	cfgPath := h.cfgPath
	h.mu.Unlock()

	reloadedCfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if reloadedCfg.UI.RepoSort != config.RepoSortActive {
		t.Fatalf("reloaded ui.repo_sort = %q, want %q", reloadedCfg.UI.RepoSort, config.RepoSortActive)
	}
	if !slices.Contains(reloadedCfg.Groups.CollapsedHosts, app.LocalHostID) || !slices.Contains(reloadedCfg.Groups.CollapsedGroups, "beta") {
		t.Fatalf("reloaded collapse config = hosts:%v groups:%v", reloadedCfg.Groups.CollapsedHosts, reloadedCfg.Groups.CollapsedGroups)
	}

	bus2 := eventbus.New()
	svcs2 := app.NewServices(reloadedCfg, bus2)
	ctrl2 := newControllerWithServices(reloadedCfg, bus2, svcs2, cfgPath, nil, nil)
	defer ctrl2.Close()

	vm2 := ctrl2.Snapshot()
	if vm2.RepoSort != config.RepoSortActive || !vm2.CollapsedHosts[app.LocalHostID] || !vm2.CollapsedGroups["beta"] {
		t.Fatalf("reloaded Controller did not hydrate sort/collapse state: sort=%q hosts=%v groups=%v",
			vm2.RepoSort, vm2.CollapsedHosts, vm2.CollapsedGroups)
	}
}

func TestMergeDialogStrategiesAndRememberedDialogDefaults(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "merge-defaults")
	base := gitFixture(t, repo, "rev-parse", "HEAD")

	// Linear branch for --no-ff vs default merge.
	gitFixture(t, repo, "switch", "-c", "feature-linear")
	writeFixture(t, repo, "linear.txt", "linear\n")
	gitFixture(t, repo, "add", "linear.txt")
	gitFixture(t, repo, "commit", "-m", "Linear feature")

	// Diverged branch for --ff-only error handling.
	gitFixture(t, repo, "switch", "-c", "diverged", base)
	writeFixture(t, repo, "diverged.txt", "diverged\n")
	gitFixture(t, repo, "add", "diverged.txt")
	gitFixture(t, repo, "commit", "-m", "Diverged commit")

	// Conflicting branch for conflict dialog close + banner handoff.
	gitFixture(t, repo, "switch", "-c", "conflict", base)
	writeFixture(t, repo, "code.go", "package sample\nconst value = 99\n")
	gitFixture(t, repo, "commit", "-am", "Conflict branch change")

	gitFixture(t, repo, "switch", "main")
	writeFixture(t, repo, "code.go", "package sample\nconst value = 42\n")
	gitFixture(t, repo, "commit", "-am", "Main change")
	gitFixture(t, repo, "branch", "target-linear", base)

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	settled := func(vm views.ViewModel) bool { return !vm.SyncRunning && !vm.BranchesLoading && vm.BusyMessage == "" }
	h.await(t, "loaded repo", settled)

	local := func(name string) model.BranchInfo {
		return model.BranchInfo{Name: name, FullRef: "refs/heads/" + name}
	}

	// 1. Submit ActionMerge with MergeNoFF into non-current linear branch -> creates 2-parent merge commit and remembers MergeNoFF.
	h.act.OpenActionDialog(views.ActionDialog{
		Kind:   views.ActionMerge,
		Source: local("feature-linear"),
		Target: local("target-linear"),
	})
	id := h.Snapshot().ActionDialog.ID
	h.act.SubmitActionDialog(id, views.ActionInput{MergeStrategy: model.MergeNoFF})
	h.await(t, "no-ff merge complete", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == "Merge complete."
	})
	if got := strings.Fields(gitFixture(t, repo, "show", "-s", "--format=%P", "target-linear")); len(got) != 2 {
		t.Fatalf("no-ff merge parents = %v, want 2", got)
	}
	if got := h.Snapshot().MergeStrategy; got != model.MergeNoFF {
		t.Fatalf("vm.MergeStrategy = %q, want %q", got, model.MergeNoFF)
	}

	// 2. Submit ActionMerge with MergeFFOnly on diverged branch -> keeps modal open with error so user can pick another strategy.
	h.act.OpenActionDialog(views.ActionDialog{
		Kind:   views.ActionMerge,
		Source: local("diverged"),
		Target: local("main"),
	})
	id = h.Snapshot().ActionDialog.ID
	h.await(t, "diverged merge conflict check clean", func(vm views.ViewModel) bool {
		return vm.ActionDialog != nil && vm.ActionDialog.ID == id && !vm.ActionDialog.ConflictCheckLoading &&
			vm.ActionDialog.ConflictCheck != nil && vm.ActionDialog.ConflictCheck.Status == model.ConflictCheckClean && !vm.ActionDialog.ConflictCheck.CanFastForward
	})
	h.act.SubmitActionDialog(id, views.ActionInput{MergeStrategy: model.MergeFFOnly})
	h.await(t, "ff-only diverged error", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog != nil && vm.ActionDialog.ID == id && vm.ActionDialog.Error != ""
	})
	h.act.CloseActionDialog()

	// 3. Submit ActionMerge with conflict -> preflight detects code.go conflict, then submit closes dialog and surfaces OperationState conflict.
	h.act.OpenActionDialog(views.ActionDialog{
		Kind:   views.ActionMerge,
		Source: local("conflict"),
		Target: local("main"),
	})
	id = h.Snapshot().ActionDialog.ID
	h.await(t, "conflict merge preflight detects code.go", func(vm views.ViewModel) bool {
		return vm.ActionDialog != nil && vm.ActionDialog.ID == id && !vm.ActionDialog.ConflictCheckLoading &&
			vm.ActionDialog.ConflictCheck != nil && vm.ActionDialog.ConflictCheck.Status == model.ConflictCheckConflict &&
			slices.Contains(vm.ActionDialog.ConflictCheck.ConflictFiles, "code.go")
	})
	h.act.SubmitActionDialog(id, views.ActionInput{MergeStrategy: model.MergeNoFF})
	h.await(t, "merge conflict closes dialog", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.OperationState.InProgress && vm.OperationState.HasConflicts && vm.OperationState.Kind == model.OpMerge
	})
	h.act.AbortOperation()
	h.await(t, "abort merge", func(vm views.ViewModel) bool { return settled(vm) && !vm.OperationState.InProgress })

	// 3b. Open ActionRebase -> preflight detects clean diverged rebase and submits cleanly.
	h.act.OpenActionDialog(views.ActionDialog{
		Kind:   views.ActionRebase,
		Source: local("diverged"),
		Target: local("main"),
	})
	id = h.Snapshot().ActionDialog.ID
	h.await(t, "rebase preflight clean", func(vm views.ViewModel) bool {
		return vm.ActionDialog != nil && vm.ActionDialog.ID == id && !vm.ActionDialog.ConflictCheckLoading &&
			vm.ActionDialog.ConflictCheck != nil && vm.ActionDialog.ConflictCheck.Status == model.ConflictCheckClean &&
			vm.ActionDialog.ConflictCheck.CommitCount == 1
	})
	h.act.SubmitActionDialog(id, views.ActionInput{})
	h.await(t, "rebase complete", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == "Rebase complete."
	})
	gitFixture(t, repo, "switch", "main")
	h.act.SelectRepo(repo)
	h.await(t, "back on main", settled)

	// 4. Remember NewBranch (checkout=false), SaveStash (untracked=true), CreateTag (push=true), and Settings SetMergeStrategy.
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionNewBranch, Base: "HEAD"})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{Text: "no-checkout", Option: false})
	h.await(t, "created branch without checkout", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == "Created branch."
	})

	writeFixture(t, repo, "untracked.txt", "temp\n")
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionSaveStash})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{Text: "wip", Option: true})
	h.await(t, "saved stash with untracked", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == "Saved stash."
	})

	// CreateTag with push=true remembers CreateTagPush even when repo has no remote configured (push warns after local tag succeeds).
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionCreateTag, Base: "HEAD"})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{Text: "v0.1.0-remember", Option: true})
	h.await(t, "created tag with push option remembered", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil
	})

	h.act.SetMergeStrategy(model.MergeNoFF)

	// 5. Branch literally named "refs/heads/topic" must not be double-stripped to "topic".
	gitFixture(t, repo, "branch", "topic", base)
	gitFixture(t, repo, "branch", "refs/heads/topic", base)
	nestedTarget := model.BranchInfo{Name: "refs/heads/topic", FullRef: "refs/heads/refs/heads/topic"}
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionMerge, Source: local("feature-linear"), Target: nestedTarget})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{MergeStrategy: model.MergeFFOnly})
	h.await(t, "ff-only into refs/heads/topic", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == "Fast-forward complete."
	})
	featureTip := gitFixture(t, repo, "rev-parse", "refs/heads/feature-linear")
	if got := gitFixture(t, repo, "rev-parse", "refs/heads/refs/heads/topic"); got != featureTip {
		t.Fatalf("refs/heads/refs/heads/topic = %s, want %s", got, featureTip)
	}
	if got := gitFixture(t, repo, "rev-parse", "refs/heads/topic"); got != base {
		t.Fatalf("plain topic branch mutated to %s, want %s", got, base)
	}
	// Reset nested branch back to base and verify MergeNoFF also targets refs/heads/refs/heads/topic.
	gitFixture(t, repo, "branch", "-f", "refs/heads/topic", base)
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionMerge, Source: local("feature-linear"), Target: nestedTarget})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{MergeStrategy: model.MergeNoFF})
	h.await(t, "no-ff into refs/heads/topic", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == "Merge complete."
	})
	if got := strings.Fields(gitFixture(t, repo, "show", "-s", "--format=%P", "refs/heads/refs/heads/topic")); len(got) != 2 {
		t.Fatalf("no-ff merge into refs/heads/topic parents = %v, want 2", got)
	}
	if got := gitFixture(t, repo, "rev-parse", "refs/heads/topic"); got != base {
		t.Fatalf("plain topic branch mutated by no-ff to %s, want %s", got, base)
	}

	// 6. CreateWorktree(newBranch=false) and GitFlowFinish (feature keeps CreateTag, release updates both) persist across restart.
	gitFixture(t, repo, "switch", "main")
	h.act.OpenCreateWorktreeModal()
	wtPath := filepath.Join(t.TempDir(), "wt-existing")
	h.act.CreateWorktree("no-checkout", "", wtPath, false)
	h.await(t, "created worktree from existing branch", func(vm views.ViewModel) bool {
		return settled(vm) && !vm.WorktreeModalOpen && vm.Toast != nil && vm.Toast.Text == "Worktree created."
	})

	flowCfg := model.GitFlowConfig{ProductionBranch: "main", DevelopBranch: "develop", FeaturePrefix: "feature/", ReleasePrefix: "release/", HotfixPrefix: "hotfix/", TagPrefix: "v"}
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionGitFlowInit})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{FlowConfig: flowCfg})
	h.await(t, "git flow initialized", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.GitFlow.Initialized
	})
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionGitFlowStart, FlowKind: model.FlowFeature})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{Text: "keep-tag"})
	h.await(t, "started feature", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.SelectedRepo.Branch == "feature/keep-tag"
	})
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionGitFlowFinish, FlowKind: model.FlowFeature, FlowName: "keep-tag", Target: local("feature/keep-tag")})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{Option: false, CreateTag: false})
	h.await(t, "finished feature without deleting branch", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.SelectedRepo.Branch == "develop"
	})
	if !h.Snapshot().Config.UI.GitFlowFinishCreateTag {
		t.Fatal("finishing a feature branch must not overwrite GitFlowFinishCreateTag")
	}
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionGitFlowStart, FlowKind: model.FlowRelease})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{Text: "1.0.0"})
	h.await(t, "started release", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.SelectedRepo.Branch == "release/1.0.0"
	})
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionGitFlowFinish, FlowKind: model.FlowRelease, FlowName: "1.0.0", Target: local("release/1.0.0")})
	h.act.SubmitActionDialog(h.Snapshot().ActionDialog.ID, views.ActionInput{Option: false, CreateTag: false})
	h.await(t, "finished release without deleting or tagging", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.SelectedRepo.Branch == "develop"
	})

	h.mu.Lock()
	h.flushSettingsLocked()
	cfgPath := h.cfgPath
	h.mu.Unlock()

	saved, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if saved.UI.MergeStrategy != "no_ff" || saved.UI.NewBranchCheckout || !saved.UI.SaveStashIncludeUntracked ||
		!saved.UI.CreateTagPush || saved.UI.CreateWorktreeNewBranch || saved.UI.GitFlowFinishDeleteBranch || saved.UI.GitFlowFinishCreateTag {
		t.Fatalf("persisted remembered defaults = %+v", saved.UI)
	}

	// Verify fresh Controller restart hydrates all remembered preferences.
	bus2 := eventbus.New()
	svcs2 := app.NewServices(saved, bus2)
	ctrl2 := newControllerWithServices(saved, bus2, svcs2, cfgPath, nil, nil)
	defer ctrl2.Close()
	vm2 := ctrl2.Snapshot()
	if vm2.MergeStrategy != model.MergeNoFF || vm2.Config.UI != saved.UI {
		t.Fatalf("restarted controller did not hydrate defaults: merge=%q ui=%+v", vm2.MergeStrategy, vm2.Config.UI)
	}
}

func TestCreateTagModalLiveRememberAndToggleOff(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "tag-remember")
	bare := filepath.Join(t.TempDir(), "origin.git")
	gitFixture(t, root, "init", "--bare", bare)
	gitFixture(t, repo, "remote", "add", "origin", bare)
	gitFixture(t, repo, "push", "-u", "origin", "HEAD")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectRepo(repo)
	settled := func(vm views.ViewModel) bool { return !vm.SyncRunning && !vm.BranchesLoading && vm.BusyMessage == "" }
	h.await(t, "loaded repo", settled)

	initial := h.RenderSnapshot()
	snap := ui.NewSignal(&initial)
	splits := views.NewSplitStateFor(initial.Config.UI)
	syncSnap := func() {
		cur := h.RenderSnapshot()
		snap.Set(&cur)
	}
	tester := ui.NewTester(func() {
		views.LiveRoot(snap, h.act, splits)
	}, 1280, 720)
	tester.Frame()

	// 1. Check Push tag, submit Create & Push -> persists CreateTagPush=true and restores on reopen.
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionCreateTag, Base: "HEAD"})
	syncSnap()
	tester.Frame()
	if tester.Checked("Push tag to origin") || tester.HasText("Create & Push") {
		t.Fatal("initial CreateTagModal should start unchecked")
	}
	if err := tester.Click("Tag name"); err != nil {
		t.Fatalf("click Tag name: %v", err)
	}
	tester.Type("v0.0.1")
	if err := tester.Click("Push tag to origin"); err != nil {
		t.Fatalf("click Push tag to origin: %v", err)
	}
	tester.Frame()
	if err := tester.Click("Create & Push"); err != nil {
		t.Fatalf("click Create & Push: %v", err)
	}
	h.await(t, "created and pushed tag", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == "Created and pushed tag."
	})
	h.mu.Lock()
	h.flushSettingsLocked()
	h.mu.Unlock()
	if saved, err := config.Load(h.cfgPath); err != nil || !saved.UI.CreateTagPush {
		t.Fatalf("config after Create & Push = %+v, %v; want CreateTagPush=true", saved, err)
	}

	// 2. Reopen -> pre-checked; uncheck and submit Create Tag -> persists CreateTagPush=false.
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionCreateTag, Base: "HEAD"})
	syncSnap()
	tester.Frame()
	if !tester.Checked("Push tag to origin") || !tester.HasText("Create & Push") {
		t.Fatal("reopened CreateTagModal did not restore Push tag=true")
	}
	if err := tester.Click("Tag name"); err != nil {
		t.Fatalf("click Tag name: %v", err)
	}
	tester.Type("v0.0.2")
	if err := tester.Click("Push tag to origin"); err != nil {
		t.Fatalf("uncheck Push tag to origin: %v", err)
	}
	tester.Frame()
	if err := tester.Click("Create Tag"); err != nil {
		t.Fatalf("click Create Tag: %v", err)
	}
	h.await(t, "created local tag", func(vm views.ViewModel) bool {
		return settled(vm) && vm.ActionDialog == nil && vm.Toast != nil && vm.Toast.Text == "Created tag."
	})
	h.mu.Lock()
	h.flushSettingsLocked()
	h.mu.Unlock()
	if saved, err := config.Load(h.cfgPath); err != nil || saved.UI.CreateTagPush {
		t.Fatalf("config after Create Tag = %+v, %v; want CreateTagPush=false", saved, err)
	}

	// 3. Reopen -> unchecked again.
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionCreateTag, Base: "HEAD"})
	syncSnap()
	tester.Frame()
	if tester.Checked("Push tag to origin") || tester.HasText("Create & Push") {
		t.Fatal("reopened CreateTagModal did not restore Push tag=false")
	}
}

func TestConflictAutostashResolveSkipAndLinkedWorktree(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "conflict-flow")
	writeFixture(t, repo, "file.txt", "base\n")
	gitFixture(t, repo, "add", "file.txt")
	gitFixture(t, repo, "commit", "-m", "Add file.txt")

	h := v6Controller(t, root, repo, 1)
	settled := func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && !vm.BranchesLoading && !vm.DiffLoading
	}

	// 1. Stash apply conflict (!InProgress && HasConflicts): switches to TabChanges,
	// selects the conflicted file, exposes OpConflict badge, and ResolveConflict clears it.
	writeFixture(t, repo, "file.txt", "stash\n")
	gitFixture(t, repo, "stash", "push", "-m", "wip")
	writeFixture(t, repo, "file.txt", "main\n")
	gitFixture(t, repo, "commit", "-am", "Main change")
	h.act.SetMiddleTab(views.TabHistory)
	h.OnWindowFocus()
	h.await(t, "stash loaded on history tab", func(vm views.ViewModel) bool {
		return settled(vm) && vm.MiddleTab == views.TabHistory && len(vm.Stashes) == 1
	})
	h.act.ApplyStash(h.Snapshot().Stashes[0])
	h.await(t, "stash apply conflict revealed", func(vm views.ViewModel) bool {
		return settled(vm) && !vm.OperationState.InProgress && vm.OperationState.HasConflicts &&
			slices.Equal(vm.OperationState.ConflictFiles, []string{"file.txt"}) &&
			vm.MiddleTab == views.TabChanges &&
			vm.SelectedFilePath == "file.txt" &&
			vm.RepoOperations[repo] == model.OpConflict
	})
	h.act.ResolveConflict("file.txt", model.ConflictTheirs)
	h.await(t, "stash apply conflict resolved", func(vm views.ViewModel) bool {
		return settled(vm) && !vm.OperationState.HasConflicts && vm.RepoOperations[repo] == ""
	})
	gitFixture(t, repo, "commit", "-m", "Resolved stash")

	// 2. Rebase conflict: auto-reveals in TabChanges and SkipOperation completes rebase.
	gitFixture(t, repo, "switch", "-c", "topic")
	writeFixture(t, repo, "file.txt", "topic\n")
	gitFixture(t, repo, "commit", "-am", "Topic change")
	gitFixture(t, repo, "switch", "main")
	writeFixture(t, repo, "file.txt", "main2\n")
	gitFixture(t, repo, "commit", "-am", "Main 2")
	gitFixture(t, repo, "switch", "topic")
	h.act.SetMiddleTab(views.TabHistory)
	h.OnWindowFocus()
	h.await(t, "topic checked out", func(vm views.ViewModel) bool {
		return settled(vm) && vm.SelectedRepo != nil && vm.SelectedRepo.Branch == "topic" && vm.MiddleTab == views.TabHistory
	})
	h.act.RebaseBranch("main")
	h.await(t, "rebase conflict revealed", func(vm views.ViewModel) bool {
		return settled(vm) && vm.OperationState.InProgress && vm.OperationState.HasConflicts &&
			vm.OperationState.Kind == model.OpRebase &&
			vm.MiddleTab == views.TabChanges &&
			vm.SelectedFilePath == "file.txt"
	})
	h.act.SkipOperation()
	h.await(t, "rebase skipped cleanly", func(vm views.ViewModel) bool {
		return settled(vm) && !vm.OperationState.InProgress && !vm.OperationState.HasConflicts
	})

	// 3. Linked worktree external conflict detected on OnWindowFocus.
	gitFixture(t, repo, "switch", "main")
	wtPath := filepath.Join(testRoot(t), "wt-linked")
	gitFixture(t, repo, "worktree", "add", "-b", "wt-branch", wtPath, "main")
	writeFixture(t, wtPath, "file.txt", "wt-side\n")
	gitFixture(t, wtPath, "commit", "-am", "WT change")
	writeFixture(t, repo, "file.txt", "main3\n")
	gitFixture(t, repo, "commit", "-am", "Main 3")
	h.OnWindowFocus()
	h.await(t, "linked worktree discovered", func(vm views.ViewModel) bool {
		return vm.SelectedRepo != nil && len(vm.SelectedRepo.Worktrees) >= 2
	})
	h.act.SelectWorktree(repo, wtPath)
	h.await(t, "linked worktree selected", func(vm views.ViewModel) bool {
		return settled(vm) && vm.SelectedWorktreePath == wtPath
	})
	if _, err := gitexec.NewRunner(1).Run(t.Context(), wtPath, "merge", "main"); err == nil {
		t.Fatal("expected merge conflict in linked worktree")
	}
	h.OnWindowFocus()
	h.await(t, "linked worktree conflict detected on window focus", func(vm views.ViewModel) bool {
		return settled(vm) && vm.OperationState.InProgress && vm.OperationState.HasConflicts &&
			vm.OperationState.Kind == model.OpMerge && vm.RepoOperations[wtPath] == model.OpMerge
	})
	h.act.AbortOperation()
	h.await(t, "linked worktree merge aborted", func(vm views.ViewModel) bool {
		return settled(vm) && !vm.OperationState.InProgress && !vm.OperationState.HasConflicts
	})
}

func TestReconcileHostOperationSummariesPreservesUnscannedLinkedWorktrees(t *testing.T) {
	mainPath := "/work/repo"
	linkedWT := "/work/repo-wt1"
	removedWT := "/work/repo-wt-gone"
	scannedCleanWT := "/work/repo-wt-clean"

	c := &Controller{
		vm: views.ViewModel{
			RepoOperationSummaries: map[string]views.RepoOperationSummary{
				views.HostScopedKey(app.LocalHostID, mainPath):       {Kind: model.OpMerge, InProgress: true, HasConflicts: true, ConflictCount: 1, ConflictKnown: true},
				views.HostScopedKey(app.LocalHostID, linkedWT):       {Kind: model.OpRebase, InProgress: true, HasConflicts: true, ConflictCount: 2, ConflictKnown: true},
				views.HostScopedKey(app.LocalHostID, removedWT):      {Kind: model.OpRebase, InProgress: true, HasConflicts: true, ConflictCount: 1, ConflictKnown: true},
				views.HostScopedKey(app.LocalHostID, scannedCleanWT): {Kind: model.OpMerge, InProgress: true, HasConflicts: true, ConflictCount: 1, ConflictKnown: true},
			},
		},
	}

	// Simulate a refresh that only scanned mainPath (now clean) and scannedCleanWT (now clean),
	// while linkedWT still exists on disk and was NOT in scannedPaths, and removedWT no longer exists.
	ops := map[string]model.RepoOperationKind{}
	scanned := map[string]bool{
		mainPath:       true,
		scannedCleanWT: true,
	}
	existing := map[string]bool{
		mainPath:       true,
		linkedWT:       true,
		scannedCleanWT: true,
	}

	c.reconcileHostOperationSummariesLocked(app.LocalHostID, ops, scanned, existing)

	if got, ok := c.vm.RepoOperationSummaries[views.HostScopedKey(app.LocalHostID, linkedWT)]; !ok || got.ConflictCount != 2 || !got.ConflictKnown {
		t.Fatalf("unscanned existing linked worktree summary was falsely pruned: ok=%v got=%+v", ok, got)
	}
	if _, ok := c.vm.RepoOperationSummaries[views.HostScopedKey(app.LocalHostID, mainPath)]; ok {
		t.Fatal("scanned clean main repo summary should have been pruned")
	}
	if _, ok := c.vm.RepoOperationSummaries[views.HostScopedKey(app.LocalHostID, scannedCleanWT)]; ok {
		t.Fatal("scanned clean linked worktree summary should have been pruned")
	}
	if _, ok := c.vm.RepoOperationSummaries[views.HostScopedKey(app.LocalHostID, removedWT)]; ok {
		t.Fatal("removed linked worktree summary should have been pruned")
	}
}

func TestRefreshAllPreservesLinkedWorktreeStashApplyConflict(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "alpha")
	writeFixture(t, repo, "file.txt", "base\n")
	gitFixture(t, repo, "add", "file.txt")
	gitFixture(t, repo, "commit", "-m", "base")

	wtPath := filepath.Join(testRoot(t), "alpha-wt-stash")
	gitFixture(t, repo, "worktree", "add", "-b", "wt-stash", wtPath, "HEAD")

	// Create a real stash-apply conflict (!InProgress && HasConflicts) inside the linked worktree.
	writeFixture(t, wtPath, "file.txt", "stashed change\n")
	gitFixture(t, wtPath, "stash", "push", "-m", "wt conflict stash")
	writeFixture(t, wtPath, "file.txt", "committed change\n")
	gitFixture(t, wtPath, "commit", "-am", "wt commit")
	if _, err := gitexec.NewRunner(1).Run(t.Context(), wtPath, "stash", "apply"); err == nil {
		t.Fatal("expected stash apply conflict in linked worktree")
	}

	h := v6Controller(t, root, repo, 1)
	settled := func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && !vm.BranchesLoading && !vm.DiffLoading
	}
	h.await(t, "initial scan done", func(vm views.ViewModel) bool {
		return settled(vm) && vm.SelectedRepo != nil && len(vm.SelectedRepo.Worktrees) >= 2
	})

	// Select linked worktree so its stash conflict summary is populated, then switch back to main worktree.
	h.act.SelectWorktree(repo, wtPath)
	h.await(t, "linked worktree stash conflict loaded", func(vm views.ViewModel) bool {
		sum := vm.RepoOperationSummary(app.LocalHostID, wtPath)
		return settled(vm) && vm.SelectedWorktreePath == wtPath && !sum.InProgress && sum.HasConflicts && sum.ConflictCount == 1 && sum.ConflictKnown
	})
	h.act.SelectRepo(repo)
	h.await(t, "main worktree selected", func(vm views.ViewModel) bool {
		return settled(vm) && vm.SelectedWorktreePath == repo
	})

	// Trigger Refresh All: must NOT prune the linked worktree's !InProgress && HasConflicts stash conflict!
	h.act.RefreshAll()
	h.await(t, "refresh all settled with linked worktree stash conflict preserved", func(vm views.ViewModel) bool {
		if !settled(vm) {
			return false
		}
		sum := vm.RepoOperationSummary(app.LocalHostID, wtPath)
		return !sum.InProgress && sum.HasConflicts && sum.ConflictCount == 1 && sum.ConflictKnown &&
			vm.RepoOperations[wtPath] == model.OpConflict
	})
}

func TestRefreshAllConcurrentMergeReposNoRace(t *testing.T) {
	root := testRoot(t)
	const repoCount = 6
	repos := make([]string, 0, repoCount)
	for i := range repoCount {
		repo := initRepo(t, root, fmt.Sprintf("merge-repo-%d", i))
		writeFixture(t, repo, "shared.txt", "base\n")
		gitFixture(t, repo, "add", "shared.txt")
		gitFixture(t, repo, "commit", "-m", "base")
		gitFixture(t, repo, "checkout", "-b", "topic")
		writeFixture(t, repo, "shared.txt", "topic\n")
		gitFixture(t, repo, "commit", "-am", "topic change")
		gitFixture(t, repo, "checkout", "main")
		writeFixture(t, repo, "shared.txt", "main\n")
		gitFixture(t, repo, "commit", "-am", "main change")
		if _, err := gitexec.NewRunner(1).Run(t.Context(), repo, "merge", "topic"); err == nil {
			t.Fatalf("expected merge conflict in %s", repo)
		}
		repos = append(repos, repo)
	}

	h := v6Controller(t, root, repos[0], repoCount)
	settled := func(vm views.ViewModel) bool {
		return !vm.Scanning && vm.BusyMessage == ""
	}
	h.await(t, "initial scan done", func(vm views.ViewModel) bool {
		return settled(vm) && vm.TotalRepos == repoCount
	})

	// Run RefreshAll repeatedly to exercise concurrent OperationState reads/writes under -race.
	for range 3 {
		h.act.RefreshAll()
		h.await(t, "refresh all concurrent merge repos", func(vm views.ViewModel) bool {
			if !settled(vm) {
				return false
			}
			for _, repo := range repos {
				sum := vm.RepoOperationSummary(app.LocalHostID, repo)
				if !sum.InProgress || !sum.HasConflicts || sum.ConflictCount != 1 {
					return false
				}
			}
			return true
		})
	}
}

type blockingPushDiffService struct {
	app.DiffService
	targetRepo  string
	pushStarted chan struct{}
	releasePush chan struct{}
}

func (s *blockingPushDiffService) Push(ctx context.Context, repoPath string, opts diff.PushOptions) (string, error) {
	if repoPath == s.targetRepo {
		close(s.pushStarted)
		select {
		case <-s.releasePush:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return s.DiffService.Push(ctx, repoPath, opts)
}

func TestStageOtherRepoWhilePushInFlight(t *testing.T) {
	root := testRoot(t)
	repoA := initRepo(t, root, "repo-a")
	remoteA := filepath.Join(t.TempDir(), "origin-a.git")
	gitFixture(t, root, "init", "--bare", remoteA)
	gitFixture(t, repoA, "remote", "add", "origin", remoteA)
	gitFixture(t, repoA, "push", "-u", "origin", "main")
	writeFixture(t, repoA, "code.go", "package sample\n\nconst value = 2\n")
	gitFixture(t, repoA, "commit", "-am", "Ahead commit in A")

	repoB := initRepo(t, root, "repo-b")
	writeFixture(t, repoB, "code.go", "package sample\n\nconst value = 99\n")

	cfg := config.Default()
	cfg.Roots = []string{root}
	bus := eventbus.New()
	runner := gitexec.NewRunner(8)
	wts := worktree.NewService(runner, cfg)
	hl := highlight.NewDefault()
	changed := make(chan struct{}, 1)
	pushStarted := make(chan struct{})
	releasePush := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-releasePush:
		default:
			close(releasePush)
		}
	})
	blockingDiff := &blockingPushDiffService{
		DiffService: diff.NewService(runner, cfg, hl),
		targetRepo:  repoA,
		pushStarted: pushStarted,
		releasePush: releasePush,
	}
	c := NewController(cfg, bus, workspace.NewService(runner, cfg, bus, wts), wts,
		blockingDiff, history.NewService(runner, cfg, hl), health.NewService(runner, cfg, bus), branch.NewService(runner, bus),
		stash.NewService(runner, cfg, hl), filepath.Join(t.TempDir(), "config.toml"),
		func() {
			select {
			case changed <- struct{}{}:
			default:
			}
		}, nil)
	t.Cleanup(c.Close)
	h := &stateHarness{Controller: c, act: c.Actions(), changed: changed}
	h.scan(t, 2)

	// Start pushing repoA and wait until push is actively in flight.
	writeFixture(t, repoA, "extra.txt", "unstaged in A\n")
	h.act.SelectRepo(repoA)
	h.act.SetMiddleTab(views.TabChanges)
	h.await(t, "repoA selected with unstaged file", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == repoA && !vm.BranchesLoading &&
			slices.ContainsFunc(vm.Changes, func(f model.FileChange) bool { return f.Path == "extra.txt" && !f.Staged })
	})
	h.act.Push()
	select {
	case <-pushStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for repoA push to start")
	}

	// Same-repo staging on repoA must stay blocked while repoA is pushing.
	vmA := h.Snapshot()
	if vmA.BusyMessage != "Pushing…" || !vmA.Pushing || !vmA.SyncRunning {
		t.Fatalf("repoA should remain busy while pushing: busy=%q pushing=%v sync=%v", vmA.BusyMessage, vmA.Pushing, vmA.SyncRunning)
	}
	h.act.StageFile("extra.txt")
	if got := gitFixture(t, repoA, "diff", "--cached", "--name-only"); got != "" {
		t.Fatalf("same-repo stage should stay blocked while pushing, got staged %q", got)
	}

	// Switch to repoB while repoA is still pushing, open Local Changes, and stage code.go.
	h.act.SelectRepo(repoB)
	h.act.SetMiddleTab(views.TabChanges)
	h.await(t, "repoB unstaged change loaded", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == repoB && vm.MiddleTab == views.TabChanges &&
			slices.ContainsFunc(vm.Changes, func(f model.FileChange) bool { return f.Path == "code.go" && !f.Staged })
	})

	// UI and controller must NOT treat repoB as blocked by repoA's push, while restart blockers still see repoA.
	vmB := h.Snapshot()
	if vmB.BusyMessage != "" || vmB.Pushing || vmB.SyncRunning {
		t.Fatalf("repoB shows busy=%q pushing=%v sync=%v while only repoA is pushing", vmB.BusyMessage, vmB.Pushing, vmB.SyncRunning)
	}
	h.mu.Lock()
	blockersWhileSwitched := h.activeRestartBlockersLocked()
	h.mu.Unlock()
	if len(blockersWhileSwitched) == 0 {
		t.Fatal("expected active restart blockers while repoA push runs in background")
	}
	h.act.StageFile("code.go")

	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	staged := false
	for !staged {
		vm := h.Snapshot()
		if slices.ContainsFunc(vm.Changes, func(f model.FileChange) bool { return f.Path == "code.go" && f.Staged }) {
			staged = true
			break
		}
		select {
		case <-h.changed:
		case <-deadline.C:
			t.Fatalf("staging code.go in repoB had no effect while repoA was pushing (busy=%q, changes=%+v)", vm.BusyMessage, vm.Changes)
		}
	}

	// Switching back to repoA while push is still in flight restores repoA's busy/cancelable state.
	h.act.SelectRepo(repoA)
	h.await(t, "repoA restored pushing busy state", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == repoA && vm.BusyMessage == "Pushing…" && vm.Pushing && vm.SyncRunning
	})

	// Switch back to repoB: CancelOperation on idle repoB must NOT cancel repoA's background push.
	h.act.SelectRepo(repoB)
	h.await(t, "repoB still shows staged code.go", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == repoB && vm.BusyMessage == "" &&
			slices.ContainsFunc(vm.Changes, func(f model.FileChange) bool { return f.Path == "code.go" && f.Staged })
	})
	h.act.CancelOperation()
	h.act.SelectRepo(repoA)
	h.await(t, "repoA push still active after CancelOperation on repoB", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == repoA && vm.BusyMessage == "Pushing…" && vm.Pushing && vm.SyncRunning
	})

	// Switch back to repoB and let repoA finish in the background without disturbing repoB's staged file.
	h.act.SelectRepo(repoB)
	h.await(t, "repoB selected again before repoA finishes", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == repoB && vm.BusyMessage == ""
	})
	close(releasePush)
	h.await(t, "repoA background push completed cleanly", func(vm views.ViewModel) bool {
		h.mu.Lock()
		blockers := h.activeRestartBlockersLocked()
		h.mu.Unlock()
		return len(blockers) == 0 &&
			gitFixture(t, remoteA, "rev-parse", "refs/heads/main") == gitFixture(t, repoA, "rev-parse", "HEAD") &&
			slices.ContainsFunc(vm.Changes, func(f model.FileChange) bool { return f.Path == "code.go" && f.Staged })
	})

	// Also verify CancelOperation DOES cancel repoA's push when repoA is selected.
	writeFixture(t, repoA, "code.go", "package sample\n\nconst value = 3\n")
	gitFixture(t, repoA, "commit", "-am", "Second ahead commit in A")
	blockingDiff.pushStarted = make(chan struct{})
	blockingDiff.releasePush = make(chan struct{})
	h.act.SelectRepo(repoA)
	h.await(t, "repoA reselected for cancel check", func(vm views.ViewModel) bool {
		return vm.SelectedWorktreePath == repoA && vm.BusyMessage == ""
	})
	h.act.Push()
	select {
	case <-blockingDiff.pushStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second repoA push to start")
	}
	h.act.CancelOperation()
	h.await(t, "repoA push cancelled when selected", func(vm views.ViewModel) bool {
		return vm.BusyMessage == "" && !vm.Pushing && !vm.SyncRunning &&
			vm.Toast != nil && vm.Toast.Kind == views.ToastInfo && vm.Toast.Text == "Operation cancelled."
	})
}

func TestPushDialogWorktreeBranchTargetTagsAndForce(t *testing.T) {
	root := testRoot(t)
	repo := initRepo(t, root, "app")
	remote := filepath.Join(t.TempDir(), "origin.git")
	gitFixture(t, root, "init", "--bare", remote)
	gitFixture(t, repo, "remote", "add", "origin", remote)
	gitFixture(t, repo, "push", "-u", "origin", "main")

	linked := filepath.Join(t.TempDir(), "wt-feature")
	gitFixture(t, repo, "worktree", "add", "-b", "feature/wt", linked)
	linked, err := filepath.EvalSymlinks(linked)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, linked, "code.go", "package sample\n\nconst value = 42\n")
	gitFixture(t, linked, "commit", "-am", "Worktree commit")
	gitFixture(t, linked, "tag", "v1.2.3")

	cfg := config.Default()
	cfg.Roots = []string{root}
	h := testController(t, cfg)
	h.scan(t, 1)
	h.act.SelectWorktree(repo, linked)
	h.await(t, "worktree branches loaded", func(vm views.ViewModel) bool {
		if vm.SelectedWorktreePath != linked || vm.BranchesLoading {
			return false
		}
		for _, b := range vm.Branches {
			if !b.IsRemote && b.IsCurrent && b.Name == "feature/wt" {
				return true
			}
		}
		return false
	})

	// 1. Open Push dialog and submit with PushAllTags=true for the worktree's branch.
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionPush})
	vm := h.Snapshot()
	if vm.ActionDialog == nil || vm.ActionDialog.Kind != views.ActionPush {
		t.Fatalf("ActionDialog = %+v, want ActionPush", vm.ActionDialog)
	}
	h.act.SubmitActionDialog(vm.ActionDialog.ID, views.ActionInput{
		PushOptions: diff.PushOptions{Remote: "origin", Branch: "feature/wt", SetUpstream: true, PushAllTags: true},
	})
	h.await(t, "push dialog succeeded with tags", func(vm views.ViewModel) bool {
		return vm.ActionDialog == nil && !vm.Pushing && vm.Toast != nil && vm.Toast.Kind == views.ToastSuccess
	})
	gitFixture(t, remote, "show-ref", "--verify", "refs/heads/feature/wt")
	gitFixture(t, remote, "show-ref", "--verify", "refs/tags/v1.2.3")
	if saved, err := config.Load(h.cfgPath); err != nil || !saved.UI.PushAllTags {
		t.Fatalf("config after push with tags = %+v, %v; want PushAllTags=true", saved, err)
	}

	// 2. Amend commit on worktree: normal Push dialog closes and triggers RecoveryDialog; ForceWithLease succeeds.
	writeFixture(t, linked, "code.go", "package sample\n\nconst value = 99\n")
	gitFixture(t, linked, "commit", "-am", "Amended worktree commit", "--amend")
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionPush})
	vm = h.Snapshot()
	h.act.SubmitActionDialog(vm.ActionDialog.ID, views.ActionInput{
		PushOptions: diff.PushOptions{Remote: "origin", Branch: "feature/wt"},
	})
	h.await(t, "rejected push opens RecoveryDialog", func(vm views.ViewModel) bool {
		return vm.ActionDialog == nil && !vm.Pushing && vm.RecoveryDialog != nil &&
			vm.RecoveryDialog.Diagnosis.Kind == app.GitErrorPushRemoteAhead
	})
	h.act.CloseRecoveryDialog()
	h.act.OpenActionDialog(views.ActionDialog{Kind: views.ActionPush})
	vm = h.Snapshot()
	h.act.SubmitActionDialog(vm.ActionDialog.ID, views.ActionInput{
		PushOptions: diff.PushOptions{Remote: "origin", Branch: "feature/wt", ForceWithLease: true},
	})
	h.await(t, "force-with-lease push dialog succeeded", func(vm views.ViewModel) bool {
		return vm.ActionDialog == nil && !vm.Pushing && vm.Toast != nil && vm.Toast.Kind == views.ToastSuccess
	})
	if saved, err := config.Load(h.cfgPath); err != nil || saved.UI.PushAllTags {
		t.Fatalf("config after push without tags = %+v, %v; want PushAllTags=false", saved, err)
	}
}
