package views

import (
	"time"

	"grove/internal/core/model"
	"grove/internal/core/workspace"
)

type FilterMode uint8

const (
	FilterAll FilterMode = iota
	FilterDirty
	FilterMultiWT
	FilterHealth
)

type MiddleTab uint8

const (
	TabChanges MiddleTab = iota
	TabBranch
	TabHistory
)

type CommitInspectorTab uint8

const (
	TabInspectorChanges CommitInspectorTab = iota
	TabInspectorCommit
)

type ToastKind string

const (
	ToastInfo    ToastKind = "info"
	ToastSuccess ToastKind = "success"
	ToastWarn    ToastKind = "warn"
	ToastError   ToastKind = "error"
)

type ToastMessage struct {
	Kind ToastKind
	Text string
}

type GroupSection struct {
	Name       string
	Repos      []model.RepoSummary
	DirtyCount int
}

type ActionKind string

const (
	ActionBranchDrop   ActionKind = "branch-drop"
	ActionReset        ActionKind = "reset"
	ActionNewBranch    ActionKind = "new-branch"
	ActionRenameBranch ActionKind = "rename-branch"
	ActionCreateTag    ActionKind = "create-tag"
	ActionSaveStash    ActionKind = "save-stash"
	ActionDeleteBranch ActionKind = "delete-branch"
	ActionDropStash    ActionKind = "drop-stash"
)

type ActionDialog struct {
	ID                uint64
	Kind              ActionKind
	Source, Target    model.BranchInfo
	Commit            model.CommitItem
	Stash             model.StashItem
	Base, File, Error string
	Unmerged          bool
}

type ActionInput struct {
	Text       string
	Option     bool
	DropAction string
	ResetMode  model.ResetMode
}

// ViewModel is an immutable snapshot for one render. Selection paths are
// empty until a repository is selected. The main checkout is a worktree too.
type ViewModel struct {
	DarkMode                 bool
	Scanning                 bool
	BusyMessage              string
	LastScanAt               time.Time
	UIFontSize, MonoFontSize int

	SearchQuery     string
	Filter          FilterMode
	CollapsedGroups map[string]bool
	ExpandedRepos   map[string]bool
	Groups          []GroupSection
	TotalRepos      int
	DirtyRepos      int
	WarnRepos       int

	SelectedRepoPath     string
	SelectedWorktreePath string
	SelectedRepo         *model.RepoSummary
	SelectedWorktree     *model.WorktreeInfo

	MiddleTab     MiddleTab
	FileTreeMode  bool
	FileFilter    string
	Changes       []model.FileChange
	BranchBase    string
	BranchChanges []model.FileChange

	Commits              []model.CommitItem
	CommitSearch         string
	CommitFileFilter     string
	HistoryAllBranches   bool
	HistoryBranchRef     string
	HistorySortOrder     model.CommitSortOrder
	InspectorTab         CommitInspectorTab
	HasMoreCommits       bool
	CommitMaxLanes       int
	SelectedCommitHash   string
	SelectedCommitDetail *model.CommitItem
	CommitFiles          []model.FileChange
	CommitFilesLoading   bool

	Branches          []model.BranchInfo
	Tags              []model.TagInfo
	BranchesLoading   bool
	OperationState    model.RepoOperationState
	RebaseStep        int
	RebaseTotal       int
	RepoOperations    map[string]model.RepoOperationKind
	SyncRunning       bool
	BranchModalOpen   bool
	BranchModalAction string
	BranchModalNoFF   bool
	BranchModalError  string
	ActionDialog      *ActionDialog
	Stashes           []model.StashItem
	SelectedStash     *model.StashItem
	StashFiles        []model.FileChange
	StashFilesLoading bool

	SelectedFilePath   string
	SelectedFileStaged bool
	CurrentDiff        *model.FileDiff
	DiffLoading        bool
	SideBySide         bool

	CommitMessage string
	Amend         bool
	Committing    bool
	Pushing       bool

	BatchRunning  bool
	BatchProgress *model.BatchProgress
	LastBatch     *model.BatchResult

	HealthModalOpen    bool
	HealthLoading      bool
	HealthReport       *model.HealthReport
	MaintenanceOpts    model.MaintenanceOptions
	MaintenanceRunning bool
	MaintenanceResult  *model.MaintenanceResult

	WorktreeModalOpen    bool
	WorktreeModalMode    string
	WorktreeTarget       *model.WorktreeInfo
	WorktreeForceConfirm bool
	WorktreeError        string

	DiscardConfirmPath string
	Toast              *ToastMessage
}

// Actions are safe to invoke from native UI handlers. Work that can block is
// scheduled by the controller, and results are delivered in later snapshots.
type Actions struct {
	SetSearch        func(q string)
	SetFilter        func(f FilterMode)
	ToggleGroup      func(name string)
	ToggleRepoExpand func(repoPath string)
	SelectRepo       func(repoPath string)
	SelectWorktree   func(repoPath, wtPath string)
	RefreshAll       func()
	RefreshSelected  func()
	BatchFetch       func(group string)
	BatchPullFF      func(group string)

	SetMiddleTab       func(tab MiddleTab)
	ToggleFileTreeMode func()
	SetFileFilter      func(query string)
	SelectFile         func(path string, staged bool)
	ForceLoadDiff      func()
	ToggleSideBySide   func()
	StageFile          func(path string)
	UnstageFile        func(path string)
	StageAll           func()
	UnstageAll         func()
	StageHunk          func(hunk model.DiffHunk, unstage bool)
	RequestDiscard     func(path string)
	ConfirmDiscard     func()
	CancelDiscard      func()
	SetCommitMessage   func(msg string)
	SetAmend           func(amend bool)
	Commit             func()
	Push               func()
	OpenMR             func()

	SetCommitSearch          func(q string) // Message text, author:<name>, or path:<repo-relative path>.
	ToggleHistoryAllBranches func()
	SetHistoryBranch         func(ref string)
	SetHistorySortOrder      func(order model.CommitSortOrder)
	SetCommitInspectorTab    func(tab CommitInspectorTab)
	ShowCommitCopied         func(shortHash string)
	ShowCopied               func(label string)
	CopyCommitMessage        func(hash string, copy func(string))
	LoadMoreCommits          func()
	SelectCommit             func(hash string)
	SelectCommitFile         func(path string)
	OpenExternal             func(tool workspace.ExternalTool)
	OpenFileExternal         func(path string)
	RevealFileInFinder       func(path string)
	FileHistory              func(path string)
	ClearCommitFileFilter    func()

	OpenActionDialog   func(dialog ActionDialog)
	CloseActionDialog  func()
	SubmitActionDialog func(id uint64, input ActionInput)
	PushBranch         func(name string)
	CherryPickCommit   func(hash string)
	RevertCommit       func(hash string)
	SelectStash        func(stash model.StashItem)
	CloseStash         func()
	ApplyStash         func(stash model.StashItem)
	PopStash           func(stash model.StashItem)

	AdjustUIFontSize   func(delta int)
	AdjustMonoFontSize func(delta int)
	IncreaseFontSize   func()
	DecreaseFontSize   func()
	ResetFontSizes     func()

	FetchSelected        func()
	PullSelected         func(strategy model.PullStrategy)
	FetchRepo            func(repoPath string)
	PullRepo             func(repoPath string, strategy model.PullStrategy)
	FastForwardUpstream  func()
	OpenBranchModal      func(action string)
	CloseBranchModal     func()
	SetBranchModalAction func(action string)
	SetBranchModalNoFF   func(noFF bool)
	SwitchBranch         func(branch string)
	FastForwardBranch    func(targetRef string)
	MergeBranch          func(targetRef string, noFF bool)
	RebaseBranch         func(ontoRef string)
	ContinueOperation    func()
	AbortOperation       func()

	OpenHealthModal       func()
	CloseHealthModal      func()
	UpdateMaintenanceOpts func(opts model.MaintenanceOptions)
	RunMaintenance        func()

	OpenCreateWorktreeModal func()
	OpenRemoveWorktreeModal func(wt model.WorktreeInfo)
	CloseWorktreeModal      func()
	CreateWorktree          func(branch, baseRef, targetPath string, newBranch bool)
	ConfirmRemoveWorktree   func(force, deleteBranch bool)

	DismissToast func()
	ToggleTheme  func()
}
