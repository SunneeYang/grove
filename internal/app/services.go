package app

import (
	"context"

	"grove/internal/core/auth"
	"grove/internal/core/branch"
	"grove/internal/core/diff"
	"grove/internal/core/gitflow"
	"grove/internal/core/health"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/core/stash"
	"grove/internal/core/workspace"
	"grove/internal/core/worktree"
)

type WorkspaceService interface {
	ScanAll(ctx context.Context) ([]model.RepoSummary, error)
	Discover(ctx context.Context) ([]workspace.RepoLocation, error)
	RefreshRepo(ctx context.Context, repoPath string) (model.RepoSummary, error)
	GetCached() []model.RepoSummary
	SetGroupOrder(order []string)
	Fetch(ctx context.Context, path string) error
	BatchFetch(ctx context.Context, repoPaths []string) (model.BatchResult, error)
	BatchPullFF(ctx context.Context, repoPaths []string) (model.BatchResult, error)
	OpenExternal(ctx context.Context, targetPath string, tool workspace.ExternalTool) error
	OpenExternalApp(ctx context.Context, targetPath, appName string) error
	CheckPathExists(ctx context.Context, path string) (bool, error)
}

type WorktreeService interface {
	List(ctx context.Context, repoPath string) ([]model.WorktreeInfo, error)
	Create(ctx context.Context, repoPath string, opts worktree.CreateOptions) (model.WorktreeInfo, error)
	SafeRemove(ctx context.Context, repoPath, worktreePath string, opts worktree.RemoveOptions) error
}

type DiffService interface {
	ListChanges(ctx context.Context, repoPath string) ([]model.FileChange, error)
	GetFileDiff(ctx context.Context, repoPath, filePath string, opts diff.DiffOptions) (model.FileDiff, error)
	GetCommitFiles(ctx context.Context, repoPath, commitHash string) ([]model.FileChange, error)
	GetCommitFileDiff(ctx context.Context, repoPath, commitHash, filePath string, opts diff.DiffOptions) (model.FileDiff, error)
	GetRangeDiff(ctx context.Context, repoPath, fromRef, toRef string) ([]model.FileChange, error)
	GetRangeFileDiff(ctx context.Context, repoPath, fromRef, toRef, filePath string, opts diff.DiffOptions) (model.FileDiff, error)
	StageFiles(ctx context.Context, repoPath string, paths []string) error
	UnstageFiles(ctx context.Context, repoPath string, paths []string) error
	StageHunk(ctx context.Context, repoPath, filePath string, hunk model.DiffHunk, unstage bool) error
	DiscardFiles(ctx context.Context, repoPath string, paths []string) error
	DiscardHunk(ctx context.Context, repoPath, filePath string, hunk model.DiffHunk) error
	Commit(ctx context.Context, repoPath string, opts diff.CommitOptions) (string, error)
	Push(ctx context.Context, repoPath string, opts diff.PushOptions) (string, error)
	BuildMRURL(ctx context.Context, repoPath, baseBranch string) (string, error)
}

type HistoryService interface {
	ListCommits(ctx context.Context, repoPath string, query history.CommitQuery) ([]model.CommitItem, error)
	GetCommitDetail(ctx context.Context, repoPath, commitHash string) (model.CommitItem, error)
	GetCommitFiles(ctx context.Context, repoPath, commitHash string) ([]model.FileChange, error)
	GetCommitFileDiff(ctx context.Context, repoPath, commitHash, filePath string, opts diff.DiffOptions) (model.FileDiff, error)
}

type BranchService interface {
	ListBranches(ctx context.Context, repoPath string) ([]model.BranchInfo, error)
	ListTags(ctx context.Context, repoPath string, limit int) ([]model.TagInfo, error)
	InProgressOperation(ctx context.Context, repoPath string) (model.RepoOperationState, error)
	OperationState(ctx context.Context, repoPath string) (model.RepoOperationState, error)
	OperationStateWithProgress(ctx context.Context, repoPath string) (model.RepoOperationState, branch.RebaseProgress, error)
	ResolveRefSHA(ctx context.Context, repoPath, ref string) (string, error)
	Switch(ctx context.Context, repoPath, branchName string) (model.BranchOpResult, error)
	CheckoutCommit(ctx context.Context, repoPath, targetRef string) (model.BranchOpResult, error)
	StashAndSwitch(ctx context.Context, repoPath, targetRef string, detach bool) (model.BranchOpResult, error)
	CreateBranch(ctx context.Context, repoPath, name, startPoint string, checkout bool) (model.BranchOpResult, error)
	DeleteBranch(ctx context.Context, repoPath, name string, force bool, remoteRef string) (model.BranchOpResult, error)
	RenameBranch(ctx context.Context, repoPath, oldName, newName string) (model.BranchOpResult, error)
	CreateTag(ctx context.Context, repoPath, tagName, targetCommit, message string) (model.BranchOpResult, error)
	DeleteTag(ctx context.Context, repoPath, tagName string, deleteRemote bool) (model.BranchOpResult, error)
	PushBranch(ctx context.Context, repoPath, branchName string) (model.BranchOpResult, error)
	PushTag(ctx context.Context, repoPath, tagName string) (model.BranchOpResult, error)
	PushAllTags(ctx context.Context, repoPath string) (model.BranchOpResult, error)
	Pull(ctx context.Context, repoPath string, strategy model.PullStrategy) (model.BranchOpResult, error)
	FastForward(ctx context.Context, repoPath, targetRef string) (model.BranchOpResult, error)
	FastForwardBranchTo(ctx context.Context, repoPath, targetLocalBranch, sourceRef string) (model.BranchOpResult, error)
	Merge(ctx context.Context, repoPath, targetRef string, noFF bool) (model.BranchOpResult, error)
	MergeBranchInto(ctx context.Context, repoPath, sourceRef, targetLocalBranch string, noFF bool) (model.BranchOpResult, error)
	Rebase(ctx context.Context, repoPath, ontoRef string) (model.BranchOpResult, error)
	RebaseBranchOnto(ctx context.Context, repoPath, sourceLocalBranch, ontoRef string) (model.BranchOpResult, error)
	ContinueOperation(ctx context.Context, repoPath string) (model.BranchOpResult, error)
	SkipOperation(ctx context.Context, repoPath string) (model.BranchOpResult, error)
	AbortOperation(ctx context.Context, repoPath string) error
	ResolveConflict(ctx context.Context, repoPath, filePath string, resolution model.ConflictResolution) error
	CherryPick(ctx context.Context, repoPath, commitHash string) (model.BranchOpResult, error)
	Revert(ctx context.Context, repoPath, commitHash string) (model.BranchOpResult, error)
	Reset(ctx context.Context, repoPath, commitHash string, mode model.ResetMode) (model.BranchOpResult, error)
	CheckConflicts(ctx context.Context, repoPath string, req model.ConflictCheckRequest) (model.ConflictCheckResult, error)
}

type StashService interface {
	List(ctx context.Context, repoPath string) ([]model.StashItem, error)
	Save(ctx context.Context, repoPath string, opts stash.SaveOptions) (string, error)
	Apply(ctx context.Context, repoPath, stashRef string) error
	Pop(ctx context.Context, repoPath, stashRef string) error
	Drop(ctx context.Context, repoPath, stashRef string) error
	GetFiles(ctx context.Context, repoPath, stashRef string) ([]model.FileChange, error)
	GetFileDiff(ctx context.Context, repoPath, stashRef, filePath string, opts diff.DiffOptions) (model.FileDiff, error)
}

type GitFlowService interface {
	Detect(ctx context.Context, repoPath string) (model.GitFlowConfig, error)
	Init(ctx context.Context, repoPath string, cfg model.GitFlowConfig) error
	Start(ctx context.Context, repoPath string, kind model.GitFlowKind, name string) (model.BranchOpResult, error)
	Finish(ctx context.Context, repoPath string, kind model.GitFlowKind, name string, opts gitflow.FinishOptions) (model.BranchOpResult, error)
	MatchBranch(cfg model.GitFlowConfig, branchName string) (model.GitFlowKind, string, bool)
}

type LFSService interface {
	Status(ctx context.Context, repoPath string) (model.LFSStatus, error)
	ListTrackedFiles(ctx context.Context, repoPath string) ([]model.LFSFile, error)
	ListLocks(ctx context.Context, repoPath string) ([]model.LFSLock, error)
	Install(ctx context.Context, repoPath string) error
	Track(ctx context.Context, repoPath, pattern string) error
	Untrack(ctx context.Context, repoPath, pattern string) error
	Lock(ctx context.Context, repoPath, filePath string) error
	Unlock(ctx context.Context, repoPath, filePath string, force bool) error
	Pull(ctx context.Context, repoPath, includePath string) (string, error)
	Fetch(ctx context.Context, repoPath string) (string, error)
	Prune(ctx context.Context, repoPath string, dryRun bool) (string, error)
	CheckDiffPresence(ctx context.Context, target string, d model.FileDiff) lfs.Presence
}

type HealthService interface {
	CheckRepo(ctx context.Context, repoPath string) (model.HealthReport, error)
	CheckAll(ctx context.Context, repoPaths []string) ([]model.HealthReport, error)
	RunMaintenance(ctx context.Context, repoPath string, opts model.MaintenanceOptions) (model.MaintenanceResult, error)
}

type AuthService interface {
	GetGlobalIdentity(ctx context.Context) (auth.GitIdentity, error)
	SetGlobalIdentity(ctx context.Context, id auth.GitIdentity) error
	GetCredentialHelper(ctx context.Context) (auth.CredentialHelperInfo, error)
	EnsureCredentialHelper(ctx context.Context) (auth.CredentialHelperInfo, error)
	CheckHTTPSCredential(ctx context.Context, host string) (auth.CredentialCheckResult, error)
	SaveHTTPSCredential(ctx context.Context, cred auth.HTTPSCredential) error
	DeleteHTTPSCredential(ctx context.Context, host, username string) error
}

var (
	_ WorkspaceService = (*workspace.Service)(nil)
	_ WorktreeService  = (*worktree.Service)(nil)
	_ DiffService      = (*diff.Service)(nil)
	_ HistoryService   = (*history.Service)(nil)
	_ BranchService    = (*branch.Service)(nil)
	_ StashService     = (*stash.Service)(nil)
	_ GitFlowService   = (*gitflow.Service)(nil)
	_ LFSService       = (*lfs.Service)(nil)
	_ HealthService    = (*health.Service)(nil)
	_ AuthService      = (*auth.Service)(nil)
)
