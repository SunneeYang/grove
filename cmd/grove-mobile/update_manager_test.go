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
	srv          *httptest.Server
	pubKey       string
	privKey      ed25519.PrivateKey
	apkBody      []byte
	manifestHits atomic.Int32
	apkHits      atomic.Int32
	failCheck    atomic.Bool
	apkHandler   func(w http.ResponseWriter, r *http.Request)
}

func (ts *updateTestServer) client() *updater.Client {
	return &updater.Client{
		HTTPClient:            ts.srv.Client(),
		RetryBackoffs:         []time.Duration{},
		AllowInsecureLoopback: true,
	}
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
	manifestBytes := func() []byte {
		m := updater.Manifest{
			Version:    version,
			Notes:      notes,
			URL:        ts.srv.URL + "/grove-mobile-" + version + ".apk",
			Size:       int64(len(apkBody)),
			Signature2: sig,
		}
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("marshal manifest: %v", err)
		}
		return raw
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/update-android-arm64.json", func(w http.ResponseWriter, r *http.Request) {
		ts.manifestHits.Add(1)
		if ts.failCheck.Load() {
			http.Error(w, "temporary outage", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(manifestBytes())
	})
	mux.HandleFunc("/update-android-arm64.json.sig", func(w http.ResponseWriter, r *http.Request) {
		if ts.failCheck.Load() {
			http.Error(w, "temporary outage", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(updater.SignManifestBytes(priv, buildinfo.AndroidIdentifier, androidUpdateTarget, manifestBytes())))
	})
	mux.HandleFunc("/grove-mobile-"+version+".apk", func(w http.ResponseWriter, r *http.Request) {
		ts.apkHits.Add(1)
		if ts.apkHandler != nil {
			ts.apkHandler(w, r)
			return
		}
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
		Client:         ts.client(),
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
			Client:         ts.client(),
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
			Client:         ts.client(),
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
			Client:         ts.client(),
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
		Client:         ts.client(),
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
		Client:         ts.client(),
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
		Client:         ts.client(),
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
		Client:         ts.client(),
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

func TestMobileUpdateManagerNoLockInversionDeadlock(t *testing.T) {
	ts := newUpdateTestServer(t, "0.8.0", "Lock inversion test", []byte("signed-apk-payload"), false)
	var (
		mgr     *mobileUpdateManager
		metered atomic.Bool
	)
	metered.Store(true)

	mgr = newMobileUpdateManager(mobileUpdateConfig{
		Enabled:        true,
		DataDir:        t.TempDir(),
		CacheDir:       t.TempDir(),
		CurrentVersion: "0.7.0",
		FeedURL:        ts.srv.URL + "/update-android-arm64.json",
		PublicKey:      ts.pubKey,
		Client:         ts.client(),
		IsMetered: func() bool {
			// Re-entering Snapshot() acquires m.mu; if m.mu were held here this would deadlock.
			_ = mgr.Snapshot()
			return metered.Load()
		},
		OnChange: func(_ updater.Snapshot) {
			_ = mgr.Snapshot()
		},
	})
	defer mgr.CloseAndWait()

	done := make(chan struct{})
	go func() {
		defer close(done)
		mgr.CheckNow()
		mgr.Wait()

		mgr.SetPolicy(config.UpdatePolicyAuto)
		mgr.Wait()

		mgr.DownloadNow(false)
		mgr.Wait()

		metered.Store(false)
		mgr.HandleNetworkChanged(true, false)
		mgr.Wait()
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock detected while invoking IsMetered/OnChange hooks that re-acquire m.mu")
	}

	if snap := mgr.Snapshot(); snap.Status != updater.StatusReadyToInstall {
		t.Fatalf("final status = %q, want ready_to_install", snap.Status)
	}
}

func TestMobileUpdateManagerCloseNonBlockingDuringStalledHTTPAndBlockedUI(t *testing.T) {
	t.Run("StalledCheckHTTPWithBlockedUIPump", func(t *testing.T) {
		checkStarted := make(chan struct{})
		releaseHTTP := make(chan struct{})
		defer close(releaseHTTP)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-checkStarted:
			default:
				close(checkStarted)
			}
			select {
			case <-r.Context().Done():
			case <-releaseHTTP:
			}
		}))
		defer srv.Close()

		uiLoopStopped := make(chan struct{})
		uiDrain := make(chan struct{})
		defer close(uiDrain)

		bridge := newUpdateUIBridge()
		var mgr *mobileUpdateManager
		mgr = newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        t.TempDir(),
			CacheDir:       t.TempDir(),
			CurrentVersion: "0.7.0",
			FeedURL:        srv.URL + "/update-android-arm64.json",
			PublicKey:      "",
			Client: &updater.Client{
				HTTPClient:            srv.Client(),
				RetryBackoffs:         []time.Duration{},
				AllowInsecureLoopback: true,
			},
			OnChange: func(updater.Snapshot) { bridge.Notify() },
			OnToast:  bridge.Toast,
		})

		pumpDone := make(chan struct{})
		go func() {
			defer close(pumpDone)
			bridge.Run(
				func(fn func()) {
					// Simulate MyGo RunOnMain blocking once event loop stops during OnQuit.
					select {
					case <-uiLoopStopped:
						<-uiDrain
					default:
						fn()
					}
				},
				mgr.Snapshot,
				func(updater.Snapshot) {},
				func(string) {},
			)
		}()

		mgr.Start(context.Background())
		mgr.CheckNow()
		select {
		case <-checkStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for stalled HTTP check")
		}

		// Simulate MyGo OnQuit: event loop has stopped, bridge + manager Close must return immediately.
		close(uiLoopStopped)
		closeStart := time.Now()
		bridge.Close()
		mgr.Close()
		if elapsed := time.Since(closeStart); elapsed > 200*time.Millisecond {
			t.Fatalf("Close() took %v, want non-blocking (<200ms)", elapsed)
		}

		// Worker goroutines must exit promptly once HTTP cancels, even while UI pump is blocked.
		waitDone := make(chan struct{})
		go func() {
			mgr.CloseAndWait()
			close(waitDone)
		}()
		select {
		case <-waitDone:
		case <-time.After(3 * time.Second):
			t.Fatal("CloseAndWait() hung waiting for stalled HTTP check")
		}
	})

	t.Run("ActiveDownloadProgressWithBlockedUIPump", func(t *testing.T) {
		apkData := []byte(strings.Repeat("A", 128*1024))
		ts := newUpdateTestServer(t, "0.8.0", "Slow stream", apkData, false)

		streamStarted := make(chan struct{})
		ts.apkHandler = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(apkData[:4096])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-streamStarted:
			default:
				close(streamStarted)
			}
			<-r.Context().Done()
		}

		uiBlocked := make(chan struct{})
		uiDrain := make(chan struct{})
		defer close(uiDrain)
		inRunOnMain := make(chan struct{})
		var blockOnce sync.Once

		bridge := newUpdateUIBridge()
		var mgr *mobileUpdateManager
		mgr = newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        t.TempDir(),
			CacheDir:       t.TempDir(),
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         ts.client(),
			OnChange:       func(updater.Snapshot) { bridge.Notify() },
			OnToast:        bridge.Toast,
		})

		go bridge.Run(
			func(fn func()) {
				select {
				case <-uiBlocked:
					blockOnce.Do(func() { close(inRunOnMain) })
					<-uiDrain
				default:
					fn()
				}
			},
			mgr.Snapshot,
			func(updater.Snapshot) {},
			func(string) {},
		)

		mgr.CheckNow()
		mgr.Wait()

		// Stop UI drain right as download begins streaming and emitting progress callbacks.
		close(uiBlocked)
		mgr.DownloadNow(true)
		select {
		case <-streamStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for streaming download")
		}
		select {
		case <-inRunOnMain:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for pump to enter blocked RunOnMain")
		}

		closeStart := time.Now()
		bridge.Close()
		mgr.Close()
		if elapsed := time.Since(closeStart); elapsed > 200*time.Millisecond {
			t.Fatalf("Close() took %v during active progress callback, want <200ms", elapsed)
		}

		waitDone := make(chan struct{})
		go func() {
			mgr.CloseAndWait()
			close(waitDone)
		}()
		select {
		case <-waitDone:
		case <-time.After(3 * time.Second):
			t.Fatal("CloseAndWait() hung while UI pump was blocked in RunOnMain")
		}
	})
}

func TestMobileUpdateManagerMeteredTransitionMidDownload(t *testing.T) {
	apkData := []byte(strings.Repeat("B", 64*1024))

	t.Run("AutoDownloadCancelledOnMeteredAndResumedOnWiFi", func(t *testing.T) {
		ts := newUpdateTestServer(t, "0.9.0", "Mid-download metered switch", apkData, false)
		dataDir := t.TempDir()
		if err := saveUpdatePrefs(dataDir, updatePrefs{Policy: config.UpdatePolicyAuto}); err != nil {
			t.Fatal(err)
		}

		firstDownloadStarted := make(chan struct{})
		var attempt atomic.Int32
		ts.apkHandler = func(w http.ResponseWriter, r *http.Request) {
			if attempt.Add(1) == 1 {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(apkData[:1024])
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				close(firstDownloadStarted)
				<-r.Context().Done()
				return
			}
			_, _ = w.Write(apkData)
		}

		mgr := newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        dataDir,
			CacheDir:       t.TempDir(),
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         ts.client(),
			InitialOnline:  true,
			InitialMetered: false,
		})
		defer mgr.CloseAndWait()

		mgr.CheckNow()
		select {
		case <-firstDownloadStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for auto download to start")
		}

		// Transition Wi-Fi -> Cellular mid-download: must cancel automatic download and pause.
		mgr.HandleNetworkChanged(true, true)
		mgr.Wait()

		snap := mgr.Snapshot()
		if snap.Status != updater.StatusAvailable || !snap.MeteredPaused || snap.LastError != "" || snap.StagedPath != "" {
			t.Fatalf("after Wi-Fi->Cellular transition snap = %+v, want StatusAvailable + MeteredPaused", snap)
		}

		// Transition back Cellular -> Wi-Fi: must resume automatically and complete.
		mgr.HandleNetworkChanged(true, false)
		mgr.Wait()

		snap = mgr.Snapshot()
		if snap.Status != updater.StatusReadyToInstall || snap.MeteredPaused {
			t.Fatalf("after returning to Wi-Fi snap = %+v, want StatusReadyToInstall", snap)
		}
	})

	t.Run("UserConsentedDownloadContinuesOnMetered", func(t *testing.T) {
		ts := newUpdateTestServer(t, "0.9.0", "Consented download", apkData, false)

		downloadStarted := make(chan struct{})
		allowFinish := make(chan struct{})
		ts.apkHandler = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(apkData[:1024])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			close(downloadStarted)
			select {
			case <-allowFinish:
				_, _ = w.Write(apkData[1024:])
			case <-r.Context().Done():
			}
		}

		mgr := newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        t.TempDir(),
			CacheDir:       t.TempDir(),
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         ts.client(),
			InitialOnline:  true,
			InitialMetered: false,
		})
		defer mgr.CloseAndWait()

		mgr.CheckNow()
		mgr.Wait()

		// Explicit user consent (allowMetered = true).
		mgr.DownloadNow(true)
		select {
		case <-downloadStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for consented download to start")
		}

		// Switching to metered must NOT cancel a user-consented download.
		mgr.HandleNetworkChanged(true, true)
		close(allowFinish)
		mgr.Wait()

		snap := mgr.Snapshot()
		if snap.Status != updater.StatusReadyToInstall || snap.StagedPath == "" {
			t.Fatalf("consented download after metered switch snap = %+v, want StatusReadyToInstall", snap)
		}
	})
}

func TestMobileUpdateManagerStagedAPKPersistenceAndRecovery(t *testing.T) {
	apkData := []byte("signed-android-apk-v0.8.0-payload")

	t.Run("TransientCheckErrorPreservesReadyToInstall", func(t *testing.T) {
		ts := newUpdateTestServer(t, "0.8.0", "Preserve ready state", apkData, false)
		mgr := newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        t.TempDir(),
			CacheDir:       t.TempDir(),
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         ts.client(),
		})
		defer mgr.CloseAndWait()

		mgr.CheckNow()
		mgr.Wait()
		mgr.DownloadNow(true)
		mgr.Wait()

		staged := mgr.Snapshot().StagedPath
		if staged == "" {
			t.Fatal("expected non-empty StagedPath after download")
		}

		// Simulate transient outage during a subsequent background check.
		ts.failCheck.Store(true)
		mgr.runCheck(context.Background(), false)

		snap := mgr.Snapshot()
		if snap.Status != updater.StatusReadyToInstall || snap.StagedPath != staged {
			t.Fatalf("transient background error overwrote ready state: %+v", snap)
		}

		// Manual check failure also keeps ReadyToInstall and StagedPath intact.
		mgr.CheckNow()
		mgr.Wait()
		snap = mgr.Snapshot()
		if snap.Status != updater.StatusReadyToInstall || snap.StagedPath != staged || snap.LastError == "" {
			t.Fatalf("transient manual error snap = %+v, want ReadyToInstall + StagedPath + LastError", snap)
		}
	})

	t.Run("CacheEvictionBeforeInstallRecoversToAvailable", func(t *testing.T) {
		ts := newUpdateTestServer(t, "0.8.0", "Cache eviction", apkData, false)
		var (
			installCalled atomic.Bool
			toastMu       sync.Mutex
			toasts        []string
		)
		mgr := newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        t.TempDir(),
			CacheDir:       t.TempDir(),
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         ts.client(),
			InstallAPK: func(_ context.Context, _ string) error {
				installCalled.Store(true)
				return nil
			},
			OnToast: func(msg string) {
				toastMu.Lock()
				toasts = append(toasts, msg)
				toastMu.Unlock()
			},
		})
		defer mgr.CloseAndWait()

		mgr.CheckNow()
		mgr.Wait()
		mgr.DownloadNow(true)
		mgr.Wait()

		staged := mgr.Snapshot().StagedPath
		if err := os.Remove(staged); err != nil {
			t.Fatal(err)
		}

		mgr.InstallNow()
		mgr.Wait()

		if installCalled.Load() {
			t.Fatal("InstallAPK must not be invoked when staged APK was evicted")
		}
		snap := mgr.Snapshot()
		if snap.Status != updater.StatusAvailable || snap.StagedPath != "" || snap.LastError == "" {
			t.Fatalf("after cache eviction snap = %+v, want StatusAvailable with cleared StagedPath and message", snap)
		}
		toastMu.Lock()
		gotToasts := append([]string(nil), toasts...)
		toastMu.Unlock()
		if len(gotToasts) == 0 {
			t.Fatal("expected user guidance toast after cache eviction")
		}
	})

	t.Run("RestartReusesVerifiedCachedAPKAndPrunesStale", func(t *testing.T) {
		ts := newUpdateTestServer(t, "0.8.0", "Restart reuse", apkData, false)
		cacheDir := t.TempDir()
		updatesDir := filepath.Join(cacheDir, "updates")
		if err := os.MkdirAll(updatesDir, 0o755); err != nil {
			t.Fatal(err)
		}

		staleOld := filepath.Join(updatesDir, "grove-v0.6.0.apk")
		staleSame := filepath.Join(updatesDir, "grove-v0.7.0.apk")
		staleTmp := filepath.Join(updatesDir, ".grove-update-leftover")
		validNew := filepath.Join(updatesDir, "grove-v0.8.0.apk")
		for p, data := range map[string][]byte{
			staleOld:  []byte("old"),
			staleSame: []byte("current"),
			staleTmp:  []byte("partial"),
			validNew:  apkData,
		} {
			if err := os.WriteFile(p, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}

		mgr := newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        t.TempDir(),
			CacheDir:       cacheDir,
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         ts.client(),
			StartupDelay:   time.Hour,
		})
		defer mgr.CloseAndWait()

		mgr.Start(context.Background())

		for _, gone := range []string{staleOld, staleSame, staleTmp} {
			if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected stale cache entry %s to be deleted on Start, err=%v", gone, err)
			}
		}
		if _, err := os.Stat(validNew); err != nil {
			t.Fatalf("expected newer cached APK %s to survive Start, err=%v", validNew, err)
		}

		mgr.CheckNow()
		mgr.Wait()

		snap := mgr.Snapshot()
		if snap.Status != updater.StatusReadyToInstall || snap.StagedPath != validNew {
			t.Fatalf("after restart check snap = %+v, want ReadyToInstall reusing %s", snap, validNew)
		}
		if hits := ts.apkHits.Load(); hits != 0 {
			t.Fatalf("expected 0 APK download requests when cached APK verifies, got %d", hits)
		}
	})

	t.Run("TamperedCachedAPKRejectedAndDeleted", func(t *testing.T) {
		ts := newUpdateTestServer(t, "0.8.0", "Reject tampered cache", apkData, false)
		cacheDir := t.TempDir()
		updatesDir := filepath.Join(cacheDir, "updates")
		if err := os.MkdirAll(updatesDir, 0o755); err != nil {
			t.Fatal(err)
		}

		tampered := append([]byte(nil), apkData...)
		tampered[0] ^= 0xff
		cachedPath := filepath.Join(updatesDir, "grove-v0.8.0.apk")
		if err := os.WriteFile(cachedPath, tampered, 0o600); err != nil {
			t.Fatal(err)
		}

		mgr := newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        t.TempDir(),
			CacheDir:       cacheDir,
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         ts.client(),
			StartupDelay:   time.Hour,
		})
		defer mgr.CloseAndWait()

		mgr.Start(context.Background())
		mgr.CheckNow()
		mgr.Wait()

		snap := mgr.Snapshot()
		if snap.Status != updater.StatusAvailable || snap.StagedPath != "" {
			t.Fatalf("tampered cached APK must not be reused: %+v", snap)
		}
		if _, err := os.Stat(cachedPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected tampered cached APK %s to be deleted, err=%v", cachedPath, err)
		}
	})
}

func TestMobileUpdateManagerReentrantDownloadPreservesOwnership(t *testing.T) {
	apkData := []byte(strings.Repeat("R", 64*1024))

	t.Run("ReentrantDownloadOnCheckCompletionSurvivesDeferredCleanup", func(t *testing.T) {
		ts := newUpdateTestServer(t, "0.9.0", "Reentrant check->download", apkData, false)
		dlStarted := make(chan struct{})
		dlCancelled := make(chan struct{})
		ts.apkHandler = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(apkData[:1024])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			close(dlStarted)
			<-r.Context().Done()
			close(dlCancelled)
		}

		var (
			mgr       *mobileUpdateManager
			triggered atomic.Bool
		)
		mgr = newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        t.TempDir(),
			CacheDir:       t.TempDir(),
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         ts.client(),
			InitialOnline:  true,
			InitialMetered: false,
			OnChange: func(snap updater.Snapshot) {
				if snap.Status == updater.StatusAvailable && triggered.CompareAndSwap(false, true) {
					// Start an automatic download reentrantly while runCheck's defer is still pending.
					mgr.SetPolicy(config.UpdatePolicyAuto)
				}
			},
		})
		defer mgr.CloseAndWait()

		checkDone := make(chan struct{})
		go func() {
			defer close(checkDone)
			mgr.runCheck(context.Background(), true)
		}()

		select {
		case <-checkDone:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for check goroutine and its defer to complete")
		}
		select {
		case <-dlStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for reentrant download HTTP request")
		}

		mgr.mu.Lock()
		inFlight := mgr.inFlight
		activeID := mgr.activeDownloadID
		dlAuto := mgr.downloadAuto
		hasCancel := mgr.downloadCancel != nil
		status := mgr.snap.Status
		mgr.mu.Unlock()
		if !inFlight || activeID == 0 || !dlAuto || !hasCancel || status != updater.StatusDownloading {
			t.Fatalf("reentrant download ownership clobbered: status=%q inFlight=%v activeID=%d auto=%v hasCancel=%v",
				status, inFlight, activeID, dlAuto, hasCancel)
		}

		// Switching to metered must cleanly cancel the reentrant automatic download.
		mgr.HandleNetworkChanged(true, true)
		select {
		case <-dlCancelled:
		case <-time.After(3 * time.Second):
			t.Fatal("reentrant automatic download was not cancelled on metered transition")
		}
		mgr.Wait()

		snap := mgr.Snapshot()
		if snap.Status != updater.StatusAvailable || !snap.MeteredPaused {
			t.Fatalf("after metered cancel snap = %+v, want StatusAvailable + MeteredPaused", snap)
		}
	})

	t.Run("ReentrantDownloadOnDownloadCompletionSurvivesDeferredCleanup", func(t *testing.T) {
		ts := newUpdateTestServer(t, "0.9.0", "Reentrant download->download", apkData, false)
		dataDir := t.TempDir()
		if err := saveUpdatePrefs(dataDir, updatePrefs{Policy: config.UpdatePolicyAuto}); err != nil {
			t.Fatal(err)
		}

		dl1Started := make(chan struct{})
		dl2Started := make(chan struct{})
		dl2Cancelled := make(chan struct{})
		var attempt atomic.Int32
		ts.apkHandler = func(w http.ResponseWriter, r *http.Request) {
			n := attempt.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(apkData[:1024])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if n == 1 {
				close(dl1Started)
				<-r.Context().Done()
				return
			}
			close(dl2Started)
			<-r.Context().Done()
			close(dl2Cancelled)
		}

		var (
			mgr       *mobileUpdateManager
			restarted atomic.Bool
		)
		mgr = newMobileUpdateManager(mobileUpdateConfig{
			Enabled:        true,
			DataDir:        dataDir,
			CacheDir:       t.TempDir(),
			CurrentVersion: "0.7.0",
			FeedURL:        ts.srv.URL + "/update-android-arm64.json",
			PublicKey:      ts.pubKey,
			Client:         ts.client(),
			InitialOnline:  true,
			InitialMetered: false,
			OnChange: func(snap updater.Snapshot) {
				if snap.Status == updater.StatusAvailable && snap.MeteredPaused && restarted.CompareAndSwap(false, true) {
					// Immediately trigger a second auto download inside the first download's completion emit.
					mgr.HandleNetworkChanged(true, false)
				}
			},
		})
		defer mgr.CloseAndWait()

		dl1Done := make(chan struct{})
		go func() {
			defer close(dl1Done)
			mgr.runCheck(context.Background(), true)
		}()

		select {
		case <-dl1Started:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for first download")
		}

		// Cancel first download via metered switch; its completion emit triggers download #2.
		mgr.HandleNetworkChanged(true, true)

		select {
		case <-dl1Done:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for first download goroutine to finish its defer")
		}
		select {
		case <-dl2Started:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for second download to start")
		}

		mgr.mu.Lock()
		inFlight := mgr.inFlight
		activeID := mgr.activeDownloadID
		dlAuto := mgr.downloadAuto
		hasCancel := mgr.downloadCancel != nil
		status := mgr.snap.Status
		mgr.mu.Unlock()
		if !inFlight || activeID == 0 || !dlAuto || !hasCancel || status != updater.StatusDownloading {
			t.Fatalf("second download ownership clobbered by first defer: status=%q inFlight=%v activeID=%d auto=%v hasCancel=%v",
				status, inFlight, activeID, dlAuto, hasCancel)
		}

		// Switching back to metered must cancel download #2 cleanly.
		mgr.HandleNetworkChanged(true, true)
		select {
		case <-dl2Cancelled:
		case <-time.After(3 * time.Second):
			t.Fatal("second automatic download was not cancelled on metered transition")
		}
		mgr.Wait()

		snap := mgr.Snapshot()
		if snap.Status != updater.StatusAvailable || !snap.MeteredPaused {
			t.Fatalf("after second metered cancel snap = %+v, want StatusAvailable + MeteredPaused", snap)
		}
	})
}

func TestMobileUpdateManagerRejectsMalformedPublicKey(t *testing.T) {
	ts := newUpdateTestServer(t, "0.8.0", "Should never be surfaced", []byte("apk"), false)
	var (
		mu         sync.Mutex
		statuses   []updater.Status
		openedURLs []string
	)

	mgr := newMobileUpdateManager(mobileUpdateConfig{
		Enabled:        true,
		DataDir:        t.TempDir(),
		CacheDir:       t.TempDir(),
		CurrentVersion: "0.7.0",
		FeedURL:        ts.srv.URL + "/update-android-arm64.json",
		PublicKey:      "not-valid-base64!!!",
		Client:         ts.client(),
		OpenExternal: func(url string) error {
			mu.Lock()
			openedURLs = append(openedURLs, url)
			mu.Unlock()
			return nil
		},
		OnChange: func(snap updater.Snapshot) {
			mu.Lock()
			statuses = append(statuses, snap.Status)
			mu.Unlock()
		},
	})
	defer mgr.CloseAndWait()

	mgr.CheckNow()
	mgr.Wait()

	snap := mgr.Snapshot()
	if snap.Status != updater.StatusError {
		t.Fatalf("malformed key status = %q, want StatusError", snap.Status)
	}
	if !strings.Contains(snap.LastError, buildinfo.ErrInvalidUpdateKey.Error()) {
		t.Fatalf("malformed key LastError = %q, want %q", snap.LastError, buildinfo.ErrInvalidUpdateKey.Error())
	}
	if snap.Available != nil || snap.ReadOnlyReason != "" || snap.StagedPath != "" {
		t.Fatalf("malformed key must fail closed without notifying: %+v", snap)
	}
	if hits := ts.manifestHits.Load(); hits != 0 {
		t.Fatalf("malformed key made %d manifest requests, want 0", hits)
	}

	mu.Lock()
	for _, st := range statuses {
		if st == updater.StatusAvailable || st == updater.StatusReadOnly || st == updater.StatusDownloading || st == updater.StatusReadyToInstall {
			mu.Unlock()
			t.Fatalf("malformed key emitted unverified status %q in %v", st, statuses)
		}
	}
	mu.Unlock()

	mgr.DownloadNow(true)
	mgr.InstallNow()
	mgr.Wait()

	if hits := ts.apkHits.Load(); hits != 0 {
		t.Fatalf("malformed key made %d APK downloads, want 0", hits)
	}
	mu.Lock()
	gotOpened := append([]string(nil), openedURLs...)
	mu.Unlock()
	if len(gotOpened) != 0 {
		t.Fatalf("malformed key must not silently degrade to OpenExternal, got %v", gotOpened)
	}
}

// Regression test for Astra Round 3 Finding E:
// Keyless release builds MUST NOT opt into AllowUnsignedDevCheck and must fail closed
// with updater.ErrUpdateKeyRequired without contacting the feed or notifying.
func TestMobileUpdateManagerKeylessReleaseFailsClosed(t *testing.T) {
	origMode := buildinfo.BuildMode
	t.Cleanup(func() {
		buildinfo.BuildMode = origMode
	})

	ts := newUpdateTestServer(t, "0.8.0", "Unsigned release notes", []byte("apk"), false)

	for _, mode := range []string{"release", ""} {
		t.Run("mode_"+mode, func(t *testing.T) {
			buildinfo.BuildMode = mode
			hitsBefore := ts.manifestHits.Load()

			var (
				mu         sync.Mutex
				statuses   []updater.Status
				openedURLs []string
			)
			mgr := newMobileUpdateManager(mobileUpdateConfig{
				Enabled:        true,
				DataDir:        t.TempDir(),
				CacheDir:       t.TempDir(),
				CurrentVersion: "0.7.0",
				FeedURL:        ts.srv.URL + "/update-android-arm64.json",
				PublicKey:      "",
				Client:         ts.client(),
				OpenExternal: func(url string) error {
					mu.Lock()
					openedURLs = append(openedURLs, url)
					mu.Unlock()
					return nil
				},
				OnChange: func(snap updater.Snapshot) {
					mu.Lock()
					statuses = append(statuses, snap.Status)
					mu.Unlock()
				},
			})
			defer mgr.CloseAndWait()

			mgr.CheckNow()
			mgr.Wait()

			snap := mgr.Snapshot()
			if snap.Status != updater.StatusError {
				t.Fatalf("mode %q: status = %q, want StatusError", mode, snap.Status)
			}
			if !strings.Contains(snap.LastError, updater.ErrUpdateKeyRequired.Error()) {
				t.Fatalf("mode %q: LastError = %q, want %q", mode, snap.LastError, updater.ErrUpdateKeyRequired.Error())
			}
			if snap.Available != nil || snap.ReadOnlyReason != "" || snap.StagedPath != "" {
				t.Fatalf("mode %q: keyless release must fail closed without notifying: %+v", mode, snap)
			}
			if got := ts.manifestHits.Load() - hitsBefore; got != 0 {
				t.Fatalf("mode %q: keyless release made %d manifest requests, want 0", mode, got)
			}

			mu.Lock()
			for _, st := range statuses {
				if st == updater.StatusAvailable || st == updater.StatusReadOnly || st == updater.StatusDownloading || st == updater.StatusReadyToInstall {
					mu.Unlock()
					t.Fatalf("mode %q: emitted unverified status %q in %v", mode, st, statuses)
				}
			}
			mu.Unlock()

			mgr.DownloadNow(true)
			mgr.InstallNow()
			mgr.Wait()

			if hits := ts.apkHits.Load(); hits != 0 {
				t.Fatalf("mode %q: keyless release made %d APK downloads, want 0", mode, hits)
			}
			mu.Lock()
			gotOpened := append([]string(nil), openedURLs...)
			mu.Unlock()
			if len(gotOpened) != 0 {
				t.Fatalf("mode %q: keyless release must not silently degrade to OpenExternal, got %v", mode, gotOpened)
			}
		})
	}
}

func TestMobileUpdateManagerStagingReleasePageURL(t *testing.T) {
	origFeed := buildinfo.UpdateFeedBaseURL
	origReleasePage := buildinfo.ReleasePageURL
	t.Cleanup(func() {
		buildinfo.UpdateFeedBaseURL = origFeed
		buildinfo.ReleasePageURL = origReleasePage
	})

	buildinfo.UpdateFeedBaseURL = "https://github.com/example/grove-staging/releases/download/v0.9.0-rc1"
	buildinfo.ReleasePageURL = buildinfo.DefaultReleasePageURL
	const wantStagingPage = "https://github.com/example/grove-staging/releases/tag/v0.9.0-rc1"

	defaultCfg := defaultMobileUpdateConfig(t.TempDir(), t.TempDir(), nil, nil)
	if defaultCfg.ReleasePageURL != wantStagingPage {
		t.Fatalf("defaultMobileUpdateConfig ReleasePageURL = %q, want %q", defaultCfg.ReleasePageURL, wantStagingPage)
	}

	ts := newUpdateTestServer(t, "0.9.0-rc1", "Staging release", []byte("apk"), false)
	var (
		mu        sync.Mutex
		openedURL string
	)
	mgr := newMobileUpdateManager(mobileUpdateConfig{
		Enabled:        true,
		DataDir:        t.TempDir(),
		CacheDir:       t.TempDir(),
		CurrentVersion: "0.7.0",
		FeedURL:        ts.srv.URL + "/update-android-arm64.json",
		PublicKey:      "",
		Client:         ts.client(),
		OpenExternal: func(url string) error {
			mu.Lock()
			openedURL = url
			mu.Unlock()
			return nil
		},
	})
	defer mgr.CloseAndWait()

	mgr.CheckNow()
	mgr.Wait()

	snap := mgr.Snapshot()
	if snap.Available == nil || snap.Available.ReleasePageURL != wantStagingPage {
		t.Fatalf("staging check Available = %+v, want ReleasePageURL %q", snap.Available, wantStagingPage)
	}

	mgr.OpenReleasePage()
	mgr.Wait()

	mu.Lock()
	got := openedURL
	mu.Unlock()
	if got != wantStagingPage {
		t.Fatalf("OpenExternal opened %q, want %q", got, wantStagingPage)
	}
}
