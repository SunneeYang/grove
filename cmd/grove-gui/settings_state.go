package main

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
)

type settingsSave struct {
	config           config.Config
	tab              views.SettingsTab
	rescan           bool
	onboarding       bool
	groupOrderBefore []string
	hostsBefore      []config.HostConfig
}

func cloneHostConfigs(hosts []config.HostConfig) []config.HostConfig {
	if hosts == nil {
		return nil
	}
	tmp := config.Config{Hosts: hosts}
	return tmp.Clone().Hosts
}

// mergeSettingsHosts preserves all authoritative host additions, removals, enables/disables,
// and edits from live immediate actions while allowing SettingsHosts drafts to update AllowAutoStart.
func mergeSettingsHosts(before, draft, current []config.HostConfig) []config.HostConfig {
	out := cloneHostConfigs(current)
	beforeByID := make(map[string]config.HostConfig, len(before))
	for _, h := range before {
		beforeByID[h.ID] = h
	}
	draftByID := make(map[string]config.HostConfig, len(draft))
	for _, h := range draft {
		draftByID[h.ID] = h
	}
	for i := range out {
		id := out[i].ID
		b, hadBefore := beforeByID[id]
		d, hasDraft := draftByID[id]
		if hadBefore && hasDraft && d.AllowAutoStart != b.AllowAutoStart && out[i].AllowAutoStart == b.AllowAutoStart {
			out[i].AllowAutoStart = d.AllowAutoStart
		}
	}
	return out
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
		if c.vm.OnboardingOpen || tab >= views.SettingsTabCount || c.vm.SettingsOpen && c.vm.SettingsTab == tab {
			return false
		}
		if !c.vm.SettingsOpen {
			c.discoverInstalledAppsLocked()
			c.loadAuthSettingsLocked()
			if tab == views.SettingsHosts {
				c.refreshRemoteSettingsLocked()
			}
		} else if tab == views.SettingsGitAuth {
			c.loadAuthSettingsLocked()
		} else if tab == views.SettingsHosts {
			c.refreshRemoteSettingsLocked()
		}
		if tab != views.SettingsHosts {
			c.vm.AddComputer = nil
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
		c.vm.AddComputer = nil
		return true
	})
}

func (c *Controller) SetSettingsTab(tab views.SettingsTab) {
	c.update(func() bool {
		if tab >= views.SettingsTabCount || c.vm.SettingsTab == tab {
			return false
		}
		c.vm.SettingsTab = tab
		if tab != views.SettingsHosts {
			c.vm.AddComputer = nil
		}
		if tab == views.SettingsGitAuth {
			c.loadAuthSettingsLocked()
		} else if tab == views.SettingsHosts {
			c.refreshRemoteSettingsLocked()
		}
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

func mergeStrategyConfigValue(strategy model.MergeStrategy) (string, bool) {
	switch strategy {
	case model.MergeDefault:
		return "default", true
	case model.MergeNoFF:
		return "no_ff", true
	case model.MergeFFOnly:
		return "ff_only", true
	default:
		return "", false
	}
}

func (c *Controller) SetMergeStrategy(strategy model.MergeStrategy) {
	c.update(func() bool { return c.setMergeStrategyLocked(strategy) })
}

func (c *Controller) setMergeStrategyLocked(strategy model.MergeStrategy) bool {
	mode, ok := mergeStrategyConfigValue(strategy)
	if !ok || c.vm.MergeStrategy == strategy && c.vm.Config.UI.MergeStrategy == mode {
		return false
	}
	uiConfig := c.vm.Config.UI
	uiConfig.MergeStrategy = mode
	c.changeUILocked(uiConfig)
	return true
}

func (c *Controller) rememberDialogDefaultsLocked(update func(*config.UIConfig)) {
	uiConfig := c.vm.Config.UI
	next := uiConfig
	update(&next)
	if next != uiConfig {
		c.changeUILocked(next)
	}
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
		ws       app.WorkspaceService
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
			ws, newOrder, changed = c.services.Load().Workspace, order, true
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

func (c *Controller) queueHostConfigSaveLocked() {
	c.configRevision++
	if c.cfgPath != "" {
		c.startSettingsSaveLocked()
	}
}

func (c *Controller) publishConfigLocked(cfg *config.Config) {
	prevCfg := c.vm.Config
	uiConfig := cfg.UI
	c.vm.Config = cfg
	c.vm.Update.Snapshot.Policy = c.effectiveUpdatePolicyLocked()
	c.vm.Update.Snapshot.SkippedVersion = cfg.Update.SkippedVersion
	c.vm.RemoteServer.RelaySSHHosts = cfg.RemoteServer.RelaySSHHosts
	if prevCfg == nil ||
		!slices.Equal(prevCfg.Groups.HiddenRepos, cfg.Groups.HiddenRepos) ||
		!slices.Equal(prevCfg.Groups.HiddenDirs, cfg.Groups.HiddenDirs) {
		c.visibilityVersion++
	}
	if prevCfg != nil && !maps.Equal(prevCfg.Shortcuts, cfg.Shortcuts) {
		c.vm.ShortcutsRevision++
	}
	c.vm.RepoSort = cmp.Or(uiConfig.RepoSort, config.RepoSortGroup)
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
	switch uiConfig.MergeStrategy {
	case "no_ff":
		c.vm.MergeStrategy = model.MergeNoFF
	case "ff_only":
		c.vm.MergeStrategy = model.MergeFFOnly
	default:
		c.vm.MergeStrategy = model.MergeDefault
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
	var err error
	if !c.update(func() bool {
		if !c.vm.OnboardingOpen || c.vm.SettingsSaving {
			return false
		}
		next := c.vm.Config.Clone()
		next.Roots = slices.Clone(roots)
		if next.NeedsOnboarding() {
			err = errors.New("Choose a workspace folder or connect a remote computer")
			return false
		}
		if err = next.Validate(); err != nil {
			return false
		}
		c.scheduleSettingsSaveLocked(next, views.SettingsHosts, len(next.Roots) > 0, true)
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
		next.Update = c.vm.Config.Update
		next.Shortcuts = maps.Clone(c.vm.Config.Shortcuts)
		next.Groups.PinnedRepos = slices.Clone(c.vm.Config.Groups.PinnedRepos)
		next.Groups.CollapsedGroups = slices.Clone(c.vm.Config.Groups.CollapsedGroups)
		next.Groups.CollapsedHosts = slices.Clone(c.vm.Config.Groups.CollapsedHosts)
		next.RemoteServer = c.vm.Config.RemoteServer
		next.RemoteServer.ListenAddrs = slices.Clone(c.vm.Config.RemoteServer.ListenAddrs)
		if tab != views.SettingsHosts {
			next.Groups.Order = slices.Clone(c.vm.Config.Groups.Order)
			next.Groups.HiddenRepos = slices.Clone(c.vm.Config.Groups.HiddenRepos)
			next.Groups.HiddenDirs = slices.Clone(c.vm.Config.Groups.HiddenDirs)
			next.Hosts = c.vm.Config.Clone().Hosts
		} else {
			next.Hosts = mergeSettingsHosts(c.vm.Config.Hosts, next.Hosts, c.vm.Config.Hosts)
		}
		if tab != views.SettingsGitAuth {
			next.Git = c.vm.Config.Git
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
		config:           next.Clone(),
		tab:              tab,
		rescan:           rescan,
		onboarding:       onboarding,
		groupOrderBefore: slices.Clone(c.vm.Config.Groups.Order),
		hostsBefore:      cloneHostConfigs(c.vm.Config.Hosts),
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
		saved := current.Clone()
		if draft != nil {
			saved = draft.config.Clone()
			saved.UI = current.UI
			saved.Update = current.Update
			saved.Shortcuts = maps.Clone(current.Shortcuts)
			saved.Groups.PinnedRepos = slices.Clone(current.Groups.PinnedRepos)
			saved.Groups.CollapsedGroups = slices.Clone(current.Groups.CollapsedGroups)
			saved.Groups.CollapsedHosts = slices.Clone(current.Groups.CollapsedHosts)
			saved.RemoteServer = current.RemoteServer
			saved.RemoteServer.ListenAddrs = slices.Clone(current.RemoteServer.ListenAddrs)
			if draft.tab != views.SettingsHosts {
				saved.Groups.Order = slices.Clone(current.Groups.Order)
				saved.Groups.HiddenRepos = slices.Clone(current.Groups.HiddenRepos)
				saved.Groups.HiddenDirs = slices.Clone(current.Groups.HiddenDirs)
				saved.Hosts = current.Clone().Hosts
			} else {
				saved.Hosts = mergeSettingsHosts(draft.hostsBefore, draft.config.Hosts, current.Hosts)
				if !slices.Equal(draft.groupOrderBefore, current.Groups.Order) {
					saved.Groups.Order = slices.Clone(current.Groups.Order)
				}
			}
			if draft.tab != views.SettingsGitAuth {
				saved.Git = current.Git
			}
		}
		if c.configSaver == nil {
			c.configSaver = app.NewConfigSaver()
		}
		saveRev := c.configSaver.NextRevision()
		c.mu.Unlock()

		live := saved.Clone()
		err := live.Normalize()
		if err == nil {
			err = c.configSaver.Save(saveRev, c.cfgPath, &saved)
		}
		var (
			services    *app.Services
			oldServices *app.Services
			unusedNext  *app.Services
			keptCurrent *app.Services
			repos       []model.RepoSummary
		)
		if draft != nil && err == nil {
			services, _ = app.RebuildServices(c.services.Load(), current, &live, c.bus)
			services.Workspace.SetGroupOrder(live.Groups.Order)
			repos = services.Workspace.GetCached()
		}

		var (
			syncWS         app.WorkspaceService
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
				live.Update = c.vm.Config.Update
				live.Shortcuts = maps.Clone(c.vm.Config.Shortcuts)
				live.Groups.PinnedRepos = slices.Clone(c.vm.Config.Groups.PinnedRepos)
				live.Groups.CollapsedGroups = slices.Clone(c.vm.Config.Groups.CollapsedGroups)
				live.Groups.CollapsedHosts = slices.Clone(c.vm.Config.Groups.CollapsedHosts)
				live.RemoteServer = c.vm.Config.RemoteServer
				live.RemoteServer.ListenAddrs = slices.Clone(c.vm.Config.RemoteServer.ListenAddrs)
				live.Hosts = mergeSettingsHosts(draft.hostsBefore, live.Hosts, c.vm.Config.Hosts)
				if !slices.Equal(current.Groups.Order, c.vm.Config.Groups.Order) {
					live.Groups.Order = c.vm.Config.Groups.Order
					workspace.SortRepos(repos, live.Groups.Order)
					syncWS, syncGroupOrder = services.Workspace, slices.Clone(live.Groups.Order)
				}
				if active {
					if draft.onboarding {
						c.vm.OnboardingOpen = false
					}
					oldServices = c.applySettingsLocked(current, &live, services, repos, draft.rescan)
				} else {
					unusedNext, keptCurrent = services, c.services.Load()
					c.publishConfigLocked(&live)
				}
			}
		} else if err != nil && !more {
			c.vm.SettingsError = err.Error()
			c.showErrorLocked(err)
			changed = true
		}
		c.mu.Unlock()
		if oldServices != nil && c.remoteMgr != nil {
			c.remoteMgr.SetLocalServices(services, &live)
		}
		if draft != nil && err == nil && active && c.remoteMgr != nil {
			c.syncRemoteConfig()
		}
		if oldServices != nil {
			oldServices.CloseReplaced(services)
		}
		if unusedNext != nil {
			unusedNext.CloseReplaced(keptCurrent)
		}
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

func (c *Controller) applySettingsLocked(before, cfg *config.Config, services *app.Services, repos []model.RepoSummary, rescan bool) *app.Services {
	old := c.services.Swap(services)
	if c.remoteMgr != nil {
		c.remoteMgr.SetLocalServices(services, nil)
	}
	wsChanged := old.Workspace != services.Workspace
	if wsChanged {
		c.keepRepoCache = true
	}
	diffChanged := app.DiffConfigChanged(before, cfg)
	healthChanged := app.HealthConfigChanged(before, cfg)
	gitChanged := app.GitConfigChanged(before, cfg)
	if rescan || wsChanged {
		c.invalidateWorktreeCacheLocked(app.LocalHostID, "")
	}
	if diffChanged {
		c.clearDiffCacheLocked()
	}
	c.publishConfigLocked(cfg)
	c.vm.SettingsSaved++
	c.vm.SettingsError = ""
	if gitChanged {
		c.loadAuthSettingsLocked()
	}
	if rescan || wsChanged || healthChanged {
		for k := range c.healthStatus {
			if app.ParseRepoKey(k).HostID == app.LocalHostID {
				delete(c.healthStatus, k)
			}
		}
		c.syncLocalHostStateLocked(false, true, false)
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
	return old
}
