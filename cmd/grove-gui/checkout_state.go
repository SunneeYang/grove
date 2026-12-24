package main

import (
	"context"
	"fmt"
	"strings"

	"grove/cmd/grove-gui/views"
	"grove/internal/app"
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
	if commit.Hash == "" {
		return
	}
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.OperationState.InProgress || c.vm.OperationState.HasConflicts {
			return false
		}
		current := c.vm.SelectedRepo.Branch
		if wt := c.vm.SelectedWorktree; wt != nil {
			current = wt.Branch
		}
		plan := app.PlanCommitCheckout(c.vm.Branches, current, commit)
		if len(plan.Candidates) == 0 && plan.CurrentBranch != "" {
			c.toastLocked(views.ToastInfo, fmt.Sprintf("Already on '%s'", plan.CurrentBranch))
			return true
		}
		return c.openActionDialogLocked(views.ActionDialog{
			Kind:     views.ActionCheckoutCommit,
			Base:     commit.Hash,
			Commit:   commit,
			Branches: plan.Candidates,
		})
	})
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
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.History == nil {
			return true
		}
		loadLocked(c, &c.tagDetailRequest, func(ctx context.Context) (model.CommitItem, error) {
			return svcs.History.GetCommitDetail(ctx, target, d.Base)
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
	c.update(func() bool { return c.activateRefLocked(b) })
}

func (c *Controller) activateRefLocked(b model.BranchInfo) bool {
	if b.FullRef == "" || !c.canWriteLocked() || c.vm.OperationState.InProgress || c.vm.OperationState.HasConflicts {
		return false
	}
	current := c.vm.SelectedRepo.Branch
	if wt := c.vm.SelectedWorktree; wt != nil {
		current = wt.Branch
	}
	plan := app.PlanBranchCheckout(c.vm.Branches, c.vm.SelectedRepo.Worktrees, c.vm.SelectedWorktreePath, current, c.checkoutDirtyLocked(), b)
	switch plan.Kind {
	case app.CheckoutAlreadyCurrent:
		c.vm.ActionDialog = nil
		c.toastLocked(views.ToastInfo, fmt.Sprintf("Already on '%s'", plan.LocalName))
		return true
	case app.CheckoutHeldByWorktree:
		return c.openActionDialogLocked(views.ActionDialog{Kind: views.ActionJumpWorktree, Target: plan.Target, WorktreePath: plan.WorktreePath})
	case app.CheckoutNeedsStash:
		return c.openActionDialogLocked(views.ActionDialog{Kind: views.ActionStashSwitch, Target: plan.Target, Base: plan.BaseRef})
	default:
		c.vm.ActionDialog = nil
		c.runCheckoutLocked(views.ActionDialog{Target: plan.Target, Base: plan.BaseRef}, false, false)
		return true
	}
}

func (c *Controller) runCheckoutLocked(d views.ActionDialog, saveStash, reapplyStash bool) {
	target := c.vm.SelectedWorktreePath
	services := c.activeServicesLocked()
	if services == nil {
		return
	}
	var outcome app.CheckoutOutcome
	var guard views.ActionDialog
	c.writeWithFlagsLocked(target, "Checking out…", repoOpState{syncRunning: true}, func(ctx context.Context) error {
		var err error
		outcome, err = app.ExecuteCheckout(ctx, services.Branch, services.Stash, services.Worktree, app.CheckoutRequest{
			TargetPath:   target,
			Target:       d.Target,
			BaseRef:      d.Base,
			CommitHash:   d.Commit.Hash,
			SaveStash:    saveStash,
			ReapplyStash: reapplyStash,
		})
		if err != nil {
			return err
		}
		switch outcome.Kind {
		case app.CheckoutOutcomeHeldByWorktree:
			guard = views.ActionDialog{Kind: views.ActionJumpWorktree, Target: d.Target, WorktreePath: outcome.WorktreePath}
		case app.CheckoutOutcomeNeedsStash:
			guard = d
			guard.Kind = views.ActionStashSwitch
		}
		return nil
	}, func(err error) {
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
				d.Error = formatInlineError(err)
				c.vm.ActionDialog = &d
			}
			return
		}
		c.vm.ActionDialog = nil
		if outcome.HasConflicts {
			c.revealConflictLocked(target, outcome.ConflictFiles)
			c.setToastLocked(views.ToastMessage{
				Kind:   views.ToastWarn,
				Text:   fmt.Sprintf("Switched to '%s' with stash conflicts", outcome.Label),
				Hint:   "Resolve conflicts in Local Changes. Your changes remain saved in Stashes.",
				Detail: outcome.ReapplyError,
			})
			return
		}
		if outcome.ReapplyError != "" {
			c.setToastLocked(views.ToastMessage{
				Kind:   views.ToastWarn,
				Text:   fmt.Sprintf("Switched to '%s' (stash preserved)", outcome.Label),
				Hint:   "Could not reapply stashed changes automatically. Apply manually from Stashes.",
				Detail: outcome.ReapplyError,
			})
			return
		}
		message := "Switched to '%s'"
		if outcome.Detached {
			message = "Checked out '%s' (detached HEAD)"
		}
		switch {
		case outcome.Reapplied:
			message += " and reapplied changes"
		case outcome.SaveStash:
			message = "Stashed changes and " + strings.ToLower(message)
		}
		c.toastLocked(views.ToastSuccess, fmt.Sprintf(message, outcome.Label))
	})
}
