package peer

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	inviteScheme       = "grove-pair"
	inviteSecretBytes  = 16 // 128-bit one-time pairing secret
	DefaultPairingTTL  = 120 * time.Second
	MaxPairingFailures = 3
)

// ErrInvalidInvite indicates a malformed or incomplete grove-pair:// URI.
var ErrInvalidInvite = errors.New("invalid pairing invite")

// ParsedInvite holds the validated components of a grove-pair:// URI.
type ParsedInvite struct {
	Address     string // host:port
	Fingerprint string // canonical "sha256:<lowercase-hex>"
	Secret      string // base64url-encoded 128-bit secret
	SecretBytes []byte // decoded 16-byte secret
}

// PairingWindowState describes the current state of a server's single-use pairing window.
type PairingWindowState struct {
	Active    bool
	InviteURI string
	ExpiresAt time.Time
}

// FingerprintToBase64URL converts a canonical "sha256:<hex>" fingerprint into unpadded base64url.
func FingerprintToBase64URL(fp string) (string, error) {
	canon, err := NormalizeFingerprint(fp)
	if err != nil {
		return "", err
	}
	raw, err := hex.DecodeString(strings.TrimPrefix(canon, fingerprintPrefix))
	if err != nil || len(raw) != sha256.Size {
		return "", errors.New("invalid sha256 fingerprint")
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// Base64URLToFingerprint converts an unpadded base64url-encoded 32-byte digest into "sha256:<lowercase-hex>".
func Base64URLToFingerprint(b64 string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(raw) != sha256.Size {
		return "", errors.New("fingerprint must be 32-byte base64url")
	}
	return fingerprintPrefix + hex.EncodeToString(raw), nil
}

// ShortFingerprint formats "sha256:9a3f...c81e" for compact UI display.
func ShortFingerprint(fp string) string {
	canon, err := NormalizeFingerprint(fp)
	if err != nil {
		return fp
	}
	h := strings.TrimPrefix(canon, fingerprintPrefix)
	return fingerprintPrefix + h[:4] + "…" + h[len(h)-4:]
}

// FormatInvite builds a single-copy grove-pair://<addr>?fp=<b64url>&s=<b64url> URI.
func FormatInvite(addr, fingerprint string, secret []byte) (string, error) {
	if err := validateInviteAddr(addr); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidInvite, err)
	}
	fpB64, err := FingerprintToBase64URL(fingerprint)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidInvite, err)
	}
	if len(secret) != inviteSecretBytes {
		return "", fmt.Errorf("%w: secret must be %d bytes", ErrInvalidInvite, inviteSecretBytes)
	}
	sB64 := base64.RawURLEncoding.EncodeToString(secret)
	return fmt.Sprintf("%s://%s?fp=%s&s=%s", inviteScheme, strings.TrimSpace(addr), fpB64, sB64), nil
}

// ParseInvite parses and strictly validates a grove-pair:// URI.
func ParseInvite(raw string) (ParsedInvite, error) {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil {
		return ParsedInvite{}, fmt.Errorf("%w: %v", ErrInvalidInvite, err)
	}
	if u.Scheme != inviteScheme {
		return ParsedInvite{}, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidInvite, u.Scheme)
	}
	if u.User != nil || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return ParsedInvite{}, fmt.Errorf("%w: unexpected userinfo, path, or fragment", ErrInvalidInvite)
	}
	if err := validateInviteAddr(u.Host); err != nil {
		return ParsedInvite{}, fmt.Errorf("%w: %v", ErrInvalidInvite, err)
	}

	q := u.Query()
	fpParam := q.Get("fp")
	sParam := q.Get("s")
	if fpParam == "" || sParam == "" {
		return ParsedInvite{}, fmt.Errorf("%w: missing fp or s parameter", ErrInvalidInvite)
	}
	fp, err := Base64URLToFingerprint(fpParam)
	if err != nil {
		return ParsedInvite{}, fmt.Errorf("%w: %v", ErrInvalidInvite, err)
	}
	secretBytes, err := base64.RawURLEncoding.DecodeString(sParam)
	if err != nil || len(secretBytes) != inviteSecretBytes {
		return ParsedInvite{}, fmt.Errorf("%w: secret must be 16-byte base64url", ErrInvalidInvite)
	}
	return ParsedInvite{
		Address:     u.Host,
		Fingerprint: fp,
		Secret:      base64.RawURLEncoding.EncodeToString(secretBytes),
		SecretBytes: secretBytes,
	}, nil
}

func validateInviteAddr(addr string) error {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return err
	}
	if host == "" {
		return errors.New("empty host")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("port must be 1..65535")
	}
	return nil
}

// PairingWindow manages at most one active single-use pairing invite for a server.
type PairingWindow struct {
	mu             sync.Mutex
	serverFP       string
	active         bool
	inviteURI      string
	secret         string
	expiresAt      time.Time
	failedAttempts int
	now            func() time.Time
}

// NewPairingWindow creates an inactive pairing window bound to serverFingerprint.
func NewPairingWindow(serverFingerprint string) *PairingWindow {
	return &PairingWindow{
		serverFP: serverFingerprint,
		now:      time.Now,
	}
}

// Open starts a new pairing window for addr with the given ttl (defaults to 120s).
// Any previously active window is immediately replaced.
func (w *PairingWindow) Open(addr string, ttl time.Duration) (PairingWindowState, error) {
	if ttl <= 0 {
		ttl = DefaultPairingTTL
	}
	secretBytes := make([]byte, inviteSecretBytes)
	if _, err := rand.Read(secretBytes); err != nil {
		return PairingWindowState{}, fmt.Errorf("generate pairing secret: %w", err)
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	uri, err := FormatInvite(addr, w.serverFP, secretBytes)
	if err != nil {
		return PairingWindowState{}, err
	}
	w.active = true
	w.inviteURI = uri
	w.secret = base64.RawURLEncoding.EncodeToString(secretBytes)
	w.expiresAt = w.now().Add(ttl)
	w.failedAttempts = 0

	return PairingWindowState{
		Active:    true,
		InviteURI: w.inviteURI,
		ExpiresAt: w.expiresAt,
	}, nil
}

// IsActive reports whether the pairing window is currently open and unexpired.
func (w *PairingWindow) IsActive() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.active {
		return false
	}
	if !w.now().Before(w.expiresAt) {
		w.clearLocked()
		return false
	}
	return true
}

// State returns a snapshot of the current pairing window.
func (w *PairingWindow) State() PairingWindowState {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.active {
		return PairingWindowState{}
	}
	if !w.now().Before(w.expiresAt) {
		w.clearLocked()
		return PairingWindowState{}
	}
	return PairingWindowState{
		Active:    true,
		InviteURI: w.inviteURI,
		ExpiresAt: w.expiresAt,
	}
}

// Verify checks secret in constant time against the active window.
// On success, the window is consumed (single-use) and returns true.
// After MaxPairingFailures (3) failed attempts, the window is immediately destroyed.
func (w *PairingWindow) Verify(secret string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.active {
		return false
	}
	if !w.now().Before(w.expiresAt) {
		w.clearLocked()
		return false
	}
	if subtle.ConstantTimeCompare([]byte(secret), []byte(w.secret)) == 1 {
		w.clearLocked()
		return true
	}
	w.failedAttempts++
	if w.failedAttempts >= MaxPairingFailures {
		w.clearLocked()
	}
	return false
}

// Cancel immediately closes and wipes any active pairing window.
func (w *PairingWindow) Cancel() {
	w.mu.Lock()
	w.clearLocked()
	w.mu.Unlock()
}

func (w *PairingWindow) clearLocked() {
	w.active = false
	w.inviteURI = ""
	w.secret = ""
	w.expiresAt = time.Time{}
	w.failedAttempts = 0
}
