package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sync/errgroup"

	"grove/internal/config"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

const (
	maxForegroundWorktreeDirtyChecks = 4
	maxBackgroundWorktreeDirtyChecks = 2
)

var ErrWorktreeDirty = errors.New("worktree has uncommitted changes")

type Service struct {
	runner *gitexec.Runner
	cfg    *config.Config
}

type CreateOptions struct {
	Branch     string
	NewBranch  bool
	BaseRef    string
	TargetPath string
}

type RemoveOptions struct {
	Force              bool
	DeleteBranch       bool
	DeleteOnlyIfMerged bool
	// Optional checkout observed by a remote caller before confirmation.
	ExpectedBranch string `json:",omitempty"`
	ExpectedHead   string `json:",omitempty"`
}

func NewService(runner *gitexec.Runner, cfg *config.Config) *Service {
	return &Service{runner: runner, cfg: cfg}
}

func (s *Service) List(ctx context.Context, repoPath string) ([]model.WorktreeInfo, error) {
	return s.list(ctx, repoPath, nil, false)
}

// ListWithStatus reuses a caller's porcelain v2 status for the worktree at repoPath.
func (s *Service) ListWithStatus(ctx context.Context, repoPath string, status gitexec.Status) ([]model.WorktreeInfo, error) {
	return s.list(ctx, repoPath, &status, false)
}

// ListWithoutRepoStatus omits the dirty check for the worktree at repoPath so callers
// can run main repository status concurrently and apply IsDirty once both finish.
func (s *Service) ListWithoutRepoStatus(ctx context.Context, repoPath string) ([]model.WorktreeInfo, error) {
	return s.list(ctx, repoPath, nil, true)
}

func (s *Service) list(ctx context.Context, repoPath string, status *gitexec.Status, skipRepoStatus bool) ([]model.WorktreeInfo, error) {
	if repoPath == "" {
		return nil, errors.New("repository path is empty")
	}
	var output, baseSHA string
	metaGroup, metaCtx := errgroup.WithContext(ctx)
	metaGroup.Go(func() error {
		var err error
		output, err = s.runner.Run(metaCtx, repoPath, "worktree", "list", "--porcelain", "-z")
		return err
	})
	metaGroup.Go(func() error {
		var err error
		_, baseSHA, err = s.defaultBranch(metaCtx, repoPath)
		return err
	})
	if err := metaGroup.Wait(); err != nil {
		return nil, err
	}

	var worktrees []model.WorktreeInfo
	var dirtyIndices []int
	var branchIndices []int
	var branchRefs []string
	branchRefSeen := make(map[string]bool)
	var detachedIndices []int
	var detachedSHAs []string
	detachedSHAIndex := make(map[string]int)

	for entry := range strings.SplitSeq(output, "\x00\x00") {
		if entry == "" {
			continue
		}
		info, bare, initializing := parseEntry(entry)
		idx := len(worktrees)
		info.IsMain = idx == 0
		// Skip status on worktrees Git is still checking out (`locked initializing`).
		if !bare && !info.IsPrunable && !initializing {
			dir, err := os.Stat(info.Path)
			switch {
			case errors.Is(err, fs.ErrNotExist):
			case err != nil:
				return worktrees, err
			case dir.IsDir():
				if samePath(info.Path, repoPath) {
					if !skipRepoStatus {
						if status != nil {
							info.IsDirty = status.StagedCount+status.UnstagedCount+status.UntrackedCount > 0
						} else {
							dirtyIndices = append(dirtyIndices, idx)
						}
					}
				} else {
					dirtyIndices = append(dirtyIndices, idx)
				}
			}
		}
		if baseSHA != "" && info.HeadSHA != "" {
			if info.HeadSHA == baseSHA {
				info.IsMerged = true
			} else if info.Branch != "" && !strings.ContainsAny(info.Branch, "*?[") {
				branchIndices = append(branchIndices, idx)
				ref := "refs/heads/" + info.Branch
				if !branchRefSeen[ref] {
					branchRefSeen[ref] = true
					branchRefs = append(branchRefs, ref)
				}
			} else {
				detachedIndices = append(detachedIndices, idx)
				if _, ok := detachedSHAIndex[info.HeadSHA]; !ok {
					detachedSHAIndex[info.HeadSHA] = len(detachedSHAs)
					detachedSHAs = append(detachedSHAs, info.HeadSHA)
				}
			}
		}
		worktrees = append(worktrees, info)
	}

	if len(dirtyIndices) == 0 && len(branchRefs) == 0 && len(detachedSHAs) == 0 {
		return worktrees, nil
	}

	var mergedRefs map[string]bool
	detachedMerged := make([]bool, len(detachedSHAs))
	group, gctx := errgroup.WithContext(ctx)
	if len(dirtyIndices) > 0 {
		dirtyLimit := maxForegroundWorktreeDirtyChecks
		if gitexec.IsBackground(ctx) {
			dirtyLimit = maxBackgroundWorktreeDirtyChecks
		}
		group.Go(func() error {
			dirtyGroup, dirtyCtx := errgroup.WithContext(gctx)
			dirtyGroup.SetLimit(dirtyLimit)
			for _, idx := range dirtyIndices {
				path := worktrees[idx].Path
				dirtyGroup.Go(func() error {
					dirty, err := s.isDirty(dirtyCtx, path, skipRepoStatus)
					if err != nil {
						return err
					}
					worktrees[idx].IsDirty = dirty
					return nil
				})
			}
			return dirtyGroup.Wait()
		})
	}
	if len(branchRefs) > 0 {
		group.Go(func() error {
			args := append([]string{"for-each-ref", "--merged=" + baseSHA, "--format=%(refname)"}, branchRefs...)
			lines, err := s.runner.RunLines(gctx, repoPath, args...)
			if err != nil {
				return err
			}
			mergedRefs = make(map[string]bool, len(lines))
			for _, line := range lines {
				mergedRefs[line] = true
			}
			return nil
		})
	}
	for k, sha := range detachedSHAs {
		group.Go(func() error {
			merged, err := s.isMerged(gctx, repoPath, sha, baseSHA)
			if err != nil {
				return err
			}
			detachedMerged[k] = merged
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return worktrees, err
	}
	for _, idx := range branchIndices {
		worktrees[idx].IsMerged = mergedRefs["refs/heads/"+worktrees[idx].Branch]
	}
	for _, idx := range detachedIndices {
		worktrees[idx].IsMerged = detachedMerged[detachedSHAIndex[worktrees[idx].HeadSHA]]
	}
	return worktrees, nil
}

func parseEntry(entry string) (model.WorktreeInfo, bool, bool) {
	var info model.WorktreeInfo
	var bare, initializing bool
	for field := range strings.SplitSeq(entry, "\x00") {
		key, value, _ := strings.Cut(field, " ")
		switch key {
		case "worktree":
			info.Path = filepath.Clean(value)
		case "HEAD":
			if strings.Trim(value, "0") != "" {
				info.HeadSHA = value
			}
		case "branch":
			info.Branch = strings.TrimPrefix(value, "refs/heads/")
		case "detached":
			info.IsDetached = true
		case "bare":
			bare = true
		case "locked":
			info.Locked = true
			if strings.TrimSpace(value) == "initializing" {
				initializing = true
			}
		case "prunable":
			info.IsPrunable = true
		}
	}
	return info, bare, initializing
}

func (s *Service) status(ctx context.Context, path string) (gitexec.Status, error) {
	output, err := s.runner.RunBytes(ctx, path, "--no-optional-locks", "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return gitexec.Status{}, err
	}
	return gitexec.ParseStatusPorcelainV2(output)
}

func (s *Service) isDirty(ctx context.Context, path string, allowBoundedOptionalLock bool) (bool, error) {
	if allowBoundedOptionalLock {
		output, err := s.runner.RunSummaryStatusBytes(ctx, path, "--porcelain", "--no-renames", "-z", "--untracked-files=normal", "--ignore-submodules=none")
		return len(output) > 0, err
	}
	output, err := s.runner.RunBytes(ctx, path, "--no-optional-locks", "status", "--porcelain", "--no-renames", "-z", "--untracked-files=normal", "--ignore-submodules=none")
	return len(output) > 0, err
}

func (s *Service) DetectDefaultBranch(ctx context.Context, repoPath string) string {
	ref, _, _ := s.defaultBranch(ctx, repoPath)
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/")
}

func (s *Service) defaultBranch(ctx context.Context, repoPath string) (ref, sha string, err error) {
	if repoPath == "" {
		return "", "", errors.New("repository path is empty")
	}
	candidates := []string{"refs/heads/develop", "refs/heads/main", "refs/heads/master", "refs/remotes/origin/HEAD"}
	args := append([]string{"for-each-ref", "--format=%(refname) %(objectname) %(symref)"}, candidates...)
	output, err := s.runner.Run(ctx, repoPath, args...)
	if err != nil {
		return "", "", err
	}
	for _, candidate := range candidates {
		for line := range strings.SplitSeq(output, "\n") {
			name, rest, _ := strings.Cut(line, " ")
			if name != candidate {
				continue
			}
			object, target, _ := strings.Cut(rest, " ")
			if strings.HasPrefix(name, "refs/heads/") {
				return name, object, nil
			}
			if strings.HasPrefix(target, "refs/remotes/origin/") {
				return target, object, nil
			}
		}
	}
	return "", "", nil
}

func (s *Service) isMerged(ctx context.Context, repoPath, headSHA, baseSHA string) (bool, error) {
	if headSHA == "" || baseSHA == "" {
		return false, nil
	}
	if headSHA == baseSHA {
		return true, nil
	}
	_, err := s.runner.Run(ctx, repoPath, "merge-base", "--is-ancestor", headSHA, baseSHA)
	var gitErr *gitexec.GitError
	if errors.As(err, &gitErr) && gitErr.ExitCode == 1 && ctx.Err() == nil {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) Create(ctx context.Context, repoPath string, opts CreateOptions) (model.WorktreeInfo, error) {
	var info model.WorktreeInfo
	if repoPath == "" {
		return info, errors.New("repository path is empty")
	}
	if strings.TrimSpace(opts.Branch) == "" || strings.HasPrefix(opts.Branch, "-") {
		return info, fmt.Errorf("invalid branch name %q", opts.Branch)
	}
	repoPath, err := filepath.Abs(repoPath)
	if err != nil {
		return info, err
	}
	target := opts.TargetPath
	if target == "" {
		template := "{repo}-{branch}"
		if s.cfg != nil && s.cfg.WorktreeTemplate != "" {
			template = s.cfg.WorktreeTemplate
		}
		target = strings.NewReplacer("{repo}", filepath.Base(repoPath), "{branch}", strings.ReplaceAll(opts.Branch, "/", "-")).Replace(template)
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(repoPath), target)
		}
	} else if !filepath.IsAbs(target) {
		target = filepath.Join(repoPath, target)
	}
	target = filepath.Clean(target)
	if _, err := os.Lstat(target); err == nil {
		return info, fmt.Errorf("worktree target already exists: %q", target)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return info, err
	}

	var (
		checkErr  error
		baseRef   string
		baseSHA   string
		baseErr   error
		verifyErr error
	)
	preflight, pctx := errgroup.WithContext(ctx)
	preflight.Go(func() error {
		if _, err := s.runner.Run(pctx, repoPath, "check-ref-format", "refs/heads/"+opts.Branch); err != nil {
			checkErr = fmt.Errorf("invalid branch name %q: %w", opts.Branch, err)
			return checkErr
		}
		return nil
	})
	preflight.Go(func() error {
		var err error
		baseRef, baseSHA, err = s.defaultBranch(pctx, repoPath)
		baseErr = err
		return err
	})
	if !opts.NewBranch {
		preflight.Go(func() error {
			if _, err := s.runner.Run(pctx, repoPath, "show-ref", "--verify", "--quiet", "refs/heads/"+opts.Branch); err != nil {
				verifyErr = fmt.Errorf("verify local branch %q: %w", opts.Branch, err)
				return verifyErr
			}
			return nil
		})
	}
	if groupErr := preflight.Wait(); groupErr != nil {
		for _, e := range []error{checkErr, baseErr, verifyErr} {
			if e != nil && (!errors.Is(e, context.Canceled) || ctx.Err() != nil) {
				return info, e
			}
		}
		return info, groupErr
	}

	args := []string{"worktree", "add"}
	if opts.NewBranch {
		args = append(args, "-b", opts.Branch, "--", target)
		if opts.BaseRef != "" {
			args = append(args, opts.BaseRef)
		} else if baseRef != "" {
			args = append(args, baseRef)
		}
	} else {
		args = append(args, "--", target, opts.Branch)
	}
	if _, err := s.runner.Run(ctx, repoPath, args...); err != nil {
		return info, err
	}
	info.Path = target
	info.Branch = opts.Branch
	if realPath, err := filepath.EvalSymlinks(target); err == nil {
		info.Path = realPath
	}
	status, err := s.status(ctx, info.Path)
	if err != nil {
		return info, fmt.Errorf("worktree created at %q but status failed: %w", info.Path, err)
	}
	info.Branch, info.HeadSHA, info.IsDetached = status.Branch, status.HeadSHA, status.Detached
	info.IsDirty = status.StagedCount+status.UnstagedCount+status.UntrackedCount > 0
	info.IsMerged, err = s.isMerged(ctx, repoPath, info.HeadSHA, baseSHA)
	if err != nil {
		return info, fmt.Errorf("worktree created at %q but merge check failed: %w", info.Path, err)
	}
	return info, nil
}

func (s *Service) SafeRemove(ctx context.Context, repoPath, worktreePath string, opts RemoveOptions) (err error) {
	if repoPath == "" || worktreePath == "" {
		return errors.New("repository and worktree paths are required")
	}
	if samePath(repoPath, worktreePath) {
		return errors.New("cannot remove the worktree used as the repository path")
	}
	output, err := s.runner.Run(ctx, repoPath, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return err
	}
	index := 0
	for entry := range strings.SplitSeq(output, "\x00\x00") {
		if entry == "" {
			continue
		}
		info, _, _ := parseEntry(entry)
		info.IsMain = index == 0
		index++
		if !samePath(info.Path, worktreePath) {
			continue
		}
		if info.IsMain {
			return errors.New("cannot remove the main worktree")
		}
		if opts.ExpectedBranch != "" || opts.ExpectedHead != "" {
			if info.Path != worktreePath || info.Locked || info.IsPrunable || info.IsDetached || info.Branch != opts.ExpectedBranch || info.HeadSHA != opts.ExpectedHead {
				return errors.New("worktree checkout changed since confirmation")
			}
			// The registration can survive a directory being moved aside and
			// another repository taking its place, even at the same commit.
			common, err := s.runner.Run(ctx, repoPath, "rev-parse", "--path-format=absolute", "--git-common-dir")
			if err != nil {
				return err
			}
			target, err := s.runner.Run(ctx, info.Path, "rev-parse", "--path-format=absolute", "--git-common-dir")
			if err != nil {
				return err
			}
			common, target = strings.TrimSuffix(common, "\n"), strings.TrimSuffix(target, "\n")
			if !filepath.IsAbs(common) || !filepath.IsAbs(target) || !samePath(common, target) {
				return errors.New("worktree no longer belongs to this repository")
			}
		}
		args := []string{"worktree", "remove"}
		if opts.Force {
			args = append(args, "--force")
		} else if info.IsPrunable {
			// A prunable registration can point to a missing checkout or a replaced directory.
			if _, err := os.Lstat(info.Path); !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("cannot safely remove prunable worktree at %q", info.Path)
			}
		}
		checkDirty := !opts.Force && !info.IsPrunable
		checkMerged := opts.DeleteBranch && opts.DeleteOnlyIfMerged && info.Branch != "" && !info.IsDetached
		if checkDirty || checkMerged {
			var dirtyErr error
			preflight, pctx := errgroup.WithContext(ctx)
			if checkDirty {
				preflight.Go(func() error {
					dirty, err := s.isDirty(pctx, info.Path, false)
					if err != nil {
						dirtyErr = err
						return err
					}
					if dirty {
						dirtyErr = ErrWorktreeDirty
						return ErrWorktreeDirty
					}
					return nil
				})
			}
			if checkMerged {
				preflight.Go(func() error {
					_, baseSHA, err := s.defaultBranch(pctx, repoPath)
					if err != nil {
						return err
					}
					info.IsMerged, err = s.isMerged(pctx, repoPath, info.HeadSHA, baseSHA)
					return err
				})
			}
			if groupErr := preflight.Wait(); groupErr != nil {
				if dirtyErr != nil && (!errors.Is(dirtyErr, context.Canceled) || ctx.Err() != nil) {
					return dirtyErr
				}
				return groupErr
			}
		}
		defer func() {
			_, pruneErr := s.runner.Run(ctx, repoPath, "worktree", "prune")
			err = errors.Join(err, pruneErr)
		}()
		s.runner.EvictCatFile(info.Path)
		if _, err := s.runner.Run(ctx, repoPath, append(args, "--", info.Path)...); err != nil {
			return err
		}
		if !opts.DeleteBranch || info.Branch == "" || info.IsDetached || (opts.DeleteOnlyIfMerged && !info.IsMerged) {
			return nil
		}
		flag := "-d"
		if opts.Force && !opts.DeleteOnlyIfMerged {
			flag = "-D"
		}
		if _, err := s.runner.Run(ctx, repoPath, "branch", flag, "--", info.Branch); err != nil {
			return fmt.Errorf("worktree removed but branch %q was not deleted: %w", info.Branch, err)
		}
		return nil
	}
	return fmt.Errorf("worktree %q is not registered in repository %q", worktreePath, repoPath)
}

func samePath(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA == nil && errB == nil && absA == absB {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}
