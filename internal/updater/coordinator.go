package updater

import (
	"context"
	"strings"
	"sync"
	"time"
)

// Status represents the lifecycle state of an application updater.
type Status string

const (
	StatusIdle           Status = "idle"
	StatusChecking       Status = "checking"
	StatusAvailable      Status = "available"
	StatusDownloading    Status = "downloading"
	StatusReadyToRestart Status = "ready_to_restart"
	StatusReadyToInstall Status = "ready_to_install"
	StatusUpToDate       Status = "up_to_date"
	StatusReadOnly       Status = "read_only"
	StatusError          Status = "error"
)

// Default background update check cadence.
const (
	DefaultStartupDelay  = 5 * time.Second
	DefaultCheckInterval = 24 * time.Hour
)

// Snapshot is an immutable point-in-time view of updater state for UI surfaces.
type Snapshot struct {
	Status            Status           `json:"status"`
	CurrentVersion    string           `json:"current_version,omitempty"`
	Policy            string           `json:"policy,omitempty"`
	Available         *AvailableUpdate `json:"available,omitempty"`
	DownloadedBytes   int64            `json:"downloaded_bytes,omitempty"`
	TotalBytes        int64            `json:"total_bytes,omitempty"`
	LastChecked       time.Time        `json:"last_checked,omitempty"`
	LastError         string           `json:"last_error,omitempty"`
	SkippedVersion    string           `json:"skipped_version,omitempty"`
	DismissedVersion  string           `json:"dismissed_version,omitempty"`
	MeteredPaused     bool             `json:"metered_paused,omitempty"`
	ReadOnlyReason    string           `json:"read_only_reason,omitempty"`
	RolledBackVersion string           `json:"rolled_back_version,omitempty"`
	StagedPath        string           `json:"staged_path,omitempty"`
}

// Clone returns a copy of s with any AvailableUpdate deep-copied.
func (s Snapshot) Clone() Snapshot {
	s.Available = s.Available.Clone()
	return s
}

// ShouldNotify reports whether an available version should be surfaced to the user.
// Manual checks always surface a non-empty version even if it was skipped or
// dismissed; background checks suppress versions at or below the skipped or
// dismissed threshold so a rolled-back feed stays silent until a newer release.
func ShouldNotify(version, skipped, dismissed string, manual bool) bool {
	v := strings.TrimSpace(version)
	if v == "" {
		return false
	}
	if manual {
		return true
	}
	if s := strings.TrimSpace(skipped); s != "" && CompareSemver(v, s) <= 0 {
		return false
	}
	if d := strings.TrimSpace(dismissed); d != "" && CompareSemver(v, d) <= 0 {
		return false
	}
	return true
}

// ShouldAutoDownload reports whether a background check should automatically
// download an available update, and whether auto-download was paused because
// the active network connection is metered.
func ShouldAutoDownload(policy string, metered bool) (download bool, meteredPaused bool) {
	if strings.ToLower(strings.TrimSpace(policy)) != "auto" {
		return false, false
	}
	if metered {
		return false, true
	}
	return true, false
}

// NextCheckDelay returns the default delay before an automatic check:
// 5 seconds on startup, then every 24 hours.
func NextCheckDelay(isFirst bool) time.Duration {
	if isFirst {
		return DefaultStartupDelay
	}
	return DefaultCheckInterval
}

// Scheduler runs a context-bound background timer loop that invokes Check after
// StartupDelay and then every CheckInterval whenever Policy is not "manual".
type Scheduler struct {
	StartupDelay  time.Duration
	CheckInterval time.Duration
	Policy        func() string
	Check         func(ctx context.Context)

	mu      sync.Mutex
	running bool
	cancel  context.CancelFunc
	done    chan struct{}
}

// NextCheckDelay returns s's configured delay (falling back to package defaults).
func (s *Scheduler) NextCheckDelay(isFirst bool) time.Duration {
	if s != nil {
		if isFirst && s.StartupDelay > 0 {
			return s.StartupDelay
		}
		if !isFirst && s.CheckInterval > 0 {
			return s.CheckInterval
		}
	}
	return NextCheckDelay(isFirst)
}

// Start launches the periodic check loop bound to ctx. Calling Start while
// already running or with a nil Check callback is a no-op.
func (s *Scheduler) Start(ctx context.Context) {
	if s == nil || s.Check == nil {
		return
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.running = true
	s.cancel = cancel
	s.done = done
	s.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			s.mu.Lock()
			if s.done == done {
				s.running = false
				s.cancel = nil
			}
			s.mu.Unlock()
			close(done)
		}()

		first := true
		for {
			timer := time.NewTimer(s.NextCheckDelay(first))
			first = false
			select {
			case <-runCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			if !s.shouldRun() {
				continue
			}
			s.Check(runCtx)
			if runCtx.Err() != nil {
				return
			}
		}
	}()
}

// Stop cancels the running loop and waits for it to exit. Safe to call multiple times.
func (s *Scheduler) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.cancel
	done := s.done
	s.running = false
	s.cancel = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (s *Scheduler) shouldRun() bool {
	if s.Policy == nil {
		return true
	}
	return strings.ToLower(strings.TrimSpace(s.Policy())) != "manual"
}
