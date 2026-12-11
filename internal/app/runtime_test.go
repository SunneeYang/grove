package app

import (
	"context"
	"reflect"
	"slices"
	"sync"
	"testing"

	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
)

func trackClosedRunners(t *testing.T) *[]*gitexec.Runner {
	t.Helper()
	var (
		mu     sync.Mutex
		closed []*gitexec.Runner
	)
	orig := closeRunner
	closeRunner = func(r *gitexec.Runner) {
		mu.Lock()
		closed = append(closed, r)
		mu.Unlock()
		orig(r)
	}
	t.Cleanup(func() { closeRunner = orig })
	return &closed
}

func TestConfigChangedPredicates(t *testing.T) {
	base := config.Default()

	// Identical configs report no changes.
	same := base.Clone()
	if WorkspaceConfigChanged(base, &same) {
		t.Fatal("WorkspaceConfigChanged = true for identical configs")
	}
	if HealthConfigChanged(base, &same) {
		t.Fatal("HealthConfigChanged = true for identical configs")
	}
	if ExternalConfigChanged(base, &same) {
		t.Fatal("ExternalConfigChanged = true for identical configs")
	}
	if DiffConfigChanged(base, &same) {
		t.Fatal("DiffConfigChanged = true for identical configs")
	}

	// Nil handling.
	if WorkspaceConfigChanged(nil, nil) || !WorkspaceConfigChanged(nil, base) || !WorkspaceConfigChanged(base, nil) {
		t.Fatal("WorkspaceConfigChanged nil handling failed")
	}
	if HealthConfigChanged(nil, nil) || !HealthConfigChanged(nil, base) {
		t.Fatal("HealthConfigChanged nil handling failed")
	}
	if ExternalConfigChanged(nil, nil) || !ExternalConfigChanged(nil, base) {
		t.Fatal("ExternalConfigChanged nil handling failed")
	}
	if DiffConfigChanged(nil, nil) || !DiffConfigChanged(nil, base) {
		t.Fatal("DiffConfigChanged nil handling failed")
	}

	// Workspace fields.
	wsHidden := base.Clone()
	wsHidden.Groups.HiddenRepos = []string{"/tmp/hidden"}
	if !WorkspaceConfigChanged(base, &wsHidden) {
		t.Fatal("WorkspaceConfigChanged missed HiddenRepos change")
	}
	wsHiddenDirs := base.Clone()
	wsHiddenDirs.Groups.HiddenDirs = []string{"/tmp/archive"}
	if !WorkspaceConfigChanged(base, &wsHiddenDirs) {
		t.Fatal("WorkspaceConfigChanged missed HiddenDirs change")
	}
	wsDepth := base.Clone()
	wsDepth.MaxScanDepth++
	if !WorkspaceConfigChanged(base, &wsDepth) {
		t.Fatal("WorkspaceConfigChanged missed MaxScanDepth change")
	}

	// Health fields.
	h := base.Clone()
	h.Health.ProtectedRefPrefixes = append(h.Health.ProtectedRefPrefixes, "refs/custom/")
	if !HealthConfigChanged(base, &h) {
		t.Fatal("HealthConfigChanged missed ProtectedRefPrefixes change")
	}

	// External fields.
	ext := base.Clone()
	ext.External.ExtraEditors = []string{"Zed"}
	if !ExternalConfigChanged(base, &ext) {
		t.Fatal("ExternalConfigChanged missed ExtraEditors change")
	}

	// Diff fields.
	d := base.Clone()
	d.Diff.MaxFileLines += 100
	if !DiffConfigChanged(base, &d) {
		t.Fatal("DiffConfigChanged missed MaxFileLines change")
	}
}

func TestRebuildServicesSelectiveReuse(t *testing.T) {
	closed := trackClosedRunners(t)
	bus := eventbus.New()
	base := config.Default()

	s0 := NewServices(base, bus)
	t.Cleanup(func() { s0.Close() })
	if len(s0.runners) != 1 {
		t.Fatalf("NewServices runners = %d, want 1", len(s0.runners))
	}
	if s0.Highlighter == nil || s0.Workspace == nil || s0.External == nil || s0.Worktree == nil ||
		s0.Diff == nil || s0.History == nil || s0.Health == nil || s0.Stash == nil ||
		s0.Branch == nil || s0.GitFlow == nil || s0.LFS == nil {
		t.Fatal("NewServices left a nil service field")
	}
	r0 := s0.runners[0]

	// 1. UI-only change: reuses every service and allocates no new runner.
	uiCfg := base.Clone()
	uiCfg.UI.Appearance = "dark"
	sUI, chUI := RebuildServices(s0, base, &uiCfg, bus)
	if chUI != (ServiceChanges{}) {
		t.Fatalf("UI-only change ServiceChanges = %+v, want all false", chUI)
	}
	if sUI.Workspace != s0.Workspace || sUI.External != s0.External || sUI.Worktree != s0.Worktree ||
		sUI.Diff != s0.Diff || sUI.History != s0.History || sUI.Health != s0.Health ||
		sUI.Stash != s0.Stash || sUI.Branch != s0.Branch || sUI.GitFlow != s0.GitFlow ||
		sUI.LFS != s0.LFS || sUI.Highlighter != s0.Highlighter {
		t.Fatal("UI-only rebuild unexpectedly replaced a service pointer")
	}
	if !slices.Equal(sUI.runners, []*gitexec.Runner{r0}) {
		t.Fatalf("UI-only rebuild created a new runner: %v", sUI.runners)
	}
	s0.CloseReplaced(sUI)
	if len(*closed) != 0 {
		t.Fatalf("CloseReplaced closed shared runner on no-op rebuild: %d", len(*closed))
	}

	// 2. Diff-only change: rebuilds diff/history/stash, reuses highlighter and all other services.
	diffCfg := uiCfg.Clone()
	diffCfg.Diff.MaxFileBytes += 1024
	sDiff, chDiff := RebuildServices(sUI, &uiCfg, &diffCfg, bus)
	if !chDiff.Diff || chDiff.Workspace || chDiff.External || chDiff.Worktree || chDiff.Health || chDiff.Concurrency {
		t.Fatalf("diff-only ServiceChanges = %+v, want only Diff=true", chDiff)
	}
	if sDiff.Diff == sUI.Diff || sDiff.History == sUI.History || sDiff.Stash == sUI.Stash {
		t.Fatal("diff-only rebuild did not rebuild diff/history/stash")
	}
	if sDiff.Highlighter != sUI.Highlighter {
		t.Fatal("diff-only rebuild replaced shared Highlighter")
	}
	if sDiff.Workspace != sUI.Workspace || sDiff.External != sUI.External || sDiff.Worktree != sUI.Worktree ||
		sDiff.Health != sUI.Health || sDiff.Branch != sUI.Branch || sDiff.GitFlow != sUI.GitFlow || sDiff.LFS != sUI.LFS {
		t.Fatal("diff-only rebuild replaced unrelated services")
	}
	if len(sDiff.runners) != 2 {
		t.Fatalf("diff-only rebuild runners = %d, want 2 (shared r0 + new diff runner)", len(sDiff.runners))
	}
	rDiff1 := sDiff.slots.diff
	if rDiff1 == r0 {
		t.Fatal("diff-only rebuild did not create a new runner")
	}
	// r0 is still shared by sDiff -> must not be closed.
	sUI.CloseReplaced(sDiff)
	if len(*closed) != 0 {
		t.Fatalf("CloseReplaced closed still-shared runner r0: %v", *closed)
	}

	// 3. Second diff-only change: rDiff1 is now orphaned and MUST be closed, while r0 stays open.
	diffCfg2 := diffCfg.Clone()
	diffCfg2.Diff.MaxFileLines += 500
	sDiff2, _ := RebuildServices(sDiff, &diffCfg, &diffCfg2, bus)
	rDiff2 := sDiff2.slots.diff
	if rDiff2 == rDiff1 || rDiff2 == r0 {
		t.Fatal("second diff rebuild reused old diff runner")
	}
	sDiff.CloseReplaced(sDiff2)
	if !slices.Equal(*closed, []*gitexec.Runner{rDiff1}) {
		t.Fatalf("CloseReplaced closed %v, want only orphaned %p", *closed, rDiff1)
	}

	// 4. External-only change: rebuilds External only, preserving Workspace cache and other services.
	extCfg := diffCfg2.Clone()
	extCfg.External.Editor = "Zed"
	sExt, chExt := RebuildServices(sDiff2, &diffCfg2, &extCfg, bus)
	if !chExt.External || chExt.Workspace || chExt.Worktree || chExt.Diff || chExt.Health || chExt.Concurrency {
		t.Fatalf("external-only ServiceChanges = %+v, want only External=true", chExt)
	}
	if sExt.External == sDiff2.External {
		t.Fatal("external-only rebuild did not rebuild External")
	}
	if sExt.Workspace != sDiff2.Workspace || sExt.Worktree != sDiff2.Worktree || sExt.Diff != sDiff2.Diff {
		t.Fatal("external-only rebuild replaced unrelated services")
	}
	sDiff2.CloseReplaced(sExt)
	// Both r0 and rDiff2 are still referenced by sExt.
	if len(*closed) != 1 {
		t.Fatalf("CloseReplaced closed active runner after external rebuild: %v", *closed)
	}

	// 5. Concurrency change: rebuilds EVERY git service onto a single fresh runner;
	// CloseReplaced closes all previously owned runners (r0, rDiff2, rExt).
	rExt := sExt.slots.external
	concCfg := extCfg.Clone()
	concCfg.ScanConcurrency += 4
	sConc, chConc := RebuildServices(sExt, &extCfg, &concCfg, bus)
	if !chConc.Concurrency || !chConc.Workspace || !chConc.External || !chConc.Worktree || !chConc.Diff || !chConc.Health {
		t.Fatalf("concurrency ServiceChanges = %+v, want all true", chConc)
	}
	if sConc.ScanConcurrency != concCfg.ScanConcurrency {
		t.Fatalf("ScanConcurrency = %d, want %d", sConc.ScanConcurrency, concCfg.ScanConcurrency)
	}
	if sConc.Workspace == sExt.Workspace || sConc.External == sExt.External || sConc.Worktree == sExt.Worktree ||
		sConc.Diff == sExt.Diff || sConc.History == sExt.History || sConc.Health == sExt.Health ||
		sConc.Stash == sExt.Stash || sConc.Branch == sExt.Branch || sConc.GitFlow == sExt.GitFlow || sConc.LFS == sExt.LFS {
		t.Fatal("concurrency rebuild failed to replace all git services")
	}
	if sConc.Highlighter != sExt.Highlighter {
		t.Fatal("concurrency rebuild replaced shared Highlighter")
	}
	if len(sConc.runners) != 1 {
		t.Fatalf("concurrency rebuild runners = %d, want 1", len(sConc.runners))
	}
	rConc := sConc.runners[0]

	*closed = nil
	sExt.CloseReplaced(sConc)
	for _, want := range []*gitexec.Runner{r0, rDiff2, rExt} {
		if !slices.Contains(*closed, want) {
			t.Fatalf("CloseReplaced did not close orphaned runner %p; closed=%v", want, *closed)
		}
	}
	if slices.Contains(*closed, rConc) {
		t.Fatalf("CloseReplaced closed new runner %p", rConc)
	}

	// Final Close closes rConc.
	*closed = nil
	sConc.Close()
	if !slices.Equal(*closed, []*gitexec.Runner{rConc}) {
		t.Fatalf("Close closed %v, want [%p]", *closed, rConc)
	}
}

func TestRebuildServicesTracksTransitiveWorkspaceWorktreeRunner(t *testing.T) {
	closed := trackClosedRunners(t)
	bus := eventbus.New()
	c0 := config.Default()

	s0 := NewServices(c0, bus)
	r0 := s0.runners[0]

	// Rebuild Workspace only -> Workspace gets r1 while still referencing Worktree (on r0).
	c1 := c0.Clone()
	c1.MaxScanDepth++
	s1, _ := RebuildServices(s0, c0, &c1, bus)
	s0.CloseReplaced(s1)
	if len(*closed) != 0 {
		t.Fatalf("r0 should still be referenced by Worktree and Workspace.wt; closed=%v", *closed)
	}

	// Now rebuild Worktree only -> Worktree & External move to r2,
	// but Workspace was NOT rebuilt so its internal wt pointer still uses r0.
	c2 := c1.Clone()
	c2.WorktreeTemplate = "{{.Repo}}-{{.Branch}}"
	s2, ch2 := RebuildServices(s1, &c1, &c2, bus)
	if !ch2.Worktree || !ch2.External || ch2.Workspace {
		t.Fatalf("worktree template ServiceChanges = %+v, want Worktree=true External=true Workspace=false", ch2)
	}
	s1.CloseReplaced(s2)
	if slices.Contains(*closed, r0) {
		t.Fatal("CloseReplaced prematurely closed r0 while Workspace still references old Worktree")
	}

	s2.Close()
}

func TestServicesNilSafety(t *testing.T) {
	var nilSvc *Services
	nilSvc.Close()
	nilSvc.CloseReplaced(nil)

	s, ch := RebuildServices(nil, nil, nil, nil)
	if s == nil || s.Workspace == nil || !ch.Concurrency || !ch.Workspace {
		t.Fatalf("RebuildServices(nil...) returned (%v, %+v)", s, ch)
	}
	s.CloseReplaced(nil)
}

func TestServicesShareDiffService(t *testing.T) {
	assertShared := func(t *testing.T, label string, s *Services) {
		t.Helper()
		want := reflect.ValueOf(s.Diff).Pointer()
		if want == 0 {
			t.Fatalf("%s: Diff service is nil", label)
		}
		histDiff := reflect.ValueOf(s.History).Elem().FieldByName("diffs").Pointer()
		stashDiff := reflect.ValueOf(s.Stash).Elem().FieldByName("diffs").Pointer()
		if histDiff != want || stashDiff != want {
			t.Fatalf("%s: expected History (%#x) and Stash (%#x) to share Diff (%#x)", label, histDiff, stashDiff, want)
		}
	}

	bus := eventbus.New()
	c0 := config.Default()
	s0 := NewServices(c0, bus)
	defer func() { s0.Close() }()
	assertShared(t, "NewServices", s0)

	// Diff-only rebuild replaces Diff/History/Stash with a new single shared *diff.Service.
	c1 := c0.Clone()
	c1.Diff.MaxFileBytes += 1024
	s1, ch1 := RebuildServices(s0, c0, &c1, bus)
	if !ch1.Diff || s1.Diff == s0.Diff {
		t.Fatalf("diff rebuild did not replace Diff: ch=%+v", ch1)
	}
	assertShared(t, "RebuildServices(diff)", s1)
	s0.CloseReplaced(s1)

	// Concurrency rebuild also wires a new single shared *diff.Service across Diff/History/Stash.
	c2 := c1.Clone()
	c2.ScanConcurrency += 2
	s2, ch2 := RebuildServices(s1, &c1, &c2, bus)
	if !ch2.Concurrency || !ch2.Diff || s2.Diff == s1.Diff {
		t.Fatalf("concurrency rebuild did not replace Diff: ch=%+v", ch2)
	}
	assertShared(t, "RebuildServices(concurrency)", s2)
	s1.CloseReplaced(s2)
	s2.Close()
}

func TestServicesGitConfigRebuildAndAskPassPropagation(t *testing.T) {
	closed := trackClosedRunners(t)
	bus := eventbus.New()
	c0 := config.Default()
	ap, err := gitexec.NewAskPassServer(func(_ context.Context, _ gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
		return gitexec.AskPassResponse{Cancelled: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ap.Close()

	s0 := NewServicesWithAskPass(c0, bus, ap)
	if s0.Auth == nil {
		t.Fatal("expected Auth service to be initialized")
	}
	r0 := s0.runners[0]
	if r0.Options().AskPass != ap {
		t.Fatal("expected AskPass server attached to initial runner")
	}

	c1 := c0.Clone()
	c1.Git.Source = config.GitSourceSystem
	c1.Git.SSHKeyPath = "/tmp/fake_ed25519"
	s1, ch := RebuildServices(s0, c0, &c1, bus)
	if !ch.Git || !ch.Workspace || !ch.Diff || !ch.Health || !ch.Worktree {
		t.Fatalf("GitConfig change ServiceChanges = %+v, want all Git services rebuilt", ch)
	}
	if s1.Auth == nil || s1.Auth == s0.Auth {
		t.Fatal("expected Auth service rebuilt on GitConfig change")
	}
	r1 := s1.runners[0]
	if r1 == r0 {
		t.Fatal("expected new runner on GitConfig change")
	}
	opts := r1.Options()
	if opts.GitSource != config.GitSourceSystem || opts.SSHKeyPath != "/tmp/fake_ed25519" || opts.AskPass != ap {
		t.Fatalf("rebuilt runner options = %+v", opts)
	}
	s0.CloseReplaced(s1)
	if !slices.Contains(*closed, r0) {
		t.Fatal("expected old runner closed after GitConfig rebuild")
	}
	s1.Close()
}
