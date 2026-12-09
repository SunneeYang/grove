package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"grove/cmd/grove-gui/views"
	"grove/internal/core/branch"
	"grove/internal/core/model"
)

func (c *Controller) checkoutDirtyLocked() bool {
	if len(c.vm.Changes) != 0 {
		return true
	}
	if c.vm.SelectedWorktree != nil {
		return c.vm.SelectedWorktree.IsDirty
	}
	repo := c.vm.SelectedRepo
	return repo != nil && repo.StagedCount+repo.UnstagedCount+repo.UntrackedCount > 0
}

func (c *Controller) activateCommit(commit model.CommitItem) {
	if commit.Hash != "" {
		c.openActionDialog(views.ActionDialog{Kind: views.ActionCheckoutCommit, Base: commit.Hash, Commit: commit})
	}
}

func (c *Controller) activateTag(tag model.TagInfo) {
	c.update(func() bool {
		if tag.Name == "" || !c.openActionDialogLocked(views.ActionDialog{
			Kind: views.ActionCheckoutCommit, Base: "refs/tags/" + tag.Name,
			Commit: model.CommitItem{ShortHash: tag.HeadSHA, Subject: tag.Subject, Date: tag.Date},
		}) {
			return false
		}
		d := *c.vm.ActionDialog
		target := c.vm.SelectedWorktreePath
		loadLocked(c, &c.tagDetailRequest, func(ctx context.Context) (model.CommitItem, error) {
			return c.services.Load().history.GetCommitDetail(ctx, target, d.Base)
		}, func(detail model.CommitItem, err error) {
			if err != nil {
				return
			}
			if active := c.vm.ActionDialog; active == nil || active.ID != d.ID || active.Kind != views.ActionCheckoutCommit {
				return
			}
			next := *c.vm.ActionDialog
			next.Commit = detail
			c.vm.ActionDialog = &next
		})
		return true
	})
}

func (c *Controller) switchBranch(ref string) {
	c.activateRef(model.BranchInfo{FullRef: ref, Name: strings.TrimPrefix(ref, "refs/heads/"), IsRemote: strings.HasPrefix(ref, "refs/remotes/")})
}

func (c *Controller) activateRef(b model.BranchInfo) {
	c.update(func() bool {
		if b.FullRef == "" || !c.canWriteLocked() || c.vm.OperationState.InProgress {
			return false
		}
		if i := slices.IndexFunc(c.vm.Branches, func(x model.BranchInfo) bool { return x.FullRef == b.FullRef }); i >= 0 {
			b = c.vm.Branches[i]
		}
		local := checkoutLocalName(b)
		current := c.vm.SelectedRepo.Branch
		if wt := c.vm.SelectedWorktree; wt != nil {
			current = wt.Branch
		}
		if b.IsCurrent || local == current {
			c.toastLocked(views.ToastInfo, fmt.Sprintf("Already on '%s'", local))
			return true
		}
		target := c.vm.SelectedWorktreePath
		if held := checkoutWorktree(c.vm.SelectedRepo.Worktrees, local, target); held != "" {
			return c.openActionDialogLocked(views.ActionDialog{Kind: views.ActionJumpWorktree, Target: b, WorktreePath: held})
		}
		d := views.ActionDialog{Target: b, Base: b.FullRef}
		if c.checkoutDirtyLocked() {
			d.Kind = views.ActionStashSwitch
			return c.openActionDialogLocked(d)
		}
		c.runCheckoutLocked(d, false)
		return true
	})
}

func checkoutLocalName(b model.BranchInfo) string {
	if b.IsRemote {
		_, local, _ := strings.Cut(strings.TrimPrefix(b.FullRef, "refs/remotes/"), "/")
		return local
	}
	return strings.TrimPrefix(b.FullRef, "refs/heads/")
}

func checkoutWorktree(worktrees []model.WorktreeInfo, branchName, target string) string {
	for _, wt := range worktrees {
		if wt.Path != target && wt.Branch == branchName && !wt.IsPrunable && !wt.IsDetached {
			return wt.Path
		}
	}
	return ""
}

func (c *Controller) runCheckoutLocked(d views.ActionDialog, saveStash bool) {
	target := c.vm.SelectedWorktreePath
	detach := d.Target.FullRef == ""
	ref := d.Base
	label := cmp.Or(d.Target.Name, strings.TrimPrefix(ref, "refs/tags/"))
	if detach && strings.HasPrefix(ref, "refs/tags/") {
		ref = cmp.Or(d.Commit.Hash, ref)
	} else if detach {
		label = shortCommit(ref)
	}
	var guard views.ActionDialog
	c.vm.SyncRunning = true
	c.writeLocked(target, "Checking out…", func(ctx context.Context) error {
		services := c.services.Load()
		state, err := services.branch.InProgressOperation(ctx, target)
		if err != nil {
			return err
		}
		if state.InProgress {
			return errors.New("Continue or abort the current operation first.")
		}
		local := checkoutLocalName(d.Target)
		checkWorktrees := func() (bool, error) {
			worktrees, err := services.worktree.List(ctx, target)
			if err != nil {
				return false, err
			}
			if held := checkoutWorktree(worktrees, local, target); held != "" {
				guard = views.ActionDialog{Kind: views.ActionJumpWorktree, Target: d.Target, WorktreePath: held}
				return true, nil
			}
			return false, nil
		}
		needBranches := d.Target.IsRemote
		needWorktrees := saveStash && !detach
		if needBranches && needWorktrees {
			var (
				branches    []model.BranchInfo
				branchErr   error
				held        bool
				worktreeErr error
				reads       sync.WaitGroup
			)
			reads.Go(func() { branches, branchErr = services.branch.ListBranches(ctx, target) })
			reads.Go(func() { held, worktreeErr = checkWorktrees() })
			reads.Wait()
			if branchErr != nil {
				return branchErr
			}
			localRef := "refs/heads/" + local
			if slices.ContainsFunc(branches, func(b model.BranchInfo) bool { return b.FullRef == localRef }) {
				ref = localRef
			}
			if worktreeErr != nil || held {
				return worktreeErr
			}
		} else {
			if needBranches {
				branches, err := services.branch.ListBranches(ctx, target)
				if err != nil {
					return err
				}
				localRef := "refs/heads/" + local
				if slices.ContainsFunc(branches, func(b model.BranchInfo) bool { return b.FullRef == localRef }) {
					ref = localRef
				}
			}
			if needWorktrees {
				if held, err := checkWorktrees(); held || err != nil {
					return err
				}
			}
		}
		switch {
		case saveStash:
			_, err = services.branch.StashAndSwitch(ctx, target, ref, detach)
		case detach:
			_, err = services.branch.CheckoutCommit(ctx, target, ref)
		default:
			_, err = services.branch.Switch(ctx, target, ref)
		}
		if err == nil || saveStash {
			return err
		}
		message := strings.ToLower(err.Error())
		if !detach && (strings.Contains(message, "already checked out") || strings.Contains(message, "already used by worktree")) {
			if held, _ := checkWorktrees(); held {
				return nil
			}
		}
		if errors.Is(err, branch.ErrDirtyWorkingTree) || strings.Contains(message, "would be overwritten by checkout") ||
			strings.Contains(message, "would be removed by checkout") {
			guard = d
			guard.Kind = views.ActionStashSwitch
			return nil
		}
		return err
	}, func(err error) {
		c.vm.SyncRunning = false
		if c.vm.SelectedWorktreePath != target || (d.ID != 0 &&
			(c.vm.ActionDialog == nil || c.vm.ActionDialog.ID != d.ID)) {
			return
		}
		if guard.Kind != "" {
			c.openActionDialogLocked(guard)
			return
		}
		if err != nil {
			if d.ID != 0 {
				d.Error = err.Error()
				c.vm.ActionDialog = &d
			}
			return
		}
		c.vm.ActionDialog = nil
		message := "Switched to '%s'"
		if detach {
			message = "Checked out '%s' (detached HEAD)"
		}
		if saveStash {
			message = "Stashed changes and " + strings.ToLower(message)
		}
		c.toastLocked(views.ToastSuccess, fmt.Sprintf(message, label))
	})
}
