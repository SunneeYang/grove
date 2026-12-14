package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/remote/peer"
	remoteruntime "grove/internal/remote/runtime"
	"grove/internal/updater"
)

type fakeUpdateBackend struct {
	mu            sync.Mutex
	canSelf       bool
	roReason      string
	metered       bool
	rolledBack    string
	checkFn       func(ctx context.Context) (*updater.AvailableUpdate, error)
	checkHandleFn func(ctx context.Context) (*updater.AvailableUpdate, updateInstallHandle, error)
	installFn     func(ctx context.Context, progress func(downloaded, total int64)) error
	openURLFn     func(rawURL string) error
	relaunchCnt   atomic.Int32
	checkCnt      atomic.Int32
	installCnt    atomic.Int32
	openedURLs    []string
}

func newFakeUpdateBackend() *fakeUpdateBackend {
	return &fakeUpdateBackend{canSelf: true}
}

func (f *fakeUpdateBackend) CanSelfUpdate() (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.canSelf, f.roReason
}

func (f *fakeUpdateBackend) Check(ctx context.Context) (*updater.AvailableUpdate, updateInstallHandle, error) {
	f.checkCnt.Add(1)
	f.mu.Lock()
	handleFn := f.checkHandleFn
	fn := f.checkFn
	canSelf := f.canSelf
	f.mu.Unlock()
	if handleFn != nil {
		return handleFn(ctx)
	}
	if fn != nil {
		up, err := fn(ctx)
		if err != nil || up == nil {
			return nil, nil, err
		}
		if !canSelf {
			return up, nil, nil
		}
		return up, updateInstallFunc(f.install), nil
	}
	return nil, nil, nil
}

func (f *fakeUpdateBackend) install(ctx context.Context, progress func(downloaded, total int64)) error {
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

// Regression test for Astra Finding #3:
// - Manual check for a skipped release cannot be superseded by a concurrent timer check.
// - Failed background check preserves existing (Available, installHandle) pair.
// - Background check during an active download does not overwrite UI or start a second install.
func TestUpdateCheckPriorityAtomicHandleAndDownloadIsolation(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/tmp/ws"}
	cfg.Update.Policy = config.UpdatePolicyAuto
	cfg.Update.SkippedVersion = "0.9.5"
	h := testController(t, cfg)

	manualStarted := make(chan struct{}, 1)
	releaseManual := make(chan struct{})
	var handle1Calls, handle2Calls atomic.Int32
	dlStarted := make(chan struct{}, 1)
	releaseDL := make(chan struct{})

	handle1 := updateInstallFunc(func(ctx context.Context, progress func(downloaded, total int64)) error {
		handle1Calls.Add(1)
		select {
		case dlStarted <- struct{}{}:
		default:
		}
		if progress != nil {
			progress(512, 1024)
		}
		<-releaseDL
		return nil
	})
	handle2 := updateInstallFunc(func(context.Context, func(downloaded, total int64)) error {
		handle2Calls.Add(1)
		return nil
	})

	fb := newFakeUpdateBackend()
	var mode atomic.Int32 // 0 = blocked manual check, 1 = failing bg check, 2 = new offer while downloading
	fb.checkHandleFn = func(ctx context.Context) (*updater.AvailableUpdate, updateInstallHandle, error) {
		switch mode.Load() {
		case 0:
			select {
			case manualStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseManual:
				return &updater.AvailableUpdate{Version: "0.9.5", Size: 1024}, handle1, nil
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		case 1:
			return nil, nil, errors.New("transient background failure")
		default:
			return &updater.AvailableUpdate{Version: "0.9.6", Size: 2048}, handle2, nil
		}
	}

	h.startUpdaterWithSchedule(fb, time.Hour, time.Hour)

	// 1. Start manual check for skipped v0.9.5; while it is in flight, fire a background timer check.
	h.act.CheckForUpdates()
	<-manualStarted
	h.checkUpdates(context.Background(), false)
	if fb.checkCnt.Load() != 1 {
		t.Fatalf("background check superseded in-flight manual check: checkCnt=%d, want 1", fb.checkCnt.Load())
	}

	close(releaseManual)
	vm := h.await(t, "manual check for skipped release opens modal", func(vm views.ViewModel) bool {
		return vm.Update.ModalOpen &&
			!vm.Update.ManualChecking &&
			vm.Update.Snapshot.Status == updater.StatusAvailable &&
			vm.Update.Snapshot.Available != nil &&
			vm.Update.Snapshot.Available.Version == "0.9.5"
	})
	if vm.Update.Snapshot.Available.Version != "0.9.5" {
		t.Fatalf("available version = %q, want 0.9.5", vm.Update.Snapshot.Available.Version)
	}

	// 2. Subsequent failing background check MUST preserve the existing offer and install handle.
	mode.Store(1)
	h.checkUpdates(context.Background(), false)
	h.await(t, "failed background check recorded without clearing offer", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.LastError == "transient background failure"
	})
	snap := h.Snapshot()
	if snap.Update.Snapshot.Status != updater.StatusAvailable || snap.Update.Snapshot.Available == nil || snap.Update.Snapshot.Available.Version != "0.9.5" {
		t.Fatalf("failed background check corrupted offer: status=%s avail=%+v", snap.Update.Snapshot.Status, snap.Update.Snapshot.Available)
	}

	// 3. Starting download uses the intact handle1; background check while downloading is ignored.
	mode.Store(2)
	h.act.StartUpdateDownload(false)
	<-dlStarted
	h.await(t, "downloading v0.9.5", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusDownloading
	})

	checksBefore := fb.checkCnt.Load()
	h.checkUpdates(context.Background(), false)
	time.Sleep(25 * time.Millisecond)
	if fb.checkCnt.Load() != checksBefore {
		t.Fatalf("background check ran during active download: before=%d after=%d", checksBefore, fb.checkCnt.Load())
	}
	if handle2Calls.Load() != 0 {
		t.Fatalf("background check triggered second install handle: %d", handle2Calls.Load())
	}

	close(releaseDL)
	vm = h.await(t, "v0.9.5 finishes to ready_to_restart", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusReadyToRestart
	})
	if handle1Calls.Load() != 1 {
		t.Fatalf("handle1 calls = %d, want 1", handle1Calls.Load())
	}
	if vm.Update.Snapshot.Available == nil || vm.Update.Snapshot.Available.Version != "0.9.5" {
		t.Fatalf("available version overwritten during download: %+v", vm.Update.Snapshot.Available)
	}
}

// Regression test for Astra Finding #4:
// Cancel keeps the installer exclusive until Install returns, blocks overlapping retries,
// and honors a late nil completion (after Install passed its pre-swap cancel check).
func TestUpdateCancelExclusiveAndLateSuccess(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{"/tmp/ws"}
	h := testController(t, cfg)

	installStarted := make(chan struct{}, 1)
	sawCancel := make(chan struct{}, 1)
	finishLateSuccess := make(chan struct{})

	fb := newFakeUpdateBackend()
	fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
		return &updater.AvailableUpdate{Version: "0.9.7", Size: 4096}, nil
	}
	fb.installFn = func(ctx context.Context, progress func(downloaded, total int64)) error {
		installStarted <- struct{}{}
		if progress != nil {
			progress(2048, 4096)
		}
		<-ctx.Done()
		sawCancel <- struct{}{}
		<-finishLateSuccess
		return nil // Simulate swap already committed past pre-swap cancel check.
	}

	h.startUpdaterWithSchedule(fb, time.Hour, time.Hour)
	h.act.CheckForUpdates()
	h.await(t, "update available", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusAvailable
	})

	h.act.StartUpdateDownload(false)
	<-installStarted
	h.await(t, "downloading", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusDownloading
	})

	// Request cancellation: status stays downloading+canceling until Install actually returns.
	h.act.CancelUpdateDownload()
	<-sawCancel
	vm := h.await(t, "canceling state reflected while install still in flight", func(vm views.ViewModel) bool {
		return vm.Update.DownloadCanceling
	})
	if vm.Update.Snapshot.Status != updater.StatusDownloading {
		t.Fatalf("status jumped to %s while install was still in flight, want downloading", vm.Update.Snapshot.Status)
	}

	// Overlapping retry attempts MUST be refused while install is still in flight.
	h.act.StartUpdateDownload(false)
	h.act.StartUpdateDownload(true)
	if fb.installCnt.Load() != 1 {
		t.Fatalf("overlapping StartUpdateDownload started %d installs, want 1", fb.installCnt.Load())
	}

	// Late success after cancel MUST transition to ReadyToRestart rather than discarding the swap.
	close(finishLateSuccess)
	vm = h.await(t, "late success honored as ready_to_restart", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusReadyToRestart && !vm.Update.DownloadCanceling
	})
	if vm.Update.Snapshot.DownloadedBytes != 4096 {
		t.Fatalf("DownloadedBytes = %d, want 4096", vm.Update.Snapshot.DownloadedBytes)
	}
}

// Regression test for Astra Findings #10 & #18:
// verifiedMyGoUpdateSource verifies detached Ed25519 manifest signatures before handing
// bytes to mygo.Updater and rejects loopback HTTP URLs on both Manifest and Open.
func TestVerifiedMyGoUpdateSource(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	const (
		appID  = "com.grove.gitcontrol"
		target = "darwin-arm64"
	)
	manifestBytes := []byte(`{"version":"0.9.8","url":"https://example.invalid/asset.tar.gz","size":12,"signature2":"AAAA"}`)
	validSig := updater.SignManifestBytes(priv, appID, target, manifestBytes)

	var (
		mu       sync.Mutex
		body     = manifestBytes
		sigBody  = validSig
		serveSig = true
	)
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/update-darwin-arm64.json":
			_, _ = w.Write(body)
		case "/update-darwin-arm64.json.sig":
			if !serveSig {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, sigBody)
		case "/asset.tar.gz":
			_, _ = io.WriteString(w, "archive-data")
		default:
			http.NotFound(w, r)
		}
	}))
	defer tlsSrv.Close()

	// Production-like strict client (AllowInsecureLoopback == false) using the TLS server's cert pool.
	client := &updater.Client{
		HTTPClient:            tlsSrv.Client(),
		RetryBackoffs:         []time.Duration{},
		AllowInsecureLoopback: false,
	}
	src := &verifiedMyGoUpdateSource{
		client:      client,
		manifestURL: tlsSrv.URL + "/update-darwin-arm64.json",
		appID:       appID,
		target:      target,
		publicKey:   pubB64,
	}

	// 1. Valid detached signature over HTTPS succeeds.
	rc, err := src.Manifest(context.Background(), false)
	if err != nil {
		t.Fatalf("valid signed manifest rejected: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(got) != string(manifestBytes) {
		t.Fatalf("manifest bytes = %q, err=%v", string(got), err)
	}
	assetRC, err := src.Open(context.Background(), tlsSrv.URL+"/asset.tar.gz")
	if err != nil {
		t.Fatalf("HTTPS Open failed: %v", err)
	}
	assetGot, _ := io.ReadAll(assetRC)
	_ = assetRC.Close()
	if string(assetGot) != "archive-data" {
		t.Fatalf("asset bytes = %q, want archive-data", string(assetGot))
	}

	// 2. Tampered manifest JSON MUST be rejected before mygo.Updater sees it.
	mu.Lock()
	body = []byte(`{"version":"9.9.9","url":"https://evil.invalid/a.tar.gz","size":12,"signature2":"AAAA"}`)
	mu.Unlock()
	if _, err := src.Manifest(context.Background(), false); err == nil {
		t.Fatal("tampered manifest was accepted")
	}

	// 3. Missing detached .sig MUST be rejected.
	mu.Lock()
	body = manifestBytes
	serveSig = false
	mu.Unlock()
	if _, err := src.Manifest(context.Background(), false); err == nil {
		t.Fatal("manifest without .sig was accepted")
	}

	// 4. Plain HTTP loopback URLs MUST be rejected on both Manifest and Open.
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("plain HTTP loopback server should never be contacted: %s", r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	defer httpSrv.Close()

	httpSrc := &verifiedMyGoUpdateSource{
		client:      client,
		manifestURL: httpSrv.URL + "/update-darwin-arm64.json",
		appID:       appID,
		target:      target,
		publicKey:   pubB64,
	}
	if _, err := httpSrc.Manifest(context.Background(), false); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("HTTP loopback Manifest err = %v, want HTTPS refusal", err)
	}
	if _, err := httpSrc.Open(context.Background(), httpSrv.URL+"/asset.tar.gz"); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("HTTP loopback Open err = %v, want HTTPS refusal", err)
	}
}

// Regression test for Astra Finding #12:
// RequestRestartToUpdate flushes settings first and checks live PeerServerStatus even before
// the 2-second UI status poll updates ActiveClientCount.
func TestUpdateRestartChecksLivePeerAfterFlush(t *testing.T) {
	hostRoot := t.TempDir()
	hostCfg := config.Default()
	hostCfg.Roots = []string{hostRoot}
	hostCfgPath := filepath.Join(t.TempDir(), "host-config.toml")
	if err := config.Save(hostCfgPath, hostCfg); err != nil {
		t.Fatal(err)
	}
	hostBus := eventbus.New()
	hostSvcs := app.NewServices(hostCfg, hostBus)
	hostCtrl := newControllerWithServices(hostCfg, hostBus, hostSvcs, hostCfgPath, nil, nil, func(opts *remoteruntime.Options) {
		opts.AuthStoreDir = filepath.Join(t.TempDir(), "host-auth")
		// Freeze periodic UI polling so ActiveClientCount stays stale (0) when a peer connects.
		opts.PeerStatusPollInterval = time.Hour
	})
	t.Cleanup(hostCtrl.Close)

	fb := newFakeUpdateBackend()
	fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
		return &updater.AvailableUpdate{Version: "0.9.9"}, nil
	}
	hostCtrl.startUpdaterWithSchedule(fb, time.Hour, time.Hour)
	hostCtrl.CheckForUpdates()
	waitForVM(t, hostCtrl, "update available", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusAvailable
	})
	hostCtrl.StartUpdateDownload(false)
	waitForVM(t, hostCtrl, "ready to restart", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusReadyToRestart
	})

	// Start embedded PeerHost on a loopback ephemeral port and open pairing.
	st, err := hostCtrl.remoteMgr.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"})
	if err != nil || !st.Running || len(st.BindStatuses) == 0 || !st.BindStatuses[0].Active {
		t.Fatalf("SetPeerServerEnabled = %+v, err=%v", st, err)
	}
	pairing, err := hostCtrl.remoteMgr.GeneratePairingInvite(st.BindStatuses[0].Address, peer.DefaultPairingTTL)
	if err != nil || !pairing.Active {
		t.Fatalf("GeneratePairingInvite = %+v, err=%v", pairing, err)
	}

	// Pair and connect a real peer client controller.
	clientCfg := config.Default()
	clientCfg.Roots = []string{t.TempDir()}
	clientBus := eventbus.New()
	clientSvcs := app.NewServices(clientCfg, clientBus)
	clientCtrl := newControllerWithServices(clientCfg, clientBus, clientSvcs, filepath.Join(t.TempDir(), "client-config.toml"), nil, nil, func(opts *remoteruntime.Options) {
		opts.AuthStoreDir = filepath.Join(t.TempDir(), "client-auth")
	})
	clientClosed := false
	closeClient := func() {
		if !clientClosed {
			clientClosed = true
			clientCtrl.Close()
		}
	}
	t.Cleanup(closeClient)

	clientCtrl.Actions().PairPeerHost(pairing.InviteURI, "Live Host")
	deadline := time.Now().Add(10 * time.Second)
	for len(hostCtrl.remoteMgr.PeerServerStatus().ActiveClients) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for peer client to connect to host")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Confirm the cached UI snapshot still reports 0 active clients (stale poll window).
	if got := hostCtrl.Snapshot().RemoteServer.ActiveClientCount; got != 0 {
		t.Fatalf("expected stale UI ActiveClientCount == 0 before poll, got %d", got)
	}

	// Queue a settings mutation to verify RequestRestartToUpdate flushes config before deciding.
	hostCtrl.SetUpdatePolicy(config.UpdatePolicyManual)

	// RequestRestartToUpdate MUST query live PeerServerStatus and block with confirmation.
	hostCtrl.RequestRestartToUpdate()
	if fb.relaunchCnt.Load() != 0 {
		t.Fatal("RequestRestartToUpdate relaunched despite a live connected Peer client")
	}
	vm := hostCtrl.Snapshot()
	if !vm.Update.RestartConfirmOpen || len(vm.Update.RestartBlockers) == 0 {
		t.Fatalf("expected RestartConfirmOpen with live peer blocker, got open=%v blockers=%v", vm.Update.RestartConfirmOpen, vm.Update.RestartBlockers)
	}
	if !strings.Contains(strings.Join(vm.Update.RestartBlockers, "; "), "remote peer client") {
		t.Fatalf("RestartBlockers = %v, want remote peer client blocker", vm.Update.RestartBlockers)
	}
	loadedCfg, err := config.Load(hostCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if loadedCfg.Update.Policy != config.UpdatePolicyManual {
		t.Fatalf("config was not flushed before restart decision: policy=%q", loadedCfg.Update.Policy)
	}

	// Once the peer disconnects, RequestRestartToUpdate sees live count == 0 and relaunches.
	closeClient()
	deadline = time.Now().Add(10 * time.Second)
	for len(hostCtrl.remoteMgr.PeerServerStatus().ActiveClients) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for peer client disconnect")
		}
		time.Sleep(20 * time.Millisecond)
	}
	hostCtrl.RequestRestartToUpdate()
	if fb.relaunchCnt.Load() != 1 {
		t.Fatalf("RequestRestartToUpdate relaunch count after peer disconnect = %d, want 1", fb.relaunchCnt.Load())
	}
}

// Regression test for Astra Finding #13:
// Transitioning from Wi-Fi to a metered network cancels active automatic downloads (restoring
// a metered-paused offer), honors late-success if swap already committed, and leaves
// user-consented downloads uninterrupted.
func TestUpdateMeteredTransitionMidDownload(t *testing.T) {
	t.Run("auto_canceled_to_metered_paused", func(t *testing.T) {
		cfg := config.Default()
		cfg.Roots = []string{"/tmp/ws"}
		cfg.Update.Policy = config.UpdatePolicyAuto
		h := testController(t, cfg)

		started := make(chan struct{}, 2)
		fb := newFakeUpdateBackend()
		fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
			return &updater.AvailableUpdate{Version: "0.9.10", Size: 2048}, nil
		}
		var firstAttempt atomic.Bool
		firstAttempt.Store(true)
		fb.installFn = func(ctx context.Context, _ func(downloaded, total int64)) error {
			started <- struct{}{}
			if firstAttempt.Swap(false) {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}

		h.startUpdaterWithSchedule(fb, 10*time.Millisecond, time.Hour)
		<-started
		h.await(t, "auto download started", func(vm views.ViewModel) bool {
			return vm.Update.Snapshot.Status == updater.StatusDownloading
		})

		h.OnUpdateNetworkChanged(true, true)
		vm := h.await(t, "auto download paused on metered transition", func(vm views.ViewModel) bool {
			return vm.Update.Snapshot.Status == updater.StatusAvailable && vm.Update.Snapshot.MeteredPaused
		})
		if vm.Update.DownloadCanceling {
			t.Fatal("DownloadCanceling should clear once install exits")
		}

		// User can still explicitly resume with the preserved install handle.
		h.act.StartUpdateDownload(true)
		<-started
		h.await(t, "manual override completes", func(vm views.ViewModel) bool {
			return vm.Update.Snapshot.Status == updater.StatusReadyToRestart
		})
	})

	t.Run("auto_late_success_honored", func(t *testing.T) {
		cfg := config.Default()
		cfg.Roots = []string{"/tmp/ws"}
		cfg.Update.Policy = config.UpdatePolicyAuto
		h := testController(t, cfg)

		started := make(chan struct{}, 1)
		release := make(chan struct{})
		fb := newFakeUpdateBackend()
		fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
			return &updater.AvailableUpdate{Version: "0.9.11", Size: 2048}, nil
		}
		fb.installFn = func(ctx context.Context, _ func(downloaded, total int64)) error {
			started <- struct{}{}
			<-ctx.Done()
			<-release
			return nil
		}

		h.startUpdaterWithSchedule(fb, 10*time.Millisecond, time.Hour)
		<-started
		h.OnUpdateNetworkChanged(true, true)
		close(release)

		vm := h.await(t, "late success after metered cancel becomes ready_to_restart", func(vm views.ViewModel) bool {
			return vm.Update.Snapshot.Status == updater.StatusReadyToRestart
		})
		if vm.Update.Snapshot.MeteredPaused {
			t.Fatal("MeteredPaused should be false when update succeeded")
		}
	})

	t.Run("manual_consented_unaffected", func(t *testing.T) {
		cfg := config.Default()
		cfg.Roots = []string{"/tmp/ws"}
		cfg.Update.Policy = config.UpdatePolicyNotify
		h := testController(t, cfg)

		started := make(chan struct{}, 1)
		release := make(chan struct{})
		var canceled atomic.Bool
		fb := newFakeUpdateBackend()
		fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
			return &updater.AvailableUpdate{Version: "0.9.12", Size: 2048}, nil
		}
		fb.installFn = func(ctx context.Context, _ func(downloaded, total int64)) error {
			started <- struct{}{}
			select {
			case <-ctx.Done():
				canceled.Store(true)
				return ctx.Err()
			case <-release:
				return nil
			}
		}

		h.startUpdaterWithSchedule(fb, time.Hour, time.Hour)
		h.act.CheckForUpdates()
		h.await(t, "available", func(vm views.ViewModel) bool {
			return vm.Update.Snapshot.Status == updater.StatusAvailable
		})
		h.act.StartUpdateDownload(false)
		<-started

		// Switching to metered MUST NOT cancel a user-consented download.
		h.OnUpdateNetworkChanged(true, true)
		time.Sleep(25 * time.Millisecond)
		close(release)

		h.await(t, "user-consented download completes despite metered switch", func(vm views.ViewModel) bool {
			return vm.Update.Snapshot.Status == updater.StatusReadyToRestart
		})
		if canceled.Load() {
			t.Fatal("user-consented download was canceled on metered network transition")
		}
	})
}

// Regression test for Astra Finding #19:
// Directory writability probe catches unwritable directories, and permission errors during
// Install downgrade cleanly to StatusReadOnly without looping in Auto mode.
func TestUpdatePermissionErrorDowngradesToReadOnly(t *testing.T) {
	if !isDirWritable(t.TempDir()) {
		t.Fatal("isDirWritable returned false for fresh temp dir")
	}
	if isDirWritable(filepath.Join(t.TempDir(), "does-not-exist")) {
		t.Fatal("isDirWritable returned true for non-existent dir")
	}

	cfg := config.Default()
	cfg.Roots = []string{"/tmp/ws"}
	cfg.Update.Policy = config.UpdatePolicyAuto
	h := testController(t, cfg)

	fb := newFakeUpdateBackend()
	fb.checkFn = func(context.Context) (*updater.AvailableUpdate, error) {
		return &updater.AvailableUpdate{
			Version:        "0.9.13",
			ReleasePageURL: "https://github.com/SunneeYang/grove/releases/tag/v0.9.13",
		}, nil
	}
	fb.installFn = func(context.Context, func(downloaded, total int64)) error {
		return errors.Join(errors.New("mygo: installing the update"), os.ErrPermission)
	}

	h.startUpdaterWithSchedule(fb, 10*time.Millisecond, time.Hour)
	vm := h.await(t, "permission failure downgrades to read_only", func(vm views.ViewModel) bool {
		return vm.Update.Snapshot.Status == updater.StatusReadOnly
	})
	if !strings.Contains(vm.Update.Snapshot.ReadOnlyReason, "GitHub Releases") {
		t.Fatalf("ReadOnlyReason = %q, want GitHub Releases guidance", vm.Update.Snapshot.ReadOnlyReason)
	}
	if vm.Update.Snapshot.LastError != "" {
		t.Fatalf("LastError = %q, want empty after read-only downgrade", vm.Update.Snapshot.LastError)
	}
	if fb.installCnt.Load() != 1 {
		t.Fatalf("installCnt = %d, want 1", fb.installCnt.Load())
	}

	// Subsequent background checks MUST stay in StatusReadOnly and NOT re-trigger Auto download.
	h.checkUpdates(context.Background(), false)
	time.Sleep(30 * time.Millisecond)
	if fb.installCnt.Load() != 1 {
		t.Fatalf("background check retried Auto install after permission downgrade: installCnt=%d", fb.installCnt.Load())
	}
	if got := h.Snapshot().Update.Snapshot.Status; got != updater.StatusReadOnly {
		t.Fatalf("status after subsequent check = %s, want read_only", got)
	}
}
