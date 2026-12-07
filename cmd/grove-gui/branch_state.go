package main

import (
	"context"
	"errors"
	"math"

	"grove/cmd/grove-gui/views"
	"grove/internal/core/branch"
	"grove/internal/core/model"

	"golang.org/x/sync/errgroup"
)

func (c *Controller) scanRepoOperations(repos []model.RepoSummary) map[string]model.RepoOperationKind {
	kinds := make([]model.RepoOperationKind, len(repos))
	var readers errgroup.Group
	readers.SetLimit(max(1, c.cfg.ScanConcurrency))
	for i, repo := range repos {
		if repo.Path == "" || c.ctx.Err() != nil {
			continue
		}
		readers.Go(func() error {
			state, err := c.branch.OperationState(c.ctx, repo.Path)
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
		operation, progress, operationErr := c.branch.OperationStateWithProgress(ctx, target)
		branches, branchErr := c.branch.ListBranches(ctx, target)
		tags, tagsErr := c.branch.ListTags(ctx, target, math.MaxInt32)
		stashes, stashErr := c.stash.List(ctx, target)
		return branchState{branches, tags, stashes, stashErr, operation, progress}, errors.Join(operationErr, branchErr, tagsErr, stashErr)
	}, func(state branchState, err error) {
		c.vm.BranchesLoading = false
		c.vm.Branches, c.vm.Tags, c.vm.OperationState = state.branches, state.tags, state.operation
		if state.stashErr == nil {
			c.vm.Stashes = state.stashes
			if selected := c.vm.SelectedStash; selected != nil {
				if item, ok := matchingStash(state.stashes, *selected); ok {
					c.vm.SelectedStash = &item
					c.loadStashFilesLocked()
				} else {
					c.closeStashLocked()
				}
			}
		}
		c.vm.RebaseStep, c.vm.RebaseTotal = state.progress.Step, state.progress.Total
		if state.operation.InProgress {
			c.vm.RepoOperations[target] = state.operation.Kind
		} else {
			delete(c.vm.RepoOperations, target)
		}
		c.showErrorLocked(err)
	})
}

func validBranchAction(action string) bool {
	switch action {
	case "switch", "ff", "merge", "rebase":
		return true
	}
	return false
}

func (c *Controller) openBranchModal(action string) {
	c.update(func() bool {
		if c.vm.SelectedWorktreePath == "" || !validBranchAction(action) {
			return false
		}
		c.branchModalID++
		c.vm.BranchModalOpen, c.vm.BranchModalAction = true, action
		c.vm.BranchModalNoFF, c.vm.BranchModalError = false, ""
		return true
	})
}

func (c *Controller) closeBranchModalLocked() {
	c.branchModalID++
	c.vm.BranchModalOpen, c.vm.BranchModalError = false, ""
}

func (c *Controller) setBranchModalAction(action string) {
	c.update(func() bool {
		if !validBranchAction(action) || c.vm.SyncRunning || action == c.vm.BranchModalAction {
			return false
		}
		c.vm.BranchModalAction, c.vm.BranchModalError = action, ""
		return true
	})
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
		c.writeLocked(repo, "Fetching remotes…", func(ctx context.Context) error {
			result, err := c.workspace.BatchFetch(ctx, []string{repo})
			if err == nil && result.Items[0].Error != "" {
				err = errors.New(result.Items[0].Error)
			}
			return err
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
	c.runBranch(path, "Pulling…", "", "Pulled current branch.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.Pull(ctx, target, strategy)
	})
}

func (c *Controller) switchBranch(ref string) {
	c.runBranch("", "Switching branch…", "switch", "Switched branch.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.Switch(ctx, target, ref)
	})
}

func (c *Controller) fastForwardBranch(ref string) {
	action := "ff"
	if ref == "" {
		action = ""
	}
	c.runBranch("", "Fast-forwarding…", action, "Fast-forward complete.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.FastForward(ctx, target, ref)
	})
}

func (c *Controller) mergeBranch(ref string, noFF bool) {
	c.runBranch("", "Merging branch…", "merge", "Merge complete.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.Merge(ctx, target, ref, noFF)
	})
}

func (c *Controller) rebaseBranch(ref string) {
	c.runBranch("", "Rebasing branch…", "rebase", "Rebase complete.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.Rebase(ctx, target, ref)
	})
}

func (c *Controller) continueOperation() {
	c.runBranch("", "Continuing operation…", "", "Operation continued.", true, c.branch.ContinueOperation)
}

func (c *Controller) abortOperation() {
	c.runBranch("", "Aborting operation…", "", "Operation aborted.", true, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return model.BranchOpResult{}, c.branch.AbortOperation(ctx, target)
	})
}

func (c *Controller) runBranch(path, message, modalAction, success string, inProgress bool, work func(context.Context, string) (model.BranchOpResult, error)) {
	c.update(func() bool {
		if !c.prepareSyncTargetLocked(path) || (!c.vm.BranchesLoading && c.vm.OperationState.InProgress != inProgress) {
			return false
		}
		target := c.vm.SelectedWorktreePath
		modalID := c.branchModalID
		fromModal := modalAction != "" && c.vm.BranchModalOpen && c.vm.BranchModalAction == modalAction
		c.vm.SyncRunning, c.vm.BranchModalError = true, ""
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
			if fromModal && c.branchModalID == modalID {
				if err == nil {
					c.closeBranchModalLocked()
				} else {
					c.vm.BranchModalError = err.Error()
				}
			}
		})
		return true
	})
}
