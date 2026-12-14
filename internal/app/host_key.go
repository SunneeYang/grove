package app

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"grove/internal/core/model"
)

const LocalHostID = "local"

type HostKind string

const (
	HostKindLocal HostKind = "local"
	HostKindPeer  HostKind = "peer"
	HostKindSSH   HostKind = "ssh"
)

type HostStatus string

const (
	HostOnline        HostStatus = "online"
	HostConnecting    HostStatus = "connecting"
	HostBootstrapping HostStatus = "bootstrapping"
	HostReconnecting  HostStatus = "reconnecting"
	HostOffline       HostStatus = "offline"
	HostError         HostStatus = "error"
)

type HostMeta struct {
	ID              string
	Name            string
	Kind            HostKind
	OS              string
	Arch            string
	PathSep         string
	Version         string
	ProtocolVersion int
	DaemonManaged   string
	Address         string
	RelayParentID   string
	RelayParentName string
}

// IsVersionBehind reports whether m.Version is a valid semver strictly older than localVer.
func (m HostMeta) IsVersionBehind(localVer string) bool {
	remote, ok := parseSemver(m.Version)
	if !ok {
		return false
	}
	local, ok := parseSemver(localVer)
	if !ok {
		return false
	}
	return compareSemver(remote, local) < 0
}

// RepoKey uniquely identifies a repository or worktree across hosts.
type RepoKey struct {
	HostID string
	Path   string
}

// String encodes RepoKey for map/cache keys; NUL cannot appear in valid file paths.
func (k RepoKey) String() string { return k.HostID + "\x00" + k.Path }

// ParseRepoKey decodes a RepoKey string. Legacy bare paths default to LocalHostID.
func ParseRepoKey(s string) RepoKey {
	if s == "" {
		return RepoKey{}
	}
	if hostID, path, ok := strings.Cut(s, "\x00"); ok {
		return RepoKey{HostID: hostID, Path: path}
	}
	return RepoKey{HostID: LocalHostID, Path: s}
}

// HostSession isolates per-host runtime state, services, repos, and watcher.
type HostSession struct {
	Meta           HostMeta
	Status         HostStatus
	LastError      string
	Services       *Services
	Repos          []model.RepoSummary
	ScanGen        uint64
	Watcher        *WatcherCoordinator
	HealthStatus   map[string]model.HealthStatus
	RepoOperations map[string]model.RepoOperationKind
}

func (s *HostSession) IsVersionBehind(localVer string) bool {
	if s == nil {
		return false
	}
	return s.Meta.IsVersionBehind(localVer)
}

func (s *HostSession) Clone() *HostSession {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Repos = cloneRepoSummaries(s.Repos)
	cp.HealthStatus = maps.Clone(s.HealthStatus)
	cp.RepoOperations = maps.Clone(s.RepoOperations)
	return &cp
}

func cloneRepoSummaries(repos []model.RepoSummary) []model.RepoSummary {
	if repos == nil {
		return nil
	}
	out := make([]model.RepoSummary, len(repos))
	for i, r := range repos {
		r.Worktrees = slices.Clone(r.Worktrees)
		out[i] = r
	}
	return out
}

// HostManager coordinates multiple independent HostSessions safely across goroutines.
// It is zero-value usable.
type HostManager struct {
	mu       sync.RWMutex
	sessions map[string]*HostSession
	order    []string
}

func NewHostManager() *HostManager {
	return &HostManager{sessions: make(map[string]*HostSession)}
}

// Register adds or replaces a HostSession keyed by session.Meta.ID.
// LocalHostID is always kept first in display order when present.
func (m *HostManager) Register(session *HostSession) {
	if m == nil || session == nil || session.Meta.ID == "" {
		return
	}
	stored := session.Clone()
	if stored.HealthStatus == nil {
		stored.HealthStatus = make(map[string]model.HealthStatus)
	}
	if stored.RepoOperations == nil {
		stored.RepoOperations = make(map[string]model.RepoOperationKind)
	}
	id := stored.Meta.ID

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions == nil {
		m.sessions = make(map[string]*HostSession)
	}
	_, exists := m.sessions[id]
	m.sessions[id] = stored
	if !exists {
		if id == LocalHostID {
			m.order = append([]string{id}, m.order...)
		} else {
			m.order = append(m.order, id)
		}
	}
}

// Get returns a race-free snapshot clone of the session for hostID.
func (m *HostManager) Get(hostID string) (*HostSession, bool) {
	if m == nil || hostID == "" {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[hostID]
	if !ok {
		return nil, false
	}
	return s.Clone(), true
}

// Services returns the Services snapshot for hostID, or nil if absent.
func (m *HostManager) Services(hostID string) *Services {
	if m == nil || hostID == "" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if s, ok := m.sessions[hostID]; ok {
		return s.Services
	}
	return nil
}

// Update mutates the session for hostID atomically under the write lock.
func (m *HostManager) Update(hostID string, fn func(*HostSession)) bool {
	if m == nil || hostID == "" || fn == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[hostID]
	if !ok {
		return false
	}
	fn(s)
	if s.HealthStatus == nil {
		s.HealthStatus = make(map[string]model.HealthStatus)
	}
	if s.RepoOperations == nil {
		s.RepoOperations = make(map[string]model.RepoOperationKind)
	}
	return true
}

func (m *HostManager) SetStatus(hostID string, status HostStatus, lastErr string) bool {
	return m.Update(hostID, func(s *HostSession) {
		s.Status = status
		s.LastError = lastErr
	})
}

func (m *HostManager) SetRepos(hostID string, repos []model.RepoSummary) bool {
	cloned := cloneRepoSummaries(repos)
	return m.Update(hostID, func(s *HostSession) {
		s.Repos = cloned
	})
}

// Remove unregisters hostID and returns the removed session for caller cleanup.
func (m *HostManager) Remove(hostID string) *HostSession {
	if m == nil || hostID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[hostID]
	if !ok {
		return nil
	}
	delete(m.sessions, hostID)
	m.order = slices.DeleteFunc(m.order, func(id string) bool { return id == hostID })
	return s
}

// List returns cloned snapshots of all sessions in display order.
func (m *HostManager) List() []*HostSession {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*HostSession, 0, len(m.order))
	for _, id := range m.order {
		if s, ok := m.sessions[id]; ok {
			out = append(out, s.Clone())
		}
	}
	return out
}

func (m *HostManager) IDs() []string {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.order)
}

func (m *HostManager) Len() int {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.sessions)
}

func (m *HostManager) HasRemoteHosts() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id := range m.sessions {
		if id != LocalHostID {
			return true
		}
	}
	return false
}

// CloseAll detaches all sessions and closes their watchers and services outside the lock.
func (m *HostManager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	detached := make([]*HostSession, 0, len(m.order))
	for _, id := range m.order {
		if s, ok := m.sessions[id]; ok {
			detached = append(detached, s)
		}
	}
	clear(m.sessions)
	m.order = nil
	m.mu.Unlock()

	for _, s := range detached {
		if s.Watcher != nil {
			s.Watcher.Close()
		}
		if s.Services != nil {
			s.Services.Close()
		}
	}
}

type semver struct {
	major, minor, patch int
	pre                 string
}

func parseSemver(v string) (semver, bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	if v == "" {
		return semver{}, false
	}
	if base, _, found := strings.Cut(v, "+"); found {
		v = base
	}
	core, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return semver{}, false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil || major < 0 {
		return semver{}, false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil || minor < 0 {
		return semver{}, false
	}
	var patch int
	if len(parts) == 3 {
		patch, err = strconv.Atoi(parts[2])
		if err != nil || patch < 0 {
			return semver{}, false
		}
	}
	return semver{major: major, minor: minor, patch: patch, pre: pre}, true
}

func compareSemver(a, b semver) int {
	if c := cmp.Compare(a.major, b.major); c != 0 {
		return c
	}
	if c := cmp.Compare(a.minor, b.minor); c != 0 {
		return c
	}
	if c := cmp.Compare(a.patch, b.patch); c != 0 {
		return c
	}
	if a.pre == b.pre {
		return 0
	}
	if a.pre == "" {
		return 1
	}
	if b.pre == "" {
		return -1
	}
	ap := strings.Split(a.pre, ".")
	bp := strings.Split(b.pre, ".")
	for i := range min(len(ap), len(bp)) {
		if ap[i] == bp[i] {
			continue
		}
		an, aErr := strconv.Atoi(ap[i])
		bn, bErr := strconv.Atoi(bp[i])
		switch {
		case aErr == nil && bErr == nil:
			return cmp.Compare(an, bn)
		case aErr == nil:
			return -1
		case bErr == nil:
			return 1
		default:
			return cmp.Compare(ap[i], bp[i])
		}
	}
	return cmp.Compare(len(ap), len(bp))
}
