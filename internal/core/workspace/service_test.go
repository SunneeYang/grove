package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/worktree"
)

func TestDiscover(t *testing.T) {
	f := newFixture(t)
	f.cfg.MaxScanDepth = 2
	f.cfg.SkipDirs = []string{"cache"}
	f.cfg.Groups.Order = []string{"miwu", "pineapple"}
	f.cfg.Groups.HiddenRepos = []string{"hidden-name", filepath.Join(f.root, "miwu", ".", "hidden-path")}
	for _, relative := range []string{
		"miwu/zebra", "miwu/alpha", "pineapple/orchard", "beta/repo", "cache-prefix/kept", "zeta/last",
		"grove", "miwu/alpha/nested", "miwu/group/too-deep", "cache/skipped",
		"hidden-name", "miwu/hidden-path",
	} {
		f.init(relative)
	}
	main := filepath.Join(f.root, "miwu", "alpha")
	f.commit(main, "seed")
	linked := filepath.Join(f.root, "linked")
	f.git(main, "worktree", "add", "-b", "feature", "--", linked)
	f.init("linked/nested")
	alias := filepath.Join(f.parent, "alias")
	if err := os.Symlink(f.root, alias); err != nil {
		t.Fatal(err)
	}
	f.cfg.Roots = append(f.cfg.Roots, alias, filepath.Join(f.root, "miwu"), filepath.Join(f.parent, "missing"))
	// An explicitly scanned nested root has its own depth budget.
	f.cfg.Groups.HiddenRepos = append(f.cfg.Groups.HiddenRepos, "too-deep")

	got, err := f.svc.Discover(t.Context())
	want := []RepoLocation{
		{Group: "miwu", Name: "alpha", Path: main},
		{Group: "miwu", Name: "zebra", Path: filepath.Join(f.root, "miwu", "zebra")},
		{Group: "pineapple", Name: "orchard", Path: filepath.Join(f.root, "pineapple", "orchard")},
		{Group: "beta", Name: "repo", Path: filepath.Join(f.root, "beta", "repo")},
		{Group: "cache-prefix", Name: "kept", Path: filepath.Join(f.root, "cache-prefix", "kept")},
		{Group: "zeta", Name: "last", Path: filepath.Join(f.root, "zeta", "last")},
		{Group: "other", Name: "grove", Path: filepath.Join(f.root, "grove")},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Discover = %+v, %v; want %+v", got, err, want)
	}

	f.cfg.Roots = []string{f.root}
	f.cfg.Groups.HiddenRepos = nil
	got, err = f.svc.Discover(t.Context())
	if err != nil || slices.ContainsFunc(got, func(loc RepoLocation) bool { return loc.Name == "too-deep" }) {
		t.Fatalf("Discover exceeded depth 2 = %+v, %v", got, err)
	}
	f.cfg.MaxScanDepth = 3
	got, err = f.svc.Discover(t.Context())
	if err != nil || !slices.ContainsFunc(got, func(loc RepoLocation) bool { return loc.Name == "too-deep" && loc.Group == "miwu" }) {
		t.Fatalf("Discover at depth 3 = %+v, %v", got, err)
	}
	f.cfg.MaxScanDepth = 0
	f.cfg.Roots = []string{main}
	got, err = f.svc.Discover(t.Context())
	if err != nil || len(got) != 1 || got[0].Path != main || got[0].Group != "other" {
		t.Fatalf("Discover at a repository root with depth 0 = %+v, %v", got, err)
	}
}

func TestScanAllAndRefresh(t *testing.T) {
	f := newFixture(t)
	repo, remote := f.remoteRepo("miwu/play")
	peer := f.clone(remote, filepath.Join(f.parent, "peer"))
	f.commit(peer, "remote change")
	f.git(peer, "push")
	f.commit(repo, "local change")
	f.git(repo, "fetch")
	head := f.git(repo, "rev-parse", "HEAD")
	linked := filepath.Join(f.root, "play-linked")
	f.git(repo, "worktree", "add", "-b", "linked", "--", linked)
	f.write(linked, "linked-dirty", "untracked")
	f.write(repo, "new tracked", "index")
	f.git(repo, "add", "--", "new tracked")
	f.write(repo, "new tracked", "worktree")
	untrackedName := "untracked\nfile"
	if runtime.GOOS == "windows" {
		untrackedName = "untracked file"
	}
	f.write(repo, untrackedName, "untracked")
	f.init("unborn")
	broken := filepath.Join(f.root, "broken")
	if err := os.MkdirAll(filepath.Join(broken, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}

	events, unsubscribe := f.bus.Subscribe(32)
	defer unsubscribe()
	got, err := f.svc.ScanAll(t.Context())
	if err != nil || len(got) != 3 {
		t.Fatalf("ScanAll = %+v, %v", got, err)
	}
	summary := got[0]
	if summary.Path != repo || summary.ID != repo || summary.Group != "miwu" ||
		summary.HealthStatus != model.HealthOK || summary.LastError != "" || summary.ScannedAt.IsZero() ||
		summary.Branch != "main" || summary.Detached || summary.HeadSHA != head ||
		summary.StagedCount != 1 || summary.UnstagedCount != 1 || summary.UntrackedCount != 1 || summary.Ahead != 1 || summary.Behind != 1 ||
		summary.WorktreeCount != 2 || len(summary.Worktrees) != 2 || !summary.Worktrees[0].IsMain ||
		!summary.Worktrees[0].IsDirty || !summary.Worktrees[1].IsDirty || summary.Worktrees[1].Path != linked || !summary.Worktrees[1].IsMerged {
		t.Fatalf("Scan summary = %+v", summary)
	}
	if got[1].Path != broken || got[1].HealthStatus != model.HealthError || got[1].LastError == "" {
		t.Fatalf("broken repository = %+v", got[1])
	}
	if got[2].Name != "unborn" || got[2].HealthStatus != model.HealthOK || got[2].Branch != "main" || got[2].HeadSHA != "" || got[2].Worktrees[0].HeadSHA != "" {
		t.Fatalf("unborn repository = %+v", got[2])
	}
	assertEvent(t, events, model.EventScanStarted)
	for range 3 {
		e := assertEvent(t, events, model.EventRepoUpdated)
		if e.Repo == nil || e.Repo.Path != e.RepoPath {
			t.Fatalf("repo event = %+v", e)
		}
	}
	assertEvent(t, events, model.EventScanCompleted)
	got[0].Worktrees[0].Branch = "mutated scan result"
	cached := f.svc.GetCached()
	if len(cached) != 3 || cached[0].Path != repo || cached[0].Worktrees[0].Branch != "main" {
		t.Fatalf("cached summaries = %+v", cached)
	}
	cached[0].Worktrees[0].Branch = "mutated cache result"
	if got := f.svc.GetCached()[0].Worktrees[0].Branch; got != "main" {
		t.Fatalf("cached branch changed to %q", got)
	}

	f.git(repo, "reset", "--hard", "HEAD")
	if err := os.Remove(filepath.Join(repo, "untracked\nfile")); err != nil {
		t.Fatal(err)
	}
	f.git(repo, "checkout", "--detach")
	refreshed, err := f.svc.RefreshRepo(t.Context(), filepath.Join(repo, "."))
	if err != nil || refreshed.Path != repo || refreshed.Group != "miwu" || !refreshed.Detached ||
		refreshed.Branch != "" || refreshed.HeadSHA != head || refreshed.StagedCount != 0 ||
		refreshed.UnstagedCount != 0 || refreshed.UntrackedCount != 0 || refreshed.Ahead != 0 ||
		refreshed.Behind != 0 || refreshed.Worktrees[0].IsDirty || !refreshed.Worktrees[0].IsDetached {
		t.Fatalf("RefreshRepo = %+v, %v", refreshed, err)
	}
	e := assertEvent(t, events, model.EventRepoUpdated)
	if e.Repo == nil || !e.Repo.Detached || !f.svc.GetCached()[0].Detached {
		t.Fatalf("refresh was not published or cached: %+v", e)
	}
	f.cfg.Groups.HiddenRepos = []string{broken}
	if _, err := f.svc.ScanAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if cached := f.svc.GetCached(); len(cached) != 2 || cached[1].Name != "unborn" {
		t.Fatalf("cache still contains hidden repo: %+v", cached)
	}
}

func TestBatchFetchAndPullFF(t *testing.T) {
	f := newFixture(t)
	clean, remote := f.remoteRepo("clean")
	oldHead := f.git(clean, "rev-parse", "HEAD")
	dirty := f.clone(remote, filepath.Join(f.root, "dirty"))
	diverged := f.clone(remote, filepath.Join(f.root, "diverged"))
	noUpstream := f.init("no-upstream")
	f.commit(noUpstream, "local only")
	f.commit(diverged, "local change")
	f.git(diverged, "config", "pull.rebase", "true")
	f.git(clean, "config", "pull.rebase", "true")
	f.git(dirty, "config", "status.showUntrackedFiles", "no")
	f.write(dirty, "new file", "preserve me")
	peer := f.clone(remote, filepath.Join(f.parent, "peer"))
	f.git(peer, "push", "origin", "HEAD:refs/heads/gone")
	f.git(clean, "fetch")
	f.git(peer, "push", "origin", ":gone")
	f.commit(peer, "shared change")
	newHead := f.git(peer, "rev-parse", "HEAD")
	f.git(peer, "push")

	events, unsubscribe := f.bus.Subscribe(64)
	defer unsubscribe()
	fetched, err := f.svc.BatchFetch(t.Context(), []string{clean, dirty, diverged})
	if err != nil || fetched.Succeeded != 3 || fetched.Failed != 0 || fetched.Skipped != 0 {
		t.Fatalf("BatchFetch = %+v, %v", fetched, err)
	}
	if got := f.git(clean, "branch", "-r", "--list", "origin/gone"); got != "" {
		t.Fatalf("fetch did not prune the removed remote branch: %q", got)
	}
	cached := f.svc.GetCached()
	if len(cached) != 3 || cached[0].Path != clean || cached[0].Behind != 1 || cached[0].HeadSHA != oldHead {
		t.Fatalf("cache after fetch = %+v", cached)
	}
	assertBatchEvents(t, events, fetched.Operation, 3)

	pulled, err := f.svc.BatchPullFF(t.Context(), []string{clean, dirty, noUpstream, diverged, clean + "/.", filepath.Join(clean, "missing")})
	if err != nil || pulled.Succeeded != 1 || pulled.Skipped != 3 || pulled.Failed != 2 {
		t.Fatalf("BatchPullFF = %+v, %v", pulled, err)
	}
	for i, want := range map[int]string{1: "uncommitted changes", 2: "no upstream", 4: "already in the batch"} {
		if item := pulled.Items[i]; !item.Skipped || item.Error != "" || !strings.Contains(item.Output, want) {
			t.Fatalf("unexpected skip at index %d: %+v", i, item)
		}
	}
	if item := pulled.Items[3]; item.Skipped || item.Error == "" {
		t.Fatalf("diverged pull did not fail: %+v", item)
	}
	if item := pulled.Items[5]; item.Skipped || item.Error == "" {
		t.Fatalf("invalid path was accepted: %+v", item)
	}
	assertBatchEvents(t, events, pulled.Operation, 6)
	cached = f.svc.GetCached()
	if cached[0].HeadSHA != newHead || cached[0].Behind != 0 || cached[1].HeadSHA != oldHead ||
		cached[1].UntrackedCount != 1 || cached[2].Ahead != 1 || cached[2].Behind != 1 {
		t.Fatalf("cache after pull = %+v", cached)
	}
	if data, err := os.ReadFile(filepath.Join(dirty, "new file")); err != nil || string(data) != "preserve me" {
		t.Fatalf("dirty file = %q, %v", data, err)
	}
}

func TestScanAllCancelledAndOpenExternalValidation(t *testing.T) {
	f := newFixture(t)
	events, unsubscribe := f.bus.Subscribe(2)
	defer unsubscribe()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.svc.ScanAll(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ScanAll = %v", err)
	}
	assertEvent(t, events, model.EventScanStarted)
	if ev := assertEvent(t, events, model.EventScanCompleted); !errors.Is(ev.Err, context.Canceled) {
		t.Fatalf("completion = %+v", ev)
	}
	if err := f.svc.OpenExternal(t.Context(), filepath.Join(f.root, "missing"), ToolFinder); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("open missing path = %v", err)
	}
	if err := f.svc.OpenExternal(t.Context(), f.root, "unknown"); err == nil {
		t.Fatal("accepted unknown tool")
	}
	f.cfg.External.Editor = ""
	if err := f.svc.OpenExternal(t.Context(), f.root, ToolEditor); err == nil {
		t.Fatal("accepted empty editor application")
	}
	f.write(f.root, "file", "content")
	if err := f.svc.OpenExternal(t.Context(), filepath.Join(f.root, "file"), ToolLazygit); err == nil {
		t.Fatal("lazygit accepted a regular file")
	}
}

func TestScanAllStreamingMultiRootAndSingleWorktreeFastPath(t *testing.T) {
	f := newFixture(t)
	root2 := filepath.Join(f.parent, "repos2")
	if err := os.Mkdir(root2, 0o700); err != nil {
		t.Fatal(err)
	}
	r1 := f.init("alpha/one")
	f.commit(r1, "init one")
	f.write(r1, "dirty.txt", "dirty")

	r2 := filepath.Join(root2, "beta", "two")
	f.git(root2, "init", "-b", "main", "--", r2)
	f.commit(r2, "init two")
	f.git(r2, "checkout", "--detach")
	// Empty .git/worktrees dir must still use the single-worktree fast-path.
	if err := os.MkdirAll(filepath.Join(r2, ".git", "worktrees"), 0o700); err != nil {
		t.Fatal(err)
	}

	f.cfg.Roots = []string{f.root, root2, filepath.Join(f.root, "alpha")}
	f.cfg.Groups.Order = []string{"beta", "alpha"}

	got, err := f.svc.ScanAll(t.Context())
	if err != nil || len(got) != 2 {
		t.Fatalf("ScanAll multi-root = %+v, %v", got, err)
	}
	if got[0].Path != r2 || got[0].Group != "beta" || !got[0].Detached ||
		got[0].WorktreeCount != 1 || len(got[0].Worktrees) != 1 ||
		!got[0].Worktrees[0].IsMain || !got[0].Worktrees[0].IsDetached || got[0].Worktrees[0].IsDirty || got[0].Worktrees[0].IsMerged {
		t.Fatalf("beta single-worktree detached = %+v", got[0])
	}
	if got[1].Path != r1 || got[1].Group != "alpha" || got[1].Branch != "main" ||
		got[1].WorktreeCount != 1 || len(got[1].Worktrees) != 1 ||
		!got[1].Worktrees[0].IsMain || !got[1].Worktrees[0].IsDirty || got[1].Worktrees[0].IsMerged {
		t.Fatalf("alpha single-worktree dirty = %+v", got[1])
	}
}

func TestDiscoverAndScanAllHiddenDirs(t *testing.T) {
	f := newFixture(t)
	f.cfg.Groups.Order = []string{"keep", "archive", "other"}

	kept := f.init("keep/app")
	keptPrefix := f.init("archive-extra/tool")
	f.init("archive/old-a")
	f.init("archive/old-b")
	f.init("by-path/sub-a")
	f.init("by-path/sub-b")
	standalone := f.init("standalone")
	f.init("other/nested-other")
	// A direct-child repo named "solo" belongs to group "other", so hiding group "solo" must not hide it.
	soloRepo := f.init("solo")

	// 1. Hide by directory path and by group names "archive" and "solo".
	f.cfg.Groups.HiddenDirs = []string{
		filepath.Join(f.root, "by-path", "."),
		"archive",
		"solo",
	}
	got, err := f.svc.Discover(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	gotPaths := make([]string, len(got))
	for i, loc := range got {
		gotPaths[i] = loc.Path
	}
	wantPaths := []string{
		kept,
		keptPrefix,
		filepath.Join(f.root, "other", "nested-other"),
		soloRepo,
		standalone,
	}
	if !slices.Equal(gotPaths, wantPaths) {
		t.Fatalf("Discover with HiddenDirs = %v, want %v", gotPaths, wantPaths)
	}

	// 2. Hide group "other" too: excludes direct-child repos and "other/" group repos.
	f.cfg.Groups.HiddenDirs = append(f.cfg.Groups.HiddenDirs, "other")
	scanned, err := f.svc.ScanAll(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(scanned) != 2 || scanned[0].Path != kept || scanned[1].Path != keptPrefix {
		t.Fatalf("ScanAll with hidden other group = %+v, want only [%s, %s]", scanned, kept, keptPrefix)
	}
}

type fixture struct {
	t            *testing.T
	parent, root string
	runner       *gitexec.Runner
	cfg          *config.Config
	bus          *eventbus.Bus
	svc          *Service
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "repos")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	runner := gitexec.NewRunner(8)
	cfg := config.Default()
	cfg.Roots = []string{root}
	cfg.ScanConcurrency, cfg.FetchConcurrency = 2, 2
	bus := eventbus.New()
	return fixture{t: t, parent: parent, root: root, runner: runner, cfg: cfg, bus: bus, svc: NewService(runner, cfg, bus, worktree.NewService(runner, cfg))}
}

func (f fixture) git(dir string, args ...string) string {
	f.t.Helper()
	output, err := f.runner.Run(f.t.Context(), dir, args...)
	if err != nil {
		f.t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSuffix(output, "\n")
}

func (f fixture) init(name string) string {
	f.t.Helper()
	path := filepath.Join(f.root, name)
	f.git(f.root, "init", "-b", "main", "--", path)
	return path
}

func (f fixture) commit(path, message string) {
	f.t.Helper()
	f.git(path, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", message)
}

func (f fixture) remoteRepo(name string) (path, remote string) {
	f.t.Helper()
	remote = filepath.Join(f.parent, "remote.git")
	f.git(f.parent, "init", "--bare", "-b", "main", "--", remote)
	path = f.init(name)
	f.commit(path, "initial")
	f.git(path, "remote", "add", "origin", remote)
	f.git(path, "push", "-u", "origin", "main")
	return path, remote
}

func (f fixture) clone(remote, path string) string {
	f.t.Helper()
	f.git(f.parent, "clone", "--", remote, path)
	return path
}

func (f fixture) write(dir, name, data string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func assertEvent(t *testing.T, events <-chan model.Event, want model.EventType) model.Event {
	t.Helper()
	select {
	case ev := <-events:
		if ev.Type != want {
			t.Fatalf("event type = %q, want %q", ev.Type, want)
		}
		return ev
	default:
		t.Fatalf("missing event %q", want)
		return model.Event{}
	}
}

func assertBatchEvents(t *testing.T, events <-chan model.Event, operation string, total int) {
	t.Helper()
	completed := 0
	for {
		select {
		case ev := <-events:
			switch ev.Type {
			case model.EventRepoUpdated:
			case model.EventBatchProgress:
				completed++
				if ev.Batch == nil || ev.Batch.Operation != operation || ev.Batch.Completed != completed ||
					ev.Batch.Total != total || ev.Batch.Item.RepoPath != ev.RepoPath {
					t.Fatalf("batch progress = %+v", ev.Batch)
				}
			case model.EventBatchCompleted:
				if ev.Batch == nil || completed != total || ev.Batch.Completed != total || ev.Batch.Total != total || ev.Batch.Operation != operation {
					t.Fatalf("batch completed early or with wrong totals: %+v after %d progress events", ev.Batch, completed)
				}
				return
			default:
				t.Fatalf("unexpected event type %q", ev.Type)
			}
		default:
			t.Fatal("missing batch completion event")
		}
	}
}
