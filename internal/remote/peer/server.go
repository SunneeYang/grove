package peer

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"grove/internal/remote/netscan"
)

const (
	DefaultMaxConns            = 32
	DefaultHandshakeRateLimit  = 40
	DefaultHandshakeRateWindow = 10 * time.Second
	DefaultPairingTimeout      = 5 * time.Second
	defaultHandshakeTimeout    = 10 * time.Second
	maxPairFrameBytes          = 4096
	maxClientNameRunes         = 128
	maxTrackedRateLimitIPs     = 1024
)

var (
	// ErrUntrustedClient is returned when a peer presents a certificate not in the trusted store.
	ErrUntrustedClient = errors.New("untrusted client certificate")
	// ErrFingerprintMismatch is returned when the remote server's TLS certificate fingerprint does not match the pinned fingerprint.
	ErrFingerprintMismatch = errors.New("server certificate fingerprint mismatch")
	// ErrPairingFailed is returned when the server rejects a pairing exchange.
	ErrPairingFailed = errors.New("pairing failed")
)

type pairRequest struct {
	Secret     string `json:"secret"`
	ClientName string `json:"client_name"`
}

type pairResponse struct {
	OK         bool   `json:"ok"`
	ServerName string `json:"server_name,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ServerConfig configures a Grove Peer mTLS server.
type ServerConfig struct {
	Store               *Store
	ServerName          string
	MaxConns            int
	HandshakeRateLimit  int
	HandshakeRateWindow time.Duration
	PairingTimeout      time.Duration
	OnConn              func(ctx context.Context, conn net.Conn, client TrustedClient)
}

// BindStatus reports whether a configured listen address bound cleanly.
type BindStatus struct {
	Address string
	Active  bool
	Error   string
}

// ActiveClient summarizes currently connected live sessions for a trusted client fingerprint.
type ActiveClient struct {
	Fingerprint string
	Name        string
	RemoteIP    string
	ConnectedAt time.Time
	ConnCount   int
}

type boundListener struct {
	configKey string // normalized requested host:port (empty for ephemeral :0)
	boundAddr string // actual OS-bound host:port
	ln        net.Listener
}

type liveConn struct {
	conn        *tls.Conn
	cancel      context.CancelFunc
	name        string
	remoteIP    string
	connectedAt time.Time
}

// Server listens on one or more local addresses with bidirectional TLS 1.3 mTLS,
// single-use pairing windows, connection caps, per-IP handshake rate limiting, and instant client revocation.
type Server struct {
	store            *Store
	pairing          *PairingWindow
	serverName       string
	maxConns         int
	pairingTimeout   time.Duration
	handshakeTimeout time.Duration
	onConn           func(ctx context.Context, conn net.Conn, client TrustedClient)
	limiter          *ipRateLimiter
	connSem          chan struct{}
	tlsConfig        *tls.Config

	mu          sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	stopped     bool
	listeners   []*boundListener
	statuses    []BindStatus
	activeConns map[string][]*liveConn

	wg                 sync.WaitGroup
	rejectedHandshakes atomic.Int64
}

// NewServer constructs a Peer mTLS server backed by cfg.Store.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.Store == nil {
		return nil, errors.New("peer server requires a non-nil Store")
	}
	serverCert, err := cfg.Store.ServerCertificate()
	if err != nil {
		return nil, fmt.Errorf("load server certificate: %w", err)
	}
	serverFP := CertFingerprint(serverCert.Leaf)

	serverName := strings.TrimSpace(cfg.ServerName)
	if serverName == "" {
		if h, err := os.Hostname(); err == nil && strings.TrimSpace(h) != "" {
			serverName = h
		} else {
			serverName = "Grove Host"
		}
	}
	maxConns := cfg.MaxConns
	if maxConns <= 0 {
		maxConns = DefaultMaxConns
	}
	rateLimit := cfg.HandshakeRateLimit
	if rateLimit <= 0 {
		rateLimit = DefaultHandshakeRateLimit
	}
	rateWindow := cfg.HandshakeRateWindow
	if rateWindow <= 0 {
		rateWindow = DefaultHandshakeRateWindow
	}
	pairingTimeout := cfg.PairingTimeout
	if pairingTimeout <= 0 {
		pairingTimeout = DefaultPairingTimeout
	}

	s := &Server{
		store:            cfg.Store,
		pairing:          NewPairingWindow(serverFP),
		serverName:       serverName,
		maxConns:         maxConns,
		pairingTimeout:   pairingTimeout,
		handshakeTimeout: defaultHandshakeTimeout,
		onConn:           cfg.OnConn,
		limiter:          newIPRateLimiter(rateLimit, rateWindow),
		connSem:          make(chan struct{}, maxConns),
		activeConns:      make(map[string][]*liveConn),
	}

	s.tlsConfig = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAnyClientCert,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return ErrUntrustedClient
			}
			if _, err := x509.ParseCertificate(rawCerts[0]); err != nil {
				return fmt.Errorf("invalid client certificate: %w", err)
			}
			fp := RawCertFingerprint(rawCerts[0])
			if s.store.IsTrusted(fp) {
				return nil
			}
			// Outside an active pairing window, reject unknown clients at the TLS handshake layer
			// before a single application byte is read.
			if s.pairing.IsActive() {
				return nil
			}
			s.rejectedHandshakes.Add(1)
			return ErrUntrustedClient
		},
	}

	return s, nil
}

// PairingWindow returns the server's single-use pairing window controller.
func (s *Server) PairingWindow() *PairingWindow {
	return s.pairing
}

// Store returns the underlying peer identity and trust store.
func (s *Server) Store() *Store {
	return s.store
}

// Start binds listeners on addrs (using defaultPort when an entry omits a port) and begins serving.
// Partial bind success is allowed: healthy listeners keep serving and per-address errors are returned in BindStatus.
func (s *Server) Start(addrs []string, defaultPort int) ([]BindStatus, error) {
	return s.Reconfigure(addrs, defaultPort)
}

// Reconfigure updates the active listeners to match addrs, keeping unchanged listeners open
// and returning per-address bind statuses.
func (s *Server) Reconfigure(addrs []string, defaultPort int) ([]BindStatus, error) {
	if defaultPort == 0 {
		defaultPort = DefaultPort
	}
	if len(addrs) == 0 {
		s.mu.Lock()
		old := s.listeners
		s.listeners = nil
		s.statuses = nil
		s.mu.Unlock()
		for _, bl := range old {
			_ = bl.ln.Close()
		}
		return nil, errors.New("no listen addresses specified")
	}

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil, errors.New("peer server is stopped")
	}
	if s.ctx == nil {
		s.ctx, s.cancel = context.WithCancel(context.Background())
	}
	existing := slices.Clone(s.listeners)
	s.mu.Unlock()

	existingByAddr := make(map[string]*boundListener, len(existing)*2)
	for _, bl := range existing {
		existingByAddr[bl.boundAddr] = bl
		if bl.configKey != "" {
			existingByAddr[bl.configKey] = bl
		}
	}

	var (
		newListeners []*boundListener
		statuses     []BindStatus
		seenExplicit = make(map[string]struct{})
		kept         = make(map[*boundListener]struct{})
		activeCount  int
	)

	for _, raw := range addrs {
		hostPort, _, err := netscan.ParseBindAddress(raw, defaultPort)
		if err != nil {
			statuses = append(statuses, BindStatus{
				Address: strings.TrimSpace(raw),
				Active:  false,
				Error:   err.Error(),
			})
			continue
		}

		_, portStr, _ := net.SplitHostPort(hostPort)
		isEphemeral := portStr == "0"
		if !isEphemeral {
			if _, dup := seenExplicit[hostPort]; dup {
				continue
			}
			seenExplicit[hostPort] = struct{}{}
			if bl, ok := existingByAddr[hostPort]; ok {
				if _, alreadyKept := kept[bl]; !alreadyKept {
					kept[bl] = struct{}{}
					newListeners = append(newListeners, bl)
					statuses = append(statuses, BindStatus{
						Address: bl.boundAddr,
						Active:  true,
					})
					activeCount++
					continue
				}
			}
		}

		ln, listenErr := net.Listen("tcp", hostPort)
		if listenErr != nil {
			statuses = append(statuses, BindStatus{
				Address: hostPort,
				Active:  false,
				Error:   listenErr.Error(),
			})
			continue
		}
		configKey := hostPort
		if isEphemeral {
			configKey = ""
		}
		bl := &boundListener{
			configKey: configKey,
			boundAddr: ln.Addr().String(),
			ln:        ln,
		}
		newListeners = append(newListeners, bl)
		statuses = append(statuses, BindStatus{
			Address: bl.boundAddr,
			Active:  true,
		})
		activeCount++

		s.wg.Add(1)
		go s.acceptLoop(bl.ln)
	}

	// Close removed listeners that are no longer part of the desired set.
	for _, bl := range existing {
		if _, keep := kept[bl]; !keep {
			_ = bl.ln.Close()
		}
	}

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		for _, bl := range newListeners {
			_ = bl.ln.Close()
		}
		return statuses, errors.New("peer server is stopped")
	}
	s.listeners = newListeners
	s.statuses = slices.Clone(statuses)
	s.mu.Unlock()

	if activeCount == 0 {
		return statuses, errors.New("failed to bind any listen address")
	}
	return statuses, nil
}

// BindStatuses returns a snapshot of the most recent bind statuses.
func (s *Server) BindStatuses() []BindStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.statuses)
}

// Stop closes all listeners and live client connections, cancels the pairing window, and waits for goroutines to exit.
func (s *Server) Stop() error {
	s.pairing.Cancel()

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		s.wg.Wait()
		return nil
	}
	s.stopped = true
	cancel := s.cancel
	listeners := s.listeners
	s.listeners = nil

	var conns []*liveConn
	for fp, list := range s.activeConns {
		conns = append(conns, list...)
		delete(s.activeConns, fp)
	}
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, bl := range listeners {
		_ = bl.ln.Close()
	}
	for _, lc := range conns {
		lc.cancel()
		_ = lc.conn.Close()
	}

	s.wg.Wait()
	return nil
}

// ActiveClients returns a deterministic snapshot of currently connected trusted clients grouped by fingerprint.
func (s *Server) ActiveClients() []ActiveClient {
	s.mu.Lock()
	out := make([]ActiveClient, 0, len(s.activeConns))
	for fp, list := range s.activeConns {
		if len(list) == 0 {
			continue
		}
		earliest := list[0].connectedAt
		latest := list[0]
		for _, lc := range list[1:] {
			if lc.connectedAt.Before(earliest) {
				earliest = lc.connectedAt
			}
			if lc.connectedAt.After(latest.connectedAt) {
				latest = lc
			}
		}
		out = append(out, ActiveClient{
			Fingerprint: fp,
			Name:        latest.name,
			RemoteIP:    latest.remoteIP,
			ConnectedAt: earliest,
			ConnCount:   len(list),
		})
	}
	s.mu.Unlock()

	slices.SortFunc(out, func(a, b ActiveClient) int {
		if !a.ConnectedAt.Equal(b.ConnectedAt) {
			if a.ConnectedAt.Before(b.ConnectedAt) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Fingerprint, b.Fingerprint)
	})
	return out
}

// RevokeClient removes fp from the trusted store and immediately disconnects all live connections for fp.
func (s *Server) RevokeClient(fp string) error {
	canon, err := NormalizeFingerprint(fp)
	if err != nil {
		return err
	}

	s.mu.Lock()
	revokeErr := s.store.Revoke(canon)
	conns := s.activeConns[canon]
	delete(s.activeConns, canon)
	s.mu.Unlock()

	for _, lc := range conns {
		lc.cancel()
		_ = lc.conn.Close()
	}
	return revokeErr
}

func (s *Server) acceptLoop(ln net.Listener) {
	defer s.wg.Done()
	for {
		rawConn, err := ln.Accept()
		if err != nil {
			return
		}
		remoteIP := extractRemoteIP(rawConn.RemoteAddr())
		if !s.limiter.Allow(remoteIP) {
			_ = rawConn.Close()
			continue
		}
		select {
		case s.connSem <- struct{}{}:
		default:
			_ = rawConn.Close()
			continue
		}
		s.wg.Add(1)
		go func(c net.Conn, ip string) {
			defer s.wg.Done()
			defer func() { <-s.connSem }()
			s.handleConn(c, ip)
		}(rawConn, remoteIP)
	}
}

func (s *Server) handleConn(rawConn net.Conn, remoteIP string) {
	tlsConn := tls.Server(rawConn, s.tlsConfig)
	defer tlsConn.Close()

	s.mu.Lock()
	baseCtx := s.ctx
	stopped := s.stopped
	s.mu.Unlock()
	if stopped || baseCtx == nil {
		return
	}

	hsCtx, hsCancel := context.WithTimeout(baseCtx, s.handshakeTimeout)
	err := tlsConn.HandshakeContext(hsCtx)
	hsCancel()
	if err != nil {
		return
	}

	state := tlsConn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return
	}
	clientFP := CertFingerprint(state.PeerCertificates[0])

	// Check trust under s.mu so RevokeClient cannot race between trust check and live-conn registration.
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	client, trusted := s.store.GetTrusted(clientFP)
	if trusted {
		connCtx, connCancel := context.WithCancel(baseCtx)
		lc := &liveConn{
			conn:        tlsConn,
			cancel:      connCancel,
			name:        client.Name,
			remoteIP:    remoteIP,
			connectedAt: time.Now().UTC(),
		}
		s.activeConns[clientFP] = append(s.activeConns[clientFP], lc)
		s.mu.Unlock()

		defer func() {
			connCancel()
			s.removeLiveConn(clientFP, lc)
		}()

		_ = s.store.TouchTrusted(clientFP, remoteIP)
		if updated, ok := s.store.GetTrusted(clientFP); ok {
			client = updated
		}
		if s.onConn != nil {
			s.onConn(connCtx, tlsConn, client)
		}
		return
	}
	s.mu.Unlock()

	// Untrusted client reached here only because a pairing window was open during handshake.
	s.handlePairingConn(tlsConn, clientFP, remoteIP)
}

func (s *Server) handlePairingConn(conn *tls.Conn, clientFP, remoteIP string) {
	_ = conn.SetDeadline(time.Now().Add(s.pairingTimeout))

	var req pairRequest
	if err := readPairFrame(conn, &req); err != nil {
		return
	}
	if !s.pairing.Verify(req.Secret) {
		_ = writePairFrame(conn, pairResponse{
			OK:    false,
			Error: "invalid or expired pairing secret",
		})
		return
	}

	clientName := sanitizeClientName(req.ClientName)
	now := time.Now().UTC()
	err := s.store.AddTrusted(TrustedClient{
		Name:         clientName,
		Fingerprint:  clientFP,
		PairedAt:     now,
		LastSeenAt:   now,
		LastRemoteIP: remoteIP,
	})
	if err != nil {
		_ = writePairFrame(conn, pairResponse{
			OK:    false,
			Error: "failed to persist trusted client",
		})
		return
	}

	_ = writePairFrame(conn, pairResponse{
		OK:         true,
		ServerName: s.serverName,
	})
}

func (s *Server) removeLiveConn(fp string, target *liveConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.activeConns[fp]
	for i, lc := range list {
		if lc == target {
			list = slices.Delete(list, i, i+1)
			break
		}
	}
	if len(list) == 0 {
		delete(s.activeConns, fp)
	} else {
		s.activeConns[fp] = list
	}
}

func sanitizeClientName(name string) string {
	cleaned := strings.TrimSpace(name)
	if cleaned == "" {
		return "Grove Client"
	}
	runes := []rune(cleaned)
	if len(runes) > maxClientNameRunes {
		return string(runes[:maxClientNameRunes])
	}
	return cleaned
}

func extractRemoteIP(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	return host
}

func writePairFrame(w io.Writer, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > maxPairFrameBytes {
		return errors.New("pairing frame size out of bounds")
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

func readPairFrame(r io.Reader, dst any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > maxPairFrameBytes {
		return fmt.Errorf("invalid pairing frame length %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	return json.Unmarshal(buf, dst)
}

// ipRateLimiter enforces a bounded per-IP sliding window limit on incoming TLS handshakes.
type ipRateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string][]time.Time
	now     func() time.Time
}

func newIPRateLimiter(limit int, window time.Duration) *ipRateLimiter {
	return &ipRateLimiter{
		limit:   limit,
		window:  window,
		entries: make(map[string][]time.Time),
		now:     time.Now,
	}
}

func (l *ipRateLimiter) Allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	cutoff := now.Add(-l.window)

	if len(l.entries) > maxTrackedRateLimitIPs {
		for k, times := range l.entries {
			kept := pruneTimes(times, cutoff)
			if len(kept) == 0 {
				delete(l.entries, k)
			} else {
				l.entries[k] = kept
			}
		}
	}

	times := pruneTimes(l.entries[ip], cutoff)
	if len(times) >= l.limit {
		l.entries[ip] = times
		return false
	}
	l.entries[ip] = append(times, now)
	return true
}

func pruneTimes(times []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(times) && !times[i].After(cutoff) {
		i++
	}
	if i == 0 {
		return times
	}
	return append(times[:0], times[i:]...)
}
