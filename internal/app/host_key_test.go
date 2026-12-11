package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/model"
)

func TestRepoKeyRoundTrip(t *testing.T) {
	cases := []RepoKey{
		{HostID: LocalHostID, Path: "/Users/dev/work/app"},
		{HostID: "win-1", Path: `C:\work\app`},
		{HostID: "linux-01", Path: "/home/dev/app"},
	}
	for _, want := range cases {
		encoded := want.String()
		if got := ParseRepoKey(encoded); got != want {
			t.Errorf("ParseRepoKey(%q) = %+v, want %+v", encoded, got, want)
		}
	}
	if k1, k2 := (RepoKey{HostID: LocalHostID, Path: "/work/app"}), (RepoKey{HostID: "win", Path: "/work/app"}); k1.String() == k2.String() {
		t.Fatal("identical paths on different hosts produced equal RepoKey strings")
	}
	if got := ParseRepoKey("/legacy/path"); got != (RepoKey{HostID: LocalHostID, Path: "/legacy/path"}) {
		t.Errorf("ParseRepoKey legacy = %+v", got)
	}
	if got := ParseRepoKey(""); got != (RepoKey{}) {
		t.Errorf("ParseRepoKey empty = %+v", got)
	}
}

func TestIsVersionBehind(t *testing.T) {
	cases := []struct {
		remote, local string
		want          bool
	}{
		{"0.4.9", "0.5.0", true},
		{"v0.4.10", "v0.5.0", true},
		{"0.5.0-rc.1", "0.5.0", true},
		{"0.5.0-alpha.1", "0.5.0-alpha.2", true},
		{"0.5.0-alpha.2", "0.5.0-alpha.10", true},
		{"0.5.0", "0.5.0", false},
		{"v0.5.1", "0.5.0", false},
		{"0.5.0", "0.5.0-rc.1", false},
		{"0.5.0+build.1", "0.5.0+build.2", false},
		{"dev", "0.5.0", false},
		{"0.5.0", "dev", false},
		{"", "0.5.0", false},
	}
	for _, tc := range cases {
		m := HostMeta{Version: tc.remote}
		if got := m.IsVersionBehind(tc.local); got != tc.want {
			t.Errorf("HostMeta{Version:%q}.IsVersionBehind(%q) = %v, want %v", tc.remote, tc.local, got, tc.want)
		}
		s := &HostSession{Meta: m}
		if got := s.IsVersionBehind(tc.local); got != tc.want {
			t.Errorf("HostSession.IsVersionBehind(%q) = %v, want %v", tc.local, got, tc.want)
		}
	}
	var nilSess *HostSession
	if nilSess.IsVersionBehind("0.5.0") {
		t.Fatal("nil HostSession.IsVersionBehind should be false")
	}
}

func TestHostManagerIsolationConcurrencyAndClose(t *testing.T) {
	hm := NewHostManager()
	var closedLocal, closedWin atomic.Int32
	localSvcs := &Services{CloseFunc: func() { closedLocal.Add(1) }}
	winSvcs := &Services{CloseFunc: func() { closedWin.Add(1) }}

	// Register remote before local: LocalHostID must still sort first.
	hm.Register(&HostSession{
		Meta:   HostMeta{ID: "win", Name: "Windows", Kind: HostKindPeer, PathSep: `\`},
		Status: HostConnecting,
		Services: winSvcs,
	})
	hm.Register(&HostSession{
		Meta:     HostMeta{ID: LocalHostID, Name: "This Mac", Kind: HostKindLocal, PathSep: "/"},
		Status:   HostOnline,
		Services: localSvcs,
	})

	if !hm.HasRemoteHosts() || hm.Len() != 2 {
		t.Fatalf("HasRemoteHosts=%v Len=%d", hm.HasRemoteHosts(), hm.Len())
	}
	if ids := hm.IDs(); !slices.Equal(ids, []string{LocalHostID, "win"}) {
		t.Fatalf("IDs = %v, want [local win]", ids)
	}
	if hm.Services("win") != winSvcs || hm.Services(LocalHostID) != localSvcs {
		t.Fatal("Services lookup mismatch")
	}

	// Independent status & repos updates do not cross hosts; returned clones are isolated.
	hm.SetStatus("win", HostError, "timeout")
	hm.SetRepos(LocalHostID, []model.RepoSummary{{Path: "/work/app", Name: "app"}})
	hm.SetRepos("win", []model.RepoSummary{{Path: `C:\work\app`, Name: "app"}})

	localSnap, ok := hm.Get(LocalHostID)
	if !ok || localSnap.Status != HostOnline || len(localSnap.Repos) != 1 {
		t.Fatalf("local snapshot = %+v, ok=%v", localSnap, ok)
	}
	localSnap.Repos[0].Name = "mutated"
	freshLocal, _ := hm.Get(LocalHostID)
	if freshLocal.Repos[0].Name != "app" {
		t.Fatal("Get snapshot aliased internal Repos slice")
	}

	winSnap, ok := hm.Get("win")
	if !ok || winSnap.Status != HostError || winSnap.LastError != "timeout" {
		t.Fatalf("win snapshot = %+v, ok=%v", winSnap, ok)
	}

	// Concurrent reads and updates must be race-free.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for range 50 {
				hm.SetStatus("win", HostReconnecting, "")
				hm.Update(LocalHostID, func(s *HostSession) {
					s.HealthStatus["/work/app"] = model.HealthOK
					s.RepoOperations["/work/app"] = model.OpNone
				})
				_ = hm.List()
				_, _ = hm.Get("win")
				_ = hm.Services(LocalHostID)
			}
			_ = i
		})
	}
	wg.Wait()

	// Remove detaches a single host.
	removed := hm.Remove("win")
	if removed == nil || removed.Meta.ID != "win" || hm.HasRemoteHosts() {
		t.Fatalf("Remove(win) = %+v, HasRemoteHosts=%v", removed, hm.HasRemoteHosts())
	}
	removed.Services.Close()
	if closedWin.Load() != 1 || closedLocal.Load() != 0 {
		t.Fatalf("closedWin=%d closedLocal=%d", closedWin.Load(), closedLocal.Load())
	}

	// CloseAll closes remaining sessions cleanly.
	hm.CloseAll()
	if hm.Len() != 0 || closedLocal.Load() != 1 {
		t.Fatalf("after CloseAll: len=%d closedLocal=%d", hm.Len(), closedLocal.Load())
	}
}

func TestWorkspaceCheckPathExists(t *testing.T) {
	svcs := NewServices(config.Default(), eventbus.New())
	defer svcs.Close()

	dir := t.TempDir()
	file := filepath.Join(dir, "exists.txt")
	if err := os.WriteFile(file, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	ok, err := svcs.Workspace.CheckPathExists(t.Context(), file)
	if err != nil || !ok {
		t.Fatalf("CheckPathExists(existing) = %v, %v; want true, nil", ok, err)
	}
	ok, err = svcs.Workspace.CheckPathExists(t.Context(), filepath.Join(dir, "missing"))
	if err != nil || ok {
		t.Fatalf("CheckPathExists(missing) = %v, %v; want false, nil", ok, err)
	}
	ok, err = svcs.Workspace.CheckPathExists(t.Context(), "")
	if err != nil || ok {
		t.Fatalf("CheckPathExists(empty) = %v, %v; want false, nil", ok, err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := svcs.Workspace.CheckPathExists(canceled, file); err == nil {
		t.Fatal("CheckPathExists(canceled) should return context error")
	}
}
