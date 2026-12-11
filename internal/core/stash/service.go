package stash

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

type Service struct {
	runner *gitexec.Runner
	diffs  *diff.Service
}

func NewService(runner *gitexec.Runner, cfg *config.Config, hl *highlight.Highlighter) *Service {
	return NewServiceWithDiff(runner, diff.NewService(runner, cfg, hl))
}

func NewServiceWithDiff(runner *gitexec.Runner, diffs *diff.Service) *Service {
	if diffs == nil {
		diffs = diff.NewService(runner, nil, nil)
	}
	return &Service{runner: runner, diffs: diffs}
}

type SaveOptions struct {
	Message          string
	IncludeUntracked bool
	Paths            []string
}

func (s *Service) List(ctx context.Context, repoPath string) ([]model.StashItem, error) {
	const format = "--format=%gd%x1f%H%x1f%aI%x1f%gs"
	lines, err := s.runner.RunLines(ctx, repoPath, "stash", "list", "--no-color", "--no-notes", "--no-show-signature", format)
	if err != nil {
		return nil, err
	}
	items := make([]model.StashItem, 0, len(lines))
	for _, line := range lines {
		fields := strings.SplitN(line, "\x1f", 4)
		if len(fields) != 4 {
			return nil, fmt.Errorf("incomplete Git stash record")
		}
		ref := strings.TrimPrefix(fields[0], "refs/")
		index, err := stashIndex(ref)
		if err != nil {
			return nil, err
		}
		date, err := time.Parse(time.RFC3339, fields[2])
		if err != nil {
			return nil, fmt.Errorf("parse date for %s: %w", ref, err)
		}
		item := model.StashItem{Ref: ref, Index: index, Hash: fields[1], Date: date, Message: fields[3]}
		subject, known := strings.CutPrefix(item.Message, "On ")
		if !known {
			subject, known = strings.CutPrefix(item.Message, "WIP on ")
		}
		if branch, message, ok := strings.Cut(subject, ": "); known && ok {
			item.Branch, item.Message = branch, message
		}
		items = append(items, item)
	}
	return items, nil
}

func (s *Service) Save(ctx context.Context, repoPath string, opts SaveOptions) (string, error) {
	args := []string{"stash", "push"}
	if opts.IncludeUntracked {
		args = append(args, "-u")
	}
	if opts.Message != "" {
		args = append(args, "-m", opts.Message)
	}
	if len(opts.Paths) != 0 {
		// Global literal pathspecs break the implicit clean pathspec for a full stash.
		args = append([]string{"--literal-pathspecs"}, args...)
		args = append(args, "--")
		for _, path := range opts.Paths {
			local := filepath.FromSlash(path)
			clean := filepath.ToSlash(filepath.Clean(local))
			if !filepath.IsLocal(local) || clean == "." || strings.HasPrefix(clean, "-") || strings.ContainsRune(path, 0) {
				return "", fmt.Errorf("invalid stash path %q", path)
			}
			for part := range strings.SplitSeq(filepath.ToSlash(local), "/") {
				if part == ".." || strings.EqualFold(part, ".git") {
					return "", fmt.Errorf("invalid stash path %q", path)
				}
			}
			args = append(args, clean)
		}
	}
	return s.runner.Run(ctx, repoPath, args...)
}

func (s *Service) Apply(ctx context.Context, repoPath, stashRef string) error {
	return s.run(ctx, repoPath, "apply", stashRef)
}

func (s *Service) Pop(ctx context.Context, repoPath, stashRef string) error {
	return s.run(ctx, repoPath, "pop", stashRef)
}

func (s *Service) Drop(ctx context.Context, repoPath, stashRef string) error {
	return s.run(ctx, repoPath, "drop", stashRef)
}

func (s *Service) run(ctx context.Context, repoPath, command, ref string) error {
	if _, err := stashIndex(ref); err != nil {
		return err
	}
	_, err := s.runner.Run(ctx, repoPath, "stash", command, "refs/"+ref)
	return err
}

func stashIndex(ref string) (int, error) {
	digits, prefix := strings.CutPrefix(ref, "stash@{")
	digits, suffix := strings.CutSuffix(digits, "}")
	if prefix && suffix && strings.Trim(digits, "0123456789") == "" {
		// Git treats numeric selectors at or above this bound as timestamps.
		if index, err := strconv.Atoi(digits); err == nil && index < 100_000_000 {
			return index, nil
		}
	}
	return 0, fmt.Errorf("invalid Git stash ref %q (expected stash@{N})", ref)
}

func (s *Service) GetFiles(ctx context.Context, repoPath, stashRef string) ([]model.FileChange, error) {
	commits, err := s.snapshotCommits(ctx, repoPath, stashRef)
	if err != nil {
		return nil, err
	}
	if len(commits) == 1 {
		return s.diffs.GetCommitFiles(ctx, repoPath, commits[0])
	}
	var files, untracked []model.FileChange
	group, gctx := errgroup.WithContext(ctx)
	group.Go(func() error {
		var err error
		files, err = s.diffs.GetCommitFiles(gctx, repoPath, commits[0])
		return err
	})
	group.Go(func() error {
		var err error
		untracked, err = s.diffs.GetCommitFiles(gctx, repoPath, commits[1])
		return err
	})
	if err := group.Wait(); err != nil {
		return nil, err
	}
	tracked := make(map[string]bool, len(files))
	for _, file := range files {
		tracked[file.Path] = true
	}
	for _, file := range untracked {
		if !tracked[file.Path] {
			files = append(files, file)
		}
	}
	return files, nil
}

func (s *Service) GetFileDiff(ctx context.Context, repoPath, stashRef, filePath string, opts diff.DiffOptions) (model.FileDiff, error) {
	commits, err := s.snapshotCommits(ctx, repoPath, stashRef)
	if err != nil {
		return model.FileDiff{}, err
	}
	if len(commits) == 1 {
		return s.diffs.GetCommitFileDiff(ctx, repoPath, commits[0], filePath, opts)
	}
	var (
		tracked, untracked       model.FileDiff
		trackedErr, untrackedErr error
		previewMu                sync.Mutex
		trackedDone, trackedWon  bool
		pendingPreview           *model.FileDiff
	)
	opts1 := opts
	if opts.PublishPreview != nil {
		opts1.PublishPreview = func(d model.FileDiff) {
			previewMu.Lock()
			if !trackedDone {
				copyDiff := d
				pendingPreview = &copyDiff
				previewMu.Unlock()
				return
			}
			allow := !trackedWon
			previewMu.Unlock()
			if allow {
				opts.PublishPreview(d)
			}
		}
	}

	ctx1, cancel1 := context.WithCancel(ctx)
	defer cancel1()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		tracked, trackedErr = s.diffs.GetCommitFileDiff(ctx, repoPath, commits[0], filePath, opts)
		won := trackedErr != nil || tracked.Status != ""
		if won {
			cancel1()
		}
		var flush *model.FileDiff
		previewMu.Lock()
		trackedDone = true
		trackedWon = won
		if !won && pendingPreview != nil {
			flush = pendingPreview
			pendingPreview = nil
		}
		previewMu.Unlock()
		if flush != nil && opts.PublishPreview != nil {
			opts.PublishPreview(*flush)
		}
	}()
	go func() {
		defer wg.Done()
		untracked, untrackedErr = s.diffs.GetCommitFileDiff(ctx1, repoPath, commits[1], filePath, opts1)
	}()
	wg.Wait()
	if trackedErr != nil || tracked.Status != "" {
		return tracked, trackedErr
	}
	return untracked, untrackedErr
}

func (s *Service) snapshotCommits(ctx context.Context, repoPath, ref string) ([]string, error) {
	if _, err := stashIndex(ref); err != nil {
		return nil, err
	}
	raw, err := s.runner.Run(ctx, repoPath, "rev-list", "--parents", "-n", "1", "refs/"+ref, "--")
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(raw)
	// The stash diffs against its first parent. The optional third parent
	// is a root commit holding untracked files. Both use ordinary commit diffs.
	switch len(fields) {
	case 3:
		return fields[:1], nil
	case 4:
		return []string{fields[0], fields[3]}, nil
	default:
		return nil, fmt.Errorf("unexpected commit parents for %s", ref)
	}
}
