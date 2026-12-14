package views

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"grove/internal/config"
	"grove/internal/updater"
)

func TestToolbarUpdatePillVisibilityAndClicks(t *testing.T) {
	vm := sampleViewModel()
	vm.AppVersion = "0.7.0"
	snap := ui.NewSignal(&vm)

	var openModalCalls, restartCalls int
	act := Actions{
		OpenUpdateModal:        func() { openModalCalls++ },
		RequestRestartToUpdate: func() { restartCalls++ },
	}
	tester := ui.NewTester(func() {
		LiveRoot(snap, act, nil)
	}, 1200, 720)

	// Idle: no update pill.
	if _, ok := tester.AccessByRole(ui.RoleButton, "Update v0.8.0"); ok {
		t.Fatal("update pill should be hidden when idle")
	}

	// Available update shows pill; clicking opens Update modal.
	avail := vm
	avail.Update.Snapshot = updater.Snapshot{
		Status:         updater.StatusAvailable,
		CurrentVersion: "0.7.0",
		Available:      &updater.AvailableUpdate{Version: "0.8.0", Notes: "Release notes"},
	}
	snap.Set(&avail)
	tester.Frame()
	if err := tester.Click("Update v0.8.0"); err != nil {
		t.Fatalf("expected Update v0.8.0 pill: %v", err)
	}
	if openModalCalls != 1 {
		t.Fatalf("clicking Update pill called OpenUpdateModal %d times, want 1", openModalCalls)
	}

	// Downloading state shows percentage pill.
	dl := avail
	dl.Update.Snapshot.Status = updater.StatusDownloading
	dl.Update.Snapshot.DownloadedBytes = 42
	dl.Update.Snapshot.TotalBytes = 100
	snap.Set(&dl)
	tester.Frame()
	if _, ok := tester.AccessByRole(ui.RoleButton, "Downloading 42%"); !ok {
		t.Fatal("expected Downloading 42% pill while downloading")
	}

	// Ready to restart shows Restart to Update pill and invokes RequestRestartToUpdate.
	ready := avail
	ready.Update.Snapshot.Status = updater.StatusReadyToRestart
	snap.Set(&ready)
	tester.Frame()
	if err := tester.Click("Restart to Update"); err != nil {
		t.Fatalf("expected Restart to Update pill: %v", err)
	}
	if restartCalls != 1 {
		t.Fatalf("clicking Restart to Update pill called RequestRestartToUpdate %d times, want 1", restartCalls)
	}

	// Skipped or dismissed hides the pill.
	skipped := avail
	skipped.Update.Snapshot.SkippedVersion = "0.8.0"
	snap.Set(&skipped)
	tester.Frame()
	if _, ok := tester.AccessByRole(ui.RoleButton, "Update v0.8.0"); ok {
		t.Fatal("skipped version should hide update pill")
	}
}

func TestUpdateModalStatesAndActions(t *testing.T) {
	vm := sampleViewModel()
	vm.AppVersion = "0.7.0"
	vm.Update = UpdateState{
		ModalOpen: true,
		Snapshot: updater.Snapshot{
			Status:         updater.StatusAvailable,
			CurrentVersion: "0.7.0",
			Available: &updater.AvailableUpdate{
				Version: "0.8.0",
				Notes:   "Faster status refresh and auto-updates.",
				Date:    time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
				Size:    25 * 1024 * 1024,
			},
		},
	}
	snap := ui.NewSignal(&vm)

	var (
		dlAllowMetered []bool
		cancelDLCalls  int
		remindCalls    int
		skipCalls      int
		openPageCalls  int
		restartCalls   int
		confirmCalls   int
		waitCalls      int
		cancelConfirm  int
	)
	act := Actions{
		StartUpdateDownload:    func(allow bool) { dlAllowMetered = append(dlAllowMetered, allow) },
		CancelUpdateDownload:   func() { cancelDLCalls++ },
		RemindUpdateLater:      func() { remindCalls++ },
		SkipAvailableUpdate:    func() { skipCalls++ },
		OpenUpdateReleasePage:  func() { openPageCalls++ },
		RequestRestartToUpdate: func() { restartCalls++ },
		ConfirmRestartToUpdate: func() { confirmCalls++ },
		WaitRestartToUpdate:    func() { waitCalls++ },
		CancelRestartConfirm:   func() { cancelConfirm++ },
	}
	tester := ui.NewTester(func() {
		LiveRoot(snap, act, nil)
	}, 1100, 760)

	// 1. Normal Available state.
	if err := tester.Click("Download & Update"); err != nil {
		t.Fatalf("click Download & Update: %v", err)
	}
	if err := tester.Click("Remind Me Later"); err != nil {
		t.Fatalf("click Remind Me Later: %v", err)
	}
	if err := tester.Click("Skip This Version"); err != nil {
		t.Fatalf("click Skip This Version: %v", err)
	}
	if len(dlAllowMetered) != 1 || dlAllowMetered[0] || remindCalls != 1 || skipCalls != 1 {
		t.Fatalf("available actions: dl=%v remind=%d skip=%d", dlAllowMetered, remindCalls, skipCalls)
	}

	// 2. Metered paused override button.
	metered := vm
	metered.Update.Snapshot.MeteredPaused = true
	snap.Set(&metered)
	tester.Frame()
	if err := tester.Click("Download on Metered Network"); err != nil {
		t.Fatalf("click Download on Metered Network: %v", err)
	}
	if len(dlAllowMetered) != 2 || !dlAllowMetered[1] {
		t.Fatalf("metered override args = %v, want [false true]", dlAllowMetered)
	}

	// 3. Downloading state with Cancel button.
	dl := vm
	dl.Update.Snapshot.Status = updater.StatusDownloading
	dl.Update.Snapshot.DownloadedBytes = 10 * 1024 * 1024
	dl.Update.Snapshot.TotalBytes = 25 * 1024 * 1024
	snap.Set(&dl)
	tester.Frame()
	if _, ok := tester.AccessNamed("Update download progress"); !ok {
		t.Fatal("expected accessible download progress bar")
	}
	if err := tester.Click("Cancel"); err != nil {
		t.Fatalf("click Cancel download: %v", err)
	}
	if cancelDLCalls != 1 {
		t.Fatalf("CancelUpdateDownload calls = %d, want 1", cancelDLCalls)
	}

	// 3b. Canceling state shows disabled Canceling… button until install returns.
	canceling := dl
	canceling.Update.DownloadCanceling = true
	snap.Set(&canceling)
	tester.Frame()
	if _, ok := tester.AccessByRole(ui.RoleButton, "Canceling…"); !ok {
		t.Fatal("expected Canceling… button while cancellation is in flight")
	}

	// 4. Read-only fallback state.
	ro := vm
	ro.Update.Snapshot.Status = updater.StatusReadOnly
	ro.Update.Snapshot.ReadOnlyReason = "Move Grove.app to /Applications to enable in-app updates."
	snap.Set(&ro)
	tester.Frame()
	if err := tester.Click("Open Release Page"); err != nil {
		t.Fatalf("click Open Release Page: %v", err)
	}
	if openPageCalls != 1 {
		t.Fatalf("OpenUpdateReleasePage calls = %d, want 1", openPageCalls)
	}

	// 5. Ready to restart state.
	ready := vm
	ready.Update.Snapshot.Status = updater.StatusReadyToRestart
	snap.Set(&ready)
	tester.Frame()
	if err := tester.Click("Restart to Update"); err != nil {
		t.Fatalf("click Restart to Update: %v", err)
	}
	if restartCalls != 1 {
		t.Fatalf("RequestRestartToUpdate calls = %d, want 1", restartCalls)
	}

	// 6. Active-op restart confirmation guardrail with 3 choices.
	confirm := ready
	confirm.Update.RestartConfirmOpen = true
	confirm.Update.RestartBlockers = []string{"Git sync operation in progress", "1 connected remote peer client"}
	snap.Set(&confirm)
	tester.Frame()
	if err := tester.Click("Wait & Notify When Ready"); err != nil {
		t.Fatalf("click Wait & Notify When Ready: %v", err)
	}
	if err := tester.Click("Restart Anyway"); err != nil {
		t.Fatalf("click Restart Anyway: %v", err)
	}
	if err := tester.Click("Cancel"); err != nil {
		t.Fatalf("click Cancel restart confirm: %v", err)
	}
	if waitCalls != 1 || confirmCalls != 1 || cancelConfirm != 1 {
		t.Fatalf("restart confirm actions: wait=%d confirm=%d cancel=%d", waitCalls, confirmCalls, cancelConfirm)
	}
}

func TestSettingsUpdatesTabRendersAndMutatesPreferences(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/tmp/ws"}
	cfg.Update = config.UpdateConfig{
		Policy:         config.UpdatePolicyNotify,
		SkippedVersion: "0.8.0",
	}
	vm := sampleViewModel()
	vm.Config = cfg
	vm.AppVersion = "0.7.0"
	vm.SettingsOpen = true
	vm.SettingsTab = SettingsUpdates
	vm.Update = UpdateState{
		Snapshot: updater.Snapshot{
			Status:         updater.StatusUpToDate,
			CurrentVersion: "0.7.0",
			Policy:         config.UpdatePolicyNotify,
			SkippedVersion: "0.8.0",
			ReadOnlyReason: "In-app updates are disabled in this development build.",
			LastChecked:    time.Now().Add(-5 * time.Minute),
		},
	}

	var (
		selectedPolicy string
		checkCalls     int
		clearCalls     int
		openPageCalls  int
	)
	act := Actions{
		SetUpdatePolicy:       func(p string) { selectedPolicy = p },
		CheckForUpdates:       func() { checkCalls++ },
		ClearSkippedUpdate:    func() { clearCalls++ },
		OpenUpdateReleasePage: func() { openPageCalls++ },
	}
	tester := ui.NewTester(func() {
		Root(vm, act)
	}, 1100, 760)

	if _, ok := tester.AccessByRole(ui.RoleButton, "Updates"); !ok {
		t.Fatal("Updates tab button missing from Settings rail")
	}
	if err := tester.Click("Check for Updates"); err != nil {
		t.Fatalf("click Check for Updates: %v", err)
	}
	if err := tester.Click("Auto Download"); err != nil {
		t.Fatalf("click Auto Download policy: %v", err)
	}
	if err := tester.Click("Clear"); err != nil {
		t.Fatalf("click Clear skipped version: %v", err)
	}
	if err := tester.Click("Open Release Page"); err != nil {
		t.Fatalf("click Open Release Page: %v", err)
	}
	if checkCalls != 1 || selectedPolicy != config.UpdatePolicyAuto || clearCalls != 1 || openPageCalls != 1 {
		t.Fatalf("Settings -> Updates actions: check=%d policy=%q clear=%d openPage=%d",
			checkCalls, selectedPolicy, clearCalls, openPageCalls)
	}
}

func TestUpdateModalBindsOfferGenToActions(t *testing.T) {
	vm := sampleViewModel()
	vm.AppVersion = "1.0.0"
	vm.Update = UpdateState{
		ModalOpen: true,
		OfferGen:  7,
		Snapshot: updater.Snapshot{
			Status:         updater.StatusAvailable,
			CurrentVersion: "1.0.0",
			Available: &updater.AvailableUpdate{
				Version: "1.1.0",
				Notes:   "Release 1.1.0",
			},
		},
	}
	snap := ui.NewSignal(&vm)

	type dlCall struct {
		gen     uint64
		metered bool
	}
	var (
		dlCalls     []dlCall
		remindGens  []uint64
		skipGens    []uint64
	)
	act := Actions{
		StartUpdateDownloadForOffer: func(offerGen uint64, allowMetered bool) {
			dlCalls = append(dlCalls, dlCall{gen: offerGen, metered: allowMetered})
		},
		RemindUpdateLaterForOffer: func(offerGen uint64) {
			remindGens = append(remindGens, offerGen)
		},
		SkipAvailableUpdateForOffer: func(offerGen uint64) {
			skipGens = append(skipGens, offerGen)
		},
	}
	tester := ui.NewTester(func() {
		LiveRoot(snap, act, nil)
	}, 1100, 760)

	if err := tester.Click("Download & Update"); err != nil {
		t.Fatalf("click Download & Update: %v", err)
	}
	if err := tester.Click("Remind Me Later"); err != nil {
		t.Fatalf("click Remind Me Later: %v", err)
	}
	if err := tester.Click("Skip This Version"); err != nil {
		t.Fatalf("click Skip This Version: %v", err)
	}

	// Updating OfferGen refreshes button closures even when Status stays StatusAvailable.
	next := vm
	next.Update.OfferGen = 8
	next.Update.Snapshot.Available = &updater.AvailableUpdate{Version: "1.2.0"}
	next.Update.Snapshot.MeteredPaused = true
	snap.Set(&next)
	tester.Frame()

	if err := tester.Click("Download on Metered Network"); err != nil {
		t.Fatalf("click Download on Metered Network: %v", err)
	}
	if len(dlCalls) != 2 || dlCalls[0] != (dlCall{gen: 7, metered: false}) || dlCalls[1] != (dlCall{gen: 8, metered: true}) {
		t.Fatalf("StartUpdateDownloadForOffer calls = %+v, want [{7 false} {8 true}]", dlCalls)
	}
	if len(remindGens) != 1 || remindGens[0] != 7 || len(skipGens) != 1 || skipGens[0] != 7 {
		t.Fatalf("remindGens=%v skipGens=%v, want [7] and [7]", remindGens, skipGens)
	}
}
