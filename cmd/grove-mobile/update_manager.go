package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"grove/cmd/grove-mobile/apkinstaller"
	"grove/internal/buildinfo"
	"grove/internal/config"
	"grove/internal/updater"

	"github.com/egoist/mygo"
)

const (
	androidUpdateTarget        = "android-arm64"
	permissionRequiredGuidance = `Allow "Install unknown apps" for Grove in Android Settings, then tap Install Update again.`
	readOnlyBuildReason        = "This build has no release update signing key. Download the latest APK from GitHub Releases."
)

type mobileUpdateConfig struct {
	Enabled        bool
	DataDir        string
	CacheDir       string
	CurrentVersion string
	AppID          string
	Target         string
	FeedURL        string
	PublicKey      string
	ReleasePageURL string
	Client         *updater.Client
	IsMetered      func() bool
	InstallAPK     func(ctx context.Context, path string) error
	OpenExternal   func(url string) error
	OnChange       func(updater.Snapshot)
	OnToast        func(string)
	StartupDelay   time.Duration
	CheckInterval  time.Duration
	Now            func() time.Time
}

type mobileUpdateManager struct {
	cfg       mobileUpdateConfig
	client    *updater.Client
	scheduler *updater.Scheduler

	mu       sync.Mutex
	snap     updater.Snapshot
	runCtx   context.Context
	cancel   context.CancelFunc
	inFlight bool
	wg       sync.WaitGroup
}

func defaultMobileUpdateConfig(dataDir, cacheDir string, onChange func(updater.Snapshot), onToast func(string)) mobileUpdateConfig {
	return mobileUpdateConfig{
		Enabled:        runtime.GOOS == "android",
		DataDir:        dataDir,
		CacheDir:       cacheDir,
		CurrentVersion: buildinfo.NormalizedVersion(),
		AppID:          buildinfo.AndroidIdentifier,
		Target:         androidUpdateTarget,
		FeedURL:        buildinfo.ManifestURL(androidUpdateTarget),
		PublicKey:      buildinfo.UpdatePublicKey,
		ReleasePageURL: buildinfo.ReleasePageURL,
		Client:         updater.NewClient(),
		IsMetered:      func() bool { return mygo.Network.Status().Metered },
		InstallAPK:     apkinstaller.Install,
		OpenExternal:   mygo.Shell.OpenExternal,
		OnChange:       onChange,
		OnToast:        onToast,
	}
}

func newMobileUpdateManager(cfg mobileUpdateConfig) *mobileUpdateManager {
	if strings.TrimSpace(cfg.CurrentVersion) == "" {
		cfg.CurrentVersion = buildinfo.NormalizedVersion()
	}
	if strings.TrimSpace(cfg.AppID) == "" {
		cfg.AppID = buildinfo.AndroidIdentifier
	}
	if strings.TrimSpace(cfg.Target) == "" {
		cfg.Target = androidUpdateTarget
	}
	if strings.TrimSpace(cfg.FeedURL) == "" {
		cfg.FeedURL = buildinfo.ManifestURL(cfg.Target)
	}
	if strings.TrimSpace(cfg.ReleasePageURL) == "" {
		cfg.ReleasePageURL = buildinfo.ReleasePageURL
	}
	if cfg.Client == nil {
		cfg.Client = updater.NewClient()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	prefs := loadUpdatePrefs(cfg.DataDir)
	m := &mobileUpdateManager{
		cfg:    cfg,
		client: cfg.Client,
		snap: updater.Snapshot{
			Status:         updater.StatusIdle,
			CurrentVersion: cfg.CurrentVersion,
			Policy:         prefs.Policy,
			SkippedVersion: prefs.SkippedVersion,
		},
	}
	m.scheduler = &updater.Scheduler{
		StartupDelay:  cfg.StartupDelay,
		CheckInterval: cfg.CheckInterval,
		Policy:        m.policy,
		Check: func(ctx context.Context) {
			m.runCheck(ctx, false)
		},
	}
	return m
}

func (m *mobileUpdateManager) Enabled() bool {
	return m != nil && m.cfg.Enabled
}

func (m *mobileUpdateManager) Snapshot() updater.Snapshot {
	if m == nil {
		return updater.Snapshot{Status: updater.StatusIdle}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snap.Clone()
}

func (m *mobileUpdateManager) Start(ctx context.Context) {
	if !m.Enabled() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if m.cancel != nil {
		m.mu.Unlock()
		return
	}
	m.runCtx, m.cancel = context.WithCancel(ctx)
	runCtx := m.runCtx
	m.mu.Unlock()

	cleanUpdateCache(m.updatesDir(), "")
	m.emit(m.Snapshot())
	m.scheduler.Start(runCtx)
}

func (m *mobileUpdateManager) Stop() {
	if m == nil {
		return
	}
	if m.scheduler != nil {
		m.scheduler.Stop()
	}
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	m.runCtx = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
}

func (m *mobileUpdateManager) Wait() {
	if m != nil {
		m.wg.Wait()
	}
}

func (m *mobileUpdateManager) CheckNow() {
	if !m.Enabled() {
		return
	}
	ctx := m.context()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.runCheck(ctx, true)
	}()
}

func (m *mobileUpdateManager) DownloadNow(allowMetered bool) {
	if !m.Enabled() {
		return
	}
	m.mu.Lock()
	if m.inFlight || m.snap.Available == nil {
		m.mu.Unlock()
		return
	}
	if !m.hasValidKey() {
		m.mu.Unlock()
		m.OpenReleasePage()
		return
	}
	if !allowMetered && m.isMetered() {
		m.snap.Status = updater.StatusAvailable
		m.snap.MeteredPaused = true
		snap := m.snap.Clone()
		m.mu.Unlock()
		m.emit(snap)
		return
	}
	up := m.snap.Available.Clone()
	m.inFlight = true
	m.snap.Status = updater.StatusDownloading
	m.snap.MeteredPaused = false
	m.snap.LastError = ""
	m.snap.DownloadedBytes = 0
	m.snap.TotalBytes = up.Size
	snap := m.snap.Clone()
	ctx := m.contextLocked()
	m.mu.Unlock()

	m.emit(snap)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer m.clearInFlight()
		m.download(ctx, up)
	}()
}

func (m *mobileUpdateManager) InstallNow() {
	if !m.Enabled() {
		return
	}
	m.mu.Lock()
	snap := m.snap.Clone()
	ctx := m.contextLocked()
	m.mu.Unlock()

	if snap.Status == updater.StatusReadOnly || !m.hasValidKey() {
		m.OpenReleasePage()
		return
	}
	if snap.StagedPath == "" || m.cfg.InstallAPK == nil {
		return
	}

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		err := m.cfg.InstallAPK(ctx, snap.StagedPath)
		var toastMsg string
		m.mu.Lock()
		switch {
		case err == nil:
			m.snap.LastError = ""
		case errors.Is(err, apkinstaller.ErrPermissionRequired):
			m.snap.LastError = permissionRequiredGuidance
			toastMsg = permissionRequiredGuidance
		default:
			m.snap.LastError = fmt.Sprintf("Could not start installer: %v", err)
			toastMsg = m.snap.LastError
		}
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		if toastMsg != "" && m.cfg.OnToast != nil {
			m.cfg.OnToast(toastMsg)
		}
	}()
}

func (m *mobileUpdateManager) OpenReleasePage() {
	if !m.Enabled() || m.cfg.OpenExternal == nil {
		return
	}
	m.mu.Lock()
	url := m.cfg.ReleasePageURL
	if m.snap.Available != nil && strings.TrimSpace(m.snap.Available.ReleasePageURL) != "" {
		url = m.snap.Available.ReleasePageURL
	}
	m.mu.Unlock()
	if strings.TrimSpace(url) == "" {
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if err := m.cfg.OpenExternal(url); err != nil {
			msg := fmt.Sprintf("Could not open releases page: %v", err)
			m.mu.Lock()
			m.snap.LastError = msg
			next := m.snap.Clone()
			m.mu.Unlock()
			m.emit(next)
			if m.cfg.OnToast != nil {
				m.cfg.OnToast(msg)
			}
		}
	}()
}

func (m *mobileUpdateManager) SetPolicy(policy string) {
	if !m.Enabled() {
		return
	}
	norm := normalizeUpdatePolicy(policy)
	m.mu.Lock()
	m.snap.Policy = norm
	prefs := updatePrefs{Policy: norm, SkippedVersion: m.snap.SkippedVersion}
	if err := saveUpdatePrefs(m.cfg.DataDir, prefs); err != nil {
		m.snap.LastError = fmt.Sprintf("Could not save update preferences: %v", err)
	}
	var autoUp *updater.AvailableUpdate
	if norm != config.UpdatePolicyAuto {
		m.snap.MeteredPaused = false
	} else if !m.inFlight && m.snap.Status == updater.StatusAvailable && m.snap.Available != nil && m.hasValidKey() &&
		updater.ShouldNotify(m.snap.Available.Version, m.snap.SkippedVersion, m.snap.DismissedVersion, false) {
		dl, paused := updater.ShouldAutoDownload(norm, m.isMetered())
		m.snap.MeteredPaused = paused
		if dl {
			autoUp = m.snap.Available.Clone()
			m.inFlight = true
			m.snap.Status = updater.StatusDownloading
			m.snap.LastError = ""
			m.snap.DownloadedBytes = 0
			m.snap.TotalBytes = autoUp.Size
		}
	}
	snap := m.snap.Clone()
	ctx := m.contextLocked()
	m.mu.Unlock()

	m.emit(snap)
	if autoUp != nil {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer m.clearInFlight()
			m.download(ctx, autoUp)
		}()
	}
}

func (m *mobileUpdateManager) RemindLater() {
	if !m.Enabled() {
		return
	}
	m.mu.Lock()
	if m.snap.Available != nil {
		m.snap.DismissedVersion = m.snap.Available.Version
	}
	m.snap.MeteredPaused = false
	snap := m.snap.Clone()
	m.mu.Unlock()
	m.emit(snap)
}

func (m *mobileUpdateManager) SkipVersion() {
	if !m.Enabled() {
		return
	}
	m.mu.Lock()
	if m.snap.Available == nil {
		m.mu.Unlock()
		return
	}
	m.snap.SkippedVersion = m.snap.Available.Version
	m.snap.MeteredPaused = false
	prefs := updatePrefs{Policy: m.snap.Policy, SkippedVersion: m.snap.SkippedVersion}
	if err := saveUpdatePrefs(m.cfg.DataDir, prefs); err != nil {
		m.snap.LastError = fmt.Sprintf("Could not save update preferences: %v", err)
	}
	snap := m.snap.Clone()
	m.mu.Unlock()
	m.emit(snap)
}

func (m *mobileUpdateManager) ClearSkippedVersion() {
	if !m.Enabled() {
		return
	}
	m.mu.Lock()
	m.snap.SkippedVersion = ""
	prefs := updatePrefs{Policy: m.snap.Policy, SkippedVersion: ""}
	if err := saveUpdatePrefs(m.cfg.DataDir, prefs); err != nil {
		m.snap.LastError = fmt.Sprintf("Could not save update preferences: %v", err)
	}
	snap := m.snap.Clone()
	m.mu.Unlock()
	m.emit(snap)
}

func (m *mobileUpdateManager) HandleNetworkChanged(online, metered bool) {
	if !m.Enabled() || !online || metered {
		return
	}
	m.mu.Lock()
	if m.inFlight || m.snap.Status != updater.StatusAvailable || !m.snap.MeteredPaused || m.snap.Available == nil || !m.hasValidKey() {
		m.mu.Unlock()
		return
	}
	if m.snap.Policy != config.UpdatePolicyAuto || !updater.ShouldNotify(m.snap.Available.Version, m.snap.SkippedVersion, m.snap.DismissedVersion, false) {
		m.mu.Unlock()
		return
	}
	up := m.snap.Available.Clone()
	m.inFlight = true
	m.snap.Status = updater.StatusDownloading
	m.snap.MeteredPaused = false
	m.snap.LastError = ""
	m.snap.DownloadedBytes = 0
	m.snap.TotalBytes = up.Size
	snap := m.snap.Clone()
	ctx := m.contextLocked()
	m.mu.Unlock()

	m.emit(snap)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer m.clearInFlight()
		m.download(ctx, up)
	}()
}

func (m *mobileUpdateManager) runCheck(ctx context.Context, manual bool) {
	m.mu.Lock()
	if m.inFlight {
		m.mu.Unlock()
		return
	}
	m.inFlight = true
	prevStatus := m.snap.Status
	m.snap.Status = updater.StatusChecking
	m.snap.LastError = ""
	m.snap.MeteredPaused = false
	if manual {
		m.snap.DismissedVersion = ""
	}
	snap := m.snap.Clone()
	m.mu.Unlock()
	m.emit(snap)

	defer m.clearInFlight()

	hasKey := m.hasValidKey()
	opts := updater.CheckOptions{
		FeedURL:        m.cfg.FeedURL,
		Target:         m.cfg.Target,
		CurrentVersion: m.cfg.CurrentVersion,
		AppID:          m.cfg.AppID,
		ReleasePageURL: m.cfg.ReleasePageURL,
	}
	if hasKey {
		opts.PublicKey = m.cfg.PublicKey
	}

	up, err := m.client.Check(ctx, opts)
	now := m.cfg.Now()

	if err != nil {
		m.mu.Lock()
		if ctx.Err() != nil {
			m.snap.Status = prevStatus
		} else {
			m.snap.Status = updater.StatusError
			m.snap.LastError = err.Error()
			m.snap.LastChecked = now
		}
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	if up == nil {
		m.mu.Lock()
		m.snap.Status = updater.StatusUpToDate
		m.snap.Available = nil
		m.snap.StagedPath = ""
		m.snap.DownloadedBytes = 0
		m.snap.TotalBytes = 0
		m.snap.MeteredPaused = false
		m.snap.ReadOnlyReason = ""
		m.snap.LastError = ""
		m.snap.LastChecked = now
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	m.mu.Lock()
	m.snap.LastChecked = now
	m.snap.LastError = ""
	alreadyStaged := m.snap.StagedPath != "" &&
		m.snap.Available != nil &&
		updater.CompareSemver(m.snap.Available.Version, up.Version) == 0 &&
		fileExists(m.snap.StagedPath)
	m.snap.Available = up.Clone()

	if !hasKey {
		m.snap.Status = updater.StatusReadOnly
		m.snap.ReadOnlyReason = readOnlyBuildReason
		m.snap.MeteredPaused = false
		m.snap.StagedPath = ""
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	m.snap.ReadOnlyReason = ""
	if alreadyStaged {
		m.snap.Status = updater.StatusReadyToInstall
		m.snap.MeteredPaused = false
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	m.snap.StagedPath = ""
	if !updater.ShouldNotify(up.Version, m.snap.SkippedVersion, m.snap.DismissedVersion, manual) {
		m.snap.Status = updater.StatusAvailable
		m.snap.MeteredPaused = false
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	autoDownload, meteredPaused := updater.ShouldAutoDownload(m.snap.Policy, m.isMetered())
	if !autoDownload {
		m.snap.Status = updater.StatusAvailable
		m.snap.MeteredPaused = meteredPaused
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	m.snap.Status = updater.StatusDownloading
	m.snap.MeteredPaused = false
	m.snap.DownloadedBytes = 0
	m.snap.TotalBytes = up.Size
	next := m.snap.Clone()
	m.mu.Unlock()
	m.emit(next)

	m.download(ctx, up)
}

func (m *mobileUpdateManager) download(ctx context.Context, up *updater.AvailableUpdate) {
	destPath := m.stagedAPKPath(up.Version)
	err := m.client.DownloadVerified(
		ctx,
		up,
		m.cfg.AppID,
		m.cfg.Target,
		m.cfg.PublicKey,
		destPath,
		func(downloaded, total int64) {
			m.mu.Lock()
			m.snap.DownloadedBytes = downloaded
			m.snap.TotalBytes = total
			next := m.snap.Clone()
			m.mu.Unlock()
			m.emit(next)
		},
	)
	if err != nil {
		m.mu.Lock()
		if ctx.Err() != nil {
			m.snap.Status = updater.StatusAvailable
			m.snap.LastError = ""
		} else {
			m.snap.Status = updater.StatusError
			m.snap.LastError = err.Error()
		}
		m.snap.StagedPath = ""
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	cleanUpdateCache(filepath.Dir(destPath), filepath.Base(destPath))

	m.mu.Lock()
	m.snap.Status = updater.StatusReadyToInstall
	m.snap.StagedPath = destPath
	m.snap.DownloadedBytes = up.Size
	m.snap.TotalBytes = up.Size
	m.snap.MeteredPaused = false
	m.snap.LastError = ""
	next := m.snap.Clone()
	m.mu.Unlock()
	m.emit(next)
}

func (m *mobileUpdateManager) clearInFlight() {
	m.mu.Lock()
	m.inFlight = false
	m.mu.Unlock()
}

func (m *mobileUpdateManager) policy() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snap.Policy
}

func (m *mobileUpdateManager) context() context.Context {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.contextLocked()
}

func (m *mobileUpdateManager) contextLocked() context.Context {
	if m.runCtx != nil {
		return m.runCtx
	}
	return context.Background()
}

func (m *mobileUpdateManager) hasValidKey() bool {
	_, err := updater.ParsePublicKey(m.cfg.PublicKey)
	return err == nil
}

func (m *mobileUpdateManager) isMetered() bool {
	if m.cfg.IsMetered == nil {
		return false
	}
	return m.cfg.IsMetered()
}

func (m *mobileUpdateManager) updatesDir() string {
	base := strings.TrimSpace(m.cfg.CacheDir)
	if base == "" {
		base = strings.TrimSpace(m.cfg.DataDir)
	}
	if base == "" {
		return ""
	}
	return filepath.Join(base, "updates")
}

func (m *mobileUpdateManager) stagedAPKPath(version string) string {
	return filepath.Join(m.updatesDir(), "grove-v"+sanitizeVersionForFile(version)+".apk")
}

func (m *mobileUpdateManager) emit(snap updater.Snapshot) {
	if m.cfg.OnChange != nil {
		m.cfg.OnChange(snap)
	}
}

func sanitizeVersionForFile(version string) string {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	var b strings.Builder
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

func cleanUpdateCache(dir, keepName string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == keepName {
			continue
		}
		if (strings.HasPrefix(name, "grove-v") && strings.HasSuffix(name, ".apk")) ||
			strings.HasPrefix(name, ".grove-update-") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
