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
	if c.remoteMgr != nil {
		return c.remoteMgr.HostConfig(hostID)
	}
	return config.HostConfig{}, false
}

func (c *Controller) initMultiHostLocked(cfg *config.Config, localSvcs *app.Services, remoteOpts ...func(*remoteruntime.Options)) {
	c.sshConsentSem = make(chan struct{}, 1)
	c.lastSnapRepoOps = make(map[string]map[string]model.RepoOperationKind)
	c.vm.SelectedHostID = app.LocalHostID
	c.vm.CollapsedHosts = make(map[string]bool)
	c.vm.RemoteServer = views.RemoteServerState{
		Supported:   runtime.GOOS == "darwin" || runtime.GOOS == "windows",
		Port:        cmp.Or(cfg.RemoteServer.Port, config.DefaultRemoteServerPort),
		ListenAddrs: slices.Clone(cfg.RemoteServer.ListenAddrs),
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

func (c *Controller) openAddComputer(mode views.AddComputerMode) {
	c.update(func() bool {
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
		if c.vm.AddComputer == nil {
			return false
		}
		c.vm.AddComputer = nil
		return true
	})
}

func (c *Controller) pairPeerHost(inviteURI, displayName string) {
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

			var nextCfg config.Config
			if c.update(func() bool {
				next := c.vm.Config.Clone()
				if slices.ContainsFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == savedHost.ID }) {
					savedHost.ID = remoteruntime.GenerateHostID(savedHost.Name, next.Hosts)
				}
				next.Hosts = append(next.Hosts, savedHost)
				c.publishConfigLocked(&next)
				c.queueConfigSaveLocked()
				if c.vm.AddComputer != nil && (modalID == 0 || c.vm.AddComputer.ID == modalID) {
					c.vm.AddComputer = nil
				}
				c.toastLocked(views.ToastSuccess, "Paired with "+savedHost.Name)
				nextCfg = next
				return true
			}) {
				c.remoteMgr.SyncConfig(&nextCfg)
			}
		})
		return true
	})
}

func (c *Controller) probeSSHHost(hcfg config.HostConfig) {
	hcfg.Kind = config.HostKindSSH
	hcfg.SSHTarget = strings.TrimSpace(hcfg.SSHTarget)
	hcfg.Name = strings.TrimSpace(hcfg.Name)
	hcfg.RemoteBin = strings.TrimSpace(hcfg.RemoteBin)
	hcfg.UploadSource = strings.TrimSpace(hcfg.UploadSource)
	if err := remoteruntime.ValidateSSHHostConfig(hcfg); err != nil {
		c.setAddComputerError(0, err)
		return
	}

	c.update(func() bool {
		var modalID uint64
		if c.vm.AddComputer != nil {
			next := *c.vm.AddComputer
			modalID = next.ID
			next.Busy = true
			next.Error = ""
			next.StatusText = "Probing remote Linux host…"
			c.vm.AddComputer = &next
		}
		c.startLocked(func() {
			probeCtx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
			_, _, err := c.remoteMgr.ProbeSSH(probeCtx, hcfg)
			cancel()
			if err != nil {
				c.setAddComputerError(modalID, err)
				return
			}

			var (
				nextCfg config.Config
				updated bool
				hostID  string
			)
			if c.update(func() bool {
				next := c.vm.Config.Clone()
				if hcfg.Name == "" {
					hcfg.Name = hcfg.SSHTarget
				}
				hcfg.Enabled = true
				if hcfg.ID != "" {
					for i := range next.Hosts {
						if next.Hosts[i].ID == hcfg.ID {
							hcfg.AllowAutoStart = next.Hosts[i].AllowAutoStart
							next.Hosts[i] = hcfg
							updated = true
							break
						}
					}
				}
				if !updated {
					hcfg.ID = remoteruntime.GenerateHostID(hcfg.Name, next.Hosts)
					next.Hosts = append(next.Hosts, hcfg)
				}
				hostID = hcfg.ID
				c.publishConfigLocked(&next)
				c.queueConfigSaveLocked()
				if c.vm.AddComputer != nil && (modalID == 0 || c.vm.AddComputer.ID == modalID) {
					c.vm.AddComputer = nil
				}
				nextCfg = next
				return true
			}) {
				c.remoteMgr.SyncConfig(&nextCfg)
				if updated {
					c.remoteMgr.ReconnectHost(hostID)
				}
			}
		})
		return true
	})
}

func (c *Controller) setAddComputerError(modalID uint64, err error) {
	c.update(func() bool {
		if c.vm.AddComputer != nil && (modalID == 0 || c.vm.AddComputer.ID == modalID) {
			next := *c.vm.AddComputer
			next.Busy = false
			next.StatusText = ""
			next.Error = err.Error()
			c.vm.AddComputer = &next
			return true
		}
		c.showErrorLocked(err)
		return true
	})
}

func (c *Controller) removeRemoteHost(hostID string) {
	if hostID == "" || hostID == app.LocalHostID {
		return
	}
	var nextCfg config.Config
	if c.update(func() bool {
		next := c.vm.Config.Clone()
		idx := slices.IndexFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == hostID })
		if idx < 0 {
			return false
		}
		name := next.Hosts[idx].Name
		next.Hosts = slices.Delete(next.Hosts, idx, idx+1)
		c.worktreeCache.InvalidateHost(hostID)
		c.commitFilesCache.InvalidateHost(hostID)
		c.diffCache.InvalidateHost(hostID)
		delete(c.vm.CollapsedHosts, hostID)
		if c.selectedHostIDLocked() == hostID {
			c.vm.SelectedHostID = app.LocalHostID
			c.setTargetLocked(nil, "")
		}
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		c.toastLocked(views.ToastInfo, "Removed "+cmp.Or(name, hostID))
		nextCfg = next
		return true
	}) && c.remoteMgr != nil {
		c.remoteMgr.SyncConfig(&nextCfg)
	}
}

func (c *Controller) toggleRemoteHostEnabled(hostID string, enabled bool) {
	if hostID == "" || hostID == app.LocalHostID {
		return
	}
	var nextCfg config.Config
	if c.update(func() bool {
		next := c.vm.Config.Clone()
		idx := slices.IndexFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == hostID })
		if idx < 0 || next.Hosts[idx].Enabled == enabled {
			return false
		}
		next.Hosts[idx].Enabled = enabled
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		nextCfg = next
		return true
	}) && c.remoteMgr != nil {
		c.remoteMgr.SyncConfig(&nextCfg)
	}
}

// ── Host Actions (Toggle, Refresh, Fetch, Reconnect, Disconnect, Upgrade) ───

func (c *Controller) toggleHost(hostID string) {
	c.change(func() {
		next := maps.Clone(c.vm.CollapsedHosts)
		if next == nil {
			next = make(map[string]bool, 1)
		}
		next[hostID] = !next[hostID]
		c.vm.CollapsedHosts = next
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
				nextOps := maps.Clone(c.vm.RepoOperations)
				if nextOps == nil {
					nextOps = make(map[string]model.RepoOperationKind)
				}
				for k := range nextOps {
					if app.ParseRepoKey(k).HostID == hid {
						delete(nextOps, k)
					}
				}
				for repoPath, kind := range snap.RepoOperations {
					if kind != model.OpNone {
						nextOps[views.HostScopedKey(hid, repoPath)] = kind
					}
				}
				c.vm.RepoOperations = nextOps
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
		}
	}

	c.hostSnapshots = snapshots
	c.vm.SidebarRevision++
	c.recomputeTotalsLocked()
	c.vm.Groups = c.groupsLocked()
	c.vm.Hosts = c.buildHostSectionsLocked()

	selHost := c.selectedHostIDLocked()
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

func (c *Controller) buildHostSectionsLocked() []views.HostSection {
	if len(c.hostSnapshots) == 0 {
		return nil
	}
	out := make([]views.HostSection, 0, len(c.hostSnapshots))
	q := strings.ToLower(strings.TrimSpace(c.vm.SearchQuery))
	for _, snap := range c.hostSnapshots {
		repos := snap.Repos
		if snap.IsLocal {
			repos = c.repos
		}
		hostQuery := c.vm.SearchQuery
		if q != "" && (strings.Contains(strings.ToLower(snap.Meta.Name), q) ||
			strings.Contains(strings.ToLower(snap.Meta.ID), q) ||
			strings.Contains(strings.ToLower(snap.Meta.Address), q)) {
			// When the search matches the host name itself, include all repos on this host matching the filter.
			hostQuery = ""
		}
		var groups []views.GroupSection
		if snap.IsLocal && hostQuery == c.vm.SearchQuery {
			groups = c.groupsLocked()
		} else {
			groups = buildGroups(repos, c.vm.Filter, hostQuery)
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
	total, dirty, warns := 0, 0, 0
	countRepos := func(repos []model.RepoSummary) {
		total += len(repos)
		for _, r := range repos {
			if app.RepoDirty(r) {
				dirty++
			}
			if app.RepoWarns(r) {
				warns++
			}
		}
	}
	countRepos(c.repos)
	for _, snap := range c.hostSnapshots {
		if snap.IsLocal {
			continue
		}
		countRepos(snap.Repos)
	}
	if c.vm.DirtyRepos != dirty {
		select {
		case c.dirtyChanged <- struct{}{}:
		default:
		}
	}
	c.vm.TotalRepos, c.vm.DirtyRepos, c.vm.WarnRepos = total, dirty, warns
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
	if err := ssh.ValidateTarget(hc.SSHTarget); err != nil {
		return err
	}

	switch tool {
	case workspace.ToolTerminal:
		return openSSHTerminal(ctx, hc.SSHTarget, target)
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

func openSSHTerminal(ctx context.Context, sshTarget, remotePath string) error {
	remoteCmd := fmt.Sprintf("cd %s && exec ${SHELL:-sh} -l", shellSingleQuote(remotePath))
	sshCmd := fmt.Sprintf("ssh -t -- %s %s", shellSingleQuote(sshTarget), shellSingleQuote(remoteCmd))
	switch runtime.GOOS {
	case "darwin":
		script := fmt.Sprintf(`tell application "Terminal"
activate
do script %q
end tell`, sshCmd)
		return exec.CommandContext(ctx, "osascript", "-e", script).Start()
	case "windows":
		return exec.CommandContext(ctx, "cmd", "/C", "start", "ssh", "-t", "--", sshTarget, remoteCmd).Start()
	default:
		return exec.CommandContext(ctx, "x-terminal-emulator", "-e", "ssh", "-t", "--", sshTarget, remoteCmd).Start()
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
