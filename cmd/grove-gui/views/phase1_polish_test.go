package views

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"grove/internal/config"
	"grove/internal/core/model"
)

func TestSettingsSliderPointerDrag(t *testing.T) {
	cfg := config.Default()
	vm := ViewModel{
		Config:         cfg,
		SettingsOpen:   true,
		SettingsTab:    SettingsAppearance,
		AppearanceMode: "system",
		UIFontSize:     13,
		MonoFontSize:   13,
	}
	snapshot := ui.NewSignal(&vm)
	var deltas []int
	act := Actions{
		AdjustUIFontSize: func(step int) {
			deltas = append(deltas, step)
			next := *snapshot.Peek()
			next.UIFontSize = max(10, min(18, next.UIFontSize+step))
			snapshot.Set(&next)
		},
	}
	splits := NewSplitState()
	tester := ui.NewTester(func() {
		LiveRoot(snapshot, act, splits)
	}, 960, 720)
	tester.Frame()

	track, found := tester.Find("UI Font Size scale")
	if !found || track.W <= 20 {
		t.Fatalf("UI Font Size scale bounds = %+v, found=%t", track, found)
	}
	cy := track.Y + track.H/2
	left := ui.Point{X: track.X + 6, Y: cy}
	mid := ui.Point{X: track.X + track.W/2, Y: cy}
	right := ui.Point{X: track.X + track.W - 6, Y: cy}

	// Secondary button press/drag must not scrub the slider.
	tester.PressButton(left, 1, 1)
	tester.MoveTo(right)
	tester.ReleaseButton(right, 1)
	if len(deltas) != 0 || snapshot.Peek().UIFontSize != 13 {
		t.Fatalf("secondary drag changed font size: deltas=%v size=%d", deltas, snapshot.Peek().UIFontSize)
	}

	// Primary press -> move -> same-step move -> move -> release scrubs smoothly without 0-delta calls.
	tester.PressButton(left, 0, 1)
	if got := snapshot.Peek().UIFontSize; got != 10 {
		t.Fatalf("after press at left: UIFontSize = %d, want 10", got)
	}
	tester.MoveTo(mid)
	if got := snapshot.Peek().UIFontSize; got != 14 {
		t.Fatalf("after drag to mid: UIFontSize = %d, want 14", got)
	}
	countAtMid := len(deltas)
	tester.MoveTo(mid)
	if len(deltas) != countAtMid {
		t.Fatalf("redundant move at same value emitted extra deltas: %v", deltas)
	}
	tester.MoveTo(right)
	if got := snapshot.Peek().UIFontSize; got != 18 {
		t.Fatalf("after drag to right: UIFontSize = %d, want 18", got)
	}
	tester.ReleaseButton(right, 0)

	// Moving after release must not keep dragging.
	tester.MoveTo(left)
	if got := snapshot.Peek().UIFontSize; got != 18 {
		t.Fatalf("move after release changed UIFontSize to %d, want 18", got)
	}
	if slices.Contains(deltas, 0) {
		t.Fatalf("slider emitted 0-delta adjustment: %v", deltas)
	}
	if !slices.Equal(deltas, []int{-3, 4, 4}) {
		t.Fatalf("slider drag deltas = %v, want [-3 4 4]", deltas)
	}
}

func TestDiffBreadcrumbRenamedCopyAndToast(t *testing.T) {
	vm := sampleViewModel()
	vm.SelectedFilePath = "new/dir/after.go"
	vm.CurrentDiff = &model.FileDiff{
		OldPath: "old/dir/before.go",
		Path:    "new/dir/after.go",
		Status:  "R",
		Hunks: []model.DiffHunk{{
			OldStart: 1, NewStart: 1, OldCount: 1, NewCount: 1,
			Lines: []model.DiffLine{
				{Kind: model.DiffDeletion, OldLine: 1, Text: "old"},
				{Kind: model.DiffAddition, NewLine: 1, Text: "new"},
			},
		}},
	}
	var copied []string
	act := Actions{
		ShowCopied: func(label string) { copied = append(copied, label) },
	}
	tester := ui.NewTester(func() { Root(vm, act) }, 960, 600)

	label := filePathLabel(vm.CurrentDiff.OldPath, vm.CurrentDiff.Path)
	if err := tester.Click(label); err != nil {
		t.Fatalf("click breadcrumb %q: %v", label, err)
	}
	if got := tester.Clipboard(); got != "new/dir/after.go" {
		t.Fatalf("clipboard = %q, want %q", got, "new/dir/after.go")
	}
	if !slices.Equal(copied, []string{"relative path"}) {
		t.Fatalf("ShowCopied calls = %v, want [relative path]", copied)
	}
}
