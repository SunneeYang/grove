package views_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"grove/cmd/grove-mobile/views"
	"grove/internal/app"
	"grove/internal/core/diff"
	"grove/internal/core/model"
	"grove/internal/mobile"
	"grove/internal/remote/runtime"

	"github.com/egoist/mygo/ui"
)

func TestProposal2_1_WorkspaceDrawerLandsOnHistoryAndDirtyBadgeJumpsToChanges(t *testing.T) {
	for _, vp := range []struct {
		name string
		w, h float32
	}{
		{"compact-390x844", 390, 844},
		{"unfolded-838x945", 838, 945},
	} {
		t.Run(vp.name, func(t *testing.T) {
			s0 := makeFixtureState()
			sig := ui.NewSignalFunc(s0, nil)
			st := views.NewUIState(true)
			st.Tab.Set(views.TabChanges)

			var selected []app.RepoKey
			act := mobile.Actions{
				Select: func(k app.RepoKey) error { selected = append(selected, k); return nil },
			}
			tt := ui.NewTester(func() {
				views.Root(sig.Get, act, st, views.PlatformHooks{})
			}, vp.w, vp.h)
			tt.Frame()

			if err := tt.Click("Open workspace"); err != nil {
				t.Fatalf("open drawer: %v", err)
			}
			tt.Frame()
			// Pinned section rendered at top with pinned repo entry.
			if _, ok := tt.Find("Pinned grove feat/reconnect"); !ok {
				t.Fatal("expected pinned repo entry in PINNED section")
			}
			// Tap repo row -> closes Drawer and lands immediately on TabHistory!
			if err := tt.Click("gridiff main"); err != nil {
				t.Fatalf("tap repo gridiff: %v", err)
			}
			tt.Frame()
			if st.DrawerOpen.Peek() {
				t.Fatal("selecting repo must close Workspace Drawer")
			}
			if st.Tab.Peek() != views.TabHistory {
				t.Fatalf("selecting repo must land immediately on TabHistory, got %v", st.Tab.Peek())
			}
			if len(selected) != 1 || selected[0].Path != "/Users/dev/gridiff" {
				t.Fatalf("Select calls = %+v, want gridiff", selected)
			}

			// Re-open Drawer and tap dirty count badge M2 on gridiff -> jumps straight to TabChanges!
			st.DrawerOpen.Set(true)
			tt.Frame()
			if err := tt.Click("View changes for gridiff main"); err != nil {
				t.Fatalf("tap dirty badge on gridiff: %v", err)
			}
			tt.Frame()
			if st.DrawerOpen.Peek() || st.Tab.Peek() != views.TabChanges {
				t.Fatalf("dirty badge tap must close Drawer and open TabChanges, got open=%v tab=%v", st.DrawerOpen.Peek(), st.Tab.Peek())
			}
		})
	}
}

func TestProposal2_2_LastRepoKeyPersistenceColdStartAutoSelectAndZeroDesktopCopyOnCompact(t *testing.T) {
	// 1. Persisted LastRepoKey is included in RestorableState JSON and restored on cold start.
	sBase := makeFixtureState()
	sCold := mobile.State{Hosts: sBase.Hosts} // Target empty on cold launch
	savedKey := app.RepoKey{HostID: "lin-1", Path: "/srv/grove"}

	st := views.NewUIState(true)
	st.LastRepoKey.Set(savedKey)

	raw, err := encodeKeepStateLike(st.Restorable())
	if err != nil {
		t.Fatalf("encode RestorableState: %v", err)
	}
	if !bytes.Contains(raw, []byte("/srv/grove")) || !bytes.Contains(raw, []byte("lin-1")) {
		t.Fatalf("LastRepoKey missing from RestorableState JSON: %s", string(raw))
	}

	var selected []app.RepoKey
	sig := ui.NewSignalFunc(sCold, nil)
	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{
			Select: func(k app.RepoKey) error { selected = append(selected, k); return nil },
		}, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	if len(selected) != 1 || selected[0] != savedKey {
		t.Fatalf("cold start must auto-select LastRepoKey %+v, got %+v", savedKey, selected)
	}
	if st.Tab.Peek() != views.TabHistory {
		t.Fatalf("default startup tab must be TabHistory, got %v", st.Tab.Peek())
	}

	// 2. Fallback to first available online repo when LastRepoKey is empty/missing.
	st2 := views.NewUIState(true)
	var fallbackSelected []app.RepoKey
	sig2 := ui.NewSignalFunc(sCold, nil)
	tt2 := ui.NewTester(func() {
		views.Root(sig2.Get, mobile.Actions{
			Select: func(k app.RepoKey) error { fallbackSelected = append(fallbackSelected, k); return nil },
		}, st2, views.PlatformHooks{})
	}, 390, 844)
	tt2.Frame()
	if len(fallbackSelected) != 1 || fallbackSelected[0].HostID != "mac-1" || fallbackSelected[0].Path != "/Users/dev/grove" {
		t.Fatalf("cold start fallback must pick first online repo, got %+v", fallbackSelected)
	}

	// 3. Compact empty screen (no target) has 1-tap Open workspace button and zero desktop copy ("on the left").
	stEmpty := views.NewUIState(true)
	sEmpty := mobile.State{Hosts: sBase.Hosts[:1]}
	sEmpty.Hosts[0].Repos = nil
	sigEmpty := ui.NewSignalFunc(sEmpty, nil)
	ttEmpty := ui.NewTester(func() {
		views.Root(sigEmpty.Get, mobile.Actions{}, stEmpty, views.PlatformHooks{})
	}, 390, 844)
	ttEmpty.Frame()
	if _, ok := ttEmpty.Find("Open workspace"); !ok {
		t.Fatal("Compact empty state must expose 1-tap Open workspace button")
	}
	if _, bad := ttEmpty.Find("Please select a repository on this host in the list on the left"); bad {
		t.Fatal("Compact phone must never display desktop-only copy")
	}
}

func TestProposal2_3_HistoryFilterCommitDetailActionsAndHistoryDiffStepper(t *testing.T) {
	s0 := makeFixtureState()
	s0.Graph[0].Parents = []string{"8a239f0000000002"}
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)

	var (
		filterCalls []mobile.HistoryFilter
		createdAt   [2]string
		switchedTo  string
		checkedOut  string
		cherryPick  string
		reverted    string
		shownFiles  []mobile.File
	)
	act := mobile.Actions{
		FilterHistory: func(_ mobile.Target, f mobile.HistoryFilter) {
			filterCalls = append(filterCalls, f)
			next := sig.Peek()
			next.HistoryFilter = f
			sig.Set(next)
		},
		Detail: func(_ mobile.Target, hash string) {
			next := sig.Peek()
			next.LoadingCommitSHA = hash
			sig.Set(next)
		},
		Switch:         func(_ mobile.Target, branch string) { switchedTo = branch },
		CreateBranchAt: func(_ mobile.Target, name, sha string) { createdAt = [2]string{name, sha} },
		CheckoutCommit: func(_ mobile.Target, sha string) { checkedOut = sha },
		CherryPick:     func(_ mobile.Target, sha string) { cherryPick = sha },
		Revert:         func(_ mobile.Target, sha string) { reverted = sha },
		ShowFile: func(_ mobile.Target, f mobile.File, _ mobile.Options) {
			shownFiles = append(shownFiles, f)
			next := sig.Peek()
			next.File = f
			sig.Set(next)
		},
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 838, 945)
	tt.Frame()

	// 1. Search + branch scope filter preserves focus across snapshots and calls FilterHistory.
	if err := tt.Click("Search commit history"); err != nil {
		t.Fatalf("focus history search: %v", err)
	}
	tt.Frame()
	tt.Type("超")
	tt.Frame()
	sig.Set(sig.Peek()) // snapshot push mid-typing
	tt.Frame()
	tt.Type("时")
	tt.Frame()
	if got := st.HistorySearchInput.Peek(); got != "超时" {
		t.Fatalf("HistorySearchInput lost focus across snapshot: got %q, want \"超时\"", got)
	}
	if err := tt.Click("Current Branch"); err != nil {
		t.Fatalf("click Current Branch: %v", err)
	}
	tt.Frame()
	if len(filterCalls) == 0 || !filterCalls[len(filterCalls)-1].CurrentBranchOnly || filterCalls[len(filterCalls)-1].Search != "超时" {
		t.Fatalf("unexpected FilterHistory calls: %+v", filterCalls)
	}

	// 2. Tapping a commit row shows controller-owned LoadingCommitSHA loading feedback.
	c0 := s0.Graph[0]
	if err := tt.Click("Commit " + c0.ShortHash + " " + c0.Subject); err != nil {
		t.Fatalf("click commit row: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Loading…"); !ok {
		t.Fatal("expected immediate loading feedback when state.LoadingCommitSHA is set")
	}

	// 3. Commit detail arrives with clean tree -> test CreateBranchAt, Checkout, Cherry-Pick, Revert!
	sDetail := sig.Peek()
	sDetail.Changes = nil // clean tree so mutating commit ops are enabled
	sDetail.LoadingCommitSHA = ""
	sDetail.Commit = &c0
	sDetail.CommitFiles = []model.FileChange{
		{Path: "internal/a.go", Status: "M", Additions: 3, Deletions: 1},
		{Path: "internal/b.go", Status: "A", Additions: 10},
	}
	sig.Set(sDetail)
	tt.Frame()
	if _, ok := tt.Find("Copy SHA"); !ok {
		t.Fatal("expected Copy SHA button in commit detail")
	}

	// Create branch at commit
	if err := tt.Click("New Branch Here"); err != nil {
		t.Fatalf("click New Branch Here: %v", err)
	}
	tt.Frame()
	st.BranchNameInput.Set("hotfix/from-d83")
	tt.Frame()
	if err := tt.Click("Create Branch Here"); err != nil {
		t.Fatalf("confirm CreateBranchAt: %v", err)
	}
	tt.Frame()
	if createdAt[0] != "hotfix/from-d83" || createdAt[1] != c0.Hash {
		t.Fatalf("CreateBranchAt = %+v, want [hotfix/from-d83 %s]", createdAt, c0.Hash)
	}

	// Checkout on current-only branch tip toasts instead of offering detached HEAD.
	if err := tt.Click("Checkout"); err != nil {
		t.Fatalf("click Checkout on current branch tip: %v", err)
	}
	tt.Frame()
	if got := st.ActiveToast.Peek(); got != "Already on 'feat/reconnect'" {
		t.Fatalf("ActiveToast = %q, want Already on 'feat/reconnect'", got)
	}
	if st.Sheet.Peek() != views.SheetNone || checkedOut != "" {
		t.Fatalf("expected no sheet or detached checkout, sheet=%v checkedOut=%q", st.Sheet.Peek(), checkedOut)
	}

	// Checkout on a branch-tip commit offers checking out the branch instead of detached HEAD.
	cBranchTip := model.CommitItem{
		Hash: "9999000011112222", ShortHash: "9999000", Author: "Lin",
		Subject: "Release candidate", Refs: []string{"release/v1"},
	}
	sBranch := sig.Peek()
	sBranch.Branches = append(append([]model.BranchInfo(nil), sBranch.Branches...), model.BranchInfo{
		Name: "release/v1", FullRef: "refs/heads/release/v1", HeadSHA: "9999000",
	})
	sBranch.Commit = &cBranchTip
	sig.Set(sBranch)
	tt.Frame()
	if err := tt.Click("Checkout"); err != nil {
		t.Fatalf("click Checkout on branch tip: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Check Out Branch · MacBook Pro"); err != nil {
		t.Fatalf("confirm Check Out Branch: %v", err)
	}
	tt.Frame()
	if switchedTo != "refs/heads/release/v1" || checkedOut != "" {
		t.Fatalf("branch-tip checkout: switchedTo=%q checkedOut=%q", switchedTo, checkedOut)
	}

	// Checkout on a non-branch commit (tag-only) still confirms detached HEAD; Cherry-Pick & Revert show conflict preview.
	cTag := s0.Graph[2]
	sTag := sig.Peek()
	sTag.Commit = &cTag
	sTag.ConflictCheckRequest = &model.ConflictCheckRequest{Kind: model.ConflictCheckCherryPick, CommitHash: cTag.Hash}
	sTag.ConflictCheck = &model.ConflictCheckResult{Status: model.ConflictCheckClean}
	sig.Set(sTag)
	tt.Frame()
	for _, tc := range []struct {
		chip    string
		confirm string
		preview string
		got     *string
	}{
		{"Checkout", "Check Out · MacBook Pro", "", &checkedOut},
		{"Cherry-Pick", "Cherry-pick · MacBook Pro", "Cherry-pick can be done without conflicts", &cherryPick},
		{"Revert", "Revert · MacBook Pro", "", &reverted},
	} {
		if err := tt.Click(tc.chip); err != nil {
			t.Fatalf("click %s: %v", tc.chip, err)
		}
		tt.Frame()
		if tc.preview != "" && !tt.HasText(tc.preview) {
			t.Fatalf("%s sheet missing conflict preview %q", tc.chip, tc.preview)
		}
		if err := tt.Click(tc.confirm); err != nil {
			t.Fatalf("confirm %s: %v", tc.chip, err)
		}
		tt.Frame()
		if *tc.got != cTag.Hash {
			t.Fatalf("%s called with %q, want %q", tc.chip, *tc.got, cTag.Hash)
		}
	}
	// Restore c0 detail for subsequent history diff checks.
	sig.Set(sDetail)
	tt.Frame()

	// 4. History Diff read-only bottom < i/N > file stepper dock
	sHistDiff := sig.Peek()
	sHistDiff.File = mobile.File{Path: "internal/a.go", Commit: c0.Hash}
	sHistDiff.Diff = makeCodeDiff()
	sHistDiff.Diff.Path = "internal/a.go"
	sig.Set(sHistDiff)
	tt.Frame()

	if _, ok := tt.Find("History diff bar"); !ok {
		t.Fatal("expected read-only History Diff bottom stepper dock")
	}
	if _, ok := tt.Find("1 / 2"); !ok {
		t.Fatal("expected 1 / 2 file counter in history diff stepper")
	}
	if err := tt.Click("Next file in commit"); err != nil {
		t.Fatalf("click Next file in commit: %v", err)
	}
	tt.Frame()
	if len(shownFiles) == 0 || shownFiles[len(shownFiles)-1].Path != "internal/b.go" || shownFiles[len(shownFiles)-1].Commit != c0.Hash {
		t.Fatalf("history diff next file = %+v, want internal/b.go at %s", shownFiles, c0.Hash)
	}
}

func TestProposal2_4_ChangesDesktopOrderHunkUntrackedDiscardAmendPrefillAndAbortConfirm(t *testing.T) {
	s0 := makeFixtureState()
	s0.HeadMessage = "feat: previous commit message"
	s0.Operation = model.RepoOperationState{Kind: model.OpMerge, InProgress: true, HasConflicts: true, ConflictFiles: []string{"internal/remote/session.go"}}
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	var (
		stagedCalls  []string
		discardPath  string
		discardHunk  int = -1
		abortCalls   int
		lastShowOpts mobile.Options
	)
	act := mobile.Actions{
		Stage: func(_ mobile.Target, p string, unstage bool) {
			if unstage {
				stagedCalls = append(stagedCalls, "unstage:"+p)
			} else {
				stagedCalls = append(stagedCalls, "stage:"+p)
			}
		},
		Discard:     func(_ mobile.Target, p string) { discardPath = p },
		DiscardHunk: func(_ mobile.Target, _ mobile.File, idx int) { discardHunk = idx },
		Abort:       func(_ mobile.Target) { abortCalls++ },
		ShowFile: func(_ mobile.Target, f mobile.File, opts mobile.Options) {
			lastShowOpts = opts
			next := sig.Peek()
			next.File = f
			next.Options = opts
			sig.Set(next)
		},
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 916)
	tt.Frame()

	// 1. Desktop section order: Unstaged ABOVE Staged!
	unstagedRect, okU := tt.Find("Stage All (5)")
	stagedRect, okS := tt.Find("Unstage All (2)")
	if !okU || !okS || unstagedRect.Y >= stagedRect.Y {
		t.Fatalf("expected Unstaged above Staged, got unstaged=%+v(%v) staged=%+v(%v)", unstagedRect, okU, stagedRect, okS)
	}

	// 2. Conflict banner Abort MUST open SheetAbortConfirm (NOT call act.Abort on 1 tap!)
	if err := tt.Click("Abort operation"); err != nil {
		t.Fatalf("click Abort operation: %v", err)
	}
	tt.Frame()
	if abortCalls != 0 {
		t.Fatal("Conflict Abort executed immediately without confirmation!")
	}
	if st.Sheet.Peek() != views.SheetAbortConfirm {
		t.Fatalf("expected SheetAbortConfirm, got %v", st.Sheet.Peek())
	}
	if err := tt.Click("Abort · MacBook Pro"); err != nil {
		t.Fatalf("confirm abort: %v", err)
	}
	tt.Frame()
	if abortCalls != 1 {
		t.Fatalf("expected 1 Abort call after confirmation, got %d", abortCalls)
	}

	// 3. Partial file row menu exposes BOTH Stage Remaining Changes AND Unstage File!
	if err := tt.Click("File actions for internal/remote/client.go"); err != nil {
		t.Fatalf("open file menu for partial file: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Stage Remaining Changes"); !ok {
		t.Fatal("partial file menu missing Stage Remaining Changes")
	}
	if err := tt.Click("Unstage File"); err != nil {
		t.Fatalf("click Unstage File on partial file: %v", err)
	}
	tt.Frame()
	if len(stagedCalls) != 1 || stagedCalls[0] != "unstage:internal/remote/client.go" {
		t.Fatalf("expected unstage for partial file, got %v", stagedCalls)
	}

	// 4. Untracked file discard via visible … button -> SheetDiscardConfirm -> act.Discard!
	if err := tt.Click("File actions for notes/scratch.txt"); err != nil {
		t.Fatalf("open file menu for untracked file: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Delete Untracked File…"); err != nil {
		t.Fatalf("click Delete Untracked File…: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Delete · MacBook Pro"); err != nil {
		t.Fatalf("confirm untracked discard: %v", err)
	}
	tt.Frame()
	if discardPath != "notes/scratch.txt" {
		t.Fatalf("expected Discard(notes/scratch.txt), got %q", discardPath)
	}

	// 5. Commit sheet inline error + 0-staged Amend auto-prefill of HeadMessage!
	sAmend := sig.Peek()
	sAmend.Changes = nil // clean tree -> 0 staged files, HEAD exists!
	sAmend.Error = "hook rejected commit"
	sig.Set(sAmend)
	tt.Frame()
	if err := tt.Click("Amend Last Commit"); err != nil {
		t.Fatalf("click clean-tree Amend: %v", err)
	}
	tt.Frame()
	if st.Sheet.Peek() != views.SheetCommit || !st.CommitAmend.Peek() {
		t.Fatalf("expected SheetCommit with Amend=true, got sheet=%v amend=%v", st.Sheet.Peek(), st.CommitAmend.Peek())
	}
	if got := st.DraftText.Peek(); got != "feat: previous commit message" {
		t.Fatalf("Amend must prefill HeadMessage when blank, got %q", got)
	}
	if _, ok := tt.Find("hook rejected commit"); !ok {
		t.Fatal("SheetCommit must render state.Error visibly inside the sheet")
	}
	st.CloseAllSheets()
	tt.Frame()

	// 6. Per-hunk Discard + Diff bottom dock Commit (N) shortcut + Image PixelDiff reset across files
	sDiff := s0
	sDiff.File = mobile.File{Path: "internal/remote/session.go"}
	sDiff.Diff = makeCodeDiff()
	sDiff.Options = mobile.Options{PixelDiff: true}
	sig.Set(sDiff)
	tt.Frame()

	if _, ok := tt.Find("Commit (2)"); !ok {
		t.Fatal("expected Commit (2) shortcut button in Diff bottom dock")
	}
	if err := tt.Click("Discard hunk #1"); err != nil {
		t.Fatalf("click Discard hunk #1: %v", err)
	}
	tt.Frame()
	if st.Sheet.Peek() != views.SheetDiscardHunkConfirm {
		t.Fatalf("expected SheetDiscardHunkConfirm, got %v", st.Sheet.Peek())
	}
	if err := tt.Click("Discard Hunk · MacBook Pro"); err != nil {
		t.Fatalf("confirm hunk discard: %v", err)
	}
	tt.Frame()
	if discardHunk != 0 {
		t.Fatalf("expected DiscardHunk(0), got %d", discardHunk)
	}

	// Stepping to next file must reset PixelDiff=false
	if err := tt.Click("Next file"); err != nil {
		t.Fatalf("click next file: %v", err)
	}
	tt.Frame()
	if lastShowOpts.PixelDiff {
		t.Fatal("switching to another file must reset Options.PixelDiff to false")
	}

	// Table options sheet must use active sheet index (not hardcoded Sheets[0])!
	sTable := s0
	sTable.File = mobile.File{Path: "config/hosts.csv"}
	td := makeTableDiff()
	td.Table.Sheets[1].Columns = []model.TableColumn{{Name: "route_id"}, {Name: "target_host"}}
	sTable.Diff = td
	st.TableSheet.Set("routes")
	sig.Set(sTable)
	st.OpenSheet(views.SheetTableOptions, sTable.Target)
	tt.Frame()
	if _, ok := tt.Find("Key: route_id"); !ok {
		t.Fatal("SheetTableOptions must render columns of active sheet 'routes', not hardcoded Sheets[0]")
	}
}

func TestProposal2_5_RefsTabStashesRemoteBranchAndDirtyStashAndSwitch(t *testing.T) {
	s0 := makeFixtureState()
	s0.Branches = append(s0.Branches,
		model.BranchInfo{Name: "feat/other", HeadSHA: "aaa1111"},
		model.BranchInfo{Name: "origin/release/1.0", FullRef: "refs/remotes/origin/release/1.0", IsRemote: true, HeadSHA: "bbb2222"},
	)
	s0.Stashes = []model.StashItem{
		{Ref: "stash@{0}", Index: 0, Branch: "feat/reconnect", Message: "wip reconnect", Date: time.Now().Add(-10 * time.Minute)},
	}
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabRefs)

	var (
		switched      []string
		stashSwitched []string
		stashReapply  []bool
		savedStash    string
		savedUntrack  bool
		appliedIdx    = -1
		poppedIdx     = -1
		droppedIdx    = -1
		selectedWT    app.RepoKey
	)
	act := mobile.Actions{
		Switch:         func(_ mobile.Target, b string) { switched = append(switched, b) },
		StashAndSwitch: func(_ mobile.Target, b string, reapply bool) { stashSwitched = append(stashSwitched, b); stashReapply = append(stashReapply, reapply) },
		SaveStash:      func(_ mobile.Target, msg string, untrack bool) { savedStash, savedUntrack = msg, untrack },
		ApplyStash:     func(_ mobile.Target, idx int) { appliedIdx = idx },
		PopStash:       func(_ mobile.Target, idx int) { poppedIdx = idx },
		DropStash:      func(_ mobile.Target, idx int) { droppedIdx = idx },
		Select:         func(k app.RepoKey) error { selectedWT = k; return nil },
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 916)
	tt.Frame()

	// 1. Dirty worktree tapping non-current local branch opens Stash & Switch confirmation!
	if err := tt.Click("Local branch feat/other"); err != nil {
		t.Fatalf("click local branch feat/other: %v", err)
	}
	tt.Frame()
	if st.Sheet.Peek() != views.SheetStashAndSwitchConfirm {
		t.Fatalf("dirty branch switch must open SheetStashAndSwitchConfirm, got %v", st.Sheet.Peek())
	}
	if err := tt.Click("Stash & Reapply · MacBook Pro"); err != nil {
		t.Fatalf("confirm Stash & Reapply: %v", err)
	}
	tt.Frame()
	if len(stashSwitched) != 1 || stashSwitched[0] != "feat/other" || len(stashReapply) != 1 || !stashReapply[0] {
		t.Fatalf("StashAndSwitch calls = %v reapply=%v, want [feat/other] [true]", stashSwitched, stashReapply)
	}

	// 1b. Toggling reapply off persists in UIState and submits reapply=false.
	if err := tt.Click("Local branch feat/other"); err != nil {
		t.Fatalf("reopen stash sheet: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Reapply stashed changes"); err != nil {
		t.Fatalf("toggle reapply off: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Stash & Switch · MacBook Pro"); err != nil {
		t.Fatalf("confirm Stash & Switch: %v", err)
	}
	tt.Frame()
	if len(stashReapply) != 2 || stashReapply[1] || st.StashSwitchReapply.Peek() {
		t.Fatalf("StashAndSwitch reapply off = %v state=%v", stashReapply, st.StashSwitchReapply.Peek())
	}

	// 2. Local branch checked out in another worktree ("main") offers switching to that worktree!
	if err := tt.Click("Open worktree main"); err != nil {
		t.Fatalf("click Open worktree main: %v", err)
	}
	tt.Frame()
	if selectedWT.Path != "/Users/dev/grove" {
		t.Fatalf("expected Select(/Users/dev/grove), got %+v", selectedWT)
	}
	st.PendingTarget.Set(app.RepoKey{})
	tt.Frame()

	// 3. Save Stash, Apply Stash, Pop Stash, Drop Stash (with confirm)
	if err := tt.Click("+ Stash Changes"); err != nil {
		t.Fatalf("click + Stash Changes: %v", err)
	}
	tt.Frame()
	st.StashMessageInput.Set("checkpoint")
	tt.Frame()
	if err := tt.Click("Save Stash"); err != nil {
		t.Fatalf("confirm SaveStash: %v", err)
	}
	tt.Frame()
	if savedStash != "checkpoint" || !savedUntrack {
		t.Fatalf("SaveStash = (%q, untrack=%v), want (checkpoint, true)", savedStash, savedUntrack)
	}

	if err := tt.Click("Apply stash 0"); err != nil {
		t.Fatalf("click Apply stash 0: %v", err)
	}
	if err := tt.Click("Apply & Delete stash 0"); err != nil {
		t.Fatalf("click Apply & Delete stash 0: %v", err)
	}
	if err := tt.Click("Drop stash 0"); err != nil {
		t.Fatalf("click Drop stash 0: %v", err)
	}
	tt.Frame()
	if st.Sheet.Peek() != views.SheetDropStashConfirm {
		t.Fatalf("expected SheetDropStashConfirm, got %v", st.Sheet.Peek())
	}
	if err := tt.Click("Drop Stash · MacBook Pro"); err != nil {
		t.Fatalf("confirm DropStash: %v", err)
	}
	tt.Frame()
	if appliedIdx != 0 || poppedIdx != 0 || droppedIdx != 0 {
		t.Fatalf("stash ops = apply:%d pop:%d drop:%d, want all 0", appliedIdx, poppedIdx, droppedIdx)
	}

	// 4. Clean worktree tapping remote branch calls Switch with remote full ref!
	sClean := sig.Peek()
	sClean.Changes = nil
	sig.Set(sClean)
	tt.Frame()
	if err := tt.Click("Remote branch origin/release/1.0"); err != nil {
		t.Fatalf("click remote branch: %v", err)
	}
	tt.Frame()
	if len(switched) != 1 || !strings.Contains(switched[0], "origin/release/1.0") {
		t.Fatalf("remote branch Switch calls = %v, want origin/release/1.0", switched)
	}
}

func TestProposal2_6_SheetStackPopToParent(t *testing.T) {
	s0 := makeFixtureState()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabHistory)

	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// Stack: SheetSync -> SheetPushConfirm -> Cancel pops back to SheetSync!
	if err := tt.Click("Sync Repository"); err != nil {
		t.Fatalf("open SheetSync: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Push (↑2)"); err != nil {
		t.Fatalf("push SheetPushConfirm: %v", err)
	}
	tt.Frame()
	if st.Sheet.Peek() != views.SheetPushConfirm || len(st.SheetStack) != 2 {
		t.Fatalf("expected SheetPushConfirm depth 2, got sheet=%v stack=%v", st.Sheet.Peek(), st.SheetStack)
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatalf("cancel SheetPushConfirm: %v", err)
	}
	tt.Frame()
	if !st.SheetOpen.Peek() || st.Sheet.Peek() != views.SheetSync || len(st.SheetStack) != 1 {
		t.Fatalf("canceling child sheet must pop back to SheetSync, got open=%v sheet=%v stack=%v", st.SheetOpen.Peek(), st.Sheet.Peek(), st.SheetStack)
	}
	st.CloseAllSheets()
	tt.Frame()

	// Stack: SheetHosts -> SheetHostDetail -> SheetRemoveHostConfirm -> Cancel -> SheetHostDetail -> KeyBack -> SheetHosts
	st.OpenSheet(views.SheetHosts, s0.Target)
	tt.Frame()
	if err := tt.Click("MacBook Pro"); err != nil {
		t.Fatalf("open SheetHostDetail: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Remove Computer…"); err != nil {
		t.Fatalf("open SheetRemoveHostConfirm: %v", err)
	}
	tt.Frame()
	if len(st.SheetStack) != 3 {
		t.Fatalf("expected stack depth 3, got %v", st.SheetStack)
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatalf("cancel remove host: %v", err)
	}
	tt.Frame()
	if st.Sheet.Peek() != views.SheetHostDetail {
		t.Fatalf("expected pop to SheetHostDetail, got %v", st.Sheet.Peek())
	}
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if st.Sheet.Peek() != views.SheetHosts {
		t.Fatalf("expected KeyBack to pop to SheetHosts, got %v", st.Sheet.Peek())
	}
}

func TestProposal2_7_UnfoldedDefaultWidthUnlocksSplitDiffAndInlineCommitDockAndBlocksGhostFocusDiff(t *testing.T) {
	s0 := makeFixtureState()
	s0.File = mobile.File{Path: "internal/remote/session.go"}
	s0.Diff = makeCodeDiff()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
	}, 838, 945)
	tt.Frame()

	// 1. Default 838dp unfolded width leaves 561dp >= 560dp -> Split Diff ("Before" / "After") is active by default!
	if _, ok := tt.Find("Before"); !ok {
		t.Fatal("838dp unfolded default must unlock Split Diff with 'Before' header")
	}
	if _, ok := tt.Find("After"); !ok {
		t.Fatal("838dp unfolded default must unlock Split Diff with 'After' header")
	}
	// 2. Inline Commit Dock is mounted in right pane and collapsible!
	if _, ok := tt.Find("Commit message"); !ok {
		t.Fatal("expected inline Commit Dock TextArea in Unfolded right pane")
	}
	if err := tt.Click("Collapse commit bar"); err != nil {
		t.Fatalf("collapse inline commit dock: %v", err)
	}
	tt.Frame()
	if st.InlineCommitExpanded.Peek() {
		t.Fatal("expected InlineCommitExpanded=false after collapsing")
	}

	// 3. Dragging splitter < 160dp on TabRefs (non-diff tab) MUST NOT create ghost FocusDiff!
	st.Tab.Set(views.TabRefs)
	tt.Frame()
	splitRect, ok := tt.Find("Resize list")
	if !ok {
		t.Fatal("splitter not found on TabRefs")
	}
	mid := ui.Point{X: splitRect.X + splitRect.W/2, Y: splitRect.Y + splitRect.H/2}
	tt.Drag(mid, ui.Point{X: mid.X - 120, Y: mid.Y})
	tt.Frame()
	if st.FocusDiff.Peek() {
		t.Fatal("dragging splitter < 160dp on non-diff TabRefs must never enter ghost FocusDiff")
	}
}

func TestAstra1_CommitTogglesResetOnRepoAndBranchHeadChangeAndShowBranchPushCount(t *testing.T) {
	s0 := makeFixtureState()
	s0.Target.Branch = "main"
	s0.Repo.Branch = "main"
	s0.Repo.Ahead = 2
	s0.Upstream = "origin/main"
	s0.CanPush = true
	s0.CanAmend = true
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{Select: func(app.RepoKey) error { return nil }}, st, views.PlatformHooks{})
	}, 838, 945)
	tt.Frame()

	// 1. Toggle Commit & Push ON -> button shows host, origin/<branch> & push count
	st.SaveDraft(s0.Target.Key, "ship it")
	st.CommitPush.Set(true)
	tt.Frame()
	if _, ok := tt.Find("Commit & Push on MacBook Pro · origin/main (↑3)"); !ok {
		t.Fatal("expected submit button 'Commit & Push on MacBook Pro · origin/main (↑3)'")
	}

	// New branch without upstream -> button shows host, origin/<branch> & full branch history scope
	sNewBr := sig.Peek()
	sNewBr.Target.Branch = "feat/x"
	sNewBr.Repo.Branch = "feat/x"
	sNewBr.Upstream = ""
	sig.Set(sNewBr)
	tt.Frame()
	// Changing branch MUST have reset CommitPush to false!
	if st.CommitPush.Peek() || st.CommitAmend.Peek() {
		t.Fatalf("branch change must reset CommitPush/CommitAmend, got push=%v amend=%v", st.CommitPush.Peek(), st.CommitAmend.Peek())
	}
	st.CommitPush.Set(true)
	tt.Frame()
	if _, ok := tt.Find("Commit & Publish on MacBook Pro · origin/feat/x (full history)"); !ok {
		t.Fatal("expected submit button 'Commit & Publish on MacBook Pro · origin/feat/x (full history)'")
	}

	// 2. Same-repo HEAD change resets CommitAmend & CommitPush!
	st.CommitAmend.Set(true)
	tt.Frame()
	sNewHead := sig.Peek()
	sNewHead.Target.Head = "ffffffff11111111"
	sig.Set(sNewHead)
	tt.Frame()
	if st.CommitAmend.Peek() || st.CommitPush.Peek() {
		t.Fatalf("HEAD change must reset CommitAmend & CommitPush, got amend=%v push=%v", st.CommitAmend.Peek(), st.CommitPush.Peek())
	}

	// 3. Cross-repo switch via Workspace Drawer dirty badge resets CommitAmend & CommitPush!
	st.CommitAmend.Set(true)
	st.CommitPush.Set(true)
	st.DrawerOpen.Set(true)
	tt.Frame()
	if err := tt.Click("View changes for gridiff main"); err != nil {
		t.Fatalf("click dirty badge on gridiff: %v", err)
	}
	tt.Frame()
	if st.CommitAmend.Peek() || st.CommitPush.Peek() {
		t.Fatalf("cross-repo switch via Drawer dirty badge must reset toggles, got amend=%v push=%v", st.CommitAmend.Peek(), st.CommitPush.Peek())
	}

	// 4. PushDisabledReason surfaces clearly when !CanPush
	sNoPush := s0
	sNoPush.CanPush = false
	sNoPush.PushDisabledReason = "A matching up-to-date branch on origin is required"
	sig.Set(sNoPush)
	st.PendingTarget.Set(app.RepoKey{})
	tt.Frame()
	if _, ok := tt.Find("A matching up-to-date branch on origin is required"); !ok {
		t.Fatal("expected PushDisabledReason visible in inline commit dock")
	}
}

func TestAstra2_HistoryFilterResetsScrollAndQueuesWhileLoadingOrBusy(t *testing.T) {
	s0 := makeFixtureState()
	graph := make([]model.CommitItem, 60)
	for i := range graph {
		graph[i] = model.CommitItem{
			Hash:      strings.Repeat("a", 36) + string(rune('a'+i%26)) + "000",
			ShortHash: "abc1234",
			Subject:   "commit item",
			Graph:     &model.CommitGraphRow{Lane: 0, Color: 0, ActiveLanes: 1},
		}
	}
	s0.Graph = graph
	s0.Busy = "Fetch" // busy while user types search
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)

	var calls []mobile.HistoryFilter
	act := mobile.Actions{
		FilterHistory: func(_ mobile.Target, f mobile.HistoryFilter) {
			calls = append(calls, f)
		},
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// Scroll down first, then type while Busy -> scroll resets, request queues until idle!
	tt.Scroll(ui.Point{X: 180, Y: 400}, 0, 500)
	tt.Frame()
	if st.GraphScroll.Y() < 100 {
		t.Fatalf("expected GraphScroll.Y > 100, got %v", st.GraphScroll.Y())
	}
	if err := tt.Click("Search commit history"); err != nil {
		t.Fatalf("focus history search: %v", err)
	}
	tt.Frame()
	tt.Type("fix")
	tt.Frame()
	if st.GraphScroll.Y() != 0 {
		t.Fatalf("filter change must reset GraphScroll to 0, got %v", st.GraphScroll.Y())
	}
	if len(calls) != 0 {
		t.Fatalf("FilterHistory must queue while Busy, fired early: %+v", calls)
	}

	// Busy clears -> queued filter flushes automatically so UI stays in sync!
	sIdle := sig.Peek()
	sIdle.Busy = ""
	sig.Set(sIdle)
	tt.Frame()
	if len(calls) != 1 || calls[0].Search != "fix" {
		t.Fatalf("queued history filter did not flush once idle: %+v", calls)
	}
}

func TestAstra3_LoadingCommitSHAClearsOnRejection(t *testing.T) {
	s0 := makeFixtureState()
	c0 := s0.Graph[0]
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)

	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{
			Detail: func(_ mobile.Target, hash string) {
				// Simulate offline/rejected request: controller leaves LoadingCommitSHA empty!
			},
		}, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	if err := tt.Click("Commit " + c0.ShortHash + " " + c0.Subject); err != nil {
		t.Fatalf("click commit row: %v", err)
	}
	tt.Frame()
	if _, stuck := tt.Find("Loading…"); stuck {
		t.Fatal("rejected/offline Detail call must not stick on loading state when state.LoadingCommitSHA is empty")
	}
}

func TestAstra4_UnfoldedFocusPreservedAcrossCommitDetailArrival(t *testing.T) {
	s0 := makeFixtureState()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabHistory)

	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
	}, 838, 945)
	tt.Frame()

	if err := tt.Click("Search commit history"); err != nil {
		t.Fatalf("focus history search: %v", err)
	}
	tt.Frame()
	tt.Type("abc")
	tt.Frame()

	// Delayed Commit Detail + LoadingCommitSHA transitions arrive on right pane while typing in left pane!
	sLoading := sig.Peek()
	sLoading.LoadingCommitSHA = s0.Graph[0].Hash
	sig.Set(sLoading)
	tt.Frame()
	tt.Type("d")
	tt.Frame()

	sLoaded := sLoading
	c0 := s0.Graph[0]
	sLoaded.LoadingCommitSHA = ""
	sLoaded.Commit = &c0
	sLoaded.CommitFiles = []model.FileChange{{Path: "a.go", Status: "M"}}
	sig.Set(sLoaded)
	tt.Frame()
	tt.Type("ef")
	tt.Frame()

	if got := st.HistorySearchInput.Peek(); got != "abcdef" {
		t.Fatalf("Unfolded History search input lost focus on Commit Detail arrival: got %q, want \"abcdef\"", got)
	}

	// Also verify Unfolded inline Commit Dock TextArea preserves focus when a Diff file arrives!
	st.Tab.Set(views.TabChanges)
	tt.Frame()
	if err := tt.Click("Commit message"); err != nil {
		t.Fatalf("focus inline commit textarea: %v", err)
	}
	tt.Frame()
	tt.Type("msg ")
	tt.Frame()
	sWithDiff := sig.Peek()
	sWithDiff.File = mobile.File{Path: "internal/remote/session.go"}
	sWithDiff.Diff = makeCodeDiff()
	sig.Set(sWithDiff)
	tt.Frame()
	tt.Type("ok")
	tt.Frame()
	if got := st.DraftText.Peek(); got != "msg ok" {
		t.Fatalf("Unfolded inline commit textarea lost focus on Diff arrival: got %q, want \"msg ok\"", got)
	}
}

func TestAstra5_DrawerDirtyBadgeClearsHistoryFileAndQueuesWhenBusy(t *testing.T) {
	s0 := makeFixtureState()
	c0 := s0.Graph[0]
	s0.Commit = &c0
	s0.File = mobile.File{Path: "internal/remote/session.go", Commit: c0.Hash}
	s0.Diff = makeCodeDiff()
	s0.Busy = "Fetch" // initially busy so clear must queue!
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabHistory)

	var showCalls []mobile.File
	act := mobile.Actions{
		ShowFile: func(_ mobile.Target, f mobile.File, _ mobile.Options) {
			showCalls = append(showCalls, f)
			next := sig.Peek()
			next.File = f
			sig.Set(next)
		},
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 838, 945)
	tt.Frame()

	// Open Drawer and tap same-repo dirty badge while viewing history file + Busy!
	st.DrawerOpen.Set(true)
	tt.Frame()
	if err := tt.Click("Pinned View changes for grove feat/reconnect"); err != nil {
		t.Fatalf("click same-repo dirty badge: %v", err)
	}
	tt.Frame()
	if st.Tab.Peek() != views.TabChanges {
		t.Fatalf("expected TabChanges, got %v", st.Tab.Peek())
	}
	// While Busy, ShowFile clear is queued (not fired early), and history diff MUST NOT render in TabChanges!
	if len(showCalls) != 0 {
		t.Fatalf("expected deferred ShowFile clear while Busy, got %+v", showCalls)
	}
	if _, leaked := tt.Find("History diff bar"); leaked {
		t.Fatal("history commit file must never render inside TabChanges")
	}

	// Once Busy clears, pending history-file clear runs automatically!
	sIdle := sig.Peek()
	sIdle.Busy = ""
	sig.Set(sIdle)
	tt.Frame()
	if len(showCalls) != 1 || showCalls[0].Path != "" || showCalls[0].Commit != "" {
		t.Fatalf("expected pending ShowFile(File{}) flush once idle, got %+v", showCalls)
	}
}

func TestAstra6_SheetCommitStaleTargetAfterHookFailureRequiresExplicitRecheck(t *testing.T) {
	s0 := makeFixtureState()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	var submitted []mobile.Target
	act := mobile.Actions{
		Commit: func(tgt mobile.Target, _ string, _, _ bool) {
			submitted = append(submitted, tgt)
		},
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 916)
	tt.Frame()

	st.SaveDraft(s0.Target.Key, "feat: hook test")
	st.OpenSheet(views.SheetCommit, s0.Target)
	tt.Frame()

	// Simulate pre-commit hook failure -> backend reload bumps Target.Version and reports Error.
	sFailed := sig.Peek()
	sFailed.Target.Version = s0.Target.Version + 1
	sFailed.Error = "pre-commit hook failed"
	sig.Set(sFailed)
	tt.Frame()

	// Draft MUST remain intact, stale-target notice visible, submit with stale target blocked!
	if got := st.DraftText.Peek(); got != "feat: hook test" {
		t.Fatalf("draft lost after hook failure: %q", got)
	}
	if _, ok := tt.Find("The repository changed. Review it again before committing."); !ok {
		t.Fatal("expected stale-target notice inside SheetCommit")
	}
	_ = tt.Click("Commit feat/reconnect · MacBook Pro")
	tt.Frame()
	if len(submitted) != 0 {
		t.Fatalf("stale target submit must be blocked before explicit refresh, got %+v", submitted)
	}

	// Explicit user click on Refresh and Review updates captured target and allows commit!
	if err := tt.Click("Refresh and Review"); err != nil {
		t.Fatalf("click Refresh and Review: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Commit feat/reconnect · MacBook Pro"); err != nil {
		t.Fatalf("click submit after target refresh: %v", err)
	}
	tt.Frame()
	if len(submitted) != 1 || submitted[0] != sFailed.Target {
		t.Fatalf("expected commit with refreshed target v%d, got %+v", sFailed.Target.Version, submitted)
	}
}

func TestAstra7_CanAmendGuardAndVerifiedHeadMessageWithRetry(t *testing.T) {
	// 1. Synced branch (CanAmend=false) blocks 0-staged Amend even if Graph[0] has a subject!
	s0 := makeFixtureState()
	s0.Changes = nil
	s0.CanAmend = false
	s0.HeadMessage = ""
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	var refreshHeadCalls int
	act := mobile.Actions{
		RefreshHeadMessage: func(mobile.Target) { refreshHeadCalls++ },
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 916)
	tt.Frame()

	if _, ok := tt.Find("Amend Last Commit"); ok {
		t.Fatal("CanAmend=false must block 0-staged Amend entry on clean worktree")
	}
	if _, ok := tt.Find("No unpushed commits to amend."); !ok {
		t.Fatal("expected concise CanAmend=false reason on clean worktree")
	}

	// 2. CanAmend=true + HeadMessageError shows Retry button WITHOUT falling back to Graph[0] or touching draft!
	sErr := s0
	sErr.CanAmend = true
	sErr.HeadMessage = ""
	sErr.HeadMessageError = "Could not read the last commit message"
	sig.Set(sErr)
	st.SaveDraft(sErr.Target.Key, "user draft")
	st.OpenSheet(views.SheetCommit, sErr.Target)
	st.CommitAmend.Set(true)
	tt.Frame()

	if got := st.DraftText.Peek(); got != "user draft" {
		t.Fatalf("HeadMessageError must not clobber draft, got %q", got)
	}
	if err := tt.Click("Retry loading the last commit message"); err != nil {
		t.Fatalf("click HeadMessage retry: %v", err)
	}
	tt.Frame()
	if refreshHeadCalls != 1 {
		t.Fatalf("expected 1 RefreshHeadMessage call, got %d", refreshHeadCalls)
	}

	// Even with empty draft, HeadMessage="" must NEVER fall back to Graph[0].Subject!
	st.SaveDraft(sErr.Target.Key, "")
	st.CommitAmend.Set(false)
	tt.Frame()
	st.CommitAmend.Set(true)
	tt.Frame()
	if got := st.DraftText.Peek(); got != "" {
		t.Fatalf("Amend must never fall back to Graph[0].Subject when HeadMessage is empty, got %q", got)
	}
}

func TestAstra8_LastRepoKeyHostScanRaceAndOnlineFallback(t *testing.T) {
	// 1. Saved repo is on Host B (still HostConnecting). Host A finishes scanning FIRST.
	// UI MUST wait for Host B and NOT overwrite saved LastRepoKey with Host A!
	savedB := app.RepoKey{HostID: "lin-1", Path: "/srv/grove"}
	st := views.NewUIState(true)
	st.LastRepoKey.Set(savedB)
	var savedDisk []app.RepoKey
	st.OnSaveLastRepo = func(k app.RepoKey) error { savedDisk = append(savedDisk, k); return nil }

	sScanA := mobile.State{
		Hosts: []runtime.HostSnapshot{
			{
				Meta:   app.HostMeta{ID: "mac-1", Name: "MacBook Pro"},
				Status: app.HostOnline,
				Repos:  []model.RepoSummary{{Path: "/Users/dev/grove", Name: "grove"}},
			},
			{
				Meta:   app.HostMeta{ID: "lin-1", Name: "dev-linux"},
				Status: app.HostConnecting, // still scanning!
				Repos:  nil,
			},
		},
	}
	sig := ui.NewSignalFunc(sScanA, nil)
	var selected []app.RepoKey
	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{
			Select: func(k app.RepoKey) error { selected = append(selected, k); return nil },
		}, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	if len(selected) != 0 {
		t.Fatalf("must wait while saved host lin-1 is connecting instead of selecting Host A: got %+v", selected)
	}
	if st.LastRepoKey.Peek() != savedB || len(savedDisk) != 0 {
		t.Fatalf("saved LastRepoKey overwritten prematurely: sig=%+v disk=%+v", st.LastRepoKey.Peek(), savedDisk)
	}

	// Host B finishes connecting with saved repo -> auto-selects Host B and lands on TabHistory!
	sScanB := sScanA
	sScanB.Hosts[1].Status = app.HostOnline
	sScanB.Hosts[1].Repos = []model.RepoSummary{{Path: "/srv/grove", Name: "grove"}}
	sig.Set(sScanB)
	tt.Frame()
	if len(selected) != 1 || selected[0] != savedB || st.Tab.Peek() != views.TabHistory {
		t.Fatalf("expected auto-select savedB on TabHistory, got selected=%+v tab=%v", selected, st.Tab.Peek())
	}

	// 2. Fallback strictly prefers ONLINE hosts over OFFLINE cached repos!
	st2 := views.NewUIState(true)
	sOfflineFirst := mobile.State{
		Hosts: []runtime.HostSnapshot{
			{
				Meta:   app.HostMeta{ID: "win-1", Name: "Studio-PC"},
				Status: app.HostOffline,
				Repos:  []model.RepoSummary{{Path: `D:\design`, Name: "design"}},
			},
			{
				Meta:   app.HostMeta{ID: "mac-1", Name: "MacBook Pro"},
				Status: app.HostOnline,
				Repos:  []model.RepoSummary{{Path: "/Users/dev/grove", Name: "grove"}},
			},
		},
	}
	sig2 := ui.NewSignalFunc(sOfflineFirst, nil)
	var selected2 []app.RepoKey
	tt2 := ui.NewTester(func() {
		views.Root(sig2.Get, mobile.Actions{
			Select: func(k app.RepoKey) error { selected2 = append(selected2, k); return nil },
		}, st2, views.PlatformHooks{})
	}, 390, 844)
	tt2.Frame()
	if len(selected2) != 1 || selected2[0].HostID != "mac-1" {
		t.Fatalf("fallback must prefer online host mac-1 over offline cached win-1, got %+v", selected2)
	}
}

func TestAstra9_PrunableWorktreesDisabledAndInvalidSelectClearsPendingTarget(t *testing.T) {
	s0 := makeFixtureState()
	s0.Branches = append(s0.Branches, model.BranchInfo{Name: "dead/wt", FullRef: "refs/heads/dead/wt", HeadSHA: "1234567"})
	s0.Repo.Worktrees = append(s0.Repo.Worktrees, model.WorktreeInfo{
		Path: "/Users/dev/grove-prunable", Branch: "dead/wt", IsPrunable: true,
	})
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabRefs)

	var selects []app.RepoKey
	act := mobile.Actions{
		Select: func(k app.RepoKey) error { selects = append(selects, k); return nil },
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 916)
	tt.Frame()

	// Prunable worktree shows Prunable badge and is NOT clickable, and dead/wt branch must NOT show "Open worktree dead/wt".
	if _, ok := tt.Find("Prunable"); !ok {
		t.Fatal("expected Prunable badge on prunable worktree")
	}
	if _, bad := tt.Find("Open worktree dead/wt"); bad {
		t.Fatal("app.FindBranchWorktree must exclude prunable worktrees")
	}
	_ = tt.Click("Worktree dead/wt")
	tt.Frame()
	if len(selects) != 0 {
		t.Fatalf("clicking prunable worktree must not call Select, got %+v", selects)
	}

	// Rejected Select returning State.Error immediately clears PendingTarget!
	st.BeginSelect(app.RepoKey{HostID: "mac-1", Path: "/Users/dev/missing"}, s0, act)
	if st.PendingTarget.Peek().Path == "" {
		t.Fatal("expected PendingTarget set before error")
	}
	sErr := s0
	sErr.Loading = true
	sErr.Error = "Repository not found"
	sig.Set(sErr)
	tt.Frame()
	if st.PendingTarget.Peek().Path != "" {
		t.Fatalf("PendingTarget must clear when State.Error arrives, got %+v", st.PendingTarget.Peek())
	}
}

func TestAstra10_OnSuspendClosesDrawerSheetsAndClearsTargetsPreservingDrafts(t *testing.T) {
	s0 := makeFixtureState()
	st := views.NewUIState(true)
	st.SaveDraft(s0.Target.Key, "keep my commit draft")
	st.DrawerOpen.Set(true)
	st.OpenSheet(views.SheetHosts, s0.Target)
	st.PushSheet(views.SheetHostDetail, s0.Target)
	st.PendingTarget.Set(app.RepoKey{HostID: "lin-1", Path: "/srv/grove"})

	st.OnSuspend()

	if st.DrawerOpen.Peek() {
		t.Fatal("OnSuspend must close Workspace Drawer")
	}
	if st.SheetOpen.Peek() || len(st.SheetStack) != 0 {
		t.Fatalf("OnSuspend must close all stacked sheets: open=%v stack=%v", st.SheetOpen.Peek(), st.SheetStack)
	}
	if st.CapturedTarget.Key.Path != "" || st.PendingTarget.Peek().Path != "" {
		t.Fatalf("OnSuspend must clear CapturedTarget and PendingTarget: cap=%+v pending=%+v", st.CapturedTarget, st.PendingTarget.Peek())
	}
	if got := st.DraftFor(s0.Target.Key); got != "keep my commit draft" {
		t.Fatalf("OnSuspend must preserve per-repo commit drafts, got %q", got)
	}
}

func TestAstra11_StashErrorAndPushDisabledReasonSurfaced(t *testing.T) {
	s0 := makeFixtureState()
	s0.Stashes = nil
	s0.StashError = "git stash list failed: permission denied"
	s0.CanPush = false
	s0.PushDisabledReason = "No upstream on origin"
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabRefs)

	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
	}, 390, 916)
	tt.Frame()

	if _, ok := tt.Find("Could not load stashes: git stash list failed: permission denied"); !ok {
		t.Fatal("expected StashError surfaced cleanly in TabRefs")
	}
	if _, wrong := tt.Find("No stashes"); wrong {
		t.Fatal("must not show empty stashes message when StashError is present")
	}

	st.OpenSheet(views.SheetSync, s0.Target)
	tt.Frame()
	if _, ok := tt.Find("No upstream on origin"); !ok {
		t.Fatal("expected PushDisabledReason surfaced in SheetSync")
	}
}

func TestAstraR2_1_LastRepoKeyStartupRaceAndDiskPreservation(t *testing.T) {
	// 1. Host B publishes {Status: HostOnline, Repos: []} while Host A already has repos ->
	// waits within bounded grace without falling back or overwriting disk, then selects Host B when B's repos arrive!
	t.Run("online-empty-saved-host-waits-then-selects", func(t *testing.T) {
		savedB := app.RepoKey{HostID: "lin-1", Path: "/srv/grove"}
		now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
		st := views.NewUIState(true)
		st.Now = func() time.Time { return now }
		st.AutoSelectGrace = 4 * time.Second
		st.LastRepoKey.Set(savedB)
		var diskSaves []app.RepoKey
		st.OnSaveLastRepo = func(k app.RepoKey) error { diskSaves = append(diskSaves, k); return nil }

		s0 := mobile.State{
			Hosts: []runtime.HostSnapshot{
				{
					Meta:   app.HostMeta{ID: "mac-1", Name: "MacBook Pro"},
					Status: app.HostOnline,
					Repos:  []model.RepoSummary{{Path: "/Users/dev/grove", Name: "grove"}},
				},
				{
					Meta:   app.HostMeta{ID: "lin-1", Name: "dev-linux"},
					Status: app.HostOnline, // connected, scanRemoteHost still in progress!
					Repos:  nil,
				},
			},
		}
		sig := ui.NewSignalFunc(s0, nil)
		var selected []app.RepoKey
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{
				Select: func(k app.RepoKey) error { selected = append(selected, k); return nil },
			}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		if len(selected) != 0 || len(diskSaves) != 0 {
			t.Fatalf("must wait while saved HostOnline has empty Repos; selected=%+v diskSaves=%+v", selected, diskSaves)
		}

		// Host B scan finishes 1s later -> immediately selects savedB!
		now = now.Add(time.Second)
		s1 := s0
		s1.Hosts = append([]runtime.HostSnapshot(nil), s0.Hosts...)
		s1.Hosts[1].Repos = []model.RepoSummary{{Path: "/srv/grove", Name: "grove"}}
		sig.Set(s1)
		tt.Frame()
		if len(selected) != 1 || selected[0] != savedB {
			t.Fatalf("expected savedB selected once scan arrived, got %+v", selected)
		}
		if len(diskSaves) != 0 {
			t.Fatalf("auto-select must not unnecessarily rewrite last_repo.json, got %+v", diskSaves)
		}
	})

	// 2. Host B loops Connecting/Reconnecting (or grace expires) -> falls back to online Host A
	// WITHOUT overwriting saved Host B on disk!
	t.Run("reconnect-loop-or-grace-expiry-falls-back-without-clobbering-disk", func(t *testing.T) {
		savedB := app.RepoKey{HostID: "lin-1", Path: "/srv/grove"}
		now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
		st := views.NewUIState(true)
		st.Now = func() time.Time { return now }
		st.AutoSelectGrace = 4 * time.Second
		st.LastRepoKey.Set(savedB)
		var diskSaves []app.RepoKey
		st.OnSaveLastRepo = func(k app.RepoKey) error { diskSaves = append(diskSaves, k); return nil }

		sConn := mobile.State{
			Hosts: []runtime.HostSnapshot{
				{
					Meta:   app.HostMeta{ID: "mac-1", Name: "MacBook Pro"},
					Status: app.HostOnline,
					Repos:  []model.RepoSummary{{Path: "/Users/dev/grove", Name: "grove"}},
				},
				{
					Meta:   app.HostMeta{ID: "lin-1", Name: "dev-linux"},
					Status: app.HostConnecting,
				},
			},
		}
		sig := ui.NewSignalFunc(sConn, nil)
		var selected []app.RepoKey
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{
				Select: func(k app.RepoKey) error { selected = append(selected, k); return nil },
			}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()
		if len(selected) != 0 {
			t.Fatalf("expected wait during initial HostConnecting, got %+v", selected)
		}

		// First connection failure -> HostReconnecting immediately triggers online fallback!
		sReconn := sConn
		sReconn.Hosts = append([]runtime.HostSnapshot(nil), sConn.Hosts...)
		sReconn.Hosts[1].Status = app.HostReconnecting
		sig.Set(sReconn)
		tt.Frame()
		if len(selected) != 1 || selected[0].HostID != "mac-1" {
			t.Fatalf("HostReconnecting must fall back immediately to online Host A, got %+v", selected)
		}
		// Fallback repo settles -> disk last_repo.json MUST STILL NOT be overwritten!
		sFallbackSettled := sReconn
		sFallbackSettled.Target = mobile.Target{Key: selected[0], Branch: "main", Version: 1}
		sig.Set(sFallbackSettled)
		tt.Frame()
		if len(diskSaves) != 0 || st.LastRepoKey.Peek() != savedB {
			t.Fatalf("automatic fallback clobbered saved LastRepoKey! diskSaves=%+v sig=%+v", diskSaves, st.LastRepoKey.Peek())
		}

		// Also verify pure grace deadline expiry when Host B stays stuck in HostConnecting!
		st2 := views.NewUIState(true)
		now2 := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
		st2.Now = func() time.Time { return now2 }
		st2.AutoSelectGrace = 4 * time.Second
		st2.LastRepoKey.Set(savedB)
		sig2 := ui.NewSignalFunc(sConn, nil)
		var selected2 []app.RepoKey
		tt2 := ui.NewTester(func() {
			views.Root(sig2.Get, mobile.Actions{
				Select: func(k app.RepoKey) error { selected2 = append(selected2, k); return nil },
			}, st2, views.PlatformHooks{})
		}, 390, 844)
		tt2.Frame()
		if len(selected2) != 0 {
			t.Fatalf("expected wait before grace expires, got %+v", selected2)
		}
		now2 = now2.Add(5 * time.Second)
		tt2.Advance(5 * time.Second)
		tt2.Frame()
		if len(selected2) != 1 || selected2[0].HostID != "mac-1" {
			t.Fatalf("grace expiry must fall back to online Host A, got %+v", selected2)
		}
	})

	// 3. Saved LastRepoKey exists ONLY in an offline cached host while another host is online ->
	// skips offline cache and selects online repo!
	t.Run("offline-cached-last-repo-skipped-for-online-host", func(t *testing.T) {
		savedOffline := app.RepoKey{HostID: "win-1", Path: `D:\design`}
		st := views.NewUIState(true)
		st.LastRepoKey.Set(savedOffline)

		s0 := mobile.State{
			Hosts: []runtime.HostSnapshot{
				{
					Meta:   app.HostMeta{ID: "win-1", Name: "Studio-PC"},
					Status: app.HostOffline,
					Repos:  []model.RepoSummary{{Path: `D:\design`, Name: "design"}},
				},
				{
					Meta:   app.HostMeta{ID: "mac-1", Name: "MacBook Pro"},
					Status: app.HostOnline,
					Repos:  []model.RepoSummary{{Path: "/Users/dev/grove", Name: "grove"}},
				},
			},
		}
		sig := ui.NewSignalFunc(s0, nil)
		var selected []app.RepoKey
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{
				Select: func(k app.RepoKey) error { selected = append(selected, k); return nil },
			}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		if len(selected) != 1 || selected[0].HostID != "mac-1" {
			t.Fatalf("must skip offline cached LastRepoKey and select online host mac-1, got %+v", selected)
		}
	})
}

func TestAstraR2_2_AmendClearsPushAndNeverResurrectsAcrossBusyOrHookFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h float32
	}{
		{"compact-sheet", 390, 916},
		{"unfolded-inline-dock", 838, 945},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s0 := makeFixtureState()
			s0.CanWrite = true
			s0.CanPush = true
			s0.CanAmend = true
			s0.HeadMessage = "feat: prior commit"
			sig := ui.NewSignalFunc(s0, nil)
			st := views.NewUIState(true)
			st.Tab.Set(views.TabChanges)

			var lastAmend, lastPush bool
			act := mobile.Actions{
				Commit: func(_ mobile.Target, _ string, amend, push bool) {
					lastAmend, lastPush = amend, push
				},
			}
			tt := ui.NewTester(func() {
				views.Root(sig.Get, act, st, views.PlatformHooks{})
			}, tc.w, tc.h)
			tt.Frame()

			if tc.w < views.UnfoldedBreakpoint {
				st.OpenSheet(views.SheetCommit, s0.Target)
				tt.Frame()
			}
			st.SaveDraft(s0.Target.Key, "amend draft")

			// 1. Enable Push, then enable Amend -> Push MUST be explicitly cleared to false!
			st.CommitPush.Set(true)
			tt.Frame()
			st.CommitAmend.Set(true)
			tt.Frame()
			if st.CommitPush.Peek() {
				t.Fatal("enabling CommitAmend must explicitly clear CommitPush to false")
			}

			// 2. Transient Busy snapshot sets CanAmend=false, CanPush=false -> must NOT wipe CommitAmend!
			sBusy := s0
			sBusy.Busy = "Commit"
			sBusy.CanWrite = false
			sBusy.CanPush = false
			sBusy.CanAmend = false
			sig.Set(sBusy)
			tt.Frame()
			if !st.CommitAmend.Peek() {
				t.Fatal("transient Busy snapshot must not wipe CommitAmend")
			}
			if st.CommitPush.Peek() {
				t.Fatal("CommitPush must stay false during Busy")
			}

			// 3. Hook fails and controller returns idle with bumped Target.Version & CanAmend=true, CanPush=true!
			sFailed := s0
			sFailed.Target.Version = s0.Target.Version + 1
			sFailed.Error = "pre-commit hook failed"
			sig.Set(sFailed)
			tt.Frame()
			if !st.CommitAmend.Peek() || st.CommitPush.Peek() {
				t.Fatalf("after hook failure, want amend=true push=false; got amend=%v push=%v", st.CommitAmend.Peek(), st.CommitPush.Peek())
			}

			// On Compact SheetCommit, explicitly refresh stale target, then submit -> must submit amend=true, push=false!
			if tc.w < views.UnfoldedBreakpoint {
				if err := tt.Click("Refresh and Review"); err != nil {
					t.Fatalf("refresh stale target: %v", err)
				}
				tt.Frame()
			}
			if err := tt.Click("Amend feat/reconnect · MacBook Pro"); err != nil {
				t.Fatalf("submit amended retry: %v", err)
			}
			tt.Frame()
			if !lastAmend || lastPush {
				t.Fatalf("retry submitted amend=%v push=%v, want amend=true push=false", lastAmend, lastPush)
			}
		})
	}
}

func TestAstraR2_3_OfflineHistoryFilterAndClearHistoryFileConvergeOnReconnectAndGuardConflictBanner(t *testing.T) {
	// (a) Offline History filter change -> reconnect at same HEAD -> filter dispatched once online and converges!
	t.Run("offline-history-filter-converges-on-reconnect", func(t *testing.T) {
		s0 := makeFixtureState()
		s0.Hosts[0].Status = app.HostOffline
		s0.CanWrite = false
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabHistory)

		var calls []mobile.HistoryFilter
		act := mobile.Actions{
			FilterHistory: func(_ mobile.Target, f mobile.HistoryFilter) {
				calls = append(calls, f)
				next := sig.Peek()
				next.HistoryFilter = f
				sig.Set(next)
			},
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		if err := tt.Click("Search commit history"); err != nil {
			t.Fatalf("focus search: %v", err)
		}
		tt.Frame()
		tt.Type("retry")
		tt.Frame()
		if len(calls) != 0 {
			t.Fatalf("offline filter must NOT dispatch while host offline, got %+v", calls)
		}

		// Reconnect at the EXACT SAME HEAD and Version -> pending filter dispatches automatically!
		sOnline := sig.Peek()
		sOnline.Hosts = append([]runtime.HostSnapshot(nil), sOnline.Hosts...)
		sOnline.Hosts[0].Status = app.HostOnline
		sOnline.CanWrite = true
		sig.Set(sOnline)
		tt.Frame()
		if len(calls) != 1 || calls[0].Search != "retry" {
			t.Fatalf("pending filter must dispatch once online at same HEAD, got %+v", calls)
		}
	})

	// (b) Offline dirty-badge tap while viewing history file -> reconnect -> history file cleared &
	// Conflict banner Continue/Abort blocked while File.Commit != ""!
	t.Run("offline-dirty-badge-clears-history-file-on-reconnect-and-guards-conflict-banner", func(t *testing.T) {
		s0 := makeFixtureState()
		c0 := s0.Graph[0]
		s0.Hosts[0].Status = app.HostOffline
		s0.Commit = &c0
		s0.File = mobile.File{Path: "internal/remote/session.go", Commit: c0.Hash}
		s0.Operation = model.RepoOperationState{Kind: model.OpMerge, InProgress: true, HasConflicts: false}
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabHistory)

		var clears []mobile.File
		var continues int
		act := mobile.Actions{
			ShowFile: func(_ mobile.Target, f mobile.File, _ mobile.Options) {
				clears = append(clears, f)
				next := sig.Peek()
				next.File = f
				sig.Set(next)
			},
			Continue: func(mobile.Target) { continues++ },
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		// Tap same-repo dirty badge while offline & viewing history file.
		st.DrawerOpen.Set(true)
		tt.Frame()
		if err := tt.Click("Pinned View changes for grove feat/reconnect"); err != nil {
			t.Fatalf("click dirty badge: %v", err)
		}
		tt.Frame()
		if len(clears) != 0 {
			t.Fatalf("offline clear must wait until host is online, got %+v", clears)
		}
		// Even if CanWrite were somehow true, Conflict banner Continue/Abort MUST stay disabled while File.Commit != ""!
		sStillHist := sig.Peek()
		sStillHist.CanWrite = true
		sig.Set(sStillHist)
		tt.Frame()
		_ = tt.Click("Continue operation")
		_ = tt.Click("Abort operation")
		tt.Frame()
		if continues != 0 || st.SheetOpen.Peek() {
			t.Fatalf("Continue/Abort must stay blocked while File.Commit != \"\"; continues=%d sheetOpen=%v", continues, st.SheetOpen.Peek())
		}

		// Reconnect host -> deferred ShowFile(File{}) dispatches and clears history file!
		sOnline := sig.Peek()
		sOnline.Hosts = append([]runtime.HostSnapshot(nil), sOnline.Hosts...)
		sOnline.Hosts[0].Status = app.HostOnline
		sig.Set(sOnline)
		tt.Frame()
		if len(clears) != 1 || clears[0].Path != "" || clears[0].Commit != "" {
			t.Fatalf("expected deferred ShowFile(File{}) on reconnect, got %+v", clears)
		}
	})
}

func TestAstraR2_4_SelectSyncErrorClearsPendingTargetShowsToastAndNeverFreezes(t *testing.T) {
	s0 := makeFixtureState()
	origSaved := s0.Target.Key
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.LastRepoKey.Set(origSaved)
	var diskSaves []app.RepoKey
	st.OnSaveLastRepo = func(k app.RepoKey) error { diskSaves = append(diskSaves, k); return nil }

	act := mobile.Actions{
		Select: func(app.RepoKey) error {
			return errors.New("Wait for the current operation to finish before switching repositories.")
		},
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	ok := st.BeginSelect(app.RepoKey{HostID: "mac-1", Path: "/Users/dev/gridiff"}, s0, act)
	tt.Frame()
	if ok {
		t.Fatal("BeginSelect must return false when act.Select returns an error")
	}
	if st.PendingTarget.Peek().Path != "" {
		t.Fatalf("PendingTarget must be cleared immediately on Select error, got %+v", st.PendingTarget.Peek())
	}
	if st.LastRepoKey.Peek() != origSaved || len(diskSaves) != 0 {
		t.Fatalf("rejected Select must not overwrite LastRepoKey: sig=%+v disk=%+v", st.LastRepoKey.Peek(), diskSaves)
	}
	if _, found := tt.Find("Wait for the current operation to finish before switching repositories."); !found {
		t.Fatal("expected Select error message surfaced as toast")
	}
}

func TestAstraR2_6_And_7_TagCollidingLocalBranchAndUnfoldedStashErrorOverview(t *testing.T) {
	s0 := makeFixtureState()
	s0.Changes = nil // clean so clicking switches directly
	s0.Branches = append(s0.Branches, model.BranchInfo{
		Name:    "heads/topic",
		FullRef: "refs/heads/topic",
		HeadSHA: "abcdef1",
	})
	s0.Stashes = nil
	s0.StashError = "stash unreadable"
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabRefs)

	var switchedRef, deletedName string
	act := mobile.Actions{
		Switch:       func(_ mobile.Target, ref string) { switchedRef = ref },
		DeleteBranch: func(_ mobile.Target, name string) { deletedName = name },
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 838, 945)
	tt.Frame()

	// An unreadable stash list must not look like an empty list.
	if _, ok := tt.Find("Unavailable"); !ok {
		t.Fatal("Unfolded Refs overview must display 'Unavailable' when StashError is non-empty")
	}
	if _, bad := tt.Find("0 saved"); bad {
		t.Fatal("Unfolded Refs overview must NOT display '0 saved' when StashError is non-empty")
	}

	// Item 6: Tag-colliding local branch passes FullRef on Switch and normalized CheckoutLocalName on Delete!
	if err := tt.Click("Local branch heads/topic"); err != nil {
		t.Fatalf("click tag-colliding local branch: %v", err)
	}
	tt.Frame()
	if switchedRef != "refs/heads/topic" {
		t.Fatalf("Switch ref = %q, want refs/heads/topic", switchedRef)
	}
	if err := tt.Click("Delete branch heads/topic"); err != nil {
		t.Fatalf("click delete tag-colliding branch: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Delete Branch · MacBook Pro"); err != nil {
		t.Fatalf("confirm delete branch: %v", err)
	}
	tt.Frame()
	if deletedName != "refs/heads/topic" {
		t.Fatalf("DeleteBranch ref = %q, want exact FullRef 'refs/heads/topic'", deletedName)
	}
}

func TestAstraR3_1_DeleteBranchPassesExactFullRefForLiteralAndNormalBranches(t *testing.T) {
	s0 := makeFixtureState()
	s0.Branches = append(s0.Branches,
		model.BranchInfo{Name: "topic", FullRef: "refs/heads/topic", HeadSHA: "1111111"},
		model.BranchInfo{Name: "refs/heads/topic", FullRef: "refs/heads/refs/heads/topic", HeadSHA: "2222222"},
	)
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabRefs)

	var deleted []string
	act := mobile.Actions{
		DeleteBranch: func(_ mobile.Target, ref string) { deleted = append(deleted, ref) },
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 916)
	tt.Frame()

	// 1. Delete normal branch "topic" -> exact FullRef "refs/heads/topic"
	if err := tt.Click("Delete branch topic"); err != nil {
		t.Fatalf("click delete topic: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Delete Branch · MacBook Pro"); err != nil {
		t.Fatalf("confirm delete topic: %v", err)
	}
	tt.Frame()

	// 2. Delete literal "refs/heads/topic" branch -> exact FullRef "refs/heads/refs/heads/topic" (never stripped!)
	if err := tt.Click("Delete branch refs/heads/topic"); err != nil {
		t.Fatalf("click delete literal refs/heads/topic: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Delete Branch · MacBook Pro"); err != nil {
		t.Fatalf("confirm delete literal refs/heads/topic: %v", err)
	}
	tt.Frame()

	if len(deleted) != 2 || deleted[0] != "refs/heads/topic" || deleted[1] != "refs/heads/refs/heads/topic" {
		t.Fatalf("DeleteBranch calls = %+v, want [refs/heads/topic refs/heads/refs/heads/topic]", deleted)
	}
}

func TestAstraR3_2_AutoSelectGraceTimerRearmsOnResumeWithoutNewSnapshots(t *testing.T) {
	savedB := app.RepoKey{HostID: "lin-1", Path: "/srv/grove"}
	s0 := mobile.State{
		Hosts: []runtime.HostSnapshot{
			{
				Meta:   app.HostMeta{ID: "mac-1", Name: "MacBook Pro"},
				Status: app.HostOnline,
				Repos:  []model.RepoSummary{{Path: "/Users/dev/grove", Name: "grove"}},
			},
			{
				Meta:   app.HostMeta{ID: "lin-1", Name: "dev-linux"},
				Status: app.HostOnline,
				Repos:  nil, // still scanning
			},
		},
	}

	// Subcase A: Suspend at t=1s, resume at t=2s (NO new snapshots) -> timer re-arms for remaining 2s and falls back!
	t.Run("rearm-for-remaining-grace-on-resume", func(t *testing.T) {
		now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
		st := views.NewUIState(true)
		st.Now = func() time.Time { return now }
		st.AutoSelectGrace = 4 * time.Second
		st.LastRepoKey.Set(savedB)

		sig := ui.NewSignalFunc(s0, nil)
		var selected []app.RepoKey
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{
				Select: func(k app.RepoKey) error { selected = append(selected, k); return nil },
			}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		// t=1s: suspend cancels timer while keeping autoSelectWaitStart
		now = now.Add(time.Second)
		tt.Advance(time.Second)
		st.OnSuspend()
		tt.Frame()

		// t=2s: resume with NO new host snapshots!
		now = now.Add(time.Second)
		tt.Advance(time.Second)
		st.OnResume()
		tt.Frame()
		if len(selected) != 0 {
			t.Fatalf("should still wait for remaining 2s after resume, got %+v", selected)
		}

		// Advance remaining 2s -> re-armed timer fires and falls back to online Host A!
		now = now.Add(2100 * time.Millisecond)
		tt.Advance(2100 * time.Millisecond)
		tt.Frame()
		if len(selected) != 1 || selected[0].HostID != "mac-1" {
			t.Fatalf("re-armed grace timer must fall back to Host A on expiry, got %+v", selected)
		}
	})

	// Subcase B: Suspend > 4s, resume with NO new snapshots -> immediate fallback!
	t.Run("immediate-fallback-when-grace-elapsed-while-suspended", func(t *testing.T) {
		now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
		st := views.NewUIState(true)
		st.Now = func() time.Time { return now }
		st.AutoSelectGrace = 4 * time.Second
		st.LastRepoKey.Set(savedB)

		sig := ui.NewSignalFunc(s0, nil)
		var selected []app.RepoKey
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{
				Select: func(k app.RepoKey) error { selected = append(selected, k); return nil },
			}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		st.OnSuspend()
		now = now.Add(5 * time.Second)
		st.OnResume()
		tt.Frame()
		if len(selected) != 1 || selected[0].HostID != "mac-1" {
			t.Fatalf("resume after grace elapsed must immediately fall back to Host A, got %+v", selected)
		}
	})
}

func TestAstraR3_3_PendingHistoryFilterSurvivesSuspendAndConvergesOnResumeReconnect(t *testing.T) {
	s0 := makeFixtureState()
	s0.Hosts[0].Status = app.HostOffline
	s0.CanWrite = false
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabHistory)

	var calls []mobile.HistoryFilter
	act := mobile.Actions{
		FilterHistory: func(_ mobile.Target, f mobile.HistoryFilter) {
			calls = append(calls, f)
			next := sig.Peek()
			next.HistoryFilter = f
			sig.Set(next)
		},
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// Enter History search while offline
	if err := tt.Click("Search commit history"); err != nil {
		t.Fatalf("focus history search: %v", err)
	}
	tt.Frame()
	tt.Type("timeout")
	tt.Frame()
	if len(calls) != 0 {
		t.Fatalf("offline search must not dispatch, got %+v", calls)
	}

	// Background suspend -> resume -> reconnect at exact same HEAD/Version!
	st.OnSuspend()
	tt.Frame()
	st.OnResume()
	sOnline := sig.Peek()
	sOnline.Hosts = append([]runtime.HostSnapshot(nil), sOnline.Hosts...)
	sOnline.Hosts[0].Status = app.HostOnline
	sOnline.CanWrite = true
	sig.Set(sOnline)
	tt.Frame()

	if len(calls) != 1 || calls[0].Search != "timeout" {
		t.Fatalf("pendingHistoryFilter must survive suspend and dispatch on resume+reconnect, got %+v", calls)
	}
	if st.HistorySearchInput.Peek() != "timeout" {
		t.Fatalf("HistorySearchInput = %q, want \"timeout\"", st.HistorySearchInput.Peek())
	}
}

func TestAstraR3_4_ExplicitTapOnFallbackSelectedSameRepoPersistsOnceToDisk(t *testing.T) {
	savedB := app.RepoKey{HostID: "lin-1", Path: "/srv/grove"}
	repoA := app.RepoKey{HostID: "mac-1", Path: "/Users/dev/grove"}
	st := views.NewUIState(true)
	st.LastRepoKey.Set(savedB)
	var diskSaves []app.RepoKey
	st.OnSaveLastRepo = func(k app.RepoKey) error { diskSaves = append(diskSaves, k); return nil }

	// Host B offline -> auto-fallback selects Host A without clobbering disk!
	s0 := mobile.State{
		Hosts: []runtime.HostSnapshot{
			{
				Meta:   app.HostMeta{ID: "mac-1", Name: "MacBook Pro"},
				Status: app.HostOnline,
				Repos:  []model.RepoSummary{{Path: repoA.Path, Name: "grove", Branch: "main"}},
			},
			{
				Meta:   app.HostMeta{ID: "lin-1", Name: "dev-linux"},
				Status: app.HostOffline,
			},
		},
	}
	sig := ui.NewSignalFunc(s0, nil)
	act := mobile.Actions{
		Select: func(k app.RepoKey) error {
			next := sig.Peek()
			next.Target = mobile.Target{Key: k, Branch: "main", Version: 1}
			next.Repo = model.RepoSummary{Path: k.Path, Name: "grove", Branch: "main"}
			sig.Set(next)
			return nil
		},
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	if sig.Peek().Target.Key != repoA || len(diskSaves) != 0 {
		t.Fatalf("auto fallback should select repoA without writing disk; target=%+v diskSaves=%+v", sig.Peek().Target.Key, diskSaves)
	}

	// User explicitly taps already-selected Repo A in Workspace Drawer -> persists A to disk ONCE!
	st.DrawerOpen.Set(true)
	tt.Frame()
	if err := tt.Click("grove main"); err != nil {
		t.Fatalf("tap fallback repoA in Drawer: %v", err)
	}
	tt.Frame()
	if len(diskSaves) != 1 || diskSaves[0] != repoA || st.LastRepoKey.Peek() != repoA {
		t.Fatalf("explicit tap on fallback repoA must persist A once; diskSaves=%+v sig=%+v", diskSaves, st.LastRepoKey.Peek())
	}

	// Tapping Repo A a second time must NOT redundantly re-save!
	st.DrawerOpen.Set(true)
	tt.Frame()
	if err := tt.Click("grove main"); err != nil {
		t.Fatalf("second tap repoA in Drawer: %v", err)
	}
	tt.Frame()
	if len(diskSaves) != 1 {
		t.Fatalf("repeated same-repo tap must not redundantly re-save, got %+v", diskSaves)
	}
}

func TestAstraR3_5_CreateWorktreeQuickSelectUsesCheckoutLocalNameAndExcludesPrunable(t *testing.T) {
	s0 := makeFixtureState()
	s0.Branches = []model.BranchInfo{
		{Name: "feat/reconnect", FullRef: "refs/heads/feat/reconnect", IsCurrent: true},
		{Name: "heads/topic", FullRef: "refs/heads/topic"},         // tag-colliding, already checked out in active worktree!
		{Name: "prunable-br", FullRef: "refs/heads/prunable-br"},   // only on a prunable worktree -> MUST be available!
		{Name: "free-branch", FullRef: "refs/heads/free-branch"},   // clean available branch
	}
	s0.Repo.Worktrees = []model.WorktreeInfo{
		{Path: s0.Target.Key.Path, Branch: "feat/reconnect", IsMain: false},
		{Path: "/Users/dev/grove-topic", Branch: "topic", IsPrunable: false},
		{Path: "/Users/dev/grove-gone", Branch: "prunable-br", IsPrunable: true},
	}
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.OpenSheet(views.SheetCreateWorktree, s0.Target)

	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
	}, 390, 916)
	tt.Frame()

	// Tag-colliding heads/topic checked out as "topic" in active worktree MUST be excluded!
	if _, bad := tt.Find("heads/topic"); bad {
		t.Fatal("tag-colliding branch heads/topic already checked out in active worktree must be excluded")
	}
	if _, bad := tt.Find("topic"); bad {
		t.Fatal("active worktree branch topic must be excluded from quick-select")
	}
	// Prunable worktree MUST NOT hide prunable-br!
	if _, ok := tt.Find("prunable-br"); !ok {
		t.Fatal("prunable worktree must not falsely hide available branch prunable-br")
	}
	if _, ok := tt.Find("free-branch"); !ok {
		t.Fatal("expected available branch free-branch in quick-select")
	}
}

func TestAstraR4_1_CreateWorktreeQuickSelectPreservesExactFullRefAndClearsOnEditOrNewToggle(t *testing.T) {
	s0 := makeFixtureState()
	s0.Branches = []model.BranchInfo{
		{Name: "feat/reconnect", FullRef: "refs/heads/feat/reconnect", IsCurrent: true},
		{Name: "topic", FullRef: "refs/heads/topic"},
		{Name: "refs/heads/topic", FullRef: "refs/heads/refs/heads/topic"},
	}
	s0.Repo.Worktrees = []model.WorktreeInfo{
		{Path: s0.Target.Key.Path, Branch: "feat/reconnect", IsMain: true},
	}

	type createCall struct {
		branch    string
		path      string
		newBranch bool
	}
	var calls []createCall
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	act := mobile.Actions{
		CreateWorktree: func(_ mobile.Target, branch, wtPath string, newBranch bool) {
			calls = append(calls, createCall{branch: branch, path: wtPath, newBranch: newBranch})
		},
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 916)

	// 1. Click literal "refs/heads/topic" chip -> submit passes exact "refs/heads/refs/heads/topic".
	st.WTBranchInput.Set("")
	st.WTPathInput.Set("")
	st.WTNewBranch.Set(true)
	st.OpenSheet(views.SheetCreateWorktree, s0.Target)
	tt.Frame()

	if err := tt.Click("refs/heads/topic"); err != nil {
		t.Fatalf("click literal refs/heads/topic chip: %v", err)
	}
	tt.Frame()
	if st.WTBranchInput.Peek() != "refs/heads/topic" || st.WTBranchRef.Peek() != "refs/heads/refs/heads/topic" {
		t.Fatalf("chip click state = (input=%q, ref=%q), want (refs/heads/topic, refs/heads/refs/heads/topic)", st.WTBranchInput.Peek(), st.WTBranchRef.Peek())
	}
	if err := tt.Click("Create Worktree"); err != nil {
		t.Fatalf("submit create worktree: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0].branch != "refs/heads/refs/heads/topic" || calls[0].newBranch {
		t.Fatalf("expected exact FullRef refs/heads/refs/heads/topic with newBranch=false, got %+v", calls)
	}

	// 2. Toggling "Create a new branch" ON clears stored FullRef (and toggling OFF again must not resurrect it).
	st.WTBranchInput.Set("")
	st.WTPathInput.Set("")
	st.WTNewBranch.Set(true)
	st.OpenSheet(views.SheetCreateWorktree, s0.Target)
	tt.Frame()

	if err := tt.Click("refs/heads/topic"); err != nil {
		t.Fatalf("click literal chip (toggle case): %v", err)
	}
	tt.Frame()
	if err := tt.Click("Create a new branch"); err != nil {
		t.Fatalf("toggle Create a new branch ON: %v", err)
	}
	tt.Frame()
	if !st.WTNewBranch.Peek() {
		t.Fatal("expected WTNewBranch=true after toggling Create a new branch ON")
	}
	if st.WTBranchRef.Peek() != "" {
		t.Fatalf("toggling Create a new branch ON must clear WTBranchRef, got %q", st.WTBranchRef.Peek())
	}
	if err := tt.Click("Create a new branch"); err != nil {
		t.Fatalf("toggle Create a new branch OFF: %v", err)
	}
	tt.Frame()
	if st.WTNewBranch.Peek() {
		t.Fatal("expected WTNewBranch=false after toggling Create a new branch OFF")
	}
	if err := tt.Click("Create Worktree"); err != nil {
		t.Fatalf("submit after toggle OFF: %v", err)
	}
	tt.Frame()
	if len(calls) != 2 || calls[1].branch != "refs/heads/topic" || calls[1].newBranch {
		t.Fatalf("after clearing ref via toggle, submit must use input text refs/heads/topic, got %+v", calls)
	}

	// 3. Typing in branch input clears stored FullRef and submits edited text.
	st.WTBranchInput.Set("")
	st.WTPathInput.Set("")
	st.WTNewBranch.Set(true)
	st.OpenSheet(views.SheetCreateWorktree, s0.Target)
	tt.Frame()

	if err := tt.Click("refs/heads/topic"); err != nil {
		t.Fatalf("click literal chip (type case): %v", err)
	}
	tt.Frame()
	if err := tt.Click("Worktree branch name"); err != nil {
		t.Fatalf("focus Worktree branch name: %v", err)
	}
	tt.Type("-custom")
	tt.Frame()
	if st.WTBranchRef.Peek() != "" {
		t.Fatalf("typing into Worktree branch name must clear WTBranchRef, got %q", st.WTBranchRef.Peek())
	}
	if err := tt.Click("Create Worktree"); err != nil {
		t.Fatalf("submit after typing: %v", err)
	}
	tt.Frame()
	if len(calls) != 3 || calls[2].branch != "refs/heads/topic-custom" || calls[2].newBranch {
		t.Fatalf("after editing input, submit must use edited text, got %+v", calls)
	}
}

func TestAstraR4_2_SaveLastRepoRetriesAfterErrorAndDeduplicatesAfterSuccess(t *testing.T) {
	savedB := app.RepoKey{HostID: "lin-1", Path: "/srv/grove"}
	repoA := app.RepoKey{HostID: "mac-1", Path: "/Users/dev/grove"}
	st := views.NewUIState(true)
	st.LastRepoKey.Set(savedB)

	attempts := 0
	st.OnSaveLastRepo = func(k app.RepoKey) error {
		attempts++
		if k != repoA {
			t.Errorf("unexpected save key %+v, want %+v", k, repoA)
		}
		if attempts == 1 {
			return errors.New("disk full")
		}
		return nil
	}

	s0 := mobile.State{
		Target: mobile.Target{Key: repoA, Branch: "main", Version: 1},
		Repo:   model.RepoSummary{Path: repoA.Path, Name: "grove", Branch: "main"},
		Hosts: []runtime.HostSnapshot{
			{
				Meta:   app.HostMeta{ID: "mac-1", Name: "MacBook Pro"},
				Status: app.HostOnline,
				Repos:  []model.RepoSummary{{Path: repoA.Path, Name: "grove", Branch: "main"}},
			},
		},
	}
	sig := ui.NewSignalFunc(s0, nil)
	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// 1st click: OnSaveLastRepo fails -> must NOT cache lastSavedDiskRepo!
	st.DrawerOpen.Set(true)
	tt.Frame()
	if err := tt.Click("grove main"); err != nil {
		t.Fatalf("1st tap repoA: %v", err)
	}
	tt.Frame()
	if attempts != 1 {
		t.Fatalf("1st tap attempts = %d, want 1", attempts)
	}

	// 2nd click: retries OnSaveLastRepo and succeeds!
	st.DrawerOpen.Set(true)
	tt.Frame()
	if err := tt.Click("grove main"); err != nil {
		t.Fatalf("2nd tap repoA: %v", err)
	}
	tt.Frame()
	if attempts != 2 {
		t.Fatalf("2nd tap after write failure must retry SaveLastRepo; attempts = %d, want 2", attempts)
	}

	// 3rd click: after successful write, deduplicates!
	st.DrawerOpen.Set(true)
	tt.Frame()
	if err := tt.Click("grove main"); err != nil {
		t.Fatalf("3rd tap repoA: %v", err)
	}
	tt.Frame()
	if attempts != 2 {
		t.Fatalf("3rd tap after successful write must deduplicate; attempts = %d, want 2", attempts)
	}
}

func TestPushConfirmSheetBranchTargetsTagsAndForce(t *testing.T) {
	key := app.RepoKey{HostID: "mac-1", Path: "/work/grove-wt"}
	s0 := mobile.State{
		Target:   mobile.Target{Key: key, Branch: "feature/wt", Version: 1},
		Repo:     model.RepoSummary{Path: key.Path, Name: "grove", Branch: "feature/wt", Ahead: 1},
		Upstream: "origin/feature/wt",
		CanWrite: true,
		CanPush:  true,
		Hosts:    []runtime.HostSnapshot{{Meta: app.HostMeta{ID: "mac-1", Name: "MacBook Pro"}, Status: app.HostOnline}},
		Branches: []model.BranchInfo{
			{FullRef: "refs/heads/feature/wt", Name: "feature/wt", IsCurrent: true, Upstream: "origin/feature/wt", UpstreamRef: "refs/remotes/origin/feature/wt", Ahead: 1},
			{FullRef: "refs/heads/topic", Name: "topic", Ahead: 2},
			{FullRef: "refs/remotes/origin/feature/wt", Name: "origin/feature/wt", IsRemote: true},
			{FullRef: "refs/remotes/origin/develop", Name: "origin/develop", IsRemote: true},
		},
	}
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	var gotTarget mobile.Target
	var gotOpts diff.PushOptions
	var calls int
	act := mobile.Actions{
		PushWithOptions: func(tgt mobile.Target, opts diff.PushOptions) {
			gotTarget, gotOpts = tgt, opts
			calls++
		},
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// Open Push sheet from Refs tab for `topic` -> pre-selects `topic` and `origin/topic` (`new (-u)`).
	st.PreparePushSheet(s0, "refs/heads/topic")
	st.OpenSheet(views.SheetPushConfirm, s0.Target)
	tt.Frame()
	if !tt.HasText("origin/topic") || !tt.HasText("new (-u)") {
		t.Fatal("Push sheet did not default to origin/topic (new -u) for selected branch")
	}
	if tt.HasText("Rewrites remote history") {
		t.Fatal("Force push danger callout should stay hidden until armed")
	}

	// Expand destination picker, pick origin/develop, enable Push all tags and Force push, then confirm.
	if err := tt.Click("Push destination"); err != nil {
		t.Fatalf("expand Push destination picker: %v", err)
	}
	tt.Frame()
	if err := tt.Click("origin/develop"); err != nil {
		t.Fatalf("select origin/develop: %v", err)
	}
	tt.Frame()
	st.PushAllTags.Set(true)
	st.PushForce.Set(true)
	tt.Frame()
	if !tt.HasText("Rewrites remote history") {
		t.Fatal("Force push danger callout did not appear when armed")
	}
	if err := tt.Click("Force Push · MacBook Pro · origin/develop"); err != nil {
		t.Fatalf("click Force Push: %v", err)
	}
	tt.Frame()
	if calls != 1 || gotTarget != s0.Target {
		t.Fatalf("calls=%d target=%+v", calls, gotTarget)
	}
	if gotOpts.Branch != "topic" || gotOpts.Remote != "origin" || gotOpts.RemoteBranch != "develop" || !gotOpts.PushAllTags || !gotOpts.ForceWithLease || gotOpts.SetUpstream {
		t.Fatalf("gotOpts = %+v", gotOpts)
	}
	if st.PushForce.Peek() {
		t.Fatal("closing Push sheet must reset PushForce")
	}
	if !st.PushAllTags.Peek() || !st.Restorable().PushAllTags.Peek() {
		t.Fatal("PushAllTags must persist in RestorableState across Push sheet close/reopen")
	}
}
