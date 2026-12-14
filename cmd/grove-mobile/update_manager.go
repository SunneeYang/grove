package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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
	stagedAPKMissingGuidance   = "The downloaded update was cleared by Android. Tap Download Update to download it again."
	readOnlyBuildReason        = "This build has no release update signing key. Download the latest APK from GitHub Releases."
)

// updateUIBridge decouples updater worker goroutines from synchronous UI-thread
// dispatch (mygo.RunOnMain) via non-blocking channels so shutdown in OnQuit can
// never deadlock waiting for a stopped event loop.
type updateUIBridge struct {
	redraw    chan struct{}
	toast     chan string
	done      chan struct{}
	closeOnce sync.Once
}

func newUpdateUIBridge() *updateUIBridge {
	return &updateUIBridge{
		redraw: make(chan struct{}, 1),
		toast:  make(chan string, 4),
		done:   make(chan struct{}),
	}
}

func (b *updateUIBridge) Notify() {
	select {
	case <-b.done:
		return
	default:
	}
	select {
	case b.redraw <- struct{}{}:
	default:
	}
}

func (b *updateUIBridge) Toast(msg string) {
	if msg == "" {
		return
	}
	select {
	case <-b.done:
		return
	default:
	}
	select {
	case b.toast <- msg:
	default:
	}
}

func (b *updateUIBridge) Close() {
	b.closeOnce.Do(func() {
		close(b.done)
	})
}

func (b *updateUIBridge) Run(
	runOnMain func(func()),
	readSnap func() updater.Snapshot,
	onSnap func(updater.Snapshot),
	onToast func(string),
) {
	for {
		select {
		case <-b.done:
			return
		case <-b.redraw:
			select {
			case <-b.done:
				return
			default:
			}
			runOnMain(func() {
				select {
				case <-b.done:
					return
				default:
				}
				if onSnap != nil && readSnap != nil {
					onSnap(readSnap())
				}
			})
		case msg := <-b.toast:
			select {
			case <-b.done:
				return
			default:
			}
			runOnMain(func() {
				select {
				case <-b.done:
					return
				default:
				}
				if onToast != nil {
					onToast(msg)
				}
			})
		}
	}
}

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
	InitialOnline  bool
	InitialMetered bool
	IsMetered      func() bool // Optional hook for tests; never invoked while holding m.mu.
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

	closed     atomic.Bool
	netOnline  atomic.Bool
	netMetered atomic.Bool

	mu               sync.Mutex
	snap             updater.Snapshot
	started          bool
	runCtx           context.Context
	cancel           context.CancelFunc
	inFlight         bool
	downloadSeq      uint64
	activeDownloadID uint64
	downloadAuto     bool
	downloadCancel   context.CancelFunc
	pausedForMetered bool
	wg               sync.WaitGroup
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
		ReleasePageURL: buildinfo.EffectiveReleasePageURL(),
		Client:         updater.NewClient(),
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
		cfg.ReleasePageURL = buildinfo.EffectiveReleasePageURL()
	}
	if cfg.Client == nil {
		cfg.Client = updater.NewClient()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	prefs := loadUpdatePrefs(cfg.DataDir)
	runCtx, cancel := context.WithCancel(context.Background())
	m := &mobileUpdateManager{
		cfg:    cfg,
		client: cfg.Client,
		runCtx: runCtx,
		cancel: cancel,
		snap: updater.Snapshot{
			Status:         updater.StatusIdle,
			CurrentVersion: cfg.CurrentVersion,
			Policy:         prefs.Policy,
			SkippedVersion: prefs.SkippedVersion,
		},
	}
	m.netOnline.Store(cfg.InitialOnline)
	m.netMetered.Store(cfg.InitialMetered)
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
	if !m.Enabled() || m.closed.Load() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if m.closed.Load() || m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	oldCancel := m.cancel
	m.runCtx, m.cancel = context.WithCancel(ctx)
	runCtx := m.runCtx
	m.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}

	cleanStaleUpdateCache(m.updatesDir(), m.cfg.CurrentVersion)
	m.emit(m.Snapshot())
	m.scheduler.Start(runCtx)
}

// Close initiates non-blocking shutdown: suppresses further UI notifications
// and cancels all active network/scheduler contexts without waiting on the
// calling thread (safe to call from MyGo's OnQuit after the event loop stops).
func (m *mobileUpdateManager) Close() {
	if m == nil {
		return
	}
	m.closed.Store(true)
	m.mu.Lock()
	cancel := m.cancel
	dlCancel := m.downloadCancel
	m.cancel = nil
	m.runCtx = nil
	m.downloadCancel = nil
	m.mu.Unlock()
	if dlCancel != nil {
		dlCancel()
	}
	if cancel != nil {
		cancel()
	}
}

// CloseAndWait cancels all work and blocks until scheduler and worker
// goroutines exit. Use off the UI thread (e.g. in tests).
func (m *mobileUpdateManager) CloseAndWait() {
	if m == nil {
		return
	}
	m.Close()
	if m.scheduler != nil {
		m.scheduler.Stop()
	}
	m.wg.Wait()
}

func (m *mobileUpdateManager) Stop() {
	m.CloseAndWait()
}

func (m *mobileUpdateManager) Wait() {
	if m != nil {
		m.wg.Wait()
	}
}

func (m *mobileUpdateManager) CheckNow() {
	if !m.Enabled() || m.closed.Load() {
		return
	}
	m.mu.Lock()
	if m.closed.Load() {
		m.mu.Unlock()
		return
	}
	ctx := m.contextLocked()
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		m.runCheck(ctx, true)
	}()
}

func (m *mobileUpdateManager) DownloadNow(allowMetered bool) {
	if !m.Enabled() || m.closed.Load() {
		return
	}
	var metered, fromHook bool
	if !allowMetered {
		metered, fromHook = m.sampleMetered()
	}

	m.mu.Lock()
	if m.closed.Load() || m.inFlight || m.snap.Available == nil {
		m.mu.Unlock()
		return
	}
	hasKey, keyErr := m.keyState()
	if keyErr != nil {
		m.snap.Status = updater.StatusError
		m.snap.LastError = keyErr.Error()
		m.snap.Available = nil
		m.snap.StagedPath = ""
		m.snap.MeteredPaused = false
		snap := m.snap.Clone()
		m.mu.Unlock()
		m.emit(snap)
		return
	}
	if !hasKey {
		m.mu.Unlock()
		m.OpenReleasePage()
		return
	}
	if !allowMetered {
		if !fromHook {
			metered = m.netMetered.Load()
		}
		if metered {
			m.snap.Status = updater.StatusAvailable
			m.snap.MeteredPaused = true
			snap := m.snap.Clone()
			m.mu.Unlock()
			m.emit(snap)
			return
		}
	}
	up := m.snap.Available.Clone()
	snap, dlCtx, dlCancel, myID := m.beginDownloadLocked(up, !allowMetered)
	m.wg.Add(1)
	m.mu.Unlock()

	m.emit(snap)
	go func() {
		defer m.wg.Done()
		defer m.clearInFlight(myID)
		m.download(dlCtx, dlCancel, up, myID)
	}()
}

func (m *mobileUpdateManager) InstallNow() {
	if !m.Enabled() || m.closed.Load() {
		return
	}
	m.mu.Lock()
	if m.closed.Load() {
		m.mu.Unlock()
		return
	}
	snap := m.snap.Clone()
	ctx := m.contextLocked()
	hasKey, keyErr := m.keyState()
	if keyErr != nil {
		m.snap.Status = updater.StatusError
		m.snap.LastError = keyErr.Error()
		m.snap.StagedPath = ""
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}
	if snap.Status == updater.StatusReadOnly || !hasKey {
		m.mu.Unlock()
		m.OpenReleasePage()
		return
	}
	if snap.StagedPath == "" || m.cfg.InstallAPK == nil {
		m.mu.Unlock()
		return
	}
	m.wg.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.wg.Done()
		if !fileExists(snap.StagedPath) {
			m.mu.Lock()
			m.snap.StagedPath = ""
			m.snap.DownloadedBytes = 0
			m.snap.TotalBytes = 0
			if m.snap.Available != nil {
				m.snap.Status = updater.StatusAvailable
			} else {
				m.snap.Status = updater.StatusIdle
			}
			m.snap.LastError = stagedAPKMissingGuidance
			next := m.snap.Clone()
			m.mu.Unlock()
			m.emit(next)
			m.emitToast(stagedAPKMissingGuidance)
			return
		}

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
		if toastMsg != "" {
			m.emitToast(toastMsg)
		}
	}()
}

func (m *mobileUpdateManager) OpenReleasePage() {
	if !m.Enabled() || m.closed.Load() || m.cfg.OpenExternal == nil {
		return
	}
	m.mu.Lock()
	if m.closed.Load() {
		m.mu.Unlock()
		return
	}
	url := m.cfg.ReleasePageURL
	if m.snap.Available != nil && strings.TrimSpace(m.snap.Available.ReleasePageURL) != "" {
		url = m.snap.Available.ReleasePageURL
	}
	if strings.TrimSpace(url) == "" {
		m.mu.Unlock()
		return
	}
	m.wg.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.wg.Done()
		if err := m.cfg.OpenExternal(url); err != nil {
			msg := fmt.Sprintf("Could not open releases page: %v", err)
			m.mu.Lock()
			m.snap.LastError = msg
			next := m.snap.Clone()
			m.mu.Unlock()
			m.emit(next)
			m.emitToast(msg)
		}
	}()
}

func (m *mobileUpdateManager) SetPolicy(policy string) {
	if !m.Enabled() || m.closed.Load() {
		return
	}
	norm := normalizeUpdatePolicy(policy)
	var metered, fromHook bool
	if norm == config.UpdatePolicyAuto {
		metered, fromHook = m.sampleMetered()
	}

	m.mu.Lock()
	if m.closed.Load() {
		m.mu.Unlock()
		return
	}
	m.snap.Policy = norm
	prefs := updatePrefs{Policy: norm, SkippedVersion: m.snap.SkippedVersion}
	if err := saveUpdatePrefs(m.cfg.DataDir, prefs); err != nil {
		m.snap.LastError = fmt.Sprintf("Could not save update preferences: %v", err)
	}
	var (
		autoUp   *updater.AvailableUpdate
		snap     updater.Snapshot
		dlCtx    context.Context
		dlCancel context.CancelFunc
		myID     uint64
	)
	if norm != config.UpdatePolicyAuto {
		m.snap.MeteredPaused = false
	} else if !m.inFlight && m.snap.Status == updater.StatusAvailable && m.snap.Available != nil && m.hasValidKey() &&
		updater.ShouldNotify(m.snap.Available.Version, m.snap.SkippedVersion, m.snap.DismissedVersion, false) {
		if !fromHook {
			metered = m.netMetered.Load()
		}
		dl, paused := updater.ShouldAutoDownload(norm, metered)
		m.snap.MeteredPaused = paused
		if dl {
			autoUp = m.snap.Available.Clone()
			snap, dlCtx, dlCancel, myID = m.beginDownloadLocked(autoUp, true)
			m.wg.Add(1)
		}
	}
	if autoUp == nil {
		snap = m.snap.Clone()
	}
	m.mu.Unlock()

	m.emit(snap)
	if autoUp != nil {
		go func() {
			defer m.wg.Done()
			defer m.clearInFlight(myID)
			m.download(dlCtx, dlCancel, autoUp, myID)
		}()
	}
}

func (m *mobileUpdateManager) RemindLater() {
	if !m.Enabled() || m.closed.Load() {
		return
	}
	m.mu.Lock()
	if m.closed.Load() {
		m.mu.Unlock()
		return
	}
	if m.snap.Available != nil {
		m.snap.DismissedVersion = m.snap.Available.Version
	}
	m.snap.MeteredPaused = false
	snap := m.snap.Clone()
	m.mu.Unlock()
	m.emit(snap)
}

func (m *mobileUpdateManager) SkipVersion() {
	if !m.Enabled() || m.closed.Load() {
		return
	}
	m.mu.Lock()
	if m.closed.Load() || m.snap.Available == nil {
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
	if !m.Enabled() || m.closed.Load() {
		return
	}
	m.mu.Lock()
	if m.closed.Load() {
		m.mu.Unlock()
		return
	}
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
	if m == nil {
		return
	}
	m.netOnline.Store(online)
	m.netMetered.Store(metered)
	if !m.Enabled() || m.closed.Load() {
		return
	}

	if metered {
		m.mu.Lock()
		if m.closed.Load() {
			m.mu.Unlock()
			return
		}
		var dlCancel context.CancelFunc
		if m.downloadCancel != nil && m.downloadAuto {
			m.pausedForMetered = true
			dlCancel = m.downloadCancel
			m.downloadCancel = nil
		}
		m.mu.Unlock()
		if dlCancel != nil {
			dlCancel()
		}
		return
	}
	if !online {
		return
	}

	m.mu.Lock()
	if m.closed.Load() || m.inFlight || m.snap.Status != updater.StatusAvailable || !m.snap.MeteredPaused || m.snap.Available == nil || !m.hasValidKey() {
		m.mu.Unlock()
		return
	}
	if m.snap.Policy != config.UpdatePolicyAuto || !updater.ShouldNotify(m.snap.Available.Version, m.snap.SkippedVersion, m.snap.DismissedVersion, false) {
		m.mu.Unlock()
		return
	}
	up := m.snap.Available.Clone()
	snap, dlCtx, dlCancel, myID := m.beginDownloadLocked(up, true)
	m.wg.Add(1)
	m.mu.Unlock()

	m.emit(snap)
	go func() {
		defer m.wg.Done()
		defer m.clearInFlight(myID)
		m.download(dlCtx, dlCancel, up, myID)
	}()
}

func (m *mobileUpdateManager) runCheck(ctx context.Context, manual bool) {
	m.mu.Lock()
	if m.closed.Load() || m.inFlight {
		m.mu.Unlock()
		return
	}
	myID := m.acquireInFlightLocked()
	prevStatus := m.snap.Status
	prevStagedPath := m.snap.StagedPath
	m.snap.Status = updater.StatusChecking
	m.snap.LastError = ""
	m.snap.MeteredPaused = false
	if manual {
		m.snap.DismissedVersion = ""
	}
	snap := m.snap.Clone()
	m.mu.Unlock()
	m.emit(snap)

	defer m.clearInFlight(myID)

	hasKey, keyErr := m.keyState()
	if keyErr != nil {
		now := m.cfg.Now()
		m.mu.Lock()
		m.snap.Status = updater.StatusError
		m.snap.Available = nil
		m.snap.StagedPath = ""
		m.snap.DownloadedBytes = 0
		m.snap.TotalBytes = 0
		m.snap.MeteredPaused = false
		m.snap.ReadOnlyReason = ""
		m.snap.LastError = keyErr.Error()
		m.snap.LastChecked = now
		m.releaseInFlightLocked(myID)
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	pubKey := strings.TrimSpace(m.cfg.PublicKey)
	opts := updater.CheckOptions{
		FeedURL:               m.cfg.FeedURL,
		Target:                m.cfg.Target,
		CurrentVersion:        m.cfg.CurrentVersion,
		PublicKey:             pubKey,
		AllowUnsignedDevCheck: buildinfo.IsDevBuild() && pubKey == "",
		AppID:                 m.cfg.AppID,
		ReleasePageURL:        m.cfg.ReleasePageURL,
	}

	up, err := m.client.Check(ctx, opts)
	now := m.cfg.Now()

	if err != nil {
		stagedStillPresent := prevStatus == updater.StatusReadyToInstall && prevStagedPath != "" && fileExists(prevStagedPath)
		m.mu.Lock()
		switch {
		case ctx.Err() != nil:
			m.snap.Status = prevStatus
		case stagedStillPresent:
			m.snap.Status = updater.StatusReadyToInstall
			m.snap.LastChecked = now
			if manual {
				m.snap.LastError = err.Error()
			}
		default:
			m.snap.Status = updater.StatusError
			m.snap.LastError = err.Error()
			m.snap.LastChecked = now
			if prevStatus == updater.StatusReadyToInstall {
				m.snap.StagedPath = ""
			}
		}
		m.releaseInFlightLocked(myID)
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
		m.releaseInFlightLocked(myID)
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	var (
		cachedPath string
		cachedOK   bool
	)
	if hasKey {
		cachedPath = m.stagedAPKPath(up.Version)
		var verifyErr error
		cachedOK, verifyErr = verifyStagedAPK(cachedPath, up, m.cfg.AppID, m.cfg.Target, m.cfg.PublicKey)
		if !cachedOK && verifyErr != nil {
			_ = os.Remove(cachedPath)
		}
	}
	metered, fromHook := m.sampleMetered()

	m.mu.Lock()
	m.snap.LastChecked = now
	m.snap.LastError = ""
	m.snap.Available = up.Clone()

	if !hasKey {
		m.snap.Status = updater.StatusReadOnly
		m.snap.ReadOnlyReason = readOnlyBuildReason
		m.snap.MeteredPaused = false
		m.snap.StagedPath = ""
		m.releaseInFlightLocked(myID)
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	m.snap.ReadOnlyReason = ""
	if cachedOK {
		m.snap.Status = updater.StatusReadyToInstall
		m.snap.StagedPath = cachedPath
		m.snap.DownloadedBytes = up.Size
		m.snap.TotalBytes = up.Size
		m.snap.MeteredPaused = false
		m.releaseInFlightLocked(myID)
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	m.snap.StagedPath = ""
	if !updater.ShouldNotify(up.Version, m.snap.SkippedVersion, m.snap.DismissedVersion, manual) {
		m.snap.Status = updater.StatusAvailable
		m.snap.MeteredPaused = false
		m.releaseInFlightLocked(myID)
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	if !fromHook {
		metered = m.netMetered.Load()
	}
	autoDownload, meteredPaused := updater.ShouldAutoDownload(m.snap.Policy, metered)
	if !autoDownload {
		m.snap.Status = updater.StatusAvailable
		m.snap.MeteredPaused = meteredPaused
		m.releaseInFlightLocked(myID)
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	dlCtx, dlCancel := context.WithCancel(ctx)
	m.downloadAuto = true
	m.downloadCancel = dlCancel
	m.pausedForMetered = false
	m.snap.Status = updater.StatusDownloading
	m.snap.MeteredPaused = false
	m.snap.DownloadedBytes = 0
	m.snap.TotalBytes = up.Size
	next := m.snap.Clone()
	m.mu.Unlock()
	m.emit(next)

	m.download(dlCtx, dlCancel, up, myID)
}

func (m *mobileUpdateManager) acquireInFlightLocked() uint64 {
	m.downloadSeq++
	id := m.downloadSeq
	m.inFlight = true
	m.activeDownloadID = id
	return id
}

func (m *mobileUpdateManager) releaseInFlightLocked(id uint64) {
	if id == 0 || m.activeDownloadID != id {
		return
	}
	m.inFlight = false
	m.activeDownloadID = 0
	m.downloadAuto = false
	m.downloadCancel = nil
	m.pausedForMetered = false
}

func (m *mobileUpdateManager) beginDownloadLocked(up *updater.AvailableUpdate, auto bool) (updater.Snapshot, context.Context, context.CancelFunc, uint64) {
	dlCtx, dlCancel := context.WithCancel(m.contextLocked())
	myID := m.acquireInFlightLocked()
	m.downloadAuto = auto
	m.downloadCancel = dlCancel
	m.pausedForMetered = false
	m.snap.Status = updater.StatusDownloading
	m.snap.MeteredPaused = false
	m.snap.LastError = ""
	m.snap.DownloadedBytes = 0
	m.snap.TotalBytes = up.Size
	return m.snap.Clone(), dlCtx, dlCancel, myID
}

func (m *mobileUpdateManager) download(ctx context.Context, cancel context.CancelFunc, up *updater.AvailableUpdate, myID uint64) {
	defer cancel()
	destPath := m.stagedAPKPath(up.Version)
	err := m.client.DownloadVerified(
		ctx,
		up,
		m.cfg.AppID,
		m.cfg.Target,
		m.cfg.PublicKey,
		destPath,
		func(downloaded, total int64) {
			if ctx.Err() != nil || m.closed.Load() {
				return
			}
			m.mu.Lock()
			if m.closed.Load() || m.activeDownloadID != myID || m.snap.Status != updater.StatusDownloading {
				m.mu.Unlock()
				return
			}
			m.snap.DownloadedBytes = downloaded
			m.snap.TotalBytes = total
			next := m.snap.Clone()
			m.mu.Unlock()
			m.emit(next)
		},
	)
	if err != nil {
		m.mu.Lock()
		wasPausedForMetered := m.pausedForMetered
		m.releaseInFlightLocked(myID)
		if ctx.Err() != nil {
			m.snap.Status = updater.StatusAvailable
			m.snap.LastError = ""
			m.snap.DownloadedBytes = 0
			m.snap.TotalBytes = 0
			m.snap.MeteredPaused = wasPausedForMetered
		} else {
			m.snap.Status = updater.StatusError
			m.snap.LastError = err.Error()
			m.snap.MeteredPaused = false
		}
		m.snap.StagedPath = ""
		next := m.snap.Clone()
		m.mu.Unlock()
		m.emit(next)
		return
	}

	cleanUpdateCache(filepath.Dir(destPath), filepath.Base(destPath))

	m.mu.Lock()
	m.releaseInFlightLocked(myID)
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

func (m *mobileUpdateManager) clearInFlight(id uint64) {
	m.mu.Lock()
	m.releaseInFlightLocked(id)
	m.mu.Unlock()
}

func (m *mobileUpdateManager) policy() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snap.Policy
}

func (m *mobileUpdateManager) contextLocked() context.Context {
	if m.runCtx != nil {
		return m.runCtx
	}
	return context.Background()
}

// keyState classifies cfg.PublicKey: (true, nil) for a valid release key,
// (false, nil) for an explicitly keyless dev build, and (false, err) for a
// missing release key or non-empty malformed key that must fail closed.
func (m *mobileUpdateManager) keyState() (hasKey bool, err error) {
	pk := strings.TrimSpace(m.cfg.PublicKey)
	if pk == "" {
		if !buildinfo.IsDevBuild() {
			return false, updater.ErrUpdateKeyRequired
		}
		return false, nil
	}
	if _, err := updater.ParsePublicKey(pk); err != nil {
		return false, fmt.Errorf("%w: %v", buildinfo.ErrInvalidUpdateKey, err)
	}
	return true, nil
}

func (m *mobileUpdateManager) hasValidKey() bool {
	ok, err := m.keyState()
	return ok && err == nil
}

// sampleMetered reads metered status without holding m.mu. When cfg.IsMetered
// is configured (tests), it invokes the hook outside m.mu; otherwise it uses
// the lock-free atomic cached state updated by main-thread network callbacks.
func (m *mobileUpdateManager) sampleMetered() (metered bool, fromHook bool) {
	if m.cfg.IsMetered != nil {
		return m.cfg.IsMetered(), true
	}
	return m.netMetered.Load(), false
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
	if m.closed.Load() || m.cfg.OnChange == nil {
		return
	}
	m.cfg.OnChange(snap)
}

func (m *mobileUpdateManager) emitToast(msg string) {
	if msg == "" || m.closed.Load() || m.cfg.OnToast == nil {
		return
	}
	m.cfg.OnToast(msg)
}

func verifyStagedAPK(path string, up *updater.AvailableUpdate, appID, target, publicKey string) (bool, error) {
	if up == nil || strings.TrimSpace(path) == "" || up.Size <= 0 || up.Size > updater.MaxArchiveSize {
		return false, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if info.IsDir() {
		return false, errors.New("staged path is a directory")
	}
	if info.Size() != up.Size {
		return false, fmt.Errorf("cached APK size %d != manifest size %d", info.Size(), up.Size)
	}
	pub, err := updater.ParsePublicKey(publicKey)
	if err != nil {
		return false, err
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, up.Size+1))
	if err != nil {
		return false, err
	}
	if n != up.Size {
		return false, fmt.Errorf("cached APK read %d bytes != manifest size %d", n, up.Size)
	}
	file := updater.File{
		App:     appID,
		Kind:    "archive",
		Target:  target,
		Version: up.Version,
	}
	if err := updater.VerifyFile(pub, file, h.Sum(nil), up.Signature2); err != nil {
		return false, err
	}
	return true, nil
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

// cleanStaleUpdateCache removes incomplete temp files and any cached APKs whose
// version is at or below currentVersion, while preserving newer staged APKs
// across process restarts (e.g. while the user grants unknown-apps permission).
func cleanStaleUpdateCache(dir, currentVersion string) {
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
		if strings.HasPrefix(name, ".grove-update-") {
			_ = os.Remove(filepath.Join(dir, name))
			continue
		}
		if strings.HasPrefix(name, "grove-v") && strings.HasSuffix(name, ".apk") {
			ver := strings.TrimSuffix(strings.TrimPrefix(name, "grove-v"), ".apk")
			if ver == "" || updater.CompareSemver(ver, currentVersion) <= 0 {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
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
