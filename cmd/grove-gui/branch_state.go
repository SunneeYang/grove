package main

import (
	"context"
	"errors"
	"slices"
	"strings"

	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/core/branch"
	"grove/internal/core/model"
)

func (c *Controller) scanRepoOperations(repos []model.RepoSummary) map[string]model.RepoOperationKind {
	services := c.services.Load()
	return app.ScanRepoOperations(c.ctx, services.Branch, repos, services.ScanConcurrency)
}

func (c *Controller) loadBranchStateLocked() {
	c.branchStateRequest.stop()
	target := c.vm.SelectedWorktreePath
	hostID := c.selectedHostIDLocked()
	c.vm.BranchesLoading = target != ""
	if target == "" {
		return
	}
	services := c.servicesForHost(hostID)
	if services == nil {
		c.vm.BranchesLoading = false
		return
	}
	loadLocked(c, &c.branchStateRequest, func(ctx context.Context) (app.BranchStateSnapshot, error) {
		return app.LoadBranchState(ctx, services.Branch, services.Stash, target)
	}, func(state app.BranchStateSnapshot, err error) {
		prevConflicts := c.vm.OperationState.ConflictFiles
		c.vm.BranchesLoading = false
		c.vm.Branches, c.vm.OperationState = state.Branches, state.Operation
		c.vm.RefsRevision++
		if !slices.Equal(prevConflicts, state.Operation.ConflictFiles) {
			c.updateStagedChangeCountLocked()
			c.vm.ChangesRevision++
		}
		c.highlightCurrentBranchLocked()
		if state.StashErr == nil {
			c.vm.Stashes = state.Stashes
			if selected := c.vm.SelectedStash; selected != nil {
				if item, ok := matchingStash(state.Stashes, *selected); ok {
					c.vm.SelectedStash = &item
					c.loadStashFilesLocked()
				} else {
					c.finishStashPreviewLocked()
				}
			}
		}
		c.vm.RebaseStep, c.vm.RebaseTotal = state.Progress.Step, state.Progress.Total
		if err == nil {
			entry := c.cacheTargetLocked()
			entry.Branches, entry.Stashes, entry.Operation = state.Branches, state.Stashes, state.Operation
			entry.RebaseStep, entry.RebaseTotal = state.Progress.Step, state.Progress.Total
		}
		if state.Operation.InProgress {
			c.setHostRepoOperationLocked(hostID, target, state.Operation.Kind)
		} else {
			c.setHostRepoOperationLocked(hostID, target, model.OpNone)
		}
		c.showErrorLocked(err)
	})
}

func (c *Controller) loadTagsLocked() {
	c.tagsRequest.stop()
	target := c.vm.SelectedWorktreePath
	hostID := c.selectedHostIDLocked()
	c.vm.TagsLoading = target != ""
	if target == "" {
		return
	}
	svcs := c.servicesForHost(hostID)
	if svcs == nil || svcs.Branch == nil {
		c.vm.TagsLoading = false
		return
	}
	branchSvc := svcs.Branch
	loadLocked(c, &c.tagsRequest, func(ctx context.Context) ([]model.TagInfo, error) {
		return app.LoadRepoTags(ctx, branchSvc, target)
	}, func(tags []model.TagInfo, err error) {
		c.vm.TagsLoading = false
		if err == nil {
			c.vm.Tags = tags
			c.vm.RefsRevision++
			c.worktreeCache.PutTagsKey(app.RepoKey{HostID: hostID, Path: target}, tags)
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
func (c *Controller) prepareSyncTargetLocked(hostID, path string) bool {
	if c.vm.BusyMessage != "" {
		return false
	}
	if path != "" {
		if hostID == "" {
			hostID = c.selectedHostIDLocked()
		}
		repo := c.repoOnHostLocked(hostID, path)
		if repo == nil {
			return false
		}
		if c.selectedHostIDLocked() != hostID || c.vm.SelectedWorktreePath != repo.Path {
			c.setHostTargetLocked(hostID, repo, repo.Path)
		}
	}
	return c.canWriteLocked()
}

func (c *Controller) fetchRepo(path string) {
	c.fetchHostRepo("", path)
}

func (c *Controller) fetchHostRepo(hostID, path string) {
	c.update(func() bool {
		if !c.prepareSyncTargetLocked(hostID, path) {
			return false
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Workspace == nil {
			return false
		}
		repo := c.vm.SelectedRepoPath
		c.vm.SyncRunning = true
		c.writeLocked(repo, "Fetching…", func(ctx context.Context) error {
			return svcs.Workspace.Fetch(ctx, repo)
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
	c.pullHostRepo("", path, strategy)
}

func (c *Controller) pullHostRepo(hostID, path string, strategy model.PullStrategy) {
	c.runHostBranch(hostID, path, "Pulling…", "Pulled current branch.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return svc.Pull(ctx, target, strategy)
	})
}

func (c *Controller) pushTag(name string) {
	c.runBranch("", "Pushing tag…", "Pushed tag '"+name+"'.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return svc.PushTag(ctx, target, name)
	})
}

func (c *Controller) pushAllTags() {
	c.runBranch("", "Pushing tags…", "Pushed all tags.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return svc.PushAllTags(ctx, target)
	})
}

func (c *Controller) fastForwardBranch(ref string) {
	c.runBranch("", "Fast-forwarding…", "Fast-forward complete.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return svc.FastForward(ctx, target, ref)
	})
}

func (c *Controller) fastForwardBranchTo(localBranch, sourceRef string) {
	c.runBranch("", "Fast-forwarding…", "Fast-forward complete.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return svc.FastForwardBranchTo(ctx, target, localBranch, sourceRef)
	})
}

func (c *Controller) mergeBranch(ref string, noFF bool) {
	c.runBranch("", "Merging branch…", "Merge complete.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return svc.Merge(ctx, target, ref, noFF)
	})
}

func (c *Controller) mergeBranchInto(sourceRef, targetBranch string) {
	if sourceRef == "" || targetBranch == "" || sourceRef == targetBranch || strings.HasPrefix(targetBranch, "refs/remotes/") {
		return
	}
	c.mu.Lock()
	strategy := c.vm.MergeStrategy
	c.mu.Unlock()
	if strategy == model.MergeFFOnly {
		c.fastForwardBranchTo(targetBranch, sourceRef)
		return
	}
	noFF := strategy == model.MergeNoFF
	c.runBranch("", "Merging branch…", "Merge complete.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		res, err := svc.MergeBranchInto(ctx, target, sourceRef, targetBranch, noFF)
		return res, branchSwitchError(err)
	})
}

func (c *Controller) rebaseBranch(ref string) {
	c.runBranch("", "Rebasing branch…", "Rebase complete.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return svc.Rebase(ctx, target, ref)
	})
}

func (c *Controller) rebaseBranchOnto(sourceBranch, ontoRef string) {
	if sourceBranch == "" || ontoRef == "" || sourceBranch == ontoRef || strings.HasPrefix(sourceBranch, "refs/remotes/") {
		return
	}
	c.runBranch("", "Rebasing branch…", "Rebase complete.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		res, err := svc.RebaseBranchOnto(ctx, target, sourceBranch, ontoRef)
		return res, branchSwitchError(err)
	})
}

func branchSwitchError(err error) error {
	if errors.Is(err, branch.ErrDirtyWorkingTree) {
		return errors.New("Working tree has uncommitted changes. Commit or stash changes before switching branches.")
	}
	return err
}

func (c *Controller) continueOperation() {
	c.runBranch("", "Continuing operation…", "Operation continued.", true, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return svc.ContinueOperation(ctx, target)
	})
}

func (c *Controller) abortOperation() {
	c.runBranch("", "Aborting operation…", "Operation aborted.", true, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return model.BranchOpResult{}, svc.AbortOperation(ctx, target)
	})
}

func (c *Controller) runBranch(path, message, success string, inProgress bool, work func(context.Context, app.BranchService, string) (model.BranchOpResult, error)) {
	c.runHostBranch("", path, message, success, inProgress, work)
}

func (c *Controller) runHostBranch(hostID, path, message, success string, inProgress bool, work func(context.Context, app.BranchService, string) (model.BranchOpResult, error)) {
	c.update(func() bool {
		if !c.prepareSyncTargetLocked(hostID, path) || (!c.vm.BranchesLoading && c.vm.OperationState.InProgress != inProgress) {
			return false
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Branch == nil {
			return false
		}
		branchSvc := svcs.Branch
		target := c.vm.SelectedWorktreePath
		c.vm.SyncRunning = true
		c.writeLocked(target, message, func(ctx context.Context) error {
			if !inProgress {
				state, err := branchSvc.InProgressOperation(ctx, target)
				if err != nil {
					return err
				}
				if state.InProgress {
					return errors.New("Continue or abort the current operation first.")
				}
			}
			result, err := work(ctx, branchSvc, target)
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
