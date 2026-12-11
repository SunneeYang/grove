package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/sync/errgroup"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/auth"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/history"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/worktree"
)

func (s *serveServer) dispatch(ctx context.Context, method string, rawParams json.RawMessage) (any, error) {
	if s.beforeDispatch != nil {
		if err := s.beforeDispatch(ctx, method); err != nil {
			return nil, err
		}
	}
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": serveProtocolVersion,
			"groveVersion":    groveSidecarVersion,
			"configPath":      s.configPath,
			"tempMediaDir":    s.tempMediaDir,
		}, nil

	// Workspace
	case "workspace.scan":
		return s.handleWorkspaceScan(ctx)
	case "workspace.refreshRepo":
		return s.handleWorkspaceRefreshRepo(ctx, rawParams)
	case "workspace.addRoot":
		return s.handleWorkspaceAddRoot(ctx, rawParams)
	case "workspace.batchFetch":
		return s.handleWorkspaceBatch(ctx, rawParams, false)
	case "workspace.batchPullFF":
		return s.handleWorkspaceBatch(ctx, rawParams, true)
	case "workspace.cancelBatch":
		return map[string]any{"cancelled": s.cancelAllBatches()}, nil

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

	// Branch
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
	case "branch.fastForward":
		return s.handleBranchFastForward(ctx, rawParams)
	case "branch.pull":
		return s.handleBranchPull(ctx, rawParams)
	case "branch.continueOp":
		return s.handleBranchContinueOp(ctx, rawParams)
	case "branch.abortOp":
		return s.handleBranchAbortOp(ctx, rawParams)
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
		_, cfg, _ := s.snapshotState()
		return map[string]any{"config": cfg, "configPath": s.configPath}, nil
	case "config.save":
		return s.handleConfigSave(rawParams)

	// Auth
	case "auth.toolchainStatus":
		return s.handleAuthToolchainStatus(ctx)
	case "auth.identityGet":
		return s.handleAuthIdentityGet(ctx)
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

func (s *serveServer) handleWorkspaceScan(ctx context.Context) (any, error) {
	svc, cfg, _ := s.snapshotState()

	discovered, err := svc.Workspace.Discover(ctx)
	if err != nil {
		return nil, err
	}
	if len(discovered) > 0 {
		_ = s.sendNotification("workspace.discovered", map[string]any{
			"repos": discovered,
		})
	}

	events, unsubscribe := s.bus.Subscribe(max(16, len(discovered)+4))
	doneForward := make(chan struct{})
	go func() {
		defer close(doneForward)
		for event := range events {
			if event.Type != model.EventRepoUpdated || event.Repo == nil {
				continue
			}
			_ = s.sendNotification("workspace.repoUpdated", map[string]any{
				"repo": *event.Repo,
			})
		}
	}()

	repos, err := svc.Workspace.ScanAll(ctx)
	unsubscribe()
	<-doneForward
	if err != nil {
		return nil, err
	}
	if s.watchCoord != nil {
		s.watchCoord.QueueRepos(repos, false)
	}
	return map[string]any{
		"repos":  nonNilSlice(repos),
		"config": cfg,
	}, nil
}

func (s *serveServer) handleWorkspaceRefreshRepo(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
		Fetch    bool   `json:"fetch"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
	repo, err := svc.Workspace.RefreshRepo(ctx, p.RepoPath)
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

	_, curCfg, _ := s.snapshotState()
	next := curCfg.Clone()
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
	return map[string]any{"config": &next}, nil
}

func (s *serveServer) handleWorkspaceBatch(ctx context.Context, raw json.RawMessage, pullFF bool) (any, error) {
	p, err := decodeParams[struct {
		Paths []string `json:"paths"`
	}](raw)
	if err != nil {
		return nil, err
	}

	batchCtx, batchCancel := context.WithCancel(ctx)
	batchID := s.registerBatchCancel(batchCancel)
	defer func() {
		s.unregisterBatchCancel(batchID)
		batchCancel()
	}()

	svc, _, _ := s.snapshotState()
	paths := p.Paths
	if len(paths) == 0 {
		cached := svc.Workspace.GetCached()
		if len(cached) > 0 {
			paths = make([]string, 0, len(cached))
			for _, repo := range cached {
				paths = append(paths, repo.Path)
			}
		} else {
			discovered, err := svc.Workspace.Discover(batchCtx)
			if err != nil {
				return nil, err
			}
			paths = make([]string, 0, len(discovered))
			for _, repo := range discovered {
				paths = append(paths, repo.Path)
			}
		}
	}

	op := "fetch"
	if pullFF {
		op = "pull"
	}

	events, unsubscribe := s.bus.Subscribe(max(16, len(paths)+2))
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
			_ = s.sendNotification("batch.progress", map[string]any{
				"done":      bp.Completed,
				"total":     bp.Total,
				"repo":      repo,
				"repoName":  bp.Item.RepoName,
				"operation": bp.Operation,
				"status":    status,
				"output":    bp.Item.Output,
				"error":     bp.Item.Error,
			})
		}
	}()

	var res model.BatchResult
	if pullFF {
		res, err = svc.Workspace.BatchPullFF(batchCtx, paths)
	} else {
		res, err = svc.Workspace.BatchFetch(batchCtx, paths)
	}
	unsubscribe()
	<-doneForward
	if len(paths) > 0 {
		s.invalidateRepoCaches(paths...)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"result": res}, nil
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

	limit := p.Limit
	if limit <= 0 {
		limit = 200
	}
	sortOrder := model.SortByDate
	if p.Sort == string(model.SortByTopo) {
		sortOrder = model.SortByTopo
	}

	cleanTarget := cleanCachePath(target)
	cleanRepo := cleanTarget
	if strings.TrimSpace(p.RepoPath) != "" {
		cleanRepo = cleanCachePath(p.RepoPath)
	}
	commitKey := commitListCacheKey{target: cleanTarget, sortOrder: sortOrder, limit: limit}

	svc, _, _ := s.snapshotState()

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
		if entry, ok := s.repoCache.Get(cleanTarget, ""); ok {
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
		if cachedTags, ok := s.tagCache[cleanTarget]; ok {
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
		if cleanTarget != "" && cleanRepo != "" && cleanTarget != cleanRepo {
			s.worktreeOwners[cleanTarget] = cleanRepo
		}
		if needSnap {
			entry := s.repoCache.TouchOrCreate(cleanTarget, cleanRepo)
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
			s.tagCache[cleanTarget] = tagCopy
			s.repoCache.PutTags(cleanTarget, tagCopy)
		} else if p.ForceRefresh {
			delete(s.tagCache, cleanTarget)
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
		s.startDiffPrefetch(target, snap.Changes, cacheGen)
	}

	return buildSnapshotResponse(svc, snap, tags, commits, hasMore), nil
}

func (s *serveServer) startDiffPrefetch(repoPath string, changes []model.FileChange, cacheGen uint64) {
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
		RepoPath     string `json:"repoPath"`
		ForceRefresh bool   `json:"forceRefresh"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	cleanTarget := cleanCachePath(p.RepoPath)

	s.cacheMu.Lock()
	if !p.ForceRefresh {
		if cached, ok := s.tagCache[cleanTarget]; ok {
			out := slices.Clone(cached)
			s.cacheMu.Unlock()
			return map[string]any{"tags": nonNilSlice(out)}, nil
		}
	}
	gen := s.cacheGen
	s.cacheMu.Unlock()

	svc, _, _ := s.snapshotState()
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
		s.tagCache[cleanTarget] = tagCopy
		s.repoCache.PutTags(cleanTarget, tagCopy)
	}
	s.cacheMu.Unlock()

	return map[string]any{"tags": nonNilSlice(tags)}, nil
}

func (s *serveServer) handleRepoScanOperations(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Paths []string `json:"paths"`
	}](raw)
	if err != nil {
		return nil, err
	}
	svc, _, _ := s.snapshotState()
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
		cleanCachePath(p.RepoPath),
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
	svc, _, _ := s.snapshotState()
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
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, _ := s.snapshotState()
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
		RepoPath   string `json:"repoPath"`
		CommitHash string `json:"commitHash"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.CommitHash) == "" {
		return nil, invalidParams("repoPath and commitHash are required")
	}
	cleanRepo := cleanCachePath(p.RepoPath)
	hash := strings.TrimSpace(p.CommitHash)

	s.cacheMu.Lock()
	if files, ok := s.commitFilesCache.Get(cleanRepo, hash); ok {
		out := slices.Clone(files)
		s.cacheMu.Unlock()
		return map[string]any{"files": nonNilSlice(out)}, nil
	}
	gen := s.cacheGen
	s.cacheMu.Unlock()

	svc, _, _ := s.snapshotState()
	files, err := svc.Diff.GetCommitFiles(ctx, p.RepoPath, hash)
	if err != nil {
		return nil, err
	}

	s.cacheMu.Lock()
	if s.cacheGen == gen {
		s.commitFilesCache.Put(cleanRepo, hash, slices.Clone(files))
	}
	s.cacheMu.Unlock()

	return map[string]any{"files": nonNilSlice(files)}, nil
}

func (s *serveServer) handleDiffGetRangeFiles(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	svc, _, _ := s.snapshotState()
	files, err := svc.Diff.GetRangeDiff(ctx, p.RepoPath, p.RefA, p.RefB)
	if err != nil {
		return nil, err
	}
	return map[string]any{"files": nonNilSlice(files)}, nil
}

func (s *serveServer) handleDiffGetContent(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
		Ref      string `json:"ref"`
		Path     string `json:"path"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	relPath, err := cleanRepoRelPath(p.Path)
	if err != nil {
		return nil, invalidParams(err.Error())
	}

	var data []byte
	ref := strings.TrimSpace(p.Ref)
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
		RepoPath string   `json:"repoPath"`
		Paths    []string `json:"paths"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	if err := svc.Diff.StageHunk(ctx, p.RepoPath, p.Path, p.Hunk, p.Staged); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleDiffDiscardHunk(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	if err := svc.Diff.DiscardHunk(ctx, p.RepoPath, p.Path, p.Hunk); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleDiffDiscardFiles(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string   `json:"repoPath"`
		Paths    []string `json:"paths"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	if err := svc.Diff.DiscardFiles(ctx, p.RepoPath, p.Paths); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleDiffCommit(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
		RepoPath       string `json:"repoPath"`
		Remote         string `json:"remote"`
		Branch         string `json:"branch"`
		SetUpstream    bool   `json:"setUpstream"`
		ForceWithLease bool   `json:"forceWithLease"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	out, err := svc.Diff.Push(ctx, p.RepoPath, diff.PushOptions{
		Remote:         p.Remote,
		Branch:         p.Branch,
		SetUpstream:    p.SetUpstream,
		ForceWithLease: p.ForceWithLease,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"output": out}, nil
}

func (s *serveServer) handleDiffBuildMRURL(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
		Branch   string `json:"branch"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, _ := s.snapshotState()
	u, err := svc.Diff.BuildMRURL(ctx, p.RepoPath, p.Branch)
	if err != nil {
		return nil, err
	}
	return map[string]any{"url": u}, nil
}

// --- History ---

func (s *serveServer) handleHistoryListCommits(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	svc, _, _ := s.snapshotState()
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
		RepoPath string `json:"repoPath"`
		Query    string `json:"query"`
		Sort     string `json:"sort"`
		Limit    int    `json:"limit"`
		Skip     int    `json:"skip"`
		Ref      string `json:"ref"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 200
	}
	sortOrder := model.SortByDate
	if p.Sort == string(model.SortByTopo) {
		sortOrder = model.SortByTopo
	}
	svc, _, _ := s.snapshotState()
	commits, err := svc.History.ListCommits(ctx, p.RepoPath, history.CommitQuery{
		Skip:        p.Skip,
		Limit:       limit,
		Search:      p.Query,
		Ref:         p.Ref,
		AllBranches: p.Ref == "",
		SortOrder:   sortOrder,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"commits": nonNilSlice(commits)}, nil
}

// --- Branch ---

func (s *serveServer) handleBranchCheckout(ctx context.Context, raw json.RawMessage, stashFirst bool) (any, error) {
	p, err := decodeParams[struct {
		RepoPath     string `json:"repoPath"`
		Target       string `json:"target"`
		IsCommit     bool   `json:"isCommit"`
		StashMessage string `json:"stashMessage"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Target) == "" {
		return nil, invalidParams("repoPath and target are required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()

	req := groveapp.CheckoutRequest{
		TargetPath: p.RepoPath,
		BaseRef:    p.Target,
		SaveStash:  stashFirst,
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
	if stashFirst && strings.TrimSpace(p.StashMessage) != "" {
		changes, err := svc.Diff.ListChanges(ctx, p.RepoPath)
		if err != nil {
			return nil, err
		}
		if len(changes) > 0 {
			if _, err := svc.Stash.Save(ctx, p.RepoPath, stash.SaveOptions{
				Message:          p.StashMessage,
				IncludeUntracked: true,
			}); err != nil {
				return nil, err
			}
			customStashed = true
		}
		req.SaveStash = false
	}

	outcome, err := groveapp.ExecuteCheckout(ctx, svc.Branch, svc.Worktree, req)
	if err != nil {
		return nil, err
	}
	if customStashed {
		outcome.SaveStash = true
	}
	return map[string]any{"outcome": outcome}, nil
}

func (s *serveServer) handleBranchCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	res, err := svc.Branch.CreateBranch(ctx, p.RepoPath, p.Name, p.StartPoint, p.Checkout)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchRename(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	res, err := svc.Branch.RenameBranch(ctx, p.RepoPath, p.OldName, p.NewName)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	var res model.BranchOpResult
	if strings.TrimSpace(p.Branch) != "" {
		res, err = svc.Branch.RebaseBranchOnto(ctx, p.RepoPath, p.Branch, p.Onto)
	} else {
		res, err = svc.Branch.Rebase(ctx, p.RepoPath, p.Onto)
	}
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchFastForward(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	res, err := svc.Branch.Pull(ctx, p.RepoPath, strategy)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchContinueOp(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	res, err := svc.Branch.ContinueOperation(ctx, p.RepoPath)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchAbortOp(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	if err := svc.Branch.AbortOperation(ctx, p.RepoPath); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleBranchCherryPick(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath   string `json:"repoPath"`
		CommitHash string `json:"commitHash"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.CommitHash) == "" {
		return nil, invalidParams("repoPath and commitHash are required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	res, err := svc.Branch.CherryPick(ctx, p.RepoPath, p.CommitHash)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchTagCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	res, err := svc.Branch.CreateTag(ctx, p.RepoPath, p.Name, p.Target, p.Message)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchTagDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	res, err := svc.Branch.DeleteTag(ctx, p.RepoPath, p.Name, p.DeleteRemote)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleBranchTagPush(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
		Name     string `json:"name"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Name) == "" {
		return nil, invalidParams("repoPath and name are required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	res, err := svc.Branch.PushTag(ctx, p.RepoPath, p.Name)
	return branchOpResponse(res, err)
}

// --- Worktree ---

func (s *serveServer) handleWorktreeList(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, _ := s.snapshotState()
	worktrees, err := svc.Worktree.List(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"worktrees": nonNilSlice(worktrees)}, nil
}

func (s *serveServer) handleWorktreeCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
		s.invalidateRepoCaches(p.RepoPath, wt.Path)
	}
	return map[string]any{"worktree": wt}, nil
}

func (s *serveServer) handleWorktreeSafeRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	// Resolve symlinks before removal so linked worktree entries still match after deletion.
	cleanRepo := cleanCachePath(p.RepoPath)
	cleanWT := cleanCachePath(p.WorktreePath)
	defer s.invalidateRepoCaches(cleanRepo, cleanWT)
	svc, _, _ := s.snapshotState()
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
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, _ := s.snapshotState()
	cfg, err := svc.GitFlow.Detect(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"config": cfg}, nil
}

func (s *serveServer) handleGitFlowInit(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	res, err := svc.GitFlow.Start(ctx, p.RepoPath, model.GitFlowKind(p.Kind), p.Name)
	return branchOpResponse(res, err)
}

func (s *serveServer) handleGitFlowFinish(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	res, err := svc.GitFlow.Finish(ctx, p.RepoPath, model.GitFlowKind(p.Kind), p.Name, opts)
	return branchOpResponse(res, err)
}

// --- Stash ---

func (s *serveServer) handleStashList(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, _ := s.snapshotState()
	items, err := svc.Stash.List(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"stashes": nonNilSlice(items)}, nil
}

func (s *serveServer) handleStashCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
		RepoPath string `json:"repoPath"`
		Ref      string `json:"ref"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Ref) == "" {
		return nil, invalidParams("repoPath and ref are required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	switch op {
	case "apply":
		err = svc.Stash.Apply(ctx, p.RepoPath, p.Ref)
	case "pop":
		err = svc.Stash.Pop(ctx, p.RepoPath, p.Ref)
	case "drop":
		err = svc.Stash.Drop(ctx, p.RepoPath, p.Ref)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *serveServer) handleStashFiles(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
		Ref      string `json:"ref"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Ref) == "" {
		return nil, invalidParams("repoPath and ref are required")
	}
	svc, _, _ := s.snapshotState()
	files, err := svc.Stash.GetFiles(ctx, p.RepoPath, p.Ref)
	if err != nil {
		return nil, err
	}
	return map[string]any{"files": nonNilSlice(files)}, nil
}

// --- LFS ---

func (s *serveServer) handleLFSStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, _ := s.snapshotState()
	status, err := svc.LFS.Status(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": status}, nil
}

func (s *serveServer) handleLFSFiles(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, _ := s.snapshotState()
	files, err := svc.LFS.ListTrackedFiles(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"files": nonNilSlice(files)}, nil
}

func (s *serveServer) handleLFSLocks(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, _ := s.snapshotState()
	locks, err := svc.LFS.ListLocks(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"locks": nonNilSlice(locks)}, nil
}

func (s *serveServer) handleLFSLock(ctx context.Context, raw json.RawMessage, lock bool) (any, error) {
	p, err := decodeParams[struct {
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
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
		RepoPath string   `json:"repoPath"`
		Paths    []string `json:"paths"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
		RepoPath string `json:"repoPath"`
		Pattern  string `json:"pattern"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" || strings.TrimSpace(p.Pattern) == "" {
		return nil, invalidParams("repoPath and pattern are required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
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
		RepoPath string `json:"repoPath"`
		DryRun   bool   `json:"dryRun"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	out, err := svc.LFS.Prune(ctx, p.RepoPath, p.DryRun)
	if err != nil {
		return nil, err
	}
	return map[string]any{"output": out}, nil
}

// --- Health ---

func (s *serveServer) handleHealthInspect(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string `json:"repoPath"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	svc, _, _ := s.snapshotState()
	report, err := svc.Health.CheckRepo(ctx, p.RepoPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"report": report}, nil
}

func (s *serveServer) handleHealthApply(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		RepoPath string                   `json:"repoPath"`
		Options  model.MaintenanceOptions `json:"options"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RepoPath) == "" {
		return nil, invalidParams("repoPath is required")
	}
	defer s.invalidateRepoCaches(p.RepoPath)
	svc, _, _ := s.snapshotState()
	res, err := svc.Health.RunMaintenance(ctx, p.RepoPath, p.Options)
	if err != nil {
		return nil, err
	}
	return map[string]any{"result": res}, nil
}

// --- Config ---

func (s *serveServer) handleConfigSave(raw json.RawMessage) (any, error) {
	p, err := decodeParams[struct {
		Config *config.Config `json:"config"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if p.Config == nil {
		return nil, invalidParams("config is required")
	}
	next := p.Config.Clone()
	if err := next.Normalize(); err != nil {
		return nil, err
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	if err := s.configSaver.SaveNow(s.configPath, &next); err != nil {
		return nil, err
	}
	s.applyConfigLocked(&next)
	return map[string]any{"config": &next}, nil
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

func (s *serveServer) handleAuthToolchainStatus(ctx context.Context) (any, error) {
	svc, cfg, _ := s.snapshotState()
	info := svc.ResolveToolchain(ctx, cfg)
	return map[string]any{"toolchain": toToolchainDTO(info)}, nil
}

func (s *serveServer) handleAuthIdentityGet(ctx context.Context) (any, error) {
	svc, _, _ := s.snapshotState()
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
