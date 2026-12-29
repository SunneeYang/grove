package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/buildinfo"
	"grove/internal/config"
	"grove/internal/core/auth"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
	remoteruntime "grove/internal/remote/runtime"
	"grove/internal/updater"
)

const (
	commitPageSize       = 200
	toastDuration        = 3500 * time.Millisecond
	toastCardDuration    = 6 * time.Second
	toastActionDuration  = 12 * time.Second
	focusScanCooldown    = 15 * time.Second
	commitSearchDebounce = 150 * time.Millisecond
	idlePrefetchDelay    = 100 * time.Millisecond
	prefetchMaxDiffLines = 2000
)

type groupsCacheEntry struct {
	valid             bool
	reposVersion      uint64
	visibilityVersion uint64
	opsVersion        uint64
	filter            views.FilterMode
	searchQuery       string
	repoSort          string
	groups            []views.GroupSection
}

type silentRefreshState struct {
	again       bool
	forceReload bool
}

type repoOpState struct {
	message     string
	cancel      context.CancelFunc
	syncRunning bool
	committing  bool
	pushing     bool
	lfsBusy     bool
	maintenance bool
	scanning    bool
}

type Controller struct {
	mu                    sync.Mutex
	vm                    views.ViewModel
	repos             []model.RepoSummary
	reposVersion      uint64
	visibilityVersion uint64
	opsVersion        uint64
	groupsCache       groupsCacheEntry
	healthStatus          map[string]model.HealthStatus
	worktreeCache    app.WorktreeCache
	commitFilesCache app.CommitFilesCache
	diffCache        app.DiffCache[struct{}]

	cfgPath         string
	configSaver     *app.ConfigSaver
	savingConfig    chan struct{}
	pendingConfig   *settingsSave
	configRevision  uint64
	remoteSyncMu    sync.Mutex
	relayToggleMu   sync.Mutex
	layoutSave      *time.Timer
	discoveringApps bool
	pendingRescan   bool
	keepRepoCache   bool
	changesSkipped  bool
	bus             *eventbus.Bus
	services        atomic.Pointer[app.Services]

	ctx               context.Context
	cancel            context.CancelFunc
	globalBusy        string
	globalScanning    bool
	globalOpCancel    context.CancelFunc
	repoOps           map[string]*repoOpState
	toastTimer        *time.Timer
	toastID           uint64
	lastActionToastID uint64
	toastHostID       string
	toastRepoPath     string
	toastWorktreePath string
	toastTargetBranch string
	toastErrorKind    app.GitErrorKind
	commitSearchTimer *time.Timer
	prefetchTimer     *time.Timer
	jobs              sync.WaitGroup
	watcher           *app.WatcherCoordinator

	onChange           func()
	onDirtyCountChange func(int)
	dirtyChanged       chan struct{}
	systemDark         bool
	pendingFocus       *string
	silentRefreshes    map[string]silentRefreshState
	focusScanRunning   bool
	lastFocusScan      time.Time

	changesRequest, diffRequest, refRequest, compareRequest                request
	historyRequest, commitFilesRequest, commitDetailRequest, healthRequest request
	branchStateRequest, tagsRequest, prefetchRequest                       request
	stashFilesRequest, tagDetailRequest, conflictCheckRequest              request
	flowRequest, lfsStatusRequest, lfsFilesRequest, lfsLocksRequest        request
	authRequest                                                            request
	askPassSem                                                             chan struct{}
	askPassID                                                              uint64
	askPassWaiter                                                          *askPassWaiter
	lfsTargetGeneration                                                    uint64
	batchStarted, maintenanceStarted                                       time.Time
	worktreeModalID, healthModalID                                         uint64
	pendingRef                                                             revision
	actionDialogID                                                         uint64
	recoveryDialogID                                                       uint64
	postPullNoticeID                                                       uint64
	maintenanceModalID                                                     uint64
	diffForced                                                             bool

	remoteMgr        *remoteruntime.Manager
	hostSnapshots    []remoteruntime.HostSnapshot
	lastSnapRepoOps  map[string]map[string]model.RepoOperationKind
	localSyncRepos   bool
	localSyncHealth  bool
	localSyncOps     bool
	localSyncRunning bool
	pairingStop      context.CancelFunc
	sshConsentSem    chan struct{}
	sshConsentID     uint64
	sshConsentWait   *sshConsentWaiter
	addComputerID    uint64
	sshProbeSeq      uint64
	sshProbeCancel   context.CancelFunc
	hostEditGen      map[string]uint64

	updateBackend         updateBackend
	updateScheduler       *updater.Scheduler
	updateCheckReq        request
	updateCheckManual     bool
	updateOfferGen        uint64
	updateInstallHandle   updateInstallHandle
	updateInstallReadOnly bool
	updateRestoreFailed   bool
	updateNetKnown        bool
	updateNetMetered      bool
	updateNetSeq          uint64
	installInFlight       bool
	installCancel         context.CancelFunc
	installCancelReq      bool
	installPausedMetered  bool
	installAuto           bool
}

func (c *Controller) branchService() app.BranchService   { return c.services.Load().Branch }
func (c *Controller) gitFlowService() app.GitFlowService { return c.services.Load().GitFlow }
func (c *Controller) lfsService() app.LFSService         { return c.services.Load().LFS }

type repoFeatureServices struct {
	flow app.GitFlowService
	lfs  app.LFSService
}

func NewController(cfg *config.Config, bus *eventbus.Bus, ws app.WorkspaceService, wt app.WorktreeService, diffs app.DiffService, hist app.HistoryService, h app.HealthService, branches app.BranchService, stashes app.StashService, cfgPath string, onChange func(), onDirtyCountChange func(int), services ...repoFeatureServices) *Controller {
	var features repoFeatureServices
	if len(services) > 0 {
		features = services[0]
	}
	var runner *gitexec.Runner
	if features.flow == nil || features.lfs == nil {
		runner = gitexec.NewRunnerWithOptions(max(cfg.ScanConcurrency, cfg.FetchConcurrency), app.RunnerOptionsFor(cfg, nil))
		if features.flow == nil {
			features.flow = gitflow.NewService(runner, bus)
		}
		if features.lfs == nil {
			features.lfs = lfs.NewService(runner, bus)
		}
	}
	if runner == nil {
		runner = gitexec.NewRunnerWithOptions(max(cfg.ScanConcurrency, cfg.FetchConcurrency), app.RunnerOptionsFor(cfg, nil))
	}
	svcs := &app.Services{
		Workspace: ws, External: ws, Worktree: wt, Diff: diffs, History: hist, Health: h, Stash: stashes,
		Branch: branches, GitFlow: features.flow, LFS: features.lfs, Auth: auth.NewService(runner),
		ScanConcurrency: cfg.ScanConcurrency,
	}
	return newControllerWithServices(cfg, bus, svcs, cfgPath, onChange, onDirtyCountChange)
}

func newControllerWithServices(cfg *config.Config, bus *eventbus.Bus, svcs *app.Services, cfgPath string, onChange func(), onDirtyCountChange func(int), remoteOpts ...func(*remoteruntime.Options)) *Controller {
	ctx, cancel := context.WithCancel(context.Background())
	initialConfig := cfg.Clone()
	if initialConfig.UI.Appearance == "" {
		initialConfig.UI.Appearance = "system"
	}
	if initialConfig.UI.HistorySort == "" {
		initialConfig.UI.HistorySort = "date"
	}
	collapsedHosts, collapsedGroups := hydrateCollapseState(&initialConfig)
	c := &Controller{
		cfgPath: cfgPath, configSaver: app.NewConfigSaver(), bus: bus,
		ctx: ctx, cancel: cancel, onChange: onChange, onDirtyCountChange: onDirtyCountChange,
		askPassSem:      make(chan struct{}, 1),
		dirtyChanged:    make(chan struct{}, 1),
		healthStatus:    make(map[string]model.HealthStatus),
		silentRefreshes: make(map[string]silentRefreshState),
		repoOps:         make(map[string]*repoOpState),
		vm: views.ViewModel{
			CollapsedHosts: collapsedHosts, CollapsedGroups: collapsedGroups, ExpandedRepos: make(map[string]bool),
			MiddleTab:    views.TabHistory,
			InspectorTab: views.TabInspectorChanges, MaintenanceOpts: model.MaintenanceOptions{DryRun: true},
			RepoOperations:         make(map[string]model.RepoOperationKind),
			RepoOperationSummaries: make(map[string]views.RepoOperationSummary),
			ConfigPath:     cfgPath, AppVersion: buildinfo.NormalizedVersion(),
			CommitsRevision: 1, DiffRevision: 1,
			SidebarRevision: 1, RefsRevision: 1, ChangesRevision: 1, ShortcutsRevision: 1,
			OnboardingOpen: initialConfig.NeedsOnboarding(),
			Update: views.UpdateState{
				Snapshot: updater.Snapshot{
					Status:         updater.StatusIdle,
					CurrentVersion: buildinfo.NormalizedVersion(),
				},
			},
		},
	}
	c.publishConfigLocked(&initialConfig)
	if resolved := views.ResolveShortcuts(initialConfig.Shortcuts); len(resolved.Warnings) > 0 {
		text := "Some custom shortcuts were invalid and fell back to defaults."
		if len(resolved.Warnings) == 1 {
			text = "A custom shortcut was invalid and fell back to default."
		}
		c.setToastLocked(views.ToastMessage{
			Kind:   views.ToastWarn,
			Text:   text,
			Detail: strings.Join(resolved.Warnings, "\n"),
		})
	}
	c.services.Store(svcs)
	c.initMultiHostLocked(&initialConfig, svcs, remoteOpts...)
	if repoWatcher, err := workspace.NewRepoWatcher(250*time.Millisecond, c.onRepoChanged); err != nil {
		log.Printf("Grove repository watcher: %v", err)
	} else {
		c.watcher = app.NewWatcherCoordinator(repoWatcher, app.WatcherEchoWindow)
	}
	events, unsubscribe := c.bus.Subscribe(2*cfg.ScanConcurrency + 32)
	c.startLocked(func() {
		defer unsubscribe()
		c.listen(events)
	})
	c.discoverInstalledAppsLocked()
	return c
}

func (c *Controller) Close() {
	c.mu.Lock()
	c.flushSettingsLocked()
	c.stopCommitSearchTimerLocked()
	c.stopPrefetchLocked()
	c.tagsRequest.stop()
	c.authRequest.stop()
	c.updateCheckReq.stop()
	c.updateCheckManual = false
	if c.installCancel != nil {
		c.installCancel()
	}
	c.dismissToastLocked()
	c.closeAskPassLocked()
	c.closeRemoteLocked()
	c.cancel()
	rm := c.remoteMgr
	sched := c.updateScheduler
	c.mu.Unlock()
	if sched != nil {
		sched.Stop()
	}
	if rm != nil {
		rm.Close()
	}
	c.watcher.Close()
	c.jobs.Wait()
	c.services.Load().Close()
}

// update holds the state lock only for in-memory work. Callbacks can take snapshots.
func (c *Controller) update(apply func() bool) bool {
	c.mu.Lock()
	changed := false
	if c.ctx.Err() == nil {
		changed = apply()
		if c.checkPendingIdleRestartLocked() {
			changed = true
		}
	}
	c.mu.Unlock()
	if changed && c.onChange != nil {
		c.onChange()
	}
	return changed
}

func (c *Controller) change(apply func()) {
	c.update(func() bool {
		apply()
		return true
	})
}

func (c *Controller) startLocked(work func()) {
	c.jobs.Go(work)
}

type request struct {
	generation uint64
	cancel     context.CancelFunc
}

func (r *request) stop() {
	r.generation++
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
}

// loadLocked starts a read for the current selection. Even a Git subprocess
// that finished just before cancellation cannot publish into a newer selection.
func loadLocked[T any](c *Controller, r *request, work func(context.Context) (T, error), complete func(T, error)) {
	r.stop()
	ctx, cancel := context.WithCancel(c.ctx)
	r.cancel = cancel
	generation := r.generation
	c.startLocked(func() {
		defer cancel()
		result, err := work(ctx)
		c.update(func() bool {
			if r.generation != generation {
				return false
			}
			r.cancel = nil
			complete(result, err)
			return true
		})
	})
}

func (c *Controller) listen(events <-chan model.Event) {
	var lastDirty int
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.dirtyChanged:
			c.mu.Lock()
			count := c.vm.DirtyRepos
			c.mu.Unlock()
			if count != lastDirty && c.onDirtyCountChange != nil {
				c.onDirtyCountChange(count)
			}
			lastDirty = count
		case ev, ok := <-events:
			if !ok {
				return
			}
			if ev.Type == model.EventRepoUpdated {
				repoEvents := []model.Event{ev}
				var deferred []model.Event
			drain:
				for {
					select {
					case next, ok := <-events:
						if !ok {
							break drain
						}
						if next.Type == model.EventRepoUpdated {
							repoEvents = append(repoEvents, next)
						} else {
							deferred = append(deferred, next)
							break drain
						}
					default:
						break drain
					}
				}
				ws := c.services.Load().Workspace
				repos := ws.GetCached()
				c.update(func() bool {
					if ws != c.services.Load().Workspace {
						return false
					}
					needsSync := false
					for _, re := range repoEvents {
						if re.Repo == nil {
							continue
						}
						if repo := c.repoLocked(re.RepoPath); repo == nil || re.Repo.ScannedAt.After(repo.ScannedAt) {
							needsSync = true
							break
						}
					}
					if !needsSync {
						return false
					}
					c.syncReposLocked(repos)
					return true
				})
				for _, other := range deferred {
					c.handleBusEvent(other)
				}
				continue
			}
			c.handleBusEvent(ev)
		}
	}
}

func (c *Controller) handleBusEvent(ev model.Event) {
	c.update(func() bool {
		switch ev.Type {
		case model.EventBatchProgress:
			if !c.vm.BatchRunning || ev.Batch == nil || ev.At.Before(c.batchStarted) {
				return false
			}
			c.vm.BatchProgress = ev.Batch
		case model.EventMaintenanceCompleted:
			if !c.vm.MaintenanceRunning || !c.vm.HealthModalOpen || ev.Maintenance == nil ||
				c.maintenanceModalID != c.healthModalID || ev.RepoPath != c.vm.SelectedRepoPath ||
				ev.At.Before(c.maintenanceStarted) {
				return false
			}
			c.vm.MaintenanceResult = ev.Maintenance
		default:
			return false
		}
		return true
	})
}

func (c *Controller) syncReposLocked(repos []model.RepoSummary) {
	c.syncHostReposLocked(app.LocalHostID, repos)
}

func (c *Controller) syncHostReposLocked(hostID string, repos []model.RepoSummary) {
	hostID = cmp.Or(hostID, app.LocalHostID)
	// Callers prefetch repos from workspace.Service.GetCached() outside c.mu
	// to avoid Controller.mu -> workspace.Service.mu lock nesting.
	if hostID == app.LocalHostID && c.keepRepoCache {
		// Keep existing selections until the replacement scanner completes a full scan.
		replaced := make(map[string]bool, len(repos))
		for _, repo := range repos {
			replaced[repo.Path] = true
		}
		for _, repo := range c.repos {
			if !replaced[repo.Path] {
				repos = append(repos, repo)
			}
		}
		workspace.SortRepos(repos, c.vm.Config.Groups.Order)
	}
	c.applyHealthOverridesLocked(hostID, repos)
	if hostID == app.LocalHostID {
		repos = app.FilterVisibleRepos(app.LocalHostID, repos, c.vm.Config)
		c.repos = repos
		c.reposVersion++
		if c.watcher != nil {
			c.watcher.QueueRepos(c.repos, c.globalScanning)
		}
		c.syncLocalHostStateLocked(true, false, false)
	} else {
		c.updateRemoteSnapshotReposLocked(hostID, repos)
	}
	c.vm.SidebarRevision++
	c.recomputeSidebarMetaLocked()
	c.vm.Groups = c.groupsLocked()
	c.vm.Hosts = c.buildHostSectionsLocked()

	if c.vm.SelectedRepoPath == "" || c.selectedHostIDLocked() != hostID {
		return
	}
	repo := c.repoOnHostLocked(hostID, c.vm.SelectedRepoPath)
	if repo == nil {
		c.setHostTargetLocked(hostID, nil, "")
		return
	}
	path := c.vm.SelectedWorktreePath
	if path != repo.Path && findWorktree(repo, path) == nil {
		c.setHostTargetLocked(hostID, repo, repo.Path)
		return
	}
	c.vm.SelectedRepo, c.vm.SelectedWorktree = repo, findWorktree(repo, path)
}

func (c *Controller) setRepoOperationLocked(path string, kind model.RepoOperationKind) {
	c.setHostRepoOperationLocked(c.selectedHostIDLocked(), path, kind)
}

func (c *Controller) setHostRepoOperationStateLocked(hostID, path string, op model.RepoOperationState) {
	hostID = cmp.Or(hostID, app.LocalHostID)
	key := views.HostScopedKey(hostID, path)
	kind := operationBadgeKind(op)
	sum := views.RepoOperationSummary{
		Kind:          op.Kind,
		InProgress:    op.InProgress,
		HasConflicts:  op.HasConflicts,
		ConflictCount: len(op.ConflictFiles),
		ConflictKnown: true,
	}
	if kind == model.OpNone {
		if _, ok := c.vm.RepoOperationSummaries[key]; ok {
			next := maps.Clone(c.vm.RepoOperationSummaries)
			delete(next, key)
			c.vm.RepoOperationSummaries = next
			c.vm.SidebarRevision++
		}
	} else if prev, ok := c.vm.RepoOperationSummaries[key]; !ok || prev != sum {
		next := maps.Clone(c.vm.RepoOperationSummaries)
		if next == nil {
			next = make(map[string]views.RepoOperationSummary, 1)
		}
		next[key] = sum
		c.vm.RepoOperationSummaries = next
		c.vm.SidebarRevision++
	}
	c.setHostRepoOperationLocked(hostID, path, kind)
}

func (c *Controller) reconcileHostOperationSummariesLocked(hostID string, ops map[string]model.RepoOperationKind, scannedPaths, existingPaths map[string]bool) {
	hostID = cmp.Or(hostID, app.LocalHostID)
	if len(c.vm.RepoOperationSummaries) == 0 {
		return
	}
	hostRemoved := ops == nil && scannedPaths == nil && existingPaths == nil
	var next map[string]views.RepoOperationSummary
	for key, sum := range c.vm.RepoOperationSummaries {
		rk := app.ParseRepoKey(key)
		if rk.HostID != hostID {
			continue
		}
		if hostRemoved {
			if next == nil {
				next = maps.Clone(c.vm.RepoOperationSummaries)
			}
			delete(next, key)
			continue
		}
		if existingPaths != nil && !existingPaths[rk.Path] {
			if next == nil {
				next = maps.Clone(c.vm.RepoOperationSummaries)
			}
			delete(next, key)
			continue
		}
		if scannedPaths != nil && !scannedPaths[rk.Path] {
			continue
		}
		opKind := model.OpNone
		if ops != nil {
			opKind = ops[rk.Path]
		}
		sumKind := sum.Kind
		if sumKind == model.OpNone && sum.HasConflicts {
			sumKind = model.OpConflict
		}
		if opKind == model.OpNone || opKind != sumKind {
			if next == nil {
				next = maps.Clone(c.vm.RepoOperationSummaries)
			}
			delete(next, key)
		}
	}
	if next != nil {
		c.vm.RepoOperationSummaries = next
		c.vm.SidebarRevision++
	}
}

func (c *Controller) setHostRepoOperationLocked(hostID, path string, kind model.RepoOperationKind) {
	hostID = cmp.Or(hostID, app.LocalHostID)
	key := views.HostScopedKey(hostID, path)
	prev, exists := c.vm.RepoOperations[key]
	if kind == model.OpNone {
		if _, ok := c.vm.RepoOperationSummaries[key]; ok {
			nextSum := maps.Clone(c.vm.RepoOperationSummaries)
			delete(nextSum, key)
			c.vm.RepoOperationSummaries = nextSum
			c.vm.SidebarRevision++
		}
		if !exists {
			return
		}
		next := maps.Clone(c.vm.RepoOperations)
		delete(next, key)
		c.vm.RepoOperations = next
		c.opsVersion++
		if c.vm.RepoSort == config.RepoSortActive {
			c.recomputeSidebarMetaLocked()
		}
		c.vm.SidebarRevision++
		if hostID == app.LocalHostID {
			c.syncLocalHostStateLocked(false, false, true)
		}
		return
	}
	if sum, ok := c.vm.RepoOperationSummaries[key]; ok {
		sumKind := sum.Kind
		if sumKind == model.OpNone && sum.HasConflicts {
			sumKind = model.OpConflict
		}
		if sumKind != kind {
			nextSum := maps.Clone(c.vm.RepoOperationSummaries)
			delete(nextSum, key)
			c.vm.RepoOperationSummaries = nextSum
			c.vm.SidebarRevision++
		}
	}
	if exists && prev == kind {
		return
	}
	next := maps.Clone(c.vm.RepoOperations)
	if next == nil {
		next = make(map[string]model.RepoOperationKind, 1)
	}
	next[key] = kind
	c.vm.RepoOperations = next
	c.opsVersion++
	if c.vm.RepoSort == config.RepoSortActive {
		c.recomputeSidebarMetaLocked()
	}
	c.vm.SidebarRevision++
	if hostID == app.LocalHostID {
		c.syncLocalHostStateLocked(false, false, true)
	}
}

func (c *Controller) setFileFilterLocked(query string) {
	if c.vm.FileFilter != query {
		c.vm.FileFilter = query
		c.vm.ChangesRevision++
	}
}

func (c *Controller) groupsLocked() []views.GroupSection {
	sortMode := cmp.Or(c.vm.RepoSort, config.RepoSortGroup)
	if c.groupsCache.valid &&
		c.groupsCache.reposVersion == c.reposVersion &&
		c.groupsCache.visibilityVersion == c.visibilityVersion &&
		c.groupsCache.filter == c.vm.Filter &&
		c.groupsCache.searchQuery == c.vm.SearchQuery &&
		c.groupsCache.repoSort == sortMode &&
		(sortMode != config.RepoSortActive || c.groupsCache.opsVersion == c.opsVersion) {
		return c.groupsCache.groups
	}
	visible := app.FilterVisibleRepos(app.LocalHostID, c.repos, c.vm.Config)
	groups := buildGroups(visible, c.vm.Filter, c.vm.SearchQuery, sortMode == config.RepoSortActive, c.vm.RepoOperations, app.LocalHostID)
	c.groupsCache = groupsCacheEntry{
		valid:             true,
		reposVersion:      c.reposVersion,
		visibilityVersion: c.visibilityVersion,
		opsVersion:        c.opsVersion,
		filter:            c.vm.Filter,
		searchQuery:       c.vm.SearchQuery,
		repoSort:          sortMode,
		groups:            groups,
	}
	return groups
}

func buildGroups(repos []model.RepoSummary, filter views.FilterMode, searchQuery string, sortByActivity bool, ops map[string]model.RepoOperationKind, hostID string) []views.GroupSection {
	sections := app.BuildRepoGroupsWithSort(repos, filter, searchQuery, sortByActivity, ops, hostID)
	if len(sections) == 0 {
		return nil
	}
	groups := make([]views.GroupSection, len(sections))
	for i, section := range sections {
		dirty := 0
		for _, repo := range section.Repos {
			if app.RepoDirty(repo) {
				dirty++
			}
		}
		groups[i] = views.GroupSection{
			Name:       section.Name,
			Repos:      section.Repos,
			DirtyCount: dirty,
		}
	}
	return groups
}

// RenderSnapshot returns a read-only ViewModel for the UI render thread,
// structurally sharing immutable published payloads and cached sidebar groups.
func (c *Controller) RenderSnapshot() views.ViewModel {
	c.mu.Lock()
	vm := c.vm
	vm.Groups = c.groupsLocked()
	vm.Hosts = c.buildHostSectionsLocked()
	c.mu.Unlock()
	return vm
}

func (c *Controller) repoLocked(path string) *model.RepoSummary {
	return c.repoOnHostLocked(c.selectedHostIDLocked(), path)
}

func (c *Controller) repoOnHostLocked(hostID, path string) *model.RepoSummary {
	hostID = cmp.Or(hostID, app.LocalHostID)
	if hostID == app.LocalHostID {
		for i := range c.repos {
			if c.repos[i].Path == path {
				if app.RepoHidden(app.LocalHostID, c.repos[i], c.vm.Config) {
					return nil
				}
				return &c.repos[i]
			}
		}
		return nil
	}
	if hc, ok := c.hostConfigLocked(hostID); ok && !hc.Enabled {
		return nil
	}
	snap, ok := c.hostSnapshotLocked(hostID)
	if !ok || c.isHostDisabledLocked(snap) {
		return nil
	}
	for i := range snap.Repos {
		if snap.Repos[i].Path == path {
			if app.RepoHidden(hostID, snap.Repos[i], c.vm.Config) {
				return nil
			}
			r := snap.Repos[i]
			return &r
		}
	}
	return nil
}

func findWorktree(repo *model.RepoSummary, path string) *model.WorktreeInfo {
	for i := range repo.Worktrees {
		if repo.Worktrees[i].Path == path && !repo.Worktrees[i].IsPrunable {
			return &repo.Worktrees[i]
		}
	}
	return nil
}

// shortcutState lets handlers see the latest edits without rebuilding the UI snapshot.
// Handlers only read this state, including published changes and conflict files.
func (c *Controller) shortcutState() *views.ViewModel {
	c.mu.Lock()
	defer c.mu.Unlock()
	vm := c.vm
	return &vm
}

func (c *Controller) Snapshot() views.ViewModel {
	c.mu.Lock()
	vm, repos := c.vm, c.repos
	vm.CollapsedHosts = maps.Clone(vm.CollapsedHosts)
	vm.CollapsedGroups = maps.Clone(vm.CollapsedGroups)
	vm.ExpandedRepos = maps.Clone(vm.ExpandedRepos)
	vm.RepoOperations = maps.Clone(vm.RepoOperations)
	vm.RepoOperationSummaries = maps.Clone(vm.RepoOperationSummaries)
	hosts := c.buildHostSectionsLocked()
	c.mu.Unlock()

	if len(hosts) > 0 {
		clonedHosts := make([]views.HostSection, len(hosts))
		for i, h := range hosts {
			if len(h.Groups) > 0 {
				groups := make([]views.GroupSection, len(h.Groups))
				for gi, g := range h.Groups {
					reposCopy := make([]model.RepoSummary, len(g.Repos))
					for ri, r := range g.Repos {
						reposCopy[ri] = cloneRepo(r)
					}
					g.Repos = reposCopy
					groups[gi] = g
				}
				h.Groups = groups
			}
			clonedHosts[i] = h
		}
		vm.Hosts = clonedHosts
	}
	vm.RemoteServer.ListenAddrs = slices.Clone(vm.RemoteServer.ListenAddrs)
	vm.RemoteServer.Interfaces = slices.Clone(vm.RemoteServer.Interfaces)
	vm.RemoteServer.BindStatuses = slices.Clone(vm.RemoteServer.BindStatuses)
	vm.RemoteServer.ActiveClients = slices.Clone(vm.RemoteServer.ActiveClients)
	vm.RemoteServer.TrustedClients = slices.Clone(vm.RemoteServer.TrustedClients)
	vm.AddComputer = copyPointer(vm.AddComputer)
	if vm.AddComputer != nil {
		vm.AddComputer.Roots = slices.Clone(vm.AddComputer.Roots)
	}
	vm.SSHConsent = copyPointer(vm.SSHConsent)
	if len(vm.PinnedRepos) > 0 {
		pinned := make([]views.PinnedRepoItem, len(vm.PinnedRepos))
		for i, item := range vm.PinnedRepos {
			item.Repo = cloneRepo(item.Repo)
			pinned[i] = item
		}
		vm.PinnedRepos = pinned
	}
	vm.HiddenEntries = slices.Clone(vm.HiddenEntries)

	// Published service results are replaced as a whole. Copy them outside the
	// lock so a forced large diff never stalls action or result delivery.
	if vm.Config != nil {
		cfg := vm.Config.Clone()
		vm.Config = &cfg
	}
	visibleRepos := app.FilterVisibleRepos(app.LocalHostID, repos, vm.Config)
	sections := app.BuildRepoGroupsWithSort(visibleRepos, vm.Filter, vm.SearchQuery, vm.RepoSort == config.RepoSortActive, vm.RepoOperations, app.LocalHostID)
	if len(sections) > 0 {
		vm.Groups = make([]views.GroupSection, len(sections))
		for i, section := range sections {
			cloned := make([]model.RepoSummary, len(section.Repos))
			dirty := 0
			for j, repo := range section.Repos {
				if app.RepoDirty(repo) {
					dirty++
				}
				cloned[j] = cloneRepo(repo)
			}
			vm.Groups[i] = views.GroupSection{
				Name:       section.Name,
				Repos:      cloned,
				DirtyCount: dirty,
			}
		}
	}
	if vm.SelectedRepo != nil {
		repo := cloneRepo(*vm.SelectedRepo)
		vm.SelectedRepo = &repo
	}
	vm.SelectedWorktree = copyPointer(vm.SelectedWorktree)
	vm.Changes = slices.Clone(vm.Changes)
	vm.SelectedChangeFiles = slices.Clone(vm.SelectedChangeFiles)
	vm.SelectedChangeFolders = slices.Clone(vm.SelectedChangeFolders)
	vm.DiscardConfirmPaths = slices.Clone(vm.DiscardConfirmPaths)
	vm.AskPassPrompt = copyPointer(vm.AskPassPrompt)
	vm.AuthSettings.SSHKeys = slices.Clone(vm.AuthSettings.SSHKeys)
	vm.AuthSettings.CredCheck = copyPointer(vm.AuthSettings.CredCheck)
	vm.AuthSettings.SSHTestResult = copyPointer(vm.AuthSettings.SSHTestResult)
	vm.CompareFiles = slices.Clone(vm.CompareFiles)
	vm.Commits = slices.Clone(vm.Commits)
	for i := range vm.Commits {
		cloneCommit(&vm.Commits[i])
	}
	vm.SelectedCommitDetail = copyPointer(vm.SelectedCommitDetail)
	if vm.SelectedCommitDetail != nil {
		cloneCommit(vm.SelectedCommitDetail)
	}
	vm.TableKeys = slices.Clone(vm.TableKeys)
	vm.CommitFiles = slices.Clone(vm.CommitFiles)
	vm.Branches = slices.Clone(vm.Branches)
	vm.Tags = slices.Clone(vm.Tags)
	vm.InstalledApps.Editors = slices.Clone(vm.InstalledApps.Editors)
	vm.InstalledApps.GitGUIs = slices.Clone(vm.InstalledApps.GitGUIs)
	vm.InstalledApps.Terminals = slices.Clone(vm.InstalledApps.Terminals)
	vm.LFSStatus.TrackedPatterns = slices.Clone(vm.LFSStatus.TrackedPatterns)
	vm.LFSFiles = slices.Clone(vm.LFSFiles)
	vm.LFSLocks = slices.Clone(vm.LFSLocks)
	vm.Stashes = slices.Clone(vm.Stashes)
	vm.StashFiles = slices.Clone(vm.StashFiles)
	vm.SelectedStash = copyPointer(vm.SelectedStash)
	if d := copyPointer(vm.ActionDialog); d != nil {
		cloneCommit(&d.Commit)
		if cc := copyPointer(d.ConflictCheck); cc != nil {
			cc.ConflictFiles = slices.Clone(cc.ConflictFiles)
			d.ConflictCheck = cc
		}
		vm.ActionDialog = d
	}
	vm.OperationState.ConflictFiles = slices.Clone(vm.OperationState.ConflictFiles)
	if d := copyPointer(vm.CurrentDiff); d != nil {
		d.Hunks = slices.Clone(d.Hunks)
		for i := range d.Hunks {
			d.Hunks[i] = cloneHunk(d.Hunks[i])
		}
		// Structured payloads are immutable views of the published result.
		vm.CurrentDiff = d
	}
	vm.BatchProgress = copyPointer(vm.BatchProgress)
	if result := copyPointer(vm.LastBatch); result != nil {
		result.Items = slices.Clone(result.Items)
		vm.LastBatch = result
	}
	if report := copyPointer(vm.HealthReport); report != nil {
		report.CleanableRefs = slices.Clone(report.CleanableRefs)
		report.CleanableRefCounts = maps.Clone(report.CleanableRefCounts)
		report.MissingPerfConfig = slices.Clone(report.MissingPerfConfig)
		report.Issues = slices.Clone(report.Issues)
		vm.HealthReport = report
	}
	if result := copyPointer(vm.MaintenanceResult); result != nil {
		result.Steps = slices.Clone(result.Steps)
		result.DeletedRefs = slices.Clone(result.DeletedRefs)
		vm.MaintenanceResult = result
	}
	vm.WorktreeTarget = copyPointer(vm.WorktreeTarget)
	vm.Update.Snapshot = vm.Update.Snapshot.Clone()
	vm.Update.RestartBlockers = slices.Clone(vm.Update.RestartBlockers)
	vm.Toast = copyPointer(vm.Toast)
	return vm
}

func cloneCommit(commit *model.CommitItem) {
	commit.Refs = slices.Clone(commit.Refs)
	commit.Parents = slices.Clone(commit.Parents)
	if graph := copyPointer(commit.Graph); graph != nil {
		graph.Passing = slices.Clone(graph.Passing)
		graph.Incoming = slices.Clone(graph.Incoming)
		graph.Outgoing = slices.Clone(graph.Outgoing)
		commit.Graph = graph
	}
}

func copyPointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func cloneRepo(repo model.RepoSummary) model.RepoSummary {
	repo.Worktrees = slices.Clone(repo.Worktrees)
	return repo
}

func cloneHunk(hunk model.DiffHunk) model.DiffHunk {
	hunk.Lines = slices.Clone(hunk.Lines)
	for i := range hunk.Lines {
		hunk.Lines[i].Tokens = slices.Clone(hunk.Lines[i].Tokens)
		hunk.Lines[i].IndexContext = copyPointer(hunk.Lines[i].IndexContext)
	}
	return hunk
}

func (c *Controller) Actions() views.Actions {
	return views.Actions{
		SetSearch: func(q string, edit ...uint64) {
			c.change(func() {
				if setInput(&c.vm.SearchQuery, &c.vm.InputEdits.RepoSearch, q, edit) {
					c.recomputeSidebarMetaLocked()
					c.vm.SidebarRevision++
				}
			})
		},
		SetFilter: func(f views.FilterMode) {
			c.change(func() {
				if c.vm.Filter != f {
					c.vm.Filter = f
					c.recomputeSidebarMetaLocked()
					c.vm.SidebarRevision++
				}
			})
		},
		SetHostScope:       c.setHostScope,
		SetRepoSort:        c.setRepoSort,
		CollapseAllSidebar: c.collapseAllSidebar,
		ExpandAllSidebar:   c.expandAllSidebar,
		HideRepo:           c.hideRepo,
		HideDir:            c.hideDir,
		UnhideEntry:        c.unhideEntry,
		TogglePinRepo:      c.togglePinRepo,
		ToggleGroup: func(name string) {
			c.change(func() {
				next := maps.Clone(c.vm.CollapsedGroups)
				if next == nil {
					next = make(map[string]bool, 1)
				}
				if next[name] {
					delete(next, name)
				} else {
					next[name] = true
				}
				c.vm.CollapsedGroups = next
				c.persistCollapseStateLocked()
				c.vm.SidebarRevision++
			})
		},
		ReorderGroup: c.reorderGroup,
		ToggleRepoExpand: func(path string) {
			c.change(func() {
				next := maps.Clone(c.vm.ExpandedRepos)
				if next == nil {
					next = make(map[string]bool, 1)
				}
				next[path] = !next[path]
				c.vm.ExpandedRepos = next
				c.vm.SidebarRevision++
			})
		},
		SelectRepo:       func(path string) { c.selectTarget(path, "") },
		SelectWorktree:   c.selectTarget,
		RefreshAll:       func() { c.refresh(true) },
		RefreshSelected:  func() { c.refresh(false) },
		BatchFetch:       func(group string) { c.batch(group, "fetch") },
		BatchPullFF:      func(group string) { c.batch(group, "pull") },

		SetMiddleTab:       c.setTab,
		ToggleFileTreeMode: c.toggleFileTreeMode,
		SetFileFilter: func(q string, edit ...uint64) {
			c.change(func() {
				if setInput(&c.vm.FileFilter, &c.vm.InputEdits.FileFilter, q, edit) {
					c.vm.ChangesRevision++
				}
			})
		},
		SelectFile:           func(path string, staged bool) { c.selectFile(path, staged, false) },
		SelectFolder:         c.selectFolder,
		SetChangeSelection:   c.setChangeSelection,
		ForceLoadDiff:        c.forceDiff,
		SetTableDiffOptions:  c.setTableDiffOptions,
		ToggleSideBySide:     c.toggleSideBySide,
		SetDiffMode:          c.SetDiffMode,
		SetPullStrategy:      c.SetPullStrategy,
		SetMergeStrategy:     c.SetMergeStrategy,
		UpdateLayout:         c.updateLayout,
		StageFile:            func(path string) { c.stage(&path, "", false) },
		UnstageFile:          func(path string) { c.stage(&path, "", true) },
		StageFiles:           func(paths []string) { c.stagePaths(paths, false) },
		UnstageFiles:         func(paths []string) { c.stagePaths(paths, true) },
		StageFolder:          func(dir string) { c.stageFolder(dir, false) },
		UnstageFolder:        func(dir string) { c.stageFolder(dir, true) },
		StageAll:             func() { c.stage(nil, "", false) },
		UnstageAll:           func() { c.stage(nil, "", true) },
		StageHunk:            c.stageHunk,
		DiscardHunk:          c.discardHunk,
		RequestDiscard:       c.requestDiscard,
		RequestDiscardFolder: c.requestDiscardFolder,
		RequestDiscardFiles:  c.requestDiscardPaths,
		ConfirmDiscard:       c.confirmDiscard,
		CancelDiscard:        func() { c.change(c.clearDiscardLocked) },
		SetCommitMessage: func(msg string, edit ...uint64) {
			c.change(func() {
				subject, description, _ := strings.Cut(msg, "\n")
				c.setCommitDraftLocked(strings.TrimSuffix(subject, "\r"), strings.TrimSpace(description))
				if len(edit) != 0 {
					c.vm.InputEdits.CommitMessage = edit[0]
				}
			})
		},
		SetCommitSubject: func(subject string) {
			c.change(func() {
				c.vm.CommitSubject = subject
				c.vm.InputEdits.CommitSubject = views.NextInputEdit()
				c.vm.CommitMessage = composeCommitMessage(subject, c.vm.CommitDescription)
			})
		},
		SetCommitDescription: func(description string) {
			c.change(func() {
				c.vm.CommitDescription = description
				c.vm.InputEdits.CommitDescription = views.NextInputEdit()
				c.vm.CommitMessage = composeCommitMessage(c.vm.CommitSubject, description)
			})
		},
		SetAmend: func(amend bool) {
			c.update(func() bool {
				if amend && (c.vm.OperationState.HasConflicts || c.vm.OperationState.InProgress) {
					return false
				}
				if c.vm.Amend == amend {
					return false
				}
				c.vm.Amend = amend
				return true
			})
		},
		Commit:        c.commit,
		CommitAndPush: c.commitAndPush,
		Push:          c.push,
		OpenMR:   c.OpenMR,

		SetCommitSearch:     c.setCommitSearch,
		SetHistorySortOrder: c.setHistorySortOrder,
		SetCommitInspectorTab: func(tab views.CommitInspectorTab) {
			c.update(func() bool {
				if tab > views.TabInspectorCommit || tab == c.vm.InspectorTab {
					return false
				}
				c.vm.InspectorTab = tab
				return true
			})
		},
		ShowCommitCopied:       func(short string) { c.change(func() { c.toastLocked(views.ToastSuccess, "Copied "+short) }) },
		LoadMoreCommits:        c.loadMoreCommits,
		SelectCommit:           c.selectCommit,
		JumpToRef:              c.jumpToRef,
		ActivateRef:            c.activateRef,
		ActivateTag:            c.activateTag,
		ActivateCommit:         c.activateCommit,
		CompareSelectCommit:    c.compareSelectCommit,
		CompareSelectRef:       c.compareSelectRef,
		SwapCompare:            c.swapCompare,
		ClearCompare:           c.clearCompare,
		SelectCompareFile:      c.selectCompareFile,
		SelectCommitFile:       func(path string) { c.selectFile(path, false, true) },
		OpenExternal:           c.openExternal,
		OpenExternalApp:        c.openExternalApp,
		OpenURL:                func(rawURL string) { go func() { _ = workspace.OpenURL(c.ctx, rawURL) }() },
		ToggleIgnoreWhitespace: c.toggleIgnoreWhitespace,
		ToggleIgnoreComments:   c.toggleIgnoreComments,
		ToggleHideFormatting:   c.toggleHideFormatting,
		ToggleShowInvisibles:   c.toggleShowInvisibles,
		ToggleWordWrap:         c.toggleWordWrap,
		OpenFileExternal:       func(path string) { c.openFile(path, false) },
		RevealFileInFinder:     func(path string) { c.openFile(path, true) },
		FileHistory:            c.setCommitFileFilter,
		ClearCommitFileFilter:  func() { c.setCommitFileFilter("") },
		ShowCopied:             func(label string) { c.change(func() { c.toastLocked(views.ToastSuccess, "Copied "+label) }) },
		CopyCommitMessage:      c.copyCommitMessage,
		OpenActionDialog:       c.openActionDialog,
		CloseActionDialog: func() {
			c.change(func() {
				c.tagDetailRequest.stop()
				c.conflictCheckRequest.stop()
				c.vm.ActionDialog = nil
			})
		},
		SubmitActionDialog:     c.submitActionDialog,
		PushBranch:             c.pushBranch,
		PushTag:                c.pushTag,
		PushAllTags:            c.pushAllTags,
		CherryPickCommit:       c.cherryPick,
		RevertCommit:           c.revert,
		SelectStash:            c.selectStash,
		CloseStash:             c.closeStash,
		ApplyStash:             func(item model.StashItem) { c.runStash(item, false) },
		PopStash:               func(item model.StashItem) { c.runStash(item, true) },
		AdjustUIFontSize:       func(delta int) { c.adjustFontSizes(delta, 0, false) },
		AdjustMonoFontSize:     func(delta int) { c.adjustFontSizes(0, delta, false) },
		IncreaseFontSize:       func() { c.adjustFontSizes(1, 1, false) },
		DecreaseFontSize:       func() { c.adjustFontSizes(-1, -1, false) },
		ResetFontSizes:         func() { c.adjustFontSizes(0, 0, true) },
		OpenSettings:           c.OpenSettings,
		CloseSettings:          c.CloseSettings,
		SetSettingsTab:         c.SetSettingsTab,
		SetAppearance:          c.SetAppearance,
		SaveConfig:             c.SaveConfig,
		SetShortcut:            c.setShortcut,
		ResetShortcut:          c.resetShortcut,
		ResetAllShortcuts:      c.resetAllShortcuts,
		CompleteOnboarding:     c.completeOnboarding,
		FetchSelected:          func() { c.fetchRepo("") },
		PullSelected:           func(strategy model.PullStrategy) { c.pullRepo("", strategy) },
		FetchRepo:              c.fetchRepo,
		PullRepo:               c.pullRepo,
		FastForwardUpstream:    func() { c.fastForwardBranch("") },
		SwitchBranch:           c.switchBranch,
		FastForwardBranch:      c.fastForwardBranch,
		FastForwardBranchTo:    c.fastForwardBranchTo,
		MergeBranch:            c.mergeBranch,
		MergeBranchInto:        c.mergeBranchInto,
		RebaseBranch:           c.rebaseBranch,
		RebaseBranchOnto:       c.rebaseBranchOnto,
		ContinueOperation:      c.continueOperation,
		SkipOperation:          c.skipOperation,
		AbortOperation:         c.abortOperation,
		ResolveConflict:        c.resolveConflict,

		OpenHealthModal:       c.openHealth,
		CloseHealthModal:      func() { c.change(c.closeHealthLocked) },
		UpdateMaintenanceOpts: func(opts model.MaintenanceOptions) { c.change(func() { c.vm.MaintenanceOpts = opts }) },
		RunMaintenance:        c.runMaintenance,

		OpenLFSModal:    c.openLFSModal,
		CloseLFSModal:   func() { c.change(c.closeLFSModalLocked) },
		LFSInstall:      c.installLFS,
		LFSPull:         func() { c.pullLFS("") },
		LFSPullFile:     c.pullLFS,
		LFSFetch: func() {
			c.runLFS("Fetching LFS files…", "LFS fetch complete.", true, func(ctx context.Context, svc app.LFSService, target string) (string, error) {
				return svc.Fetch(ctx, target)
			}, nil)
		},
		LFSPrune:        c.pruneLFS,
		LFSTrack:        func(pattern string) { c.trackLFS(pattern, true) },
		LFSUntrack:      func(pattern string) { c.trackLFS(pattern, false) },
		LFSLoadLocks:    func() { c.refreshLFSLocks(false) },
		LFSRefreshLocks: func() { c.refreshLFSLocks(true) },
		LFSLock:         func(path string) { c.lockLFS(path, true, false) },
		LFSUnlock:       func(path string, force bool) { c.lockLFS(path, false, force) },

		OpenCreateWorktreeModal: func() { c.openWorktree("create", "") },
		OpenRemoveWorktreeModal: func(wt model.WorktreeInfo) { c.openWorktree("remove", wt.Path) },
		CloseWorktreeModal:      func() { c.change(c.closeWorktreeLocked) },
		CreateWorktree:          c.createWorktree,
		ConfirmRemoveWorktree:   c.removeWorktree,

		DismissToast:          func() { c.change(c.dismissToastLocked) },
		RunToastAction:        c.runToastAction,
		CloseRecoveryDialog:   c.closeRecoveryDialog,
		ReopenRecoveryDialog:  c.reopenRecoveryDialog,
		DismissRecoveryNotice: c.dismissRecoveryNotice,
		RunRecoveryAction:     c.runRecoveryAction,
		PushPostPull:          c.pushPostPull,
		DismissPostPull:       c.dismissPostPull,
		CancelOperation:       c.cancelOperation,

		SubmitAskPass:       c.SubmitAskPass,
		CancelAskPass:       c.CancelAskPass,
		RefreshAuthSettings: c.refreshAuthSettings,
		SetGlobalIdentity:   c.setGlobalIdentity,
		EnsureCredHelper:    c.ensureCredHelper,
		CheckHTTPSCred:      c.checkHTTPSCred,
		SaveHTTPSCred:       c.saveHTTPSCred,
		DeleteHTTPSCred:     c.deleteHTTPSCred,
		GenerateSSHKey:      c.generateSSHKey,
		TestSSHConnection:   c.testSSHConnection,

		ToggleHost:     c.toggleHost,
		RefreshHost:    c.refreshHost,
		FetchHost:      c.fetchHost,
		ReconnectHost:  c.reconnectHost,
		DisconnectHost: c.disconnectHost,
		UpgradeHost:    c.upgradeHost,
		SelectHostRepo: func(hostID, repoPath string) {
			c.selectHostTarget(hostID, repoPath, "")
		},
		SelectHostWorktree: c.selectHostTarget,
		ToggleHostGroup: func(hostID, name string) {
			c.change(func() {
				key := views.HostScopedKey(hostID, name)
				next := maps.Clone(c.vm.CollapsedGroups)
				if next == nil {
					next = make(map[string]bool, 1)
				}
				if next[key] {
					delete(next, key)
				} else {
					next[key] = true
				}
				c.vm.CollapsedGroups = next
				c.persistCollapseStateLocked()
				c.vm.SidebarRevision++
			})
		},
		ToggleHostRepoExpand: func(hostID, repoPath string) {
			c.change(func() {
				key := views.HostScopedKey(hostID, repoPath)
				next := maps.Clone(c.vm.ExpandedRepos)
				if next == nil {
					next = make(map[string]bool, 1)
				}
				next[key] = !next[key]
				c.vm.ExpandedRepos = next
				c.vm.SidebarRevision++
			})
		},
		FetchHostRepo:           c.fetchHostRepo,
		PullHostRepo:            c.pullHostRepo,
		BatchFetchHostGroup:     func(hostID, group string) { c.batchHost(hostID, group, "fetch") },
		OpenAddComputer:         c.openAddComputer,
		OpenEditComputer:        c.openEditComputer,
		CloseAddComputer:        c.closeAddComputer,
		PairPeerHost:            c.pairPeerHost,
		PairPeerHostWithRoots:   c.pairPeerHostWithRoots,
		SavePeerHost:            c.savePeerHost,
		ProbeSSHHost:            c.probeSSHHost,
		SubmitSSHConsent:        c.submitSSHConsent,
		ToggleRemoteServer:      c.toggleRemoteServer,
		TogglePeerRelay:         c.togglePeerRelay,
		RescanRemoteInterfaces:  c.rescanRemoteInterfaces,
		SaveRemoteServer:        c.saveRemoteServerConfig,
		GeneratePairingInvite:   c.generatePairingInvite,
		CancelPairingInvite:     c.cancelPairingInvite,
		RevokePairedClient:      c.revokePairedClient,
		RemoveRemoteHost:        c.removeRemoteHost,
		ToggleRemoteHostEnabled: c.toggleRemoteHostEnabled,
		CopyRemotePath: func(path string) {
			c.change(func() { c.toastLocked(views.ToastSuccess, "Copied remote path") })
		},
		CopyText: func(_, label string) {
			c.change(func() { c.toastLocked(views.ToastSuccess, "Copied "+cmp.Or(label, "text")) })
		},

		CheckForUpdates:             c.CheckForUpdates,
		OpenUpdateModal:             c.OpenUpdateModal,
		CloseUpdateModal:            c.CloseUpdateModal,
		StartUpdateDownload:         c.StartUpdateDownload,
		StartUpdateDownloadForOffer: c.StartUpdateDownloadForOffer,
		CancelUpdateDownload:        c.CancelUpdateDownload,
		RequestRestartToUpdate:      c.RequestRestartToUpdate,
		ConfirmRestartToUpdate:      c.ConfirmRestartToUpdate,
		WaitRestartToUpdate:         c.WaitRestartToUpdate,
		CancelRestartConfirm:        c.CancelRestartConfirm,
		RemindUpdateLater:           c.RemindUpdateLater,
		RemindUpdateLaterForOffer:   c.RemindUpdateLaterForOffer,
		SkipAvailableUpdate:         c.SkipAvailableUpdate,
		SkipAvailableUpdateForOffer: c.SkipAvailableUpdateForOffer,
		ClearSkippedUpdate:          c.ClearSkippedUpdate,
		SetUpdatePolicy:             c.SetUpdatePolicy,
		OpenUpdateReleasePage:       c.OpenUpdateReleasePage,
	}
}

func (c *Controller) setSystemAppearance(dark bool) {
	c.update(func() bool {
		c.systemDark = dark
		if c.vm.AppearanceMode != "system" || c.vm.DarkMode == dark {
			return false
		}
		c.vm.DarkMode = dark
		return true
	})
}

func selectedWorktreeDirty(repo model.RepoSummary, wtPath string) bool {
	if wtPath == "" || wtPath == repo.Path {
		return repo.StagedCount+repo.UnstagedCount+repo.UntrackedCount > 0
	}
	if wt := findWorktree(&repo, wtPath); wt != nil {
		return wt.IsDirty
	}
	return app.RepoDirty(repo)
}

func repoSummaryEqual(a, b model.RepoSummary) bool {
	return a.Branch == b.Branch &&
		a.Detached == b.Detached &&
		a.HeadSHA == b.HeadSHA &&
		a.StagedCount == b.StagedCount &&
		a.UnstagedCount == b.UnstagedCount &&
		a.UntrackedCount == b.UntrackedCount &&
		a.Ahead == b.Ahead &&
		a.Behind == b.Behind &&
		a.WorktreeCount == b.WorktreeCount &&
		a.LastError == b.LastError &&
		slices.Equal(a.Worktrees, b.Worktrees)
}

func operationStateEqual(a, b model.RepoOperationState) bool {
	return a.Kind == b.Kind &&
		a.InProgress == b.InProgress &&
		a.HasConflicts == b.HasConflicts &&
		a.CurrentSHA == b.CurrentSHA &&
		a.CurrentSubject == b.CurrentSubject &&
		a.HeadName == b.HeadName &&
		a.OntoSHA == b.OntoSHA &&
		a.OursLabel == b.OursLabel &&
		a.TheirsLabel == b.TheirsLabel &&
		slices.Equal(a.ConflictFiles, b.ConflictFiles)
}

func (c *Controller) OnWindowFocus() {
	c.update(func() bool {
		if c.vm.OnboardingOpen || c.globalScanning {
			return false
		}
		if c.vm.BusyMessage != "" {
			path := c.vm.SelectedRepoPath
			c.pendingFocus = &path
			return false
		}
		focusStartedAt := time.Now()
		c.refreshHostRepoSilentlyWithFocusLocked(c.selectedHostIDLocked(), c.vm.SelectedRepoPath, true, focusStartedAt)
		c.scanOnFocusLocked(focusStartedAt)
		return false
	})
}

func (c *Controller) onRepoChanged(path string) {
	c.update(func() bool {
		if c.watcher.IsSuppressed(path) {
			return false
		}
		c.refreshHostRepoSilentlyLocked(app.LocalHostID, path, false)
		return false
	})
}

func (c *Controller) refreshRepoSilentlyLocked(path string, fromFocus bool) {
	c.refreshHostRepoSilentlyLocked(c.selectedHostIDLocked(), path, fromFocus)
}

func (c *Controller) refreshHostRepoSilentlyLocked(hostID, path string, fromFocus bool) {
	c.refreshHostRepoSilentlyWithFocusLocked(hostID, path, fromFocus, time.Time{})
}

func (c *Controller) refreshHostRepoSilentlyWithFocusLocked(hostID, path string, fromFocus bool, focusStartedAt time.Time) {
	hostID = cmp.Or(hostID, app.LocalHostID)
	if path == "" || c.isRepoBusyLocked(hostID, path) || c.repoOnHostLocked(hostID, path) == nil {
		return
	}
	srKey := views.HostScopedKey(hostID, path)
	if state, running := c.silentRefreshes[srKey]; running {
		state.again = true
		if !fromFocus {
			state.forceReload = true
		}
		c.silentRefreshes[srKey] = state
		return
	}
	services := c.servicesForHost(hostID)
	if services == nil || services.Workspace == nil || services.Branch == nil {
		return
	}
	c.silentRefreshes[srKey] = silentRefreshState{forceReload: !fromFocus}
	ws, branchSvc := services.Workspace, services.Branch
	opTarget := path
	if c.selectedHostIDLocked() == hostID && path == c.vm.SelectedRepoPath && c.vm.SelectedWorktreePath != "" {
		opTarget = c.vm.SelectedWorktreePath
	}
	siblingPaths := make([]string, 0)
	if prevRepo := c.repoOnHostLocked(hostID, path); prevRepo != nil {
		for _, wt := range prevRepo.Worktrees {
			if wt.Path == "" || wt.Path == opTarget || wt.IsPrunable {
				continue
			}
			key := views.HostScopedKey(hostID, wt.Path)
			if wt.IsDirty || c.vm.RepoOperations[key] != model.OpNone || c.vm.RepoOperationSummaries[key].InProgress || c.vm.RepoOperationSummaries[key].HasConflicts {
				siblingPaths = append(siblingPaths, wt.Path)
			}
		}
	}
	c.startLocked(func() {
		var (
			refreshed     model.RepoSummary
			refreshErr    error
			operation     model.RepoOperationState
			operationErr  error
			siblingStates = make(map[string]model.RepoOperationState, len(siblingPaths))
			siblingMu     sync.Mutex
			reads         sync.WaitGroup
		)
		bgCtx := gitexec.WithBackground(c.ctx)
		refreshCtx := workspace.WithSharedScanCache(bgCtx)
		if fromFocus && hostID == app.LocalHostID && !focusStartedAt.IsZero() {
			refreshCtx = workspace.WithSameInstanceReuseSince(refreshCtx, focusStartedAt)
		}
		reads.Go(func() {
			refreshed, refreshErr = ws.RefreshRepo(refreshCtx, path)
		})
		reads.Go(func() {
			operation, operationErr = branchSvc.OperationState(bgCtx, opTarget)
		})
		for _, sibPath := range siblingPaths {
			p := sibPath
			reads.Go(func() {
				if st, err := branchSvc.OperationState(bgCtx, p); err == nil {
					siblingMu.Lock()
					siblingStates[p] = st
					siblingMu.Unlock()
				}
			})
		}
		reads.Wait()
		repos := ws.GetCached()
		c.update(func() bool {
			state := c.silentRefreshes[srKey]
			delete(c.silentRefreshes, srKey)
			if state.again {
				c.refreshHostRepoSilentlyLocked(hostID, path, !state.forceReload)
			}
			prevRepo := c.repoOnHostLocked(hostID, path)
			curSvcs := c.servicesForHost(hostID)
			if curSvcs == nil || ws != curSvcs.Workspace || prevRepo == nil {
				return false
			}
			isSelected := c.selectedHostIDLocked() == hostID && path == c.vm.SelectedRepoPath
			sameOpTarget := isSelected && (c.vm.SelectedWorktreePath == opTarget || (c.vm.SelectedWorktreePath == "" && opTarget == path))
			summaryUnchanged := refreshErr == nil && repoSummaryEqual(*prevRepo, refreshed)
			opKind := model.OpNone
			if operationErr == nil {
				opKind = operationBadgeKind(operation)
			}
			prevKind := c.vm.RepoOperation(hostID, opTarget)
			opUnchanged := operationErr != nil || (prevKind == opKind && (!sameOpTarget || operationStateEqual(c.vm.OperationState, operation)))
			prevSibRev := c.vm.SidebarRevision
			for sibPath, sibOp := range siblingStates {
				c.setHostRepoOperationStateLocked(hostID, sibPath, sibOp)
			}
			sibChanged := c.vm.SidebarRevision != prevSibRev
			if fromFocus && !state.forceReload && summaryUnchanged && opUnchanged {
				if !isSelected || (!selectedWorktreeDirty(refreshed, c.vm.SelectedWorktreePath) && len(c.vm.Changes) == 0) {
					return sibChanged
				}
				// A dirty worktree (or linked worktree with boolean IsDirty) may have edited or
				// added files without changing summary counts. Refresh only changes + active diff
				// while keeping branches, history, and CurrentDiff intact.
				c.syncHostReposLocked(hostID, repos)
				c.loadChangesLocked(true)
				return true
			}
			if operationErr == nil {
				c.setHostRepoOperationStateLocked(hostID, opTarget, operation)
			}
			c.invalidateWorktreeCacheLocked(hostID, path)
			c.syncHostReposLocked(hostID, repos)
			if isSelected {
				c.reloadTargetWithOptionsLocked(true)
				if c.vm.HealthModalOpen {
					c.loadHealthLocked()
				}
			}
			return true
		})
	})
}

func (c *Controller) scanOnFocusLocked(focusStartedAt time.Time) {
	if c.focusScanRunning || time.Since(c.lastFocusScan) < focusScanCooldown || c.vm.LastScanAt.IsZero() {
		return
	}
	c.focusScanRunning, c.lastFocusScan = true, time.Now()
	ws := c.services.Load().Workspace
	c.startLocked(func() {
		scanCtx := workspace.WithSharedScanCache(gitexec.WithBackground(c.ctx))
		if !focusStartedAt.IsZero() {
			scanCtx = workspace.WithSameInstanceReuseSince(scanCtx, focusStartedAt)
		}
		_, err := ws.ScanAll(scanCtx)
		var repos []model.RepoSummary
		if err == nil {
			repos = ws.GetCached()
		}
		c.update(func() bool {
			c.focusScanRunning = false
			if err != nil || ws != c.services.Load().Workspace {
				return false
			}
			prevByPath := make(map[string]model.RepoSummary, len(c.repos))
			for _, repo := range c.repos {
				prevByPath[repo.Path] = repo
			}
			c.vm.LastScanAt = time.Now()
			c.keepRepoCache = false
			c.syncReposLocked(repos)
			currByPath := make(map[string]model.RepoSummary, len(c.repos))
			for _, repo := range c.repos {
				currByPath[repo.Path] = repo
			}
			for path, prev := range prevByPath {
				if curr, ok := currByPath[path]; !ok || !repoSummaryEqual(prev, curr) {
					c.invalidateWorktreeCacheLocked(app.LocalHostID, path)
				}
			}
			for path := range currByPath {
				if _, ok := prevByPath[path]; !ok {
					c.invalidateWorktreeCacheLocked(app.LocalHostID, path)
				}
			}
			return true
		})
	})
}

func (c *Controller) refresh(all bool) {
	c.update(func() bool { return c.refreshLocked(all) })
}

func (c *Controller) refreshLocked(all bool) bool {
	path := c.vm.SelectedRepoPath
	hostID := c.selectedHostIDLocked()
	if c.vm.OnboardingOpen {
		return false
	}
	if all {
		if c.globalBusy != "" || c.vm.BatchRunning || len(c.repoOps) > 0 {
			return false
		}
	} else {
		if path == "" || c.isRepoBusyLocked(hostID, path) {
			return false
		}
	}
	targetHostID := hostID
	if all {
		targetHostID = app.LocalHostID
	}
	targetSvcs := c.servicesForHost(targetHostID)
	if targetSvcs == nil || targetSvcs.Workspace == nil {
		return false
	}
	var opKey string
	var op *repoOpState
	if all {
		c.globalScanning = true
		c.globalBusy = "Scanning repositories…"
		c.invalidateWorktreeCacheLocked("", "")
	} else {
		opKey = views.HostScopedKey(targetHostID, path)
		op = &repoOpState{message: "Refreshing repository…", scanning: true}
		c.repoOps[opKey] = op
		c.invalidateWorktreeCacheLocked(targetHostID, path)
	}
	c.syncSelectedBusyLocked()
	ws := targetSvcs.Workspace
	if all && c.remoteMgr != nil {
		for _, snap := range c.hostSnapshots {
			if snap.IsLocal || snap.Status != app.HostOnline {
				continue
			}
			rid := snap.Meta.ID
			c.startLocked(func() { _, _ = c.remoteMgr.RefreshHost(c.ctx, rid) })
		}
	}
	var prevActiveLocal map[string]bool
	if all {
		prevActiveLocal = make(map[string]bool, len(c.vm.RepoOperations)+len(c.vm.RepoOperationSummaries))
		for k, v := range c.vm.RepoOperations {
			if v == model.OpNone {
				continue
			}
			if rk := app.ParseRepoKey(k); rk.HostID == app.LocalHostID {
				prevActiveLocal[rk.Path] = true
			}
		}
		for k, sum := range c.vm.RepoOperationSummaries {
			if !sum.InProgress && !sum.HasConflicts && sum.Kind == model.OpNone {
				continue
			}
			if rk := app.ParseRepoKey(k); rk.HostID == app.LocalHostID {
				prevActiveLocal[rk.Path] = true
			}
		}
	}
	c.startLocked(func() {
		var err error
		var operations map[string]model.RepoOperationKind
		var opStates map[string]model.RepoOperationState
		var scannedPaths map[string]bool
		var existingPaths map[string]bool
		if all {
			var repos []model.RepoSummary
			repos, err = ws.ScanAll(c.ctx)
			if err == nil {
				operations = c.scanRepoOperations(repos)
				if operations == nil {
					operations = make(map[string]model.RepoOperationKind)
				}
				scannedPaths = make(map[string]bool, len(repos))
				existingPaths = make(map[string]bool, len(repos))
				type linkedScan struct {
					path          string
					needFullState bool
				}
				var linkedWTs []linkedScan
				for _, r := range repos {
					if r.Path != "" {
						scannedPaths[r.Path] = true
						existingPaths[r.Path] = true
					}
					for _, wt := range r.Worktrees {
						if wt.Path == "" || wt.IsPrunable {
							continue
						}
						existingPaths[wt.Path] = true
						if wt.Path != r.Path {
							linkedWTs = append(linkedWTs, linkedScan{
								path:          wt.Path,
								needFullState: wt.IsDirty || prevActiveLocal[wt.Path],
							})
						}
					}
				}
				if services := c.services.Load(); services != nil && services.Branch != nil {
					opStates = make(map[string]model.RepoOperationState, len(operations))
					// Scan non-prunable linked worktrees: use full OperationState for dirty or previously
					// conflicted/active linked worktrees (catches !InProgress && HasConflicts stash/autostash
					// conflicts!), and zero-subprocess InProgressOperation for clean ones.
					if len(linkedWTs) > 0 {
						var wtMu sync.Mutex
						var wtWG sync.WaitGroup
						for _, item := range linkedWTs {
							it := item
							wtWG.Go(func() {
								var wtState model.RepoOperationState
								var wtErr error
								if it.needFullState {
									wtState, wtErr = services.Branch.OperationState(c.ctx, it.path)
								} else {
									wtState, wtErr = services.Branch.InProgressOperation(c.ctx, it.path)
								}
								if wtErr != nil {
									return
								}
								kind := operationBadgeKind(wtState)
								wtMu.Lock()
								scannedPaths[it.path] = true
								if kind != model.OpNone {
									operations[it.path] = kind
									if it.needFullState {
										opStates[it.path] = wtState
									}
								}
								wtMu.Unlock()
							})
						}
						wtWG.Wait()
					}
					if len(operations) > 0 {
						var pendingPaths []string
						for opPath, kind := range operations {
							if kind == model.OpNone {
								continue
							}
							if _, already := opStates[opPath]; already {
								continue
							}
							pendingPaths = append(pendingPaths, opPath)
						}
						var mu sync.Mutex
						var wg sync.WaitGroup
						for _, opPath := range pendingPaths {
							p := opPath
							wg.Go(func() {
								if st, stErr := services.Branch.OperationState(c.ctx, p); stErr == nil {
									mu.Lock()
									opStates[p] = st
									mu.Unlock()
								}
							})
						}
						wg.Wait()
					}
				}
			}
		} else {
			_, err = ws.RefreshRepo(c.ctx, path)
		}
		cached := ws.GetCached()
		c.change(func() {
			if all {
				c.globalScanning = false
				c.globalBusy = ""
			} else if c.repoOps[opKey] == op {
				delete(c.repoOps, opKey)
			}
			c.vm.LastScanAt = time.Now()
			c.syncSelectedBusyLocked()
			if all {
				c.invalidateWorktreeCacheLocked("", "")
			} else {
				c.invalidateWorktreeCacheLocked(targetHostID, path)
			}
			curSvcs := c.servicesForHost(targetHostID)
			sameWS := curSvcs != nil && ws == curSvcs.Workspace
			if all && err == nil && sameWS {
				c.keepRepoCache = false
			}
			if operations != nil {
				// Preserve remote host RepoOperations and any existing unscanned local worktree operations.
				nextOps := make(map[string]model.RepoOperationKind, len(operations))
				for k, v := range c.vm.RepoOperations {
					rk := app.ParseRepoKey(k)
					if rk.HostID != app.LocalHostID {
						nextOps[k] = v
					} else if existingPaths != nil && existingPaths[rk.Path] && !scannedPaths[rk.Path] {
						nextOps[k] = v
					}
				}
				for k, v := range operations {
					if v != model.OpNone {
						nextOps[k] = v
					}
				}
				c.vm.RepoOperations = nextOps
				c.reconcileHostOperationSummariesLocked(app.LocalHostID, operations, scannedPaths, existingPaths)
				for opPath, st := range opStates {
					c.setHostRepoOperationStateLocked(app.LocalHostID, opPath, st)
				}
				c.opsVersion++
				c.syncLocalHostStateLocked(false, false, true)
			}
			if sameWS {
				c.syncHostReposLocked(targetHostID, cached)
			} else if targetHostID == app.LocalHostID {
				c.watcher.Resume()
			}
			c.showErrorLocked(err)
			if c.vm.SelectedRepoPath != "" && (all || (c.selectedHostIDLocked() == targetHostID && c.vm.SelectedRepoPath == path)) {
				c.reloadTargetLocked()
				if c.vm.HealthModalOpen {
					c.loadHealthLocked()
				}
			}
			if c.pendingRescan && c.refreshLocked(true) {
				c.pendingRescan = false
			}
		})
	})
	return true
}

func (c *Controller) refreshAfterFocusLocked(refreshed []string) {
	if c.pendingRescan {
		if c.refreshLocked(true) {
			c.pendingRescan = false
			c.pendingFocus = nil
		}
		return
	}
	if focus := c.pendingFocus; focus != nil {
		path := *focus
		if !c.isRepoBusyLocked(c.selectedHostIDLocked(), path) {
			c.pendingFocus = nil
			focusStartedAt := time.Now()
			if path == c.vm.SelectedRepoPath && !slices.Contains(refreshed, path) {
				c.refreshHostRepoSilentlyWithFocusLocked(c.selectedHostIDLocked(), path, true, focusStartedAt)
			}
			c.scanOnFocusLocked(focusStartedAt)
		}
	}
}

func (c *Controller) selectTarget(repoPath, worktreePath string) {
	c.selectHostTarget("", repoPath, worktreePath)
}

func (c *Controller) selectHostTarget(hostID, repoPath, worktreePath string) {
	c.update(func() bool {
		explicitHost := hostID != ""
		if !explicitHost {
			hostID = c.selectedHostIDLocked()
		}
		repo := c.repoOnHostLocked(hostID, repoPath)
		if repo == nil && !explicitHost {
			// Fallback: search other hosts only when caller didn't specify hostID (e.g. batch report jump).
			for _, snap := range c.hostSnapshots {
				if c.isHostDisabledLocked(snap) {
					continue
				}
				if r := c.repoOnHostLocked(snap.Meta.ID, repoPath); r != nil {
					hostID = snap.Meta.ID
					repo = r
					break
				}
			}
		}
		if repo == nil {
			return false
		}
		if worktreePath == "" {
			worktreePath = repo.Path
		}
		if worktreePath != repo.Path && findWorktree(repo, worktreePath) == nil {
			return false
		}
		if c.selectedHostIDLocked() == hostID && c.vm.SelectedRepoPath == repo.Path && c.vm.SelectedWorktreePath == worktreePath {
			return false
		}
		c.setHostTargetLocked(hostID, repo, worktreePath)
		return true
	})
}

func (c *Controller) setTargetLocked(repo *model.RepoSummary, worktreePath string) {
	c.setHostTargetLocked(c.selectedHostIDLocked(), repo, worktreePath)
}

func (c *Controller) setHostTargetLocked(hostID string, repo *model.RepoSummary, worktreePath string) {
	hostID = cmp.Or(hostID, app.LocalHostID)
	c.stopCommitSearchTimerLocked()
	c.stopPrefetchLocked()
	c.tagsRequest.stop()
	c.vm.TagsLoading = false
	c.changesSkipped = false
	c.tagDetailRequest.stop()
	c.resetRepoFeaturesLocked()
	c.vm.SelectedHostID = hostID
	c.vm.SelectedRepo, c.vm.SelectedWorktreePath = repo, worktreePath
	c.vm.SelectedRepoPath, c.vm.SelectedWorktree = "", nil
	if repo != nil {
		c.vm.SelectedRepoPath, c.vm.SelectedWorktree = repo.Path, findWorktree(repo, worktreePath)
	}
	c.syncSelectedBusyLocked()
	c.vm.Changes = nil
	c.vm.StagedChangeCount = 0
	c.vm.ChangesRevision++
	c.setCommitDraftLocked("", "")
	c.vm.Amend = false
	c.clearDiscardLocked()
	c.closeHealthLocked()
	c.closeWorktreeLocked()
	c.conflictCheckRequest.stop()
	c.vm.ActionDialog = nil
	c.closeStashLocked()
	c.vm.Stashes = nil
	c.vm.Branches, c.vm.Tags, c.vm.OperationState = nil, nil, model.RepoOperationState{}
	c.vm.RefsRevision++
	c.vm.RebaseStep, c.vm.RebaseTotal = 0, 0
	c.setFileFilterLocked("")
	c.vm.CommitFileFilter, c.vm.CommitSearch = "", ""
	c.clearHistoryLocked()
	hydratedCommit := c.hydrateTargetLocked()
	c.reloadTargetWithFlagsLocked(false, true, hydratedCommit)
}

func (c *Controller) reloadTargetLocked() {
	c.reloadTargetWithFlagsLocked(false, true, false)
}

func (c *Controller) reloadTargetWithOptionsLocked(keepDiff bool) {
	c.reloadTargetWithFlagsLocked(keepDiff, true, false)
}

func (c *Controller) reloadTargetWithFlagsLocked(keepDiff, skipCleanChanges, keepHydratedCommit bool) {
	c.stopPrefetchLocked()
	c.changesRequest.stop()
	if !keepHydratedCommit {
		c.diffRequest.stop()
		if !keepDiff {
			c.vm.CurrentDiff, c.vm.DiffLoading, c.vm.DiffEnhancing = nil, false, false
		} else {
			c.vm.DiffLoading, c.vm.DiffEnhancing = false, false
		}
	}
	c.loadBranchStateLocked()
	c.loadTagsLocked()
	c.loadRepoFeaturesLocked()
	if c.vm.SelectedWorktreePath == "" {
		return
	}
	if skipCleanChanges && c.vm.MiddleTab == views.TabHistory && c.vm.SelectedRepo != nil &&
		!selectedWorktreeDirty(*c.vm.SelectedRepo, c.vm.SelectedWorktreePath) && len(c.vm.Changes) == 0 {
		c.changesSkipped = true
	} else {
		c.loadChangesLocked(keepDiff)
	}
	if c.vm.MiddleTab == views.TabHistory {
		c.loadHistoryLocked(true, "")
		if !keepHydratedCommit && c.vm.SelectedStash == nil {
			if c.vm.CompareCommitHash != "" {
				c.loadCompareLocked(c.vm.SelectedFilePath)
			} else {
				c.reloadDiffWithOptionsLocked(c.vm.CommitFiles, keepDiff)
			}
		}
	}
}

func (c *Controller) reloadChangesOnlyLocked() {
	c.stopPrefetchLocked()
	c.changesRequest.stop()
	c.diffRequest.stop()
	c.vm.CurrentDiff, c.vm.DiffLoading, c.vm.DiffEnhancing = nil, false, false
	if c.vm.SelectedWorktreePath == "" {
		return
	}
	c.loadChangesLocked(false)
}

func (c *Controller) loadChangesLocked(keepDiff bool) {
	c.changesSkipped = false
	target := c.vm.SelectedWorktreePath
	svcs := c.activeServicesLocked()
	if svcs == nil || svcs.Diff == nil {
		return
	}
	speculative := c.vm.MiddleTab == views.TabChanges && c.vm.SelectedStash == nil && c.vm.SelectedFilePath != ""
	specPath, specStaged := c.vm.SelectedFilePath, c.vm.SelectedFileStaged
	var specGen uint64
	if speculative {
		c.loadDiffWithOptionsLocked(keepDiff)
		specGen = c.diffRequest.generation
	}
	loadLocked(c, &c.changesRequest, func(ctx context.Context) ([]model.FileChange, error) {
		return svcs.Diff.ListChanges(ctx, target)
	}, func(changes []model.FileChange, err error) {
		c.vm.Changes = changes
		c.updateStagedChangeCountLocked()
		c.vm.ChangesRevision++
		if err == nil {
			c.cacheTargetLocked().Changes = changes
		}
		c.showErrorLocked(err)
		if c.vm.MiddleTab == views.TabChanges && c.vm.SelectedStash == nil {
			c.reloadDiffAfterListLocked(changes, keepDiff, speculative, specPath, specStaged, specGen)
		}
	})
}

func (c *Controller) setTab(tab views.MiddleTab) {
	c.update(func() bool {
		if tab == c.vm.MiddleTab {
			if c.vm.SelectedStash == nil {
				return false
			}
			c.finishStashPreviewLocked()
			return true
		}
		if tab > views.TabHistory {
			return false
		}
		c.stopPrefetchLocked()
		c.vm.MiddleTab = tab
		c.setFileFilterLocked("")
		c.clearDiscardLocked()
		c.closeStashLocked()
		c.clearHistoryLocked()
		if tab == views.TabHistory && c.vm.SelectedWorktreePath != "" {
			if !c.applyCachedHistoryLocked("") {
				c.loadHistoryLocked(true, "")
			}
		} else if tab == views.TabChanges && c.changesSkipped && c.vm.SelectedWorktreePath != "" {
			c.loadChangesLocked(false)
		}
		return true
	})
}

func (c *Controller) stopCommitSearchTimerLocked() {
	if c.commitSearchTimer != nil {
		c.commitSearchTimer.Stop()
		c.commitSearchTimer = nil
	}
}

func (c *Controller) clearHistoryLocked() {
	c.stopCommitSearchTimerLocked()
	c.stopPrefetchLocked()
	c.cancelRefLocked()
	c.clearCompareLocked()
	c.vm.HighlightedRef, c.vm.CompareLabelA, c.vm.CompareRefA, c.vm.ScrollToCommitHash = "", "", "", ""
	c.historyRequest.stop()
	c.commitFilesRequest.stop()
	c.commitDetailRequest.stop()
	c.setHistoryPageLocked(historyPage{})
	c.vm.SelectedCommitHash, c.vm.SelectedCommitDetail, c.vm.CommitFiles = "", nil, nil
	c.vm.CommitFilesLoading = false
	if c.vm.SelectedStash == nil {
		c.clearDiffLocked()
	}
}

func setInput(text *string, acknowledged *uint64, value string, edit []uint64) bool {
	if len(edit) != 0 {
		*acknowledged = edit[0]
	}
	changed := *text != value
	*text = value
	return changed
}

func (c *Controller) setCommitSearch(query string, edit ...uint64) {
	c.update(func() bool {
		changed := setInput(&c.vm.CommitSearch, &c.vm.InputEdits.CommitSearch, query, edit)
		if changed {
			c.stopCommitSearchTimerLocked()
			c.stopPrefetchLocked()
			if c.vm.MiddleTab == views.TabHistory && c.vm.SelectedWorktreePath != "" {
				if strings.TrimSpace(c.vm.CommitSearch) == "" {
					c.reloadHistoryForSearchLocked()
				} else {
					var timer *time.Timer
					timer = time.AfterFunc(commitSearchDebounce, func() {
						c.update(func() bool {
							if c.commitSearchTimer != timer {
								return false
							}
							c.commitSearchTimer = nil
							if c.vm.MiddleTab != views.TabHistory || c.vm.SelectedWorktreePath == "" {
								return false
							}
							c.reloadHistoryForSearchLocked()
							return true
						})
					})
					c.commitSearchTimer = timer
				}
			}
		}
		return changed || len(edit) != 0
	})
}

func (c *Controller) reloadHistoryForSearchLocked() {
	if c.vm.MiddleTab != views.TabHistory || c.vm.SelectedWorktreePath == "" {
		return
	}
	c.cancelRefLocked()
	c.clearCompareLocked()
	c.vm.HighlightedRef, c.vm.ScrollToCommitHash = "", ""
	if strings.TrimSpace(c.vm.CommitSearch) == "" && c.vm.CommitFileFilter == "" {
		if page, ok := c.cachedHistoryPageLocked(); ok {
			c.historyRequest.stop()
			c.setHistoryPageLocked(page)
			c.reconcileHistorySelectionLocked(page.Commits)
			return
		}
	}
	c.loadHistoryLocked(true, "")
}

func (c *Controller) reconcileHistorySelectionLocked(commits []model.CommitItem) {
	if c.vm.CompareCommitHash != "" || c.vm.SelectedStash != nil || c.refRequest.cancel != nil {
		return
	}
	if c.vm.SelectedCommitHash != "" && commitIndex(commits, c.vm.SelectedCommitHash) < 0 {
		c.commitFilesRequest.stop()
		c.commitDetailRequest.stop()
		c.vm.SelectedCommitHash, c.vm.SelectedCommitDetail, c.vm.CommitFiles = "", nil, nil
		c.vm.CommitFilesLoading = false
		c.clearDiffLocked()
	}
	if c.vm.SelectedCommitHash == "" && len(commits) > 0 {
		c.selectDefaultHistoryCommitLocked(commits)
	}
}

func (c *Controller) headInfoLocked() (head, headRef string) {
	if repo := c.vm.SelectedRepo; repo != nil {
		head = repo.HeadSHA
		if repo.Branch != "" && !repo.Detached {
			headRef = "refs/heads/" + repo.Branch
		}
	}
	if wt := c.vm.SelectedWorktree; wt != nil {
		head = wt.HeadSHA
		headRef = ""
		if wt.Branch != "" && !wt.IsDetached {
			headRef = "refs/heads/" + wt.Branch
		}
	}
	return head, headRef
}

func decoratedHeadInfo(commits []model.CommitItem) (head, headRef string, ok bool) {
	for i := range commits {
		commit := &commits[i]
		isHead := commit.Graph != nil && commit.Graph.IsHead
		var branchRef string
		for _, ref := range commit.Refs {
			if ref == "HEAD" {
				isHead = true
			} else if branchName, found := strings.CutPrefix(ref, "HEAD -> "); found {
				isHead = true
				branchRef = "refs/heads/" + branchName
			}
		}
		if isHead {
			return commit.Hash, branchRef, true
		}
	}
	return "", "", false
}

func (c *Controller) selectDefaultHistoryCommitLocked(commits []model.CommitItem) {
	if len(commits) == 0 {
		return
	}
	head, headRef, hasDecoratedHead := decoratedHeadInfo(commits)
	if !hasDecoratedHead {
		head, headRef = c.headInfoLocked()
	}
	if c.vm.HighlightedRef == "" {
		c.vm.HighlightedRef = headRef
		c.highlightCurrentBranchLocked()
	}
	selected := head
	if commitIndex(commits, selected) < 0 {
		selected = commits[0].Hash
	}
	anchor := revision{hash: selected, label: shortCommit(selected)}
	if selected == head && c.vm.HighlightedRef != "" {
		anchor.ref = c.vm.HighlightedRef
		anchor.label = strings.TrimPrefix(anchor.ref, "refs/heads/")
	}
	c.setAnchorLocked(anchor, true)
	c.centerCommitLocked(selected)
}

func (c *Controller) loadMoreCommits() {
	c.update(func() bool {
		if c.vm.MiddleTab != views.TabHistory || !c.vm.HasMoreCommits || c.historyRequest.cancel != nil {
			return false
		}
		c.loadHistoryLocked(false, "")
		return true
	})
}

func (c *Controller) loadHistoryLocked(reset bool, tip string) {
	c.stopPrefetchLocked()
	path := c.vm.SelectedWorktreePath
	query := history.CommitQuery{
		Limit: commitPageSize + 1, Search: strings.TrimSpace(c.vm.CommitSearch),
		AllBranches: true, SortOrder: c.vm.HistorySortOrder,
		FilePath: c.vm.CommitFileFilter,
	}
	head, headRef := c.headInfoLocked()
	if reset && tip == "" && c.vm.SelectedCommitHash == "" && c.vm.HighlightedRef == "" &&
		c.vm.CompareCommitHash == "" && c.vm.SelectedStash == nil && c.refRequest.cancel == nil {
		c.vm.HighlightedRef = headRef
		c.highlightCurrentBranchLocked()
	}
	if qualifier, term, ok := strings.Cut(query.Search, ":"); ok {
		switch qualifier {
		case "author":
			query.Author, query.Search = strings.TrimSpace(term), ""
		case "path":
			if query.FilePath == "" {
				query.FilePath = strings.TrimSpace(term)
			}
			query.Search = ""
		}
	}
	var previous []model.CommitItem
	if !reset {
		previous = c.vm.Commits
	}
	filtered := query.Filtered()
	cacheable := reset && !filtered
	svcs := c.activeServicesLocked()
	if svcs == nil || svcs.History == nil {
		return
	}
	loadLocked(c, &c.historyRequest, func(ctx context.Context) (historyPage, error) {
		commits := slices.Clone(previous)
		pages := 1
		if tip != "" {
			pages = 4
		}
		var hasMore bool
		fetchedPages := 0
		for range pages {
			query.Skip = len(commits)
			items, err := svcs.History.ListCommits(ctx, path, query)
			if err != nil {
				return historyPage{}, err
			}
			fetchedPages++
			page := items[:min(len(items), commitPageSize)]
			commits = append(commits, page...)
			hasMore = len(items) > commitPageSize
			if !hasMore || commitIndex(page, tip) >= 0 {
				break
			}
		}
		var maxLanes int
		// The lookahead item isn't visible yet and cannot anchor a filtered edge.
		reusedGraph := !filtered && len(previous) == 0 && fetchedPages == 1
		_, _, hasDecoratedHead := decoratedHeadInfo(commits)
		graphHead := head
		if hasDecoratedHead {
			graphHead = ""
		}
		if reusedGraph {
			for i := range commits {
				g := commits[i].Graph
				if g == nil {
					reusedGraph = false
					break
				}
				if graphHead != "" && commits[i].Hash == graphHead {
					g.IsHead = true
				}
				if g.ActiveLanes > maxLanes {
					maxLanes = g.ActiveLanes
				}
			}
		}
		if filtered {
			maxLanes = history.BuildGraphFiltered(commits, graphHead)
		} else if !reusedGraph {
			maxLanes = history.BuildGraph(commits, graphHead)
		}
		return historyPage{Commits: commits, HasMore: hasMore, MaxLanes: maxLanes}, nil
	}, func(page historyPage, err error) {
		if err != nil {
			c.vm.HasMoreCommits = false
			c.showErrorLocked(err)
			return
		}
		c.setHistoryPageLocked(page)
		if cacheable && len(page.Commits) <= commitPageSize {
			entry := c.cacheTargetLocked()
			if entry.History == nil {
				entry.History = make(map[model.CommitSortOrder]historyPage)
			}
			entry.History[query.SortOrder] = page
		}
		if reset && tip == "" {
			c.reconcileHistorySelectionLocked(page.Commits)
			return
		}
		if c.vm.SelectedCommitHash == "" && c.vm.CompareCommitHash == "" && c.vm.SelectedStash == nil &&
			c.refRequest.cancel == nil && len(page.Commits) > 0 {
			c.selectDefaultHistoryCommitLocked(page.Commits)
			return
		}
		if tip == "" || (tip != c.vm.SelectedCommitHash && tip != c.vm.CompareCommitHash) {
			return
		}
		if commitIndex(page.Commits, tip) >= 0 {
			c.centerCommitLocked(tip)
		} else {
			c.toastLocked(views.ToastInfo, "Commit outside current log window — showing details")
		}
	})
}

func (c *Controller) setHistorySortOrder(order model.CommitSortOrder) {
	c.update(func() bool {
		if (order != model.SortByDate && order != model.SortByTopo) || order == c.vm.HistorySortOrder {
			return false
		}
		uiConfig := c.vm.Config.UI
		uiConfig.HistorySort = string(order)
		c.changeUILocked(uiConfig)
		return true
	})
}

func (c *Controller) restartHistoryLocked() {
	if c.vm.MiddleTab == views.TabHistory {
		c.clearHistoryLocked()
		if c.vm.SelectedWorktreePath != "" {
			c.loadHistoryLocked(true, "")
		}
	}
}

func hasFile(files []model.FileChange, path string, staged bool) bool {
	return slices.ContainsFunc(files, func(file model.FileChange) bool {
		return file.Path == path && file.Staged == staged
	})
}

func (c *Controller) selectFile(path string, staged, fromHistory bool) {
	c.update(func() bool {
		if fromHistory != (c.vm.MiddleTab == views.TabHistory || c.vm.SelectedStash != nil) {
			return false
		}
		files := c.vm.Changes
		if c.vm.SelectedStash != nil {
			files = c.vm.StashFiles
		} else if c.vm.MiddleTab == views.TabHistory {
			if c.vm.CompareCommitHash != "" {
				return false
			}
			files = c.vm.CommitFiles
		}
		sameFile := c.vm.SelectedFilePath == path && c.vm.SelectedFileStaged == staged && !c.vm.HasMultiChangeSelection() && c.vm.SelectedFolderPath == ""
		if !hasFile(files, path, staged) || (sameFile && (c.vm.DiffLoading || c.vm.CurrentDiff != nil)) {
			return false
		}
		hadMulti := c.vm.HasMultiChangeSelection()
		c.resetTableOptionsLocked()
		c.vm.SelectedFilePath, c.vm.SelectedFileStaged = path, staged
		c.vm.SelectedFolderPath, c.vm.SelectedFolderStaged = "", false
		c.vm.SelectedChangeFiles, c.vm.SelectedChangeFolders, c.vm.SelectedChangeStaged = nil, nil, false
		if hadMulti {
			c.vm.ChangesRevision++
		}
		c.diffForced = false
		c.loadDiffLocked()
		return true
	})
}

func (c *Controller) selectFolder(dir string, staged bool) {
	dir = strings.TrimSuffix(dir, "/")
	c.update(func() bool {
		if c.vm.MiddleTab != views.TabChanges || c.vm.SelectedStash != nil || dir == "" || !c.vm.HasFolderChanges(dir, staged) {
			return false
		}
		if c.vm.SelectedFolderPath == dir && c.vm.SelectedFolderStaged == staged && c.vm.SelectedFilePath == "" && !c.vm.HasMultiChangeSelection() {
			return false
		}
		c.clearDiffLocked()
		c.vm.SelectedFolderPath, c.vm.SelectedFolderStaged = dir, staged
		return true
	})
}

func (c *Controller) setChangeSelection(files, folders []string, staged bool, leadFile string) {
	c.update(func() bool {
		if c.vm.MiddleTab != views.TabChanges || c.vm.SelectedStash != nil {
			return false
		}
		validFiles, validFolders := c.filterChangeSelectionLocked(c.vm.Changes, files, folders, staged)
		if len(validFiles) == 0 && len(validFolders) == 0 {
			if !c.vm.HasChangeSelection() && c.vm.CurrentDiff == nil {
				return false
			}
			c.clearDiffLocked()
			return true
		}
		if len(validFiles) == 1 && len(validFolders) == 0 {
			path := validFiles[0]
			same := c.vm.SelectedFilePath == path && c.vm.SelectedFileStaged == staged && !c.vm.HasMultiChangeSelection() && c.vm.SelectedFolderPath == ""
			if same && (c.vm.DiffLoading || c.vm.CurrentDiff != nil) {
				return false
			}
			hadMulti := c.vm.HasMultiChangeSelection()
			c.resetTableOptionsLocked()
			c.vm.SelectedFilePath, c.vm.SelectedFileStaged = path, staged
			c.vm.SelectedFolderPath, c.vm.SelectedFolderStaged = "", false
			c.vm.SelectedChangeFiles, c.vm.SelectedChangeFolders, c.vm.SelectedChangeStaged = nil, nil, false
			if hadMulti {
				c.vm.ChangesRevision++
			}
			c.diffForced = false
			c.loadDiffLocked()
			return true
		}
		if len(validFiles) == 0 && len(validFolders) == 1 {
			dir := validFolders[0]
			if c.vm.SelectedFolderPath == dir && c.vm.SelectedFolderStaged == staged && c.vm.SelectedFilePath == "" && !c.vm.HasMultiChangeSelection() {
				return false
			}
			c.clearDiffLocked()
			c.vm.SelectedFolderPath, c.vm.SelectedFolderStaged = dir, staged
			return true
		}
		if leadFile != "" && !slices.Contains(validFiles, leadFile) {
			leadFile = ""
		}
		prevFile, prevStaged := c.vm.SelectedFilePath, c.vm.SelectedFileStaged
		c.vm.SelectedChangeFiles, c.vm.SelectedChangeFolders, c.vm.SelectedChangeStaged = validFiles, validFolders, staged
		c.vm.SelectedFolderPath, c.vm.SelectedFolderStaged = "", false
		c.vm.ChangesRevision++
		if leadFile == "" {
			c.diffRequest.stop()
			c.vm.SelectedFilePath, c.vm.SelectedFileStaged = "", false
			c.vm.CurrentDiff, c.vm.DiffLoading, c.vm.DiffEnhancing, c.diffForced = nil, false, false, false
			c.resetTableOptionsLocked()
		} else if leadFile != prevFile || staged != prevStaged || (c.vm.CurrentDiff == nil && !c.vm.DiffLoading) {
			c.resetTableOptionsLocked()
			c.vm.SelectedFilePath, c.vm.SelectedFileStaged = leadFile, staged
			c.diffForced = false
			c.loadDiffLocked()
		}
		return true
	})
}

func isConflictedChange(f model.FileChange, conflicts map[string]struct{}) bool {
	if _, ok := conflicts[f.Path]; ok {
		return true
	}
	return strings.Contains(f.Status, "U") || f.Status == "AA" || f.Status == "DD"
}

func (c *Controller) conflictSetLocked() map[string]struct{} {
	if len(c.vm.OperationState.ConflictFiles) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(c.vm.OperationState.ConflictFiles))
	for _, p := range c.vm.OperationState.ConflictFiles {
		set[p] = struct{}{}
	}
	return set
}

func (c *Controller) updateStagedChangeCountLocked() {
	n := 0
	conflicts := c.conflictSetLocked()
	for _, f := range c.vm.Changes {
		if f.Staged && !isConflictedChange(f, conflicts) {
			n++
		}
	}
	c.vm.StagedChangeCount = n
}

func (c *Controller) filterChangeSelectionLocked(changes []model.FileChange, files, folders []string, staged bool) (validFiles, validFolders []string) {
	if len(files) == 0 && len(folders) == 0 {
		return nil, nil
	}
	conflicts := c.conflictSetLocked()
	var validFileSet map[string]bool
	if len(files) > 0 {
		validFileSet = make(map[string]bool, len(changes))
	}
	var validFolderSet map[string]bool
	if len(folders) > 0 {
		validFolderSet = make(map[string]bool)
	}
	for _, f := range changes {
		if f.Staged != staged || isConflictedChange(f, conflicts) {
			continue
		}
		if validFileSet != nil {
			validFileSet[f.Path] = true
		}
		if validFolderSet != nil {
			for i := 0; i < len(f.Path); i++ {
				if f.Path[i] == '/' && i > 0 {
					validFolderSet[f.Path[:i]] = true
				}
			}
		}
	}
	for _, p := range files {
		if p != "" && validFileSet[p] {
			delete(validFileSet, p)
			validFiles = append(validFiles, p)
		}
	}
	for _, dir := range folders {
		dir = strings.TrimSuffix(dir, "/")
		if dir != "" && validFolderSet[dir] {
			delete(validFolderSet, dir)
			validFolders = append(validFolders, dir)
		}
	}
	return validFiles, validFolders
}

func (c *Controller) clearDiffLocked() {
	hadMulti := c.vm.HasMultiChangeSelection()
	c.stopPrefetchLocked()
	c.diffRequest.stop()
	c.vm.SelectedFilePath, c.vm.SelectedFileStaged = "", false
	c.vm.SelectedFolderPath, c.vm.SelectedFolderStaged = "", false
	c.vm.SelectedChangeFiles, c.vm.SelectedChangeFolders, c.vm.SelectedChangeStaged = nil, nil, false
	if hadMulti {
		c.vm.ChangesRevision++
	}
	c.vm.CurrentDiff, c.vm.DiffLoading, c.vm.DiffEnhancing, c.diffForced = nil, false, false, false
	c.resetTableOptionsLocked()
}

func (c *Controller) reloadDiffLocked(files []model.FileChange) {
	c.reloadDiffWithOptionsLocked(files, false)
}

func (c *Controller) reloadDiffWithOptionsLocked(files []model.FileChange, keepDiff bool) {
	c.reloadDiffAfterListLocked(files, keepDiff, false, "", false, 0)
}

func (c *Controller) reloadDiffAfterListLocked(files []model.FileChange, keepDiff, speculative bool, specPath string, specStaged bool, specGen uint64) {
	specValid := func(path string, staged bool) bool {
		return speculative && path == specPath && staged == specStaged && c.diffRequest.generation == specGen
	}
	if c.vm.MiddleTab == views.TabChanges && c.vm.SelectedStash == nil && c.vm.HasMultiChangeSelection() {
		validFiles, validFolders := c.filterChangeSelectionLocked(files, c.vm.SelectedChangeFiles, c.vm.SelectedChangeFolders, c.vm.SelectedChangeStaged)
		staged := c.vm.SelectedChangeStaged
		lead := c.vm.SelectedFilePath
		if len(validFiles) == 0 && len(validFolders) == 0 {
			c.clearDiffLocked()
			return
		}
		if len(validFiles) == 1 && len(validFolders) == 0 {
			c.vm.SelectedChangeFiles, c.vm.SelectedChangeFolders, c.vm.SelectedChangeStaged = nil, nil, false
			c.vm.ChangesRevision++
			c.vm.SelectedFilePath, c.vm.SelectedFileStaged = validFiles[0], staged
			if !specValid(validFiles[0], staged) {
				c.loadDiffWithOptionsLocked(keepDiff)
			}
			return
		}
		if len(validFiles) == 0 && len(validFolders) == 1 {
			c.clearDiffLocked()
			c.vm.SelectedFolderPath, c.vm.SelectedFolderStaged = validFolders[0], staged
			return
		}
		if !slices.Equal(c.vm.SelectedChangeFiles, validFiles) || !slices.Equal(c.vm.SelectedChangeFolders, validFolders) {
			c.vm.ChangesRevision++
		}
		c.vm.SelectedChangeFiles, c.vm.SelectedChangeFolders = validFiles, validFolders
		if lead != "" && slices.Contains(validFiles, lead) {
			c.vm.SelectedFilePath, c.vm.SelectedFileStaged = lead, staged
			if !specValid(lead, staged) {
				c.loadDiffWithOptionsLocked(keepDiff)
			}
		} else {
			c.diffRequest.stop()
			c.vm.SelectedFilePath, c.vm.SelectedFileStaged = "", false
			c.vm.CurrentDiff, c.vm.DiffLoading, c.vm.DiffEnhancing, c.diffForced = nil, false, false, false
			c.resetTableOptionsLocked()
		}
		return
	}
	if hasFile(files, c.vm.SelectedFilePath, c.vm.SelectedFileStaged) {
		if !specValid(c.vm.SelectedFilePath, c.vm.SelectedFileStaged) {
			c.loadDiffWithOptionsLocked(keepDiff)
		}
		return
	}
	folder, staged := c.vm.SelectedFolderPath, c.vm.SelectedFolderStaged
	c.clearDiffLocked()
	if c.vm.MiddleTab == views.TabChanges && c.vm.SelectedStash == nil && c.vm.HasFolderChanges(folder, staged) {
		c.vm.SelectedFolderPath, c.vm.SelectedFolderStaged = folder, staged
	}
}

func (c *Controller) forceDiff() {
	c.update(func() bool {
		if c.vm.CurrentDiff == nil || !c.vm.CurrentDiff.TooLarge || c.vm.CurrentDiff.IsBinary {
			return false
		}
		c.diffForced = true
		c.loadDiffLocked()
		return true
	})
}

func (c *Controller) resetTableOptionsLocked() {
	c.vm.TableFormat, c.vm.TableKeys, c.vm.TableAlignByRow = "", nil, false
}

func (c *Controller) setTableDiffOptions(format string, keys []string, alignByRow bool) {
	switch format {
	case "", "auto", "mova", "vertical", "standard", "headerless":
	default:
		return
	}
	c.update(func() bool {
		if c.vm.CurrentDiff == nil || c.vm.CurrentDiff.Table == nil {
			return false
		}
		c.vm.TableFormat, c.vm.TableKeys, c.vm.TableAlignByRow = format, slices.Clone(keys), alignByRow
		c.loadDiffLocked()
		return true
	})
}

func (c *Controller) loadDiffLocked() {
	c.loadDiffWithOptionsLocked(false)
}

func (c *Controller) loadDiffWithOptionsLocked(keepExisting bool) {
	c.stopPrefetchLocked()
	if cacheKey, cacheable := c.diffCacheKeyLocked(); cacheable {
		if cached, ok := c.cachedDiffLocked(cacheKey); ok {
			c.diffRequest.stop()
			c.vm.CurrentDiff = cached
			c.vm.DiffLoading, c.vm.DiffEnhancing = false, false
			c.vm.LFSDiffLocalPresence = views.LFSLocalUnknown
			c.vm.DiffRevision++
			c.schedulePrefetchLocked()
			return
		}
	}
	target, path := c.vm.SelectedWorktreePath, c.vm.SelectedFilePath
	tab, commit, compare := c.vm.MiddleTab, c.vm.SelectedCommitHash, c.vm.CompareCommitHash
	stashed := c.vm.SelectedStash
	cacheKey, cacheable := c.diffCacheKeyLocked()
	options := diff.DiffOptions{
		Staged: c.vm.SelectedFileStaged, Force: c.diffForced, Highlight: true, IgnoreWhitespace: c.vm.IgnoreWhitespace,
		TableDiffOptions: diff.TableDiffOptions{Format: c.vm.TableFormat, Keys: c.vm.TableKeys, AlignByRow: c.vm.TableAlignByRow},
	}
	if !keepExisting && stashed == nil {
		var list []model.FileChange
		switch {
		case tab == views.TabHistory && compare != "":
			list = c.vm.CompareFiles
		case tab == views.TabHistory:
			list = c.vm.CommitFiles
		default:
			list = c.vm.Changes
		}
		for _, f := range list {
			if f.Path == path && (tab == views.TabHistory || f.Staged == options.Staged) {
				options.KnownStatus, options.KnownOldPath, options.KnownConflictCode = f.Status, f.OldPath, f.ConflictCode
				break
			}
		}
	}
	services := c.activeServicesLocked()
	if services == nil {
		return
	}
	c.loadDiffPhasesWithCacheLocked(target, services.LFS, keepExisting, cacheable, cacheKey, func(ctx context.Context, publish func(model.FileDiff)) (model.FileDiff, error) {
		options.PublishPreview = publish
		var result model.FileDiff
		var err error
		if stashed != nil {
			var ref string
			ref, err = c.resolveStash(ctx, services.Stash, target, *stashed)
			if err != nil {
				return model.FileDiff{}, err
			}
			result, err = services.Stash.GetFileDiff(ctx, target, ref, path, options)
		} else {
			switch {
			case tab == views.TabHistory && compare != "":
				result, err = services.Diff.GetRangeFileDiff(ctx, target, commit, compare, path, options)
			case tab == views.TabHistory:
				result, err = services.History.GetCommitFileDiff(ctx, target, commit, path, options)
			default:
				result, err = services.Diff.GetFileDiff(ctx, target, path, options)
			}
		}
		return result, err
	})
}

func (c *Controller) loadDiffPhasesLocked(target string, work func(context.Context, func(model.FileDiff)) (model.FileDiff, error)) {
	var lfsSvc app.LFSService
	if svcs := c.activeServicesLocked(); svcs != nil {
		lfsSvc = svcs.LFS
	}
	c.loadDiffPhasesWithCacheLocked(target, lfsSvc, false, false, diffCacheKey{}, work)
}

func (c *Controller) loadDiffPhasesWithCacheLocked(target string, lfsSvc app.LFSService, keepExisting, cacheable bool, cacheKey diffCacheKey, work func(context.Context, func(model.FileDiff)) (model.FileDiff, error)) {
	if !keepExisting {
		c.vm.CurrentDiff = nil
	}
	c.vm.DiffLoading, c.vm.DiffEnhancing = c.vm.CurrentDiff == nil, false
	generation := c.diffRequest.generation + 1
	var presence views.LFSPresence
	var canCache bool
	previewPublished := false
	loadLocked(c, &c.diffRequest, func(ctx context.Context) (model.FileDiff, error) {
		result, err := work(ctx, func(preview model.FileDiff) {
			previewPresence := lfsDiffPresence(ctx, lfsSvc, target, preview)
			c.update(func() bool {
				if c.diffRequest.generation != generation || ctx.Err() != nil {
					return false
				}
				previewPublished = true
				c.vm.CurrentDiff, c.vm.DiffLoading, c.vm.DiffEnhancing = &preview, false, true
				c.vm.DiffRevision++
				c.vm.LFSDiffLocalPresence = previewPresence
				return true
			})
		})
		if err == nil {
			canCache = cacheable && app.CanCacheDiff(&result)
			presence = lfsDiffPresence(ctx, lfsSvc, target, result)
		}
		return result, err
	}, func(result model.FileDiff, err error) {
		c.vm.DiffLoading, c.vm.DiffEnhancing = false, false
		if err == nil {
			if !previewPublished {
				c.vm.DiffRevision++
			}
			c.vm.CurrentDiff = &result
			c.vm.LFSDiffLocalPresence = presence
			if canCache {
				c.cacheDiffLocked(cacheKey, c.vm.CurrentDiff)
			}
			c.schedulePrefetchLocked()
		}
		c.showErrorLocked(err)
	})
}

func (c *Controller) stopPrefetchLocked() {
	if c.prefetchTimer != nil {
		c.prefetchTimer.Stop()
		c.prefetchTimer = nil
	}
	c.prefetchRequest.stop()
}

func (c *Controller) schedulePrefetchLocked() {
	if c.ctx == nil || c.ctx.Err() != nil || c.services.Load() == nil {
		return
	}
	if c.vm.SelectedWorktreePath == "" || c.vm.MiddleTab != views.TabHistory || c.vm.SelectedStash != nil {
		return
	}
	if c.vm.BusyMessage != "" || c.vm.Scanning || c.vm.BatchRunning {
		return
	}
	if c.prefetchTimer != nil {
		c.prefetchTimer.Stop()
		c.prefetchTimer = nil
	}
	var timer *time.Timer
	timer = time.AfterFunc(idlePrefetchDelay, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.prefetchTimer != timer || c.ctx.Err() != nil {
			return
		}
		c.prefetchTimer = nil
		c.runIdlePrefetchLocked()
	})
	c.prefetchTimer = timer
}

func (c *Controller) runIdlePrefetchLocked() {
	vm := &c.vm
	if vm.SelectedWorktreePath == "" || vm.MiddleTab != views.TabHistory || vm.SelectedStash != nil ||
		vm.BusyMessage != "" || vm.Scanning || vm.BatchRunning {
		return
	}
	if c.prefetchRequest.cancel != nil || c.diffRequest.cancel != nil || c.commitFilesRequest.cancel != nil ||
		c.compareRequest.cancel != nil || c.historyRequest.cancel != nil || c.changesRequest.cancel != nil {
		return
	}
	hostID := c.selectedHostIDLocked()
	services := c.servicesForHost(hostID)
	if services == nil {
		return
	}
	target := vm.SelectedWorktreePath

	if vm.SelectedCommitHash != "" && vm.SelectedFilePath != "" {
		files := vm.CommitFiles
		if vm.CompareCommitHash != "" {
			files = vm.CompareFiles
		}
		if idx := slices.IndexFunc(files, func(f model.FileChange) bool { return f.Path == vm.SelectedFilePath }); idx >= 0 && idx+1 < len(files) {
			next := files[idx+1]
			if !next.IsBinary && next.Additions+next.Deletions <= prefetchMaxDiffLines {
				key := makeHostDiffCacheKey(hostID, target, vm.SelectedCommitHash, vm.CompareCommitHash, next.Path, vm.IgnoreWhitespace, "", nil, false, false)
				if !c.hasCachedDiffLocked(key) {
					commit, compare, path := vm.SelectedCommitHash, vm.CompareCommitHash, next.Path
					opts := diff.DiffOptions{Highlight: true, IgnoreWhitespace: vm.IgnoreWhitespace}
					c.startPrefetchLocked(func(ctx context.Context) (func(), error) {
						var result model.FileDiff
						var err error
						if compare != "" {
							result, err = services.Diff.GetRangeFileDiff(ctx, target, commit, compare, path, opts)
						} else {
							result, err = services.History.GetCommitFileDiff(ctx, target, commit, path, opts)
						}
						if err != nil {
							return nil, err
						}
						if !app.CanCacheDiff(&result) {
							return nil, nil
						}
						return func() { c.cacheDiffLocked(key, &result) }, nil
					})
					return
				}
			}
		}
	}

	if vm.CompareCommitHash == "" && vm.SelectedCommitHash != "" && len(vm.Commits) > 1 {
		if idx := commitIndex(vm.Commits, vm.SelectedCommitHash); idx >= 0 && idx+1 < len(vm.Commits) {
			nextHash := vm.Commits[idx+1].Hash
			repoKey := cmp.Or(vm.SelectedRepoPath, target)
			if nextHash != "" && !c.hasCachedHostCommitFilesLocked(hostID, repoKey, nextHash) {
				c.startPrefetchLocked(func(ctx context.Context) (func(), error) {
					files, err := services.History.GetCommitFiles(ctx, target, nextHash)
					if err != nil {
						return nil, err
					}
					return func() { c.cacheHostCommitFilesLocked(hostID, repoKey, nextHash, files) }, nil
				})
			}
		}
	}
}

func (c *Controller) startPrefetchLocked(work func(context.Context) (func(), error)) {
	c.prefetchRequest.stop()
	ctx, cancel := context.WithCancel(gitexec.WithBackground(c.ctx))
	c.prefetchRequest.cancel = cancel
	generation := c.prefetchRequest.generation
	c.startLocked(func() {
		defer cancel()
		apply, err := work(ctx)
		c.mu.Lock()
		if c.ctx.Err() == nil && c.prefetchRequest.generation == generation {
			c.prefetchRequest.cancel = nil
			if err == nil && apply != nil {
				apply()
			}
		}
		c.mu.Unlock()
	})
}

func (c *Controller) showErrorLocked(err error) {
	if err == nil {
		return
	}
	diag := app.DiagnoseGitError(err)
	c.setToastLocked(views.ToastMessage{
		Kind:   views.ToastError,
		Text:   diag.Summary,
		Hint:   diag.Hint,
		Detail: diag.Detail,
	})
}

func (c *Controller) currentBranchUpstreamAndHeadLocked() (branchName, upstream, headSHA string) {
	branchName = c.currentBranchNameLocked()
	if wt := c.vm.SelectedWorktree; wt != nil && wt.HeadSHA != "" {
		headSHA = wt.HeadSHA
	} else if c.vm.SelectedRepo != nil && c.vm.SelectedRepo.HeadSHA != "" {
		headSHA = c.vm.SelectedRepo.HeadSHA
	}
	for _, b := range c.vm.Branches {
		if !b.IsRemote && b.IsCurrent {
			upstream = b.Upstream
			if headSHA == "" && b.HeadSHA != "" {
				headSHA = b.HeadSHA
			}
			break
		}
	}
	return branchName, upstream, headSHA
}

func (c *Controller) showErrorForLocked(hostID, repoPath, worktreePath string, err error) {
	if err == nil {
		return
	}
	isActive := hostID == c.selectedHostIDLocked() && worktreePath == c.vm.SelectedWorktreePath
	var curBranch, curUpstream, curHead string
	if isActive {
		curBranch, curUpstream, curHead = c.currentBranchUpstreamAndHeadLocked()
	}
	diag := app.DiagnoseGitError(err).ForBranchContext(curBranch, curUpstream)

	// Background / switched-away repo failures never steal focus or pop modals.
	if !isActive {
		summary := diag.Summary
		if repoName := remotepath.Base(cmp.Or(repoPath, worktreePath)); repoName != "" {
			summary = "[" + repoName + "] " + summary
		}
		c.setToastLocked(views.ToastMessage{
			Kind:   views.ToastError,
			Text:   summary,
			Hint:   diag.Hint,
			Detail: diag.Detail,
		})
		return
	}

	// Never stack a second modal over an open action dialog (it shows inline errors).
	if c.vm.ActionDialog != nil {
		c.setToastLocked(views.ToastMessage{
			Kind:   views.ToastError,
			Text:   diag.Summary,
			Hint:   diag.Hint,
			Detail: diag.Detail,
		})
		return
	}

	// Real merge conflicts hand off straight to Local Changes + ConflictBanner.
	if diag.Kind == app.GitErrorMergeConflict || diag.Kind == app.GitErrorOperationInProgress {
		c.vm.RecoveryDialog = nil
		c.vm.PostPullNotice = nil
		if c.vm.OperationState.HasConflicts || c.vm.OperationState.InProgress {
			c.revealConflictLocked(worktreePath, c.vm.OperationState.ConflictFiles)
		}
		c.setToastLocked(views.ToastMessage{
			Kind:   views.ToastWarn,
			Text:   diag.Summary,
			Hint:   diag.Hint,
			Detail: diag.Detail,
		})
		return
	}

	// Foreground Tier 3 decision modal or Tier 2 contextual error strip.
	if diag.Presentation == app.ErrorPresentationDialog || diag.Presentation == app.ErrorPresentationBanner {
		c.recoveryDialogID++
		hostName, hostKind := "", app.HostKindLocal
		for _, h := range c.vm.Hosts {
			if h.Meta.ID == hostID {
				hostName, hostKind = h.Meta.Name, h.Meta.Kind
				break
			}
		}
		repoName := remotepath.Base(cmp.Or(repoPath, worktreePath))
		if c.vm.SelectedRepo != nil && c.vm.SelectedRepo.Name != "" {
			repoName = c.vm.SelectedRepo.Name
		}
		c.vm.PostPullNotice = nil
		c.dismissToastLocked()
		c.vm.RecoveryDialog = &views.RecoveryDialogState{
			ID:           c.recoveryDialogID,
			Open:         diag.Presentation == app.ErrorPresentationDialog,
			HostID:       hostID,
			HostName:     hostName,
			HostKind:     hostKind,
			RepoName:     repoName,
			RepoPath:     repoPath,
			WorktreePath: worktreePath,
			Branch:       curBranch,
			HeadSHA:      curHead,
			Upstream:     curUpstream,
			Diagnosis:    diag,
		}
		return
	}

	// Tier 1 slim non-blocking toast (no multi-step write buttons).
	c.setToastLocked(views.ToastMessage{
		Kind:   views.ToastError,
		Text:   diag.Summary,
		Hint:   diag.Hint,
		Detail: diag.Detail,
	})
}

func (c *Controller) closeRecoveryDialog() {
	c.update(func() bool {
		if c.vm.RecoveryDialog == nil || !c.vm.RecoveryDialog.Open {
			return false
		}
		next := *c.vm.RecoveryDialog
		next.Open = false
		c.vm.RecoveryDialog = &next
		return true
	})
}

func (c *Controller) reopenRecoveryDialog() {
	c.update(func() bool {
		if c.vm.RecoveryDialog == nil || c.vm.RecoveryDialog.Open {
			return false
		}
		next := *c.vm.RecoveryDialog
		next.Open = true
		c.vm.RecoveryDialog = &next
		return true
	})
}

func (c *Controller) dismissRecoveryNotice() {
	c.update(func() bool {
		if c.vm.RecoveryDialog == nil {
			return false
		}
		c.vm.RecoveryDialog = nil
		return true
	})
}

func (c *Controller) dismissPostPull() {
	c.update(func() bool {
		if c.vm.PostPullNotice == nil {
			return false
		}
		c.vm.PostPullNotice = nil
		return true
	})
}

func sameCommitSHA(a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	return strings.HasPrefix(b, a)
}

func (c *Controller) pushPostPull(noticeID uint64) {
	var valid bool
	c.update(func() bool {
		pp := c.vm.PostPullNotice
		if pp == nil || (noticeID != 0 && pp.ID != noticeID) {
			return false
		}
		c.vm.PostPullNotice = nil
		curBranch, _, curHead := c.currentBranchUpstreamAndHeadLocked()
		if (pp.HostID != "" && c.selectedHostIDLocked() != pp.HostID) ||
			(pp.WorktreePath != "" && c.vm.SelectedWorktreePath != pp.WorktreePath) ||
			(pp.Branch != "" && curBranch != "" && curBranch != pp.Branch) ||
			!sameCommitSHA(pp.HeadSHA, curHead) {
			c.toastLocked(views.ToastInfo, "Repository state changed — verify commits before pushing.")
			return true
		}
		valid = true
		return true
	})
	if valid {
		c.push()
	}
}

func (c *Controller) runRecoveryAction(dialogID uint64, kind app.GitErrorActionKind) {
	var (
		hostID, worktreePath, targetBranch, headSHA string
		errorKind                                   app.GitErrorKind
		defaultStrategy                             model.PullStrategy
		ok                                          bool
	)
	c.update(func() bool {
		r := c.vm.RecoveryDialog
		if r == nil || (dialogID != 0 && r.ID != dialogID) {
			return false
		}
		hostID = r.HostID
		worktreePath = r.WorktreePath
		targetBranch = cmp.Or(r.Diagnosis.TargetBranch, r.Branch)
		headSHA = r.HeadSHA
		errorKind = r.Diagnosis.Kind
		defaultStrategy = cmp.Or(c.vm.PullStrategy, model.PullRebase)
		c.vm.RecoveryDialog = nil
		ok = true
		return true
	})
	if !ok {
		return
	}
	c.dispatchRecoveryAction(hostID, worktreePath, targetBranch, headSHA, errorKind, defaultStrategy, kind)
}

func formatGitError(err error) (summary, detail string) {
	diag := app.DiagnoseGitError(err)
	return diag.Summary, diag.Detail
}

func formatInlineError(err error) string {
	if err == nil {
		return ""
	}
	diag := app.DiagnoseGitError(err)
	if diag.Hint != "" && !strings.Contains(diag.Summary, diag.Hint) {
		return diag.Summary + " " + diag.Hint
	}
	return diag.Summary
}

func (c *Controller) toastLocked(kind views.ToastKind, message string) {
	c.setToastLocked(views.ToastMessage{Kind: kind, Text: message})
}

func (c *Controller) setToastLocked(toast views.ToastMessage) {
	c.dismissToastLocked()
	c.toastID++
	toast.ID = c.toastID
	c.vm.Toast = &toast
	if toast.Persistent {
		return
	}
	duration := toastDuration
	if len(toast.Actions) > 0 {
		duration = toastActionDuration
	} else if toast.Kind == views.ToastError || toast.Detail != "" || toast.BatchReport {
		duration = toastCardDuration
	}
	c.toastTimer = time.AfterFunc(duration, func() {
		c.update(func() bool {
			if c.vm.Toast == nil || c.vm.Toast.ID != toast.ID {
				return false
			}
			c.dismissToastLocked()
			return true
		})
	})
}

func (c *Controller) dismissToastLocked() {
	if c.toastTimer != nil {
		c.toastTimer.Stop()
		c.toastTimer = nil
	}
	c.vm.Toast = nil
}

func (c *Controller) runToastAction(toastID uint64, kind app.GitErrorActionKind) {
	var (
		hostID, worktreePath, targetBranch string
		errorKind                          app.GitErrorKind
		defaultStrategy                    model.PullStrategy
		ok                                 bool
	)
	c.update(func() bool {
		if toastID == 0 || toastID != c.lastActionToastID {
			return false
		}
		hostID = c.toastHostID
		worktreePath = c.toastWorktreePath
		targetBranch = c.toastTargetBranch
		errorKind = c.toastErrorKind
		defaultStrategy = cmp.Or(c.vm.PullStrategy, model.PullRebase)
		ok = true
		if c.vm.Toast != nil && c.vm.Toast.ID == toastID {
			c.dismissToastLocked()
			return true
		}
		return false
	})
	if !ok {
		return
	}
	c.dispatchRecoveryAction(hostID, worktreePath, targetBranch, "", errorKind, defaultStrategy, kind)
}

func (c *Controller) dispatchRecoveryAction(hostID, worktreePath, targetBranch, headSHA string, errorKind app.GitErrorKind, defaultStrategy model.PullStrategy, kind app.GitErrorActionKind) {
	if kind == app.ErrorActionOpenGitAuth {
		c.OpenSettings(views.SettingsGitAuth)
		return
	}
	// Guard repo-scoped recovery actions against stale selection, branch switch, or HEAD drift.
	var stale bool
	c.update(func() bool {
		curBranch, _, curHead := c.currentBranchUpstreamAndHeadLocked()
		if hostID != "" && c.selectedHostIDLocked() != hostID || worktreePath != "" && c.vm.SelectedWorktreePath != worktreePath {
			stale = true
		} else if !sameCommitSHA(headSHA, curHead) && kind != app.ErrorActionFetch && kind != app.ErrorActionViewConflicts {
			stale = true
		} else if targetBranch != "" && (kind == app.ErrorActionPull || kind == app.ErrorActionPullRebase || kind == app.ErrorActionPullMerge) {
			if curBranch != "" && curBranch != targetBranch {
				stale = true
			}
		}
		if stale {
			c.toastLocked(views.ToastInfo, "Repository or branch changed — switch back before running that action.")
			return true
		}
		return false
	})
	if stale {
		return
	}
	switch kind {
	case app.ErrorActionPull:
		if errorKind == app.GitErrorPushRemoteAhead && defaultStrategy == model.PullFFOnly {
			defaultStrategy = model.PullRebase
		}
		c.pullRepo("", defaultStrategy)
	case app.ErrorActionPullRebase:
		c.pullRepo("", model.PullRebase)
	case app.ErrorActionPullMerge:
		c.pullRepo("", model.PullMerge)
	case app.ErrorActionFetch:
		c.fetchRepo("")
	case app.ErrorActionStash:
		c.openActionDialog(views.ActionDialog{Kind: views.ActionSaveStash})
	case app.ErrorActionViewConflicts:
		c.update(func() bool {
			c.revealConflictLocked(c.vm.SelectedWorktreePath, c.vm.OperationState.ConflictFiles)
			return true
		})
	case app.ErrorActionOpenLFS:
		c.openLFSModal()
	case app.ErrorActionNewBranch:
		c.openActionDialog(views.ActionDialog{Kind: views.ActionNewBranch})
	case app.ErrorActionPush:
		c.push()
	}
}

func (c *Controller) selectedRepoOpKeyLocked() string {
	repo := cmp.Or(c.vm.SelectedRepoPath, c.vm.SelectedWorktreePath)
	if repo == "" {
		return ""
	}
	return views.HostScopedKey(c.selectedHostIDLocked(), repo)
}

func (c *Controller) isRepoBusyLocked(hostID, repoPath string) bool {
	if c.globalBusy != "" || c.vm.BatchRunning {
		return true
	}
	if repoPath == "" {
		return false
	}
	return c.repoOps[views.HostScopedKey(cmp.Or(hostID, app.LocalHostID), repoPath)] != nil
}

func (c *Controller) syncSelectedBusyLocked() {
	if c.globalBusy != "" {
		c.vm.BusyMessage = c.globalBusy
		c.vm.Scanning = c.globalScanning
		c.vm.SyncRunning = false
		c.vm.Committing = false
		c.vm.Pushing = false
		c.vm.LFSBusy = false
		c.vm.LFSBusyMessage = ""
		c.vm.MaintenanceRunning = false
		return
	}
	op := c.repoOps[c.selectedRepoOpKeyLocked()]
	if op == nil {
		c.vm.BusyMessage = ""
		c.vm.Scanning = false
		c.vm.SyncRunning = false
		c.vm.Committing = false
		c.vm.Pushing = false
		c.vm.LFSBusy = false
		c.vm.LFSBusyMessage = ""
		c.vm.MaintenanceRunning = false
		return
	}
	c.vm.BusyMessage = op.message
	c.vm.Scanning = op.scanning
	c.vm.SyncRunning = op.syncRunning
	c.vm.Committing = op.committing
	c.vm.Pushing = op.pushing
	c.vm.LFSBusy = op.lfsBusy
	if op.lfsBusy {
		c.vm.LFSBusyMessage = op.message
	} else {
		c.vm.LFSBusyMessage = ""
	}
	c.vm.MaintenanceRunning = op.maintenance
}

func (c *Controller) cancelOperation() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.vm.BatchRunning && c.globalOpCancel != nil {
		c.globalOpCancel()
		return
	}
	if op := c.repoOps[c.selectedRepoOpKeyLocked()]; op != nil && op.cancel != nil && op.syncRunning {
		op.cancel()
	}
}

func (c *Controller) canWriteLocked() bool {
	if c.vm.SelectedWorktreePath == "" {
		return false
	}
	return !c.isRepoBusyLocked(c.selectedHostIDLocked(), cmp.Or(c.vm.SelectedRepoPath, c.vm.SelectedWorktreePath))
}

// A write may partially succeed even when a service returns an error. Always
// refresh its repository, and only reload panes that still show that repository.
func (c *Controller) writeLocked(target, message string, work func(context.Context) error, complete func(error)) {
	c.writeWithFlagsLocked(target, message, repoOpState{}, work, complete)
}

func (c *Controller) writeWithFlagsLocked(target, message string, flags repoOpState, work func(context.Context) error, complete func(error)) {
	repo := c.vm.SelectedRepoPath
	c.runWorkLocked(target, message, repo, false, flags, work, complete)
}

func (c *Controller) writeChangesLocked(target, message string, work func(context.Context) error, complete func(error)) {
	repo := c.vm.SelectedRepoPath
	c.runWorkLocked(target, message, repo, !c.vm.OperationState.InProgress && !c.vm.OperationState.HasConflicts, repoOpState{}, work, complete)
}

func (c *Controller) runLocked(target, message, refreshRepo string, work func(context.Context) error, complete func(error)) {
	c.runWorkLocked(target, message, refreshRepo, false, repoOpState{}, work, complete)
}

func (c *Controller) runWorkLocked(target, message, refreshRepo string, changesOnly bool, flags repoOpState, work func(context.Context) error, complete func(error)) {
	c.stopPrefetchLocked()
	ctx, cancel := context.WithCancel(c.ctx)
	hostID := c.selectedHostIDLocked()
	svcs := c.servicesForHost(hostID)
	cacheRepo := refreshRepo
	if cacheRepo == "" {
		cacheRepo = target
	}
	opKey := views.HostScopedKey(hostID, cacheRepo)
	op := &flags
	op.message = message
	op.cancel = cancel
	c.repoOps[opKey] = op
	c.syncSelectedBusyLocked()
	if changesOnly {
		c.invalidateWorktreeChangesLocked(hostID, cacheRepo)
	} else {
		c.invalidateWorktreeCacheLocked(hostID, cacheRepo)
	}
	c.startLocked(func() {
		defer cancel()
		var err error
		if svcs == nil || svcs.Workspace == nil {
			err = errors.New("host is not connected")
		} else {
			var exists bool
			exists, err = svcs.Workspace.CheckPathExists(ctx, target)
			if err == nil && !exists {
				err = fmt.Errorf("repository path not found: %s", target)
			}
		}
		if err == nil {
			err = work(ctx)
		}
		if refreshRepo == "" {
			c.change(func() {
				if c.repoOps[opKey] == op {
					delete(c.repoOps, opKey)
				}
				c.syncSelectedBusyLocked()
				if changesOnly {
					c.invalidateWorktreeChangesLocked(hostID, cacheRepo)
				} else {
					c.invalidateWorktreeCacheLocked(hostID, cacheRepo)
				}
				if complete != nil {
					complete(err)
				}
				if ctx.Err() == context.Canceled && err != nil {
					c.toastLocked(views.ToastInfo, "Operation cancelled.")
				} else {
					c.showErrorForLocked(hostID, refreshRepo, target, err)
				}
				c.refreshAfterFocusLocked(nil)
			})
			return
		}

		// Kick off pane reload in parallel with workspace.RefreshRepo when the active
		// worktree still exists (removed worktrees wait for syncHostReposLocked).
		c.mu.Lock()
		selectedWT := ""
		if c.selectedHostIDLocked() == hostID && c.vm.SelectedRepoPath == refreshRepo {
			selectedWT = c.vm.SelectedWorktreePath
		}
		c.mu.Unlock()
		canEarlyReload := false
		if selectedWT != "" && svcs != nil && svcs.Workspace != nil {
			exists, statErr := svcs.Workspace.CheckPathExists(c.ctx, selectedWT)
			canEarlyReload = statErr == nil && exists
		}

		reloadedEarly := false
		if canEarlyReload {
			c.change(func() {
				if changesOnly {
					c.invalidateWorktreeChangesLocked(hostID, cacheRepo)
				} else {
					c.invalidateWorktreeCacheLocked(hostID, cacheRepo)
				}
				if hostID == app.LocalHostID {
					c.watcher.Suppress(refreshRepo, app.WatcherEchoWindow)
				}
				if c.selectedHostIDLocked() == hostID && c.vm.SelectedRepoPath == refreshRepo && c.vm.SelectedWorktreePath == selectedWT {
					reloadedEarly = true
					c.vm.Changes = nil
					c.vm.StagedChangeCount = 0
					c.vm.ChangesRevision++
					if changesOnly && !c.vm.OperationState.InProgress && !c.vm.OperationState.HasConflicts {
						c.reloadChangesOnlyLocked()
					} else {
						c.reloadTargetWithFlagsLocked(false, false, false)
					}
				}
			})
		}

		var refreshErr error
		var repos []model.RepoSummary
		var ws app.WorkspaceService
		if svcs != nil && svcs.Workspace != nil {
			ws = svcs.Workspace
			_, refreshErr = ws.RefreshRepo(c.ctx, refreshRepo)
			repos = ws.GetCached()
		}
		c.change(func() {
			if c.repoOps[opKey] == op {
				delete(c.repoOps, opKey)
			}
			c.syncSelectedBusyLocked()
			if !reloadedEarly {
				if changesOnly {
					c.invalidateWorktreeChangesLocked(hostID, cacheRepo)
				} else {
					c.invalidateWorktreeCacheLocked(hostID, cacheRepo)
				}
			}
			if hostID == app.LocalHostID {
				c.watcher.Suppress(refreshRepo, app.WatcherEchoWindow)
			}
			prevWT := c.vm.SelectedWorktreePath
			if cur := c.servicesForHost(hostID); cur != nil && ws == cur.Workspace {
				c.syncHostReposLocked(hostID, repos)
			}
			if !reloadedEarly && c.selectedHostIDLocked() == hostID && c.vm.SelectedRepoPath == refreshRepo && c.vm.SelectedWorktreePath == prevWT {
				c.vm.Changes = nil
				c.vm.StagedChangeCount = 0
				c.vm.ChangesRevision++
				if changesOnly && !c.vm.OperationState.InProgress && !c.vm.OperationState.HasConflicts {
					c.reloadChangesOnlyLocked()
				} else {
					c.reloadTargetWithFlagsLocked(false, false, false)
				}
			}
			if complete != nil {
				complete(err)
			}
			if ctx.Err() == context.Canceled && err != nil {
				c.toastLocked(views.ToastInfo, "Operation cancelled.")
			} else {
				c.showErrorForLocked(hostID, refreshRepo, target, errors.Join(err, refreshErr))
			}
			c.refreshAfterFocusLocked([]string{refreshRepo})
		})
	})
}

func (c *Controller) batch(group, operation string) {
	c.mu.Lock()
	var hostID string
	if group != "" {
		hostID = c.selectedHostIDLocked()
	} else {
		hostID = c.vm.HostScope
	}
	c.mu.Unlock()
	c.batchHost(hostID, group, operation)
}

func (c *Controller) batchHost(hostID, group, operation string) {
	c.update(func() bool {
		if c.globalBusy != "" || c.vm.BatchRunning || len(c.repoOps) > 0 {
			return false
		}
		type hostTarget struct {
			hostID string
			ws     app.WorkspaceService
			paths  []string
		}
		var targets []hostTarget
		totalPaths := 0

		collectHost := func(hid string, repos []model.RepoSummary) {
			svcs := c.servicesForHost(hid)
			if svcs == nil || svcs.Workspace == nil {
				return
			}
			visible := app.FilterVisibleRepos(hid, repos, c.vm.Config)
			var paths []string
			for _, repo := range visible {
				if group == "" || repo.Group == group {
					paths = append(paths, repo.Path)
				}
			}
			if len(paths) > 0 {
				targets = append(targets, hostTarget{hostID: hid, ws: svcs.Workspace, paths: paths})
				totalPaths += len(paths)
			}
		}

		if hostID == "" {
			collectHost(app.LocalHostID, c.repos)
			for _, snap := range c.hostSnapshots {
				if snap.IsLocal || snap.Status != app.HostOnline {
					continue
				}
				collectHost(snap.Meta.ID, snap.Repos)
			}
		} else if hostID == app.LocalHostID {
			collectHost(app.LocalHostID, c.repos)
		} else if snap, ok := c.hostSnapshotLocked(hostID); ok && snap.Status == app.HostOnline {
			collectHost(hostID, snap.Repos)
		}

		if totalPaths == 0 {
			return false
		}
		for _, t := range targets {
			for _, repo := range t.paths {
				c.invalidateWorktreeCacheLocked(t.hostID, repo)
			}
		}
		if c.vm.Toast != nil && c.vm.Toast.BatchReport {
			c.dismissToastLocked()
		}
		c.batchStarted = time.Now()
		c.vm.BatchRunning, c.vm.LastBatch = true, nil
		c.vm.BatchProgress = &model.BatchProgress{Operation: operation, Total: totalPaths}
		c.globalBusy = "Fetching repositories…"
		if operation == "pull" {
			c.globalBusy = "Pulling repositories…"
		}
		ctx, cancel := context.WithCancel(c.ctx)
		c.globalOpCancel = cancel
		c.syncSelectedBusyLocked()
		c.startLocked(func() {
			defer cancel()
			type hostOutcome struct {
				hostID string
				ws     app.WorkspaceService
				paths  []string
				res    model.BatchResult
				repos  []model.RepoSummary
				err    error
			}
			outcomes := make([]hostOutcome, len(targets))
			var wg sync.WaitGroup
			for i, t := range targets {
				i, t := i, t
				wg.Go(func() {
					var res model.BatchResult
					var err error
					if operation == "pull" {
						res, err = t.ws.BatchPullFF(ctx, t.paths)
					} else {
						res, err = t.ws.BatchFetch(ctx, t.paths)
					}
					outcomes[i] = hostOutcome{
						hostID: t.hostID,
						ws:     t.ws,
						paths:  t.paths,
						res:    res,
						repos:  t.ws.GetCached(),
						err:    err,
					}
				})
			}
			wg.Wait()

			merged := model.BatchResult{
				Operation: operation,
			}
			var errs []error
			for _, o := range outcomes {
				merged.Succeeded += o.res.Succeeded
				merged.Failed += o.res.Failed
				merged.Skipped += o.res.Skipped
				merged.Items = append(merged.Items, o.res.Items...)
				if o.err != nil {
					errs = append(errs, o.err)
				}
			}
			err := errors.Join(errs...)
			c.change(func() {
				c.globalOpCancel = nil
				reloadedSelected := false
				for _, o := range outcomes {
					for _, repo := range o.paths {
						c.invalidateWorktreeCacheLocked(o.hostID, repo)
					}
					if cur := c.servicesForHost(o.hostID); cur != nil && o.ws == cur.Workspace {
						c.syncHostReposLocked(o.hostID, o.repos)
					}
					if c.selectedHostIDLocked() == o.hostID && slices.Contains(o.paths, c.vm.SelectedRepoPath) {
						reloadedSelected = true
					}
				}
				c.vm.BatchRunning, c.globalBusy = false, ""
				c.syncSelectedBusyLocked()
				c.vm.BatchProgress = &model.BatchProgress{Operation: operation, Completed: len(merged.Items), Total: totalPaths}
				c.vm.LastBatch = &merged
				if reloadedSelected {
					c.vm.Changes = nil
					c.vm.StagedChangeCount = 0
					c.vm.ChangesRevision++
					c.reloadTargetLocked()
				}
				c.refreshAfterFocusLocked(nil)
				if errors.Is(err, context.Canceled) {
					c.toastLocked(views.ToastInfo, "Operation cancelled.")
					return
				}
				if err != nil {
					c.showErrorLocked(err)
					return
				}
				kind := views.ToastSuccess
				if merged.Failed > 0 || merged.Skipped > 0 {
					kind = views.ToastWarn
				}
				c.setToastLocked(views.ToastMessage{Kind: kind, BatchReport: kind == views.ToastWarn,
					Text: fmt.Sprintf("Batch %s finished (%d succeeded, %d failed, %d skipped).",
						operation, merged.Succeeded, merged.Failed, merged.Skipped)})
			})
		})
		return true
	})
}

func (c *Controller) stageFolder(dir string, unstage bool) {
	if dir != "" {
		c.stage(nil, dir, unstage)
	}
}

func (c *Controller) stagePaths(paths []string, unstage bool) {
	if len(paths) == 0 {
		return
	}
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.MiddleTab != views.TabChanges || c.vm.SelectedStash != nil {
			return false
		}
		wanted := make(map[string]bool, len(paths))
		for _, p := range paths {
			wanted[p] = true
		}
		var matched []string
		for _, file := range c.vm.Changes {
			if file.Staged != unstage || c.vm.IsConflicted(file) || !wanted[file.Path] {
				continue
			}
			matched = append(matched, file.Path)
			if file.Status == "R" && file.OldPath != "" {
				matched = append(matched, file.OldPath)
			}
		}
		if len(matched) == 0 {
			return false
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Diff == nil {
			return false
		}
		target, service, message := c.vm.SelectedWorktreePath, svcs.Diff.StageFiles, "Staging files…"
		if unstage {
			service, message = svcs.Diff.UnstageFiles, "Unstaging files…"
		}
		c.writeChangesLocked(target, message, func(ctx context.Context) error { return service(ctx, target, matched) }, nil)
		return true
	})
}

func (c *Controller) stage(path *string, dir string, unstage bool) {
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.MiddleTab != views.TabChanges || c.vm.SelectedStash != nil {
			return false
		}
		prefix := strings.TrimSuffix(dir, "/") + "/"
		var paths []string
		for _, file := range c.vm.Changes {
			if file.Staged != unstage || (path != nil && *path != file.Path) || (path == nil && c.vm.IsConflicted(file)) {
				continue
			}
			renamed := file.Status == "R" && file.OldPath != ""
			if dir != "" && !strings.HasPrefix(file.Path, prefix) && !(renamed && strings.HasPrefix(file.OldPath, prefix)) {
				continue
			}
			paths = append(paths, file.Path)
			if renamed {
				paths = append(paths, file.OldPath)
			}
		}
		if len(paths) == 0 {
			return false
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Diff == nil {
			return false
		}
		target, service, message := c.vm.SelectedWorktreePath, svcs.Diff.StageFiles, "Staging files…"
		if unstage {
			service, message = svcs.Diff.UnstageFiles, "Unstaging files…"
		}
		c.writeChangesLocked(target, message, func(ctx context.Context) error { return service(ctx, target, paths) }, nil)
		return true
	})
}

func (c *Controller) stageHunk(hunk model.DiffHunk, unstage bool) {
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.MiddleTab != views.TabChanges || c.vm.SelectedStash != nil || c.vm.CurrentDiff == nil ||
			c.vm.SelectedFileStaged != unstage || c.vm.IsConflicted(model.FileChange{Path: c.vm.SelectedFilePath, Status: c.vm.CurrentDiff.Status}) {
			return false
		}
		index := slices.IndexFunc(c.vm.CurrentDiff.Hunks, func(candidate model.DiffHunk) bool {
			return candidate.Header == hunk.Header && candidate.OldStart == hunk.OldStart && candidate.NewStart == hunk.NewStart
		})
		if index < 0 {
			return false
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Diff == nil {
			return false
		}
		target, path := c.vm.SelectedWorktreePath, c.vm.SelectedFilePath
		currentHunk := c.vm.CurrentDiff.Hunks[index]
		c.writeChangesLocked(target, "Applying hunk to the index…", func(ctx context.Context) error {
			return svcs.Diff.StageHunk(ctx, target, path, currentHunk, unstage)
		}, nil)
		return true
	})
}

func (c *Controller) discardHunk(hunk model.DiffHunk) {
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.MiddleTab != views.TabChanges || c.vm.SelectedStash != nil || c.vm.CurrentDiff == nil ||
			c.vm.SelectedFilePath == "" || c.vm.SelectedFileStaged || c.vm.OperationState.InProgress || c.vm.OperationState.HasConflicts || c.vm.CurrentDiff.Status == "?" {
			return false
		}
		index := slices.IndexFunc(c.vm.CurrentDiff.Hunks, func(candidate model.DiffHunk) bool {
			return candidate.Header == hunk.Header && candidate.OldStart == hunk.OldStart && candidate.NewStart == hunk.NewStart
		})
		if index < 0 {
			return false
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Diff == nil {
			return false
		}
		target, path := c.vm.SelectedWorktreePath, c.vm.SelectedFilePath
		currentHunk := c.vm.CurrentDiff.Hunks[index]
		c.writeChangesLocked(target, "Discarding hunk…", func(ctx context.Context) error {
			return svcs.Diff.DiscardHunk(ctx, target, path, currentHunk)
		}, func(err error) {
			if err == nil {
				c.toastLocked(views.ToastSuccess, "Discarded hunk.")
			}
		})
		return true
	})
}

func (c *Controller) requestDiscard(path string) {
	if path != "" {
		c.requestDiscardMatching(path, "")
	}
}

func (c *Controller) requestDiscardFolder(dir string) {
	c.requestDiscardMatching("", dir)
}

func (c *Controller) requestDiscardPaths(paths []string, label string) {
	if len(paths) == 0 {
		return
	}
	c.update(func() bool {
		if !c.canDiscardLocked() {
			return false
		}
		wanted := make(map[string]bool, len(paths))
		for _, p := range paths {
			wanted[p] = true
		}
		var matched []string
		for _, file := range c.vm.Changes {
			if file.Staged || c.vm.IsConflicted(file) || !wanted[file.Path] {
				continue
			}
			matched = append(matched, file.Path)
		}
		if len(matched) == 0 {
			return false
		}
		if len(matched) == 1 && label == "" {
			c.vm.DiscardConfirmPaths, c.vm.DiscardConfirmLabel = matched, ""
			return true
		}
		if label == "" {
			label = "Selected Files"
		}
		c.vm.DiscardConfirmPaths, c.vm.DiscardConfirmLabel = matched, label
		return true
	})
}

func (c *Controller) canDiscardLocked() bool {
	return c.canWriteLocked() && c.vm.MiddleTab == views.TabChanges && c.vm.SelectedStash == nil && !c.vm.OperationState.InProgress && !c.vm.OperationState.HasConflicts
}

func (c *Controller) clearDiscardLocked() {
	c.vm.DiscardConfirmPaths, c.vm.DiscardConfirmLabel = nil, ""
}

func (c *Controller) requestDiscardMatching(path, dir string) {
	c.update(func() bool {
		if !c.canDiscardLocked() {
			return false
		}
		prefix := strings.TrimSuffix(dir, "/") + "/"
		var paths []string
		for _, file := range c.vm.Changes {
			if file.Staged || c.vm.IsConflicted(file) || path != "" && file.Path != path ||
				dir != "" && !strings.HasPrefix(file.Path, prefix) {
				continue
			}
			paths = append(paths, file.Path)
		}
		if len(paths) == 0 {
			return false
		}
		label := strings.TrimSuffix(dir, "/")
		if path == "" && dir == "" {
			label = "Local Changes"
		}
		c.vm.DiscardConfirmPaths, c.vm.DiscardConfirmLabel = paths, label
		return true
	})
}

func (c *Controller) confirmDiscard() {
	c.update(func() bool {
		paths := c.vm.DiscardConfirmPaths
		if !c.canDiscardLocked() || len(paths) == 0 {
			return false
		}
		c.clearDiscardLocked()
		unstaged := make(map[string]bool, len(c.vm.Changes))
		for _, file := range c.vm.Changes {
			if !file.Staged && !c.vm.IsConflicted(file) {
				unstaged[file.Path] = true
			}
		}
		for _, path := range paths {
			if !unstaged[path] {
				c.toastLocked(views.ToastWarn, "Unstaged changes have changed. Review them before discarding.")
				return true
			}
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Diff == nil {
			return false
		}
		target := c.vm.SelectedWorktreePath
		c.writeChangesLocked(target, "Discarding changes…", func(ctx context.Context) error {
			return svcs.Diff.DiscardFiles(ctx, target, paths)
		}, nil)
		return true
	})
}

func composeCommitMessage(subject, description string) string {
	s, d := strings.TrimSpace(subject), strings.TrimSpace(description)
	if s == "" || d == "" {
		return s
	}
	return s + "\n\n" + d
}

func (c *Controller) setCommitDraftLocked(subject, description string) {
	c.vm.CommitSubject, c.vm.CommitDescription = subject, description
	c.vm.CommitMessage = composeCommitMessage(subject, description)
	edit := views.NextInputEdit()
	c.vm.InputEdits.CommitSubject, c.vm.InputEdits.CommitDescription, c.vm.InputEdits.CommitMessage = edit, edit, edit
}

const globalHotkeyErrorToastText = "Global hotkey could not be registered."

func (c *Controller) SetGlobalHotkeyError(message string) {
	c.update(func() bool {
		hasToast := c.vm.Toast != nil && c.vm.Toast.Text == globalHotkeyErrorToastText
		if c.vm.GlobalHotkeyError == message && message == "" && !hasToast {
			return false
		}
		c.vm.GlobalHotkeyError = message
		if message != "" {
			c.setToastLocked(views.ToastMessage{
				Kind:   views.ToastWarn,
				Text:   globalHotkeyErrorToastText,
				Detail: message,
			})
		} else if hasToast {
			c.dismissToastLocked()
		}
		return true
	})
}

func (c *Controller) commit() {
	c.commitWithPush(false)
}

func (c *Controller) commitAndPush() {
	c.commitWithPush(true)
}

func (c *Controller) commitWithPush(pushAfter bool) {
	c.update(func() bool {
		if !c.canWriteLocked() || !c.vm.CanCommit() {
			return false
		}
		target := c.vm.SelectedWorktreePath
		opKey := views.HostScopedKey(c.selectedHostIDLocked(), cmp.Or(c.vm.SelectedRepoPath, target))
		opts := diff.CommitOptions{Message: c.vm.CommitMessage, Amend: c.vm.Amend}
		subjectEdit, descriptionEdit := c.vm.InputEdits.CommitSubject, c.vm.InputEdits.CommitDescription
		clearDraftLocked := func() {
			if c.vm.SelectedWorktreePath == target && c.vm.InputEdits.CommitSubject == subjectEdit &&
				c.vm.InputEdits.CommitDescription == descriptionEdit && c.vm.Amend == opts.Amend {
				c.setCommitDraftLocked("", "")
				c.vm.Amend = false
			}
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Diff == nil {
			return false
		}
		committed, pushed := false, false
		c.writeWithFlagsLocked(target, "Committing…", repoOpState{committing: true}, func(ctx context.Context) error {
			if _, err := svcs.Diff.Commit(ctx, target, opts); err != nil {
				return err
			}
			committed = true
			if !pushAfter {
				return nil
			}
			shouldPush := false
			c.change(func() {
				clearDraftLocked()
				if op := c.repoOps[opKey]; op != nil {
					op.committing = false
					if c.vm.SelectedWorktreePath == target {
						shouldPush = true
						op.pushing, op.syncRunning = true, true
						op.message = "Pushing…"
					}
					c.syncSelectedBusyLocked()
				}
			})
			if !shouldPush {
				return nil
			}
			pushed = true
			_, err := svcs.Diff.Push(ctx, target, diff.PushOptions{})
			return err
		}, func(err error) {
			if committed && !pushAfter {
				clearDraftLocked()
			}
			if err == nil {
				if pushed {
					c.toastLocked(views.ToastSuccess, "Branch pushed.")
				} else {
					c.toastLocked(views.ToastSuccess, "Commit created.")
				}
			}
		})
		return true
	})
}

func (c *Controller) push() {
	c.update(c.pushLocked)
}

func (c *Controller) pushLocked() bool {
	if !c.canWriteLocked() {
		return false
	}
	svcs := c.activeServicesLocked()
	if svcs == nil || svcs.Diff == nil {
		return false
	}
	target := c.vm.SelectedWorktreePath
	c.vm.PostPullNotice = nil
	c.vm.RecoveryDialog = nil
	c.writeWithFlagsLocked(target, "Pushing…", repoOpState{syncRunning: true, pushing: true}, func(ctx context.Context) error {
		_, err := svcs.Diff.Push(ctx, target, diff.PushOptions{})
		return err
	}, func(err error) {
		if err == nil {
			c.toastLocked(views.ToastSuccess, "Branch pushed.")
		}
	})
	return true
}

func (c *Controller) OpenMR() {
	c.openTargetWithHost(func(ctx context.Context, _ string, target string, svcs *app.Services) error {
		url, err := svcs.Diff.BuildMRURL(ctx, target, "")
		if err != nil {
			return err
		}
		return workspace.OpenURL(ctx, url)
	})
}

func (c *Controller) openExternalApp(appName string) {
	c.openTargetWithHost(func(ctx context.Context, hostID, target string, svcs *app.Services) error {
		if hostID != app.LocalHostID {
			return c.openRemoteExternal(ctx, hostID, target, workspace.ToolEditor, appName)
		}
		return svcs.External.OpenExternalApp(ctx, target, appName)
	})
}

func (c *Controller) openExternal(tool workspace.ExternalTool) {
	c.openTargetWithHost(func(ctx context.Context, hostID, target string, svcs *app.Services) error {
		if hostID != app.LocalHostID {
			return c.openRemoteExternal(ctx, hostID, target, tool, "")
		}
		return svcs.External.OpenExternal(ctx, target, tool)
	})
}

func (c *Controller) openTargetWithHost(open func(context.Context, string, string, *app.Services) error) {
	c.update(func() bool {
		path := c.vm.SelectedWorktreePath
		hostID := c.selectedHostIDLocked()
		svcs := c.servicesForHost(hostID)
		if path != "" && svcs != nil {
			c.startLocked(func() {
				if err := open(c.ctx, hostID, path, svcs); err != nil {
					c.change(func() { c.showErrorLocked(err) })
				}
			})
		}
		return false
	})
}

func (c *Controller) openHealth() {
	c.update(func() bool {
		if c.vm.SelectedRepoPath == "" || c.vm.HealthModalOpen {
			return false
		}
		c.vm.HealthModalOpen = true
		c.vm.MaintenanceOpts = model.MaintenanceOptions{DryRun: true}
		c.loadHealthLocked()
		return true
	})
}

func (c *Controller) closeHealthLocked() {
	c.healthRequest.stop()
	c.healthModalID++
	c.vm.HealthModalOpen, c.vm.HealthLoading = false, false
	c.vm.HealthReport, c.vm.MaintenanceResult = nil, nil
}

func (c *Controller) loadHealthLocked() {
	repo := c.vm.SelectedRepoPath
	hostID := c.selectedHostIDLocked()
	svcs := c.servicesForHost(hostID)
	if svcs == nil || svcs.Health == nil {
		c.vm.HealthLoading = false
		return
	}
	c.vm.HealthLoading = true
	loadLocked(c, &c.healthRequest, func(ctx context.Context) (model.HealthReport, error) {
		return svcs.Health.CheckRepo(gitexec.WithBackground(ctx), repo)
	}, func(report model.HealthReport, err error) {
		c.vm.HealthLoading, c.vm.HealthReport = false, &report
		c.healthStatus[views.HostScopedKey(hostID, repo)] = report.Status
		if hostID == app.LocalHostID {
			c.syncReposLocked(slices.Clone(c.repos))
			c.syncLocalHostStateLocked(false, true, false)
		} else if snap, ok := c.hostSnapshotLocked(hostID); ok {
			c.syncHostReposLocked(hostID, slices.Clone(snap.Repos))
		}
		c.showErrorLocked(err)
	})
}

func (c *Controller) runMaintenance() {
	c.update(func() bool {
		if !c.canWriteLocked() || !c.vm.HealthModalOpen || c.vm.HealthLoading || c.vm.HealthReport == nil {
			return false
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Health == nil {
			return false
		}
		repo, id, opts := c.vm.SelectedRepoPath, c.healthModalID, c.vm.MaintenanceOpts
		c.vm.MaintenanceResult = nil
		c.maintenanceStarted, c.maintenanceModalID = time.Now(), id
		refreshRepo := repo
		if opts.DryRun {
			refreshRepo = ""
		}
		var result *model.MaintenanceResult
		c.runWorkLocked(repo, "Running repository maintenance…", refreshRepo, false, repoOpState{maintenance: true}, func(ctx context.Context) error {
			value, err := svcs.Health.RunMaintenance(ctx, repo, opts)
			result = &value
			return err
		}, func(err error) {
			if c.vm.HealthModalOpen && c.healthModalID == id {
				c.vm.MaintenanceResult = result
				if !opts.DryRun {
					c.loadHealthLocked()
				}
			}
			if result == nil || err != nil {
				return
			}
			if slices.ContainsFunc(result.Steps, func(step model.MaintenanceStepResult) bool { return step.Error != "" }) {
				c.toastLocked(views.ToastWarn, "Some maintenance steps failed.")
			} else if opts.DryRun {
				c.toastLocked(views.ToastSuccess, "Maintenance preview complete.")
			} else {
				c.toastLocked(views.ToastSuccess, "Maintenance complete.")
			}
		})
		return true
	})
}

func (c *Controller) openWorktree(mode, path string) {
	c.update(func() bool {
		repo := c.vm.SelectedRepo
		if repo == nil {
			return false
		}
		var target *model.WorktreeInfo
		if mode == "remove" {
			index := slices.IndexFunc(repo.Worktrees, func(wt model.WorktreeInfo) bool { return wt.Path == path && !wt.IsMain })
			if index < 0 {
				return false
			}
			target = &repo.Worktrees[index]
		}
		c.closeWorktreeLocked()
		c.vm.WorktreeModalOpen, c.vm.WorktreeModalMode = true, mode
		c.vm.WorktreeTarget = target
		return true
	})
}

func (c *Controller) closeWorktreeLocked() {
	c.worktreeModalID++
	c.vm.WorktreeModalOpen, c.vm.WorktreeForceConfirm = false, false
	c.vm.WorktreeModalMode, c.vm.WorktreeError, c.vm.WorktreeTarget = "", "", nil
}

func (c *Controller) createWorktree(branch, baseRef, targetPath string, newBranch bool) {
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.WorktreeModalMode != "create" {
			return false
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Worktree == nil {
			return false
		}
		repo, id := c.vm.SelectedRepoPath, c.worktreeModalID
		c.rememberDialogDefaultsLocked(func(u *config.UIConfig) { u.CreateWorktreeNewBranch = newBranch })
		c.vm.WorktreeError = ""
		c.writeLocked(repo, "Creating worktree…", func(ctx context.Context) error {
			_, err := svcs.Worktree.Create(ctx, repo, worktree.CreateOptions{
				Branch: branch, NewBranch: newBranch, BaseRef: baseRef, TargetPath: targetPath,
			})
			return err
		}, func(err error) { c.finishWorktreeLocked(id, "Worktree created.", err) })
		return true
	})
}

func (c *Controller) removeWorktree(force, deleteBranch bool) {
	c.update(func() bool {
		target := c.vm.WorktreeTarget
		if !c.canWriteLocked() || c.vm.WorktreeModalMode != "remove" || target == nil {
			return false
		}
		svcs := c.activeServicesLocked()
		if svcs == nil || svcs.Worktree == nil {
			return false
		}
		// The first attempt always asks Git to check safety. Only a dirty
		// rejection can enable the destructive confirmation on retry.
		force = force && c.vm.WorktreeForceConfirm
		repo, id := c.vm.SelectedRepoPath, c.worktreeModalID
		c.vm.WorktreeError = ""
		c.writeLocked(repo, "Removing worktree…", func(ctx context.Context) error {
			return svcs.Worktree.SafeRemove(ctx, repo, target.Path, worktree.RemoveOptions{
				Force: force, DeleteBranch: deleteBranch, DeleteOnlyIfMerged: true,
			})
		}, func(err error) { c.finishWorktreeLocked(id, "Worktree removed.", err) })
		return true
	})
}

func (c *Controller) finishWorktreeLocked(id uint64, success string, err error) {
	if err == nil {
		c.toastLocked(views.ToastSuccess, success)
	}
	if c.worktreeModalID != id {
		return
	}
	if err == nil {
		c.closeWorktreeLocked()
		return
	}
	c.vm.WorktreeError = err.Error()
	c.vm.WorktreeForceConfirm = errors.Is(err, worktree.ErrWorktreeDirty)
}
