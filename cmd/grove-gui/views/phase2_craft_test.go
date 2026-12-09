package views

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestPhase2AdaptiveShadowsLightVsDark(t *testing.T) {
	light, dark := theme.Light(), theme.Dark()

	lightModal, darkModal := modalShadowFor(light), modalShadowFor(dark)
	if len(lightModal) < 2 || len(darkModal) < 2 {
		t.Fatalf("expected layered modal shadows, got light=%d dark=%d", len(lightModal), len(darkModal))
	}
	if slices.Equal(lightModal, darkModal) {
		t.Fatalf("light and dark modal shadows must differ: %+v", lightModal)
	}
	if lightModal[0].Color.A >= darkModal[0].Color.A || lightModal[1].Color.A >= darkModal[1].Color.A {
		t.Errorf("light modal shadow should be softer than dark: light=%+v dark=%+v", lightModal, darkModal)
	}

	lightCard, darkCard := cardShadowFor(light), cardShadowFor(dark)
	if len(lightCard) == 0 || len(darkCard) == 0 {
		t.Fatalf("expected non-empty card shadows, got light=%d dark=%d", len(lightCard), len(darkCard))
	}
	if slices.Equal(lightCard, darkCard) {
		t.Fatalf("light and dark card shadows must differ: %+v", lightCard)
	}
	if lightCard[0].Color.A >= darkCard[0].Color.A {
		t.Errorf("light card shadow should be softer than dark: light=%+v dark=%+v", lightCard, darkCard)
	}
}

func TestPhase2VectorIconsDistinctAndRender(t *testing.T) {
	if icTreeView.path == icRepoFolder.path {
		t.Fatal("icTreeView and icRepoFolder must not share the same path")
	}

	renderIcon := func(icon vectorIcon) []byte {
		t.Helper()
		p := theme.Light()
		tester := ui.NewTester(func() {
			ui.Box().Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center), s.Background(p.BgCanvas)).Children(func() {
				icon(p.TextPrimary)
			})
		}, 24, 24)
		return tester.Image().Pix
	}

	treePix := renderIcon(vecTreeView)
	folderPix := renderIcon(vecRepoFolder)
	if bytes.Equal(treePix, folderPix) {
		t.Fatal("vecTreeView rendered identically to vecRepoFolder")
	}

	blank := ui.NewTester(func() {
		ui.Box().Style(s.Width(24), s.Height(24), s.Background(theme.Light().BgCanvas))
	}, 24, 24).Image().Pix

	for name, icon := range map[string]vectorIcon{
		"vecTreeView":     vecTreeView,
		"vecWarnTriangle": vecWarnTriangle,
		"vecPlus":         vecPlus,
		"vecMinus":        vecMinus,
		"vecArrowUp":      vecArrowUp,
		"vecArrowDown":    vecArrowDown,
		"vecGrip":         vecGrip,
		"vecTag":          vecTag,
		"vecTrash":        vecTrash,
		"vecReset":        vecReset,
	} {
		if bytes.Equal(renderIcon(icon), blank) {
			t.Errorf("%s rendered no visible stroke pixels", name)
		}
	}
}

func TestPhase2ConflictBannerVectorWarningIcon(t *testing.T) {
	for _, dark := range []bool{false, true} {
		p := theme.ForAppearance(dark)
		vm := sampleViewModel()
		vm.DarkMode = dark
		vm.OperationState = model.RepoOperationState{
			Kind:          model.OpRebase,
			InProgress:    true,
			HasConflicts:  true,
			ConflictFiles: []string{"main.go"},
		}
		tester := ui.NewTester(func() {
			ConflictBanner(p, vm, Actions{})
		}, 960, 60)

		box, ok := tester.Find("▲")
		if !ok {
			t.Fatalf("dark=%v: missing warning icon in ConflictBanner", dark)
		}
		if box.W != 12 || box.H != 12 {
			t.Errorf("dark=%v: warning icon size = %.1fx%.1f, want 12x12 vector box", dark, box.W, box.H)
		}
		if !hasPixelColor(tester, box, p.HealthWarn) {
			t.Errorf("dark=%v: ConflictBanner vector warning icon missing HealthWarn pixels in %+v", dark, box)
		}
	}
}

func TestPhase2MiniActionDisabledAppearanceAndBehavior(t *testing.T) {
	for _, dark := range []bool{false, true} {
		p := theme.ForAppearance(dark)
		enabledClicks, disabledClicks := 0, 0
		tester := ui.NewTester(func() {
			ui.Row().Style(s.Padding(12), s.Gap(8), s.Background(p.BgCanvas)).Children(func() {
				MiniAction(p, "Run", "Enabled action", false, func() { enabledClicks++ })
				MiniAction(p, "Stop", "Disabled action", true, func() { disabledClicks++ }).Disabled(true)
			})
		}, 240, 60)

		enabledBox, ok := tester.Find("Enabled action")
		if !ok {
			t.Fatalf("dark=%v: missing enabled MiniAction", dark)
		}
		disabledBox, ok := tester.Find("Disabled action")
		if !ok {
			t.Fatalf("dark=%v: missing disabled MiniAction", dark)
		}

		if node, ok := tester.AccessByRole(ui.RoleButton, "Disabled action"); !ok || !node.Disabled {
			t.Fatalf("dark=%v: disabled MiniAction access = %+v (ok=%v), want disabled", dark, node, ok)
		}

		// Enabled MiniAction shows pointer cursor and invokes onClick.
		tester.MoveTo(enabledBox.Center())
		if got := tester.Cursor(); got != s.CursorPointer {
			t.Errorf("dark=%v: enabled MiniAction hover cursor = %v, want CursorPointer", dark, got)
		}
		if err := tester.Click("Enabled action"); err != nil {
			t.Fatalf("dark=%v: click enabled MiniAction: %v", dark, err)
		}
		if enabledClicks != 1 {
			t.Errorf("dark=%v: enabled clicks = %d, want 1", dark, enabledClicks)
		}

		// Disabled MiniAction keeps default cursor, no hover background highlight, and ignores clicks.
		tester.MoveTo(disabledBox.Center())
		if got := tester.Cursor(); got != s.CursorDefault {
			t.Errorf("dark=%v: disabled MiniAction hover cursor = %v, want CursorDefault", dark, got)
		}
		assertPaintColor(t, tester, int(disabledBox.X)+2, int(disabledBox.Y)+2, p.BgCanvas, "disabled MiniAction hovered background")
		if hasPixelColor(tester, disabledBox, p.Removed) {
			t.Errorf("dark=%v: disabled danger MiniAction should not render full danger red %+v", dark, p.Removed)
		}
		if err := tester.Click("Disabled action"); err != nil {
			t.Fatalf("dark=%v: click disabled MiniAction: %v", dark, err)
		}
		if disabledClicks != 0 {
			t.Errorf("dark=%v: disabled MiniAction fired onClick %d times", dark, disabledClicks)
		}
	}
}

func TestPhase2MotionTransitionsSettleAndRespectReduceMotion(t *testing.T) {
	vm := sampleViewModel()
	snap := ui.NewSignal(&vm)
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{}, nil)
	}, 960, 600)

	// Open a toast after frame 0 so enter transition activates, then settle and dismiss cleanly.
	withToast := vm
	withToast.Toast = &ToastMessage{ID: 7, Kind: ToastSuccess, Text: "Saved"}
	snap.Set(&withToast)
	tester.Frame()
	if !tester.Animating() {
		t.Error("expected toast enter transition to animate")
	}
	tester.Advance(250 * time.Millisecond)
	if !tester.HasExactText("Saved") {
		t.Fatal("toast missing after enter transition settled")
	}

	cleared := vm
	snap.Set(&cleared)
	tester.Frame()
	if tester.HasText("Saved") {
		t.Fatal("dismissed toast should immediately leave active text/accessibility tree")
	}
	tester.Advance(200 * time.Millisecond)

	// With ReduceMotion enabled, modals still open, settle, and remain interactive.
	tester.SetReduceMotion(true)
	withModal := vm
	withModal.WorktreeModalOpen = true
	withModal.WorktreeModalMode = "create"
	snap.Set(&withModal)
	tester.Frame()
	tester.Advance(250 * time.Millisecond)
	if !tester.HasText("Create Worktree") {
		t.Fatal("modal missing under ReduceMotion")
	}
}

func TestDestructiveModalTargetContext(t *testing.T) {
	vm := sampleViewModel()
	vm.DefaultRemote = "origin"
	vm.ActionDialog = &ActionDialog{
		ID:   1,
		Kind: ActionDeleteBranch,
		Target: model.BranchInfo{
			Name:       "feature/cleanup",
			FullRef:    "refs/heads/feature/cleanup",
			HeadSHA:    "a1b2c3d",
			Upstream:   "origin/feature/cleanup",
			Ahead:      2,
			LastCommit: "refactor: simplify dialog chrome",
		},
	}
	snap := ui.NewSignal(&vm)
	tester := ui.NewTester(func() { LiveRoot(snap, Actions{}, nil) }, 960, 600)
	for _, want := range []string{"Delete Branch", "feature/cleanup", "a1b2c3d", "↑2", "refactor: simplify dialog chrome", "origin/feature/cleanup"} {
		if !tester.HasText(want) {
			t.Errorf("DeleteBranchModal missing %q", want)
		}
	}
	if tester.HasText("git branch -d") {
		t.Error("DeleteBranchModal should not echo raw git CLI boilerplate")
	}

	tagVM := vm
	tagVM.ActionDialog = &ActionDialog{
		ID:   2,
		Kind: ActionDeleteTag,
		Tag: model.TagInfo{
			Name:    "v0.2.0",
			HeadSHA: "1b8ea07",
			Subject: "release v0.2.0",
		},
	}
	snap.Set(&tagVM)
	tester.Frame()
	for _, want := range []string{"Delete Tag", "v0.2.0", "1b8ea07", "release v0.2.0", "Also delete from origin"} {
		if !tester.HasText(want) {
			t.Errorf("DeleteTagModal missing %q", want)
		}
	}
	if tester.HasText("git tag -d") {
		t.Error("DeleteTagModal should not echo raw git CLI boilerplate")
	}

	stashVM := vm
	stashVM.ActionDialog = &ActionDialog{
		ID:   3,
		Kind: ActionDropStash,
		Stash: model.StashItem{
			Ref:     "stash@{0}",
			Branch:  "feat/pleco",
			Message: "wip: modal polish",
		},
	}
	snap.Set(&stashVM)
	tester.Frame()
	for _, want := range []string{"Drop stash@{0}?", "feat/pleco", "wip: modal polish"} {
		if !tester.HasText(want) {
			t.Errorf("DropStashConfirm missing %q", want)
		}
	}
}
