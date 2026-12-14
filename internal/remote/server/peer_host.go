package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/workspace"
	"grove/internal/remote/peer"
)

// PeerHostConfig configures a reusable PeerHost controller that can be embedded
// in both `grove remote-serve --listen` and `cmd/grove-gui` Settings -> Remote.
type PeerHostConfig struct {
	Config          *config.Config
	Store           *peer.Store
	Services        *app.Services
	Bus             *eventbus.Bus
	Watcher         *workspace.RepoWatcher
	ServerName      string
	Version         string
	MaxConns        int
	FallbackAskPass gitexec.AskPassHandler
	RelayProvider   RelayProvider
}

// PeerHostStatus summarizes the live state of a PeerHost.
type PeerHostStatus struct {
	Running        bool
	ServerFP       string
	BindStatuses   []peer.BindStatus
	ActiveClients  []peer.ActiveClient
	TrustedClients []peer.TrustedClient
	Pairing        peer.PairingWindowState
}

// PeerHost combines peer.Server (mTLS 1.3 + pairing) + server.Handler + live app.Services + RepoWatcher.
type PeerHost struct {
	store       *peer.Store
	handler     *Handler
	watcher     *workspace.RepoWatcher
	ownsWatcher bool
	serverName  string
	maxConns    int
	serverFP    string

	mu      sync.Mutex
	server  *peer.Server
	running bool
}

// NewPeerHost initializes a PeerHost controller without opening network listeners yet.
func NewPeerHost(cfg PeerHostConfig) (*PeerHost, error) {
	store := cfg.Store
	if store == nil {
		var err error
		store, err = peer.OpenStore("")
		if err != nil {
			return nil, fmt.Errorf("open peer auth store: %w", err)
		}
	}
	serverFP, err := store.ServerFingerprint()
	if err != nil {
		return nil, fmt.Errorf("load server fingerprint: %w", err)
	}

	maxConns := cfg.MaxConns
	if maxConns <= 0 {
		maxConns = peer.DefaultMaxConns
	}
	maxRelaySessions := 0
	if cfg.RelayProvider != nil {
		// Reserve capacity for direct Peer sessions and pairing invites so relay connections cannot starve them.
		reserved := min(8, maxConns/2)
		maxRelaySessions = max(1, maxConns-reserved)
	}

	h, err := NewHandler(Config{
		AppConfig:        cfg.Config,
		Services:         cfg.Services,
		Bus:              cfg.Bus,
		Watcher:          cfg.Watcher,
		LockedRoots:      true,
		ServerName:       cfg.ServerName,
		Version:          cfg.Version,
		DaemonManaged:    "self",
		FallbackAskPass:  cfg.FallbackAskPass,
		RelayProvider:    cfg.RelayProvider,
		MaxRelaySessions: maxRelaySessions,
	})
	if err != nil {
		return nil, err
	}

	p := &PeerHost{
		store:      store,
		handler:    h,
		watcher:    cfg.Watcher,
		serverName: cfg.ServerName,
		maxConns:   cfg.MaxConns,
		serverFP:   serverFP,
	}

	if p.watcher == nil {
		if w, err := workspace.NewRepoWatcher(300*time.Millisecond, h.NotifyWatcherChange); err == nil && w != nil {
			p.watcher = w
			p.ownsWatcher = true
			h.SetWatcher(w)
		}
	}

	return p, nil
}

// Handler returns the underlying RPC Handler.
func (p *PeerHost) Handler() *Handler {
	return p.handler
}

// Store returns the underlying mTLS certificate & trusted-client store.
func (p *PeerHost) Store() *peer.Store {
	return p.store
}

// UpdateRoots updates the allowed roots enforced on incoming Peer RPC sessions.
func (p *PeerHost) UpdateRoots(roots []string) error {
	return p.handler.UpdateRoots(roots)
}

// Start binds listeners on addrs (using defaultPort when an entry omits a port) and begins serving mTLS RPC.
func (p *PeerHost) Start(addrs []string, defaultPort int) ([]peer.BindStatus, error) {
	p.mu.Lock()
	if p.server == nil {
		srv, err := peer.NewServer(peer.ServerConfig{
			Store:      p.store,
			ServerName: p.serverName,
			MaxConns:   p.maxConns,
			OnConn: func(ctx context.Context, conn net.Conn, _ peer.TrustedClient) {
				_ = p.handler.ServeConn(ctx, conn)
			},
		})
		if err != nil {
			p.mu.Unlock()
			return nil, err
		}
		p.server = srv
	}
	srv := p.server
	p.mu.Unlock()

	statuses, err := srv.Start(addrs, defaultPort)
	p.mu.Lock()
	p.running = err == nil
	p.mu.Unlock()
	return statuses, err
}

// Reconfigure updates listening addresses on a running PeerHost (or starts it if stopped).
func (p *PeerHost) Reconfigure(addrs []string, defaultPort int) ([]peer.BindStatus, error) {
	p.mu.Lock()
	srv := p.server
	p.mu.Unlock()
	if srv == nil {
		return p.Start(addrs, defaultPort)
	}
	statuses, err := srv.Reconfigure(addrs, defaultPort)
	p.mu.Lock()
	p.running = err == nil
	p.mu.Unlock()
	return statuses, err
}

// Stop closes all listeners and active client connections while keeping the PeerHost restartable.
func (p *PeerHost) Stop() error {
	p.mu.Lock()
	srv := p.server
	p.server = nil
	p.running = false
	p.mu.Unlock()

	if srv != nil {
		return srv.Stop()
	}
	return nil
}

// Close permanently shuts down listeners, active sessions, and any PeerHost-owned services and watcher.
func (p *PeerHost) Close() error {
	stopErr := p.Stop()
	if p.ownsWatcher && p.watcher != nil {
		p.watcher.Close()
	}
	return errors.Join(stopErr, p.handler.Close())
}

// Status returns a snapshot of the PeerHost's listeners, pairing state, and trusted/active clients.
func (p *PeerHost) Status() PeerHostStatus {
	p.mu.Lock()
	srv := p.server
	running := p.running
	p.mu.Unlock()

	st := PeerHostStatus{
		Running:        running,
		ServerFP:       p.serverFP,
		TrustedClients: p.store.ListTrusted(),
	}
	if srv != nil {
		st.BindStatuses = srv.BindStatuses()
		st.ActiveClients = srv.ActiveClients()
		st.Pairing = srv.PairingWindow().State()
	}
	return st
}

// OpenPairingWindow opens a single-use pairing window for addr with the given ttl (defaults to 120s).
func (p *PeerHost) OpenPairingWindow(addr string, ttl time.Duration) (peer.PairingWindowState, error) {
	p.mu.Lock()
	srv := p.server
	p.mu.Unlock()
	if srv == nil {
		return peer.PairingWindowState{}, errors.New("peer host is not running")
	}
	return srv.PairingWindow().Open(addr, ttl)
}

// CancelPairingWindow immediately closes and wipes any active pairing window.
func (p *PeerHost) CancelPairingWindow() {
	p.mu.Lock()
	srv := p.server
	p.mu.Unlock()
	if srv != nil {
		srv.PairingWindow().Cancel()
	}
}

// TrustedClients returns all paired trusted clients from the store.
func (p *PeerHost) TrustedClients() []peer.TrustedClient {
	return p.store.ListTrusted()
}

// ActiveClients returns currently connected live client sessions.
func (p *PeerHost) ActiveClients() []peer.ActiveClient {
	p.mu.Lock()
	srv := p.server
	p.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.ActiveClients()
}

// RevokeClient removes fp from the trust store and immediately disconnects any live sessions for fp.
func (p *PeerHost) RevokeClient(fp string) error {
	p.mu.Lock()
	srv := p.server
	p.mu.Unlock()
	if srv != nil {
		return srv.RevokeClient(fp)
	}
	return p.store.Revoke(fp)
}
