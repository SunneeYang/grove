package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"grove/internal/config"
)

func TestUpdatePrefsDefaultsAndCorruptFile(t *testing.T) {
	dir := t.TempDir()
	got := loadUpdatePrefs(dir)
	if got.Policy != config.UpdatePolicyNotify || got.SkippedVersion != "" {
		t.Fatalf("missing file prefs = %+v, want default notify", got)
	}

	if err := os.WriteFile(filepath.Join(dir, "update_prefs.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	got = loadUpdatePrefs(dir)
	if got.Policy != config.UpdatePolicyNotify || got.SkippedVersion != "" {
		t.Fatalf("corrupt file prefs = %+v, want default notify", got)
	}
}

func TestUpdatePrefsRoundTripAndNormalization(t *testing.T) {
	dir := t.TempDir()
	if err := saveUpdatePrefs(dir, updatePrefs{
		Policy:         "  AUTO ",
		SkippedVersion: "  0.8.1  ",
	}); err != nil {
		t.Fatalf("saveUpdatePrefs: %v", err)
	}

	path := filepath.Join(dir, "update_prefs.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 0600", info.Mode().Perm())
	}

	got := loadUpdatePrefs(dir)
	if got.Policy != config.UpdatePolicyAuto || got.SkippedVersion != "0.8.1" {
		t.Fatalf("loaded = %+v, want auto / 0.8.1", got)
	}

	// Invalid policy normalizes back to notify.
	if err := saveUpdatePrefs(dir, updatePrefs{Policy: "whenever", SkippedVersion: ""}); err != nil {
		t.Fatalf("saveUpdatePrefs invalid: %v", err)
	}
	got = loadUpdatePrefs(dir)
	if got.Policy != config.UpdatePolicyNotify {
		t.Fatalf("invalid policy normalized to %q, want %q", got.Policy, config.UpdatePolicyNotify)
	}
}
