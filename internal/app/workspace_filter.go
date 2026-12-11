package app

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"grove/internal/core/model"
)

type WorkspaceFilter uint8

const (
	FilterAll WorkspaceFilter = iota
	FilterDirty
	FilterWorktree
	FilterHealth
)

type RepoGroupSection struct {
	Name  string
	Repos []model.RepoSummary
}

func RepoDirty(repo model.RepoSummary) bool {
	return repo.StagedCount+repo.UnstagedCount+repo.UntrackedCount > 0 ||
		slices.ContainsFunc(repo.Worktrees, func(wt model.WorktreeInfo) bool { return wt.IsDirty })
}

func RepoWarns(repo model.RepoSummary) bool {
	return repo.HealthStatus == model.HealthWarn || repo.HealthStatus == model.HealthError
}

func FuzzyMatch(value, term string) bool {
	if term == "" {
		return true
	}
	vi := 0
	for _, want := range term {
		want = unicode.ToLower(want)
		matched := false
		for vi < len(value) {
			var r rune
			if b := value[vi]; b < utf8.RuneSelf {
				vi++
				if 'A' <= b && b <= 'Z' {
					b += 'a' - 'A'
				}
				r = rune(b)
			} else {
				var size int
				r, size = utf8.DecodeRuneInString(value[vi:])
				vi += size
				r = unicode.ToLower(r)
			}
			if r == want {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func MatchesRepo(repo model.RepoSummary, filter WorkspaceFilter, terms []string) bool {
	return MatchesHostRepo("", repo, filter, terms)
}

func MatchesHostRepo(hostName string, repo model.RepoSummary, filter WorkspaceFilter, terms []string) bool {
	switch filter {
	case FilterDirty:
		if !RepoDirty(repo) {
			return false
		}
	case FilterWorktree:
		if repo.WorktreeCount < 2 {
			return false
		}
	case FilterHealth:
		if !RepoWarns(repo) {
			return false
		}
	}
	for _, term := range terms {
		matches := (hostName != "" && FuzzyMatch(hostName, term)) ||
			FuzzyMatch(repo.Group, term) || FuzzyMatch(repo.Name, term) || FuzzyMatch(repo.Branch, term) ||
			slices.ContainsFunc(repo.Worktrees, func(wt model.WorktreeInfo) bool { return FuzzyMatch(wt.Branch, term) })
		if !matches {
			return false
		}
	}
	return true
}

func BuildRepoGroups(repos []model.RepoSummary, filter WorkspaceFilter, searchQuery string) []RepoGroupSection {
	var groups []RepoGroupSection
	terms := strings.Fields(strings.ToLower(searchQuery))
	for _, repo := range repos {
		if !MatchesRepo(repo, filter, terms) {
			continue
		}
		n := len(groups)
		if n == 0 || groups[n-1].Name != repo.Group {
			groups = append(groups, RepoGroupSection{Name: repo.Group})
			n++
		}
		groups[n-1].Repos = append(groups[n-1].Repos, repo)
	}
	return groups
}
