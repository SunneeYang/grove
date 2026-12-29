// Package server exposes Grove's core app.Services over the multiplexed RPC protocol,
// Unix domain socket daemon, and mTLS PeerHost transport.
package server

import (
	"errors"

	"grove/internal/buildinfo"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/gitflow"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/worktree"
	"grove/internal/remote/rpc"
)

var DefaultVersion = buildinfo.Version

const (
	StreamDiffPreview = "diff.preview"

	// Session methods.
	MethodSessionToolchain = "session.Toolchain"

	// Workspace methods.
	MethodWorkspaceScanAll         = "workspace.ScanAll"
	MethodWorkspaceDiscover        = "workspace.Discover"
	MethodWorkspaceRefreshRepo     = "workspace.RefreshRepo"
	MethodWorkspaceGetCached       = "workspace.GetCached"
	MethodWorkspaceSetGroupOrder   = "workspace.SetGroupOrder"
	MethodWorkspaceFetch           = "workspace.Fetch"
	MethodWorkspaceBatchFetch      = "workspace.BatchFetch"
	MethodWorkspaceBatchPullFF     = "workspace.BatchPullFF"
	MethodWorkspaceCheckPathExists = "workspace.CheckPathExists"

	// Denied external-launch methods (never exposed remotely).
	MethodWorkspaceOpenExternal        = "workspace.OpenExternal"
	MethodWorkspaceOpenExternalApp     = "workspace.OpenExternalApp"
	MethodWorkspaceRevealInFileManager = "workspace.RevealInFileManager"
	MethodWorkspaceOpenURL             = "workspace.OpenURL"

	// Worktree methods.
	MethodWorktreeList          = "worktree.List"
	MethodWorktreeCreate        = "worktree.Create"
	MethodWorktreeSafeRemove    = "worktree.SafeRemove"
	MethodWorktreeRemoveChecked = "worktree.RemoveChecked"

	// Diff methods.
	MethodDiffReviewChanges     = "diff.ReviewChanges"
	MethodDiffListChanges       = "diff.ListChanges"
	MethodDiffGetFileDiff       = "diff.GetFileDiff"
	MethodDiffGetCommitFiles    = "diff.GetCommitFiles"
	MethodDiffGetCommitFileDiff = "diff.GetCommitFileDiff"
	MethodDiffGetRangeDiff      = "diff.GetRangeDiff"
	MethodDiffGetRangeFileDiff  = "diff.GetRangeFileDiff"
	MethodDiffStageFiles        = "diff.StageFiles"
	MethodDiffUnstageFiles      = "diff.UnstageFiles"
	MethodDiffStageHunk         = "diff.StageHunk"
	MethodDiffDiscardFiles      = "diff.DiscardFiles"
	MethodDiffDiscardHunk       = "diff.DiscardHunk"
	MethodDiffCommit            = "diff.Commit"
	MethodDiffPush              = "diff.Push"
	MethodDiffBuildMRURL        = "diff.BuildMRURL"

	// History methods.
	MethodHistoryListCommits       = "history.ListCommits"
	MethodHistoryGetCommitDetail   = "history.GetCommitDetail"
	MethodHistoryGetCommitFiles    = "history.GetCommitFiles"
	MethodHistoryGetCommitFileDiff = "history.GetCommitFileDiff"

	// Branch methods.
	MethodBranchListBranches               = "branch.ListBranches"
	MethodBranchListTags                   = "branch.ListTags"
	MethodBranchInProgressOperation        = "branch.InProgressOperation"
	MethodBranchOperationState             = "branch.OperationState"
	MethodBranchOperationStateWithProgress = "branch.OperationStateWithProgress"
	MethodBranchResolveRefSHA              = "branch.ResolveRefSHA"
	MethodBranchSwitch                     = "branch.Switch"
	MethodBranchCheckoutCommit             = "branch.CheckoutCommit"
	MethodBranchStashAndSwitch             = "branch.StashAndSwitch"
	MethodBranchCreateBranch               = "branch.CreateBranch"
	MethodBranchDeleteBranch               = "branch.DeleteBranch"
	MethodBranchRenameBranch               = "branch.RenameBranch"
	MethodBranchCreateTag                  = "branch.CreateTag"
	MethodBranchDeleteTag                  = "branch.DeleteTag"
	MethodBranchPushBranch                 = "branch.PushBranch"
	MethodBranchPushTag                    = "branch.PushTag"
	MethodBranchPushAllTags                = "branch.PushAllTags"
	MethodBranchPull                       = "branch.Pull"
	MethodBranchFastForward                = "branch.FastForward"
	MethodBranchFastForwardBranchTo        = "branch.FastForwardBranchTo"
	MethodBranchMerge                      = "branch.Merge"
	MethodBranchMergeBranchInto            = "branch.MergeBranchInto"
	MethodBranchRebase                     = "branch.Rebase"
	MethodBranchRebaseBranchOnto           = "branch.RebaseBranchOnto"
	MethodBranchContinueOperation          = "branch.ContinueOperation"
	MethodBranchSkipOperation              = "branch.SkipOperation"
	MethodBranchAbortOperation             = "branch.AbortOperation"
	MethodBranchResolveConflict            = "branch.ResolveConflict"
	MethodBranchCherryPick                 = "branch.CherryPick"
	MethodBranchRevert                     = "branch.Revert"
	MethodBranchReset                      = "branch.Reset"
	MethodBranchCheckConflicts             = "branch.CheckConflicts"

	// Stash methods.
	MethodStashList        = "stash.List"
	MethodStashSave        = "stash.Save"
	MethodStashApply       = "stash.Apply"
	MethodStashPop         = "stash.Pop"
	MethodStashDrop        = "stash.Drop"
	MethodStashGetFiles    = "stash.GetFiles"
	MethodStashGetFileDiff = "stash.GetFileDiff"

	// GitFlow methods.
	MethodGitFlowDetect = "gitflow.Detect"
	MethodGitFlowInit   = "gitflow.Init"
	MethodGitFlowStart  = "gitflow.Start"
	MethodGitFlowFinish = "gitflow.Finish"

	// LFS methods.
	MethodLFSStatus            = "lfs.Status"
	MethodLFSListTrackedFiles  = "lfs.ListTrackedFiles"
	MethodLFSListLocks         = "lfs.ListLocks"
	MethodLFSInstall           = "lfs.Install"
	MethodLFSTrack             = "lfs.Track"
	MethodLFSUntrack           = "lfs.Untrack"
	MethodLFSLock              = "lfs.Lock"
	MethodLFSUnlock            = "lfs.Unlock"
	MethodLFSPull              = "lfs.Pull"
	MethodLFSFetch             = "lfs.Fetch"
	MethodLFSPrune             = "lfs.Prune"
	MethodLFSCheckDiffPresence = "lfs.CheckDiffPresence"

	// Health methods.
	MethodHealthCheckRepo      = "health.CheckRepo"
	MethodHealthCheckAll       = "health.CheckAll"
	MethodHealthRunMaintenance = "health.RunMaintenance"

	// Auth methods (read-only identity allowed; all write/keychain/SSH methods denied).
	MethodAuthGetGlobalIdentity      = "auth.GetGlobalIdentity"
	MethodAuthSetGlobalIdentity      = "auth.SetGlobalIdentity"
	MethodAuthGetCredentialHelper    = "auth.GetCredentialHelper"
	MethodAuthEnsureCredentialHelper = "auth.EnsureCredentialHelper"
	MethodAuthCheckHTTPSCredential   = "auth.CheckHTTPSCredential"
	MethodAuthSaveHTTPSCredential    = "auth.SaveHTTPSCredential"
	MethodAuthDeleteHTTPSCredential  = "auth.DeleteHTTPSCredential"
)

// NetworkOpAction returns the human-readable action label if method is an
// allowlisted user-initiated network Git RPC permitted to trigger reverse AskPass prompts.
func NetworkOpAction(method string) (string, bool) {
	switch method {
	case MethodWorkspaceFetch:
		return "Fetch", true
	case MethodWorkspaceBatchFetch:
		return "Batch Fetch", true
	case MethodWorkspaceBatchPullFF:
		return "Batch Pull", true
	case MethodBranchPull:
		return "Pull", true
	case MethodBranchPushBranch:
		return "Push Branch", true
	case MethodBranchPushTag:
		return "Push Tag", true
	case MethodBranchPushAllTags:
		return "Push All Tags", true
	case MethodDiffPush:
		return "Push", true
	case MethodLFSPull:
		return "LFS Pull", true
	case MethodLFSFetch:
		return "LFS Fetch", true
	default:
		return "", false
	}
}

// OpResult preserves both a structured return value and an error across RPC boundaries
// (for operations such as Branch merges with conflict files or partial Health reports).
type OpResult[T any] struct {
	Value T              `json:"value"`
	Err   *rpc.WireError `json:"err,omitempty"`
}

// WatcherEvent is pushed over rpc.TopicWatcher when a watched repository changes.
type WatcherEvent struct {
	RepoPath string `json:"repo_path"`
}

// WireToolchainInfo is the JSON-serializable representation of gitexec.ToolchainInfo.
type WireToolchainInfo struct {
	Source           string `json:"source"`
	GitPath          string `json:"git_path,omitempty"`
	GitVersion       string `json:"git_version,omitempty"`
	LFSPath          string `json:"lfs_path,omitempty"`
	LFSVersion       string `json:"lfs_version,omitempty"`
	BundledAvailable bool   `json:"bundled_available,omitempty"`
	BundledPath      string `json:"bundled_path,omitempty"`
	SystemPath       string `json:"system_path,omitempty"`
	Error            string `json:"error,omitempty"`
}

func FromToolchainInfo(info gitexec.ToolchainInfo) WireToolchainInfo {
	w := WireToolchainInfo{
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
		w.Error = info.Err.Error()
	}
	return w
}

func (w WireToolchainInfo) ToToolchainInfo() gitexec.ToolchainInfo {
	info := gitexec.ToolchainInfo{
		Source:           w.Source,
		GitPath:          w.GitPath,
		GitVersion:       w.GitVersion,
		LFSPath:          w.LFSPath,
		LFSVersion:       w.LFSVersion,
		BundledAvailable: w.BundledAvailable,
		BundledPath:      w.BundledPath,
		SystemPath:       w.SystemPath,
	}
	if w.Error != "" {
		info.Err = errors.New(w.Error)
	}
	return info
}

// WireDiffOptions serializes diff.DiffOptions without the non-JSON PublishPreview callback.
type WireDiffOptions struct {
	Format           string   `json:"format,omitempty"`
	Keys             []string `json:"keys,omitempty"`
	AlignByRow       bool     `json:"align_by_row,omitempty"`
	ChangedOnly      bool     `json:"changed_only,omitempty"`
	StreamPreview    bool     `json:"stream_preview,omitempty"`
	Staged           bool     `json:"staged,omitempty"`
	Force            bool     `json:"force,omitempty"`
	ContextLines     int      `json:"context_lines,omitempty"`
	Highlight        bool     `json:"highlight,omitempty"`
	IgnoreWhitespace bool     `json:"ignore_whitespace,omitempty"`
	SkipPixelDiff          bool     `json:"skip_pixel_diff,omitempty"`
	SkipConflictComparison bool     `json:"skip_conflict_comparison,omitempty"`
	OmitFullDocument       bool     `json:"omit_full_document,omitempty"`
	MaxImageDim      int      `json:"max_image_dim,omitempty"`
	KnownStatus      string   `json:"known_status,omitempty"`
	KnownOldPath     string   `json:"known_old_path,omitempty"`
}

func FromDiffOptions(opts diff.DiffOptions) WireDiffOptions {
	return WireDiffOptions{
		Format:           opts.Format,
		Keys:             opts.Keys,
		AlignByRow:       opts.AlignByRow,
		ChangedOnly:      opts.ChangedOnly,
		StreamPreview:    opts.PublishPreview != nil,
		Staged:           opts.Staged,
		Force:            opts.Force,
		ContextLines:     opts.ContextLines,
		Highlight:        opts.Highlight,
		IgnoreWhitespace: opts.IgnoreWhitespace,
		SkipPixelDiff:          opts.SkipPixelDiff,
		SkipConflictComparison: opts.SkipConflictComparison,
		OmitFullDocument:       opts.OmitFullDocument,
		MaxImageDim:      opts.MaxImageDim,
		KnownStatus:      opts.KnownStatus,
		KnownOldPath:     opts.KnownOldPath,
	}
}

func (w WireDiffOptions) ToDiffOptions(publish func(model.FileDiff)) diff.DiffOptions {
	return diff.DiffOptions{
		TableDiffOptions: diff.TableDiffOptions{
			Format:      w.Format,
			Keys:        w.Keys,
			AlignByRow:  w.AlignByRow,
			ChangedOnly: w.ChangedOnly,
		},
		PublishPreview:   publish,
		Staged:           w.Staged,
		Force:            w.Force,
		ContextLines:     w.ContextLines,
		Highlight:        w.Highlight,
		IgnoreWhitespace: w.IgnoreWhitespace,
		SkipPixelDiff:          w.SkipPixelDiff,
		SkipConflictComparison: w.SkipConflictComparison,
		OmitFullDocument:       w.OmitFullDocument,
		MaxImageDim:      w.MaxImageDim,
		KnownStatus:      w.KnownStatus,
		KnownOldPath:     w.KnownOldPath,
	}
}

// SlimFileDiff wraps FileDiff when CapabilitySlimWire is negotiated, carrying
// exact omission flags and source token row counts for faithful local hydration.
type SlimFileDiff struct {
	Diff         *model.FileDiff `json:"diff"`
	OmitImageOld bool            `json:"omit_image_old,omitempty"`
	OmitImageNew bool            `json:"omit_image_new,omitempty"`
	OmitTable    bool            `json:"omit_table,omitempty"`
	OldTokenRows int             `json:"old_token_rows,omitempty"`
	NewTokenRows int             `json:"new_token_rows,omitempty"`
}

// Wire request/response payloads.

type WorkspaceScanAllReq struct {
	Background *bool `json:"background,omitempty"`
}

type WorkspaceRefreshRepoReq struct {
	RepoPath   string `json:"repo_path"`
	Background *bool  `json:"background,omitempty"`
}

type RepoPathReq struct {
	RepoPath string `json:"repo_path"`
}

type RepoPathsReq struct {
	RepoPaths []string `json:"repo_paths"`
}

type PathReq struct {
	Path string `json:"path"`
}

type ExistsResp struct {
	Exists bool `json:"exists"`
}

type StringResp struct {
	Value string `json:"value"`
}

type SetGroupOrderReq struct {
	Order []string `json:"order"`
}

type WorktreeCreateReq struct {
	RepoPath string                 `json:"repo_path"`
	Opts     worktree.CreateOptions `json:"opts"`
}

type WorktreeSafeRemoveReq struct {
	RepoPath     string                 `json:"repo_path"`
	WorktreePath string                 `json:"worktree_path"`
	Opts         worktree.RemoveOptions `json:"opts"`
}

type GetFileDiffReq struct {
	RepoPath string          `json:"repo_path"`
	FilePath string          `json:"file_path"`
	Opts     WireDiffOptions `json:"opts"`
}

type CommitHashReq struct {
	RepoPath   string `json:"repo_path"`
	CommitHash string `json:"commit_hash"`
}

type CommitFileDiffReq struct {
	RepoPath   string          `json:"repo_path"`
	CommitHash string          `json:"commit_hash"`
	FilePath   string          `json:"file_path"`
	Opts       WireDiffOptions `json:"opts"`
}

type RangeDiffReq struct {
	RepoPath string `json:"repo_path"`
	FromRef  string `json:"from_ref"`
	ToRef    string `json:"to_ref"`
}

type RangeFileDiffReq struct {
	RepoPath string          `json:"repo_path"`
	FromRef  string          `json:"from_ref"`
	ToRef    string          `json:"to_ref"`
	FilePath string          `json:"file_path"`
	Opts     WireDiffOptions `json:"opts"`
}

type FilePathsReq struct {
	RepoPath string   `json:"repo_path"`
	Paths    []string `json:"paths"`
}

type StageHunkReq struct {
	RepoPath string         `json:"repo_path"`
	FilePath string         `json:"file_path"`
	Hunk     model.DiffHunk `json:"hunk"`
	Unstage  bool           `json:"unstage,omitempty"`
}

type DiscardHunkReq struct {
	RepoPath string         `json:"repo_path"`
	FilePath string         `json:"file_path"`
	Hunk     model.DiffHunk `json:"hunk"`
}

type CommitReq struct {
	RepoPath string             `json:"repo_path"`
	Opts     diff.CommitOptions `json:"opts"`
}

type PushReq struct {
	RepoPath string           `json:"repo_path"`
	Opts     diff.PushOptions `json:"opts"`
}

type BuildMRURLReq struct {
	RepoPath   string `json:"repo_path"`
	BaseBranch string `json:"base_branch,omitempty"`
}

type ListCommitsReq struct {
	RepoPath string              `json:"repo_path"`
	Query    history.CommitQuery `json:"query"`
}

type ListTagsReq struct {
	RepoPath string `json:"repo_path"`
	Limit    int    `json:"limit,omitempty"`
}

type OperationStateWithProgressResp struct {
	State    model.RepoOperationState `json:"state"`
	Progress branch.RebaseProgress    `json:"progress"`
}

type RepoRefReq struct {
	RepoPath string `json:"repo_path"`
	Ref      string `json:"ref"`
}

type ResolveConflictReq struct {
	RepoPath   string                   `json:"repo_path"`
	FilePath   string                   `json:"file_path"`
	Resolution model.ConflictResolution `json:"resolution"`
}

type StashAndSwitchReq struct {
	RepoPath  string `json:"repo_path"`
	TargetRef string `json:"target_ref"`
	Detach    bool   `json:"detach,omitempty"`
}

type CreateBranchReq struct {
	RepoPath   string `json:"repo_path"`
	Name       string `json:"name"`
	StartPoint string `json:"start_point,omitempty"`
	Checkout   bool   `json:"checkout,omitempty"`
}

type DeleteBranchReq struct {
	RepoPath  string `json:"repo_path"`
	Name      string `json:"name"`
	Force     bool   `json:"force,omitempty"`
	RemoteRef string `json:"remote_ref,omitempty"`
}

type RenameBranchReq struct {
	RepoPath string `json:"repo_path"`
	OldName  string `json:"old_name"`
	NewName  string `json:"new_name"`
}

type CreateTagReq struct {
	RepoPath     string `json:"repo_path"`
	TagName      string `json:"tag_name"`
	TargetCommit string `json:"target_commit,omitempty"`
	Message      string `json:"message,omitempty"`
}

type DeleteTagReq struct {
	RepoPath     string `json:"repo_path"`
	TagName      string `json:"tag_name"`
	DeleteRemote bool   `json:"delete_remote,omitempty"`
}

type PullReq struct {
	RepoPath string             `json:"repo_path"`
	Strategy model.PullStrategy `json:"strategy"`
}

type FastForwardBranchToReq struct {
	RepoPath          string `json:"repo_path"`
	TargetLocalBranch string `json:"target_local_branch"`
	SourceRef         string `json:"source_ref"`
}

type MergeReq struct {
	RepoPath  string `json:"repo_path"`
	TargetRef string `json:"target_ref"`
	NoFF      bool   `json:"no_ff,omitempty"`
}

type MergeBranchIntoReq struct {
	RepoPath          string `json:"repo_path"`
	SourceRef         string `json:"source_ref"`
	TargetLocalBranch string `json:"target_local_branch"`
	NoFF              bool   `json:"no_ff,omitempty"`
}

type RebaseBranchOntoReq struct {
	RepoPath          string `json:"repo_path"`
	SourceLocalBranch string `json:"source_local_branch"`
	OntoRef           string `json:"onto_ref"`
}

type ResetReq struct {
	RepoPath   string          `json:"repo_path"`
	CommitHash string          `json:"commit_hash"`
	Mode       model.ResetMode `json:"mode"`
}

type CheckConflictsReq struct {
	RepoPath string                     `json:"repo_path"`
	Request  model.ConflictCheckRequest `json:"request"`
}

type StashSaveReq struct {
	RepoPath string            `json:"repo_path"`
	Opts     stash.SaveOptions `json:"opts"`
}

type StashRefReq struct {
	RepoPath string `json:"repo_path"`
	StashRef string `json:"stash_ref"`
}

type StashFileDiffReq struct {
	RepoPath string          `json:"repo_path"`
	StashRef string          `json:"stash_ref"`
	FilePath string          `json:"file_path"`
	Opts     WireDiffOptions `json:"opts"`
}

type GitFlowInitReq struct {
	RepoPath string              `json:"repo_path"`
	Cfg      model.GitFlowConfig `json:"cfg"`
}

type GitFlowStartReq struct {
	RepoPath string            `json:"repo_path"`
	Kind     model.GitFlowKind `json:"kind"`
	Name     string            `json:"name"`
}

type GitFlowFinishReq struct {
	RepoPath string                `json:"repo_path"`
	Kind     model.GitFlowKind     `json:"kind"`
	Name     string                `json:"name"`
	Opts     gitflow.FinishOptions `json:"opts"`
}

type LFSPatternReq struct {
	RepoPath string `json:"repo_path"`
	Pattern  string `json:"pattern"`
}

type LFSFileReq struct {
	RepoPath string `json:"repo_path"`
	FilePath string `json:"file_path"`
	Force    bool   `json:"force,omitempty"`
}

type LFSPullReq struct {
	RepoPath    string `json:"repo_path"`
	IncludePath string `json:"include_path,omitempty"`
}

type LFSPruneReq struct {
	RepoPath string `json:"repo_path"`
	DryRun   bool   `json:"dry_run,omitempty"`
}

type LFSCheckDiffPresenceReq struct {
	Target string         `json:"target"`
	Diff   model.FileDiff `json:"diff"`
}

type LFSCheckDiffPresenceResp struct {
	Presence lfs.Presence `json:"presence"`
}

type RunMaintenanceReq struct {
	RepoPath string                   `json:"repo_path"`
	Opts     model.MaintenanceOptions `json:"opts"`
}

type ReviewChangesReq struct {
	RepoPath string
	Options  diff.ReviewOptions
}
