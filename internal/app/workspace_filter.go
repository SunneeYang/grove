package app

import (
	"cmp"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"grove/internal/app/remotepath"
	"grove/internal/config"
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

type HiddenEntry struct {
	HostID string
	Value  string
	Label  string
	IsDir  bool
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
	return BuildRepoGroupsWithSort(repos, filter, searchQuery, false, nil, "")
}

func BuildRepoGroupsWithSort(
	repos []model.RepoSummary,
	filter WorkspaceFilter,
	searchQuery string,
	sortByActivity bool,
	ops map[string]model.RepoOperationKind,
	hostID string,
) []RepoGroupSection {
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
	if !sortByActivity || len(groups) == 0 {
		return groups
	}
	rankRepo := func(repo model.RepoSummary) int {
		return RepoActivityRank(repo, lookupRepoOp(ops, hostID, repo.Path))
	}
	for i := range groups {
		slices.SortStableFunc(groups[i].Repos, func(a, b model.RepoSummary) int {
			return cmp.Compare(rankRepo(b), rankRepo(a))
		})
	}
	slices.SortStableFunc(groups, func(a, b RepoGroupSection) int {
		var ra, rb int
		if len(a.Repos) > 0 {
			ra = rankRepo(a.Repos[0])
		}
		if len(b.Repos) > 0 {
			rb = rankRepo(b.Repos[0])
		}
		return cmp.Compare(rb, ra)
	})
	return groups
}

// RepoActivityRank scores repository activity for "active" sorting.
// Higher scores sort first: in-progress op > dirty > behind > ahead > health warn/error > clean.
func RepoActivityRank(repo model.RepoSummary, op model.RepoOperationKind) int {
	score := 0
	if op != model.OpNone {
		score += 16
	}
	if RepoDirty(repo) {
		score += 8
	}
	if repo.Behind > 0 {
		score += 4
	}
	if repo.Ahead > 0 {
		score += 2
	}
	if RepoWarns(repo) {
		score += 1
	}
	return score
}

func RepoHidden(hostID string, repo model.RepoSummary, cfg *config.Config) bool {
	hiddenRepos, hiddenDirs, ok := hostHiddenLists(hostID, cfg)
	if !ok {
		return false
	}
	for _, raw := range hiddenRepos {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if entry == repo.Name || sameNormalizedPath(repo.Path, entry) {
			return true
		}
	}
	for _, raw := range hiddenDirs {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if !strings.ContainsAny(entry, `/\`) {
			if entry == repo.Group {
				return true
			}
			continue
		}
		if pathWithinDir(repo.Path, entry) {
			return true
		}
	}
	return false
}

func FilterVisibleRepos(hostID string, repos []model.RepoSummary, cfg *config.Config) []model.RepoSummary {
	if cfg == nil || len(repos) == 0 {
		return repos
	}
	var out []model.RepoSummary
	for i, r := range repos {
		if RepoHidden(hostID, r, cfg) {
			if out == nil {
				out = make([]model.RepoSummary, i, len(repos)-1)
				copy(out, repos[:i])
			}
			continue
		}
		if out != nil {
			out = append(out, r)
		}
	}
	if out == nil {
		return repos
	}
	return out
}

func HiddenEntriesForHost(hostID string, cfg *config.Config) []HiddenEntry {
	id := normalizeHostID(hostID)
	hiddenRepos, hiddenDirs, ok := hostHiddenLists(id, cfg)
	if !ok {
		return nil
	}
	var out []HiddenEntry
	appendEntries := func(values []string, isDir bool) {
		for _, raw := range values {
			val := strings.TrimSpace(raw)
			if val == "" {
				continue
			}
			label := val
			if strings.ContainsAny(val, `/\`) {
				label = remotepath.Base(val)
			}
			out = append(out, HiddenEntry{
				HostID: id,
				Value:  val,
				Label:  label,
				IsDir:  isDir,
			})
		}
	}
	appendEntries(hiddenDirs, true)
	appendEntries(hiddenRepos, false)
	return out
}

func RepoPinned(hostID, repoPath string, cfg *config.Config) bool {
	if cfg == nil || strings.TrimSpace(repoPath) == "" {
		return false
	}
	var pinned []string
	if id := normalizeHostID(hostID); id == LocalHostID {
		pinned = cfg.Groups.PinnedRepos
	} else if hc, ok := hostConfigByID(cfg, id); ok {
		pinned = hc.PinnedRepos
	} else {
		return false
	}
	for _, raw := range pinned {
		if sameNormalizedPath(repoPath, raw) {
			return true
		}
	}
	return false
}

func normalizeHostID(hostID string) string {
	if hostID == "" {
		return LocalHostID
	}
	return hostID
}

func hostConfigByID(cfg *config.Config, hostID string) (*config.HostConfig, bool) {
	if cfg == nil {
		return nil, false
	}
	for i := range cfg.Hosts {
		if cfg.Hosts[i].ID == hostID {
			return &cfg.Hosts[i], true
		}
	}
	return nil, false
}

func hostHiddenLists(hostID string, cfg *config.Config) (repos, dirs []string, ok bool) {
	if cfg == nil {
		return nil, nil, false
	}
	if id := normalizeHostID(hostID); id == LocalHostID {
		return cfg.Groups.HiddenRepos, cfg.Groups.HiddenDirs, true
	} else if hc, found := hostConfigByID(cfg, id); found {
		return hc.HiddenRepos, hc.HiddenDirs, true
	}
	return nil, nil, false
}

func lookupRepoOp(ops map[string]model.RepoOperationKind, hostID, repoPath string) model.RepoOperationKind {
	if len(ops) == 0 {
		return model.OpNone
	}
	if op, ok := ops[RepoKey{HostID: normalizeHostID(hostID), Path: repoPath}.String()]; ok {
		return op
	}
	if op, ok := ops[repoPath]; ok {
		return op
	}
	return model.OpNone
}

func sameNormalizedPath(a, b string) bool {
	win := remotepath.IsWindowsPath(a) || remotepath.IsWindowsPath(b)
	na := normalizeComparePath(a, win)
	nb := normalizeComparePath(b, win)
	return na != "" && na == nb
}

func pathWithinDir(repoPath, dir string) bool {
	win := remotepath.IsWindowsPath(repoPath) || remotepath.IsWindowsPath(dir)
	p := normalizeComparePath(repoPath, win)
	d := normalizeComparePath(dir, win)
	if p == "" || d == "" {
		return false
	}
	if p == d {
		return true
	}
	if strings.HasSuffix(d, "/") {
		return strings.HasPrefix(p, d)
	}
	return strings.HasPrefix(p, d+"/")
}

func normalizeComparePath(p string, caseFold bool) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	isUNC := strings.HasPrefix(p, `\\`)
	s := remotepath.NormalizeSep(p, "/")
	switch {
	case len(s) >= 2 && s[1] == ':' && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')):
		if rest := s[2:]; rest != "" {
			s = s[:2] + path.Clean(rest)
		}
	case isUNC:
		s = "//" + strings.TrimPrefix(path.Clean("/"+s[2:]), "/")
	default:
		s = path.Clean(s)
	}
	if caseFold {
		s = strings.ToLower(s)
	}
	return s
}
