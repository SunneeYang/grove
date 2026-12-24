package views

import (
	"fmt"
	"hash/fnv"
	"path"
	"slices"
	"strings"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/mobile"
	"grove/internal/remote/runtime"
	"grove/internal/updater"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	mobileui "github.com/egoist/mygo/ui/mobile"
)

const (
	UnfoldedBreakpoint   float32 = 600
	WideMasterBreakpoint float32 = 683
	RailWidth            float32 = 56
	DefaultMasterWidth   float32 = 220
	MinMasterWidth       float32 = 210
	MaxMasterWidth       float32 = 360
	MinDetailWidth       float32 = 420
	SplitterVisualWidth  float32 = 1
	SplitterHitWidth     float32 = 21
	FocusCollapseSnap    float32 = 160
	SideBySideMinCanvas  float32 = 560
	MinTouchTarget       float32 = 44
	BottomTabBarHeight   float32 = 56
	ToolbarMinHeight     float32 = 52
	GuardrailHeight      float32 = 2
	DefaultCodeFontSize  float32 = 12.5
	MinCodeFontSize      float32 = 10
	MaxCodeFontSize      float32 = 18
	ToastDuration                = 2800 * time.Millisecond
	DefaultAutoSelectGrace       = 4 * time.Second
)

type Tab int

const (
	TabHistory Tab = iota
	TabChanges
	TabRefs
)

type SheetKind int

const (
	SheetNone SheetKind = iota
	SheetHosts
	SheetSettings
	SheetHostDetail
	SheetCreateBranch
	SheetCreateBranchAt
	SheetCreateWorktree
	SheetCommit
	SheetSync
	SheetFileMenu
	SheetDiscardConfirm
	SheetDiscardHunkConfirm
	SheetAbortConfirm
	SheetSkipConfirm
	SheetResolveConfirm
	SheetPushConfirm
	SheetPullConfirm
	SheetRemoveWorktreeConfirm
	SheetDeleteBranchConfirm
	SheetRemoveHostConfirm
	SheetStashAndSwitchConfirm
	SheetSaveStash
	SheetDropStashConfirm
	SheetCommitOpConfirm
	SheetPair
	SheetTableOptions
	SheetRepoActions
	SheetUpdate
	SheetErrorRecovery
)

type pendingRepoActionKind int

const (
	pendingRepoNone pendingRepoActionKind = iota
	pendingRepoFetch
	pendingRepoPullFF
	pendingRepoRefs
)

type pendingRepoAction struct {
	kind pendingRepoActionKind
	key  app.RepoKey
}

type commitScope struct {
	Key    app.RepoKey
	Branch string
	Head   string
}

type filterDispatchKey struct {
	Key     app.RepoKey
	Version uint64
	Filter  mobile.HistoryFilter
	Online  bool
}

type clearFileDispatchKey struct {
	Key     app.RepoKey
	Version uint64
	Commit  string
	Online  bool
}

// QRScanner is an optional live camera preview owned by the mobile host.
type QRScanner interface {
	Render() ui.Element
	Destroy()
}

// PlatformHooks bridges device capabilities without coupling views to mobile OS plugins.
type PlatformHooks struct {
	StartQRScanner        func(onCode func(string)) (QRScanner, error)
	AuthenticateBiometric func(reason string, done func(error))
	CancelBiometric       func()
	HapticLight           func()
	HapticSelection       func()
	OnThemeToggle         func(dark bool)
	UpdateEnabled         bool
	CheckUpdate           func()
	DownloadUpdate        func(allowMetered bool)
	InstallUpdate         func()
	OpenUpdateRelease     func()
	SetUpdatePolicy       func(policy string)
	RemindUpdateLater     func()
	SkipUpdateVersion     func()
	ClearSkippedUpdate    func()
	OpenURL               func(rawURL string)
}

func (h PlatformHooks) light() {
	if h.HapticLight != nil {
		h.HapticLight()
	}
}

func (h PlatformHooks) selection() {
	if h.HapticSelection != nil {
		h.HapticSelection()
	}
}

func (h PlatformHooks) cancelBiometric() {
	if h.CancelBiometric != nil {
		h.CancelBiometric()
	}
}

// RestorableState is the strict whitelist handed to mygo.KeepState.
// It contains ONLY non-sensitive navigation, display preferences, last selected repo key, and commit drafts.
// Credentials (AskPass), pairing invites/secrets, host names/roots, prompt/invitation IDs,
// open confirmation sheets, biometric nonces, and captured write targets are NEVER reachable here.
type RestorableState struct {
	Dark               *ui.Signal[bool]
	Tab                *ui.Signal[Tab]
	LastRepoKey        *ui.Signal[app.RepoKey]
	HostScope          *ui.Signal[string] // "" = all hosts (drawer filter)
	RepoFilter         *ui.Signal[int]    // 0=all, 1=dirty, 2=worktrees
	CollapsedHosts     *ui.Signal[map[string]bool]
	PreferredMaster    *ui.Signal[float32]
	FocusDiff          *ui.Signal[bool]
	Drafts             map[app.RepoKey]string
	DraftText          *ui.Signal[string]
	DraftKey           app.RepoKey
	SplitMode          *ui.Signal[bool]
	CodeFontSize       *ui.Signal[float32]
	HideFormatting     *ui.Signal[bool]
	HideComments       *ui.Signal[bool]
	SemanticView       *ui.Signal[bool]
	TableRaw           *ui.Signal[bool]
	TableChangedOnly   *ui.Signal[bool]
	TableChangedCols   *ui.Signal[bool]
	TableSheet         *ui.Signal[string]
	ImageMode          *ui.Signal[int] // 0=onion, 1=side-by-side, 2=pixel
	ImageOpacity       *ui.Signal[float64]
	BiometricForDanger *ui.Signal[bool]
	StashSwitchReapply *ui.Signal[bool]
	PushAllTags        *ui.Signal[bool]
}

// UIState holds view/navigation/draft state (referencing RestorableState's signals)
// plus strictly transient in-memory-only interaction, security, and confirmation state.
type UIState struct {
	persisted *RestorableState

	// Safe persisted signals (aliased directly to persisted.* so zero sync drift)
	Dark               *ui.Signal[bool]
	Tab                *ui.Signal[Tab]
	LastRepoKey        *ui.Signal[app.RepoKey]
	HostScope          *ui.Signal[string]
	RepoFilter         *ui.Signal[int]
	CollapsedHosts     *ui.Signal[map[string]bool]
	PreferredMaster    *ui.Signal[float32]
	FocusDiff          *ui.Signal[bool]
	DraftText          *ui.Signal[string]
	SplitMode          *ui.Signal[bool]
	CodeFontSize       *ui.Signal[float32]
	HideFormatting     *ui.Signal[bool]
	HideComments       *ui.Signal[bool]
	SemanticView       *ui.Signal[bool]
	TableRaw           *ui.Signal[bool]
	TableChangedOnly   *ui.Signal[bool]
	TableChangedCols   *ui.Signal[bool]
	TableSheet         *ui.Signal[string]
	ImageMode          *ui.Signal[int]
	ImageOpacity       *ui.Signal[float64]
	BiometricForDanger *ui.Signal[bool]
	StashSwitchReapply *ui.Signal[bool]
	PushAllTags        *ui.Signal[bool]

	// Transient layout, drawer, history, refs, and diff view state (NOT persisted)
	OnSaveLastRepo          func(app.RepoKey) error
	Now                     func() time.Time
	AutoSelectGrace         time.Duration
	DrawerOpen              *ui.Signal[bool]
	RepoSearch              *ui.Signal[string]
	HistorySearchInput      *ui.Signal[string]
	InlineCommitExpanded    *ui.Signal[bool]
	SelectedRefKind         *ui.Signal[string] // "branch", "stash", "worktree"
	SelectedRefID           *ui.Signal[string]
	MasterWidth             *ui.Signal[float32]
	DraggingSplit           *ui.Signal[bool]
	dragStartX              float32
	dragStartW              float32
	dragRawW                float32
	dragCrossedCollapse     bool
	MovesOpen               *ui.Signal[bool]
	ConflictTab             *ui.Signal[int] // 0=Summary, 1=Ours, 2=Theirs
	LastConflictPath        string
	ImageZoom               *ui.Signal[mobileui.Zoom]
	GapExpansions           *ui.Signal[map[int]app.GapExpansion]
	LastDiffKey             string
	LastTargetKey           app.RepoKey
	lastCommitScope         commitScope
	lastHistoryFilter        mobile.HistoryFilter
	pendingHistoryFilter     *mobile.HistoryFilter
	pendingHistoryFilterRepo app.RepoKey
	lastDispatchedFilter     filterDispatchKey
	pendingClearHistoryFile  bool
	lastDispatchedClear      clearFileDispatchKey
	LastCommitted            *mobile.Target
	autoSelected             bool
	userSelectedRepo         bool
	explicitSelectKey        app.RepoKey
	lastSavedDiskRepo        app.RepoKey
	autoSelectWaitStart      time.Time
	autoSelectTimerStop      func()
	autoSelectExpired        *ui.Signal[bool]
	resumeSeq                *ui.Signal[uint64]

	// Scroll states preserved across Compact <-> Unfolded switches (NOT persisted)
	ReposScroll   *ui.ScrollState
	ChangesScroll *ui.ScrollState
	GraphScroll   *ui.ScrollState
	RefsScroll    *ui.ScrollState
	DiffScroll    *ui.ScrollState

	// Pending selection & cross-repo action coordination (NOT persisted)
	PendingTarget *ui.Signal[app.RepoKey]
	pendingRepo   pendingRepoAction

	// Submitted commit tracking to protect against stale/late completion wiping newer drafts
	submittedCommitTarget  mobile.Target
	submittedCommitMessage string
	hasSubmittedCommit     bool

	// Transient sheets (stacked), inputs, sensitive fields & confirmation tokens (NEVER persisted)
	SheetStack            []SheetKind
	Sheet                 *ui.Signal[SheetKind]
	SheetOpen             *ui.Signal[bool]
	SheetGen              *ui.Signal[uint64]
	CapturedTarget        mobile.Target
	SheetHostID           string
	SheetRepoKey          app.RepoKey
	SheetFilePath         string
	SheetBranchName       string
	SheetBranchRef        string
	SheetWorktreePath     string
	SheetHunkIndex        int
	SheetHunkFile         mobile.File
	SheetPullStrategy     model.PullStrategy
	RecoveryChoice        *ui.Signal[app.GitErrorActionKind]
	RecoveryDetailsOpen   *ui.Signal[bool]
	lastAutoOpenedErrKey  string
	SheetStashIndex       int
	SheetStashLabel       string
	SheetCommitSHA        string
	SheetCommitOp         string // "checkout", "cherry-pick", "revert"
	SheetCommitBranches   []model.BranchInfo
	SheetCheckoutChoice   *ui.Signal[string]
	SheetResolvePath      string
	SheetResolveKind      model.ConflictResolution
	SheetResolveCode      string
	SheetResolveOursOID   string
	SheetResolveTheirsOID string
	SheetResolveOpKind    model.RepoOperationKind
	SheetResolveOpSHA     string
	SheetOpKind           model.RepoOperationKind
	SheetOpSHA            string
	PairURIInput          *ui.Signal[string]
	HostNameInput         *ui.Signal[string]
	HostRootsInput        *ui.Signal[string]
	BranchNameInput       *ui.Signal[string]
	WTBranchInput         *ui.Signal[string]
	WTBranchRef           *ui.Signal[string]
	wtBranchRefLabel      string
	WTPathInput           *ui.Signal[string]
	WTNewBranch           *ui.Signal[bool]
	StashMessageInput     *ui.Signal[string]
	StashIncludeUntracked *ui.Signal[bool]
	CommitAmend           *ui.Signal[bool]
	CommitPush            *ui.Signal[bool]
	PushBranch            *ui.Signal[string]
	PushTargetKey         *ui.Signal[string]
	PushForce             *ui.Signal[bool]
	AskPassInput          *ui.Signal[string]
	ActivePromptID        *ui.Signal[uint64]
	ActiveInvitationID    *ui.Signal[uint64]
	HasTarget             *ui.Signal[bool]
	HasOpenFile           *ui.Signal[bool]
	HasCommitDetail       *ui.Signal[bool]
	HasLoadingCommit      *ui.Signal[bool]
	HasHistoryFile        *ui.Signal[bool]
	LastPromptID          uint64
	LastInvitationID      uint64
	LocalToast            *ui.Signal[string]
	ActiveToast           *ui.Signal[string]
	LocalError            *ui.Signal[string]
	Refreshing            *ui.Signal[bool]
	UpdateState           *ui.Signal[updater.Snapshot]
	toastSeq              uint64
	lastShownNotice       string
	toastTimerStop        func()
	scheduleAfter         func(time.Duration, func()) func()

	// One-time confirmation & biometric guard (NEVER persisted)
	confirmSeq         uint64
	activeConfirmToken uint64
	activeConfirmKey   app.RepoKey
	ConfirmPending     *ui.Signal[bool]
	cancelBiometricFn  func()

	// Camera QR scanner lifecycle guard (NEVER persisted)
	scanner       QRScanner
	scannerSeq    uint64
	scannerFailed bool
	suspended     bool
}

func NewUIState(dark bool) *UIState {
	persisted := &RestorableState{
		Dark:               ui.NewSignal(dark),
		Tab:                ui.NewSignal(TabHistory),
		LastRepoKey:        ui.NewSignal(app.RepoKey{}),
		HostScope:          ui.NewSignal(""),
		RepoFilter:         ui.NewSignal(0),
		CollapsedHosts:     ui.NewSignalFunc(map[string]bool{}, nil),
		PreferredMaster:    ui.NewSignal(DefaultMasterWidth),
		FocusDiff:          ui.NewSignal(false),
		Drafts:             make(map[app.RepoKey]string),
		DraftText:          ui.NewSignal(""),
		SplitMode:          ui.NewSignal(true),
		CodeFontSize:       ui.NewSignal(DefaultCodeFontSize),
		HideFormatting:     ui.NewSignal(false),
		HideComments:       ui.NewSignal(false),
		SemanticView:       ui.NewSignal(false),
		TableRaw:           ui.NewSignal(false),
		TableChangedOnly:   ui.NewSignal(true),
		TableChangedCols:   ui.NewSignal(false),
		TableSheet:         ui.NewSignal(""),
		ImageMode:          ui.NewSignal(0),
		ImageOpacity:       ui.NewSignal(0.65),
		BiometricForDanger: ui.NewSignal(false),
		StashSwitchReapply: ui.NewSignal(true),
		PushAllTags:        ui.NewSignal(false),
	}
	return &UIState{
		persisted:          persisted,
		Dark:               persisted.Dark,
		Tab:                persisted.Tab,
		LastRepoKey:        persisted.LastRepoKey,
		HostScope:          persisted.HostScope,
		RepoFilter:         persisted.RepoFilter,
		CollapsedHosts:     persisted.CollapsedHosts,
		PreferredMaster:    persisted.PreferredMaster,
		FocusDiff:          persisted.FocusDiff,
		DraftText:          persisted.DraftText,
		SplitMode:          persisted.SplitMode,
		CodeFontSize:       persisted.CodeFontSize,
		HideFormatting:     persisted.HideFormatting,
		HideComments:       persisted.HideComments,
		SemanticView:       persisted.SemanticView,
		TableRaw:           persisted.TableRaw,
		TableChangedOnly:   persisted.TableChangedOnly,
		TableChangedCols:   persisted.TableChangedCols,
		TableSheet:         persisted.TableSheet,
		ImageMode:          persisted.ImageMode,
		ImageOpacity:       persisted.ImageOpacity,
		BiometricForDanger: persisted.BiometricForDanger,
		StashSwitchReapply: persisted.StashSwitchReapply,
		PushAllTags:        persisted.PushAllTags,

		DrawerOpen:            ui.NewSignal(false),
		AutoSelectGrace:       DefaultAutoSelectGrace,
		autoSelectExpired:     ui.NewSignal(false),
		resumeSeq:             ui.NewSignal(uint64(0)),
		RepoSearch:            ui.NewSignal(""),
		HistorySearchInput:    ui.NewSignal(""),
		InlineCommitExpanded:  ui.NewSignal(true),
		SelectedRefKind:       ui.NewSignal(""),
		SelectedRefID:         ui.NewSignal(""),
		MasterWidth:           ui.NewSignal(DefaultMasterWidth),
		DraggingSplit:         ui.NewSignal(false),
		MovesOpen:             ui.NewSignal(false),
		ConflictTab:           ui.NewSignal(0),
		ImageZoom:             ui.NewSignal(mobileui.Zoom{Scale: 1}),
		GapExpansions:         ui.NewSignalFunc(map[int]app.GapExpansion{}, nil),
		ReposScroll:           ui.NewScrollState(),
		ChangesScroll:         ui.NewScrollState(),
		GraphScroll:           ui.NewScrollState(),
		RefsScroll:            ui.NewScrollState(),
		DiffScroll:            ui.NewScrollState(),
		PendingTarget:         ui.NewSignal(app.RepoKey{}),
		Sheet:                 ui.NewSignal(SheetNone),
		SheetOpen:             ui.NewSignal(false),
		SheetGen:              ui.NewSignal(uint64(0)),
		SheetPullStrategy:     model.PullFFOnly,
		SheetCheckoutChoice:   ui.NewSignal(""),
		RecoveryChoice:        ui.NewSignal(app.GitErrorActionKind("")),
		RecoveryDetailsOpen:   ui.NewSignal(false),
		PairURIInput:          ui.NewSignal(""),
		HostNameInput:         ui.NewSignal(""),
		HostRootsInput:        ui.NewSignal(""),
		BranchNameInput:       ui.NewSignal(""),
		WTBranchInput:         ui.NewSignal(""),
		WTBranchRef:           ui.NewSignal(""),
		WTPathInput:           ui.NewSignal(""),
		WTNewBranch:           ui.NewSignal(true),
		StashMessageInput:     ui.NewSignal(""),
		StashIncludeUntracked: ui.NewSignal(true),
		CommitAmend:           ui.NewSignal(false),
		CommitPush:            ui.NewSignal(false),
		PushBranch:            ui.NewSignal(""),
		PushTargetKey:         ui.NewSignal(""),
		PushForce:             ui.NewSignal(false),
		AskPassInput:          ui.NewSignal(""),
		ActivePromptID:        ui.NewSignal(uint64(0)),
		ActiveInvitationID:    ui.NewSignal(uint64(0)),
		HasTarget:             ui.NewSignal(false),
		HasOpenFile:           ui.NewSignal(false),
		HasCommitDetail:       ui.NewSignal(false),
		HasLoadingCommit:      ui.NewSignal(false),
		HasHistoryFile:        ui.NewSignal(false),
		LocalToast:            ui.NewSignal(""),
		ActiveToast:           ui.NewSignal(""),
		LocalError:            ui.NewSignal(""),
		Refreshing:            ui.NewSignal(false),
		UpdateState:           ui.NewSignalFunc(updater.Snapshot{Status: updater.StatusIdle}, nil),
		ConfirmPending:        ui.NewSignal(false),
	}
}

// Restorable returns the strict-whitelist struct safe to pass to mygo.KeepState.
func (st *UIState) Restorable() *RestorableState {
	return st.persisted
}

func (st *UIState) Palette() theme.Palette {
	return theme.ForAppearanceAndScale(st.Dark.Get(), 14, 13)
}

// StopScanner destroys any active camera QR scanner and invalidates pending scan callbacks.
func (st *UIState) StopScanner() {
	st.scannerSeq++
	if st.scanner != nil {
		st.scanner.Destroy()
		st.scanner = nil
	}
	st.scannerFailed = false
}

// InvalidateConfirm cancels any in-flight biometric confirmation and rejects late callbacks.
func (st *UIState) InvalidateConfirm() {
	st.confirmSeq++
	st.activeConfirmToken = 0
	st.activeConfirmKey = app.RepoKey{}
	st.ConfirmPending.Set(false)
	if st.cancelBiometricFn != nil {
		st.cancelBiometricFn()
	}
}

// BeginConfirm issues a one-time confirmation token bound to targetKey.
// Returns 0 if a confirmation is already in flight.
func (st *UIState) BeginConfirm(targetKey app.RepoKey) uint64 {
	if st.ConfirmPending.Peek() {
		return 0
	}
	st.confirmSeq++
	token := st.confirmSeq
	st.activeConfirmToken = token
	st.activeConfirmKey = targetKey
	st.ConfirmPending.Set(true)
	return token
}

// ConsumeConfirm validates and consumes a one-time confirmation token.
// Returns false if the sheet closed, target switched, app suspended, or token was already used.
func (st *UIState) ConsumeConfirm(token uint64, targetKey app.RepoKey) bool {
	if token == 0 || st.activeConfirmToken != token || st.activeConfirmKey != targetKey || st.suspended {
		return false
	}
	st.activeConfirmToken = 0
	st.activeConfirmKey = app.RepoKey{}
	st.ConfirmPending.Set(false)
	return true
}

// ShowToast displays a short-lived transient toast that auto-dismisses after ToastDuration.
func (st *UIState) ShowToast(msg string) {
	if st.toastTimerStop != nil {
		st.toastTimerStop()
		st.toastTimerStop = nil
	}
	st.toastSeq++
	if msg == "" {
		st.ActiveToast.Set("")
		return
	}
	seq := st.toastSeq
	st.ActiveToast.Set(msg)
	if st.scheduleAfter != nil {
		st.toastTimerStop = st.scheduleAfter(ToastDuration, func() {
			if st.toastSeq == seq {
				st.toastTimerStop = nil
				st.ActiveToast.Set("")
			}
		})
	}
}

// ClearToastTimer cancels active toast and auto-select timers on unmount or suspend.
func (st *UIState) ClearToastTimer() {
	if st.toastTimerStop != nil {
		st.toastTimerStop()
		st.toastTimerStop = nil
	}
	if st.autoSelectTimerStop != nil {
		st.autoSelectTimerStop()
		st.autoSelectTimerStop = nil
	}
}

func (st *UIState) nowTime() time.Time {
	if st.Now != nil {
		return st.Now()
	}
	return time.Now()
}

func (st *UIState) autoSelectGrace() time.Duration {
	if st.AutoSelectGrace > 0 {
		return st.AutoSelectGrace
	}
	return DefaultAutoSelectGrace
}

// OnSuspend stops camera, invalidates pending confirmations, closes drawer & stacked sheets,
// clears sensitive inputs and transient targets/actions, while preserving per-repo commit drafts.
func (st *UIState) OnSuspend() {
	st.suspended = true
	st.StopScanner()
	st.InvalidateConfirm()
	st.ClearToastTimer()
	st.ActiveToast.Set("")
	st.AskPassInput.Set("")
	st.PairURIInput.Set("")
	st.DrawerOpen.Set(false)
	st.CloseAllSheets()
	st.CapturedTarget = mobile.Target{}
	st.PendingTarget.Set(app.RepoKey{})
	st.pendingRepo = pendingRepoAction{}
	st.pendingClearHistoryFile = false
	st.lastDispatchedClear = clearFileDispatchKey{}
	// Keep repo-bound read-only pendingHistoryFilter intact across suspend so resume/reconnect
	// converges with HistorySearchInput; only reset its dispatch marker.
	st.lastDispatchedFilter = filterDispatchKey{}
}

// OnResume marks the UI foreground again after suspension and notifies Root to re-arm timers / flush read-only filters.
func (st *UIState) OnResume() {
	st.suspended = false
	st.resumeSeq.Set(st.resumeSeq.Peek() + 1)
}

func (st *UIState) prepareSheetOpen(kind SheetKind, target mobile.Target) {
	st.InvalidateConfirm()
	if kind != SheetPair {
		st.StopScanner()
	} else {
		st.scannerFailed = false
		st.PairURIInput.Set("")
	}
	if kind == SheetCommit {
		st.CommitAmend.Set(false)
		st.CommitPush.Set(false)
	}
	if kind == SheetCreateWorktree {
		st.ClearWTBranchRef()
	}
	st.CapturedTarget = target
	st.LocalError.Set("")
	st.Sheet.Set(kind)
	st.SheetGen.Set(st.SheetGen.Peek() + 1)
	st.SheetOpen.Set(true)
}

// OpenSheet resets the sheet stack to a single root sheet.
func (st *UIState) OpenSheet(kind SheetKind, target mobile.Target) {
	st.SheetStack = []SheetKind{kind}
	st.prepareSheetOpen(kind, target)
}

// OpenRecoverySheet initializes recovery selection and detail state before opening SheetErrorRecovery.
func (st *UIState) OpenRecoverySheet(state mobile.State) {
	var firstPrimary app.GitErrorActionKind
	expandDetail := false
	if state.ErrorDiagnosis != nil {
		expandDetail = state.ErrorDiagnosis.ExpandDetail
		for _, a := range state.ErrorDiagnosis.Actions {
			if a.Secondary || !mobileActionSupported(a.Kind) {
				continue
			}
			firstPrimary = a.Kind
			break
		}
	}
	st.RecoveryChoice.Set(firstPrimary)
	st.RecoveryDetailsOpen.Set(expandDetail)
	st.OpenSheet(SheetErrorRecovery, state.Target)
}

// PushSheet pushes a child sheet onto the stack so canceling returns cleanly to its parent.
func (st *UIState) PushSheet(kind SheetKind, target mobile.Target) {
	if len(st.SheetStack) == 0 || !st.SheetOpen.Peek() {
		st.OpenSheet(kind, target)
		return
	}
	st.SheetStack = append(st.SheetStack, kind)
	st.prepareSheetOpen(kind, target)
}

// PopSheet closes the top sheet and restores the previous parent sheet when stacked.
func (st *UIState) PopSheet() {
	st.StopScanner()
	st.InvalidateConfirm()
	cur := st.Sheet.Peek()
	if cur == SheetPair {
		st.PairURIInput.Set("")
	}
	if cur == SheetCommit {
		st.CommitAmend.Set(false)
		st.CommitPush.Set(false)
	}
	if cur == SheetPushConfirm {
		st.PushForce.Set(false)
	}
	if cur == SheetCreateWorktree {
		st.ClearWTBranchRef()
	}
	st.LocalError.Set("")
	if len(st.SheetStack) > 1 {
		st.SheetStack = st.SheetStack[:len(st.SheetStack)-1]
		prev := st.SheetStack[len(st.SheetStack)-1]
		st.Sheet.Set(prev)
		st.SheetGen.Set(st.SheetGen.Peek() + 1)
		st.SheetOpen.Set(true)
		return
	}
	st.SheetStack = nil
	st.SheetOpen.Set(false)
	st.Sheet.Set(SheetNone)
}

// CloseAllSheets dismisses the entire sheet stack cleanly.
func (st *UIState) CloseAllSheets() {
	st.StopScanner()
	st.InvalidateConfirm()
	st.PairURIInput.Set("")
	st.CommitAmend.Set(false)
	st.CommitPush.Set(false)
	st.PushForce.Set(false)
	st.ClearWTBranchRef()
	st.SheetStack = nil
	st.SheetOpen.Set(false)
	st.Sheet.Set(SheetNone)
	st.LocalError.Set("")
}

// ClearWTBranchRef clears any stored quick-select branch FullRef for SheetCreateWorktree.
func (st *UIState) ClearWTBranchRef() {
	st.WTBranchRef.Set("")
	st.wtBranchRefLabel = ""
}

// PreparePushSheet initializes transient Push sheet choices for the active worktree
// (or an explicit branch from Refs). PushAllTags is persisted; PushForce is always cleared.
func (st *UIState) PreparePushSheet(state mobile.State, preferredBranch string) {
	st.PushForce.Set(false)
	branches := mobilePushBranches(state)
	preferred := preferredBranch
	if preferred == "" && !state.Repo.Detached {
		preferred = state.Target.Branch
	}
	if br, ok := app.DefaultPushBranch(branches, preferred); ok {
		st.PushBranch.Set(app.PushLocalBranchName(br))
		if targets := app.PushTargetsForBranch(br, branches, "origin"); len(targets) > 0 {
			st.PushTargetKey.Set(targets[0].Key())
			return
		}
	} else {
		st.PushBranch.Set("")
	}
	st.PushTargetKey.Set("")
}

func mobilePushBranches(state mobile.State) []model.BranchInfo {
	if len(state.Branches) > 0 {
		return state.Branches
	}
	if state.Repo.Detached || state.Target.Branch == "" {
		return nil
	}
	b := model.BranchInfo{
		FullRef:   "refs/heads/" + state.Target.Branch,
		Name:      state.Target.Branch,
		IsCurrent: true,
		Upstream:  state.Upstream,
		Ahead:     state.Repo.Ahead,
		Behind:    state.Repo.Behind,
	}
	if state.Upstream != "" {
		b.UpstreamRef = "refs/remotes/" + state.Upstream
		return []model.BranchInfo{
			b,
			{FullRef: b.UpstreamRef, Name: state.Upstream, IsRemote: true},
		}
	}
	return []model.BranchInfo{b}
}

// CloseSheet dismisses all active sheets.
func (st *UIState) CloseSheet() {
	st.CloseAllSheets()
}

// BeginSelect initiates a user-triggered worktree/repo switch while hiding stale content until settled.
func (st *UIState) BeginSelect(key app.RepoKey, state mobile.State, act mobile.Actions) bool {
	return st.beginSelect(key, state, act, true)
}

func (st *UIState) beginSelect(key app.RepoKey, state mobile.State, act mobile.Actions, userInitiated bool) bool {
	if st.pendingRepo.kind != pendingRepoNone && st.pendingRepo.key != key {
		st.pendingRepo = pendingRepoAction{}
	}
	if key == state.Target.Key {
		st.PendingTarget.Set(app.RepoKey{})
		if userInitiated && key.Path != "" {
			st.userSelectedRepo = true
			st.explicitSelectKey = key
			st.persistLastRepoKey(key)
		}
		return true
	}
	if state.Busy != "" {
		st.ShowToast("Wait for the current operation to finish before switching repositories.")
		return false
	}
	if act.Select != nil {
		if err := act.Select(key); err != nil {
			st.PendingTarget.Set(app.RepoKey{})
			st.pendingRepo = pendingRepoAction{}
			st.ShowToast(err.Error())
			return false
		}
	}
	if userInitiated {
		st.userSelectedRepo = true
		st.explicitSelectKey = key
	}
	// Reset destructive/push commit toggles immediately when switching repositories.
	st.CommitAmend.Set(false)
	st.CommitPush.Set(false)
	st.pendingClearHistoryFile = false
	st.lastDispatchedClear = clearFileDispatchKey{}
	st.pendingHistoryFilter = nil
	st.pendingHistoryFilterRepo = app.RepoKey{}
	st.lastDispatchedFilter = filterDispatchKey{}
	st.PendingTarget.Set(key)
	return true
}

func (st *UIState) persistLastRepoKey(key app.RepoKey) {
	if key.HostID == "" || key.Path == "" {
		return
	}
	if st.LastRepoKey.Peek() != key {
		st.LastRepoKey.Set(key)
	}
	if st.OnSaveLastRepo != nil && st.lastSavedDiskRepo != key {
		if err := st.OnSaveLastRepo(key); err == nil {
			st.lastSavedDiskRepo = key
		}
	}
}

func targetHostOnline(s mobile.State) bool {
	return HostIsOnline(ActiveHost(s))
}

// QueueHistoryFilter records filter intent and dispatches FilterHistory only when target host is online & idle.
// Intent is retained until controller snapshot confirms state.HistoryFilter matches (handling offline reconnects).
func (st *UIState) QueueHistoryFilter(state mobile.State, act mobile.Actions, f mobile.HistoryFilter) {
	if state.Target.Key.Path == "" {
		return
	}
	st.GraphScroll.ScrollTo(0, 0)
	cp := f
	st.pendingHistoryFilter = &cp
	st.pendingHistoryFilterRepo = state.Target.Key
	st.lastDispatchedFilter = filterDispatchKey{}
	if !st.suspended && targetHostOnline(state) && !state.Loading && state.Busy == "" && act.FilterHistory != nil {
		st.lastDispatchedFilter = filterDispatchKey{
			Key:     state.Target.Key,
			Version: state.Target.Version,
			Filter:  f,
			Online:  true,
		}
		act.FilterHistory(state.Target, f)
	}
}

// TargetMismatch reports whether an in-flight repo selection disagrees with state.Target,
// so stale content and writes must be hidden/blocked until settled.
func (st *UIState) TargetMismatch(s mobile.State) (mismatched bool, switching bool, hostName string) {
	pending := st.PendingTarget.Get()
	if pending.Path != "" && pending != s.Target.Key {
		h := HostByID(s.Hosts, pending.HostID)
		return true, true, HostDisplayName(h)
	}
	return false, false, ""
}

func (st *UIState) RecordSubmittedCommit(target mobile.Target, msg string) {
	st.submittedCommitTarget = target
	st.submittedCommitMessage = strings.TrimSpace(msg)
	st.hasSubmittedCommit = true
}

func (st *UIState) SyncFromState(s mobile.State) {
	st.SyncAndRunPending(s, mobile.Actions{})
}

func (st *UIState) pruneSheetsForState(s mobile.State) {
	for st.SheetOpen.Peek() {
		switch st.Sheet.Peek() {
		case SheetNone, SheetHosts, SheetSettings, SheetPair:
			return
		case SheetHostDetail, SheetRemoveHostConfirm, SheetRepoActions:
			if st.SheetHostID == "" || HostByID(s.Hosts, st.SheetHostID) != nil {
				return
			}
			st.PopSheet()
		default:
			if s.Target.Key.Path != "" && (st.CapturedTarget.Key.HostID == "" || HostByID(s.Hosts, st.CapturedTarget.Key.HostID) != nil) {
				return
			}
			st.CloseAllSheets()
			return
		}
	}
}

func (st *UIState) SyncAndRunPending(s mobile.State, act mobile.Actions) {
	if st.persisted.Drafts == nil {
		st.persisted.Drafts = make(map[app.RepoKey]string)
	}

	// Prune host-scoped drawer filter, pending targets/actions, and stale sheets when a host disappears.
	if scope := st.HostScope.Peek(); scope != "" && HostByID(s.Hosts, scope) == nil {
		st.HostScope.Set("")
	}
	if pending := st.PendingTarget.Peek(); pending.HostID != "" && HostByID(s.Hosts, pending.HostID) == nil {
		st.PendingTarget.Set(app.RepoKey{})
	}
	if st.pendingRepo.kind != pendingRepoNone && HostByID(s.Hosts, st.pendingRepo.key.HostID) == nil {
		st.pendingRepo = pendingRepoAction{}
	}
	if st.SheetOpen.Peek() {
		st.pruneSheetsForState(s)
	}

	// Persist LastRepoKey ONLY on explicit user selection (NEVER overwrite saved key on auto fallback!).
	if s.Target.Key.Path != "" && st.explicitSelectKey == s.Target.Key {
		st.explicitSelectKey = app.RepoKey{}
		st.persistLastRepoKey(s.Target.Key)
	}

	// Auto-select persisted LastRepoKey (with bounded grace while saved host is connecting or
	// online with empty Repos pending scan) or fall back to first ONLINE host's repo on cold start.
	if s.Target.Key.Path == "" && !s.Loading && s.Busy == "" &&
		st.PendingTarget.Peek().Path == "" && !st.autoSelected && !st.userSelectedRepo &&
		act.Select != nil && len(s.Hosts) > 0 {
		saved := st.LastRepoKey.Peek()
		waited := st.autoSelectExpired.Peek()
		if !waited && !st.autoSelectWaitStart.IsZero() && st.nowTime().Sub(st.autoSelectWaitStart) >= st.autoSelectGrace() {
			waited = true
		}
		candidate, waiting := findAutoSelectRepo(s.Hosts, saved, waited)
		if waiting {
			if st.autoSelectWaitStart.IsZero() {
				st.autoSelectWaitStart = st.nowTime()
			}
			remaining := st.autoSelectGrace() - st.nowTime().Sub(st.autoSelectWaitStart)
			if remaining <= 0 {
				st.autoSelectExpired.Set(true)
				candidate, waiting = findAutoSelectRepo(s.Hosts, saved, true)
			} else if !st.suspended && st.scheduleAfter != nil && st.autoSelectTimerStop == nil {
				st.autoSelectTimerStop = st.scheduleAfter(remaining, func() {
					st.autoSelectTimerStop = nil
					st.autoSelectExpired.Set(true)
				})
			}
		}
		if !waiting && candidate.Path != "" {
			if st.autoSelectTimerStop != nil {
				st.autoSelectTimerStop()
				st.autoSelectTimerStop = nil
			}
			st.autoSelected = true
			st.Tab.Set(TabHistory)
			if !st.beginSelect(candidate, s, act, false) {
				st.autoSelected = false
			}
		}
	}

	// Clear commit draft ONLY when a new commit succeeded AND the draft still matches
	// the submitted message (never wiping a different worktree's or newly-edited draft).
	if s.Committed != nil && (st.LastCommitted == nil || *st.LastCommitted != *s.Committed) {
		cp := *s.Committed
		st.LastCommitted = &cp

		curDraft := st.persisted.Drafts[cp.Key]
		if st.persisted.DraftKey == cp.Key {
			curDraft = st.DraftText.Peek()
		}
		shouldClearDraft := true
		if st.hasSubmittedCommit {
			if st.submittedCommitTarget != cp || strings.TrimSpace(curDraft) != st.submittedCommitMessage {
				shouldClearDraft = false
			}
		}
		if shouldClearDraft {
			delete(st.persisted.Drafts, cp.Key)
			if st.persisted.DraftKey == cp.Key {
				st.DraftText.Set("")
			}
		}
		if st.hasSubmittedCommit && st.submittedCommitTarget == cp {
			st.hasSubmittedCommit = false
			st.submittedCommitMessage = ""
		}
		if st.Sheet.Peek() == SheetCommit && st.CapturedTarget == cp {
			st.CommitPush.Set(false)
			st.CommitAmend.Set(false)
			st.CloseAllSheets()
		} else if cp.Key == s.Target.Key {
			st.CommitPush.Set(false)
			st.CommitAmend.Set(false)
		}
	}
	if st.hasSubmittedCommit && s.Busy == "" && s.Error != "" {
		st.hasSubmittedCommit = false
		st.submittedCommitMessage = ""
	}

	// Bind CommitAmend & CommitPush strictly to (Key, Branch, Head): reset both whenever ANY changes.
	curScope := commitScope{Key: s.Target.Key, Branch: s.Target.Branch, Head: s.Target.Head}
	if curScope != st.lastCommitScope {
		prevScope := st.lastCommitScope
		st.lastCommitScope = curScope
		if prevScope.Key.Path != "" || prevScope.Branch != "" || prevScope.Head != "" {
			if st.CommitAmend.Peek() {
				st.CommitAmend.Set(false)
			}
			if st.CommitPush.Peek() {
				st.CommitPush.Set(false)
			}
		}
	}
	// Only re-evaluate CanAmend/CanPush on stable (idle, non-loading) snapshots so transient Busy
	// never clears CommitAmend and resurrects CommitPush across hook failures.
	if s.Busy == "" && !s.Loading {
		if !s.CanAmend && st.CommitAmend.Peek() {
			st.CommitAmend.Set(false)
		}
		if !s.CanPush && st.CommitPush.Peek() {
			st.CommitPush.Set(false)
		}
	}

	// Target switched: invalidate biometric confirms, reset per-repo scrolls & filters, switch isolated draft.
	if s.Target.Key != st.LastTargetKey {
		prev := st.LastTargetKey
		st.LastTargetKey = s.Target.Key
		if prev.Path != "" {
			st.InvalidateConfirm()
			st.ChangesScroll.ScrollTo(0, 0)
			st.GraphScroll.ScrollTo(0, 0)
			st.RefsScroll.ScrollTo(0, 0)
			st.HistorySearchInput.Set("")
			st.lastHistoryFilter = mobile.HistoryFilter{}
			st.pendingHistoryFilter = nil
			st.pendingHistoryFilterRepo = app.RepoKey{}
			st.lastDispatchedFilter = filterDispatchKey{}
			st.pendingClearHistoryFile = false
			st.lastDispatchedClear = clearFileDispatchKey{}
			st.SelectedRefKind.Set("")
			st.SelectedRefID.Set("")
		}
	}

	// Keep draft isolated per worktree.
	if s.Target.Key != st.persisted.DraftKey {
		if st.persisted.DraftKey.Path != "" {
			st.persisted.Drafts[st.persisted.DraftKey] = st.DraftText.Peek()
		}
		st.persisted.DraftKey = s.Target.Key
		st.DraftText.Set(st.persisted.Drafts[s.Target.Key])
	}

	// Auto-prefill verified HeadMessage when Amend is active and draft is still blank (e.g. after Retry).
	if st.CommitAmend.Peek() && s.CanAmend && strings.TrimSpace(st.DraftText.Peek()) == "" && strings.TrimSpace(s.HeadMessage) != "" {
		st.SaveDraft(s.Target.Key, strings.TrimSpace(s.HeadMessage))
	}

	// Clear pending target once settled OR when controller reports an error (e.g. rejected/prunable Select).
	if pending := st.PendingTarget.Peek(); pending.Path != "" {
		if s.Target.Key == pending && !s.Loading {
			st.PendingTarget.Set(app.RepoKey{})
		} else if s.Error != "" {
			st.PendingTarget.Set(app.RepoKey{})
		}
	}

	// Reset GraphScroll when backend HistoryFilter changes; retain pending filter until confirmed
	// and dispatch ONLY when target host is online & idle (retries cleanly on reconnect at same HEAD).
	if s.HistoryFilter != st.lastHistoryFilter {
		st.lastHistoryFilter = s.HistoryFilter
		st.GraphScroll.ScrollTo(0, 0)
	}
	online := targetHostOnline(s)
	if st.pendingHistoryFilter != nil {
		want := *st.pendingHistoryFilter
		switch {
		case st.pendingHistoryFilterRepo != s.Target.Key:
			st.pendingHistoryFilter = nil
			st.pendingHistoryFilterRepo = app.RepoKey{}
			st.lastDispatchedFilter = filterDispatchKey{}
		case s.HistoryFilter == want:
			st.pendingHistoryFilter = nil
			st.pendingHistoryFilterRepo = app.RepoKey{}
			st.lastDispatchedFilter = filterDispatchKey{}
		case st.suspended || !online:
			st.lastDispatchedFilter = filterDispatchKey{}
		case !s.Loading && s.Busy == "" && s.Target.Key.Path != "" && act.FilterHistory != nil:
			attempt := filterDispatchKey{Key: s.Target.Key, Version: s.Target.Version, Filter: want, Online: true}
			if attempt != st.lastDispatchedFilter {
				st.lastDispatchedFilter = attempt
				act.FilterHistory(s.Target, want)
			}
		}
	}

	// Keep clearing history commit file active whenever TabChanges is active with File.Commit != "";
	// dispatch only when target host is online & idle so offline -> reconnect converges cleanly.
	if st.Tab.Peek() == TabChanges && s.File.Commit != "" {
		st.pendingClearHistoryFile = true
	}
	if st.pendingClearHistoryFile {
		switch {
		case s.File.Commit == "" || st.Tab.Peek() != TabChanges:
			st.pendingClearHistoryFile = false
			st.lastDispatchedClear = clearFileDispatchKey{}
		case !online:
			st.lastDispatchedClear = clearFileDispatchKey{}
		case !s.Loading && s.Busy == "" && s.Target.Key.Path != "" && act.ShowFile != nil:
			attempt := clearFileDispatchKey{Key: s.Target.Key, Version: s.Target.Version, Commit: s.File.Commit, Online: true}
			if attempt != st.lastDispatchedClear {
				st.lastDispatchedClear = attempt
				act.ShowFile(s.Target, mobile.File{}, mobile.Options{})
			}
		}
	}

	// Reset per-file ephemeral view state when switching files.
	diffKey := s.Target.Key.String() + "|" + s.File.Path + "|" + s.File.Commit
	if s.File.Staged {
		diffKey += "|S"
	}
	if diffKey != st.LastDiffKey {
		prevFilePath := ""
		if parts := strings.SplitN(st.LastDiffKey, "|", 4); len(parts) >= 2 {
			prevFilePath = parts[1]
		}
		st.LastDiffKey = diffKey
		st.GapExpansions.Set(map[int]app.GapExpansion{})
		st.MovesOpen.Set(false)
		st.ImageZoom.Set(mobileui.Zoom{Scale: 1})
		if prevFilePath != s.File.Path {
			st.TableSheet.Set("")
			if st.ImageMode.Peek() == 2 {
				st.ImageMode.Set(0)
			}
		}
		st.DiffScroll.ScrollTo(0, 0)
		if s.File.Path == "" {
			st.FocusDiff.Set(false)
		}
	}

	// Prompt lifecycle: clear credential immediately when prompt disappears or changes ID.
	if s.Prompt == nil {
		if st.ActivePromptID.Peek() != 0 || st.LastPromptID != 0 || st.AskPassInput.Peek() != "" {
			st.LastPromptID = 0
			st.ActivePromptID.Set(0)
			st.AskPassInput.Set("")
		}
	} else if s.Prompt.ID != st.LastPromptID {
		st.LastPromptID = s.Prompt.ID
		st.AskPassInput.Set("")
		st.ActivePromptID.Set(s.Prompt.ID)
	}

	// Invitation lifecycle: mutually exclusive with SheetPair & camera; clear inputs when gone.
	if s.Invitation == nil {
		if st.ActiveInvitationID.Peek() != 0 || st.LastInvitationID != 0 {
			st.LastInvitationID = 0
			st.ActiveInvitationID.Set(0)
			st.HostNameInput.Set("")
			st.HostRootsInput.Set("")
		}
	} else {
		st.StopScanner()
		st.PairURIInput.Set("")
		if st.Sheet.Peek() == SheetPair && st.SheetOpen.Peek() {
			st.PopSheet()
		}
		if s.Invitation.ID != st.LastInvitationID {
			st.LastInvitationID = s.Invitation.ID
			st.HostNameInput.Set("")
			st.HostRootsInput.Set("")
			st.ActiveInvitationID.Set(s.Invitation.ID)
		}
	}

	st.HasTarget.Set(s.Target.Key.Path != "")
	st.HasOpenFile.Set(s.File.Path != "")
	st.HasCommitDetail.Set(s.Commit != nil)
	st.HasLoadingCommit.Set(s.LoadingCommitSHA != "")
	st.HasHistoryFile.Set(s.File.Commit != "" && s.File.Path != "")

	// Surface each new controller Notice once as a short-lived toast;
	// ordinary snapshot refreshes carrying the same Notice never re-show it.
	if s.Notice == "" {
		st.lastShownNotice = ""
	} else if s.Notice != st.lastShownNotice {
		st.lastShownNotice = s.Notice
		st.ShowToast(s.Notice)
	}

	// Auto-open SheetErrorRecovery once for each foreground Tier 3 error when no modal/prompt holds focus.
	if s.Error == "" || s.ErrorDiagnosis == nil {
		st.lastAutoOpenedErrKey = ""
		if st.SheetOpen.Peek() && st.Sheet.Peek() == SheetErrorRecovery {
			st.CloseAllSheets()
		}
	} else if s.Busy == "" {
		errKey := s.Target.Key.HostID + "\x00" + s.Target.Key.Path + "\x00" + s.Error
		if errKey != st.lastAutoOpenedErrKey {
			st.lastAutoOpenedErrKey = errKey
			if s.ErrorDiagnosis.Presentation == app.ErrorPresentationDialog &&
				!st.SheetOpen.Peek() &&
				s.Prompt == nil &&
				s.Invitation == nil {
				st.OpenRecoverySheet(s)
			}
		}
	}

	if !s.Loading && st.Refreshing.Peek() {
		st.Refreshing.Set(false)
	}

	// Execute or cancel queued cross-repo action once target B settles.
	if st.pendingRepo.kind != pendingRepoNone {
		req := st.pendingRepo
		targetHost := HostByID(s.Hosts, req.key.HostID)
		switch {
		case !HostIsOnline(targetHost):
			st.pendingRepo = pendingRepoAction{}
			st.LocalToast.Set("Host offline. Pending action canceled.")
		case !s.Loading && s.Error != "" && s.Target.Key != req.key:
			st.pendingRepo = pendingRepoAction{}
		case s.Target.Key == req.key && !s.Loading:
			st.pendingRepo = pendingRepoAction{}
			switch req.kind {
			case pendingRepoFetch:
				if s.CanWrite && s.Busy == "" && act.Fetch != nil {
					act.Fetch(s.Target)
				} else {
					st.LocalToast.Set("Fetch is unavailable right now.")
				}
			case pendingRepoPullFF:
				if s.CanWrite && s.Busy == "" && s.Repo.Behind > 0 && len(s.Changes) == 0 && s.Repo.Ahead == 0 {
					st.SheetPullStrategy = model.PullFFOnly
					st.OpenSheet(SheetPullConfirm, s.Target)
				} else {
					st.LocalToast.Set("This repository can't fast-forward.")
				}
			case pendingRepoRefs:
				st.Tab.Set(TabRefs)
			}
		}
	}
}

func findAutoSelectRepo(hosts []runtime.HostSnapshot, last app.RepoKey, waited bool) (candidate app.RepoKey, waiting bool) {
	if last.HostID != "" && last.Path != "" {
		if h := HostByID(hosts, last.HostID); h != nil {
			if HostIsOnline(h) {
				for _, r := range h.Repos {
					if r.Path == last.Path {
						return last, false
					}
					for _, wt := range r.Worktrees {
						if wt.Path == last.Path && !wt.IsPrunable {
							return last, false
						}
					}
				}
				// Saved host just came online and scanRemoteHost hasn't populated Repos yet: wait within grace!
				if len(h.Repos) == 0 && h.LastError == "" && !waited {
					return app.RepoKey{}, true
				}
			} else if (h.Status == app.HostConnecting || h.Status == app.HostBootstrapping) && h.LastError == "" && !waited {
				// Initial connection still in flight (not yet failed/reconnecting): wait within grace!
				return app.RepoKey{}, true
			}
			// Otherwise (HostOffline / HostError / HostReconnecting / LastError != "" / scanned without match / grace expired):
			// fall through immediately to online fallback (never accept offline cached repo!).
		} else if parentID, _, isRelay := runtime.ParseRelayHostID(last.HostID); isRelay && !waited {
			// Relayed hosts appear only after their parent Peer completes Hello; wait within grace while parent connects.
			if parent := HostByID(hosts, parentID); parent != nil &&
				(parent.Status == app.HostConnecting || parent.Status == app.HostBootstrapping) &&
				parent.LastError == "" {
				return app.RepoKey{}, true
			}
		}
	}
	// Fallback strictly prefers ONLINE hosts' repos (never offline cached repos).
	for i := range hosts {
		h := &hosts[i]
		if HostIsOnline(h) && len(h.Repos) > 0 {
			return app.RepoKey{HostID: h.Meta.ID, Path: h.Repos[0].Path}, false
		}
	}
	return app.RepoKey{}, false
}

func (st *UIState) SaveDraft(key app.RepoKey, text string) {
	if st.persisted.Drafts == nil {
		st.persisted.Drafts = make(map[app.RepoKey]string)
	}
	st.persisted.DraftKey = key
	st.persisted.Drafts[key] = text
	if st.DraftText.Peek() != text {
		st.DraftText.Set(text)
	}
}

func (st *UIState) DraftFor(key app.RepoKey) string {
	if key == st.persisted.DraftKey {
		return st.DraftText.Get()
	}
	return st.persisted.Drafts[key]
}

// Adaptive layout math (strictly width-driven, zero device hardcoding).

func IsUnfolded(windowWidth float32) bool {
	return windowWidth >= UnfoldedBreakpoint
}

func ConstrainMasterWidth(preferred, windowWidth float32) float32 {
	if preferred <= 0 {
		preferred = DefaultMasterWidth
	}
	if windowWidth < WideMasterBreakpoint {
		return MinMasterWidth
	}
	maxAllowed := min(MaxMasterWidth, windowWidth-RailWidth-SplitterVisualWidth-MinDetailWidth)
	if maxAllowed < MinMasterWidth {
		return MinMasterWidth
	}
	return max(MinMasterWidth, min(preferred, maxAllowed))
}

func DiffCanvasWidth(windowWidth, masterWidth float32, unfolded, focus bool) float32 {
	if !unfolded {
		return windowWidth
	}
	if focus {
		return max(0, windowWidth-RailWidth)
	}
	return max(0, windowWidth-RailWidth-masterWidth-SplitterVisualWidth)
}

func CanSideBySide(canvasWidth float32) bool {
	return canvasWidth >= SideBySideMinCanvas
}

// HostColor returns a deterministic accent dot color for a host ID.
func HostColor(p theme.Palette, hostID string) s.Color {
	if hostID == "" {
		return p.HostRemote
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(hostID))
	return p.GraphLanes[int(h.Sum32())%len(p.GraphLanes)]
}

// Domain snapshot helpers.

func HostByID(hosts []runtime.HostSnapshot, id string) *runtime.HostSnapshot {
	for i := range hosts {
		if hosts[i].Meta.ID == id {
			return &hosts[i]
		}
	}
	return nil
}

func HostDisplayName(h *runtime.HostSnapshot) string {
	if h == nil {
		return "All Hosts"
	}
	if h.Meta.Name != "" {
		return h.Meta.Name
	}
	if h.Config.Name != "" {
		return h.Config.Name
	}
	if h.Meta.Address != "" {
		return h.Meta.Address
	}
	return h.Meta.ID
}

func HostStatusLabel(h *runtime.HostSnapshot) string {
	if h == nil {
		return ""
	}
	switch h.Status {
	case app.HostOnline:
		return "Online"
	case app.HostConnecting:
		return "Connecting…"
	case app.HostBootstrapping:
		return "Starting…"
	case app.HostReconnecting:
		if h.RetryInSec > 0 {
			return fmt.Sprintf("Retry in %ds", h.RetryInSec)
		}
		return "Reconnecting…"
	case app.HostError:
		return "Error"
	default:
		return "Offline"
	}
}

func HostIsOnline(h *runtime.HostSnapshot) bool {
	return h != nil && h.Status == app.HostOnline
}

// ActiveHost returns the host that owns state.Target, or nil when no target is selected.
func ActiveHost(s mobile.State) *runtime.HostSnapshot {
	if s.Target.Key.HostID != "" {
		return HostByID(s.Hosts, s.Target.Key.HostID)
	}
	return nil
}

func IsUntrackedChange(c mobile.Change) bool {
	return c.Unstaged != nil && (c.Unstaged.Status == "?" || c.Unstaged.Status == "??")
}

func isConflictedChangeItem(c mobile.Change) bool {
	return c.Unstaged != nil && (c.Unstaged.ConflictCode != "" || strings.Contains(c.Unstaged.Status, "U") || c.Unstaged.Status == "AA" || c.Unstaged.Status == "DD")
}

func IsConflictedChange(s mobile.State, filePath string) bool {
	if filePath == "" {
		return false
	}
	if c, _, ok := ChangeByPath(s.Changes, filePath); ok {
		return isConflictedChangeItem(c)
	}
	return slices.Contains(s.Operation.ConflictFiles, filePath)
}

// SplitDesktopChangesWithConflicts partitions changes in O(n) into Conflicts, non-conflicted Unstaged, and Staged.
func SplitDesktopChangesWithConflicts(state mobile.State) (conflicts, unstaged, staged []mobile.Change) {
	for _, c := range state.Changes {
		if isConflictedChangeItem(c) {
			conflicts = append(conflicts, c)
			continue
		}
		if c.Unstaged != nil {
			unstaged = append(unstaged, c)
		}
		if c.Staged != nil {
			staged = append(staged, c)
		}
	}
	return
}

func amendDisabledReason(s mobile.State) string {
	switch {
	case s.Operation.InProgress || s.Operation.HasConflicts:
		return "Finish the merge or rebase before amending."
	case s.Repo.Behind > 0:
		return "Pull remote changes before amending."
	case s.Repo.Detached || s.Target.Branch == "":
		return "Can't amend with a detached HEAD."
	default:
		return "No unpushed commits to amend."
	}
}

func commitSubmitLabel(hostName, branch string, amend, pushOn, isNewBranch bool, ahead int) string {
	br := strings.TrimSpace(branch)
	if br == "" {
		br = "HEAD"
	}
	switch {
	case pushOn && isNewBranch:
		return fmt.Sprintf("Commit & Publish on %s · origin/%s (full history)", hostName, br)
	case pushOn:
		return fmt.Sprintf("Commit & Push on %s · origin/%s (↑%d)", hostName, br, ahead+1)
	case amend:
		return fmt.Sprintf("Amend %s · %s", br, hostName)
	default:
		return fmt.Sprintf("Commit %s · %s", br, hostName)
	}
}

func ChangeStats(c mobile.Change) (adds, dels int, isBinary bool) {
	if c.Staged != nil {
		adds += c.Staged.Additions
		dels += c.Staged.Deletions
		isBinary = isBinary || c.Staged.IsBinary
	}
	if c.Unstaged != nil {
		adds += c.Unstaged.Additions
		dels += c.Unstaged.Deletions
		isBinary = isBinary || c.Unstaged.IsBinary
	}
	return adds, dels, isBinary
}

func ChangeByPath(changes []mobile.Change, p string) (mobile.Change, int, bool) {
	for i, c := range changes {
		if c.Path == p {
			return c, i, true
		}
	}
	return mobile.Change{}, -1, false
}

// SplitDesktopChanges returns files in Desktop section order:
// unstaged (all files with Unstaged != nil, including partial) and staged (all files with Staged != nil, including partial).
func SplitDesktopChanges(changes []mobile.Change) (unstaged, staged []mobile.Change) {
	for _, c := range changes {
		if c.Unstaged != nil {
			unstaged = append(unstaged, c)
		}
		if c.Staged != nil {
			staged = append(staged, c)
		}
	}
	return
}

// OrderedChanges returns unique changes in visual Changes list order:
// unstaged/partial files first, followed by staged-only files.
func OrderedChanges(changes []mobile.Change) []mobile.Change {
	out := make([]mobile.Change, 0, len(changes))
	for _, c := range changes {
		if c.Unstaged != nil {
			out = append(out, c)
		}
	}
	for _, c := range changes {
		if c.Unstaged == nil && c.Staged != nil {
			out = append(out, c)
		}
	}
	return out
}

func CountStagedFiles(changes []mobile.Change) int {
	n := 0
	for _, c := range changes {
		if c.Staged != nil {
			n++
		}
	}
	return n
}

func CountUnstagedFiles(changes []mobile.Change) int {
	n := 0
	for _, c := range changes {
		if c.Unstaged != nil {
			n++
		}
	}
	return n
}

func CountUnstagedHunks(changes []mobile.Change) (total int, known bool) {
	hasUnknown := false
	for _, c := range changes {
		if c.Unstaged == nil {
			continue
		}
		if c.UnstagedHunks < 0 {
			hasUnknown = true
			continue
		}
		total += c.UnstagedHunks
	}
	return total, !hasUnknown
}

func CanDiscardChange(s mobile.State, c mobile.Change) (ok bool, reason string) {
	if !s.CanWrite {
		return false, "This host is offline or read-only."
	}
	if s.Busy != "" {
		return false, "Wait for the current operation to finish."
	}
	if c.Unstaged == nil {
		return false, "All changes are staged. Nothing to discard."
	}
	switch c.Unstaged.Status {
	case "M", "D", "?", "??":
		return true, ""
	default:
		return false, "Can't discard this file in its current state."
	}
}

func FileBaseAndDir(p string) (base, dir string) {
	clean := path.Clean(strings.ReplaceAll(p, "\\", "/"))
	base = path.Base(clean)
	d := path.Dir(clean)
	if d == "." || d == "/" {
		dir = "Repository root"
	} else {
		dir = d
	}
	return base, dir
}

func ShortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func FormatBytes(n int64) string {
	if n < 0 {
		return "-" + FormatBytes(-n)
	}
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

func RelativeTimeZH(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 48*time.Hour:
		return "yesterday"
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.Format("01-02")
	}
}

func FormatFingerprint(fp string) string {
	s := strings.TrimSpace(fp)
	if len(s) >= 7 && strings.EqualFold(s[:7], "sha256:") {
		s = s[7:]
	}
	clean := strings.ToUpper(strings.ReplaceAll(s, ":", ""))
	clean = strings.ReplaceAll(clean, " ", "")
	if len(clean) <= 4 {
		return clean
	}
	var parts []string
	for i := 0; i < len(clean); i += 4 {
		end := min(i+4, len(clean))
		parts = append(parts, clean[i:end])
	}
	return strings.Join(parts, " · ")
}

func DirtyCount(r model.RepoSummary) int {
	return r.StagedCount + r.UnstagedCount + r.UntrackedCount
}
