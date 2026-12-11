package app

import (
	"slices"

	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/health"
	"grove/internal/core/highlight"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
)

var closeRunner = (*gitexec.Runner).Close

// Services holds a consistent snapshot of core services and the gitexec runners they reference.
type Services struct {
	Workspace       *workspace.Service
	External        *workspace.Service
	Worktree        *worktree.Service
	Diff            *diff.Service
	History         *history.Service
	Health          *health.Service
	Stash           *stash.Service
	Branch          *branch.Service
	GitFlow         *gitflow.Service
	LFS             *lfs.Service
	Highlighter     *highlight.Highlighter
	ScanConcurrency int

	slots   serviceRunnerSlots
	runners []*gitexec.Runner
}

// serviceRunnerSlots tracks which runner each independently rebuildable service group uses,
// including workspace's transitive worktree reference, so CloseReplaced never closes shared pools.
type serviceRunnerSlots struct {
	workspace   *gitexec.Runner
	workspaceWT *gitexec.Runner
	external    *gitexec.Runner
	worktree    *gitexec.Runner
	diff        *gitexec.Runner
	health      *gitexec.Runner
	repo        *gitexec.Runner
}

// ServiceChanges reports which service groups were rebuilt during RebuildServices.
type ServiceChanges struct {
	Workspace   bool
	External    bool
	Worktree    bool
	Diff        bool
	Health      bool
	Concurrency bool
}

func WorkspaceConfigChanged(before, next *config.Config) bool {
	if before == nil || next == nil {
		return before != next
	}
	return before.MaxScanDepth != next.MaxScanDepth ||
		before.ScanConcurrency != next.ScanConcurrency ||
		before.FetchConcurrency != next.FetchConcurrency ||
		!slices.Equal(before.Roots, next.Roots) ||
		!slices.Equal(before.SkipDirs, next.SkipDirs) ||
		!slices.Equal(before.Groups.HiddenRepos, next.Groups.HiddenRepos)
}

func HealthConfigChanged(before, next *config.Config) bool {
	if before == nil || next == nil {
		return before != next
	}
	return before.Health.WarnGitMB != next.Health.WarnGitMB ||
		before.Health.WarnLFSmb != next.Health.WarnLFSmb ||
		before.Health.FSMonitorMinFiles != next.Health.FSMonitorMinFiles ||
		!slices.Equal(before.Health.CleanableRefPrefixes, next.Health.CleanableRefPrefixes) ||
		!slices.Equal(before.Health.ProtectedRefPrefixes, next.Health.ProtectedRefPrefixes)
}

func ExternalConfigChanged(before, next *config.Config) bool {
	if before == nil || next == nil {
		return before != next
	}
	return before.External.Editor != next.External.Editor ||
		before.External.GitGUI != next.External.GitGUI ||
		before.External.Terminal != next.External.Terminal ||
		!slices.Equal(before.External.ExtraEditors, next.External.ExtraEditors)
}

func DiffConfigChanged(before, next *config.Config) bool {
	if before == nil || next == nil {
		return before != next
	}
	return before.Diff != next.Diff
}

func NewServices(cfg *config.Config, bus *eventbus.Bus) *Services {
	return newServices(cfg, bus, highlight.NewDefault())
}

func newServices(cfg *config.Config, bus *eventbus.Bus, hl *highlight.Highlighter) *Services {
	if cfg == nil {
		cfg = config.Default()
	}
	if bus == nil {
		bus = eventbus.New()
	}
	if hl == nil {
		hl = highlight.NewDefault()
	}
	r := gitexec.NewRunner(max(cfg.ScanConcurrency, cfg.FetchConcurrency))
	wt := worktree.NewService(r, cfg)
	ws := workspace.NewService(r, cfg, bus, wt)
	diffs := diff.NewService(r, cfg, hl)
	slots := serviceRunnerSlots{
		workspace:   r,
		workspaceWT: r,
		external:    r,
		worktree:    r,
		diff:        r,
		health:      r,
		repo:        r,
	}
	return &Services{
		Workspace:       ws,
		External:        ws,
		Worktree:        wt,
		Diff:            diffs,
		History:         history.NewServiceWithDiff(r, diffs),
		Health:          health.NewService(r, cfg, bus),
		Stash:           stash.NewServiceWithDiff(r, diffs),
		Branch:          branch.NewService(r, bus),
		GitFlow:         gitflow.NewService(r, bus),
		LFS:             lfs.NewService(r, bus),
		Highlighter:     hl,
		ScanConcurrency: cfg.ScanConcurrency,
		slots:           slots,
		runners:         []*gitexec.Runner{r},
	}
}

// RebuildServices selectively reconstructs services affected by config changes from before to next,
// reusing unchanged services and the shared syntax highlighter.
func RebuildServices(old *Services, before, next *config.Config, bus *eventbus.Bus) (*Services, ServiceChanges) {
	if next == nil {
		next = config.Default()
	}
	if bus == nil {
		bus = eventbus.New()
	}
	if old == nil || before == nil {
		var hl *highlight.Highlighter
		if old != nil {
			hl = old.Highlighter
		}
		return newServices(next, bus, hl), ServiceChanges{
			Workspace:   true,
			External:    true,
			Worktree:    true,
			Diff:        true,
			Health:      true,
			Concurrency: true,
		}
	}

	concurrencyChanged := before.ScanConcurrency != next.ScanConcurrency || before.FetchConcurrency != next.FetchConcurrency
	wsChanged := WorkspaceConfigChanged(before, next)
	diffChanged := DiffConfigChanged(before, next)
	healthChanged := HealthConfigChanged(before, next)
	extChanged := ExternalConfigChanged(before, next)
	wtChanged := before.WorktreeTemplate != next.WorktreeTemplate || concurrencyChanged
	rebuildExt := extChanged || wsChanged || wtChanged
	rebuildDiff := diffChanged || concurrencyChanged
	rebuildHealth := healthChanged || concurrencyChanged

	var runner *gitexec.Runner
	getRunner := func() *gitexec.Runner {
		if runner == nil {
			runner = gitexec.NewRunner(max(next.ScanConcurrency, next.FetchConcurrency))
		}
		return runner
	}

	slots := old.slots
	hl := old.Highlighter

	wt := old.Worktree
	if wtChanged {
		r := getRunner()
		wt = worktree.NewService(r, next)
		slots.worktree = r
	}

	ws := old.Workspace
	if wsChanged {
		r := getRunner()
		ws = workspace.NewService(r, next, bus, wt)
		slots.workspace = r
		slots.workspaceWT = slots.worktree
	}

	ext := old.External
	if rebuildExt {
		if wsChanged {
			ext = ws
			slots.external = slots.workspace
		} else {
			r := getRunner()
			ext = workspace.NewService(r, next, bus, wt)
			slots.external = r
		}
	}

	diffs, hist, stashes := old.Diff, old.History, old.Stash
	if rebuildDiff {
		if hl == nil {
			hl = highlight.NewDefault()
		}
		r := getRunner()
		diffs = diff.NewService(r, next, hl)
		hist = history.NewServiceWithDiff(r, diffs)
		stashes = stash.NewServiceWithDiff(r, diffs)
		slots.diff = r
	}

	healthSvc := old.Health
	if rebuildHealth {
		r := getRunner()
		healthSvc = health.NewService(r, next, bus)
		slots.health = r
	}

	branchSvc, flowSvc, lfsSvc := old.Branch, old.GitFlow, old.LFS
	if concurrencyChanged {
		r := getRunner()
		branchSvc = branch.NewService(r, bus)
		flowSvc = gitflow.NewService(r, bus)
		lfsSvc = lfs.NewService(r, bus)
		slots.repo = r
	}

	return &Services{
		Workspace:       ws,
		External:        ext,
		Worktree:        wt,
		Diff:            diffs,
		History:         hist,
		Health:          healthSvc,
		Stash:           stashes,
		Branch:          branchSvc,
		GitFlow:         flowSvc,
		LFS:             lfsSvc,
		Highlighter:     hl,
		ScanConcurrency: next.ScanConcurrency,
		slots:           slots,
		runners:         uniqueRunners(slots),
	}, ServiceChanges{
		Workspace:   wsChanged,
		External:    rebuildExt,
		Worktree:    wtChanged,
		Diff:        rebuildDiff,
		Health:      rebuildHealth,
		Concurrency: concurrencyChanged,
	}
}

// Close shuts down every runner owned by this snapshot.
func (s *Services) Close() {
	if s == nil {
		return
	}
	for _, r := range s.runners {
		closeRunner(r)
	}
}

// CloseReplaced closes runners owned by s that are no longer referenced by next.
func (s *Services) CloseReplaced(next *Services) {
	if s == nil {
		return
	}
	if next == nil {
		s.Close()
		return
	}
	for _, r := range s.runners {
		if !slices.Contains(next.runners, r) {
			closeRunner(r)
		}
	}
}

func uniqueRunners(slots serviceRunnerSlots) []*gitexec.Runner {
	candidates := [...]*gitexec.Runner{
		slots.workspace,
		slots.workspaceWT,
		slots.external,
		slots.worktree,
		slots.diff,
		slots.health,
		slots.repo,
	}
	var out []*gitexec.Runner
	for _, r := range candidates {
		if r != nil && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}
