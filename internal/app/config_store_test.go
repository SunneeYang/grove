package app

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"grove/internal/config"
)

func TestConfigSaverSaveNowAndLoad(t *testing.T) {
	saver := NewConfigSaver()
	path := filepath.Join(t.TempDir(), "nested", "config.toml")

	cfg := config.Default()
	cfg.MaxScanDepth = 7
	cfg.External.Editor = "Zed"

	if err := saver.SaveNow(path, cfg); err != nil {
		t.Fatalf("SaveNow: %v", err)
	}

	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loaded.MaxScanDepth != 7 || loaded.External.Editor != "Zed" {
		t.Fatalf("loaded config mismatch: depth=%d editor=%q", loaded.MaxScanDepth, loaded.External.Editor)
	}
}

func TestConfigSaverSkipsStaleRevisions(t *testing.T) {
	saver := NewConfigSaver()
	path := filepath.Join(t.TempDir(), "config.toml")

	r1 := saver.NextRevision()
	r2 := saver.NextRevision()
	if r2 <= r1 {
		t.Fatalf("revisions not monotonic: r1=%d r2=%d", r1, r2)
	}

	newer := config.Default()
	newer.MaxScanDepth = 9
	if err := saver.Save(r2, path, newer); err != nil {
		t.Fatalf("Save(r2): %v", err)
	}

	// Out-of-order older revision must be skipped without overwriting disk.
	stale := config.Default()
	stale.MaxScanDepth = 2
	if err := saver.Save(r1, path, stale); err != nil {
		t.Fatalf("Save(r1): %v", err)
	}

	// Duplicate save of same revision must also be skipped.
	dup := config.Default()
	dup.MaxScanDepth = 3
	if err := saver.Save(r2, path, dup); err != nil {
		t.Fatalf("Save(r2 dup): %v", err)
	}

	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loaded.MaxScanDepth != 9 {
		t.Fatalf("MaxScanDepth = %d, want 9 (stale write overwrote newer revision)", loaded.MaxScanDepth)
	}
}

func TestConfigSaverEmptyPathNoOpAdvancesRevision(t *testing.T) {
	saver := NewConfigSaver()
	path := filepath.Join(t.TempDir(), "config.toml")

	r1 := saver.NextRevision()
	r2 := saver.NextRevision()

	cfg := config.Default()
	if err := saver.Save(r2, "", cfg); err != nil {
		t.Fatalf("Save empty path: %v", err)
	}
	// Older revision r1 must now be treated as stale even with a real path.
	if err := saver.Save(r1, path, cfg); err != nil {
		t.Fatalf("Save stale r1 after empty path: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale r1 unexpectedly created file (stat err=%v)", err)
	}
	cfg3 := config.Default()
	cfg3.MaxScanDepth = 11
	if err := saver.SaveNow(path, cfg3); err != nil {
		t.Fatalf("SaveNow r3: %v", err)
	}
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load r3: %v", err)
	}
	if loaded.MaxScanDepth != 11 {
		t.Fatalf("MaxScanDepth = %d, want 11", loaded.MaxScanDepth)
	}
}

func TestConfigSaverFailedSaveDoesNotAdvanceRevision(t *testing.T) {
	saver := NewConfigSaver()
	path := filepath.Join(t.TempDir(), "config.toml")

	r1 := saver.NextRevision()
	bad := config.Default()
	bad.ScanConcurrency = 0 // invalid
	if err := saver.Save(r1, path, bad); err == nil {
		t.Fatal("Save invalid config unexpectedly succeeded")
	}

	good := config.Default()
	good.MaxScanDepth = 6
	if err := saver.Save(r1, path, good); err != nil {
		t.Fatalf("retry Save(r1) after failed save: %v", err)
	}
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.MaxScanDepth != 6 {
		t.Fatalf("MaxScanDepth = %d, want 6", loaded.MaxScanDepth)
	}
}

func TestConfigSaverConcurrentSavesKeepLatest(t *testing.T) {
	saver := NewConfigSaver()
	path := filepath.Join(t.TempDir(), "config.toml")

	const total = 24
	type job struct {
		rev uint64
		cfg *config.Config
	}
	jobs := make([]job, total)
	for i := range total {
		c := config.Default()
		c.MaxScanDepth = i + 1
		jobs[i] = job{rev: saver.NextRevision(), cfg: c}
	}

	var wg sync.WaitGroup
	// Launch in reverse order simultaneously to stress out-of-order scheduling.
	start := make(chan struct{})
	for i := total - 1; i >= 0; i-- {
		j := jobs[i]
		wg.Go(func() {
			<-start
			if err := saver.Save(j.rev, path, j.cfg); err != nil {
				t.Errorf("Save(rev=%d): %v", j.rev, err)
			}
		})
	}
	close(start)
	wg.Wait()

	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loaded.MaxScanDepth != total {
		t.Fatalf("final MaxScanDepth = %d, want %d (latest revision)", loaded.MaxScanDepth, total)
	}
}
