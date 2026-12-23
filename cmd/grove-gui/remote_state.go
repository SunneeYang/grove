package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/config"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	remoteruntime "grove/internal/remote/runtime"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

type sshConsentWaiter struct {
	id uint64
	ch chan views.SSHConsentResponse
}

func (c *Controller) selectedHostIDLocked() string {
	return cmp.Or(c.vm.SelectedHostID, app.LocalHostID)
}

func (c *Controller) servicesForHost(hostID string) *app.Services {
	if c.remoteMgr != nil {
		return c.remoteMgr.ServicesForHost(hostID)
	}
	if hostID == "" || hostID == app.LocalHostID {
		return c.services.Load()
	}
	return nil
}

func (c *Controller) activeServicesLocked() *app.Services {
	return c.servicesForHost(c.selectedHostIDLocked())
}

func (c *Controller) hostMetaLocked(hostID string) app.HostMeta {
	if c.remoteMgr != nil {
		return c.remoteMgr.HostMeta(hostID)
	}
	return app.HostMeta{ID: app.LocalHostID, Name: remoteruntime.LocalHostDisplayName(), Kind: app.HostKindLocal, OS: runtime.GOOS, Arch: runtime.GOARCH, PathSep: string(filepath.Separator)}
}

func (c *Controller) hostPathSepLocked(hostID string) string {
	if c.remoteMgr != nil {
		return c.remoteMgr.HostPathSep(hostID)
	}
	return string(filepath.Separator)
}

func (c *Controller) hostConfigLocked(hostID string) (config.HostConfig, bool) {
	if c.vm.Config != nil {
		for _, hc := range c.vm.Config.Hosts {
			if hc.ID == hostID {
				hc.Roots = slices.Clone(hc.Roots)
				hc.HiddenRepos = slices.Clone(hc.HiddenRepos)
				hc.HiddenDirs = slices.Clone(hc.HiddenDirs)
				hc.PinnedRepos = slices.Clone(hc.PinnedRepos)
				hc.CollapsedGroups = slices.Clone(hc.CollapsedGroups)
				return hc, true
			}
		}
	}
	if c.remoteMgr != nil {
		return c.remoteMgr.HostConfig(hostID)
	}
	return config.HostConfig{}, false
}

func (c *Controller) initMultiHostLocked(cfg *config.Config, localSvcs *app.Services, remoteOpts ...func(*remoteruntime.Options)) {
	c.sshConsentSem = make(chan struct{}, 1)
	c.lastSnapRepoOps = make(map[string]map[string]model.RepoOperationKind)
	c.vm.SelectedHostID = app.LocalHostID
	if c.vm.CollapsedHosts == nil {
		c.vm.CollapsedHosts = make(map[string]bool)
	}
	c.vm.RemoteServer = views.RemoteServerState{
		Supported:     runtime.GOOS == "darwin" || runtime.GOOS == "windows",
		RelaySSHHosts: cfg.RemoteServer.RelaySSHHosts,
		Port:          cmp.Or(cfg.RemoteServer.Port, config.DefaultRemoteServerPort),
		ListenAddrs:   slices.Clone(cfg.RemoteServer.ListenAddrs),
	}

	opts := remoteruntime.Options{
		Config:        cfg,
		LocalServices: localSvcs,
		LocalBus:      c.bus,
		ClientVersion: server.DefaultVersion,
		Callbacks: remoteruntime.Callbacks{
			OnHostsChanged:      c.onHostsChanged,
			OnRepoChanged:       c.onRemoteRepoChanged,
			OnPeerServerChanged: c.onPeerServerChanged,
			OnPersistAutoStart:  c.persistSSHAutoStart,
			AskPass:             c.handleRemoteAskPass,
			SSHConsent:          &guiSSHConsentPrompter{c: c},
		},
	}
	for _, fn := range remoteOpts {
		if fn != nil {
			fn(&opts)
		}
	}
	c.remoteMgr = remoteruntime.NewManager(opts)
	c.hostSnapshots = c.remoteMgr.Snapshots()
	c.recomputeSidebarMetaLocked()
	c.vm.Hosts = c.buildHostSectionsLocked()

	c.startLocked(func() {
		c.remoteMgr.Start(c.ctx)
	})
}

func (c *Controller) closeRemoteLocked() {
	c.stopPairingTickerLocked()
	c.closeSSHConsentLocked()
}

// syncLocalHostStateLocked coalesces local repo, health, and operation updates to remoteruntime.Manager
// outside c.mu so synchronous OnHostsChanged callbacks never re-enter c.mu.
func (c *Controller) syncLocalHostStateLocked(reposDirty, healthDirty, opsDirty bool) {
	if c.remoteMgr == nil || c.ctx.Err() != nil {
		return
	}
	c.localSyncRepos = c.localSyncRepos || reposDirty
	c.localSyncHealth = c.localSyncHealth || healthDirty
	c.localSyncOps = c.localSyncOps || opsDirty
	if c.localSyncRunning {
		return
	}
	c.localSyncRunning = true
	c.startLocked(func() {
		for {
			c.mu.Lock()
			if c.ctx.Err() != nil || (!c.localSyncRepos && !c.localSyncHealth && !c.localSyncOps) {
				c.localSyncRunning = false
				c.mu.Unlock()
				return
			}
			doRepos, doHealth, doOps := c.localSyncRepos, c.localSyncHealth, c.localSyncOps
			c.localSyncRepos, c.localSyncHealth, c.localSyncOps = false, false, false

			var (
				repos  []model.RepoSummary
				health map[string]model.HealthStatus
				ops    map[string]model.RepoOperationKind
			)
			if doRepos {
				repos = slices.Clone(c.repos)
			}
			if doHealth {
				health = make(map[string]model.HealthStatus)
				for k, v := range c.healthStatus {
					if rk := app.ParseRepoKey(k); rk.HostID == app.LocalHostID {
						health[rk.Path] = v
					}
				}
			}
			if doOps {
				ops = make(map[string]model.RepoOperationKind)
				for k, v := range c.vm.RepoOperations {
					if rk := app.ParseRepoKey(k); rk.HostID == app.LocalHostID && v != model.OpNone {
						ops[rk.Path] = v
					}
				}
			}
			rm := c.remoteMgr
			c.mu.Unlock()

			if doRepos {
				rm.SetLocalRepos(repos)
			}
			if doHealth {
				rm.SetLocalHealth(health)
			}
			if doOps {
				rm.SetLocalOperations(ops)
			}
		}
	})
}

// ── Manager Callbacks ────────────────────────────────────────────────────────

func (c *Controller) onHostsChanged(snapshots []remoteruntime.HostSnapshot) {
	c.update(func() bool {
		c.applyHostSnapshotsLocked(snapshots)
		return true
	})
}

func (c *Controller) onRemoteRepoChanged(hostID, repoPath string) {
	c.update(func() bool {
		c.refreshHostRepoSilentlyLocked(hostID, repoPath, false)
		return false
	})
}

func (c *Controller) onPeerServerChanged(st server.PeerHostStatus) {
	c.update(func() bool {
		c.applyPeerHostStatusLocked(st)
		return true
	})
}

func (c *Controller) persistSSHAutoStart(hostID string) {
	c.update(func() bool {
		next := c.vm.Config.Clone()
		for i := range next.Hosts {
			if next.Hosts[i].ID == hostID {
				if next.Hosts[i].AllowAutoStart {
					return false
				}
				next.Hosts[i].AllowAutoStart = true
				c.publishConfigLocked(&next)
				c.queueConfigSaveLocked()
				return true
			}
		}
		return false
	})
}

func (c *Controller) handleRemoteAskPass(ctx context.Context, hostID, hostName, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
	if hostID == "" || hostID == app.LocalHostID {
		return c.handleAskPassWithContext(ctx, "", hostAction, req)
	}
	return c.handleAskPassWithContext(ctx, cmp.Or(hostName, hostID), hostAction, req)
}

// ── Embedded PeerHost UI Adapters ────────────────────────────────────────────

func (c *Controller) refreshRemoteSettingsLocked() {
	c.rescanRemoteInterfacesLocked()
	if c.remoteMgr == nil {
		return
	}
	c.startLocked(func() {
		st := c.remoteMgr.PeerServerStatus()
		c.update(func() bool {
			c.applyPeerHostStatusLocked(st)
			return true
		})
	})
}

func (c *Controller) rescanRemoteInterfaces() {
	c.update(func() bool {
		c.rescanRemoteInterfacesLocked()
		return false
	})
}

func (c *Controller) rescanRemoteInterfacesLocked() {
	if c.remoteMgr == nil {
		return
	}
	c.startLocked(func() {
		ifaces, err := c.remoteMgr.RescanInterfaces()
		c.update(func() bool {
			if err != nil {
				c.vm.RemoteServer.LastError = err.Error()
				return true
			}
			c.vm.RemoteServer.Interfaces = ifaces
			return true
		})
	})
}

func (c *Controller) applyPeerHostStatusLocked(st server.PeerHostStatus) {
	rs := &c.vm.RemoteServer
	rs.Running = st.Running
	if st.ServerFP != "" {
		rs.ServerFP = st.ServerFP
	}
	rs.BindStatuses = slices.Clone(st.BindStatuses)
	rs.ActiveClients = slices.Clone(st.ActiveClients)
	rs.TrustedClients = slices.Clone(st.TrustedClients)
	totalConns := 0
	for _, ac := range st.ActiveClients {
		totalConns += max(1, ac.ConnCount)
	}
	rs.ActiveClientCount = totalConns
	rs.Pairing = st.Pairing
	if st.Pairing.Active {
		rs.PairingRemaining = max(0, int(time.Until(st.Pairing.ExpiresAt).Seconds()))
		if c.pairingStop == nil {
			c.startPairingTickerLocked()
		}
	} else {
		rs.PairingRemaining = 0
		c.stopPairingTickerLocked()
	}
}

func (c *Controller) startPairingTickerLocked() {
	c.stopPairingTickerLocked()
	tickCtx, cancel := context.WithCancel(c.ctx)
	c.pairingStop = cancel
	c.startLocked(func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-tickCtx.Done():
				return
			case <-ticker.C:
				var expired bool
				c.update(func() bool {
					if !c.vm.RemoteServer.Pairing.Active {
						c.stopPairingTickerLocked()
						return false
					}
					rem := int(time.Until(c.vm.RemoteServer.Pairing.ExpiresAt).Seconds())
					if rem <= 0 {
						c.vm.RemoteServer.PairingRemaining = 0
						c.stopPairingTickerLocked()
						expired = true
						return true
					}
					c.vm.RemoteServer.PairingRemaining = rem
					return true
				})
				if expired {
					if c.remoteMgr != nil {
						st := c.remoteMgr.PeerServerStatus()
						c.update(func() bool {
							c.applyPeerHostStatusLocked(st)
							return true
						})
					}
					return
				}
			}
		}
	})
}

func (c *Controller) stopPairingTickerLocked() {
	if c.pairingStop != nil {
		c.pairingStop()
		c.pairingStop = nil
	}
}

func (c *Controller) toggleRemoteServer(enabled bool) {
	if c.remoteMgr == nil {
		return
	}
	c.update(func() bool {
		if c.vm.RemoteServer.Busy {
			return false
		}
		next := c.vm.Config.Clone()
		next.RemoteServer.Enabled = enabled
		if next.RemoteServer.Port == 0 {
			next.RemoteServer.Port = config.DefaultRemoteServerPort
		}
		if enabled && len(next.RemoteServer.ListenAddrs) == 0 && len(c.vm.RemoteServer.Interfaces) > 0 {
			next.RemoteServer.ListenAddrs = []string{c.vm.RemoteServer.Interfaces[0].IP}
		}
		addrs := slices.Clone(next.RemoteServer.ListenAddrs)
		port := next.RemoteServer.Port
		c.vm.RemoteServer.Busy = true
		c.vm.RemoteServer.LastError = ""
		c.vm.RemoteServer.Port = port
		c.vm.RemoteServer.ListenAddrs = slices.Clone(addrs)
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		c.startLocked(func() {
			st, err := c.remoteMgr.SetPeerServerEnabled(enabled, port, addrs)
			c.update(func() bool {
				c.vm.RemoteServer.Busy = false
				c.applyPeerHostStatusLocked(st)
				if err != nil {
					c.vm.RemoteServer.LastError = err.Error()
					if enabled {
						c.toastLocked(views.ToastError, "Remote access failed: "+err.Error())
					}
				} else {
					c.vm.RemoteServer.LastError = ""
				}
				return true
			})
		})
		return true
	})
}

func (c *Controller) syncRemoteConfig() {
	if c.remoteMgr == nil {
		return
	}
	c.remoteSyncMu.Lock()
	defer c.remoteSyncMu.Unlock()
	c.mu.Lock()
	if c.vm.Config == nil {
		c.mu.Unlock()
		return
	}
	snap := c.vm.Config.Clone()
	c.mu.Unlock()
	// RemoteServer (Enabled, Port, ListenAddrs, RelaySSHHosts) is owned exclusively by immediate
	// actions in remote_state.go so concurrent general config syncs can never restart a stopped
	// PeerHost listener or momentarily re-authorize a revoked relay switch.
	c.remoteMgr.SyncConfigPreservingRemoteServer(&snap)
}

func (c *Controller) togglePeerRelay(enabled bool) {
	if c.remoteMgr == nil {
		return
	}
	var updated bool
	c.update(func() bool {
		if c.vm.Config == nil {
			return false
		}
		next := c.vm.Config.Clone()
		next.RemoteServer.RelaySSHHosts = enabled
		c.vm.RemoteServer.RelaySSHHosts = enabled
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		updated = true
		return true
	})
	if updated {
		c.relayToggleMu.Lock()
		c.mu.Lock()
		curEnabled := c.vm.Config != nil && c.vm.Config.RemoteServer.RelaySSHHosts
		c.mu.Unlock()
		c.remoteMgr.SetPeerRelayEnabled(curEnabled)
		c.relayToggleMu.Unlock()
	}
}

func (c *Controller) saveRemoteServerConfig(port int, listenAddrs []string) {
	if c.remoteMgr == nil {
		return
	}
	if port < 1 || port > 65535 {
		c.change(func() { c.vm.RemoteServer.LastError = "Port must be between 1 and 65535." })
		return
	}
	cleaned := make([]string, 0, len(listenAddrs))
	for _, raw := range listenAddrs {
		if trimmed := strings.TrimSpace(raw); trimmed != "" && !slices.Contains(cleaned, trimmed) {
			cleaned = append(cleaned, trimmed)
		}
	}
	persistResult := func(st server.PeerHostStatus, err error, toastOnErr bool) {
		c.update(func() bool {
			c.vm.RemoteServer.Busy = false
			if err != nil {
				c.vm.RemoteServer.LastError = err.Error()
				if toastOnErr {
					c.applyPeerHostStatusLocked(st)
					c.toastLocked(views.ToastError, "Remote access failed: "+err.Error())
				}
				return true
			}
			next := c.vm.Config.Clone()
			next.RemoteServer.Port = port
			next.RemoteServer.ListenAddrs = slices.Clone(cleaned)
			c.vm.RemoteServer.Port = port
			c.vm.RemoteServer.ListenAddrs = slices.Clone(cleaned)
			c.vm.RemoteServer.LastError = ""
			c.applyPeerHostStatusLocked(st)
			c.publishConfigLocked(&next)
			c.queueConfigSaveLocked()
			return true
		})
	}

	var shouldRun bool
	c.update(func() bool {
		shouldRun = c.vm.Config.RemoteServer.Enabled || c.vm.RemoteServer.Running
		if !shouldRun {
			return false
		}
		c.vm.RemoteServer.Busy = true
		c.vm.RemoteServer.LastError = ""
		c.startLocked(func() {
			st, err := c.remoteMgr.ReconfigurePeerServer(port, cleaned)
			persistResult(st, err, true)
		})
		return true
	})
	if !shouldRun {
		st, err := c.remoteMgr.ReconfigurePeerServer(port, cleaned)
		persistResult(st, err, false)
	}
}

func (c *Controller) generatePairingInvite(addr string) {
	if c.remoteMgr == nil {
		return
	}
	c.update(func() bool {
		c.startLocked(func() {
			pw, err := c.remoteMgr.GeneratePairingInvite(addr, 0)
			c.change(func() {
				if err != nil {
					c.vm.RemoteServer.LastError = err.Error()
					return
				}
				c.vm.RemoteServer.LastError = ""
				if parsed, parseErr := remoteruntime.ParseInvite(pw.InviteURI); parseErr == nil {
					c.vm.RemoteServer.SelectedInviteAddr = parsed.Address
				}
			})
		})
		return false
	})
}

func (c *Controller) cancelPairingInvite() {
	if c.remoteMgr != nil {
		c.remoteMgr.CancelPairingInvite()
	}
}

func (c *Controller) revokePairedClient(fp string) {
	if c.remoteMgr == nil {
		return
	}
	c.update(func() bool {
		c.startLocked(func() {
			_, err := c.remoteMgr.RevokePairedClient(fp)
			c.change(func() {
				if err != nil {
					c.vm.RemoteServer.LastError = err.Error()
					c.showErrorLocked(err)
					return
				}
				c.vm.RemoteServer.LastError = ""
				c.toastLocked(views.ToastSuccess, "Revoked paired device")
			})
		})
		return false
	})
}

// ── Add / Edit / Remove Remote Computer ──────────────────────────────────────

func (c *Controller) cancelSSHProbeLocked() {
	c.sshProbeSeq++
	if c.sshProbeCancel != nil {
		c.sshProbeCancel()
		c.sshProbeCancel = nil
	}
}

func (c *Controller) bumpHostEditGenLocked(hostID string) {
	if hostID == "" {
		return
	}
	if c.hostEditGen == nil {
		c.hostEditGen = make(map[string]uint64)
	}
	c.hostEditGen[hostID]++
}

func (c *Controller) openAddComputer(mode views.AddComputerMode) {
	c.update(func() bool {
		c.cancelSSHProbeLocked()
		c.addComputerID++
		c.vm.AddComputer = &views.AddComputerModal{
			ID:   c.addComputerID,
			Open: true,
			Mode: mode,
		}
		return true
	})
}

func (c *Controller) openEditComputer(hostID string) {
	c.update(func() bool {
		hc, ok := c.hostConfigLocked(hostID)
		if !ok {
			return false
		}
		c.cancelSSHProbeLocked()
		c.addComputerID++
		mode := views.AddComputerPeer
		if hc.Kind == config.HostKindSSH {
			mode = views.AddComputerSSH
		}
		c.vm.AddComputer = &views.AddComputerModal{
			ID:           c.addComputerID,
			Open:         true,
			Mode:         mode,
			EditHostID:   hc.ID,
			Name:         hc.Name,
			Address:      hc.Address,
			Roots:        slices.Clone(hc.Roots),
			SSHTarget:    hc.SSHTarget,
			RemoteRoots:  strings.Join(hc.Roots, ", "),
			RemoteBin:    hc.RemoteBin,
			UploadSource: hc.UploadSource,
		}
		return true
	})
}

func (c *Controller) closeAddComputer() {
	c.update(func() bool {
		c.cancelSSHProbeLocked()
		if c.vm.AddComputer == nil {
			return false
		}
		c.vm.AddComputer = nil
		return true
	})
}

func (c *Controller) pairPeerHost(inviteURI, displayName string) {
	c.pairPeerHostWithRoots(inviteURI, displayName, nil)
}

func (c *Controller) pairPeerHostWithRoots(inviteURI, displayName string, roots []string) {
	cleanedRoots, err := cleanHostRoots(roots)
	if err != nil {
		c.setAddComputerError(0, err)
		return
	}
	if _, parseErr := remoteruntime.ParseInvite(inviteURI); parseErr != nil {
		c.setAddComputerError(0, parseErr)
		return
	}
	c.update(func() bool {
		var (
			modalID  uint64
			existing []config.HostConfig
		)
		if c.vm.Config != nil {
			existing = c.vm.Config.Clone().Hosts
		}
		if c.vm.AddComputer != nil {
			next := *c.vm.AddComputer
			modalID = next.ID
			next.Busy = true
			next.Error = ""
			next.StatusText = "Verifying TLS fingerprint & exchanging mTLS identity…"
			c.vm.AddComputer = &next
		}
		c.startLocked(func() {
			pairCtx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
			savedHost, err := c.remoteMgr.PairPeer(pairCtx, inviteURI, displayName, existing)
			cancel()
			if err != nil {
				c.setAddComputerError(modalID, err)
				return
			}
			savedHost.Roots = slices.Clone(cleanedRoots)

			if c.update(func() bool {
				next := c.vm.Config.Clone()
				if slices.ContainsFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == savedHost.ID }) {
					savedHost.ID = remoteruntime.GenerateHostID(savedHost.Name, next.Hosts)
				}
				next.Hosts = append(next.Hosts, savedHost)
				c.bumpHostEditGenLocked(savedHost.ID)
				c.publishConfigLocked(&next)
				c.queueHostConfigSaveLocked()
				if c.vm.AddComputer != nil && (modalID == 0 || c.vm.AddComputer.ID == modalID) {
					c.vm.AddComputer = nil
				}
				c.toastLocked(views.ToastSuccess, "Paired with "+savedHost.Name)
				return true
			}) {
				c.syncRemoteConfig()
			}
		})
		return true
	})
}

func (c *Controller) savePeerHost(hostID, displayName string, roots []string) {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" || hostID == app.LocalHostID {
		c.setAddComputerError(0, errors.New("invalid peer host"))
		return
	}
	if hasControlChar(displayName) {
		c.setAddComputerError(0, errors.New("computer name must not contain control characters"))
		return
	}
	cleanedRoots, err := cleanHostRoots(roots)
	if err != nil {
		c.setAddComputerError(0, err)
		return
	}

	var saved bool
	c.update(func() bool {
		next := c.vm.Config.Clone()
		idx := slices.IndexFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == hostID })
		if idx < 0 || !strings.EqualFold(strings.TrimSpace(next.Hosts[idx].Kind), config.HostKindPeer) {
			c.setAddComputerErrorLocked(0, errors.New("peer host not found"))
			return true
		}
		name := strings.TrimSpace(displayName)
		if name == "" {
			name = cmp.Or(next.Hosts[idx].Name, hostID)
		}
		next.Hosts[idx].Name = name
		next.Hosts[idx].Roots = slices.Clone(cleanedRoots)
		if err := next.Validate(); err != nil {
			c.setAddComputerErrorLocked(0, err)
			return true
		}
		c.bumpHostEditGenLocked(hostID)
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		if c.vm.AddComputer != nil && (c.vm.AddComputer.EditHostID == "" || c.vm.AddComputer.EditHostID == hostID) {
			c.vm.AddComputer = nil
		}
		c.toastLocked(views.ToastSuccess, "Updated "+name)
		saved = true
		return true
	})
	if saved && c.remoteMgr != nil {
		c.syncRemoteConfig()
	}
}

func (c *Controller) probeSSHHost(hcfg config.HostConfig) {
	hcfg.Kind = config.HostKindSSH
	hcfg.ID = strings.TrimSpace(hcfg.ID)
	hcfg.SSHTarget = strings.TrimSpace(hcfg.SSHTarget)
	hcfg.Name = strings.TrimSpace(hcfg.Name)
	hcfg.RemoteBin = strings.TrimSpace(hcfg.RemoteBin)
	hcfg.UploadSource = strings.TrimSpace(hcfg.UploadSource)
	if err := remoteruntime.ValidateSSHHostConfig(hcfg); err != nil {
		c.setAddComputerError(0, err)
		return
	}

	isEdit := hcfg.ID != ""
	var savedDisabledEdit bool
	c.update(func() bool {
		if isEdit {
			idx := slices.IndexFunc(c.vm.Config.Hosts, func(h config.HostConfig) bool { return h.ID == hcfg.ID })
			if idx < 0 {
				c.setAddComputerErrorLocked(0, errors.New("SSH host not found"))
				return true
			}
			if !c.vm.Config.Hosts[idx].Enabled {
				next := c.vm.Config.Clone()
				if hcfg.Name == "" {
					hcfg.Name = hcfg.SSHTarget
				}
				cur := next.Hosts[idx]
				hcfg.Enabled = cur.Enabled
				hcfg.AllowAutoStart = cur.AllowAutoStart
				hcfg.HiddenRepos = slices.Clone(cur.HiddenRepos)
				hcfg.HiddenDirs = slices.Clone(cur.HiddenDirs)
				hcfg.PinnedRepos = slices.Clone(cur.PinnedRepos)
				hcfg.CollapsedGroups = slices.Clone(cur.CollapsedGroups)
				next.Hosts[idx] = hcfg
				if err := next.Validate(); err != nil {
					c.setAddComputerErrorLocked(0, err)
					return true
				}
				c.cancelSSHProbeLocked()
				c.bumpHostEditGenLocked(hcfg.ID)
				c.publishConfigLocked(&next)
				c.queueConfigSaveLocked()
				c.recomputeSidebarMetaLocked()
				c.vm.Hosts = c.buildHostSectionsLocked()
				c.vm.SidebarRevision++
				if c.vm.AddComputer != nil && (c.vm.AddComputer.EditHostID == "" || c.vm.AddComputer.EditHostID == hcfg.ID) {
					c.vm.AddComputer = nil
				}
				c.toastLocked(views.ToastSuccess, "Updated "+hcfg.Name)
				savedDisabledEdit = true
				return true
			}
		}

		c.cancelSSHProbeLocked()
		probeSeq := c.sshProbeSeq
		editGen := c.hostEditGen[hcfg.ID]
		var modalID uint64
		if c.vm.AddComputer != nil {
			next := *c.vm.AddComputer
			modalID = next.ID
			next.Busy = true
			next.Error = ""
			next.StatusText = "Probing remote Linux host…"
			c.vm.AddComputer = &next
		}
		probeCtx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
		c.sshProbeCancel = cancel
		c.startLocked(func() {
			_, _, err := c.remoteMgr.ProbeSSH(probeCtx, hcfg)
			cancel()
			if err != nil {
				c.update(func() bool {
					if c.sshProbeSeq == probeSeq {
						c.sshProbeCancel = nil
					}
					if c.sshProbeSeq != probeSeq {
						return false
					}
					if modalID != 0 && (c.vm.AddComputer == nil || c.vm.AddComputer.ID != modalID) {
						return false
					}
					c.setAddComputerErrorLocked(modalID, err)
					return true
				})
				return
			}

			var (
				saved           bool
				updated         bool
				shouldReconnect bool
				hostID          string
			)
			c.update(func() bool {
				if c.sshProbeSeq == probeSeq {
					c.sshProbeCancel = nil
				}
				if c.sshProbeSeq != probeSeq {
					return false
				}
				if modalID != 0 && (c.vm.AddComputer == nil || c.vm.AddComputer.ID != modalID) {
					return false
				}
				next := c.vm.Config.Clone()
				if hcfg.Name == "" {
					hcfg.Name = hcfg.SSHTarget
				}
				if isEdit {
					idx := slices.IndexFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == hcfg.ID })
					if idx < 0 {
						c.setAddComputerErrorLocked(modalID, errors.New("SSH host was removed"))
						return true
					}
					if c.hostEditGen[hcfg.ID] != editGen || !strings.EqualFold(strings.TrimSpace(next.Hosts[idx].Kind), config.HostKindSSH) {
						return false
					}
					cur := next.Hosts[idx]
					hcfg.Enabled = cur.Enabled
					hcfg.AllowAutoStart = cur.AllowAutoStart
					hcfg.HiddenRepos = slices.Clone(cur.HiddenRepos)
					hcfg.HiddenDirs = slices.Clone(cur.HiddenDirs)
					hcfg.PinnedRepos = slices.Clone(cur.PinnedRepos)
					hcfg.CollapsedGroups = slices.Clone(cur.CollapsedGroups)
					next.Hosts[idx] = hcfg
					updated = true
					shouldReconnect = cur.Enabled
				} else {
					hcfg.Enabled = true
					hcfg.ID = remoteruntime.GenerateHostID(hcfg.Name, next.Hosts)
					next.Hosts = append(next.Hosts, hcfg)
				}
				if err := next.Validate(); err != nil {
					c.setAddComputerErrorLocked(modalID, err)
					return true
				}
				hostID = hcfg.ID
				saved = true
				c.bumpHostEditGenLocked(hostID)
				c.publishConfigLocked(&next)
				c.queueHostConfigSaveLocked()
				c.recomputeSidebarMetaLocked()
				c.vm.Hosts = c.buildHostSectionsLocked()
				c.vm.SidebarRevision++
				if c.vm.AddComputer != nil && (modalID == 0 || c.vm.AddComputer.ID == modalID) {
					c.vm.AddComputer = nil
				}
				return true
			})
			if saved && c.remoteMgr != nil {
				c.syncRemoteConfig()
				if updated && shouldReconnect {
					c.remoteMgr.ReconnectHost(hostID)
				}
			}
		})
		return true
	})
	if savedDisabledEdit && c.remoteMgr != nil {
		c.syncRemoteConfig()
	}
}

func (c *Controller) setAddComputerError(modalID uint64, err error) {
	c.update(func() bool {
		c.setAddComputerErrorLocked(modalID, err)
		return true
	})
}

func (c *Controller) setAddComputerErrorLocked(modalID uint64, err error) {
	if c.vm.AddComputer != nil && (modalID == 0 || c.vm.AddComputer.ID == modalID) {
		next := *c.vm.AddComputer
		next.Busy = false
		next.StatusText = ""
		next.Error = err.Error()
		c.vm.AddComputer = &next
		return
	}
	c.showErrorLocked(err)
}

func (c *Controller) removeRemoteHost(hostID string) {
	if hostID == "" || hostID == app.LocalHostID {
		return
	}
	if c.update(func() bool {
		next := c.vm.Config.Clone()
		idx := slices.IndexFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == hostID })
		if idx < 0 {
			return false
		}
		name := next.Hosts[idx].Name
		next.Hosts = slices.Delete(next.Hosts, idx, idx+1)
		next.Groups.CollapsedHosts = slices.DeleteFunc(next.Groups.CollapsedHosts, func(id string) bool {
			return id == hostID
		})
		c.worktreeCache.InvalidateHost(hostID)
		c.commitFilesCache.InvalidateHost(hostID)
		c.diffCache.InvalidateHost(hostID)
		nextCollapsedHosts := maps.Clone(c.vm.CollapsedHosts)
		delete(nextCollapsedHosts, hostID)
		c.vm.CollapsedHosts = nextCollapsedHosts
		nextCollapsedGroups := maps.Clone(c.vm.CollapsedGroups)
		for k := range nextCollapsedGroups {
			if app.ParseRepoKey(k).HostID == hostID {
				delete(nextCollapsedGroups, k)
			}
		}
		c.vm.CollapsedGroups = nextCollapsedGroups
		if c.vm.HostScope == hostID {
			c.vm.HostScope = ""
		}
		if c.selectedHostIDLocked() == hostID {
			c.vm.SelectedHostID = app.LocalHostID
			c.setTargetLocked(nil, "")
		}
		c.bumpHostEditGenLocked(hostID)
		c.publishConfigLocked(&next)
		c.queueHostConfigSaveLocked()
		c.recomputeSidebarMetaLocked()
		c.vm.Hosts = c.buildHostSectionsLocked()
		c.vm.SidebarRevision++
		c.toastLocked(views.ToastInfo, "Removed "+cmp.Or(name, hostID))
		return true
	}) && c.remoteMgr != nil {
		c.syncRemoteConfig()
	}
}

func (c *Controller) toggleRemoteHostEnabled(hostID string, enabled bool) {
	if hostID == "" || hostID == app.LocalHostID {
		return
	}
	if c.update(func() bool {
		next := c.vm.Config.Clone()
		idx := slices.IndexFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == hostID })
		if idx < 0 || next.Hosts[idx].Enabled == enabled {
			return false
		}
		next.Hosts[idx].Enabled = enabled
		if !enabled {
			if c.vm.HostScope == hostID {
				c.vm.HostScope = ""
			}
			if c.selectedHostIDLocked() == hostID {
				c.vm.SelectedHostID = app.LocalHostID
				c.setTargetLocked(nil, "")
			}
		}
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		c.recomputeSidebarMetaLocked()
		c.vm.Hosts = c.buildHostSectionsLocked()
		c.vm.SidebarRevision++
		return true
	}) && c.remoteMgr != nil {
		c.syncRemoteConfig()
	}
}

// ── Host Actions (Toggle, Refresh, Fetch, Reconnect, Disconnect, Upgrade) ───

func (c *Controller) toggleHost(hostID string) {
	hostID = cmp.Or(strings.TrimSpace(hostID), app.LocalHostID)
	c.change(func() {
		next := maps.Clone(c.vm.CollapsedHosts)
		if next == nil {
			next = make(map[string]bool, 1)
		}
		if next[hostID] {
			delete(next, hostID)
		} else {
			next[hostID] = true
		}
		c.vm.CollapsedHosts = next
		c.persistCollapseStateLocked()
		c.vm.SidebarRevision++
	})
}

func (c *Controller) refreshHost(hostID string) {
	if hostID == "" || hostID == app.LocalHostID {
		c.refresh(true)
		return
	}
	if c.servicesForHost(hostID) == nil {
		c.reconnectHost(hostID)
		return
	}
	c.update(func() bool {
		c.startLocked(func() {
			if _, err := c.remoteMgr.RefreshHost(c.ctx, hostID); err != nil && c.ctx.Err() == nil {
				c.change(func() { c.showErrorLocked(err) })
			}
		})
		return false
	})
}

func (c *Controller) fetchHost(hostID string) {
	c.batchHost(hostID, "", "fetch")
}

func (c *Controller) reconnectHost(hostID string) {
	if hostID == "" || hostID == app.LocalHostID || c.remoteMgr == nil {
		return
	}
	c.remoteMgr.ReconnectHost(hostID)
}

func (c *Controller) disconnectHost(hostID string) {
	if hostID == "" || hostID == app.LocalHostID || c.remoteMgr == nil {
		return
	}
	c.remoteMgr.DisconnectHost(hostID)
}

func (c *Controller) upgradeHost(hostID string) {
	if hostID == "" || hostID == app.LocalHostID || c.remoteMgr == nil {
		return
	}
	c.update(func() bool {
		c.startLocked(func() {
			if err := c.remoteMgr.UpgradeHost(c.ctx, hostID); err != nil && c.ctx.Err() == nil && !errors.Is(err, ssh.ErrConsentDeclined) {
				c.change(func() { c.showErrorLocked(err) })
			}
		})
		return false
	})
}

// ── SSH Consent Prompter (channel-synchronized modal) ────────────────────────

type guiSSHConsentPrompter struct {
	c *Controller
}

func (p *guiSSHConsentPrompter) ConfirmUpload(ctx context.Context, req ssh.UploadConsentRequest) (bool, error) {
	resp, err := p.c.requestSSHConsent(ctx, views.SSHConsentModal{
		Kind:      views.SSHConsentUpload,
		UploadReq: req,
	})
	if err != nil {
		return false, err
	}
	return resp.Allowed, nil
}

func (p *guiSSHConsentPrompter) ConfirmStart(ctx context.Context, req ssh.StartConsentRequest) (ssh.StartConsentDecision, error) {
	resp, err := p.c.requestSSHConsent(ctx, views.SSHConsentModal{
		Kind:     views.SSHConsentStart,
		StartReq: req,
	})
	if err != nil {
		return ssh.StartConsentDecision{}, err
	}
	return ssh.StartConsentDecision{Allowed: resp.Allowed, Remember: resp.Remember}, nil
}

func (p *guiSSHConsentPrompter) ConfirmUpgrade(ctx context.Context, req ssh.UpgradeConsentRequest) (ssh.UpgradeDecision, error) {
	resp, err := p.c.requestSSHConsent(ctx, views.SSHConsentModal{
		Kind:       views.SSHConsentUpgrade,
		UpgradeReq: req,
	})
	if err != nil {
		return ssh.UpgradeDecisionCancel, err
	}
	if resp.UpgradeDecision == "" {
		return ssh.UpgradeDecisionCancel, nil
	}
	return resp.UpgradeDecision, nil
}

func (c *Controller) requestSSHConsent(ctx context.Context, modal views.SSHConsentModal) (views.SSHConsentResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case c.sshConsentSem <- struct{}{}:
		defer func() { <-c.sshConsentSem }()
	case <-ctx.Done():
		return views.SSHConsentResponse{}, ctx.Err()
	case <-c.ctx.Done():
		return views.SSHConsentResponse{}, c.ctx.Err()
	}

	c.mu.Lock()
	if c.ctx.Err() != nil {
		err := c.ctx.Err()
		c.mu.Unlock()
		return views.SSHConsentResponse{}, err
	}
	c.sshConsentID++
	id := c.sshConsentID
	modal.ID = id
	ch := make(chan views.SSHConsentResponse, 1)
	c.sshConsentWait = &sshConsentWaiter{id: id, ch: ch}
	c.vm.SSHConsent = &modal
	c.mu.Unlock()
	if c.onChange != nil {
		c.onChange()
	}

	select {
	case resp := <-ch:
		return resp, nil
	case <-ctx.Done():
		c.clearSSHConsent(id)
		return views.SSHConsentResponse{}, ctx.Err()
	case <-c.ctx.Done():
		c.clearSSHConsent(id)
		return views.SSHConsentResponse{}, c.ctx.Err()
	}
}

func (c *Controller) submitSSHConsent(id uint64, resp views.SSHConsentResponse) {
	var (
		ch      chan views.SSHConsentResponse
		changed bool
	)
	c.mu.Lock()
	if w := c.sshConsentWait; w != nil && (id == 0 || w.id == id) {
		ch = w.ch
		c.sshConsentWait = nil
		if c.vm.SSHConsent != nil && (id == 0 || c.vm.SSHConsent.ID == id) {
			c.vm.SSHConsent = nil
		}
		changed = true
	}
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- resp:
		default:
		}
	}
	if changed && c.onChange != nil {
		c.onChange()
	}
}

func (c *Controller) clearSSHConsent(id uint64) {
	var changed bool
	c.mu.Lock()
	if c.sshConsentWait != nil && c.sshConsentWait.id == id {
		c.sshConsentWait = nil
	}
	if c.vm.SSHConsent != nil && c.vm.SSHConsent.ID == id {
		c.vm.SSHConsent = nil
		changed = true
	}
	c.mu.Unlock()
	if changed && c.onChange != nil {
		c.onChange()
	}
}

func (c *Controller) closeSSHConsentLocked() {
	if w := c.sshConsentWait; w != nil {
		select {
		case w.ch <- views.SSHConsentResponse{Allowed: false, UpgradeDecision: ssh.UpgradeDecisionCancel}:
		default:
		}
		c.sshConsentWait = nil
	}
	c.vm.SSHConsent = nil
}

// ── Host Snapshots, Sections & Multi-Host Helpers ────────────────────────────

func (c *Controller) applyHealthOverridesLocked(hostID string, repos []model.RepoSummary) {
	for i := range repos {
		repo := &repos[i]
		if repo.HealthStatus != model.HealthError {
			if status, ok := c.healthStatus[views.HostScopedKey(hostID, repo.Path)]; ok {
				repo.HealthStatus = status
			}
			if repo.HealthStatus == model.HealthOK &&
				slices.ContainsFunc(repo.Worktrees, func(wt model.WorktreeInfo) bool { return wt.IsPrunable }) {
				repo.HealthStatus = model.HealthWarn
			}
		}
	}
}

func (c *Controller) applyHostSnapshotsLocked(snapshots []remoteruntime.HostSnapshot) {
	prevByID := make(map[string]remoteruntime.HostSnapshot, len(c.hostSnapshots))
	for _, prev := range c.hostSnapshots {
		prevByID[prev.Meta.ID] = prev
	}
	present := make(map[string]bool, len(snapshots))
	for i := range snapshots {
		snap := &snapshots[i]
		hid := snap.Meta.ID
		present[hid] = true
		if snap.IsLocal {
			continue
		}
		if snap.Status == app.HostError && strings.TrimSpace(snap.LastError) != "" {
			prev := prevByID[hid]
			if prev.Status != app.HostError || prev.LastError != snap.LastError {
				c.toastLocked(views.ToastError, cmp.Or(snap.Meta.Name, hid)+": "+snap.LastError)
			}
		}
		c.applyHealthOverridesLocked(hid, snap.Repos)
		if snap.RepoOperations != nil {
			prev, hadPrev := c.lastSnapRepoOps[hid]
			if !hadPrev || !maps.Equal(prev, snap.RepoOperations) {
				mainRepoPaths := make(map[string]bool, len(snap.Repos)+len(snap.RepoOperations))
				existingPaths := make(map[string]bool, len(snap.Repos))
				for _, r := range snap.Repos {
					if r.Path != "" {
						mainRepoPaths[r.Path] = true
						existingPaths[r.Path] = true
					}
					for _, wt := range r.Worktrees {
						if wt.Path != "" && !wt.IsPrunable {
							existingPaths[wt.Path] = true
						}
					}
				}
				for repoPath := range snap.RepoOperations {
					mainRepoPaths[repoPath] = true
				}
				nextOps := maps.Clone(c.vm.RepoOperations)
				if nextOps == nil {
					nextOps = make(map[string]model.RepoOperationKind)
				}
				for k := range nextOps {
					rk := app.ParseRepoKey(k)
					if rk.HostID == hid && (!existingPaths[rk.Path] || mainRepoPaths[rk.Path]) {
						delete(nextOps, k)
					}
				}
				for repoPath, kind := range snap.RepoOperations {
					if kind != model.OpNone {
						nextOps[views.HostScopedKey(hid, repoPath)] = kind
					}
				}
				c.vm.RepoOperations = nextOps
				c.reconcileHostOperationSummariesLocked(hid, snap.RepoOperations, mainRepoPaths, existingPaths)
				c.opsVersion++
				c.lastSnapRepoOps[hid] = maps.Clone(snap.RepoOperations)
			}
		}
	}
	for hid := range c.lastSnapRepoOps {
		if !present[hid] {
			delete(c.lastSnapRepoOps, hid)
			nextOps := maps.Clone(c.vm.RepoOperations)
			for k := range nextOps {
				if app.ParseRepoKey(k).HostID == hid {
					delete(nextOps, k)
				}
			}
			c.vm.RepoOperations = nextOps
			c.reconcileHostOperationSummariesLocked(hid, nil, nil, nil)
			c.opsVersion++
		}
	}

	c.hostSnapshots = snapshots
	c.vm.SidebarRevision++
	c.recomputeSidebarMetaLocked()
	c.vm.Groups = c.groupsLocked()
	c.vm.Hosts = c.buildHostSectionsLocked()

	selHost := c.selectedHostIDLocked()
	if selHost != app.LocalHostID {
		snap, ok := c.hostSnapshotLocked(selHost)
		if !ok || c.isHostDisabledLocked(snap) {
			c.vm.SelectedHostID = app.LocalHostID
			c.setTargetLocked(nil, "")
			return
		}
	}
	if c.vm.SelectedRepoPath == "" || selHost == app.LocalHostID {
		return
	}
	repo := c.repoOnHostLocked(selHost, c.vm.SelectedRepoPath)
	if repo == nil {
		c.setHostTargetLocked(selHost, nil, "")
		return
	}
	path := c.vm.SelectedWorktreePath
	if path != repo.Path && findWorktree(repo, path) == nil {
		c.setHostTargetLocked(selHost, repo, repo.Path)
		return
	}
	c.vm.SelectedRepo, c.vm.SelectedWorktree = repo, findWorktree(repo, path)
}

func (c *Controller) updateRemoteSnapshotReposLocked(hostID string, repos []model.RepoSummary) {
	for i := range c.hostSnapshots {
		if c.hostSnapshots[i].Meta.ID == hostID {
			c.hostSnapshots[i].Repos = repos
			return
		}
	}
}

func (c *Controller) hostSnapshotLocked(hostID string) (remoteruntime.HostSnapshot, bool) {
	for _, snap := range c.hostSnapshots {
		if snap.Meta.ID == hostID {
			return snap, true
		}
	}
	return remoteruntime.HostSnapshot{}, false
}

func hostMatchesSearch(meta app.HostMeta, lowerQuery string) bool {
	return lowerQuery != "" && (strings.Contains(strings.ToLower(meta.Name), lowerQuery) ||
		strings.Contains(strings.ToLower(meta.ID), lowerQuery) ||
		strings.Contains(strings.ToLower(meta.Address), lowerQuery))
}

func (c *Controller) isHostDisabledLocked(snap remoteruntime.HostSnapshot) bool {
	if snap.IsLocal || snap.Meta.RelayParentID != "" {
		return false
	}
	if c.vm.Config != nil {
		for _, hc := range c.vm.Config.Hosts {
			if hc.ID == snap.Meta.ID {
				return !hc.Enabled
			}
		}
		if snap.Meta.ID != "" && snap.Meta.ID != app.LocalHostID {
			return true
		}
	}
	return snap.IsDisabled()
}

func (c *Controller) buildHostSectionsLocked() []views.HostSection {
	if len(c.hostSnapshots) == 0 {
		return nil
	}
	sortByActivity := c.vm.RepoSort == config.RepoSortActive
	out := make([]views.HostSection, 0, len(c.hostSnapshots))
	q := strings.ToLower(strings.TrimSpace(c.vm.SearchQuery))
	for _, snap := range c.hostSnapshots {
		if c.isHostDisabledLocked(snap) {
			continue
		}
		hid := snap.Meta.ID
		rawRepos := snap.Repos
		if snap.IsLocal {
			rawRepos = c.repos
		}
		repos := app.FilterVisibleRepos(hid, rawRepos, c.vm.Config)
		hostQuery := c.vm.SearchQuery
		if hostMatchesSearch(snap.Meta, q) {
			// When the search matches the host name itself, include all repos on this host matching the filter.
			hostQuery = ""
		}
		var groups []views.GroupSection
		if snap.IsLocal && hostQuery == c.vm.SearchQuery {
			groups = c.groupsLocked()
		} else {
			groups = buildGroups(repos, c.vm.Filter, hostQuery, sortByActivity, c.vm.RepoOperations, hid)
		}
		dirty := 0
		for _, r := range repos {
			if app.RepoDirty(r) {
				dirty++
			}
		}
		out = append(out, views.HostSection{
			Meta:           snap.Meta,
			Status:         snap.Status,
			LastError:      snap.LastError,
			RetryInSeconds: snap.RetryInSec,
			VersionBehind:  snap.VersionBehind,
			Groups:         groups,
			RepoCount:      len(repos),
			DirtyCount:     dirty,
		})
	}
	return out
}

func (c *Controller) recomputeTotalsLocked() {
	c.recomputeSidebarMetaLocked()
}

func (c *Controller) recomputeSidebarMetaLocked() {
	scope := c.vm.HostScope
	q := strings.ToLower(strings.TrimSpace(c.vm.SearchQuery))
	searchTerms := strings.Fields(q)
	total, dirty, warns := 0, 0, 0
	var pinned []views.PinnedRepoItem

	processHost := func(meta app.HostMeta, rawRepos []model.RepoSummary) {
		hid := cmp.Or(meta.ID, app.LocalHostID)
		if scope != "" && hid != scope {
			return
		}
		visible := app.FilterVisibleRepos(hid, rawRepos, c.vm.Config)
		total += len(visible)
		terms := searchTerms
		if hostMatchesSearch(meta, q) {
			terms = nil
		}
		for _, r := range visible {
			if app.RepoDirty(r) {
				dirty++
			}
			if app.RepoWarns(r) {
				warns++
			}
			if app.RepoPinned(hid, r.Path, c.vm.Config) && app.MatchesHostRepo(meta.Name, r, c.vm.Filter, terms) {
				pinned = append(pinned, views.PinnedRepoItem{
					HostID:   hid,
					HostName: meta.Name,
					HostKind: meta.Kind,
					Repo:     r,
				})
			}
		}
	}

	localProcessed := false
	for _, snap := range c.hostSnapshots {
		if c.isHostDisabledLocked(snap) {
			continue
		}
		if snap.IsLocal {
			localProcessed = true
			processHost(snap.Meta, c.repos)
		} else {
			processHost(snap.Meta, snap.Repos)
		}
	}
	if !localProcessed {
		processHost(c.hostMetaLocked(app.LocalHostID), c.repos)
	}

	if c.vm.RepoSort == config.RepoSortActive && len(pinned) > 1 {
		slices.SortStableFunc(pinned, func(a, b views.PinnedRepoItem) int {
			ra := app.RepoActivityRank(a.Repo, c.vm.RepoOperation(a.HostID, a.Repo.Path))
			rb := app.RepoActivityRank(b.Repo, c.vm.RepoOperation(b.HostID, b.Repo.Path))
			return cmp.Compare(rb, ra)
		})
	}

	var hidden []app.HiddenEntry
	if c.vm.Config != nil {
		if scope != "" {
			if scope == app.LocalHostID {
				hidden = app.HiddenEntriesForHost(scope, c.vm.Config)
			} else if hc, ok := c.hostConfigLocked(scope); !ok || hc.Enabled {
				hidden = app.HiddenEntriesForHost(scope, c.vm.Config)
			}
		} else {
			hidden = app.HiddenEntriesForHost(app.LocalHostID, c.vm.Config)
			for _, hc := range c.vm.Config.Hosts {
				if !hc.Enabled || hc.ID == "" || hc.ID == app.LocalHostID {
					continue
				}
				hidden = append(hidden, app.HiddenEntriesForHost(hc.ID, c.vm.Config)...)
			}
		}
	}

	if c.vm.DirtyRepos != dirty {
		select {
		case c.dirtyChanged <- struct{}{}:
		default:
		}
	}
	c.vm.TotalRepos, c.vm.DirtyRepos, c.vm.WarnRepos = total, dirty, warns
	c.vm.PinnedRepos = pinned
	c.vm.HiddenEntries = hidden
}

// ── Sidebar Scope, Sort, Collapse, Visibility & Pinning ──────────────────────

func hydrateCollapseState(cfg *config.Config) (map[string]bool, map[string]bool) {
	hosts := make(map[string]bool)
	groups := make(map[string]bool)
	if cfg == nil {
		return hosts, groups
	}
	for _, hid := range cfg.Groups.CollapsedHosts {
		if hid = strings.TrimSpace(hid); hid != "" {
			hosts[hid] = true
		}
	}
	for _, g := range cfg.Groups.CollapsedGroups {
		if g = strings.TrimSpace(g); g != "" {
			groups[views.HostScopedKey(app.LocalHostID, g)] = true
		}
	}
	for _, hc := range cfg.Hosts {
		if hc.ID == "" || hc.ID == app.LocalHostID {
			continue
		}
		for _, g := range hc.CollapsedGroups {
			if g = strings.TrimSpace(g); g != "" {
				groups[views.HostScopedKey(hc.ID, g)] = true
			}
		}
	}
	return hosts, groups
}

func (c *Controller) persistCollapseStateLocked() {
	if c.vm.Config == nil {
		return
	}
	next := c.vm.Config.Clone()

	var collapsedHosts []string
	for hid, collapsed := range c.vm.CollapsedHosts {
		if collapsed && strings.TrimSpace(hid) != "" {
			collapsedHosts = append(collapsedHosts, strings.TrimSpace(hid))
		}
	}
	slices.Sort(collapsedHosts)
	next.Groups.CollapsedHosts = collapsedHosts

	var localGroups []string
	remoteGroups := make(map[string][]string)
	for key, collapsed := range c.vm.CollapsedGroups {
		if !collapsed {
			continue
		}
		rk := app.ParseRepoKey(key)
		g := strings.TrimSpace(rk.Path)
		if g == "" {
			continue
		}
		if rk.HostID == app.LocalHostID {
			localGroups = append(localGroups, g)
		} else {
			remoteGroups[rk.HostID] = append(remoteGroups[rk.HostID], g)
		}
	}
	slices.Sort(localGroups)
	next.Groups.CollapsedGroups = localGroups

	for i := range next.Hosts {
		groups := remoteGroups[next.Hosts[i].ID]
		slices.Sort(groups)
		next.Hosts[i].CollapsedGroups = groups
	}

	c.publishConfigLocked(&next)
	c.scheduleLayoutSaveLocked()
}

func (c *Controller) setHostScope(hostID string) {
	hostID = strings.TrimSpace(hostID)
	c.update(func() bool {
		if hostID != "" && hostID != app.LocalHostID {
			if hc, ok := c.hostConfigLocked(hostID); ok && !hc.Enabled {
				return false
			}
			snap, inSnaps := c.hostSnapshotLocked(hostID)
			if inSnaps && c.isHostDisabledLocked(snap) {
				return false
			}
			inCfg := c.vm.Config != nil && slices.ContainsFunc(c.vm.Config.Hosts, func(h config.HostConfig) bool { return h.ID == hostID && h.Enabled })
			if !inSnaps && !inCfg {
				return false
			}
		}
		if c.vm.HostScope == hostID {
			return false
		}
		c.vm.HostScope = hostID
		c.recomputeSidebarMetaLocked()
		c.vm.Groups = c.groupsLocked()
		c.vm.Hosts = c.buildHostSectionsLocked()
		c.vm.SidebarRevision++
		return true
	})
}

func (c *Controller) setRepoSort(mode string) {
	mode = strings.TrimSpace(mode)
	if mode != config.RepoSortGroup && mode != config.RepoSortActive {
		return
	}
	c.update(func() bool {
		if c.vm.RepoSort == mode {
			return false
		}
		next := c.vm.Config.Clone()
		next.UI.RepoSort = mode
		c.publishConfigLocked(&next)
		c.saveUILocked()
		c.groupsCache.valid = false
		c.recomputeSidebarMetaLocked()
		c.vm.Groups = c.groupsLocked()
		c.vm.Hosts = c.buildHostSectionsLocked()
		c.vm.SidebarRevision++
		return true
	})
}

func (c *Controller) collapseAllSidebar() {
	c.update(func() bool {
		scope := c.vm.HostScope
		nextGroups := maps.Clone(c.vm.CollapsedGroups)
		if nextGroups == nil {
			nextGroups = make(map[string]bool)
		}
		nextExpanded := maps.Clone(c.vm.ExpandedRepos)

		collapseHost := func(hid string, rawRepos []model.RepoSummary) {
			if scope != "" && hid != scope {
				return
			}
			for _, r := range app.FilterVisibleRepos(hid, rawRepos, c.vm.Config) {
				if r.Group != "" {
					nextGroups[views.HostScopedKey(hid, r.Group)] = true
				}
			}
		}

		collapseHost(app.LocalHostID, c.repos)
		for _, snap := range c.hostSnapshots {
			if !snap.IsLocal {
				collapseHost(snap.Meta.ID, snap.Repos)
			}
		}
		for k := range nextExpanded {
			if scope == "" || app.ParseRepoKey(k).HostID == scope {
				delete(nextExpanded, k)
			}
		}

		if maps.Equal(c.vm.CollapsedGroups, nextGroups) && maps.Equal(c.vm.ExpandedRepos, nextExpanded) {
			return false
		}
		c.vm.CollapsedGroups = nextGroups
		c.vm.ExpandedRepos = nextExpanded
		c.persistCollapseStateLocked()
		c.vm.SidebarRevision++
		return true
	})
}

func (c *Controller) expandAllSidebar() {
	c.update(func() bool {
		scope := c.vm.HostScope
		nextHosts := make(map[string]bool)
		nextGroups := make(map[string]bool)
		if scope != "" {
			for hid, v := range c.vm.CollapsedHosts {
				if v && hid != scope {
					nextHosts[hid] = true
				}
			}
			for k, v := range c.vm.CollapsedGroups {
				if v && app.ParseRepoKey(k).HostID != scope {
					nextGroups[k] = true
				}
			}
		}
		if maps.Equal(c.vm.CollapsedHosts, nextHosts) && maps.Equal(c.vm.CollapsedGroups, nextGroups) {
			return false
		}
		c.vm.CollapsedHosts = nextHosts
		c.vm.CollapsedGroups = nextGroups
		c.persistCollapseStateLocked()
		c.vm.SidebarRevision++
		return true
	})
}

func (c *Controller) hideRepo(hostID, repoPath string) {
	c.hideEntry(hostID, repoPath, false)
}

func (c *Controller) hideDir(hostID, dirOrGroup string) {
	c.hideEntry(hostID, dirOrGroup, true)
}

func (c *Controller) hideEntry(hostID, value string, isDir bool) {
	hostID = cmp.Or(strings.TrimSpace(hostID), app.LocalHostID)
	value = strings.TrimSpace(value)
	if value == "" || hasControlChar(value) {
		return
	}

	var (
		nextCfg config.Config
		oldSvcs *app.Services
		newSvcs *app.Services
		changed bool
	)
	c.update(func() bool {
		if c.vm.Config == nil {
			return false
		}
		prevCfg := c.vm.Config.Clone()
		next := c.vm.Config.Clone()
		list, ok := hostVisibilitySlice(&next, hostID, isDir)
		if !ok {
			return false
		}
		for _, existing := range *list {
			if strings.TrimSpace(existing) == value {
				return false
			}
		}

		label := value
		if !isDir {
			if repo := c.repoOnHostLocked(hostID, value); repo != nil && repo.Name != "" {
				label = repo.Name
			} else if strings.ContainsAny(value, `/\`) {
				label = remotepath.Base(value)
			}
		} else if strings.ContainsAny(value, `/\`) {
			label = remotepath.Base(value)
		}

		*list = append(*list, value)
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()

		if hostID == app.LocalHostID {
			oldSvcs, newSvcs = c.rebuildLocalWorkspaceServiceLocked(&prevCfg, &next)
			c.repos = app.FilterVisibleRepos(app.LocalHostID, c.repos, &next)
			c.reposVersion++
			if c.watcher != nil {
				c.watcher.QueueRepos(c.repos, c.globalScanning)
			}
			c.syncLocalHostStateLocked(true, false, false)
		}

		if c.vm.SelectedRepo != nil && c.selectedHostIDLocked() == hostID && app.RepoHidden(hostID, *c.vm.SelectedRepo, &next) {
			c.setHostTargetLocked(hostID, nil, "")
		}

		c.recomputeSidebarMetaLocked()
		c.vm.Groups = c.groupsLocked()
		c.vm.Hosts = c.buildHostSectionsLocked()
		c.vm.SidebarRevision++
		c.toastLocked(views.ToastInfo, "Hidden "+label)
		nextCfg = next
		changed = true
		return true
	})

	if changed {
		if oldSvcs != nil {
			if c.remoteMgr != nil {
				c.remoteMgr.SetLocalServices(newSvcs, &nextCfg)
			}
			oldSvcs.CloseReplaced(newSvcs)
		}
		if c.remoteMgr != nil {
			c.syncRemoteConfig()
		}
	}
}

func (c *Controller) unhideEntry(entry app.HiddenEntry) {
	hostID := cmp.Or(strings.TrimSpace(entry.HostID), app.LocalHostID)
	val := strings.TrimSpace(entry.Value)
	if val == "" {
		return
	}

	var (
		nextCfg config.Config
		oldSvcs *app.Services
		newSvcs *app.Services
		changed bool
	)
	c.update(func() bool {
		if c.vm.Config == nil {
			return false
		}
		prevCfg := c.vm.Config.Clone()
		next := c.vm.Config.Clone()
		list, ok := hostVisibilitySlice(&next, hostID, entry.IsDir)
		if !ok {
			return false
		}
		beforeLen := len(*list)
		*list = slices.DeleteFunc(*list, func(v string) bool {
			return strings.TrimSpace(v) == val
		})
		if len(*list) == beforeLen {
			return false
		}

		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()

		if hostID == app.LocalHostID {
			oldSvcs, newSvcs = c.rebuildLocalWorkspaceServiceLocked(&prevCfg, &next)
			c.pendingRescan = !c.refreshLocked(true)
		}

		c.recomputeSidebarMetaLocked()
		c.vm.Groups = c.groupsLocked()
		c.vm.Hosts = c.buildHostSectionsLocked()
		c.vm.SidebarRevision++
		label := cmp.Or(strings.TrimSpace(entry.Label), val)
		c.toastLocked(views.ToastInfo, "Unhid "+label)
		nextCfg = next
		changed = true
		return true
	})

	if changed {
		if oldSvcs != nil {
			if c.remoteMgr != nil {
				c.remoteMgr.SetLocalServices(newSvcs, &nextCfg)
			}
			oldSvcs.CloseReplaced(newSvcs)
		}
		if c.remoteMgr != nil {
			c.syncRemoteConfig()
		}
	}
}

func (c *Controller) togglePinRepo(hostID, repoPath string) {
	hostID = cmp.Or(strings.TrimSpace(hostID), app.LocalHostID)
	repoPath = strings.TrimSpace(repoPath)
	if repoPath == "" || hasControlChar(repoPath) {
		return
	}

	var changed bool
	c.update(func() bool {
		if c.vm.Config == nil {
			return false
		}
		next := c.vm.Config.Clone()
		var list *[]string
		if hostID == app.LocalHostID {
			list = &next.Groups.PinnedRepos
		} else {
			idx := slices.IndexFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == hostID })
			if idx < 0 {
				return false
			}
			list = &next.Hosts[idx].PinnedRepos
		}

		beforeLen := len(*list)
		*list = slices.DeleteFunc(*list, func(v string) bool {
			return strings.TrimSpace(v) == repoPath ||
				app.RepoPinned(app.LocalHostID, repoPath, &config.Config{Groups: config.GroupsConfig{PinnedRepos: []string{v}}})
		})
		if len(*list) == beforeLen {
			*list = append(*list, repoPath)
		}

		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		c.recomputeSidebarMetaLocked()
		c.vm.SidebarRevision++
		changed = true
		return true
	})
	if changed && c.remoteMgr != nil {
		c.syncRemoteConfig()
	}
}

func hostVisibilitySlice(cfg *config.Config, hostID string, isDir bool) (*[]string, bool) {
	if hostID == app.LocalHostID {
		if isDir {
			return &cfg.Groups.HiddenDirs, true
		}
		return &cfg.Groups.HiddenRepos, true
	}
	idx := slices.IndexFunc(cfg.Hosts, func(h config.HostConfig) bool { return h.ID == hostID })
	if idx < 0 {
		return nil, false
	}
	if isDir {
		return &cfg.Hosts[idx].HiddenDirs, true
	}
	return &cfg.Hosts[idx].HiddenRepos, true
}

func (c *Controller) rebuildLocalWorkspaceServiceLocked(prevCfg, nextCfg *config.Config) (*app.Services, *app.Services) {
	cur := c.services.Load()
	if cur == nil {
		return nil, nil
	}
	live := nextCfg.Clone()
	if err := live.Normalize(); err != nil {
		return nil, nil
	}
	nextSvcs, changes := app.RebuildServices(cur, prevCfg, &live, c.bus)
	if !changes.Workspace {
		nextSvcs.CloseReplaced(cur)
		return nil, nil
	}
	nextSvcs.Workspace.SetGroupOrder(live.Groups.Order)
	old := c.services.Swap(nextSvcs)
	c.keepRepoCache = true
	c.invalidateWorktreeCacheLocked(app.LocalHostID, "")
	return old, nextSvcs
}

func cleanHostRoots(roots []string) ([]string, error) {
	var cleaned []string
	for _, raw := range roots {
		if hasControlChar(raw) {
			return nil, errors.New("workspace directories must not contain control characters")
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if !slices.Contains(cleaned, trimmed) {
			cleaned = append(cleaned, trimmed)
		}
	}
	return cleaned, nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// ── Host-Aware Open In Degradation ───────────────────────────────────────────

func isRemoteSSHEditor(appName string) bool {
	lower := strings.ToLower(strings.TrimSpace(appName))
	return strings.Contains(lower, "visual studio code") ||
		lower == "code" || lower == "vscode" ||
		strings.Contains(lower, "cursor")
}

func remoteSSHFolderURI(sshTarget, remotePath string) string {
	p := strings.TrimSpace(remotePath)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "vscode-remote://ssh-remote+" + sshTarget + p
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (c *Controller) openRemoteExternal(ctx context.Context, hostID, target string, tool workspace.ExternalTool, appName string) error {
	c.mu.Lock()
	hc, hasCfg := c.hostConfigLocked(hostID)
	meta := c.hostMetaLocked(hostID)
	cfg := c.vm.Config.Clone()
	c.mu.Unlock()

	if !hasCfg || meta.Kind != app.HostKindSSH || hc.SSHTarget == "" {
		return errors.New("External applications are not available for this remote host — use Copy Remote Path instead.")
	}
	if !hc.Enabled {
		return fmt.Errorf("host %q is disabled; enable it before opening external applications", cmp.Or(hc.Name, hc.ID))
	}
	if err := ssh.ValidateTarget(hc.SSHTarget); err != nil {
		return err
	}

	switch tool {
	case workspace.ToolTerminal:
		terminal := cmp.Or(strings.TrimSpace(appName), strings.TrimSpace(cfg.External.Terminal))
		return openSSHTerminal(ctx, terminal, hc.SSHTarget, target)
	case workspace.ToolEditor:
		editor := cmp.Or(strings.TrimSpace(appName), strings.TrimSpace(cfg.External.Editor))
		if !isRemoteSSHEditor(editor) {
			return fmt.Errorf("%s does not support Remote SSH URIs — use VS Code or Cursor", cmp.Or(editor, "Selected editor"))
		}
		return openRemoteSSHEditor(ctx, editor, hc.SSHTarget, target)
	default:
		if appName != "" && isRemoteSSHEditor(appName) {
			return openRemoteSSHEditor(ctx, appName, hc.SSHTarget, target)
		}
		return errors.New("This external tool is only available for local repositories.")
	}
}

func openRemoteSSHEditor(ctx context.Context, editor, sshTarget, remotePath string) error {
	uri := remoteSSHFolderURI(sshTarget, remotePath)
	cli := "code"
	if strings.Contains(strings.ToLower(editor), "cursor") {
		cli = "cursor"
	}
	if bin, err := exec.LookPath(cli); err == nil {
		return exec.CommandContext(ctx, bin, "--folder-uri", uri).Start()
	}
	if runtime.GOOS == "darwin" {
		return exec.CommandContext(ctx, "open", "-a", editor, "--args", "--folder-uri", uri).Start()
	}
	return fmt.Errorf("could not find %q CLI to open Remote SSH URI", cli)
}

func openSSHTerminal(ctx context.Context, terminal, sshTarget, remotePath string) error {
	name, args := sshTerminalCommand(runtime.GOOS, terminal, sshTarget, remotePath)
	return exec.CommandContext(ctx, name, args...).Start()
}

func sshTerminalCommand(goos, terminal, sshTarget, remotePath string) (string, []string) {
	remoteCmd := fmt.Sprintf("cd %s && exec ${SHELL:-sh} -l", shellSingleQuote(remotePath))
	sshArgs := []string{"ssh", "-t", "--", sshTarget, remoteCmd}
	term := strings.TrimSpace(terminal)
	termKey := strings.ToLower(strings.TrimSuffix(filepath.Base(term), ".app"))

	switch goos {
	case "darwin":
		switch termKey {
		case "ghostty", "alacritty":
			return "open", append([]string{"-na", term, "--args", "-e"}, sshArgs...)
		case "wezterm":
			return "open", append([]string{"-na", term, "--args", "start", "--"}, sshArgs...)
		case "kitty":
			return "open", append([]string{"-na", term, "--args"}, sshArgs...)
		case "iterm", "iterm2":
			app := "iTerm"
			if termKey == "iterm2" {
				app = "iTerm2"
			}
			sshCmd := fmt.Sprintf("ssh -t -- %s %s", shellSingleQuote(sshTarget), shellSingleQuote(remoteCmd))
			script := fmt.Sprintf("tell application %q\nactivate\ncreate window with default profile command %q\nend tell", app, sshCmd)
			return "osascript", []string{"-e", script}
		default:
			sshCmd := fmt.Sprintf("ssh -t -- %s %s", shellSingleQuote(sshTarget), shellSingleQuote(remoteCmd))
			script := fmt.Sprintf("tell application \"Terminal\"\nactivate\ndo script %q\nend tell", sshCmd)
			return "osascript", []string{"-e", script}
		}
	case "windows":
		if termKey == "windows terminal" || termKey == "wt" || termKey == "wt.exe" {
			return "wt.exe", sshArgs
		}
		return "cmd", append([]string{"/C", "start"}, sshArgs...)
	default:
		switch termKey {
		case "ghostty", "alacritty":
			return termKey, append([]string{"-e"}, sshArgs...)
		case "wezterm":
			return "wezterm", append([]string{"start", "--"}, sshArgs...)
		case "kitty":
			return "kitty", sshArgs
		default:
			return "x-terminal-emulator", append([]string{"-e"}, sshArgs...)
		}
	}
}

func isValidRelativeGitPath(p string) bool {
	if p == "" || p == "." || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return false
	}
	for _, r := range p {
		if r == 0 || unicode.IsControl(r) {
			return false
		}
	}
	for _, seg := range strings.Split(strings.ReplaceAll(p, `\`, "/"), "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}
