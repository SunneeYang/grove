package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"grove/cmd/grove-gui/views"
	"grove/internal/core/gitexec"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
)

func (c *Controller) resetRepoFeaturesLocked() {
	c.flowRequest.stop()
	c.lfsStatusRequest.stop()
	c.vm.GitFlow, c.vm.LFSStatus = model.GitFlowConfig{}, model.LFSStatus{}
	c.vm.DefaultRemote = "origin"
	c.vm.GitFlowLoading, c.vm.LFSStatusLoading = false, false
	c.lfsTargetGeneration++
	c.vm.LFSBusy, c.vm.LFSBusyMessage, c.vm.LFSOutput = false, "", ""
	c.closeLFSModalLocked()
	c.lfsLocksRequest.stop()
	c.vm.LFSLocksLoaded, c.vm.LFSLocksLoading, c.vm.LFSLocks, c.vm.LFSLocksError = false, false, nil, ""
}

func (c *Controller) loadRepoFeaturesLocked() {
	target := c.vm.SelectedWorktreePath
	if target == "" {
		return
	}
	c.vm.GitFlowLoading, c.vm.LFSStatusLoading = true, true
	services := c.services.Load()
	loadLocked(c, &c.flowRequest, func(ctx context.Context) (model.GitFlowConfig, error) {
		return services.gitFlow.Detect(gitexec.WithBackground(ctx), target)
	}, func(cfg model.GitFlowConfig, err error) {
		c.vm.GitFlowLoading = false
		if err == nil {
			c.vm.GitFlow = cfg
			c.cacheTargetLocked().flow = cfg
		}
	})
	if c.vm.LFSModalOpen {
		c.lfsFilesRequest.stop()
		c.vm.LFSFilesLoading = true
	}
	loadLocked(c, &c.lfsStatusRequest, func(ctx context.Context) (model.LFSStatus, error) {
		return services.lfs.Status(gitexec.WithBackground(ctx), target)
	}, func(status model.LFSStatus, err error) {
		c.vm.LFSStatusLoading = false
		c.vm.LFSStatus = status
		if err == nil {
			c.cacheTargetLocked().lfs = status
		}
		if c.vm.LFSModalOpen {
			c.loadLFSFilesLocked()
			if err != nil && !status.Enabled {
				c.vm.LFSFilesError = err.Error()
			}
		}
	})
}

func (c *Controller) openLFSModal() {
	c.update(func() bool {
		if c.vm.SelectedWorktreePath == "" || c.vm.LFSModalOpen {
			return false
		}
		c.vm.LFSModalOpen = true
		c.loadLFSFilesLocked()
		return true
	})
}

func (c *Controller) closeLFSModalLocked() {
	c.lfsFilesRequest.stop()
	c.lfsLocksRequest.stop()
	c.vm.LFSModalOpen, c.vm.LFSFilesLoading, c.vm.LFSLocksLoading = false, false, false
	c.vm.LFSFiles, c.vm.LFSFilesError = nil, ""
}

func (c *Controller) loadLFSFilesLocked() {
	c.lfsFilesRequest.stop()
	c.vm.LFSFilesError = ""
	c.vm.LFSFilesLoading = c.vm.LFSStatusLoading || c.vm.LFSStatus.Enabled
	if c.vm.LFSStatusLoading {
		return
	}
	if !c.vm.LFSStatus.Enabled {
		c.vm.LFSFiles = nil
		return
	}
	target := c.vm.SelectedWorktreePath
	type trackedFiles struct {
		files    []model.LFSFile
		pointers int
	}
	lfsSvc := c.lfsService()
	loadLocked(c, &c.lfsFilesRequest, func(ctx context.Context) (trackedFiles, error) {
		files, err := lfsSvc.ListTrackedFiles(ctx, target)
		result := trackedFiles{files: files}
		for _, file := range files {
			if !file.Downloaded {
				result.pointers++
			}
		}
		return result, err
	}, func(result trackedFiles, err error) {
		c.vm.LFSFilesLoading = false
		if err != nil {
			c.vm.LFSFilesError = err.Error()
			return
		}
		c.vm.LFSFiles = result.files
		c.vm.LFSStatus.TotalFiles = len(result.files)
		c.vm.LFSStatus.PointerCount = result.pointers
	})
}

func (c *Controller) refreshLFSLocks(force bool) {
	c.update(func() bool {
		vm := &c.vm
		if !vm.LFSModalOpen || !vm.LFSStatus.Enabled || vm.LFSLocksLoading || vm.LFSBusy || (!force && vm.LFSLocksLoaded) {
			return false
		}
		target := vm.SelectedWorktreePath
		vm.LFSLocksLoading, vm.LFSLocksError = true, ""
		lfsSvc := c.lfsService()
		loadLocked(c, &c.lfsLocksRequest, func(ctx context.Context) ([]model.LFSLock, error) {
			return lfsSvc.ListLocks(ctx, target)
		}, func(locks []model.LFSLock, err error) {
			vm.LFSLocksLoading = false
			if err != nil {
				vm.LFSLocksError = err.Error()
				return
			}
			vm.LFSLocks, vm.LFSLocksLoaded = locks, true
		})
		return true
	})
}

func (c *Controller) runLFS(message, success string, enabled bool, work func(context.Context, string) (string, error), complete func()) {
	c.update(func() bool {
		vm := &c.vm
		if !c.canWriteLocked() || vm.OperationState.InProgress || !vm.LFSStatus.Installed ||
			(enabled && !vm.LFSStatus.Enabled) {
			return false
		}
		target, generation := vm.SelectedWorktreePath, c.lfsTargetGeneration
		vm.LFSBusy, vm.LFSBusyMessage, vm.LFSOutput = true, message, ""
		var output string
		c.writeLocked(target, message, func(ctx context.Context) error {
			var err error
			output, err = work(ctx, target)
			return err
		}, func(err error) {
			if generation != c.lfsTargetGeneration {
				return
			}
			vm.LFSBusy, vm.LFSBusyMessage, vm.LFSOutput = false, "", strings.TrimSpace(output)
			if err == nil {
				if complete != nil {
					complete()
				}
				c.toastLocked(views.ToastSuccess, success)
			}
		})
		return true
	})
}

func (c *Controller) pullLFS(path string) {
	c.runLFS("Pulling LFS files…", "LFS pull complete.", true, func(ctx context.Context, target string) (string, error) {
		return c.lfsService().Pull(ctx, target, path)
	}, nil)
}

func (c *Controller) pruneLFS() {
	c.runLFS("Pruning LFS objects…", "LFS prune complete.", true, func(ctx context.Context, target string) (string, error) {
		return c.lfsService().Prune(ctx, target, false)
	}, nil)
}

func (c *Controller) installLFS() {
	c.runLFS("Installing Git LFS…", "Installed Git LFS for this repository.", false, func(ctx context.Context, target string) (string, error) {
		return "", c.lfsService().Install(ctx, target)
	}, nil)
}

func (c *Controller) trackLFS(pattern string, track bool) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return
	}
	message, success := "Tracking LFS pattern…", "Tracking "+pattern+"."
	if !track {
		message, success = "Removing LFS pattern…", "Untracked "+pattern+"."
	}
	c.runLFS(message, success, !track, func(ctx context.Context, target string) (string, error) {
		if !track {
			return "", c.lfsService().Untrack(ctx, target, pattern)
		}
		return "", c.lfsService().Track(ctx, target, pattern)
	}, nil)
}

func (c *Controller) lockLFS(path string, lock, force bool) {
	message, success := "Unlocking LFS file…", "Unlocked "+path+"."
	if lock {
		message, success = "Locking LFS file…", "Locked "+path+"."
	}
	c.runLFS(message, success, true, func(ctx context.Context, target string) (string, error) {
		if lock {
			return "", c.lfsService().Lock(ctx, target, path)
		}
		return "", c.lfsService().Unlock(ctx, target, path, force)
	}, func() {
		c.lfsLocksRequest.stop()
		c.vm.LFSLocksLoading, c.vm.LFSLocksError = false, ""
		if lock {
			// The lock endpoint does not return an owner or ID through the service.
			c.vm.LFSLocksLoaded = false
		} else {
			c.vm.LFSLocks = slices.DeleteFunc(slices.Clone(c.vm.LFSLocks), func(item model.LFSLock) bool { return item.Path == path })
		}
	})
}

func lfsDiffLocalPresence(target string, diff model.FileDiff) views.LFSPresence {
	if _, _, ok := lfs.ParseDiffPointers(diff); !ok || !filepath.IsLocal(diff.Path) {
		return views.LFSLocalUnknown
	}
	path := filepath.Join(target, diff.Path)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return views.LFSLocalUnknown
	}
	// Canonical pointers are small. Keep reads bounded even for multi-GB assets.
	const limit = 1024
	if info.Size() > limit {
		return views.LFSLocalDownloaded
	}
	file, err := os.Open(path)
	if err != nil {
		return views.LFSLocalUnknown
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return views.LFSLocalUnknown
	}
	if _, ok := lfs.ParsePointer(string(data)); ok {
		return views.LFSLocalPointer
	}
	return views.LFSLocalDownloaded
}
