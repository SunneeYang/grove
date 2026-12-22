package views_test

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grove/cmd/grove-mobile/views"
	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
	"grove/internal/mobile"
	"grove/internal/remote/runtime"

	"github.com/egoist/mygo/ui"
)

func makeSamplePNG(bg, accent color.NRGBA) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 96, 96))
	for y := range 96 {
		for x := range 96 {
			c := bg
			if x >= 20 && x < 76 && y >= 20 && y < 76 {
				c = accent
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func makeFixtureState() mobile.State {
	keyWT := app.RepoKey{HostID: "mac-1", Path: "/Users/dev/grove-wt-reconnect"}
	now := time.Now()
	return mobile.State{
		Hosts: []runtime.HostSnapshot{
			{
				Meta:   app.HostMeta{ID: "mac-1", Name: "MacBook Pro", OS: "darwin", Arch: "arm64", Address: "macbook.local:7342", Version: "0.7.0"},
				Status: app.HostOnline,
				Repos: []model.RepoSummary{
					{
						ID: "r1", Name: "grove", Path: "/Users/dev/grove", Branch: "main", Behind: 1, WorktreeCount: 3,
						Worktrees: []model.WorktreeInfo{
							{Path: "/Users/dev/grove", Branch: "main", IsMain: true},
							{Path: "/Users/dev/grove-wt-reconnect", Branch: "feat/reconnect", IsDirty: true},
							{Path: "/Users/dev/grove-wt-clean", Branch: "fix/scroll", IsDirty: false},
						},
					},
					{ID: "r2", Name: "gridiff", Path: "/Users/dev/gridiff", Branch: "main", UnstagedCount: 2, Ahead: 1},
				},
			},
			{
				Meta:   app.HostMeta{ID: "lin-1", Name: "dev-linux", OS: "linux", Arch: "amd64", Address: "dev-linux.local:7342", Version: "0.7.0"},
				Status: app.HostOnline,
				Repos: []model.RepoSummary{
					{ID: "r3", Name: "grove", Path: "/srv/grove", Branch: "main", Behind: 2},
				},
			},
			{
				Meta:      app.HostMeta{ID: "win-1", Name: "Studio-PC", OS: "windows", Arch: "amd64", Address: "studio.local:7342"},
				Status:    app.HostOffline,
				LastError: "connection refused",
				Repos: []model.RepoSummary{
					{ID: "r4", Name: "design", Path: `D:\design`, Branch: "master", UnstagedCount: 1},
				},
			},
		},
		Pinned: map[app.RepoKey]bool{keyWT: true},
		Target: mobile.Target{Key: keyWT, Branch: "feat/reconnect", Head: "d83fa52abcdef", Version: 7},
		Repo: model.RepoSummary{
			ID: "r1-wt", Name: "grove", Path: keyWT.Path, Branch: "feat/reconnect", Ahead: 2, Behind: 0,
			StagedCount: 2, UnstagedCount: 4,
			Worktrees: []model.WorktreeInfo{
				{Path: "/Users/dev/grove", Branch: "main", IsMain: true},
				{Path: keyWT.Path, Branch: "feat/reconnect", IsDirty: true},
				{Path: "/Users/dev/grove-wt-clean", Branch: "fix/scroll", IsDirty: false},
			},
		},
		Changes: []mobile.Change{
			{
				Path:        "internal/remote/backoff.go",
				Staged:      &model.FileChange{Path: "internal/remote/backoff.go", Status: "A", Staged: true, Additions: 20},
				StagedHunks: 1, UnstagedHunks: 0,
			},
			{
				Path:        "internal/remote/client.go",
				Staged:      &model.FileChange{Path: "internal/remote/client.go", Status: "M", Staged: true, Additions: 5, Deletions: 3},
				Unstaged:    &model.FileChange{Path: "internal/remote/client.go", Status: "M", Staged: false, Additions: 2, Deletions: 1},
				StagedHunks: 1, UnstagedHunks: 2,
			},
			{
				Path:        "internal/remote/session.go",
				Unstaged:    &model.FileChange{Path: "internal/remote/session.go", Status: "M", Staged: false, Additions: 8, Deletions: 3},
				StagedHunks: 0, UnstagedHunks: 2,
			},
			{
				Path:        "config/hosts.csv",
				Unstaged:    &model.FileChange{Path: "config/hosts.csv", Status: "M", Staged: false, Additions: 3, Deletions: 3},
				StagedHunks: 0, UnstagedHunks: 1,
			},
			{
				Path:        "assets/icon/grove.png",
				Unstaged:    &model.FileChange{Path: "assets/icon/grove.png", Status: "M", Staged: false, IsBinary: true},
				StagedHunks: 0, UnstagedHunks: 1,
			},
			{
				Path:        "notes/scratch.txt",
				Unstaged:    &model.FileChange{Path: "notes/scratch.txt", Status: "??", Staged: false, Additions: 4},
				StagedHunks: 0, UnstagedHunks: 1,
			},
		},
		Branches: []model.BranchInfo{
			{Name: "feat/reconnect", IsCurrent: true, Upstream: "origin/feat/reconnect", Ahead: 2, HeadSHA: "d83fa52"},
			{Name: "main", Upstream: "origin/main", HeadSHA: "8a239f0"},
		},
		Upstream: "origin/feat/reconnect",
		CanWrite: true,
		CanPush:  true,
		CanAmend: true,
		Updated:  now,
		Graph: []model.CommitItem{
			{
				Hash: "d83fa52000000001", ShortHash: "d83fa52", Author: "Lin", Date: now.Add(-8 * time.Minute),
				Subject: "Tune timeouts and error messages", Refs: []string{"HEAD -> feat/reconnect"},
				Graph: &model.CommitGraphRow{Lane: 0, Color: 0, IsHead: true, ActiveLanes: 2, Outgoing: []model.GraphEdge{{FromLane: 0, ToLane: 0, Color: 0}}},
			},
			{
				Hash: "8a239f0000000002", ShortHash: "8a239f0", Author: "Lin", Date: now.Add(-26 * time.Minute),
				Subject: "Reconnect to remote hosts automatically", Refs: []string{"origin/feat/reconnect"},
				Graph: &model.CommitGraphRow{Lane: 0, Color: 0, ActiveLanes: 2, Incoming: []model.GraphEdge{{FromLane: 0, ToLane: 0, Color: 0}}, Outgoing: []model.GraphEdge{{FromLane: 0, ToLane: 0, Color: 0}, {FromLane: 0, ToLane: 1, Color: 1}}},
			},
			{
				Hash: "d2e35b6000000003", ShortHash: "d2e35b6", Author: "Yang", Date: now.Add(-1 * time.Hour),
				Subject: "Merge branch feat/peer", Refs: []string{"tag: v0.6.2"},
				Graph: nil, // explicitly test nil Graph resilience
			},
		},
		More: true,
	}
}

func makeCodeDiff() *model.FileDiff {
	return &model.FileDiff{
		Kind:   model.DiffKindText,
		Path:   "internal/remote/session.go",
		Status: "M",
		Structure: &model.StructuralDiff{
			Mode:            "structural",
			Language:        "go",
			FormattingHunks: []int{1},
			Moves: []model.MovedBlock{
				{Kind: "func", Name: "wait", OldStart: 67, OldEnd: 72, NewStart: 70, NewEnd: 75, Modified: true},
			},
		},
		Hunks: []model.DiffHunk{
			{
				Header:   "@@ -38,8 +38,11 @@ func (s *Session) Connect() error",
				Scope:    "Connect()",
				OldStart: 38, OldCount: 8, NewStart: 38, NewCount: 11,
				Lines: []model.DiffLine{
					{Kind: model.DiffContext, OldLine: 38, NewLine: 38, Text: "func (s *Session) Connect() error {"},
					{Kind: model.DiffAddition, NewLine: 39, Text: "    ctx, cancel := s.timeout()"},
					{Kind: model.DiffAddition, NewLine: 40, Text: "    defer cancel()"},
					{Kind: model.DiffDeletion, OldLine: 39, Text: "    conn, err := s.dial()"},
					{Kind: model.DiffAddition, NewLine: 41, Text: "    conn, err := s.dial(ctx)"},
					{Kind: model.DiffContext, OldLine: 40, NewLine: 42, Text: "    if err != nil {"},
					{Kind: model.DiffDeletion, OldLine: 41, Text: "        return err"},
					{Kind: model.DiffAddition, NewLine: 43, Text: "        return s.retry(ctx, err)"},
					{Kind: model.DiffContext, OldLine: 42, NewLine: 44, Text: "    }"},
				},
			},
			{
				Header:   "@@ -67,5 +70,6 @@ func (s *Session) wait()",
				Scope:    "wait()",
				OldStart: 67, OldCount: 5, NewStart: 70, NewCount: 6,
				Lines: []model.DiffLine{
					{Kind: model.DiffContext, OldLine: 67, NewLine: 70, Text: "func (s *Session) wait() {"},
					{Kind: model.DiffDeletion, OldLine: 68, Text: "    time.Sleep(time.Second)"},
					{Kind: model.DiffAddition, NewLine: 71, Text: "    delay := s.backoff.Next()"},
					{Kind: model.DiffAddition, NewLine: 72, Text: "    time.Sleep(delay)"},
					{Kind: model.DiffContext, OldLine: 69, NewLine: 73, Text: "}"},
				},
			},
		},
	}
}

func makeTableDiff() *model.FileDiff {
	return &model.FileDiff{
		Kind: model.DiffKindTable,
		Path: "config/hosts.csv",
		Hunks: []model.DiffHunk{
			{Header: "@@ -1,4 +1,4 @@", OldStart: 1, OldCount: 4, NewStart: 1, NewCount: 4, Lines: []model.DiffLine{
				{Kind: model.DiffDeletion, OldLine: 2, Text: "macbook,5,2,true"},
				{Kind: model.DiffAddition, NewLine: 2, Text: "macbook,15,5,true"},
			}},
		},
		Table: &model.TableDiff{
			Sheets: []model.TableSheetDiff{
				{
					Name: "hosts", KeyColumn: "name", Status: "~", HeaderMode: "standard",
					Added: 1, Removed: 1, Modified: 2,
					Columns: []model.TableColumn{
						{Name: "name"}, {Name: "timeout"}, {Name: "maxRetry"}, {Name: "enabled"},
					},
					Rows: []model.TableRow{
						{Key: "macbook", Status: "~", OldRow: 2, NewRow: 2, Cells: []model.TableCell{{Old: "macbook", New: "macbook"}, {Old: "5", New: "15", Changed: true}, {Old: "2", New: "5", Changed: true}, {Old: "true", New: "true"}}},
						{Key: "linux", Status: "~", OldRow: 3, NewRow: 3, Cells: []model.TableCell{{Old: "linux", New: "linux"}, {Old: "10", New: "20", Changed: true}, {Old: "3", New: "6", Changed: true}, {Old: "true", New: "true"}}},
						{Key: "studio", Status: "=", OldRow: 4, NewRow: 4, Cells: []model.TableCell{{Old: "studio", New: "studio"}, {Old: "30", New: "30"}, {Old: "3", New: "3"}, {Old: "false", New: "false"}}},
						{Key: "legacy", Status: "-", OldRow: 5, Cells: []model.TableCell{{Old: "legacy"}, {Old: "15"}, {Old: "2"}, {Old: "false"}}},
						{Key: "mini", Status: "+", NewRow: 5, Cells: []model.TableCell{{New: "mini"}, {New: "12"}, {New: "4"}, {New: "true"}}},
					},
				},
				{Name: "routes", KeyColumn: "id", Status: "=", Columns: []model.TableColumn{{Name: "id"}}},
			},
		},
	}
}

func makeImageDiff() *model.FileDiff {
	oldPNG := makeSamplePNG(color.NRGBA{0x0F, 0x4C, 0x46, 0xFF}, color.NRGBA{0x14, 0xB8, 0xA6, 0xFF})
	newPNG := makeSamplePNG(color.NRGBA{0x0A, 0x39, 0x36, 0xFF}, color.NRGBA{0x5E, 0xEA, 0xD4, 0xFF})
	diffPNG := makeSamplePNG(color.NRGBA{0x11, 0x12, 0x15, 0xFF}, color.NRGBA{0xF8, 0x71, 0x71, 0xFF})
	return &model.FileDiff{
		Kind: model.DiffKindImage,
		Path: "assets/icon/grove.png",
		Image: &model.ImageDiff{
			Old:            &model.ImageSide{Data: oldPNG, Format: "png", Width: 96, Height: 96, ByteSize: 69632},
			New:            &model.ImageSide{Data: newPNG, Format: "png", Width: 96, Height: 96, ByteSize: 62464},
			DiffPNG:        diffPNG,
			ChangedPixels:  2048,
			TotalPixels:    9216,
			ChangedPercent: 22.22,
		},
	}
}

func TestAdaptiveLayoutMath(t *testing.T) {
	if views.IsUnfolded(390) || views.IsUnfolded(599) {
		t.Fatal("width < 600 must be Compact")
	}
	if !views.IsUnfolded(600) || !views.IsUnfolded(733) || !views.IsUnfolded(838) || !views.IsUnfolded(945) {
		t.Fatal("width >= 600 must be Unfolded")
	}

	// Narrow 600–682dp clamps to 210dp without clobbering preferred width
	if got := views.ConstrainMasterWidth(320, 600); got != 210 {
		t.Fatalf("width=600 master = %v, want 210", got)
	}
	// 733dp: max master = min(360, 733 - 56 - 1 - 420) = 256
	if got := views.ConstrainMasterWidth(340, 733); got != 256 {
		t.Fatalf("width=733 master = %v, want 256", got)
	}
	// 838dp: default master 220 leaves 838 - 56 - 220 - 1 = 561dp (>= 560 => unlocks Split Diff by default!)
	cw838 := views.DiffCanvasWidth(838, views.DefaultMasterWidth, true, false)
	if cw838 != 561 || !views.CanSideBySide(cw838) {
		t.Fatalf("838 default split canvas = %v, want 561 (>=560 side-by-side)", cw838)
	}
	// 838dp Focus Diff: 838 - 56 = 782dp (>= 560 => allows split)
	if !views.CanSideBySide(views.DiffCanvasWidth(838, views.DefaultMasterWidth, true, true)) {
		t.Fatal("838 focus diff must allow side-by-side")
	}
	// 733dp Focus Diff: 733 - 56 = 677dp (>= 560 => allows split)
	if !views.CanSideBySide(views.DiffCanvasWidth(733, views.DefaultMasterWidth, true, true)) {
		t.Fatal("733 focus diff must allow side-by-side")
	}
	// 945dp default split: 945 - 56 - 220 - 1 = 668dp (>= 560 => allows split)
	if cw945 := views.DiffCanvasWidth(945, views.DefaultMasterWidth, true, false); cw945 != 668 || !views.CanSideBySide(cw945) {
		t.Fatalf("945 split canvas = %v, want 668 (>=560 side-by-side)", cw945)
	}
}

func TestCompactToUnfoldedPreservesSelectionDraftAndPreferredWidth(t *testing.T) {
	sig := ui.NewSignalFunc(makeFixtureState(), nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)
	st.SaveDraft(sig.Peek().Target.Key, "Fix reconnect backoff jitter")
	st.PreferredMaster.Set(310)

	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// Compact must NOT show 52dp nav rail, must show 4-tab bar
	if _, ok := tt.Find("Navigation rail"); ok {
		t.Fatal("Compact 390x844 must not render unfolded rail")
	}

	// Resize to Unfolded 838x945
	tt.Resize(838, 945)
	tt.Frame()
	if _, ok := tt.Find("Navigation rail"); !ok {
		t.Fatal("Unfolded 838x945 must render 52dp nav rail")
	}
	masterRect, ok := tt.Find("List pane")
	if !ok || masterRect.W != 310 {
		t.Fatalf("838x945 master rect = %+v (ok=%v), want width 310", masterRect, ok)
	}

	// Temporary narrow resize to 600x800 must clamp visual width to 210 WITHOUT overwriting PreferredMaster (310)
	tt.Resize(600, 800)
	tt.Frame()
	narrowRect, ok := tt.Find("List pane")
	if !ok || narrowRect.W != 210 {
		t.Fatalf("600x800 master rect = %+v (ok=%v), want width 210", narrowRect, ok)
	}
	if st.PreferredMaster.Peek() != 310 {
		t.Fatalf("PreferredMaster clobbered on narrow resize: got %v, want 310", st.PreferredMaster.Peek())
	}

	// Restoring 838x945 restores user's preferred 310dp width and preserves draft
	tt.Resize(838, 945)
	tt.Frame()
	restoredRect, _ := tt.Find("List pane")
	if restoredRect.W != 310 {
		t.Fatalf("restored 838x945 master width = %v, want 310", restoredRect.W)
	}
	if st.DraftFor(sig.Peek().Target.Key) != "Fix reconnect backoff jitter" {
		t.Fatalf("commit draft lost across resizes: %q", st.DraftFor(sig.Peek().Target.Key))
	}
}

func TestUnfoldedDrawerSelectionAndSplitterDragCollapseAndReset(t *testing.T) {
	s0 := makeFixtureState()
	s0.File = mobile.File{Path: "internal/remote/session.go"}
	s0.Diff = makeCodeDiff()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	var selectedRepo app.RepoKey
	var openedFile mobile.File
	var haptics int
	act := mobile.Actions{
		Select:   func(k app.RepoKey) error { selectedRepo = k; return nil },
		ShowFile: func(_ mobile.Target, f mobile.File, _ mobile.Options) { openedFile = f },
	}
	hooks := views.PlatformHooks{
		HapticLight: func() { haptics++ },
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, hooks)
	}, 838, 945)
	tt.Frame()

	// Open Workspace Drawer and select gridiff -> closes Drawer and lands immediately on TabHistory!
	if err := tt.Click("Open workspace"); err != nil {
		t.Fatalf("open workspace drawer: %v", err)
	}
	tt.Frame()
	if !st.DrawerOpen.Peek() {
		t.Fatal("expected DrawerOpen=true after clicking top capsule")
	}
	if err := tt.Click("gridiff main"); err != nil {
		t.Fatalf("click repo gridiff: %v", err)
	}
	tt.Frame()
	if selectedRepo.Path != "/Users/dev/gridiff" {
		t.Fatalf("Select not called with gridiff, got %+v", selectedRepo)
	}
	if st.DrawerOpen.Peek() {
		t.Fatal("selecting a repo in Workspace Drawer must close Drawer")
	}
	if st.Tab.Peek() != views.TabHistory {
		t.Fatalf("selecting a repo must land immediately on TabHistory, got %v", st.Tab.Peek())
	}
	if _, staleVisible := tt.Find("Commit d83fa52 Tune timeouts and error messages"); staleVisible {
		t.Fatal("stale repo history must stay hidden while target switch is pending")
	}

	// Simulate Select settling to gridiff, switch to TabChanges, open file diff
	sGridiff := s0
	sGridiff.Target = mobile.Target{Key: selectedRepo, Branch: "main", Head: "abc1234", Version: 8}
	sGridiff.Repo.Name = "gridiff"
	sGridiff.Repo.Path = selectedRepo.Path
	sig.Set(sGridiff)
	st.Tab.Set(views.TabChanges)
	tt.Frame()

	if err := tt.Click("View diff internal/remote/session.go"); err != nil {
		t.Fatalf("click file in changes pane: %v", err)
	}
	tt.Frame()
	if openedFile.Path != "internal/remote/session.go" || st.Tab.Peek() != views.TabChanges {
		t.Fatalf("expected file diff on TabChanges, got file=%+v tab=%v", openedFile, st.Tab.Peek())
	}

	// Drag touch splitter right +60dp from DefaultMasterWidth (220 -> 280)
	splitRect, ok := tt.Find("Resize list")
	if !ok {
		t.Fatal("splitter separator not found")
	}
	mid := ui.Point{X: splitRect.X + splitRect.W/2, Y: splitRect.Y + splitRect.H/2}
	tt.Drag(mid, ui.Point{X: mid.X + 60, Y: mid.Y})
	tt.Frame()
	if st.PreferredMaster.Peek() != 280 {
		t.Fatalf("after drag +60, PreferredMaster = %v, want 280", st.PreferredMaster.Peek())
	}

	// Double-click splitter resets to DefaultMasterWidth (220dp)
	splitRect, _ = tt.Find("Resize list")
	mid = ui.Point{X: splitRect.X + splitRect.W/2, Y: splitRect.Y + splitRect.H/2}
	tt.PressButton(mid, 0, 2)
	tt.ReleaseButton(mid, 0)
	tt.Frame()
	if st.PreferredMaster.Peek() != views.DefaultMasterWidth {
		t.Fatalf("after double-click reset, PreferredMaster = %v, want %v", st.PreferredMaster.Peek(), views.DefaultMasterWidth)
	}

	// Drag left past < 160dp threshold triggers haptic and snaps into Focus Diff mode!
	splitRect, _ = tt.Find("Resize list")
	mid = ui.Point{X: splitRect.X + splitRect.W/2, Y: splitRect.Y + splitRect.H/2}
	tt.Drag(mid, ui.Point{X: mid.X - 100, Y: mid.Y})
	tt.Frame()
	if !st.FocusDiff.Peek() {
		t.Fatal("dragging splitter < 160dp must snap into FocusDiff mode")
	}
	if haptics == 0 {
		t.Fatal("crossing < 160dp collapse threshold must trigger haptic light")
	}
	// Clicking rail icon exits FocusDiff
	if err := tt.Click("Changes"); err != nil {
		t.Fatalf("click rail tab: %v", err)
	}
	tt.Frame()
	if st.FocusDiff.Peek() {
		t.Fatal("clicking rail icon must exit FocusDiff mode")
	}
}

func TestStagingBulkCommitDraftBehindGuardAndDiscardProtection(t *testing.T) {
	s0 := makeFixtureState()
	s0.File = mobile.File{Path: "internal/remote/session.go"}
	s0.Diff = makeCodeDiff()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	var (
		stageAllCalls []bool
		hunkIdx       = -1
		discardTarget mobile.Target
		discardPath   string
		commitMsg     string
		commitPush    bool
		commitTarget  mobile.Target
	)
	act := mobile.Actions{
		StageAll: func(_ mobile.Target, unstage bool) { stageAllCalls = append(stageAllCalls, unstage) },
		Hunk:     func(_ mobile.Target, _ mobile.File, idx int) { hunkIdx = idx },
		Discard:  func(tgt mobile.Target, p string) { discardTarget, discardPath = tgt, p },
		Commit: func(tgt mobile.Target, msg string, _, push bool) {
			commitTarget, commitMsg, commitPush = tgt, msg, push
		},
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 838, 945)
	tt.Frame()

	// Bulk StageAll buttons display affected counts (2 staged, 5 unstaged)
	if err := tt.Click("Stage All (5)"); err != nil {
		t.Fatalf("click bulk stage all: %v", err)
	}
	if len(stageAllCalls) != 1 || stageAllCalls[0] != false {
		t.Fatalf("StageAll calls = %v, want [false]", stageAllCalls)
	}

	// Hunk staging button
	if err := tt.Click("Stage Hunk #1"); err != nil {
		t.Fatalf("click stage hunk: %v", err)
	}
	if hunkIdx != 0 {
		t.Fatalf("Hunk index = %d, want 0", hunkIdx)
	}

	// Unfolded right-pane inline Commit Dock: default push is OFF, draft is preserved, submits target
	st.SaveDraft(s0.Target.Key, "Improve reconnect retries and timeouts")
	tt.Frame()
	if err := tt.Click("Commit feat/reconnect · MacBook Pro"); err != nil {
		t.Fatalf("submit commit via inline dock: %v", err)
	}
	if commitMsg != "Improve reconnect retries and timeouts" || commitPush || commitTarget != s0.Target {
		t.Fatalf("commit call = (%q, push=%v, tgt=%+v)", commitMsg, commitPush, commitTarget)
	}

	// Simulate commit completion -> draft for that target clears automatically!
	s1 := sig.Peek()
	committed := s0.Target
	s1.Committed = &committed
	sig.Set(s1)
	tt.Frame()
	if got := st.DraftFor(s0.Target.Key); got != "" {
		t.Fatalf("draft should clear after State.Committed matches, got %q", got)
	}

	// Verify behind disables push in Commit sheet
	s2 := sig.Peek()
	s2.Repo.Behind = 3
	sig.Set(s2)
	st.SaveDraft(s2.Target.Key, "Test pushing when behind")
	st.CommitPush.Set(true) // even if toggled on previously, behind must block push!
	st.OpenSheet(views.SheetCommit, s2.Target)
	tt.Frame()
	if _, ok := tt.Find("Commit & Push on MacBook Pro · origin/feat/reconnect (↑3)"); ok {
		t.Fatal("push button must NOT be active when Behind > 0")
	}
	st.CloseSheet()
	tt.Frame()

	// File menu -> Discard 2nd confirmation captures target and only allows tracked unstaged files
	if err := tt.Click("File actions"); err != nil {
		t.Fatalf("open file menu: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Discard Unstaged Changes…"); err != nil {
		t.Fatalf("open discard confirm: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Discard · MacBook Pro"); err != nil {
		t.Fatalf("confirm discard: %v", err)
	}
	if discardPath != "internal/remote/session.go" || discardTarget != s2.Target {
		t.Fatalf("discard = (%q, %+v)", discardPath, discardTarget)
	}

	// Verify fully staged file cannot be discarded, while untracked file IS now discardable!
	if ok, _ := views.CanDiscardChange(s2, s2.Changes[0]); ok {
		t.Fatal("fully staged file must disable discard")
	}
	if ok, _ := views.CanDiscardChange(s2, s2.Changes[5]); !ok {
		t.Fatal("untracked file must allow discard in Proposal 2")
	}
	// Verify biometric protection blocks discard if biometric fails
	st.BiometricForDanger.Set(true)
	discardPath = ""
	hooksFailBio := views.PlatformHooks{
		AuthenticateBiometric: func(_ string, done func(error)) { done(errors.New("canceled")) },
	}
	ttBio := ui.NewTester(func() {
		views.Root(sig.Get, act, st, hooksFailBio)
	}, 390, 844)
	st.SheetFilePath = "internal/remote/session.go"
	st.OpenSheet(views.SheetDiscardConfirm, s2.Target)
	ttBio.Frame()
	_ = ttBio.Click("Discard · MacBook Pro")
	ttBio.Frame()
	if discardPath != "" {
		t.Fatal("failed biometric check must block discard")
	}
}

func TestHistoryReadOnlyLFSAskPassAndPairing(t *testing.T) {
	s0 := makeFixtureState()
	s0.Commit = &s0.Graph[0]
	s0.CommitFiles = []model.FileChange{{Path: "internal/remote/session.go", Status: "M", Additions: 8, Deletions: 3}}
	s0.File = mobile.File{Path: "internal/remote/session.go", Commit: s0.Graph[0].Hash}
	s0.Diff = makeCodeDiff()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabHistory)

	var (
		answeredID uint64
		answeredV  string
		pairedID   uint64
		lfsPulled  string
	)
	act := mobile.Actions{
		Answer:  func(id uint64, val string, _ bool) { answeredID, answeredV = id, val },
		Pair:    func(id uint64, _ string, _ []string) { pairedID = id },
		LFSPull: func(_ mobile.Target, p string) { lfsPulled = p },
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// History read-only diff MUST omit write actions (file menu, stage hunk, bottom stage dock)
	if _, ok := tt.Find("File actions"); ok {
		t.Fatal("read-only history diff must hide File More menu")
	}
	if _, ok := tt.Find("Stage Hunk #1"); ok {
		t.Fatal("read-only history diff must hide Stage Hunk button")
	}

	// Test LFS pointer card (working-copy diff belongs on TabChanges)
	st.Tab.Set(views.TabChanges)
	sLFS := s0
	sLFS.File = mobile.File{Path: "assets/hero.psd"}
	sLFS.Presence = lfs.PresencePointer
	sLFS.Diff = &model.FileDiff{
		Kind: model.DiffKindText,
		Path: "assets/hero.psd",
		Hunks: []model.DiffHunk{{Lines: []model.DiffLine{
			{Kind: model.DiffAddition, Text: "version https://git-lfs.github.com/spec/v1"},
			{Kind: model.DiffAddition, Text: "oid sha256:4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393"},
			{Kind: model.DiffAddition, Text: "size 12345678"},
		}}},
	}
	sig.Set(sLFS)
	tt.Frame()
	if err := tt.Click("Download LFS File on Host"); err != nil {
		t.Fatalf("click LFS pull: %v", err)
	}
	if lfsPulled != "assets/hero.psd" {
		t.Fatalf("LFSPull = %q, want assets/hero.psd", lfsPulled)
	}

	// Test Invitation fingerprint confirmation overlay
	sInv := s0
	sInv.Invitation = &mobile.Invitation{ID: 42, Address: "mac-mini.local:7342", Fingerprint: "9F7C8B40AC61523E"}
	sig.Set(sInv)
	tt.Frame()
	if err := tt.Click("Confirm Pairing"); err != nil {
		t.Fatalf("confirm pair: %v", err)
	}
	if pairedID != 42 {
		t.Fatalf("Pair ID = %d, want 42", pairedID)
	}

	// Test Reverse AskPass overlay
	sAP := s0
	sAP.Prompt = &mobile.Prompt{ID: 99, HostID: "mac-1", HostName: "MacBook Pro", Action: "git push", Text: "Password for https://github.com:", Secret: true}
	sig.Set(sAP)
	tt.Frame()
	st.AskPassInput.Set("ghp_secret_token")
	tt.Frame()
	if err := tt.Click("Submit Credentials"); err != nil {
		t.Fatalf("submit askpass: %v", err)
	}
	if answeredID != 99 || answeredV != "ghp_secret_token" {
		t.Fatalf("AskPass answer = (%d, %q)", answeredID, answeredV)
	}
	if st.AskPassInput.Peek() != "" {
		t.Fatal("AskPass input must be wiped immediately after submission")
	}
}

func TestViewportMatrixDarkAndLightAndOptionalCaptures(t *testing.T) {
	captureDir := os.Getenv("GROVE_MOBILE_CAPTURE_DIR")

	type scenario struct {
		name  string
		w, h  float32
		dark  bool
		setup func(*mobile.State, *views.UIState)
	}

	scenarios := []scenario{
		{
			name: "compact-390x844-dark-drawer",
			w:    390, h: 844, dark: true,
			setup: func(s *mobile.State, st *views.UIState) {
				st.Tab.Set(views.TabHistory)
				st.DrawerOpen.Set(true)
				s.File = mobile.File{}
			},
		},
		{
			name: "compact-390x844-light-changes",
			w:    390, h: 844, dark: false,
			setup: func(s *mobile.State, st *views.UIState) {
				st.Tab.Set(views.TabChanges)
				s.File = mobile.File{}
			},
		},
		{
			name: "cover-390x916-dark-code-diff",
			w:    390, h: 916, dark: true,
			setup: func(s *mobile.State, st *views.UIState) {
				st.Tab.Set(views.TabChanges)
				s.File = mobile.File{Path: "internal/remote/session.go"}
				s.Diff = makeCodeDiff()
			},
		},
		{
			name: "cover-390x916-dark-table-diff",
			w:    390, h: 916, dark: true,
			setup: func(s *mobile.State, st *views.UIState) {
				st.Tab.Set(views.TabChanges)
				s.File = mobile.File{Path: "config/hosts.csv"}
				s.Diff = makeTableDiff()
			},
		},
		{
			name: "cover-390x916-dark-image-diff",
			w:    390, h: 916, dark: true,
			setup: func(s *mobile.State, st *views.UIState) {
				st.Tab.Set(views.TabChanges)
				s.File = mobile.File{Path: "assets/icon/grove.png"}
				s.Diff = makeImageDiff()
			},
		},
		{
			name: "narrow-split-600x800-light",
			w:    600, h: 800, dark: false,
			setup: func(s *mobile.State, st *views.UIState) {
				st.Tab.Set(views.TabChanges)
				s.File = mobile.File{Path: "internal/remote/session.go"}
				s.Diff = makeCodeDiff()
			},
		},
		{
			name: "fold-733x827-dark-refs-split",
			w:    733, h: 827, dark: true,
			setup: func(s *mobile.State, st *views.UIState) {
				st.Tab.Set(views.TabRefs)
				s.File = mobile.File{}
			},
		},
		{
			name: "fold-838x945-light-changes-diff",
			w:    838, h: 945, dark: false,
			setup: func(s *mobile.State, st *views.UIState) {
				st.Tab.Set(views.TabChanges)
				s.File = mobile.File{Path: "internal/remote/session.go"}
				s.Diff = makeCodeDiff()
			},
		},
		{
			name: "fold-945x838-dark-side-by-side",
			w:    945, h: 838, dark: true,
			setup: func(s *mobile.State, st *views.UIState) {
				st.Tab.Set(views.TabChanges)
				st.SplitMode.Set(true)
				s.File = mobile.File{Path: "internal/remote/session.go"}
				s.Diff = makeCodeDiff()
			},
		},
		{
			name: "compact-390x844-light-commit-sheet",
			w:    390, h: 844, dark: false,
			setup: func(s *mobile.State, st *views.UIState) {
				st.Tab.Set(views.TabChanges)
				s.File = mobile.File{}
				st.SaveDraft(s.Target.Key, "Retry after remote connection timeouts")
				st.OpenSheet(views.SheetCommit, s.Target)
			},
		},
		{
			name: "compact-390x844-light-history",
			w:    390, h: 844, dark: false,
			setup: func(s *mobile.State, st *views.UIState) {
				st.Tab.Set(views.TabHistory)
				s.File = mobile.File{}
				s.Commit = nil
			},
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			s := makeFixtureState()
			st := views.NewUIState(sc.dark)
			sc.setup(&s, st)
			sig := ui.NewSignalFunc(s, nil)

			tt := ui.NewTester(func() {
				views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
			}, sc.w, sc.h)
			tt.SetInsets(12, 0, 10, 0)
			tt.Frame()

			img := tt.Image()
			if img == nil || img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
				t.Fatalf("empty rendered frame for %s", sc.name)
			}
			// Verify frame is non-blank (contains multiple distinct colors)
			first := img.RGBAAt(0, 0)
			varied := false
			for y := 0; y < img.Bounds().Dy() && !varied; y += 8 {
				for x := 0; x < img.Bounds().Dx(); x += 8 {
					if img.RGBAAt(x, y) != first {
						varied = true
						break
					}
				}
			}
			if !varied {
				t.Fatalf("rendered frame for %s appears flat/blank", sc.name)
			}

			if captureDir != "" {
				out := filepath.Join(captureDir, "neon-"+sc.name+".png")
				var buf bytes.Buffer
				if err := png.Encode(&buf, img); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestViewportBoundsSafeAreaAndTouchTargets(t *testing.T) {
	// 1. Compact 390x844 History (default tab): top guardrail respects safe area top=12, 3-tab bottom bar fills down to 834
	{
		s := makeFixtureState()
		st := views.NewUIState(true)
		sig := ui.NewSignalFunc(s, nil)
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.SetInsets(12, 0, 10, 0)
		tt.Frame()

		rail, ok := tt.Find("Remote host indicator")
		if !ok || rail.Y < 11.5 || rail.Y > 12.5 || rail.H < 1.5 {
			t.Fatalf("390x844 guardrail rect = %+v (ok=%v), want y=12, h=2", rail, ok)
		}
		tabBar, ok := tt.Find("Bottom navigation")
		if !ok || tabBar.Y+tabBar.H < 833 || tabBar.Y+tabBar.H > 835 {
			t.Fatalf("390x844 bottom tab bar rect = %+v (ok=%v), want bottom flush at 834", tabBar, ok)
		}
		for _, lbl := range []string{"Open workspace", "History", "Changes", "Branches", "Sync Repository", "Refresh"} {
			r, ok := tt.Find(lbl)
			if !ok || r.H < 44 {
				t.Fatalf("touch target %q rect = %+v (ok=%v), want H >= 44", lbl, r, ok)
			}
		}
	}

	// 2. Compact 390x916 Code Diff: short content MUST NOT float bottom dock; long content MUST NOT push dock off-screen
	for _, longDiff := range []bool{false, true} {
		s := makeFixtureState()
		s.File = mobile.File{Path: "internal/remote/session.go"}
		d := makeCodeDiff()
		if longDiff {
			var lines []model.DiffLine
			for i := 1; i <= 120; i++ {
				lines = append(lines, model.DiffLine{Kind: model.DiffAddition, NewLine: i, Text: fmt.Sprintf("    line_%03d := computeValue(%d)", i, i)})
			}
			d.Hunks = append(d.Hunks, model.DiffHunk{Header: "@@ -100,0 +100,120 @@ long()", OldStart: 100, NewStart: 100, NewCount: 120, Lines: lines})
		}
		s.Diff = d
		st := views.NewUIState(true)
		st.Tab.Set(views.TabChanges)
		sig := ui.NewSignalFunc(s, nil)
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
		}, 390, 916)
		tt.SetInsets(12, 0, 10, 0)
		tt.Frame()

		dock, ok := tt.Find("Diff bar")
		// Bottom inset=10 sits below dock so dock.Y+dock.H must be 916 - 10 = 906!
		if !ok || dock.Y+dock.H < 905 || dock.Y+dock.H > 907 {
			t.Fatalf("390x916 (long=%v) diff dock rect = %+v (ok=%v), want bottom flush at 906", longDiff, dock, ok)
		}
		for _, lbl := range []string{"Stage Hunk #1", "+ Stage File", "Previous file", "Next file", "File actions"} {
			r, ok := tt.Find(lbl)
			if !ok || r.H < 44 {
				t.Fatalf("390x916 (long=%v) touch target %q rect = %+v (ok=%v), want H >= 44", longDiff, lbl, r, ok)
			}
		}
	}

	// 3. Unfolded 838x945 Changes + Diff: 52dp rail & commit dock fill down to 945 - bottomInset (935)
	{
		s := makeFixtureState()
		s.File = mobile.File{Path: "internal/remote/session.go"}
		s.Diff = makeCodeDiff()
		st := views.NewUIState(false)
		st.Tab.Set(views.TabChanges)
		sig := ui.NewSignalFunc(s, nil)
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
		}, 838, 945)
		tt.SetInsets(12, 0, 10, 0)
		tt.Frame()

		navRail, ok := tt.Find("Navigation rail")
		if !ok || navRail.W < 55.5 || navRail.W > 56.5 || navRail.Y+navRail.H < 934 || navRail.Y+navRail.H > 936 {
			t.Fatalf("838x945 nav rail rect = %+v (ok=%v), want w=56 bottom=935", navRail, ok)
		}
		commitDock, ok := tt.Find("Commit bar")
		if !ok || commitDock.Y+commitDock.H < 934 || commitDock.Y+commitDock.H > 936 {
			t.Fatalf("838x945 commit dock rect = %+v (ok=%v), want bottom=935", commitDock, ok)
		}
		if _, ok := tt.Find("Unstage All (2)"); !ok {
			t.Fatal("staged header must display clear repo-wide 'Unstage All (2)'")
		}
		if _, ok := tt.Find("Stage All (5)"); !ok {
			t.Fatal("unstaged header must display clear repo-wide 'Stage All (5)'")
		}
	}
}

func TestConfigHelpersAndFormatters(t *testing.T) {
	if got := views.FormatFingerprint("9f7c:8b40:ac61:523e"); got != "9F7C · 8B40 · AC61 · 523E" {
		t.Fatalf("FormatFingerprint = %q", got)
	}
	if base, dir := views.FileBaseAndDir("README.md"); base != "README.md" || dir != "Repository root" {
		t.Fatalf("FileBaseAndDir root = (%q, %q)", base, dir)
	}
	h := &runtime.HostSnapshot{Config: config.HostConfig{Name: "build-box"}, Status: app.HostReconnecting, RetryInSec: 4}
	if got := views.HostStatusLabel(h); !strings.Contains(got, "4s") {
		t.Fatalf("HostStatusLabel = %q", got)
	}
	if got := fmt.Sprint(views.FormatBytes(2048)); got != "2.0 KB" {
		t.Fatalf("FormatBytes = %q", got)
	}
}

func TestConflictBannerResolveBarAndSkip(t *testing.T) {
	s := makeFixtureState()
	s.Changes = []mobile.Change{
		{Path: "conflict.go", Unstaged: &model.FileChange{Path: "conflict.go", Status: "U", ConflictCode: "UU", Additions: 3}},
		{Path: "other.go", Unstaged: &model.FileChange{Path: "other.go", Status: "M", Additions: 1}},
	}
	s.Operation = model.RepoOperationState{
		InProgress:    false,
		HasConflicts:  true,
		ConflictFiles: []string{"conflict.go"},
		OursLabel:     "Working Tree",
		TheirsLabel:   "Stash",
	}

	var skipped int
	var resolvedPath string
	var resolvedKind model.ConflictResolution
	act := mobile.Actions{
		Skip: func(_ mobile.Target) { skipped++ },
		ResolveConflict: func(_ mobile.Target, path string, res model.ConflictResolution) {
			resolvedPath, resolvedKind = path, res
		},
	}

	sig := ui.NewSignalFunc(s, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 916)
	tt.Frame()

	// 1. Non-in-progress conflict (!InProgress && HasConflicts): banner visible without Continue/Skip/Abort.
	if _, ok := tt.Find("Unresolved conflicts · 1"); !ok {
		t.Fatal("missing Unresolved conflicts banner for non-in-progress conflict")
	}
	if _, ok := tt.Find("Continue operation"); ok {
		t.Fatal("non-in-progress conflict must not show Continue button")
	}
	if _, ok := tt.Find("Skip operation"); ok {
		t.Fatal("non-in-progress conflict must not show Skip button")
	}
	if _, ok := tt.Find("Abort operation"); ok {
		t.Fatal("non-in-progress conflict must not show Abort button")
	}

	// Dedicated Conflicts section above Unstaged; Stage All (1) counts ONLY non-conflicted unstaged files!
	if _, ok := tt.Find("Conflicts"); !ok {
		t.Fatal("missing dedicated Conflicts section")
	}
	if _, ok := tt.Find("Stage All (1)"); !ok {
		t.Fatal("expected Stage All (1) counting only non-conflicted other.go")
	}
	if _, ok := tt.Find("UU"); !ok {
		t.Fatal("expected 2-letter UU conflict code on conflicted row")
	}
	if _, ok := tt.Find("Mark conflict.go resolved"); ok {
		t.Fatal("conflicted row must not expose 1-tap Mark resolved quick button")
	}

	// Tapping trailing action opens Resolve Sheet (SheetFileMenu) without firing 1-tap resolve.
	if err := tt.Click("Resolve conflict.go"); err != nil {
		t.Fatalf("click Resolve conflict.go: %v", err)
	}
	tt.Frame()
	if resolvedPath != "" {
		t.Fatalf("trailing button resolved without confirmation: %q", resolvedPath)
	}
	if st.Sheet.Peek() != views.SheetFileMenu {
		t.Fatalf("expected SheetFileMenu, got %v", st.Sheet.Peek())
	}
	// Choosing Use Ours… pushes SheetResolveConfirm before writing!
	if err := tt.Click("Use Ours…"); err != nil {
		t.Fatalf("click Use Ours… in resolve sheet: %v", err)
	}
	tt.Frame()
	if st.Sheet.Peek() != views.SheetResolveConfirm {
		t.Fatalf("expected SheetResolveConfirm, got %v", st.Sheet.Peek())
	}
	if resolvedPath != "" {
		t.Fatal("Use Ours resolved before confirmation sheet submit")
	}
	if err := tt.Click("Use Ours · MacBook Pro"); err != nil {
		t.Fatalf("confirm Use Ours: %v", err)
	}
	tt.Frame()
	if resolvedPath != "conflict.go" || resolvedKind != model.ConflictOurs {
		t.Fatalf("confirmed resolve = (%q, %q)", resolvedPath, resolvedKind)
	}

	// 2. Rebase conflict: Skip opens SheetSkipConfirm (NOT 1-tap act.Skip!).
	sRebase := s
	sRebase.Operation = model.RepoOperationState{
		Kind:           model.OpRebase,
		InProgress:     true,
		HasConflicts:   true,
		ConflictFiles:  []string{"conflict.go"},
		CurrentSHA:     "deadbee",
		CurrentSubject: "feat: retry",
		OursLabel:      "main",
		TheirsLabel:    "topic",
	}
	sig.Set(sRebase)
	tt.Frame()
	if err := tt.Click("Skip operation"); err != nil {
		t.Fatalf("click Skip operation: %v", err)
	}
	tt.Frame()
	if skipped != 0 || st.Sheet.Peek() != views.SheetSkipConfirm {
		t.Fatalf("expected SheetSkipConfirm without immediate skip, got skipped=%d sheet=%v", skipped, st.Sheet.Peek())
	}
	if err := tt.Click("Skip Commit · MacBook Pro"); err != nil {
		t.Fatalf("confirm Skip Commit: %v", err)
	}
	tt.Frame()
	if skipped != 1 {
		t.Fatalf("Skip calls = %d, want 1", skipped)
	}

	// 3. Mobile conflict diff renders Summary | Ours | Theirs pill tabs (NO 3-Way!) and bottom Resolve file… button.
	sDiff := sRebase
	sDiff.File = mobile.File{Path: "conflict.go"}
	sDiff.Diff = makeCodeDiff()
	sDiff.Diff.Path = "conflict.go"
	sDiff.Diff.Status = "U"
	sDiff.Diff.Conflict = &model.ConflictDiff{
		Code:           "UU",
		Ours:           model.ConflictSide{Label: "main", ShortSHA: "1111111", BlobOID: "oid-1", ByteSize: 32},
		Theirs:         model.ConflictSide{Label: "topic", ShortSHA: "2222222", BlobOID: "oid-2", ByteSize: 36},
		Regions:        []model.ConflictRegion{{Index: 1, StartRow: 0, EndRow: 1, OursLines: 1, TheirsLines: 1}},
		Rows:           []model.ConflictAlignedRow{{Kind: "conflict", RegionIndex: 1, Ours: &model.ConflictCell{LineNum: 1, Text: "x := 1"}, Theirs: &model.ConflictCell{LineNum: 1, Text: "x := 2"}}},
		WorkingMarkers: 1,
	}
	sig.Set(sDiff)
	tt.Frame()
	if _, ok := tt.Find("Conflict tab Summary"); !ok {
		t.Fatal("missing Summary conflict pill tab")
	}
	if _, ok := tt.Find("Conflict tab Ours"); !ok {
		t.Fatal("missing Ours conflict pill tab")
	}
	if _, ok := tt.Find("Conflict tab Theirs"); !ok {
		t.Fatal("missing Theirs conflict pill tab")
	}
	if _, ok := tt.Find("3-Way"); ok {
		t.Fatal("mobile conflict view must not render 3-Way")
	}
	if _, ok := tt.Find("Discard hunk #1"); ok {
		t.Fatal("conflicted diff must hide Discard hunk button")
	}
	// Tap Resolve file… bottom button -> opens SheetFileMenu with Marker Guard ("Stage with markers…").
	if err := tt.Click("Resolve file…"); err != nil {
		t.Fatalf("click Resolve file…: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Stage with markers…"); !ok {
		t.Fatal("expected Marker Guard 'Stage with markers…' when WorkingMarkers > 0")
	}
	if err := tt.Click("Use Theirs…"); err != nil {
		t.Fatalf("click Use Theirs…: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Use Theirs · MacBook Pro"); err != nil {
		t.Fatalf("confirm Use Theirs: %v", err)
	}
	tt.Frame()
	if resolvedPath != "conflict.go" || resolvedKind != model.ConflictTheirs {
		t.Fatalf("diff sheet resolve = (%q, %q)", resolvedPath, resolvedKind)
	}

	// 4. P1 #2: Unverified binary conflict disables resolution actions BOTH from Diff AND from Changes list menu (Diff == nil)!
	resolvedPath, resolvedKind = "", ""
	sBinList := sRebase
	sBinList.Changes = []mobile.Change{
		{
			Path:            "blob.bin",
			Unstaged:        &model.FileChange{Path: "blob.bin", Status: "U", ConflictCode: "UU"},
			UnstagedProblem: "binary",
		},
	}
	sBinList.File = mobile.File{}
	sBinList.Diff = nil
	sig.Set(sBinList)
	tt.Frame()
	if err := tt.Click("File actions for blob.bin"); err != nil {
		t.Fatalf("open File actions for blob.bin with Diff==nil: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Binary conflicts must be resolved on desktop."); !ok {
		t.Fatal("expected binary conflict desktop explanation in list File actions sheet when Diff==nil")
	}
	_ = tt.Click("Use Ours…")
	tt.Frame()
	if st.Sheet.Peek() != views.SheetFileMenu || resolvedPath != "" {
		t.Fatalf("binary conflict Use Ours from list menu must stay disabled, sheet=%v resolved=%q", st.Sheet.Peek(), resolvedPath)
	}
	st.CloseAllSheets()
	tt.Frame()

	sBin := sRebase
	sBin.Changes = []mobile.Change{
		{Path: "blob.bin", Unstaged: &model.FileChange{Path: "blob.bin", Status: "U", ConflictCode: "UU", IsBinary: true}},
	}
	sBin.File = mobile.File{Path: "blob.bin"}
	sBin.Diff = &model.FileDiff{
		Path:     "blob.bin",
		Status:   "U",
		IsBinary: true,
		Conflict: &model.ConflictDiff{
			Code:        "UU",
			SummaryOnly: true,
			Ours:        model.ConflictSide{Label: "main", IsBinary: true, ByteSize: 128},
			Theirs:      model.ConflictSide{Label: "topic", IsBinary: true, ByteSize: 256},
		},
	}
	sig.Set(sBin)
	tt.Frame()
	if err := tt.Click("Resolve file…"); err != nil {
		t.Fatalf("click Resolve file… on binary conflict: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Binary conflicts must be resolved on desktop."); !ok {
		t.Fatal("expected binary conflict desktop explanation in resolve sheet")
	}
	_ = tt.Click("Use Ours…")
	tt.Frame()
	if st.Sheet.Peek() != views.SheetFileMenu || resolvedPath != "" {
		t.Fatalf("binary conflict Use Ours must stay disabled, sheet=%v resolved=%q", st.Sheet.Peek(), resolvedPath)
	}
	st.CloseAllSheets()
	tt.Frame()

	// 5. P1 #3: Changing Target.Head while SheetSkipConfirm is open disables Skip confirmation!
	sSkipDrift := sRebase
	sSkipDrift.File = mobile.File{}
	sSkipDrift.Diff = nil
	sig.Set(sSkipDrift)
	tt.Frame()
	if err := tt.Click("Skip operation"); err != nil {
		t.Fatalf("open SheetSkipConfirm: %v", err)
	}
	tt.Frame()
	if st.Sheet.Peek() != views.SheetSkipConfirm {
		t.Fatalf("expected SheetSkipConfirm, got %v", st.Sheet.Peek())
	}
	sSkipDrift2 := sSkipDrift
	sSkipDrift2.Target.Head = "new-head-sha-9999"
	sig.Set(sSkipDrift2)
	tt.Frame()
	if _, ok := tt.Find("Repository state changed. Reopen to confirm."); !ok {
		t.Fatal("expected drift notice on SheetSkipConfirm after Target.Head changed")
	}
	_ = tt.Click("Skip Commit · MacBook Pro")
	tt.Frame()
	if skipped != 1 {
		t.Fatalf("drifted SheetSkipConfirm must not fire act.Skip (got %d calls, want 1)", skipped)
	}
}

func TestErrorBannerDiagnosisAndRecoverySheet(t *testing.T) {
	s := makeFixtureState()
	s.Changes = nil
	s.CanWrite = true
	s.Upstream = "origin/main"
	s.Error = "Push rejected: remote has newer commits."
	s.ErrorDiagnosis = &app.GitErrorDiagnosis{
		Kind:            app.GitErrorPushRemoteAhead,
		Summary:         s.Error,
		Hint:            "Pull remote updates before pushing again.",
		Detail:          "! [rejected] main -> main (fetch first)",
		Presentation:    app.ErrorPresentationDialog,
		Severity:        "warn",
		TargetBranch:    "main",
		TargetRemote:    "origin",
		TargetRemoteRef: "main",
		Actions: []app.GitErrorAction{
			{Kind: app.ErrorActionPullRebase, Label: "Pull (Rebase)", Description: "Replay local commits on top of origin/main."},
			{Kind: app.ErrorActionPullMerge, Label: "Pull (Merge)", Description: "Merge origin/main into local history."},
			{Kind: app.ErrorActionFetch, Label: "Fetch only", Secondary: true},
		},
	}

	var pulledStrategy model.PullStrategy
	var pulledCount int
	act := mobile.Actions{
		Pull: func(_ mobile.Target, strat model.PullStrategy) {
			pulledStrategy = strat
			pulledCount++
		},
		Fetch: func(_ mobile.Target) {},
	}

	sig := ui.NewSignalFunc(s, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabHistory)
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 916)
	tt.Frame()

	// 1. Foreground Tier 3 error auto-opens SheetErrorRecovery once.
	if !st.SheetOpen.Peek() || st.Sheet.Peek() != views.SheetErrorRecovery {
		t.Fatalf("expected auto-opened SheetErrorRecovery, got open=%v sheet=%v", st.SheetOpen.Peek(), st.Sheet.Peek())
	}
	if _, ok := tt.Find("main → origin/main"); !ok {
		t.Fatal("expected branch -> destination ref pill inside SheetErrorRecovery")
	}

	// 2. Dismissing keeps slim top error banner with Resolve › and does NOT auto-reopen in a loop.
	if err := tt.Click("Cancel"); err != nil {
		t.Fatalf("click Cancel: %v", err)
	}
	tt.Frame()
	if st.SheetOpen.Peek() {
		t.Fatalf("expected SheetErrorRecovery to stay closed after Cancel, got sheet=%v", st.Sheet.Peek())
	}
	if err := tt.Click("Resolve ›"); err != nil {
		t.Fatalf("click Resolve › on slim error banner: %v", err)
	}
	tt.Frame()
	if !st.SheetOpen.Peek() || st.Sheet.Peek() != views.SheetErrorRecovery {
		t.Fatalf("expected Resolve › to reopen SheetErrorRecovery, got open=%v sheet=%v", st.SheetOpen.Peek(), st.Sheet.Peek())
	}

	// 3. Tapping a radio card only selects it without executing Pull immediately.
	if err := tt.Click("Pull (Merge)"); err != nil {
		t.Fatalf("select Pull (Merge) radio card: %v", err)
	}
	tt.Frame()
	if pulledCount != 0 {
		t.Fatalf("selecting radio card must not execute Pull immediately, got %d calls", pulledCount)
	}

	// 4. Target drift blocks confirmation safely.
	drifted := s
	drifted.Target.Head = "drifted-head-9999"
	sig.Set(drifted)
	tt.Frame()
	if _, ok := tt.Find("Repository state changed. Reopen to confirm."); !ok {
		t.Fatal("expected drift warning inside SheetErrorRecovery after Target.Head changed")
	}
	_ = tt.Click("Pull (Merge) · MacBook Pro")
	tt.Frame()
	if pulledCount != 0 {
		t.Fatalf("drifted SheetErrorRecovery must not invoke act.Pull, got %d calls", pulledCount)
	}

	// 5. Dirty worktree blocks Pull on mobile and offers Stash Changes… instead.
	dirty := s
	dirty.Changes = []mobile.Change{{Path: "dirty.go", Unstaged: &model.FileChange{Path: "dirty.go", Status: "M"}}}
	sig.Set(dirty)
	tt.Frame()
	if _, ok := tt.Find("Commit or stash your changes before pulling on mobile."); !ok {
		t.Fatal("expected clean-worktree warning when dirty changes block Pull on mobile")
	}
	if _, ok := tt.Find("Stash Changes…"); !ok {
		t.Fatal("expected Stash Changes… shortcut when worktree is dirty")
	}
	_ = tt.Click("Pull (Merge) · MacBook Pro")
	tt.Frame()
	if pulledCount != 0 {
		t.Fatalf("dirty worktree must keep Pull disabled on mobile, got %d calls", pulledCount)
	}

	// 6. Clean matching target executes Pull(PullMerge) on explicit primary button tap.
	sig.Set(s)
	tt.Frame()
	if err := tt.Click("Pull (Merge) · MacBook Pro"); err != nil {
		t.Fatalf("click primary confirm button: %v", err)
	}
	tt.Frame()
	if pulledCount != 1 || pulledStrategy != model.PullMerge {
		t.Fatalf("expected 1 Pull(PullMerge) call, got count=%d strategy=%v", pulledCount, pulledStrategy)
	}
	if st.SheetOpen.Peek() {
		t.Fatalf("expected sheet closed after confirming recovery action, got sheet=%v", st.Sheet.Peek())
	}
}
