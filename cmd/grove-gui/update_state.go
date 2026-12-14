package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"grove/cmd/grove-gui/views"
	"grove/internal/buildinfo"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/remote/server"
	"grove/internal/updater"
)

const readOnlyInstallPermissionReason = "Grove cannot write to its install folder. Download the update manually from GitHub Releases."

type updateInstallHandle interface {
	Install(ctx context.Context, progress func(downloaded, total int64)) error
}

type updateInstallFunc func(ctx context.Context, progress func(downloaded, total int64)) error

func (f updateInstallFunc) Install(ctx context.Context, progress func(downloaded, total int64)) error {
	return f(ctx, progress)
}

type updateBackend interface {
	CanSelfUpdate() (bool, string)
	Check(ctx context.Context) (*updater.AvailableUpdate, updateInstallHandle, error)
	Relaunch()
	RolledBack() string
	IsMetered() bool
	OpenURL(rawURL string) error
}

// verifiedMyGoUpdateSource enforces detached Ed25519 manifest verification and
// strict HTTPS (no production loopback HTTP) before handing bytes to mygo.Updater.
type verifiedMyGoUpdateSource struct {
	client      *updater.Client
	manifestURL string
	appID       string
	target      string
	publicKey   string
}

func (s *verifiedMyGoUpdateSource) Manifest(ctx context.Context, _ bool) (io.ReadCloser, error) {
	if s == nil || s.client == nil {
		return nil, errors.New("updater: update source is not configured")
	}
	if strings.TrimSpace(s.publicKey) == "" {
		return nil, errors.New("updater: update public key is required")
	}
	raw, err := s.client.FetchVerifiedManifestBytes(ctx, s.manifestURL, s.appID, s.target, s.publicKey)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}

func (s *verifiedMyGoUpdateSource) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if s == nil || s.client == nil {
		return nil, errors.New("updater: update source is not configured")
	}
	return s.client.Open(ctx, rawURL)
}

type mygoUpdateBackend struct {
	client *updater.Client
}

func newMygoUpdateBackend() *mygoUpdateBackend {
	client := updater.NewClient()
	if buildinfo.HasUpdateKey() {
		target := runtime.GOOS + "-" + runtime.GOARCH
		if manifestURL := buildinfo.ManifestURL(target); manifestURL != "" {
			mygo.Updater.SetSource(&verifiedMyGoUpdateSource{
				client:      client,
				manifestURL: manifestURL,
				appID:       buildinfo.AppIdentifier,
				target:      target,
				publicKey:   buildinfo.UpdatePublicKey,
			})
		}
	}
	return &mygoUpdateBackend{client: client}
}

func isDirWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	probe, err := os.MkdirTemp(dir, ".grove-update-probe-")
	if err != nil {
		return false
	}
	_ = os.Remove(probe)
	return true
}

func isInstallPermissionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "permission denied") ||
		strings.Contains(msg, "access is denied") ||
		strings.Contains(msg, "access denied") ||
		strings.Contains(msg, "cannot write") ||
		strings.Contains(msg, "read-only file system")
}

func readOnlyUpdateReason(goos, exePath string, hasKey bool) string {
	if goos == "darwin" && strings.HasPrefix(exePath, "/Volumes/") {
		return "Move Grove.app to /Applications to enable in-app updates."
	}
	if !hasKey {
		return "In-app updates are disabled in this development build."
	}
	return readOnlyInstallPermissionReason
}

func (b *mygoUpdateBackend) CanSelfUpdate() (bool, string) {
	exePath, exeErr := os.Executable()
	if exeErr == nil {
		if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
			exePath = resolved
		}
	}
	if mygo.Updater.Enabled() {
		// On Windows mygo.Updater.Enabled probes the parent directory, while
		// swapFiles writes directly inside the executable directory.
		if runtime.GOOS == "windows" && (exeErr != nil || !isDirWritable(filepath.Dir(exePath))) {
			return false, readOnlyUpdateReason(runtime.GOOS, exePath, buildinfo.HasUpdateKey())
		}
		return true, ""
	}
	return false, readOnlyUpdateReason(runtime.GOOS, exePath, buildinfo.HasUpdateKey())
}

func (b *mygoUpdateBackend) Check(ctx context.Context) (*updater.AvailableUpdate, updateInstallHandle, error) {
	if canSelf, _ := b.CanSelfUpdate(); canSelf {
		up, err := mygo.Updater.Check(ctx)
		if err != nil || up == nil {
			return nil, nil, err
		}
		return &updater.AvailableUpdate{
			Version:        strings.TrimPrefix(strings.TrimSpace(up.Version), "v"),
			Notes:          up.Notes,
			Date:           up.Date,
			ReleasePageURL: buildinfo.ReleasePageURL,
		}, up, nil
	}

	target := runtime.GOOS + "-" + runtime.GOARCH
	feedURL := buildinfo.ManifestURL(target)
	if feedURL == "" {
		return nil, nil, nil
	}
	avail, err := b.client.Check(ctx, updater.CheckOptions{
		FeedURL:        feedURL,
		Target:         target,
		CurrentVersion: buildinfo.NormalizedVersion(),
		PublicKey:      buildinfo.UpdatePublicKey,
		AppID:          buildinfo.AppIdentifier,
		ReleasePageURL: buildinfo.ReleasePageURL,
	})
	return avail, nil, err
}

func (b *mygoUpdateBackend) Relaunch()          { mygo.App.Relaunch() }
func (b *mygoUpdateBackend) RolledBack() string { return mygo.Updater.RolledBack() }
func (b *mygoUpdateBackend) IsMetered() bool    { return mygo.Network.Status().Metered }
func (b *mygoUpdateBackend) OpenURL(rawURL string) error {
	return mygo.Shell.OpenExternal(rawURL)
}

// StartUpdater attaches the update backend, checks startup rollback status,
// and starts the periodic background update scheduler.
func (c *Controller) StartUpdater(backend updateBackend) {
	c.startUpdaterWithSchedule(backend, updater.DefaultStartupDelay, updater.DefaultCheckInterval)
}

func (c *Controller) startUpdaterWithSchedule(backend updateBackend, startupDelay, checkInterval time.Duration) {
	if backend == nil {
		return
	}
	canSelf, roReason := backend.CanSelfUpdate()
	rb := strings.TrimPrefix(strings.TrimSpace(backend.RolledBack()), "v")

	var sched *updater.Scheduler
	c.update(func() bool {
		c.updateBackend = backend
		cur := cmp.Or(c.vm.AppVersion, buildinfo.NormalizedVersion())
		c.vm.Update.Snapshot.CurrentVersion = cur
		c.vm.Update.Snapshot.Policy = c.effectiveUpdatePolicyLocked()
		c.vm.Update.Snapshot.SkippedVersion = c.vm.Config.Update.SkippedVersion
		if !canSelf {
			c.vm.Update.Snapshot.ReadOnlyReason = roReason
		} else {
			c.vm.Update.Snapshot.ReadOnlyReason = ""
		}
		if rb != "" {
			c.vm.Update.Snapshot.RolledBackVersion = rb
			c.setToastLocked(views.ToastMessage{
				Kind:       views.ToastWarn,
				Text:       fmt.Sprintf("Grove rolled back from v%s to v%s", rb, cur),
				Detail:     fmt.Sprintf("Version v%s failed to start, so Grove automatically rolled back to v%s and will not re-offer v%s automatically.", rb, cur, rb),
				Persistent: true,
			})
		}
		if c.updateScheduler == nil {
			sched = &updater.Scheduler{
				StartupDelay:  startupDelay,
				CheckInterval: checkInterval,
				Policy:        c.updatePolicy,
				Check:         func(ctx context.Context) { c.checkUpdates(ctx, false) },
			}
			c.updateScheduler = sched
		}
		return true
	})
	if sched != nil {
		sched.Start(c.ctx)
	}
}

func (c *Controller) effectiveUpdatePolicyLocked() string {
	if c.vm.Config == nil {
		return config.UpdatePolicyNotify
	}
	switch strings.ToLower(strings.TrimSpace(c.vm.Config.Update.Policy)) {
	case config.UpdatePolicyAuto:
		return config.UpdatePolicyAuto
	case config.UpdatePolicyManual:
		return config.UpdatePolicyManual
	default:
		return config.UpdatePolicyNotify
	}
}

func (c *Controller) updatePolicy() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.effectiveUpdatePolicyLocked()
}

func (c *Controller) CheckForUpdates() {
	c.checkUpdates(c.ctx, true)
}

func (c *Controller) clearUpdateOfferLocked() {
	c.vm.Update.Snapshot.Available = nil
	c.updateInstallHandle = nil
	c.vm.Update.Snapshot.DownloadedBytes = 0
	c.vm.Update.Snapshot.TotalBytes = 0
	c.vm.Update.Snapshot.MeteredPaused = false
}

func (c *Controller) checkUpdates(parentCtx context.Context, manual bool) {
	var (
		backend updateBackend
		reqCtx  context.Context
		cancel  context.CancelFunc
		gen     uint64
	)
	started := false
	c.update(func() bool {
		if c.updateBackend == nil {
			if manual {
				c.toastLocked(views.ToastInfo, "Updates are unavailable in this build")
				return true
			}
			return false
		}
		if c.installInFlight ||
			c.vm.Update.Snapshot.Status == updater.StatusDownloading ||
			c.vm.Update.Snapshot.Status == updater.StatusReadyToRestart {
			if manual {
				c.vm.Update.ModalOpen = true
				c.vm.Update.RestartConfirmOpen = false
				return true
			}
			return false
		}
		// Never let a background timer supersede an in-flight manual or background check.
		if !manual && c.updateCheckReq.cancel != nil {
			return false
		}
		c.updateCheckReq.stop()
		if parentCtx == nil {
			parentCtx = c.ctx
		}
		reqCtx, cancel = context.WithCancel(parentCtx)
		c.updateCheckReq.cancel = cancel
		c.updateCheckManual = manual
		gen = c.updateCheckReq.generation
		backend = c.updateBackend
		started = true

		if manual {
			c.vm.Update.ManualChecking = true
			c.vm.Update.Snapshot.Status = updater.StatusChecking
			c.vm.Update.Snapshot.LastError = ""
			return true
		}
		if c.vm.Update.Snapshot.Status == updater.StatusIdle || c.vm.Update.Snapshot.Status == "" {
			c.vm.Update.Snapshot.Status = updater.StatusChecking
			return true
		}
		return false
	})
	if !started {
		return
	}

	c.startLocked(func() {
		defer cancel()
		avail, handle, err := backend.Check(reqCtx)
		canSelf, roReason := false, ""
		metered := false
		if err == nil && avail != nil {
			canSelf, roReason = backend.CanSelfUpdate()
			if canSelf {
				metered = backend.IsMetered()
			}
		}
		checkedAt := time.Now()

		c.update(func() bool {
			if c.updateCheckReq.generation != gen {
				return false
			}
			c.updateCheckReq.cancel = nil
			c.updateCheckManual = false
			c.vm.Update.ManualChecking = false
			if c.installInFlight ||
				c.vm.Update.Snapshot.Status == updater.StatusDownloading ||
				c.vm.Update.Snapshot.Status == updater.StatusReadyToRestart {
				return false
			}
			if reqCtx.Err() != nil {
				if c.vm.Update.Snapshot.Status == updater.StatusChecking {
					if c.vm.Update.Snapshot.Available != nil {
						if c.updateInstallHandle != nil && !c.updateInstallReadOnly {
							c.vm.Update.Snapshot.Status = updater.StatusAvailable
						} else {
							c.vm.Update.Snapshot.Status = updater.StatusReadOnly
						}
					} else {
						c.vm.Update.Snapshot.Status = updater.StatusIdle
					}
				}
				return true
			}
			c.vm.Update.Snapshot.LastChecked = checkedAt
			cur := cmp.Or(c.vm.Update.Snapshot.CurrentVersion, c.vm.AppVersion, buildinfo.NormalizedVersion())
			c.vm.Update.Snapshot.CurrentVersion = cur

			if err != nil {
				c.vm.Update.Snapshot.LastError = err.Error()
				if manual {
					c.clearUpdateOfferLocked()
					c.vm.Update.Snapshot.Status = updater.StatusError
					c.setToastLocked(views.ToastMessage{
						Kind:   views.ToastError,
						Text:   "Failed to check for updates",
						Detail: err.Error(),
					})
				} else if c.vm.Update.Snapshot.Available == nil {
					c.clearUpdateOfferLocked()
					c.vm.Update.Snapshot.Status = updater.StatusError
				}
				return true
			}

			c.vm.Update.Snapshot.LastError = ""
			if avail == nil {
				c.clearUpdateOfferLocked()
				c.vm.Update.Snapshot.Status = updater.StatusUpToDate
				if manual {
					c.toastLocked(views.ToastSuccess, fmt.Sprintf("Grove is up to date (v%s)", cur))
				}
				return true
			}

			if c.updateInstallReadOnly {
				canSelf = false
				roReason = cmp.Or(roReason, c.vm.Update.Snapshot.ReadOnlyReason, readOnlyInstallPermissionReason)
			} else if canSelf && handle == nil {
				canSelf = false
				roReason = cmp.Or(roReason, readOnlyInstallPermissionReason)
			}

			availCopy := avail.Clone()
			if availCopy.ReleasePageURL == "" {
				availCopy.ReleasePageURL = buildinfo.ReleasePageURL
			}
			c.vm.Update.Snapshot.Available = availCopy
			if canSelf {
				c.updateInstallHandle = handle
			} else {
				c.updateInstallHandle = nil
			}
			c.vm.Update.Snapshot.DownloadedBytes = 0
			c.vm.Update.Snapshot.TotalBytes = availCopy.Size
			c.vm.Update.Snapshot.MeteredPaused = false

			rolledBackMatch := c.vm.Update.Snapshot.RolledBackVersion != "" &&
				updater.CompareSemver(availCopy.Version, c.vm.Update.Snapshot.RolledBackVersion) == 0
			shouldSurface := updater.ShouldNotify(
				availCopy.Version,
				c.vm.Update.Snapshot.SkippedVersion,
				c.vm.Update.Snapshot.DismissedVersion,
				manual,
			) && (manual || !rolledBackMatch)

			if !canSelf {
				c.vm.Update.Snapshot.ReadOnlyReason = roReason
				c.vm.Update.Snapshot.Status = updater.StatusReadOnly
				if manual {
					c.vm.Update.ModalOpen = true
					c.vm.Update.RestartConfirmOpen = false
				}
				return true
			}
			c.vm.Update.Snapshot.ReadOnlyReason = ""

			if manual {
				c.vm.Update.Snapshot.Status = updater.StatusAvailable
				if _, paused := updater.ShouldAutoDownload(c.effectiveUpdatePolicyLocked(), metered); paused {
					c.vm.Update.Snapshot.MeteredPaused = true
				}
				c.vm.Update.ModalOpen = true
				c.vm.Update.RestartConfirmOpen = false
				return true
			}

			if !shouldSurface {
				c.vm.Update.Snapshot.Status = updater.StatusAvailable
				if _, paused := updater.ShouldAutoDownload(c.effectiveUpdatePolicyLocked(), metered); paused {
					c.vm.Update.Snapshot.MeteredPaused = true
				}
				return true
			}

			autoDL, meteredPaused := updater.ShouldAutoDownload(c.effectiveUpdatePolicyLocked(), metered)
			if autoDL {
				c.startUpdateDownloadLocked(handle, true)
				return true
			}
			c.vm.Update.Snapshot.MeteredPaused = meteredPaused
			c.vm.Update.Snapshot.Status = updater.StatusAvailable
			return true
		})
	})
}

func (c *Controller) OpenUpdateModal() {
	c.update(func() bool {
		if c.vm.Update.ModalOpen && !c.vm.Update.RestartConfirmOpen {
			return false
		}
		c.vm.Update.ModalOpen = true
		c.vm.Update.RestartConfirmOpen = false
		return true
	})
}

func (c *Controller) CloseUpdateModal() {
	c.update(func() bool {
		if !c.vm.Update.ModalOpen && !c.vm.Update.RestartConfirmOpen {
			return false
		}
		c.vm.Update.ModalOpen = false
		c.vm.Update.RestartConfirmOpen = false
		return true
	})
}

func (c *Controller) StartUpdateDownload(allowMetered bool) {
	c.mu.Lock()
	backend := c.updateBackend
	c.mu.Unlock()
	if backend == nil {
		return
	}
	canSelf, roReason := backend.CanSelfUpdate()
	metered := false
	if canSelf && !allowMetered {
		metered = backend.IsMetered()
	}
	c.update(func() bool {
		if c.updateBackend != backend || c.installInFlight || c.vm.Update.Snapshot.Available == nil {
			return false
		}
		switch c.vm.Update.Snapshot.Status {
		case updater.StatusDownloading, updater.StatusReadyToRestart:
			return false
		}
		if c.updateInstallReadOnly || !canSelf || c.updateInstallHandle == nil {
			c.vm.Update.Snapshot.ReadOnlyReason = cmp.Or(roReason, c.vm.Update.Snapshot.ReadOnlyReason, readOnlyInstallPermissionReason)
			c.vm.Update.Snapshot.Status = updater.StatusReadOnly
			c.updateInstallHandle = nil
			return true
		}
		if !allowMetered && metered {
			c.vm.Update.Snapshot.MeteredPaused = true
			c.vm.Update.Snapshot.Status = updater.StatusAvailable
			return true
		}
		c.startUpdateDownloadLocked(c.updateInstallHandle, false)
		return true
	})
}

func (c *Controller) startUpdateDownloadLocked(handle updateInstallHandle, auto bool) {
	avail := c.vm.Update.Snapshot.Available
	if c.installInFlight || handle == nil || avail == nil {
		return
	}
	// Invalidate any in-flight check so it cannot race with or overwrite this download.
	c.updateCheckReq.stop()
	c.updateCheckManual = false
	c.vm.Update.ManualChecking = false

	if d := c.vm.Update.Snapshot.DismissedVersion; d != "" && updater.CompareSemver(avail.Version, d) == 0 {
		c.vm.Update.Snapshot.DismissedVersion = ""
	}
	if s := c.vm.Update.Snapshot.SkippedVersion; s != "" && updater.CompareSemver(avail.Version, s) == 0 {
		next := c.vm.Config.Clone()
		next.Update.SkippedVersion = ""
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
	}

	dlCtx, cancel := context.WithCancel(c.ctx)
	c.installInFlight = true
	c.installCancel = cancel
	c.installCancelReq = false
	c.installPausedMetered = false
	c.installAuto = auto

	c.vm.Update.DownloadCanceling = false
	c.vm.Update.Snapshot.Status = updater.StatusDownloading
	c.vm.Update.Snapshot.MeteredPaused = false
	c.vm.Update.Snapshot.LastError = ""
	c.vm.Update.Snapshot.DownloadedBytes = 0
	c.vm.Update.Snapshot.TotalBytes = avail.Size

	c.startLocked(func() {
		defer cancel()
		var (
			progMu     sync.Mutex
			lastPct    = -1
			lastTotal  int64
			lastUpdate time.Time
		)
		err := handle.Install(dlCtx, func(downloaded, total int64) {
			if dlCtx.Err() != nil {
				return
			}
			pct := -1
			if total > 0 {
				pct = int(min(100, max(0, downloaded*100/total)))
			}
			now := time.Now()
			progMu.Lock()
			shouldEmit := total != lastTotal || (pct >= 0 && pct != lastPct) || downloaded == total || now.Sub(lastUpdate) >= 50*time.Millisecond
			if shouldEmit {
				lastPct, lastTotal, lastUpdate = pct, total, now
			}
			progMu.Unlock()
			if !shouldEmit {
				return
			}
			c.update(func() bool {
				if !c.installInFlight || c.installCancelReq || c.installPausedMetered || c.vm.Update.Snapshot.Status != updater.StatusDownloading {
					return false
				}
				c.vm.Update.Snapshot.DownloadedBytes = downloaded
				if total > 0 {
					c.vm.Update.Snapshot.TotalBytes = total
				}
				return true
			})
		})

		c.update(func() bool {
			cancelRequested := c.installCancelReq
			pausedMetered := c.installPausedMetered
			silent := c.installAuto

			c.installInFlight = false
			c.installCancel = nil
			c.installCancelReq = false
			c.installPausedMetered = false
			c.installAuto = false
			c.vm.Update.DownloadCanceling = false

			if err == nil {
				// Always honor a committed install even if cancel/metered pause raced past the pre-swap check.
				c.vm.Update.Snapshot.Status = updater.StatusReadyToRestart
				c.vm.Update.Snapshot.MeteredPaused = false
				c.vm.Update.Snapshot.LastError = ""
				if c.vm.Update.Snapshot.TotalBytes > 0 {
					c.vm.Update.Snapshot.DownloadedBytes = c.vm.Update.Snapshot.TotalBytes
				}
				return true
			}

			if errors.Is(err, context.Canceled) || cancelRequested || pausedMetered || dlCtx.Err() != nil {
				c.vm.Update.Snapshot.Status = updater.StatusAvailable
				c.vm.Update.Snapshot.DownloadedBytes = 0
				c.vm.Update.Snapshot.LastError = ""
				c.vm.Update.Snapshot.MeteredPaused = pausedMetered && !cancelRequested
				return true
			}

			if isInstallPermissionError(err) {
				c.updateInstallReadOnly = true
				c.updateInstallHandle = nil
				c.vm.Update.Snapshot.Status = updater.StatusReadOnly
				c.vm.Update.Snapshot.DownloadedBytes = 0
				c.vm.Update.Snapshot.MeteredPaused = false
				c.vm.Update.Snapshot.LastError = ""
				c.vm.Update.Snapshot.ReadOnlyReason = readOnlyInstallPermissionReason
				return true
			}

			c.vm.Update.Snapshot.LastError = err.Error()
			c.vm.Update.Snapshot.Status = updater.StatusError
			if !silent {
				c.setToastLocked(views.ToastMessage{
					Kind:   views.ToastError,
					Text:   "Update download failed",
					Detail: err.Error(),
				})
			}
			return true
		})
	})
}

func (c *Controller) CancelUpdateDownload() {
	c.update(func() bool {
		if !c.installInFlight || c.installCancelReq {
			return false
		}
		c.installCancelReq = true
		c.vm.Update.DownloadCanceling = true
		if c.installCancel != nil {
			c.installCancel()
		}
		return true
	})
}

func (c *Controller) OnUpdateNetworkChanged(online, metered bool) {
	c.update(func() bool {
		if metered {
			if c.installInFlight && c.installAuto && !c.installCancelReq && !c.installPausedMetered {
				c.installPausedMetered = true
				c.vm.Update.DownloadCanceling = true
				if c.installCancel != nil {
					c.installCancel()
				}
				return true
			}
			return false
		}
		if online && c.vm.Update.Snapshot.Status == updater.StatusAvailable && c.vm.Update.Snapshot.MeteredPaused {
			c.vm.Update.Snapshot.MeteredPaused = false
			return true
		}
		return false
	})
}

func (c *Controller) activeRestartBlockersLocked() []string {
	var blockers []string
	if c.vm.BatchRunning {
		blockers = append(blockers, "Batch Git operation in progress")
	}
	if c.vm.SyncRunning {
		blockers = append(blockers, "Git sync operation in progress")
	}
	if c.vm.Committing || c.vm.Pushing {
		blockers = append(blockers, "Git commit or push in progress")
	}
	if c.vm.MaintenanceRunning {
		blockers = append(blockers, "Repository maintenance in progress")
	}
	if c.vm.LFSBusy {
		blockers = append(blockers, "Git LFS operation in progress")
	}
	if c.vm.Scanning {
		blockers = append(blockers, "Workspace scan in progress")
	}
	if c.vm.BusyMessage != "" && len(blockers) == 0 {
		blockers = append(blockers, c.vm.BusyMessage)
	}
	if len(blockers) == 0 {
		for _, op := range c.vm.RepoOperations {
			if op != model.OpNone {
				blockers = append(blockers, "Active Git operation in progress")
				break
			}
		}
	}
	if c.vm.RemoteServer.Running && c.vm.RemoteServer.ActiveClientCount > 0 {
		if c.vm.RemoteServer.ActiveClientCount == 1 {
			blockers = append(blockers, "1 connected remote peer client")
		} else {
			blockers = append(blockers, fmt.Sprintf("%d connected remote peer clients", c.vm.RemoteServer.ActiveClientCount))
		}
	}
	return blockers
}

func (c *Controller) RequestRestartToUpdate() {
	c.requestRestartToUpdate(false)
}

func (c *Controller) ConfirmRestartToUpdate() {
	c.requestRestartToUpdate(true)
}

func (c *Controller) requestRestartToUpdate(force bool) {
	c.mu.Lock()
	if c.ctx.Err() != nil || c.updateBackend == nil || c.vm.Update.Snapshot.Status != updater.StatusReadyToRestart {
		c.mu.Unlock()
		return
	}
	// Flush pending config saves before the final restart check so flushing
	// (which temporarily releases c.mu) cannot open a TOCTOU window.
	c.flushSettingsLocked()
	if c.ctx.Err() != nil || c.updateBackend == nil || c.vm.Update.Snapshot.Status != updater.StatusReadyToRestart {
		c.mu.Unlock()
		return
	}
	if force {
		c.vm.Update.RestartConfirmOpen = false
		c.vm.Update.WaitForIdleRestart = false
		c.vm.Update.RestartBlockers = nil
		relaunchBackend := c.updateBackend
		c.mu.Unlock()
		relaunchBackend.Relaunch()
		return
	}
	rm := c.remoteMgr
	c.mu.Unlock()

	var livePeer server.PeerHostStatus
	if rm != nil {
		livePeer = rm.PeerServerStatus()
	}

	var relaunchBackend updateBackend
	changed := false
	c.mu.Lock()
	if c.ctx.Err() == nil && c.updateBackend != nil && c.vm.Update.Snapshot.Status == updater.StatusReadyToRestart {
		if livePeer.Running {
			c.applyPeerHostStatusLocked(livePeer)
		}
		blockers := c.activeRestartBlockersLocked()
		if len(blockers) > 0 {
			c.vm.Update.ModalOpen = true
			c.vm.Update.RestartConfirmOpen = true
			c.vm.Update.RestartBlockers = blockers
			changed = true
		} else {
			relaunchBackend = c.updateBackend
		}
	}
	c.mu.Unlock()
	if changed && c.onChange != nil {
		c.onChange()
	}
	if relaunchBackend != nil {
		relaunchBackend.Relaunch()
	}
}

func (c *Controller) WaitRestartToUpdate() {
	c.update(func() bool {
		if c.vm.Update.Snapshot.Status != updater.StatusReadyToRestart {
			return false
		}
		c.vm.Update.WaitForIdleRestart = true
		c.vm.Update.RestartConfirmOpen = false
		c.vm.Update.ModalOpen = false
		if len(c.activeRestartBlockersLocked()) > 0 {
			c.toastLocked(views.ToastInfo, "Will notify when active tasks finish so you can restart to update")
		}
		return true
	})
}

func (c *Controller) CancelRestartConfirm() {
	c.update(func() bool {
		if !c.vm.Update.RestartConfirmOpen {
			return false
		}
		c.vm.Update.RestartConfirmOpen = false
		c.vm.Update.RestartBlockers = nil
		return true
	})
}

func (c *Controller) checkPendingIdleRestartLocked() bool {
	if !c.vm.Update.WaitForIdleRestart {
		return false
	}
	if c.vm.Update.Snapshot.Status != updater.StatusReadyToRestart {
		c.vm.Update.WaitForIdleRestart = false
		return true
	}
	if len(c.activeRestartBlockersLocked()) > 0 {
		return false
	}
	c.vm.Update.WaitForIdleRestart = false
	c.vm.Update.RestartBlockers = nil
	c.vm.Update.RestartConfirmOpen = false
	ver := ""
	if c.vm.Update.Snapshot.Available != nil {
		if v := strings.TrimPrefix(strings.TrimSpace(c.vm.Update.Snapshot.Available.Version), "v"); v != "" {
			ver = " v" + v
		}
	}
	c.setToastLocked(views.ToastMessage{
		Kind:       views.ToastInfo,
		Text:       "Ready to restart for Grove" + ver,
		Detail:     "All active operations finished. Click Restart to Update to install the update.",
		Persistent: true,
	})
	return true
}

func (c *Controller) RemindUpdateLater() {
	c.update(func() bool {
		if avail := c.vm.Update.Snapshot.Available; avail != nil {
			c.vm.Update.Snapshot.DismissedVersion = avail.Version
		}
		c.vm.Update.ModalOpen = false
		c.vm.Update.RestartConfirmOpen = false
		c.vm.Update.WaitForIdleRestart = false
		return true
	})
}

func (c *Controller) SkipAvailableUpdate() {
	c.update(func() bool {
		avail := c.vm.Update.Snapshot.Available
		if avail == nil || strings.TrimSpace(avail.Version) == "" {
			c.vm.Update.ModalOpen = false
			c.vm.Update.RestartConfirmOpen = false
			return true
		}
		ver := strings.TrimPrefix(strings.TrimSpace(avail.Version), "v")
		next := c.vm.Config.Clone()
		next.Update.SkippedVersion = ver
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		c.vm.Update.ModalOpen = false
		c.vm.Update.RestartConfirmOpen = false
		c.vm.Update.WaitForIdleRestart = false
		return true
	})
}

func (c *Controller) ClearSkippedUpdate() {
	c.update(func() bool {
		if c.vm.Config.Update.SkippedVersion == "" && c.vm.Update.Snapshot.SkippedVersion == "" {
			return false
		}
		next := c.vm.Config.Clone()
		next.Update.SkippedVersion = ""
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		return true
	})
}

func (c *Controller) SetUpdatePolicy(policy string) {
	normalized := strings.ToLower(strings.TrimSpace(policy))
	switch normalized {
	case config.UpdatePolicyNotify, config.UpdatePolicyAuto, config.UpdatePolicyManual:
	default:
		return
	}
	c.update(func() bool {
		if c.effectiveUpdatePolicyLocked() == normalized && c.vm.Config.Update.Policy == normalized {
			return false
		}
		next := c.vm.Config.Clone()
		next.Update.Policy = normalized
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		return true
	})
}

func (c *Controller) OpenUpdateReleasePage() {
	c.mu.Lock()
	backend := c.updateBackend
	targetURL := buildinfo.ReleasePageURL
	if c.vm.Update.Snapshot.Available != nil && strings.TrimSpace(c.vm.Update.Snapshot.Available.ReleasePageURL) != "" {
		targetURL = strings.TrimSpace(c.vm.Update.Snapshot.Available.ReleasePageURL)
	}
	c.mu.Unlock()
	if backend == nil {
		return
	}
	parsed, err := url.Parse(targetURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		c.change(func() {
			c.toastLocked(views.ToastError, "Invalid release page URL")
		})
		return
	}
	c.startLocked(func() {
		if err := backend.OpenURL(parsed.String()); err != nil {
			c.change(func() {
				c.setToastLocked(views.ToastMessage{
					Kind:   views.ToastError,
					Text:   "Failed to open release page",
					Detail: err.Error(),
				})
			})
		}
	})
}
