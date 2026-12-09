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
	raw, err := s.runner.Run(ctx, repoPath, "config", "--local", "--null", "--get-regexp", `^gitflow\.`)
	if err != nil && !hasExitCode(err, 1) {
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
		hasMaster, err := s.refExists(ctx, repoPath, "refs/heads/master")
		if err != nil {
			return cfg, err
		}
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
	for _, prefix := range []string{cfg.FeaturePrefix, cfg.ReleasePrefix, cfg.HotfixPrefix} {
		if prefix == "" {
			return errors.New("Git Flow branch prefixes must be non-empty")
		}
	}

	production := "refs/heads/" + cfg.ProductionBranch
	var (
		valErrs                 [6]error
		prodExists, devExists   bool
		prodRefErr, devRefErr   error
	)
	checks := [6]struct {
		namespace, name, wrap string
	}{
		{"refs/heads/", cfg.ProductionBranch, ""},
		{"refs/heads/", cfg.DevelopBranch, ""},
		{"refs/heads/", cfg.FeaturePrefix + "example", fmt.Sprintf("invalid Git Flow prefix %q", cfg.FeaturePrefix)},
		{"refs/heads/", cfg.ReleasePrefix + "example", fmt.Sprintf("invalid Git Flow prefix %q", cfg.ReleasePrefix)},
		{"refs/heads/", cfg.HotfixPrefix + "example", fmt.Sprintf("invalid Git Flow prefix %q", cfg.HotfixPrefix)},
		{"refs/tags/", cfg.TagPrefix + "example", fmt.Sprintf("invalid Git Flow tag prefix %q", cfg.TagPrefix)},
	}

	group, gctx := errgroup.WithContext(ctx)
	for i, check := range checks {
		group.Go(func() error {
			err := s.validateRef(gctx, repoPath, check.namespace, check.name)
			if err != nil && check.wrap != "" {
				err = fmt.Errorf("%s: %w", check.wrap, err)
			}
			valErrs[i] = err
			return err
		})
	}
	if validName(cfg.ProductionBranch) && cfg.ProductionBranch != "HEAD" {
		group.Go(func() error {
			var err error
			prodExists, err = s.refExists(gctx, repoPath, production)
			prodRefErr = err
			return err
		})
	}
	if validName(cfg.DevelopBranch) && cfg.DevelopBranch != "HEAD" {
		group.Go(func() error {
			var err error
			devExists, err = s.refExists(gctx, repoPath, "refs/heads/"+cfg.DevelopBranch)
			devRefErr = err
			return err
		})
	}
	if groupErr := group.Wait(); groupErr != nil {
		for _, e := range valErrs {
			if firstRealErr(ctx, e) != nil {
				return e
			}
		}
		if firstRealErr(ctx, prodRefErr) != nil {
			return prodRefErr
		}
		if firstRealErr(ctx, devRefErr) != nil {
			return devRefErr
		}
		return groupErr
	}
	if !prodExists {
		return fmt.Errorf("production branch %q has no commits or does not exist", cfg.ProductionBranch)
	}
	if !devExists {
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
	short, full, _, err := topicBranchNames(cfg, kind, name)
	if err != nil {
		return result, err
	}
	result.Target = full

	targets := []string{cfg.DevelopBranch}
	toProduction := kind != model.FlowFeature
	if toProduction {
		targets = []string{cfg.ProductionBranch, cfg.DevelopBranch}
	}
	required := append([]string{full}, targets...)
	topicRef := "refs/heads/" + full

	var (
		fullRefErr    error
		dirtyErr      error
		opErr         error
		targetRefErrs = make([]error, len(targets))
		existingErr   error
		existingLines []string
		tagErr        error
		createTag     bool
	)
	group, gctx := errgroup.WithContext(ctx)
	group.Go(func() error {
		fullRefErr = s.validateRef(gctx, repoPath, "refs/heads/", full)
		return fullRefErr
	})
	group.Go(func() error {
		status, err := s.runner.RunBytes(gctx, repoPath, "--no-optional-locks", "status", "--porcelain", "--no-renames", "-z", "--untracked-files=normal", "--ignore-submodules=none")
		if err != nil {
			dirtyErr = err
			return err
		}
		if len(status) > 0 {
			dirtyErr = ErrDirtyWorkingTree
			return ErrDirtyWorkingTree
		}
		return nil
	})
	group.Go(func() error {
		state, err := s.branches.InProgressOperation(gctx, repoPath)
		if err != nil {
			opErr = err
			return err
		}
		if state.InProgress {
			opErr = fmt.Errorf("finish the current Git %s before finishing Git Flow", state.Kind)
			return opErr
		}
		return nil
	})
	for i, target := range targets {
		group.Go(func() error {
			targetRefErrs[i] = s.validateRef(gctx, repoPath, "refs/heads/", target)
			return targetRefErrs[i]
		})
	}
	group.Go(func() error {
		args := make([]string, 0, 2+len(required))
		args = append(args, "for-each-ref", "--format=%(refname)")
		for _, branchName := range required {
			args = append(args, "refs/heads/"+branchName)
		}
		var err error
		existingLines, err = s.runner.RunLines(gctx, repoPath, args...)
		existingErr = err
		return err
	})
	tag := ""
	if toProduction && !opts.NoTag {
		tag = cfg.TagPrefix + short
		group.Go(func() error {
			var err error
			createTag, err = s.checkTag(gctx, repoPath, tag, topicRef, "refs/heads/"+cfg.ProductionBranch)
			tagErr = err
			return err
		})
	}
	if groupErr := group.Wait(); groupErr != nil {
		for _, e := range []error{fullRefErr, dirtyErr, opErr} {
			if firstRealErr(ctx, e) != nil {
				return result, e
			}
		}
		for _, e := range targetRefErrs {
			if firstRealErr(ctx, e) != nil {
				return result, e
			}
		}
		if firstRealErr(ctx, existingErr) != nil {
			return result, existingErr
		}
		if firstRealErr(ctx, tagErr) != nil {
			return result, tagErr
		}
		return result, groupErr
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
	if tag != "" && !createTag {
		tag = ""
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
		deleted, err := s.branches.DeleteBranch(ctx, repoPath, full, false, "")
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

func topicBranchNames(cfg model.GitFlowConfig, kind model.GitFlowKind, name string) (short, full, base string, err error) {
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
	return short, full, base, nil
}

func (s *Service) topicBranch(ctx context.Context, repoPath string, cfg model.GitFlowConfig, kind model.GitFlowKind, name string) (short, full, base string, err error) {
	short, full, base, err = topicBranchNames(cfg, kind, name)
	if err != nil {
		return "", "", "", err
	}
	err = s.validateRef(ctx, repoPath, "refs/heads/", full)
	return short, full, base, err
}

func firstRealErr(parent context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) && parent.Err() == nil {
		return nil
	}
	return err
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
