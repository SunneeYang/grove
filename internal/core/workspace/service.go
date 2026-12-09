package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/worktree"
)

type ExternalTool string

const (
	ToolEditor   ExternalTool = "editor"
	ToolGitGUI   ExternalTool = "git_gui"
	ToolTerminal ExternalTool = "terminal"
	ToolFinder   ExternalTool = "finder"
	ToolLazygit  ExternalTool = "lazygit"
)

type RepoLocation struct {
	Path  string
	Name  string
	Group string
}

type Service struct {
	runner *gitexec.Runner
	cfg    *config.Config
	bus    *eventbus.Bus
	wt     *worktree.Service

	mu         sync.RWMutex
	cache      map[string]model.RepoSummary
	groupOrder []string
}

func NewService(runner *gitexec.Runner, cfg *config.Config, bus *eventbus.Bus, wt *worktree.Service) *Service {
	return &Service{runner: runner, cfg: cfg, bus: bus, wt: wt, cache: make(map[string]model.RepoSummary)}
}

func (s *Service) Discover(ctx context.Context) ([]RepoLocation, error) {
	var (
		mu    sync.Mutex
		repos []RepoLocation
	)
	if err := s.walkRepos(ctx, func(loc RepoLocation) {
		mu.Lock()
		repos = append(repos, loc)
		mu.Unlock()
	}); err != nil {
		return nil, err
	}
	order := s.currentGroupOrder()
	slices.SortFunc(repos, func(a, b RepoLocation) int { return compareLocations(a, b, order) })
	return repos, ctx.Err()
}

func (s *Service) walkRepos(ctx context.Context, emit func(RepoLocation)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	hidden := make(map[string]bool, len(s.cfg.Groups.HiddenRepos)*2)
	for _, entry := range s.cfg.Groups.HiddenRepos {
		hidden[entry] = true
		if path, err := cleanPath(entry); err == nil {
			hidden[path] = true
		}
	}
	roots := make([]string, 0, len(s.cfg.Roots))
	seenRoots := make(map[string]bool, len(s.cfg.Roots))
	for _, configuredRoot := range s.cfg.Roots {
		root, err := cleanPath(configuredRoot)
		if err != nil {
			return err
		}
		if seenRoots[root] {
			continue
		}
		seenRoots[root] = true
		roots = append(roots, root)
	}
	var (
		seenMu sync.Mutex
		seen   = make(map[string]bool)
	)
	walkOne := func(wctx context.Context, root string) error {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && wctx.Err() != nil {
				return wctx.Err()
			}
			if err != nil {
				if path == root && errors.Is(err, fs.ErrNotExist) {
					return fs.SkipDir
				}
				return err
			}
			if !entry.IsDir() {
				return nil
			}
			name := entry.Name()
			if name == ".git" || slices.Contains(s.cfg.SkipDirs, name) {
				return fs.SkipDir
			}
			segments := relativeSegments(root, path)
			if len(segments) > s.cfg.MaxScanDepth {
				return fs.SkipDir
			}
			marker, err := os.Stat(filepath.Join(path, ".git"))
			switch {
			case err == nil:
				if marker.IsDir() && !hidden[path] && !hidden[name] {
					seenMu.Lock()
					alreadySeen := seen[path]
					if !alreadySeen {
						seen[path] = true
					}
					seenMu.Unlock()
					if !alreadySeen {
						group := groupFor(segments)
						if len(roots) > 1 {
							group = s.groupForRoots(roots, path)
						}
						emit(RepoLocation{Path: path, Name: name, Group: group})
					}
				}
				return fs.SkipDir
			case !errors.Is(err, fs.ErrNotExist):
				return err
			case len(segments) == s.cfg.MaxScanDepth:
				return fs.SkipDir
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("discover repositories under %q: %w", root, err)
		}
		return nil
	}
	if len(roots) <= 1 {
		for _, root := range roots {
			if err := walkOne(ctx, root); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	group, gctx := errgroup.WithContext(ctx)
	for _, root := range roots {
		group.Go(func() error {
			return walkOne(gctx, root)
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	return ctx.Err()
}

func (s *Service) groupForRoots(roots []string, path string) string {
	for _, root := range roots {
		segments := relativeSegments(root, path)
		if root == path || (len(segments) > 0 && len(segments) <= s.cfg.MaxScanDepth) {
			return groupFor(segments)
		}
	}
	return "other"
}

func relativeSegments(root, path string) []string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	return strings.Split(rel, string(filepath.Separator))
}

func groupFor(segments []string) string {
	if len(segments) > 1 {
		return segments[0]
	}
	return "other"
}

func cleanPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("path is empty")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real, nil
	}
	return path, nil
}

// SetGroupOrder changes the order returned by workspace reads without scanning.
func (s *Service) SetGroupOrder(order []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.groupOrder = append([]string{}, order...)
}

func (s *Service) currentGroupOrder() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.groupOrder != nil {
		return s.groupOrder
	}
	return s.cfg.Groups.Order
}

// SortRepos orders repositories using the same ranking as workspace discovery.
func SortRepos(repos []model.RepoSummary, order []string) {
	slices.SortFunc(repos, func(a, b model.RepoSummary) int {
		return compareLocations(RepoLocation{Path: a.Path, Name: a.Name, Group: a.Group},
			RepoLocation{Path: b.Path, Name: b.Name, Group: b.Group}, order)
	})
}

func compareLocations(a, b RepoLocation, order []string) int {
	rank := func(group string) int {
		if index := slices.Index(order, group); index >= 0 {
			return 2 * index
		}
		if other := slices.Index(order, "other"); other >= 0 {
			return 2*other - 1
		}
		if group == "other" {
			return 2*len(order) + 1
		}
		return 2 * len(order)
	}
	return cmp.Or(cmp.Compare(rank(a.Group), rank(b.Group)), cmp.Compare(a.Group, b.Group), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Path, b.Path))
}

func (s *Service) ScanAll(ctx context.Context) (_ []model.RepoSummary, err error) {
	started := time.Now()
	s.bus.Publish(model.Event{Type: model.EventScanStarted, At: started})
	defer func() {
		s.bus.Publish(model.Event{Type: model.EventScanCompleted, At: time.Now(), Err: err})
	}()
	bgCtx := gitexec.WithBackground(ctx)
	scanCtx, cancelScan := context.WithCancel(bgCtx)
	defer cancelScan()

	workers := max(1, s.cfg.ScanConcurrency)
	ch := make(chan RepoLocation, max(16, workers*2))
	var walkErr error
	var walkDone sync.WaitGroup
	walkDone.Add(1)
	go func() {
		defer walkDone.Done()
		defer close(ch)
		walkErr = s.walkRepos(ctx, func(loc RepoLocation) {
			select {
			case ch <- loc:
			case <-ctx.Done():
			}
		})
		if walkErr != nil {
			cancelScan()
		}
	}()

	var (
		mu     sync.Mutex
		repos  []model.RepoSummary
		scanWG sync.WaitGroup
	)
	for range workers {
		scanWG.Add(1)
		go func() {
			defer scanWG.Done()
			for loc := range ch {
				if scanCtx.Err() != nil {
					return
				}
				repo, _ := s.scan(scanCtx, loc)
				if scanCtx.Err() == nil {
					mu.Lock()
					repos = append(repos, repo)
					mu.Unlock()
					s.update(repo)
				}
			}
		}()
	}
	walkDone.Wait()
	scanWG.Wait()

	if walkErr != nil && ctx.Err() == nil {
		return nil, walkErr
	}
	SortRepos(repos, s.currentGroupOrder())
	if err := ctx.Err(); err != nil {
		return repos, err
	}
	seen := make(map[string]bool, len(repos))
	for _, repo := range repos {
		seen[repo.Path] = true
	}
	s.mu.Lock()
	for path, repo := range s.cache {
		if !seen[path] && repo.ScannedAt.Before(started) {
			delete(s.cache, path)
		}
	}
	s.mu.Unlock()
	return repos, nil
}

func (s *Service) RefreshRepo(ctx context.Context, repoPath string) (model.RepoSummary, error) {
	path, err := cleanPath(repoPath)
	if err != nil {
		return model.RepoSummary{}, err
	}
	loc := RepoLocation{Path: path, Name: filepath.Base(path), Group: "other"}
	for _, configuredRoot := range s.cfg.Roots {
		root, err := cleanPath(configuredRoot)
		if err == nil {
			segments := relativeSegments(root, path)
			if root == path || (len(segments) > 0 && len(segments) <= s.cfg.MaxScanDepth) {
				loc.Group = groupFor(segments)
				break
			}
		}
	}
	repo, err := s.scan(ctx, loc)
	if ctx.Err() == nil {
		s.update(repo)
	}
	return repo, err
}

func (s *Service) scan(ctx context.Context, loc RepoLocation) (repo model.RepoSummary, err error) {
	repo = model.RepoSummary{
		ID: loc.Path, Name: loc.Name, Group: loc.Group, Path: loc.Path,
		HealthStatus: model.HealthOK, ScannedAt: time.Now(),
	}
	defer func() {
		if err != nil {
			repo.HealthStatus, repo.LastError = model.HealthError, err.Error()
		}
	}()
	if isSingleWorktreeRepo(loc.Path) {
		status, statusErr := s.status(ctx, loc.Path)
		if statusErr != nil {
			err = statusErr
			return repo, err
		}
		repo.Branch, repo.Detached, repo.HeadSHA = status.Branch, status.Detached, status.HeadSHA
		repo.StagedCount, repo.UnstagedCount, repo.UntrackedCount = status.StagedCount, status.UnstagedCount, status.UntrackedCount
		repo.Ahead, repo.Behind = status.Ahead, status.Behind
		mainDirty := status.StagedCount+status.UnstagedCount+status.UntrackedCount > 0
		repo.WorktreeCount = 1
		repo.Worktrees = []model.WorktreeInfo{{
			Path:       loc.Path,
			Branch:     status.Branch,
			HeadSHA:    status.HeadSHA,
			IsMain:     true,
			IsDetached: status.Detached,
			IsDirty:    mainDirty,
			IsMerged:   false,
		}}
		return repo, nil
	}
	var status gitexec.Status
	var worktrees []model.WorktreeInfo
	group, gctx := errgroup.WithContext(ctx)
	group.Go(func() error {
		var statusErr error
		status, statusErr = s.status(gctx, loc.Path)
		return statusErr
	})
	group.Go(func() error {
		var wtErr error
		worktrees, wtErr = s.wt.ListWithoutRepoStatus(gctx, loc.Path)
		return wtErr
	})
	if err = group.Wait(); err != nil {
		return repo, err
	}
	repo.Branch, repo.Detached, repo.HeadSHA = status.Branch, status.Detached, status.HeadSHA
	repo.StagedCount, repo.UnstagedCount, repo.UntrackedCount = status.StagedCount, status.UnstagedCount, status.UntrackedCount
	repo.Ahead, repo.Behind = status.Ahead, status.Behind
	mainDirty := status.StagedCount+status.UnstagedCount+status.UntrackedCount > 0
	for i := range worktrees {
		if mainDirty && !worktrees[i].IsPrunable && sameRepoPath(worktrees[i].Path, loc.Path) {
			worktrees[i].IsDirty = true
		}
		if !worktrees[i].IsPrunable {
			repo.WorktreeCount++
		}
	}
	repo.Worktrees = worktrees
	return repo, nil
}

func isSingleWorktreeRepo(repoPath string) bool {
	dotGit := filepath.Join(repoPath, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil || !info.IsDir() {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(dotGit, "worktrees"))
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return err == nil && len(entries) == 0
}

func sameRepoPath(a, b string) bool {
	if a == b {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

func (s *Service) status(ctx context.Context, path string) (gitexec.Status, error) {
	output, err := s.runner.RunBytes(ctx, path, "--no-optional-locks", "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return gitexec.Status{}, err
	}
	return gitexec.ParseStatusPorcelainV2(output)
}

func (s *Service) update(repo model.RepoSummary) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, ok := s.cache[repo.Path]; ok && current.ScannedAt.After(repo.ScannedAt) {
		return
	}
	repo.Worktrees = slices.Clone(repo.Worktrees)
	s.cache[repo.Path] = repo
	s.bus.Publish(model.Event{Type: model.EventRepoUpdated, At: time.Now(), RepoPath: repo.Path, Repo: &repo})
}

func (s *Service) GetCached() []model.RepoSummary {
	s.mu.RLock()
	repos := make([]model.RepoSummary, 0, len(s.cache))
	for _, repo := range s.cache {
		repo.Worktrees = slices.Clone(repo.Worktrees)
		repos = append(repos, repo)
	}
	s.mu.RUnlock()
	SortRepos(repos, s.currentGroupOrder())
	return repos
}

func (s *Service) BatchFetch(ctx context.Context, repoPaths []string) (model.BatchResult, error) {
	return s.batch(ctx, repoPaths, "fetch", "fetch", "--prune")
}

func (s *Service) Fetch(ctx context.Context, path string) error {
	repoPath, err := cleanPath(path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(repoPath, ".git")); err != nil {
		return fmt.Errorf("repository root %q: %w", repoPath, err)
	}
	_, err = s.runner.Run(ctx, repoPath, "fetch", "--prune")
	return err
}

func (s *Service) BatchPullFF(ctx context.Context, repoPaths []string) (model.BatchResult, error) {
	return s.batch(ctx, repoPaths, "pull", "pull", "--ff-only", "--no-rebase", "--no-autostash")
}

func (s *Service) batch(ctx context.Context, paths []string, operation string, args ...string) (model.BatchResult, error) {
	items := make([]model.BatchItemResult, len(paths))
	seen := make(map[string]bool, len(paths))
	for i, path := range paths {
		repoPath, err := cleanPath(path)
		if err != nil {
			items[i] = model.BatchItemResult{RepoPath: path, Error: err.Error()}
			continue
		}
		item := model.BatchItemResult{RepoPath: repoPath, RepoName: filepath.Base(repoPath)}
		if seen[repoPath] {
			item.Skipped, item.Output = true, "repository is already in the batch"
		}
		items[i] = item
		seen[repoPath] = true
	}

	bgCtx := gitexec.WithBackground(ctx)
	result := model.BatchResult{Operation: operation, Items: items}
	var progress sync.Mutex
	parallel(len(items), s.cfg.FetchConcurrency, func(i int) {
		item := items[i]
		if item.Error == "" && !item.Skipped {
			item = s.runBatchItem(bgCtx, item, args)
			items[i] = item
		}
		progress.Lock()
		defer progress.Unlock()
		switch {
		case item.Skipped:
			result.Skipped++
		case item.Error != "":
			result.Failed++
		default:
			result.Succeeded++
		}
		s.bus.Publish(model.Event{
			Type: model.EventBatchProgress, At: time.Now(), RepoPath: item.RepoPath,
			Batch: &model.BatchProgress{Operation: operation, Completed: result.Skipped + result.Failed + result.Succeeded, Total: len(items), Item: item},
		})
	})
	err := ctx.Err()
	s.bus.Publish(model.Event{
		Type: model.EventBatchCompleted, At: time.Now(), Err: err,
		Batch: &model.BatchProgress{Operation: operation, Completed: len(items), Total: len(items)},
	})
	return result, err
}

func (s *Service) runBatchItem(ctx context.Context, item model.BatchItemResult, args []string) model.BatchItemResult {
	if err := ctx.Err(); err != nil {
		item.Error = err.Error()
		return item
	}
	path := item.RepoPath
	// A path inside another repository must not run a write in that repository.
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		item.Error = fmt.Sprintf("repository root %q: %v", path, err)
		return item
	}
	if args[0] == "pull" {
		status, err := s.status(ctx, path)
		switch {
		case err != nil:
			item.Error = err.Error()
			return item
		case status.Upstream == "":
			item.Skipped, item.Output = true, "branch has no upstream"
			return item
		case status.StagedCount+status.UnstagedCount+status.UntrackedCount > 0:
			item.Skipped, item.Output = true, "working tree has uncommitted changes"
			return item
		}
	}
	var runErr error
	item.Output, runErr = s.runner.Run(ctx, path, args...)
	if runErr != nil {
		item.Error = runErr.Error()
	}
	if ctx.Err() == nil {
		if _, err := s.RefreshRepo(ctx, path); err != nil && runErr == nil {
			item.Error = fmt.Sprintf("%s succeeded, refresh failed: %v", args[0], err)
		}
	}
	return item
}

func parallel(count, limit int, work func(int)) {
	var group errgroup.Group
	group.SetLimit(max(1, limit))
	for i := range count {
		group.Go(func() error {
			work(i)
			return nil
		})
	}
	_ = group.Wait()
}

func (s *Service) OpenExternalApp(ctx context.Context, targetPath, appName string) error {
	appName = strings.TrimSpace(appName)
	if appName == "" || strings.HasPrefix(appName, "-") || strings.ContainsRune(appName, 0) {
		return fmt.Errorf("invalid application name %q", appName)
	}
	path, err := cleanPath(targetPath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	if output, err := exec.CommandContext(ctx, "/usr/bin/open", "-a", appName, path).CombinedOutput(); err != nil {
		return fmt.Errorf("open %q with %q: %w: %s", path, appName, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func (s *Service) OpenExternal(ctx context.Context, targetPath string, tool ExternalTool) error {
	var appName string
	switch tool {
	case ToolEditor:
		appName = s.cfg.External.Editor
	case ToolGitGUI:
		appName = s.cfg.External.GitGUI
	case ToolTerminal:
		appName = s.cfg.External.Terminal
	}
	if tool == ToolEditor || tool == ToolGitGUI || tool == ToolTerminal {
		if strings.TrimSpace(appName) == "" {
			return fmt.Errorf("no application configured for %q", tool)
		}
		return s.OpenExternalApp(ctx, targetPath, appName)
	}
	path, err := cleanPath(targetPath)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	executable := "/usr/bin/open"
	var args []string
	switch tool {
	case ToolFinder:
	case ToolLazygit:
		if !info.IsDir() {
			return fmt.Errorf("lazygit requires a directory: %q", path)
		}
		lazygit, err := exec.LookPath("lazygit")
		if err != nil || !filepath.IsAbs(lazygit) {
			for _, candidate := range []string{"/opt/homebrew/bin/lazygit", "/usr/local/bin/lazygit"} {
				if lazygit, err = exec.LookPath(candidate); err == nil {
					break
				}
			}
			if err != nil {
				return fmt.Errorf("find lazygit executable: %w", err)
			}
		}
		executable = "/usr/bin/osascript"
		args = []string{"-e", lazygitScript, lazygit}
	default:
		return fmt.Errorf("unknown external tool %q", tool)
	}
	if output, err := exec.CommandContext(ctx, executable, append(args, path)...).CombinedOutput(); err != nil {
		return fmt.Errorf("open %q with %s: %w: %s", path, tool, err, strings.TrimSpace(string(output)))
	}
	return nil
}

const lazygitScript = `on run argv
	set launchCommand to (quoted form of item 1 of argv) & " -p " & (quoted form of item 2 of argv)
	tell application id "com.apple.Terminal"
		do script launchCommand
		activate
	end tell
end run`
