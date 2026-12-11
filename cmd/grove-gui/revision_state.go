package main

import (
	"context"
	"slices"
	"strings"
	"sync"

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
		c.stopPrefetchLocked()
		switchedToHistory := false
		if clicked.ref != "" && (vm.MiddleTab != views.TabHistory || vm.CommitSearch != "" || vm.CommitFileFilter != "") {
			switchedToHistory = true
			vm.MiddleTab, vm.CommitSearch, vm.CommitFileFilter = views.TabHistory, "", ""
			c.setFileFilterLocked("")
			c.clearDiscardLocked()
			c.clearHistoryLocked()
			if page, ok := c.cachedHistoryPageLocked(); ok {
				c.setHistoryPageLocked(page)
			}
		}
		if !compare || (anchor.hash == "" && anchor.ref == "") {
			anchor, clicked = clicked, revision{}
			c.clearCompareLocked()
			vm.HighlightedRef = anchor.ref
		}

		path := vm.SelectedWorktreePath
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Branch == nil {
			return false
		}
		branchSvc := svcs.Branch
		resolve := func(ctx context.Context, rev revision) (revision, error) {
			if !needsResolution(rev) {
				return rev, nil
			}
			hash, err := branchSvc.ResolveRefSHA(ctx, path, rev.ref)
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
			var a, b revision
			var errA, errB error
			if needsResolution(anchor) && needsResolution(clicked) {
				var reads sync.WaitGroup
				reads.Go(func() { a, errA = resolve(ctx, anchor) })
				reads.Go(func() { b, errB = resolve(ctx, clicked) })
				reads.Wait()
			} else {
				a, errA = resolve(ctx, anchor)
				if errA == nil {
					b, errB = resolve(ctx, clicked)
				}
			}
			if errA != nil {
				return [2]revision{}, errA
			}
			return [2]revision{a, b}, errB
		}, func(resolved [2]revision, err error) {
			c.pendingRef = revision{}
			if err != nil {
				c.showErrorLocked(err)
				if switchedToHistory && len(vm.Commits) == 0 && vm.MiddleTab == views.TabHistory && vm.SelectedWorktreePath != "" {
					c.loadHistoryLocked(true, "")
				}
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
		c.setFileFilterLocked("")
		c.loadCompareLocked("")
	} else if vm.SelectedCommitHash != "" && vm.CommitFiles == nil && !vm.CommitFilesLoading && vm.SelectedStash == nil {
		c.loadCommitFilesLocked(vm.SelectedCommitHash, false)
	}
	jump := anchor
	if target.hash != "" {
		jump = target
	}
	if jump.ref != "" || target.hash != "" {
		if commitIndex(vm.Commits, jump.hash) >= 0 {
			c.centerCommitLocked(jump.hash)
		} else if len(vm.Commits) == 0 || vm.HasMoreCommits || c.historyRequest.cancel != nil {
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
	c.setFileFilterLocked("")
	vm.CommitFilesLoading = false
	c.clearDiffLocked()
	needDetail := true
	if i := commitIndex(vm.Commits, anchor.hash); i >= 0 {
		vm.SelectedCommitDetail = &vm.Commits[i]
		if !vm.Commits[i].HasBody || vm.Commits[i].Body != "" {
			needDetail = false
		}
	}
	if needDetail {
		svcs := c.activeServicesLocked()
		if svcs != nil && svcs.History != nil {
			loadLocked(c, &c.commitDetailRequest, func(ctx context.Context) (model.CommitItem, error) {
				return svcs.History.GetCommitDetail(ctx, path, anchor.hash)
			}, func(detail model.CommitItem, err error) {
				if err == nil {
					if i := commitIndex(vm.Commits, anchor.hash); i >= 0 {
						detail.Graph = vm.Commits[i].Graph
					}
					vm.SelectedCommitDetail = &detail
				}
				c.showErrorLocked(err)
			})
		}
	} else {
		c.commitDetailRequest.stop()
	}
	if vm.CompareCommitHash != "" {
		c.commitFilesRequest.stop()
		return
	}
	c.loadCommitFilesLocked(anchor.hash, selectFirstFile)
}

func (c *Controller) loadCommitFilesLocked(hash string, selectFirstFile bool) {
	c.stopPrefetchLocked()
	vm := &c.vm
	path := vm.SelectedWorktreePath
	hostID := c.selectedHostIDLocked()
	repoKey := vm.SelectedRepoPath
	if repoKey == "" {
		repoKey = path
	}
	if files, ok := c.cachedHostCommitFilesLocked(hostID, repoKey, hash); ok {
		c.commitFilesRequest.stop()
		vm.CommitFiles, vm.CommitFilesLoading = files, false
		if selectFirstFile && len(files) > 0 && vm.CompareCommitHash == "" && vm.SelectedStash == nil {
			vm.SelectedFilePath = files[0].Path
			c.loadDiffLocked()
		} else if vm.CompareCommitHash == "" && vm.SelectedStash == nil {
			c.schedulePrefetchLocked()
		}
		return
	}
	svcs := c.servicesForHost(hostID)
	if svcs == nil || svcs.History == nil {
		vm.CommitFilesLoading = false
		return
	}
	vm.CommitFilesLoading = true
	loadLocked(c, &c.commitFilesRequest, func(ctx context.Context) ([]model.FileChange, error) {
		return svcs.History.GetCommitFiles(ctx, path, hash)
	}, func(files []model.FileChange, err error) {
		vm.CommitFiles, vm.CommitFilesLoading = files, false
		if err == nil {
			c.cacheHostCommitFilesLocked(hostID, repoKey, hash, files)
		}
		if selectFirstFile && len(files) > 0 && vm.CompareCommitHash == "" && vm.SelectedStash == nil {
			vm.SelectedFilePath = files[0].Path
			c.loadDiffLocked()
		} else if err == nil && vm.CompareCommitHash == "" && vm.SelectedStash == nil {
			c.schedulePrefetchLocked()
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
		c.setFileFilterLocked("")
		c.clearDiffLocked()
	}
	return true
}

func (c *Controller) clearCompare() {
	c.update(func() bool {
		c.cancelRefLocked()
		if !c.clearCompareLocked() {
			return false
		}
		if c.vm.SelectedCommitHash != "" && c.vm.CommitFiles == nil && !c.vm.CommitFilesLoading &&
			c.vm.SelectedStash == nil && c.vm.SelectedWorktreePath != "" {
			c.loadCommitFilesLocked(c.vm.SelectedCommitHash, false)
		}
		return true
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
	c.stopPrefetchLocked()
	vm := &c.vm
	path, a, b := vm.SelectedWorktreePath, vm.SelectedCommitHash, vm.CompareCommitHash
	vm.CompareFiles, vm.CompareFilesLoading = nil, true
	vm.CompareFilesFailed = false
	c.clearDiffLocked()
	speculative := selected != ""
	var specGen uint64
	if speculative {
		vm.SelectedFilePath = selected
		c.loadDiffLocked()
		specGen = c.diffRequest.generation
	}
	svcs := c.activeServicesLocked()
	if svcs == nil || svcs.Diff == nil {
		vm.CompareFilesLoading = false
		return
	}
	loadLocked(c, &c.compareRequest, func(ctx context.Context) ([]model.FileChange, error) {
		return svcs.Diff.GetRangeDiff(ctx, path, a, b)
	}, func(files []model.FileChange, err error) {
		vm.CompareFiles, vm.CompareFilesLoading = files, false
		vm.CompareFilesFailed = err != nil
		if len(files) == 0 {
			if speculative {
				c.clearDiffLocked()
			}
		} else {
			target := selected
			if !hasFile(files, target, false) {
				target = files[0].Path
			}
			if !speculative || vm.SelectedFilePath != target || c.diffRequest.generation != specGen {
				vm.SelectedFilePath = target
				c.loadDiffLocked()
			} else if !vm.DiffLoading {
				c.schedulePrefetchLocked()
			}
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
		c.stopPrefetchLocked()
		c.resetTableOptionsLocked()
		vm.SelectedFilePath, c.diffForced = path, false
		c.loadDiffLocked()
		return true
	})
}
