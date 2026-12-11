package peer

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStoreCertGenerationPersistenceAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "remote_auth")
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	srvCert, err := store.ServerCertificate()
	if err != nil {
		t.Fatalf("ServerCertificate: %v", err)
	}
	cliCert, err := store.ClientCertificate()
	if err != nil {
		t.Fatalf("ClientCertificate: %v", err)
	}

	srvFP := CertFingerprint(srvCert.Leaf)
	cliFP := CertFingerprint(cliCert.Leaf)
	if !strings.HasPrefix(srvFP, "sha256:") || len(srvFP) != len("sha256:")+64 {
		t.Fatalf("unexpected server fingerprint format: %q", srvFP)
	}
	if srvFP == cliFP {
		t.Fatalf("server and client certificates must be distinct")
	}

	if err := store.AddTrusted(TrustedClient{
		Name:         "MacBook Pro",
		Fingerprint:  strings.ToUpper(cliFP),
		LastRemoteIP: "100.64.0.10",
	}); err != nil {
		t.Fatalf("AddTrusted: %v", err)
	}
	if !store.IsTrusted(cliFP) {
		t.Fatalf("expected client fingerprint to be trusted")
	}
	if err := store.TouchTrusted(cliFP, "100.64.0.11"); err != nil {
		t.Fatalf("TouchTrusted: %v", err)
	}

	// Verify file/dir modes on Unix.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat dir: %v", err)
		}
		if got := info.Mode().Perm(); got != 0o700 {
			t.Errorf("dir perm = %o, want 0700", got)
		}
		for _, name := range []string{serverCertFile, serverKeyFile, clientCertFile, clientKeyFile, trustedClientsFile} {
			fi, err := os.Stat(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("stat %s: %v", name, err)
			}
			if got := fi.Mode().Perm(); got != 0o600 {
				t.Errorf("%s perm = %o, want 0600", name, got)
			}
		}
	}

	// Reopen from disk and confirm identical certs and trusted records.
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	reloadedSrvFP, err := reopened.ServerFingerprint()
	if err != nil {
		t.Fatalf("reopened ServerFingerprint: %v", err)
	}
	if reloadedSrvFP != srvFP {
		t.Fatalf("reloaded server fp = %q, want %q", reloadedSrvFP, srvFP)
	}
	list := reopened.ListTrusted()
	if len(list) != 1 || list[0].Fingerprint != cliFP || list[0].LastRemoteIP != "100.64.0.11" {
		t.Fatalf("unexpected reloaded trusted clients: %#v", list)
	}

	if err := reopened.Revoke(cliFP); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if reopened.IsTrusted(cliFP) || len(reopened.ListTrusted()) != 0 {
		t.Fatalf("expected client to be revoked")
	}
}

func TestInviteFormattingParsingAndWindowLifecycle(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	srvFP, err := store.ServerFingerprint()
	if err != nil {
		t.Fatalf("ServerFingerprint: %v", err)
	}

	b64, err := FingerprintToBase64URL(srvFP)
	if err != nil {
		t.Fatalf("FingerprintToBase64URL: %v", err)
	}
	roundTripFP, err := Base64URLToFingerprint(b64)
	if err != nil || roundTripFP != srvFP {
		t.Fatalf("Base64URLToFingerprint roundtrip = (%q, %v), want %q", roundTripFP, err, srvFP)
	}
	if short := ShortFingerprint(srvFP); !strings.HasPrefix(short, "sha256:") || !strings.Contains(short, "…") {
		t.Errorf("unexpected ShortFingerprint: %q", short)
	}

	// IPv4 & IPv6 invite roundtrip.
	w := NewPairingWindow(srvFP)
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return now }

	st1, err := w.Open("100.64.0.12:29418", 0)
	if err != nil {
		t.Fatalf("Open ipv4: %v", err)
	}
	if !st1.Active || !st1.ExpiresAt.Equal(now.Add(DefaultPairingTTL)) {
		t.Fatalf("unexpected state: %#v", st1)
	}
	parsed1, err := ParseInvite(st1.InviteURI)
	if err != nil {
		t.Fatalf("ParseInvite ipv4: %v", err)
	}
	if parsed1.Address != "100.64.0.12:29418" || parsed1.Fingerprint != srvFP || len(parsed1.SecretBytes) != 16 {
		t.Fatalf("unexpected parsed invite: %#v", parsed1)
	}

	// Opening a second window replaces the first (max 1 active window).
	st2, err := w.Open("[::1]:29418", 30*time.Second)
	if err != nil {
		t.Fatalf("Open ipv6: %v", err)
	}
	parsed2, err := ParseInvite(st2.InviteURI)
	if err != nil {
		t.Fatalf("ParseInvite ipv6: %v", err)
	}
	if parsed2.Address != "[::1]:29418" {
		t.Fatalf("ipv6 address = %q, want [::1]:29418", parsed2.Address)
	}
	if w.Verify(parsed1.Secret) {
		t.Fatalf("old window secret must not validate after replacement")
	}

	// Expiry check.
	now = now.Add(31 * time.Second)
	if w.IsActive() || w.State().Active {
		t.Fatalf("window should expire after ttl")
	}
	if w.Verify(parsed2.Secret) {
		t.Fatalf("expired secret must not validate")
	}

	// Invalid invites rejected.
	invalidURIs := []string{
		"",
		"https://127.0.0.1:29418?fp=" + b64 + "&s=" + parsed2.Secret,
		"grove-pair://127.0.0.1?fp=" + b64 + "&s=" + parsed2.Secret,
		"grove-pair://127.0.0.1:29418?fp=short&s=" + parsed2.Secret,
		"grove-pair://127.0.0.1:29418?fp=" + b64 + "&s=short",
		"grove-pair://127.0.0.1:29418/extra?fp=" + b64 + "&s=" + parsed2.Secret,
	}
	for _, raw := range invalidURIs {
		if _, err := ParseInvite(raw); !errors.Is(err, ErrInvalidInvite) {
			t.Errorf("ParseInvite(%q) err = %v, want ErrInvalidInvite", raw, err)
		}
	}
}

func TestEndToEndPairingAndTrustedConnection(t *testing.T) {
	srvStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore server: %v", err)
	}
	cliStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore client: %v", err)
	}

	var gotClient atomic.Value
	srv, err := NewServer(ServerConfig{
		Store:      srvStore,
		ServerName: "Win-Workstation",
		OnConn: func(ctx context.Context, conn net.Conn, client TrustedClient) {
			gotClient.Store(client)
			buf := make([]byte, 64)
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte("echo:" + string(buf[:n])))
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Stop()

	statuses, err := srv.Start([]string{"127.0.0.1:0"}, DefaultPort)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := statuses[0].Address

	winState, err := srv.PairingWindow().Open(addr, 2*time.Minute)
	if err != nil {
		t.Fatalf("Open pairing window: %v", err)
	}

	client, err := NewClient(cliStore)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := client.Pair(ctx, winState.InviteURI, "MacBook-Pro")
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	if res.ServerName != "Win-Workstation" {
		t.Errorf("ServerName = %q, want Win-Workstation", res.ServerName)
	}
	if srv.PairingWindow().IsActive() {
		t.Fatalf("pairing window must close immediately after single-use success")
	}
	if !srvStore.IsTrusted(res.ClientFingerprint) {
		t.Fatalf("server store must trust client fingerprint %s after pairing", res.ClientFingerprint)
	}

	// Reconnect as trusted client with pairing window closed.
	conn, err := client.Dial(ctx, addr, res.ServerFingerprint)
	if err != nil {
		t.Fatalf("trusted Dial: %v", err)
	}
	defer conn.Close()

	if conn.ConnectionState().Version != tls.VersionTLS13 {
		t.Errorf("TLS version = %x, want TLS 1.3", conn.ConnectionState().Version)
	}
	if _, err := conn.Write([]byte("hello-grove")); err != nil {
		t.Fatalf("write: %v", err)
	}
	reply := make([]byte, 64)
	n, err := conn.Read(reply)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(reply[:n]) != "echo:hello-grove" {
		t.Fatalf("reply = %q, want echo:hello-grove", string(reply[:n]))
	}
	tc, ok := gotClient.Load().(TrustedClient)
	if !ok || tc.Name != "MacBook-Pro" || tc.Fingerprint != res.ClientFingerprint {
		t.Fatalf("unexpected OnConn TrustedClient: %#v", tc)
	}
}

func TestMITMWrongFingerprintRejectedBeforeSecretSent(t *testing.T) {
	realServerStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore real server: %v", err)
	}
	mitmStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore mitm: %v", err)
	}
	cliStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore client: %v", err)
	}

	realFP, err := realServerStore.ServerFingerprint()
	if err != nil {
		t.Fatalf("real ServerFingerprint: %v", err)
	}
	mitmCert, err := mitmStore.ServerCertificate()
	if err != nil {
		t.Fatalf("mitm ServerCertificate: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mitm: %v", err)
	}
	defer ln.Close()

	var mitmReceivedBytes atomic.Int64
	mitmDone := make(chan struct{})
	go func() {
		defer close(mitmDone)
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		mitmTLS := tls.Server(raw, &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{mitmCert},
			ClientAuth:   tls.RequestClientCert,
		})
		_ = mitmTLS.SetDeadline(time.Now().Add(2 * time.Second))
		if err := mitmTLS.Handshake(); err != nil {
			return
		}
		var buf [256]byte
		n, _ := mitmTLS.Read(buf[:])
		mitmReceivedBytes.Add(int64(n))
	}()

	// Invite pins the REAL server's fingerprint, but points at the MITM address.
	secret := bytes.Repeat([]byte{0xab}, inviteSecretBytes)
	inviteURI, err := FormatInvite(ln.Addr().String(), realFP, secret)
	if err != nil {
		t.Fatalf("FormatInvite: %v", err)
	}

	client, err := NewClient(cliStore)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err = client.Pair(ctx, inviteURI, "MacBook")
	if !errors.Is(err, ErrFingerprintMismatch) {
		t.Fatalf("Pair against MITM err = %v, want ErrFingerprintMismatch", err)
	}

	<-mitmDone
	if got := mitmReceivedBytes.Load(); got != 0 {
		t.Fatalf("MITM received %d application bytes, want 0 (secret must never be transmitted)", got)
	}
}

func TestUnknownClientRejectedAtTLSHandshakeWhenPairingClosed(t *testing.T) {
	srvStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore server: %v", err)
	}
	unknownStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore unknown: %v", err)
	}

	var onConnCalls atomic.Int32
	srv, err := NewServer(ServerConfig{
		Store: srvStore,
		OnConn: func(ctx context.Context, conn net.Conn, client TrustedClient) {
			onConnCalls.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Stop()

	statuses, err := srv.Start([]string{"127.0.0.1:0"}, DefaultPort)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	srvFP, err := srvStore.ServerFingerprint()
	if err != nil {
		t.Fatalf("ServerFingerprint: %v", err)
	}

	client, err := NewClient(unknownStore)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// In TLS 1.3, the client finishes 1-RTT before the server processes ClientCert;
	// the server immediately aborts inside VerifyPeerCertificate with bad_certificate alert.
	conn, err := client.Dial(ctx, statuses[0].Address, srvFP)
	if err == nil {
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 16)
		_, readErr := conn.Read(buf)
		if readErr == nil {
			t.Fatalf("expected TLS rejection on read, got nil error")
		}
		if !strings.Contains(readErr.Error(), "bad certificate") && !errors.Is(readErr, io.EOF) {
			t.Errorf("unexpected error from rejected client conn: %v", readErr)
		}
	}

	waitForCondition(t, 2*time.Second, func() bool {
		return srv.rejectedHandshakes.Load() == 1
	}, "server should reject unknown client inside VerifyPeerCertificate")

	if got := onConnCalls.Load(); got != 0 {
		t.Fatalf("OnConn called %d times for untrusted client, want 0", got)
	}
}

func TestThreeFailedPairingAttemptsDestroyWindow(t *testing.T) {
	srvStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore server: %v", err)
	}
	cliStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore client: %v", err)
	}

	srv, err := NewServer(ServerConfig{Store: srvStore})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Stop()

	statuses, err := srv.Start([]string{"127.0.0.1:0"}, DefaultPort)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := statuses[0].Address

	winState, err := srv.PairingWindow().Open(addr, 2*time.Minute)
	if err != nil {
		t.Fatalf("Open pairing window: %v", err)
	}
	validInvite, err := ParseInvite(winState.InviteURI)
	if err != nil {
		t.Fatalf("ParseInvite: %v", err)
	}

	wrongSecret := bytes.Repeat([]byte{0x01}, inviteSecretBytes)
	if bytes.Equal(wrongSecret, validInvite.SecretBytes) {
		wrongSecret[0] ^= 0xff
	}
	wrongURI, err := FormatInvite(addr, validInvite.Fingerprint, wrongSecret)
	if err != nil {
		t.Fatalf("FormatInvite wrong: %v", err)
	}

	client, err := NewClient(cliStore)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for attempt := 1; attempt <= MaxPairingFailures; attempt++ {
		if _, err := client.Pair(ctx, wrongURI, "Attacker"); !errors.Is(err, ErrPairingFailed) {
			t.Fatalf("attempt %d: err = %v, want ErrPairingFailed", attempt, err)
		}
	}

	if srv.PairingWindow().IsActive() {
		t.Fatalf("pairing window must be destroyed after %d failed attempts", MaxPairingFailures)
	}

	// 4th attempt with the REAL invite must now fail because the window was destroyed.
	if _, err := client.Pair(ctx, winState.InviteURI, "LegitClient"); err == nil {
		t.Fatalf("4th attempt with valid secret unexpectedly succeeded after window destruction")
	}

	cliFP, _ := cliStore.ClientFingerprint()
	if srvStore.IsTrusted(cliFP) {
		t.Fatalf("client must not be trusted after destroyed pairing window")
	}
}

func TestMultiAddressBindPartialSuccessAndReconfigure(t *testing.T) {
	srvStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore server: %v", err)
	}
	cliStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore client: %v", err)
	}
	cliFP, err := cliStore.ClientFingerprint()
	if err != nil {
		t.Fatalf("ClientFingerprint: %v", err)
	}
	if err := srvStore.AddTrusted(TrustedClient{Name: "Tester", Fingerprint: cliFP}); err != nil {
		t.Fatalf("AddTrusted: %v", err)
	}

	srv, err := NewServer(ServerConfig{
		Store: srvStore,
		OnConn: func(ctx context.Context, conn net.Conn, client TrustedClient) {
			_, _ = conn.Write([]byte("ok"))
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Stop()

	// 2 valid loopback listeners + 1 invalid address -> partial success cleanly reported.
	statuses, err := srv.Start([]string{"127.0.0.1:0", "127.0.0.1:0", "not-a-valid-ip:29418"}, DefaultPort)
	if err != nil {
		t.Fatalf("Start partial bind returned unexpected error: %v", err)
	}
	if len(statuses) != 3 {
		t.Fatalf("got %d statuses, want 3: %#v", len(statuses), statuses)
	}
	if !statuses[0].Active || !statuses[1].Active {
		t.Fatalf("expected first two loopback binds to be active: %#v", statuses)
	}
	if statuses[0].Address == statuses[1].Address {
		t.Fatalf("expected two distinct bound addresses, got %q", statuses[0].Address)
	}
	if statuses[2].Active || statuses[2].Error == "" {
		t.Fatalf("expected 3rd invalid bind to report Active=false with Error: %#v", statuses[2])
	}

	// Both healthy listeners must serve connections.
	srvFP, _ := srvStore.ServerFingerprint()
	client, _ := NewClient(cliStore)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for i := 0; i < 2; i++ {
		conn, err := client.Dial(ctx, statuses[i].Address, srvFP)
		if err != nil {
			t.Fatalf("Dial listener %d (%s): %v", i, statuses[i].Address, err)
		}
		buf := make([]byte, 8)
		n, err := conn.Read(buf)
		_ = conn.Close()
		if err != nil || string(buf[:n]) != "ok" {
			t.Fatalf("listener %d read = (%q, %v), want (\"ok\", nil)", i, string(buf[:n]), err)
		}
	}

	// Reconfigure keeping listener 0's concrete port and dropping listener 1.
	reStatuses, err := srv.Reconfigure([]string{statuses[0].Address}, DefaultPort)
	if err != nil {
		t.Fatalf("Reconfigure: %v", err)
	}
	if len(reStatuses) != 1 || !reStatuses[0].Active || reStatuses[0].Address != statuses[0].Address {
		t.Fatalf("unexpected Reconfigure statuses: %#v", reStatuses)
	}
	// Listener 1 should now be closed.
	if _, err := client.Dial(ctx, statuses[1].Address, srvFP); err == nil {
		t.Fatalf("expected dropped listener %s to refuse connections", statuses[1].Address)
	}
}

func TestLiveConnectionTrackingAndRevokeClient(t *testing.T) {
	srvStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore server: %v", err)
	}
	cliStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore client: %v", err)
	}
	cliFP, err := cliStore.ClientFingerprint()
	if err != nil {
		t.Fatalf("ClientFingerprint: %v", err)
	}
	if err := srvStore.AddTrusted(TrustedClient{Name: "Laptop", Fingerprint: cliFP}); err != nil {
		t.Fatalf("AddTrusted: %v", err)
	}

	connectedCh := make(chan struct{}, 1)
	connExitedCh := make(chan struct{}, 1)
	srv, err := NewServer(ServerConfig{
		Store: srvStore,
		OnConn: func(ctx context.Context, conn net.Conn, client TrustedClient) {
			connectedCh <- struct{}{}
			// Block reading until connection is closed/revoked.
			buf := make([]byte, 32)
			for {
				if _, err := conn.Read(buf); err != nil {
					break
				}
			}
			connExitedCh <- struct{}{}
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Stop()

	statuses, err := srv.Start([]string{"127.0.0.1:0"}, DefaultPort)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := statuses[0].Address
	srvFP, _ := srvStore.ServerFingerprint()

	client, _ := NewClient(cliStore)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := client.Dial(ctx, addr, srvFP)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	select {
	case <-connectedCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for server OnConn")
	}

	active := srv.ActiveClients()
	if len(active) != 1 || active[0].Fingerprint != cliFP || active[0].Name != "Laptop" || active[0].ConnCount != 1 {
		t.Fatalf("unexpected ActiveClients before revoke: %#v", active)
	}

	clientReadErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 16)
		_, err := conn.Read(buf)
		clientReadErr <- err
	}()

	// Revoke must immediately sever the live connection and remove from Store.
	if err := srv.RevokeClient(cliFP); err != nil {
		t.Fatalf("RevokeClient: %v", err)
	}

	select {
	case err := <-clientReadErr:
		if err == nil {
			t.Fatalf("expected live client read to fail after revoke")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("live client connection was not immediately disconnected on RevokeClient")
	}

	select {
	case <-connExitedCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("server OnConn did not exit after RevokeClient")
	}

	if srvStore.IsTrusted(cliFP) {
		t.Fatalf("fingerprint must be removed from Store after RevokeClient")
	}
	waitForCondition(t, 2*time.Second, func() bool {
		return len(srv.ActiveClients()) == 0
	}, "ActiveClients should be empty after revoke")

	// Subsequent reconnect attempt must be rejected at the TLS handshake layer.
	beforeRejects := srv.rejectedHandshakes.Load()
	reconn, err := client.Dial(ctx, addr, srvFP)
	if err == nil {
		defer reconn.Close()
		_ = reconn.SetDeadline(time.Now().Add(2 * time.Second))
		var b [8]byte
		if _, readErr := reconn.Read(b[:]); readErr == nil {
			t.Fatalf("revoked client was allowed to read after reconnect")
		}
	}
	waitForCondition(t, 2*time.Second, func() bool {
		return srv.rejectedHandshakes.Load() > beforeRejects
	}, "revoked client reconnect should be rejected at TLS handshake")
}

func TestPerIPHandshakeRateLimitAndMaxConns(t *testing.T) {
	srvStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore server: %v", err)
	}
	cliStore, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore client: %v", err)
	}
	cliFP, _ := cliStore.ClientFingerprint()
	if err := srvStore.AddTrusted(TrustedClient{Name: "Client", Fingerprint: cliFP}); err != nil {
		t.Fatalf("AddTrusted: %v", err)
	}

	release := make(chan struct{})
	srv, err := NewServer(ServerConfig{
		Store:               srvStore,
		MaxConns:            2,
		HandshakeRateLimit:  3,
		HandshakeRateWindow: 5 * time.Second,
		OnConn: func(ctx context.Context, conn net.Conn, client TrustedClient) {
			_, _ = conn.Write([]byte("1"))
			select {
			case <-release:
			case <-ctx.Done():
			}
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() {
		close(release)
		_ = srv.Stop()
	}()

	statuses, err := srv.Start([]string{"127.0.0.1:0"}, DefaultPort)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := statuses[0].Address
	srvFP, _ := srvStore.ServerFingerprint()
	client, _ := NewClient(cliStore)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Open 2 connections (reaches MaxConns=2).
	var conns []*tls.Conn
	for i := 0; i < 2; i++ {
		c, err := client.Dial(ctx, addr, srvFP)
		if err != nil {
			t.Fatalf("Dial %d: %v", i, err)
		}
		var b [1]byte
		if _, err := c.Read(b[:]); err != nil {
			t.Fatalf("Read %d: %v", i, err)
		}
		conns = append(conns, c)
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()

	// 3rd concurrent connection exceeds MaxConns=2 and is dropped before handshake completes.
	if c3, err := client.Dial(ctx, addr, srvFP); err == nil {
		_ = c3.SetDeadline(time.Now().Add(time.Second))
		var b [1]byte
		if _, readErr := c3.Read(b[:]); readErr == nil {
			t.Fatalf("3rd conn should be blocked by MaxConns=2")
		}
		_ = c3.Close()
	}

	// 4th attempt within the same 5s window exceeds HandshakeRateLimit=3 as well.
	if c4, err := client.Dial(ctx, addr, srvFP); err == nil {
		_ = c4.SetDeadline(time.Now().Add(time.Second))
		var b [1]byte
		if _, readErr := c4.Read(b[:]); readErr == nil {
			t.Fatalf("4th conn should be blocked by rate limiter")
		}
		_ = c4.Close()
	}

	// Direct sliding-window check for per-IP rate limiter expiry.
	limiter := newIPRateLimiter(2, time.Second)
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	limiter.now = func() time.Time { return now }
	if !limiter.Allow("10.0.0.1") || !limiter.Allow("10.0.0.1") {
		t.Fatalf("expected first 2 attempts within limit to be allowed")
	}
	if limiter.Allow("10.0.0.1") {
		t.Fatalf("expected 3rd attempt within window to be denied")
	}
	if !limiter.Allow("10.0.0.2") {
		t.Fatalf("distinct IP should have its own quota")
	}
	now = now.Add(2 * time.Second)
	if !limiter.Allow("10.0.0.1") {
		t.Fatalf("expected quota to replenish after window elapses")
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", msg)
}
