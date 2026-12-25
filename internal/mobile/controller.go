package mobile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/gitexec"
	remote "grove/internal/remote/runtime"
)

type Controller struct {
	mu                       sync.Mutex
	life                     sync.Mutex
	tasks                    sync.WaitGroup
	stopWrite, historyCancel context.CancelFunc
	detailCancel             context.CancelFunc
	headMsgCancel            context.CancelFunc
	conflictCancel           context.CancelFunc
	foreground               context.Context
	stopForeground           context.CancelFunc
	stopEdit                 context.CancelFunc
	ctx                      context.Context
	cancel                   context.CancelFunc
	updates                  chan struct{}
	mgr                      *remote.Manager
	cfg                      config.Config
	path                     string
	state                    State
	paused                   bool
	serial                   uint64
	uri                      string
	answer                   chan gitexec.AskPassResponse
	service                  *app.Services
	review                   review
	readCancel               context.CancelFunc
	fileCancel               context.CancelFunc
	watchID                  uint64
	fileID, historyID        uint64
	detailID, headMsgID      uint64
	conflictID               uint64
	loadingGraph             bool
	loadingDetail            bool
	graphReady               bool
	historyRawSkip           int
	pendingDeniedRetry       bool
	retriedDeniedForSvc      bool
}

// Map only the provider's explicit missing-secret sentinel to a missing
// key. Any other error, including a missing vault file, is a hard failure.
type deviceKeys struct {
	get     func(string) ([]byte, error)
	set     func(string, []byte) error
	missing error
}

func (d deviceKeys) Get(name string) ([]byte, error) {
	b, err := d.get(name)
	if err == nil {
		return b, nil
	}
	if errors.Is(err, d.missing) {
		return nil, os.ErrNotExist
	}
	return nil, remote.ErrClientIdentity
}
func (d deviceKeys) Set(name string, b []byte) error { return d.set(name, b) }

func Open(dataDir string, changed func()) (*Controller, error) {
	if !filepath.IsAbs(dataDir) || filepath.Dir(dataDir) == dataDir {
		return nil, errors.New("An app data directory is required.")
	}
	if (runtime.GOOS == "android" || runtime.GOOS == "ios") && (Secrets == nil || SecretNotFound == nil) {
		return nil, errors.New("System credential storage is unavailable.")
	}
	dir := filepath.Join(dataDir, "grove")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "config.toml")
	// Mobile has no local roots or home-relative paths to normalize.
	cfg := config.Default()
	if _, err := toml.DecodeFile(path, cfg); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	cfg.Roots = nil
	cfg.RemoteServer = config.RemoteServerConfig{}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	for _, h := range cfg.Hosts {
		if h.Kind != config.HostKindPeer || h.CertFingerprint == "" {
			return nil, errors.New("Only paired peer hosts are supported on mobile.")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Controller{ctx: ctx, cancel: cancel, path: path, cfg: *cfg, updates: make(chan struct{}, 1)}
	c.foreground, c.stopForeground = context.WithCancel(ctx)
	opts := remote.Options{RemoteOnly: true, Config: cfg, AuthStoreDir: filepath.Join(dir, "remote_auth"), Callbacks: remote.Callbacks{
		OnHostsChanged: func([]remote.HostSnapshot) { c.hostsChanged() },
		OnRepoChanged:  c.repoChanged, AskPass: c.askPass,
	}}
	if Secrets != nil {
		opts.ClientKeys = deviceKeys{Secrets.Get, Secrets.Set, SecretNotFound}
	}
	c.mgr = remote.NewManager(opts)
	c.state.Hosts = visibleHostSnapshots(c.mgr.Snapshots())
	c.state.Pinned = pins(*cfg)
	c.tasks.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.updates:
				if changed != nil && ctx.Err() == nil {
					changed()
				}
			}
		}
	})
	c.mgr.Start(ctx)
	return c, nil
}

func (c *Controller) Snapshot() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.state
	if s.Busy != "" {
		s.CanWrite, s.CanPush, s.CanAmend = false, false, false
	}
	return s
}
func (c *Controller) notify() {
	select {
	case c.updates <- struct{}{}:
	default:
	}
}
func (c *Controller) next() uint64 { c.serial++; return c.serial }

func (c *Controller) invalidate() {
	s := &c.state
	if c.historyCancel != nil {
		c.historyCancel()
	}
	if c.detailCancel != nil {
		c.detailCancel()
	}
	if c.headMsgCancel != nil {
		c.headMsgCancel()
	}
	if c.conflictCancel != nil {
		c.conflictCancel()
	}
	if c.readCancel != nil {
		c.readCancel()
	}
	if c.fileCancel != nil {
		c.fileCancel()
	}
	c.fileID, c.historyID, c.detailID, c.headMsgID, c.conflictID, c.watchID = c.next(), c.next(), c.next(), c.next(), c.next(), c.next()
	c.loadingGraph, c.loadingDetail = false, false
	s.Target.Version = c.next()
	s.Loading, s.LoadingDiff, s.LoadingHistory = false, false, false
	s.LoadingCommitSHA = ""
	s.ConflictCheckRequest, s.ConflictCheck, s.ConflictCheckLoading = nil, nil, false
	s.CanWrite, s.CanPush, s.CanAmend = false, false, false
	c.cancelPrompt()
}

// invalidateReview revokes pending write confirmations on a same-HEAD
// background refresh without canceling an in-flight history or detail load.
func (c *Controller) invalidateReview() {
	s := &c.state
	if c.readCancel != nil {
		c.readCancel()
	}
	c.watchID = c.next()
	s.Target.Version = c.next()
	s.Loading = false
	s.CanWrite, s.CanPush, s.CanAmend = false, false, false
	c.cancelPrompt()
}

func (c *Controller) Pause() {
	c.life.Lock()
	defer c.life.Unlock()
	c.mu.Lock()
	if c.paused || c.ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	c.paused = true
	c.stopForeground()
	if c.stopWrite != nil {
		c.stopWrite()
	}
	if c.stopEdit != nil {
		c.stopEdit()
	}
	c.invalidate()
	c.uri, c.state.Invitation = "", nil
	c.mu.Unlock()
	c.mgr.Pause()
	c.notify()
}

func (c *Controller) ResumeNow() {
	c.life.Lock()
	defer c.life.Unlock()
	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	if c.paused {
		c.paused = false
		c.foreground, c.stopForeground = context.WithCancel(c.ctx)
		if c.state.Busy == "" && c.service != nil {
			c.reload()
		}
	} else if c.readable(c.state.Target) {
		// An activation or a network change while already in the
		// foreground must not revoke a still-current confirmation.
		c.watchID = c.next()
		c.readReview(true)
	}
	c.mu.Unlock()
	c.mgr.ResumeNow()
}

func (c *Controller) Close() {
	c.life.Lock()
	defer c.life.Unlock()
	c.mu.Lock()
	c.cancel()
	c.invalidate()
	c.uri, c.state.Invitation = "", nil
	c.mu.Unlock()
	c.mgr.Close()
	c.tasks.Wait()
}

func visibleHostSnapshots(all []remote.HostSnapshot) []remote.HostSnapshot {
	visible := make([]remote.HostSnapshot, 0, len(all))
	for _, h := range all {
		if !h.IsDisabled() {
			visible = append(visible, h)
		}
	}
	return visible
}

func (c *Controller) clearRemovedSelectionLocked() {
	s := &c.state
	busy := s.Busy
	*s = State{
		Hosts:      s.Hosts,
		Pinned:     s.Pinned,
		Invitation: s.Invitation,
		Committed:  s.Committed,
		Busy:       busy,
	}
	c.service = nil
	c.pendingDeniedRetry = false
	c.retriedDeniedForSvc = false
	c.review = review{}
	c.graphReady = false
	c.historyRawSkip = 0
	c.invalidate()
}

func (c *Controller) hostsChanged() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	s := &c.state
	s.Hosts = visibleHostSnapshots(c.mgr.Snapshots())
	if s.Target.Key.HostID != "" {
		if _, ok := hostSnapshotByID(s.Hosts, s.Target.Key.HostID); !ok {
			c.clearRemovedSelectionLocked()
			c.notify()
			return
		}
	}
	if svc := c.mgr.ServicesForHost(s.Target.Key.HostID); svc != c.service {
		c.service = svc
		c.pendingDeniedRetry = false
		c.retriedDeniedForSvc = false
		c.invalidate()
		if svc != nil && !c.paused && s.Busy == "" {
			c.reload()
		}
	} else if c.pendingDeniedRetry && !c.retriedDeniedForSvc && svc != nil && !c.paused && s.Busy == "" {
		if snap, ok := hostSnapshotByID(s.Hosts, s.Target.Key.HostID); ok && snap.ScanGen > 0 {
			c.pendingDeniedRetry = false
			if hostHasWorktreePath(snap, s.Target.Key.Path) {
				c.retriedDeniedForSvc = true
				s.Error, s.ErrorDiagnosis = "", nil
				s.Loading = true
				c.readReview(false)
			}
		}
	}
	c.notify()
}

func hostSnapshotByID(hosts []remote.HostSnapshot, id string) (remote.HostSnapshot, bool) {
	for _, h := range hosts {
		if h.Meta.ID == id {
			return h, true
		}
	}
	return remote.HostSnapshot{}, false
}

func hostHasWorktreePath(snap remote.HostSnapshot, targetPath string) bool {
	if targetPath == "" {
		return false
	}
	for _, r := range snap.Repos {
		if r.Path == targetPath {
			return true
		}
		for _, wt := range r.Worktrees {
			if wt.Path == targetPath && !wt.IsPrunable {
				return true
			}
		}
	}
	return false
}

func (c *Controller) repoChanged(id, path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.state
	if s.Target.Key != (app.RepoKey{HostID: id, Path: path}) || !c.readable(s.Target) {
		return
	}
	// Watcher events can arrive after our post-write refresh. Only invalidate
	// the displayed selection if the reviewed state actually changed.
	c.watchID = c.next()
	c.readReview(true)
}

func (c *Controller) preview(uri string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state.Busy != "" || c.paused || c.ctx.Err() != nil {
		return
	}
	c.uri, c.state.Invitation, c.state.Error = "", nil, ""
	defer c.notify()
	if uri == "" {
		return
	}
	p, err := remote.ParseInvite(uri)
	if err != nil {
		c.state.Error = "Invalid pairing invite."
		return
	}
	c.uri = uri
	c.state.Invitation = &Invitation{ID: c.next(), Address: p.Address, Fingerprint: p.Fingerprint}
}

const relayPinPrefix = "@relay:"

func parseRelayPin(entry string) (targetID, repoPath string, ok bool) {
	rest, found := strings.CutPrefix(entry, relayPinPrefix)
	if !found {
		return "", "", false
	}
	targetID, repoPath, found = strings.Cut(rest, ":")
	if !found || targetID == "" || targetID == app.LocalHostID || strings.ContainsRune(targetID, ':') {
		return "", "", false
	}
	if !strings.HasPrefix(repoPath, "/") {
		return "", "", false
	}
	return targetID, repoPath, true
}

func formatRelayPin(targetID, repoPath string) (string, bool) {
	if targetID == "" || targetID == app.LocalHostID || strings.ContainsRune(targetID, ':') || !strings.HasPrefix(repoPath, "/") {
		return "", false
	}
	return relayPinPrefix + targetID + ":" + repoPath, true
}

func pins(cfg config.Config) map[app.RepoKey]bool {
	out := map[app.RepoKey]bool{}
	for _, h := range cfg.Hosts {
		for _, entry := range h.PinnedRepos {
			if strings.HasPrefix(entry, relayPinPrefix) {
				if targetID, repoPath, ok := parseRelayPin(entry); ok {
					out[app.RepoKey{HostID: remote.RelayHostID(h.ID, targetID), Path: repoPath}] = true
				}
				continue
			}
			out[app.RepoKey{HostID: h.ID, Path: entry}] = true
		}
	}
	return out
}

// Host edits are serialized with writes. Only publish configuration after the atomic save.
func (c *Controller) edit(name string, invitation uint64, fn func(context.Context, *config.Config, string) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.state
	if c.paused || c.ctx.Err() != nil || s.Busy != "" {
		return
	}
	uri := ""
	if name == "Pair" {
		if s.Invitation == nil || s.Invitation.ID != invitation {
			return
		}
		uri, c.uri, s.Invitation = c.uri, "", nil
	}
	cfg := c.cfg.Clone()
	priorHosts := len(cfg.Hosts)
	s.Busy, s.Error, s.Notice = name, "", ""
	c.notify()
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	c.stopEdit = cancel
	c.tasks.Go(func() {
		defer cancel()
		err := fn(ctx, &cfg, uri)
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = config.Save(c.path, &cfg)
		}
		if err == nil {
			c.mgr.SyncConfig(&cfg)
			if name == "Pair" {
				// An existing host may still be waiting in backoff after key loss.
				// Reconnect that host only. Never resume a paused manager here.
				p, _ := remote.ParseInvite(uri)
				for _, host := range cfg.Hosts {
					if host.CertFingerprint == p.Fingerprint && c.mgr.ServicesForHost(host.ID) == nil && len(cfg.Hosts) == priorHosts {
						c.mgr.ReconnectHost(host.ID)
					}
				}
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		s.Busy = ""
		c.stopEdit = nil
		if err != nil {
			s.Error = err.Error()
		} else {
			c.cfg = cfg
			s.Pinned = pins(cfg)
			if key := s.Target.Key; key.HostID != "" {
				if snap, ok := c.mgr.Snapshot(key.HostID); !ok || snap.IsDisabled() {
					c.selectLocked(app.RepoKey{})
				} else if !s.CanWrite && !s.Loading {
					c.reload()
				}
			}
		}
		c.notify()
	})
}

func (c *Controller) pair(id uint64, name string, roots []string) {
	roots = slices.Clone(roots)
	c.edit("Pair", id, func(ctx context.Context, cfg *config.Config, uri string) error {
		if strings.ContainsAny(name, "\r\n\x00") || slices.ContainsFunc(roots, func(root string) bool { return strings.TrimSpace(root) == "" || strings.ContainsAny(root, "\r\n\x00") }) {
			return errors.New("Invalid host name or folder.")
		}
		h, err := c.mgr.PairPeer(ctx, uri, strings.TrimSpace(name), cfg.Hosts)
		if err != nil {
			if errors.Is(err, remote.ErrClientIdentity) {
				return err
			}
			return errors.New("Pairing failed. Check the address, fingerprint and invite expiration.")
		}
		h.Roots = roots
		for i, prior := range cfg.Hosts {
			if prior.CertFingerprint == h.CertFingerprint {
				prior.Address, prior.Enabled = h.Address, true
				if len(roots) > 0 {
					prior.Roots = roots
				}
				if strings.TrimSpace(name) != "" {
					prior.Name = h.Name
				}
				cfg.Hosts[i] = prior
				return nil
			}
		}
		// A reused display name must never inherit another machine's drafts.
		h.ID = remote.GenerateHostID("peer-"+strings.TrimPrefix(h.CertFingerprint, "sha256:"), cfg.Hosts)
		cfg.Hosts = append(cfg.Hosts, h)
		return nil
	})
}

func (c *Controller) removeHost(id string) {
	c.edit("Remove", 0, func(_ context.Context, cfg *config.Config, _ string) error {
		if _, _, isRelay := remote.ParseRelayHostID(id); isRelay {
			return errors.New("Relayed hosts are managed on the paired computer. You can't remove them individually here.")
		}
		cfg.Hosts = slices.DeleteFunc(cfg.Hosts, func(h config.HostConfig) bool { return h.ID == id })
		return nil
	})
}

func (c *Controller) pin(key app.RepoKey) {
	c.edit("Pin", 0, func(_ context.Context, cfg *config.Config, _ string) error {
		if key.Path == "" {
			return errStale
		}
		targetHostID := key.HostID
		entry := key.Path
		if parentID, targetID, isRelay := remote.ParseRelayHostID(key.HostID); isRelay {
			formatted, ok := formatRelayPin(targetID, key.Path)
			if !ok {
				return errStale
			}
			targetHostID = parentID
			entry = formatted
		}
		for i, h := range cfg.Hosts {
			if h.ID != targetHostID {
				continue
			}
			paths := h.PinnedRepos
			if j := slices.Index(paths, entry); j >= 0 {
				paths = slices.Delete(paths, j, j+1)
			} else {
				paths = append(paths, entry)
			}
			cfg.Hosts[i].PinnedRepos = paths
			return nil
		}
		return errStale
	})
}

func (c *Controller) refresh(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paused || c.ctx.Err() != nil || c.state.Busy != "" {
		return
	}
	if id == "" || id == c.state.Target.Key.HostID {
		c.pendingDeniedRetry = false
		c.retriedDeniedForSvc = false
		c.state.Error = ""
		c.reload()
	}
	target := c.state.Target
	foreground := c.foreground
	for _, h := range c.state.Hosts {
		if (id != "" && h.Meta.ID != id) || h.Status != app.HostOnline {
			continue
		}
		c.tasks.Go(func() {
			ctx, cancel := context.WithTimeout(foreground, time.Minute)
			defer cancel()
			if _, err := c.mgr.RefreshHost(ctx, h.Meta.ID); err != nil {
				c.mu.Lock()
				defer c.mu.Unlock()
				if foreground.Err() == nil && c.state.Busy == "" && c.state.Target == target && !c.paused && (target.Key.HostID == h.Meta.ID || target.Key.HostID == "") {
					c.state.Error = fmt.Sprintf("Could not refresh %s.", h.Meta.Name)
					c.notify()
				}
			}
		})
	}
}

func (c *Controller) reconnect(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paused || c.ctx.Err() != nil || c.state.Busy != "" {
		return
	}
	if id == c.state.Target.Key.HostID {
		c.invalidate()
	}
	ctx := c.foreground
	c.tasks.Go(func() {
		if ctx.Err() == nil {
			c.mgr.ReconnectHost(id)
		}
	})
}

func (c *Controller) cancelPrompt() {
	if c.answer != nil {
		c.answer <- gitexec.AskPassResponse{Cancelled: true}
		c.answer = nil
	}
	c.state.Prompt = nil
}

func (c *Controller) answerPrompt(id uint64, value string, cancel bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p := c.state.Prompt; p != nil && p.ID == id {
		if c.service == nil || c.service != c.mgr.ServicesForHost(p.HostID) {
			cancel = true
		}
		if cancel {
			value = ""
		}
		c.answer <- gitexec.AskPassResponse{Value: value, Cancelled: cancel}
		c.answer, c.state.Prompt = nil, nil
		c.notify()
	}
}

func (c *Controller) askPass(ctx context.Context, id, name, action string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
	c.mu.Lock()
	s := &c.state
	cancelled := gitexec.AskPassResponse{Cancelled: true}
	if c.paused || c.ctx.Err() != nil || ctx.Err() != nil || c.answer != nil ||
		s.Target.Key.HostID != id || s.Busy != action || c.service == nil || c.service != c.mgr.ServicesForHost(id) ||
		!slices.Contains([]string{"Fetch", "Pull", "Push", "LFS Pull"}, action) {
		c.mu.Unlock()
		return cancelled, nil
	}
	ch := make(chan gitexec.AskPassResponse, 1)
	c.answer = ch
	_, secret := gitexec.ClassifyAskPassPrompt(req.Prompt)
	s.Prompt = &Prompt{ID: c.next(), HostID: id, HostName: name, Action: action, Text: req.Prompt, Secret: secret || req.IsSecret}
	c.notify()
	c.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-c.ctx.Done():
	case resp := <-ch:
		if ctx.Err() == nil {
			return resp, nil
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answer == ch {
		c.cancelPrompt()
		c.notify()
	}
	return cancelled, nil
}
