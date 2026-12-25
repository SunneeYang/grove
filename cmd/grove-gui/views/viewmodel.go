package views

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/auth"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/remote/netscan"
	"grove/internal/remote/peer"
	"grove/internal/remote/ssh"
	"grove/internal/updater"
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
	SettingsHosts SettingsTab = iota
	SettingsGitAuth
	SettingsWorkflowDiff
	SettingsHealth
	SettingsAppearance
	SettingsShortcuts
	SettingsUpdates

	SettingsTabCount = SettingsUpdates + 1

	// Source-compatible aliases for parallel branches and legacy callers.
	SettingsWorkspace = SettingsHosts
	SettingsRemote    = SettingsHosts
	SettingsToolsDiff = SettingsWorkflowDiff
)

type CommitInspectorTab uint8

const (
	TabInspectorChanges CommitInspectorTab = iota
	TabInspectorCommit
)

type RecoveryDialogState struct {
	ID           uint64
	Open         bool // true = centered 520px modal; false = worktree-bound reopen or contextual error strip
	HostID       string
	HostName     string
	HostKind     app.HostKind
	RepoName     string
	RepoPath     string
	WorktreePath string
	Branch       string
	HeadSHA      string
	Upstream     string
	Diagnosis    app.GitErrorDiagnosis
}

type PostPullNotice struct {
	ID           uint64
	HostID       string
	RepoPath     string
	WorktreePath string
	Branch       string
	HeadSHA      string
	Destination  string
	Ahead        int
	Strategy     model.PullStrategy
}

type ToastKind string

const (
	ToastInfo    ToastKind = "info"
	ToastSuccess ToastKind = "success"
	ToastWarn    ToastKind = "warn"
	ToastError   ToastKind = "error"
)

type ToastAction struct {
	Kind  app.GitErrorActionKind
	Label string
}

type ToastMessage struct {
	ID          uint64
	Kind        ToastKind
	Text        string
	Hint        string
	Detail      string
	Actions     []ToastAction
	BatchReport bool
	Persistent  bool
}

type GroupSection struct {
	Name       string
	Repos      []model.RepoSummary
	DirtyCount int
}

type PinnedRepoItem struct {
	HostID   string
	HostName string
	HostKind app.HostKind
	Repo     model.RepoSummary
}

// HostSection represents one host (Local or Remote) in the 4-level workspace tree.
type HostSection struct {
	Meta           app.HostMeta
	Status         app.HostStatus
	LastError      string
	RetryInSeconds int
	VersionBehind  bool
	Groups         []GroupSection
	RepoCount      int
	DirtyCount     int
}

// RemoteServerState mirrors the live status of this computer's embedded PeerHost.
type RemoteServerState struct {
	Supported          bool
	Running            bool
	RelaySSHHosts      bool
	ServerFP           string
	Port               int
	ListenAddrs        []string
	Interfaces         []netscan.LocalInterface
	BindStatuses       []peer.BindStatus
	ActiveClients      []peer.ActiveClient
	TrustedClients     []peer.TrustedClient
	ActiveClientCount  int
	Pairing            peer.PairingWindowState
	PairingRemaining   int
	SelectedInviteAddr string
	LastError          string
	Busy               bool
}

type AddComputerMode uint8

const (
	AddComputerPeer AddComputerMode = iota
	AddComputerSSH
)

type AddComputerModal struct {
	ID           uint64
	Open         bool
	Mode         AddComputerMode
	EditHostID   string
	Busy         bool
	StatusText   string
	Error        string
	Name         string
	Address      string
	InviteURI    string
	SSHTarget    string
	Roots        []string
	RemoteRoots  string
	RemoteBin    string
	UploadSource string
}

type SSHConsentKind uint8

const (
	SSHConsentUpload SSHConsentKind = iota
	SSHConsentStart
	SSHConsentUpgrade
)

type SSHConsentResponse struct {
	Allowed         bool
	Remember        bool
	UpgradeDecision ssh.UpgradeDecision
}

type SSHConsentModal struct {
	ID         uint64
	Kind       SSHConsentKind
	UploadReq  ssh.UploadConsentRequest
	StartReq   ssh.StartConsentRequest
	UpgradeReq ssh.UpgradeConsentRequest
}

type ActionKind string

const (
	ActionReset          ActionKind = "reset"
	ActionMerge          ActionKind = "merge"
	ActionRebase         ActionKind = "rebase"
	ActionCherryPick     ActionKind = "cherry-pick"
	ActionRevert         ActionKind = "revert"
	ActionPush           ActionKind = "push"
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
	ID                   uint64
	Kind                 ActionKind
	Source               model.BranchInfo
	Target               model.BranchInfo
	Branches             []model.BranchInfo
	Commit               model.CommitItem
	Stash                model.StashItem
	Tag                  model.TagInfo
	FlowKind             model.GitFlowKind
	FlowName             string
	Base, File, Error    string
	WorktreePath         string
	Unmerged             bool
	ConflictCheckLoading bool
	ConflictCheck        *model.ConflictCheckResult
}

type ActionInput struct {
	Text, SecondaryText string
	Option, CreateTag   bool
	DeleteRemote        bool
	ResetMode           model.ResetMode
	MergeStrategy       model.MergeStrategy
	PushOptions         diff.PushOptions
	FlowConfig          model.GitFlowConfig
}

// AskPassPrompt describes an in-flight interactive Git/SSH credential prompt.
// User responses are sent directly via SubmitAskPass and never stored here.
type AskPassPrompt struct {
	ID           uint64
	Prompt       string
	Kind         gitexec.AskPassKind
	IsSecret     bool
	RemoteHost   string
	RemoteAction string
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

// UpdateState holds the desktop updater snapshot and modal UI state.
type UpdateState struct {
	Snapshot           updater.Snapshot
	OfferGen           uint64
	ModalOpen          bool
	ManualChecking     bool
	DownloadCanceling  bool
	RestartConfirmOpen bool
	RestartBlockers    []string
	WaitForIdleRestart bool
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
	AppVersion               string
	SettingsOpen             bool
	OnboardingOpen           bool
	SettingsTab              SettingsTab
	SettingsSaving           bool
	SettingsSaved            uint64
	SettingsError            string
	GlobalHotkeyError        string

	SearchQuery     string
	Filter          FilterMode
	HostScope       string
	RepoSort        string
	CollapsedHosts  map[string]bool
	CollapsedGroups map[string]bool
	ExpandedRepos   map[string]bool
	Hosts           []HostSection
	Groups          []GroupSection
	PinnedRepos     []PinnedRepoItem
	HiddenEntries   []app.HiddenEntry
	TotalRepos      int
	DirtyRepos      int
	WarnRepos       int

	SelectedHostID       string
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
	MergeStrategy                                                             model.MergeStrategy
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
	OperationState         model.RepoOperationState
	RebaseStep             int
	RebaseTotal            int
	RepoOperations         map[string]model.RepoOperationKind
	RepoOperationSummaries map[string]RepoOperationSummary
	SyncRunning       bool
	ActionDialog      *ActionDialog
	RecoveryDialog    *RecoveryDialogState
	PostPullNotice    *PostPullNotice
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
	RemoteServer        RemoteServerState
	AddComputer         *AddComputerModal
	SSHConsent          *SSHConsentModal
	Update              UpdateState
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

// ShouldShowUpdatePill reports whether the non-blocking toolbar update pill should be shown.
func (vm ViewModel) ShouldShowUpdatePill() bool {
	snap := vm.Update.Snapshot
	if snap.Available == nil || strings.TrimSpace(snap.Available.Version) == "" {
		return false
	}
	switch snap.Status {
	case updater.StatusAvailable, updater.StatusDownloading, updater.StatusReadyToRestart, updater.StatusReadOnly:
	default:
		return false
	}
	if !updater.ShouldNotify(snap.Available.Version, snap.SkippedVersion, snap.DismissedVersion, false) {
		return false
	}
	if rb := strings.TrimSpace(snap.RolledBackVersion); rb != "" && updater.CompareSemver(snap.Available.Version, rb) == 0 {
		return false
	}
	return true
}

// UpdateMenuLabel returns the dynamic label for the App/Help and Tray update command.
func (vm *ViewModel) UpdateMenuLabel() string {
	if vm != nil && vm.Update.Snapshot.Status == updater.StatusReadyToRestart && vm.Update.Snapshot.Available != nil {
		if ver := strings.TrimPrefix(strings.TrimSpace(vm.Update.Snapshot.Available.Version), "v"); ver != "" {
			return "Restart to Update (v" + ver + ")…"
		}
	}
	return "Check for Updates…"
}

func (vm ViewModel) defaultPullStrategy() model.PullStrategy {
	return cmp.Or(vm.PullStrategy, model.PullRebase)
}

func (vm ViewModel) defaultMergeStrategy() model.MergeStrategy {
	return cmp.Or(vm.MergeStrategy, model.MergeDefault)
}

func (vm ViewModel) uiDefaults() config.UIConfig {
	if vm.Config != nil {
		return vm.Config.UI
	}
	return config.Default().UI
}

// HostScopedKey returns bare name for the local host (preserving backward compatibility)
// and NUL-prefixed hostID+"\x00"+name for remote hosts so identical paths never collide.
func HostScopedKey(hostID, name string) string {
	if hostID == "" || hostID == app.LocalHostID {
		return name
	}
	return app.RepoKey{HostID: hostID, Path: name}.String()
}

func (vm ViewModel) ActiveHostID() string {
	return cmp.Or(vm.SelectedHostID, app.LocalHostID)
}

func (vm ViewModel) SelectedHostSection() *HostSection {
	id := vm.ActiveHostID()
	for i := range vm.Hosts {
		if vm.Hosts[i].Meta.ID == id {
			return &vm.Hosts[i]
		}
	}
	return nil
}

func (vm ViewModel) SelectedHostKind() app.HostKind {
	if h := vm.SelectedHostSection(); h != nil {
		return h.Meta.Kind
	}
	if vm.SelectedHostID != "" && vm.SelectedHostID != app.LocalHostID && vm.Config != nil {
		for _, hc := range vm.Config.Hosts {
			if hc.ID == vm.SelectedHostID {
				return app.HostKind(hc.Kind)
			}
		}
	}
	return app.HostKindLocal
}

func (vm ViewModel) SelectedHostName() string {
	if h := vm.SelectedHostSection(); h != nil && h.Meta.Name != "" {
		return h.Meta.Name
	}
	if vm.SelectedHostID != "" && vm.SelectedHostID != app.LocalHostID && vm.Config != nil {
		for _, hc := range vm.Config.Hosts {
			if hc.ID == vm.SelectedHostID && hc.Name != "" {
				return hc.Name
			}
		}
		return vm.SelectedHostID
	}
	return ""
}

func (vm ViewModel) IsRemoteSelected() bool {
	return vm.ActiveHostID() != app.LocalHostID
}

func (vm ViewModel) IsGroupCollapsed(hostID, group string) bool {
	if vm.CollapsedGroups[HostScopedKey(hostID, group)] {
		return true
	}
	if hostID != "" {
		return vm.CollapsedGroups[app.RepoKey{HostID: hostID, Path: group}.String()]
	}
	return false
}

func (vm ViewModel) IsRepoExpanded(hostID, repoPath string) bool {
	if vm.ExpandedRepos[HostScopedKey(hostID, repoPath)] {
		return true
	}
	if hostID != "" {
		return vm.ExpandedRepos[app.RepoKey{HostID: hostID, Path: repoPath}.String()]
	}
	return false
}

// RepoOperationSummary stores per-worktree operation and conflict count metadata
// for sidebar Graft Rail tinting, worktree badges, and collapsed rollup badges.
// ConflictKnown is true only when HasConflicts/ConflictCount were verified from a
// full OperationState (never guessed from a kind-only RepoOperations scan).
type RepoOperationSummary struct {
	Kind          model.RepoOperationKind
	InProgress    bool
	HasConflicts  bool
	ConflictCount int
	ConflictKnown bool
}

func (vm ViewModel) RepoOperation(hostID, repoPath string) model.RepoOperationKind {
	if op := vm.RepoOperations[HostScopedKey(hostID, repoPath)]; op != model.OpNone {
		return op
	}
	if hostID != "" {
		return vm.RepoOperations[app.RepoKey{HostID: hostID, Path: repoPath}.String()]
	}
	return model.OpNone
}

func (vm ViewModel) RepoOperationSummary(hostID, repoPath string) RepoOperationSummary {
	hostID = cmp.Or(hostID, app.LocalHostID)
	if vm.ActiveHostID() == hostID && vm.SelectedWorktreePath == repoPath {
		if !vm.OperationState.InProgress && !vm.OperationState.HasConflicts {
			return RepoOperationSummary{}
		}
		count := len(vm.OperationState.ConflictFiles)
		if count == 0 && vm.OperationState.HasConflicts {
			for _, f := range vm.Changes {
				if vm.IsConflicted(f) {
					count++
				}
			}
		}
		return RepoOperationSummary{
			Kind:          vm.OperationState.Kind,
			InProgress:    vm.OperationState.InProgress,
			HasConflicts:  vm.OperationState.HasConflicts,
			ConflictCount: count,
			ConflictKnown: true,
		}
	}
	if sum, ok := vm.RepoOperationSummaries[HostScopedKey(hostID, repoPath)]; ok && (sum.InProgress || sum.HasConflicts || sum.Kind != model.OpNone) {
		return sum
	}
	if hostID != "" {
		if sum, ok := vm.RepoOperationSummaries[app.RepoKey{HostID: hostID, Path: repoPath}.String()]; ok && (sum.InProgress || sum.HasConflicts || sum.Kind != model.OpNone) {
			return sum
		}
	}
	if kind := vm.RepoOperation(hostID, repoPath); kind != model.OpNone {
		return RepoOperationSummary{
			Kind:          kind,
			InProgress:    kind != model.OpConflict,
			HasConflicts:  kind == model.OpConflict,
			ConflictKnown: false,
		}
	}
	return RepoOperationSummary{}
}

func (vm ViewModel) IsSelectedRepo(hostID, repoPath string) bool {
	return vm.ActiveHostID() == cmp.Or(hostID, app.LocalHostID) &&
		vm.SelectedRepoPath == repoPath &&
		(vm.SelectedWorktreePath == "" || vm.SelectedWorktreePath == repoPath)
}

func (vm ViewModel) IsSelectedWorktree(hostID, repoPath, wtPath string) bool {
	return vm.ActiveHostID() == cmp.Or(hostID, app.LocalHostID) &&
		vm.SelectedRepoPath == repoPath &&
		vm.SelectedWorktreePath == wtPath
}

// Actions are safe to invoke from native UI handlers. Work that can block is
// scheduled by the controller, and results are delivered in later snapshots.
type Actions struct {
	SetSearch        func(q string, edit ...uint64)
	SetFilter        func(f FilterMode)
	SetHostScope     func(hostID string)
	SetRepoSort      func(mode string)
	CollapseAllSidebar func()
	ExpandAllSidebar   func()
	HideRepo         func(hostID, repoPath string)
	HideDir          func(hostID, dirOrGroup string)
	UnhideEntry      func(entry app.HiddenEntry)
	TogglePinRepo    func(hostID, repoPath string)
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
	SetMergeStrategy     func(strategy model.MergeStrategy)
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
	OpenURL                func(rawURL string)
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
	SkipOperation       func()
	AbortOperation      func()
	ResolveConflict     func(path string, resolution model.ConflictResolution)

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

	DismissToast          func()
	RunToastAction        func(toastID uint64, kind app.GitErrorActionKind)
	CloseRecoveryDialog   func()
	ReopenRecoveryDialog  func()
	DismissRecoveryNotice func()
	RunRecoveryAction     func(dialogID uint64, kind app.GitErrorActionKind)
	PushPostPull          func(noticeID uint64)
	DismissPostPull       func()
	CancelOperation       func()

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

	ToggleHost              func(hostID string)
	RefreshHost             func(hostID string)
	FetchHost               func(hostID string)
	ReconnectHost           func(hostID string)
	DisconnectHost          func(hostID string)
	UpgradeHost             func(hostID string)
	SelectHostRepo          func(hostID, repoPath string)
	SelectHostWorktree      func(hostID, repoPath, wtPath string)
	ToggleHostGroup         func(hostID, name string)
	ToggleHostRepoExpand    func(hostID, repoPath string)
	FetchHostRepo           func(hostID, repoPath string)
	PullHostRepo            func(hostID, repoPath string, strategy model.PullStrategy)
	BatchFetchHostGroup     func(hostID, group string)
	OpenAddComputer         func(mode AddComputerMode)
	OpenEditComputer        func(hostID string)
	CloseAddComputer        func()
	PairPeerHost            func(inviteURI, displayName string)
	PairPeerHostWithRoots   func(inviteURI, displayName string, roots []string)
	SavePeerHost            func(hostID, displayName string, roots []string)
	ProbeSSHHost            func(cfg config.HostConfig)
	SubmitSSHConsent        func(id uint64, resp SSHConsentResponse)
	ToggleRemoteServer      func(enabled bool)
	TogglePeerRelay         func(enabled bool)
	RescanRemoteInterfaces  func()
	SaveRemoteServer        func(port int, listenAddrs []string)
	GeneratePairingInvite   func(addr string)
	CancelPairingInvite     func()
	RevokePairedClient      func(fp string)
	RemoveRemoteHost        func(hostID string)
	ToggleRemoteHostEnabled func(hostID string, enabled bool)
	CopyRemotePath          func(path string)
	CopyText                func(text, label string)

	CheckForUpdates             func()
	OpenUpdateModal             func()
	CloseUpdateModal            func()
	StartUpdateDownload         func(allowMetered bool)
	StartUpdateDownloadForOffer func(offerGen uint64, allowMetered bool)
	CancelUpdateDownload        func()
	RequestRestartToUpdate      func()
	ConfirmRestartToUpdate      func()
	WaitRestartToUpdate         func()
	CancelRestartConfirm        func()
	RemindUpdateLater           func()
	RemindUpdateLaterForOffer   func(offerGen uint64)
	SkipAvailableUpdate         func()
	SkipAvailableUpdateForOffer func(offerGen uint64)
	ClearSkippedUpdate          func()
	SetUpdatePolicy             func(policy string)
	OpenUpdateReleasePage       func()
}
