package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"

	"grove/cmd/grove-gui/theme"
	"grove/cmd/grove-gui/views"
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
		c.changeUILocked(uiConfig)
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
		c.closeStashLocked()
		if path != "" {
			c.vm.MiddleTab = views.TabHistory
			c.vm.CommitSearch, c.vm.FileFilter = "", ""
			c.clearDiscardLocked()
		}
		c.restartHistoryLocked()
		return true
	})
}

func (c *Controller) openFile(path string, reveal bool) {
	if !filepath.IsLocal(path) || path == "." {
		return
	}
	c.openTarget(func(ctx context.Context, root string) error {
		file := filepath.Join(root, path)
		if reveal {
			return exec.CommandContext(ctx, "/usr/bin/open", "-R", file).Run()
		}
		return c.services.Load().external.OpenExternal(ctx, file, workspace.ToolEditor)
	})
}

func (c *Controller) copyCommitMessage(hash string, copyText func(string)) {
	c.openTarget(func(ctx context.Context, target string) error {
		commit, err := c.services.Load().history.GetCommitDetail(ctx, target, hash)
		if err != nil {
			return err
		}
		message := commit.Subject
		if commit.Body != "" {
			message += "\n\n" + commit.Body
		}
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
	if !c.canWriteLocked() || c.vm.OperationState.InProgress {
		return false
	}
	if d.Kind == views.ActionBranchDrop && (d.Source.FullRef == "" || d.Target.FullRef == "" || d.Source.FullRef == d.Target.FullRef) {
		return false
	}
	c.actionDialogID++
	d.ID = c.actionDialogID
	c.vm.ActionDialog = &d
	return true
}

func (c *Controller) submitActionDialog(id uint64, input views.ActionInput) {
	c.update(func() bool {
		d := c.vm.ActionDialog
		if !c.canWriteLocked() || c.vm.OperationState.InProgress || d == nil || d.ID != id {
			return false
		}
		if d.Kind == views.ActionDeleteBranch && (d.Target.IsRemote || d.Target.IsCurrent || (d.Unmerged && !input.Option)) {
			return false
		}
		switch d.Kind {
		case views.ActionCheckoutCommit:
			if c.checkoutDirtyLocked() {
				return false
			}
			c.runCheckoutLocked(*d, false)
			return true
		case views.ActionStashSwitch:
			c.runCheckoutLocked(*d, true)
			return true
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
			prod := strings.TrimSpace(input.FlowConfig.ProductionBranch)
			dev := strings.TrimSpace(input.FlowConfig.DevelopBranch)
			if prod == "" || dev == "" || prod == dev {
				return false
			}
		}
		message := "Running Git action…"
		if d.Kind == views.ActionSaveStash {
			message = "Saving stash…"
		}
		target := c.vm.SelectedWorktreePath
		var deleteRemoteRef string
		if d.Kind == views.ActionDeleteBranch && input.DeleteRemote {
			deleteRemoteRef = branch.MatchingRemoteBranch(d.Target, c.vm.Branches, cmp.Or(c.vm.DefaultRemote, "origin"))
		}
		var tagPushError error
		var flowConflict bool
		c.writeLocked(target, message, func(ctx context.Context) error {
			state, err := c.branch.OperationState(ctx, target)
			if err != nil {
				return err
			}
			if state.InProgress {
				return errors.New("Continue or abort the current operation first.")
			}
			if d.Kind == views.ActionGitFlowFinish {
				result, err := c.gitFlow.Finish(ctx, target, d.FlowKind, d.Target.Name, gitflow.FinishOptions{
					DeleteBranch: input.Option, NoTag: !input.CreateTag, TagMessage: input.SecondaryText,
				})
				if !result.HasConflicts {
					return err
				}
				flowConflict = true
				operation, err := c.branch.OperationState(ctx, target)
				if err != nil {
					operation = model.RepoOperationState{Kind: model.OpMerge, InProgress: true, HasConflicts: true, ConflictFiles: result.ConflictFiles}
				}
				c.update(func() bool {
					if c.vm.SelectedWorktreePath != target {
						return false
					}
					c.branchStateRequest.stop()
					c.vm.BranchesLoading = false
					c.vm.OperationState = operation
					c.vm.RepoOperations[target] = operation.Kind
					if active := c.vm.ActionDialog; active != nil && active.ID == id {
						c.vm.ActionDialog = nil
					}
					c.toastLocked(views.ToastWarn, fmt.Sprintf("Merge conflict while finishing '%s' — resolve conflicts and click Continue", d.Target.Name))
					return true
				})
				return nil
			}
			if err := c.executeAction(ctx, target, *d, input, name, deleteRemoteRef); err != nil {
				return err
			}
			if d.Kind == views.ActionCreateTag && input.Option {
				_, tagPushError = c.branch.PushTag(ctx, target, name)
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
					c.toastLocked(views.ToastWarn, fmt.Sprintf("Created tag '%s' locally. Push failed: %v", name, tagPushError))
				case d.Kind == views.ActionCreateTag && input.Option:
					c.toastLocked(views.ToastSuccess, "Created and pushed tag.")
				case d.Kind == views.ActionDeleteBranch && deleteRemoteRef != "":
					c.toastLocked(views.ToastSuccess, "Deleted local and remote branch.")
				default:
					c.toastLocked(views.ToastSuccess, actionSuccess(d.Kind, input.DropAction))
				}
			} else {
				next := *d
				next.Error = err.Error()
				next.Unmerged = d.Unmerged || errors.Is(err, branch.ErrBranchNotMerged)
				c.vm.ActionDialog = &next
			}
		})
		return true
	})
}

func actionSuccess(kind views.ActionKind, dropAction string) string {
	switch kind {
	case views.ActionBranchDrop:
		switch dropAction {
		case "merge":
			return "Merge complete."
		case "rebase":
			return "Rebase complete."
		default:
			return "Fast-forward complete."
		}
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

func (c *Controller) executeAction(ctx context.Context, repo string, d views.ActionDialog, in views.ActionInput, name, deleteRemoteRef string) error {
	switch d.Kind {
	case views.ActionNewBranch:
		_, err := c.branch.CreateBranch(ctx, repo, name, d.Base, in.Option)
		return err
	case views.ActionRenameBranch:
		_, err := c.branch.RenameBranch(ctx, repo, d.Target.Name, name)
		return err
	case views.ActionCreateTag:
		_, err := c.branch.CreateTag(ctx, repo, name, d.Base, strings.TrimSpace(in.SecondaryText))
		return err
	case views.ActionDeleteTag:
		_, err := c.branch.DeleteTag(ctx, repo, d.Tag.Name, in.Option)
		return err
	case views.ActionGitFlowInit:
		return c.gitFlow.Init(ctx, repo, in.FlowConfig)
	case views.ActionGitFlowStart:
		changes, err := c.services.Load().diff.ListChanges(ctx, repo)
		if err != nil {
			return err
		}
		if len(changes) != 0 {
			return gitflow.ErrDirtyWorkingTree
		}
		_, err = c.gitFlow.Start(ctx, repo, d.FlowKind, name)
		return err
	case views.ActionDeleteBranch:
		_, err := c.branch.DeleteBranch(ctx, repo, d.Target.Name, d.Unmerged && in.Option, deleteRemoteRef)
		return err
	case views.ActionReset:
		_, err := c.branch.Reset(ctx, repo, d.Commit.Hash, in.ResetMode)
		return err
	case views.ActionSaveStash:
		opts := stash.SaveOptions{Message: name, IncludeUntracked: in.Option}
		if d.File != "" {
			opts.Paths = []string{d.File}
		}
		_, err := c.services.Load().stash.Save(ctx, repo, opts)
		return err
	case views.ActionDropStash:
		ref, err := c.resolveStash(ctx, repo, d.Stash)
		if err != nil {
			return err
		}
		return c.services.Load().stash.Drop(ctx, repo, ref)
	case views.ActionBranchDrop:
		return c.executeBranchDrop(ctx, repo, d, in)
	default:
		return fmt.Errorf("unknown action %q", d.Kind)
	}
}

func (c *Controller) executeBranchDrop(ctx context.Context, repo string, d views.ActionDialog, in views.ActionInput) error {
	var err error
	switch {
	case in.DropAction == "merge" && !d.Target.IsRemote:
		_, err = c.branch.MergeBranchInto(ctx, repo, d.Source.FullRef, d.Target.FullRef, in.Option)
	case in.DropAction == "rebase" && !d.Source.IsRemote:
		_, err = c.branch.RebaseBranchOnto(ctx, repo, d.Source.FullRef, d.Target.FullRef)
	case in.DropAction == "ff" && !d.Target.IsRemote:
		_, err = c.branch.FastForwardBranchTo(ctx, repo, d.Target.FullRef, d.Source.FullRef)
		if err != nil {
			err = fmt.Errorf("Fast-forward failed. If the branches have diverged, use Merge or Rebase. %w", err)
		}
	default:
		return errors.New("This operation requires a local branch.")
	}
	if errors.Is(err, branch.ErrDirtyWorkingTree) {
		return errors.New("Working tree has uncommitted changes. Commit or stash changes before switching branches.")
	}
	return err
}

func (c *Controller) pushBranch(name string) {
	c.runBranch("", "Pushing branch…", "Pushed branch.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.PushBranch(ctx, target, name)
	})
}

func (c *Controller) cherryPick(hash string) {
	c.runBranch("", "Cherry-picking commit…", "Cherry-picked commit.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.CherryPick(ctx, target, hash)
	})
}

func (c *Controller) revert(hash string) {
	c.runBranch("", "Reverting commit…", "Reverted commit.", false, func(ctx context.Context, target string) (model.BranchOpResult, error) {
		return c.branch.Revert(ctx, target, hash)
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
		c.vm.FileFilter = ""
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
		c.vm.FileFilter = ""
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
	c.vm.StashFilesLoading = true
	loadLocked(c, &c.stashFilesRequest, func(ctx context.Context) ([]model.FileChange, error) {
		ref, err := c.resolveStash(ctx, target, item)
		if err != nil {
			return nil, err
		}
		return c.services.Load().stash.GetFiles(ctx, target, ref)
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
func (c *Controller) resolveStash(ctx context.Context, target string, wanted model.StashItem) (string, error) {
	items, err := c.services.Load().stash.List(ctx, target)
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
		if !c.canWriteLocked() || c.vm.OperationState.InProgress {
			return false
		}
		target := c.vm.SelectedWorktreePath
		message, success, run := "Applying stash…", "Applied stash.", c.services.Load().stash.Apply
		if pop {
			message, success, run = "Popping stash…", "Popped stash.", c.services.Load().stash.Pop
		}
		c.writeLocked(target, message, func(ctx context.Context) error {
			state, err := c.branch.OperationState(ctx, target)
			if err != nil {
				return err
			}
			if state.InProgress {
				return errors.New("Continue or abort the current operation first.")
			}
			ref, err := c.resolveStash(ctx, target, item)
			if err != nil {
				return err
			}
			return run(ctx, target, ref)
		}, func(err error) {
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
