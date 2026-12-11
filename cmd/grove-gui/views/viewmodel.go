package views

import (
	"cmp"
	"slices"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/auth"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
)

type FilterMode = app.WorkspaceFilter

const (
	FilterAll     = app.FilterAll
	FilterDirty   = app.FilterDirty
	FilterMultiWT = app.FilterWorktree
	FilterHealth  = app.FilterHealth
)

type MiddleTab uint8

const (
	TabChanges MiddleTab = iota
	TabHistory
)

type SettingsTab uint8

const (
	SettingsAppearance SettingsTab = iota
	SettingsWorkspace
	SettingsToolsDiff
	SettingsHealth
	SettingsShortcuts
	SettingsGitAuth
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
	ID          uint64
	Kind        ToastKind
	Text        string
	Detail      string
	BatchReport bool
}

type GroupSection struct {
	Name       string
	Repos      []model.RepoSummary
	DirtyCount int
}

type ActionKind string

const (
	ActionReset          ActionKind = "reset"
	ActionNewBranch      ActionKind = "new-branch"
	ActionRenameBranch   ActionKind = "rename-branch"
	ActionCreateTag      ActionKind = "create-tag"
	ActionDeleteTag      ActionKind = "delete-tag"
	ActionGitFlowInit    ActionKind = "git-flow-init"
	ActionGitFlowStart   ActionKind = "git-flow-start"
	ActionGitFlowFinish  ActionKind = "git-flow-finish"
	ActionSaveStash      ActionKind = "save-stash"
	ActionDeleteBranch   ActionKind = "delete-branch"
	ActionStashSwitch    ActionKind = "stash-switch"
	ActionJumpWorktree   ActionKind = "jump-worktree"
	ActionCheckoutCommit ActionKind = "checkout-commit"
	ActionDropStash      ActionKind = "drop-stash"
)

type ActionDialog struct {
	ID                uint64
	Kind              ActionKind
	Target            model.BranchInfo
	Commit            model.CommitItem
	Stash             model.StashItem
	Tag               model.TagInfo
	FlowKind          model.GitFlowKind
	FlowName          string
	Base, File, Error string
	WorktreePath      string
	Unmerged          bool
}

type ActionInput struct {
	Text, SecondaryText string
	Option, CreateTag   bool
	DeleteRemote        bool
	ResetMode           model.ResetMode
	FlowConfig          model.GitFlowConfig
}

// AskPassPrompt describes an in-flight interactive Git/SSH credential prompt.
// User responses are sent directly via SubmitAskPass and never stored here.
type AskPassPrompt struct {
	ID       uint64
	Prompt   string
	Kind     gitexec.AskPassKind
	IsSecret bool
}

// AuthSettingsState holds non-secret Git toolchain, identity, keychain, and SSH status.
type AuthSettingsState struct {
	Loaded         bool
	Loading        bool
	Busy           bool
	Error          string
	Toolchain      gitexec.ToolchainInfo
	GlobalIdentity auth.GitIdentity
	IdentityStatus string
	IdentityOK     bool
	CredHelper     auth.CredentialHelperInfo
	CredCheck      *auth.CredentialCheckResult
	CredStatus     string
	CredStatusOK   bool
	SSHKeys        []auth.SSHKeyInfo
	SSHTestResult  *auth.SSHTestResult
	SSHStatus      string
	SSHStatusOK    bool
}

// ViewModel is an immutable snapshot for one render. Selection paths are
// empty until a repository is selected. The main checkout is a worktree too.
type ViewModel struct {
	DarkMode                 bool
	Scanning                 bool
	BusyMessage              string
	LastScanAt               time.Time
	UIFontSize, MonoFontSize int
	AppearanceMode           string
	Config                   *config.Config
	ConfigPath               string
	SettingsOpen             bool
	OnboardingOpen           bool
	SettingsTab              SettingsTab
	SettingsSaving           bool
	SettingsSaved            uint64
	SettingsError            string
	GlobalHotkeyError        string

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

	MiddleTab         MiddleTab
	FileTreeMode      bool
	FileFilter        string
	Changes           []model.FileChange
	StagedChangeCount int

	Commits                                                                   []model.CommitItem
	CommitSearch                                                              string
	InputEdits                                                                struct{ RepoSearch, CommitSearch, FileFilter, CommitMessage, CommitSubject, CommitDescription uint64 }
	InstalledApps                                                             workspace.InstalledApps
	IgnoreWhitespace                                                          bool
	IgnoreComments, HideFormatting                                            bool
	ShowInvisibles, WordWrap                                                  bool
	DiffEnhancing                                                             bool
	TableFormat                                                               string
	TableKeys                                                                 []string
	TableAlignByRow                                                           bool
	CommitsRevision, DiffRevision                                     uint64
	SidebarRevision, RefsRevision, ChangesRevision, ShortcutsRevision uint64
	CommitFileFilter                                                          string
	HistorySortOrder                                                          model.CommitSortOrder
	PullStrategy                                                              model.PullStrategy
	InspectorTab                                                              CommitInspectorTab
	HasMoreCommits                                                            bool
	CommitMaxLanes                                                            int
	HighlightedRef                                                            string
	ScrollToCommitSeq                                                         uint64
	ScrollToCommitHash                                                        string
	CompareCommitHash, CompareLabelA, CompareLabelB, CompareRefA, CompareRefB string
	CompareFiles                                                              []model.FileChange
	CompareFilesLoading                                                       bool
	CompareFilesFailed                                                        bool
	SelectedCommitHash                                                        string
	SelectedCommitDetail                                                      *model.CommitItem
	CommitFiles                                                               []model.FileChange
	CommitFilesLoading                                                        bool

	Branches          []model.BranchInfo
	Tags              []model.TagInfo
	BranchesLoading   bool
	TagsLoading       bool
	OperationState    model.RepoOperationState
	RebaseStep        int
	RebaseTotal       int
	RepoOperations    map[string]model.RepoOperationKind
	SyncRunning       bool
	ActionDialog      *ActionDialog
	Stashes           []model.StashItem
	SelectedStash     *model.StashItem
	StashFiles        []model.FileChange
	StashFilesLoading bool

	DefaultRemote                                   string
	GitFlow                                         model.GitFlowConfig
	GitFlowLoading                                  bool
	LFSStatus                                       model.LFSStatus
	LFSStatusLoading, LFSModalOpen, LFSFilesLoading bool
	LFSLocksLoaded, LFSLocksLoading, LFSBusy        bool
	LFSBusyMessage, LFSFilesError, LFSLocksError    string
	LFSOutput                                       string
	LFSFiles                                        []model.LFSFile
	LFSLocks                                        []model.LFSLock
	LFSDiffLocalPresence                            LFSPresence

	SelectedFilePath      string
	SelectedFileStaged    bool
	SelectedFolderPath    string
	SelectedFolderStaged  bool
	SelectedChangeFiles   []string
	SelectedChangeFolders []string
	SelectedChangeStaged  bool
	CurrentDiff        *model.FileDiff
	DiffLoading        bool
	SideBySide         bool

	CommitSubject, CommitDescription string
	CommitMessage                    string
	Amend, Committing, Pushing       bool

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

	DiscardConfirmPaths []string
	DiscardConfirmLabel string
	AskPassPrompt       *AskPassPrompt
	AuthSettings        AuthSettingsState
	Toast               *ToastMessage
}

type LFSPresence = app.LFSPresence

const (
	LFSLocalUnknown    = app.LFSLocalUnknown
	LFSLocalPointer    = app.LFSLocalPointer
	LFSLocalDownloaded = app.LFSLocalDownloaded
)

func (vm *ViewModel) IsLFSPatternTracked(pattern string) bool {
	return slices.Contains(vm.LFSStatus.TrackedPatterns, pattern)
}

func (vm ViewModel) defaultPullStrategy() model.PullStrategy {
	return cmp.Or(vm.PullStrategy, model.PullRebase)
}

// Actions are safe to invoke from native UI handlers. Work that can block is
// scheduled by the controller, and results are delivered in later snapshots.
type Actions struct {
	SetSearch        func(q string, edit ...uint64)
	SetFilter        func(f FilterMode)
	ToggleGroup      func(name string)
	ReorderGroup     func(source, target string)
	ToggleRepoExpand func(repoPath string)
	SelectRepo       func(repoPath string)
	SelectWorktree   func(repoPath, wtPath string)
	RefreshAll       func()
	RefreshSelected  func()
	BatchFetch       func(group string)
	BatchPullFF      func(group string)

	SetMiddleTab         func(tab MiddleTab)
	ToggleFileTreeMode   func()
	SetFileFilter        func(query string, edit ...uint64)
	SelectFile           func(path string, staged bool)
	SelectFolder         func(dir string, staged bool)
	SetChangeSelection   func(files, folders []string, staged bool, leadFile string)
	ForceLoadDiff        func()
	ToggleSideBySide     func()
	SetDiffMode          func(sideBySide bool)
	SetTableDiffOptions  func(format string, keys []string, alignByRow bool)
	SetPullStrategy      func(strategy model.PullStrategy)
	UpdateLayout         func(SplitLayout)
	StageFile            func(path string)
	UnstageFile          func(path string)
	StageFiles           func(paths []string)
	UnstageFiles         func(paths []string)
	StageFolder          func(dir string)
	UnstageFolder        func(dir string)
	StageAll             func()
	UnstageAll           func()
	StageHunk            func(hunk model.DiffHunk, unstage bool)
	DiscardHunk          func(hunk model.DiffHunk)
	RequestDiscard       func(path string)
	RequestDiscardFolder func(dir string) // An empty directory selects all unstaged files.
	RequestDiscardFiles  func(paths []string, label string)
	ConfirmDiscard       func()
	CancelDiscard        func()

	SetCommitMessage     func(msg string, edit ...uint64)
	SetCommitSubject     func(string)
	SetCommitDescription func(string)
	SetAmend             func(amend bool)
	Commit               func()
	CommitAndPush        func()
	Push                 func()
	OpenMR               func()

	SetCommitSearch        func(q string, edit ...uint64) // Message text, SHA, author:<name>, or path:<repo-relative path>.
	SetHistorySortOrder    func(order model.CommitSortOrder)
	SetCommitInspectorTab  func(tab CommitInspectorTab)
	ShowCommitCopied       func(shortHash string)
	ShowCopied             func(label string)
	CopyCommitMessage      func(hash string, copy func(string))
	LoadMoreCommits        func()
	SelectCommit           func(hash string)
	JumpToRef              func(ref, tipSHA string)
	ActivateRef            func(model.BranchInfo)
	ActivateTag            func(model.TagInfo)
	ActivateCommit         func(model.CommitItem)
	CompareSelectCommit    func(string)
	CompareSelectRef       func(ref, label, tipSHA string)
	SwapCompare            func()
	ClearCompare           func()
	SelectCompareFile      func(path string)
	SelectCommitFile       func(path string)
	OpenExternal           func(tool workspace.ExternalTool)
	OpenExternalApp        func(appName string)
	ToggleIgnoreWhitespace func()
	ToggleIgnoreComments   func()
	ToggleHideFormatting   func()
	ToggleShowInvisibles   func()
	ToggleWordWrap         func()
	OpenFileExternal       func(path string)
	RevealFileInFinder     func(path string)
	FileHistory            func(path string)
	ClearCommitFileFilter  func()

	OpenActionDialog   func(dialog ActionDialog)
	CloseActionDialog  func()
	SubmitActionDialog func(id uint64, input ActionInput)
	PushBranch         func(name string)
	PushTag            func(name string)
	PushAllTags        func()
	CherryPickCommit   func(hash string)
	RevertCommit       func(hash string)
	SelectStash        func(stash model.StashItem)
	CloseStash         func()
	ApplyStash         func(stash model.StashItem)
	PopStash           func(stash model.StashItem)

	AdjustUIFontSize     func(delta int)
	AdjustMonoFontSize   func(delta int)
	IncreaseFontSize     func()
	DecreaseFontSize     func()
	ResetFontSizes       func()
	OpenSettings         func(tab SettingsTab)
	CloseSettings        func()
	SetSettingsTab       func(tab SettingsTab)
	SetAppearance        func(mode string)
	SaveConfig           func(cfg config.Config, tab SettingsTab, rescan bool) error
	SetShortcut          func(id, portableAccel string)
	ResetShortcut        func(id string)
	ResetAllShortcuts    func()
	PauseGlobalHotkey    func(paused bool)
	PickWorkspaceFolders func(onPicked func([]string))
	CompleteOnboarding   func(roots []string) error

	FetchSelected       func()
	PullSelected        func(strategy model.PullStrategy)
	FetchRepo           func(repoPath string)
	PullRepo            func(repoPath string, strategy model.PullStrategy)
	FastForwardUpstream func()
	SwitchBranch        func(branch string)
	FastForwardBranch   func(targetRef string)
	FastForwardBranchTo func(localBranch, sourceRef string)
	MergeBranch         func(targetRef string, noFF bool)
	MergeBranchInto     func(sourceRef, targetBranch string)
	RebaseBranch        func(ontoRef string)
	RebaseBranchOnto    func(sourceBranch, ontoRef string)
	ContinueOperation   func()
	AbortOperation      func()

	OpenHealthModal       func()
	CloseHealthModal      func()
	UpdateMaintenanceOpts func(opts model.MaintenanceOptions)
	RunMaintenance        func()

	OpenLFSModal    func()
	CloseLFSModal   func()
	LFSInstall      func()
	LFSPull         func()
	LFSPullFile     func(path string)
	LFSFetch        func()
	LFSPrune        func()
	LFSTrack        func(pattern string)
	LFSUntrack      func(pattern string)
	LFSLoadLocks    func()
	LFSRefreshLocks func()
	LFSLock         func(path string)
	LFSUnlock       func(path string, force bool)

	OpenCreateWorktreeModal func()
	OpenRemoveWorktreeModal func(wt model.WorktreeInfo)
	CloseWorktreeModal      func()
	CreateWorktree          func(branch, baseRef, targetPath string, newBranch bool)
	ConfirmRemoveWorktree   func(force, deleteBranch bool)

	DismissToast    func()
	CancelOperation func()

	SubmitAskPass       func(id uint64, value string)
	CancelAskPass       func(id uint64)
	RefreshAuthSettings func()
	SetGlobalIdentity   func(name, email string)
	EnsureCredHelper    func()
	CheckHTTPSCred      func(host string)
	SaveHTTPSCred       func(host, username, secret string)
	DeleteHTTPSCred     func(host, username string)
	GenerateSSHKey      func(name, comment, passphrase string)
	TestSSHConnection   func(host string)
}
