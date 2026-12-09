package main

import (
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/views"
	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/health"
	"grove/internal/core/highlight"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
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
	branch              *branch.Service
	gitFlow             *gitflow.Service
	lfs                 *lfs.Service
	highlighter         *highlight.Highlighter
	scanConcurrency     int
}

type settingsSave struct {
	config           config.Config
	tab              views.SettingsTab
	rescan           bool
	onboarding       bool
	groupOrderBefore []string
}

const layoutSaveDelay = 250 * time.Millisecond

func (c *Controller) discoverInstalledAppsLocked() {
	if c.discoveringApps {
		return
	}
	c.discoveringApps = true
	c.startLocked(func() {
		apps := workspace.DiscoverInstalledApps()
		c.update(func() bool {
			c.discoveringApps = false
			if slices.Equal(c.vm.InstalledApps.Editors, apps.Editors) &&
				slices.Equal(c.vm.InstalledApps.GitGUIs, apps.GitGUIs) &&
				slices.Equal(c.vm.InstalledApps.Terminals, apps.Terminals) {
				return false
			}
			c.vm.InstalledApps = apps
			return true
		})
	})
}

func (c *Controller) OpenSettings(tab views.SettingsTab) {
	c.update(func() bool {
		if c.vm.OnboardingOpen || tab > views.SettingsShortcuts || c.vm.SettingsOpen && c.vm.SettingsTab == tab {
			return false
		}
		if !c.vm.SettingsOpen {
			c.discoverInstalledAppsLocked()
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

func (c *Controller) SetDiffMode(sideBySide bool) {
	c.update(func() bool { return c.setDiffModeLocked(sideBySide) })
}

func (c *Controller) SetPullStrategy(strategy model.PullStrategy) {
	mode := string(strategy)
	switch strategy {
	case model.PullFFOnly:
		mode = "ff_only"
	case model.PullRebase, model.PullMerge:
	default:
		return
	}
	c.update(func() bool {
		if c.vm.PullStrategy == strategy {
			return false
		}
		uiConfig := c.vm.Config.UI
		uiConfig.PullStrategy = mode
		c.changeUILocked(uiConfig)
		return true
	})
}

func (c *Controller) toggleIgnoreWhitespace() {
	c.update(func() bool {
		uiConfig := c.vm.Config.UI
		uiConfig.IgnoreWhitespace = !uiConfig.IgnoreWhitespace
		c.changeUILocked(uiConfig)
		return true
	})
}

func (c *Controller) toggleIgnoreComments() {
	c.update(func() bool {
		uiConfig := c.vm.Config.UI
		uiConfig.IgnoreComments = !uiConfig.IgnoreComments
		c.changeUIDebouncedLocked(uiConfig)
		return true
	})
}

func (c *Controller) toggleHideFormatting() {
	c.update(func() bool {
		uiConfig := c.vm.Config.UI
		uiConfig.HideFormatting = !uiConfig.HideFormatting
		c.changeUIDebouncedLocked(uiConfig)
		return true
	})
}

func (c *Controller) toggleShowInvisibles() {
	c.update(func() bool {
		uiConfig := c.vm.Config.UI
		uiConfig.ShowInvisibles = !uiConfig.ShowInvisibles
		c.changeUIDebouncedLocked(uiConfig)
		return true
	})
}

func (c *Controller) toggleWordWrap() {
	c.update(func() bool {
		uiConfig := c.vm.Config.UI
		uiConfig.WordWrap = !uiConfig.WordWrap
		c.changeUIDebouncedLocked(uiConfig)
		return true
	})
}

func (c *Controller) toggleSideBySide() {
	c.update(func() bool { return c.setDiffModeLocked(!c.vm.SideBySide) })
}

func (c *Controller) setDiffModeLocked(sideBySide bool) bool {
	if sideBySide == c.vm.SideBySide {
		return false
	}
	uiConfig := c.vm.Config.UI
	uiConfig.DiffMode = config.DiffUnified
	if sideBySide {
		uiConfig.DiffMode = config.DiffSideBySide
	}
	c.changeUIDebouncedLocked(uiConfig)
	return true
}

func (c *Controller) toggleFileTreeMode() {
	c.change(func() {
		uiConfig := c.vm.Config.UI
		uiConfig.FileTreeMode = !uiConfig.FileTreeMode
		if !uiConfig.FileTreeMode {
			c.vm.SelectedFolderPath, c.vm.SelectedFolderStaged = "", false
			c.vm.SelectedChangeFolders = nil
		}
		c.changeUIDebouncedLocked(uiConfig)
	})
}

func (c *Controller) updateLayout(layout views.SplitLayout) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	current := c.vm.Config.UI
	next := current
	next.WorkspaceWidth, next.RepoNavWidth = layout.WorkspaceWidth, layout.RepoNavWidth
	next.ChangesWidth, next.CommitFilesWidth, next.HistoryTopPct = layout.ChangesWidth, layout.CommitFilesWidth, layout.HistoryTopPct
	next.ChangesUnstagedPct = layout.ChangesUnstagedPct
	next.ShowWorkspaceTree, next.ShowRepoNav = layout.ShowWorkspaceTree, layout.ShowRepoNav
	if next == current {
		return
	}
	if next.ShowWorkspaceTree != current.ShowWorkspaceTree || next.ShowRepoNav != current.ShowRepoNav {
		c.changeUILocked(next)
		return
	}

	cfg := *c.vm.Config
	cfg.UI = next
	c.vm.Config = &cfg
	c.scheduleLayoutSaveLocked()
}

func (c *Controller) scheduleLayoutSaveLocked() {
	if c.cfgPath == "" || c.vm.OnboardingOpen {
		return
	}
	c.stopLayoutSaveLocked()
	var timer *time.Timer
	timer = time.AfterFunc(layoutSaveDelay, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		// A canceled timer may already be waiting for this lock.
		if c.layoutSave == timer {
			c.saveUILocked()
		}
	})
	c.layoutSave = timer
}

func (c *Controller) stopLayoutSaveLocked() {
	if c.layoutSave != nil {
		c.layoutSave.Stop()
		c.layoutSave = nil
	}
}

func (c *Controller) flushSettingsLocked() {
	for {
		if c.layoutSave != nil {
			c.saveUILocked()
		}
		done := c.savingConfig
		if done == nil {
			return
		}
		c.mu.Unlock()
		<-done
		c.mu.Lock()
	}
}

func (c *Controller) setShortcut(id, portableAccel string) {
	def, ok := views.ShortcutDef(id)
	if !ok {
		return
	}
	canonical, valid := views.CanonicalShortcut(portableAccel)
	if !valid {
		return
	}
	var key ui.KeyShortcut
	if canonical != "" {
		var err error
		if key, err = ui.ParseKeyShortcut(canonical); err != nil {
			return
		}
		if _, reserved := views.IsReservedShortcut(key); reserved {
			return
		}
	}
	c.update(func() bool {
		if !key.IsZero() {
			if _, taken := views.ResolveShortcuts(c.vm.Config.Shortcuts).OwnerOf(key, id); taken {
				return false
			}
		}
		next := c.vm.Config.Clone()
		if canonical == def.Default {
			if _, exists := next.Shortcuts[id]; !exists {
				return false
			}
			delete(next.Shortcuts, id)
		} else {
			if cur, exists := next.Shortcuts[id]; exists && cur == canonical {
				return false
			}
			if next.Shortcuts == nil {
				next.Shortcuts = make(map[string]string)
			}
			next.Shortcuts[id] = canonical
		}
		if len(next.Shortcuts) == 0 {
			next.Shortcuts = nil
		}
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		return true
	})
}

func (c *Controller) resetShortcut(id string) {
	if _, ok := views.ShortcutDef(id); !ok {
		return
	}
	c.update(func() bool {
		if _, exists := c.vm.Config.Shortcuts[id]; !exists {
			return false
		}
		next := c.vm.Config.Clone()
		delete(next.Shortcuts, id)
		if len(next.Shortcuts) == 0 {
			next.Shortcuts = nil
		}
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		return true
	})
}

func (c *Controller) resetAllShortcuts() {
	c.update(func() bool {
		if len(c.vm.Config.Shortcuts) == 0 {
			return false
		}
		next := c.vm.Config.Clone()
		next.Shortcuts = nil
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		return true
	})
}

func (c *Controller) changeUILocked(uiConfig config.UIConfig) {
	next := *c.vm.Config
	next.UI = uiConfig
	c.publishConfigLocked(&next)
	c.saveUILocked()
}

func (c *Controller) changeUIDebouncedLocked(uiConfig config.UIConfig) {
	next := *c.vm.Config
	next.UI = uiConfig
	c.publishConfigLocked(&next)
	c.scheduleLayoutSaveLocked()
}

func (c *Controller) reorderGroup(source, target string) {
	if source == "" || target == "" || source == target {
		return
	}
	var (
		ws       *workspace.Service
		newOrder []string
		changed  bool
	)
	c.mu.Lock()
	if c.ctx.Err() == nil {
		var order []string
		for _, repo := range c.repos {
			if !slices.Contains(order, repo.Group) {
				order = append(order, repo.Group)
			}
		}
		from, to := slices.Index(order, source), slices.Index(order, target)
		if from >= 0 && to >= 0 {
			order = slices.Insert(slices.Delete(order, from, from+1), to, source)
			for _, group := range c.vm.Config.Groups.Order {
				if !slices.Contains(order, group) {
					order = append(order, group)
				}
			}

			next := *c.vm.Config
			next.Groups.Order = order
			c.vm.Config = &next
			sorted := slices.Clone(c.repos)
			workspace.SortRepos(sorted, order)
			c.syncReposLocked(sorted)
			c.queueConfigSaveLocked()
			ws, newOrder, changed = c.services.Load().workspace, order, true
		}
	}
	c.mu.Unlock()
	if changed {
		ws.SetGroupOrder(newOrder)
		if c.onChange != nil {
			c.onChange()
		}
	}
}

func (c *Controller) saveUILocked() {
	c.stopLayoutSaveLocked()
	c.queueConfigSaveLocked()
}

func (c *Controller) queueConfigSaveLocked() {
	c.configRevision++
	if c.cfgPath != "" && !c.vm.OnboardingOpen {
		c.startSettingsSaveLocked()
	}
}

func (c *Controller) publishConfigLocked(cfg *config.Config) {
	prevCfg := c.vm.Config
	uiConfig := cfg.UI
	c.vm.Config = cfg
	if prevCfg != nil && !maps.Equal(prevCfg.Shortcuts, cfg.Shortcuts) {
		c.vm.ShortcutsRevision++
	}
	c.vm.IgnoreComments, c.vm.HideFormatting = uiConfig.IgnoreComments, uiConfig.HideFormatting
	c.vm.ShowInvisibles, c.vm.WordWrap = uiConfig.ShowInvisibles, uiConfig.WordWrap
	if c.vm.IgnoreWhitespace != uiConfig.IgnoreWhitespace {
		c.vm.IgnoreWhitespace = uiConfig.IgnoreWhitespace
		if c.vm.SelectedWorktreePath != "" && c.vm.SelectedFilePath != "" && c.ctx.Err() == nil {
			c.loadDiffLocked()
		}
	}
	c.vm.AppearanceMode = uiConfig.Appearance
	c.vm.DarkMode = uiConfig.Appearance == "dark" || uiConfig.Appearance == "system" && c.systemDark
	c.vm.UIFontSize, c.vm.MonoFontSize = uiConfig.FontSize, uiConfig.MonoFontSize
	if c.vm.FileTreeMode != uiConfig.FileTreeMode {
		c.vm.ChangesRevision++
	}
	c.vm.SideBySide, c.vm.FileTreeMode = uiConfig.DiffMode != config.DiffUnified, uiConfig.FileTreeMode
	switch uiConfig.PullStrategy {
	case "ff_only":
		c.vm.PullStrategy = model.PullFFOnly
	case "merge":
		c.vm.PullStrategy = model.PullMerge
	default:
		c.vm.PullStrategy = model.PullRebase
	}
	order := model.SortByDate
	if uiConfig.HistorySort == "topo" {
		order = model.SortByTopo
	}
	if order != c.vm.HistorySortOrder {
		c.vm.HistorySortOrder = order
		if c.ctx.Err() == nil && c.vm.MiddleTab == views.TabHistory && c.vm.SelectedWorktreePath != "" {
			tip := c.vm.SelectedCommitHash
			if c.vm.CompareCommitHash != "" {
				tip = c.vm.CompareCommitHash
			}
			if !c.applyCachedHistoryLocked(tip) {
				c.loadHistoryLocked(true, tip)
			}
		}
	}
}

func (c *Controller) completeOnboarding(roots []string) error {
	if len(roots) == 0 {
		return errors.New("Choose at least one workspace folder")
	}
	var err error
	if !c.update(func() bool {
		if !c.vm.OnboardingOpen || c.vm.SettingsSaving {
			return false
		}
		next := c.vm.Config.Clone()
		next.Roots = slices.Clone(roots)
		if err = next.Validate(); err != nil {
			return false
		}
		c.scheduleSettingsSaveLocked(next, views.SettingsWorkspace, true, true)
		return true
	}) && err == nil {
		err = errors.New("Workspace setup is already saving or has closed")
	}
	return err
}

// SaveConfig validates a draft synchronously and schedules its disk write.
// The result of the write is published through SettingsSaved or SettingsError.
func (c *Controller) SaveConfig(next config.Config, tab views.SettingsTab, rescan bool) error {
	var validationErr error
	if !c.update(func() bool {
		if c.vm.SettingsSaving || c.vm.OnboardingOpen {
			return false
		}
		// Appearance and Keyboard Shortcuts actions own UI and shortcut preferences.
		// The other tabs can carry stale snapshots.
		next.UI = c.vm.Config.UI
		next.Shortcuts = maps.Clone(c.vm.Config.Shortcuts)
		if tab != views.SettingsWorkspace {
			next.Groups.Order = c.vm.Config.Groups.Order
		}
		if validationErr = next.Validate(); validationErr != nil {
			return false
		}
		c.scheduleSettingsSaveLocked(next, tab, rescan, false)
		return true
	}) {
		if validationErr != nil {
			return validationErr
		}
		return errors.New("settings cannot be saved while another save is in progress or Grove is closing")
	}
	return nil
}

func (c *Controller) scheduleSettingsSaveLocked(next config.Config, tab views.SettingsTab, rescan, onboarding bool) {
	c.stopLayoutSaveLocked()
	c.pendingConfig = &settingsSave{
		config: next.Clone(), tab: tab, rescan: rescan, onboarding: onboarding, groupOrderBefore: c.vm.Config.Groups.Order,
	}
	c.vm.SettingsSaving, c.vm.SettingsError = true, ""
	c.startSettingsSaveLocked()
}

func (c *Controller) startSettingsSaveLocked() {
	if c.savingConfig == nil {
		c.savingConfig = make(chan struct{})
		c.startLocked(c.saveSettings)
	}
}

func (c *Controller) saveSettings() {
	for {
		c.mu.Lock()
		current, revision := c.vm.Config, c.configRevision
		draft := c.pendingConfig
		c.pendingConfig = nil
		saved := *current
		if draft != nil {
			saved = draft.config
			saved.UI = current.UI
			saved.Shortcuts = maps.Clone(current.Shortcuts)
			if draft.tab != views.SettingsWorkspace || !slices.Equal(draft.groupOrderBefore, current.Groups.Order) {
				saved.Groups.Order = current.Groups.Order
			}
		}
		c.mu.Unlock()

		live := saved.Clone()
		err := live.Normalize()
		if err == nil && c.cfgPath != "" {
			err = config.Save(c.cfgPath, &saved)
		}
		var (
			services *settingsServices
			repos    []model.RepoSummary
		)
		if draft != nil && err == nil {
			services = c.rebuildSettingsServices(current, &live)
			services.workspace.SetGroupOrder(live.Groups.Order)
			repos = services.workspace.GetCached()
		}

		var (
			syncWS         *workspace.Service
			syncGroupOrder []string
		)
		c.mu.Lock()
		more := c.pendingConfig != nil || c.configRevision != revision
		if !more {
			close(c.savingConfig)
			c.savingConfig = nil
		}
		active, changed := c.ctx.Err() == nil, draft != nil
		if draft != nil {
			c.vm.SettingsSaving = false
			if err != nil {
				c.vm.SettingsError = err.Error()
			} else {
				live.UI = c.vm.Config.UI
				live.Shortcuts = maps.Clone(c.vm.Config.Shortcuts)
				if !slices.Equal(current.Groups.Order, c.vm.Config.Groups.Order) {
					live.Groups.Order = c.vm.Config.Groups.Order
					workspace.SortRepos(repos, live.Groups.Order)
					syncWS, syncGroupOrder = services.workspace, slices.Clone(live.Groups.Order)
				}
				if active {
					if draft.onboarding {
						c.vm.OnboardingOpen = false
					}
					c.applySettingsLocked(current, &live, services, repos, draft.rescan)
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
		if syncWS != nil {
			syncWS.SetGroupOrder(syncGroupOrder)
		}
		if active && changed && c.onChange != nil {
			c.onChange()
		}
		if !more {
			return
		}
	}
}

func workspaceConfigChanged(before, next *config.Config) bool {
	return before.MaxScanDepth != next.MaxScanDepth || before.ScanConcurrency != next.ScanConcurrency ||
		before.FetchConcurrency != next.FetchConcurrency || !slices.Equal(before.Roots, next.Roots) ||
		!slices.Equal(before.SkipDirs, next.SkipDirs) ||
		!slices.Equal(before.Groups.HiddenRepos, next.Groups.HiddenRepos)
}

func healthConfigChanged(before, next *config.Config) bool {
	return before.Health.WarnGitMB != next.Health.WarnGitMB ||
		before.Health.WarnLFSmb != next.Health.WarnLFSmb ||
		before.Health.FSMonitorMinFiles != next.Health.FSMonitorMinFiles ||
		!slices.Equal(before.Health.CleanableRefPrefixes, next.Health.CleanableRefPrefixes) ||
		!slices.Equal(before.Health.ProtectedRefPrefixes, next.Health.ProtectedRefPrefixes)
}

func externalConfigChanged(before, next *config.Config) bool {
	return before.External.Editor != next.External.Editor ||
		before.External.GitGUI != next.External.GitGUI ||
		before.External.Terminal != next.External.Terminal ||
		!slices.Equal(before.External.ExtraEditors, next.External.ExtraEditors)
}

func (c *Controller) rebuildSettingsServices(before, next *config.Config) *settingsServices {
	old := c.services.Load()
	concurrencyChanged := before.ScanConcurrency != next.ScanConcurrency || before.FetchConcurrency != next.FetchConcurrency
	wsChanged := workspaceConfigChanged(before, next)
	diffChanged := before.Diff != next.Diff
	healthChanged := healthConfigChanged(before, next)
	extChanged := externalConfigChanged(before, next)
	wtChanged := before.WorktreeTemplate != next.WorktreeTemplate || concurrencyChanged

	var runner *gitexec.Runner
	getRunner := func() *gitexec.Runner {
		if runner == nil {
			runner = gitexec.NewRunner(max(next.ScanConcurrency, next.FetchConcurrency))
		}
		return runner
	}

	hl := old.highlighter
	wt := old.worktree
	if wtChanged {
		wt = worktree.NewService(getRunner(), next)
	}
	ws := old.workspace
	if wsChanged {
		ws = workspace.NewService(getRunner(), next, c.bus, wt)
	}
	ext := old.external
	if extChanged || wsChanged || wtChanged {
		ext = workspace.NewService(getRunner(), next, c.bus, wt)
	}
	diffs, hist, stashes := old.diff, old.history, old.stash
	if diffChanged || concurrencyChanged {
		if hl == nil {
			hl = highlight.NewDefault()
		}
		r := getRunner()
		diffs = diff.NewService(r, next, hl)
		hist = history.NewService(r, next, hl)
		stashes = stash.NewService(r, next, hl)
	}
	healthSvc := old.health
	if healthChanged || concurrencyChanged {
		healthSvc = health.NewService(getRunner(), next, c.bus)
	}
	branchSvc, flowSvc, lfsSvc := old.branch, old.gitFlow, old.lfs
	if concurrencyChanged {
		r := getRunner()
		branchSvc = branch.NewService(r, c.bus)
		flowSvc = gitflow.NewService(r, c.bus)
		lfsSvc = lfs.NewService(r, c.bus)
	}
	return &settingsServices{
		workspace: ws, external: ext, worktree: wt,
		diff: diffs, history: hist,
		health: healthSvc, stash: stashes,
		branch: branchSvc, gitFlow: flowSvc, lfs: lfsSvc,
		highlighter:     hl,
		scanConcurrency: next.ScanConcurrency,
	}
}

func (c *Controller) applySettingsLocked(before, cfg *config.Config, services *settingsServices, repos []model.RepoSummary, rescan bool) {
	wsChanged := c.services.Swap(services).workspace != services.workspace
	if wsChanged {
		c.keepRepoCache = true
	}
	diffChanged := before == nil || before.Diff != cfg.Diff
	healthChanged := before == nil || healthConfigChanged(before, cfg)
	if rescan || wsChanged {
		c.invalidateWorktreeCacheLocked("")
	}
	if diffChanged {
		c.clearDiffCacheLocked()
	}
	c.publishConfigLocked(cfg)
	c.vm.SettingsSaved++
	c.vm.SettingsError = ""
	if rescan || wsChanged || healthChanged {
		clear(c.healthStatus)
	}
	c.syncReposLocked(repos)
	if rescan {
		c.pendingRescan = !c.refreshLocked(true)
		c.toastLocked(views.ToastSuccess, "Settings saved — rescanning workspace")
	} else {
		if diffChanged && c.vm.SelectedFilePath != "" {
			c.loadDiffLocked()
		}
		if healthChanged && c.vm.HealthModalOpen {
			c.loadHealthLocked()
		}
		c.toastLocked(views.ToastSuccess, "Settings saved")
	}
}
