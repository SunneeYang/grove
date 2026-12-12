package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"grove/internal/app"
)

type persistedLastRepo struct {
	HostID string `json:"host_id"`
	Path   string `json:"path"`
}

func lastRepoFilePath(dataDir string) string {
	return filepath.Join(dataDir, "grove", "last_repo.json")
}

// loadLastRepoKey reads the last opened plain RepoKey (HostID + Path only, zero secrets).
func loadLastRepoKey(dataDir string) app.RepoKey {
	if strings.TrimSpace(dataDir) == "" {
		return app.RepoKey{}
	}
	raw, err := os.ReadFile(lastRepoFilePath(dataDir))
	if err != nil {
		return app.RepoKey{}
	}
	var rec persistedLastRepo
	if err := json.Unmarshal(raw, &rec); err != nil {
		return app.RepoKey{}
	}
	rec.HostID = strings.TrimSpace(rec.HostID)
	rec.Path = strings.TrimSpace(rec.Path)
	if rec.HostID == "" || rec.Path == "" {
		return app.RepoKey{}
	}
	return app.RepoKey{HostID: rec.HostID, Path: rec.Path}
}

// saveLastRepoKey atomically writes ONLY HostID and Path to app-private storage.
func saveLastRepoKey(dataDir string, key app.RepoKey) error {
	if strings.TrimSpace(dataDir) == "" || key.HostID == "" || key.Path == "" {
		return nil
	}
	dst := lastRepoFilePath(dataDir)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(persistedLastRepo{HostID: key.HostID, Path: key.Path})
	if err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
