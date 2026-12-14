package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grove/cmd/grove-gui/views"
	"grove/internal/config"
	"grove/internal/updater"
)

type fakeUpdateBackend struct {
	mu          sync.Mutex
	canSelf     bool
	roReason    string
	metered     bool
	rolledBack  string
	checkFn     func(ctx context.Context) (*updater.AvailableUpdate, error)
	installFn   func(ctx context.Context, progress func(downloaded, total int64)) error
	openURLFn   func(rawURL string) error
	relaunchCnt atomic.Int32
	checkCnt    atomic.Int32
	installCnt  atomic.Int32
	openedURLs  []string
}

func newFakeUpdateBackend() *fakeUpdateBackend {
	return &fakeUpdateBackend{canSelf: true}
}

func (f *fakeUpdateBackend) CanSelfUpdate() (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.canSelf, f.roReason
}

func (f *fakeUpdateBackend) Check(ctx context.Context) (*updater.AvailableUpdate, error) {
	f.checkCnt.Add(1)
	f.mu.Lock()
	fn := f.checkFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (f *fakeUpdateBackend) Install(ctx context.Context, progress func(downloaded, total int64)) error {
	f.installCnt.Add(1)
	f.mu.Lock()
	fn := f.installFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, progress)
	}
	if progress != nil {
		progress(50, 100)
		progress(100, 100)
	}
	return nil
}

func (f *fakeUpdateBackend) Relaunch() {
	f.relaunchCnt.Add(1)
}

func (f *fakeUpdateBackend) RolledBack() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rolledBack
}

func (f *fakeUpdateBackend) IsMetered() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.metered
}

func (f *fakeUpdateBackend) OpenURL(rawURL string) error {
	f.mu.Lock()
	f.openedURLs = append(f.openedURLs, rawURL)
	fn := f.openURLFn
	f.mu.Unlock()
	if fn != nil {
		return fn(rawURL)
	}
	return nil
}

func TestReadOnlyUpdateReason(t *testing.T) {
	if got := readOnlyUpdateReason("darwin", "/Volumes/Grove/Grove.app/Contents/MacOS/grove-gui", true); !strings.Contains(got, "/Applications") {
		t.Fatalf("darwin /Volumes reason = %q, want /Applications guidance", got)
	}
	if got := readOnlyUpdateReason("darwin", "/Applications/Grove.app/Contents/MacOS/grove-gui", false); !strings.Contains(got, "development build") {
		t.Fatalf("no-key reason = %q, want development build message", got)
	}
	if got := readOnlyUpdateReason("linux", "/usr/bin/grove-gui", true); !strings.Contains(got, "GitHub Releases") {
		t.Fatalf("unwritable reason = %q, want GitHub Releases message", got)
	}
}

func TestUpdatePolicyNotifyAutoManual(t *testing.T) {
	release := &updater.AvailableUpdate{
		Version:        "0.9.0",
		Notes:          "Bug fixes and faster diffs.",
		Size:           1024 * 1024,
		ReleasePageURL: "https://github.com/SunneeYang/grove/releases/tag/v0.9.0",
	}

	t.Run("notify", func(t *testing.T) {
		cfg := config.Default()
		cfg.Roots = []string{"/tmp/ws"}
		cfg.Update.Policy = config.UpdatePolicyNotify
		h := testController(t, cfg)

		fb := newFakeUpdateBackend()
		fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) { return release, nil }
		h.startUpdaterWithSchedule(fb, 15*time.Millisecond, time.Hour)

		vm := h.await(t, "notify discovers update", func(vm views.ViewModel) bool {
			return vm.Update.Snapshot.Status == updater.StatusAvailable
		})
		if vm.Update.ModalOpen {
			t.Fatal("background discovery must never auto-pop the Update modal")
		}
		if fb.installCnt.Load() != 0 {
			t.Fatalf("notify policy should not auto-download, got %d installs", fb.installCnt.Load())
		}
		if !vm.ShouldShowUpdatePill() {
			t.Fatal("expected toolbar update pill to be visible for available update")
		}
	})

	t.Run("auto", func(t *testing.T) {
		cfg := config.Default()
		cfg.Roots = []string{"/tmp/ws"}
		cfg.Update.Policy = config.UpdatePolicyAuto
		h := testController(t, cfg)

		fb := newFakeUpdateBackend()
		fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) { return release, nil }
		h.startUpdaterWithSchedule(fb, 15*time.Millisecond, time.Hour)

		vm := h.await(t, "auto downloads to ready_to_restart", func(vm views.ViewModel) bool {
			return vm.Update.Snapshot.Status == updater.StatusReadyToRestart
		})
		if vm.Update.ModalOpen {
			t.Fatal("auto background download must never auto-pop the Update modal")
		}
		if fb.installCnt.Load() != 1 {
			t.Fatalf("expected 1 auto install, got %d", fb.installCnt.Load())
		}
		if got := vm.UpdateMenuLabel(); got != "Restart to Update (v0.9.0)…" {
			t.Fatalf("UpdateMenuLabel() = %q, want Restart to Update (v0.9.0)…", got)
		}
	})

	t.Run("manual", func(t *testing.T) {
		cfg := config.Default()
		cfg.Roots = []string{"/tmp/ws"}
		cfg.Update.Policy = config.UpdatePolicyManual
		h := testController(t, cfg)

		fb := newFakeUpdateBackend()
		fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) { return release, nil }
		h.startUpdaterWithSchedule(fb, 10*time.Millisecond, 10*time.Millisecond)

		time.Sleep(40 * time.Millisecond)
		if fb.checkCnt.Load() != 0 {
			t.Fatalf("manual policy ran %d background checks, want 0", fb.checkCnt.Load())
		}

		// Manual CheckForUpdates still checks and opens modal.
		h.act.CheckForUpdates()
		vm := h.await(t, "manual check opens update modal", func(vm views.ViewModel) bool {
			return vm.Update.ModalOpen && vm.Update.Snapshot.Status == updater.StatusAvailable
		})
		if vm.Update.Snapshot.Available == nil || vm.Update.Snapshot.Available.Version != "0.9.0" {
			t.Fatalf("available update = %+v, want 0.9.0", vm.Update.Snapshot.Available)
		}
	})
}

func TestUpdateAutoMeteredPauseOverrideAndCancel(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/tmp/ws"}
	cfg.Update.Policy = config.UpdatePolicyAuto
	h := testController(t, cfg)

	fb := newFakeUpdateBackend()
	fb.metered = true
	fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
		return &updater.AvailableUpdate{Version: "0.9.0", Size: 2048}, nil
	}
	blockDL := make(chan struct{})
	startedDL := make(chan struct{}, 2)
	fb.installFn = func(ctx context.Context, progress func(downloaded, total int64)) error {
		startedDL <- struct{}{}
		if progress != nil {
			progress(1024, 2048)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-blockDL:
		}
		if progress != nil {
			progress(2048, 2048)
		}
		return nil
	}

	h.startUpdaterWithSchedule(fb, 10*time.Millisecond, time.Hour)
	vm := h.await(t, "auto pauses on metered network", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusAvailable && vm.Update.Snapshot.MeteredPaused
	})
	if fb.installCnt.Load() != 0 {
		t.Fatalf("metered auto check must not start download, got %d", fb.installCnt.Load())
	}
	if !vm.ShouldShowUpdatePill() {
		t.Fatal("toolbar pill should remain visible when metered paused")
	}

	// Non-override download stays paused on metered network.
	h.act.StartUpdateDownload(false)
	if fb.installCnt.Load() != 0 {
		t.Fatal("StartUpdateDownload(false) must not download on metered network")
	}

	// Metered override starts download; verify progress and cancellation.
	h.act.StartUpdateDownload(true)
	<-startedDL
	h.await(t, "downloading progress updated", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusDownloading && vm.Update.Snapshot.DownloadedBytes == 1024
	})
	h.act.CancelUpdateDownload()
	h.await(t, "cancelled download returns to available", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusAvailable && vm.Update.Snapshot.DownloadedBytes == 0
	})

	// Resume with metered override and let download complete.
	close(blockDL)
	h.act.StartUpdateDownload(true)
	<-startedDL
	h.await(t, "metered override completes to ready_to_restart", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusReadyToRestart
	})
}

func TestUpdateReadOnlyFallback(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/tmp/ws"}
	cfg.Update.Policy = config.UpdatePolicyAuto
	h := testController(t, cfg)

	fb := newFakeUpdateBackend()
	fb.canSelf = false
	fb.roReason = "Move Grove.app to /Applications to enable in-app updates."
	fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
		return &updater.AvailableUpdate{
			Version:        "0.9.1",
			ReleasePageURL: "https://github.com/SunneeYang/grove/releases/tag/v0.9.1",
		}, nil
	}

	h.startUpdaterWithSchedule(fb, 10*time.Millisecond, time.Hour)
	vm := h.await(t, "read-only update detected", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusReadOnly
	})
	if vm.Update.Snapshot.ReadOnlyReason != fb.roReason {
		t.Fatalf("ReadOnlyReason = %q, want %q", vm.Update.Snapshot.ReadOnlyReason, fb.roReason)
	}
	if fb.installCnt.Load() != 0 {
		t.Fatal("read-only build must never call Install")
	}
	if !vm.ShouldShowUpdatePill() {
		t.Fatal("read-only update should still show non-blocking toolbar pill")
	}

	h.act.OpenUpdateReleasePage()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		fb.mu.Lock()
		opened := slices.Clone(fb.openedURLs)
		fb.mu.Unlock()
		if len(opened) == 1 && opened[0] == "https://github.com/SunneeYang/grove/releases/tag/v0.9.1" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("OpenUpdateReleasePage did not open expected HTTPS URL")
}

func TestUpdateRemindLaterSkipPersistAndManualBypass(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/tmp/ws"}
	cfg.Update.Policy = config.UpdatePolicyAuto

	h := testController(t, cfg)
	cfgPath := h.Snapshot().ConfigPath
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	fb := newFakeUpdateBackend()
	fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
		return &updater.AvailableUpdate{Version: "0.9.2"}, nil
	}
	h.startUpdaterWithSchedule(fb, time.Hour, time.Hour)

	// Trigger manual check -> opens modal.
	h.act.CheckForUpdates()
	h.await(t, "manual check finds 0.9.2", func(vm views.ViewModel) bool {
		return vm.Update.ModalOpen && vm.Update.Snapshot.Available != nil
	})

	// Remind Me Later: session-only dismiss hides pill and closes modal without writing config.
	h.act.RemindUpdateLater()
	vm := h.await(t, "remind later hides pill", func(vm views.ViewModel) bool {
		return !vm.Update.ModalOpen && vm.Update.Snapshot.DismissedVersion == "0.9.2"
	})
	if vm.ShouldShowUpdatePill() {
		t.Fatal("RemindUpdateLater should hide toolbar pill")
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Update.SkippedVersion != "" {
		t.Fatalf("RemindUpdateLater persisted SkippedVersion=%q, want empty", loaded.Update.SkippedVersion)
	}

	// Skip This Version: persists to config.toml and suppresses background auto-download.
	h.act.SkipAvailableUpdate()
	h.await(t, "skip persists version", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.SkippedVersion == "0.9.2"
	})
	h.mu.Lock()
	h.flushSettingsLocked()
	h.mu.Unlock()

	loaded, err = config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Update.SkippedVersion != "0.9.2" {
		t.Fatalf("persisted SkippedVersion = %q, want 0.9.2", loaded.Update.SkippedVersion)
	}

	// Background check must NOT auto-download a skipped version.
	h.checkUpdates(context.Background(), false)
	time.Sleep(30 * time.Millisecond)
	if fb.installCnt.Load() != 0 {
		t.Fatalf("background check auto-downloaded skipped version (%d installs)", fb.installCnt.Load())
	}

	// Manual check bypasses skipped/dismissed and opens Update modal.
	h.act.CheckForUpdates()
	h.await(t, "manual check bypasses skipped version", func(vm views.ViewModel) bool {
		return vm.Update.ModalOpen && vm.Update.Snapshot.Status == updater.StatusAvailable
	})

	// ClearSkippedUpdate & SetUpdatePolicy persist immediately.
	h.act.ClearSkippedUpdate()
	h.act.SetUpdatePolicy(config.UpdatePolicyManual)
	h.await(t, "policy and cleared skip reflected", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.SkippedVersion == "" && vm.Update.Snapshot.Policy == config.UpdatePolicyManual
	})
	h.mu.Lock()
	h.flushSettingsLocked()
	h.mu.Unlock()

	loaded, err = config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Update.SkippedVersion != "" || loaded.Update.Policy != config.UpdatePolicyManual {
		t.Fatalf("persisted update config = %+v, want policy=manual skipped=''", loaded.Update)
	}
}

func TestUpdateRestartSafetyGuardrail(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/tmp/ws"}
	h := testController(t, cfg)

	fb := newFakeUpdateBackend()
	fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
		return &updater.AvailableUpdate{Version: "0.9.3"}, nil
	}
	h.startUpdaterWithSchedule(fb, time.Hour, time.Hour)

	h.act.CheckForUpdates()
	h.await(t, "available", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusAvailable
	})
	h.act.StartUpdateDownload(false)
	h.await(t, "ready to restart", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusReadyToRestart
	})

	// 1. Busy Git op + active remote peer client blocks immediate relaunch and opens confirmation state.
	h.change(func() {
		h.vm.SyncRunning = true
		h.vm.RemoteServer.Running = true
		h.vm.RemoteServer.ActiveClientCount = 2
	})
	h.act.RequestRestartToUpdate()
	vm := h.await(t, "restart confirmation shown", func(vm views.ViewModel) bool {
		return vm.Update.ModalOpen && vm.Update.RestartConfirmOpen
	})
	if fb.relaunchCnt.Load() != 0 {
		t.Fatal("must not relaunch while Git op and remote peer clients are active")
	}
	if len(vm.Update.RestartBlockers) < 2 {
		t.Fatalf("RestartBlockers = %v, want both Git sync and remote peer client blockers", vm.Update.RestartBlockers)
	}

	// 2. Cancel closes confirmation state without relaunching.
	h.act.CancelRestartConfirm()
	h.await(t, "restart confirm cancelled", func(vm views.ViewModel) bool {
		return !vm.Update.RestartConfirmOpen
	})
	if fb.relaunchCnt.Load() != 0 {
		t.Fatal("CancelRestartConfirm must not relaunch")
	}

	// 3. Wait & Notify When Ready notifies once active operations and peer clients finish.
	h.act.RequestRestartToUpdate()
	h.await(t, "confirm re-opened", func(vm views.ViewModel) bool { return vm.Update.RestartConfirmOpen })
	h.act.WaitRestartToUpdate()
	h.await(t, "waiting for idle restart", func(vm views.ViewModel) bool {
		return vm.Update.WaitForIdleRestart && !vm.Update.ModalOpen
	})
	h.change(func() {
		h.vm.SyncRunning = false
		h.vm.RemoteServer.ActiveClientCount = 0
	})
	vm = h.await(t, "ready-to-restart notification fired once idle", func(vm views.ViewModel) bool {
		return !vm.Update.WaitForIdleRestart && vm.Toast != nil && strings.Contains(vm.Toast.Text, "Ready to restart")
	})
	if !vm.Toast.Persistent {
		t.Fatal("idle ready-to-restart notification should be persistent")
	}

	// 4. Restart Anyway overrides active blockers and relaunches.
	h.change(func() { h.vm.BusyMessage = "Pushing changes…" })
	h.act.RequestRestartToUpdate()
	h.await(t, "confirm opened for busy push", func(vm views.ViewModel) bool { return vm.Update.RestartConfirmOpen })
	h.act.ConfirmRestartToUpdate()
	if fb.relaunchCnt.Load() != 1 {
		t.Fatalf("ConfirmRestartToUpdate relaunch count = %d, want 1", fb.relaunchCnt.Load())
	}

	// 5. Idle RequestRestartToUpdate relaunches directly without confirmation.
	h.change(func() { h.vm.BusyMessage = "" })
	h.act.RequestRestartToUpdate()
	if fb.relaunchCnt.Load() != 2 {
		t.Fatalf("idle RequestRestartToUpdate relaunch count = %d, want 2", fb.relaunchCnt.Load())
	}
}

func TestUpdateStartupRollbackNoticeAndSuppression(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/tmp/ws"}
	cfg.Update.Policy = config.UpdatePolicyAuto
	h := testController(t, cfg)

	fb := newFakeUpdateBackend()
	fb.rolledBack = "0.8.1"
	fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
		return &updater.AvailableUpdate{Version: "0.8.1"}, nil
	}

	h.startUpdaterWithSchedule(fb, 15*time.Millisecond, time.Hour)
	vm := h.await(t, "rollback toast surfaced", func(vm views.ViewModel) bool {
		return vm.Toast != nil && vm.Toast.Kind == views.ToastWarn
	})
	if !vm.Toast.Persistent || vm.Toast.Detail == "" || !strings.Contains(vm.Toast.Text, "0.8.1") {
		t.Fatalf("unexpected rollback toast: %+v", vm.Toast)
	}
	if vm.Update.Snapshot.RolledBackVersion != "0.8.1" {
		t.Fatalf("RolledBackVersion = %q, want 0.8.1", vm.Update.Snapshot.RolledBackVersion)
	}

	// Wait for background check: broken version must NOT be re-offered or auto-downloaded.
	deadline := time.Now().Add(2 * time.Second)
	for fb.checkCnt.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	if fb.installCnt.Load() != 0 {
		t.Fatalf("rolled-back version was auto-downloaded (%d installs)", fb.installCnt.Load())
	}
	if h.Snapshot().ShouldShowUpdatePill() {
		t.Fatal("rolled-back version should not show toolbar update pill")
	}
}

func TestUpdateBackgroundErrorsSilentAndManualFeedback(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/tmp/ws"}
	cfg.Update.Policy = config.UpdatePolicyNotify
	h := testController(t, cfg)

	fb := newFakeUpdateBackend()
	fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
		return nil, errors.New("network unreachable")
	}
	h.startUpdaterWithSchedule(fb, 10*time.Millisecond, time.Hour)

	vm := h.await(t, "background error recorded silently", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.LastError == "network unreachable"
	})
	if vm.Toast != nil {
		t.Fatalf("background check error should not show toast, got %+v", vm.Toast)
	}

	// Manual check error DOES show error toast.
	h.act.CheckForUpdates()
	vm = h.await(t, "manual check error shows toast", func(vm views.ViewModel) bool {
		return vm.Toast != nil && vm.Toast.Kind == views.ToastError
	})
	if !strings.Contains(vm.Toast.Detail, "network unreachable") {
		t.Fatalf("manual error toast detail = %q, want network unreachable", vm.Toast.Detail)
	}

	// Manual up-to-date check shows up-to-date feedback toast.
	fb.mu.Lock()
	fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) { return nil, nil }
	fb.mu.Unlock()
	h.act.CheckForUpdates()
	h.await(t, "manual up-to-date shows toast", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusUpToDate &&
			vm.Toast != nil && strings.Contains(vm.Toast.Text, "up to date")
	})
}
