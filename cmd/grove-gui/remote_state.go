package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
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
	"grove/internal/core/eventbus"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
	"grove/internal/remote/client"
	"grove/internal/remote/netscan"
	"grove/internal/remote/peer"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
	"grove/internal/remote/ssh"
)

type remoteHostRuntime struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type sshConsentWaiter struct {
	id uint64
	ch chan views.SSHConsentResponse
}

func localHostDisplayName() string {
	if h, err := os.Hostname(); err == nil {
		h = strings.TrimSpace(h)
		h = strings.TrimSuffix(h, ".local")
		if h != "" {
			return h
		}
	}
	switch runtime.GOOS {
	case "darwin":
		return "This Mac"
	case "windows":
		return "This PC"
	default:
		return "This Computer"
	}
}

func (c *Controller) selectedHostIDLocked() string {
	return cmp.Or(c.vm.SelectedHostID, app.LocalHostID)
}

func (c *Controller) servicesForHost(hostID string) *app.Services {
	if hostID == "" || hostID == app.LocalHostID {
		return c.services.Load()
	}
	if c.hosts == nil {
		return nil
	}
	return c.hosts.Services(hostID)
}

func (c *Controller) activeServicesLocked() *app.Services {
	return c.servicesForHost(c.selectedHostIDLocked())
}

func (c *Controller) hostMetaLocked(hostID string) app.HostMeta {
	hostID = cmp.Or(hostID, app.LocalHostID)
	if c.hosts != nil {
		if sess, ok := c.hosts.Get(hostID); ok {
			return sess.Meta
		}
	}
	return app.HostMeta{
		ID:      app.LocalHostID,
		Name:    localHostDisplayName(),
		Kind:    app.HostKindLocal,
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		PathSep: string(filepath.Separator),
		Version: server.DefaultVersion,
	}
}

func (c *Controller) hostPathSepLocked(hostID string) string {
	if sep := c.hostMetaLocked(hostID).PathSep; sep != "" {
		return sep
	}
	if hostID == "" || hostID == app.LocalHostID {
		return string(filepath.Separator)
	}
	return "/"
}

func (c *Controller) hostConfigLocked(hostID string) (config.HostConfig, bool) {
	if c.vm.Config == nil {
		return config.HostConfig{}, false
	}
	for _, h := range c.vm.Config.Hosts {
		if h.ID == hostID {
			return h, true
		}
	}
	return config.HostConfig{}, false
}

func (c *Controller) initMultiHostLocked(cfg *config.Config, localSvcs *app.Services) {
	c.hosts = app.NewHostManager()
	c.hostRuntimes = make(map[string]*remoteHostRuntime)
	c.hostRetrySec = make(map[string]int)
	c.sshConsentSem = make(chan struct{}, 1)
	c.vm.SelectedHostID = app.LocalHostID
	c.vm.CollapsedHosts = make(map[string]bool)

	c.hosts.Register(&app.HostSession{
		Meta: app.HostMeta{
			ID:      app.LocalHostID,
			Name:    localHostDisplayName(),
			Kind:    app.HostKindLocal,
			OS:      runtime.GOOS,
			Arch:    runtime.GOARCH,
			PathSep: string(filepath.Separator),
			Version: server.DefaultVersion,
		},
		Status:   app.HostOnline,
		Services: localSvcs,
	})

	c.vm.RemoteServer = views.RemoteServerState{
		Supported:   runtime.GOOS == "darwin" || runtime.GOOS == "windows",
		Port:        cmp.Or(cfg.RemoteServer.Port, config.DefaultRemoteServerPort),
		ListenAddrs: slices.Clone(cfg.RemoteServer.ListenAddrs),
	}

	for _, hc := range cfg.Hosts {
		c.registerConfiguredHostLocked(hc)
		if hc.Enabled {
			c.startRemoteHostLocked(hc)
		}
	}

	if cfg.RemoteServer.Enabled {
		addrs := slices.Clone(cfg.RemoteServer.ListenAddrs)
		port := cmp.Or(cfg.RemoteServer.Port, config.DefaultRemoteServerPort)
		c.startLocked(func() {
			c.startPeerHostAsync(addrs, port)
		})
	}
}

func (c *Controller) registerConfiguredHostLocked(hc config.HostConfig) {
	kind := app.HostKind(hc.Kind)
	name := cmp.Or(strings.TrimSpace(hc.Name), hc.ID)
	osName := ""
	pathSep := "/"
	if kind == app.HostKindSSH {
		osName = "linux"
	}
	status := app.HostOffline
	if hc.Enabled {
		status = app.HostConnecting
	}
	addr := hc.Address
	if kind == app.HostKindSSH {
		addr = hc.SSHTarget
	}
	c.hosts.Register(&app.HostSession{
		Meta: app.HostMeta{
			ID:      hc.ID,
			Name:    name,
			Kind:    kind,
			OS:      osName,
			PathSep: pathSep,
			Address: addr,
		},
		Status: status,
	})
	c.hostReposVer++
	c.vm.SidebarRevision++
}

func (c *Controller) closeRemoteLocked() {
	if c.peerStatusStop != nil {
		c.peerStatusStop()
		c.peerStatusStop = nil
	}
	if c.pairingStop != nil {
		c.pairingStop()
		c.pairingStop = nil
	}
	for id, rt := range c.hostRuntimes {
		rt.cancel()
		delete(c.hostRuntimes, id)
	}
	c.closeSSHConsentLocked()
}

func (c *Controller) closePeerHostAfterWait() {
	c.mu.Lock()
	ph := c.peerHost
	c.peerHost = nil
	c.mu.Unlock()
	if ph != nil {
		_ = ph.Close()
	}
	if c.hosts != nil {
		// Detach local services first so CloseAll does not double-close local services
		// (state.go Close() closes c.services.Load() directly).
		c.hosts.Remove(app.LocalHostID)
		c.hosts.CloseAll()
	}
}

// ── Embedded PeerHost management ─────────────────────────────────────────────

func (c *Controller) ensurePeerStore() (*peer.Store, *peer.Client, error) {
	c.mu.Lock()
	if c.peerStore != nil && c.peerClient != nil {
		st, cl := c.peerStore, c.peerClient
		c.mu.Unlock()
		return st, cl, nil
	}
	dir := c.peerAuthDir
	c.mu.Unlock()

	store, err := peer.OpenStore(dir)
	if err != nil {
		return nil, nil, err
	}
	cl, err := peer.NewClient(store)
	if err != nil {
		return nil, nil, err
	}

	c.mu.Lock()
	if c.peerStore == nil {
		c.peerStore = store
	}
	if c.peerClient == nil {
		c.peerClient = cl
	}
	st, clientOut := c.peerStore, c.peerClient
	c.mu.Unlock()
	return st, clientOut, nil
}

func (c *Controller) ensurePeerHost() (*server.PeerHost, error) {
	c.mu.Lock()
	if c.peerHost != nil {
		ph := c.peerHost
		c.mu.Unlock()
		return ph, nil
	}
	cfg := c.vm.Config.Clone()
	localSvcs := c.services.Load()
	bus := c.bus
	c.mu.Unlock()

	store, _, err := c.ensurePeerStore()
	if err != nil {
		return nil, err
	}
	ph, err := server.NewPeerHost(server.PeerHostConfig{
		Config:          &cfg,
		Store:           store,
		Services:        localSvcs,
		Bus:             bus,
		ServerName:      localHostDisplayName(),
		Version:         server.DefaultVersion,
		FallbackAskPass: c.HandleAskPass,
	})
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		_ = ph.Close()
		return nil, c.ctx.Err()
	}
	if c.peerHost != nil {
		existing := c.peerHost
		c.mu.Unlock()
		_ = ph.Close()
		return existing, nil
	}
	c.peerHost = ph
	c.mu.Unlock()
	return ph, nil
}

func (c *Controller) refreshRemoteSettingsLocked() {
	c.rescanRemoteInterfacesLocked()
	c.startLocked(func() {
		store, _, err := c.ensurePeerStore()
		var fp string
		var trusted []peer.TrustedClient
		if err == nil {
			fp, _ = store.ServerFingerprint()
			trusted = store.ListTrusted()
		}
		c.mu.Lock()
		ph := c.peerHost
		c.mu.Unlock()
		var st server.PeerHostStatus
		if ph != nil {
			st = ph.Status()
		} else {
			st = server.PeerHostStatus{
				ServerFP:       fp,
				TrustedClients: trusted,
			}
		}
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
	c.startLocked(func() {
		ifaces, err := netscan.Scan()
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
		rem := int(time.Until(st.Pairing.ExpiresAt).Seconds())
		if rem < 0 {
			rem = 0
		}
		rs.PairingRemaining = rem
	} else {
		rs.PairingRemaining = 0
	}
}

func (c *Controller) startPeerStatusPollerLocked() {
	if c.peerStatusStop != nil {
		return
	}
	pollCtx, cancel := context.WithCancel(c.ctx)
	c.peerStatusStop = cancel
	c.startLocked(func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-pollCtx.Done():
				return
			case <-ticker.C:
				c.mu.Lock()
				ph := c.peerHost
				c.mu.Unlock()
				if ph == nil {
					return
				}
				st := ph.Status()
				c.update(func() bool {
					if c.peerHost == nil {
						return false
					}
					c.applyPeerHostStatusLocked(st)
					return true
				})
			}
		}
	})
}

func (c *Controller) stopPeerStatusPollerLocked() {
	if c.peerStatusStop != nil {
		c.peerStatusStop()
		c.peerStatusStop = nil
	}
}

func (c *Controller) startPeerHostAsync(addrs []string, port int) {
	if port <= 0 {
		port = config.DefaultRemoteServerPort
	}
	if len(addrs) == 0 {
		if ifaces, err := netscan.Scan(); err == nil && len(ifaces) > 0 {
			addrs = []string{ifaces[0].IP}
		}
	}
	if len(addrs) == 0 {
		c.update(func() bool {
			c.vm.RemoteServer.Busy = false
			c.vm.RemoteServer.Running = false
			c.vm.RemoteServer.LastError = "Select at least one local listen address before enabling remote access."
			return true
		})
		return
	}
	ph, err := c.ensurePeerHost()
	if err != nil {
		c.update(func() bool {
			c.vm.RemoteServer.Busy = false
			c.vm.RemoteServer.Running = false
			c.vm.RemoteServer.LastError = err.Error()
			return true
		})
		return
	}
	statuses, startErr := ph.Reconfigure(addrs, port)
	st := ph.Status()
	st.BindStatuses = statuses
	c.update(func() bool {
		c.vm.RemoteServer.Busy = false
		c.vm.RemoteServer.Port = port
		c.vm.RemoteServer.ListenAddrs = slices.Clone(addrs)
		c.applyPeerHostStatusLocked(st)
		if startErr != nil {
			c.vm.RemoteServer.LastError = startErr.Error()
			c.toastLocked(views.ToastError, "Remote access failed: "+startErr.Error())
		} else {
			c.vm.RemoteServer.LastError = ""
			c.startPeerStatusPollerLocked()
		}
		return true
	})
}

func (c *Controller) toggleRemoteServer(enabled bool) {
	var (
		addrs []string
		port  int
	)
	started := c.update(func() bool {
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
		addrs = slices.Clone(next.RemoteServer.ListenAddrs)
		port = next.RemoteServer.Port
		c.vm.RemoteServer.Busy = true
		c.vm.RemoteServer.LastError = ""
		c.vm.RemoteServer.Port = port
		c.vm.RemoteServer.ListenAddrs = slices.Clone(addrs)
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		return true
	})
	if !started {
		return
	}
	c.startLocked(func() {
		if !enabled {
			c.mu.Lock()
			ph := c.peerHost
			c.stopPeerStatusPollerLocked()
			c.stopPairingTickerLocked()
			c.mu.Unlock()
			if ph != nil {
				_ = ph.Stop()
			}
			var st server.PeerHostStatus
			if ph != nil {
				st = ph.Status()
			}
			c.update(func() bool {
				c.vm.RemoteServer.Busy = false
				c.vm.RemoteServer.LastError = ""
				c.applyPeerHostStatusLocked(st)
				return true
			})
			return
		}
		c.startPeerHostAsync(addrs, port)
	})
}

func (c *Controller) saveRemoteServerConfig(port int, listenAddrs []string) {
	if port < 1 || port > 65535 {
		c.change(func() {
			c.vm.RemoteServer.LastError = "Port must be between 1 and 65535."
		})
		return
	}
	cleaned := make([]string, 0, len(listenAddrs))
	for _, raw := range listenAddrs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, _, err := netscan.ParseBindAddress(trimmed, port); err != nil {
			c.change(func() {
				c.vm.RemoteServer.LastError = err.Error()
			})
			return
		}
		if !slices.Contains(cleaned, trimmed) {
			cleaned = append(cleaned, trimmed)
		}
	}

	var shouldReconfigure bool
	c.update(func() bool {
		next := c.vm.Config.Clone()
		next.RemoteServer.Port = port
		next.RemoteServer.ListenAddrs = slices.Clone(cleaned)
		shouldReconfigure = next.RemoteServer.Enabled
		c.vm.RemoteServer.Port = port
		c.vm.RemoteServer.ListenAddrs = slices.Clone(cleaned)
		c.vm.RemoteServer.LastError = ""
		if shouldReconfigure {
			c.vm.RemoteServer.Busy = true
		}
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		return true
	})
	if shouldReconfigure {
		c.startLocked(func() {
			c.startPeerHostAsync(cleaned, port)
		})
	}
}

func (c *Controller) generatePairingInvite(addr string) {
	c.startLocked(func() {
		c.mu.Lock()
		ph := c.peerHost
		port := cmp.Or(c.vm.RemoteServer.Port, config.DefaultRemoteServerPort)
		if addr == "" {
			for _, bs := range c.vm.RemoteServer.BindStatuses {
				if bs.Active && bs.Address != "" {
					addr = bs.Address
					break
				}
			}
		}
		c.mu.Unlock()
		if ph == nil {
			c.change(func() {
				c.vm.RemoteServer.LastError = "Enable remote access before generating a pairing invite."
			})
			return
		}
		hostPort, isWildcard, err := netscan.ParseBindAddress(addr, port)
		if err != nil {
			c.change(func() { c.vm.RemoteServer.LastError = err.Error() })
			return
		}
		if isWildcard {
			// Replace wildcard with first concrete non-loopback scanned interface if possible.
			if ifaces, scanErr := netscan.Scan(); scanErr == nil && len(ifaces) > 0 {
				_, pStr, _ := net.SplitHostPort(hostPort)
				if pStr == "" {
					pStr = fmt.Sprintf("%d", port)
				}
				hostPort = net.JoinHostPort(ifaces[0].IP, pStr)
			}
		}
		state, err := ph.OpenPairingWindow(hostPort, peer.DefaultPairingTTL)
		if err != nil {
			c.change(func() { c.vm.RemoteServer.LastError = err.Error() })
			return
		}
		st := ph.Status()
		st.Pairing = state
		c.change(func() {
			c.vm.RemoteServer.LastError = ""
			c.vm.RemoteServer.SelectedInviteAddr = hostPort
			c.applyPeerHostStatusLocked(st)
			c.startPairingTickerLocked()
		})
	})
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
				c.mu.Lock()
				ph := c.peerHost
				c.mu.Unlock()
				if ph == nil {
					return
				}
				st := ph.Status()
				stillActive := st.Pairing.Active
				c.update(func() bool {
					c.applyPeerHostStatusLocked(st)
					if !stillActive {
						c.stopPairingTickerLocked()
					}
					return true
				})
				if !stillActive {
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

func (c *Controller) cancelPairingInvite() {
	c.mu.Lock()
	ph := c.peerHost
	c.stopPairingTickerLocked()
	c.mu.Unlock()
	if ph != nil {
		ph.CancelPairingWindow()
	}
	c.update(func() bool {
		c.vm.RemoteServer.Pairing = peer.PairingWindowState{}
		c.vm.RemoteServer.PairingRemaining = 0
		return true
	})
}

func (c *Controller) revokePairedClient(fp string) {
	c.startLocked(func() {
		c.mu.Lock()
		ph := c.peerHost
		c.mu.Unlock()
		var err error
		if ph != nil {
			err = ph.RevokeClient(fp)
		} else if store, _, sErr := c.ensurePeerStore(); sErr == nil {
			err = store.Revoke(fp)
		} else {
			err = sErr
		}
		var st server.PeerHostStatus
		if ph != nil {
			st = ph.Status()
		} else if store, _, sErr := c.ensurePeerStore(); sErr == nil {
			st.ServerFP, _ = store.ServerFingerprint()
			st.TrustedClients = store.ListTrusted()
		}
		c.change(func() {
			if err != nil {
				c.vm.RemoteServer.LastError = err.Error()
				c.showErrorLocked(err)
				return
			}
			c.vm.RemoteServer.LastError = ""
			c.applyPeerHostStatusLocked(st)
			c.toastLocked(views.ToastSuccess, "Revoked paired device")
		})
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

func generateHostID(name string, existing []config.HostConfig) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" || base == app.LocalHostID {
		base = "remote-host"
	}
	taken := make(map[string]bool, len(existing)+1)
	taken[app.LocalHostID] = true
	for _, h := range existing {
		taken[h.ID] = true
	}
	if !taken[base] {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if !taken[cand] {
			return cand
		}
	}
}

func (c *Controller) pairPeerHost(inviteURI, displayName string) {
	parsed, parseErr := peer.ParseInvite(inviteURI)
	if parseErr != nil {
		c.update(func() bool {
			if c.vm.AddComputer != nil {
				next := *c.vm.AddComputer
				next.Error = parseErr.Error()
				next.Busy = false
				c.vm.AddComputer = &next
				return true
			}
			return false
		})
		return
	}

	var modalID uint64
	c.update(func() bool {
		if c.vm.AddComputer != nil {
			next := *c.vm.AddComputer
			modalID = next.ID
			next.Busy = true
			next.Error = ""
			next.StatusText = "Verifying TLS fingerprint…"
			c.vm.AddComputer = &next
		}
		return true
	})

	c.startLocked(func() {
		_, cl, err := c.ensurePeerStore()
		if err != nil {
			c.setAddComputerError(modalID, err)
			return
		}
		c.setAddComputerStatus(modalID, "Exchanging mTLS identity…")
		pairCtx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
		res, err := cl.Pair(pairCtx, inviteURI, localHostDisplayName())
		cancel()
		if err != nil {
			c.setAddComputerError(modalID, err)
			return
		}

		var savedHost config.HostConfig
		c.update(func() bool {
			next := c.vm.Config.Clone()
			name := strings.TrimSpace(displayName)
			if name == "" {
				name = cmp.Or(strings.TrimSpace(res.ServerName), parsed.Address)
			}
			id := generateHostID(name, next.Hosts)
			// NEVER persist secret or private key into config.toml; only address & pinned cert fingerprint.
			savedHost = config.HostConfig{
				ID:              id,
				Name:            name,
				Kind:            config.HostKindPeer,
				Enabled:         true,
				Address:         res.Address,
				CertFingerprint: res.ServerFingerprint,
			}
			next.Hosts = append(next.Hosts, savedHost)
			c.publishConfigLocked(&next)
			c.queueConfigSaveLocked()
			c.registerConfiguredHostLocked(savedHost)
			c.startRemoteHostLocked(savedHost)
			if c.vm.AddComputer != nil && (modalID == 0 || c.vm.AddComputer.ID == modalID) {
				c.vm.AddComputer = nil
			}
			c.toastLocked(views.ToastSuccess, "Paired with "+name)
			return true
		})
	})
}

func (c *Controller) probeSSHHost(hcfg config.HostConfig) {
	hcfg.Kind = config.HostKindSSH
	hcfg.SSHTarget = strings.TrimSpace(hcfg.SSHTarget)
	hcfg.Name = strings.TrimSpace(hcfg.Name)
	hcfg.RemoteBin = strings.TrimSpace(hcfg.RemoteBin)
	hcfg.UploadSource = strings.TrimSpace(hcfg.UploadSource)
	if err := ssh.ValidateHostConfig(hcfg); err != nil {
		c.update(func() bool {
			if c.vm.AddComputer != nil {
				next := *c.vm.AddComputer
				next.Error = err.Error()
				next.Busy = false
				c.vm.AddComputer = &next
				return true
			}
			c.showErrorLocked(err)
			return true
		})
		return
	}

	c.update(func() bool {
		next := c.vm.Config.Clone()
		if hcfg.Name == "" {
			hcfg.Name = hcfg.SSHTarget
		}
		hcfg.Enabled = true
		updated := false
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
			hcfg.ID = generateHostID(hcfg.Name, next.Hosts)
			next.Hosts = append(next.Hosts, hcfg)
		}
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		c.stopRemoteHostLocked(hcfg.ID)
		c.registerConfiguredHostLocked(hcfg)
		c.startRemoteHostLocked(hcfg)
		c.vm.AddComputer = nil
		return true
	})
}

func (c *Controller) setAddComputerStatus(modalID uint64, text string) {
	c.update(func() bool {
		if c.vm.AddComputer != nil && (modalID == 0 || c.vm.AddComputer.ID == modalID) {
			next := *c.vm.AddComputer
			next.StatusText = text
			c.vm.AddComputer = &next
			return true
		}
		return false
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
	c.update(func() bool {
		next := c.vm.Config.Clone()
		idx := slices.IndexFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == hostID })
		if idx < 0 {
			return false
		}
		name := next.Hosts[idx].Name
		next.Hosts = slices.Delete(next.Hosts, idx, idx+1)
		c.stopRemoteHostLocked(hostID)
		if removed := c.hosts.Remove(hostID); removed != nil && removed.Services != nil {
			removed.Services.Close()
		}
		c.worktreeCache.InvalidateHost(hostID)
		c.commitFilesCache.InvalidateHost(hostID)
		c.diffCache.InvalidateHost(hostID)
		delete(c.hostRetrySec, hostID)
		delete(c.vm.CollapsedHosts, hostID)
		if c.selectedHostIDLocked() == hostID {
			c.vm.SelectedHostID = app.LocalHostID
			c.setTargetLocked(nil, "")
		}
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		c.recomputeTotalsLocked()
		c.hostReposVer++
		c.vm.SidebarRevision++
		c.toastLocked(views.ToastInfo, "Removed "+cmp.Or(name, hostID))
		return true
	})
}

func (c *Controller) toggleRemoteHostEnabled(hostID string, enabled bool) {
	if hostID == "" || hostID == app.LocalHostID {
		return
	}
	c.update(func() bool {
		next := c.vm.Config.Clone()
		idx := slices.IndexFunc(next.Hosts, func(h config.HostConfig) bool { return h.ID == hostID })
		if idx < 0 || next.Hosts[idx].Enabled == enabled {
			return false
		}
		next.Hosts[idx].Enabled = enabled
		hc := next.Hosts[idx]
		c.publishConfigLocked(&next)
		c.queueConfigSaveLocked()
		if enabled {
			c.hosts.SetStatus(hostID, app.HostConnecting, "")
			c.startRemoteHostLocked(hc)
		} else {
			c.stopRemoteHostLocked(hostID)
			c.hosts.Update(hostID, func(s *app.HostSession) {
				if s.Services != nil {
					s.Services.Close()
					s.Services = nil
				}
				s.Status = app.HostOffline
				s.LastError = ""
				s.Repos = nil
			})
			c.recomputeTotalsLocked()
		}
		c.hostReposVer++
		c.vm.SidebarRevision++
		return true
	})
}

// ── Remote Host Connections (Peer & Linux SSH) ───────────────────────────────

func (c *Controller) stopRemoteHostLocked(hostID string) {
	if rt, ok := c.hostRuntimes[hostID]; ok {
		rt.cancel()
		delete(c.hostRuntimes, hostID)
	}
}

func (c *Controller) startRemoteHostLocked(hc config.HostConfig) {
	c.stopRemoteHostLocked(hc.ID)
	hostCtx, cancel := context.WithCancel(c.ctx)
	rt := &remoteHostRuntime{cancel: cancel, done: make(chan struct{})}
	c.hostRuntimes[hc.ID] = rt
	c.startLocked(func() {
		defer close(rt.done)
		switch hc.Kind {
		case config.HostKindPeer:
			c.runPeerHostLoop(hostCtx, hc)
		case config.HostKindSSH:
			c.runSSHHostLoop(hostCtx, hc)
		}
	})
}

func (c *Controller) makeRemoteAskPass(hostName string) client.AskPassHandler {
	return func(ctx context.Context, hostAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
		return c.handleAskPassWithContext(ctx, hostName, hostAction, req)
	}
}

func (c *Controller) runPeerHostLoop(ctx context.Context, hc config.HostConfig) {
	_, cl, err := c.ensurePeerStore()
	if err != nil {
		c.setRemoteHostStatus(hc.ID, app.HostError, err.Error(), 0)
		return
	}

	_ = client.ReconnectLoop(ctx, client.ReconnectConfig{
		Connect: func(dialCtx context.Context) (*client.Session, *app.Services, error) {
			c.setRemoteHostStatus(hc.ID, app.HostConnecting, "", 0)
			tlsConn, err := cl.Dial(dialCtx, hc.Address, hc.CertFingerprint)
			if err != nil {
				return nil, nil, err
			}
			rpcConn := rpc.NewConn(tlsConn)
			hostBus := eventbus.New()
			sess, svcs, err := client.NewServices(rpcConn, client.ClientOptions{
				HostID:        hc.ID,
				HostName:      cmp.Or(hc.Name, hc.ID),
				HostKind:      app.HostKindPeer,
				Address:       hc.Address,
				ClientVersion: server.DefaultVersion,
				ClientName:    localHostDisplayName(),
				Roots:         hc.Roots,
				Bus:           hostBus,
				OnWatcherChange: func(repoPath string) {
					c.onRemoteRepoChanged(hc.ID, repoPath)
				},
				AskPass: c.makeRemoteAskPass(cmp.Or(hc.Name, hc.ID)),
			})
			if err != nil {
				_ = rpcConn.Close()
				return nil, nil, err
			}
			return sess, svcs, nil
		},
		OnConnected: func(sess *client.Session, svcs *app.Services) {
			c.onRemoteHostConnected(ctx, hc.ID, sess, svcs)
		},
		OnDisconnected: func(err error, nextDelay time.Duration) {
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			c.setRemoteHostStatus(hc.ID, app.HostReconnecting, msg, max(1, int(nextDelay.Seconds())))
		},
	})
}

func (c *Controller) runSSHHostLoop(ctx context.Context, hc config.HostConfig) {
	prompter := &guiSSHConsentPrompter{c: c}
	var bs *ssh.Bootstrapper
	c.mu.Lock()
	factory := c.sshBootstrapperFactory
	c.mu.Unlock()
	if factory != nil {
		bs = factory(prompter)
	} else {
		bs = &ssh.Bootstrapper{
			ClientVersion:  server.DefaultVersion,
			ClientProtocol: rpc.ProtocolVersion,
			Prompter:       prompter,
		}
	}

	backoff := client.DefaultInitialBackoff
	for {
		if ctx.Err() != nil {
			return
		}
		c.setRemoteHostStatus(hc.ID, app.HostBootstrapping, "", 0)

		// Read latest HostConfig (e.g., if AllowAutoStart was remembered).
		c.mu.Lock()
		if latest, ok := c.hostConfigLocked(hc.ID); ok {
			hc = latest
		}
		c.mu.Unlock()

		res, err := bs.Connect(ctx, hc)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, ssh.ErrConsentDeclined) || errors.Is(err, ssh.ErrInvalidTarget) {
				c.setRemoteHostStatus(hc.ID, app.HostOffline, err.Error(), 0)
				return
			}
			c.setRemoteHostStatus(hc.ID, app.HostError, err.Error(), 0)
			return
		}

		if res.RememberAutoStart {
			c.persistSSHAutoStart(hc.ID)
		}

		rpcConn := rpc.NewConn(res.Pipe)
		hostBus := eventbus.New()
		sess, svcs, err := client.NewServices(rpcConn, client.ClientOptions{
			HostID:        hc.ID,
			HostName:      cmp.Or(hc.Name, hc.ID),
			HostKind:      app.HostKindSSH,
			Address:       hc.SSHTarget,
			ClientVersion: server.DefaultVersion,
			ClientName:    localHostDisplayName(),
			Roots:         hc.Roots,
			Bus:           hostBus,
			OnWatcherChange: func(repoPath string) {
				c.onRemoteRepoChanged(hc.ID, repoPath)
			},
			AskPass: c.makeRemoteAskPass(cmp.Or(hc.Name, hc.ID)),
		})
		if err != nil {
			_ = rpcConn.Close()
			if ctx.Err() != nil {
				return
			}
			c.setRemoteHostStatus(hc.ID, app.HostError, err.Error(), 0)
			return
		}

		backoff = client.DefaultInitialBackoff
		c.onRemoteHostConnected(ctx, hc.ID, sess, svcs)

		select {
		case <-sess.Done():
			discErr := sess.Err()
			if ctx.Err() != nil {
				return
			}
			msg := ""
			if discErr != nil {
				msg = discErr.Error()
			}
			// Reconnect automatically only when auto-start was allowed; otherwise stay offline with Reconnect button.
			c.mu.Lock()
			allowRetry := hc.AllowAutoStart
			if latest, ok := c.hostConfigLocked(hc.ID); ok {
				allowRetry = latest.AllowAutoStart
			}
			c.mu.Unlock()
			if !allowRetry {
				c.setRemoteHostStatus(hc.ID, app.HostOffline, cmp.Or(msg, "Disconnected"), 0)
				return
			}
			c.setRemoteHostStatus(hc.ID, app.HostReconnecting, msg, max(1, int(backoff.Seconds())))
			timer := time.NewTimer(backoff)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return
			}
			backoff = client.NextBackoff(backoff, client.DefaultInitialBackoff, client.DefaultMaxBackoff)
		case <-ctx.Done():
			_ = sess.Close()
			return
		}
	}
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

func (c *Controller) onRemoteHostConnected(hostCtx context.Context, hostID string, sess *client.Session, svcs *app.Services) {
	meta := sess.Meta()
	c.update(func() bool {
		c.hosts.Update(hostID, func(s *app.HostSession) {
			s.Meta = meta
			s.Status = app.HostOnline
			s.LastError = ""
			s.Services = svcs
		})
		delete(c.hostRetrySec, hostID)
		c.hostReposVer++
		c.vm.SidebarRevision++
		return true
	})

	// Subscribe to remote forwarded events for this session.
	events, unsub := sess.Bus().Subscribe(64)
	c.startLocked(func() {
		defer unsub()
		for {
			select {
			case <-hostCtx.Done():
				return
			case <-sess.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				if ev.Type == model.EventRepoUpdated {
					repos := svcs.Workspace.GetCached()
					c.update(func() bool {
						if c.servicesForHost(hostID) != svcs {
							return false
						}
						c.syncHostReposLocked(hostID, repos)
						return true
					})
				} else {
					c.handleBusEvent(ev)
				}
			}
		}
	})

	// Perform initial ScanAll for this host.
	c.scanRemoteHost(hostCtx, hostID, svcs)
}

func (c *Controller) scanRemoteHost(ctx context.Context, hostID string, svcs *app.Services) {
	if svcs == nil || svcs.Workspace == nil {
		return
	}
	repos, err := svcs.Workspace.ScanAll(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		c.setRemoteHostStatus(hostID, app.HostError, err.Error(), 0)
		return
	}
	ops := app.ScanRepoOperations(ctx, svcs.Branch, repos, max(1, svcs.ScanConcurrency))
	c.update(func() bool {
		if c.servicesForHost(hostID) != svcs {
			return false
		}
		for _, r := range repos {
			if kind, ok := ops[r.Path]; ok && kind != model.OpNone {
				c.setHostRepoOperationLocked(hostID, r.Path, kind)
			} else {
				c.setHostRepoOperationLocked(hostID, r.Path, model.OpNone)
			}
		}
		c.syncHostReposLocked(hostID, repos)
		return true
	})
}

func (c *Controller) setRemoteHostStatus(hostID string, status app.HostStatus, lastErr string, retrySec int) {
	c.update(func() bool {
		if !c.hosts.SetStatus(hostID, status, lastErr) {
			return false
		}
		if retrySec > 0 {
			c.hostRetrySec[hostID] = retrySec
		} else {
			delete(c.hostRetrySec, hostID)
		}
		c.hostReposVer++
		c.vm.SidebarRevision++
		return true
	})
}

func (c *Controller) onRemoteRepoChanged(hostID, repoPath string) {
	c.update(func() bool {
		c.refreshHostRepoSilentlyLocked(hostID, repoPath, false)
		return false
	})
}

// ── Host Actions (Toggle, Refresh, Fetch, Reconnect, Disconnect, Upgrade) ───

func (c *Controller) toggleHost(hostID string) {
	c.change(func() {
		next := make(map[string]bool, len(c.vm.CollapsedHosts)+1)
		for k, v := range c.vm.CollapsedHosts {
			next[k] = v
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
	svcs := c.servicesForHost(hostID)
	if svcs == nil {
		c.reconnectHost(hostID)
		return
	}
	c.startLocked(func() {
		c.scanRemoteHost(c.ctx, hostID, svcs)
	})
}

func (c *Controller) fetchHost(hostID string) {
	c.batchHost(hostID, "", "fetch")
}

func (c *Controller) reconnectHost(hostID string) {
	if hostID == "" || hostID == app.LocalHostID {
		return
	}
	c.update(func() bool {
		hc, ok := c.hostConfigLocked(hostID)
		if !ok {
			return false
		}
		c.hosts.SetStatus(hostID, app.HostConnecting, "")
		c.startRemoteHostLocked(hc)
		c.hostReposVer++
		c.vm.SidebarRevision++
		return true
	})
}

func (c *Controller) disconnectHost(hostID string) {
	if hostID == "" || hostID == app.LocalHostID {
		return
	}
	c.update(func() bool {
		c.stopRemoteHostLocked(hostID)
		c.hosts.Update(hostID, func(s *app.HostSession) {
			if s.Services != nil {
				s.Services.Close()
				s.Services = nil
			}
			s.Status = app.HostOffline
			s.LastError = ""
		})
		delete(c.hostRetrySec, hostID)
		c.hostReposVer++
		c.vm.SidebarRevision++
		return true
	})
}

func (c *Controller) upgradeHost(hostID string) {
	// Reconnecting an SSH host re-runs Probe + Plan, which triggers SSHConsentUpgrade when remote < client.
	c.reconnectHost(hostID)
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

// ── Host Sections & Multi-Host Helpers ───────────────────────────────────────

func (c *Controller) buildHostSectionsLocked() []views.HostSection {
	if c.hosts == nil {
		return nil
	}
	sessions := c.hosts.List()
	if len(sessions) == 0 {
		return nil
	}
	out := make([]views.HostSection, 0, len(sessions))
	q := strings.ToLower(strings.TrimSpace(c.vm.SearchQuery))
	for _, sess := range sessions {
		repos := sess.Repos
		if sess.Meta.ID == app.LocalHostID {
			repos = c.repos
		}
		hostQuery := c.vm.SearchQuery
		if q != "" && (strings.Contains(strings.ToLower(sess.Meta.Name), q) ||
			strings.Contains(strings.ToLower(sess.Meta.ID), q) ||
			strings.Contains(strings.ToLower(sess.Meta.Address), q)) {
			// When the search matches the host name itself, include all repos on this host matching the filter.
			hostQuery = ""
		}
		var groups []views.GroupSection
		if sess.Meta.ID == app.LocalHostID && hostQuery == c.vm.SearchQuery {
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
			Meta:           sess.Meta,
			Status:         sess.Status,
			LastError:      sess.LastError,
			RetryInSeconds: c.hostRetrySec[sess.Meta.ID],
			VersionBehind:  sess.IsVersionBehind(server.DefaultVersion),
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
	if c.hosts != nil {
		for _, sess := range c.hosts.List() {
			if sess.Meta.ID == app.LocalHostID {
				continue
			}
			countRepos(sess.Repos)
		}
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
