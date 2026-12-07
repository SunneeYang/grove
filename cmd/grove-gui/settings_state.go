package main

import (
	"errors"
	"slices"

	"grove/cmd/grove-gui/views"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/health"
	"grove/internal/core/highlight"
	"grove/internal/core/history"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
)

// The core services retain their config or copy its limits at construction.
// Publish new instances so in-flight operations can finish on immutable config.
type settingsServices struct {
	workspace, external *workspace.Service
	worktree            *worktree.Service
	diff                *diff.Service
	history             *history.Service
	health              *health.Service
	stash               *stash.Service
	scanConcurrency     int
}

type settingsSave struct {
	config   config.Config
	revision uint64
	rescan   bool
}

func (c *Controller) OpenSettings(tab views.SettingsTab) {
	c.update(func() bool {
		if tab > views.SettingsShortcuts || c.vm.SettingsOpen && c.vm.SettingsTab == tab {
			return false
		}
		c.vm.SettingsOpen, c.vm.SettingsTab = true, tab
		return true
	})
}

func (c *Controller) CloseSettings() {
	c.update(func() bool {
		if !c.vm.SettingsOpen {
			return false
		}
		c.vm.SettingsOpen = false
		return true
	})
}

func (c *Controller) SetSettingsTab(tab views.SettingsTab) {
	c.update(func() bool {
		if tab > views.SettingsShortcuts || c.vm.SettingsTab == tab {
			return false
		}
		c.vm.SettingsTab = tab
		return true
	})
}

func (c *Controller) SetAppearance(mode string) {
	if mode == "" {
		mode = "system"
	}
	if mode != "system" && mode != "light" && mode != "dark" {
		return
	}
	c.update(func() bool {
		if c.vm.AppearanceMode == mode {
			return false
		}
		uiConfig := c.vm.Config.UI
		uiConfig.Appearance = mode
		c.changeUILocked(uiConfig)
		return true
	})
}

func (c *Controller) changeUILocked(uiConfig config.UIConfig) {
	next := *c.vm.Config
	next.UI = uiConfig
	c.publishConfigLocked(&next)
	c.uiRevision++
	if c.cfgPath != "" {
		c.startSettingsSaveLocked()
	}
}

func (c *Controller) publishConfigLocked(cfg *config.Config) {
	uiConfig := cfg.UI
	c.vm.Config = cfg
	c.vm.AppearanceMode = uiConfig.Appearance
	c.vm.DarkMode = uiConfig.Appearance == "dark" || uiConfig.Appearance == "system" && c.systemDark
	c.vm.UIFontSize, c.vm.MonoFontSize = uiConfig.FontSize, uiConfig.MonoFontSize
}

// SaveConfig validates a draft synchronously and schedules its disk write.
// The result of the write is published through SettingsSaved or SettingsError.
func (c *Controller) SaveConfig(next config.Config, rescan bool) error {
	if err := next.Validate(); err != nil {
		return err
	}
	next = next.Clone()
	if !c.update(func() bool {
		if c.vm.SettingsSaving {
			return false
		}
		c.pendingConfig = &settingsSave{next, c.uiRevision, rescan}
		c.vm.SettingsSaving, c.vm.SettingsError = true, ""
		c.startSettingsSaveLocked()
		return true
	}) {
		return errors.New("settings cannot be saved while another save is in progress or Grove is closing")
	}
	return nil
}

func (c *Controller) startSettingsSaveLocked() {
	if !c.savingConfig {
		c.savingConfig = true
		c.startLocked(c.saveSettings)
	}
}

func (c *Controller) saveSettings() {
	for {
		c.mu.Lock()
		current, revision := c.vm.Config, c.uiRevision
		draft := c.pendingConfig
		c.pendingConfig = nil
		saved := *current
		if draft != nil {
			saved = draft.config
			if draft.revision != revision {
				saved.UI = current.UI
			}
		}
		c.mu.Unlock()

		live := saved.Clone()
		err := live.Normalize()
		if err == nil && c.cfgPath != "" {
			err = config.Save(c.cfgPath, &saved)
		}
		var services *settingsServices
		if draft != nil && err == nil {
			services = c.rebuildSettingsServices(current, &live)
		}

		c.mu.Lock()
		more := c.pendingConfig != nil || c.uiRevision != revision
		c.savingConfig = more
		active, changed := c.ctx.Err() == nil, draft != nil
		if draft != nil {
			c.vm.SettingsSaving = false
			if err != nil {
				c.vm.SettingsError = err.Error()
			} else {
				if c.uiRevision != revision {
					live.UI = c.vm.Config.UI
				}
				if active {
					c.applySettingsLocked(&live, services, draft.rescan)
				} else {
					c.publishConfigLocked(&live)
				}
			}
		} else if err != nil && !more {
			c.vm.SettingsError = err.Error()
			c.showErrorLocked(err)
			changed = true
		}
		c.mu.Unlock()
		if active && changed && c.onChange != nil {
			c.onChange()
		}
		if !more {
			return
		}
	}
}

func (c *Controller) rebuildSettingsServices(before, next *config.Config) *settingsServices {
	old := c.services.Load()
	runner := gitexec.NewRunner(max(next.ScanConcurrency, next.FetchConcurrency))
	hl := highlight.NewDefault()
	wt := worktree.NewService(runner, next)
	ws := old.workspace
	if before.MaxScanDepth != next.MaxScanDepth || before.ScanConcurrency != next.ScanConcurrency ||
		before.FetchConcurrency != next.FetchConcurrency || !slices.Equal(before.Roots, next.Roots) ||
		!slices.Equal(before.SkipDirs, next.SkipDirs) || !slices.Equal(before.Groups.Order, next.Groups.Order) ||
		!slices.Equal(before.Groups.HiddenRepos, next.Groups.HiddenRepos) {
		ws = workspace.NewService(runner, next, c.bus, wt)
	}
	return &settingsServices{
		workspace: ws, external: workspace.NewService(runner, next, c.bus, wt), worktree: wt,
		diff: diff.NewService(runner, next, hl), history: history.NewService(runner, next, hl),
		health: health.NewService(runner, next, c.bus), stash: stash.NewService(runner, next, hl),
		scanConcurrency: next.ScanConcurrency,
	}
}

func (c *Controller) applySettingsLocked(cfg *config.Config, services *settingsServices, rescan bool) {
	if c.services.Swap(services).workspace != services.workspace {
		c.keepRepoCache = true
	}
	c.publishConfigLocked(cfg)
	c.vm.SettingsSaved++
	c.vm.SettingsError = ""
	clear(c.healthStatus)
	c.syncReposLocked()
	if rescan {
		c.pendingRescan = !c.refreshLocked(true)
		c.toastLocked(views.ToastSuccess, "Settings saved — rescanning workspace")
	} else {
		if c.vm.SelectedFilePath != "" {
			c.loadDiffLocked()
		}
		if c.vm.HealthModalOpen {
			c.loadHealthLocked()
		}
		c.toastLocked(views.ToastSuccess, "Settings saved")
	}
}
