package peer

import (
	"cmp"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultPort is the default TCP port for Grove Peer mTLS listeners.
	DefaultPort = 29418

	fingerprintPrefix = "sha256:"

	serverCertFile     = "server-cert.pem"
	serverKeyFile      = "server-key.pem"
	clientCertFile     = "client-cert.pem"
	clientKeyFile      = "client-key.pem"
	trustedClientsFile = "trusted_clients.json"
)

// TrustedClient records a paired peer client pinned by its TLS certificate fingerprint.
type TrustedClient struct {
	ClientID     string    `json:"client_id"`
	Name         string    `json:"name"`
	Fingerprint  string    `json:"fingerprint"`
	PairedAt     time.Time `json:"paired_at"`
	LastSeenAt   time.Time `json:"last_seen_at"`
	LastRemoteIP string    `json:"last_remote_ip,omitempty"`
}

// Store persists Grove Peer Ed25519 certificates and trusted client fingerprints under a 0700 directory.
type Store struct {
	keys    KeyStore
	mu      sync.RWMutex
	dir     string
	server  *tls.Certificate
	client  *tls.Certificate
	trusted map[string]TrustedClient // keyed by canonical "sha256:<lowercase-hex>"
}

// DefaultAuthDir returns ~/.config/grove/remote_auth.
func DefaultAuthDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".config", "grove", "remote_auth"), nil
}

// OpenStore opens or initializes a peer auth store rooted at dir (defaults to DefaultAuthDir when empty).
func OpenStore(dir string) (*Store, error) { return OpenStoreWithKeys(dir, nil) }

// KeyStore stores the client private key in a platform credential vault.
type KeyStore interface {
	Get(string) ([]byte, error)
	Set(string, []byte) error
}

// OpenStoreWithKeys never writes the client private key to disk when keys is set.
func OpenStoreWithKeys(dir string, keys KeyStore) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		var err error
		dir, err = DefaultAuthDir()
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create peer auth dir %q: %w", dir, err)
	}
	// Tighten permissions if the directory pre-existed with looser mode.
	_ = os.Chmod(dir, 0o700)

	s := &Store{
		keys:    keys,
		dir:     dir,
		trusted: make(map[string]TrustedClient),
	}
	if err := s.loadTrustedLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

// Dir returns the root directory of the auth store.
func (s *Store) Dir() string {
	return s.dir
}

// CertFingerprint returns the canonical "sha256:<lowercase-hex>" fingerprint of cert.
func CertFingerprint(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	return RawCertFingerprint(cert.Raw)
}

// RawCertFingerprint returns the canonical "sha256:<lowercase-hex>" fingerprint of raw ASN.1 DER bytes.
func RawCertFingerprint(rawDER []byte) string {
	sum := sha256.Sum256(rawDER)
	return fingerprintPrefix + hex.EncodeToString(sum[:])
}

// NormalizeFingerprint validates and canonicalizes a "sha256:<64-hex>" fingerprint to lowercase.
func NormalizeFingerprint(fp string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(fp))
	hexPart, ok := strings.CutPrefix(s, fingerprintPrefix)
	if !ok {
		return "", fmt.Errorf("fingerprint must start with %q", fingerprintPrefix)
	}
	raw, err := hex.DecodeString(hexPart)
	if err != nil || len(raw) != sha256.Size {
		return "", errors.New("fingerprint must be 32-byte sha256 hex")
	}
	return fingerprintPrefix + hex.EncodeToString(raw), nil
}

// ServerCertificate loads or auto-generates the server's Ed25519 self-signed certificate.
func (s *Store) ServerCertificate() (tls.Certificate, error) {
	return s.loadOrCreateCert(&s.server, serverCertFile, serverKeyFile, "grove-peer-server", x509.ExtKeyUsageServerAuth, false)
}

// ClientCertificate loads or auto-generates the client's Ed25519 self-signed certificate.
func (s *Store) ClientCertificate() (tls.Certificate, error) {
	return s.loadOrCreateCert(&s.client, clientCertFile, clientKeyFile, "grove-peer-client", x509.ExtKeyUsageClientAuth, false)
}

// ServerFingerprint returns the canonical SHA-256 fingerprint of the server certificate.
func (s *Store) ServerFingerprint() (string, error) {
	cert, err := s.ServerCertificate()
	if err != nil {
		return "", err
	}
	return CertFingerprint(cert.Leaf), nil
}

// ClientFingerprint returns the canonical SHA-256 fingerprint of the client certificate.
func (s *Store) ClientFingerprint() (string, error) {
	cert, err := s.ClientCertificate()
	if err != nil {
		return "", err
	}
	return CertFingerprint(cert.Leaf), nil
}

// ErrClientIdentity never wraps credential provider messages. These can
// contain key material and the error is also visible on reconnect.
var ErrClientIdentity = errors.New("Device key storage error")

// preparePairing permits replacing a lost identity only as part of an
// explicit pairing. Background reconnects must leave an orphaned cert alone.
func (s *Store) preparePairing() error {
	_, err := s.loadOrCreateCert(&s.client, clientCertFile, clientKeyFile, "grove-peer-client", x509.ExtKeyUsageClientAuth, true)
	return err
}

func (s *Store) loadOrCreateCert(slot **tls.Certificate, certName, keyName, commonName string, extUsage x509.ExtKeyUsage, pairing bool) (tls.Certificate, error) {
	s.mu.RLock()
	if *slot != nil {
		c := **slot
		s.mu.RUnlock()
		return c, nil
	}
	s.mu.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	if *slot != nil {
		return **slot, nil
	}

	certPath := filepath.Join(s.dir, certName)
	keyPath := filepath.Join(s.dir, keyName)

	certPEM, certErr := os.ReadFile(certPath)
	var keyPEM []byte
	var keyErr error
	secure := keyName == clientKeyFile && s.keys != nil
	if secure {
		if certErr != nil && !errors.Is(certErr, fs.ErrNotExist) {
			return tls.Certificate{}, fmt.Errorf("%w: could not read the device certificate", ErrClientIdentity)
		}
		keyPEM, keyErr = s.keys.Get(keyName)
		if keyErr != nil {
			if !errors.Is(keyErr, fs.ErrNotExist) {
				return tls.Certificate{}, fmt.Errorf("%w: could not read the private key. Unlock your device and try again.", ErrClientIdentity)
			}
			if certErr == nil && !pairing {
				return tls.Certificate{}, fmt.Errorf("%w: missing private key. Please scan the QR code again to pair.", ErrClientIdentity)
			}
		}
	} else {
		keyPEM, keyErr = os.ReadFile(keyPath)
	}
	if certErr == nil && keyErr == nil {
		pair, err := parseTLSCertPair(certPEM, keyPEM)
		if err != nil {
			if secure {
				return tls.Certificate{}, fmt.Errorf("%w: the certificate and private key do not match", ErrClientIdentity)
			}
			return tls.Certificate{}, fmt.Errorf("load %s: %w", certName, err)
		}
		*slot = &pair
		return pair, nil
	}
	if (certErr != nil && !errors.Is(certErr, fs.ErrNotExist)) || (keyErr != nil && !errors.Is(keyErr, fs.ErrNotExist)) {
		return tls.Certificate{}, fmt.Errorf("read %s/%s: %w", certName, keyName, errors.Join(certErr, keyErr))
	}

	// The vault may survive an uninstall. Reissue the missing public
	// certificate from that key without ever overwriting a live identity.
	var priv ed25519.PrivateKey
	if secure && keyErr == nil {
		block, _ := pem.Decode(keyPEM)
		if block != nil {
			key, _ := x509.ParsePKCS8PrivateKey(block.Bytes)
			priv, _ = key.(ed25519.PrivateKey)
		}
		if len(priv) != ed25519.PrivateKeySize {
			return tls.Certificate{}, fmt.Errorf("%w: invalid private key format", ErrClientIdentity)
		}
	}
	certPEM, keyPEM, pair, err := generateEd25519Cert(commonName, extUsage, priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	if secure {
		if priv == nil && s.keys.Set(keyName, keyPEM) != nil {
			return tls.Certificate{}, fmt.Errorf("%w: could not save the private key. Check secure storage on your device.", ErrClientIdentity)
		}
	} else {
		err = writeFileAtomic(keyPath, keyPEM, 0o600)
	}
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("write %s: %w", keyName, err)
	}
	if err := writeFileAtomic(certPath, certPEM, 0o600); err != nil {
		if secure {
			return tls.Certificate{}, fmt.Errorf("%w: could not save the device certificate", ErrClientIdentity)
		}
		return tls.Certificate{}, fmt.Errorf("write %s: %w", certName, err)
	}
	*slot = &pair
	return pair, nil
}

func parseTLSCertPair(certPEM, keyPEM []byte) (tls.Certificate, error) {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, err
	}
	if len(pair.Certificate) == 0 {
		return tls.Certificate{}, errors.New("empty certificate chain")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return tls.Certificate{}, err
	}
	pair.Leaf = leaf
	return pair, nil
}

func generateEd25519Cert(commonName string, extUsage x509.ExtKeyUsage, priv ed25519.PrivateKey) (certPEM, keyPEM []byte, pair tls.Certificate, err error) {
	if priv == nil {
		_, priv, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, nil, tls.Certificate{}, fmt.Errorf("generate ed25519 key: %w", err)
		}
	}
	pub := priv.Public()
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, nil, tls.Certificate{}, fmt.Errorf("generate serial: %w", err)
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{extUsage},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return nil, nil, tls.Certificate{}, fmt.Errorf("create x509 certificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, nil, tls.Certificate{}, fmt.Errorf("marshal private key: %w", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	pair, err = parseTLSCertPair(certPEM, keyPEM)
	if err != nil {
		return nil, nil, tls.Certificate{}, err
	}
	return certPEM, keyPEM, pair, nil
}

// AddTrusted pins a trusted client certificate fingerprint and persists trusted_clients.json atomically.
func (s *Store) AddTrusted(client TrustedClient) error {
	fp, err := NormalizeFingerprint(client.Fingerprint)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	client.Fingerprint = fp
	if strings.TrimSpace(client.ClientID) == "" {
		client.ClientID = strings.TrimPrefix(fp, fingerprintPrefix)[:16]
	}
	if strings.TrimSpace(client.Name) == "" {
		client.Name = "Grove Client"
	}
	if client.PairedAt.IsZero() {
		client.PairedAt = now
	}
	if client.LastSeenAt.IsZero() {
		client.LastSeenAt = client.PairedAt
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	prev, existed := s.trusted[fp]
	s.trusted[fp] = client
	if err := s.saveTrustedLocked(); err != nil {
		if existed {
			s.trusted[fp] = prev
		} else {
			delete(s.trusted, fp)
		}
		return err
	}
	return nil
}

// IsTrusted reports whether fingerprint is currently pinned in the store.
func (s *Store) IsTrusted(fingerprint string) bool {
	fp, err := NormalizeFingerprint(fingerprint)
	if err != nil {
		return false
	}
	s.mu.RLock()
	_, ok := s.trusted[fp]
	s.mu.RUnlock()
	return ok
}

// GetTrusted returns the TrustedClient record for fingerprint, if present.
func (s *Store) GetTrusted(fingerprint string) (TrustedClient, bool) {
	fp, err := NormalizeFingerprint(fingerprint)
	if err != nil {
		return TrustedClient{}, false
	}
	s.mu.RLock()
	client, ok := s.trusted[fp]
	s.mu.RUnlock()
	return client, ok
}

// ListTrusted returns a deterministic snapshot of all trusted clients (most recently paired first).
func (s *Store) ListTrusted() []TrustedClient {
	s.mu.RLock()
	out := make([]TrustedClient, 0, len(s.trusted))
	for _, c := range s.trusted {
		out = append(out, c)
	}
	s.mu.RUnlock()

	slices.SortFunc(out, func(a, b TrustedClient) int {
		if !a.PairedAt.Equal(b.PairedAt) {
			if a.PairedAt.After(b.PairedAt) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Fingerprint, b.Fingerprint)
	})
	return out
}

// TouchTrusted updates LastSeenAt and LastRemoteIP for a trusted client.
func (s *Store) TouchTrusted(fingerprint, remoteIP string) error {
	fp, err := NormalizeFingerprint(fingerprint)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	client, ok := s.trusted[fp]
	if !ok {
		return ErrUntrustedClient
	}
	prev := client
	client.LastSeenAt = time.Now().UTC()
	if remoteIP != "" {
		client.LastRemoteIP = remoteIP
	}
	s.trusted[fp] = client
	if err := s.saveTrustedLocked(); err != nil {
		s.trusted[fp] = prev
		return err
	}
	return nil
}

// Revoke removes fingerprint from the trusted store and persists the change atomically.
func (s *Store) Revoke(fingerprint string) error {
	fp, err := NormalizeFingerprint(fingerprint)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, ok := s.trusted[fp]
	if !ok {
		return nil
	}
	delete(s.trusted, fp)
	if err := s.saveTrustedLocked(); err != nil {
		s.trusted[fp] = prev
		return err
	}
	return nil
}

type trustedClientsDisk struct {
	Clients []TrustedClient `json:"clients"`
}

func (s *Store) loadTrustedLocked() error {
	path := filepath.Join(s.dir, trustedClientsFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", trustedClientsFile, err)
	}
	var disk trustedClientsDisk
	if err := json.Unmarshal(data, &disk); err != nil {
		return fmt.Errorf("parse %s: %w", trustedClientsFile, err)
	}
	for _, c := range disk.Clients {
		fp, err := NormalizeFingerprint(c.Fingerprint)
		if err != nil {
			continue
		}
		c.Fingerprint = fp
		s.trusted[fp] = c
	}
	return nil
}

func (s *Store) saveTrustedLocked() error {
	clients := make([]TrustedClient, 0, len(s.trusted))
	for _, c := range s.trusted {
		clients = append(clients, c)
	}
	slices.SortFunc(clients, func(a, b TrustedClient) int {
		return cmp.Compare(a.Fingerprint, b.Fingerprint)
	})
	data, err := json.MarshalIndent(trustedClientsDisk{Clients: clients}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(filepath.Join(s.dir, trustedClientsFile), data, 0o600)
}

func writeFileAtomic(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".grove-peer-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
