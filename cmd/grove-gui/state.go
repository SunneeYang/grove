package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"grove/cmd/grove-gui/views"
	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/health"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
)

const (
	commitPageSize       = 200
	toastDuration        = 3500 * time.Millisecond
	focusScanCooldown    = 15 * time.Second
	watcherEchoWindow    = 450 * time.Millisecond
	commitSearchDebounce = 150 * time.Millisecond
	idlePrefetchDelay    = 100 * time.Millisecond
	prefetchMaxDiffLines = 2000
)

type groupsCacheEntry struct {
	valid        bool
	reposVersion uint64
	filter       views.FilterMode
	searchQuery  string
	groups       []views.GroupSection
}

type silentRefreshState struct {
	again       bool
	forceReload bool
}

type Controller struct {
	mu                    sync.Mutex
	vm                    views.ViewModel
	repos                 []model.RepoSummary
	reposVersion          uint64
	groupsCache           groupsCacheEntry
	healthStatus          map[string]model.HealthStatus
	worktreeCache         map[string]*worktreeSnapshot
	worktreeCacheClock    uint64
	commitFilesCache      map[commitFilesKey]commitFilesEntry
	commitFilesCacheClock uint64
	diffCache             map[diffCacheKey]diffCacheEntry
	diffCacheClock        uint64
	diffCacheBytes        int64

	cfgPath         string
	savingConfig    chan struct{}
	pendingConfig   *settingsSave
	configRevision  uint64
	layoutSave      *time.Timer
	discoveringApps bool
	pendingRescan   bool
	keepRepoCache   bool
	changesSkipped  bool
	bus             *eventbus.Bus
	services        atomic.Pointer[settingsServices]

	ctx                  context.Context
	cancel               context.CancelFunc
	opCancel             context.CancelFunc
	toastTimer           *time.Timer
	toastID              uint64
	commitSearchTimer    *time.Timer
	prefetchTimer        *time.Timer
	jobs                 sync.WaitGroup
	watcher              *workspace.RepoWatcher
	watchedPaths         map[string]struct{}
	pendingWatcherRepos  []model.RepoSummary
	watcherSync          chan struct{}
	suppressWatcherUntil map[string]time.Time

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
	stashFilesRequest, tagDetailRequest                                    request
	flowRequest, lfsStatusRequest, lfsFilesRequest, lfsLocksRequest        request
	lfsTargetGeneration                                                    uint64
	batchStarted, maintenanceStarted                                       time.Time
	worktreeModalID, healthModalID                                         uint64
	pendingRef                                                             revision
	actionDialogID                                                         uint64
	maintenanceModalID                                                     uint64
	diffForced                                                             bool
}

func (c *Controller) branchService() *branch.Service   { return c.services.Load().branch }
func (c *Controller) gitFlowService() *gitflow.Service { return c.services.Load().gitFlow }
func (c *Controller) lfsService() *lfs.Service         { return c.services.Load().lfs }

type repoFeatureServices struct {
	flow *gitflow.Service
	lfs  *lfs.Service
}

func NewController(cfg *config.Config, bus *eventbus.Bus, ws *workspace.Service, wt *worktree.Service, diffs *diff.Service, hist *history.Service, h *health.Service, branches *branch.Service, stashes *stash.Service, cfgPath string, onChange func(), onDirtyCountChange func(int), services ...repoFeatureServices) *Controller {
	var features repoFeatureServices
	if len(services) > 0 {
		features = services[0]
	}
	if features.flow == nil || features.lfs == nil {
		runner := gitexec.NewRunner(max(cfg.ScanConcurrency, cfg.FetchConcurrency))
		if features.flow == nil {
			features.flow = gitflow.NewService(runner, bus)
		}
		if features.lfs == nil {
			features.lfs = lfs.NewService(runner, bus)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	initialConfig := cfg.Clone()
	if initialConfig.UI.Appearance == "" {
		initialConfig.UI.Appearance = "system"
	}
	if initialConfig.UI.HistorySort == "" {
		initialConfig.UI.HistorySort = "date"
	}
	c := &Controller{
		cfgPath: cfgPath, bus: bus,
		ctx: ctx, cancel: cancel, onChange: onChange, onDirtyCountChange: onDirtyCountChange,
		dirtyChanged: make(chan struct{}, 1), watcherSync: make(chan struct{}, 1),
		healthStatus: make(map[string]model.HealthStatus),
		silentRefreshes: make(map[string]silentRefreshState),
		suppressWatcherUntil: make(map[string]time.Time),
		vm: views.ViewModel{
			CollapsedGroups: make(map[string]bool), ExpandedRepos: make(map[string]bool),
			MiddleTab:    views.TabHistory,
			InspectorTab: views.TabInspectorChanges, MaintenanceOpts: model.MaintenanceOptions{DryRun: true},
			RepoOperations: make(map[string]model.RepoOperationKind),
			ConfigPath:     cfgPath, CommitsRevision: 1, DiffRevision: 1,
			SidebarRevision: 1, RefsRevision: 1, ChangesRevision: 1, ShortcutsRevision: 1,
			OnboardingOpen: len(initialConfig.Roots) == 0,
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
	c.services.Store(&settingsServices{
		workspace: ws, external: ws, worktree: wt, diff: diffs, history: hist, health: h, stash: stashes,
		branch: branches, gitFlow: features.flow, lfs: features.lfs,
		scanConcurrency: cfg.ScanConcurrency,
	})
	var err error
	c.watcher, err = workspace.NewRepoWatcher(250*time.Millisecond, c.onRepoChanged)
	if err != nil {
		log.Printf("Grove repository watcher: %v", err)
	} else {
		c.startLocked(c.runWatcherSync)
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
	c.dismissToastLocked()
	c.cancel()
	c.mu.Unlock()
	if c.watcher != nil {
		c.watcher.Close()
	}
	c.jobs.Wait()
}

// update holds the state lock only for in-memory work. Callbacks can take snapshots.
func (c *Controller) update(apply func() bool) bool {
	c.mu.Lock()
	changed := c.ctx.Err() == nil && apply()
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

func (c *Controller) runWatcherSync() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.watcherSync:
			c.mu.Lock()
			repos := c.pendingWatcherRepos
			c.mu.Unlock()
			if c.ctx.Err() != nil {
				return
			}
			c.watcher.SetRepos(repos)
		}
	}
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
				ws := c.services.Load().workspace
				repos := ws.GetCached()
				c.update(func() bool {
					if ws != c.services.Load().workspace {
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

func repoDirty(repo model.RepoSummary) bool {
	return repo.StagedCount+repo.UnstagedCount+repo.UntrackedCount > 0 ||
		slices.ContainsFunc(repo.Worktrees, func(wt model.WorktreeInfo) bool { return wt.IsDirty })
}

func repoWarns(repo model.RepoSummary) bool {
	return repo.HealthStatus == model.HealthWarn || repo.HealthStatus == model.HealthError
}

func (c *Controller) syncReposLocked(repos []model.RepoSummary) {
	// Callers prefetch repos from workspace.Service.GetCached() outside c.mu
	// to avoid Controller.mu -> workspace.Service.mu lock nesting.
	if c.keepRepoCache {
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
	c.repos = repos
	c.reposVersion++
	c.vm.SidebarRevision++
	dirty, warns := 0, 0
	for i := range c.repos {
		repo := &c.repos[i]
		if repo.HealthStatus != model.HealthError {
			if status, ok := c.healthStatus[repo.Path]; ok {
				repo.HealthStatus = status
			}
			if repo.HealthStatus == model.HealthOK &&
				slices.ContainsFunc(repo.Worktrees, func(wt model.WorktreeInfo) bool { return wt.IsPrunable }) {
				repo.HealthStatus = model.HealthWarn
			}
		}
		if repoDirty(*repo) {
			dirty++
		}
		if repoWarns(*repo) {
			warns++
		}
	}
	c.queueWatcherSyncLocked(c.repos)
	if c.vm.DirtyRepos != dirty {
		select {
		case c.dirtyChanged <- struct{}{}:
		default:
		}
	}
	c.vm.TotalRepos, c.vm.DirtyRepos, c.vm.WarnRepos = len(c.repos), dirty, warns

	if c.vm.SelectedRepoPath == "" {
		return
	}
	repo := c.repoLocked(c.vm.SelectedRepoPath)
	if repo == nil {
		c.setTargetLocked(nil, "")
		return
	}
	path := c.vm.SelectedWorktreePath
	if path != repo.Path && findWorktree(repo, path) == nil {
		c.setTargetLocked(repo, repo.Path)
		return
	}
	c.vm.SelectedRepo, c.vm.SelectedWorktree = repo, findWorktree(repo, path)
}

func (c *Controller) queueWatcherSyncLocked(repos []model.RepoSummary) {
	if c.watcher == nil || c.watcherSync == nil || c.vm.Scanning {
		return
	}
	changed := false
	seen := 0
	for _, repo := range repos {
		if repo.Path == "" {
			continue
		}
		seen++
		if _, ok := c.watchedPaths[repo.Path]; !ok {
			changed = true
			break
		}
	}
	if !changed && seen == len(c.watchedPaths) {
		return
	}
	next := make(map[string]struct{}, len(repos))
	for _, repo := range repos {
		if repo.Path != "" {
			next[repo.Path] = struct{}{}
		}
	}
	if !changed && len(next) == len(c.watchedPaths) {
		return
	}
	c.watchedPaths = next
	c.pendingWatcherRepos = repos
	select {
	case c.watcherSync <- struct{}{}:
	default:
	}
}

func (c *Controller) setRepoOperationLocked(path string, kind model.RepoOperationKind) {
	prev, exists := c.vm.RepoOperations[path]
	if kind == model.OpNone {
		if !exists {
			return
		}
		next := maps.Clone(c.vm.RepoOperations)
		delete(next, path)
		c.vm.RepoOperations = next
		c.vm.SidebarRevision++
		return
	}
	if exists && prev == kind {
		return
	}
	next := maps.Clone(c.vm.RepoOperations)
	if next == nil {
		next = make(map[string]model.RepoOperationKind, 1)
	}
	next[path] = kind
	c.vm.RepoOperations = next
	c.vm.SidebarRevision++
}

func (c *Controller) setFileFilterLocked(query string) {
	if c.vm.FileFilter != query {
		c.vm.FileFilter = query
		c.vm.ChangesRevision++
	}
}

func (c *Controller) groupsLocked() []views.GroupSection {
	if c.groupsCache.valid &&
		c.groupsCache.reposVersion == c.reposVersion &&
		c.groupsCache.filter == c.vm.Filter &&
		c.groupsCache.searchQuery == c.vm.SearchQuery {
		return c.groupsCache.groups
	}
	groups := buildGroups(c.repos, c.vm.Filter, c.vm.SearchQuery)
	c.groupsCache = groupsCacheEntry{
		valid:        true,
		reposVersion: c.reposVersion,
		filter:       c.vm.Filter,
		searchQuery:  c.vm.SearchQuery,
		groups:       groups,
	}
	return groups
}

func buildGroups(repos []model.RepoSummary, filter views.FilterMode, searchQuery string) []views.GroupSection {
	var groups []views.GroupSection
	terms := strings.Fields(strings.ToLower(searchQuery))
	for _, repo := range repos {
		if !matchesRepo(repo, filter, terms) {
			continue
		}
		n := len(groups)
		if n == 0 || groups[n-1].Name != repo.Group {
			groups = append(groups, views.GroupSection{Name: repo.Group})
			n++
		}
		group := &groups[n-1]
		if repoDirty(repo) {
			group.DirtyCount++
		}
		group.Repos = append(group.Repos, repo)
	}
	return groups
}

// RenderSnapshot returns a read-only ViewModel for the UI render thread,
// structurally sharing immutable published payloads and cached sidebar groups.
func (c *Controller) RenderSnapshot() views.ViewModel {
	c.mu.Lock()
	vm := c.vm
	vm.Groups = c.groupsLocked()
	c.mu.Unlock()
	return vm
}

func (c *Controller) repoLocked(path string) *model.RepoSummary {
	for i := range c.repos {
		if c.repos[i].Path == path {
			return &c.repos[i]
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
	vm.CollapsedGroups = maps.Clone(vm.CollapsedGroups)
	vm.ExpandedRepos = maps.Clone(vm.ExpandedRepos)
	vm.RepoOperations = maps.Clone(vm.RepoOperations)
	c.mu.Unlock()

	// Published service results are replaced as a whole. Copy them outside the
	// lock so a forced large diff never stalls action or result delivery.
	if vm.Config != nil {
		cfg := vm.Config.Clone()
		vm.Config = &cfg
	}
	terms := strings.Fields(strings.ToLower(vm.SearchQuery))
	for _, repo := range repos {
		if !matchesRepo(repo, vm.Filter, terms) {
			continue
		}
		n := len(vm.Groups)
		if n == 0 || vm.Groups[n-1].Name != repo.Group {
			vm.Groups = append(vm.Groups, views.GroupSection{Name: repo.Group})
			n++
		}
		group := &vm.Groups[n-1]
		if repoDirty(repo) {
			group.DirtyCount++
		}
		group.Repos = append(group.Repos, cloneRepo(repo))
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

func matchesRepo(repo model.RepoSummary, filter views.FilterMode, terms []string) bool {
	switch filter {
	case views.FilterDirty:
		if !repoDirty(repo) {
			return false
		}
	case views.FilterMultiWT:
		if repo.WorktreeCount < 2 {
			return false
		}
	case views.FilterHealth:
		if !repoWarns(repo) {
			return false
		}
	}
	for _, term := range terms {
		matches := fuzzyMatch(repo.Group, term) || fuzzyMatch(repo.Name, term) || fuzzyMatch(repo.Branch, term) ||
			slices.ContainsFunc(repo.Worktrees, func(wt model.WorktreeInfo) bool { return fuzzyMatch(wt.Branch, term) })
		if !matches {
			return false
		}
	}
	return true
}

func fuzzyMatch(value, term string) bool {
	if term == "" {
		return true
	}
	vi := 0
	for _, want := range term {
		want = unicode.ToLower(want)
		matched := false
		for vi < len(value) {
			var r rune
			if b := value[vi]; b < utf8.RuneSelf {
				vi++
				if 'A' <= b && b <= 'Z' {
					b += 'a' - 'A'
				}
				r = rune(b)
			} else {
				var size int
				r, size = utf8.DecodeRuneInString(value[vi:])
				vi += size
				r = unicode.ToLower(r)
			}
			if r == want {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (c *Controller) Actions() views.Actions {
	return views.Actions{
		SetSearch: func(q string, edit ...uint64) {
			c.change(func() {
				if setInput(&c.vm.SearchQuery, &c.vm.InputEdits.RepoSearch, q, edit) {
					c.vm.SidebarRevision++
				}
			})
		},
		SetFilter: func(f views.FilterMode) {
			c.change(func() {
				if c.vm.Filter != f {
					c.vm.Filter = f
					c.vm.SidebarRevision++
				}
			})
		},
		ToggleGroup: func(name string) {
			c.change(func() {
				next := maps.Clone(c.vm.CollapsedGroups)
				if next == nil {
					next = make(map[string]bool, 1)
				}
				next[name] = !next[name]
				c.vm.CollapsedGroups = next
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
		SetAmend:      func(amend bool) { c.change(func() { c.vm.Amend = amend }) },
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
		AbortOperation:         c.abortOperation,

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
			c.runLFS("Fetching LFS files…", "LFS fetch complete.", true, func(ctx context.Context, target string) (string, error) {
				return c.lfsService().Fetch(ctx, target)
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

		DismissToast:    func() { c.change(c.dismissToastLocked) },
		CancelOperation: c.cancelOperation,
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
	return repoDirty(repo)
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
		slices.Equal(a.ConflictFiles, b.ConflictFiles)
}

func (c *Controller) OnWindowFocus() {
	c.update(func() bool {
		if c.vm.OnboardingOpen || c.vm.Scanning {
			return false
		}
		if c.vm.BusyMessage != "" {
			path := c.vm.SelectedRepoPath
			c.pendingFocus = &path
			return false
		}
		c.refreshRepoSilentlyLocked(c.vm.SelectedRepoPath, true)
		c.scanOnFocusLocked()
		return false
	})
}

func (c *Controller) onRepoChanged(path string) {
	c.update(func() bool {
		if until, ok := c.suppressWatcherUntil[path]; ok {
			if time.Now().Before(until) {
				return false
			}
			delete(c.suppressWatcherUntil, path)
		}
		c.refreshRepoSilentlyLocked(path, false)
		return false
	})
}

func (c *Controller) refreshRepoSilentlyLocked(path string, fromFocus bool) {
	if path == "" || c.vm.BusyMessage != "" || c.vm.BatchRunning || c.repoLocked(path) == nil {
		return
	}
	if state, running := c.silentRefreshes[path]; running {
		state.again = true
		if !fromFocus {
			state.forceReload = true
		}
		c.silentRefreshes[path] = state
		return
	}
	c.silentRefreshes[path] = silentRefreshState{forceReload: !fromFocus}
	services := c.services.Load()
	ws, branchSvc := services.workspace, services.branch
	c.startLocked(func() {
		var (
			refreshed    model.RepoSummary
			refreshErr   error
			operation    model.RepoOperationState
			operationErr error
			reads        sync.WaitGroup
		)
		bgCtx := gitexec.WithBackground(c.ctx)
		reads.Go(func() {
			refreshed, refreshErr = ws.RefreshRepo(bgCtx, path)
		})
		reads.Go(func() {
			operation, operationErr = branchSvc.OperationState(bgCtx, path)
		})
		reads.Wait()
		repos := ws.GetCached()
		c.update(func() bool {
			state := c.silentRefreshes[path]
			delete(c.silentRefreshes, path)
			if state.again {
				c.refreshRepoSilentlyLocked(path, !state.forceReload)
			}
			prevRepo := c.repoLocked(path)
			if ws != c.services.Load().workspace || prevRepo == nil {
				return false
			}
			summaryUnchanged := refreshErr == nil && repoSummaryEqual(*prevRepo, refreshed)
			opKind := model.OpNone
			if operationErr == nil && operation.InProgress {
				opKind = operation.Kind
			}
			prevKind := c.vm.RepoOperations[path]
			opUnchanged := operationErr != nil || (prevKind == opKind && (path != c.vm.SelectedRepoPath || operationStateEqual(c.vm.OperationState, operation)))
			if fromFocus && !state.forceReload && summaryUnchanged && opUnchanged {
				if path != c.vm.SelectedRepoPath || (!selectedWorktreeDirty(refreshed, c.vm.SelectedWorktreePath) && len(c.vm.Changes) == 0) {
					return false
				}
				// A dirty worktree (or linked worktree with boolean IsDirty) may have edited or
				// added files without changing summary counts. Refresh only changes + active diff
				// while keeping branches, history, and CurrentDiff intact.
				c.syncReposLocked(repos)
				c.loadChangesLocked(true)
				return true
			}
			if operationErr == nil {
				c.setRepoOperationLocked(path, opKind)
			}
			c.invalidateWorktreeCacheLocked(path)
			c.syncReposLocked(repos)
			if path == c.vm.SelectedRepoPath {
				c.reloadTargetWithOptionsLocked(true)
				if c.vm.HealthModalOpen {
					c.loadHealthLocked()
				}
			}
			return true
		})
	})
}

func (c *Controller) scanOnFocusLocked() {
	if c.focusScanRunning || time.Since(c.lastFocusScan) < focusScanCooldown || c.vm.LastScanAt.IsZero() {
		return
	}
	c.focusScanRunning, c.lastFocusScan = true, time.Now()
	ws := c.services.Load().workspace
	c.startLocked(func() {
		_, err := ws.ScanAll(gitexec.WithBackground(c.ctx))
		var repos []model.RepoSummary
		if err == nil {
			repos = ws.GetCached()
		}
		c.update(func() bool {
			c.focusScanRunning = false
			if err != nil || ws != c.services.Load().workspace {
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
			for wtPath, entry := range c.worktreeCache {
				prev, hadPrev := prevByPath[entry.repo]
				curr, hasCurr := currByPath[entry.repo]
				if !hadPrev || !hasCurr || !repoSummaryEqual(prev, curr) {
					delete(c.worktreeCache, wtPath)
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
	if c.vm.OnboardingOpen || c.vm.BusyMessage != "" || (!all && path == "") {
		return false
	}
	c.vm.Scanning, c.vm.BusyMessage = true, "Refreshing repository…"
	if all {
		c.vm.BusyMessage = "Scanning repositories…"
		c.invalidateWorktreeCacheLocked("")
	} else {
		c.invalidateWorktreeCacheLocked(path)
	}
	ws := c.services.Load().workspace
	c.startLocked(func() {
		var err error
		var operations map[string]model.RepoOperationKind
		if all {
			var repos []model.RepoSummary
			repos, err = ws.ScanAll(c.ctx)
			if err == nil {
				operations = c.scanRepoOperations(repos)
			}
		} else {
			_, err = ws.RefreshRepo(c.ctx, path)
		}
		cached := ws.GetCached()
		c.change(func() {
			c.vm.Scanning, c.vm.BusyMessage, c.vm.LastScanAt = false, "", time.Now()
			if all {
				c.invalidateWorktreeCacheLocked("")
			} else {
				c.invalidateWorktreeCacheLocked(path)
			}
			if all && err == nil && ws == c.services.Load().workspace {
				c.keepRepoCache = false
			}
			if operations != nil {
				c.vm.RepoOperations = operations
			}
			if ws == c.services.Load().workspace {
				c.syncReposLocked(cached)
			}
			c.showErrorLocked(err)
			if c.vm.SelectedRepoPath != "" && (all || c.vm.SelectedRepoPath == path) {
				c.reloadTargetLocked()
				if c.vm.HealthModalOpen {
					c.loadHealthLocked()
				}
			}
			if c.pendingRescan {
				c.pendingRescan = false
				c.refreshLocked(true)
			}
		})
	})
	return true
}

func (c *Controller) refreshAfterFocusLocked(refreshed []string) {
	focus := c.pendingFocus
	c.pendingFocus = nil
	if c.pendingRescan {
		c.pendingRescan = false
		c.refreshLocked(true)
		return
	}
	if focus != nil {
		path := *focus
		if path == c.vm.SelectedRepoPath && !slices.Contains(refreshed, path) {
			c.refreshRepoSilentlyLocked(path, true)
		}
		c.scanOnFocusLocked()
	}
}

func (c *Controller) selectTarget(repoPath, worktreePath string) {
	c.update(func() bool {
		repo := c.repoLocked(repoPath)
		if repo == nil {
			return false
		}
		if worktreePath == "" {
			worktreePath = repo.Path
		}
		if worktreePath != repo.Path && findWorktree(repo, worktreePath) == nil {
			return false
		}
		if c.vm.SelectedRepoPath == repo.Path && c.vm.SelectedWorktreePath == worktreePath {
			return false
		}
		c.setTargetLocked(repo, worktreePath)
		return true
	})
}

func (c *Controller) setTargetLocked(repo *model.RepoSummary, worktreePath string) {
	c.stopCommitSearchTimerLocked()
	c.stopPrefetchLocked()
	c.tagsRequest.stop()
	c.vm.TagsLoading = false
	c.changesSkipped = false
	c.tagDetailRequest.stop()
	c.resetRepoFeaturesLocked()
	c.vm.SelectedRepo, c.vm.SelectedWorktreePath = repo, worktreePath
	c.vm.SelectedRepoPath, c.vm.SelectedWorktree = "", nil
	if repo != nil {
		c.vm.SelectedRepoPath, c.vm.SelectedWorktree = repo.Path, findWorktree(repo, worktreePath)
	}
	c.vm.Changes = nil
	c.vm.StagedChangeCount = 0
	c.vm.ChangesRevision++
	c.setCommitDraftLocked("", "")
	c.vm.Amend = false
	c.clearDiscardLocked()
	c.closeHealthLocked()
	c.closeWorktreeLocked()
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
	speculative := c.vm.MiddleTab == views.TabChanges && c.vm.SelectedStash == nil && c.vm.SelectedFilePath != ""
	specPath, specStaged := c.vm.SelectedFilePath, c.vm.SelectedFileStaged
	var specGen uint64
	if speculative {
		c.loadDiffWithOptionsLocked(keepDiff)
		specGen = c.diffRequest.generation
	}
	loadLocked(c, &c.changesRequest, func(ctx context.Context) ([]model.FileChange, error) {
		return c.services.Load().diff.ListChanges(ctx, target)
	}, func(changes []model.FileChange, err error) {
		c.vm.Changes = changes
		c.updateStagedChangeCountLocked()
		c.vm.ChangesRevision++
		if err == nil {
			c.cacheTargetLocked().changes = changes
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
			c.reconcileHistorySelectionLocked(page.commits)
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
	cacheable := reset && query.Search == "" && query.Author == "" && query.FilePath == ""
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
			items, err := c.services.Load().history.ListCommits(ctx, path, query)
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
		reusedGraph := len(previous) == 0 && fetchedPages == 1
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
		if !reusedGraph {
			maxLanes = history.BuildGraph(commits, graphHead)
		}
		return historyPage{commits, hasMore, maxLanes}, nil
	}, func(page historyPage, err error) {
		if err != nil {
			c.vm.HasMoreCommits = false
			c.showErrorLocked(err)
			return
		}
		c.setHistoryPageLocked(page)
		if cacheable && len(page.commits) <= commitPageSize {
			entry := c.cacheTargetLocked()
			if entry.history == nil {
				entry.history = make(map[model.CommitSortOrder]historyPage)
			}
			entry.history[query.SortOrder] = page
		}
		if reset && tip == "" {
			c.reconcileHistorySelectionLocked(page.commits)
			return
		}
		if c.vm.SelectedCommitHash == "" && c.vm.CompareCommitHash == "" && c.vm.SelectedStash == nil &&
			c.refRequest.cancel == nil && len(page.commits) > 0 {
			c.selectDefaultHistoryCommitLocked(page.commits)
			return
		}
		if tip == "" || (tip != c.vm.SelectedCommitHash && tip != c.vm.CompareCommitHash) {
			return
		}
		if commitIndex(page.commits, tip) >= 0 {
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
				options.KnownStatus, options.KnownOldPath = f.Status, f.OldPath
				break
			}
		}
	}
	services := c.services.Load()
	c.loadDiffPhasesWithCacheLocked(target, keepExisting, cacheable, cacheKey, func(ctx context.Context, publish func(model.FileDiff)) (model.FileDiff, error) {
		options.PublishPreview = publish
		var result model.FileDiff
		var err error
		if stashed != nil {
			var ref string
			ref, err = c.resolveStash(ctx, target, *stashed)
			if err != nil {
				return model.FileDiff{}, err
			}
			result, err = services.stash.GetFileDiff(ctx, target, ref, path, options)
		} else {
			switch {
			case tab == views.TabHistory && compare != "":
				result, err = services.diff.GetRangeFileDiff(ctx, target, commit, compare, path, options)
			case tab == views.TabHistory:
				result, err = services.history.GetCommitFileDiff(ctx, target, commit, path, options)
			default:
				result, err = services.diff.GetFileDiff(ctx, target, path, options)
			}
		}
		return result, err
	})
}

func (c *Controller) loadDiffPhasesLocked(target string, work func(context.Context, func(model.FileDiff)) (model.FileDiff, error)) {
	c.loadDiffPhasesWithCacheLocked(target, false, false, diffCacheKey{}, work)
}

func (c *Controller) loadDiffPhasesWithCacheLocked(target string, keepExisting, cacheable bool, cacheKey diffCacheKey, work func(context.Context, func(model.FileDiff)) (model.FileDiff, error)) {
	if !keepExisting {
		c.vm.CurrentDiff = nil
	}
	c.vm.DiffLoading, c.vm.DiffEnhancing = c.vm.CurrentDiff == nil, false
	generation := c.diffRequest.generation + 1
	var presence views.LFSPresence
	var hasLFSPointer bool
	previewPublished := false
	loadLocked(c, &c.diffRequest, func(ctx context.Context) (model.FileDiff, error) {
		result, err := work(ctx, func(preview model.FileDiff) {
			previewPresence := lfsDiffLocalPresence(target, preview)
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
			_, _, hasLFSPointer = lfs.ParseDiffPointers(result)
			presence = lfsDiffLocalPresence(target, result)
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
			if cacheable && !hasLFSPointer {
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
	services := c.services.Load()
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
				key := makeDiffCacheKey(target, vm.SelectedCommitHash, vm.CompareCommitHash, next.Path, vm.IgnoreWhitespace, "", nil, false, false)
				if !c.hasCachedDiffLocked(key) {
					commit, compare, path := vm.SelectedCommitHash, vm.CompareCommitHash, next.Path
					opts := diff.DiffOptions{Highlight: true, IgnoreWhitespace: vm.IgnoreWhitespace}
					c.startPrefetchLocked(func(ctx context.Context) (func(), error) {
						var result model.FileDiff
						var err error
						if compare != "" {
							result, err = services.diff.GetRangeFileDiff(ctx, target, commit, compare, path, opts)
						} else {
							result, err = services.history.GetCommitFileDiff(ctx, target, commit, path, opts)
						}
						if err != nil {
							return nil, err
						}
						if _, _, isLFS := lfs.ParseDiffPointers(result); isLFS {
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
			if nextHash != "" && !c.hasCachedCommitFilesLocked(repoKey, nextHash) {
				c.startPrefetchLocked(func(ctx context.Context) (func(), error) {
					files, err := services.history.GetCommitFiles(ctx, target, nextHash)
					if err != nil {
						return nil, err
					}
					return func() { c.cacheCommitFilesLocked(repoKey, nextHash, files) }, nil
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
	if err != nil {
		summary, detail := formatGitError(err)
		c.setToastLocked(views.ToastMessage{Kind: views.ToastError, Text: summary, Detail: detail})
	}
}

func formatGitError(err error) (summary, detail string) {
	message := err.Error()
	headline := message
	var gitErr *gitexec.GitError
	if errors.As(err, &gitErr) {
		args := slices.Clone(gitErr.Cmd)
		for i, arg := range args {
			if arg == "" || strings.ContainsAny(arg, "'\"\\") || strings.ContainsFunc(arg, unicode.IsSpace) {
				args[i] = strconv.Quote(arg)
			}
		}
		detail = strings.Join(args, " ") + "\nWorking directory: " + gitErr.Dir
		if strings.TrimSpace(gitErr.Stderr) != "" {
			headline = gitErr.Stderr
			detail += "\n\n" + gitErr.Stderr
		} else {
			if cause := gitErr.Unwrap(); cause != nil {
				headline = cause.Error()
			} else {
				headline = fmt.Sprintf("Git exited with status %d.", gitErr.ExitCode)
			}
			detail += "\n\n" + headline
		}
		if start, end, ok := strings.Cut(message, gitErr.Error()); ok {
			for _, note := range []string{strings.TrimSuffix(strings.TrimSpace(start), ":"), strings.TrimSpace(end)} {
				if note != "" {
					detail += "\n\n" + note
				}
			}
		}
	} else if strings.ContainsAny(message, "\r\n") {
		detail = message
	}
	var hint string
	for line := range strings.SplitSeq(strings.ReplaceAll(headline, "\r", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "git ") {
			if _, rest, ok := strings.Cut(line, " failed:"); ok {
				line = strings.TrimSpace(rest)
			}
		}
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(line, "fatal:"), "error:"))
		if text, ok := strings.CutPrefix(line, "hint:"); ok {
			if hint == "" {
				hint = strings.TrimSpace(text)
			}
			continue
		}
		if line != "" {
			summary = line
			break
		}
	}
	if summary == "" {
		summary = cmp.Or(hint, "Operation failed.")
	}
	if runes := []rune(summary); len(runes) > 120 {
		if detail == "" {
			detail = message
		}
		summary = strings.TrimSpace(string(runes[:119])) + "…"
	}
	return summary, detail
}

func (c *Controller) toastLocked(kind views.ToastKind, message string) {
	c.setToastLocked(views.ToastMessage{Kind: kind, Text: message})
}

func (c *Controller) setToastLocked(toast views.ToastMessage) {
	c.dismissToastLocked()
	c.toastID++
	toast.ID = c.toastID
	c.vm.Toast = &toast
	if toast.Kind == views.ToastError || toast.Detail != "" || toast.BatchReport {
		return
	}
	c.toastTimer = time.AfterFunc(toastDuration, func() {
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

func (c *Controller) cancelOperation() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.opCancel != nil && (c.vm.SyncRunning || c.vm.BatchRunning) {
		c.opCancel()
	}
}

func (c *Controller) canWriteLocked() bool {
	return c.vm.BusyMessage == "" && c.vm.SelectedWorktreePath != ""
}

// A write may partially succeed even when a service returns an error. Always
// refresh its repository, and only reload panes that still show that repository.
func (c *Controller) writeLocked(target, message string, work func(context.Context) error, complete func(error)) {
	repo := c.vm.SelectedRepoPath
	c.runWorkLocked(target, message, repo, false, work, complete)
}

func (c *Controller) writeChangesLocked(target, message string, work func(context.Context) error, complete func(error)) {
	repo := c.vm.SelectedRepoPath
	c.runWorkLocked(target, message, repo, !c.vm.OperationState.InProgress, work, complete)
}

func (c *Controller) runLocked(target, message, refreshRepo string, work func(context.Context) error, complete func(error)) {
	c.runWorkLocked(target, message, refreshRepo, false, work, complete)
}

func (c *Controller) runWorkLocked(target, message, refreshRepo string, changesOnly bool, work func(context.Context) error, complete func(error)) {
	c.stopPrefetchLocked()
	c.vm.BusyMessage = message
	ctx, cancel := context.WithCancel(c.ctx)
	c.opCancel = cancel
	cacheRepo := refreshRepo
	if cacheRepo == "" {
		cacheRepo = target
	}
	if changesOnly {
		c.invalidateWorktreeChangesLocked(cacheRepo)
	} else {
		c.invalidateWorktreeCacheLocked(cacheRepo)
	}
	c.startLocked(func() {
		defer cancel()
		_, err := os.Stat(filepath.Join(target, ".git"))
		if err == nil {
			err = work(ctx)
		}
		if refreshRepo == "" {
			c.change(func() {
				c.opCancel = nil
				c.vm.BusyMessage = ""
				if changesOnly {
					c.invalidateWorktreeChangesLocked(cacheRepo)
				} else {
					c.invalidateWorktreeCacheLocked(cacheRepo)
				}
				if complete != nil {
					complete(err)
				}
				if ctx.Err() == context.Canceled && err != nil {
					c.toastLocked(views.ToastInfo, "Operation cancelled.")
				} else {
					c.showErrorLocked(err)
				}
				c.refreshAfterFocusLocked(nil)
			})
			return
		}

		// Kick off pane reload in parallel with workspace.RefreshRepo when the active
		// worktree still exists on disk (removed worktrees wait for syncReposLocked).
		c.mu.Lock()
		selectedWT := ""
		if c.vm.SelectedRepoPath == refreshRepo {
			selectedWT = c.vm.SelectedWorktreePath
		}
		c.mu.Unlock()
		canEarlyReload := false
		if selectedWT != "" {
			_, statErr := os.Stat(selectedWT)
			canEarlyReload = statErr == nil
		}

		reloadedEarly := false
		if canEarlyReload {
			c.change(func() {
				if changesOnly {
					c.invalidateWorktreeChangesLocked(cacheRepo)
				} else {
					c.invalidateWorktreeCacheLocked(cacheRepo)
				}
				if c.suppressWatcherUntil == nil {
					c.suppressWatcherUntil = make(map[string]time.Time)
				}
				c.suppressWatcherUntil[refreshRepo] = time.Now().Add(watcherEchoWindow)
				if c.vm.SelectedRepoPath == refreshRepo && c.vm.SelectedWorktreePath == selectedWT {
					reloadedEarly = true
					c.vm.Changes = nil
					c.vm.StagedChangeCount = 0
					c.vm.ChangesRevision++
					if changesOnly && !c.vm.OperationState.InProgress {
						c.reloadChangesOnlyLocked()
					} else {
						c.reloadTargetWithFlagsLocked(false, false, false)
					}
				}
			})
		}

		ws := c.services.Load().workspace
		_, refreshErr := ws.RefreshRepo(c.ctx, refreshRepo)
		repos := ws.GetCached()
		c.change(func() {
			c.opCancel = nil
			c.vm.BusyMessage = ""
			if !reloadedEarly {
				if changesOnly {
					c.invalidateWorktreeChangesLocked(cacheRepo)
				} else {
					c.invalidateWorktreeCacheLocked(cacheRepo)
				}
			}
			if c.suppressWatcherUntil == nil {
				c.suppressWatcherUntil = make(map[string]time.Time)
			}
			c.suppressWatcherUntil[refreshRepo] = time.Now().Add(watcherEchoWindow)
			prevWT := c.vm.SelectedWorktreePath
			if ws == c.services.Load().workspace {
				c.syncReposLocked(repos)
			}
			if !reloadedEarly && c.vm.SelectedRepoPath == refreshRepo && c.vm.SelectedWorktreePath == prevWT {
				c.vm.Changes = nil
				c.vm.StagedChangeCount = 0
				c.vm.ChangesRevision++
				if changesOnly && !c.vm.OperationState.InProgress {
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
				c.showErrorLocked(errors.Join(err, refreshErr))
			}
			c.refreshAfterFocusLocked([]string{refreshRepo})
		})
	})
}

func (c *Controller) batch(group, operation string) {
	c.update(func() bool {
		if c.vm.BusyMessage != "" {
			return false
		}
		var paths []string
		for _, repo := range c.repos {
			if group == "" || repo.Group == group {
				paths = append(paths, repo.Path)
			}
		}
		if len(paths) == 0 {
			return false
		}
		for _, repo := range paths {
			c.invalidateWorktreeCacheLocked(repo)
		}
		if c.vm.Toast != nil && c.vm.Toast.BatchReport {
			c.dismissToastLocked()
		}
		c.batchStarted = time.Now()
		c.vm.BatchRunning, c.vm.LastBatch = true, nil
		c.vm.BatchProgress = &model.BatchProgress{Operation: operation, Total: len(paths)}
		c.vm.BusyMessage = "Fetching repositories…"
		ws := c.services.Load().workspace
		work := ws.BatchFetch
		if operation == "pull" {
			c.vm.BusyMessage = "Pulling repositories…"
			work = ws.BatchPullFF
		}
		ctx, cancel := context.WithCancel(c.ctx)
		c.opCancel = cancel
		c.startLocked(func() {
			defer cancel()
			result, err := work(ctx, paths)
			repos := ws.GetCached()
			c.change(func() {
				c.opCancel = nil
				for _, repo := range paths {
					c.invalidateWorktreeCacheLocked(repo)
				}
				c.vm.BatchRunning, c.vm.BusyMessage = false, ""
				c.vm.BatchProgress = &model.BatchProgress{Operation: operation, Completed: len(result.Items), Total: len(paths)}
				c.vm.LastBatch = &result
				if ws == c.services.Load().workspace {
					c.syncReposLocked(repos)
				}
				if slices.Contains(paths, c.vm.SelectedRepoPath) {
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
				if result.Failed > 0 || result.Skipped > 0 {
					kind = views.ToastWarn
				}
				c.setToastLocked(views.ToastMessage{Kind: kind, BatchReport: kind == views.ToastWarn,
					Text: fmt.Sprintf("Batch %s finished (%d succeeded, %d failed, %d skipped).",
						operation, result.Succeeded, result.Failed, result.Skipped)})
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
		target, service, message := c.vm.SelectedWorktreePath, c.services.Load().diff.StageFiles, "Staging files…"
		if unstage {
			service, message = c.services.Load().diff.UnstageFiles, "Unstaging files…"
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
		target, service, message := c.vm.SelectedWorktreePath, c.services.Load().diff.StageFiles, "Staging files…"
		if unstage {
			service, message = c.services.Load().diff.UnstageFiles, "Unstaging files…"
		}
		c.writeChangesLocked(target, message, func(ctx context.Context) error { return service(ctx, target, paths) }, nil)
		return true
	})
}

func (c *Controller) stageHunk(hunk model.DiffHunk, unstage bool) {
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.MiddleTab != views.TabChanges || c.vm.SelectedStash != nil || c.vm.CurrentDiff == nil ||
			c.vm.SelectedFileStaged != unstage {
			return false
		}
		index := slices.IndexFunc(c.vm.CurrentDiff.Hunks, func(candidate model.DiffHunk) bool {
			return candidate.Header == hunk.Header && candidate.OldStart == hunk.OldStart && candidate.NewStart == hunk.NewStart
		})
		if index < 0 {
			return false
		}
		target, path := c.vm.SelectedWorktreePath, c.vm.SelectedFilePath
		currentHunk := c.vm.CurrentDiff.Hunks[index]
		c.writeChangesLocked(target, "Applying hunk to the index…", func(ctx context.Context) error {
			return c.services.Load().diff.StageHunk(ctx, target, path, currentHunk, unstage)
		}, nil)
		return true
	})
}

func (c *Controller) discardHunk(hunk model.DiffHunk) {
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.MiddleTab != views.TabChanges || c.vm.SelectedStash != nil || c.vm.CurrentDiff == nil ||
			c.vm.SelectedFilePath == "" || c.vm.SelectedFileStaged || c.vm.OperationState.InProgress || c.vm.CurrentDiff.Status == "?" {
			return false
		}
		index := slices.IndexFunc(c.vm.CurrentDiff.Hunks, func(candidate model.DiffHunk) bool {
			return candidate.Header == hunk.Header && candidate.OldStart == hunk.OldStart && candidate.NewStart == hunk.NewStart
		})
		if index < 0 {
			return false
		}
		target, path := c.vm.SelectedWorktreePath, c.vm.SelectedFilePath
		currentHunk := c.vm.CurrentDiff.Hunks[index]
		c.writeChangesLocked(target, "Discarding hunk…", func(ctx context.Context) error {
			return c.services.Load().diff.DiscardHunk(ctx, target, path, currentHunk)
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
	return c.canWriteLocked() && c.vm.MiddleTab == views.TabChanges && c.vm.SelectedStash == nil && !c.vm.OperationState.InProgress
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
		target := c.vm.SelectedWorktreePath
		c.writeChangesLocked(target, "Discarding changes…", func(ctx context.Context) error {
			return c.services.Load().diff.DiscardFiles(ctx, target, paths)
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
		if !c.vm.CanCommit() {
			return false
		}
		target := c.vm.SelectedWorktreePath
		opts := diff.CommitOptions{Message: c.vm.CommitMessage, Amend: c.vm.Amend}
		subjectEdit, descriptionEdit := c.vm.InputEdits.CommitSubject, c.vm.InputEdits.CommitDescription
		clearDraftLocked := func() {
			if c.vm.SelectedWorktreePath == target && c.vm.InputEdits.CommitSubject == subjectEdit &&
				c.vm.InputEdits.CommitDescription == descriptionEdit && c.vm.Amend == opts.Amend {
				c.setCommitDraftLocked("", "")
				c.vm.Amend = false
			}
		}
		c.vm.Committing = true
		committed, pushed := false, false
		c.writeLocked(target, "Committing…", func(ctx context.Context) error {
			if _, err := c.services.Load().diff.Commit(ctx, target, opts); err != nil {
				return err
			}
			committed = true
			if !pushAfter {
				return nil
			}
			shouldPush := false
			c.change(func() {
				c.vm.Committing = false
				clearDraftLocked()
				if c.vm.SelectedWorktreePath == target {
					shouldPush = true
					c.vm.Pushing, c.vm.SyncRunning = true, true
					c.vm.BusyMessage = "Pushing…"
				}
			})
			if !shouldPush {
				return nil
			}
			pushed = true
			_, err := c.services.Load().diff.Push(ctx, target, diff.PushOptions{})
			return err
		}, func(err error) {
			c.vm.Committing, c.vm.Pushing, c.vm.SyncRunning = false, false, false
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
	target := c.vm.SelectedWorktreePath
	c.vm.Pushing, c.vm.SyncRunning = true, true
	c.writeLocked(target, "Pushing…", func(ctx context.Context) error {
		_, err := c.services.Load().diff.Push(ctx, target, diff.PushOptions{})
		return err
	}, func(err error) {
		c.vm.Pushing, c.vm.SyncRunning = false, false
		if err == nil {
			c.toastLocked(views.ToastSuccess, "Branch pushed.")
		}
	})
	return true
}

func (c *Controller) OpenMR() {
	c.openTarget(func(ctx context.Context, target string) error {
		url, err := c.services.Load().diff.BuildMRURL(ctx, target, "")
		if err != nil {
			return err
		}
		return exec.CommandContext(ctx, "open", url).Run()
	})
}

func (c *Controller) openExternalApp(appName string) {
	c.openTarget(func(ctx context.Context, target string) error {
		return c.services.Load().external.OpenExternalApp(ctx, target, appName)
	})
}

func (c *Controller) openExternal(tool workspace.ExternalTool) {
	c.openTarget(func(ctx context.Context, target string) error {
		return c.services.Load().external.OpenExternal(ctx, target, tool)
	})
}

func (c *Controller) openTarget(open func(context.Context, string) error) {
	c.update(func() bool {
		if path := c.vm.SelectedWorktreePath; path != "" {
			c.startLocked(func() {
				if err := open(c.ctx, path); err != nil {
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
	c.vm.HealthLoading = true
	loadLocked(c, &c.healthRequest, func(ctx context.Context) (model.HealthReport, error) {
		return c.services.Load().health.CheckRepo(gitexec.WithBackground(ctx), repo)
	}, func(report model.HealthReport, err error) {
		c.vm.HealthLoading, c.vm.HealthReport = false, &report
		c.healthStatus[repo] = report.Status
		c.syncReposLocked(slices.Clone(c.repos))
		c.showErrorLocked(err)
	})
}

func (c *Controller) runMaintenance() {
	c.update(func() bool {
		if !c.canWriteLocked() || !c.vm.HealthModalOpen || c.vm.HealthLoading || c.vm.HealthReport == nil {
			return false
		}
		repo, id, opts := c.vm.SelectedRepoPath, c.healthModalID, c.vm.MaintenanceOpts
		c.vm.MaintenanceRunning, c.vm.MaintenanceResult = true, nil
		c.maintenanceStarted, c.maintenanceModalID = time.Now(), id
		refreshRepo := repo
		if opts.DryRun {
			refreshRepo = ""
		}
		var result *model.MaintenanceResult
		c.runLocked(repo, "Running repository maintenance…", refreshRepo, func(ctx context.Context) error {
			value, err := c.services.Load().health.RunMaintenance(ctx, repo, opts)
			result = &value
			return err
		}, func(err error) {
			c.vm.MaintenanceRunning = false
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
		repo, id := c.vm.SelectedRepoPath, c.worktreeModalID
		c.vm.WorktreeError = ""
		c.writeLocked(repo, "Creating worktree…", func(ctx context.Context) error {
			_, err := c.services.Load().worktree.Create(ctx, repo, worktree.CreateOptions{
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
		// The first attempt always asks Git to check safety. Only a dirty
		// rejection can enable the destructive confirmation on retry.
		force = force && c.vm.WorktreeForceConfirm
		repo, id := c.vm.SelectedRepoPath, c.worktreeModalID
		c.vm.WorktreeError = ""
		c.writeLocked(repo, "Removing worktree…", func(ctx context.Context) error {
			return c.services.Load().worktree.SafeRemove(ctx, repo, target.Path, worktree.RemoveOptions{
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
