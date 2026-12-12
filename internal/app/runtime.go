package app

import (
	"context"
	"slices"

	"grove/internal/config"
	"grove/internal/core/auth"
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
	Workspace       WorkspaceService
	External        WorkspaceService
	Worktree        WorktreeService
	Diff            DiffService
	History         HistoryService
	Health          HealthService
	Stash           StashService
	Branch          BranchService
	GitFlow         GitFlowService
	LFS             LFSService
	Auth            AuthService
	Highlighter     *highlight.Highlighter
	ScanConcurrency int
	CloseFunc       func()
	RemoteToolchain func(context.Context) (gitexec.ToolchainInfo, error)

	askPass *gitexec.AskPassServer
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
	Git         bool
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
		!slices.Equal(before.Groups.HiddenRepos, next.Groups.HiddenRepos) ||
		!slices.Equal(before.Groups.HiddenDirs, next.Groups.HiddenDirs)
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

func GitConfigChanged(before, next *config.Config) bool {
	if before == nil || next == nil {
		return before != next
	}
	return before.Git != next.Git
}

func RunnerOptionsFor(cfg *config.Config, ap *gitexec.AskPassServer) gitexec.RunnerOptions {
	if cfg == nil {
		cfg = config.Default()
	}
	return gitexec.RunnerOptions{
		GitSource:     cfg.Git.Source,
		CustomGitPath: cfg.Git.GitPath,
		SSHKeyPath:    cfg.Git.SSHKeyPath,
		AskPass:       ap,
	}
}

func NewServices(cfg *config.Config, bus *eventbus.Bus) *Services {
	return newServices(cfg, bus, highlight.NewDefault(), nil)
}

func NewServicesWithAskPass(cfg *config.Config, bus *eventbus.Bus, ap *gitexec.AskPassServer) *Services {
	return newServices(cfg, bus, highlight.NewDefault(), ap)
}

func newServices(cfg *config.Config, bus *eventbus.Bus, hl *highlight.Highlighter, ap *gitexec.AskPassServer) *Services {
	if cfg == nil {
		cfg = config.Default()
	}
	if bus == nil {
		bus = eventbus.New()
	}
	if hl == nil {
		hl = highlight.NewDefault()
	}
	r := gitexec.NewRunnerWithOptions(max(cfg.ScanConcurrency, cfg.FetchConcurrency), RunnerOptionsFor(cfg, ap))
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
		Auth:            auth.NewService(r),
		Highlighter:     hl,
		ScanConcurrency: cfg.ScanConcurrency,
		askPass:         ap,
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
		var ap *gitexec.AskPassServer
		if old != nil {
			hl = old.Highlighter
			ap = old.askPass
		}
		return newServices(next, bus, hl, ap), ServiceChanges{
			Workspace:   true,
			External:    true,
			Worktree:    true,
			Diff:        true,
			Health:      true,
			Concurrency: true,
			Git:         true,
		}
	}

	gitChanged := GitConfigChanged(before, next)
	concurrencyChanged := before.ScanConcurrency != next.ScanConcurrency || before.FetchConcurrency != next.FetchConcurrency
	runnerChanged := concurrencyChanged || gitChanged
	wsChanged := WorkspaceConfigChanged(before, next) || gitChanged
	diffChanged := DiffConfigChanged(before, next)
	healthChanged := HealthConfigChanged(before, next)
	extChanged := ExternalConfigChanged(before, next)
	wtChanged := before.WorktreeTemplate != next.WorktreeTemplate || runnerChanged
	rebuildExt := extChanged || wsChanged || wtChanged
	rebuildDiff := diffChanged || runnerChanged
	rebuildHealth := healthChanged || runnerChanged

	var runner *gitexec.Runner
	getRunner := func() *gitexec.Runner {
		if runner == nil {
			runner = gitexec.NewRunnerWithOptions(max(next.ScanConcurrency, next.FetchConcurrency), RunnerOptionsFor(next, old.askPass))
		}
		return runner
	}

	slots := old.slots
	hl := old.Highlighter

	wt := old.Worktree
	wtConcrete, _ := wt.(*worktree.Service)
	if wtChanged {
		r := getRunner()
		wtConcrete = worktree.NewService(r, next)
		wt = wtConcrete
		slots.worktree = r
	}

	ws := old.Workspace
	if wsChanged {
		r := getRunner()
		ws = workspace.NewService(r, next, bus, wtConcrete)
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
			ext = workspace.NewService(r, next, bus, wtConcrete)
			slots.external = r
		}
	}

	diffs, hist, stashes := old.Diff, old.History, old.Stash
	if rebuildDiff {
		if hl == nil {
			hl = highlight.NewDefault()
		}
		r := getRunner()
		d := diff.NewService(r, next, hl)
		diffs = d
		hist = history.NewServiceWithDiff(r, d)
		stashes = stash.NewServiceWithDiff(r, d)
		slots.diff = r
	}

	healthSvc := old.Health
	if rebuildHealth {
		r := getRunner()
		healthSvc = health.NewService(r, next, bus)
		slots.health = r
	}

	branchSvc, flowSvc, lfsSvc, authSvc := old.Branch, old.GitFlow, old.LFS, old.Auth
	if runnerChanged || authSvc == nil {
		r := getRunner()
		if runnerChanged {
			branchSvc = branch.NewService(r, bus)
			flowSvc = gitflow.NewService(r, bus)
			lfsSvc = lfs.NewService(r, bus)
		}
		authSvc = auth.NewService(r)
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
		Auth:            authSvc,
		Highlighter:     hl,
		ScanConcurrency: next.ScanConcurrency,
		askPass:         old.askPass,
		slots:           slots,
		runners:         uniqueRunners(slots),
	}, ServiceChanges{
		Workspace:   wsChanged,
		External:    rebuildExt,
		Worktree:    wtChanged,
		Diff:        rebuildDiff,
		Health:      rebuildHealth,
		Concurrency: concurrencyChanged,
		Git:         gitChanged,
	}
}

// SetAskPass attaches or clears an interactive AskPass server on every runner owned by s.
func (s *Services) SetAskPass(ap *gitexec.AskPassServer) {
	if s == nil {
		return
	}
	s.askPass = ap
	for _, r := range s.runners {
		if r != nil {
			r.SetAskPass(ap)
		}
	}
}

// ResolveToolchain resolves active Git/Git LFS paths and versions for cfg.
func (s *Services) ResolveToolchain(ctx context.Context, cfg *config.Config) gitexec.ToolchainInfo {
	if s != nil && s.RemoteToolchain != nil {
		info, err := s.RemoteToolchain(ctx)
		if err != nil {
			info.Err = err
		}
		return info
	}
	var ap *gitexec.AskPassServer
	if s != nil {
		ap = s.askPass
	}
	return gitexec.ResolveToolchain(ctx, RunnerOptionsFor(cfg, ap))
}

// Close shuts down every runner owned by this snapshot and invokes CloseFunc if set.
func (s *Services) Close() {
	if s == nil {
		return
	}
	if s.CloseFunc != nil {
		s.CloseFunc()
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
