package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grove/cmd/grove-mobile/apkinstaller"
	"grove/internal/buildinfo"
	"grove/internal/config"
	"grove/internal/updater"
)

type updateTestServer struct {
	srv     *httptest.Server
	pubKey  string
	privKey ed25519.PrivateKey
	apkBody []byte
}

func newUpdateTestServer(t *testing.T, version, notes string, apkBody []byte, tamperSig bool) *updateTestServer {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(apkBody)
	sig := updater.SignFile(priv, updater.File{
		App:     buildinfo.AndroidIdentifier,
		Kind:    "archive",
		Target:  androidUpdateTarget,
		Version: version,
	}, sum[:])
	if tamperSig {
		// Flip bytes in a valid-length signature so Check accepts format but DownloadVerified rejects it.
		raw, _ := base64.StdEncoding.DecodeString(sig)
		raw[0] ^= 0xff
		sig = base64.StdEncoding.EncodeToString(raw)
	}

	ts := &updateTestServer{
		pubKey:  base64.StdEncoding.EncodeToString(pub),
		privKey: priv,
		apkBody: apkBody,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/update-android-arm64.json", func(w http.ResponseWriter, r *http.Request) {
		m := updater.Manifest{
			Version:    version,
			Notes:      notes,
			URL:        ts.srv.URL + "/grove-mobile-" + version + ".apk",
			Size:       int64(len(apkBody)),
			Signature2: sig,
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(m)
	})
	mux.HandleFunc("/grove-mobile-"+version+".apk", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(apkBody)
	})
	ts.srv = httptest.NewServer(mux)
	t.Cleanup(ts.srv.Close)
	return ts
}

func TestMobileUpdateManagerDisabledNoOp(t *testing.T) {
	mgr := newMobileUpdateManager(mobileUpdateConfig{
		Enabled:        false,
		DataDir:        t.TempDir(),
		CacheDir:       t.TempDir(),
		CurrentVersion: "0.7.0",
	})
	mgr.Start(context.Background())
	mgr.CheckNow()
	mgr.DownloadNow(true)
	mgr.InstallNow()
	mgr.Stop()
	if snap := mgr.Snapshot(); snap.Status != updater.StatusIdle {
		t.Fatalf("disabled manager status = %q, want idle", snap.Status)
	}
}

func TestMobileUpdateManagerNotifyAndVerifiedDownloadAndCacheCleanup(t *testing.T) {
	apkData := []byte("signed-android-apk-payload-v0.8.0")
	ts := newUpdateTestServer(t, "0.8.0", "Android updater support", apkData, false)

	dataDir := t.TempDir()
	cacheDir := t.TempDir()
	oldAPK := filepath.Join(cacheDir, "updates", "grove-v0.7.5.apk")
	if err := os.MkdirAll(filepath.Dir(oldAPK), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldAPK, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := newMobileUpdateManager(mobileUpdateConfig{
		Enabled:        true,
		DataDir:        dataDir,
		CacheDir:       cacheDir,
		CurrentVersion: "0.7.0",
		FeedURL:        ts.srv.URL + "/update-android-arm64.json",
		PublicKey:      ts.pubKey,
		Client:         &updater.Client{HTTPClient: ts.srv.Client(), RetryBackoffs: []time.Duration{}},
		IsMetered:      func() bool { return false },
	})
	defer mgr.Stop()

	mgr.CheckNow()
	mgr.Wait()

	snap := mgr.Snapshot()
	if snap.Status != updater.StatusAvailable || snap.Available == nil || snap.Available.Version != "0.8.0" {
		t.Fatalf("notify check snap = %+v, want StatusAvailable 0.8.0", snap)
	}
	if snap.StagedPath != "" {
		t.Fatalf("notify mode should not auto-download, got staged=%q", snap.StagedPath)
	}

	mgr.DownloadNow(true)
	mgr.Wait()

	snap = mgr.Snapshot()
	if snap.Status != updater.StatusReadyToInstall {
		t.Fatalf("after DownloadNow status = %q (err=%q), want ready_to_install", snap.Status, snap.LastError)
	}
	wantPath := filepath.Join(cacheDir, "updates", "grove-v0.8.0.apk")
	if snap.StagedPath != wantPath {
		t.Fatalf("StagedPath = %q, want %q", snap.StagedPath, wantPath)
	}
	gotBytes, err := os.ReadFile(wantPath)
	if err != nil || string(gotBytes) != string(apkData) {
		t.Fatalf("staged file mismatch: err=%v len=%d", err, len(gotBytes))
	}
	if _, err := os.Stat(oldAPK); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected old cached APK %s to be cleaned up, err=%v", oldAPK, err)
	}
}

func TestMobileUpdateManagerAutoWiFiVsMeteredCellular(t *testing.T) {
	apkData := []byte("signed-android-apk-v0.9.0")
	ts := newUpdateTestServer(t, "0.9.0", "Auto download test", apkData, false)

	t.Run("AutoOnWiFiDownloadsAutomatically", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := saveUpdatePrefs(dataDir, updatePrefs{Policy: config.UpdatePolicyAuto}); err != nil {
			t.Fatal(err)
		}
		mgr := newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        dataDir,
			CacheDir:       t.TempDir(),
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         &updater.Client{HTTPClient: ts.srv.Client(), RetryBackoffs: []time.Duration{}},
			IsMetered:      func() bool { return false },
		})
		defer mgr.Stop()

		mgr.CheckNow()
		mgr.Wait()

		snap := mgr.Snapshot()
		if snap.Status != updater.StatusReadyToInstall || snap.MeteredPaused {
			t.Fatalf("auto on Wi-Fi snap = %+v, want ready_to_install without metered pause", snap)
		}
	})

	t.Run("AutoOnMeteredPausesUntilUserConfirms", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := saveUpdatePrefs(dataDir, updatePrefs{Policy: config.UpdatePolicyAuto}); err != nil {
			t.Fatal(err)
		}
		var metered atomic.Bool
		metered.Store(true)
		mgr := newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        dataDir,
			CacheDir:       t.TempDir(),
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         &updater.Client{HTTPClient: ts.srv.Client(), RetryBackoffs: []time.Duration{}},
			IsMetered:      metered.Load,
		})
		defer mgr.Stop()

		mgr.CheckNow()
		mgr.Wait()

		snap := mgr.Snapshot()
		if snap.Status != updater.StatusAvailable || !snap.MeteredPaused || snap.StagedPath != "" {
			t.Fatalf("auto on cellular snap = %+v, want available + MeteredPaused", snap)
		}

		// User explicitly confirms "Download on Cellular".
		mgr.DownloadNow(true)
		mgr.Wait()

		snap = mgr.Snapshot()
		if snap.Status != updater.StatusReadyToInstall || snap.MeteredPaused {
			t.Fatalf("after manual cellular override snap = %+v, want ready_to_install", snap)
		}
	})

	t.Run("AutoOnMeteredResumesWhenWiFiReturns", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := saveUpdatePrefs(dataDir, updatePrefs{Policy: config.UpdatePolicyAuto}); err != nil {
			t.Fatal(err)
		}
		var metered atomic.Bool
		metered.Store(true)
		mgr := newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        dataDir,
			CacheDir:       t.TempDir(),
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         &updater.Client{HTTPClient: ts.srv.Client(), RetryBackoffs: []time.Duration{}},
			IsMetered:      metered.Load,
		})
		defer mgr.Stop()

		mgr.CheckNow()
		mgr.Wait()
		if !mgr.Snapshot().MeteredPaused {
			t.Fatal("expected MeteredPaused on cellular")
		}

		metered.Store(false)
		mgr.HandleNetworkChanged(true, false)
		mgr.Wait()
		if snap := mgr.Snapshot(); snap.Status != updater.StatusReadyToInstall {
			t.Fatalf("after Wi-Fi reconnect status = %q, want ready_to_install", snap.Status)
		}
	})
}

func TestMobileUpdateManagerRejectsInvalidEd25519Signature(t *testing.T) {
	ts := newUpdateTestServer(t, "0.8.0", "Tampered", []byte("corrupted-apk"), true)
	cacheDir := t.TempDir()

	mgr := newMobileUpdateManager(mobileUpdateConfig{
		Enabled:        true,
		DataDir:        t.TempDir(),
		CacheDir:       cacheDir,
		CurrentVersion: "0.7.0",
		FeedURL:        ts.srv.URL + "/update-android-arm64.json",
		PublicKey:      ts.pubKey,
		Client:         &updater.Client{HTTPClient: ts.srv.Client(), RetryBackoffs: []time.Duration{}},
	})
	defer mgr.Stop()

	mgr.CheckNow()
	mgr.Wait()
	mgr.DownloadNow(true)
	mgr.Wait()

	snap := mgr.Snapshot()
	if snap.Status != updater.StatusError || !strings.Contains(snap.LastError, "not signed") {
		t.Fatalf("tampered sig snap = %+v, want StatusError mentioning signature", snap)
	}
	if snap.StagedPath != "" {
		t.Fatalf("tampered APK must not set StagedPath, got %q", snap.StagedPath)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "updates", "grove-v0.8.0.apk")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tampered APK must not exist at destination path")
	}
}

func TestMobileUpdateManagerInstallPermissionRequiredUX(t *testing.T) {
	ts := newUpdateTestServer(t, "0.8.0", "Install permission test", []byte("apk-bytes"), false)
	var (
		mu       sync.Mutex
		toasts   []string
		attempts int
	)
	mgr := newMobileUpdateManager(mobileUpdateConfig{
		Enabled:        true,
		DataDir:        t.TempDir(),
		CacheDir:       t.TempDir(),
		CurrentVersion: "0.7.0",
		FeedURL:        ts.srv.URL + "/update-android-arm64.json",
		PublicKey:      ts.pubKey,
		Client:         &updater.Client{HTTPClient: ts.srv.Client(), RetryBackoffs: []time.Duration{}},
		InstallAPK: func(_ context.Context, _ string) error {
			mu.Lock()
			defer mu.Unlock()
			attempts++
			if attempts == 1 {
				return apkinstaller.ErrPermissionRequired
			}
			return nil
		},
		OnToast: func(msg string) {
			mu.Lock()
			toasts = append(toasts, msg)
			mu.Unlock()
		},
	})
	defer mgr.Stop()

	mgr.CheckNow()
	mgr.Wait()
	mgr.DownloadNow(true)
	mgr.Wait()

	mgr.InstallNow()
	mgr.Wait()

	snap := mgr.Snapshot()
	if snap.Status != updater.StatusReadyToInstall || snap.StagedPath == "" {
		t.Fatalf("after ErrPermissionRequired snap = %+v, want ReadyToInstall preserved", snap)
	}
	if !strings.Contains(snap.LastError, "Install unknown apps") {
		t.Fatalf("LastError = %q, want unknown apps guidance", snap.LastError)
	}
	mu.Lock()
	gotToasts := append([]string(nil), toasts...)
	mu.Unlock()
	if len(gotToasts) != 1 || !strings.Contains(gotToasts[0], "Install unknown apps") {
		t.Fatalf("toasts = %v, want permission guidance toast", gotToasts)
	}

	// Second tap succeeds and clears the error banner.
	mgr.InstallNow()
	mgr.Wait()
	if snap := mgr.Snapshot(); snap.LastError != "" || snap.Status != updater.StatusReadyToInstall {
		t.Fatalf("second install snap = %+v, want cleared LastError", snap)
	}
}

func TestMobileUpdateManagerSkipRemindAndManualCheck(t *testing.T) {
	ts := newUpdateTestServer(t, "0.8.0", "Release notes", []byte("apk"), false)
	dataDir := t.TempDir()
	mgr := newMobileUpdateManager(mobileUpdateConfig{
		Enabled:        true,
		DataDir:        dataDir,
		CacheDir:       t.TempDir(),
		CurrentVersion: "0.7.0",
		FeedURL:        ts.srv.URL + "/update-android-arm64.json",
		PublicKey:      ts.pubKey,
		Client:         &updater.Client{HTTPClient: ts.srv.Client(), RetryBackoffs: []time.Duration{}},
	})
	defer mgr.Stop()

	mgr.CheckNow()
	mgr.Wait()

	mgr.RemindLater()
	snap := mgr.Snapshot()
	if snap.DismissedVersion != "0.8.0" || snap.SkippedVersion != "" {
		t.Fatalf("after RemindLater snap = %+v", snap)
	}
	if updater.ShouldNotify("0.8.0", snap.SkippedVersion, snap.DismissedVersion, false) {
		t.Fatal("background notification should be suppressed after RemindLater")
	}

	// Manual check clears in-memory DismissedVersion.
	mgr.CheckNow()
	mgr.Wait()
	if snap := mgr.Snapshot(); snap.DismissedVersion != "" {
		t.Fatalf("manual check should clear DismissedVersion, got %q", snap.DismissedVersion)
	}

	// SkipVersion persists to update_prefs.json and suppresses background auto-download.
	mgr.SkipVersion()
	if persisted := loadUpdatePrefs(dataDir); persisted.SkippedVersion != "0.8.0" {
		t.Fatalf("persisted skipped = %q, want 0.8.0", persisted.SkippedVersion)
	}
	mgr.SetPolicy(config.UpdatePolicyAuto)
	mgr.runCheck(context.Background(), false)
	if snap := mgr.Snapshot(); snap.Status != updater.StatusAvailable || snap.StagedPath != "" {
		t.Fatalf("background check on skipped version should not auto-download: %+v", snap)
	}

	mgr.ClearSkippedVersion()
	if persisted := loadUpdatePrefs(dataDir); persisted.SkippedVersion != "" {
		t.Fatalf("after ClearSkippedVersion persisted = %q, want empty", persisted.SkippedVersion)
	}
}

func TestMobileUpdateManagerDevBuildFallbackToReleaseURL(t *testing.T) {
	ts := newUpdateTestServer(t, "0.8.0", "Dev fallback notes", []byte("apk"), false)
	var openedURL string
	var mu sync.Mutex
	mgr := newMobileUpdateManager(mobileUpdateConfig{
		Enabled:        true,
		DataDir:        t.TempDir(),
		CacheDir:       t.TempDir(),
		CurrentVersion: "0.7.0",
		FeedURL:        ts.srv.URL + "/update-android-arm64.json",
		PublicKey:      "", // dev/debug build without pinned key
		ReleasePageURL: "https://github.com/SunneeYang/grove/releases/latest",
		Client:         &updater.Client{HTTPClient: ts.srv.Client(), RetryBackoffs: []time.Duration{}},
		OpenExternal: func(url string) error {
			mu.Lock()
			openedURL = url
			mu.Unlock()
			return nil
		},
	})
	defer mgr.Stop()

	mgr.CheckNow()
	mgr.Wait()

	snap := mgr.Snapshot()
	if snap.Status != updater.StatusReadOnly || snap.ReadOnlyReason == "" {
		t.Fatalf("dev build snap = %+v, want StatusReadOnly with reason", snap)
	}

	mgr.InstallNow()
	mgr.Wait()

	mu.Lock()
	got := openedURL
	mu.Unlock()
	if got != "https://github.com/SunneeYang/grove/releases/latest" {
		t.Fatalf("OpenExternal URL = %q, want release page URL", got)
	}
}
