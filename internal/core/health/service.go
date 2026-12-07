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

	commonDir, err := s.commonDir(ctx, repoPath)
	if err != nil {
		return report, err
	}
	report.GitObjectsBytes, err = directoryBytes(ctx, filepath.Join(commonDir, "objects"))
	if err != nil {
		return report, err
	}
	report.LFSBytes, err = directoryBytes(ctx, filepath.Join(commonDir, "lfs"))
	if err != nil {
		return report, err
	}

	worktrees, err := s.runner.Run(ctx, repoPath, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return report, err
	}
	for field := range strings.SplitSeq(worktrees, "\x00") {
		if field == "prunable" || strings.HasPrefix(field, "prunable ") {
			report.PrunableWorktrees++
		}
	}
	report.CleanableRefs, err = s.cleanableRefs(ctx, repoPath, commonDir)
	if err != nil {
		return report, err
	}
	for _, ref := range report.CleanableRefs {
		report.CleanableRefCounts[cleanableRefPrefix(ref, s.cfg)]++
	}

	report.FileCount, err = s.fileCount(ctx, repoPath)
	if err != nil {
		return report, err
	}
	for _, key := range s.perfConfigKeys(report.FileCount) {
		value, err := s.runner.Run(ctx, repoPath, "config", "--get", key)
		if err != nil {
			var gitErr *gitexec.GitError
			if !errors.As(err, &gitErr) || gitErr.ExitCode != 1 || gitErr.Stderr != "" {
				return report, err
			}
		}
		if strings.TrimRight(value, "\r\n") != "true" {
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
	reports := make([]model.HealthReport, len(repoPaths))
	var group errgroup.Group
	group.SetLimit(max(1, s.cfg.ScanConcurrency))
	for i, repoPath := range repoPaths {
		group.Go(func() error {
			reports[i], _ = s.CheckRepo(ctx, repoPath)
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

	record := func(action, output string, err error) {
		step := model.MaintenanceStepResult{Action: action, Output: output}
		if err != nil {
			step.Error = err.Error()
		}
		result.Steps = append(result.Steps, step)
	}
	runGit := func(args ...string) {
		action := "git " + strings.Join(args, " ")
		if opts.DryRun {
			record(action, "Dry run", nil)
			return
		}
		output, err := s.runner.Run(ctx, repoPath, args...)
		record(action, output, err)
	}

	if opts.PruneLFS {
		if opts.DryRun {
			record("git lfs prune", "Dry run", nil)
		} else {
			output, err := s.runner.RunLFS(ctx, repoPath, "prune")
			record("git lfs prune", output, err)
		}
	}
	if opts.PruneWorktrees {
		runGit("worktree", "prune")
	}
	if opts.CleanAgentRefs {
		refs, output, err := s.cleanAgentRefs(ctx, repoPath, commonDir, opts.DryRun)
		result.DeletedRefs = refs
		record("git update-ref --stdin", output, err)
	}
	if opts.PackRefs {
		runGit("pack-refs", "--all")
		runGit("commit-graph", "write", "--reachable", "--changed-paths")
	}
	if opts.EnablePerfConfig {
		count, err := s.fileCount(ctx, repoPath)
		if err != nil {
			record("git ls-files --cached --deduplicate -z", "", err)
		} else {
			for _, key := range s.perfConfigKeys(count) {
				runGit("config", "--worktree", "--replace-all", key, "true")
			}
		}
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
	names, err := s.runner.RunLines(ctx, repoPath, "for-each-ref", "--format=%(refname)")
	if err != nil {
		return nil, err
	}
	var refs []string
	var worktreeDir string
	for _, ref := range names {
		if !IsCleanableRef(ref, s.cfg) {
			continue
		}
		refDir := commonDir
		if strings.HasPrefix(ref, "refs/bisect/") || strings.HasPrefix(ref, "refs/rewritten/") || strings.HasPrefix(ref, "refs/worktree/") {
			if worktreeDir == "" {
				output, err := s.runner.Run(ctx, repoPath, "rev-parse", "--absolute-git-dir")
				if err != nil {
					return nil, err
				}
				worktreeDir = strings.TrimSuffix(output, "\n")
			}
			refDir = worktreeDir
		}
		// A symlink in a loose ref or reflog path can alias a protected path.
		refAliased, err := hasSymlink(refDir, ref)
		if err != nil {
			return nil, err
		}
		logAliased, err := hasSymlink(refDir, "logs/"+ref)
		if err != nil {
			return nil, err
		}
		if !refAliased && !logAliased {
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

func hasSymlink(dir, path string) (bool, error) {
	for part := range strings.SplitSeq(path, "/") {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) commonDir(ctx context.Context, repoPath string) (string, error) {
	if repoPath == "" {
		return "", errors.New("repository path is empty")
	}
	output, err := s.runner.Run(ctx, repoPath, "rev-parse", "--path-format=absolute", "--git-common-dir")
	return strings.TrimSuffix(output, "\n"), err
}

func (s *Service) fileCount(ctx context.Context, repoPath string) (int, error) {
	files, err := s.runner.RunBytes(ctx, repoPath, "ls-files", "--cached", "--deduplicate", "-z")
	return bytes.Count(files, []byte{0}), err
}

func (s *Service) perfConfigKeys(fileCount int) []string {
	keys := []string{"core.untrackedCache", "core.commitGraph", "feature.manyFiles"}
	if fileCount >= s.cfg.Health.FSMonitorMinFiles {
		keys = append(keys, "core.fsmonitor")
	}
	return keys
}

func directoryBytes(ctx context.Context, path string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(path)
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
			nested, err := directoryBytes(ctx, filepath.Join(path, entry.Name()))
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
