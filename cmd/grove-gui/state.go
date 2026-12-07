package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"grove/cmd/grove-gui/views"
	"grove/internal/config"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/eventbus"
	"grove/internal/core/health"
	"grove/internal/core/history"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
)

const commitPageSize = 200

type Controller struct {
	mu           sync.Mutex
	vm           views.ViewModel
	repos        []model.RepoSummary
	healthStatus map[string]model.HealthStatus

	cfg         *config.Config
	cfgPath     string
	savingFonts bool
	bus         *eventbus.Bus
	workspace   *workspace.Service
	worktree    *worktree.Service
	diff        *diff.Service
	history     *history.Service
	health      *health.Service
	branch      *branch.Service
	stash       *stash.Service

	ctx    context.Context
	cancel context.CancelFunc
	jobs   sync.WaitGroup

	onChange           func()
	onDirtyCountChange func(int)
	dirtyChanged       chan struct{}
	themeOverride      bool
	pendingFocus       string

	changesRequest, branchRequest, diffRequest                             request
	historyRequest, commitFilesRequest, commitDetailRequest, healthRequest request
	branchStateRequest                                                     request
	stashFilesRequest                                                      request
	batchStarted, maintenanceStarted                                       time.Time
	worktreeModalID, healthModalID                                         uint64
	branchModalID                                                          uint64
	actionDialogID                                                         uint64
	maintenanceModalID                                                     uint64
	diffForced                                                             bool
}

func NewController(cfg *config.Config, bus *eventbus.Bus, ws *workspace.Service, wt *worktree.Service, diffs *diff.Service, hist *history.Service, h *health.Service, branches *branch.Service, stashes *stash.Service, cfgPath string, onChange func(), onDirtyCountChange func(int)) *Controller {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Controller{
		cfg: cfg, cfgPath: cfgPath, bus: bus, workspace: ws, worktree: wt, diff: diffs, history: hist, health: h, branch: branches, stash: stashes,
		ctx: ctx, cancel: cancel, onChange: onChange, onDirtyCountChange: onDirtyCountChange,
		dirtyChanged: make(chan struct{}, 1), healthStatus: make(map[string]model.HealthStatus),
		vm: views.ViewModel{
			CollapsedGroups: make(map[string]bool), ExpandedRepos: make(map[string]bool),
			FileTreeMode: true, HistoryAllBranches: true, HistorySortOrder: model.SortByDate,
			InspectorTab: views.TabInspectorChanges, MaintenanceOpts: model.MaintenanceOptions{DryRun: true},
			RepoOperations: make(map[string]model.RepoOperationKind),
			UIFontSize:     cfg.UI.FontSize, MonoFontSize: cfg.UI.MonoFontSize,
		},
	}
	events, unsubscribe := c.bus.Subscribe(2*c.cfg.ScanConcurrency + 32)
	c.startLocked(func() {
		defer unsubscribe()
		c.listen(events)
	})
	return c
}

func (c *Controller) Close() {
	c.mu.Lock()
	c.cancel()
	c.mu.Unlock()
	c.jobs.Wait()
}

// update holds the state lock only for in-memory work. Callbacks can take snapshots.
func (c *Controller) update(apply func() bool) {
	c.mu.Lock()
	changed := c.ctx.Err() == nil && apply()
	c.mu.Unlock()
	if changed && c.onChange != nil {
		c.onChange()
	}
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
			c.update(func() bool {
				switch ev.Type {
				case model.EventRepoUpdated:
					if ev.Repo == nil {
						return false
					}
					if repo := c.repoLocked(ev.RepoPath); repo != nil && !ev.Repo.ScannedAt.After(repo.ScannedAt) {
						return false
					}
					c.syncReposLocked()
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
	}
}

func repoDirty(repo model.RepoSummary) bool {
	return repo.StagedCount+repo.UnstagedCount+repo.UntrackedCount > 0 ||
		slices.ContainsFunc(repo.Worktrees, func(wt model.WorktreeInfo) bool { return wt.IsDirty })
}

func repoWarns(repo model.RepoSummary) bool {
	return repo.HealthStatus == model.HealthWarn || repo.HealthStatus == model.HealthError
}

func (c *Controller) syncReposLocked() {
	// Bus notifications may be dropped when its buffer is full. Reconcile from
	// the sorted service cache here and again at the end of each operation.
	c.repos = c.workspace.GetCached()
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

func (c *Controller) Snapshot() views.ViewModel {
	c.mu.Lock()
	vm, repos := c.vm, c.repos
	vm.CollapsedGroups = maps.Clone(vm.CollapsedGroups)
	vm.ExpandedRepos = maps.Clone(vm.ExpandedRepos)
	vm.RepoOperations = maps.Clone(vm.RepoOperations)
	c.mu.Unlock()

	// Published service results are replaced as a whole. Copy them outside the
	// lock so a forced large diff never stalls action or result delivery.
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
	vm.BranchChanges = slices.Clone(vm.BranchChanges)
	vm.Commits = slices.Clone(vm.Commits)
	for i := range vm.Commits {
		cloneCommit(&vm.Commits[i])
	}
	vm.SelectedCommitDetail = copyPointer(vm.SelectedCommitDetail)
	if vm.SelectedCommitDetail != nil {
		cloneCommit(vm.SelectedCommitDetail)
	}
	vm.CommitFiles = slices.Clone(vm.CommitFiles)
	vm.Branches = slices.Clone(vm.Branches)
	vm.Tags = slices.Clone(vm.Tags)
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
	value = strings.ToLower(value)
	for _, char := range term {
		_, after, found := strings.Cut(value, string(char))
		if !found {
			return false
		}
		value = after
	}
	return true
}

func (c *Controller) Actions() views.Actions {
	return views.Actions{
		SetSearch:        func(q string) { c.change(func() { c.vm.SearchQuery = q }) },
		SetFilter:        func(f views.FilterMode) { c.change(func() { c.vm.Filter = f }) },
		ToggleGroup:      func(name string) { c.change(func() { c.vm.CollapsedGroups[name] = !c.vm.CollapsedGroups[name] }) },
		ToggleRepoExpand: func(path string) { c.change(func() { c.vm.ExpandedRepos[path] = !c.vm.ExpandedRepos[path] }) },
		SelectRepo:       func(path string) { c.selectTarget(path, "") },
		SelectWorktree:   c.selectTarget,
		RefreshAll:       func() { c.refresh(true) },
		RefreshSelected:  func() { c.refresh(false) },
		BatchFetch:       func(group string) { c.batch(group, "fetch", c.workspace.BatchFetch) },
		BatchPullFF:      func(group string) { c.batch(group, "pull", c.workspace.BatchPullFF) },

		SetMiddleTab:       c.setTab,
		ToggleFileTreeMode: func() { c.change(func() { c.vm.FileTreeMode = !c.vm.FileTreeMode }) },
		SetFileFilter:      func(q string) { c.change(func() { c.vm.FileFilter = q }) },
		SelectFile:         func(path string, staged bool) { c.selectFile(path, staged, false) },
		ForceLoadDiff:      c.forceDiff,
		ToggleSideBySide:   func() { c.change(func() { c.vm.SideBySide = !c.vm.SideBySide }) },
		StageFile:          func(path string) { c.stage(&path, false) },
		UnstageFile:        func(path string) { c.stage(&path, true) },
		StageAll:           func() { c.stage(nil, false) },
		UnstageAll:         func() { c.stage(nil, true) },
		StageHunk:          c.stageHunk,
		RequestDiscard:     c.requestDiscard,
		ConfirmDiscard:     c.confirmDiscard,
		CancelDiscard:      func() { c.change(func() { c.vm.DiscardConfirmPath = "" }) },
		SetCommitMessage:   func(msg string) { c.change(func() { c.vm.CommitMessage = msg }) },
		SetAmend:           func(amend bool) { c.change(func() { c.vm.Amend = amend }) },
		Commit:             c.commit,
		Push:               c.push,
		OpenMR:             c.OpenMR,

		SetCommitSearch:          c.setCommitSearch,
		ToggleHistoryAllBranches: c.toggleHistoryAllBranches,
		SetHistoryBranch:         c.setHistoryBranch,
		SetHistorySortOrder:      c.setHistorySortOrder,
		SetCommitInspectorTab: func(tab views.CommitInspectorTab) {
			c.update(func() bool {
				if tab > views.TabInspectorCommit || tab == c.vm.InspectorTab {
					return false
				}
				c.vm.InspectorTab = tab
				return true
			})
		},
		ShowCommitCopied:      func(short string) { c.change(func() { c.toastLocked(views.ToastSuccess, "Copied "+short) }) },
		LoadMoreCommits:       c.loadMoreCommits,
		SelectCommit:          c.selectCommit,
		SelectCommitFile:      func(path string) { c.selectFile(path, false, true) },
		OpenExternal:          c.openExternal,
		OpenFileExternal:      func(path string) { c.openFile(path, false) },
		RevealFileInFinder:    func(path string) { c.openFile(path, true) },
		FileHistory:           c.setCommitFileFilter,
		ClearCommitFileFilter: func() { c.setCommitFileFilter("") },
		ShowCopied:            func(label string) { c.change(func() { c.toastLocked(views.ToastSuccess, "Copied "+label) }) },
		CopyCommitMessage:     c.copyCommitMessage,
		OpenActionDialog:      c.openActionDialog,
		CloseActionDialog:     func() { c.change(func() { c.vm.ActionDialog = nil }) },
		SubmitActionDialog:    c.submitActionDialog,
		PushBranch:            c.pushBranch,
		CherryPickCommit:      c.cherryPick,
		RevertCommit:          c.revert,
		SelectStash:           c.selectStash,
		CloseStash:            func() { c.change(c.closeStashLocked) },
		ApplyStash:            func(item model.StashItem) { c.runStash(item, false) },
		PopStash:              func(item model.StashItem) { c.runStash(item, true) },
		AdjustUIFontSize:      func(delta int) { c.adjustFontSizes(delta, 0, false) },
		AdjustMonoFontSize:    func(delta int) { c.adjustFontSizes(0, delta, false) },
		IncreaseFontSize:      func() { c.adjustFontSizes(1, 1, false) },
		DecreaseFontSize:      func() { c.adjustFontSizes(-1, -1, false) },
		ResetFontSizes:        func() { c.adjustFontSizes(0, 0, true) },
		FetchSelected:         func() { c.fetchRepo("") },
		PullSelected:          func(strategy model.PullStrategy) { c.pullRepo("", strategy) },
		FetchRepo:             c.fetchRepo,
		PullRepo:              c.pullRepo,
		FastForwardUpstream:   func() { c.fastForwardBranch("") },
		OpenBranchModal:       c.openBranchModal,
		CloseBranchModal:      func() { c.change(c.closeBranchModalLocked) },
		SetBranchModalAction:  c.setBranchModalAction,
		SetBranchModalNoFF:    func(noFF bool) { c.change(func() { c.vm.BranchModalNoFF = noFF }) },
		SwitchBranch:          c.switchBranch,
		FastForwardBranch:     c.fastForwardBranch,
		MergeBranch:           c.mergeBranch,
		RebaseBranch:          c.rebaseBranch,
		ContinueOperation:     c.continueOperation,
		AbortOperation:        c.abortOperation,

		OpenHealthModal:       c.openHealth,
		CloseHealthModal:      func() { c.change(c.closeHealthLocked) },
		UpdateMaintenanceOpts: func(opts model.MaintenanceOptions) { c.change(func() { c.vm.MaintenanceOpts = opts }) },
		RunMaintenance:        c.runMaintenance,

		OpenCreateWorktreeModal: func() { c.openWorktree("create", "") },
		OpenRemoveWorktreeModal: func(wt model.WorktreeInfo) { c.openWorktree("remove", wt.Path) },
		CloseWorktreeModal:      func() { c.change(c.closeWorktreeLocked) },
		CreateWorktree:          c.createWorktree,
		ConfirmRemoveWorktree:   c.removeWorktree,

		DismissToast: func() { c.change(func() { c.vm.Toast = nil }) },
		ToggleTheme: func() {
			c.change(func() {
				c.themeOverride = true
				c.vm.DarkMode = !c.vm.DarkMode
			})
		},
	}
}

func (c *Controller) setSystemAppearance(dark bool) {
	c.update(func() bool {
		if c.themeOverride || c.vm.DarkMode == dark {
			return false
		}
		c.vm.DarkMode = dark
		return true
	})
}

func (c *Controller) OnWindowFocus() {
	c.update(func() bool {
		if c.vm.SelectedRepoPath == "" || c.vm.Scanning {
			return false
		}
		if c.vm.BusyMessage != "" {
			c.pendingFocus = c.vm.SelectedRepoPath
			return false
		}
		return c.refreshLocked(false)
	})
}

func (c *Controller) refresh(all bool) {
	c.update(func() bool { return c.refreshLocked(all) })
}

func (c *Controller) refreshLocked(all bool) bool {
	path := c.vm.SelectedRepoPath
	if c.vm.BusyMessage != "" || (!all && path == "") {
		return false
	}
	c.vm.Scanning, c.vm.BusyMessage = true, "Refreshing repository…"
	if all {
		c.vm.BusyMessage = "Scanning repositories…"
	}
	c.startLocked(func() {
		var err error
		var operations map[string]model.RepoOperationKind
		if all {
			var repos []model.RepoSummary
			repos, err = c.workspace.ScanAll(c.ctx)
			if err == nil {
				operations = c.scanRepoOperations(repos)
			}
		} else {
			_, err = c.workspace.RefreshRepo(c.ctx, path)
		}
		c.change(func() {
			c.vm.Scanning, c.vm.BusyMessage, c.vm.LastScanAt = false, "", time.Now()
			if operations != nil {
				c.vm.RepoOperations = operations
			}
			c.syncReposLocked()
			c.showErrorLocked(err)
			if c.vm.SelectedRepoPath != "" && (all || c.vm.SelectedRepoPath == path) {
				c.reloadTargetLocked()
				if c.vm.HealthModalOpen {
					c.loadHealthLocked()
				}
			}
		})
	})
	return true
}

func (c *Controller) refreshAfterFocusLocked(refreshed []string) {
	path := c.pendingFocus
	c.pendingFocus = ""
	if path != "" && path == c.vm.SelectedRepoPath && !slices.Contains(refreshed, path) {
		c.refreshLocked(false)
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
	c.vm.SelectedRepo, c.vm.SelectedWorktreePath = repo, worktreePath
	c.vm.SelectedRepoPath, c.vm.SelectedWorktree = "", nil
	if repo != nil {
		c.vm.SelectedRepoPath, c.vm.SelectedWorktree = repo.Path, findWorktree(repo, worktreePath)
	}
	c.vm.Changes, c.vm.BranchChanges, c.vm.BranchBase = nil, nil, ""
	c.vm.CommitMessage, c.vm.Amend, c.vm.DiscardConfirmPath = "", false, ""
	c.closeHealthLocked()
	c.closeWorktreeLocked()
	c.closeBranchModalLocked()
	c.vm.ActionDialog = nil
	c.closeStashLocked()
	c.vm.Stashes = nil
	c.vm.Branches, c.vm.Tags, c.vm.OperationState = nil, nil, model.RepoOperationState{}
	c.vm.RebaseStep, c.vm.RebaseTotal = 0, 0
	c.vm.HistoryBranchRef, c.vm.FileFilter, c.vm.CommitFileFilter = "", "", ""
	c.clearHistoryLocked()
	c.reloadTargetLocked()
}

func (c *Controller) reloadTargetLocked() {
	c.changesRequest.stop()
	c.branchRequest.stop()
	c.diffRequest.stop()
	c.vm.CurrentDiff, c.vm.DiffLoading = nil, false
	c.loadBranchStateLocked()
	target := c.vm.SelectedWorktreePath
	if target == "" {
		return
	}
	loadLocked(c, &c.changesRequest, func(ctx context.Context) ([]model.FileChange, error) {
		return c.diff.ListChanges(ctx, target)
	}, func(changes []model.FileChange, err error) {
		c.vm.Changes = changes
		c.showErrorLocked(err)
		if c.vm.MiddleTab == views.TabChanges {
			c.reloadDiffLocked(changes)
		}
	})
	switch c.vm.MiddleTab {
	case views.TabBranch:
		c.loadBranchLocked()
	case views.TabHistory:
		c.loadHistoryLocked(true)
		if c.vm.SelectedStash == nil {
			c.reloadDiffLocked(c.vm.CommitFiles)
		}
	}
}

func (c *Controller) setTab(tab views.MiddleTab) {
	c.update(func() bool {
		if (tab == c.vm.MiddleTab && c.vm.SelectedStash == nil) || tab > views.TabHistory {
			return false
		}
		c.vm.MiddleTab, c.vm.DiscardConfirmPath, c.vm.FileFilter = tab, "", ""
		c.closeStashLocked()
		c.clearDiffLocked()
		c.branchRequest.stop()
		c.clearHistoryLocked()
		if c.vm.SelectedWorktreePath == "" {
			return true
		}
		switch tab {
		case views.TabBranch:
			c.loadBranchLocked()
		case views.TabHistory:
			c.loadHistoryLocked(true)
		}
		return true
	})
}

func (c *Controller) loadBranchLocked() {
	path := c.vm.SelectedWorktreePath
	c.vm.BranchBase, c.vm.BranchChanges = "", nil
	type branchData struct {
		base    string
		changes []model.FileChange
	}
	loadLocked(c, &c.branchRequest, func(ctx context.Context) (branchData, error) {
		base := c.worktree.DetectDefaultBranch(ctx, path)
		changes, err := c.diff.GetBranchDiff(ctx, path, base)
		return branchData{base, changes}, err
	}, func(result branchData, err error) {
		c.vm.BranchBase, c.vm.BranchChanges = result.base, result.changes
		c.showErrorLocked(err)
		c.reloadDiffLocked(result.changes)
	})
}

func (c *Controller) clearHistoryLocked() {
	c.historyRequest.stop()
	c.commitFilesRequest.stop()
	c.commitDetailRequest.stop()
	c.vm.Commits, c.vm.HasMoreCommits, c.vm.CommitMaxLanes = nil, false, 0
	c.vm.SelectedCommitHash, c.vm.SelectedCommitDetail, c.vm.CommitFiles = "", nil, nil
	c.vm.CommitFilesLoading = false
	if c.vm.SelectedStash == nil {
		c.clearDiffLocked()
	}
}

func (c *Controller) setCommitSearch(query string) {
	c.update(func() bool {
		if query == c.vm.CommitSearch {
			return false
		}
		c.vm.CommitSearch = query
		if strings.HasPrefix(c.vm.HistoryBranchRef, "refs/tags/") {
			c.vm.HistoryBranchRef = ""
		}
		c.restartHistoryLocked()
		return true
	})
}

func (c *Controller) loadMoreCommits() {
	c.update(func() bool {
		if c.vm.MiddleTab != views.TabHistory || !c.vm.HasMoreCommits || c.historyRequest.cancel != nil {
			return false
		}
		c.loadHistoryLocked(false)
		return true
	})
}

func (c *Controller) loadHistoryLocked(reset bool) {
	path := c.vm.SelectedWorktreePath
	query := history.CommitQuery{
		Limit: commitPageSize + 1, Search: strings.TrimSpace(c.vm.CommitSearch),
		AllBranches: c.vm.HistoryAllBranches, Ref: c.vm.HistoryBranchRef, SortOrder: c.vm.HistorySortOrder,
		FilePath: c.vm.CommitFileFilter,
	}
	head := c.vm.SelectedRepo.HeadSHA
	if c.vm.SelectedWorktree != nil {
		head = c.vm.SelectedWorktree.HeadSHA
	}
	if strings.HasPrefix(query.Ref, "refs/tags/") {
		// Resolve annotated tags through the core's commit lookup as well.
		loadLocked(c, &c.historyRequest, func(ctx context.Context) (model.CommitItem, error) {
			return c.history.GetCommitDetail(ctx, path, query.Ref)
		}, func(detail model.CommitItem, err error) {
			if err != nil {
				c.showErrorLocked(err)
				return
			}
			c.vm.Commits = []model.CommitItem{detail}
			c.vm.CommitMaxLanes = history.BuildGraph(c.vm.Commits, head)
			if c.vm.SelectedCommitHash == detail.Hash {
				c.vm.SelectedCommitDetail = &c.vm.Commits[0]
			} else {
				c.selectCommitLocked(detail.Hash, true)
			}
		})
		return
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
	if !reset {
		query.Skip = len(c.vm.Commits)
	}
	var previous []model.CommitItem
	if !reset {
		previous = c.vm.Commits
	}
	type historyPage struct {
		commits  []model.CommitItem
		hasMore  bool
		maxLanes int
	}
	loadLocked(c, &c.historyRequest, func(ctx context.Context) (historyPage, error) {
		items, err := c.history.ListCommits(ctx, path, query)
		if err != nil {
			return historyPage{}, err
		}
		commits := slices.Concat(previous, items[:min(len(items), commitPageSize)])
		return historyPage{commits, len(items) > commitPageSize, history.BuildGraph(commits, head)}, nil
	}, func(page historyPage, err error) {
		if err != nil {
			c.vm.HasMoreCommits = false
			c.showErrorLocked(err)
			return
		}
		c.vm.Commits, c.vm.HasMoreCommits, c.vm.CommitMaxLanes = page.commits, page.hasMore, page.maxLanes
	})
}

func (c *Controller) toggleHistoryAllBranches() {
	c.change(func() {
		c.vm.HistoryAllBranches = !c.vm.HistoryAllBranches
		c.vm.HistoryBranchRef = ""
		c.restartHistoryLocked()
	})
}

func (c *Controller) setHistoryBranch(ref string) {
	c.update(func() bool {
		if c.vm.MiddleTab == views.TabHistory && c.vm.HistoryAllBranches && c.vm.HistoryBranchRef == ref && c.vm.SelectedStash == nil {
			return false
		}
		if tag, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
			if !slices.ContainsFunc(c.vm.Tags, func(t model.TagInfo) bool { return t.Name == tag }) {
				return false
			}
			c.vm.CommitSearch = ""
		} else if ref != "" && !slices.ContainsFunc(c.vm.Branches, func(b model.BranchInfo) bool { return b.FullRef == ref }) {
			return false
		}
		if c.vm.MiddleTab != views.TabHistory {
			c.branchRequest.stop()
			c.vm.MiddleTab, c.vm.DiscardConfirmPath, c.vm.FileFilter = views.TabHistory, "", ""
		}
		c.vm.HistoryBranchRef = ref
		c.closeStashLocked()
		if strings.HasPrefix(ref, "refs/tags/") {
			c.vm.CommitFileFilter = ""
		}
		c.vm.HistoryAllBranches = true
		c.restartHistoryLocked()
		return true
	})
}

func (c *Controller) setHistorySortOrder(order model.CommitSortOrder) {
	c.update(func() bool {
		if (order != model.SortByDate && order != model.SortByTopo) || order == c.vm.HistorySortOrder {
			return false
		}
		c.vm.HistorySortOrder = order
		c.restartHistoryLocked()
		return true
	})
}

func (c *Controller) restartHistoryLocked() {
	if c.vm.MiddleTab == views.TabHistory {
		c.clearHistoryLocked()
		if c.vm.SelectedWorktreePath != "" {
			c.loadHistoryLocked(true)
		}
	}
}

func (c *Controller) selectCommit(hash string) {
	c.update(func() bool {
		return c.selectCommitLocked(hash, false)
	})
}

func (c *Controller) selectCommitLocked(hash string, detailLoaded bool) bool {
	if c.vm.MiddleTab != views.TabHistory || hash == "" || (c.vm.SelectedCommitHash == hash && c.vm.SelectedStash == nil) {
		return false
	}
	idx := slices.IndexFunc(c.vm.Commits, func(item model.CommitItem) bool { return item.Hash == hash })
	if idx < 0 && (c.vm.SelectedCommitDetail == nil || !slices.Contains(c.vm.SelectedCommitDetail.Parents, hash)) {
		return false
	}
	path := c.vm.SelectedWorktreePath
	c.closeStashLocked()
	c.vm.SelectedCommitHash, c.vm.SelectedCommitDetail, c.vm.CommitFiles = hash, nil, nil
	c.vm.FileFilter = ""
	c.vm.CommitFilesLoading = true
	if idx >= 0 {
		c.vm.SelectedCommitDetail = &c.vm.Commits[idx]
	}
	c.clearDiffLocked()
	if !detailLoaded {
		var graph *model.CommitGraphRow
		if idx >= 0 {
			graph = c.vm.Commits[idx].Graph
		}
		loadLocked(c, &c.commitDetailRequest, func(ctx context.Context) (model.CommitItem, error) {
			return c.history.GetCommitDetail(ctx, path, hash)
		}, func(detail model.CommitItem, err error) {
			if err == nil {
				detail.Graph = graph
				c.vm.SelectedCommitDetail = &detail
			}
			c.showErrorLocked(err)
		})
	}
	loadLocked(c, &c.commitFilesRequest, func(ctx context.Context) ([]model.FileChange, error) {
		return c.history.GetCommitFiles(ctx, path, hash)
	}, func(files []model.FileChange, err error) {
		c.vm.CommitFiles = files
		c.vm.CommitFilesLoading = false
		c.showErrorLocked(err)
	})
	return true
}

func hasFile(files []model.FileChange, path string, staged bool) bool {
	return slices.ContainsFunc(files, func(file model.FileChange) bool {
		return file.Path == path && file.Staged == staged
	})
}

func (c *Controller) selectFile(path string, staged, fromHistory bool) {
	c.update(func() bool {
		if fromHistory != (c.vm.MiddleTab == views.TabHistory) {
			return false
		}
		files := c.vm.Changes
		switch c.vm.MiddleTab {
		case views.TabBranch:
			files = c.vm.BranchChanges
		case views.TabHistory:
			files = c.vm.CommitFiles
			if c.vm.SelectedStash != nil {
				files = c.vm.StashFiles
			}
		}
		sameFile := c.vm.SelectedFilePath == path && c.vm.SelectedFileStaged == staged
		if !hasFile(files, path, staged) || (sameFile && (c.vm.DiffLoading || c.vm.CurrentDiff != nil)) {
			return false
		}
		c.vm.SelectedFilePath, c.vm.SelectedFileStaged = path, staged
		c.diffForced = false
		c.loadDiffLocked()
		return true
	})
}

func (c *Controller) clearDiffLocked() {
	c.diffRequest.stop()
	c.vm.SelectedFilePath, c.vm.SelectedFileStaged = "", false
	c.vm.CurrentDiff, c.vm.DiffLoading, c.diffForced = nil, false, false
}

func (c *Controller) reloadDiffLocked(files []model.FileChange) {
	if hasFile(files, c.vm.SelectedFilePath, c.vm.SelectedFileStaged) {
		c.loadDiffLocked()
	} else {
		c.clearDiffLocked()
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

func (c *Controller) loadDiffLocked() {
	target, path := c.vm.SelectedWorktreePath, c.vm.SelectedFilePath
	tab, base, commit := c.vm.MiddleTab, c.vm.BranchBase, c.vm.SelectedCommitHash
	stashed := c.vm.SelectedStash
	options := diff.DiffOptions{Staged: c.vm.SelectedFileStaged, Force: c.diffForced, Highlight: true}
	c.vm.CurrentDiff, c.vm.DiffLoading = nil, true
	loadLocked(c, &c.diffRequest, func(ctx context.Context) (model.FileDiff, error) {
		if stashed != nil {
			ref, err := c.resolveStash(ctx, target, *stashed)
			if err != nil {
				return model.FileDiff{}, err
			}
			return c.stash.GetFileDiff(ctx, target, ref, path, options)
		}
		switch tab {
		case views.TabBranch:
			return c.diff.GetBranchFileDiff(ctx, target, base, path, options)
		case views.TabHistory:
			return c.history.GetCommitFileDiff(ctx, target, commit, path, options)
		default:
			return c.diff.GetFileDiff(ctx, target, path, options)
		}
	}, func(result model.FileDiff, err error) {
		c.vm.DiffLoading = false
		if err == nil {
			c.vm.CurrentDiff = &result
		}
		c.showErrorLocked(err)
	})
}

func (c *Controller) showErrorLocked(err error) {
	if err != nil {
		c.toastLocked(views.ToastError, err.Error())
	}
}

func (c *Controller) toastLocked(kind views.ToastKind, message string) {
	c.vm.Toast = &views.ToastMessage{Kind: kind, Text: message}
}

func (c *Controller) canWriteLocked() bool {
	return c.vm.BusyMessage == "" && c.vm.SelectedWorktreePath != ""
}

// A write may partially succeed even when a service returns an error. Always
// refresh its repository, and only reload panes that still show that repository.
func (c *Controller) writeLocked(target, message string, work func(context.Context) error, complete func(error)) {
	repo := c.vm.SelectedRepoPath
	c.runLocked(target, message, repo, work, complete)
}

func (c *Controller) runLocked(target, message, refreshRepo string, work func(context.Context) error, complete func(error)) {
	c.vm.BusyMessage = message
	c.startLocked(func() {
		_, err := os.Stat(filepath.Join(target, ".git"))
		if err == nil {
			err = work(c.ctx)
		}
		var refreshErr error
		if refreshRepo != "" {
			_, refreshErr = c.workspace.RefreshRepo(c.ctx, refreshRepo)
		}
		c.change(func() {
			c.vm.BusyMessage = ""
			if refreshRepo != "" {
				c.syncReposLocked()
				if c.vm.SelectedRepoPath == refreshRepo {
					c.vm.Changes = nil
					c.reloadTargetLocked()
				}
			}
			if complete != nil {
				complete(err)
			}
			c.showErrorLocked(errors.Join(err, refreshErr))
			c.refreshAfterFocusLocked([]string{refreshRepo})
		})
	})
}

func (c *Controller) batch(group, operation string, work func(context.Context, []string) (model.BatchResult, error)) {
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
		c.batchStarted = time.Now()
		c.vm.BatchRunning, c.vm.LastBatch = true, nil
		c.vm.BatchProgress = &model.BatchProgress{Operation: operation, Total: len(paths)}
		c.vm.BusyMessage = "Fetching repositories…"
		if operation == "pull" {
			c.vm.BusyMessage = "Pulling repositories…"
		}
		c.startLocked(func() {
			result, err := work(c.ctx, paths)
			c.change(func() {
				c.vm.BatchRunning, c.vm.BusyMessage = false, ""
				c.vm.BatchProgress = &model.BatchProgress{Operation: operation, Completed: len(result.Items), Total: len(paths)}
				c.vm.LastBatch = &result
				c.syncReposLocked()
				if slices.Contains(paths, c.vm.SelectedRepoPath) {
					c.vm.Changes = nil
					c.reloadTargetLocked()
				}
				c.refreshAfterFocusLocked(nil)
				if err != nil {
					c.showErrorLocked(err)
					return
				}
				kind := views.ToastSuccess
				if result.Failed > 0 || result.Skipped > 0 {
					kind = views.ToastWarn
				}
				c.toastLocked(kind, fmt.Sprintf("Batch %s finished (%d succeeded, %d failed, %d skipped).",
					operation, result.Succeeded, result.Failed, result.Skipped))
			})
		})
		return true
	})
}

func (c *Controller) stage(path *string, unstage bool) {
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.MiddleTab != views.TabChanges {
			return false
		}
		var paths []string
		for _, file := range c.vm.Changes {
			if file.Staged != unstage || (path != nil && *path != file.Path) {
				continue
			}
			paths = append(paths, file.Path)
			if file.Status == "R" && file.OldPath != "" {
				paths = append(paths, file.OldPath)
			}
		}
		if len(paths) == 0 {
			return false
		}
		target, service, message := c.vm.SelectedWorktreePath, c.diff.StageFiles, "Staging files…"
		if unstage {
			service, message = c.diff.UnstageFiles, "Unstaging files…"
		}
		c.writeLocked(target, message, func(ctx context.Context) error { return service(ctx, target, paths) }, nil)
		return true
	})
}

func (c *Controller) stageHunk(hunk model.DiffHunk, unstage bool) {
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.MiddleTab != views.TabChanges || c.vm.CurrentDiff == nil ||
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
		c.writeLocked(target, "Applying hunk to the index…", func(ctx context.Context) error {
			return c.diff.StageHunk(ctx, target, path, currentHunk, unstage)
		}, nil)
		return true
	})
}

func (c *Controller) requestDiscard(path string) {
	c.update(func() bool {
		if !c.canWriteLocked() || c.vm.MiddleTab != views.TabChanges || !hasFile(c.vm.Changes, path, false) {
			return false
		}
		c.vm.DiscardConfirmPath = path
		return true
	})
}

func (c *Controller) confirmDiscard() {
	c.update(func() bool {
		path := c.vm.DiscardConfirmPath
		if !c.canWriteLocked() || path == "" || c.vm.MiddleTab != views.TabChanges {
			return false
		}
		c.vm.DiscardConfirmPath = ""
		if !hasFile(c.vm.Changes, path, false) {
			return true
		}
		target := c.vm.SelectedWorktreePath
		c.writeLocked(target, "Discarding changes…", func(ctx context.Context) error {
			return c.diff.DiscardFiles(ctx, target, []string{path})
		}, nil)
		return true
	})
}

func (c *Controller) commit() {
	c.update(func() bool {
		if !c.canWriteLocked() {
			return false
		}
		target := c.vm.SelectedWorktreePath
		opts := diff.CommitOptions{Message: c.vm.CommitMessage, Amend: c.vm.Amend}
		c.vm.Committing = true
		c.writeLocked(target, "Committing…", func(ctx context.Context) error {
			_, err := c.diff.Commit(ctx, target, opts)
			return err
		}, func(err error) {
			c.vm.Committing = false
			if err == nil {
				if c.vm.SelectedWorktreePath == target && c.vm.CommitMessage == opts.Message && c.vm.Amend == opts.Amend {
					c.vm.CommitMessage, c.vm.Amend = "", false
				}
				c.toastLocked(views.ToastSuccess, "Commit created.")
			}
		})
		return true
	})
}

func (c *Controller) push() {
	c.update(func() bool {
		if !c.canWriteLocked() {
			return false
		}
		target := c.vm.SelectedWorktreePath
		c.vm.Pushing = true
		c.writeLocked(target, "Pushing…", func(ctx context.Context) error {
			_, err := c.diff.Push(ctx, target, diff.PushOptions{})
			return err
		}, func(err error) {
			c.vm.Pushing = false
			if err == nil {
				c.toastLocked(views.ToastSuccess, "Branch pushed.")
			}
		})
		return true
	})
}

func (c *Controller) OpenMR() {
	c.openTarget(func(ctx context.Context, target string) error {
		url, err := c.diff.BuildMRURL(ctx, target, "")
		if err != nil {
			return err
		}
		return exec.CommandContext(ctx, "open", url).Run()
	})
}

func (c *Controller) openExternal(tool workspace.ExternalTool) {
	c.openTarget(func(ctx context.Context, target string) error {
		return c.workspace.OpenExternal(ctx, target, tool)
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
		return c.health.CheckRepo(ctx, repo)
	}, func(report model.HealthReport, err error) {
		c.vm.HealthLoading, c.vm.HealthReport = false, &report
		c.healthStatus[repo] = report.Status
		c.syncReposLocked()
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
			value, err := c.health.RunMaintenance(ctx, repo, opts)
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
			_, err := c.worktree.Create(ctx, repo, worktree.CreateOptions{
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
			return c.worktree.SafeRemove(ctx, repo, target.Path, worktree.RemoveOptions{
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
