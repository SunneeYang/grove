package views

import (
	"fmt"
	"path"
	"strings"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/mobile"
	"grove/internal/remote/runtime"

	"github.com/egoist/mygo/ui"
	mobileui "github.com/egoist/mygo/ui/mobile"
)

const (
	UnfoldedBreakpoint   float32 = 600
	WideMasterBreakpoint float32 = 683
	RailWidth            float32 = 52
	DefaultMasterWidth   float32 = 260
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
)

type Tab int

const (
	TabRepos Tab = iota
	TabChanges
	TabHistory
	TabHosts
)

type SheetKind int

const (
	SheetNone SheetKind = iota
	SheetHostSwitch
	SheetHostDetail
	SheetBranches
	SheetCreateBranch
	SheetCreateWorktree
	SheetCommit
	SheetSync
	SheetFileMenu
	SheetDiscardConfirm
	SheetPushConfirm
	SheetPullConfirm
	SheetRemoveWorktreeConfirm
	SheetDeleteBranchConfirm
	SheetRemoveHostConfirm
	SheetPair
	SheetTableOptions
	SheetRepoActions
)

type pendingRepoActionKind int

const (
	pendingRepoNone pendingRepoActionKind = iota
	pendingRepoFetch
	pendingRepoPullFF
	pendingRepoBranches
)

type pendingRepoAction struct {
	kind pendingRepoActionKind
	key  app.RepoKey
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
// It contains ONLY non-sensitive navigation, display preferences, and commit drafts.
// Credentials (AskPass), pairing invites/secrets, host names/roots, prompt/invitation IDs,
// open confirmation sheets, biometric nonces, and captured write targets are NEVER reachable here.
type RestorableState struct {
	Dark               *ui.Signal[bool]
	Tab                *ui.Signal[Tab]
	HostScope          *ui.Signal[string] // "" = all hosts
	RepoFilter         *ui.Signal[int]    // 0=all, 1=dirty, 2=worktrees
	CollapsedHosts     *ui.Signal[map[string]bool]
	SelectedHostID     *ui.Signal[string]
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
}

// UIState holds view/navigation/draft state (referencing RestorableState's signals)
// plus strictly transient in-memory-only interaction, security, and confirmation state.
type UIState struct {
	persisted *RestorableState

	// Safe persisted signals (aliased directly to persisted.* so zero sync drift)
	Dark               *ui.Signal[bool]
	Tab                *ui.Signal[Tab]
	HostScope          *ui.Signal[string]
	RepoFilter         *ui.Signal[int]
	CollapsedHosts     *ui.Signal[map[string]bool]
	SelectedHostID     *ui.Signal[string]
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

	// Transient layout & diff view state (NOT persisted)
	RepoSearchOpen      *ui.Signal[bool]
	RepoSearch          *ui.Signal[string]
	MasterWidth         *ui.Signal[float32]
	DraggingSplit       *ui.Signal[bool]
	dragStartX          float32
	dragStartW          float32
	dragRawW            float32
	dragCrossedCollapse bool
	MovesOpen           *ui.Signal[bool]
	ImageZoom           *ui.Signal[mobileui.Zoom]
	GapExpansions       *ui.Signal[map[int]app.GapExpansion]
	LastDiffKey         string
	LastTargetKey       app.RepoKey
	LastCommitted       *mobile.Target

	// Scroll states preserved across Compact <-> Unfolded switches (NOT persisted)
	ReposScroll   *ui.ScrollState
	ChangesScroll *ui.ScrollState
	GraphScroll   *ui.ScrollState
	DiffScroll    *ui.ScrollState

	// Pending selection & cross-repo action coordination (NOT persisted)
	PendingTarget          *ui.Signal[app.RepoKey]
	pendingRepo            pendingRepoAction
	historyDetailPending   bool
	pendingExitHistoryKey  app.RepoKey
	lastExitHistoryVersion uint64

	// Submitted commit tracking to protect against stale/late completion wiping newer drafts
	submittedCommitTarget  mobile.Target
	submittedCommitMessage string
	hasSubmittedCommit     bool

	// Transient sheets, inputs, sensitive fields & confirmation tokens (NEVER persisted)
	Sheet              *ui.Signal[SheetKind]
	SheetOpen          *ui.Signal[bool]
	SheetGen           *ui.Signal[uint64]
	CapturedTarget     mobile.Target
	SheetHostID        string
	SheetRepoKey       app.RepoKey
	SheetFilePath      string
	SheetBranchName    string
	SheetWorktreePath  string
	PairURIInput       *ui.Signal[string]
	HostNameInput      *ui.Signal[string]
	HostRootsInput     *ui.Signal[string]
	BranchNameInput    *ui.Signal[string]
	WTBranchInput      *ui.Signal[string]
	WTPathInput        *ui.Signal[string]
	WTNewBranch        *ui.Signal[bool]
	CommitAmend        *ui.Signal[bool]
	CommitPush         *ui.Signal[bool]
	AskPassInput       *ui.Signal[string]
	ActivePromptID     *ui.Signal[uint64]
	ActiveInvitationID *ui.Signal[uint64]
	HasOpenFile        *ui.Signal[bool]
	HasCommitDetail    *ui.Signal[bool]
	HasHistoryFile     *ui.Signal[bool]
	LastPromptID       uint64
	LastInvitationID   uint64
	LocalToast         *ui.Signal[string]
	ActiveToast        *ui.Signal[string]
	LocalError         *ui.Signal[string]
	Refreshing         *ui.Signal[bool]
	toastSeq           uint64
	lastShownNotice    string
	toastTimerStop     func()
	scheduleAfter      func(time.Duration, func()) func()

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
		Tab:                ui.NewSignal(TabRepos),
		HostScope:          ui.NewSignal(""),
		RepoFilter:         ui.NewSignal(0),
		CollapsedHosts:     ui.NewSignalFunc(map[string]bool{}, nil),
		SelectedHostID:     ui.NewSignal(""),
		PreferredMaster:    ui.NewSignal(DefaultMasterWidth),
		FocusDiff:          ui.NewSignal(false),
		Drafts:             make(map[app.RepoKey]string),
		DraftText:          ui.NewSignal(""),
		SplitMode:          ui.NewSignal(false),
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
	}
	return &UIState{
		persisted:          persisted,
		Dark:               persisted.Dark,
		Tab:                persisted.Tab,
		HostScope:          persisted.HostScope,
		RepoFilter:         persisted.RepoFilter,
		CollapsedHosts:     persisted.CollapsedHosts,
		SelectedHostID:     persisted.SelectedHostID,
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

		RepoSearchOpen:     ui.NewSignal(false),
		RepoSearch:         ui.NewSignal(""),
		MasterWidth:        ui.NewSignal(DefaultMasterWidth),
		DraggingSplit:      ui.NewSignal(false),
		MovesOpen:          ui.NewSignal(false),
		ImageZoom:          ui.NewSignal(mobileui.Zoom{Scale: 1}),
		GapExpansions:      ui.NewSignalFunc(map[int]app.GapExpansion{}, nil),
		ReposScroll:        ui.NewScrollState(),
		ChangesScroll:      ui.NewScrollState(),
		GraphScroll:        ui.NewScrollState(),
		DiffScroll:         ui.NewScrollState(),
		PendingTarget:      ui.NewSignal(app.RepoKey{}),
		Sheet:              ui.NewSignal(SheetNone),
		SheetOpen:          ui.NewSignal(false),
		SheetGen:           ui.NewSignal(uint64(0)),
		PairURIInput:       ui.NewSignal(""),
		HostNameInput:      ui.NewSignal(""),
		HostRootsInput:     ui.NewSignal(""),
		BranchNameInput:    ui.NewSignal(""),
		WTBranchInput:      ui.NewSignal(""),
		WTPathInput:        ui.NewSignal(""),
		WTNewBranch:        ui.NewSignal(true),
		CommitAmend:        ui.NewSignal(false),
		CommitPush:         ui.NewSignal(false),
		AskPassInput:       ui.NewSignal(""),
		ActivePromptID:     ui.NewSignal(uint64(0)),
		ActiveInvitationID: ui.NewSignal(uint64(0)),
		HasOpenFile:        ui.NewSignal(false),
		HasCommitDetail:    ui.NewSignal(false),
		HasHistoryFile:     ui.NewSignal(false),
		LocalToast:         ui.NewSignal(""),
		ActiveToast:        ui.NewSignal(""),
		LocalError:         ui.NewSignal(""),
		Refreshing:         ui.NewSignal(false),
		ConfirmPending:     ui.NewSignal(false),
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

// ClearToastTimer cancels any active toast auto-dismiss timer on unmount or suspend.
func (st *UIState) ClearToastTimer() {
	if st.toastTimerStop != nil {
		st.toastTimerStop()
		st.toastTimerStop = nil
	}
}

// OnSuspend stops camera, invalidates pending confirmations, and clears sensitive transient inputs.
func (st *UIState) OnSuspend() {
	st.suspended = true
	st.StopScanner()
	st.InvalidateConfirm()
	st.ClearToastTimer()
	st.ActiveToast.Set("")
	st.AskPassInput.Set("")
	st.PairURIInput.Set("")
	if st.Sheet.Peek() == SheetPair {
		st.CloseSheet()
	}
}

// OnResume marks the UI foreground again after suspension.
func (st *UIState) OnResume() {
	st.suspended = false
}

func (st *UIState) OpenSheet(kind SheetKind, target mobile.Target) {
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
	st.CapturedTarget = target
	st.LocalError.Set("")
	st.Sheet.Set(kind)
	st.SheetGen.Set(st.SheetGen.Peek() + 1)
	st.SheetOpen.Set(true)
}

func (st *UIState) CloseSheet() {
	st.StopScanner()
	st.InvalidateConfirm()
	if st.Sheet.Peek() == SheetPair {
		st.PairURIInput.Set("")
	}
	if st.Sheet.Peek() == SheetCommit {
		st.CommitAmend.Set(false)
		st.CommitPush.Set(false)
	}
	st.SheetOpen.Set(false)
	st.Sheet.Set(SheetNone)
	st.LocalError.Set("")
}

// LeaveHistory clears active or in-flight History detail when navigating away from TabHistory.
// It records a RepoKey-scoped exit intent so that if an async Detail snapshot arrives after the
// user already switched tabs (stale Target rejection on first attempt), SyncAndRunPending
// compensates with the fresh readable snapshot without loosening Target version checks.
func (st *UIState) LeaveHistory(prevTab Tab, state mobile.State, act mobile.Actions) {
	needClear := prevTab == TabHistory ||
		state.Commit != nil ||
		state.File.Commit != "" ||
		state.LoadingHistory ||
		st.historyDetailPending
	if !needClear || state.Target.Key.Path == "" {
		return
	}
	st.historyDetailPending = false
	st.pendingExitHistoryKey = state.Target.Key
	st.lastExitHistoryVersion = 0
	if act.Detail != nil && !state.Loading && state.Busy == "" {
		st.lastExitHistoryVersion = state.Target.Version
		act.Detail(state.Target, "")
	}
}

// CancelHistoryExit clears any pending history-exit intent (e.g. re-entering History or switching repos).
func (st *UIState) CancelHistoryExit() {
	st.pendingExitHistoryKey = app.RepoKey{}
	st.lastExitHistoryVersion = 0
}

// BeginSelect initiates a worktree/repo switch while hiding stale content until settled.
func (st *UIState) BeginSelect(key app.RepoKey, state mobile.State, act mobile.Actions) bool {
	if st.pendingRepo.kind != pendingRepoNone && st.pendingRepo.key != key {
		st.pendingRepo = pendingRepoAction{}
	}
	if key == state.Target.Key {
		st.PendingTarget.Set(app.RepoKey{})
		// Re-selecting the same repo from Repos (e.g. entering Changes) must clear any stale History detail.
		st.LeaveHistory(st.Tab.Peek(), state, act)
		return true
	}
	st.historyDetailPending = false
	st.CancelHistoryExit()
	if state.Busy != "" {
		st.LocalToast.Set("正在执行其他操作，请稍后再切换仓库")
		return false
	}
	st.PendingTarget.Set(key)
	if act.Select != nil {
		act.Select(key)
	}
	return true
}

// SelectHostScope is the unified entry point for switching host filter scope.
// When scoping to a specific host whose repos differ from current target, it initiates
// Select to that host's first repo (or leaves mismatch active if host has 0 repos or is busy).
func (st *UIState) SelectHostScope(hostID string, state mobile.State, act mobile.Actions) {
	prevTab := st.Tab.Peek()
	st.HostScope.Set(hostID)
	st.Tab.Set(TabRepos)
	st.FocusDiff.Set(false)
	if hostID == "" || state.Target.Key.HostID == hostID {
		st.LeaveHistory(prevTab, state, act)
		return
	}
	h := HostByID(state.Hosts, hostID)
	if h != nil && len(h.Repos) > 0 && state.Busy == "" {
		firstKey := app.RepoKey{HostID: hostID, Path: h.Repos[0].Path}
		st.BeginSelect(firstKey, state, act)
		return
	}
	// Empty, missing, or busy: cancel prior pending select and clear stale History detail on current target.
	st.PendingTarget.Set(app.RepoKey{})
	st.pendingRepo = pendingRepoAction{}
	st.LeaveHistory(prevTab, state, act)
}

// TargetMismatch reports whether the displayed host scope or an in-flight repo selection
// disagrees with state.Target, so stale content and writes must be hidden/blocked.
func (st *UIState) TargetMismatch(s mobile.State) (mismatched bool, switching bool, hostName string) {
	pending := st.PendingTarget.Get()
	if pending.Path != "" && pending != s.Target.Key {
		h := HostByID(s.Hosts, pending.HostID)
		return true, true, HostDisplayName(h)
	}
	scope := st.HostScope.Get()
	if scope != "" && s.Target.Key.HostID != scope {
		h := HostByID(s.Hosts, scope)
		return true, false, HostDisplayName(h)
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

func (st *UIState) SyncAndRunPending(s mobile.State, act mobile.Actions) {
	if st.persisted.Drafts == nil {
		st.persisted.Drafts = make(map[app.RepoKey]string)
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
			st.CloseSheet()
		}
	}
	if st.hasSubmittedCommit && s.Busy == "" && s.Error != "" {
		st.hasSubmittedCommit = false
		st.submittedCommitMessage = ""
	}

	// Target switched: invalidate biometric confirms, reset per-repo scrolls, switch isolated draft.
	if s.Target.Key != st.LastTargetKey {
		prev := st.LastTargetKey
		st.LastTargetKey = s.Target.Key
		if prev.Path != "" {
			st.InvalidateConfirm()
			st.ChangesScroll.ScrollTo(0, 0)
			st.GraphScroll.ScrollTo(0, 0)
		}
		st.historyDetailPending = false
	}

	// Keep draft isolated per worktree.
	if s.Target.Key != st.persisted.DraftKey {
		if st.persisted.DraftKey.Path != "" {
			st.persisted.Drafts[st.persisted.DraftKey] = st.DraftText.Peek()
		}
		st.persisted.DraftKey = s.Target.Key
		st.DraftText.Set(st.persisted.Drafts[s.Target.Key])
	}

	// Clear pending target once settled (or on explicit error when idle).
	if pending := st.PendingTarget.Peek(); pending.Path != "" {
		if s.Target.Key == pending && !s.Loading {
			st.PendingTarget.Set(app.RepoKey{})
		} else if !s.Loading && s.Error != "" {
			st.PendingTarget.Set(app.RepoKey{})
		}
	}

	// Reset per-file ephemeral view state when switching files.
	diffKey := s.Target.Key.String() + "|" + s.File.Path + "|" + s.File.Commit
	if s.File.Staged {
		diffKey += "|S"
	}
	if diffKey != st.LastDiffKey {
		st.LastDiffKey = diffKey
		st.GapExpansions.Set(map[int]app.GapExpansion{})
		st.MovesOpen.Set(false)
		st.ImageZoom.Set(mobileui.Zoom{Scale: 1})
		st.TableSheet.Set("")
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
		// Ensure camera and Pair sheet are immediately closed whenever an invitation is active.
		st.StopScanner()
		st.PairURIInput.Set("")
		if st.Sheet.Peek() == SheetPair && st.SheetOpen.Peek() {
			st.CloseSheet()
		}
		if s.Invitation.ID != st.LastInvitationID {
			st.LastInvitationID = s.Invitation.ID
			st.HostNameInput.Set("")
			st.HostRootsInput.Set("")
			st.ActiveInvitationID.Set(s.Invitation.ID)
		}
	}

	if s.Commit != nil {
		st.historyDetailPending = false
	}

	// Compensate pending history-exit intent if an earlier Detail(t, "") used a stale Target
	// while an async Detail snapshot was in flight; cancel on repo switch or re-entering History.
	if st.pendingExitHistoryKey.Path != "" {
		switch {
		case st.Tab.Peek() == TabHistory || s.Target.Key != st.pendingExitHistoryKey:
			st.CancelHistoryExit()
		case s.Commit == nil && s.File.Commit == "" && !s.LoadingHistory:
			st.CancelHistoryExit()
		case !s.Loading && s.Busy == "" && act.Detail != nil && st.lastExitHistoryVersion != s.Target.Version:
			st.lastExitHistoryVersion = s.Target.Version
			act.Detail(s.Target, "")
		}
	}

	st.HasOpenFile.Set(s.File.Path != "")
	st.HasCommitDetail.Set(s.Commit != nil)
	st.HasHistoryFile.Set(s.File.Commit != "" && s.File.Path != "")

	// Surface each new controller Notice once as a short-lived toast;
	// ordinary snapshot refreshes carrying the same Notice never re-show it.
	if s.Notice == "" {
		st.lastShownNotice = ""
	} else if s.Notice != st.lastShownNotice {
		st.lastShownNotice = s.Notice
		st.ShowToast(s.Notice)
	}

	if !s.Loading && st.Refreshing.Peek() {
		st.Refreshing.Set(false)
	}

	// Execute or cancel queued cross-repo long-press action once target B settles.
	if st.pendingRepo.kind != pendingRepoNone {
		req := st.pendingRepo
		targetHost := HostByID(s.Hosts, req.key.HostID)
		switch {
		case !HostIsOnline(targetHost):
			st.pendingRepo = pendingRepoAction{}
			st.LocalToast.Set("目标主机离线，已取消待执行操作")
		case !s.Loading && s.Error != "" && s.Target.Key != req.key:
			st.pendingRepo = pendingRepoAction{}
		case s.Target.Key == req.key && !s.Loading:
			st.pendingRepo = pendingRepoAction{}
			switch req.kind {
			case pendingRepoFetch:
				if s.CanWrite && s.Busy == "" && act.Fetch != nil {
					act.Fetch(s.Target)
				} else {
					st.LocalToast.Set("当前状态无法获取远端状态")
				}
			case pendingRepoPullFF:
				if s.CanWrite && s.Busy == "" && s.Repo.Behind > 0 && len(s.Changes) == 0 && s.Repo.Ahead == 0 {
					st.OpenSheet(SheetPullConfirm, s.Target)
				} else {
					st.LocalToast.Set("当前仓库不满足仅快进拉取条件")
				}
			case pendingRepoBranches:
				st.OpenSheet(SheetBranches, s.Target)
			}
		}
	}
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
		return "全部主机"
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
		return "在线"
	case app.HostConnecting:
		return "连接中…"
	case app.HostBootstrapping:
		return "初始化…"
	case app.HostReconnecting:
		if h.RetryInSec > 0 {
			return fmt.Sprintf("重连中 %ds", h.RetryInSec)
		}
		return "重连中…"
	case app.HostError:
		return "错误"
	default:
		return "离线"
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

func ChangeStatusChar(c mobile.Change) string {
	fc := c.Unstaged
	if fc == nil {
		fc = c.Staged
	}
	if fc == nil || fc.Status == "" {
		return "M"
	}
	switch fc.Status {
	case "??", "?":
		return "?"
	default:
		return fc.Status[:1]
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

func PartitionChanges(changes []mobile.Change) (stagedOnly, partial, unstagedOnly []mobile.Change) {
	for _, c := range changes {
		switch {
		case c.Staged != nil && c.Unstaged == nil:
			stagedOnly = append(stagedOnly, c)
		case c.Staged != nil && c.Unstaged != nil:
			partial = append(partial, c)
		case c.Unstaged != nil:
			unstagedOnly = append(unstagedOnly, c)
		}
	}
	return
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
		return false, "当前主机离线或只读，已禁用写操作。"
	}
	if s.Busy != "" {
		return false, "正在执行其他操作，请稍候。"
	}
	if c.Unstaged == nil {
		return false, "全部改动已暂存，没有可丢弃的未暂存内容。"
	}
	if c.Unstaged.Status == "?" || c.Unstaged.Status == "??" {
		return false, "未跟踪文件不支持仅丢弃未暂存改动。"
	}
	return true, ""
}

func FileBaseAndDir(p string) (base, dir string) {
	clean := path.Clean(strings.ReplaceAll(p, "\\", "/"))
	base = path.Base(clean)
	d := path.Dir(clean)
	if d == "." || d == "/" {
		dir = "仓库根目录"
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
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 48*time.Hour:
		return "昨天"
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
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
