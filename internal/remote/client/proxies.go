package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"grove/internal/app"
	"grove/internal/core/auth"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/highlight"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

// Compile-time assertions verifying all 10 remote proxies satisfy app.*Service interfaces.
var (
	_ app.WorkspaceService = (*WorkspaceProxy)(nil)
	_ app.WorktreeService  = (*WorktreeProxy)(nil)
	_ app.DiffService      = (*DiffProxy)(nil)
	_ app.HistoryService   = (*HistoryProxy)(nil)
	_ app.BranchService    = (*BranchProxy)(nil)
	_ app.StashService     = (*StashProxy)(nil)
	_ app.GitFlowService   = (*GitFlowProxy)(nil)
	_ app.LFSService       = (*LFSProxy)(nil)
	_ app.HealthService    = (*HealthProxy)(nil)
	_ app.AuthService      = (*AuthProxy)(nil)
)

func callOpResult[T any](ctx context.Context, conn *rpc.Conn, method string, params any) (T, error) {
	var env server.OpResult[T]
	if err := conn.Call(ctx, method, params, &env); err != nil {
		var zero T
		return zero, err
	}
	return env.Value, rpc.DecodeError(env.Err)
}

func callDiff(
	ctx context.Context,
	conn *rpc.Conn,
	method string,
	params any,
	opts diff.DiffOptions,
	slimWire bool,
	getHighlighter func() *highlight.Highlighter,
) (model.FileDiff, error) {
	var (
		out              model.FileDiff
		slim             server.SlimFileDiff
		previewOldImg    []byte
		previewNewImg    []byte
		previewTable     *model.TableDiff
		previewDecodeErr error
		onStream         rpc.StreamHandler
	)
	if opts.PublishPreview != nil {
		onStream = func(kind string, payload json.RawMessage) {
			if kind != server.StreamDiffPreview {
				return
			}
			var preview model.FileDiff
			if err := json.Unmarshal(payload, &preview); err != nil {
				if slimWire && previewDecodeErr == nil {
					previewDecodeErr = fmt.Errorf("decode %s preview: %w", method, err)
				}
				return
			}
			if slimWire {
				if preview.Image != nil {
					if preview.Image.Old != nil && len(preview.Image.Old.Data) > 0 {
						previewOldImg = preview.Image.Old.Data
					}
					if preview.Image.New != nil && len(preview.Image.New.Data) > 0 {
						previewNewImg = preview.Image.New.Data
					}
				}
				if preview.Table != nil {
					previewTable = preview.Table
				}
			}
			opts.PublishPreview(preview)
		}
	}
	if !slimWire {
		err := conn.CallStream(ctx, method, params, &out, onStream)
		return out, err
	}
	if err := conn.CallStream(ctx, method, params, &slim, onStream); err != nil {
		return model.FileDiff{}, err
	}
	if slim.Diff == nil {
		return model.FileDiff{}, fmt.Errorf("missing diff payload in slim response for %s", method)
	}
	out = *slim.Diff
	if slim.OmitImageOld {
		if out.Image == nil || out.Image.Old == nil || len(previewOldImg) == 0 {
			if previewDecodeErr != nil {
				return model.FileDiff{}, fmt.Errorf("missing preview image old data for %s: %w", method, previewDecodeErr)
			}
			return model.FileDiff{}, fmt.Errorf("missing preview image old data for %s", method)
		}
		out.Image.Old.Data = previewOldImg
	}
	if slim.OmitImageNew {
		if out.Image == nil || out.Image.New == nil || len(previewNewImg) == 0 {
			if previewDecodeErr != nil {
				return model.FileDiff{}, fmt.Errorf("missing preview image new data for %s: %w", method, previewDecodeErr)
			}
			return model.FileDiff{}, fmt.Errorf("missing preview image new data for %s", method)
		}
		out.Image.New.Data = previewNewImg
	}
	if slim.OmitTable {
		if previewTable == nil {
			if previewDecodeErr != nil {
				return model.FileDiff{}, fmt.Errorf("missing preview table data for %s: %w", method, previewDecodeErr)
			}
			return model.FileDiff{}, fmt.Errorf("missing preview table data for %s", method)
		}
		out.Table = previewTable
	}
	if opts.Highlight && !opts.OmitFullDocument &&
		len(out.OldTokens) == 0 && len(out.NewTokens) == 0 &&
		(slim.OldTokenRows > 0 || slim.NewTokenRows > 0) &&
		getHighlighter != nil {
		hl := getHighlighter()
		oldPath := out.OldPath
		if oldPath == "" {
			oldPath = out.Path
		}
		if slim.OldTokenRows > 0 && slim.NewTokenRows > 0 {
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				out.OldTokens = hydrateDocTokens(ctx, hl, oldPath, out.OldLines, slim.OldTokenRows)
			}()
			out.NewTokens = hydrateDocTokens(ctx, hl, out.Path, out.NewLines, slim.NewTokenRows)
			wg.Wait()
		} else if slim.OldTokenRows > 0 {
			out.OldTokens = hydrateDocTokens(ctx, hl, oldPath, out.OldLines, slim.OldTokenRows)
		} else {
			out.NewTokens = hydrateDocTokens(ctx, hl, out.Path, out.NewLines, slim.NewTokenRows)
		}
	}
	return out, nil
}

func hydrateDocTokens(ctx context.Context, hl *highlight.Highlighter, path string, lines []string, wantRows int) [][]model.HighlightToken {
	if wantRows <= 0 || hl == nil {
		return nil
	}
	var src []byte
	if len(lines) > 0 {
		text := strings.Join(lines, "\n")
		if wantRows > len(lines) {
			text += "\n"
		}
		src = []byte(text)
	}
	toks := hl.HighlightDocumentContext(ctx, path, src)
	if len(toks) > wantRows {
		toks = toks[:wantRows]
	}
	return toks
}

func stripHunkTokens(h model.DiffHunk) model.DiffHunk {
	if len(h.Lines) == 0 {
		return h
	}
	lines := slices.Clone(h.Lines)
	for i := range lines {
		lines[i].Tokens = nil
	}
	h.Lines = lines
	return h
}

// WorkspaceProxy implements app.WorkspaceService over RPC.
type WorkspaceProxy struct {
	conn       *rpc.Conn
	sessionCtx context.Context

	mu     sync.RWMutex
	cached []model.RepoSummary
}

func (p *WorkspaceProxy) replaceCached(repos []model.RepoSummary) {
	cp := make([]model.RepoSummary, len(repos))
	for i, r := range repos {
		r.Worktrees = slices.Clone(r.Worktrees)
		cp[i] = r
	}
	p.mu.Lock()
	p.cached = cp
	p.mu.Unlock()
}

func declaredMainWorktreePath(repo model.RepoSummary) (string, bool) {
	for _, wt := range repo.Worktrees {
		if wt.IsMain && wt.Path != "" {
			return wt.Path, true
		}
	}
	return "", false
}

func worktreeInfoFromRefresh(repo model.RepoSummary, existing *model.WorktreeInfo) model.WorktreeInfo {
	wtDirty := repo.StagedCount+repo.UnstagedCount+repo.UntrackedCount > 0
	for _, rwt := range repo.Worktrees {
		if !rwt.IsMain && rwt.Path == repo.Path {
			if repo.LastError == "" {
				rwt.IsDirty = wtDirty
			}
			return rwt
		}
	}
	var wt model.WorktreeInfo
	if existing != nil {
		wt = *existing
	} else {
		wt.Path = repo.Path
	}
	if len(repo.Worktrees) == 0 && repo.LastError == "" {
		wt.Branch = repo.Branch
		wt.HeadSHA = repo.HeadSHA
		wt.IsDetached = repo.Detached
		wt.IsDirty = wtDirty
		wt.IsPrunable = false
	}
	return wt
}

func (p *WorkspaceProxy) detachStaleChildLocked(childPath, keepParentPath string) {
	for i := range p.cached {
		if p.cached[i].Path == keepParentPath {
			continue
		}
		wts := p.cached[i].Worktrees
		for j := 0; j < len(wts); {
			if !wts[j].IsMain && wts[j].Path == childPath {
				if !wts[j].IsPrunable && p.cached[i].WorktreeCount > 0 {
					p.cached[i].WorktreeCount--
				}
				wts = slices.Delete(wts, j, j+1)
				continue
			}
			j++
		}
		p.cached[i].Worktrees = wts
	}
}

func (p *WorkspaceProxy) upsertCached(repo model.RepoSummary) {
	repo.Worktrees = slices.Clone(repo.Worktrees)
	p.mu.Lock()
	defer p.mu.Unlock()

	if mainPath, hasMain := declaredMainWorktreePath(repo); hasMain {
		if mainPath == repo.Path {
			// Full summary explicitly declares repo.Path as a main/independent repository.
			// Detach any stale linked-worktree reference if this path was previously reused.
			p.detachStaleChildLocked(repo.Path, repo.Path)
			for i := range p.cached {
				if p.cached[i].Path == repo.Path {
					p.cached[i] = repo
					return
				}
			}
			p.cached = append(p.cached, repo)
			return
		}

		// Full summary explicitly declares repo.Path as a linked worktree belonging to mainPath.
		p.detachStaleChildLocked(repo.Path, mainPath)
		parentIdx := -1
		for i := range p.cached {
			if p.cached[i].Path == mainPath {
				parentIdx = i
				break
			}
		}
		if parentIdx >= 0 {
			// Drop any stale top-level entry for repo.Path if an independent repo was replaced by a worktree.
			for i := 0; i < len(p.cached); {
				if i != parentIdx && p.cached[i].Path == repo.Path {
					p.cached = slices.Delete(p.cached, i, i+1)
					if i < parentIdx {
						parentIdx--
					}
					continue
				}
				i++
			}
			for j := range p.cached[parentIdx].Worktrees {
				wt := &p.cached[parentIdx].Worktrees[j]
				if !wt.IsMain && wt.Path == repo.Path {
					wasPrunable := wt.IsPrunable
					*wt = worktreeInfoFromRefresh(repo, wt)
					if wasPrunable && !wt.IsPrunable {
						p.cached[parentIdx].WorktreeCount++
					} else if !wasPrunable && wt.IsPrunable && p.cached[parentIdx].WorktreeCount > 0 {
						p.cached[parentIdx].WorktreeCount--
					}
					return
				}
			}
			wt := worktreeInfoFromRefresh(repo, nil)
			p.cached[parentIdx].Worktrees = append(p.cached[parentIdx].Worktrees, wt)
			if !wt.IsPrunable {
				p.cached[parentIdx].WorktreeCount++
			}
			return
		}
	}

	// Incomplete or error summary without a declared main worktree, or linked worktree whose parent is uncached.
	for i := range p.cached {
		if p.cached[i].Path == repo.Path {
			p.cached[i] = repo
			return
		}
	}
	if len(repo.Worktrees) == 0 {
		for i := range p.cached {
			for j := range p.cached[i].Worktrees {
				wt := &p.cached[i].Worktrees[j]
				if !wt.IsMain && wt.Path == repo.Path {
					if repo.LastError == "" {
						wasPrunable := wt.IsPrunable
						*wt = worktreeInfoFromRefresh(repo, wt)
						if wasPrunable && !wt.IsPrunable {
							p.cached[i].WorktreeCount++
						}
					}
					return
				}
			}
		}
	}
	p.cached = append(p.cached, repo)
}

func (p *WorkspaceProxy) ScanAll(ctx context.Context) ([]model.RepoSummary, error) {
	bg := gitexec.IsBackground(ctx) || workspace.UsesSharedScanCache(ctx)
	var repos []model.RepoSummary
	if err := p.conn.Call(ctx, server.MethodWorkspaceScanAll, server.WorkspaceScanAllReq{Background: &bg}, &repos); err != nil {
		return nil, err
	}
	p.replaceCached(repos)
	return repos, nil
}

func (p *WorkspaceProxy) Discover(ctx context.Context) ([]workspace.RepoLocation, error) {
	var locs []workspace.RepoLocation
	err := p.conn.Call(ctx, server.MethodWorkspaceDiscover, nil, &locs)
	return locs, err
}

func (p *WorkspaceProxy) RefreshRepo(ctx context.Context, repoPath string) (model.RepoSummary, error) {
	bg := gitexec.IsBackground(ctx) || workspace.UsesSharedScanCache(ctx)
	repo, err := callOpResult[model.RepoSummary](ctx, p.conn, server.MethodWorkspaceRefreshRepo, server.WorkspaceRefreshRepoReq{
		RepoPath:   repoPath,
		Background: &bg,
	})
	if err == nil && repo.Path != "" {
		p.upsertCached(repo)
	}
	return repo, err
}

func (p *WorkspaceProxy) GetCached() []model.RepoSummary {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.cached == nil {
		return nil
	}
	out := make([]model.RepoSummary, len(p.cached))
	for i, r := range p.cached {
		r.Worktrees = slices.Clone(r.Worktrees)
		out[i] = r
	}
	return out
}

func (p *WorkspaceProxy) SetGroupOrder(order []string) {
	base := p.sessionCtx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, 2*time.Second)
	defer cancel()
	_ = p.conn.Call(ctx, server.MethodWorkspaceSetGroupOrder, server.SetGroupOrderReq{Order: order}, nil)
}

func (p *WorkspaceProxy) Fetch(ctx context.Context, path string) error {
	return p.conn.Call(ctx, server.MethodWorkspaceFetch, server.PathReq{Path: path}, nil)
}

func (p *WorkspaceProxy) BatchFetch(ctx context.Context, repoPaths []string) (model.BatchResult, error) {
	return callOpResult[model.BatchResult](ctx, p.conn, server.MethodWorkspaceBatchFetch, server.RepoPathsReq{RepoPaths: repoPaths})
}

func (p *WorkspaceProxy) BatchPullFF(ctx context.Context, repoPaths []string) (model.BatchResult, error) {
	return callOpResult[model.BatchResult](ctx, p.conn, server.MethodWorkspaceBatchPullFF, server.RepoPathsReq{RepoPaths: repoPaths})
}

func (p *WorkspaceProxy) OpenExternal(_ context.Context, _ string, tool workspace.ExternalTool) error {
	return fmt.Errorf("%w: open %s", ErrRemoteUnsupported, tool)
}

func (p *WorkspaceProxy) OpenExternalApp(_ context.Context, _, appName string) error {
	return fmt.Errorf("%w: open app %q", ErrRemoteUnsupported, appName)
}

func (p *WorkspaceProxy) CheckPathExists(ctx context.Context, path string) (bool, error) {
	var resp server.ExistsResp
	if err := p.conn.Call(ctx, server.MethodWorkspaceCheckPathExists, server.PathReq{Path: path}, &resp); err != nil {
		return false, err
	}
	return resp.Exists, nil
}

// WorktreeProxy implements app.WorktreeService over RPC.
type WorktreeProxy struct {
	conn *rpc.Conn
}

func (p *WorktreeProxy) List(ctx context.Context, repoPath string) ([]model.WorktreeInfo, error) {
	var out []model.WorktreeInfo
	err := p.conn.Call(ctx, server.MethodWorktreeList, server.RepoPathReq{RepoPath: repoPath}, &out)
	return out, err
}

func (p *WorktreeProxy) Create(ctx context.Context, repoPath string, opts worktree.CreateOptions) (model.WorktreeInfo, error) {
	var out model.WorktreeInfo
	err := p.conn.Call(ctx, server.MethodWorktreeCreate, server.WorktreeCreateReq{RepoPath: repoPath, Opts: opts}, &out)
	return out, err
}

func (p *WorktreeProxy) SafeRemove(ctx context.Context, repoPath, worktreePath string, opts worktree.RemoveOptions) error {
	method := server.MethodWorktreeSafeRemove
	if opts.ExpectedHead != "" || opts.ExpectedBranch != "" {
		// An older peer may silently ignore unknown JSON fields. Never
		// downgrade a confirmed checkout to removal by path alone.
		method = server.MethodWorktreeRemoveChecked
	}
	err := p.conn.Call(ctx, method, server.WorktreeSafeRemoveReq{
		RepoPath:     repoPath,
		WorktreePath: worktreePath,
		Opts:         opts,
	}, nil)
	if method == server.MethodWorktreeRemoveChecked && errors.Is(err, rpc.ErrMethodNotFound) {
		return errors.New("Can't verify the worktree. Update Grove on your computer before removing it.")
	}
	return err
}

// DiffProxy implements app.DiffService over RPC.
type DiffProxy struct {
	conn           *rpc.Conn
	slimWire       bool
	getHighlighter func() *highlight.Highlighter
}

func (p *DiffProxy) ReviewChanges(ctx context.Context, repoPath string, opts diff.ReviewOptions) (diff.Review, error) {
	var out diff.Review
	err := p.conn.Call(ctx, server.MethodDiffReviewChanges, server.ReviewChangesReq{RepoPath: repoPath, Options: opts}, &out)
	if errors.Is(err, rpc.ErrMethodNotFound) {
		return diff.Review{}, errors.ErrUnsupported
	}
	return out, err
}

func (p *DiffProxy) ListChanges(ctx context.Context, repoPath string) ([]model.FileChange, error) {
	var out []model.FileChange
	err := p.conn.Call(ctx, server.MethodDiffListChanges, server.RepoPathReq{RepoPath: repoPath}, &out)
	return out, err
}

func (p *DiffProxy) GetFileDiff(ctx context.Context, repoPath, filePath string, opts diff.DiffOptions) (model.FileDiff, error) {
	return callDiff(ctx, p.conn, server.MethodDiffGetFileDiff, server.GetFileDiffReq{
		RepoPath: repoPath,
		FilePath: filePath,
		Opts:     server.FromDiffOptions(opts),
	}, opts, p.slimWire, p.getHighlighter)
}

func (p *DiffProxy) GetCommitFiles(ctx context.Context, repoPath, commitHash string) ([]model.FileChange, error) {
	var out []model.FileChange
	err := p.conn.Call(ctx, server.MethodDiffGetCommitFiles, server.CommitHashReq{RepoPath: repoPath, CommitHash: commitHash}, &out)
	return out, err
}

func (p *DiffProxy) GetCommitFileDiff(ctx context.Context, repoPath, commitHash, filePath string, opts diff.DiffOptions) (model.FileDiff, error) {
	return callDiff(ctx, p.conn, server.MethodDiffGetCommitFileDiff, server.CommitFileDiffReq{
		RepoPath:   repoPath,
		CommitHash: commitHash,
		FilePath:   filePath,
		Opts:       server.FromDiffOptions(opts),
	}, opts, p.slimWire, p.getHighlighter)
}

func (p *DiffProxy) GetRangeDiff(ctx context.Context, repoPath, fromRef, toRef string) ([]model.FileChange, error) {
	var out []model.FileChange
	err := p.conn.Call(ctx, server.MethodDiffGetRangeDiff, server.RangeDiffReq{RepoPath: repoPath, FromRef: fromRef, ToRef: toRef}, &out)
	return out, err
}

func (p *DiffProxy) GetRangeFileDiff(ctx context.Context, repoPath, fromRef, toRef, filePath string, opts diff.DiffOptions) (model.FileDiff, error) {
	return callDiff(ctx, p.conn, server.MethodDiffGetRangeFileDiff, server.RangeFileDiffReq{
		RepoPath: repoPath,
		FromRef:  fromRef,
		ToRef:    toRef,
		FilePath: filePath,
		Opts:     server.FromDiffOptions(opts),
	}, opts, p.slimWire, p.getHighlighter)
}

func (p *DiffProxy) StageFiles(ctx context.Context, repoPath string, paths []string) error {
	return p.conn.Call(ctx, server.MethodDiffStageFiles, server.FilePathsReq{RepoPath: repoPath, Paths: paths}, nil)
}

func (p *DiffProxy) UnstageFiles(ctx context.Context, repoPath string, paths []string) error {
	return p.conn.Call(ctx, server.MethodDiffUnstageFiles, server.FilePathsReq{RepoPath: repoPath, Paths: paths}, nil)
}

func (p *DiffProxy) StageHunk(ctx context.Context, repoPath, filePath string, hunk model.DiffHunk, unstage bool) error {
	return p.conn.Call(ctx, server.MethodDiffStageHunk, server.StageHunkReq{
		RepoPath: repoPath,
		FilePath: filePath,
		Hunk:     stripHunkTokens(hunk),
		Unstage:  unstage,
	}, nil)
}

func (p *DiffProxy) DiscardFiles(ctx context.Context, repoPath string, paths []string) error {
	return p.conn.Call(ctx, server.MethodDiffDiscardFiles, server.FilePathsReq{RepoPath: repoPath, Paths: paths}, nil)
}

func (p *DiffProxy) DiscardHunk(ctx context.Context, repoPath, filePath string, hunk model.DiffHunk) error {
	return p.conn.Call(ctx, server.MethodDiffDiscardHunk, server.DiscardHunkReq{
		RepoPath: repoPath,
		FilePath: filePath,
		Hunk:     stripHunkTokens(hunk),
	}, nil)
}

func (p *DiffProxy) Commit(ctx context.Context, repoPath string, opts diff.CommitOptions) (string, error) {
	var resp server.StringResp
	err := p.conn.Call(ctx, server.MethodDiffCommit, server.CommitReq{RepoPath: repoPath, Opts: opts}, &resp)
	return resp.Value, err
}

func (p *DiffProxy) Push(ctx context.Context, repoPath string, opts diff.PushOptions) (string, error) {
	return callOpResult[string](ctx, p.conn, server.MethodDiffPush, server.PushReq{RepoPath: repoPath, Opts: opts})
}

func (p *DiffProxy) BuildMRURL(ctx context.Context, repoPath, baseBranch string) (string, error) {
	var resp server.StringResp
	err := p.conn.Call(ctx, server.MethodDiffBuildMRURL, server.BuildMRURLReq{RepoPath: repoPath, BaseBranch: baseBranch}, &resp)
	return resp.Value, err
}

// HistoryProxy implements app.HistoryService over RPC.
type HistoryProxy struct {
	conn           *rpc.Conn
	slimWire       bool
	getHighlighter func() *highlight.Highlighter
}

func (p *HistoryProxy) ListCommits(ctx context.Context, repoPath string, query history.CommitQuery) ([]model.CommitItem, error) {
	var out []model.CommitItem
	err := p.conn.Call(ctx, server.MethodHistoryListCommits, server.ListCommitsReq{RepoPath: repoPath, Query: query}, &out)
	if err == nil && p.slimWire && len(out) > 0 {
		if query.Filtered() {
			history.BuildGraphFiltered(out, "")
		} else {
			history.BuildGraph(out, "")
		}
	}
	return out, err
}

func (p *HistoryProxy) GetCommitDetail(ctx context.Context, repoPath, commitHash string) (model.CommitItem, error) {
	var out model.CommitItem
	err := p.conn.Call(ctx, server.MethodHistoryGetCommitDetail, server.CommitHashReq{RepoPath: repoPath, CommitHash: commitHash}, &out)
	return out, err
}

func (p *HistoryProxy) GetCommitFiles(ctx context.Context, repoPath, commitHash string) ([]model.FileChange, error) {
	var out []model.FileChange
	err := p.conn.Call(ctx, server.MethodHistoryGetCommitFiles, server.CommitHashReq{RepoPath: repoPath, CommitHash: commitHash}, &out)
	return out, err
}

func (p *HistoryProxy) GetCommitFileDiff(ctx context.Context, repoPath, commitHash, filePath string, opts diff.DiffOptions) (model.FileDiff, error) {
	return callDiff(ctx, p.conn, server.MethodHistoryGetCommitFileDiff, server.CommitFileDiffReq{
		RepoPath:   repoPath,
		CommitHash: commitHash,
		FilePath:   filePath,
		Opts:       server.FromDiffOptions(opts),
	}, opts, p.slimWire, p.getHighlighter)
}

// BranchProxy implements app.BranchService over RPC.
type BranchProxy struct {
	conn     *rpc.Conn
	batchOps bool
}

func (p *BranchProxy) ListBranches(ctx context.Context, repoPath string) ([]model.BranchInfo, error) {
	var out []model.BranchInfo
	err := p.conn.Call(ctx, server.MethodBranchListBranches, server.RepoPathReq{RepoPath: repoPath}, &out)
	return out, err
}

func (p *BranchProxy) ListTags(ctx context.Context, repoPath string, limit int) ([]model.TagInfo, error) {
	var out []model.TagInfo
	err := p.conn.Call(ctx, server.MethodBranchListTags, server.ListTagsReq{RepoPath: repoPath, Limit: limit}, &out)
	return out, err
}

func (p *BranchProxy) InProgressOperation(ctx context.Context, repoPath string) (model.RepoOperationState, error) {
	var out model.RepoOperationState
	err := p.conn.Call(ctx, server.MethodBranchInProgressOperation, server.RepoPathReq{RepoPath: repoPath}, &out)
	return out, err
}

func (p *BranchProxy) InProgressOperations(ctx context.Context, paths []string) ([]app.RepoOperationResult, error) {
	if !p.batchOps {
		return nil, errors.ErrUnsupported
	}
	var results []app.RepoOperationResult
	err := p.conn.Call(ctx, rpc.MethodBranchInProgressOperations, server.RepoPathsReq{RepoPaths: paths}, &results)
	if errors.Is(err, rpc.ErrMethodNotFound) {
		return nil, errors.ErrUnsupported
	}
	if err == nil && len(results) != len(paths) {
		return nil, fmt.Errorf("received %d operation results for %d repositories", len(results), len(paths))
	}
	return results, err
}

func (p *BranchProxy) OperationState(ctx context.Context, repoPath string) (model.RepoOperationState, error) {
	var out model.RepoOperationState
	err := p.conn.Call(ctx, server.MethodBranchOperationState, server.RepoPathReq{RepoPath: repoPath}, &out)
	return out, err
}

func (p *BranchProxy) OperationStateWithProgress(ctx context.Context, repoPath string) (model.RepoOperationState, branch.RebaseProgress, error) {
	var resp server.OperationStateWithProgressResp
	err := p.conn.Call(ctx, server.MethodBranchOperationStateWithProgress, server.RepoPathReq{RepoPath: repoPath}, &resp)
	return resp.State, resp.Progress, err
}

func (p *BranchProxy) ResolveRefSHA(ctx context.Context, repoPath, ref string) (string, error) {
	var resp server.StringResp
	err := p.conn.Call(ctx, server.MethodBranchResolveRefSHA, server.RepoRefReq{RepoPath: repoPath, Ref: ref}, &resp)
	return resp.Value, err
}

func (p *BranchProxy) Switch(ctx context.Context, repoPath, branchName string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchSwitch, server.RepoRefReq{RepoPath: repoPath, Ref: branchName})
}

func (p *BranchProxy) CheckoutCommit(ctx context.Context, repoPath, targetRef string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchCheckoutCommit, server.RepoRefReq{RepoPath: repoPath, Ref: targetRef})
}

func (p *BranchProxy) StashAndSwitch(ctx context.Context, repoPath, targetRef string, detach bool) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchStashAndSwitch, server.StashAndSwitchReq{
		RepoPath: repoPath, TargetRef: targetRef, Detach: detach,
	})
}

func (p *BranchProxy) CreateBranch(ctx context.Context, repoPath, name, startPoint string, checkout bool) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchCreateBranch, server.CreateBranchReq{
		RepoPath: repoPath, Name: name, StartPoint: startPoint, Checkout: checkout,
	})
}

func (p *BranchProxy) DeleteBranch(ctx context.Context, repoPath, name string, force bool, remoteRef string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchDeleteBranch, server.DeleteBranchReq{
		RepoPath: repoPath, Name: name, Force: force, RemoteRef: remoteRef,
	})
}

func (p *BranchProxy) RenameBranch(ctx context.Context, repoPath, oldName, newName string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchRenameBranch, server.RenameBranchReq{
		RepoPath: repoPath, OldName: oldName, NewName: newName,
	})
}

func (p *BranchProxy) CreateTag(ctx context.Context, repoPath, tagName, targetCommit, message string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchCreateTag, server.CreateTagReq{
		RepoPath: repoPath, TagName: tagName, TargetCommit: targetCommit, Message: message,
	})
}

func (p *BranchProxy) DeleteTag(ctx context.Context, repoPath, tagName string, deleteRemote bool) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchDeleteTag, server.DeleteTagReq{
		RepoPath: repoPath, TagName: tagName, DeleteRemote: deleteRemote,
	})
}

func (p *BranchProxy) PushBranch(ctx context.Context, repoPath, branchName string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchPushBranch, server.RepoRefReq{RepoPath: repoPath, Ref: branchName})
}

func (p *BranchProxy) PushTag(ctx context.Context, repoPath, tagName string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchPushTag, server.RepoRefReq{RepoPath: repoPath, Ref: tagName})
}

func (p *BranchProxy) PushAllTags(ctx context.Context, repoPath string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchPushAllTags, server.RepoPathReq{RepoPath: repoPath})
}

func (p *BranchProxy) Pull(ctx context.Context, repoPath string, strategy model.PullStrategy) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchPull, server.PullReq{RepoPath: repoPath, Strategy: strategy})
}

func (p *BranchProxy) FastForward(ctx context.Context, repoPath, targetRef string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchFastForward, server.RepoRefReq{RepoPath: repoPath, Ref: targetRef})
}

func (p *BranchProxy) FastForwardBranchTo(ctx context.Context, repoPath, targetLocalBranch, sourceRef string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchFastForwardBranchTo, server.FastForwardBranchToReq{
		RepoPath: repoPath, TargetLocalBranch: targetLocalBranch, SourceRef: sourceRef,
	})
}

func (p *BranchProxy) Merge(ctx context.Context, repoPath, targetRef string, noFF bool) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchMerge, server.MergeReq{
		RepoPath: repoPath, TargetRef: targetRef, NoFF: noFF,
	})
}

func (p *BranchProxy) MergeBranchInto(ctx context.Context, repoPath, sourceRef, targetLocalBranch string, noFF bool) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchMergeBranchInto, server.MergeBranchIntoReq{
		RepoPath: repoPath, SourceRef: sourceRef, TargetLocalBranch: targetLocalBranch, NoFF: noFF,
	})
}

func (p *BranchProxy) Rebase(ctx context.Context, repoPath, ontoRef string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchRebase, server.RepoRefReq{RepoPath: repoPath, Ref: ontoRef})
}

func (p *BranchProxy) RebaseBranchOnto(ctx context.Context, repoPath, sourceLocalBranch, ontoRef string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchRebaseBranchOnto, server.RebaseBranchOntoReq{
		RepoPath: repoPath, SourceLocalBranch: sourceLocalBranch, OntoRef: ontoRef,
	})
}

func (p *BranchProxy) ContinueOperation(ctx context.Context, repoPath string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchContinueOperation, server.RepoPathReq{RepoPath: repoPath})
}

func (p *BranchProxy) SkipOperation(ctx context.Context, repoPath string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchSkipOperation, server.RepoPathReq{RepoPath: repoPath})
}

func (p *BranchProxy) AbortOperation(ctx context.Context, repoPath string) error {
	return p.conn.Call(ctx, server.MethodBranchAbortOperation, server.RepoPathReq{RepoPath: repoPath}, nil)
}

func (p *BranchProxy) ResolveConflict(ctx context.Context, repoPath, filePath string, resolution model.ConflictResolution) error {
	return p.conn.Call(ctx, server.MethodBranchResolveConflict, server.ResolveConflictReq{
		RepoPath: repoPath, FilePath: filePath, Resolution: resolution,
	}, nil)
}

func (p *BranchProxy) CherryPick(ctx context.Context, repoPath, commitHash string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchCherryPick, server.CommitHashReq{RepoPath: repoPath, CommitHash: commitHash})
}

func (p *BranchProxy) Revert(ctx context.Context, repoPath, commitHash string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchRevert, server.CommitHashReq{RepoPath: repoPath, CommitHash: commitHash})
}

func (p *BranchProxy) Reset(ctx context.Context, repoPath, commitHash string, mode model.ResetMode) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodBranchReset, server.ResetReq{
		RepoPath: repoPath, CommitHash: commitHash, Mode: mode,
	})
}

func (p *BranchProxy) CheckConflicts(ctx context.Context, repoPath string, req model.ConflictCheckRequest) (model.ConflictCheckResult, error) {
	var out model.ConflictCheckResult
	err := p.conn.Call(ctx, server.MethodBranchCheckConflicts, server.CheckConflictsReq{
		RepoPath: repoPath, Request: req,
	}, &out)
	if errors.Is(err, rpc.ErrMethodNotFound) {
		// Older remote peers do not expose dry-run conflict prediction; degrade quietly.
		return model.ConflictCheckResult{Status: model.ConflictCheckUnavailable}, nil
	}
	return out, err
}

// StashProxy implements app.StashService over RPC.
type StashProxy struct {
	conn           *rpc.Conn
	slimWire       bool
	getHighlighter func() *highlight.Highlighter
}

func (p *StashProxy) List(ctx context.Context, repoPath string) ([]model.StashItem, error) {
	var out []model.StashItem
	err := p.conn.Call(ctx, server.MethodStashList, server.RepoPathReq{RepoPath: repoPath}, &out)
	return out, err
}

func (p *StashProxy) Save(ctx context.Context, repoPath string, opts stash.SaveOptions) (string, error) {
	var resp server.StringResp
	err := p.conn.Call(ctx, server.MethodStashSave, server.StashSaveReq{RepoPath: repoPath, Opts: opts}, &resp)
	return resp.Value, err
}

func (p *StashProxy) Apply(ctx context.Context, repoPath, stashRef string) error {
	return p.conn.Call(ctx, server.MethodStashApply, server.StashRefReq{RepoPath: repoPath, StashRef: stashRef}, nil)
}

func (p *StashProxy) Pop(ctx context.Context, repoPath, stashRef string) error {
	return p.conn.Call(ctx, server.MethodStashPop, server.StashRefReq{RepoPath: repoPath, StashRef: stashRef}, nil)
}

func (p *StashProxy) Drop(ctx context.Context, repoPath, stashRef string) error {
	return p.conn.Call(ctx, server.MethodStashDrop, server.StashRefReq{RepoPath: repoPath, StashRef: stashRef}, nil)
}

func (p *StashProxy) GetFiles(ctx context.Context, repoPath, stashRef string) ([]model.FileChange, error) {
	var out []model.FileChange
	err := p.conn.Call(ctx, server.MethodStashGetFiles, server.StashRefReq{RepoPath: repoPath, StashRef: stashRef}, &out)
	return out, err
}

func (p *StashProxy) GetFileDiff(ctx context.Context, repoPath, stashRef, filePath string, opts diff.DiffOptions) (model.FileDiff, error) {
	return callDiff(ctx, p.conn, server.MethodStashGetFileDiff, server.StashFileDiffReq{
		RepoPath: repoPath,
		StashRef: stashRef,
		FilePath: filePath,
		Opts:     server.FromDiffOptions(opts),
	}, opts, p.slimWire, p.getHighlighter)
}

// GitFlowProxy implements app.GitFlowService over RPC.
type GitFlowProxy struct {
	conn *rpc.Conn
}

func (p *GitFlowProxy) Detect(ctx context.Context, repoPath string) (model.GitFlowConfig, error) {
	var out model.GitFlowConfig
	err := p.conn.Call(ctx, server.MethodGitFlowDetect, server.RepoPathReq{RepoPath: repoPath}, &out)
	return out, err
}

func (p *GitFlowProxy) Init(ctx context.Context, repoPath string, cfg model.GitFlowConfig) error {
	return p.conn.Call(ctx, server.MethodGitFlowInit, server.GitFlowInitReq{RepoPath: repoPath, Cfg: cfg}, nil)
}

func (p *GitFlowProxy) Start(ctx context.Context, repoPath string, kind model.GitFlowKind, name string) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodGitFlowStart, server.GitFlowStartReq{
		RepoPath: repoPath, Kind: kind, Name: name,
	})
}

func (p *GitFlowProxy) Finish(ctx context.Context, repoPath string, kind model.GitFlowKind, name string, opts gitflow.FinishOptions) (model.BranchOpResult, error) {
	return callOpResult[model.BranchOpResult](ctx, p.conn, server.MethodGitFlowFinish, server.GitFlowFinishReq{
		RepoPath: repoPath, Kind: kind, Name: name, Opts: opts,
	})
}

func (p *GitFlowProxy) MatchBranch(cfg model.GitFlowConfig, branchName string) (model.GitFlowKind, string, bool) {
	return (*gitflow.Service)(nil).MatchBranch(cfg, branchName)
}

// LFSProxy implements app.LFSService over RPC.
type LFSProxy struct {
	conn *rpc.Conn
}

func (p *LFSProxy) Status(ctx context.Context, repoPath string) (model.LFSStatus, error) {
	return callOpResult[model.LFSStatus](ctx, p.conn, server.MethodLFSStatus, server.RepoPathReq{RepoPath: repoPath})
}

func (p *LFSProxy) ListTrackedFiles(ctx context.Context, repoPath string) ([]model.LFSFile, error) {
	var out []model.LFSFile
	err := p.conn.Call(ctx, server.MethodLFSListTrackedFiles, server.RepoPathReq{RepoPath: repoPath}, &out)
	return out, err
}

func (p *LFSProxy) ListLocks(ctx context.Context, repoPath string) ([]model.LFSLock, error) {
	var out []model.LFSLock
	err := p.conn.Call(ctx, server.MethodLFSListLocks, server.RepoPathReq{RepoPath: repoPath}, &out)
	return out, err
}

func (p *LFSProxy) Install(ctx context.Context, repoPath string) error {
	return p.conn.Call(ctx, server.MethodLFSInstall, server.RepoPathReq{RepoPath: repoPath}, nil)
}

func (p *LFSProxy) Track(ctx context.Context, repoPath, pattern string) error {
	return p.conn.Call(ctx, server.MethodLFSTrack, server.LFSPatternReq{RepoPath: repoPath, Pattern: pattern}, nil)
}

func (p *LFSProxy) Untrack(ctx context.Context, repoPath, pattern string) error {
	return p.conn.Call(ctx, server.MethodLFSUntrack, server.LFSPatternReq{RepoPath: repoPath, Pattern: pattern}, nil)
}

func (p *LFSProxy) Lock(ctx context.Context, repoPath, filePath string) error {
	return p.conn.Call(ctx, server.MethodLFSLock, server.LFSFileReq{RepoPath: repoPath, FilePath: filePath}, nil)
}

func (p *LFSProxy) Unlock(ctx context.Context, repoPath, filePath string, force bool) error {
	return p.conn.Call(ctx, server.MethodLFSUnlock, server.LFSFileReq{RepoPath: repoPath, FilePath: filePath, Force: force}, nil)
}

func (p *LFSProxy) Pull(ctx context.Context, repoPath, includePath string) (string, error) {
	return callOpResult[string](ctx, p.conn, server.MethodLFSPull, server.LFSPullReq{RepoPath: repoPath, IncludePath: includePath})
}

func (p *LFSProxy) Fetch(ctx context.Context, repoPath string) (string, error) {
	return callOpResult[string](ctx, p.conn, server.MethodLFSFetch, server.RepoPathReq{RepoPath: repoPath})
}

func (p *LFSProxy) Prune(ctx context.Context, repoPath string, dryRun bool) (string, error) {
	return callOpResult[string](ctx, p.conn, server.MethodLFSPrune, server.LFSPruneReq{RepoPath: repoPath, DryRun: dryRun})
}

func (p *LFSProxy) CheckDiffPresence(ctx context.Context, target string, d model.FileDiff) lfs.Presence {
	oldPtr, newPtr, ok := lfs.ParseDiffPointers(d)
	if !ok {
		return lfs.PresenceUnknown
	}
	ptr, kind := newPtr, model.DiffAddition
	if ptr == nil {
		ptr, kind = oldPtr, model.DiffDeletion
	}
	hunk := model.DiffHunk{
		Lines: []model.DiffLine{
			{Kind: kind, Text: "version https://git-lfs.github.com/spec/v1"},
			{Kind: kind, Text: fmt.Sprintf("oid sha256:%s", ptr.OID)},
			{Kind: kind, Text: fmt.Sprintf("size %d", ptr.SizeBytes)},
		},
	}
	if kind == model.DiffAddition {
		hunk.NewStart, hunk.NewCount = 1, 3
	} else {
		hunk.OldStart, hunk.OldCount = 1, 3
	}
	minimal := model.FileDiff{Path: d.Path, Hunks: []model.DiffHunk{hunk}}
	var resp server.LFSCheckDiffPresenceResp
	if err := p.conn.Call(ctx, server.MethodLFSCheckDiffPresence, server.LFSCheckDiffPresenceReq{Target: target, Diff: minimal}, &resp); err != nil {
		return lfs.PresenceUnknown
	}
	return resp.Presence
}

// HealthProxy implements app.HealthService over RPC.
type HealthProxy struct {
	conn *rpc.Conn
}

func (p *HealthProxy) CheckRepo(ctx context.Context, repoPath string) (model.HealthReport, error) {
	return callOpResult[model.HealthReport](ctx, p.conn, server.MethodHealthCheckRepo, server.RepoPathReq{RepoPath: repoPath})
}

func (p *HealthProxy) CheckAll(ctx context.Context, repoPaths []string) ([]model.HealthReport, error) {
	return callOpResult[[]model.HealthReport](ctx, p.conn, server.MethodHealthCheckAll, server.RepoPathsReq{RepoPaths: repoPaths})
}

func (p *HealthProxy) RunMaintenance(ctx context.Context, repoPath string, opts model.MaintenanceOptions) (model.MaintenanceResult, error) {
	return callOpResult[model.MaintenanceResult](ctx, p.conn, server.MethodHealthRunMaintenance, server.RunMaintenanceReq{RepoPath: repoPath, Opts: opts})
}

// AuthProxy implements read-only app.AuthService over RPC; all write and keychain operations are denied.
type AuthProxy struct {
	conn *rpc.Conn
}

func (p *AuthProxy) GetGlobalIdentity(ctx context.Context) (auth.GitIdentity, error) {
	var out auth.GitIdentity
	err := p.conn.Call(ctx, server.MethodAuthGetGlobalIdentity, nil, &out)
	return out, err
}

func (p *AuthProxy) SetGlobalIdentity(_ context.Context, _ auth.GitIdentity) error {
	return rpc.ErrPermissionDenied
}

func (p *AuthProxy) GetCredentialHelper(_ context.Context) (auth.CredentialHelperInfo, error) {
	return auth.CredentialHelperInfo{}, rpc.ErrPermissionDenied
}

func (p *AuthProxy) EnsureCredentialHelper(_ context.Context) (auth.CredentialHelperInfo, error) {
	return auth.CredentialHelperInfo{}, rpc.ErrPermissionDenied
}

func (p *AuthProxy) CheckHTTPSCredential(_ context.Context, _ string) (auth.CredentialCheckResult, error) {
	return auth.CredentialCheckResult{}, rpc.ErrPermissionDenied
}

func (p *AuthProxy) SaveHTTPSCredential(_ context.Context, _ auth.HTTPSCredential) error {
	return rpc.ErrPermissionDenied
}

func (p *AuthProxy) DeleteHTTPSCredential(_ context.Context, _, _ string) error {
	return rpc.ErrPermissionDenied
}
