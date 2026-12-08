package main

import (
	"context"
	"slices"
	"strings"

	"grove/cmd/grove-gui/views"
	"grove/internal/core/model"
)

type revision struct{ hash, label, ref string }

func commitIndex(commits []model.CommitItem, hash string) int {
	return slices.IndexFunc(commits, func(commit model.CommitItem) bool { return commit.Hash == hash })
}

func shortCommit(hash string) string { return hash[:min(7, len(hash))] }

func (c *Controller) jumpToRef(ref, tip string) {
	label := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/"), "refs/tags/")
	c.selectRevision(revision{tip, label, ref}, false)
}

func (c *Controller) compareSelectRef(ref, label, tip string) {
	c.selectRevision(revision{tip, label, ref}, true)
}

func (c *Controller) selectCommit(hash string) {
	c.selectRevision(revision{hash, shortCommit(hash), ""}, false)
}

func (c *Controller) compareSelectCommit(hash string) {
	c.selectRevision(revision{hash, shortCommit(hash), ""}, true)
}

func (c *Controller) cancelRefLocked() {
	c.refRequest.stop()
	c.pendingRef = revision{}
}

func (c *Controller) selectRevision(clicked revision, compare bool) {
	if strings.HasPrefix(clicked.ref, "refs/tags/") {
		// The stored object ID can refer to an annotated tag.
		clicked.hash = ""
	}
	needsResolution := func(rev revision) bool { return rev.ref != "" && len(rev.hash) < 40 }
	c.update(func() bool {
		vm := &c.vm
		if vm.SelectedWorktreePath == "" || (clicked.ref == "" &&
			(clicked.hash == "" || vm.MiddleTab != views.TabHistory ||
				(commitIndex(vm.Commits, clicked.hash) < 0 &&
					(vm.SelectedCommitDetail == nil || !slices.Contains(vm.SelectedCommitDetail.Parents, clicked.hash))))) {
			return false
		}

		anchor := revision{vm.SelectedCommitHash, vm.CompareLabelA, vm.CompareRefA}
		if c.pendingRef.ref != "" {
			anchor = c.pendingRef
		}
		c.closeStashLocked()
		c.cancelRefLocked()
		if clicked.ref != "" && (vm.MiddleTab != views.TabHistory || vm.CommitSearch != "" || vm.CommitFileFilter != "") {
			vm.MiddleTab, vm.CommitSearch, vm.CommitFileFilter = views.TabHistory, "", ""
			vm.FileFilter = ""
			c.clearDiscardLocked()
			c.clearHistoryLocked()
			c.loadHistoryLocked(true, "")
		}
		if !compare || (anchor.hash == "" && anchor.ref == "") {
			anchor, clicked = clicked, revision{}
			c.clearCompareLocked()
			vm.HighlightedRef = anchor.ref
		}

		path := vm.SelectedWorktreePath
		resolve := func(ctx context.Context, rev revision) (revision, error) {
			if !needsResolution(rev) {
				return rev, nil
			}
			hash, err := c.branch.ResolveRefSHA(ctx, path, rev.ref)
			rev.hash = hash
			return rev, err
		}
		if !needsResolution(anchor) && !needsResolution(clicked) {
			c.applyRevisionLocked(anchor, clicked)
			return true
		}

		if needsResolution(anchor) {
			c.pendingRef = anchor
		}
		loadLocked(c, &c.refRequest, func(ctx context.Context) ([2]revision, error) {
			a, err := resolve(ctx, anchor)
			if err != nil {
				return [2]revision{}, err
			}
			b, err := resolve(ctx, clicked)
			return [2]revision{a, b}, err
		}, func(resolved [2]revision, err error) {
			c.pendingRef = revision{}
			if err != nil {
				c.showErrorLocked(err)
				return
			}
			c.applyRevisionLocked(resolved[0], resolved[1])
		})
		return true
	})
}

func (c *Controller) applyRevisionLocked(anchor, target revision) {
	vm := &c.vm
	if target.hash == "" || target.hash == anchor.hash || target.hash == vm.CompareCommitHash {
		c.clearCompareLocked()
		target = revision{}
	}
	vm.HighlightedRef = anchor.ref
	c.setAnchorLocked(anchor, false)
	if target.hash != "" {
		vm.CompareCommitHash, vm.CompareLabelB, vm.CompareRefB = target.hash, target.label, target.ref
		vm.FileFilter = ""
		c.loadCompareLocked("")
	}
	jump := anchor
	if target.hash != "" {
		jump = target
	}
	if jump.ref != "" || target.hash != "" {
		if commitIndex(vm.Commits, jump.hash) >= 0 {
			c.centerCommitLocked(jump.hash)
		} else if vm.HasMoreCommits || c.historyRequest.cancel != nil {
			c.loadHistoryLocked(len(vm.Commits) == 0, jump.hash)
		} else {
			c.toastLocked(views.ToastInfo, "Commit outside current log window — showing details")
		}
	}
}

func (c *Controller) centerCommitLocked(hash string) {
	c.vm.ScrollToCommitHash = hash
	c.vm.ScrollToCommitSeq++
}

func (c *Controller) setAnchorLocked(anchor revision, selectFirstFile bool) {
	vm := &c.vm
	vm.CompareLabelA, vm.CompareRefA = anchor.label, anchor.ref
	if vm.SelectedCommitHash == anchor.hash {
		return
	}
	path := vm.SelectedWorktreePath
	vm.SelectedCommitHash, vm.SelectedCommitDetail, vm.CommitFiles = anchor.hash, nil, nil
	vm.FileFilter, vm.CommitFilesLoading = "", true
	c.clearDiffLocked()
	if i := commitIndex(vm.Commits, anchor.hash); i >= 0 {
		vm.SelectedCommitDetail = &vm.Commits[i]
	}
	loadLocked(c, &c.commitDetailRequest, func(ctx context.Context) (model.CommitItem, error) {
		return c.services.Load().history.GetCommitDetail(ctx, path, anchor.hash)
	}, func(detail model.CommitItem, err error) {
		if err == nil {
			if i := commitIndex(vm.Commits, anchor.hash); i >= 0 {
				detail.Graph = vm.Commits[i].Graph
			}
			vm.SelectedCommitDetail = &detail
		}
		c.showErrorLocked(err)
	})
	loadLocked(c, &c.commitFilesRequest, func(ctx context.Context) ([]model.FileChange, error) {
		return c.services.Load().history.GetCommitFiles(ctx, path, anchor.hash)
	}, func(files []model.FileChange, err error) {
		vm.CommitFiles, vm.CommitFilesLoading = files, false
		if selectFirstFile && len(files) > 0 && vm.CompareCommitHash == "" && vm.SelectedStash == nil {
			vm.SelectedFilePath = files[0].Path
			c.loadDiffLocked()
		}
		c.showErrorLocked(err)
	})
}

func (c *Controller) clearCompareLocked() bool {
	if c.vm.CompareCommitHash == "" {
		return false
	}
	c.compareRequest.stop()
	c.vm.CompareCommitHash, c.vm.CompareLabelB, c.vm.CompareRefB = "", "", ""
	c.vm.CompareFiles, c.vm.CompareFilesLoading = nil, false
	c.vm.CompareFilesFailed = false
	if c.vm.SelectedStash == nil {
		c.vm.FileFilter = ""
		c.clearDiffLocked()
	}
	return true
}

func (c *Controller) clearCompare() {
	c.update(func() bool {
		c.cancelRefLocked()
		return c.clearCompareLocked()
	})
}

func (c *Controller) swapCompare() {
	c.update(func() bool {
		vm := &c.vm
		if vm.CompareCommitHash == "" || vm.SelectedStash != nil {
			return false
		}
		c.cancelRefLocked()
		a := revision{vm.CompareCommitHash, vm.CompareLabelB, vm.CompareRefB}
		vm.CompareCommitHash, vm.CompareLabelB, vm.CompareRefB = vm.SelectedCommitHash, vm.CompareLabelA, vm.CompareRefA
		vm.HighlightedRef = a.ref
		selected := vm.SelectedFilePath
		c.setAnchorLocked(a, false)
		c.loadCompareLocked(selected)
		return true
	})
}

func (c *Controller) loadCompareLocked(selected string) {
	vm := &c.vm
	path, a, b := vm.SelectedWorktreePath, vm.SelectedCommitHash, vm.CompareCommitHash
	vm.CompareFiles, vm.CompareFilesLoading = nil, true
	vm.CompareFilesFailed = false
	c.clearDiffLocked()
	loadLocked(c, &c.compareRequest, func(ctx context.Context) ([]model.FileChange, error) {
		return c.services.Load().diff.GetRangeDiff(ctx, path, a, b)
	}, func(files []model.FileChange, err error) {
		vm.CompareFiles, vm.CompareFilesLoading = files, false
		vm.CompareFilesFailed = err != nil
		if len(files) != 0 {
			if !hasFile(files, selected, false) {
				selected = files[0].Path
			}
			vm.SelectedFilePath = selected
			c.loadDiffLocked()
		}
		c.showErrorLocked(err)
	})
}

func (c *Controller) selectCompareFile(path string) {
	c.update(func() bool {
		vm := &c.vm
		if vm.CompareCommitHash == "" || vm.SelectedStash != nil || !hasFile(vm.CompareFiles, path, false) ||
			(vm.SelectedFilePath == path && (vm.DiffLoading || vm.CurrentDiff != nil)) {
			return false
		}
		c.resetTableOptionsLocked()
		vm.SelectedFilePath, c.diffForced = path, false
		c.loadDiffLocked()
		return true
	})
}
