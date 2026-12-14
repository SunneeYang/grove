package updater

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestShouldNotify(t *testing.T) {
	cases := []struct {
		name      string
		version   string
		skipped   string
		dismissed string
		manual    bool
		want      bool
	}{
		{"empty_version_bg", "", "", "", false, false},
		{"empty_version_manual", "", "", "", true, false},
		{"new_version_bg", "0.8.0", "", "", false, true},
		{"skipped_suppressed_bg", "0.8.0", "0.8.0", "", false, false},
		{"skipped_v_prefix_bg", "v0.8.0", "0.8.0", "", false, false},
		{"below_skipped_suppressed_bg", "0.8.0", "0.9.0", "", false, false},
		{"above_skipped_surfaces_bg", "0.9.1", "0.9.0", "", false, true},
		{"dismissed_suppressed_bg", "0.8.0", "", "0.8.0", false, false},
		{"below_dismissed_suppressed_bg", "0.8.0", "", "0.9.0", false, false},
		{"above_dismissed_surfaces_bg", "0.9.1", "", "0.9.0", false, true},
		{"different_skipped_bg", "0.8.1", "0.8.0", "0.7.9", false, true},
		{"skipped_overridden_manual", "0.8.0", "0.8.0", "", true, true},
		{"below_skipped_overridden_manual", "0.8.0", "0.9.0", "", true, true},
		{"dismissed_overridden_manual", "0.8.0", "", "0.8.0", true, true},
		{"below_dismissed_overridden_manual", "0.8.0", "", "0.9.0", true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShouldNotify(tc.version, tc.skipped, tc.dismissed, tc.manual); got != tc.want {
				t.Fatalf("ShouldNotify(%q, %q, %q, %v) = %v, want %v",
					tc.version, tc.skipped, tc.dismissed, tc.manual, got, tc.want)
			}
		})
	}
}

func TestShouldAutoDownloadMeteredGuard(t *testing.T) {
	cases := []struct {
		policy        string
		metered       bool
		wantDownload  bool
		wantPaused    bool
	}{
		{"auto", false, true, false},
		{"AUTO", true, false, true},
		{"notify", false, false, false},
		{"notify", true, false, false},
		{"manual", false, false, false},
		{"manual", true, false, false},
	}
	for _, tc := range cases {
		dl, paused := ShouldAutoDownload(tc.policy, tc.metered)
		if dl != tc.wantDownload || paused != tc.wantPaused {
			t.Errorf("ShouldAutoDownload(%q, %v) = (%v, %v), want (%v, %v)",
				tc.policy, tc.metered, dl, paused, tc.wantDownload, tc.wantPaused)
		}
	}
}

func TestNextCheckDelay(t *testing.T) {
	if got := NextCheckDelay(true); got != 5*time.Second {
		t.Fatalf("NextCheckDelay(true) = %v, want 5s", got)
	}
	if got := NextCheckDelay(false); got != 24*time.Hour {
		t.Fatalf("NextCheckDelay(false) = %v, want 24h", got)
	}

	s := &Scheduler{StartupDelay: 10 * time.Millisecond, CheckInterval: 20 * time.Millisecond}
	if got := s.NextCheckDelay(true); got != 10*time.Millisecond {
		t.Fatalf("Scheduler.NextCheckDelay(true) = %v, want 10ms", got)
	}
	if got := s.NextCheckDelay(false); got != 20*time.Millisecond {
		t.Fatalf("Scheduler.NextCheckDelay(false) = %v, want 20ms", got)
	}

	for _, fallback := range []*Scheduler{nil, {}} {
		if got := fallback.NextCheckDelay(true); got != NextCheckDelay(true) {
			t.Fatalf("fallback Scheduler.NextCheckDelay(true) = %v, want %v", got, NextCheckDelay(true))
		}
		if got := fallback.NextCheckDelay(false); got != NextCheckDelay(false) {
			t.Fatalf("fallback Scheduler.NextCheckDelay(false) = %v, want %v", got, NextCheckDelay(false))
		}
	}
}

func TestSchedulerLifecycleAndPolicy(t *testing.T) {
	var policy atomic.Value
	policy.Store("manual")

	var checks atomic.Int32
	checked := make(chan struct{}, 8)

	s := &Scheduler{
		StartupDelay:  5 * time.Millisecond,
		CheckInterval: 5 * time.Millisecond,
		Policy: func() string {
			return policy.Load().(string)
		},
		Check: func(ctx context.Context) {
			checks.Add(1)
			select {
			case checked <- struct{}{}:
			default:
			}
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s.Start(ctx)
	s.Start(ctx) // idempotent while running

	// Manual policy suppresses background checks.
	time.Sleep(25 * time.Millisecond)
	if got := checks.Load(); got != 0 {
		t.Fatalf("manual policy ran %d checks, want 0", got)
	}

	// Switching to notify resumes checks on next tick.
	policy.Store("notify")
	select {
	case <-checked:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for scheduled check after switching to notify")
	}

	// Stop halts the loop cleanly and is idempotent.
	s.Stop()
	s.Stop()
	afterStop := checks.Load()
	time.Sleep(25 * time.Millisecond)
	if got := checks.Load(); got != afterStop {
		t.Fatalf("checks continued after Stop(): got %d, want %d", got, afterStop)
	}

	// Parent context cancellation stops a restarted scheduler cleanly.
	ctx2, cancel2 := context.WithCancel(context.Background())
	s.Start(ctx2)
	cancel2()
	s.Stop()
}

func TestSnapshotCloneIsolation(t *testing.T) {
	snap := Snapshot{
		Status: StatusAvailable,
		Available: &AvailableUpdate{
			Version: "0.8.0",
			Manifest: Manifest{
				Version:   "0.8.0",
				Changelog: ReleaseHistory{{Version: "0.7.1", Notes: "Fix"}},
			},
		},
	}
	clone := snap.Clone()
	clone.Available.Version = "9.9.9"
	clone.Available.Manifest.Changelog[0].Notes = "Mutated"

	if snap.Available.Version != "0.8.0" || snap.Available.Manifest.Changelog[0].Notes != "Fix" {
		t.Fatalf("Clone aliased original Snapshot: %+v", snap.Available)
	}
}
