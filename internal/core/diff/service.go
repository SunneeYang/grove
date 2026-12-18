package diff

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sync/errgroup"

	"grove/internal/config"
	"grove/internal/core/gitexec"
	"grove/internal/core/highlight"
	"grove/internal/core/model"
)

type Service struct {
	runner     *gitexec.Runner
	limits     config.DiffConfig
	hl         *highlight.Highlighter
	tableCache *byteLRU[tableCacheKey, []tableSheet]
	docCache   *byteLRU[docCacheKey, cachedDoc]
}

func NewService(runner *gitexec.Runner, cfg *config.Config, hl *highlight.Highlighter) *Service {
	if cfg == nil {
		cfg = config.Default()
	}
	return &Service{
		runner:     runner,
		limits:     cfg.Diff,
		hl:         hl,
		tableCache: newByteLRU[tableCacheKey, []tableSheet](tableCacheMaxEntries, tableCacheMaxBytes),
		docCache:   newByteLRU[docCacheKey, cachedDoc](docCacheMaxEntries, docCacheMaxBytes),
	}
}

type TableDiffOptions struct {
	Format      string
	Keys        []string
	AlignByRow  bool
	ChangedOnly bool
}

type DiffOptions struct {
	TableDiffOptions
	// PublishPreview receives the unadorned text diff before costly enhancement.
	PublishPreview   func(model.FileDiff)
	Staged           bool
	Force            bool
	ContextLines     int  // Zero uses Git's normal three lines of context.
	Highlight        bool // Enhance with full-document context, syntax and semantic analysis.
	IgnoreWhitespace bool
	SkipPixelDiff          bool // Defer comparePixels; callers can invoke ComputePixelDiff on demand.
	SkipConflictComparison bool // Skip 2-way conflict alignment when callers only need summary/patch metadata.
	OmitFullDocument       bool // Strip Raw/OldLines/NewLines/OldTokens/NewTokens after hunk enhancement.
	MaxImageDim      int  // Downscale raster image payloads to fit MaxImageDim x MaxImageDim.
	// KnownStatus and KnownOldPath let callers that already have a FileChange skip
	// the redundant pre-diff git status / name-status lookup.
	KnownStatus       string
	KnownOldPath      string
	KnownConflictCode string
}

func (s *Service) status(ctx context.Context, repoPath string, args ...string) (gitexec.Status, error) {
	return s.statusWithOptions(ctx, repoPath, true, args...)
}

func (s *Service) statusWithOptions(ctx context.Context, repoPath string, includeBranch bool, args ...string) (gitexec.Status, error) {
	command := []string{"--no-optional-locks", "--literal-pathspecs", "status", "--porcelain=v2"}
	if includeBranch {
		command = append(command, "--branch")
	}
	command = append(command, "--renames", "-z")
	command = append(command, args...)
	output, err := s.runner.RunBytes(ctx, repoPath, command...)
	if err != nil {
		return gitexec.Status{}, err
	}
	return gitexec.ParseStatusPorcelainV2(output)
}

func (s *Service) ListChanges(ctx context.Context, repoPath string) ([]model.FileChange, error) {
	status, err := s.status(ctx, repoPath, "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	g, gctx := errgroup.WithContext(ctx)
	for _, staged := range []bool{false, true} {
		if staged && status.StagedCount == 0 || !staged && status.UnstagedCount == 0 {
			continue
		}
		g.Go(func() error {
			counts, err := s.numstat(gctx, repoPath, worktreeCommand(staged))
			if err != nil {
				return err
			}
			for i := range status.Changes {
				change := &status.Changes[i]
				if c, ok := counts[change.Path]; ok && change.Staged == staged && change.Status != "?" {
					change.Additions, change.Deletions, change.IsBinary = c.Additions, c.Deletions, c.IsBinary
				}
			}
			return nil
		})
	}
	if status.UntrackedCount > 0 {
		g.Go(func() error {
			return s.countUntracked(gctx, repoPath, status.Changes)
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return status.Changes, nil
}

func worktreeCommand(staged bool) []string {
	args := []string{"--no-optional-locks", "--literal-pathspecs", "diff"}
	if staged {
		args = append(args, "--cached")
	}
	return args
}

func (s *Service) GetFileDiff(ctx context.Context, repoPath, filePath string, opts DiffOptions) (model.FileDiff, error) {
	filePath, err := cleanPath(filePath)
	if err != nil {
		return model.FileDiff{}, err
	}
	if opts.KnownStatus != "" {
		oldPath := ""
		if opts.KnownOldPath != "" {
			oldPath, err = cleanPath(opts.KnownOldPath)
			if err != nil {
				return model.FileDiff{}, err
			}
		}
		change := model.FileChange{Path: filePath, OldPath: oldPath, Status: opts.KnownStatus, ConflictCode: opts.KnownConflictCode, Staged: opts.Staged}
		if opts.Staged {
			if change.Status == "U" {
				return model.FileDiff{Kind: model.DiffKindText, Path: filePath}, nil
			}
			return s.patch(ctx, repoPath, worktreeCommand(true), change, opts)
		}
		if change.Status == "?" {
			return s.untrackedDiff(ctx, repoPath, change, opts)
		}
		if change.Status == "U" {
			return s.unmergedDiff(ctx, repoPath, change, opts)
		}
		return s.patch(ctx, repoPath, worktreeCommand(false), change, opts)
	}
	if opts.Staged {
		command := worktreeCommand(true)
		changes, err := s.nameStatus(ctx, repoPath, command, "--", filePath)
		if err != nil {
			return model.FileDiff{}, err
		}
		for _, change := range changes {
			if change.Path != filePath || change.Status == "U" {
				continue
			}
			if change.Status == "A" || change.Status == "D" {
				// Check unscoped rename pairs only when scoping might have split one.
				renames, err := s.nameStatus(ctx, repoPath, command, "--diff-filter=RC", "--")
				if err != nil {
					return model.FileDiff{}, err
				}
				for _, rename := range renames {
					if rename.Path == filePath || rename.OldPath == filePath {
						rename.Staged = true
						return s.patch(ctx, repoPath, command, rename, opts)
					}
				}
			}
			change.Staged = true
			return s.patch(ctx, repoPath, command, change, opts)
		}
		return model.FileDiff{Kind: model.DiffKindText, Path: filePath}, nil
	}
	status, err := s.statusWithOptions(ctx, repoPath, false, "--untracked-files=all", "--", filePath)
	if err != nil {
		return model.FileDiff{}, err
	}
	for _, change := range status.Changes {
		if change.Path != filePath || change.Staged {
			continue
		}
		if change.Status == "?" {
			return s.untrackedDiff(ctx, repoPath, change, opts)
		}
		if change.Status == "U" {
			return s.unmergedDiff(ctx, repoPath, change, opts)
		}
		return s.patch(ctx, repoPath, worktreeCommand(false), change, opts)
	}
	return model.FileDiff{Kind: model.DiffKindText, Path: filePath}, nil
}

func (s *Service) unmergedDiff(ctx context.Context, repoPath string, change model.FileChange, opts DiffOptions) (model.FileDiff, error) {
	if opts.SkipConflictComparison {
		return s.unmergedPatchFallback(ctx, repoPath, change, opts, nil)
	}
	stages, err := s.readUnmergedStages(ctx, repoPath, change.Path)
	if err != nil {
		return model.FileDiff{}, err
	}
	conflict, err := s.buildConflictDiffWithStages(ctx, repoPath, change, opts, stages)
	if err != nil {
		return model.FileDiff{}, err
	}
	fallbackOpts := opts
	if conflict != nil {
		// Conflict carries bounded syntax tokens; avoid duplicate highlighting or unbounded
		// force-patch expansion on conflict-marked working files.
		fallbackOpts.Highlight = false
		fallbackOpts.Force = false
		fallbackOpts.OmitFullDocument = true
	}
	res, err := s.unmergedPatchFallback(ctx, repoPath, change, fallbackOpts, stages)
	if err != nil {
		return res, err
	}
	if conflict != nil {
		res.Conflict = conflict
		if res.Status == "" {
			res.Status = "U"
		}
	}
	return res, nil
}

func (s *Service) unmergedPatchFallback(ctx context.Context, repoPath string, change model.FileChange, opts DiffOptions, stages map[int]conflictStageInfo) (model.FileDiff, error) {
	baseCmd := worktreeCommand(false)
	candidates := []struct {
		flag  string
		stage int
	}{
		{"--ours", 2},
		{"--base", 1},
		{"--theirs", 3},
	}
	for _, cand := range candidates {
		if len(stages) > 0 {
			if _, ok := stages[cand.stage]; !ok {
				continue
			}
		} else if change.ConflictCode != "" && !conflictCodeHasStage(change.ConflictCode, cand.stage) {
			continue
		}
		res, err := s.patch(ctx, repoPath, append(slices.Clone(baseCmd), cand.flag), change, opts)
		if err != nil {
			return res, err
		}
		if len(res.Hunks) > 0 || res.IsBinary || res.TooLarge || res.Kind != model.DiffKindText {
			return res, nil
		}
	}
	if res, err := s.untrackedDiff(ctx, repoPath, change, opts); err == nil {
		return res, nil
	}
	return model.FileDiff{Kind: model.DiffKindText, Path: change.Path, OldPath: change.OldPath, Status: change.Status}, nil
}

func (s *Service) GetBranchDiff(ctx context.Context, repoPath, baseRef string) ([]model.FileChange, error) {
	command, err := s.branchCommand(ctx, repoPath, baseRef)
	if err != nil {
		return nil, err
	}
	return s.compare(ctx, repoPath, command)
}

func (s *Service) GetBranchFileDiff(ctx context.Context, repoPath, baseRef, filePath string, opts DiffOptions) (model.FileDiff, error) {
	command, err := s.branchCommand(ctx, repoPath, baseRef)
	if err != nil {
		return model.FileDiff{}, err
	}
	return s.compareFile(ctx, repoPath, command, filePath, opts)
}

// GetRangeDiff compares the trees at fromRef and toRef in that order.
func (s *Service) GetRangeDiff(ctx context.Context, repoPath, fromRef, toRef string) ([]model.FileChange, error) {
	command, err := s.rangeCommand(ctx, repoPath, fromRef, toRef)
	if err != nil {
		return nil, err
	}
	return s.compare(ctx, repoPath, command)
}

// GetRangeFileDiff returns a file patch between the trees at fromRef and toRef.
func (s *Service) GetRangeFileDiff(ctx context.Context, repoPath, fromRef, toRef, filePath string, opts DiffOptions) (model.FileDiff, error) {
	command, err := s.rangeCommand(ctx, repoPath, fromRef, toRef)
	if err != nil {
		return model.FileDiff{}, err
	}
	return s.compareFile(ctx, repoPath, command, filePath, opts)
}

func validCommitRef(ref string) bool {
	return strings.TrimSpace(ref) != "" &&
		!strings.HasPrefix(ref, "-") &&
		!strings.HasPrefix(ref, "^") &&
		!strings.ContainsAny(ref, "\x00 \t\r\n") &&
		!strings.Contains(ref, "..")
}

func isHexHash(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (s *Service) resolveCommitPair(ctx context.Context, repoPath, refA, refB string) (string, string, error) {
	if !validCommitRef(refA) {
		return "", "", fmt.Errorf("invalid Git ref %q", refA)
	}
	if !validCommitRef(refB) {
		return "", "", fmt.Errorf("invalid Git ref %q", refB)
	}
	lines, err := s.runner.RunLines(ctx, repoPath, "rev-parse", "--revs-only", refA+"^{commit}", refB+"^{commit}")
	if err != nil {
		return "", "", fmt.Errorf("resolve commits %q..%q: %w", refA, refB, err)
	}
	if len(lines) != 2 || !isHexHash(lines[0]) || !isHexHash(lines[1]) {
		return "", "", fmt.Errorf("invalid Git ref pair %q, %q", refA, refB)
	}
	return lines[0], lines[1], nil
}

func (s *Service) rangeCommand(ctx context.Context, repoPath, fromRef, toRef string) ([]string, error) {
	fromHash, toHash, err := s.resolveCommitPair(ctx, repoPath, fromRef, toRef)
	if err != nil {
		return nil, err
	}
	return []string{"--literal-pathspecs", "diff", fromHash, toHash}, nil
}

func (s *Service) branchCommand(ctx context.Context, repoPath, baseRef string) ([]string, error) {
	if baseRef == "" {
		var err error
		baseRef, err = s.defaultBase(ctx, repoPath)
		if err != nil {
			return nil, err
		}
	}
	hash, head, err := s.resolveCommitPair(ctx, repoPath, baseRef, "HEAD")
	if err != nil {
		return nil, err
	}
	return []string{"--literal-pathspecs", "diff", hash + "..." + head}, nil
}

func (s *Service) defaultBase(ctx context.Context, repoPath string) (string, error) {
	output, err := s.runner.Run(ctx, repoPath, "for-each-ref", "--format=%(refname)%09%(symref)",
		"refs/remotes/origin/HEAD",
		"refs/heads/develop", "refs/remotes/origin/develop",
		"refs/heads/main", "refs/remotes/origin/main",
		"refs/heads/master", "refs/remotes/origin/master",
	)
	if err != nil {
		return "", err
	}
	refs := make(map[string]string)
	for line := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
		ref, target, _ := strings.Cut(line, "\t")
		refs[ref] = target
	}
	if target := refs["refs/remotes/origin/HEAD"]; target != "" {
		return target, nil
	}
	for _, branch := range []string{"develop", "main", "master"} {
		for _, prefix := range []string{"refs/heads/", "refs/remotes/origin/"} {
			ref := prefix + branch
			if _, ok := refs[ref]; ok {
				return ref, nil
			}
		}
	}
	return "", fmt.Errorf("no default base branch found in %q", repoPath)
}

// GetCommitFiles uses the same change and numstat readers as branch review.
func (s *Service) GetCommitFiles(ctx context.Context, repoPath, commitHash string) ([]model.FileChange, error) {
	command, err := s.commitCommand(ctx, repoPath, commitHash)
	if err != nil {
		return nil, err
	}
	return s.compare(ctx, repoPath, command)
}

func (s *Service) GetCommitFileDiff(ctx context.Context, repoPath, commitHash, filePath string, opts DiffOptions) (model.FileDiff, error) {
	command, err := s.commitCommand(ctx, repoPath, commitHash)
	if err != nil {
		return model.FileDiff{}, err
	}
	return s.compareFile(ctx, repoPath, command, filePath, opts)
}

func (s *Service) commitCommand(ctx context.Context, repoPath, commitHash string) ([]string, error) {
	hash, err := s.runner.Run(ctx, repoPath, "rev-parse", "--verify", "--end-of-options", commitHash+"^{commit}")
	if err != nil {
		return nil, err
	}
	return []string{"--literal-pathspecs", "show", "--format=", "--no-notes", "--no-show-signature", "--diff-merges=first-parent", "--root", strings.TrimSpace(hash)}, nil
}

func (s *Service) compare(ctx context.Context, repoPath string, command []string) ([]model.FileChange, error) {
	var changes []model.FileChange
	var stats map[string]model.FileChange
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		changes, err = s.nameStatus(gctx, repoPath, command, "--")
		return err
	})
	g.Go(func() error {
		var err error
		stats, err = s.numstat(gctx, repoPath, command)
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	for i := range changes {
		change := &changes[i]
		counts := stats[change.Path]
		change.Additions, change.Deletions, change.IsBinary = counts.Additions, counts.Deletions, counts.IsBinary
	}
	return changes, nil
}

func (s *Service) compareFile(ctx context.Context, repoPath string, command []string, filePath string, opts DiffOptions) (model.FileDiff, error) {
	filePath, err := cleanPath(filePath)
	if err != nil {
		return model.FileDiff{}, err
	}
	if opts.KnownStatus != "" {
		oldPath := ""
		if opts.KnownOldPath != "" {
			oldPath, err = cleanPath(opts.KnownOldPath)
			if err != nil {
				return model.FileDiff{}, err
			}
		}
		return s.patch(ctx, repoPath, command, model.FileChange{Path: filePath, OldPath: oldPath, Status: opts.KnownStatus}, opts)
	}
	changes, err := s.nameStatus(ctx, repoPath, command, "--", filePath)
	if err != nil {
		return model.FileDiff{}, err
	}
	for _, change := range changes {
		if change.Path != filePath {
			continue
		}
		if change.Status == "A" || change.Status == "D" {
			// Check unscoped rename pairs only when scoping might have split one.
			renames, err := s.nameStatus(ctx, repoPath, command, "--diff-filter=RC", "--")
			if err != nil {
				return model.FileDiff{}, err
			}
			for _, rename := range renames {
				if rename.Path == filePath || rename.OldPath == filePath {
					return s.patch(ctx, repoPath, command, rename, opts)
				}
			}
		}
		return s.patch(ctx, repoPath, command, change, opts)
	}
	return model.FileDiff{Kind: model.DiffKindText, Path: filePath}, nil
}

var machineDiff = []string{"--no-color", "--no-ext-diff", "--no-textconv", "--no-relative", "--find-renames", "--ignore-submodules=none"}

func (s *Service) nameStatus(ctx context.Context, repoPath string, command []string, tail ...string) ([]model.FileChange, error) {
	args := slices.Concat(command, machineDiff, []string{"--name-status", "-z"}, tail)
	raw, err := s.runner.Run(ctx, repoPath, args...)
	if err != nil {
		return nil, err
	}
	var changes []model.FileChange
	for raw != "" {
		status, rest, ok := strings.Cut(raw, "\x00")
		path, rest, hasPath := strings.Cut(rest, "\x00")
		if !ok || !hasPath || status == "" || path == "" {
			return nil, fmt.Errorf("invalid Git name-status record")
		}
		change := model.FileChange{Path: path, Status: status[:1]}
		if change.Status == "R" || change.Status == "C" {
			change.OldPath = path
			change.Path, rest, ok = strings.Cut(rest, "\x00")
			if !ok || change.Path == "" {
				return nil, fmt.Errorf("missing destination for %q", path)
			}
		}
		changes = append(changes, change)
		raw = rest
	}
	return changes, nil
}

func (s *Service) numstat(ctx context.Context, repoPath string, command []string) (map[string]model.FileChange, error) {
	args := slices.Concat(command, machineDiff, []string{"--numstat", "-z", "--"})
	raw, err := s.runner.Run(ctx, repoPath, args...)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]model.FileChange)
	for raw != "" {
		record, rest, ok := strings.Cut(raw, "\x00")
		add, tail, hasAdd := strings.Cut(record, "\t")
		del, path, hasDel := strings.Cut(tail, "\t")
		if !ok || !hasAdd || !hasDel {
			return nil, fmt.Errorf("invalid Git numstat record")
		}
		if path == "" {
			// In -z output a rename has two separately terminated paths.
			oldPath, next, hasOld := strings.Cut(rest, "\x00")
			path, rest, ok = strings.Cut(next, "\x00")
			if !hasOld || oldPath == "" || !ok || path == "" {
				return nil, fmt.Errorf("invalid Git numstat rename record")
			}
		}
		count := counts[path]
		if add == "-" && del == "-" {
			count.IsBinary = true
		} else {
			a, aErr := strconv.Atoi(add)
			d, dErr := strconv.Atoi(del)
			if aErr != nil || dErr != nil || a < 0 || d < 0 {
				return nil, fmt.Errorf("invalid Git numstat counts for %q", path)
			}
			count.Additions += a
			count.Deletions += d
		}
		counts[path] = count
		raw = rest
	}
	return counts, nil
}

func cleanPath(path string) (string, error) {
	local := filepath.FromSlash(path)
	if !filepath.IsLocal(local) || strings.ContainsRune(path, 0) {
		return "", fmt.Errorf("invalid repository-relative path %q", path)
	}
	for part := range strings.SplitSeq(filepath.ToSlash(local), "/") {
		if part == ".." || strings.EqualFold(part, ".git") {
			return "", fmt.Errorf("invalid repository-relative path %q", path)
		}
	}
	cleaned := filepath.ToSlash(filepath.Clean(local))
	if cleaned == "." {
		return "", fmt.Errorf("expected a file path in the repository")
	}
	return cleaned, nil
}
