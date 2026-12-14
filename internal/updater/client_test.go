package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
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
		RetryBackoffs: []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond},
	}
}

func TestClientCheckNewerUpToDateAndValidation(t *testing.T) {
	_, priv, pubB64 := testKeys(t)
	payload := []byte("signed-grove-archive-bytes")
	sum := sha256.Sum256(payload)
	sig2 := SignFile(priv, File{
		App:     "com.grove.gitcontrol",
		Kind:    "archive",
		Target:  "darwin-arm64",
		Version: "0.8.0",
	}, sum[:])

	var gotUA, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotPath = r.URL.Path
		m := Manifest{
			Version:    "0.8.0",
			Notes:      "Release 0.8.0",
			Date:       "2026-12-14T00:00:00Z",
			URL:        "https://github.com/SunneeYang/grove/releases/download/v0.8.0/grove.tar.gz",
			Size:       int64(len(payload)),
			Signature2: sig2,
			Changelog: ReleaseHistory{
				{Version: "0.7.5", Notes: "Intermediate release"},
			},
		}
		_ = json.NewEncoder(w).Encode(m)
	}))
	defer srv.Close()

	client := fastTestClient()

	// Newer version returned with aggregated notes and resolved manifest path.
	up, err := client.Check(context.Background(), CheckOptions{
		FeedURL:        srv.URL,
		Target:         "darwin-arm64",
		CurrentVersion: "0.7.0",
		PublicKey:      pubB64,
		AppID:          "com.grove.gitcontrol",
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
	if gotPath != "/update-darwin-arm64.json" {
		t.Errorf("request path = %q, want /update-darwin-arm64.json", gotPath)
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
			Target:         "darwin-arm64",
			CurrentVersion: cur,
			PublicKey:      pubB64,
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
	if _, err := client.Check(context.Background(), CheckOptions{FeedURL: badJSON.URL, CurrentVersion: "0.7.0"}); err == nil {
		t.Fatal("Check accepted malformed JSON")
	}

	// Unsigned manifest: allowed for read-only notify (empty PublicKey), rejected when PublicKey is pinned.
	unsigned := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Manifest{
			Version: "0.8.0",
			URL:     "https://github.com/SunneeYang/grove/releases/download/v0.8.0/grove.tar.gz",
			Size:    100,
		})
	}))
	defer unsigned.Close()

	up, err := client.Check(context.Background(), CheckOptions{
		FeedURL:        unsigned.URL,
		CurrentVersion: "0.7.0",
	})
	if err != nil || up == nil || up.Version != "0.8.0" {
		t.Fatalf("read-only Check without PublicKey = (%+v, %v), want version 0.8.0", up, err)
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
		FeedURL:        downgrade.URL,
		CurrentVersion: "0.7.0",
	}); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("Check downgrade redirect err = %v, want HTTPS refusal", err)
	}
	if hits := redirectHits.Load(); hits != 1 {
		t.Fatalf("downgrade redirect was retried: hits = %d, want 1", hits)
	}

	// Non-HTTPS non-loopback feed URL rejected immediately.
	if _, err := client.Check(context.Background(), CheckOptions{
		FeedURL:        "http://example.com/update-darwin-arm64.json",
		CurrentVersion: "0.7.0",
	}); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("non-HTTPS URL err = %v, want HTTPS refusal", err)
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
		FeedURL:        srv.URL,
		CurrentVersion: "0.7.0",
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
