package app

import (
	"testing"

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
