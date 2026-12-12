package app

import (
	"context"
	"errors"
	"math"
	"sync"

	"golang.org/x/sync/errgroup"

	"grove/internal/core/branch"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

type RepoLoaderServices struct {
	Branch  BranchService
	Stash   StashService
	Diff    DiffService
	GitFlow GitFlowService
	LFS     LFSService
}

type BranchStateSnapshot struct {
	Branches  []model.BranchInfo
	Stashes   []model.StashItem
	StashErr  error
	Operation model.RepoOperationState
	Progress  branch.RebaseProgress
}

// LoadBranchState fetches operation state, branches, and stashes concurrently.
// StashErr is preserved separately so partial stash failures do not drop branches.
func LoadBranchState(ctx context.Context, branchSvc BranchService, stashSvc StashService, target string) (BranchStateSnapshot, error) {
	var state BranchStateSnapshot
	if target == "" {
		return state, ctx.Err()
	}
	var (
		operationErr error
		branchErr    error
		reads        sync.WaitGroup
	)
	if branchSvc != nil {
		reads.Go(func() {
			state.Operation, state.Progress, operationErr = branchSvc.OperationStateWithProgress(ctx, target)
		})
		reads.Go(func() {
			state.Branches, branchErr = branchSvc.ListBranches(ctx, target)
		})
	}
	if stashSvc != nil {
		reads.Go(func() {
			state.Stashes, state.StashErr = stashSvc.List(ctx, target)
		})
	}
	reads.Wait()
	return state, errors.Join(operationErr, branchErr, state.StashErr)
}

type RepoSnapshot struct {
	Branches  []model.BranchInfo
	Stashes   []model.StashItem
	Changes   []model.FileChange
	ChangeErr error
	Operation model.RepoOperationState
	Progress  branch.RebaseProgress
	Flow      model.GitFlowConfig
	LFS       model.LFSStatus
	Err       error
}

// LoadRepoSnapshot loads core repository state in parallel without waiting on tags.
func LoadRepoSnapshot(ctx context.Context, svcs RepoLoaderServices, target string) RepoSnapshot {
	var snap RepoSnapshot
	if target == "" {
		snap.Err = ctx.Err()
		return snap
	}
	bgCtx := gitexec.WithBackground(ctx)
	var (
		wg        sync.WaitGroup
		branchErr error
		stashErr  error
		opErr     error
		flowErr   error
		lfsErr    error
	)
	if svcs.Branch != nil {
		wg.Go(func() { snap.Branches, branchErr = svcs.Branch.ListBranches(ctx, target) })
		wg.Go(func() { snap.Operation, snap.Progress, opErr = svcs.Branch.OperationStateWithProgress(ctx, target) })
	}
	if svcs.Stash != nil {
		wg.Go(func() { snap.Stashes, stashErr = svcs.Stash.List(ctx, target) })
	}
	if svcs.Diff != nil {
		wg.Go(func() { snap.Changes, snap.ChangeErr = svcs.Diff.ListChanges(ctx, target) })
	}
	if svcs.GitFlow != nil {
		wg.Go(func() { snap.Flow, flowErr = svcs.GitFlow.Detect(bgCtx, target) })
	}
	if svcs.LFS != nil {
		wg.Go(func() { snap.LFS, lfsErr = svcs.LFS.Status(bgCtx, target) })
	}
	wg.Wait()
	snap.Err = errors.Join(branchErr, stashErr, opErr, flowErr, lfsErr)
	return snap
}

// LoadRepoTags loads tags asynchronously on the background runner lane.
func LoadRepoTags(ctx context.Context, branchSvc BranchService, target string) ([]model.TagInfo, error) {
	if target == "" || branchSvc == nil {
		return nil, ctx.Err()
	}
	return branchSvc.ListTags(gitexec.WithBackground(ctx), target, math.MaxInt32)
}

type RepoOperationResult struct {
	Op    model.RepoOperationKind `json:"op"`
	Error string                  `json:"error,omitempty"`
}

type operationBatcher interface {
	InProgressOperations(context.Context, []string) ([]RepoOperationResult, error)
}

// ScanRepoOperations scans repositories for in-progress Git operations with bounded concurrency.
func ScanRepoOperations(ctx context.Context, branchSvc BranchService, repos []model.RepoSummary, concurrency int) map[string]model.RepoOperationKind {
	operations := make(map[string]model.RepoOperationKind)
	if branchSvc == nil || len(repos) == 0 {
		return operations
	}
	paths := make([]string, 0, len(repos))
	for _, repo := range repos {
		if ctx.Err() != nil {
			return operations
		}
		if repo.Path != "" {
			paths = append(paths, repo.Path)
		}
	}
	var results []RepoOperationResult
	if batch, ok := branchSvc.(operationBatcher); ok && len(paths) > 1 {
		var err error
		results, err = batch.InProgressOperations(ctx, paths)
		if err != nil && !errors.Is(err, errors.ErrUnsupported) {
			return operations
		}
	}
	if results == nil {
		results = ReadRepoOperations(ctx, paths, concurrency, branchSvc.InProgressOperation)
	}
	for i, result := range results {
		if result.Error == "" && result.Op != model.OpNone {
			operations[paths[i]] = result.Op
		}
	}
	return operations
}

// ReadRepoOperations preserves request order and individual failures for both local and remote scans.
func ReadRepoOperations(ctx context.Context, paths []string, concurrency int, read func(context.Context, string) (model.RepoOperationState, error)) []RepoOperationResult {
	results := make([]RepoOperationResult, len(paths))
	var readers errgroup.Group
	readers.SetLimit(max(1, concurrency))
	for i, path := range paths {
		if ctx.Err() != nil {
			break
		}
		readers.Go(func() error {
			if ctx.Err() != nil {
				return nil
			}
			state, err := read(ctx, path)
			if err != nil {
				results[i].Error = err.Error()
			} else if state.InProgress {
				results[i].Op = state.Kind
			}
			return nil
		})
	}
	_ = readers.Wait()
	return results
}
