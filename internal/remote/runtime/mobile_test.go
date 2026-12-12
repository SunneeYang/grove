package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/remote/ssh"
)

func TestRemoteOnlyIsolation(t *testing.T) {
	cfg := config.Default()
	cfg.RemoteServer.Enabled = true
	sshHost := config.HostConfig{ID: "linux", Kind: config.HostKindSSH, SSHTarget: "fake", Enabled: true}
	cfg.Hosts = []config.HostConfig{sshHost, {ID: app.LocalHostID, Kind: config.HostKindPeer, Enabled: true}}
	dir := filepath.Join(t.TempDir(), "auth")
	m := NewManager(Options{Config: cfg, RemoteOnly: true, AuthStoreDir: dir, LocalServices: &app.Services{}, LocalBus: eventbus.New(), BootstrapperFactory: func() *ssh.Bootstrapper { panic("SSH started") }})
	defer m.Close()
	m.Start(t.Context())
	m.SyncConfig(cfg)
	m.SetLocalServices(&app.Services{}, cfg)
	if len(m.Snapshots()) != 0 || m.HasRemoteHosts() || m.PeerServerStatus().Running {
		t.Fatal("unexpected host")
	}
	for _, id := range []string{"", app.LocalHostID, "linux", "unknown"} {
		if m.ServicesForHost(id) != nil || m.BusForHost(id) != nil || m.HostMeta(id).ID != "" {
			t.Fatalf("local fallback for %q", id)
		}
	}
	if _, err := m.SetPeerServerEnabled(true, 0, []string{"127.0.0.1:0"}); err == nil {
		t.Fatal("started server")
	}
	if _, err := m.ReconfigurePeerServer(0, nil); err == nil {
		t.Fatal("reconfigured server")
	}
	if _, _, err := m.ProbeSSH(t.Context(), sshHost); err == nil {
		t.Fatal("SSH probed")
	}
	if _, _, _, err := m.ConnectOneShot(t.Context(), sshHost); err == nil {
		t.Fatal("CLI escape")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("created local auth store")
	}
}

func TestConcurrentRemoteOnlyLifecycle(t *testing.T) {
	cfg := config.Default()
	cfg.Hosts = []config.HostConfig{{ID: "test", Kind: config.HostKindPeer, Enabled: true, Address: "127.0.0.1:0", CertFingerprint: "sha256:" + strings.Repeat("00", 32)}}
	m := NewManager(Options{Config: cfg, RemoteOnly: true, AuthStoreDir: t.TempDir()})
	m.Pause()
	m.Start(t.Context())
	m.SyncConfig(cfg)
	m.ReconnectHost("test")
	if len(m.hostRuntimes) != 0 {
		t.Fatal("connected while paused")
	}
	m.ResumeNow()
	m.mu.RLock()
	running := m.hostRuntimes["test"] != nil
	m.mu.RUnlock()
	if !running {
		t.Fatal("no immediate resume")
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			for range 5 {
				m.Pause()
				m.SyncConfig(cfg)
				m.ResumeNow()
				m.Snapshots()
				m.ReconnectHost("test")
			}
			m.Close()
		})
	}
	wg.Wait()
	m.ResumeNow()
	if len(m.hostRuntimes) != 0 || len(m.Snapshots()) != 0 {
		t.Fatal("resurrected after close")
	}
}
