package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo"

	"grove/cmd/grove-gui/theme"
	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/gitflow"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
)

func (c *Controller) adjustFontSizes(uiDelta, monoDelta int, reset bool) {
	c.update(func() bool {
		uiSize := c.vm.UIFontSize + max(-20, min(20, uiDelta))
		monoSize := c.vm.MonoFontSize + max(-20, min(20, monoDelta))
		if reset {
			uiSize, monoSize = 12, 12
		}
		m := theme.MetricsForFontSize(max(10, uiSize), max(10, monoSize))
		if c.vm.UIFontSize == m.UISize && c.vm.MonoFontSize == m.MonoSize {
			return false
		}
		uiConfig := c.vm.Config.UI
		uiConfig.FontSize, uiConfig.MonoFontSize = m.UISize, m.MonoSize
		c.changeUIDebouncedLocked(uiConfig)
		if !c.vm.SettingsOpen {
			c.toastLocked(views.ToastInfo, fmt.Sprintf("Font size: UI %dpx · Code %dpx", m.UISize, m.MonoSize))
		}
		return true
	})
}

func (c *Controller) setCommitFileFilter(path string) {
	c.update(func() bool {
		if c.vm.SelectedWorktreePath == "" || (path == c.vm.CommitFileFilter && c.vm.MiddleTab == views.TabHistory &&
			c.vm.SelectedStash == nil) {
			return false
		}
		c.vm.CommitFileFilter = path
		c.stopCommitSearchTimerLocked()
		c.closeStashLocked()
		if path != "" {
			c.vm.MiddleTab = views.TabHistory
			c.vm.CommitSearch = ""
			c.setFileFilterLocked("")
			c.clearDiscardLocked()
		}
		c.restartHistoryLocked()
		return true
	})
}

func (c *Controller) openFile(path string, reveal bool) {
	if !isValidRelativeGitPath(path) {
		return
	}
	c.openTargetWithHost(func(ctx context.Context, hostID, root string, svcs *app.Services) error {
		c.mu.Lock()
		pathSep := c.hostPathSepLocked(hostID)
		c.mu.Unlock()
		file := remotepath.Join(pathSep, root, path)
		if hostID != app.LocalHostID {
			if reveal {
				return errors.New("Reveal in file manager is only available for local repositories.")
			}
			return c.openRemoteExternal(ctx, hostID, file, workspace.ToolEditor, "")
		}
		if reveal {
			return workspace.RevealInFileManager(ctx, file)
		}
		return svcs.External.OpenExternal(ctx, file, workspace.ToolEditor)
	})
}

func (c *Controller) copyCommitMessage(hash string, copyText func(string)) {
	c.openTargetWithHost(func(ctx context.Context, _ string, target string, svcs *app.Services) error {
		commit, err := svcs.History.GetCommitDetail(ctx, target, hash)
		if err != nil {
			return err
		}
		message := app.FormatCommitMessage(commit.Subject, commit.Body)
		mygo.RunOnMain(func() {
			copyText(message)
			c.change(func() { c.toastLocked(views.ToastSuccess, "Copied commit message") })
		})
		return nil
	})
}

func (c *Controller) openActionDialog(d views.ActionDialog) {
	c.update(func() bool { return c.openActionDialogLocked(d) })
}

func (c *Controller) openActionDialogLocked(d views.ActionDialog) bool {
	if !c.canWriteLocked() || c.vm.OperationState.InProgress || c.vm.OperationState.HasConflicts {
		return false
	}
	c.tagDetailRequest.stop()
	c.conflictCheckRequest.stop()
	c.actionDialogID++
	d.ID = c.actionDialogID
	c.vm.ActionDialog = &d
	c.startDialogConflictCheckLocked(d)
	return true
}

func (c *Controller) startDialogConflictCheckLocked(d views.ActionDialog) {
	targetPath := c.vm.SelectedWorktreePath
	if targetPath == "" {
		return
	}
	svcs := c.servicesForHost(c.selectedHostIDLocked())
	if svcs == nil || svcs.Branch == nil {
		return
	}
	branchSvc := svcs.Branch
	dialogID := d.ID
	var work func(context.Context) (model.ConflictCheckResult, error)
	switch d.Kind {
	case views.ActionMerge:
		src := cmp.Or(d.Source.FullRef, d.Source.Name)
		dst := cmp.Or(d.Target.FullRef, d.Target.Name)
		if src == "" || dst == "" || d.Target.IsRemote || strings.HasPrefix(dst, "refs/remotes/") {
			return
		}
		work = func(ctx context.Context) (model.ConflictCheckResult, error) {
			return branchSvc.CheckConflicts(ctx, targetPath, model.ConflictCheckRequest{
				Kind:      model.ConflictCheckMerge,
				SourceRef: src,
				TargetRef: dst,
			})
		}
	case views.ActionRebase:
		src := cmp.Or(d.Source.FullRef, d.Source.Name)
		onto := cmp.Or(d.Target.FullRef, d.Target.Name)
		if src == "" || onto == "" || d.Source.IsRemote || strings.HasPrefix(src, "refs/remotes/") {
			return
		}
		work = func(ctx context.Context) (model.ConflictCheckResult, error) {
			return branchSvc.CheckConflicts(ctx, targetPath, model.ConflictCheckRequest{
				Kind:      model.ConflictCheckRebase,
				SourceRef: src,
				TargetRef: onto,
			})
		}
	case views.ActionCherryPick:
		hash := cmp.Or(d.Commit.Hash, d.Base)
		if hash == "" {
			return
		}
		work = func(ctx context.Context) (model.ConflictCheckResult, error) {
			return branchSvc.CheckConflicts(ctx, targetPath, model.ConflictCheckRequest{
				Kind:       model.ConflictCheckCherryPick,
				CommitHash: hash,
			})
		}
	case views.ActionRevert:
		hash := cmp.Or(d.Commit.Hash, d.Base)
		if hash == "" {
			return
		}
		work = func(ctx context.Context) (model.ConflictCheckResult, error) {
			return branchSvc.CheckConflicts(ctx, targetPath, model.ConflictCheckRequest{
				Kind:       model.ConflictCheckRevert,
				CommitHash: hash,
			})
		}
	case views.ActionGitFlowFinish:
		cfg := c.vm.GitFlow
		branchName := d.Target.Name
		if !cfg.Initialized || branchName == "" {
			return
		}
		flowKind := d.FlowKind
		work = func(ctx context.Context) (model.ConflictCheckResult, error) {
			return app.CheckGitFlowFinishConflicts(ctx, branchSvc, targetPath, cfg, flowKind, branchName)
		}
	default:
		return
	}

	c.vm.ActionDialog.ConflictCheckLoading = true
	loadLocked(c, &c.conflictCheckRequest, work, func(res model.ConflictCheckResult, err error) {
		active := c.vm.ActionDialog
		if active == nil || active.ID != dialogID {
			return
		}
		next := *active
		next.ConflictCheckLoading = false
		if err == nil {
			resCopy := res
			next.ConflictCheck = &resCopy
		}
		c.vm.ActionDialog = &next
	})
}

func (c *Controller) submitActionDialog(id uint64, input views.ActionInput) {
	c.update(func() bool {
		d := c.vm.ActionDialog
		if !c.canWriteLocked() || c.vm.OperationState.InProgress || c.vm.OperationState.HasConflicts || d == nil || d.ID != id {
			return false
		}
		if d.Kind == views.ActionDeleteBranch && (d.Target.IsRemote || d.Target.IsCurrent || (d.Unmerged && !input.Option)) {
			return false
		}
		switch d.Kind {
		case views.ActionCheckoutCommit:
			if input.Text != "" {
				for _, b := range d.Branches {
					if b.FullRef == input.Text || b.Name == input.Text {
						return c.activateRefLocked(b)
					}
				}
				return false
			}
			if c.checkoutDirtyLocked() {
				return false
			}
			c.runCheckoutLocked(*d, false, false)
			return true
		case views.ActionStashSwitch:
			c.rememberActionDefaultsLocked(*d, input)
			c.runCheckoutLocked(*d, true, input.Option)
			return true
		case views.ActionMerge:
			return c.submitMergeDialogLocked(*d, input)
		case views.ActionRebase:
			return c.submitRebaseDialogLocked(*d)
		case views.ActionCherryPick, views.ActionRevert:
			return c.submitCommitOpDialogLocked(*d)
		case views.ActionPush:
			return c.submitPushDialogLocked(*d, input)
		}
		name := strings.TrimSpace(input.Text)
		switch d.Kind {
		case views.ActionNewBranch, views.ActionRenameBranch, views.ActionCreateTag:
			if name == "" {
				return false
			}
		case views.ActionGitFlowStart:
			if name == "" || c.checkoutDirtyLocked() {
				return false
			}
		case views.ActionGitFlowFinish:
			if c.checkoutDirtyLocked() {
				return false
			}
		case views.ActionGitFlowInit:
			if app.ValidateGitFlowInit(input.FlowConfig.ProductionBranch, input.FlowConfig.DevelopBranch) != nil {
				return false
			}
		}
		message := "Running Git action…"
		if d.Kind == views.ActionSaveStash {
			message = "Saving stash…"
		}
		target := c.vm.SelectedWorktreePath
		hostID := c.selectedHostIDLocked()
		services := c.servicesForHost(hostID)
		if services == nil {
			return false
		}
		branches := slices.Clone(c.vm.Branches)
		defaultRemote := c.vm.DefaultRemote
		c.rememberActionDefaultsLocked(*d, input)
		var deleteResult app.DeleteBranchResult
		var tagPushError error
		var flowConflict bool
		c.writeLocked(target, message, func(ctx context.Context) error {
			state, err := services.Branch.InProgressOperation(ctx, target)
			if err != nil {
				return err
			}
			if state.InProgress {
				return errors.New("Continue or abort the current operation first.")
			}
			if d.Kind == views.ActionGitFlowFinish {
				result, err := services.GitFlow.Finish(ctx, target, d.FlowKind, d.Target.Name, gitflow.FinishOptions{
					DeleteBranch: input.Option, NoTag: !input.CreateTag, TagMessage: input.SecondaryText,
				})
				if !result.HasConflicts {
					return err
				}
				flowConflict = true
				operation, err := services.Branch.OperationState(ctx, target)
				if err != nil {
					operation = model.RepoOperationState{Kind: model.OpMerge, InProgress: true, HasConflicts: true, ConflictFiles: result.ConflictFiles}
				}
				c.update(func() bool {
					if c.selectedHostIDLocked() != hostID || c.vm.SelectedWorktreePath != target {
						return false
					}
					c.branchStateRequest.stop()
					c.vm.BranchesLoading = false
					c.vm.OperationState = operation
					c.updateStagedChangeCountLocked()
					c.vm.RefsRevision++
					c.vm.ChangesRevision++
					c.setHostRepoOperationStateLocked(hostID, target, operation)
					if active := c.vm.ActionDialog; active != nil && active.ID == id {
						c.vm.ActionDialog = nil
					}
					c.revealConflictLocked(target, operation.ConflictFiles)
					c.toastLocked(views.ToastWarn, fmt.Sprintf("Merge conflict while finishing '%s' — resolve conflicts and click Continue", d.Target.Name))
					return true
				})
				return nil
			}
			if err := c.executeAction(ctx, services, target, *d, input, name, branches, defaultRemote, &deleteResult); err != nil {
				return err
			}
			if d.Kind == views.ActionCreateTag && input.Option {
				_, tagPushError = services.Branch.PushTag(ctx, target, name)
			}
			return nil
		}, func(err error) {
			if d.Kind == views.ActionDropStash && err == nil && c.vm.SelectedWorktreePath == target {
				c.closeMatchingStashLocked(d.Stash)
			}
			if active := c.vm.ActionDialog; active == nil || active.ID != id {
				return
			}
			if flowConflict {
				c.vm.ActionDialog = nil
				return
			}
			if err == nil {
				c.vm.ActionDialog = nil
				switch {
				case tagPushError != nil:
					diag := app.DiagnoseGitError(tagPushError)
					actions := make([]views.ToastAction, 0, len(diag.Actions))
					for _, a := range diag.Actions {
						actions = append(actions, views.ToastAction{Kind: a.Kind, Label: a.Label})
					}
					c.setToastLocked(views.ToastMessage{
						Kind:    views.ToastWarn,
						Text:    fmt.Sprintf("Created tag '%s' locally. %s", name, diag.Summary),
						Hint:    diag.Hint,
						Detail:  diag.Detail,
						Actions: actions,
					})
					c.lastActionToastID = c.toastID
					c.toastHostID = hostID
					c.toastRepoPath = c.vm.SelectedRepoPath
					c.toastWorktreePath = target
					c.toastErrorKind = diag.Kind
				case d.Kind == views.ActionCreateTag && input.Option:
					c.toastLocked(views.ToastSuccess, "Created and pushed tag.")
				case d.Kind == views.ActionDeleteBranch && deleteResult.RemoteRef != "":
					c.toastLocked(views.ToastSuccess, "Deleted local and remote branch.")
				default:
					c.toastLocked(views.ToastSuccess, actionSuccess(d.Kind))
				}
			} else {
				next := *d
				next.Error = formatInlineError(err)
				next.Unmerged = d.Unmerged || errors.Is(err, branch.ErrBranchNotMerged)
				c.vm.ActionDialog = &next
			}
		})
		return true
	})
}

func (c *Controller) rememberActionDefaultsLocked(d views.ActionDialog, in views.ActionInput) {
	c.rememberDialogDefaultsLocked(func(u *config.UIConfig) {
		switch d.Kind {
		case views.ActionCreateTag:
			u.CreateTagPush = in.Option
		case views.ActionNewBranch:
			u.NewBranchCheckout = in.Option
		case views.ActionSaveStash:
			u.SaveStashIncludeUntracked = in.Option
		case views.ActionStashSwitch:
			u.StashSwitchReapply = in.Option
		case views.ActionGitFlowFinish:
			u.GitFlowFinishDeleteBranch = in.Option
			if d.FlowKind == model.FlowRelease || d.FlowKind == model.FlowHotfix {
				u.GitFlowFinishCreateTag = in.CreateTag
			}
		}
	})
}

func (c *Controller) currentBranchNameLocked() string {
	for _, b := range c.vm.Branches {
		if !b.IsRemote && b.IsCurrent {
			return b.Name
		}
	}
	if wt := c.vm.SelectedWorktree; wt != nil && wt.Branch != "" {
		return wt.Branch
	}
	if c.vm.SelectedRepo != nil {
		return c.vm.SelectedRepo.Branch
	}
	return ""
}

func (c *Controller) submitMergeDialogLocked(d views.ActionDialog, in views.ActionInput) bool {
	sourceRef := cmp.Or(d.Source.FullRef, d.Source.Name)
	targetRef := cmp.Or(d.Target.FullRef, d.Target.Name)
	targetName := cmp.Or(d.Target.Name, strings.TrimPrefix(targetRef, "refs/heads/"))
	if sourceRef == "" || targetRef == "" || targetName == "" || sourceRef == targetRef ||
		d.Target.IsRemote || strings.HasPrefix(targetRef, "refs/remotes/") {
		return false
	}
	strategy := cmp.Or(in.MergeStrategy, c.vm.MergeStrategy, model.MergeDefault)
	if _, ok := mergeStrategyConfigValue(strategy); !ok {
		return false
	}
	current := c.currentBranchNameLocked()
	if strategy != model.MergeFFOnly && targetName != current && c.checkoutDirtyLocked() {
		return false
	}
	target := c.vm.SelectedWorktreePath
	services := c.servicesForHost(c.selectedHostIDLocked())
	if services == nil || services.Branch == nil {
		return false
	}
	c.setMergeStrategyLocked(strategy)
	message, success := "Merging branch…", "Merge complete."
	if strategy == model.MergeFFOnly {
		message, success = "Fast-forwarding…", "Fast-forward complete."
	}
	var mergeConflict bool
	var mergeConflictFiles []string
	c.writeWithFlagsLocked(target, message, repoOpState{syncRunning: true}, func(ctx context.Context) error {
		state, err := services.Branch.OperationState(ctx, target)
		if err != nil {
			return err
		}
		if state.InProgress {
			return errors.New("Continue or abort the current operation first.")
		}
		if state.HasConflicts {
			return errors.New("Resolve existing conflicts first.")
		}
		if strategy == model.MergeFFOnly {
			_, err = services.Branch.FastForwardBranchTo(ctx, target, targetRef, sourceRef)
			if err != nil {
				return errors.Join(err, errors.New("If the branches have diverged, use Merge or Rebase."))
			}
			return nil
		}
		res, err := services.Branch.MergeBranchInto(ctx, target, sourceRef, targetRef, strategy == model.MergeNoFF)
		mergeConflict = res.HasConflicts
		mergeConflictFiles = res.ConflictFiles
		return branchSwitchError(err)
	}, func(err error) {
		if mergeConflict {
			c.revealConflictLocked(target, mergeConflictFiles)
		}
		active := c.vm.ActionDialog
		if active == nil || active.ID != d.ID {
			if err == nil {
				c.toastLocked(views.ToastSuccess, success)
			}
			return
		}
		if mergeConflict {
			c.vm.ActionDialog = nil
			return
		}
		if err == nil {
			c.vm.ActionDialog = nil
			c.toastLocked(views.ToastSuccess, success)
			return
		}
		next := *active
		next.Error = formatInlineError(err)
		c.vm.ActionDialog = &next
	})
	return true
}

func (c *Controller) submitRebaseDialogLocked(d views.ActionDialog) bool {
	sourceRef := cmp.Or(d.Source.FullRef, d.Source.Name)
	sourceName := cmp.Or(d.Source.Name, strings.TrimPrefix(sourceRef, "refs/heads/"))
	ontoRef := cmp.Or(d.Target.FullRef, d.Target.Name)
	if sourceRef == "" || sourceName == "" || ontoRef == "" || sourceRef == ontoRef ||
		d.Source.IsRemote || strings.HasPrefix(sourceRef, "refs/remotes/") {
		return false
	}
	current := c.currentBranchNameLocked()
	if sourceName != current && c.checkoutDirtyLocked() {
		return false
	}
	target := c.vm.SelectedWorktreePath
	services := c.servicesForHost(c.selectedHostIDLocked())
	if services == nil || services.Branch == nil {
		return false
	}
	var rebaseConflict bool
	var rebaseConflictFiles []string
	c.writeWithFlagsLocked(target, "Rebasing branch…", repoOpState{syncRunning: true}, func(ctx context.Context) error {
		state, err := services.Branch.OperationState(ctx, target)
		if err != nil {
			return err
		}
		if state.InProgress {
			return errors.New("Continue or abort the current operation first.")
		}
		if state.HasConflicts {
			return errors.New("Resolve existing conflicts first.")
		}
		res, err := services.Branch.RebaseBranchOnto(ctx, target, sourceRef, ontoRef)
		rebaseConflict = res.HasConflicts
		rebaseConflictFiles = res.ConflictFiles
		return branchSwitchError(err)
	}, func(err error) {
		if rebaseConflict {
			c.revealConflictLocked(target, rebaseConflictFiles)
		}
		active := c.vm.ActionDialog
		if active == nil || active.ID != d.ID {
			if err == nil {
				c.toastLocked(views.ToastSuccess, "Rebase complete.")
			}
			return
		}
		if rebaseConflict {
			c.vm.ActionDialog = nil
			return
		}
		if err == nil {
			c.vm.ActionDialog = nil
			c.toastLocked(views.ToastSuccess, "Rebase complete.")
			return
		}
		next := *active
		next.Error = formatInlineError(err)
		c.vm.ActionDialog = &next
	})
	return true
}

func (c *Controller) submitCommitOpDialogLocked(d views.ActionDialog) bool {
	hash := cmp.Or(d.Commit.Hash, d.Base)
	if hash == "" {
		return false
	}
	target := c.vm.SelectedWorktreePath
	services := c.servicesForHost(c.selectedHostIDLocked())
	if services == nil || services.Branch == nil {
		return false
	}
	isRevert := d.Kind == views.ActionRevert
	busyMsg, successMsg := "Cherry-picking commit…", "Cherry-picked commit."
	if isRevert {
		busyMsg, successMsg = "Reverting commit…", "Reverted commit."
	}
	var opConflict bool
	var opConflictFiles []string
	c.writeWithFlagsLocked(target, busyMsg, repoOpState{syncRunning: true}, func(ctx context.Context) error {
		state, err := services.Branch.OperationState(ctx, target)
		if err != nil {
			return err
		}
		if state.InProgress {
			return errors.New("Continue or abort the current operation first.")
		}
		if state.HasConflicts {
			return errors.New("Resolve existing conflicts first.")
		}
		var res model.BranchOpResult
		if isRevert {
			res, err = services.Branch.Revert(ctx, target, hash)
		} else {
			res, err = services.Branch.CherryPick(ctx, target, hash)
		}
		opConflict = res.HasConflicts
		opConflictFiles = res.ConflictFiles
		return err
	}, func(err error) {
		if opConflict {
			c.revealConflictLocked(target, opConflictFiles)
		}
		active := c.vm.ActionDialog
		if active == nil || active.ID != d.ID {
			if err == nil {
				c.toastLocked(views.ToastSuccess, successMsg)
			}
			return
		}
		if opConflict {
			c.vm.ActionDialog = nil
			return
		}
		if err == nil {
			c.vm.ActionDialog = nil
			c.toastLocked(views.ToastSuccess, successMsg)
			return
		}
		next := *active
		next.Error = formatInlineError(err)
		c.vm.ActionDialog = &next
	})
	return true
}

func (c *Controller) submitPushDialogLocked(_ views.ActionDialog, in views.ActionInput) bool {
	opts := in.PushOptions
	if strings.TrimSpace(opts.Branch) == "" {
		return false
	}
	svcs := c.activeServicesLocked()
	if svcs == nil || svcs.Diff == nil {
		return false
	}
	target := c.vm.SelectedWorktreePath
	c.rememberDialogDefaultsLocked(func(u *config.UIConfig) {
		u.PushAllTags = opts.PushAllTags
	})
	c.vm.ActionDialog = nil
	c.vm.PostPullNotice = nil
	c.vm.RecoveryDialog = nil
	busyMsg := "Pushing…"
	successMsg := "Branch pushed."
	switch {
	case opts.ForceWithLease && opts.PushAllTags:
		busyMsg = "Force pushing…"
		successMsg = "Force pushed branch and tags."
	case opts.ForceWithLease:
		busyMsg = "Force pushing…"
		successMsg = "Force pushed branch."
	case opts.PushAllTags:
		successMsg = "Branch and tags pushed."
	}
	c.writeWithFlagsLocked(target, busyMsg, repoOpState{syncRunning: true, pushing: true}, func(ctx context.Context) error {
		_, err := svcs.Diff.Push(ctx, target, opts)
		return err
	}, func(err error) {
		if err == nil {
			c.toastLocked(views.ToastSuccess, successMsg)
		}
	})
	return true
}

func actionSuccess(kind views.ActionKind) string {
	switch kind {
	case views.ActionNewBranch:
		return "Created branch."
	case views.ActionRenameBranch:
		return "Renamed branch."
	case views.ActionCreateTag:
		return "Created tag."
	case views.ActionDeleteTag:
		return "Deleted tag."
	case views.ActionGitFlowInit:
		return "Saved Git Flow configuration."
	case views.ActionGitFlowStart:
		return "Started Git Flow branch."
	case views.ActionGitFlowFinish:
		return "Finished Git Flow branch."
	case views.ActionDeleteBranch:
		return "Deleted branch."
	case views.ActionReset:
		return "Reset branch."
	case views.ActionSaveStash:
		return "Saved stash."
	case views.ActionDropStash:
		return "Dropped stash."
	}
	return "Git action complete."
}

func (c *Controller) executeAction(ctx context.Context, services *app.Services, repo string, d views.ActionDialog, in views.ActionInput, name string, branches []model.BranchInfo, defaultRemote string, deleteResult *app.DeleteBranchResult) error {
	switch d.Kind {
	case views.ActionNewBranch:
		_, err := services.Branch.CreateBranch(ctx, repo, name, d.Base, in.Option)
		return err
	case views.ActionRenameBranch:
		_, err := services.Branch.RenameBranch(ctx, repo, d.Target.Name, name)
		return err
	case views.ActionCreateTag:
		_, err := services.Branch.CreateTag(ctx, repo, name, d.Base, strings.TrimSpace(in.SecondaryText))
		return err
	case views.ActionDeleteTag:
		_, err := services.Branch.DeleteTag(ctx, repo, d.Tag.Name, in.Option)
		return err
	case views.ActionGitFlowInit:
		return services.GitFlow.Init(ctx, repo, in.FlowConfig)
	case views.ActionGitFlowStart:
		changes, err := services.Diff.ListChanges(ctx, repo)
		if err != nil {
			return err
		}
		if len(changes) != 0 {
			return gitflow.ErrDirtyWorkingTree
		}
		_, err = services.GitFlow.Start(ctx, repo, d.FlowKind, name)
		return err
	case views.ActionDeleteBranch:
		res, err := app.DeleteBranchWithRemote(ctx, services.Branch, app.DeleteBranchOptions{
			TargetPath:    repo,
			Branch:        d.Target,
			Branches:      branches,
			DefaultRemote: defaultRemote,
			Force:         d.Unmerged && in.Option,
			DeleteRemote:  in.DeleteRemote,
		})
		*deleteResult = res
		if err != nil {
			return err
		}
		return res.RemoteErr
	case views.ActionReset:
		_, err := services.Branch.Reset(ctx, repo, d.Commit.Hash, in.ResetMode)
		return err
	case views.ActionSaveStash:
		opts := stash.SaveOptions{Message: name, IncludeUntracked: in.Option}
		if d.File != "" {
			opts.Paths = []string{d.File}
		}
		_, err := services.Stash.Save(ctx, repo, opts)
		return err
	case views.ActionDropStash:
		ref, err := c.resolveStash(ctx, services.Stash, repo, d.Stash)
		if err != nil {
			return err
		}
		return services.Stash.Drop(ctx, repo, ref)
	default:
		return fmt.Errorf("unknown action %q", d.Kind)
	}
}

func (c *Controller) pushBranch(name string) {
	c.runBranch("", "Pushing branch…", "Pushed branch.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return svc.PushBranch(ctx, target, name)
	})
}

func (c *Controller) cherryPick(hash string) {
	c.runBranch("", "Cherry-picking commit…", "Cherry-picked commit.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return svc.CherryPick(ctx, target, hash)
	})
}

func (c *Controller) revert(hash string) {
	c.runBranch("", "Reverting commit…", "Reverted commit.", false, func(ctx context.Context, svc app.BranchService, target string) (model.BranchOpResult, error) {
		return svc.Revert(ctx, target, hash)
	})
}

func (c *Controller) selectStash(item model.StashItem) {
	c.update(func() bool {
		if c.vm.SelectedWorktreePath == "" || item.Hash == "" ||
			(c.vm.SelectedStash != nil && *c.vm.SelectedStash == item) {
			return false
		}
		c.cancelRefLocked()
		c.compareRequest.stop()
		c.vm.CompareFilesLoading = false
		c.closeStashLocked()
		c.clearDiffLocked()
		c.setFileFilterLocked("")
		c.clearDiscardLocked()
		c.vm.SelectedStash = &item
		c.loadStashFilesLocked()
		return true
	})
}

func (c *Controller) closeStash() {
	c.update(func() bool {
		if c.vm.SelectedStash == nil {
			return false
		}
		c.finishStashPreviewLocked()
		return true
	})
}

func (c *Controller) finishStashPreviewLocked() {
	c.closeStashLocked()
	if c.vm.CompareCommitHash != "" {
		c.loadCompareLocked("")
	}
}

func (c *Controller) closeStashLocked() {
	if c.vm.SelectedStash != nil {
		c.stashFilesRequest.stop()
		c.vm.SelectedStash, c.vm.StashFiles, c.vm.StashFilesLoading = nil, nil, false
		c.setFileFilterLocked("")
		c.clearDiffLocked()
	}
}

func (c *Controller) closeMatchingStashLocked(item model.StashItem) {
	if selected := c.vm.SelectedStash; selected != nil && selected.Ref == item.Ref && selected.Hash == item.Hash {
		c.finishStashPreviewLocked()
	}
}

func (c *Controller) loadStashFilesLocked() {
	item, target := *c.vm.SelectedStash, c.vm.SelectedWorktreePath
	svcs := c.activeServicesLocked()
	if svcs == nil || svcs.Stash == nil {
		c.vm.StashFilesLoading = false
		return
	}
	stashSvc := svcs.Stash
	c.vm.StashFilesLoading = true
	loadLocked(c, &c.stashFilesRequest, func(ctx context.Context) ([]model.FileChange, error) {
		ref, err := c.resolveStash(ctx, stashSvc, target, item)
		if err != nil {
			return nil, err
		}
		return stashSvc.GetFiles(ctx, target, ref)
	}, func(files []model.FileChange, err error) {
		c.vm.StashFiles, c.vm.StashFilesLoading = files, false
		c.reloadDiffLocked(files)
		c.showErrorLocked(err)
	})
}

func matchingStash(items []model.StashItem, wanted model.StashItem) (model.StashItem, bool) {
	var match model.StashItem
	count := 0
	for _, item := range items {
		if item.Hash == wanted.Hash {
			if item.Ref == wanted.Ref {
				return item, true
			}
			match = item
			count++
		}
	}
	return match, count == 1
}

// Stash indexes move when another stash is saved or removed.
func (c *Controller) resolveStash(ctx context.Context, stashSvc app.StashService, target string, wanted model.StashItem) (string, error) {
	items, err := stashSvc.List(ctx, target)
	if err != nil {
		return "", err
	}
	if item, ok := matchingStash(items, wanted); ok {
		return item.Ref, nil
	}
	return "", errors.New("This stash changed or was removed. Select it again from Stashes.")
}

func (c *Controller) runStash(item model.StashItem, pop bool) {
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.OperationState.InProgress || c.vm.OperationState.HasConflicts {
			return false
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Stash == nil || svcs.Branch == nil {
			return false
		}
		target := c.vm.SelectedWorktreePath
		message, success, run := "Applying stash…", "Applied stash.", svcs.Stash.Apply
		if pop {
			message, success, run = "Applying & deleting stash…", "Applied and deleted stash.", svcs.Stash.Pop
		}
		var conflictFiles []string
		c.writeLocked(target, message, func(ctx context.Context) error {
			state, err := svcs.Branch.OperationState(ctx, target)
			if err != nil {
				return err
			}
			if state.InProgress {
				return errors.New("Continue or abort the current operation first.")
			}
			if state.HasConflicts {
				return errors.New("Resolve existing conflicts first.")
			}
			ref, err := c.resolveStash(ctx, svcs.Stash, target, item)
			if err != nil {
				return err
			}
			runErr := run(ctx, target, ref)
			if runErr != nil {
				if after, stErr := svcs.Branch.OperationState(ctx, target); stErr == nil && after.HasConflicts {
					conflictFiles = after.ConflictFiles
				}
			}
			return runErr
		}, func(err error) {
			if len(conflictFiles) > 0 {
				c.revealConflictLocked(target, conflictFiles)
			}
			if err == nil {
				if pop && c.vm.SelectedWorktreePath == target {
					c.closeMatchingStashLocked(item)
				}
				c.toastLocked(views.ToastSuccess, success)
			}
		})
		return true
	})
}
