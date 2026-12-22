package views

import (
	"testing"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/core/workspace"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func rectsOverlap(a, b ui.Rect) bool {
	return a.X < b.X+b.W && a.X+a.W > b.X && a.Y < b.Y+b.H && a.Y+a.H > b.Y
}

func hasPixelColor(tester *ui.Tester, area ui.Rect, want s.Color) bool {
	img := tester.Image()
	x0, y0 := max(0, int(area.X)), max(0, int(area.Y))
	x1, y1 := min(img.Bounds().Max.X, int(area.X+area.W)+1), min(img.Bounds().Max.Y, int(area.Y+area.H)+1)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			got := img.RGBAAt(x, y)
			if absDiff(got.R, want.R) <= 2 && absDiff(got.G, want.G) <= 2 && absDiff(got.B, want.B) <= 2 {
				return true
			}
		}
	}
	return false
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestToastPositionDoesNotOverlapCommitButton(t *testing.T) {
	for _, size := range [][2]float32{{960, 600}, {1440, 840}} {
		w, h := size[0], size[1]
		vm := sampleViewModel()
		vm.DarkMode = false
		vm.MiddleTab = TabChanges
		vm.Toast = &ToastMessage{
			ID:     1,
			Kind:   ToastWarn,
			Text:   "Shortcuts reset to defaults.",
			Detail: "Shortcut conflict fell back to default binding.",
		}
		p := theme.ForAppearance(vm.DarkMode)
		tester := ui.NewTester(func() {
			Root(vm, Actions{DismissToast: func() {}})
		}, w, h)

		toastText, ok := tester.Find(vm.Toast.Text)
		if !ok {
			t.Fatalf("%.0fx%.0f: missing toast text", w, h)
		}
		dismiss, ok := tester.Find("Dismiss")
		if !ok {
			t.Fatalf("%.0fx%.0f: missing Dismiss button", w, h)
		}
		details, ok := tester.Find("Details")
		if !ok {
			t.Fatalf("%.0fx%.0f: missing Details button", w, h)
		}
		commit, ok := tester.Find("Commit")
		if !ok {
			t.Fatalf("%.0fx%.0f: missing Commit button", w, h)
		}

		// Estimate outer toast card bounds from its inner top/bottom/left/right elements + padding.
		toastRect := ui.Rect{
			X: toastText.X - 30,
			Y: toastText.Y - 12,
			W: (dismiss.X + dismiss.W + 12) - (toastText.X - 30),
			H: (details.Y + details.H + 12) - (toastText.Y - 12),
		}

		// Must sit cleanly inside viewport, below unified toolbar, in upper-right quadrant.
		if toastRect.Y < p.ToolbarHeight {
			t.Errorf("%.0fx%.0f: toast overlaps toolbar: toastY=%.1f toolbarH=%.1f", w, h, toastRect.Y, p.ToolbarHeight)
		}
		if toastRect.X < w/2 || toastRect.X+toastRect.W > w || toastRect.Y+toastRect.H > h {
			t.Errorf("%.0fx%.0f: toast outside upper-right viewport: %+v", w, h, toastRect)
		}
		if toastRect.Y > p.ToolbarHeight+40 {
			t.Errorf("%.0fx%.0f: toast not anchored near top below toolbar: toastY=%.1f toolbarH=%.1f", w, h, toastRect.Y, p.ToolbarHeight)
		}
		if rectsOverlap(toastRect, commit) {
			t.Errorf("%.0fx%.0f: toast %+v overlaps Commit button %+v", w, h, toastRect, commit)
		}
	}
}

func TestToastSemanticDotBorderAndLightDismissHover(t *testing.T) {
	t.Run("detailed-warn-and-non-error-preserve-dot-color-and-callbacks", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			kind    ToastKind
			wantDot func(theme.Palette) s.Color
		}{
			{"warn", ToastWarn, func(p theme.Palette) s.Color { return p.HealthWarn }},
			{"info", ToastInfo, func(p theme.Palette) s.Color { return p.Accent }},
			{"success", ToastSuccess, func(p theme.Palette) s.Color { return p.HealthOK }},
			{"error", ToastError, func(p theme.Palette) s.Color { return p.Danger }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				vm := sampleViewModel()
				vm.DarkMode = false
				vm.Toast = &ToastMessage{
					ID:     42,
					Kind:   tc.kind,
					Text:   "Notice: " + tc.name,
					Detail: "Additional diagnostic detail line.",
				}
				p := theme.ForAppearance(vm.DarkMode)
				var dismissed bool
				tester := ui.NewTester(func() {
					Root(vm, Actions{DismissToast: func() { dismissed = true }})
				}, 960, 600)

				title, ok := tester.Find(vm.Toast.Text)
				if !ok {
					t.Fatalf("missing toast title %q", vm.Toast.Text)
				}
				// Dot sits immediately left of title text (Gap 8, Width 7, Height 7).
				dotArea := ui.Rect{X: title.X - 18, Y: title.Y, W: 16, H: title.H}
				wantDot := tc.wantDot(p)
				if !hasPixelColor(tester, dotArea, wantDot) {
					t.Errorf("%s toast dot missing expected semantic color %+v in %+v", tc.name, wantDot, dotArea)
				}
				if tc.kind != ToastError && hasPixelColor(tester, dotArea, p.Danger) {
					t.Errorf("%s detailed toast dot unexpectedly rendered in danger red %+v", tc.name, p.Danger)
				}
				if tc.kind == ToastError {
					// Error card border uses p.Danger.Alpha(0.35) composited over background.
					// Check top border line above the title row.
					borderArea := ui.Rect{X: title.X, Y: p.ToolbarHeight + 10, W: 40, H: 6}
					wantBorder := p.Danger.Alpha(0.35).Over(p.BgCanvas)
					if !hasPixelColor(tester, borderArea, wantBorder) {
						t.Errorf("error toast card missing danger-tinted border near %+v", borderArea)
					}
				}

				if err := tester.Click("Details"); err != nil {
					t.Fatalf("click Details: %v", err)
				}
				if _, ok := tester.AccessByRole(ui.RoleDialog, "Error Details"); !ok {
					t.Fatal("Details did not open detail modal")
				}
				tester.Key(0, ui.KeyEscape)

				if err := tester.Click("Dismiss"); err != nil {
					t.Fatalf("click Dismiss: %v", err)
				}
				if !dismissed {
					t.Fatal("Dismiss callback did not fire")
				}
			})
		}
	})

	t.Run("light-mode-dark-toast-dismiss-hover-and-pressed-contrast", func(t *testing.T) {
		vm := sampleViewModel()
		vm.DarkMode = false
		vm.Toast = &ToastMessage{ID: 7, Kind: ToastSuccess, Text: "Branch pushed."}
		p := theme.ForAppearance(false)
		tester := ui.NewTester(func() {
			Root(vm, Actions{DismissToast: func() {}})
		}, 960, 600)

		dismiss, ok := tester.Find("Dismiss")
		if !ok {
			t.Fatal("missing Dismiss button")
		}
		sampleX, sampleY := int(dismiss.X)+2, int(dismiss.Y)+2

		tester.MoveTo(dismiss.Center())
		assertPaintColor(t, tester, sampleX, sampleY, s.RGBA(255, 255, 255, 0.14).Over(p.ToastBg), "light-mode dark toast dismiss hover")

		tester.Press(dismiss.Center(), 0)
		assertPaintColor(t, tester, sampleX, sampleY, s.RGBA(255, 255, 255, 0.22).Over(p.ToastBg), "light-mode dark toast dismiss pressed")
		tester.Release(dismiss.Center())
	})

	t.Run("actionable-error-toast-and-detail-modal-invoke-followup", func(t *testing.T) {
		vm := sampleViewModel()
		vm.DarkMode = false
		vm.Toast = &ToastMessage{
			ID:     99,
			Kind:   ToastError,
			Text:   "Push rejected: remote has newer commits.",
			Hint:   "Pull remote updates before pushing again.",
			Detail: "git push --porcelain -- origin refs/heads/main:refs/heads/main",
			Actions: []ToastAction{
				{Kind: app.ErrorActionPullRebase, Label: "Pull (Rebase)"},
				{Kind: app.ErrorActionPullMerge, Label: "Pull (Merge)"},
			},
		}
		var calls []app.GitErrorActionKind
		tester := ui.NewTester(func() {
			Root(vm, Actions{
				DismissToast: func() {},
				RunToastAction: func(toastID uint64, kind app.GitErrorActionKind) {
					if toastID == 99 {
						calls = append(calls, kind)
					}
				},
			})
		}, 1200, 720)

		if _, ok := tester.Find(vm.Toast.Hint); !ok {
			t.Fatalf("missing toast hint %q", vm.Toast.Hint)
		}
		if err := tester.Click("Pull (Rebase)"); err != nil {
			t.Fatalf("click toast Pull (Rebase): %v", err)
		}
		if len(calls) != 1 || calls[0] != app.ErrorActionPullRebase {
			t.Fatalf("toast action calls = %v, want [pull_rebase]", calls)
		}
		if err := tester.Click("Details"); err != nil {
			t.Fatalf("click Details: %v", err)
		}
		if _, ok := tester.AccessByRole(ui.RoleDialog, "Error Details"); !ok {
			t.Fatal("Error Details modal did not open")
		}
		if err := tester.Click("Pull (Merge)"); err != nil {
			t.Fatalf("click modal Pull (Merge): %v", err)
		}
		if len(calls) != 2 || calls[1] != app.ErrorActionPullMerge {
			t.Fatalf("modal action calls = %v, want [pull_rebase pull_merge]", calls)
		}
	})
}

func TestRecoveryDialogFFOnlyGuardRadioSelectionAndReopenStrip(t *testing.T) {
	diag := app.GitErrorDiagnosis{
		Kind:            app.GitErrorPushRemoteAhead,
		Presentation:    app.ErrorPresentationDialog,
		Severity:        "warn",
		Summary:         "Push rejected: remote has newer commits.",
		Hint:            "Pull remote updates first, then review before pushing again.",
		Detail:          "git push --porcelain -- origin refs/heads/main:refs/heads/main\n! [rejected] (fetch first)",
		TargetBranch:    "main",
		TargetRemote:    "origin",
		TargetRemoteRef: "main",
		Actions: []app.GitErrorAction{
			{Kind: app.ErrorActionPullRebase, Label: "Pull (Rebase)", Description: "Replay local commits", CommandHint: "--rebase --autostash"},
			{Kind: app.ErrorActionPullMerge, Label: "Pull (Merge)", Description: "Create merge commit", CommandHint: "--no-rebase"},
			{Kind: app.ErrorActionFetch, Label: "Fetch only", Description: "Inspect remote refs", Secondary: true},
		},
	}

	vm := sampleViewModel()
	vm.PullStrategy = model.PullFFOnly
	vm.RecoveryDialog = &RecoveryDialogState{
		ID:           7,
		Open:         true,
		HostID:       vm.ActiveHostID(),
		RepoName:     "grove",
		RepoPath:     vm.SelectedRepoPath,
		WorktreePath: vm.SelectedWorktreePath,
		Branch:       checkedOutBranch(vm),
		Upstream:     "origin/main",
		Diagnosis:    diag,
	}

	var ran []app.GitErrorActionKind
	var closed bool
	snap := ui.NewSignalFunc(&vm, nil)
	tester := ui.NewTester(func() {
		LiveRoot(snap, Actions{
			CloseRecoveryDialog: func() {
				closed = true
				next := *snap.Peek()
				r := *next.RecoveryDialog
				r.Open = false
				next.RecoveryDialog = &r
				snap.Set(&next)
			},
			ReopenRecoveryDialog: func() {
				next := *snap.Peek()
				r := *next.RecoveryDialog
				r.Open = true
				next.RecoveryDialog = &r
				snap.Set(&next)
			},
			RunRecoveryAction: func(id uint64, kind app.GitErrorActionKind) {
				if id == 7 {
					ran = append(ran, kind)
				}
			},
		}, nil)
	}, 1200, 720)

	// FF-only diverged must NOT pre-select Rebase/Merge; primary CTA starts disabled ("Choose a strategy…").
	if _, ok := tester.Find("Choose a strategy…"); !ok {
		t.Fatal("expected disabled 'Choose a strategy…' CTA when PullFFOnly diverged")
	}
	// Clicking radio card selects without executing immediately.
	if err := tester.Click("Pull (Merge)"); err != nil {
		t.Fatalf("select Pull (Merge) radio: %v", err)
	}
	if len(ran) != 0 {
		t.Fatalf("selecting radio card must not run immediately, got %v", ran)
	}
	// Secondary footer button ("Fetch only") works independently.
	if err := tester.Click("Fetch only"); err != nil {
		t.Fatalf("click Fetch only: %v", err)
	}
	if len(ran) != 1 || ran[0] != app.ErrorActionFetch {
		t.Fatalf("ran = %v, want [fetch]", ran)
	}
	// Cancel closes dialog into Reopen Strip; clicking "Review options…" reopens it.
	if err := tester.Click("Cancel"); err != nil {
		t.Fatalf("click Cancel: %v", err)
	}
	if !closed {
		t.Fatal("Cancel did not invoke CloseRecoveryDialog")
	}
	if _, ok := tester.Find("Review options…"); !ok {
		t.Fatal("missing Reopen Strip after closing RecoveryDialog")
	}
	if err := tester.Click("Review options…"); err != nil {
		t.Fatalf("click Review options…: %v", err)
	}
	if _, ok := tester.AccessByRole(ui.RoleDialog, "Push rejected"); !ok {
		t.Fatal("RecoveryDialog did not reopen from Reopen Strip")
	}
}

func TestCommitInspectorExternalToolButtonsDisabledWhenUnconfigured(t *testing.T) {
	baseVM := func(gitGUI, editor string) ViewModel {
		vm := sampleViewModel()
		vm.DarkMode = false
		vm.MiddleTab = TabHistory
		vm.Commits = []model.CommitItem{{Hash: "abcdef1234567890", Subject: "feat: commit inspector"}}
		vm.SelectedCommitHash = vm.Commits[0].Hash
		vm.SelectedCommitDetail = &vm.Commits[0]
		cfg := config.Default()
		cfg.External.GitGUI = gitGUI
		cfg.External.Editor = editor
		vm.Config = cfg
		return vm
	}

	t.Run("unconfigured-disabled-and-not-danger-red", func(t *testing.T) {
		vm := baseVM("", "")
		p := theme.ForAppearance(vm.DarkMode)
		var opened []workspace.ExternalTool
		tester := ui.NewTester(func() {
			Root(vm, Actions{
				OpenExternal: func(tool workspace.ExternalTool) { opened = append(opened, tool) },
			})
		}, 1200, 720)

		for _, label := range []string{"Open repository in Git GUI", "Open repository in Editor"} {
			node, ok := tester.AccessNamed(label)
			if !ok {
				t.Fatalf("missing button %q", label)
			}
			if !node.Disabled {
				t.Errorf("button %q should be disabled when unconfigured", label)
			}
			if hasPixelColor(tester, node.Bounds, p.Removed) {
				t.Errorf("button %q rendered in danger red %+v", label, p.Removed)
			}
			tester.ClickAt(node.Bounds.Center())
		}
		if len(opened) != 0 {
			t.Fatalf("disabled external tool buttons invoked OpenExternal: %v", opened)
		}
	})

	t.Run("configured-enabled-and-clickable", func(t *testing.T) {
		vm := baseVM("Fork", "VSCode")
		var opened []workspace.ExternalTool
		tester := ui.NewTester(func() {
			Root(vm, Actions{
				OpenExternal: func(tool workspace.ExternalTool) { opened = append(opened, tool) },
			})
		}, 1200, 720)

		gitGUINode, ok := tester.AccessNamed("Open repository in Fork")
		if !ok || gitGUINode.Disabled {
			t.Fatalf("Fork button should be enabled: ok=%v node=%+v", ok, gitGUINode)
		}
		editorNode, ok := tester.AccessNamed("Open repository in VSCode")
		if !ok || editorNode.Disabled {
			t.Fatalf("VSCode button should be enabled: ok=%v node=%+v", ok, editorNode)
		}

		v6Click(t, tester, "Open repository in Fork")
		v6Click(t, tester, "Open repository in VSCode")
		if len(opened) != 2 || opened[0] != workspace.ToolGitGUI || opened[1] != workspace.ToolEditor {
			t.Fatalf("opened external tools = %v, want [git_gui editor]", opened)
		}
	})
}

func TestConflictBannerWarningIndicatorColor(t *testing.T) {
	for _, dark := range []bool{false, true} {
		vm := sampleViewModel()
		vm.DarkMode = dark
		vm.OperationState = model.RepoOperationState{
			Kind:          model.OpMerge,
			InProgress:    true,
			HasConflicts:  true,
			ConflictFiles: []string{"conflict.go"},
		}
		p := theme.ForAppearance(dark)
		tester := ui.NewTester(func() {
			ConflictBanner(p, vm, Actions{})
		}, 960, 60)

		tri, ok := tester.Find("▲")
		if !ok {
			t.Fatalf("dark=%v: missing ▲ indicator in ConflictBanner", dark)
		}
		if !hasPixelColor(tester, tri, p.HealthWarn) {
			t.Errorf("dark=%v: ConflictBanner ▲ indicator missing HealthWarn color %+v in %+v", dark, p.HealthWarn, tri)
		}
	}
}
