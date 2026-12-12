package peer

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

// PairResult reports the verified server identity after a successful pairing exchange.
type PairResult struct {
	Address           string
	ServerFingerprint string
	ServerName        string
	ClientFingerprint string
}

// Client dials and pairs with Grove Peer servers using the local persisted Ed25519 identity.
type Client struct {
	store *Store
}

// NewClient constructs a Peer mTLS client backed by store.
func NewClient(store *Store) (*Client, error) {
	if store == nil {
		return nil, errors.New("peer client requires a non-nil Store")
	}
	return &Client{store: store}, nil
}

// Dial opens a TLS 1.3 mTLS connection to addr, strictly pinning the remote server's
// SHA-256 certificate fingerprint during the handshake before any application bytes are sent.
func (c *Client) Dial(ctx context.Context, addr, expectedServerFP string) (*tls.Conn, error) {
	clientCert, err := c.store.ClientCertificate()
	if err != nil {
		return nil, fmt.Errorf("load client certificate: %w", err)
	}
	tlsCfg, err := clientTLSConfig(clientCert, expectedServerFP)
	if err != nil {
		return nil, err
	}

	rawConn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	tlsConn := tls.Client(rawConn, tlsCfg)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	return tlsConn, nil
}

// Pair parses inviteURI, verifies the server's TLS certificate fingerprint during the TLS 1.3
// handshake before transmitting the one-time secret, and completes the pairing exchange.
func (c *Client) Pair(ctx context.Context, inviteURI, localClientName string) (PairResult, error) {
	invite, err := ParseInvite(inviteURI)
	if err != nil {
		return PairResult{}, err
	}
	if err := c.store.preparePairing(); err != nil {
		return PairResult{}, err
	}
	clientFP, err := c.store.ClientFingerprint()
	if err != nil {
		return PairResult{}, fmt.Errorf("load client fingerprint: %w", err)
	}

	conn, err := c.Dial(ctx, invite.Address, invite.Fingerprint)
	if err != nil {
		return PairResult{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	deadline := time.Now().Add(DefaultPairingTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)

	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	defer stopCancel()

	name := strings.TrimSpace(localClientName)
	if name == "" {
		if h, err := os.Hostname(); err == nil && strings.TrimSpace(h) != "" {
			name = h
		} else {
			name = "Grove Client"
		}
	}

	if err := writePairFrame(conn, pairRequest{
		Secret:     invite.Secret,
		ClientName: name,
	}); err != nil {
		return PairResult{}, fmt.Errorf("%w: send pair request: %v", ErrPairingFailed, err)
	}

	var resp pairResponse
	if err := readPairFrame(conn, &resp); err != nil {
		return PairResult{}, fmt.Errorf("%w: read pair response: %v", ErrPairingFailed, err)
	}
	if !resp.OK {
		if resp.Error == "" {
			resp.Error = "rejected by server"
		}
		return PairResult{}, fmt.Errorf("%w: %s", ErrPairingFailed, resp.Error)
	}

	return PairResult{
		Address:           invite.Address,
		ServerFingerprint: invite.Fingerprint,
		ServerName:        resp.ServerName,
		ClientFingerprint: clientFP,
	}, nil
}

func clientTLSConfig(clientCert tls.Certificate, expectedServerFP string) (*tls.Config, error) {
	expectedCanon, err := NormalizeFingerprint(expectedServerFP)
	if err != nil {
		return nil, fmt.Errorf("invalid expected server fingerprint: %w", err)
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{clientCert},
		// Self-signed peer certificates are authenticated exclusively by pinned SHA-256 fingerprint below.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return ErrFingerprintMismatch
			}
			if _, err := x509.ParseCertificate(rawCerts[0]); err != nil {
				return fmt.Errorf("%w: malformed server certificate: %v", ErrFingerprintMismatch, err)
			}
			actualFP := RawCertFingerprint(rawCerts[0])
			if subtle.ConstantTimeCompare([]byte(actualFP), []byte(expectedCanon)) != 1 {
				return fmt.Errorf("%w: got %s, want %s", ErrFingerprintMismatch, actualFP, expectedCanon)
			}
			return nil
		},
	}, nil
}
