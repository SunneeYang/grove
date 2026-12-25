package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"golang.org/x/sync/errgroup"

	groveapp "grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/config"
	"grove/internal/core/auth"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/history"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
	"grove/internal/remote/netscan"
	"grove/internal/remote/peer"
	remoteruntime "grove/internal/remote/runtime"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

func (s *serveServer) dispatch(ctx context.Context, method string, rawParams json.RawMessage) (any, error) {
	if s.beforeDispatch != nil {
		if err := s.beforeDispatch(ctx, method); err != nil {
			return nil, err
		}
	}
	switch method {
	case "initialize":
		_, cfg, _ := s.snapshotState()
		_, statErr := os.Stat(s.configPath)
		return map[string]any{
			"protocolVersion": serveProtocolVersion,
			"groveVersion":    groveSidecarVersion,
			"configPath":      s.configPath,
			"configExists":    statErr == nil,
			"needsOnboarding": cfg.NeedsOnboarding(),
			"tempMediaDir":    s.tempMediaDir,
		}, nil

	// Workspace
	case "workspace.scan":
		return s.handleWorkspaceScan(ctx, rawParams)
	case "workspace.refreshRepo":
		return s.handleWorkspaceRefreshRepo(ctx, rawParams)
	case "workspace.addRoot":
		return s.handleWorkspaceAddRoot(ctx, rawParams)
	case "workspace.setRoots":
		return s.handleWorkspaceSetRoots(ctx, rawParams)
	case "workspace.batchFetch":
		return s.handleWorkspaceBatch(ctx, rawParams, false)
	case "workspace.batchPullFF":
		return s.handleWorkspaceBatch(ctx, rawParams, true)
	case "workspace.cancelBatch":
		return map[string]any{"cancelled": s.cancelAllBatches()}, nil
	case "workspace.setRepoSort":
		return s.handleWorkspaceSetRepoSort(rawParams)
	case "workspace.togglePinRepo":
		return s.handleWorkspaceTogglePinRepo(rawParams)
	case "workspace.hideRepo":
		return s.handleWorkspaceHideEntry(rawParams, false)
	case "workspace.hideDir":
		return s.handleWorkspaceHideEntry(rawParams, true)
	case "workspace.unhideEntry":
		return s.handleWorkspaceUnhideEntry(rawParams)

	// Repo
	case "repo.loadSnapshot":
		return s.handleRepoLoadSnapshot(ctx, rawParams)
	case "repo.loadTags":
		return s.handleRepoLoadTags(ctx, rawParams)
	case "repo.scanOperations":
		return s.handleRepoScanOperations(ctx, rawParams)

	// Diff
	case "diff.listChanges":
		return s.handleDiffListChanges(ctx, rawParams)
	case "diff.getFile":
		return s.handleDiffGetFile(ctx, rawParams)
	case "diff.computePixel":
		return s.handleDiffComputePixel(ctx, rawParams)
	case "diff.getCommitFiles":
		return s.handleDiffGetCommitFiles(ctx, rawParams)
	case "diff.getRangeFiles", "diff.getRangeDiff":
		return s.handleDiffGetRangeFiles(ctx, rawParams)
	case "diff.getContent":
		return s.handleDiffGetContent(ctx, rawParams)
	case "diff.stage":
		return s.handleDiffStage(ctx, rawParams, true)
	case "diff.unstage":
		return s.handleDiffStage(ctx, rawParams, false)
	case "diff.stageHunk":
		return s.handleDiffStageHunk(ctx, rawParams)
	case "diff.discardHunk":
		return s.handleDiffDiscardHunk(ctx, rawParams)
	case "diff.discardFiles":
		return s.handleDiffDiscardFiles(ctx, rawParams)
	case "diff.commit":
		return s.handleDiffCommit(ctx, rawParams)
	case "diff.push":
		return s.handleDiffPush(ctx, rawParams)
	case "diff.buildMRURL":
		return s.handleDiffBuildMRURL(ctx, rawParams)

	// History
	case "history.listCommits":
		return s.handleHistoryListCommits(ctx, rawParams)
	case "history.searchCommits":
		return s.handleHistorySearchCommits(ctx, rawParams)
	case "history.getCommitDetail":
		return s.handleHistoryGetCommitDetail(ctx, rawParams)

	// Branch
	case "branch.list":
		return s.handleBranchList(ctx, rawParams)
	case "branch.checkout":
		return s.handleBranchCheckout(ctx, rawParams, false)
	case "branch.stashAndSwitch":
		return s.handleBranchCheckout(ctx, rawParams, true)
	case "branch.create":
		return s.handleBranchCreate(ctx, rawParams)
	case "branch.rename":
		return s.handleBranchRename(ctx, rawParams)
	case "branch.delete":
		return s.handleBranchDelete(ctx, rawParams)
	case "branch.merge":
		return s.handleBranchMerge(ctx, rawParams)
	case "branch.rebase":
		return s.handleBranchRebase(ctx, rawParams)
	case "branch.checkConflicts":
		return s.handleBranchCheckConflicts(ctx, rawParams)
	case "branch.fastForward":
		return s.handleBranchFastForward(ctx, rawParams)
	case "branch.pull":
		return s.handleBranchPull(ctx, rawParams)
	case "branch.continueOp":
		return s.handleBranchContinueOp(ctx, rawParams)
	case "branch.skipOp":
		return s.handleBranchSkipOp(ctx, rawParams)
	case "branch.abortOp":
		return s.handleBranchAbortOp(ctx, rawParams)
	case "branch.resolveConflict":
		return s.handleBranchResolveConflict(ctx, rawParams)
	case "branch.cherryPick":
		return s.handleBranchCherryPick(ctx, rawParams)
	case "branch.tagCreate":
		return s.handleBranchTagCreate(ctx, rawParams)
	case "branch.tagDelete":
		return s.handleBranchTagDelete(ctx, rawParams)
	case "branch.tagPush":
		return s.handleBranchTagPush(ctx, rawParams)

	// Worktree
	case "worktree.list":
		return s.handleWorktreeList(ctx, rawParams)
	case "worktree.create":
		return s.handleWorktreeCreate(ctx, rawParams)
	case "worktree.safeRemove":
		return s.handleWorktreeSafeRemove(ctx, rawParams)

	// Git Flow
	case "gitflow.detect":
		return s.handleGitFlowDetect(ctx, rawParams)
	case "gitflow.init":
		return s.handleGitFlowInit(ctx, rawParams)
	case "gitflow.start":
		return s.handleGitFlowStart(ctx, rawParams)
	case "gitflow.finish":
		return s.handleGitFlowFinish(ctx, rawParams)

	// Stash
	case "stash.list":
		return s.handleStashList(ctx, rawParams)
	case "stash.create":
		return s.handleStashCreate(ctx, rawParams)
	case "stash.apply":
		return s.handleStashRefOp(ctx, rawParams, "apply")
	case "stash.pop":
		return s.handleStashRefOp(ctx, rawParams, "pop")
	case "stash.drop":
		return s.handleStashRefOp(ctx, rawParams, "drop")
	case "stash.files":
		return s.handleStashFiles(ctx, rawParams)

	// LFS
	case "lfs.status":
		return s.handleLFSStatus(ctx, rawParams)
	case "lfs.files":
		return s.handleLFSFiles(ctx, rawParams)
	case "lfs.locks":
		return s.handleLFSLocks(ctx, rawParams)
	case "lfs.lock":
		return s.handleLFSLock(ctx, rawParams, true)
	case "lfs.unlock":
		return s.handleLFSLock(ctx, rawParams, false)
	case "lfs.pull":
		return s.handleLFSPull(ctx, rawParams)
	case "lfs.track":
		return s.handleLFSTrack(ctx, rawParams, true)
	case "lfs.untrack":
		return s.handleLFSTrack(ctx, rawParams, false)
	case "lfs.prune":
		return s.handleLFSPrune(ctx, rawParams)

	// Health
	case "health.inspect":
		return s.handleHealthInspect(ctx, rawParams)
	case "health.apply":
		return s.handleHealthApply(ctx, rawParams)

	// Config
	case "config.get":
		cfg := s.latestConfig()
		_, statErr := os.Stat(s.configPath)
		return map[string]any{
			"config":          &cfg,
			"configPath":      s.configPath,
			"configExists":    statErr == nil,
			"needsOnboarding": cfg.NeedsOnboarding(),
			"repoSort":        effectiveRepoSort(&cfg),
			"pinnedRepos":     nonNilSlice(pinnedReposForHost(groveapp.LocalHostID, &cfg)),
			"hiddenEntries":   nonNilSlice(allHiddenEntryDTOs(&cfg)),
		}, nil
	case "config.save":
		return s.handleConfigSave(rawParams)
	case "config.setFileTreeMode":
		return s.handleConfigSetFileTreeMode(rawParams)

	// Auth
	case "auth.toolchainStatus":
		return s.handleAuthToolchainStatus(ctx, rawParams)
	case "auth.identityGet":
		return s.handleAuthIdentityGet(ctx, rawParams)
	case "auth.identitySet":
		return s.handleAuthIdentitySet(ctx, rawParams)
	case "auth.credentialsList":
		return s.handleAuthCredentialsList(ctx, rawParams)
	case "auth.credentialsStore":
		return s.handleAuthCredentialsStore(ctx, rawParams)
	case "auth.credentialsDelete":
		return s.handleAuthCredentialsDelete(ctx, rawParams)
	case "auth.sshKeysList":
		return s.handleAuthSSHKeysList(rawParams)
	case "auth.sshKeyGenerate":
		return s.handleAuthSSHKeyGenerate(ctx, rawParams)
	case "auth.sshKeyTest":
		return s.handleAuthSSHKeyTest(ctx, rawParams)

	// Remote Hosts & Peer Server
	case "remote.listHosts":
		return s.handleRemoteListHosts()
	case "remote.refreshHost":
		return s.handleRemoteRefreshHost(ctx, rawParams)
	case "remote.fetchHost":
		return s.handleRemoteFetchHost(ctx, rawParams)
	case "remote.reconnectHost":
		return s.handleRemoteReconnectHost(rawParams)
	case "remote.disconnectHost":
		return s.handleRemoteDisconnectHost(rawParams)
	case "remote.upgradeHost":
		return s.handleRemoteUpgradeHost(ctx, rawParams)
	case "remote.pairPeer":
		return s.handleRemotePairPeer(ctx, rawParams)
	case "remote.probeSSH":
		return s.handleRemoteProbeSSH(ctx, rawParams)
	case "remote.saveHost":
		return s.handleRemoteSaveHost(rawParams)
	case "remote.removeHost":
		return s.handleRemoteRemoveHost(rawParams)
	case "remote.toggleHost":
		return s.handleRemoteToggleHost(rawParams)
	case "remote.serverStatus":
		return s.handleRemoteServerStatus()
	case "remote.rescanInterfaces":
		return s.handleRemoteRescanInterfaces()
	case "remote.toggleServer":
		return s.handleRemoteToggleServer(rawParams)
	case "remote.saveServer":
		return s.handleRemoteSaveServer(rawParams)
	case "remote.generatePairingInvite":
		return s.handleRemoteGeneratePairingInvite(rawParams)
	case "remote.cancelPairingInvite":
		return s.handleRemoteCancelPairingInvite()
	case "remote.revokeClient":
		return s.handleRemoteRevokeClient(rawParams)

	default:
		return nil, &rpcError{Code: rpcCodeMethodNotFound, Message: fmt.Sprintf("method not found: %s", method)}
	}
}

func decodeParams[T any](raw json.RawMessage) (T, error) {
	var out T
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return out, nil
	}
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return out, &rpcError{Code: rpcCodeInvalidParams, Message: "invalid params: " + err.Error()}
	}
	return out, nil
}

func invalidParams(msg string) error {
	return &rpcError{Code: rpcCodeInvalidParams, Message: msg}
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func branchOpResponse(res model.BranchOpResult, err error) (any, error) {
	if err == nil {
		return map[string]any{"result": res}, nil
	}
	if res.HasConflicts {
		return map[string]any{"result": res, "error": err.Error()}, nil
	}
	return nil, err
}

// --- Workspace ---

func (s *serveServer) handleWorkspaceScan(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Background bool `json:"background"`
	}](raw)
	if err != nil {
		return nil, err
	}
	svc, cfg, _ := s.snapshotState()

	discovered, err := svc.Workspace.Discover(ctx)
	if err != nil {
		return nil, err
	}
	filteredLocations := make([]workspace.RepoLocation, 0, len(discovered))
	for _, loc := range discovered {
		if groveapp.RepoHidden(groveapp.LocalHostID, model.RepoSummary{Name: loc.Name, Group: loc.Group, Path: loc.Path}, cfg) {
			continue
		}
		filteredLocations = append(filteredLocations, loc)
	}
	if len(filteredLocations) > 0 {
		_ = s.sendNotification("workspace.discovered", map[string]any{
			"repos": filteredLocations,
		})
	}

	events, unsubscribe := s.bus.Subscribe(max(16, len(filteredLocations)+4))
	doneForward := make(chan struct{})
	go func() {
		defer close(doneForward)
		for event := range events {
			if event.Type != model.EventRepoUpdated || event.Repo == nil {
				continue
			}
			if groveapp.RepoHidden(groveapp.LocalHostID, *event.Repo, cfg) {
				continue
			}
			_ = s.sendNotification("workspace.repoUpdated", map[string]any{
				"repo": *event.Repo,
			})
		}
	}()

	scanCtx := ctx
	if p.Background {
		scanCtx = workspace.WithSharedScanCache(ctx)
	}
	repos, err := svc.Workspace.ScanAll(scanCtx)
	unsubscribe()
	<-doneForward
	if err != nil {
		return nil, err
	}
	repos = groveapp.FilterVisibleRepos(groveapp.LocalHostID, repos, cfg)
	if s.watchCoord != nil {
		s.watchCoord.QueueRepos(repos, false)
	}
	s.ensureRemoteManager().SetLocalRepos(repos)
	return map[string]any{
		"repos":           nonNilSlice(repos),
		"config":          cfg,
		"needsOnboarding": cfg.NeedsOnboarding(),
		"repoSort":        effectiveRepoSort(cfg),
		"pinnedRepos":     nonNilSlice(pinnedReposForHost(groveapp.LocalHostID, cfg)),
		"hiddenEntries":   nonNilSlice(allHiddenEntryDTOs(cfg)),
	}, nil
}

func (s *serveServer) handleWorkspaceRefreshRepo(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID     string `json:"hostId"`
		RepoPath   string `json:"repoPath"`
		Fetch      bool   `json:"fetch"`
		Background bool   `json:"background"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	if p.Fetch {
		res, fetchErr := svc.Workspace.BatchFetch(ctx, []string{p.RepoPath})
		if fetchErr != nil {
			return nil, fetchErr
		}
		for _, item := range res.Items {
			if item.Error != "" {
				return nil, fmt.Errorf("fetch %s: %s", p.RepoPath, item.Error)
			}
		}
	}
	refreshCtx := ctx
	if p.Background && !p.Fetch {
		refreshCtx = gitexec.WithBackground(workspace.WithSharedScanCache(ctx))
	}
	repo, err := svc.Workspace.RefreshRepo(refreshCtx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"repo": repo}, nil
}

func (s *serveServer) handleWorkspaceAddRoot(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Path string `json:"path"`
	}](raw)
	if err != nil {
		return nil, err
	}
	root := strings.TrimSpace(p.Path)
	if root == "" {
		return nil, invalidParams("path is required")
	}
	expanded, err := expandConfigPath(root)
	if err != nil {
		return nil, err
	}
	expanded = filepath.Clean(expanded)

	s.configMu.Lock()
	defer s.configMu.Unlock()

	next := s.latestConfig()
	if !slices.Contains(next.Roots, expanded) {
		next.Roots = append(next.Roots, expanded)
	}
	if err := next.Normalize(); err != nil {
		return nil, err
	}
	if err := s.configSaver.SaveNow(s.configPath, &next); err != nil {
		return nil, err
	}
	s.applyConfigLocked(&next)
	return map[string]any{
		"config":          &next,
		"roots":           next.Roots,
		"needsOnboarding": next.NeedsOnboarding(),
	}, nil
}

func normalizeServeRoots(rawRoots []string) ([]string, error) {
	roots := make([]string, 0, len(rawRoots))
	for _, rawRoot := range rawRoots {
		trimmed := strings.TrimSpace(rawRoot)
		if trimmed == "" {
			continue
		}
		expanded, expErr := expandConfigPath(trimmed)
		if expErr != nil {
			return nil, expErr
		}
		cleaned := filepath.Clean(expanded)
		if !slices.Contains(roots, cleaned) {
			roots = append(roots, cleaned)
		}
	}
	return roots, nil
}

func (s *serveServer) handleWorkspaceSetRoots(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Roots  []string `json:"roots"`
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}](raw)
	if err != nil {
		return nil, err
	}
	hasDelta := len(p.Add) > 0 || len(p.Remove) > 0
	var (
		roots  []string
		add    []string
		remove []string
	)
	if hasDelta {
		if add, err = normalizeServeRoots(p.Add); err != nil {
			return nil, err
		}
		if remove, err = normalizeServeRoots(p.Remove); err != nil {
			return nil, err
		}
	} else {
		if roots, err = normalizeServeRoots(p.Roots); err != nil {
			return nil, err
		}
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	next := s.latestConfig()
	if hasDelta {
		merged := make([]string, 0, len(next.Roots)+len(add))
		for _, existing := range next.Roots {
			if !slices.Contains(remove, existing) && !slices.Contains(merged, existing) {
				merged = append(merged, existing)
			}
		}
		for _, candidate := range add {
			if !slices.Contains(remove, candidate) && !slices.Contains(merged, candidate) {
				merged = append(merged, candidate)
			}
		}
		next.Roots = merged
	} else {
		next.Roots = roots
	}
	if err := next.Normalize(); err != nil {
		return nil, err
	}
	if err := s.configSaver.SaveNow(s.configPath, &next); err != nil {
		return nil, err
	}
	s.applyConfigLocked(&next)
	return map[string]any{
		"config":          &next,
		"roots":           next.Roots,
		"needsOnboarding": next.NeedsOnboarding(),
	}, nil
}

func (s *serveServer) visibleBatchPathsForHost(
	ctx context.Context,
	hid string,
	svc *groveapp.Services,
	rm *remoteruntime.Manager,
	cfg *config.Config,
	explicitPaths []string,
) ([]string, error) {
	var (
		candidates []model.RepoSummary
		hadSource  bool
	)
	if rm != nil {
		if snap, ok := rm.Snapshot(hid); ok && len(snap.Repos) > 0 {
			candidates = snap.Repos
			hadSource = true
		}
	}
	if !hadSource {
		if cached := svc.Workspace.GetCached(); len(cached) > 0 {
			candidates = cached
			hadSource = true
		}
	}
	if !hadSource && len(explicitPaths) == 0 {
		discovered, err := svc.Workspace.Discover(ctx)
		if err != nil {
			return nil, err
		}
		candidates = make([]model.RepoSummary, len(discovered))
		for i, loc := range discovered {
			candidates[i] = model.RepoSummary{Name: loc.Name, Group: loc.Group, Path: loc.Path}
		}
	}

	if len(explicitPaths) > 0 {
		byPath := make(map[string]model.RepoSummary, len(candidates))
		for _, r := range candidates {
			byPath[cleanHostCachePath(hid, r.Path)] = r
		}
		paths := make([]string, 0, len(explicitPaths))
		for _, rawPath := range explicitPaths {
			p := strings.TrimSpace(rawPath)
			if p == "" {
				continue
			}
			repo, ok := byPath[cleanHostCachePath(hid, p)]
			if !ok {
				repo = model.RepoSummary{Path: p, Name: remotepath.Base(p)}
			}
			if groveapp.RepoHidden(hid, repo, cfg) {
				continue
			}
			paths = append(paths, p)
		}
		return paths, nil
	}

	visible := groveapp.FilterVisibleRepos(hid, candidates, cfg)
	paths := make([]string, 0, len(visible))
	for _, repo := range visible {
		paths = append(paths, repo.Path)
	}
	return paths, nil
}

func (s *serveServer) handleWorkspaceBatch(ctx context.Context, raw json.RawMessage, pullFF bool) (any, error) {
	p, err := decodeParams[struct {
		HostID    string   `json:"hostId"`
		HostScope string   `json:"hostScope"`
		Paths     []string `json:"paths"`
	}](raw)
	if err != nil {
		return nil, err
	}

	op := "fetch"
	if pullFF {
		op = "pull"
	}

	scope := strings.TrimSpace(p.HostScope)
	if strings.EqualFold(scope, "all") {
		scope = ""
	}
	explicitHost := strings.TrimSpace(p.HostID)

	_, cfg, _ := s.snapshotState()
	rm := s.ensureRemoteManager()

	batchCtx, batchCancel := context.WithCancel(ctx)
	batchID := s.registerBatchCancel(batchCancel)
	defer func() {
		s.unregisterBatchCancel(batchID)
		batchCancel()
	}()

	type hostBatchTarget struct {
		hostID string
		svc    *groveapp.Services
		paths  []string
	}
	var targets []hostBatchTarget

	if explicitHost != "" || scope != "" || len(p.Paths) > 0 {
		targetHost := cmp.Or(explicitHost, scope)
		svc, hid, err := s.servicesForHost(targetHost)
		if err != nil {
			return nil, err
		}
		paths, err := s.visibleBatchPathsForHost(batchCtx, hid, svc, rm, cfg, p.Paths)
		if err != nil {
			return nil, err
		}
		if len(paths) > 0 {
			targets = append(targets, hostBatchTarget{hostID: hid, svc: svc, paths: paths})
		}
	} else {
		snaps := rm.Snapshots()
		if len(snaps) == 0 {
			svc, hid, err := s.servicesForHost(groveapp.LocalHostID)
			if err != nil {
				return nil, err
			}
			paths, err := s.visibleBatchPathsForHost(batchCtx, hid, svc, rm, cfg, nil)
			if err != nil {
				return nil, err
			}
			if len(paths) > 0 {
				targets = append(targets, hostBatchTarget{hostID: hid, svc: svc, paths: paths})
			}
		} else {
			for _, snap := range snaps {
				if !snap.IsLocal && snap.Status != groveapp.HostOnline {
					continue
				}
				svc, hid, svcErr := s.servicesForHost(snap.Meta.ID)
				if svcErr != nil || svc == nil {
					continue
				}
				paths, pathErr := s.visibleBatchPathsForHost(batchCtx, hid, svc, rm, cfg, nil)
				if pathErr != nil {
					if snap.IsLocal {
						return nil, pathErr
					}
					continue
				}
				if len(paths) > 0 {
					targets = append(targets, hostBatchTarget{hostID: hid, svc: svc, paths: paths})
				}
			}
		}
	}

	type batchItemResultDTO struct {
		model.BatchItemResult
		HostID string `json:"hostId,omitempty"`
	}
	type batchResultDTO struct {
		Operation string               `json:"Operation"`
		Items     []batchItemResultDTO `json:"Items"`
		Succeeded int                  `json:"Succeeded"`
		Failed    int                  `json:"Failed"`
		Skipped   int                  `json:"Skipped"`
	}

	if len(targets) == 0 {
		return map[string]any{
			"result": batchResultDTO{Operation: op, Items: []batchItemResultDTO{}},
		}, nil
	}

	totalRepos := 0
	for _, t := range targets {
		totalRepos += len(t.paths)
	}
	var completed atomic.Int64
	singleTarget := len(targets) == 1

	var (
		mu       sync.Mutex
		combined = batchResultDTO{Operation: op, Items: make([]batchItemResultDTO, 0, totalRepos)}
		eg, gctx = errgroup.WithContext(batchCtx)
	)
	for _, target := range targets {
		t := target
		eg.Go(func() error {
			bus := s.bus
			if t.hostID != groveapp.LocalHostID {
				bus = rm.BusForHost(t.hostID)
			}
			events, unsubscribe := bus.Subscribe(max(16, len(t.paths)+2))
			doneForward := make(chan struct{})
			go func() {
				defer close(doneForward)
				for event := range events {
					if event.Type != model.EventBatchProgress || event.Batch == nil {
						continue
					}
					bp := *event.Batch
					if bp.Operation != op {
						continue
					}
					status := "succeeded"
					switch {
					case bp.Item.Skipped:
						status = "skipped"
					case bp.Item.Error != "":
						status = "failed"
					}
					repo := bp.Item.RepoPath
					if repo == "" {
						repo = bp.Item.RepoName
					}
					doneVal := bp.Completed
					totalVal := bp.Total
					if !singleTarget {
						doneVal = int(completed.Add(1))
						totalVal = totalRepos
					}
					_ = s.sendNotification("batch.progress", map[string]any{
						"hostId":    t.hostID,
						"done":      doneVal,
						"total":     totalVal,
						"repo":      repo,
						"repoName":  bp.Item.RepoName,
						"operation": bp.Operation,
						"status":    status,
						"output":    bp.Item.Output,
						"error":     bp.Item.Error,
					})
				}
			}()

			var (
				res    model.BatchResult
				runErr error
			)
			if pullFF {
				res, runErr = t.svc.Workspace.BatchPullFF(gctx, t.paths)
			} else {
				res, runErr = t.svc.Workspace.BatchFetch(gctx, t.paths)
			}
			unsubscribe()
			<-doneForward
			s.invalidateHostRepoCaches(t.hostID, t.paths...)
			if runErr != nil {
				return runErr
			}

			mu.Lock()
			for _, item := range res.Items {
				combined.Items = append(combined.Items, batchItemResultDTO{
					BatchItemResult: item,
					HostID:          t.hostID,
				})
			}
			combined.Succeeded += res.Succeeded
			combined.Failed += res.Failed
			combined.Skipped += res.Skipped
			mu.Unlock()
			return nil
		})
	}
	if err := eg.Wait(); err != nil {
		return nil, err
	}
	return map[string]any{"result": combined}, nil
}

func (s *serveServer) handleWorkspaceSetRepoSort(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Mode string `json:"mode"`
	}](raw)
	if err != nil {
		return nil, err
	}
	mode := strings.TrimSpace(p.Mode)
	if mode != config.RepoSortGroup && mode != config.RepoSortActive {
		return nil, invalidParams("mode must be 'group' or 'active'")
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	next := s.latestConfig()
	next.UI.RepoSort = mode
	if err := s.saveAndSyncConfigLocked(next); err != nil {
		return nil, err
	}
	return map[string]any{
		"repoSort": next.UI.RepoSort,
		"config":   &next,
	}, nil
}

func (s *serveServer) handleWorkspaceTogglePinRepo(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	repoPath := strings.TrimSpace(p.RepoPath)
	if repoPath == "" || hasControlChars(repoPath) {
		return nil, invalidParams("repoPath is required and must not contain control characters")
	}
	hid := remoteruntime.FormatHostIDOrLocal(p.HostID)

	s.configMu.Lock()
	defer s.configMu.Unlock()

	next := s.latestConfig()
	list, ok := hostPinnedList(&next, hid)
	if !ok {
		return nil, invalidParams(fmt.Sprintf("host %q not found", hid))
	}

	beforeLen := len(*list)
	*list = slices.DeleteFunc(*list, func(v string) bool {
		return strings.TrimSpace(v) == repoPath ||
			groveapp.RepoPinned(groveapp.LocalHostID, repoPath, &config.Config{Groups: config.GroupsConfig{PinnedRepos: []string{v}}})
	})
	pinned := len(*list) == beforeLen
	if pinned {
		*list = append(*list, repoPath)
	}
	if err := s.saveAndSyncConfigLocked(next); err != nil {
		return nil, err
	}
	rm := s.ensureRemoteManager()
	return map[string]any{
		"hostId":      hid,
		"pinned":      pinned,
		"pinnedRepos": nonNilSlice(pinnedReposForHost(hid, &next)),
		"hosts":       toHostSnapshotDTOs(rm.Snapshots(), &next),
		"config":      &next,
	}, nil
}

func (s *serveServer) handleWorkspaceHideEntry(raw json.RawMessage, isDir bool) (any, error) {
	p, err := decodeParams[struct {
		HostID     string `json:"hostId"`
		RepoPath   string `json:"repoPath"`
		DirOrGroup string `json:"dirOrGroup"`
	}](raw)
	if err != nil {
		return nil, err
	}
	value := strings.TrimSpace(p.RepoPath)
	if isDir {
		value = strings.TrimSpace(p.DirOrGroup)
	}
	if value == "" || hasControlChars(value) {
		if isDir {
			return nil, invalidParams("dirOrGroup is required and must not contain control characters")
		}
		return nil, invalidParams("repoPath is required and must not contain control characters")
	}
	hid := remoteruntime.FormatHostIDOrLocal(p.HostID)

	s.configMu.Lock()
	defer s.configMu.Unlock()

	next := s.latestConfig()
	list, ok := hostVisibilityList(&next, hid, isDir)
	if !ok {
		return nil, invalidParams(fmt.Sprintf("host %q not found", hid))
	}
	exists := false
	for _, existing := range *list {
		if strings.TrimSpace(existing) == value {
			exists = true
			break
		}
	}
	if !exists {
		*list = append(*list, value)
		if err := s.saveAndSyncConfigLocked(next); err != nil {
			return nil, err
		}
	}
	rm := s.ensureRemoteManager()
	return map[string]any{
		"hostId":        hid,
		"hiddenEntries": nonNilSlice(allHiddenEntryDTOs(&next)),
		"hosts":         toHostSnapshotDTOs(rm.Snapshots(), &next),
		"config":        &next,
	}, nil
}

func (s *serveServer) handleWorkspaceUnhideEntry(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID string `json:"hostId"`
		Value  string `json:"value"`
		IsDir  bool   `json:"isDir"`
	}](raw)
	if err != nil {
		return nil, err
	}
	val := strings.TrimSpace(p.Value)
	if val == "" {
		return nil, invalidParams("value is required")
	}
	hid := remoteruntime.FormatHostIDOrLocal(p.HostID)

	s.configMu.Lock()
	defer s.configMu.Unlock()

	next := s.latestConfig()
	list, ok := hostVisibilityList(&next, hid, p.IsDir)
	if !ok {
		return nil, invalidParams(fmt.Sprintf("host %q not found", hid))
	}
	beforeLen := len(*list)
	*list = slices.DeleteFunc(*list, func(v string) bool {
		return strings.TrimSpace(v) == val
	})
	removed := len(*list) != beforeLen
	if removed {
		if err := s.saveAndSyncConfigLocked(next); err != nil {
			return nil, err
		}
	}
	rm := s.ensureRemoteManager()
	return map[string]any{
		"hostId":        hid,
		"removed":       removed,
		"hiddenEntries": nonNilSlice(allHiddenEntryDTOs(&next)),
		"hosts":         toHostSnapshotDTOs(rm.Snapshots(), &next),
		"config":        &next,
	}, nil
}

// --- Repo ---

func buildSnapshotResponse(svc *groveapp.Services, snap groveapp.RepoSnapshot, tags []model.TagInfo, commits []model.CommitItem, hasMore bool) map[string]any {
	var currentBranch string
	for _, b := range snap.Branches {
		if b.IsCurrent && !b.IsRemote {
			currentBranch = b.Name
			break
		}
	}
	var (
		hasFlowBranch bool
		flowKind      model.GitFlowKind
		flowName      string
	)
	if snap.Flow.Initialized && currentBranch != "" {
		flowKind, flowName, hasFlowBranch = svc.GitFlow.MatchBranch(snap.Flow, currentBranch)
	}
	return map[string]any{
		"Branches":      nonNilSlice(snap.Branches),
		"Tags":          nonNilSlice(tags),
		"Commits":       nonNilSlice(commits),
		"HasMore":       hasMore,
		"Changes":       nonNilSlice(snap.Changes),
		"Stashes":       nonNilSlice(snap.Stashes),
		"Operation":     snap.Operation,
		"Progress":      snap.Progress,
		"LFS":           snap.LFS,
		"Flow":          snap.Flow,
		"HasFlowBranch": hasFlowBranch,
		"FlowKind":      flowKind,
		"FlowName":      flowName,
	}
}

func (s *serveServer) handleRepoLoadSnapshot(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID       string `json:"hostId"`
		RepoPath     string `json:"repoPath"`
		WorktreePath string `json:"worktreePath"`
		Sort         string `json:"sort"`
		Limit        int    `json:"limit"`
		ForceRefresh bool   `json:"forceRefresh"`
		IncludeTags  bool   `json:"includeTags"`
	}](raw)
	if err != nil {
		return nil, err
	}
	target := strings.TrimSpace(p.WorktreePath)
	if target == "" {
		target = strings.TrimSpace(p.RepoPath)
	}
	if target == "" {
		return nil, invalidParams("repoPath is required")
	}

	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}

	limit := p.Limit
	if limit <= 0 {
		limit = 200
	}
	sortOrder := model.SortByDate
	if p.Sort == string(model.SortByTopo) {
		sortOrder = model.SortByTopo
	}

	targetKey := makeRepoKey(hid, target)
	repoKey := targetKey
	if strings.TrimSpace(p.RepoPath) != "" {
		repoKey = makeRepoKey(hid, p.RepoPath)
	}
	commitKey := commitListCacheKey{hostID: hid, target: targetKey.Path, sortOrder: sortOrder, limit: limit}

	var (
		snap       groveapp.RepoSnapshot
		tags       []model.TagInfo
		commits    []model.CommitItem
		hasMore    bool
		hasSnap    bool
		hasCommits bool
		hasTags    bool
		cacheGen   uint64
	)

	s.cacheMu.Lock()
	cacheGen = s.cacheGen
	if !p.ForceRefresh {
		if entry, ok := s.repoCache.GetKey(targetKey, groveapp.RepoKey{}); ok {
			hasSnap = true
			snap = groveapp.RepoSnapshot{
				Branches:  slices.Clone(entry.Branches),
				Stashes:   slices.Clone(entry.Stashes),
				Changes:   slices.Clone(entry.Changes),
				Operation: entry.Operation,
				Progress:  branch.RebaseProgress{Step: entry.RebaseStep, Total: entry.RebaseTotal},
				Flow:      entry.Flow,
				LFS:       entry.LFS,
			}
		}
		if cachedCommits, ok := s.commitListCache[commitKey]; ok {
			hasCommits = true
			commits = slices.Clone(cachedCommits.commits)
			hasMore = cachedCommits.hasMore
		}
		if cachedTags, ok := s.tagCache[targetKey]; ok {
			hasTags = true
			tags = slices.Clone(cachedTags)
		}
	}
	s.cacheMu.Unlock()

	needSnap := p.ForceRefresh || !hasSnap
	needCommits := p.ForceRefresh || !hasCommits
	needTags := p.IncludeTags && (p.ForceRefresh || !hasTags)

	if !needSnap && !needCommits && !needTags {
		return buildSnapshotResponse(svc, snap, tags, commits, hasMore), nil
	}

	var (
		tagErr    error
		commitErr error
		wg        sync.WaitGroup
	)
	if needSnap {
		wg.Go(func() {
			snap = groveapp.LoadRepoSnapshot(ctx, groveapp.RepoLoaderServices{
				Branch:  svc.Branch,
				Stash:   svc.Stash,
				Diff:    svc.Diff,
				GitFlow: svc.GitFlow,
				LFS:     svc.LFS,
			}, target)
		})
	}
	if needTags {
		wg.Go(func() {
			tags, tagErr = groveapp.LoadRepoTags(ctx, svc.Branch, target)
		})
	}
	if needCommits {
		wg.Go(func() {
			commits, commitErr = svc.History.ListCommits(ctx, target, history.CommitQuery{
				Limit:       limit + 1,
				AllBranches: true,
				SortOrder:   sortOrder,
			})
		})
	}
	wg.Wait()

	if snap.Err != nil && snap.ChangeErr != nil && commitErr != nil {
		return nil, errors.Join(snap.Err, snap.ChangeErr, commitErr)
	}
	if snap.Err != nil {
		return nil, snap.Err
	}
	if snap.ChangeErr != nil {
		return nil, snap.ChangeErr
	}
	if commitErr != nil {
		return nil, commitErr
	}
	if tagErr != nil {
		return nil, tagErr
	}

	if needCommits {
		hasMore = len(commits) > limit
		if hasMore {
			commits = commits[:limit]
		}
	}

	shouldPrefetch := false
	s.cacheMu.Lock()
	if s.cacheGen == cacheGen {
		if targetKey.Path != "" && repoKey.Path != "" && targetKey != repoKey {
			s.worktreeOwners[targetKey] = repoKey
		}
		if needSnap {
			entry := s.repoCache.TouchOrCreateKey(targetKey, repoKey)
			entry.Branches = slices.Clone(snap.Branches)
			entry.Stashes = slices.Clone(snap.Stashes)
			entry.Changes = slices.Clone(snap.Changes)
			entry.Operation = snap.Operation
			entry.RebaseStep = snap.Progress.Step
			entry.RebaseTotal = snap.Progress.Total
			entry.Flow = snap.Flow
			entry.LFS = snap.LFS
			shouldPrefetch = true
		}
		if needTags {
			if len(s.tagCache) >= 32 {
				clear(s.tagCache)
			}
			tagCopy := slices.Clone(nonNilSlice(tags))
			s.tagCache[targetKey] = tagCopy
			s.repoCache.PutTagsKey(targetKey, tagCopy)
		} else if p.ForceRefresh {
			delete(s.tagCache, targetKey)
		}
		if needCommits {
			if len(s.commitListCache) >= 64 {
				clear(s.commitListCache)
			}
			s.commitListCache[commitKey] = commitListCacheEntry{
				commits: slices.Clone(commits),
				hasMore: hasMore,
			}
		}
	}
	s.cacheMu.Unlock()

	if shouldPrefetch && len(snap.Changes) > 0 {
		s.startDiffPrefetch(hid, target, snap.Changes, cacheGen)
	}

	return buildSnapshotResponse(svc, snap, tags, commits, hasMore), nil
}

func (s *serveServer) startDiffPrefetch(hostID, repoPath string, changes []model.FileChange, cacheGen uint64) {
	if s.shuttingDown.Load() || len(changes) == 0 {
		return
	}
	batch := slices.Clone(changes[:min(3, len(changes))])

	s.prefetchMu.Lock()
	if s.prefetchCancel != nil {
		s.prefetchCancel()
		s.prefetchCancel = nil
	}
	if s.shuttingDown.Load() {
		s.prefetchMu.Unlock()
		return
	}
	baseCtx, cancel := context.WithCancel(context.Background())
	s.prefetchCancel = cancel
	s.prefetchWG.Add(1)
	s.prefetchMu.Unlock()

	go func() {
		defer s.prefetchWG.Done()
		defer cancel()

		bgCtx := gitexec.WithBackground(baseCtx)
		for _, ch := range batch {
			if bgCtx.Err() != nil || s.shuttingDown.Load() {
				return
			}
			p := diffFileParams{
				HostID:    hostID,
				RepoPath:  repoPath,
				Path:      ch.Path,
				OldPath:   ch.OldPath,
				Status:    ch.Status,
				Kind:      "working",
				Staged:    ch.Staged,
				Highlight: true,
			}
			key := makeServeDiffCacheKey(p, false, true)
			s.cacheMu.Lock()
			stale := s.cacheGen != cacheGen
			cached := !stale && s.diffCache.Has(key)
			s.cacheMu.Unlock()
			if stale {
				return
			}
			if cached {
				continue
			}

			d, err := s.loadFileDiff(bgCtx, p, true, nil)
			if err != nil {
				if bgCtx.Err() != nil {
					return
				}
				continue
			}
			if bgCtx.Err() != nil || !groveapp.CanCacheDiff(&d) {
				continue
			}
			dto, err := s.toFileDiffDTO(d, false)
			if err != nil {
				continue
			}
			s.putDiffCache(key, d, dto, false, cacheGen)
		}
	}()
}

func (s *serveServer) handleRepoLoadTags(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID       string `json:"hostId"`
		RepoPath     string `json:"repoPath"`
		ForceRefresh bool   `json:"forceRefresh"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	targetKey := makeRepoKey(hid, p.RepoPath)

	s.cacheMu.Lock()
	if !p.ForceRefresh {
		if cached, ok := s.tagCache[targetKey]; ok {
			out := slices.Clone(cached)
			s.cacheMu.Unlock()
			return map[string]any{"tags": nonNilSlice(out)}, nil
		}
	}
	gen := s.cacheGen
	s.cacheMu.Unlock()

	tags, err := groveapp.LoadRepoTags(ctx, svc.Branch, p.RepoPath)
	if err != nil {
		return nil, err
	}

	s.cacheMu.Lock()
	if s.cacheGen == gen {
		if len(s.tagCache) >= 32 {
			clear(s.tagCache)
		}
		tagCopy := slices.Clone(nonNilSlice(tags))
		s.tagCache[targetKey] = tagCopy
		s.repoCache.PutTagsKey(targetKey, tagCopy)
	}
	s.cacheMu.Unlock()

	return map[string]any{"tags": nonNilSlice(tags)}, nil
}

func (s *serveServer) handleRepoScanOperations(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID string   `json:"hostId"`
		Paths  []string `json:"paths"`
	}](raw)
	if err != nil {
		return nil, err
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	ops := make(map[string]model.RepoOperationState)
	if len(p.Paths) == 0 {
		return map[string]any{"operations": ops}, nil
	}

	states := make([]model.RepoOperationState, len(p.Paths))
	var g errgroup.Group
	g.SetLimit(max(1, svc.ScanConcurrency))
	for i, path := range p.Paths {
		if path == "" {
			continue
		}
		g.Go(func() error {
			if ctx.Err() != nil {
				return nil
			}
			if st, err := svc.Branch.OperationState(ctx, path); err == nil {
				states[i] = st
			}
			return nil
		})
	}
	_ = g.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for i, st := range states {
		if st.InProgress || st.HasConflicts {
			ops[p.Paths[i]] = st
		}
	}
	return map[string]any{"operations": ops}, nil
}

// --- Diff ---

type diffFileParams struct {
	HostID           string   `json:"hostId"`
	RepoPath         string   `json:"repoPath"`
	Path             string   `json:"path"`
	OldPath          string   `json:"oldPath"`
	Status           string   `json:"status"`
	Kind             string   `json:"kind"`
	Staged           bool     `json:"staged"`
	CommitHash       string   `json:"commitHash"`
	RefA             string   `json:"refA"`
	RefB             string   `json:"refB"`
	StashRef         string   `json:"stashRef"`
	IgnoreWhitespace bool     `json:"ignoreWhitespace"`
	ContextLines     int      `json:"contextLines"`
	Highlight        bool     `json:"highlight"`
	FullFile         bool     `json:"fullFile"`
	Format           string   `json:"format"`
	Keys             []string `json:"keys"`
	AlignByRow       bool     `json:"alignByRow"`
	SkipPixelDiff    *bool    `json:"skipPixelDiff"`
}

func validateDiffFileParams(p diffFileParams) error {
	if strings.TrimSpace(p.RepoPath) == "" {
		return invalidParams("repoPath is required")
	}
	if strings.TrimSpace(p.Path) == "" {
		return invalidParams("path is required")
	}
	switch p.Kind {
	case "", "working":
		return nil
	case "commit":
		if strings.TrimSpace(p.CommitHash) == "" {
			return invalidParams("commitHash is required for commit diff")
		}
		return nil
	case "range":
		if strings.TrimSpace(p.RefA) == "" || strings.TrimSpace(p.RefB) == "" {
			return invalidParams("refA and refB are required for range diff")
		}
		return nil
	case "stash":
		if strings.TrimSpace(p.StashRef) == "" {
			return invalidParams("stashRef is required for stash diff")
		}
		return nil
	default:
		return invalidParams(fmt.Sprintf("unsupported diff kind %q", p.Kind))
	}
}

func makeServeDiffCacheKey(p diffFileParams, fullFile, skipPixel bool) groveapp.DiffCacheKey {
	kind := p.Kind
	if kind == "" {
		kind = "working"
	}
	contextLines := p.ContextLines
	if contextLines == 0 {
		contextLines = 3
	}
	commitHash := strings.TrimSpace(p.CommitHash)
	compareHash := ""
	if kind == "range" {
		commitHash = strings.TrimSpace(p.RefA)
		compareHash = strings.TrimSpace(p.RefB)
	}
	mode := fmt.Sprintf("%s|s=%t|c=%d|h=%t|f=%t|sp=%t", kind, p.Staged, contextLines, p.Highlight, fullFile, skipPixel)
	return groveapp.MakeDiffCacheKey(
		makeRepoKey(p.HostID, p.RepoPath).String(),
		mode,
		commitHash,
		compareHash,
		strings.TrimSpace(p.StashRef),
		strings.TrimSpace(p.Path),
		p.IgnoreWhitespace,
		strings.TrimSpace(p.Format),
		p.Keys,
		p.AlignByRow,
		false,
	)
}

func (s *serveServer) loadFileDiff(ctx context.Context, p diffFileParams, skipPixelDiff bool, publishPreview func(model.FileDiff)) (model.FileDiff, error) {
	if err := validateDiffFileParams(p); err != nil {
		return model.FileDiff{}, err
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return model.FileDiff{}, err
	}
	opts := diff.DiffOptions{
		TableDiffOptions: diff.TableDiffOptions{
			Format:     p.Format,
			Keys:       p.Keys,
			AlignByRow: p.AlignByRow,
		},
		PublishPreview:   publishPreview,
		Staged:           p.Staged,
		ContextLines:     p.ContextLines,
		Highlight:        p.Highlight,
		IgnoreWhitespace: p.IgnoreWhitespace,
		SkipPixelDiff:    skipPixelDiff,
		KnownStatus:      p.Status,
		KnownOldPath:     p.OldPath,
	}
	switch p.Kind {
	case "", "working":
		return svc.Diff.GetFileDiff(ctx, p.RepoPath, p.Path, opts)
	case "commit":
		return svc.Diff.GetCommitFileDiff(ctx, p.RepoPath, p.CommitHash, p.Path, opts)
	case "range":
		return svc.Diff.GetRangeFileDiff(ctx, p.RepoPath, p.RefA, p.RefB, p.Path, opts)
	case "stash":
		return svc.Stash.GetFileDiff(ctx, p.RepoPath, p.StashRef, p.Path, opts)
	default:
		return model.FileDiff{}, invalidParams(fmt.Sprintf("unsupported diff kind %q", p.Kind))
	}
}

func (s *serveServer) handleDiffListChanges(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	changes, err := svc.Diff.ListChanges(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"changes": nonNilSlice(changes)}, nil
}

func (s *serveServer) handleDiffGetFile(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[diffFileParams](raw)
	if err != nil {
		return nil, err
	}
	if err := validateDiffFileParams(p); err != nil {
		return nil, err
	}
	skipPixel := true
	if p.SkipPixelDiff != nil {
		skipPixel = *p.SkipPixelDiff
	}
	fullFile := p.FullFile || p.ContextLines >= 100000
	cacheKey := makeServeDiffCacheKey(p, fullFile, skipPixel)

	_, cfg, _ := s.snapshotState()
	s.cacheMu.Lock()
	if cfg != nil && s.diffCache != nil {
		s.diffCache.SyncLimits(cfg.Diff)
	}
	if s.diffCache != nil {
		if entry, ok := s.diffCache.Get(cacheKey); ok {
			dto := entry.Meta
			s.cacheMu.Unlock()
			return map[string]any{"diff": dto}, nil
		}
	}
	gen := s.cacheGen
	s.cacheMu.Unlock()

	var publishPreview func(model.FileDiff)
	if p.Highlight {
		reqID, _ := ctx.Value(rpcRequestIDKey{}).(string)
		publishPreview = func(preview model.FileDiff) {
			if ctx.Err() != nil || s.shuttingDown.Load() {
				return
			}
			previewDTO, dtoErr := s.toFileDiffDTO(preview, fullFile)
			if dtoErr != nil {
				return
			}
			_ = s.sendNotification("diff.preview", map[string]any{
				"requestId": reqID,
				"hostId":    remoteruntime.FormatHostIDOrLocal(p.HostID),
				"repoPath":  p.RepoPath,
				"path":      p.Path,
				"diff":      previewDTO,
			})
		}
	}

	d, err := s.loadFileDiff(ctx, p, skipPixel, publishPreview)
	if err != nil {
		return nil, err
	}
	dto, err := s.toFileDiffDTO(d, fullFile)
	if err != nil {
		return nil, err
	}
	if groveapp.CanCacheDiff(&d) {
		s.putDiffCache(cacheKey, d, dto, fullFile, gen)
	}
	return map[string]any{"diff": dto}, nil
}

func (s *serveServer) handleDiffComputePixel(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[diffFileParams](raw)
	if err != nil {
		return nil, err
	}
	d, err := s.loadFileDiff(ctx, p, true, nil)
	if err != nil {
		return nil, err
	}
	if d.Image == nil {
		return nil, errors.New("file is not an image diff")
	}
	diff.ComputePixelDiff(ctx, d.Image)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.Image.Error != "" {
		return nil, errors.New(d.Image.Error)
	}
	var diffPNGPath string
	if len(d.Image.DiffPNG) > 0 {
		diffPNGPath, err = s.writeMediaFile(d.Image.DiffPNG, ".png")
		if err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"diffPngPath":    diffPNGPath,
		"changedPixels":  d.Image.ChangedPixels,
		"totalPixels":    d.Image.TotalPixels,
		"changedPercent": d.Image.ChangedPercent,
	}, nil
}

func (s *serveServer) handleDiffGetCommitFiles(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID     string `json:"hostId"`
		RepoPath   string `json:"repoPath"`
		CommitHash string `json:"commitHash"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.CommitHash) == "" {
		return nil, invalidParams("repoPath and commitHash are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	repoKey := makeRepoKey(hid, p.RepoPath)
	hash := strings.TrimSpace(p.CommitHash)

	s.cacheMu.Lock()
	if files, ok := s.commitFilesCache.GetKey(repoKey, hash); ok {
		out := slices.Clone(files)
		s.cacheMu.Unlock()
		return map[string]any{"files": nonNilSlice(out)}, nil
	}
	gen := s.cacheGen
	s.cacheMu.Unlock()

	files, err := svc.Diff.GetCommitFiles(ctx, p.RepoPath, hash)
	if err != nil {
		return nil, err
	}

	s.cacheMu.Lock()
	if s.cacheGen == gen {
		s.commitFilesCache.PutKey(repoKey, hash, slices.Clone(files))
	}
	s.cacheMu.Unlock()

	return map[string]any{"files": nonNilSlice(files)}, nil
}

func (s *serveServer) handleDiffGetRangeFiles(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		RefA     string `json:"refA"`
		RefB     string `json:"refB"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.RefA) == "" || strings.TrimSpace(p.RefB) == "" {
		return nil, invalidParams("repoPath, refA, and refB are required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	files, err := svc.Diff.GetRangeDiff(ctx, p.RepoPath, p.RefA, p.RefB)
	if err != nil {
		return nil, err
	}
	return map[string]any{"files": nonNilSlice(files)}, nil
}

func (s *serveServer) handleDiffGetContent(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Ref      string `json:"ref"`
		Path     string `json:"path"`
		FilePath string `json:"filePath"`
		OtherRef string `json:"otherRef"`
		Side     string `json:"side"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	rawPath := p.Path
	if strings.TrimSpace(rawPath) == "" {
		rawPath = p.FilePath
	}
	relPath, err := cleanRepoRelPath(rawPath)
	if err != nil {
		return nil, invalidParams(err.Error())
	}

	ref := strings.TrimSpace(p.Ref)
	hid := remoteruntime.FormatHostIDOrLocal(p.HostID)
	if hid != groveapp.LocalHostID {
		return s.handleRemoteDiffGetContent(ctx, hid, p.RepoPath, relPath, ref, strings.TrimSpace(p.OtherRef), strings.TrimSpace(p.Side))
	}

	var data []byte
	if ref == "" || strings.EqualFold(ref, "worktree") {
		root, err := os.OpenRoot(p.RepoPath)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		f, err := root.Open(filepath.FromSlash(relPath))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, maxContentReadBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxContentReadBytes {
			return nil, fmt.Errorf("file %q exceeds %d byte content limit", relPath, maxContentReadBytes)
		}
	} else {
		if strings.HasPrefix(ref, "-") || strings.ContainsFunc(ref, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) {
			return nil, invalidParams(fmt.Sprintf("invalid Git ref %q", ref))
		}
		var spec string
		switch {
		case strings.EqualFold(ref, "index") || ref == ":" || ref == ":0":
			spec = ":" + relPath
		case strings.HasSuffix(ref, ":"):
			spec = ref + relPath
		default:
			spec = ref + ":" + relPath
		}
		_, _, rawRunner := s.snapshotState()
		metas, err := rawRunner.CatFileBatchCheck(ctx, p.RepoPath, []string{spec})
		if err != nil {
			return nil, err
		}
		if len(metas) != 1 || metas[0].Missing {
			return nil, fmt.Errorf("git object not found for %s", spec)
		}
		meta := metas[0]
		if meta.Type != "blob" {
			return nil, fmt.Errorf("git object %s is %s, expected blob", spec, meta.Type)
		}
		if meta.Size > maxContentReadBytes {
			return nil, fmt.Errorf("blob %s exceeds %d byte content limit", spec, maxContentReadBytes)
		}
		blobs, err := rawRunner.CatFileBatch(ctx, p.RepoPath, []string{meta.OID}, maxContentReadBytes)
		if err != nil {
			return nil, err
		}
		if len(blobs) == 1 {
			data = blobs[0]
		}
	}

	isBinary := bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0
	if isBinary {
		return map[string]any{"content": "", "isBinary": true}, nil
	}
	return map[string]any{"content": string(data), "isBinary": false}, nil
}

func (s *serveServer) handleRemoteDiffGetContent(ctx context.Context, hostID, repoPath, relPath, ref, otherRef, side string) (any, error) {
	svc, _, err := s.servicesForHost(hostID)
	if err != nil {
		return nil, err
	}
	if ref != "" && !strings.EqualFold(ref, "worktree") && !strings.EqualFold(ref, "index") && ref != ":" && ref != ":0" {
		if strings.HasPrefix(ref, "-") || strings.ContainsFunc(ref, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) {
			return nil, invalidParams(fmt.Sprintf("invalid Git ref %q", ref))
		}
	}
	opts := diff.DiffOptions{
		ContextLines:  100000,
		Highlight:     true,
		SkipPixelDiff: true,
	}
	extract := func(d model.FileDiff, wantNew bool) (content string, isBinary bool, found bool) {
		if d.IsBinary {
			return "", true, true
		}
		lines := d.OldLines
		if wantNew {
			lines = d.NewLines
		}
		if len(lines) > 0 {
			return strings.Join(lines, "\n") + "\n", false, true
		}
		if len(d.Hunks) > 0 {
			var out []string
			for _, h := range d.Hunks {
				for _, l := range h.Lines {
					if l.Kind == model.DiffContext ||
						(wantNew && l.Kind == model.DiffAddition) ||
						(!wantNew && l.Kind == model.DiffDeletion) {
						out = append(out, l.Text)
					}
				}
			}
			if len(out) > 0 {
				return strings.Join(out, "\n") + "\n", false, true
			}
		}
		return "", false, false
	}
	reply := func(content string, isBinary bool) any {
		return map[string]any{"content": content, "isBinary": isBinary}
	}

	switch {
	case ref == "" || strings.EqualFold(ref, "worktree"):
		if d, err := svc.Diff.GetFileDiff(ctx, repoPath, relPath, opts); err == nil {
			if c, bin, ok := extract(d, true); ok {
				return reply(c, bin), nil
			}
		}
		stagedOpts := opts
		stagedOpts.Staged = true
		if d, err := svc.Diff.GetFileDiff(ctx, repoPath, relPath, stagedOpts); err == nil {
			if c, bin, ok := extract(d, true); ok {
				return reply(c, bin), nil
			}
		}
	case strings.EqualFold(ref, "index") || ref == ":" || ref == ":0":
		stagedOpts := opts
		stagedOpts.Staged = true
		if d, err := svc.Diff.GetFileDiff(ctx, repoPath, relPath, stagedOpts); err == nil {
			if c, bin, ok := extract(d, true); ok {
				return reply(c, bin), nil
			}
		}
		if d, err := svc.Diff.GetFileDiff(ctx, repoPath, relPath, opts); err == nil {
			if c, bin, ok := extract(d, false); ok {
				return reply(c, bin), nil
			}
		}
	case strings.EqualFold(ref, "HEAD"):
		stagedOpts := opts
		stagedOpts.Staged = true
		if d, err := svc.Diff.GetFileDiff(ctx, repoPath, relPath, stagedOpts); err == nil {
			if c, bin, ok := extract(d, false); ok {
				return reply(c, bin), nil
			}
		}
		if d, err := svc.Diff.GetFileDiff(ctx, repoPath, relPath, opts); err == nil {
			if c, bin, ok := extract(d, false); ok {
				return reply(c, bin), nil
			}
		}
		if d, err := svc.Diff.GetCommitFileDiff(ctx, repoPath, "HEAD", relPath, opts); err == nil {
			if c, bin, ok := extract(d, true); ok {
				return reply(c, bin), nil
			}
		}
	case otherRef != "":
		wantNew := side == "new"
		refA, refB := ref, otherRef
		if wantNew {
			refA, refB = otherRef, ref
		}
		if d, err := svc.Diff.GetRangeFileDiff(ctx, repoPath, refA, refB, relPath, opts); err == nil {
			if c, bin, ok := extract(d, wantNew); ok {
				return reply(c, bin), nil
			}
		}
	case strings.HasSuffix(ref, "^"):
		baseCommit := strings.TrimSuffix(ref, "^")
		if d, err := svc.Diff.GetCommitFileDiff(ctx, repoPath, baseCommit, relPath, opts); err == nil {
			if c, bin, ok := extract(d, false); ok {
				return reply(c, bin), nil
			}
		}
	default:
		if d, err := svc.Diff.GetCommitFileDiff(ctx, repoPath, ref, relPath, opts); err == nil {
			if c, bin, ok := extract(d, true); ok {
				return reply(c, bin), nil
			}
		}
		if d, err := svc.Diff.GetRangeFileDiff(ctx, repoPath, ref, "HEAD", relPath, opts); err == nil {
			if c, bin, ok := extract(d, false); ok {
				return reply(c, bin), nil
			}
		}
	}
	return reply("", false), nil
}

func cleanRepoRelPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" || strings.ContainsFunc(path, unicode.IsControl) {
		return "", fmt.Errorf("invalid repository-relative path %q", path)
	}
	local := filepath.FromSlash(path)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("invalid repository-relative path %q", path)
	}
	for part := range strings.SplitSeq(filepath.ToSlash(local), "/") {
		if part == ".." || strings.EqualFold(part, ".git") {
			return "", fmt.Errorf("invalid repository-relative path %q", path)
		}
	}
	cleaned := filepath.ToSlash(filepath.Clean(local))
	if cleaned == "." {
		return "", errors.New("expected a file path in the repository")
	}
	return cleaned, nil
}

func (s *serveServer) handleDiffStage(ctx context.Context, raw json.RawMessage, stage bool) (any, error) {
	p, err := decodeParams[struct {
		HostID   string   `json:"hostId"`
		RepoPath string   `json:"repoPath"`
		Paths    []string `json:"paths"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	if stage {
		err = svc.Diff.StageFiles(ctx, p.RepoPath, p.Paths)
	} else {
		err = svc.Diff.UnstageFiles(ctx, p.RepoPath, p.Paths)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleDiffStageHunk(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string         `json:"hostId"`
		RepoPath string         `json:"repoPath"`
		Path     string         `json:"path"`
		Hunk     model.DiffHunk `json:"hunk"`
		Staged   bool           `json:"staged"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Path) == "" {
		return nil, invalidParams("repoPath and path are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	if err := svc.Diff.StageHunk(ctx, p.RepoPath, p.Path, p.Hunk, p.Staged); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleDiffDiscardHunk(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string         `json:"hostId"`
		RepoPath string         `json:"repoPath"`
		Path     string         `json:"path"`
		Hunk     model.DiffHunk `json:"hunk"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Path) == "" {
		return nil, invalidParams("repoPath and path are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	if err := svc.Diff.DiscardHunk(ctx, p.RepoPath, p.Path, p.Hunk); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleDiffDiscardFiles(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string   `json:"hostId"`
		RepoPath string   `json:"repoPath"`
		Paths    []string `json:"paths"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	if err := svc.Diff.DiscardFiles(ctx, p.RepoPath, p.Paths); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleDiffCommit(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Message  string `json:"message"`
		Amend    bool   `json:"amend"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	hash, err := svc.Diff.Commit(ctx, p.RepoPath, diff.CommitOptions{
		Message: p.Message,
		Amend:   p.Amend,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"hash": hash}, nil
}

func (s *serveServer) handleDiffPush(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID         string `json:"hostId"`
		RepoPath       string `json:"repoPath"`
		Remote         string `json:"remote"`
		Branch         string `json:"branch"`
		RemoteBranch   string `json:"remoteBranch"`
		SetUpstream    bool   `json:"setUpstream"`
		ForceWithLease bool   `json:"forceWithLease"`
		PushAllTags    *bool  `json:"pushAllTags"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	pushAllTags := p.PushAllTags != nil && *p.PushAllTags
	if p.PushAllTags != nil && s.configPath != "" && s.configSaver != nil {
		s.configMu.Lock()
		next := s.latestConfig()
		if next.UI.PushAllTags != pushAllTags {
			next.UI.PushAllTags = pushAllTags
			_ = s.saveAndSyncConfigLocked(next)
		}
		s.configMu.Unlock()
	}
	out, err := svc.Diff.Push(ctx, p.RepoPath, diff.PushOptions{
		Remote:         p.Remote,
		Branch:         p.Branch,
		RemoteBranch:   p.RemoteBranch,
		SetUpstream:    p.SetUpstream,
		ForceWithLease: p.ForceWithLease,
		PushAllTags:    pushAllTags,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"output": out}, nil
}

func (s *serveServer) handleDiffBuildMRURL(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Branch   string `json:"branch"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	u, err := svc.Diff.BuildMRURL(ctx, p.RepoPath, p.Branch)
	if err != nil {
		return nil, err
	}
	return map[string]any{"url": u}, nil
}

// --- History ---

func (s *serveServer) handleHistoryListCommits(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Sort     string `json:"sort"`
		Limit    int    `json:"limit"`
		Skip     int    `json:"skip"`
		Offset   int    `json:"offset"`
		Ref      string `json:"ref"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 200
	}
	skip := p.Skip
	if skip == 0 && p.Offset > 0 {
		skip = p.Offset
	}
	sortOrder := model.SortByDate
	if p.Sort == string(model.SortByTopo) {
		sortOrder = model.SortByTopo
	}
	commits, err := svc.History.ListCommits(ctx, p.RepoPath, history.CommitQuery{
		Skip:        skip,
		Limit:       limit + 1,
		Ref:         p.Ref,
		AllBranches: p.Ref == "",
		SortOrder:   sortOrder,
	})
	if err != nil {
		return nil, err
	}
	hasMore := len(commits) > limit
	if hasMore {
		commits = commits[:limit]
	}
	return map[string]any{
		"commits": nonNilSlice(commits),
		"hasMore": hasMore,
	}, nil
}

func (s *serveServer) handleHistorySearchCommits(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Query    string `json:"query"`
		Sort     string `json:"sort"`
		Limit    int    `json:"limit"`
		Skip     int    `json:"skip"`
		Offset   int    `json:"offset"`
		Ref      string `json:"ref"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 200
	}
	skip := p.Skip
	if skip == 0 && p.Offset > 0 {
		skip = p.Offset
	}
	sortOrder := model.SortByDate
	if p.Sort == string(model.SortByTopo) {
		sortOrder = model.SortByTopo
	}
	commits, err := svc.History.ListCommits(ctx, p.RepoPath, history.CommitQuery{
		Skip:        skip,
		Limit:       limit + 1,
		Search:      p.Query,
		Ref:         p.Ref,
		AllBranches: p.Ref == "",
		SortOrder:   sortOrder,
	})
	if err != nil {
		return nil, err
	}
	hasMore := len(commits) > limit
	if hasMore {
		commits = commits[:limit]
	}
	return map[string]any{
		"commits": nonNilSlice(commits),
		"hasMore": hasMore,
	}, nil
}

func (s *serveServer) handleHistoryGetCommitDetail(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Hash     string `json:"hash"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	hash := strings.TrimSpace(p.Hash)
	if hash == "" {
		hash = "HEAD"
	}
	return svc.History.GetCommitDetail(ctx, p.RepoPath, hash)
}

// --- Branch ---

func (s *serveServer) handleBranchList(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	branches, err := svc.Branch.ListBranches(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"branches": nonNilSlice(branches)}, nil
}

func (s *serveServer) handleBranchCheckout(ctx context.Context, raw json.RawMessage, stashFirst bool) (any, error) {
	p, err := decodeParams[struct {
		HostID       string `json:"hostId"`
		RepoPath     string `json:"repoPath"`
		Target       string `json:"target"`
		IsCommit     bool   `json:"isCommit"`
		StashMessage string `json:"stashMessage"`
		ReapplyStash *bool  `json:"reapplyStash"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Target) == "" {
		return nil, invalidParams("repoPath and target are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)

	reapply := stashFirst && p.ReapplyStash != nil && *p.ReapplyStash
	if stashFirst && p.ReapplyStash != nil && s.configPath != "" && s.configSaver != nil {
		s.configMu.Lock()
		next := s.latestConfig()
		if next.UI.StashSwitchReapply != reapply {
			next.UI.StashSwitchReapply = reapply
			_ = s.saveAndSyncConfigLocked(next)
		}
		s.configMu.Unlock()
	}

	req := groveapp.CheckoutRequest{
		TargetPath:   p.RepoPath,
		BaseRef:      p.Target,
		SaveStash:    stashFirst,
		ReapplyStash: reapply,
	}
	if !p.IsCommit {
		branches, err := svc.Branch.ListBranches(ctx, p.RepoPath)
		if err != nil {
			return nil, err
		}
		var matched *model.BranchInfo
		for i := range branches {
			b := &branches[i]
			if b.FullRef == p.Target || b.Name == p.Target ||
				b.FullRef == "refs/heads/"+p.Target || b.FullRef == "refs/remotes/"+p.Target {
				matched = b
				break
			}
		}
		if matched != nil {
			req.Target = *matched
			req.BaseRef = matched.FullRef
		} else if strings.HasPrefix(p.Target, "refs/remotes/") {
			req.Target = model.BranchInfo{
				Name:     strings.TrimPrefix(p.Target, "refs/remotes/"),
				FullRef:  p.Target,
				IsRemote: true,
			}
		} else {
			name := strings.TrimPrefix(p.Target, "refs/heads/")
			req.Target = model.BranchInfo{
				Name:    name,
				FullRef: "refs/heads/" + name,
			}
			req.BaseRef = req.Target.FullRef
		}
	}

	customStashed := false
	var beforeStash groveapp.StashSnapshot
	if stashFirst && strings.TrimSpace(p.StashMessage) != "" {
		changes, err := svc.Diff.ListChanges(ctx, p.RepoPath)
		if err != nil {
			return nil, err
		}
		if len(changes) > 0 {
			if reapply {
				beforeStash, err = groveapp.SnapshotTopStash(ctx, svc.Stash, p.RepoPath)
				if err != nil {
					return nil, err
				}
			}
			if _, err := svc.Stash.Save(ctx, p.RepoPath, stash.SaveOptions{
				Message:          p.StashMessage,
				IncludeUntracked: true,
			}); err != nil {
				return nil, err
			}
			customStashed = true
		}
		req.SaveStash = false
		req.ReapplyStash = false
	}

	outcome, err := groveapp.ExecuteCheckout(ctx, svc.Branch, svc.Stash, svc.Worktree, req)
	if err != nil {
		return nil, err
	}
	if customStashed {
		outcome.SaveStash = true
		if reapply && outcome.Kind == groveapp.CheckoutSucceeded {
			re := groveapp.ReapplyCreatedStash(ctx, svc.Branch, svc.Stash, p.RepoPath, outcome.Label, beforeStash)
			outcome.Reapplied = re.Reapplied
			outcome.HasConflicts = re.HasConflicts
			outcome.ConflictFiles = re.ConflictFiles
			outcome.ReapplyError = re.Error
		}
	}
	return map[string]any{"outcome": outcome}, nil
}

func (s *serveServer) handleBranchCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID     string `json:"hostId"`
		RepoPath   string `json:"repoPath"`
		Name       string `json:"name"`
		StartPoint string `json:"startPoint"`
		Checkout   bool   `json:"checkout"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Name) == "" {
		return nil, invalidParams("repoPath and name are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.Branch.CreateBranch(ctx, p.RepoPath, p.Name, p.StartPoint, p.Checkout)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchRename(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		OldName  string `json:"oldName"`
		NewName  string `json:"newName"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.OldName) == "" || strings.TrimSpace(p.NewName) == "" {
		return nil, invalidParams("repoPath, oldName, and newName are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.Branch.RenameBranch(ctx, p.RepoPath, p.OldName, p.NewName)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID       string `json:"hostId"`
		RepoPath     string `json:"repoPath"`
		Name         string `json:"name"`
		Force        bool   `json:"force"`
		DeleteRemote bool   `json:"deleteRemote"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Name) == "" {
		return nil, invalidParams("repoPath and name are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	branches, err := svc.Branch.ListBranches(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	localName := strings.TrimPrefix(p.Name, "refs/heads/")
	target := model.BranchInfo{Name: localName, FullRef: "refs/heads/" + localName}
	for _, b := range branches {
		if !b.IsRemote && (b.Name == localName || b.FullRef == p.Name) {
			target = b
			break
		}
	}
	res, err := groveapp.DeleteBranchWithRemote(ctx, svc.Branch, groveapp.DeleteBranchOptions{
		TargetPath:   p.RepoPath,
		Branch:       target,
		Branches:     branches,
		Force:        p.Force,
		DeleteRemote: p.DeleteRemote,
	})
	if err != nil {
		return nil, err
	}
	var remoteErr string
	if res.RemoteErr != nil {
		remoteErr = res.RemoteErr.Error()
	}
	return map[string]any{
		"deletedLocal": res.DeletedLocal,
		"remoteRef":    res.RemoteRef,
		"remoteError":  remoteErr,
	}, nil
}

func (s *serveServer) handleBranchMerge(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Source   string `json:"source"`
		Target   string `json:"target"`
		NoFF     bool   `json:"noFF"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Source) == "" {
		return nil, invalidParams("repoPath and source are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	var res model.BranchOpResult
	if strings.TrimSpace(p.Target) != "" {
		res, err = svc.Branch.MergeBranchInto(ctx, p.RepoPath, p.Source, p.Target, p.NoFF)
	} else {
		res, err = svc.Branch.Merge(ctx, p.RepoPath, p.Source, p.NoFF)
	}
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchRebase(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Onto     string `json:"onto"`
		Branch   string `json:"branch"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Onto) == "" {
		return nil, invalidParams("repoPath and onto are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	var res model.BranchOpResult
	if strings.TrimSpace(p.Branch) != "" {
		res, err = svc.Branch.RebaseBranchOnto(ctx, p.RepoPath, p.Branch, p.Onto)
	} else {
		res, err = svc.Branch.Rebase(ctx, p.RepoPath, p.Onto)
	}
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchCheckConflicts(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID     string                  `json:"hostId"`
		RepoPath   string                  `json:"repoPath"`
		Kind       model.ConflictCheckKind `json:"kind"`
		SourceRef  string                  `json:"sourceRef"`
		TargetRef  string                  `json:"targetRef"`
		CommitHash string                  `json:"commitHash"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(string(p.Kind)) == "" {
		return nil, invalidParams("repoPath and kind are required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	return svc.Branch.CheckConflicts(ctx, p.RepoPath, model.ConflictCheckRequest{
		Kind:       p.Kind,
		SourceRef:  strings.TrimSpace(p.SourceRef),
		TargetRef:  strings.TrimSpace(p.TargetRef),
		CommitHash: strings.TrimSpace(p.CommitHash),
	})
}

func (s *serveServer) handleBranchFastForward(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Branch   string `json:"branch"`
		Target   string `json:"target"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	var res model.BranchOpResult
	if strings.TrimSpace(p.Branch) != "" {
		if strings.TrimSpace(p.Target) == "" {
			return nil, invalidParams("target is required when branch is specified")
		}
		res, err = svc.Branch.FastForwardBranchTo(ctx, p.RepoPath, p.Branch, p.Target)
	} else {
		res, err = svc.Branch.FastForward(ctx, p.RepoPath, p.Target)
	}
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchPull(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Strategy string `json:"strategy"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	var strategy model.PullStrategy
	switch strings.ToLower(strings.TrimSpace(p.Strategy)) {
	case "", "rebase":
		strategy = model.PullRebase
	case "ff-only", "ff_only":
		strategy = model.PullFFOnly
	case "merge":
		strategy = model.PullMerge
	default:
		return nil, invalidParams(fmt.Sprintf("unknown pull strategy %q", p.Strategy))
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.Branch.Pull(ctx, p.RepoPath, strategy)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchContinueOp(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.Branch.ContinueOperation(ctx, p.RepoPath)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchSkipOp(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.Branch.SkipOperation(ctx, p.RepoPath)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchAbortOp(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	if err := svc.Branch.AbortOperation(ctx, p.RepoPath); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleBranchResolveConflict(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID              string `json:"hostId"`
		RepoPath            string `json:"repoPath"`
		Path                string `json:"path"`
		Resolution          string `json:"resolution"`
		ExpectedCode        string `json:"expectedCode,omitempty"`
		ExpectedOursOID     string `json:"expectedOursOID,omitempty"`
		ExpectedTheirsOID   string `json:"expectedTheirsOID,omitempty"`
		RequireCleanMarkers bool   `json:"requireCleanMarkers,omitempty"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Path) == "" {
		return nil, invalidParams("repoPath and path are required")
	}
	var resolution model.ConflictResolution
	switch strings.ToLower(strings.TrimSpace(p.Resolution)) {
	case "ours":
		resolution = model.ConflictOurs
	case "theirs":
		resolution = model.ConflictTheirs
	case "resolved", "mark-resolved", "stage":
		resolution = model.ConflictMarkResolved
	default:
		return nil, invalidParams(fmt.Sprintf("unknown conflict resolution %q", p.Resolution))
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	needLiveVerify := p.ExpectedCode != "" ||
		p.ExpectedOursOID != "" ||
		p.ExpectedTheirsOID != "" ||
		(resolution == model.ConflictMarkResolved && p.RequireCleanMarkers)
	if needLiveVerify {
		liveDiff, diffErr := svc.Diff.GetFileDiff(ctx, p.RepoPath, p.Path, diff.DiffOptions{
			KnownStatus: "U",
			Highlight:   false,
		})
		if diffErr != nil {
			return nil, fmt.Errorf("verify conflict state for %s: %w", p.Path, diffErr)
		}
		if liveDiff.Conflict == nil {
			return nil, fmt.Errorf("conflict state changed for %s: file is no longer conflicted; refresh and review again", p.Path)
		}
		if exp := strings.ToUpper(strings.TrimSpace(p.ExpectedCode)); exp != "" && strings.ToUpper(liveDiff.Conflict.Code) != exp {
			return nil, fmt.Errorf("conflict state changed for %s: expected %s, got %s; refresh and review again", p.Path, exp, liveDiff.Conflict.Code)
		}
		if exp := strings.TrimSpace(p.ExpectedOursOID); exp != "" && liveDiff.Conflict.Ours.BlobOID != exp {
			return nil, fmt.Errorf("conflict state changed for %s: ours blob OID drifted; refresh and review again", p.Path)
		}
		if exp := strings.TrimSpace(p.ExpectedTheirsOID); exp != "" && liveDiff.Conflict.Theirs.BlobOID != exp {
			return nil, fmt.Errorf("conflict state changed for %s: theirs blob OID drifted; refresh and review again", p.Path)
		}
		if resolution == model.ConflictMarkResolved && p.RequireCleanMarkers && liveDiff.Conflict.WorkingMarkers != 0 {
			return nil, fmt.Errorf("conflict markers detected on disk for %s; refresh and confirm Stage Anyway", p.Path)
		}
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	if err := svc.Branch.ResolveConflict(ctx, p.RepoPath, p.Path, resolution); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleBranchCherryPick(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID     string `json:"hostId"`
		RepoPath   string `json:"repoPath"`
		CommitHash string `json:"commitHash"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.CommitHash) == "" {
		return nil, invalidParams("repoPath and commitHash are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.Branch.CherryPick(ctx, p.RepoPath, p.CommitHash)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchTagCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Name     string `json:"name"`
		Target   string `json:"target"`
		Message  string `json:"message"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Name) == "" {
		return nil, invalidParams("repoPath and name are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.Branch.CreateTag(ctx, p.RepoPath, p.Name, p.Target, p.Message)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchTagDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID       string `json:"hostId"`
		RepoPath     string `json:"repoPath"`
		Name         string `json:"name"`
		DeleteRemote bool   `json:"deleteRemote"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Name) == "" {
		return nil, invalidParams("repoPath and name are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.Branch.DeleteTag(ctx, p.RepoPath, p.Name, p.DeleteRemote)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchTagPush(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Name     string `json:"name"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Name) == "" {
		return nil, invalidParams("repoPath and name are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.Branch.PushTag(ctx, p.RepoPath, p.Name)
	return branchOpResponse(res, err)
}

// --- Worktree ---

func (s *serveServer) handleWorktreeList(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	worktrees, err := svc.Worktree.List(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"worktrees": nonNilSlice(worktrees)}, nil
}

func (s *serveServer) handleWorktreeCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID     string `json:"hostId"`
		RepoPath   string `json:"repoPath"`
		Branch     string `json:"branch"`
		Path       string `json:"path"`
		NewBranch  bool   `json:"newBranch"`
		StartPoint string `json:"startPoint"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Branch) == "" {
		return nil, invalidParams("repoPath and branch are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	wt, err := svc.Worktree.Create(ctx, p.RepoPath, worktree.CreateOptions{
		Branch:     p.Branch,
		NewBranch:  p.NewBranch,
		BaseRef:    p.StartPoint,
		TargetPath: p.Path,
	})
	if err != nil {
		return nil, err
	}
	if wt.Path != "" {
		s.invalidateHostRepoCaches(hid, p.RepoPath, wt.Path)
	}
	return map[string]any{"worktree": wt}, nil
}

func (s *serveServer) handleWorktreeSafeRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID             string `json:"hostId"`
		RepoPath           string `json:"repoPath"`
		WorktreePath       string `json:"worktreePath"`
		Force              bool   `json:"force"`
		DeleteBranch       bool   `json:"deleteBranch"`
		DeleteOnlyIfMerged bool   `json:"deleteOnlyIfMerged"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.WorktreePath) == "" {
		return nil, invalidParams("repoPath and worktreePath are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	// Resolve symlinks before removal on local host so linked worktree entries still match after deletion.
	cleanRepo := cleanHostCachePath(hid, p.RepoPath)
	cleanWT := cleanHostCachePath(hid, p.WorktreePath)
	defer s.invalidateHostRepoCaches(hid, cleanRepo, cleanWT)
	err = svc.Worktree.SafeRemove(ctx, p.RepoPath, p.WorktreePath, worktree.RemoveOptions{
		Force:              p.Force,
		DeleteBranch:       p.DeleteBranch,
		DeleteOnlyIfMerged: p.DeleteOnlyIfMerged,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// --- Git Flow ---

func (s *serveServer) handleGitFlowDetect(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	cfg, err := svc.GitFlow.Detect(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"config": cfg}, nil
}

func (s *serveServer) handleGitFlowInit(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string              `json:"hostId"`
		RepoPath string              `json:"repoPath"`
		Config   model.GitFlowConfig `json:"config"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	if err := groveapp.ValidateGitFlowInit(p.Config.ProductionBranch, p.Config.DevelopBranch); err != nil {
		return nil, invalidParams(err.Error())
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	if err := svc.GitFlow.Init(ctx, p.RepoPath, p.Config); err != nil {
		return nil, err
	}
	cfg, err := svc.GitFlow.Detect(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"config": cfg}, nil
}

func (s *serveServer) handleGitFlowStart(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Kind     string `json:"kind"`
		Name     string `json:"name"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Kind) == "" || strings.TrimSpace(p.Name) == "" {
		return nil, invalidParams("repoPath, kind, and name are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.GitFlow.Start(ctx, p.RepoPath, model.GitFlowKind(p.Kind), p.Name)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleGitFlowFinish(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID       string `json:"hostId"`
		RepoPath     string `json:"repoPath"`
		Kind         string `json:"kind"`
		Name         string `json:"name"`
		DeleteBranch bool   `json:"deleteBranch"`
		NoTag        bool   `json:"noTag"`
		TagMessage   string `json:"tagMessage"`
		Options      *struct {
			DeleteBranch bool   `json:"DeleteBranch"`
			NoTag        bool   `json:"NoTag"`
			TagMessage   string `json:"TagMessage"`
		} `json:"options"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Kind) == "" || strings.TrimSpace(p.Name) == "" {
		return nil, invalidParams("repoPath, kind, and name are required")
	}
	opts := gitflow.FinishOptions{
		DeleteBranch: p.DeleteBranch,
		NoTag:        p.NoTag,
		TagMessage:   p.TagMessage,
	}
	if p.Options != nil {
		opts.DeleteBranch = opts.DeleteBranch || p.Options.DeleteBranch
		opts.NoTag = opts.NoTag || p.Options.NoTag
		if opts.TagMessage == "" {
			opts.TagMessage = p.Options.TagMessage
		}
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.GitFlow.Finish(ctx, p.RepoPath, model.GitFlowKind(p.Kind), p.Name, opts)
	return branchOpResponse(res, err)
}

// --- Stash ---

func (s *serveServer) handleStashList(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	items, err := svc.Stash.List(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"stashes": nonNilSlice(items)}, nil
}

func (s *serveServer) handleStashCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID           string   `json:"hostId"`
		RepoPath         string   `json:"repoPath"`
		Message          string   `json:"message"`
		IncludeUntracked bool     `json:"includeUntracked"`
		Paths            []string `json:"paths"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	out, err := svc.Stash.Save(ctx, p.RepoPath, stash.SaveOptions{
		Message:          p.Message,
		IncludeUntracked: p.IncludeUntracked,
		Paths:            p.Paths,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"output": out}, nil
}

func (s *serveServer) handleStashRefOp(ctx context.Context, raw json.RawMessage, op string) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Ref      string `json:"ref"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Ref) == "" {
		return nil, invalidParams("repoPath and ref are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	switch op {
	case "apply":
		err = svc.Stash.Apply(ctx, p.RepoPath, p.Ref)
	case "pop":
		err = svc.Stash.Pop(ctx, p.RepoPath, p.Ref)
	case "drop":
		err = svc.Stash.Drop(ctx, p.RepoPath, p.Ref)
	}
	if err != nil {
		if op == "apply" || op == "pop" {
			if state, stErr := svc.Branch.OperationState(ctx, p.RepoPath); stErr == nil && state.HasConflicts {
				return map[string]any{
					"ok":            false,
					"HasConflicts":  true,
					"ConflictFiles": nonNilSlice(state.ConflictFiles),
					"error":         err.Error(),
				}, nil
			}
		}
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleStashFiles(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Ref      string `json:"ref"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Ref) == "" {
		return nil, invalidParams("repoPath and ref are required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	files, err := svc.Stash.GetFiles(ctx, p.RepoPath, p.Ref)
	if err != nil {
		return nil, err
	}
	return map[string]any{"files": nonNilSlice(files)}, nil
}

// --- LFS ---

func (s *serveServer) handleLFSStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	status, err := svc.LFS.Status(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": status}, nil
}

func (s *serveServer) handleLFSFiles(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	files, err := svc.LFS.ListTrackedFiles(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"files": nonNilSlice(files)}, nil
}

func (s *serveServer) handleLFSLocks(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	locks, err := svc.LFS.ListLocks(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"locks": nonNilSlice(locks)}, nil
}

func (s *serveServer) handleLFSLock(ctx context.Context, raw json.RawMessage, lock bool) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Path     string `json:"path"`
		Force    bool   `json:"force"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Path) == "" {
		return nil, invalidParams("repoPath and path are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	if lock {
		err = svc.LFS.Lock(ctx, p.RepoPath, p.Path)
	} else {
		err = svc.LFS.Unlock(ctx, p.RepoPath, p.Path, p.Force)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleLFSPull(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string   `json:"hostId"`
		RepoPath string   `json:"repoPath"`
		Paths    []string `json:"paths"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	if len(p.Paths) == 0 {
		out, err := svc.LFS.Pull(ctx, p.RepoPath, "")
		if err != nil {
			return nil, err
		}
		return map[string]any{"output": out}, nil
	}
	var out strings.Builder
	for _, include := range p.Paths {
		chunk, err := svc.LFS.Pull(ctx, p.RepoPath, include)
		out.WriteString(chunk)
		if err != nil {
			return nil, err
		}
	}
	return map[string]any{"output": out.String()}, nil
}

func (s *serveServer) handleLFSTrack(ctx context.Context, raw json.RawMessage, track bool) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		Pattern  string `json:"pattern"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Pattern) == "" {
		return nil, invalidParams("repoPath and pattern are required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	if track {
		err = svc.LFS.Track(ctx, p.RepoPath, p.Pattern)
	} else {
		err = svc.LFS.Untrack(ctx, p.RepoPath, p.Pattern)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleLFSPrune(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
		DryRun   bool   `json:"dryRun"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	out, err := svc.LFS.Prune(ctx, p.RepoPath, p.DryRun)
	if err != nil {
		return nil, err
	}
	return map[string]any{"output": out}, nil
}

// --- Health ---

func (s *serveServer) handleHealthInspect(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string `json:"hostId"`
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	report, err := svc.Health.CheckRepo(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"report": report}, nil
}

func (s *serveServer) handleHealthApply(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID   string                   `json:"hostId"`
		RepoPath string                   `json:"repoPath"`
		Options  model.MaintenanceOptions `json:"options"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, hid, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	defer s.invalidateHostRepoCaches(hid, p.RepoPath)
	res, err := svc.Health.RunMaintenance(ctx, p.RepoPath, p.Options)
	if err != nil {
		return nil, err
	}
	return map[string]any{"result": res}, nil
}

// --- Config ---

// latestConfig reloads the on-disk config when present so sidecar writes do not
// clobber preferences written concurrently by Desktop GUI or TUI (such as
// ui.create_tag_push and other remembered dialog defaults).
func (s *serveServer) latestConfig() config.Config {
	if s.configPath != "" {
		if _, err := os.Stat(s.configPath); err == nil {
			if disk, err := config.Load(s.configPath); err == nil {
				return disk.Clone()
			}
		}
	}
	_, curCfg, _ := s.snapshotState()
	if curCfg != nil {
		return curCfg.Clone()
	}
	return config.Default().Clone()
}

func (s *serveServer) handleConfigSave(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Config  *config.Config `json:"config"`
		GitOnly bool           `json:"gitOnly"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if p.Config == nil {
		return nil, invalidParams("config is required")
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	base := s.latestConfig()
	var next config.Config
	if p.GitOnly {
		next = base
		next.Git = p.Config.Git
	} else {
		next = p.Config.Clone()
		// Preserve Desktop/TUI/sidebar-owned UI fields (including remembered dialog
		// defaults like create_tag_push), shortcuts, update policy, sidebar state,
		// and remote server state when VS Code saves settings.
		ui := base.UI
		if p.Config.UI.PullStrategy != "" {
			ui.PullStrategy = p.Config.UI.PullStrategy
		}
		if p.Config.UI.HistorySort != "" {
			ui.HistorySort = p.Config.UI.HistorySort
		}
		ui.DiffMode = p.Config.UI.DiffMode
		next.UI = ui
		if len(next.Shortcuts) == 0 && len(base.Shortcuts) > 0 {
			next.Shortcuts = maps.Clone(base.Shortcuts)
		}
		if next.Update == (config.UpdateConfig{}) {
			next.Update = base.Update
		}
		next.Groups.HiddenRepos = slices.Clone(base.Groups.HiddenRepos)
		next.Groups.HiddenDirs = slices.Clone(base.Groups.HiddenDirs)
		next.Groups.PinnedRepos = slices.Clone(base.Groups.PinnedRepos)
		next.Groups.CollapsedGroups = slices.Clone(base.Groups.CollapsedGroups)
		next.Groups.CollapsedHosts = slices.Clone(base.Groups.CollapsedHosts)
		next.RemoteServer = base.RemoteServer
		next.RemoteServer.ListenAddrs = slices.Clone(base.RemoteServer.ListenAddrs)
		if p.Config.Hosts == nil && len(base.Hosts) > 0 {
			next.Hosts = base.Clone().Hosts
		} else if len(next.Hosts) > 0 && len(base.Hosts) > 0 {
			curByID := make(map[string]config.HostConfig, len(base.Hosts))
			for _, h := range base.Hosts {
				curByID[h.ID] = h
			}
			for i := range next.Hosts {
				if existing, ok := curByID[next.Hosts[i].ID]; ok {
					next.Hosts[i].HiddenRepos = slices.Clone(existing.HiddenRepos)
					next.Hosts[i].HiddenDirs = slices.Clone(existing.HiddenDirs)
					next.Hosts[i].PinnedRepos = slices.Clone(existing.PinnedRepos)
					next.Hosts[i].CollapsedGroups = slices.Clone(existing.CollapsedGroups)
				}
			}
		}
	}
	if err := next.Normalize(); err != nil {
		return nil, err
	}
	if err := s.configSaver.SaveNow(s.configPath, &next); err != nil {
		return nil, err
	}
	s.applyConfigLocked(&next)
	return map[string]any{
		"config":          &next,
		"needsOnboarding": next.NeedsOnboarding(),
	}, nil
}

func (s *serveServer) handleConfigSetFileTreeMode(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Enabled *bool `json:"enabled"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if p.Enabled == nil {
		return nil, invalidParams("enabled is required")
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	next := s.latestConfig()
	next.UI.FileTreeMode = *p.Enabled
	if err := s.saveAndSyncConfigLocked(next); err != nil {
		return nil, err
	}
	return map[string]any{
		"fileTreeMode": next.UI.FileTreeMode,
		"config":       &next,
	}, nil
}

// --- Auth ---

type toolchainStatusDTO struct {
	Source           string `json:"Source"`
	GitPath          string `json:"GitPath"`
	GitVersion       string `json:"GitVersion"`
	LFSPath          string `json:"LFSPath"`
	LFSVersion       string `json:"LFSVersion"`
	BundledAvailable bool   `json:"BundledAvailable"`
	BundledPath      string `json:"BundledPath"`
	SystemPath       string `json:"SystemPath"`
	Error            string `json:"Error,omitempty"`
}

func toToolchainDTO(info gitexec.ToolchainInfo) toolchainStatusDTO {
	dto := toolchainStatusDTO{
		Source:           info.Source,
		GitPath:          info.GitPath,
		GitVersion:       info.GitVersion,
		LFSPath:          info.LFSPath,
		LFSVersion:       info.LFSVersion,
		BundledAvailable: info.BundledAvailable,
		BundledPath:      info.BundledPath,
		SystemPath:       info.SystemPath,
	}
	if info.Err != nil {
		dto.Error = info.Err.Error()
	}
	return dto
}

func (s *serveServer) handleAuthToolchainStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID string `json:"hostId"`
	}](raw)
	if err != nil {
		return nil, err
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	_, cfg, _ := s.snapshotState()
	info := svc.ResolveToolchain(ctx, cfg)
	return map[string]any{"toolchain": toToolchainDTO(info)}, nil
}

func (s *serveServer) handleAuthIdentityGet(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID string `json:"hostId"`
	}](raw)
	if err != nil {
		return nil, err
	}
	svc, _, err := s.servicesForHost(p.HostID)
	if err != nil {
		return nil, err
	}
	id, err := svc.Auth.GetGlobalIdentity(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"identity": id}, nil
}

func (s *serveServer) handleAuthIdentitySet(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}](raw)
	if err != nil {
		return nil, err
	}
	svc, _, _ := s.snapshotState()
	if err := svc.Auth.SetGlobalIdentity(ctx, auth.GitIdentity{Name: p.Name, Email: p.Email}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleAuthCredentialsList(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Host  string   `json:"host"`
		Hosts []string `json:"hosts"`
	}](raw)
	if err != nil {
		return nil, err
	}
	svc, _, _ := s.snapshotState()
	helper, err := svc.Auth.GetCredentialHelper(ctx)
	if err != nil {
		return nil, err
	}
	hosts := slices.Clone(p.Hosts)
	if strings.TrimSpace(p.Host) != "" {
		hosts = append([]string{p.Host}, hosts...)
	}
	entries := make([]auth.CredentialCheckResult, 0, len(hosts))
	for _, h := range hosts {
		if strings.TrimSpace(h) == "" {
			continue
		}
		res, err := svc.Auth.CheckHTTPSCredential(ctx, h)
		if err != nil {
			return nil, err
		}
		entries = append(entries, res)
	}
	return map[string]any{
		"helper":  helper,
		"entries": entries,
	}, nil
}

func (s *serveServer) handleAuthCredentialsStore(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		URL      string `json:"url"`
		Host     string `json:"host"`
		Username string `json:"username"`
		Password string `json:"password"`
		Secret   string `json:"secret"`
	}](raw)
	if err != nil {
		return nil, err
	}
	host := strings.TrimSpace(p.URL)
	if host == "" {
		host = strings.TrimSpace(p.Host)
	}
	secret := p.Password
	if secret == "" {
		secret = p.Secret
	}
	if host == "" || strings.TrimSpace(p.Username) == "" || secret == "" {
		return nil, invalidParams("url, username, and password are required")
	}
	svc, _, _ := s.snapshotState()
	if err := svc.Auth.SaveHTTPSCredential(ctx, auth.HTTPSCredential{
		Host:     host,
		Username: p.Username,
		Secret:   secret,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleAuthCredentialsDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		URL      string `json:"url"`
		Host     string `json:"host"`
		Username string `json:"username"`
	}](raw)
	if err != nil {
		return nil, err
	}
	host := strings.TrimSpace(p.URL)
	if host == "" {
		host = strings.TrimSpace(p.Host)
	}
	if host == "" {
		return nil, invalidParams("url is required")
	}
	svc, _, _ := s.snapshotState()
	if err := svc.Auth.DeleteHTTPSCredential(ctx, host, p.Username); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleAuthSSHKeysList(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Dir string `json:"dir"`
	}](raw)
	if err != nil {
		return nil, err
	}
	keys, err := auth.ListSSHKeys(p.Dir)
	if err != nil {
		return nil, err
	}
	return map[string]any{"keys": nonNilSlice(keys)}, nil
}

func (s *serveServer) handleAuthSSHKeyGenerate(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Name       string `json:"name"`
		Comment    string `json:"comment"`
		Passphrase string `json:"passphrase"`
		KeyType    string `json:"keyType"`
		Overwrite  bool   `json:"overwrite"`
		Dir        string `json:"dir"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if p.KeyType != "" && !strings.EqualFold(strings.TrimSpace(p.KeyType), "ed25519") {
		return nil, invalidParams(fmt.Sprintf("unsupported SSH keyType %q (only ed25519 is supported)", p.KeyType))
	}
	key, err := auth.GenerateSSHKey(ctx, auth.GenerateSSHKeyOptions{
		Name:       p.Name,
		Comment:    p.Comment,
		Passphrase: p.Passphrase,
		Overwrite:  p.Overwrite,
		Dir:        p.Dir,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": key}, nil
}

func (s *serveServer) handleAuthSSHKeyTest(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Host    string `json:"host"`
		KeyPath string `json:"keyPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Host) == "" {
		return nil, invalidParams("host is required")
	}
	res, err := auth.TestSSHConnection(ctx, p.Host, p.KeyPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"result": res}, nil
}

// --- Remote Hosts & Peer Server ---

type HostMetaDTO struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Kind            string `json:"kind"`
	OS              string `json:"os"`
	Arch            string `json:"arch"`
	PathSep         string `json:"pathSep"`
	Version         string `json:"version"`
	ProtocolVersion int    `json:"protocolVersion"`
	DaemonManaged   string `json:"daemonManaged,omitempty"`
	Address         string `json:"address,omitempty"`
}

type HiddenEntryDTO struct {
	HostID string `json:"hostId"`
	Value  string `json:"value"`
	Label  string `json:"label"`
	IsDir  bool   `json:"isDir"`
}

type HostConfigDTO struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Kind            string   `json:"kind"`
	Enabled         bool     `json:"enabled"`
	Address         string   `json:"address,omitempty"`
	CertFingerprint string   `json:"certFingerprint,omitempty"`
	SSHTarget       string   `json:"sshTarget,omitempty"`
	Roots           []string `json:"roots,omitempty"`
	AllowAutoStart  bool     `json:"allowAutoStart,omitempty"`
	RemoteBin       string   `json:"remoteBin,omitempty"`
	UploadSource    string   `json:"uploadSource,omitempty"`
	HiddenRepos     []string `json:"hiddenRepos,omitempty"`
	HiddenDirs      []string `json:"hiddenDirs,omitempty"`
	PinnedRepos     []string `json:"pinnedRepos,omitempty"`
	CollapsedGroups []string `json:"collapsedGroups,omitempty"`
}

type HostSnapshotDTO struct {
	Meta           HostMetaDTO                        `json:"meta"`
	Config         *HostConfigDTO                     `json:"config,omitempty"`
	Status         string                             `json:"status"`
	LastError      string                             `json:"lastError,omitempty"`
	RetryInSec     int                                `json:"retryInSec,omitempty"`
	VersionBehind  bool                               `json:"versionBehind"`
	Repos          []model.RepoSummary                `json:"repos"`
	PinnedRepos    []string                           `json:"pinnedRepos"`
	HiddenEntries  []HiddenEntryDTO                   `json:"hiddenEntries"`
	HealthStatus   map[string]model.HealthStatus      `json:"healthStatus,omitempty"`
	RepoOperations map[string]model.RepoOperationKind `json:"repoOperations,omitempty"`
	IsLocal        bool                               `json:"isLocal"`
}

type LocalInterfaceDTO struct {
	IP            string `json:"ip"`
	InterfaceName string `json:"interfaceName"`
	Kind          string `json:"kind"`
	Label         string `json:"label"`
	IsIPv6        bool   `json:"isIPv6"`
}

type BindStatusDTO struct {
	Address string `json:"address"`
	Active  bool   `json:"active"`
	Error   string `json:"error,omitempty"`
}

type ActiveClientDTO struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	RemoteIP    string `json:"remoteIp"`
	ConnectedAt string `json:"connectedAt"`
	ConnCount   int    `json:"connCount"`
}

type TrustedClientDTO struct {
	ClientID     string `json:"clientId"`
	Name         string `json:"name"`
	Fingerprint  string `json:"fingerprint"`
	PairedAt     string `json:"pairedAt"`
	LastSeenAt   string `json:"lastSeenAt"`
	LastRemoteIP string `json:"lastRemoteIp,omitempty"`
}

type PairingWindowStateDTO struct {
	Active    bool   `json:"active"`
	InviteURI string `json:"inviteUri,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
}

type PeerHostStatusDTO struct {
	Running        bool                  `json:"running"`
	ServerFP       string                `json:"serverFp,omitempty"`
	BindStatuses   []BindStatusDTO       `json:"bindStatuses"`
	ActiveClients  []ActiveClientDTO     `json:"activeClients"`
	TrustedClients []TrustedClientDTO    `json:"trustedClients"`
	Pairing        PairingWindowStateDTO `json:"pairing"`
}

type RemoteServerConfigDTO struct {
	Enabled     bool     `json:"enabled"`
	Port        int      `json:"port"`
	ListenAddrs []string `json:"listenAddrs"`
}

type SSHProbeResultDTO struct {
	OS             string   `json:"os"`
	Arch           string   `json:"arch"`
	ResolvedBin    string   `json:"resolvedBin,omitempty"`
	DiskVersion    string   `json:"diskVersion,omitempty"`
	DiskProtocol   int      `json:"diskProtocol,omitempty"`
	DaemonRunning  bool     `json:"daemonRunning"`
	DaemonVersion  string   `json:"daemonVersion,omitempty"`
	DaemonProtocol int      `json:"daemonProtocol,omitempty"`
	DaemonManaged  string   `json:"daemonManaged,omitempty"`
	DaemonRoots    []string `json:"daemonRoots,omitempty"`
	SocketPath     string   `json:"socketPath,omitempty"`
}

type SSHBootstrapPlanDTO struct {
	Action               string `json:"action"`
	Reason               string `json:"reason"`
	ResolvedBin          string `json:"resolvedBin,omitempty"`
	EffectiveVersion     string `json:"effectiveVersion,omitempty"`
	EffectiveProtocol    int    `json:"effectiveProtocol,omitempty"`
	ClientVersion        string `json:"clientVersion"`
	ClientProtocol       int    `json:"clientProtocol"`
	NeedsUploadConsent   bool   `json:"needsUploadConsent"`
	NeedsStartConsent    bool   `json:"needsStartConsent"`
	NeedsUpgradeConsent  bool   `json:"needsUpgradeConsent"`
	CanRestartDaemon     bool   `json:"canRestartDaemon"`
	BypassSystemdDaemon  bool   `json:"bypassSystemdDaemon"`
	UseDaemonBridge      bool   `json:"useDaemonBridge"`
	DaemonManaged        string `json:"daemonManaged,omitempty"`
	SocketPath           string `json:"socketPath,omitempty"`
	TargetUploadPath     string `json:"targetUploadPath,omitempty"`
	ManualInstallCommand string `json:"manualInstallCommand,omitempty"`
}

func formatTimeRFC3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func effectiveRepoSort(cfg *config.Config) string {
	if cfg != nil && cfg.UI.RepoSort == config.RepoSortActive {
		return config.RepoSortActive
	}
	return config.RepoSortGroup
}

func cleanRemoteRoots(roots []string) ([]string, error) {
	var cleaned []string
	for _, raw := range roots {
		if hasControlChars(raw) {
			return nil, errors.New("remote directories must not contain control characters")
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || slices.Contains(cleaned, trimmed) {
			continue
		}
		cleaned = append(cleaned, trimmed)
	}
	return cleaned, nil
}

func hostPinnedList(cfg *config.Config, hostID string) (*[]string, bool) {
	if cfg == nil {
		return nil, false
	}
	if hostID == groveapp.LocalHostID {
		return &cfg.Groups.PinnedRepos, true
	}
	for i := range cfg.Hosts {
		if cfg.Hosts[i].ID == hostID {
			return &cfg.Hosts[i].PinnedRepos, true
		}
	}
	return nil, false
}

func pinnedReposForHost(hostID string, cfg *config.Config) []string {
	list, ok := hostPinnedList(cfg, remoteruntime.FormatHostIDOrLocal(hostID))
	if !ok || list == nil {
		return nil
	}
	return slices.Clone(*list)
}

func toHiddenEntryDTOs(entries []groveapp.HiddenEntry) []HiddenEntryDTO {
	if len(entries) == 0 {
		return nil
	}
	out := make([]HiddenEntryDTO, len(entries))
	for i, e := range entries {
		out[i] = HiddenEntryDTO{
			HostID: e.HostID,
			Value:  e.Value,
			Label:  e.Label,
			IsDir:  e.IsDir,
		}
	}
	return out
}

func allHiddenEntryDTOs(cfg *config.Config) []HiddenEntryDTO {
	if cfg == nil {
		return nil
	}
	out := toHiddenEntryDTOs(groveapp.HiddenEntriesForHost(groveapp.LocalHostID, cfg))
	for _, hc := range cfg.Hosts {
		if hc.ID == "" || hc.ID == groveapp.LocalHostID {
			continue
		}
		out = append(out, toHiddenEntryDTOs(groveapp.HiddenEntriesForHost(hc.ID, cfg))...)
	}
	return out
}

func toHostConfigDTO(hc config.HostConfig) HostConfigDTO {
	return HostConfigDTO{
		ID:              hc.ID,
		Name:            hc.Name,
		Kind:            hc.Kind,
		Enabled:         hc.Enabled,
		Address:         hc.Address,
		CertFingerprint: hc.CertFingerprint,
		SSHTarget:       hc.SSHTarget,
		Roots:           slices.Clone(hc.Roots),
		AllowAutoStart:  hc.AllowAutoStart,
		RemoteBin:       hc.RemoteBin,
		UploadSource:    hc.UploadSource,
		HiddenRepos:     slices.Clone(hc.HiddenRepos),
		HiddenDirs:      slices.Clone(hc.HiddenDirs),
		PinnedRepos:     slices.Clone(hc.PinnedRepos),
		CollapsedGroups: slices.Clone(hc.CollapsedGroups),
	}
}

func fromHostConfigDTO(dto HostConfigDTO) config.HostConfig {
	roots, _ := cleanRemoteRoots(dto.Roots)
	return config.HostConfig{
		ID:              strings.TrimSpace(dto.ID),
		Name:            strings.TrimSpace(dto.Name),
		Kind:            strings.ToLower(strings.TrimSpace(dto.Kind)),
		Enabled:         dto.Enabled,
		Address:         strings.TrimSpace(dto.Address),
		CertFingerprint: strings.TrimSpace(dto.CertFingerprint),
		SSHTarget:       strings.TrimSpace(dto.SSHTarget),
		Roots:           roots,
		AllowAutoStart:  dto.AllowAutoStart,
		RemoteBin:       strings.TrimSpace(dto.RemoteBin),
		UploadSource:    strings.TrimSpace(dto.UploadSource),
	}
}

func toHostSnapshotDTO(snap remoteruntime.HostSnapshot, cfg *config.Config) HostSnapshotDTO {
	hid := remoteruntime.FormatHostIDOrLocal(snap.Meta.ID)
	visibleRepos := groveapp.FilterVisibleRepos(hid, snap.Repos, cfg)
	dto := HostSnapshotDTO{
		Meta: HostMetaDTO{
			ID:              snap.Meta.ID,
			Name:            snap.Meta.Name,
			Kind:            string(snap.Meta.Kind),
			OS:              snap.Meta.OS,
			Arch:            snap.Meta.Arch,
			PathSep:         snap.Meta.PathSep,
			Version:         snap.Meta.Version,
			ProtocolVersion: snap.Meta.ProtocolVersion,
			DaemonManaged:   snap.Meta.DaemonManaged,
			Address:         snap.Meta.Address,
		},
		Status:         string(snap.Status),
		LastError:      snap.LastError,
		RetryInSec:     snap.RetryInSec,
		VersionBehind:  snap.VersionBehind,
		Repos:          nonNilSlice(visibleRepos),
		PinnedRepos:    nonNilSlice(pinnedReposForHost(hid, cfg)),
		HiddenEntries:  nonNilSlice(toHiddenEntryDTOs(groveapp.HiddenEntriesForHost(hid, cfg))),
		HealthStatus:   snap.HealthStatus,
		RepoOperations: snap.RepoOperations,
		IsLocal:        snap.IsLocal,
	}
	if !snap.IsLocal && snap.Config.ID != "" {
		cfgDTO := toHostConfigDTO(snap.Config)
		dto.Config = &cfgDTO
	}
	return dto
}

func toHostSnapshotDTOs(snaps []remoteruntime.HostSnapshot, cfg *config.Config) []HostSnapshotDTO {
	out := make([]HostSnapshotDTO, len(snaps))
	for i, s := range snaps {
		out[i] = toHostSnapshotDTO(s, cfg)
	}
	return out
}

func toLocalInterfaceDTOs(ifaces []netscan.LocalInterface) []LocalInterfaceDTO {
	out := make([]LocalInterfaceDTO, len(ifaces))
	for i, iface := range ifaces {
		out[i] = LocalInterfaceDTO{
			IP:            iface.IP,
			InterfaceName: iface.InterfaceName,
			Kind:          string(iface.Kind),
			Label:         iface.Label,
			IsIPv6:        iface.IsIPv6,
		}
	}
	return out
}

func toPairingWindowDTO(pw peer.PairingWindowState) PairingWindowStateDTO {
	return PairingWindowStateDTO{
		Active:    pw.Active,
		InviteURI: pw.InviteURI,
		ExpiresAt: formatTimeRFC3339(pw.ExpiresAt),
	}
}

func toPeerHostStatusDTO(st server.PeerHostStatus) PeerHostStatusDTO {
	binds := make([]BindStatusDTO, len(st.BindStatuses))
	for i, b := range st.BindStatuses {
		binds[i] = BindStatusDTO{Address: b.Address, Active: b.Active, Error: b.Error}
	}
	active := make([]ActiveClientDTO, len(st.ActiveClients))
	for i, c := range st.ActiveClients {
		active[i] = ActiveClientDTO{
			Fingerprint: c.Fingerprint,
			Name:        c.Name,
			RemoteIP:    c.RemoteIP,
			ConnectedAt: formatTimeRFC3339(c.ConnectedAt),
			ConnCount:   c.ConnCount,
		}
	}
	trusted := make([]TrustedClientDTO, len(st.TrustedClients))
	for i, c := range st.TrustedClients {
		trusted[i] = TrustedClientDTO{
			ClientID:     c.ClientID,
			Name:         c.Name,
			Fingerprint:  c.Fingerprint,
			PairedAt:     formatTimeRFC3339(c.PairedAt),
			LastSeenAt:   formatTimeRFC3339(c.LastSeenAt),
			LastRemoteIP: c.LastRemoteIP,
		}
	}
	return PeerHostStatusDTO{
		Running:        st.Running,
		ServerFP:       st.ServerFP,
		BindStatuses:   binds,
		ActiveClients:  active,
		TrustedClients: trusted,
		Pairing:        toPairingWindowDTO(st.Pairing),
	}
}

func toRemoteServerConfigDTO(cfg config.RemoteServerConfig) RemoteServerConfigDTO {
	port := cfg.Port
	if port <= 0 {
		port = config.DefaultRemoteServerPort
	}
	return RemoteServerConfigDTO{
		Enabled:     cfg.Enabled,
		Port:        port,
		ListenAddrs: nonNilSlice(slices.Clone(cfg.ListenAddrs)),
	}
}

func toSSHProbeDTO(p ssh.ProbeResult) SSHProbeResultDTO {
	return SSHProbeResultDTO{
		OS:             p.OS,
		Arch:           p.Arch,
		ResolvedBin:    p.ResolvedBin,
		DiskVersion:    p.DiskVersion,
		DiskProtocol:   p.DiskProtocol,
		DaemonRunning:  p.DaemonRunning,
		DaemonVersion:  p.DaemonVersion,
		DaemonProtocol: p.DaemonProtocol,
		DaemonManaged:  p.DaemonManaged,
		DaemonRoots:    slices.Clone(p.DaemonRoots),
		SocketPath:     p.SocketPath,
	}
}

func toSSHPlanDTO(pl ssh.BootstrapPlan) SSHBootstrapPlanDTO {
	return SSHBootstrapPlanDTO{
		Action:               string(pl.Action),
		Reason:               pl.Reason,
		ResolvedBin:          pl.ResolvedBin,
		EffectiveVersion:     pl.EffectiveVersion,
		EffectiveProtocol:    pl.EffectiveProtocol,
		ClientVersion:        pl.ClientVersion,
		ClientProtocol:       pl.ClientProtocol,
		NeedsUploadConsent:   pl.NeedsUploadConsent,
		NeedsStartConsent:    pl.NeedsStartConsent,
		NeedsUpgradeConsent:  pl.NeedsUpgradeConsent,
		CanRestartDaemon:     pl.CanRestartDaemon,
		BypassSystemdDaemon:  pl.BypassSystemdDaemon,
		UseDaemonBridge:      pl.UseDaemonBridge,
		DaemonManaged:        pl.DaemonManaged,
		SocketPath:           pl.SocketPath,
		TargetUploadPath:     pl.TargetUploadPath,
		ManualInstallCommand: pl.ManualInstallCommand,
	}
}

func (s *serveServer) saveAndSyncConfigLocked(next config.Config) error {
	if err := next.Normalize(); err != nil {
		return err
	}
	if err := s.configSaver.SaveNow(s.configPath, &next); err != nil {
		return err
	}
	s.applyConfigLocked(&next)
	return nil
}

func (s *serveServer) handleRemoteListHosts() (any, error) {
	rm := s.ensureRemoteManager()
	_, cfg, _ := s.snapshotState()
	return map[string]any{
		"hosts":         toHostSnapshotDTOs(rm.Snapshots(), cfg),
		"repoSort":      effectiveRepoSort(cfg),
		"hiddenEntries": nonNilSlice(allHiddenEntryDTOs(cfg)),
	}, nil
}

func (s *serveServer) handleRemoteRefreshHost(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID string `json:"hostId"`
	}](raw)
	if err != nil {
		return nil, err
	}
	rm := s.ensureRemoteManager()
	hid := remoteruntime.FormatHostIDOrLocal(p.HostID)
	s.invalidateHostRepoCaches(hid, "")
	repos, err := rm.RefreshHost(ctx, hid)
	if err != nil {
		return nil, err
	}
	_, cfg, _ := s.snapshotState()
	visibleRepos := groveapp.FilterVisibleRepos(hid, repos, cfg)
	resp := map[string]any{"repos": nonNilSlice(visibleRepos)}
	if snap, ok := rm.Snapshot(hid); ok {
		resp["host"] = toHostSnapshotDTO(snap, cfg)
	}
	return resp, nil
}

func (s *serveServer) handleRemoteFetchHost(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID string `json:"hostId"`
	}](raw)
	if err != nil {
		return nil, err
	}
	rm := s.ensureRemoteManager()
	hid := remoteruntime.FormatHostIDOrLocal(p.HostID)
	res, err := rm.FetchHost(ctx, hid)
	s.invalidateHostRepoCaches(hid, "")
	if err != nil {
		return nil, err
	}
	return map[string]any{"result": res}, nil
}

func (s *serveServer) handleRemoteReconnectHost(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID string `json:"hostId"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.HostID) == "" || p.HostID == groveapp.LocalHostID {
		return nil, invalidParams("remote hostId is required")
	}
	rm := s.ensureRemoteManager()
	rm.ReconnectHost(p.HostID)
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleRemoteDisconnectHost(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID string `json:"hostId"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.HostID) == "" || p.HostID == groveapp.LocalHostID {
		return nil, invalidParams("remote hostId is required")
	}
	rm := s.ensureRemoteManager()
	rm.DisconnectHost(p.HostID)
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleRemoteUpgradeHost(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID string `json:"hostId"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.HostID) == "" || p.HostID == groveapp.LocalHostID {
		return nil, invalidParams("remote hostId is required")
	}
	rm := s.ensureRemoteManager()
	if err := rm.UpgradeHost(ctx, p.HostID); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleRemotePairPeer(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		InviteURI   string   `json:"inviteUri"`
		DisplayName string   `json:"displayName"`
		Roots       []string `json:"roots"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.InviteURI) == "" {
		return nil, invalidParams("inviteUri is required")
	}
	cleanedRoots, err := cleanRemoteRoots(p.Roots)
	if err != nil {
		return nil, invalidParams(err.Error())
	}

	rm := s.ensureRemoteManager()
	_, curCfg, _ := s.snapshotState()
	hc, err := rm.PairPeer(ctx, p.InviteURI, p.DisplayName, curCfg.Hosts)
	if err != nil {
		return nil, err
	}
	hc.Roots = slices.Clone(cleanedRoots)

	s.configMu.Lock()
	defer s.configMu.Unlock()
	next := s.latestConfig()
	hc.ID = remoteruntime.GenerateHostID(hc.Name, next.Hosts)
	next.Hosts = append(next.Hosts, hc)
	if err := s.saveAndSyncConfigLocked(next); err != nil {
		return nil, err
	}
	return map[string]any{
		"host":  toHostConfigDTO(hc),
		"hosts": toHostSnapshotDTOs(rm.Snapshots(), &next),
	}, nil
}

func (s *serveServer) handleRemoteProbeSSH(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Host HostConfigDTO `json:"host"`
	}](raw)
	if err != nil {
		return nil, err
	}
	hc := fromHostConfigDTO(p.Host)
	hc.Kind = config.HostKindSSH
	if hc.ID == "" {
		hc.ID = "probe"
	}
	if hc.Name == "" {
		hc.Name = hc.SSHTarget
	}
	rm := s.ensureRemoteManager()
	probe, plan, err := rm.ProbeSSH(ctx, hc)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"probe": toSSHProbeDTO(probe),
		"plan":  toSSHPlanDTO(plan),
	}, nil
}

func (s *serveServer) handleRemoteSaveHost(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Host struct {
			ID              string   `json:"id"`
			Name            string   `json:"name"`
			Kind            string   `json:"kind"`
			Enabled         *bool    `json:"enabled"`
			Address         string   `json:"address"`
			CertFingerprint string   `json:"certFingerprint"`
			SSHTarget       string   `json:"sshTarget"`
			Roots           []string `json:"roots"`
			AllowAutoStart  *bool    `json:"allowAutoStart"`
			RemoteBin       string   `json:"remoteBin"`
			UploadSource    string   `json:"uploadSource"`
		} `json:"host"`
	}](raw)
	if err != nil {
		return nil, err
	}
	cleanedRoots, err := cleanRemoteRoots(p.Host.Roots)
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	hc := config.HostConfig{
		ID:              strings.TrimSpace(p.Host.ID),
		Name:            strings.TrimSpace(p.Host.Name),
		Kind:            strings.ToLower(strings.TrimSpace(p.Host.Kind)),
		Address:         strings.TrimSpace(p.Host.Address),
		CertFingerprint: strings.TrimSpace(p.Host.CertFingerprint),
		SSHTarget:       strings.TrimSpace(p.Host.SSHTarget),
		Roots:           cleanedRoots,
		RemoteBin:       strings.TrimSpace(p.Host.RemoteBin),
		UploadSource:    strings.TrimSpace(p.Host.UploadSource),
	}
	if hc.ID == groveapp.LocalHostID {
		return nil, invalidParams("host.id cannot be 'local'")
	}
	if hasControlChars(hc.Name) {
		return nil, invalidParams("host.name must not contain control characters")
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	next := s.latestConfig()

	existingIdx := -1
	if hc.ID != "" {
		existingIdx = slices.IndexFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == hc.ID })
	}
	if existingIdx >= 0 {
		existing := next.Hosts[existingIdx]
		if hc.Kind == "" {
			hc.Kind = existing.Kind
		}
		if p.Host.Enabled != nil {
			hc.Enabled = *p.Host.Enabled
		} else {
			hc.Enabled = existing.Enabled
		}
		if p.Host.AllowAutoStart != nil {
			hc.AllowAutoStart = *p.Host.AllowAutoStart
		} else {
			hc.AllowAutoStart = existing.AllowAutoStart
		}
		if hc.Kind == config.HostKindPeer {
			hc.Address = cmp.Or(hc.Address, existing.Address)
			hc.CertFingerprint = cmp.Or(hc.CertFingerprint, existing.CertFingerprint)
		}
		// Always preserve sidebar-owned visibility, pinning, and collapse fields when editing host config.
		hc.HiddenRepos = slices.Clone(existing.HiddenRepos)
		hc.HiddenDirs = slices.Clone(existing.HiddenDirs)
		hc.PinnedRepos = slices.Clone(existing.PinnedRepos)
		hc.CollapsedGroups = slices.Clone(existing.CollapsedGroups)
	} else {
		if p.Host.Enabled != nil {
			hc.Enabled = *p.Host.Enabled
		} else {
			hc.Enabled = true
		}
		if p.Host.AllowAutoStart != nil {
			hc.AllowAutoStart = *p.Host.AllowAutoStart
		}
	}

	if hc.Kind != config.HostKindPeer && hc.Kind != config.HostKindSSH {
		return nil, invalidParams("host.kind must be 'peer' or 'ssh'")
	}
	if hc.Name == "" {
		if hc.Kind == config.HostKindSSH {
			hc.Name = hc.SSHTarget
		} else if existingIdx >= 0 {
			hc.Name = cmp.Or(next.Hosts[existingIdx].Name, hc.Address, hc.ID)
		} else {
			hc.Name = hc.Address
		}
	}
	if hc.Name == "" {
		return nil, invalidParams("host.name is required")
	}
	if hc.Kind == config.HostKindSSH {
		if err := remoteruntime.ValidateSSHHostConfig(hc); err != nil {
			return nil, invalidParams(err.Error())
		}
	} else if hc.Address == "" {
		return nil, invalidParams("host.address is required for peer host")
	}

	if existingIdx >= 0 {
		next.Hosts[existingIdx] = hc
	} else {
		if hc.ID == "" {
			hc.ID = remoteruntime.GenerateHostID(hc.Name, next.Hosts)
		}
		next.Hosts = append(next.Hosts, hc)
	}
	if err := s.saveAndSyncConfigLocked(next); err != nil {
		return nil, err
	}
	rm := s.ensureRemoteManager()
	return map[string]any{
		"host":  toHostConfigDTO(hc),
		"hosts": toHostSnapshotDTOs(rm.Snapshots(), &next),
	}, nil
}

func (s *serveServer) handleRemoteRemoveHost(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID string `json:"hostId"`
	}](raw)
	if err != nil {
		return nil, err
	}
	hid := strings.TrimSpace(p.HostID)
	if hid == "" || hid == groveapp.LocalHostID {
		return nil, invalidParams("remote hostId is required")
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	next := s.latestConfig()
	next.Hosts = slices.DeleteFunc(next.Hosts, func(h config.HostConfig) bool {
		return h.ID == hid
	})
	next.Groups.CollapsedHosts = slices.DeleteFunc(next.Groups.CollapsedHosts, func(id string) bool {
		return id == hid
	})
	if err := s.saveAndSyncConfigLocked(next); err != nil {
		return nil, err
	}
	s.invalidateHostRepoCaches(hid, "")
	rm := s.ensureRemoteManager()
	return map[string]any{
		"ok":    true,
		"hosts": toHostSnapshotDTOs(rm.Snapshots(), &next),
	}, nil
}

func (s *serveServer) handleRemoteToggleHost(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		HostID  string `json:"hostId"`
		Enabled bool   `json:"enabled"`
	}](raw)
	if err != nil {
		return nil, err
	}
	hid := strings.TrimSpace(p.HostID)
	if hid == "" || hid == groveapp.LocalHostID {
		return nil, invalidParams("remote hostId is required")
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	next := s.latestConfig()
	var updated config.HostConfig
	found := false
	for i := range next.Hosts {
		if next.Hosts[i].ID == hid {
			next.Hosts[i].Enabled = p.Enabled
			updated = next.Hosts[i]
			found = true
			break
		}
	}
	if !found {
		return nil, invalidParams(fmt.Sprintf("host %q not found", hid))
	}
	if err := s.saveAndSyncConfigLocked(next); err != nil {
		return nil, err
	}
	rm := s.ensureRemoteManager()
	return map[string]any{
		"host":  toHostConfigDTO(updated),
		"hosts": toHostSnapshotDTOs(rm.Snapshots(), &next),
	}, nil
}

func (s *serveServer) handleRemoteServerStatus() (any, error) {
	rm := s.ensureRemoteManager()
	_, curCfg, _ := s.snapshotState()
	ifaces, _ := rm.RescanInterfaces()
	return map[string]any{
		"status":     toPeerHostStatusDTO(rm.PeerServerStatus()),
		"interfaces": toLocalInterfaceDTOs(ifaces),
		"config":     toRemoteServerConfigDTO(curCfg.RemoteServer),
	}, nil
}

func (s *serveServer) handleRemoteRescanInterfaces() (any, error) {
	rm := s.ensureRemoteManager()
	ifaces, err := rm.RescanInterfaces()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"interfaces": toLocalInterfaceDTOs(ifaces),
	}, nil
}

func (s *serveServer) handleRemoteToggleServer(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Enabled bool `json:"enabled"`
	}](raw)
	if err != nil {
		return nil, err
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	curCfg := s.latestConfig()
	rm := s.ensureRemoteManager()
	port := curCfg.RemoteServer.Port
	if port <= 0 {
		port = config.DefaultRemoteServerPort
	}
	addrs := slices.Clone(curCfg.RemoteServer.ListenAddrs)
	st, startErr := rm.SetPeerServerEnabled(p.Enabled, port, addrs)
	if startErr != nil {
		return nil, startErr
	}

	next := s.latestConfig()
	next.RemoteServer.Enabled = p.Enabled
	next.RemoteServer.Port = port
	if len(next.RemoteServer.ListenAddrs) == 0 && len(st.BindStatuses) > 0 {
		for _, bs := range st.BindStatuses {
			if bs.Active && bs.Address != "" {
				next.RemoteServer.ListenAddrs = append(next.RemoteServer.ListenAddrs, bs.Address)
			}
		}
	}
	if err := next.Normalize(); err != nil {
		return nil, err
	}
	if err := s.configSaver.SaveNow(s.configPath, &next); err != nil {
		return nil, err
	}
	s.stateMu.Lock()
	s.cfg = &next
	s.stateMu.Unlock()

	return map[string]any{
		"status": toPeerHostStatusDTO(st),
		"config": toRemoteServerConfigDTO(next.RemoteServer),
	}, nil
}

func (s *serveServer) handleRemoteSaveServer(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Port        int      `json:"port"`
		ListenAddrs []string `json:"listenAddrs"`
	}](raw)
	if err != nil {
		return nil, err
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	port := p.Port
	if port == 0 {
		port = config.DefaultRemoteServerPort
	}
	rm := s.ensureRemoteManager()
	st, err := rm.ReconfigurePeerServer(port, p.ListenAddrs)
	if err != nil {
		return nil, err
	}

	next := s.latestConfig()
	next.RemoteServer.Port = port
	next.RemoteServer.ListenAddrs = slices.Clone(p.ListenAddrs)
	if err := next.Normalize(); err != nil {
		return nil, err
	}
	if err := s.configSaver.SaveNow(s.configPath, &next); err != nil {
		return nil, err
	}
	s.stateMu.Lock()
	s.cfg = &next
	s.stateMu.Unlock()

	return map[string]any{
		"status": toPeerHostStatusDTO(st),
		"config": toRemoteServerConfigDTO(next.RemoteServer),
	}, nil
}

func (s *serveServer) handleRemoteGeneratePairingInvite(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Address string `json:"address"`
		TTLSec  int    `json:"ttlSec"`
	}](raw)
	if err != nil {
		return nil, err
	}
	var ttl time.Duration
	if p.TTLSec > 0 {
		ttl = time.Duration(p.TTLSec) * time.Second
	}
	rm := s.ensureRemoteManager()
	pw, err := rm.GeneratePairingInvite(p.Address, ttl)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pairing": toPairingWindowDTO(pw),
		"status":  toPeerHostStatusDTO(rm.PeerServerStatus()),
	}, nil
}

func (s *serveServer) handleRemoteCancelPairingInvite() (any, error) {
	rm := s.ensureRemoteManager()
	st := rm.CancelPairingInvite()
	return map[string]any{
		"status": toPeerHostStatusDTO(st),
	}, nil
}

func (s *serveServer) handleRemoteRevokeClient(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Fingerprint string `json:"fingerprint"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Fingerprint) == "" {
		return nil, invalidParams("fingerprint is required")
	}
	rm := s.ensureRemoteManager()
	st, err := rm.RevokePairedClient(p.Fingerprint)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status": toPeerHostStatusDTO(st),
	}, nil
}
