package health

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"golang.org/x/sync/errgroup"

	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

const protectedRefPrefixes = "refs/heads/ refs/remotes/ refs/tags/ refs/stash refs/orca/ refs/archive/"

type Service struct {
	runner *gitexec.Runner
	cfg    *config.Config
	bus    *eventbus.Bus
}

func NewService(runner *gitexec.Runner, cfg *config.Config, bus *eventbus.Bus) *Service {
	return &Service{runner: runner, cfg: cfg, bus: bus}
}

// IsCleanableRef reports whether a ref name is valid and eligible for agent ref cleanup.
func IsCleanableRef(ref string, cfg *config.Config) bool {
	return cleanableRefPrefix(ref, cfg) != ""
}

func cleanableRefPrefix(ref string, cfg *config.Config) string {
	if cfg == nil || !strings.HasPrefix(ref, "refs/") {
		return ""
	}
	// Ref paths may be case-insensitive on disk.
	folded := strings.ToLower(ref)
	for prefix := range strings.FieldsSeq(protectedRefPrefixes) {
		if folded == prefix || (strings.HasSuffix(prefix, "/") && strings.HasPrefix(folded, prefix)) {
			return ""
		}
	}
	for _, prefix := range cfg.Health.ProtectedRefPrefixes {
		if strings.HasPrefix(folded, strings.ToLower(prefix)) {
			return ""
		}
	}

	for _, prefix := range cfg.Health.CleanableRefPrefixes {
		if prefix != "" && strings.HasPrefix(ref, prefix) && validRefName(ref) {
			return prefix
		}
	}
	return ""
}

func validRefName(ref string) bool {
	if strings.ContainsAny(ref, "~^:?*[\\") || strings.Contains(ref, "..") ||
		strings.Contains(ref, "@{") || strings.HasSuffix(ref, ".") ||
		strings.ContainsFunc(ref, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	for part := range strings.SplitSeq(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func (s *Service) CheckRepo(ctx context.Context, repoPath string) (report model.HealthReport, err error) {
	report = model.HealthReport{
		RepoPath:           repoPath,
		RepoName:           filepath.Base(repoPath),
		CleanableRefCounts: make(map[string]int),
		Status:             model.HealthOK,
	}
	defer func() {
		if err != nil {
			report.Status = model.HealthError
			report.Issues = append(report.Issues, err.Error())
		}
	}()

	var (
		gitObjectsBytes   int64
		lfsBytes          int64
		prunableWorktrees int
		cleanableRefs     []string
		fileCount         int
		perfValues        map[string]string
	)
	group, gctx := errgroup.WithContext(ctx)
	group.Go(func() error {
		worktrees, err := s.runner.Run(gctx, repoPath, "worktree", "list", "--porcelain", "-z")
		if err != nil {
			return err
		}
		for field := range strings.SplitSeq(worktrees, "\x00") {
			if field == "prunable" || strings.HasPrefix(field, "prunable ") {
				prunableWorktrees++
			}
		}
		return nil
	})
	group.Go(func() error {
		var err error
		fileCount, err = s.fileCount(gctx, repoPath)
		return err
	})
	group.Go(func() error {
		var err error
		perfValues, err = s.perfConfigValues(gctx, repoPath)
		return err
	})
	group.Go(func() error {
		commonDir, err := s.commonDir(gctx, repoPath)
		if err != nil {
			return err
		}
		sub, sctx := errgroup.WithContext(gctx)
		sub.Go(func() error {
			var err error
			gitObjectsBytes, err = directoryBytes(sctx, filepath.Join(commonDir, "objects"))
			return err
		})
		sub.Go(func() error {
			var err error
			lfsBytes, err = directoryBytes(sctx, filepath.Join(commonDir, "lfs"))
			return err
		})
		sub.Go(func() error {
			var err error
			cleanableRefs, err = s.cleanableRefs(sctx, repoPath, commonDir)
			return err
		})
		return sub.Wait()
	})
	if err = group.Wait(); err != nil {
		return report, err
	}

	report.GitObjectsBytes = gitObjectsBytes
	report.LFSBytes = lfsBytes
	report.PrunableWorktrees = prunableWorktrees
	report.CleanableRefs = cleanableRefs
	for _, ref := range report.CleanableRefs {
		report.CleanableRefCounts[cleanableRefPrefix(ref, s.cfg)]++
	}
	report.FileCount = fileCount
	for _, key := range s.perfConfigKeys(report.FileCount) {
		if perfValues[strings.ToLower(key)] != "true" {
			report.MissingPerfConfig = append(report.MissingPerfConfig, key)
		}
	}

	const mib = 1024 * 1024
	if report.GitObjectsBytes/mib >= int64(s.cfg.Health.WarnGitMB) {
		report.Issues = append(report.Issues, fmt.Sprintf("Git objects use %d bytes (warning threshold %d MiB)", report.GitObjectsBytes, s.cfg.Health.WarnGitMB))
	}
	if report.LFSBytes/mib >= int64(s.cfg.Health.WarnLFSmb) {
		report.Issues = append(report.Issues, fmt.Sprintf("LFS storage uses %d bytes (warning threshold %d MiB)", report.LFSBytes, s.cfg.Health.WarnLFSmb))
	}
	if report.PrunableWorktrees > 0 {
		report.Issues = append(report.Issues, fmt.Sprintf("%d prunable worktrees", report.PrunableWorktrees))
	}
	if len(report.CleanableRefs) > 0 {
		report.Issues = append(report.Issues, fmt.Sprintf("%d cleanable agent refs", len(report.CleanableRefs)))
	}
	if len(report.MissingPerfConfig) > 0 {
		report.Issues = append(report.Issues, "Performance settings to enable: "+strings.Join(report.MissingPerfConfig, ", "))
	}
	if len(report.Issues) > 0 {
		report.Status = model.HealthWarn
	}
	return report, nil
}

func (s *Service) CheckAll(ctx context.Context, repoPaths []string) ([]model.HealthReport, error) {
	bgCtx := gitexec.WithBackground(ctx)
	reports := make([]model.HealthReport, len(repoPaths))
	var group errgroup.Group
	group.SetLimit(max(1, s.cfg.ScanConcurrency))
	for i, repoPath := range repoPaths {
		group.Go(func() error {
			reports[i], _ = s.CheckRepo(bgCtx, repoPath)
			return ctx.Err()
		})
	}
	return reports, group.Wait()
}

// RunMaintenance records individual command failures in Steps so other selected steps can still run.
func (s *Service) RunMaintenance(ctx context.Context, repoPath string, opts model.MaintenanceOptions) (result model.MaintenanceResult, err error) {
	result = model.MaintenanceResult{RepoPath: repoPath, DryRun: opts.DryRun}
	if s.bus != nil {
		defer func() {
			snapshot := result
			snapshot.Steps = slices.Clone(result.Steps)
			snapshot.DeletedRefs = slices.Clone(result.DeletedRefs)
			s.bus.Publish(model.Event{
				Type:        model.EventMaintenanceCompleted,
				At:          time.Now(),
				RepoPath:    repoPath,
				Maintenance: &snapshot,
				Err:         err,
			})
		}()
	}
	commonDir, err := s.commonDir(ctx, repoPath)
	if err != nil {
		return result, err
	}

	makeStep := func(action, output string, stepErr error) model.MaintenanceStepResult {
		step := model.MaintenanceStepResult{Action: action, Output: output}
		if stepErr != nil {
			step.Error = stepErr.Error()
		}
		return step
	}
	record := func(action, output string, stepErr error) {
		result.Steps = append(result.Steps, makeStep(action, output, stepErr))
	}
	execGitStep := func(args ...string) model.MaintenanceStepResult {
		action := "git " + strings.Join(args, " ")
		if opts.DryRun {
			return makeStep(action, "Dry run", nil)
		}
		output, stepErr := s.runner.Run(ctx, repoPath, args...)
		return makeStep(action, output, stepErr)
	}
	runGit := func(args ...string) {
		result.Steps = append(result.Steps, execGitStep(args...))
	}

	// Start read-only fileCount early so it overlaps with prune/ref cleanup/pack-refs.
	var (
		fileCount     int
		fileCountErr  error
		fileCountDone chan struct{}
	)
	if opts.EnablePerfConfig {
		fileCountDone = make(chan struct{})
		go func() {
			defer close(fileCountDone)
			fileCount, fileCountErr = s.fileCount(ctx, repoPath)
		}()
	}

	if opts.PruneLFS {
		if opts.DryRun {
			record("git lfs prune", "Dry run", nil)
		} else {
			output, stepErr := s.runner.RunLFS(ctx, repoPath, "prune")
			record("git lfs prune", output, stepErr)
		}
	}
	if opts.PruneWorktrees {
		runGit("worktree", "prune")
	}
	if opts.CleanAgentRefs {
		refs, output, stepErr := s.cleanAgentRefs(ctx, repoPath, commonDir, opts.DryRun)
		result.DeletedRefs = refs
		record("git update-ref --stdin", output, stepErr)
	}
	if opts.PackRefs {
		runGit("pack-refs", "--all")
	}

	// commit-graph writes objects/info/commit-graph while EnablePerfConfig writes
	// git config; both can overlap after pack-refs and join before GC.
	var (
		commitGraphStep model.MaintenanceStepResult
		perfSteps       []model.MaintenanceStepResult
		overlap         sync.WaitGroup
	)
	if opts.PackRefs {
		overlap.Add(1)
		go func() {
			defer overlap.Done()
			commitGraphStep = execGitStep("commit-graph", "write", "--reachable", "--changed-paths")
		}()
	}
	if opts.EnablePerfConfig {
		overlap.Add(1)
		go func() {
			defer overlap.Done()
			<-fileCountDone
			if fileCountErr != nil {
				perfSteps = append(perfSteps, makeStep("git ls-files --cached --deduplicate -z", "", fileCountErr))
				return
			}
			for _, key := range s.perfConfigKeys(fileCount) {
				perfSteps = append(perfSteps, execGitStep("config", "--worktree", "--replace-all", key, "true"))
			}
		}()
	}
	overlap.Wait()
	if opts.PackRefs {
		result.Steps = append(result.Steps, commitGraphStep)
	}
	if opts.EnablePerfConfig {
		result.Steps = append(result.Steps, perfSteps...)
	}

	if opts.FullGC {
		runGit("gc", "--prune=now")
	} else if opts.GC {
		runGit("gc", "--auto")
	}
	return result, ctx.Err()
}

func (s *Service) cleanAgentRefs(ctx context.Context, repoPath, commonDir string, dryRun bool) ([]string, string, error) {
	refs, err := s.cleanableRefs(ctx, repoPath, commonDir)
	if err != nil {
		return nil, "", err
	}
	refs = slices.DeleteFunc(refs, func(ref string) bool { return !IsCleanableRef(ref, s.cfg) })
	if len(refs) == 0 {
		return nil, "No cleanable refs", nil
	}
	if dryRun {
		return refs, "Dry run", nil
	}
	var payload strings.Builder
	for _, ref := range refs {
		// Apply this option to every delete so a symbolic ref cannot delete its target.
		payload.WriteString("option no-deref\ndelete " + ref + "\n")
	}
	output, err := s.runner.RunWithStdin(ctx, repoPath, []byte(payload.String()), "update-ref", "--stdin")
	if err != nil {
		return nil, output, err
	}
	return refs, output, nil
}

func (s *Service) cleanableRefs(ctx context.Context, repoPath, commonDir string) ([]string, error) {
	if s.cfg == nil {
		return nil, nil
	}
	var patterns []string
	canFilter := true
	hasNonEmpty := false
	for _, prefix := range s.cfg.Health.CleanableRefPrefixes {
		if prefix == "" {
			continue
		}
		hasNonEmpty = true
		if strings.HasPrefix(prefix, "refs/") && strings.HasSuffix(prefix, "/") && !strings.ContainsAny(prefix, "*?[") {
			patterns = append(patterns, prefix)
		} else {
			canFilter = false
		}
	}
	if !hasNonEmpty {
		return nil, nil
	}
	args := []string{"for-each-ref", "--format=%(refname)"}
	if canFilter {
		args = append(args, patterns...)
	}
	names, err := s.runner.RunLines(ctx, repoPath, args...)
	if err != nil {
		return nil, err
	}
	var refs []string
	var worktreeDir string
	lstatCache := make(map[string]lstatOutcome)
	for _, ref := range names {
		if !IsCleanableRef(ref, s.cfg) {
			continue
		}
		refDir := commonDir
		if strings.HasPrefix(ref, "refs/bisect/") || strings.HasPrefix(ref, "refs/rewritten/") || strings.HasPrefix(ref, "refs/worktree/") {
			if worktreeDir == "" {
				if resolved, ok := gitexec.ResolveGitDir(repoPath); ok {
					worktreeDir = resolved
				} else {
					output, err := s.runner.Run(ctx, repoPath, "rev-parse", "--absolute-git-dir")
					if err != nil {
						return nil, err
					}
					worktreeDir = strings.TrimSuffix(output, "\n")
				}
			}
			refDir = worktreeDir
		}
		// A symlink in a loose ref or reflog path can alias a protected path.
		refAliased, err := hasSymlink(refDir, ref, lstatCache)
		if err != nil {
			return nil, err
		}
		logAliased, err := hasSymlink(refDir, "logs/"+ref, lstatCache)
		if err != nil {
			return nil, err
		}
		if !refAliased && !logAliased {
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

type lstatOutcome struct {
	symlink bool
	missing bool
	err     error
}

func hasSymlink(dir, path string, cache map[string]lstatOutcome) (bool, error) {
	for part := range strings.SplitSeq(path, "/") {
		dir = filepath.Join(dir, part)
		res, ok := cache[dir]
		if !ok {
			info, err := os.Lstat(dir)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				res = lstatOutcome{missing: true}
			case err != nil:
				res = lstatOutcome{err: err}
			default:
				res = lstatOutcome{symlink: info.Mode()&os.ModeSymlink != 0}
			}
			cache[dir] = res
		}
		if res.missing {
			return false, nil
		}
		if res.err != nil {
			return false, res.err
		}
		if res.symlink {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) commonDir(ctx context.Context, repoPath string) (string, error) {
	if repoPath == "" {
		return "", errors.New("repository path is empty")
	}
	if common, ok := gitexec.ResolveCommonDir(repoPath); ok {
		return common, nil
	}
	output, err := s.runner.Run(ctx, repoPath, "rev-parse", "--path-format=absolute", "--git-common-dir")
	return strings.TrimSuffix(output, "\n"), err
}

type nulCounter struct {
	count int
}

func (c *nulCounter) Write(p []byte) (int, error) {
	c.count += bytes.Count(p, []byte{0})
	return len(p), nil
}

func (s *Service) fileCount(ctx context.Context, repoPath string) (int, error) {
	var counter nulCounter
	err := s.runner.RunTo(ctx, repoPath, &counter, "ls-files", "--cached", "--deduplicate", "-z")
	return counter.count, err
}

func (s *Service) perfConfigValues(ctx context.Context, repoPath string) (map[string]string, error) {
	raw, err := s.runner.Run(ctx, repoPath, "config", "--null", "--get-regexp", `^(core\.(untrackedcache|commitgraph|fsmonitor)|feature\.manyfiles)$`)
	if err != nil {
		var gitErr *gitexec.GitError
		if !errors.As(err, &gitErr) || gitErr.ExitCode != 1 || gitErr.Stderr != "" {
			return nil, err
		}
		return nil, nil
	}
	values := make(map[string]string, 4)
	for entry := range strings.SplitSeq(raw, "\x00") {
		if entry == "" {
			continue
		}
		key, value, hasValue := strings.Cut(entry, "\n")
		if !hasValue {
			values[strings.ToLower(key)] = ""
			continue
		}
		// Last entry wins, matching git config --get precedence across config layers.
		values[strings.ToLower(key)] = strings.TrimRight(value, "\r\n")
	}
	return values, nil
}

func (s *Service) perfConfigKeys(fileCount int) []string {
	keys := []string{"core.untrackedCache", "core.commitGraph", "feature.manyFiles"}
	if fileCount >= s.cfg.Health.FSMonitorMinFiles {
		keys = append(keys, "core.fsmonitor")
	}
	return keys
}

func directoryBytes(ctx context.Context, path string) (int64, error) {
	return directoryBytesDepth(ctx, path, 0)
}

func directoryBytesDepth(ctx context.Context, path string, depth int) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	entries, err := readDirUnsorted(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var size int64
	var subdirs []string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		switch {
		case entry.IsDir():
			subdirs = append(subdirs, filepath.Join(path, entry.Name()))
		case entry.Type().IsRegular():
			info, err := entry.Info()
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return 0, err
			}
			size += info.Size()
		}
	}
	if len(subdirs) == 0 {
		return size, nil
	}
	if len(subdirs) <= 2 && depth < 2 {
		for _, subdir := range subdirs {
			nested, err := directoryBytesDepth(ctx, subdir, depth+1)
			if err != nil {
				return 0, err
			}
			size += nested
		}
		return size, nil
	}
	if len(subdirs) == 1 {
		nested, err := directoryBytesSeq(ctx, subdirs[0])
		return size + nested, err
	}
	var total atomic.Int64
	total.Store(size)
	group, gctx := errgroup.WithContext(ctx)
	group.SetLimit(min(6, len(subdirs)))
	for _, subdir := range subdirs {
		group.Go(func() error {
			nested, err := directoryBytesSeq(gctx, subdir)
			if err != nil {
				return err
			}
			total.Add(nested)
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return 0, err
	}
	return total.Load(), nil
}

func directoryBytesSeq(ctx context.Context, path string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	entries, err := readDirUnsorted(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var size int64
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		switch {
		case entry.IsDir():
			nested, err := directoryBytesSeq(ctx, filepath.Join(path, entry.Name()))
			if err != nil {
				return 0, err
			}
			size += nested
		case entry.Type().IsRegular():
			info, err := entry.Info()
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return 0, err
			}
			size += info.Size()
		}
	}
	return size, nil
}

func readDirUnsorted(path string) ([]fs.DirEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	return entries, err
}
