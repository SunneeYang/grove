package views

import (
	"fmt"
	"testing"

	"grove/internal/core/model"

	"github.com/egoist/mygo/ui"
)

func TestPhase1WorktreeCreateEnterAndValidation(t *testing.T) {
	vm := sampleViewModel()
	vm.WorktreeModalOpen = true
	vm.WorktreeModalMode = "create"
	snap := ui.NewSignal(&vm)

	var (
		createdBranch, createdBase, createdTarget string
		createdNewBranch                          bool
		createCalls, discardCalls                 int
	)
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			CreateWorktree: func(branch, baseRef, targetPath string, newBranch bool) {
				createCalls++
				createdBranch, createdBase, createdTarget, createdNewBranch = branch, baseRef, targetPath, newBranch
			},
			ConfirmDiscard: func() { discardCalls++ },
		}, nil)
	}, 960, 600)

	for _, label := range []string{"Branch Name", "Base Ref", "Target Path (optional)"} {
		if _, ok := tester.AccessByRole(ui.RoleTextField, label); !ok {
			t.Errorf("missing accessible text field label %q", label)
		}
	}

	// Primary button starts disabled while branch is blank; Enter must do nothing and never call ConfirmDiscard.
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Create Worktree"); !ok || !btn.Disabled {
		t.Fatalf("Create Worktree button while branch blank = %+v (ok=%v), want disabled", btn, ok)
	}
	tester.Key(0, ui.KeyEnter)
	if createCalls != 0 || discardCalls != 0 {
		t.Fatalf("Enter on empty branch: createCalls=%d discardCalls=%d, want 0/0", createCalls, discardCalls)
	}
	tester.Type("   ")
	tester.Key(0, ui.KeyEnter)
	if createCalls != 0 || discardCalls != 0 {
		t.Fatalf("Enter on whitespace branch: createCalls=%d discardCalls=%d, want 0/0", createCalls, discardCalls)
	}

	// Typing into the auto-focused Branch Name input enables the button and submits on Enter.
	tester.Type("feat/p1-modal")
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Create Worktree"); !ok || btn.Disabled {
		t.Fatalf("Create Worktree button with branch filled = %+v (ok=%v), want enabled", btn, ok)
	}
	tester.Key(0, ui.KeyEnter)
	if createCalls != 1 || discardCalls != 0 {
		t.Fatalf("Enter on non-empty branch: createCalls=%d discardCalls=%d, want 1/0", createCalls, discardCalls)
	}
	if createdBranch != "feat/p1-modal" || createdBase != "develop" || createdTarget != "" || !createdNewBranch {
		t.Fatalf("unexpected CreateWorktree args: branch=%q base=%q target=%q newBranch=%v",
			createdBranch, createdBase, createdTarget, createdNewBranch)
	}

	// Tab to Base Ref and press Enter: OnSubmit works on secondary inputs too.
	tester.Key(0, ui.KeyTab)
	tester.Key(0, ui.KeyEnter)
	if createCalls != 2 || discardCalls != 0 {
		t.Fatalf("Enter from Base Ref: createCalls=%d discardCalls=%d, want 2/0", createCalls, discardCalls)
	}

	// When actions are blocked, button is disabled and Enter must not submit.
	busy := vm
	busy.BusyMessage = "Creating worktree…"
	snap.Set(&busy)
	tester.Frame()
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Create Worktree"); !ok || !btn.Disabled {
		t.Fatalf("Create Worktree button while busy = %+v (ok=%v), want disabled", btn, ok)
	}
	tester.Key(0, ui.KeyEnter)
	if createCalls != 2 || discardCalls != 0 {
		t.Fatalf("Enter while busy: createCalls=%d discardCalls=%d, want 2/0", createCalls, discardCalls)
	}

	// Clicking the disabled Create Worktree button when branch is empty does nothing.
	var emptyClickCalls int
	testerEmpty := ui.NewTester(func() {
		Root(vm, Actions{
			CreateWorktree: func(string, string, string, bool) { emptyClickCalls++ },
			ConfirmDiscard: func() { discardCalls++ },
		})
	}, 960, 600)
	if err := testerEmpty.Click("Create Worktree"); err != nil {
		t.Fatalf("click disabled Create Worktree: %v", err)
	}
	if emptyClickCalls != 0 || discardCalls != 0 {
		t.Fatalf("click disabled Create Worktree: calls=%d discard=%d, want 0/0", emptyClickCalls, discardCalls)
	}
}

func TestPhase1BackgroundSnapshotsPreserveOpenModals(t *testing.T) {
	t.Run("worktree-create-preserves-inputs-and-shows-reactive-error", func(t *testing.T) {
		vm := sampleViewModel()
		vm.WorktreeModalOpen = true
		vm.WorktreeModalMode = "create"
		snap := ui.NewSignal(&vm)

		var closed, created int
		var gotBranch string
		var gotNewBranch bool
		tester := ui.NewTester(func() {
			LiveRoot(snap, Actions{
				CloseWorktreeModal: func() { closed++ },
				CreateWorktree: func(branch, _, _ string, newBranch bool) {
					created++
					gotBranch, gotNewBranch = branch, newBranch
				},
			}, nil)
		}, 960, 600)

		tester.Type("feat/keep-me")
		if err := tester.Click("Create new branch"); err != nil {
			t.Fatalf("toggle Create new branch: %v", err)
		}

		// Simulate unrelated background snapshot refreshes (toast dismiss, file change scan, error banner).
		next := vm
		next.Toast = &ToastMessage{ID: 42, Kind: ToastInfo, Text: "Background fetch complete"}
		next.Changes = append([]model.FileChange(nil), vm.Changes...)
		next.WorktreeError = "branch already exists"
		snap.Set(&next)
		tester.Frame()

		if closed != 0 {
			t.Fatalf("background snapshot closed worktree modal: closed=%d", closed)
		}
		if !tester.HasText("branch already exists") {
			t.Fatal("expected reactive WorktreeError banner to appear")
		}
		field, ok := tester.AccessByRole(ui.RoleTextField, "Branch Name")
		if !ok || field.Value != "feat/keep-me" {
			t.Fatalf("Branch Name cleared by background snapshot: %+v (ok=%v)", field, ok)
		}

		if err := tester.Click("Create Worktree"); err != nil {
			t.Fatalf("click Create Worktree: %v", err)
		}
		if created != 1 || gotBranch != "feat/keep-me" || gotNewBranch {
			t.Fatalf("after background refresh: created=%d branch=%q newBranch=%v, want 1/feat/keep-me/false",
				created, gotBranch, gotNewBranch)
		}
	})

	t.Run("health-modal-preserves-dialog-and-scroll-position", func(t *testing.T) {
		vm := sampleViewModel()
		vm.HealthModalOpen = true
		vm.HealthReport = &model.HealthReport{RepoName: "client"}
		vm.MaintenanceResult = &model.MaintenanceResult{}
		for i := range 24 {
			vm.MaintenanceResult.Steps = append(vm.MaintenanceResult.Steps, model.MaintenanceStepResult{
				Action: fmt.Sprintf("Maintenance step %d", i+1),
				Output: "Complete",
			})
		}
		snap := ui.NewSignal(&vm)

		var closed int
		tester := ui.NewTester(func() {
			LiveRoot(snap, Actions{CloseHealthModal: func() { closed++ }}, nil)
		}, 960, 600)

		footer, ok := tester.Find("Run Maintenance")
		if !ok {
			t.Fatal("expected Run Maintenance footer button")
		}
		const lastStep = "Maintenance step 24"
		tester.Scroll(ui.Point{X: 480, Y: 300}, 0, 2000)
		before, ok := tester.Find(lastStep)
		if !ok || before.Y < 24 || before.Y+before.H >= footer.Y {
			t.Fatalf("expected %q visible after scroll, got %+v (footer %+v)", lastStep, before, footer)
		}

		// Background snapshot update and reactive maintenance state updates must keep ScrollView mounted.
		next := vm
		next.Toast = &ToastMessage{ID: 7, Kind: ToastInfo, Text: "Status refreshed"}
		next.MaintenanceOpts.DryRun = true
		next.MaintenanceRunning = true
		snap.Set(&next)
		tester.Frame()

		if closed != 0 {
			t.Fatalf("background snapshot closed health modal: closed=%d", closed)
		}
		if !tester.HasText("Running maintenance…") {
			t.Fatal("expected reactive footer to show Running maintenance…")
		}
		after, ok := tester.Find(lastStep)
		if !ok || after.Y < 24 || after.Y+after.H >= footer.Y {
			t.Fatalf("scroll position lost after snapshot update: before=%+v after=%+v footer=%+v", before, after, footer)
		}
	})

	t.Run("discard-modal-preserves-focus-across-background-snapshots", func(t *testing.T) {
		vm := sampleViewModel()
		vm.DiscardConfirmPaths = []string{"cmd/grove-gui/views/diffview.go"}
		snap := ui.NewSignal(&vm)

		var confirmed, cancelled int
		tester := ui.NewTester(func() {
			LiveRoot(snap, Actions{
				ConfirmDiscard: func() { confirmed++ },
				CancelDiscard:  func() { cancelled++ },
			}, nil)
		}, 960, 600)

		// Move focus to Cancel, push an unrelated snapshot, then press Enter.
		tester.Key(ui.Shift, ui.KeyTab)
		next := vm
		next.Toast = &ToastMessage{ID: 9, Kind: ToastInfo, Text: "Refreshed"}
		snap.Set(&next)
		tester.Frame()

		tester.Key(0, ui.KeyEnter)
		if confirmed != 0 || cancelled != 1 {
			t.Fatalf("focus reset by background snapshot: confirmed=%d cancelled=%d, want 0/1", confirmed, cancelled)
		}
	})
}

func TestPhase1RemoveWorktreeDirtyLiveTransition(t *testing.T) {
	vm := sampleViewModel()
	vm.WorktreeModalOpen = true
	vm.WorktreeModalMode = "remove"
	vm.WorktreeTarget = &model.WorktreeInfo{
		Path:     "/work/pineapple/wt-dirty",
		Branch:   "feat/wt-dirty",
		IsMerged: false,
	}
	snap := ui.NewSignal(&vm)

	type removeCall struct {
		force, deleteBranch bool
	}
	var calls []removeCall
	var closed, discardCalls int
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			ConfirmRemoveWorktree: func(force, deleteBranch bool) {
				calls = append(calls, removeCall{force: force, deleteBranch: deleteBranch})
			},
			CloseWorktreeModal: func() { closed++ },
			ConfirmDiscard:     func() { discardCalls++ },
		}, nil)
	}, 960, 600)

	// Toggle delete-branch checkbox on before attempting removal.
	if err := tester.Click("Delete local branch (feat/wt-dirty)"); err != nil {
		t.Fatalf("click Delete local branch checkbox: %v", err)
	}

	// Clean remove via Enter sends force=false, deleteBranch=true.
	tester.Key(0, ui.KeyEnter)
	if len(calls) != 1 || calls[0].force || !calls[0].deleteBranch {
		t.Fatalf("initial remove call = %+v, want [{force:false deleteBranch:true}]", calls)
	}

	// Simulate controller rejecting due to dirty worktree: toggle WorktreeForceConfirm false -> true live.
	dirty := vm
	dirty.WorktreeForceConfirm = true
	dirty.WorktreeError = "worktree has uncommitted changes"
	snap.Set(&dirty)
	tester.Frame()

	if closed != 0 || discardCalls != 0 {
		t.Fatalf("unexpected side effects on live transition: closed=%d discard=%d", closed, discardCalls)
	}
	if !tester.HasText("Uncommitted Changes Detected") || !tester.HasText("worktree has uncommitted changes") {
		t.Fatal("expected dirty warning and error banner after live transition")
	}
	if !tester.HasText("Force remove dirty worktree") || !tester.HasText("Force Remove") {
		t.Fatal("expected force checkbox and Force Remove button after live transition")
	}

	// Enter must be blocked until the auto-focused force checkbox is checked.
	tester.Key(0, ui.KeyEnter)
	if len(calls) != 1 || closed != 0 {
		t.Fatalf("Enter before checking force box: calls=%+v closed=%d", calls, closed)
	}

	// Space checks the focused force checkbox; Enter then confirms with force=true and preserved deleteBranch=true.
	tester.Key(0, ui.KeySpace)
	tester.Key(0, ui.KeyEnter)
	if len(calls) != 2 || !calls[1].force || !calls[1].deleteBranch {
		t.Fatalf("Space+Enter after live dirty transition: calls=%+v, want second call {force:true deleteBranch:true}", calls)
	}
}

func TestPhase1WorktreeModalOverflowAtLargeFont(t *testing.T) {
	vm := sampleViewModel()
	vm.UIFontSize = 18
	vm.WorktreeModalOpen = true
	vm.WorktreeModalMode = "create"
	vm.WorktreeError = "worktree path already exists and contains untracked files"

	tester := ui.NewTester(func() {
		Root(vm, Actions{})
	}, 960, 600)

	footer, ok := tester.Find("Create Worktree")
	if !ok || footer.Y+footer.H > 576 {
		t.Fatalf("Create Worktree footer at %+v, want inside 24px inset (<= 576)", footer)
	}
}
