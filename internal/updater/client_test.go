package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv, base64.StdEncoding.EncodeToString(pub)
}

func fastTestClient() *Client {
	return &Client{
		RetryBackoffs:         []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond},
		AllowInsecureLoopback: true,
	}
}

func signedManifestFixture(t *testing.T, priv ed25519.PrivateKey, appID, target string, m Manifest) ([]byte, string) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw, SignManifestBytes(priv, appID, target, raw)
}

func TestClientCheckNewerUpToDateAndValidation(t *testing.T) {
	_, priv, pubB64 := testKeys(t)
	payload := []byte("signed-grove-archive-bytes")
	sum := sha256.Sum256(payload)
	appID := "com.grove.gitcontrol"
	target := "darwin-arm64"
	sig2 := SignFile(priv, File{
		App:     appID,
		Kind:    "archive",
		Target:  target,
		Version: "0.8.0",
	}, sum[:])
	manifestBytes, manifestSig := signedManifestFixture(t, priv, appID, target, Manifest{
		Version:    "0.8.0",
		Notes:      "Release 0.8.0",
		Date:       "2026-12-14T00:00:00Z",
		URL:        "https://github.com/SunneeYang/grove/releases/download/v0.8.0/grove.tar.gz",
		Size:       int64(len(payload)),
		Signature2: sig2,
		Changelog: ReleaseHistory{
			{Version: "0.7.5", Notes: "Intermediate release"},
		},
	})

	var gotUA string
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotPaths = append(gotPaths, r.URL.Path)
		switch r.URL.Path {
		case "/update-darwin-arm64.json":
			_, _ = w.Write(manifestBytes)
		case "/update-darwin-arm64.json.sig":
			_, _ = w.Write([]byte(manifestSig + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := fastTestClient()

	// Newer version returned with aggregated notes and resolved manifest path.
	up, err := client.Check(context.Background(), CheckOptions{
		FeedURL:        srv.URL,
		Target:         target,
		CurrentVersion: "0.7.0",
		PublicKey:      pubB64,
		AppID:          appID,
		ReleasePageURL: "https://github.com/SunneeYang/grove/releases/latest",
	})
	if err != nil {
		t.Fatalf("Check() error: %v", err)
	}
	if up == nil {
		t.Fatal("Check() = nil, want available update")
	}
	if gotUA != defaultUserAgent {
		t.Errorf("User-Agent = %q, want %q", gotUA, defaultUserAgent)
	}
	if len(gotPaths) != 2 || gotPaths[0] != "/update-darwin-arm64.json" || gotPaths[1] != "/update-darwin-arm64.json.sig" {
		t.Errorf("request paths = %v, want [/update-darwin-arm64.json /update-darwin-arm64.json.sig]", gotPaths)
	}
	if up.Version != "0.8.0" || up.Size != int64(len(payload)) || up.Signature2 != sig2 {
		t.Fatalf("unexpected AvailableUpdate: %+v", up)
	}
	if !strings.Contains(up.Notes, "## 0.8.0") || !strings.Contains(up.Notes, "## 0.7.5") {
		t.Fatalf("Notes = %q, want aggregated changelog", up.Notes)
	}
	if up.Date.IsZero() || up.ReleasePageURL != "https://github.com/SunneeYang/grove/releases/latest" {
		t.Fatalf("Date=%v ReleasePageURL=%q", up.Date, up.ReleasePageURL)
	}

	// Up-to-date and newer local versions return (nil, nil).
	for _, cur := range []string{"0.8.0", "0.9.0"} {
		up, err := client.Check(context.Background(), CheckOptions{
			FeedURL:        srv.URL + "/update-darwin-arm64.json",
			Target:         target,
			CurrentVersion: cur,
			PublicKey:      pubB64,
			AppID:          appID,
		})
		if err != nil || up != nil {
			t.Fatalf("Check(current=%q) = (%+v, %v), want (nil, nil)", cur, up, err)
		}
	}
}

func TestClientCheckMalformedMissingKeyAndSecurity(t *testing.T) {
	_, _, pubB64 := testKeys(t)
	client := fastTestClient()

	// Malformed JSON rejected.
	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{not-json"))
	}))
	defer badJSON.Close()
	if _, err := client.Check(context.Background(), CheckOptions{
		FeedURL:               badJSON.URL,
		CurrentVersion:        "0.7.0",
		AllowUnsignedDevCheck: true,
	}); err == nil {
		t.Fatal("Check accepted malformed JSON")
	}

	// Unsigned manifest: default (empty PublicKey, AllowUnsignedDevCheck=false) FAILS CLOSED
	// without contacting the feed; malformed PublicKey ALWAYS fails closed even with
	// AllowUnsignedDevCheck=true; explicit AllowUnsignedDevCheck=true with empty key succeeds.
	var unsignedHits atomic.Int32
	unsigned := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		unsignedHits.Add(1)
		_ = json.NewEncoder(w).Encode(Manifest{
			Version: "0.8.0",
			URL:     "https://github.com/SunneeYang/grove/releases/download/v0.8.0/grove.tar.gz",
			Size:    100,
		})
	}))
	defer unsigned.Close()

	// 1) Empty PublicKey with default AllowUnsignedDevCheck=false fails closed.
	if _, err := client.Check(context.Background(), CheckOptions{
		FeedURL:        unsigned.URL,
		CurrentVersion: "0.7.0",
	}); !errors.Is(err, ErrUpdateKeyRequired) {
		t.Fatalf("Check(empty key, default) err = %v, want ErrUpdateKeyRequired", err)
	}
	if _, err := client.Check(context.Background(), CheckOptions{
		FeedURL:        unsigned.URL,
		CurrentVersion: "0.7.0",
		PublicKey:      "   ",
	}); !errors.Is(err, ErrUpdateKeyRequired) {
		t.Fatalf("Check(whitespace key, default) err = %v, want ErrUpdateKeyRequired", err)
	}

	// 2) Malformed PublicKey ALWAYS fails closed even when AllowUnsignedDevCheck=true.
	for _, badKey := range []string{"!!!not-base64!!!", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := client.Check(context.Background(), CheckOptions{
			FeedURL:               unsigned.URL,
			CurrentVersion:        "0.7.0",
			PublicKey:             badKey,
			AllowUnsignedDevCheck: true,
		}); err == nil || !strings.Contains(err.Error(), "invalid update public key") {
			t.Fatalf("Check(malformed key %q, AllowUnsignedDevCheck=true) err = %v, want invalid update public key", badKey, err)
		}
	}
	if hits := unsignedHits.Load(); hits != 0 {
		t.Fatalf("fail-closed key checks hit feed %d times, want 0", hits)
	}

	// 3) Explicit AllowUnsignedDevCheck=true with empty key permits keyless dev check.
	up, err := client.Check(context.Background(), CheckOptions{
		FeedURL:               unsigned.URL,
		CurrentVersion:        "0.7.0",
		AllowUnsignedDevCheck: true,
	})
	if err != nil || up == nil || up.Version != "0.8.0" {
		t.Fatalf("read-only Check with AllowUnsignedDevCheck=true = (%+v, %v), want version 0.8.0", up, err)
	}
	if _, err := client.Check(context.Background(), CheckOptions{
		FeedURL:        unsigned.URL,
		CurrentVersion: "0.7.0",
		PublicKey:      pubB64,
	}); err == nil {
		t.Fatal("Check with pinned PublicKey accepted manifest missing signature2")
	}

	// HTTPS downgrade redirect rejected without retrying.
	var redirectHits atomic.Int32
	downgrade := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHits.Add(1)
		http.Redirect(w, r, "http://example.com/update-darwin-arm64.json", http.StatusFound)
	}))
	defer downgrade.Close()

	if _, err := client.Check(context.Background(), CheckOptions{
		FeedURL:               downgrade.URL,
		CurrentVersion:        "0.7.0",
		AllowUnsignedDevCheck: true,
	}); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("Check downgrade redirect err = %v, want HTTPS refusal", err)
	}
	if hits := redirectHits.Load(); hits != 1 {
		t.Fatalf("downgrade redirect was retried: hits = %d, want 1", hits)
	}

	// Non-HTTPS non-loopback feed URL rejected immediately even with AllowUnsignedDevCheck=true.
	if _, err := client.Check(context.Background(), CheckOptions{
		FeedURL:               "http://example.com/update-darwin-arm64.json",
		CurrentVersion:        "0.7.0",
		AllowUnsignedDevCheck: true,
	}); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("non-HTTPS URL err = %v, want HTTPS refusal", err)
	}
}

func TestClientFetchVerifiedManifestBytesAuth(t *testing.T) {
	_, priv, pubB64 := testKeys(t)
	_, _, otherPubB64 := testKeys(t)
	appID := "com.grove.gitcontrol"
	target := "darwin-arm64"
	sig2 := SignFile(priv, File{App: appID, Kind: "archive", Target: target, Version: "0.8.0"}, sha256.New().Sum(nil))
	manifestBytes, manifestSig := signedManifestFixture(t, priv, appID, target, Manifest{
		Version:    "0.8.0",
		Notes:      "Authentic notes",
		URL:        "https://github.com/SunneeYang/grove/releases/download/v0.8.0/grove.tar.gz",
		Size:       100,
		Signature2: sig2,
	})

	var serveManifest atomic.Value
	var serveSig atomic.Value
	var sigStatus atomic.Int32
	var sigHits atomic.Int32
	serveManifest.Store(manifestBytes)
	serveSig.Store([]byte(manifestSig))
	sigStatus.Store(http.StatusOK)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/update-darwin-arm64.json":
			_, _ = w.Write(serveManifest.Load().([]byte))
		case "/update-darwin-arm64.json.sig":
			sigHits.Add(1)
			code := int(sigStatus.Load())
			if code != http.StatusOK {
				w.WriteHeader(code)
				return
			}
			_, _ = w.Write(serveSig.Load().([]byte))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := fastTestClient()
	manifestURL := srv.URL + "/update-darwin-arm64.json"

	// Valid detached signature returns exact manifest bytes.
	got, err := client.FetchVerifiedManifestBytes(context.Background(), manifestURL, appID, target, pubB64)
	if err != nil {
		t.Fatalf("FetchVerifiedManifestBytes() error: %v", err)
	}
	if string(got) != string(manifestBytes) {
		t.Fatalf("manifest bytes mismatch")
	}

	// Empty publicKey skips fetching .sig (read-only dev/TUI compatibility).
	sigHitsBefore := sigHits.Load()
	got, err = client.FetchVerifiedManifestBytes(context.Background(), manifestURL, appID, target, "")
	if err != nil || string(got) != string(manifestBytes) {
		t.Fatalf("FetchVerifiedManifestBytes(no key) = (%d bytes, %v)", len(got), err)
	}
	if sigHits.Load() != sigHitsBefore {
		t.Fatalf("empty publicKey unexpectedly requested .sig")
	}

	// Missing .sig (404) rejected immediately.
	sigStatus.Store(http.StatusNotFound)
	if _, err := client.FetchVerifiedManifestBytes(context.Background(), manifestURL, appID, target, pubB64); err == nil {
		t.Fatal("accepted manifest with missing .sig")
	}
	if _, err := client.Check(context.Background(), CheckOptions{
		FeedURL:        manifestURL,
		Target:         target,
		AppID:          appID,
		CurrentVersion: "0.7.0",
		PublicKey:      pubB64,
	}); err == nil {
		t.Fatal("Check accepted manifest with missing .sig")
	}
	sigStatus.Store(http.StatusOK)

	// Tampered manifest JSON rejected before unmarshaling (even if notes/version only changed).
	tampered := strings.Replace(string(manifestBytes), "Authentic notes", "Fake phishing notes", 1)
	serveManifest.Store([]byte(tampered))
	if _, err := client.FetchVerifiedManifestBytes(context.Background(), manifestURL, appID, target, pubB64); err == nil {
		t.Fatal("accepted tampered manifest bytes")
	}
	if _, err := client.Check(context.Background(), CheckOptions{
		FeedURL:        manifestURL,
		Target:         target,
		AppID:          appID,
		CurrentVersion: "0.7.0",
		PublicKey:      pubB64,
	}); err == nil {
		t.Fatal("Check accepted tampered manifest bytes")
	}
	serveManifest.Store(manifestBytes)

	// Wrong key, wrong appID, wrong target rejected.
	if _, err := client.FetchVerifiedManifestBytes(context.Background(), manifestURL, appID, target, otherPubB64); err == nil {
		t.Fatal("accepted manifest signed by different key")
	}
	if _, err := client.FetchVerifiedManifestBytes(context.Background(), manifestURL, "dev.grove.mobile", target, pubB64); err == nil {
		t.Fatal("accepted manifest with wrong appID")
	}
	if _, err := client.FetchVerifiedManifestBytes(context.Background(), manifestURL, appID, "linux-amd64", pubB64); err == nil {
		t.Fatal("accepted manifest with wrong target")
	}

	// Oversized .sig (> 4 KiB) rejected.
	serveSig.Store([]byte(strings.Repeat("A", maxManifestSignatureSize+1)))
	if _, err := client.FetchVerifiedManifestBytes(context.Background(), manifestURL, appID, target, pubB64); err == nil {
		t.Fatal("accepted oversized .sig")
	}
	serveSig.Store([]byte(manifestSig))

	// Signed manifest pointing to an insecure non-HTTPS archive URL is rejected by Check.
	badURLBytes, badURLSig := signedManifestFixture(t, priv, appID, target, Manifest{
		Version:    "0.8.0",
		URL:        "http://example.com/grove.tar.gz",
		Size:       100,
		Signature2: sig2,
	})
	serveManifest.Store(badURLBytes)
	serveSig.Store([]byte(badURLSig))
	if _, err := client.Check(context.Background(), CheckOptions{
		FeedURL:        manifestURL,
		Target:         target,
		AppID:          appID,
		CurrentVersion: "0.7.0",
		PublicKey:      pubB64,
	}); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("Check with non-HTTPS manifest URL err = %v, want HTTPS refusal", err)
	}
}

func TestClientDefaultRefusesLoopbackHTTPAndDowngradeRedirects(t *testing.T) {
	var loopbackHits atomic.Int32
	loopbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loopbackHits.Add(1)
		_, _ = w.Write([]byte("should-never-be-reached"))
	}))
	defer loopbackSrv.Close()

	// Default NewClient() must refuse plain http://127.0.0.1, localhost, and [::1].
	prodClient := NewClient()
	for _, rawURL := range []string{
		loopbackSrv.URL + "/update-darwin-arm64.json",
		"http://localhost:8080/update-darwin-arm64.json",
		"http://[::1]:8080/update-darwin-arm64.json",
	} {
		if _, err := prodClient.Open(context.Background(), rawURL); err == nil || !strings.Contains(err.Error(), "HTTPS") {
			t.Fatalf("NewClient().Open(%q) err = %v, want HTTPS refusal", rawURL, err)
		}
		if _, err := prodClient.Check(context.Background(), CheckOptions{
			FeedURL:               rawURL,
			CurrentVersion:        "0.7.0",
			AllowUnsignedDevCheck: true,
		}); err == nil || !strings.Contains(err.Error(), "HTTPS") {
			t.Fatalf("NewClient().Check(%q) err = %v, want HTTPS refusal", rawURL, err)
		}
	}
	if hits := loopbackHits.Load(); hits != 0 {
		t.Fatalf("loopback server was hit %d times, want 0", hits)
	}

	// Default NewClient() with TLS transport (AllowInsecureLoopback still false)
	// must allow HTTPS, refuse HTTPS -> http://127.0.0.1 redirects, and refuse
	// manifests whose download URL points to http://127.0.0.1.
	var redirectHits atomic.Int32
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte("ok-over-tls"))
		case "/redirect-loopback":
			redirectHits.Add(1)
			http.Redirect(w, r, loopbackSrv.URL+"/payload", http.StatusFound)
		case "/manifest-loopback-url.json":
			_ = json.NewEncoder(w).Encode(Manifest{
				Version: "0.8.0",
				URL:     loopbackSrv.URL + "/grove.tar.gz",
				Size:    10,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer tlsSrv.Close()

	tlsProdClient := NewClient()
	tlsProdClient.HTTPClient = tlsSrv.Client()
	tlsProdClient.RetryBackoffs = []time.Duration{time.Millisecond}

	rc, err := tlsProdClient.Open(context.Background(), tlsSrv.URL+"/ok")
	if err != nil {
		t.Fatalf("Open(HTTPS) error: %v", err)
	}
	body, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || string(body) != "ok-over-tls" {
		t.Fatalf("Open(HTTPS) = (%q, %v), want ok-over-tls", body, err)
	}

	if _, err := tlsProdClient.Open(context.Background(), tlsSrv.URL+"/redirect-loopback"); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("HTTPS -> http://127.0.0.1 redirect err = %v, want HTTPS refusal", err)
	}
	if hits := redirectHits.Load(); hits != 1 {
		t.Fatalf("HTTPS -> loopback redirect was retried: hits = %d, want 1", hits)
	}
	if hits := loopbackHits.Load(); hits != 0 {
		t.Fatalf("loopback target was hit %d times after redirect refusal, want 0", hits)
	}

	if _, err := tlsProdClient.Check(context.Background(), CheckOptions{
		FeedURL:               tlsSrv.URL + "/manifest-loopback-url.json",
		CurrentVersion:        "0.7.0",
		AllowUnsignedDevCheck: true,
	}); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("Check with http://127.0.0.1 archive URL err = %v, want HTTPS refusal", err)
	}
}

func TestClientCheckRetriesTransient503(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(Manifest{
			Version: "0.8.0",
			URL:     "https://github.com/SunneeYang/grove/releases/download/v0.8.0/grove.tar.gz",
			Size:    10,
		})
	}))
	defer srv.Close()

	client := fastTestClient()
	up, err := client.Check(context.Background(), CheckOptions{
		FeedURL:               srv.URL,
		CurrentVersion:        "0.7.0",
		AllowUnsignedDevCheck: true,
	})
	if err != nil || up == nil || up.Version != "0.8.0" {
		t.Fatalf("Check with transient 503 = (%+v, %v), want 0.8.0", up, err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
}

func TestClientDownloadVerifiedHappyPathSizeAndSignatureChecks(t *testing.T) {
	_, priv, pubB64 := testKeys(t)
	payload := []byte(strings.Repeat("grove-verified-binary-data-", 512))
	sum := sha256.Sum256(payload)
	appID := "com.grove.gitcontrol"
	target := "darwin-arm64"
	version := "0.8.0"
	sig2 := SignFile(priv, File{
		App:     appID,
		Kind:    "archive",
		Target:  target,
		Version: version,
	}, sum[:])

	var serveData atomic.Value
	serveData.Store(payload)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(serveData.Load().([]byte))
	}))
	defer srv.Close()

	client := fastTestClient()
	dir := t.TempDir()
	dest := filepath.Join(dir, "grove-0.8.0.tar.gz")

	up := &AvailableUpdate{
		Version:    version,
		URL:        srv.URL + "/grove.tar.gz",
		Size:       int64(len(payload)),
		Signature2: sig2,
	}

	var lastDown, lastTotal int64
	if err := client.DownloadVerified(context.Background(), up, appID, target, pubB64, dest, func(downloaded, total int64) {
		lastDown, lastTotal = downloaded, total
	}); err != nil {
		t.Fatalf("DownloadVerified() error: %v", err)
	}
	gotBytes, err := os.ReadFile(dest)
	if err != nil || string(gotBytes) != string(payload) {
		t.Fatalf("staged file mismatch: err=%v len=%d want=%d", err, len(gotBytes), len(payload))
	}
	if lastDown != int64(len(payload)) || lastTotal != int64(len(payload)) {
		t.Fatalf("progress = (%d, %d), want (%d, %d)", lastDown, lastTotal, len(payload), len(payload))
	}
	assertNoTempLeftovers(t, dir)

	// Size mismatch (response shorter than declared size) fails and leaves no temp file.
	shortDest := filepath.Join(dir, "short.tar.gz")
	serveData.Store(payload[:len(payload)-10])
	if err := client.DownloadVerified(context.Background(), up, appID, target, pubB64, shortDest, nil); err == nil {
		t.Fatal("DownloadVerified accepted short response")
	}
	assertMissing(t, shortDest)
	assertNoTempLeftovers(t, dir)

	// Size mismatch (response longer than declared size) fails and leaves no temp file.
	longDest := filepath.Join(dir, "long.tar.gz")
	serveData.Store(append(append([]byte(nil), payload...), 'X'))
	if err := client.DownloadVerified(context.Background(), up, appID, target, pubB64, longDest, nil); err == nil {
		t.Fatal("DownloadVerified accepted oversized response")
	}
	assertMissing(t, longDest)
	assertNoTempLeftovers(t, dir)

	// Bad signature (tampered payload of exact same size) fails and removes temp file.
	tampered := append([]byte(nil), payload...)
	tampered[0] ^= 0xff
	serveData.Store(tampered)
	badSigDest := filepath.Join(dir, "badsig.tar.gz")
	if err := client.DownloadVerified(context.Background(), up, appID, target, pubB64, badSigDest, nil); err == nil {
		t.Fatal("DownloadVerified accepted tampered payload")
	}
	assertMissing(t, badSigDest)
	assertNoTempLeftovers(t, dir)

	// Missing public key always rejected before download.
	serveData.Store(payload)
	if err := client.DownloadVerified(context.Background(), up, appID, target, "", filepath.Join(dir, "nokey.tar.gz"), nil); err == nil {
		t.Fatal("DownloadVerified allowed empty publicKey")
	}

	// Wrong target binding rejected and removes temp file.
	wrongTargetDest := filepath.Join(dir, "wrong-target.tar.gz")
	if err := client.DownloadVerified(context.Background(), up, appID, "linux-amd64", pubB64, wrongTargetDest, nil); err == nil {
		t.Fatal("DownloadVerified accepted wrong target signature binding")
	}
	assertMissing(t, wrongTargetDest)
	assertNoTempLeftovers(t, dir)
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s to not exist, stat err = %v", path, err)
	}
}

func assertNoTempLeftovers(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".grove-update-") {
			t.Fatalf("leftover temp file in %s: %s", dir, e.Name())
		}
	}
}
