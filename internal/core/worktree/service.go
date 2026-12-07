package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"grove/internal/config"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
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
}

func NewService(runner *gitexec.Runner, cfg *config.Config) *Service {
	return &Service{runner: runner, cfg: cfg}
}

func (s *Service) List(ctx context.Context, repoPath string) ([]model.WorktreeInfo, error) {
	return s.list(ctx, repoPath, nil)
}

// ListWithStatus reuses a caller's porcelain v2 status for the worktree at repoPath.
func (s *Service) ListWithStatus(ctx context.Context, repoPath string, status gitexec.Status) ([]model.WorktreeInfo, error) {
	return s.list(ctx, repoPath, &status)
}

func (s *Service) list(ctx context.Context, repoPath string, status *gitexec.Status) ([]model.WorktreeInfo, error) {
	if repoPath == "" {
		return nil, errors.New("repository path is empty")
	}
	output, err := s.runner.Run(ctx, repoPath, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	_, baseSHA, err := s.defaultBranch(ctx, repoPath)
	if err != nil {
		return nil, err
	}

	var worktrees []model.WorktreeInfo
	for entry := range strings.SplitSeq(output, "\x00\x00") {
		if entry == "" {
			continue
		}
		info, bare := parseEntry(entry)
		info.IsMain = len(worktrees) == 0
		if !bare && !info.IsPrunable {
			dir, err := os.Stat(info.Path)
			switch {
			case errors.Is(err, fs.ErrNotExist):
			case err != nil:
				return worktrees, err
			case dir.IsDir():
				current := status
				if current == nil || !samePath(info.Path, repoPath) {
					value, err := s.status(ctx, info.Path)
					if err != nil {
						return worktrees, err
					}
					current = &value
				}
				info.IsDirty = current.StagedCount+current.UnstagedCount+current.UntrackedCount > 0
			}
		}
		info.IsMerged, err = s.isMerged(ctx, repoPath, info.HeadSHA, baseSHA)
		if err != nil {
			return worktrees, err
		}
		worktrees = append(worktrees, info)
	}
	return worktrees, nil
}

func parseEntry(entry string) (model.WorktreeInfo, bool) {
	var info model.WorktreeInfo
	var bare bool
	for field := range strings.SplitSeq(entry, "\x00") {
		key, value, _ := strings.Cut(field, " ")
		switch key {
		case "worktree":
			info.Path = value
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
		case "prunable":
			info.IsPrunable = true
		}
	}
	return info, bare
}

func (s *Service) status(ctx context.Context, path string) (gitexec.Status, error) {
	output, err := s.runner.RunBytes(ctx, path, "--no-optional-locks", "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return gitexec.Status{}, err
	}
	return gitexec.ParseStatusPorcelainV2(output)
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
	if _, err := s.runner.Run(ctx, repoPath, "check-ref-format", "refs/heads/"+opts.Branch); err != nil {
		return info, fmt.Errorf("invalid branch name %q: %w", opts.Branch, err)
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

	baseRef, baseSHA, err := s.defaultBranch(ctx, repoPath)
	if err != nil {
		return info, err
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
		if _, err := s.runner.Run(ctx, repoPath, "show-ref", "--verify", "--quiet", "refs/heads/"+opts.Branch); err != nil {
			return info, fmt.Errorf("verify local branch %q: %w", opts.Branch, err)
		}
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
	worktrees, err := s.List(ctx, repoPath)
	if err != nil {
		return err
	}
	for _, info := range worktrees {
		if !samePath(info.Path, worktreePath) {
			continue
		}
		if info.IsMain {
			return errors.New("cannot remove the main worktree")
		}
		args := []string{"worktree", "remove"}
		if opts.Force {
			args = append(args, "--force")
		} else if info.IsPrunable {
			// A prunable registration can point to a missing checkout or a replaced directory.
			if _, err := os.Lstat(info.Path); !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("cannot safely remove prunable worktree at %q", info.Path)
			}
		} else {
			if info.IsDirty {
				return ErrWorktreeDirty
			}
			output, err := s.runner.Run(ctx, info.Path, "--no-optional-locks", "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
			if err != nil {
				return err
			}
			if output != "" {
				return ErrWorktreeDirty
			}
		}
		defer func() {
			_, pruneErr := s.runner.Run(ctx, repoPath, "worktree", "prune")
			err = errors.Join(err, pruneErr)
		}()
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
