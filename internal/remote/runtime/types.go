// Package runtime provides a UI-agnostic multi-host runtime controller shared
// across Grove's GUI, TUI, CLI, and VS Code sidecar adapters.
package runtime

import (
	"context"
	"time"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/remote/peer"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

const defaultPeerStatusPollInterval = 2 * time.Second

// HostSnapshot is an immutable, UI-ready snapshot of a single host's state and repositories.
type HostSnapshot struct {
	Meta           app.HostMeta
	Config         config.HostConfig
	Status         app.HostStatus
	LastError      string
	RetryInSec     int
	VersionBehind  bool
	Repos          []model.RepoSummary
	ScanGen        uint64
	HealthStatus   map[string]model.HealthStatus
	RepoOperations map[string]model.RepoOperationKind
	IsLocal        bool
}

// IsDisabled reports whether this snapshot represents a configured remote host
// that has been explicitly disabled in config (kept in Settings, hidden from workspace views).
func (s HostSnapshot) IsDisabled() bool {
	return !s.IsLocal && s.Meta.RelayParentID == "" && s.Config.ID != "" && !s.Config.Enabled
}

// AskPassFunc handles reverse AskPass credential prompts causally bound to an active remote Git RPC.
type AskPassFunc func(ctx context.Context, hostID, hostName, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error)

// Callbacks decouples Manager notifications and interactive prompts from any UI framework.
// OnHostsChanged is delivered asynchronously in order with coalesced snapshots and may safely
// call Manager methods (including DisconnectHost and Close).
type Callbacks struct {
	OnHostsChanged      func(snapshots []HostSnapshot)
	OnRepoChanged       func(hostID, repoPath string)
	OnPeerServerChanged func(status server.PeerHostStatus)
	OnPersistAutoStart  func(hostID string)
	AskPass             AskPassFunc
	SSHConsent          ssh.ConsentPrompter
}

// Options configures a multi-host runtime Manager.
type Options struct {
	RemoteOnly             bool // Peer clients only, with an explicit auth directory.
	ClientKeys             peer.KeyStore
	Config                 *config.Config
	LocalServices          *app.Services
	LocalBus               *eventbus.Bus
	LocalWatcher           *workspace.RepoWatcher
	ClientVersion          string
	AuthStoreDir           string
	PeerStatusPollInterval time.Duration
	Callbacks              Callbacks
	BootstrapperFactory    func() *ssh.Bootstrapper
}
