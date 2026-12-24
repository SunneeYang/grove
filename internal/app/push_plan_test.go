package app

import (
	"testing"

	"grove/internal/core/model"
)

func TestDefaultPushBranchAndTargets(t *testing.T) {
	branches := []model.BranchInfo{
		{FullRef: "refs/heads/develop", Name: "develop", IsCurrent: true, Upstream: "origin/develop", UpstreamRef: "refs/remotes/origin/develop", Ahead: 2},
		{FullRef: "refs/heads/feature/new", Name: "feature/new"},
		{FullRef: "refs/heads/custom", Name: "custom", Upstream: "upstream/release", UpstreamRef: "refs/remotes/upstream/release"},
		{FullRef: "refs/remotes/origin/HEAD", Name: "origin/HEAD", IsRemote: true},
		{FullRef: "refs/remotes/origin/develop", Name: "origin/develop", IsRemote: true},
		{FullRef: "refs/remotes/origin/main", Name: "origin/main", IsRemote: true},
		{FullRef: "refs/remotes/upstream/release", Name: "upstream/release", IsRemote: true},
	}

	// 1. Default selects active worktree's checked-out branch (IsCurrent).
	cur, ok := DefaultPushBranch(branches, "")
	if !ok || cur.Name != "develop" {
		t.Fatalf("DefaultPushBranch('') = (%+v, %v), want develop", cur, ok)
	}
	// 2. Explicit preferred branch overrides current branch.
	pref, ok := DefaultPushBranch(branches, "feature/new")
	if !ok || pref.Name != "feature/new" {
		t.Fatalf("DefaultPushBranch(feature/new) = (%+v, %v)", pref, ok)
	}
	// 3. Detached HEAD (no IsCurrent) without preferred returns false.
	detached := []model.BranchInfo{
		{FullRef: "refs/heads/develop", Name: "develop"},
		{FullRef: "refs/remotes/origin/develop", Name: "origin/develop", IsRemote: true},
	}
	if _, ok := DefaultPushBranch(detached, ""); ok {
		t.Fatal("DefaultPushBranch on detached HEAD should return false")
	}

	// 4. Tracked branch target ordering: default first, other remote same name, then other remote branches; no HEAD.
	targets := PushTargetsForBranch(cur, branches, "origin")
	if len(targets) != 4 {
		t.Fatalf("targets len = %d (%+v), want 4", len(targets), targets)
	}
	if !targets[0].IsDefault || targets[0].Label != "default (origin/develop)" || targets[0].SetUpstream || targets[0].CreatesNew {
		t.Fatalf("targets[0] = %+v", targets[0])
	}
	if targets[1].Label != "upstream/develop" || !targets[1].CreatesNew || targets[1].SetUpstream {
		t.Fatalf("targets[1] = %+v", targets[1])
	}
	if targets[2].Label != "origin/main" || targets[3].Label != "upstream/release" {
		t.Fatalf("remaining targets = %+v", targets[2:])
	}

	// 5. Untracked branch defaults to origin/<name> with SetUpstream=true, CreatesNew=true.
	newTargets := PushTargetsForBranch(pref, branches, "origin")
	if len(newTargets) == 0 || !newTargets[0].IsDefault || !newTargets[0].SetUpstream || !newTargets[0].CreatesNew || newTargets[0].Label != "default (origin/feature/new)" {
		t.Fatalf("untracked targets[0] = %+v", newTargets[0])
	}

	// 6. Custom upstream mapping preserves remote + remote branch in BuildPushOptions.
	custom, _ := DefaultPushBranch(branches, "custom")
	customTargets := PushTargetsForBranch(custom, branches, "origin")
	if customTargets[0].Label != "default (upstream/release)" || customTargets[0].Remote != "upstream" || customTargets[0].RemoteBranch != "release" {
		t.Fatalf("custom default target = %+v", customTargets[0])
	}
	opts := BuildPushOptions(custom, customTargets[0], true, true)
	if opts.Remote != "upstream" || opts.Branch != "custom" || opts.RemoteBranch != "release" || !opts.PushAllTags || !opts.ForceWithLease || opts.SetUpstream {
		t.Fatalf("BuildPushOptions = %+v", opts)
	}
}
