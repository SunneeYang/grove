// Package gitflow implements Git Flow using standard Git refs and config.
package gitflow

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/sync/errgroup"

	"grove/internal/core/branch"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

var ErrDirtyWorkingTree = branch.ErrDirtyWorkingTree

type FinishOptions struct {
	DeleteBranch bool
	NoTag        bool
	TagMessage   string
}

type Service struct {
	runner   *gitexec.Runner
	bus      *eventbus.Bus
	branches *branch.Service

	mu    sync.Mutex
	locks map[string]*sync.RWMutex
}

func NewService(runner *gitexec.Runner, bus *eventbus.Bus) *Service {
	return &Service{
		runner:   runner,
		bus:      bus,
		branches: branch.NewService(runner, nil),
		locks:    make(map[string]*sync.RWMutex),
	}
}

func (s *Service) repoLock(repoPath string) *sync.RWMutex {
	key := filepath.Clean(repoPath)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks == nil {
		s.locks = make(map[string]*sync.RWMutex)
	}
	lock := s.locks[key]
	if lock == nil {
		lock = &sync.RWMutex{}
		s.locks[key] = lock
	}
	return lock
}

type configField struct {
	key   string
	value *string
}

func configFields(cfg *model.GitFlowConfig) []configField {
	return []configField{
		{"gitflow.prefix.feature", &cfg.FeaturePrefix},
		{"gitflow.prefix.release", &cfg.ReleasePrefix},
		{"gitflow.prefix.hotfix", &cfg.HotfixPrefix},
		{"gitflow.prefix.versiontag", &cfg.TagPrefix},
		{"gitflow.branch.master", &cfg.ProductionBranch},
		{"gitflow.branch.develop", &cfg.DevelopBranch},
	}
}

func (s *Service) Detect(ctx context.Context, repoPath string) (model.GitFlowConfig, error) {
	lock := s.repoLock(repoPath)
	lock.RLock()
	defer lock.RUnlock()
	return s.detect(ctx, repoPath)
}

func (s *Service) detect(ctx context.Context, repoPath string) (model.GitFlowConfig, error) {
	cfg := model.GitFlowConfig{}
	var raw string
	var hasMaster bool
	group, gctx := errgroup.WithContext(ctx)
	group.Go(func() error {
		out, err := s.runner.Run(gctx, repoPath, "config", "--local", "--null", "--get-regexp", `^gitflow\.`)
		if err != nil && !hasExitCode(err, 1) {
			return err
		}
		raw = out
		return nil
	})
	group.Go(func() error {
		var err error
		hasMaster, err = s.refExists(gctx, repoPath, "refs/heads/master")
		return err
	})
	if err := group.Wait(); err != nil {
		return cfg, err
	}
	values := make(map[string]string)
	for entry := range strings.SplitSeq(raw, "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		values[key] = value
	}
	for _, field := range configFields(&cfg) {
		*field.value = values[field.key]
	}
	cfg.Initialized = cfg.ProductionBranch != "" && cfg.DevelopBranch != ""
	if cfg.ProductionBranch == "" {
		if hasMaster {
			cfg.ProductionBranch = "master"
		} else {
			cfg.ProductionBranch = "main"
		}
	}
	if cfg.DevelopBranch == "" {
		cfg.DevelopBranch = "develop"
	}
	if cfg.FeaturePrefix == "" {
		cfg.FeaturePrefix = "feature/"
	}
	if cfg.ReleasePrefix == "" {
		cfg.ReleasePrefix = "release/"
	}
	if cfg.HotfixPrefix == "" {
		cfg.HotfixPrefix = "hotfix/"
	}
	return cfg, nil
}

func (s *Service) MatchBranch(cfg model.GitFlowConfig, branchName string) (model.GitFlowKind, string, bool) {
	var kind model.GitFlowKind
	var name string
	best := 0
	for _, candidate := range []model.GitFlowKind{model.FlowFeature, model.FlowRelease, model.FlowHotfix} {
		prefix, _ := prefixAndBase(cfg, candidate)
		if short, ok := strings.CutPrefix(branchName, prefix); ok && len(prefix) > best && short != "" {
			kind, name, best = candidate, short, len(prefix)
		}
	}
	return kind, name, best != 0
}

func (s *Service) Init(ctx context.Context, repoPath string, cfg model.GitFlowConfig) (err error) {
	lock := s.repoLock(repoPath)
	lock.Lock()
	defer lock.Unlock()
	defer func() { s.publish(repoPath, err) }()

	if cfg.ProductionBranch == cfg.DevelopBranch {
		return errors.New("Git Flow production and develop branches must be different")
	}
	for _, name := range []string{cfg.ProductionBranch, cfg.DevelopBranch} {
		if err := s.validateRef(ctx, repoPath, "refs/heads/", name); err != nil {
			return err
		}
	}
	for _, prefix := range []string{cfg.FeaturePrefix, cfg.ReleasePrefix, cfg.HotfixPrefix} {
		if prefix == "" {
			return errors.New("Git Flow branch prefixes must be non-empty")
		}
		if err := s.validateRef(ctx, repoPath, "refs/heads/", prefix+"example"); err != nil {
			return fmt.Errorf("invalid Git Flow prefix %q: %w", prefix, err)
		}
	}
	if err := s.validateRef(ctx, repoPath, "refs/tags/", cfg.TagPrefix+"example"); err != nil {
		return fmt.Errorf("invalid Git Flow tag prefix %q: %w", cfg.TagPrefix, err)
	}

	production := "refs/heads/" + cfg.ProductionBranch
	exists, err := s.refExists(ctx, repoPath, production)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("production branch %q has no commits or does not exist", cfg.ProductionBranch)
	}
	exists, err = s.refExists(ctx, repoPath, "refs/heads/"+cfg.DevelopBranch)
	if err != nil {
		return err
	}
	if !exists {
		if _, err := s.runner.Run(ctx, repoPath, "branch", "--no-track", "--", cfg.DevelopBranch, production); err != nil {
			return fmt.Errorf("create develop branch %q: %w", cfg.DevelopBranch, err)
		}
	}
	for _, field := range configFields(&cfg) {
		if _, err := s.runner.Run(ctx, repoPath, "config", "--local", "--replace-all", field.key, *field.value); err != nil {
			return fmt.Errorf("set %s: %w", field.key, err)
		}
	}
	return nil
}

func (s *Service) Start(ctx context.Context, repoPath string, kind model.GitFlowKind, name string) (result model.BranchOpResult, err error) {
	lock := s.repoLock(repoPath)
	lock.Lock()
	defer lock.Unlock()
	defer func() { s.publish(repoPath, err) }()

	result = model.BranchOpResult{Operation: "git-flow-start", Target: name}
	cfg, err := s.detect(ctx, repoPath)
	if err != nil {
		return result, err
	}
	_, full, base, err := s.topicBranch(ctx, repoPath, cfg, kind, name)
	if err != nil {
		return result, err
	}
	result.Target = full
	result.Output, err = s.runner.Run(ctx, repoPath, "switch", "--no-track", "--no-overwrite-ignore", "-c", full, "--", "refs/heads/"+base)
	return result, err
}

func (s *Service) Finish(ctx context.Context, repoPath string, kind model.GitFlowKind, name string, opts FinishOptions) (result model.BranchOpResult, err error) {
	lock := s.repoLock(repoPath)
	lock.Lock()
	defer lock.Unlock()
	defer func() { s.publish(repoPath, err) }()

	result = model.BranchOpResult{Operation: "git-flow-finish", Target: name}
	cfg, err := s.detect(ctx, repoPath)
	if err != nil {
		return result, err
	}
	short, full, _, err := s.topicBranch(ctx, repoPath, cfg, kind, name)
	if err != nil {
		return result, err
	}
	result.Target = full
	status, err := s.runner.RunBytes(ctx, repoPath, "--no-optional-locks", "status", "--porcelain", "--no-renames", "-z", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return result, err
	}
	if len(status) > 0 {
		return result, ErrDirtyWorkingTree
	}
	state, err := s.branches.InProgressOperation(ctx, repoPath)
	if err != nil {
		return result, err
	}
	if state.InProgress {
		return result, fmt.Errorf("finish the current Git %s before finishing Git Flow", state.Kind)
	}

	targets := []string{cfg.DevelopBranch}
	toProduction := kind != model.FlowFeature
	if toProduction {
		targets = []string{cfg.ProductionBranch, cfg.DevelopBranch}
	}
	for _, target := range targets {
		if err := s.validateRef(ctx, repoPath, "refs/heads/", target); err != nil {
			return result, err
		}
	}
	required := append([]string{full}, targets...)
	args := make([]string, 0, 2+len(required))
	args = append(args, "for-each-ref", "--format=%(refname)")
	for _, branchName := range required {
		args = append(args, "refs/heads/"+branchName)
	}
	existingLines, err := s.runner.RunLines(ctx, repoPath, args...)
	if err != nil {
		return result, err
	}
	existing := make(map[string]bool, len(existingLines))
	for _, ref := range existingLines {
		existing[ref] = true
	}
	for _, branchName := range required {
		if !existing["refs/heads/"+branchName] {
			return result, fmt.Errorf("local branch %q does not exist", branchName)
		}
	}

	topicRef := "refs/heads/" + full
	tag := ""
	if toProduction && !opts.NoTag {
		tag = cfg.TagPrefix + short
		create, err := s.checkTag(ctx, repoPath, tag, topicRef, "refs/heads/"+cfg.ProductionBranch)
		if err != nil {
			return result, err
		}
		if !create {
			tag = ""
		}
	}
	for _, target := range targets {
		if err := s.mergeInto(ctx, repoPath, &result, topicRef, target); err != nil {
			return result, err
		}
		if target == cfg.ProductionBranch && tag != "" {
			created, err := s.branches.CreateTag(ctx, repoPath, tag, "refs/heads/"+target, opts.TagMessage)
			result.Output += created.Output
			if err != nil {
				return result, err
			}
		}
	}
	if opts.DeleteBranch {
		deleted, err := s.branches.DeleteBranch(ctx, repoPath, full, false)
		result.Output += deleted.Output
		return result, err
	}
	return result, nil
}

func (s *Service) mergeInto(ctx context.Context, repoPath string, result *model.BranchOpResult, source, target string) error {
	if _, err := s.runner.Run(ctx, repoPath, "switch", "--no-guess", "--no-overwrite-ignore", "--", target); err != nil {
		return fmt.Errorf("switch to %q: %w", target, err)
	}
	output, err := s.runner.Run(ctx, repoPath, "merge", "--no-ff", "--no-edit", "--no-autostash", "--no-overwrite-ignore", "--", source)
	result.Output += output
	if err == nil {
		return nil
	}
	if state, stateErr := s.branches.OperationState(ctx, repoPath); stateErr == nil {
		result.HasConflicts, result.ConflictFiles = state.HasConflicts, state.ConflictFiles
	}
	return fmt.Errorf("merge %q into %q: %w", source, target, err)
}

func (s *Service) checkTag(ctx context.Context, repoPath, tag, topicRef, productionRef string) (bool, error) {
	if err := s.validateRef(ctx, repoPath, "refs/tags/", tag); err != nil {
		return false, err
	}
	tagRef := "refs/tags/" + tag
	exists, err := s.refExists(ctx, repoPath, tagRef)
	if err != nil || !exists {
		return !exists, err
	}
	production, err := s.branches.ResolveRefSHA(ctx, repoPath, productionRef)
	if err != nil {
		return false, err
	}
	tagged, err := s.branches.ResolveRefSHA(ctx, repoPath, tagRef)
	if err != nil {
		return false, err
	}
	// A retry after resolving a back-merge can reuse the tag already on production.
	if production == tagged {
		if _, err := s.runner.Run(ctx, repoPath, "merge-base", "--is-ancestor", topicRef, productionRef); err == nil {
			return false, nil
		} else if !hasExitCode(err, 1) {
			return false, err
		}
	}
	return false, fmt.Errorf("tag %q already exists", tag)
}

func prefixAndBase(cfg model.GitFlowConfig, kind model.GitFlowKind) (prefix, base string) {
	switch kind {
	case model.FlowFeature:
		return cfg.FeaturePrefix, cfg.DevelopBranch
	case model.FlowRelease:
		return cfg.ReleasePrefix, cfg.DevelopBranch
	case model.FlowHotfix:
		return cfg.HotfixPrefix, cfg.ProductionBranch
	}
	return "", ""
}

func (s *Service) topicBranch(ctx context.Context, repoPath string, cfg model.GitFlowConfig, kind model.GitFlowKind, name string) (short, full, base string, err error) {
	prefix, base := prefixAndBase(cfg, kind)
	if prefix == "" {
		return "", "", "", fmt.Errorf("invalid Git Flow kind %q", kind)
	}
	short = strings.TrimPrefix(name, prefix)
	if !validName(short) {
		return "", "", "", fmt.Errorf("invalid Git Flow branch name %q", name)
	}
	full = prefix + short
	if full == cfg.ProductionBranch || full == cfg.DevelopBranch {
		return "", "", "", fmt.Errorf("Git Flow branch %q matches a base branch", full)
	}
	err = s.validateRef(ctx, repoPath, "refs/heads/", full)
	return short, full, base, err
}

func validName(name string) bool {
	return name != "" && !strings.HasPrefix(name, "-") && !strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

func (s *Service) validateRef(ctx context.Context, repoPath, namespace, name string) error {
	if !validName(name) || namespace == "refs/heads/" && name == "HEAD" {
		return fmt.Errorf("invalid Git ref name %q", name)
	}
	if _, err := s.runner.Run(ctx, repoPath, "check-ref-format", namespace+name); err != nil {
		return fmt.Errorf("invalid Git ref name %q: %w", name, err)
	}
	return nil
}

func (s *Service) refExists(ctx context.Context, repoPath, ref string) (bool, error) {
	_, err := s.runner.Run(ctx, repoPath, "show-ref", "--verify", "--quiet", ref)
	if hasExitCode(err, 1) {
		return false, nil
	}
	return err == nil, err
}

func hasExitCode(err error, code int) bool {
	var gitErr *gitexec.GitError
	return errors.As(err, &gitErr) && gitErr.ExitCode == code &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func (s *Service) publish(repoPath string, err error) {
	if s.bus != nil {
		s.bus.Publish(model.Event{Type: model.EventBranchOperationCompleted, At: time.Now(), RepoPath: repoPath, Err: err})
	}
}
