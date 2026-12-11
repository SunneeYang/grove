package app

import (
	"reflect"
	"testing"

	"grove/internal/config"
	"grove/internal/core/model"
)

func TestRepoDirtyAndWarns(t *testing.T) {
	if RepoDirty(model.RepoSummary{}) {
		t.Error("empty repo should not be dirty")
	}
	if !RepoDirty(model.RepoSummary{StagedCount: 1}) {
		t.Error("staged repo should be dirty")
	}
	if !RepoDirty(model.RepoSummary{UnstagedCount: 1}) {
		t.Error("unstaged repo should be dirty")
	}
	if !RepoDirty(model.RepoSummary{UntrackedCount: 1}) {
		t.Error("untracked repo should be dirty")
	}
	if !RepoDirty(model.RepoSummary{Worktrees: []model.WorktreeInfo{{IsDirty: true}}}) {
		t.Error("repo with dirty worktree should be dirty")
	}

	if RepoWarns(model.RepoSummary{HealthStatus: model.HealthOK}) {
		t.Error("HealthOK should not warn")
	}
	if !RepoWarns(model.RepoSummary{HealthStatus: model.HealthWarn}) {
		t.Error("HealthWarn should warn")
	}
	if !RepoWarns(model.RepoSummary{HealthStatus: model.HealthError}) {
		t.Error("HealthError should warn")
	}
}

func TestFuzzyMatch(t *testing.T) {
	cases := []struct {
		value, term string
		want        bool
	}{
		{"grove", "", true},
		{"GroveApp", "gap", true},
		{"GroveApp", "gpa", false},
		{"CaféRepo", "café", true},
		{"feature/auth-flow", "faf", true},
		{"short", "shorter", false},
	}
	for _, tc := range cases {
		if got := FuzzyMatch(tc.value, tc.term); got != tc.want {
			t.Errorf("FuzzyMatch(%q, %q) = %v, want %v", tc.value, tc.term, got, tc.want)
		}
	}
}

func TestMatchesRepoAndBuildRepoGroups(t *testing.T) {
	repos := []model.RepoSummary{
		{
			Group:         "Core",
			Name:          "grove",
			Branch:        "main",
			StagedCount:   1,
			WorktreeCount: 2,
			HealthStatus:  model.HealthOK,
			Worktrees:     []model.WorktreeInfo{{Branch: "main"}, {Branch: "feat/proj"}},
		},
		{
			Group:         "Core",
			Name:          "engine",
			Branch:        "develop",
			WorktreeCount: 1,
			HealthStatus:  model.HealthWarn,
		},
		{
			Group:         "Tools",
			Name:          "cli-helper",
			Branch:        "release/v2",
			WorktreeCount: 3,
			HealthStatus:  model.HealthError,
		},
	}

	if !MatchesRepo(repos[0], FilterDirty, []string{"core", "proj"}) {
		t.Error("expected grove to match FilterDirty and worktree branch term")
	}
	if MatchesRepo(repos[1], FilterWorktree, nil) {
		t.Error("engine with 1 worktree should not match FilterWorktree")
	}
	if !MatchesRepo(repos[2], FilterHealth, []string{"tools", "v2"}) {
		t.Error("cli-helper should match FilterHealth and group+branch terms")
	}

	allGroups := BuildRepoGroups(repos, FilterAll, "")
	if len(allGroups) != 2 || allGroups[0].Name != "Core" || len(allGroups[0].Repos) != 2 || allGroups[1].Name != "Tools" || len(allGroups[1].Repos) != 1 {
		t.Fatalf("BuildRepoGroups(FilterAll) = %+v", allGroups)
	}

	wtGroups := BuildRepoGroups(repos, FilterWorktree, "  ")
	if len(wtGroups) != 2 || wtGroups[0].Repos[0].Name != "grove" || wtGroups[1].Repos[0].Name != "cli-helper" {
		t.Fatalf("BuildRepoGroups(FilterWorktree) = %+v", wtGroups)
	}

	searchGroups := BuildRepoGroups(repos, FilterAll, "ENG dev")
	if len(searchGroups) != 1 || len(searchGroups[0].Repos) != 1 || searchGroups[0].Repos[0].Name != "engine" {
		t.Fatalf("BuildRepoGroups(search) = %+v", searchGroups)
	}

	if empty := BuildRepoGroups(repos, FilterHealth, "nonexistent"); len(empty) != 0 {
		t.Fatalf("expected 0 groups, got %+v", empty)
	}
}

func TestMatchesHostRepo(t *testing.T) {
	repo := model.RepoSummary{
		Group:         "Core",
		Name:          "grove",
		Branch:        "main",
		StagedCount:   1,
		WorktreeCount: 2,
	}
	if !MatchesHostRepo("Windows Workstation", repo, FilterDirty, []string{"win", "grove"}) {
		t.Fatal("expected MatchesHostRepo to match host name + repo name")
	}
	if MatchesHostRepo("Windows Workstation", repo, FilterDirty, []string{"linux", "grove"}) {
		t.Fatal("expected MatchesHostRepo to reject non-matching host term")
	}
	if MatchesHostRepo("Windows Workstation", repo, FilterHealth, []string{"win"}) {
		t.Fatal("expected FilterHealth to still gate MatchesHostRepo")
	}
}

func TestRepoHiddenAndFilterVisibleRepos(t *testing.T) {
	cfg := config.Default()
	cfg.Groups.HiddenRepos = []string{"/work/secret/", "by-name"}
	cfg.Groups.HiddenDirs = []string{"/work/app", "archive"}
	cfg.Hosts = []config.HostConfig{
		{
			ID:          "win-dev",
			Name:        "Win Dev",
			Kind:        config.HostKindPeer,
			Enabled:     true,
			Address:     "10.0.0.5:29418",
			HiddenRepos: []string{`C:\Users\Dev\Secret\`, "win-name"},
			HiddenDirs:  []string{`C:\Work\App`, "legacy", `\\Server\Share\Old`},
		},
		{
			ID:        "lin-dev",
			Name:      "Linux Dev",
			Kind:      config.HostKindSSH,
			Enabled:   true,
			SSHTarget: "dev@lin",
			HiddenDirs: []string{
				"/srv/archive/",
			},
		},
	}

	// Nil config never hides anything.
	if RepoHidden("", model.RepoSummary{Name: "by-name", Path: "/work/secret"}, nil) {
		t.Fatal("nil config should not hide repo")
	}

	// Local host checks (both "" and LocalHostID).
	localCases := []struct {
		name   string
		hostID string
		repo   model.RepoSummary
		want   bool
	}{
		{"exact_path_trailing_slash", "", model.RepoSummary{Name: "secret", Path: "/work/secret"}, true},
		{"exact_name", LocalHostID, model.RepoSummary{Name: "by-name", Path: "/other/path"}, true},
		{"inside_hidden_dir", "", model.RepoSummary{Name: "sub", Path: "/work/app/sub", Group: "app"}, true},
		{"exact_hidden_dir", "", model.RepoSummary{Name: "app", Path: "/work/app", Group: "other"}, true},
		{"prefix_boundary_safe", "", model.RepoSummary{Name: "app2", Path: "/work/app2", Group: "other"}, false},
		{"prefix_boundary_sub_safe", "", model.RepoSummary{Name: "sub", Path: "/work/app2/sub", Group: "app2"}, false},
		{"hidden_group_name", "", model.RepoSummary{Name: "old", Path: "/work/elsewhere/old", Group: "archive"}, true},
		{"non_matching_group_prefix", "", model.RepoSummary{Name: "x", Path: "/work/archive2/x", Group: "archive2"}, false},
		{"visible_local", "", model.RepoSummary{Name: "grove", Path: "/work/core/grove", Group: "core"}, false},
	}
	for _, tc := range localCases {
		t.Run("local/"+tc.name, func(t *testing.T) {
			if got := RepoHidden(tc.hostID, tc.repo, cfg); got != tc.want {
				t.Fatalf("RepoHidden(%q, %+v) = %v, want %v", tc.hostID, tc.repo, got, tc.want)
			}
		})
	}

	// Remote Windows & POSIX host checks.
	remoteCases := []struct {
		name   string
		hostID string
		repo   model.RepoSummary
		want   bool
	}{
		{"win_case_and_slash_exact", "win-dev", model.RepoSummary{Name: "other", Path: "c:/users/dev/secret"}, true},
		{"win_name", "win-dev", model.RepoSummary{Name: "win-name", Path: `D:\other`}, true},
		{"win_inside_dir_case_insensitive", "win-dev", model.RepoSummary{Name: "sub", Path: `c:\work\app\sub`}, true},
		{"win_prefix_boundary_safe", "win-dev", model.RepoSummary{Name: "app2", Path: `C:\Work\App2\sub`}, false},
		{"win_unc_inside", "win-dev", model.RepoSummary{Name: "repo", Path: `\\server\share\old\repo`}, true},
		{"win_unc_boundary_safe", "win-dev", model.RepoSummary{Name: "repo", Path: `\\server\share\old2\repo`}, false},
		{"win_hidden_group", "win-dev", model.RepoSummary{Name: "x", Path: `D:\x`, Group: "legacy"}, true},
		{"linux_inside_dir", "lin-dev", model.RepoSummary{Name: "r", Path: "/srv/archive/r"}, true},
		{"linux_boundary_safe", "lin-dev", model.RepoSummary{Name: "r", Path: "/srv/archive-new/r"}, false},
		{"unknown_host", "missing", model.RepoSummary{Name: "by-name", Path: "/work/secret"}, false},
	}
	for _, tc := range remoteCases {
		t.Run("remote/"+tc.name, func(t *testing.T) {
			if got := RepoHidden(tc.hostID, tc.repo, cfg); got != tc.want {
				t.Fatalf("RepoHidden(%q, %+v) = %v, want %v", tc.hostID, tc.repo, got, tc.want)
			}
		})
	}

	// FilterVisibleRepos preserves input slice and filters hidden repos.
	repos := []model.RepoSummary{
		{Name: "keep1", Path: "/work/core/keep1", Group: "core"},
		{Name: "hidden", Path: "/work/app/sub", Group: "app"},
		{Name: "keep2", Path: "/work/app2", Group: "other"},
	}
	visible := FilterVisibleRepos("", repos, cfg)
	if len(visible) != 2 || visible[0].Name != "keep1" || visible[1].Name != "keep2" {
		t.Fatalf("FilterVisibleRepos = %+v, want [keep1, keep2]", visible)
	}
	if len(repos) != 3 || repos[1].Name != "hidden" {
		t.Fatalf("FilterVisibleRepos mutated input slice: %+v", repos)
	}
	// When nothing is hidden, returns all repos cleanly.
	allVisible := FilterVisibleRepos("missing", repos, cfg)
	if len(allVisible) != 3 {
		t.Fatalf("FilterVisibleRepos(unmatched host) len = %d, want 3", len(allVisible))
	}
}

func TestHiddenEntriesForHostAndRepoPinned(t *testing.T) {
	cfg := config.Default()
	cfg.Groups.HiddenDirs = []string{"/work/archive/", "legacy"}
	cfg.Groups.HiddenRepos = []string{"/work/core/secret", "plain-repo"}
	cfg.Groups.PinnedRepos = []string{"/work/core/grove/"}
	cfg.Hosts = []config.HostConfig{{
		ID:          "win-dev",
		Name:        "Win Dev",
		Kind:        config.HostKindPeer,
		Enabled:     true,
		Address:     "10.0.0.5:29418",
		HiddenDirs:  []string{`C:\Work\Archive\`, "old"},
		HiddenRepos: []string{`C:\Work\Secret`},
		PinnedRepos: []string{`C:\Work\Core\Grove`},
	}}

	wantLocal := []HiddenEntry{
		{HostID: LocalHostID, Value: "/work/archive/", Label: "archive", IsDir: true},
		{HostID: LocalHostID, Value: "legacy", Label: "legacy", IsDir: true},
		{HostID: LocalHostID, Value: "/work/core/secret", Label: "secret", IsDir: false},
		{HostID: LocalHostID, Value: "plain-repo", Label: "plain-repo", IsDir: false},
	}
	if got := HiddenEntriesForHost("", cfg); !reflect.DeepEqual(got, wantLocal) {
		t.Fatalf("HiddenEntriesForHost(local) = %+v, want %+v", got, wantLocal)
	}

	wantWin := []HiddenEntry{
		{HostID: "win-dev", Value: `C:\Work\Archive\`, Label: "Archive", IsDir: true},
		{HostID: "win-dev", Value: "old", Label: "old", IsDir: true},
		{HostID: "win-dev", Value: `C:\Work\Secret`, Label: "Secret", IsDir: false},
	}
	if got := HiddenEntriesForHost("win-dev", cfg); !reflect.DeepEqual(got, wantWin) {
		t.Fatalf("HiddenEntriesForHost(win-dev) = %+v, want %+v", got, wantWin)
	}
	if got := HiddenEntriesForHost("missing", cfg); len(got) != 0 {
		t.Fatalf("HiddenEntriesForHost(missing) = %+v, want empty", got)
	}

	if !RepoPinned("", "/work/core/grove", cfg) || !RepoPinned(LocalHostID, "/work/core/grove/", cfg) {
		t.Fatal("expected local pinned repo to match regardless of trailing slash")
	}
	if RepoPinned("", "/work/core/grove2", cfg) || RepoPinned("", "/work/core/grove", nil) {
		t.Fatal("unexpected local pinned match")
	}
	if !RepoPinned("win-dev", "c:/work/core/grove/", cfg) {
		t.Fatal("expected remote Windows pinned repo to match case-insensitively across separators")
	}
	if RepoPinned("win-dev", "/work/core/grove", cfg) || RepoPinned("missing", `C:\Work\Core\Grove`, cfg) {
		t.Fatal("unexpected remote pinned match")
	}
}

func TestRepoActivityRankAndBuildRepoGroupsWithSort(t *testing.T) {
	clean := model.RepoSummary{Group: "clean-group", Name: "clean-1", Path: "/work/clean-1", HealthStatus: model.HealthOK}
	clean2 := model.RepoSummary{Group: "clean-group", Name: "clean-2", Path: "/work/clean-2", HealthStatus: model.HealthOK}
	warn := model.RepoSummary{Group: "mixed", Name: "warn", Path: "/work/warn", HealthStatus: model.HealthWarn}
	ahead := model.RepoSummary{Group: "mixed", Name: "ahead", Path: "/work/ahead", Ahead: 2, HealthStatus: model.HealthOK}
	behind := model.RepoSummary{Group: "mixed", Name: "behind", Path: "/work/behind", Behind: 1, HealthStatus: model.HealthOK}
	dirty1 := model.RepoSummary{Group: "mixed", Name: "dirty-1", Path: "/work/dirty-1", UnstagedCount: 1, HealthStatus: model.HealthOK}
	dirty2 := model.RepoSummary{Group: "mixed", Name: "dirty-2", Path: "/work/dirty-2", StagedCount: 1, HealthStatus: model.HealthOK}
	inOp := model.RepoSummary{Group: "ops-group", Name: "rebasing", Path: "/work/rebasing", HealthStatus: model.HealthOK}

	// Verify strict hierarchy: op > dirty > behind > ahead > warn > clean(0).
	ranks := []int{
		RepoActivityRank(clean, model.OpNone),
		RepoActivityRank(warn, model.OpNone),
		RepoActivityRank(ahead, model.OpNone),
		RepoActivityRank(behind, model.OpNone),
		RepoActivityRank(dirty1, model.OpNone),
		RepoActivityRank(inOp, model.OpRebase),
	}
	if ranks[0] != 0 {
		t.Fatalf("clean RepoActivityRank = %d, want 0", ranks[0])
	}
	for i := 1; i < len(ranks); i++ {
		if ranks[i] <= ranks[i-1] {
			t.Fatalf("activity rank order broken at %d: %v", i, ranks)
		}
	}

	repos := []model.RepoSummary{clean, clean2, warn, ahead, behind, dirty1, dirty2, inOp}

	// sortByActivity=false preserves original group and repo order.
	unsorted := BuildRepoGroupsWithSort(repos, FilterAll, "", false, map[string]model.RepoOperationKind{
		inOp.Path: model.OpRebase,
	}, LocalHostID)
	if len(unsorted) != 3 || unsorted[0].Name != "clean-group" || unsorted[1].Name != "mixed" || unsorted[2].Name != "ops-group" {
		t.Fatalf("unsorted groups = %+v", unsorted)
	}

	// sortByActivity=true with bare local path op key sorts groups and repos stably.
	sortedLocal := BuildRepoGroupsWithSort(repos, FilterAll, "", true, map[string]model.RepoOperationKind{
		inOp.Path: model.OpMerge,
	}, "")
	if len(sortedLocal) != 3 || sortedLocal[0].Name != "ops-group" || sortedLocal[1].Name != "mixed" || sortedLocal[2].Name != "clean-group" {
		t.Fatalf("sorted group order = [%s %s %s], want [ops-group mixed clean-group]",
			sortedLocal[0].Name, sortedLocal[1].Name, sortedLocal[2].Name)
	}
	gotMixed := make([]string, len(sortedLocal[1].Repos))
	for i, r := range sortedLocal[1].Repos {
		gotMixed[i] = r.Name
	}
	// dirty-1 and dirty-2 tie on rank, so stability preserves dirty-1 before dirty-2.
	wantMixed := []string{"dirty-1", "dirty-2", "behind", "ahead", "warn"}
	if !reflect.DeepEqual(gotMixed, wantMixed) {
		t.Fatalf("sorted mixed repos = %v, want %v", gotMixed, wantMixed)
	}
	// clean-1 and clean-2 tie on rank 0, so stability preserves order.
	if sortedLocal[2].Repos[0].Name != "clean-1" || sortedLocal[2].Repos[1].Name != "clean-2" {
		t.Fatalf("clean-group tie order changed: %+v", sortedLocal[2].Repos)
	}

	// Remote RepoKey lookup promotes the op group to first place.
	sortedRemote := BuildRepoGroupsWithSort(repos, FilterAll, "", true, map[string]model.RepoOperationKind{
		RepoKey{HostID: "win-dev", Path: inOp.Path}.String(): model.OpCherryPick,
	}, "win-dev")
	if sortedRemote[0].Name != "ops-group" {
		t.Fatalf("remote RepoKey op did not rank ops-group first: %+v", sortedRemote)
	}
}
