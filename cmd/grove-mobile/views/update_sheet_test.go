package views_test

import (
	"testing"
	"time"

	"grove/cmd/grove-mobile/views"
	"grove/internal/config"
	"grove/internal/mobile"
	"grove/internal/updater"

	"github.com/egoist/mygo/ui"
)

func TestShouldShowUpdateBadge(t *testing.T) {
	up := &updater.AvailableUpdate{Version: "0.8.0"}
	cases := []struct {
		name string
		snap updater.Snapshot
		want bool
	}{
		{"idle", updater.Snapshot{Status: updater.StatusIdle}, false},
		{"up_to_date", updater.Snapshot{Status: updater.StatusUpToDate}, false},
		{"error", updater.Snapshot{Status: updater.StatusError, LastError: "boom"}, false},
		{"available", updater.Snapshot{Status: updater.StatusAvailable, Available: up}, true},
		{"available_skipped", updater.Snapshot{Status: updater.StatusAvailable, Available: up, SkippedVersion: "0.8.0"}, false},
		{"available_dismissed", updater.Snapshot{Status: updater.StatusAvailable, Available: up, DismissedVersion: "0.8.0"}, false},
		{"downloading", updater.Snapshot{Status: updater.StatusDownloading, Available: up}, true},
		{"ready_to_install", updater.Snapshot{Status: updater.StatusReadyToInstall, Available: up}, true},
		{"read_only", updater.Snapshot{Status: updater.StatusReadOnly, Available: up}, true},
		{"read_only_skipped", updater.Snapshot{Status: updater.StatusReadOnly, Available: up, SkippedVersion: "0.8.0"}, false},
	}
	for _, tc := range cases {
		if got := views.ShouldShowUpdateBadge(tc.snap); got != tc.want {
			t.Errorf("%s: ShouldShowUpdateBadge = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestUpdateIndicatorAndSheetCompactAndUnfolded(t *testing.T) {
	modes := []struct {
		name string
		w, h float32
	}{
		{"Compact", 390, 844},
		{"Unfolded", 840, 900},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			s0 := makeFixtureState()
			sig := ui.NewSignalFunc(s0, nil)
			st := views.NewUIState(true)
			st.UpdateState.Set(updater.Snapshot{
				Status:         updater.StatusAvailable,
				CurrentVersion: "0.7.0",
				Policy:         config.UpdatePolicyAuto,
				MeteredPaused:  true,
				LastChecked:    time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC),
				SkippedVersion: "0.7.9",
				Available: &updater.AvailableUpdate{
					Version: "0.8.0",
					Size:    18 * 1024 * 1024,
					Notes:   "Signed Android APK updates and smoother diff scroll.",
				},
			})

			var (
				downloadAllowMetered bool
				downloadCalled       bool
				installCalled        bool
				checkCalled          bool
				policyChosen         string
				clearSkippedCalled   bool
			)
			hooks := views.PlatformHooks{
				UpdateEnabled: true,
				CheckUpdate:   func() { checkCalled = true },
				DownloadUpdate: func(allowMetered bool) {
					downloadCalled = true
					downloadAllowMetered = allowMetered
				},
				InstallUpdate:      func() { installCalled = true },
				SetUpdatePolicy:    func(p string) { policyChosen = p },
				ClearSkippedUpdate: func() { clearSkippedCalled = true },
			}

			tt := ui.NewTester(func() {
				views.Root(sig.Get, mobile.Actions{}, st, hooks)
			}, mode.w, mode.h)
			tt.Frame()

			// Non-blocking top-bar/rail update indicator should be present.
			if _, ok := tt.Find("App update available"); !ok {
				t.Fatalf("%s: expected top-bar/rail 'App update available' indicator", mode.name)
			}

			// Workspace drawer should expose the App Updates row.
			st.DrawerOpen.Set(true)
			tt.Frame()
			if _, ok := tt.Find("App Updates"); !ok {
				t.Fatalf("%s: expected 'App Updates' row in workspace drawer", mode.name)
			}
			st.DrawerOpen.Set(false)

			// Open Update bottom sheet and exercise metered pause -> cellular download.
			st.OpenSheet(views.SheetUpdate, s0.Target)
			tt.Frame()

			if err := tt.Click("Download on Cellular"); err != nil {
				t.Fatalf("%s: click 'Download on Cellular': %v", mode.name, err)
			}
			if !downloadCalled || !downloadAllowMetered {
				t.Fatalf("%s: expected DownloadUpdate(true), got called=%v allowMetered=%v", mode.name, downloadCalled, downloadAllowMetered)
			}

			if err := tt.Click("Check for Updates"); err != nil || !checkCalled {
				t.Fatalf("%s: expected CheckUpdate to fire: err=%v called=%v", mode.name, err, checkCalled)
			}
			if err := tt.Click("Policy: Manual"); err != nil || policyChosen != config.UpdatePolicyManual {
				t.Fatalf("%s: expected SetUpdatePolicy(manual), err=%v got %q", mode.name, err, policyChosen)
			}
			if err := tt.Click("Clear Skipped Version"); err != nil || !clearSkippedCalled {
				t.Fatalf("%s: expected ClearSkippedUpdate to fire: err=%v called=%v", mode.name, err, clearSkippedCalled)
			}

			// Transition through Downloading -> ReadyToInstall (with permission guidance) -> ReadOnly without panic.
			st.UpdateState.Set(updater.Snapshot{
				Status:          updater.StatusDownloading,
				CurrentVersion:  "0.7.0",
				Policy:          config.UpdatePolicyAuto,
				DownloadedBytes: 9 * 1024 * 1024,
				TotalBytes:      18 * 1024 * 1024,
				Available:       &updater.AvailableUpdate{Version: "0.8.0", Size: 18 * 1024 * 1024},
			})
			tt.Frame()

			st.UpdateState.Set(updater.Snapshot{
				Status:         updater.StatusReadyToInstall,
				CurrentVersion: "0.7.0",
				Policy:         config.UpdatePolicyAuto,
				StagedPath:     "/cache/updates/grove-v0.8.0.apk",
				LastError:      `Allow "Install unknown apps" for Grove in Android Settings, then tap Install Update again.`,
				Available:      &updater.AvailableUpdate{Version: "0.8.0", Size: 18 * 1024 * 1024, Notes: "Ready!"},
			})
			tt.Frame()
			if err := tt.Click("Install Update"); err != nil || !installCalled {
				t.Fatalf("%s: expected 'Install Update' button to fire InstallUpdate: err=%v called=%v", mode.name, err, installCalled)
			}

			st.UpdateState.Set(updater.Snapshot{
				Status:         updater.StatusReadOnly,
				CurrentVersion: "0.7.0",
				ReadOnlyReason: "Dev build without release signing key.",
				Available:      &updater.AvailableUpdate{Version: "0.8.0"},
			})
			tt.Frame()
			if _, ok := tt.Find("Open Releases Page"); !ok {
				t.Fatalf("%s: expected 'Open Releases Page' button in read-only mode", mode.name)
			}
		})
	}
}

func TestUpdateUIHiddenWhenDisabled(t *testing.T) {
	s0 := makeFixtureState()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.UpdateState.Set(updater.Snapshot{
		Status:    updater.StatusAvailable,
		Available: &updater.AvailableUpdate{Version: "0.8.0"},
	})
	st.DrawerOpen.Set(true)

	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{UpdateEnabled: false})
	}, 390, 844)
	tt.Frame()

	if _, ok := tt.Find("App update available"); ok {
		t.Fatal("update indicator should stay hidden when UpdateEnabled is false")
	}
	if _, ok := tt.Find("App Updates"); ok {
		t.Fatal("App Updates row should stay hidden when UpdateEnabled is false")
	}
}

func TestUpdateNavigationNeutralWhenSuppressed(t *testing.T) {
	cases := []struct {
		name string
		snap updater.Snapshot
	}{
		{
			name: "AvailableSkippedExact",
			snap: updater.Snapshot{
				Status:         updater.StatusAvailable,
				CurrentVersion: "0.7.0",
				SkippedVersion: "0.8.0",
				Available:      &updater.AvailableUpdate{Version: "0.8.0"},
			},
		},
		{
			name: "AvailableSkippedRollback",
			snap: updater.Snapshot{
				Status:         updater.StatusAvailable,
				CurrentVersion: "0.7.0",
				SkippedVersion: "0.9.0",
				Available:      &updater.AvailableUpdate{Version: "0.8.0"},
			},
		},
		{
			name: "AvailableDismissed",
			snap: updater.Snapshot{
				Status:           updater.StatusAvailable,
				CurrentVersion:   "0.7.0",
				DismissedVersion: "0.8.0",
				Available:        &updater.AvailableUpdate{Version: "0.8.0"},
			},
		},
		{
			name: "ReadyToInstallSkipped",
			snap: updater.Snapshot{
				Status:         updater.StatusReadyToInstall,
				CurrentVersion: "0.7.0",
				SkippedVersion: "0.8.0",
				StagedPath:     "/cache/updates/grove-v0.8.0.apk",
				Available:      &updater.AvailableUpdate{Version: "0.8.0"},
			},
		},
		{
			name: "ReadOnlyDismissed",
			snap: updater.Snapshot{
				Status:           updater.StatusReadOnly,
				CurrentVersion:   "0.7.0",
				DismissedVersion: "0.8.0",
				Available:        &updater.AvailableUpdate{Version: "0.8.0"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if views.ShouldShowUpdateBadge(tc.snap) {
				t.Fatalf("%s: expected ShouldShowUpdateBadge == false", tc.name)
			}

			s0 := makeFixtureState()
			sig := ui.NewSignalFunc(s0, nil)
			st := views.NewUIState(true)
			st.UpdateState.Set(tc.snap)
			hooks := views.PlatformHooks{UpdateEnabled: true}

			tt := ui.NewTester(func() {
				views.Root(sig.Get, mobile.Actions{}, st, hooks)
			}, 390, 844)

			// 1. Top bar badge hidden.
			tt.Frame()
			if _, ok := tt.Find("App update available"); ok {
				t.Fatalf("%s: top bar update badge should be hidden", tc.name)
			}

			// 2. Drawer App Updates row shows neutral current version, not offer text, and still opens sheet.
			st.DrawerOpen.Set(true)
			tt.Frame()
			if _, ok := tt.Find("App Updates"); !ok {
				t.Fatalf("%s: expected App Updates row in drawer", tc.name)
			}
			if _, ok := tt.Find("v0.7.0"); !ok {
				t.Fatalf("%s: expected neutral current version v0.7.0 subtitle in drawer", tc.name)
			}
			for _, forbidden := range []string{"v0.8.0 available", "v0.8.0 ready to install", "v0.8.0 available (manual)", "Ready to install"} {
				if _, ok := tt.Find(forbidden); ok {
					t.Fatalf("%s: drawer should not display suppressed offer text %q", tc.name, forbidden)
				}
			}

			if err := tt.Click("App Updates"); err != nil {
				t.Fatalf("%s: click App Updates in drawer: %v", tc.name, err)
			}
			tt.Frame()
			if st.Sheet.Get() != views.SheetUpdate {
				t.Fatalf("%s: clicking App Updates should still open SheetUpdate, got %v", tc.name, st.Sheet.Get())
			}

			// 3. Settings sheet App Updates row also stays neutral.
			st.CloseSheet()
			st.OpenSheet(views.SheetSettings, s0.Target)
			tt.Frame()
			if _, ok := tt.Find("v0.7.0"); !ok {
				t.Fatalf("%s: expected neutral current version v0.7.0 subtitle in settings", tc.name)
			}
			for _, forbidden := range []string{"v0.8.0 available", "v0.8.0 ready to install", "v0.8.0 available (manual)", "Ready to install"} {
				if _, ok := tt.Find(forbidden); ok {
					t.Fatalf("%s: settings sheet should not display suppressed offer text %q", tc.name, forbidden)
				}
			}
		})
	}
}
