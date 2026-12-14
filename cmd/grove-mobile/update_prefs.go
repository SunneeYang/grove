package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"grove/internal/config"
)

type updatePrefs struct {
	Policy         string `json:"policy"`
	SkippedVersion string `json:"skipped_version,omitempty"`
}

func defaultUpdatePrefs() updatePrefs {
	return updatePrefs{Policy: config.UpdatePolicyNotify}
}

func normalizeUpdatePolicy(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case config.UpdatePolicyAuto:
		return config.UpdatePolicyAuto
	case config.UpdatePolicyManual:
		return config.UpdatePolicyManual
	default:
		return config.UpdatePolicyNotify
	}
}

func updatePrefsPath(dataDir string) string {
	return filepath.Join(dataDir, "update_prefs.json")
}

func loadUpdatePrefs(dataDir string) updatePrefs {
	prefs := defaultUpdatePrefs()
	if strings.TrimSpace(dataDir) == "" {
		return prefs
	}
	raw, err := os.ReadFile(updatePrefsPath(dataDir))
	if err != nil {
		return prefs
	}
	var loaded updatePrefs
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return prefs
	}
	prefs.Policy = normalizeUpdatePolicy(loaded.Policy)
	prefs.SkippedVersion = strings.TrimSpace(loaded.SkippedVersion)
	return prefs
}

func saveUpdatePrefs(dataDir string, prefs updatePrefs) error {
	if strings.TrimSpace(dataDir) == "" {
		return nil
	}
	prefs.Policy = normalizeUpdatePolicy(prefs.Policy)
	prefs.SkippedVersion = strings.TrimSpace(prefs.SkippedVersion)

	dst := updatePrefsPath(dataDir)
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(prefs)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".update_prefs-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	committed = true
	return nil
}
