package main

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"

	"grove/cmd/grove-gui/views"
	"grove/internal/core/branch"
	"grove/internal/core/model"

	"golang.org/x/sync/errgroup"
)

func (c *Controller) scanRepoOperations(repos []model.RepoSummary) map[string]model.RepoOperationKind {
	kinds := make([]model.RepoOperationKind, len(repos))
	var readers errgroup.Group
	readers.SetLimit(max(1, c.services.Load().scanConcurrency))
	for i, repo := range repos {
		if repo.Path == "" || c.ctx.Err() != nil {
			continue
		}
		readers.Go(func() error {
			state, err := c.branch.InProgressOperation(c.ctx, repo.Path)
			if err == nil && state.InProgress {
				kinds[i] = state.Kind
			}
			return nil
		})
	}
	_ = readers.Wait()
	operations := make(map[string]model.RepoOperationKind)
	for i, kind := range kinds {
		if kind != model.OpNone {
			operations[repos[i].Path] = kind
		}
	}
	return operations
}

func (c *Controller) loadBranchStateLocked() {
	c.branchStateRequest.stop()
	target := c.vm.SelectedWorktreePath
	c.vm.BranchesLoading = target != ""
	if target == "" {
		return
	}
	type branchState struct {
		branches  []model.BranchInfo
		tags      []model.TagInfo
		stashes   []model.StashItem
		stashErr  error
		operation model.RepoOperationState
		progress  branch.RebaseProgress
	}
	loadLocked(c, &c.branchStateRequest, func(ctx context.Context) (branchState, error) {
		var state branchState
		var operationErr, branchErr, tagsErr error
		var reads sync.WaitGroup
		reads.Go(func() {
			state.operation, state.progress, operationErr = c.branch.OperationStateWithProgress(ctx, target)
		})
		reads.Go(func() {
			state.branches, branchErr = c.branch.ListBranches(ctx, target)
		})
		reads.Go(func() {
			state.tags, tagsErr = c.branch.ListTags(ctx, target, math.MaxInt32)
		})
		reads.Go(func() {
			state.stashes, state.stashErr = c.services.Load().stash.List(ctx, target)
		})
		reads.Wait()
		return state, errors.Join(operationErr, branchErr, tagsErr, state.stashErr)
	}, func(state branchState, err error) {
		prevConflicts := c.vm.OperationState.ConflictFiles
		c.vm.BranchesLoading = false
		c.vm.Branches, c.vm.Tags, c.vm.OperationState = state.branches, state.tags, state.operation
		c.vm.RefsRevision++
		if !slices.Equal(prevConflicts, state.operation.ConflictFiles) {
			c.vm.ChangesRevision++
		}
		c.highlightCurrentBranchLocked()
		if state.stashErr == nil {
			c.vm.Stashes = state.stashes
			if selected := c.vm.SelectedStash; selected != nil {
				if item, ok := matchingStash(state.stashes, *selected); ok {
					c.vm.SelectedStash = &item
					c.loadStashFilesLocked()
				} else {
					c.finishStashPreviewLocked()
				}
			}
		}
		c.vm.RebaseStep, c.vm.RebaseTotal = state.progress.Step, state.progress.Total
		if err == nil {
			entry := c.cacheTargetLocked()
			entry.branches, entry.tags, entry.stashes, entry.operation = state.branches, state.tags, state.stashes, state.operation
			entry.step, entry.total = state.progress.Step, state.progress.Total
		}
		if state.operation.InProgress {
			c.setRepoOperationLocked(target, state.operation.Kind)
		} else {
			c.setRepoOperationLocked(target, model.OpNone)
		}
		c.showErrorLocked(err)
	})
}

func (c *Controller) highlightCurrentBranchLocked() {
	vm := &c.vm
	if vm.HighlightedRef != "" || vm.SelectedCommitHash != "" || vm.MiddleTab != views.TabHistory || vm.CompareCommitHash != "" ||
		vm.SelectedStash != nil || c.refRequest.cancel != nil {
		return
	}
	for _, b := range vm.Branches {
		if b.IsCurrent {
			vm.HighlightedRef = b.FullRef
			return
		}
	}
}

// A sidebar command resolves its own repository under the state lock.
func (c *Controller) prepareSyncTargetLocked(path string) bool {
	if c.vm.BusyMessage != "" {
		return false
	}
	if path != "" {
		repo := c.repoLocked(path)
		if repo == nil {
			return false
		}
		if c.vm.SelectedWorktreePath != repo.Path {
			c.setTargetLocked(repo, repo.Path)
		}
	}
	return c.canWriteLocked()
}

func (c *Controller) fetchRepo(path string) {
	c.update(func() bool {
		if !c.prepareSyncTargetLocked(path) {
			return false
		}
		repo := c.vm.SelectedRepoPath
		c.vm.SyncRunning = true
		c.writeLocked(repo, "Fetching…", func(ctx context.Context) error {
			return c.services.Load().workspace.Fetch(ctx, repo)
		}, func(err error) {
			c.vm.SyncRunning = false
			if err == nil {
				c.toastLocked(views.ToastSuccess, "Fetched remotes.")
			}
		})
		return true
	})
}

func (c *Controller) pullRepo(path string, strategy model.PullStrategy) {
	c.runBranch(path, "Pulling…", "Pulled current branch.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.Pull(ctx, target, strategy)
	})
}

func (c *Controller) pushTag(name string) {
	c.runBranch("", "Pushing tag…", "Pushed tag '"+name+"'.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.PushTag(ctx, target, name)
	})
}

func (c *Controller) pushAllTags() {
	c.runBranch("", "Pushing tags…", "Pushed all tags.", false, c.branch.PushAllTags)
}

func (c *Controller) fastForwardBranch(ref string) {
	c.runBranch("", "Fast-forwarding…", "Fast-forward complete.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.FastForward(ctx, target, ref)
	})
}

func (c *Controller) fastForwardBranchTo(localBranch, sourceRef string) {
	c.runBranch("", "Fast-forwarding…", "Fast-forward complete.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.FastForwardBranchTo(ctx, target, localBranch, sourceRef)
	})
}

func (c *Controller) mergeBranch(ref string, noFF bool) {
	c.runBranch("", "Merging branch…", "Merge complete.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.Merge(ctx, target, ref, noFF)
	})
}

func (c *Controller) rebaseBranch(ref string) {
	c.runBranch("", "Rebasing branch…", "Rebase complete.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.Rebase(ctx, target, ref)
	})
}

func (c *Controller) continueOperation() {
	c.runBranch("", "Continuing operation…", "Operation continued.", true, c.branch.ContinueOperation)
}

func (c *Controller) abortOperation() {
	c.runBranch("", "Aborting operation…", "Operation aborted.", true, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return model.BranchOpResult{}, c.branch.AbortOperation(ctx, target)
	})
}

func (c *Controller) runBranch(path, message, success string, inProgress bool, work func(context.Context, string) (model.BranchOpResult, error)) {
	c.update(func() bool {
		if !c.prepareSyncTargetLocked(path) || (!c.vm.BranchesLoading && c.vm.OperationState.InProgress != inProgress) {
			return false
		}
		target := c.vm.SelectedWorktreePath
		c.vm.SyncRunning = true
		c.writeLocked(target, message, func(ctx context.Context) error {
			state, err := c.branch.OperationState(ctx, target)
			if err != nil {
				return err
			}
			if !inProgress && state.InProgress {
				return errors.New("Continue or abort the current operation first.")
			}
			result, err := work(ctx, target)
			if err != nil && result.Operation == "fast-forward" {
				return errors.Join(err, errors.New("If the branches have diverged, use Merge or Rebase."))
			}
			return err
		}, func(err error) {
			c.vm.SyncRunning = false
			if err == nil {
				c.toastLocked(views.ToastSuccess, success)
			}

		})
		return true
	})
}
