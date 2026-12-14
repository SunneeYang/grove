package main

import (
	"os"
	"strings"
	"testing"

	"grove/internal/app"
)

func TestLastRepoKeyPersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()

	// Missing file returns zero RepoKey safely.
	if got := loadLastRepoKey(dir); got != (app.RepoKey{}) {
		t.Fatalf("empty dir loadLastRepoKey = %+v, want zero", got)
	}

	want := app.RepoKey{HostID: "lin-1", Path: "/srv/grove"}
	if err := saveLastRepoKey(dir, want); err != nil {
		t.Fatalf("saveLastRepoKey: %v", err)
	}
	if got := loadLastRepoKey(dir); got != want {
		t.Fatalf("loadLastRepoKey = %+v, want %+v", got, want)
	}

	// Verify file contains ONLY plain host_id & path (zero secrets/targets) with 0600 permissions.
	info, err := os.Stat(lastRepoFilePath(dir))
	if err != nil {
		t.Fatalf("stat last_repo.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("last_repo.json perm = %o, want 0600", perm)
	}
	raw, err := os.ReadFile(lastRepoFilePath(dir))
	if err != nil {
		t.Fatalf("read last_repo.json: %v", err)
	}
	if !strings.Contains(string(raw), `"host_id":"lin-1"`) || !strings.Contains(string(raw), `"path":"/srv/grove"`) {
		t.Fatalf("unexpected persisted payload: %s", string(raw))
	}

	// Trailing space in a valid POSIX repo path must be preserved verbatim.
	spaceKey := app.RepoKey{HostID: "relay:mac-1:dev", Path: "/srv/repo "}
	if err := saveLastRepoKey(dir, spaceKey); err != nil {
		t.Fatalf("saveLastRepoKey(trailing space): %v", err)
	}
	if got := loadLastRepoKey(dir); got != spaceKey {
		t.Fatalf("loadLastRepoKey(trailing space) = %+v, want %+v", got, spaceKey)
	}
}
