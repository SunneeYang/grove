package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultUserAgent         = "grove-updater"
	defaultHeaderTimeout     = 30 * time.Second
	defaultStallTimeout      = 60 * time.Second
	maxManifestSignatureSize = 4 << 10 // 4 KiB
)

var defaultRetryBackoffs = []time.Duration{
	1 * time.Second,
	2 * time.Second,
	4 * time.Second,
}

var (
	errRedirect = errors.New("refusing redirect")

	// ErrUpdateKeyRequired is returned by Client.Check when PublicKey is empty
	// and AllowUnsignedDevCheck is false.
	ErrUpdateKeyRequired = errors.New("updater: update public key is required")
)

// CheckOptions configures a manifest check against a static update feed.
type CheckOptions struct {
	// FeedURL is either a full update-<target>.json URL or a base feed URL.
	// When Target is non-empty and FeedURL does not end with ".json",
	// ManifestName(Target) is appended automatically.
	FeedURL        string
	Target         string
	CurrentVersion string
	// PublicKey is the pinned base64 Ed25519 public key. When non-empty, Check
	// always parses it, fetches and cryptographically verifies the detached ".sig"
	// manifest signature before unmarshaling, and validates Signature2 format.
	// DownloadVerified ALWAYS requires a valid pinned PublicKey.
	PublicKey string
	// AllowUnsignedDevCheck explicitly permits a read-only manifest check when
	// PublicKey is empty (keyless dev builds). Defaults to false so missing keys
	// fail closed with ErrUpdateKeyRequired.
	AllowUnsignedDevCheck bool
	AppID                 string
	ReleasePageURL        string
}

// AvailableUpdate describes a newer release returned by Client.Check.
type AvailableUpdate struct {
	Version        string    `json:"version"`
	Notes          string    `json:"notes,omitempty"`
	Date           time.Time `json:"date,omitempty"`
	URL            string    `json:"url"`
	Size           int64     `json:"size"`
	Signature2     string    `json:"signature2,omitempty"`
	ReleasePageURL string    `json:"release_page_url,omitempty"`
	Manifest       Manifest  `json:"manifest"`
}

// Clone returns a deep copy safe to expose to UIs without aliasing slices.
func (u *AvailableUpdate) Clone() *AvailableUpdate {
	if u == nil {
		return nil
	}
	cp := *u
	cp.Manifest.Changelog = slices.Clone(u.Manifest.Changelog)
	cp.Manifest.Signatures = slices.Clone(u.Manifest.Signatures)
	if u.Manifest.Deltas != nil {
		cp.Manifest.Deltas = make([]Delta, len(u.Manifest.Deltas))
		for i, d := range u.Manifest.Deltas {
			d.Signatures = slices.Clone(d.Signatures)
			cp.Manifest.Deltas[i] = d
		}
	}
	cp.Manifest.Previous = slices.Clone(u.Manifest.Previous)
	return &cp
}

// Client fetches static update manifests and downloads Ed25519-verified archives.
type Client struct {
	HTTPClient    *http.Client
	UserAgent     string
	HeaderTimeout time.Duration
	StallTimeout  time.Duration
	RetryBackoffs []time.Duration
	// AllowInsecureLoopback permits plain HTTP to loopback hosts (localhost,
	// 127.0.0.1, ::1). Defaults to false so production always enforces HTTPS
	// on every request and redirect hop; enable only in tests.
	AllowInsecureLoopback bool
}

// NewClient returns a Client with default timeouts, retries, proxy, and HTTPS-only policy.
func NewClient() *Client {
	return &Client{}
}

var defaultHTTPClient struct {
	once   sync.Once
	client *http.Client
}

func baseHTTPClient() *http.Client {
	defaultHTTPClient.once.Do(func() {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = http.ProxyFromEnvironment
		defaultHTTPClient.client = &http.Client{
			Transport: tr,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return checkRedirectPolicy(req, via, false)
			},
		}
	})
	return defaultHTTPClient.client
}

func (c *Client) allowInsecureLoopback() bool {
	return c != nil && c.AllowInsecureLoopback
}

func (c *Client) httpClient() *http.Client {
	allowLoopback := c.allowInsecureLoopback()
	if c != nil && c.HTTPClient != nil {
		hc := *c.HTTPClient
		hc.Timeout = 0 // Enforced via header + stall timeouts so large archives are not cut short.
		policy := hc.CheckRedirect
		hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if err := checkRedirectPolicy(req, via, allowLoopback); err != nil {
				return err
			}
			if policy != nil {
				if err := policy(req, via); err != nil {
					return fmt.Errorf("%w: %w", errRedirect, err)
				}
			}
			return checkRedirectPolicy(req, via, allowLoopback)
		}
		return &hc
	}
	base := baseHTTPClient()
	if !allowLoopback {
		return base
	}
	hc := *base
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return checkRedirectPolicy(req, via, true)
	}
	return &hc
}

func (c *Client) userAgent() string {
	if c != nil && strings.TrimSpace(c.UserAgent) != "" {
		return c.UserAgent
	}
	return defaultUserAgent
}

func (c *Client) headerTimeout() time.Duration {
	if c != nil && c.HeaderTimeout > 0 {
		return c.HeaderTimeout
	}
	return defaultHeaderTimeout
}

func (c *Client) stallTimeout() time.Duration {
	if c != nil && c.StallTimeout > 0 {
		return c.StallTimeout
	}
	return defaultStallTimeout
}

func (c *Client) retryBackoffs() []time.Duration {
	if c != nil && c.RetryBackoffs != nil {
		return c.RetryBackoffs
	}
	return defaultRetryBackoffs
}

// FetchVerifiedManifestBytes fetches manifestURL (at most MaxManifestSize)
// under the client's HTTPS-only policy. When publicKey is non-empty, it parses
// publicKey, fetches manifestURL + ".sig" (at most 4 KiB), and verifies the
// detached Ed25519 signature over ManifestStatement(appID, target, sha256)
// before returning the manifest bytes.
func (c *Client) FetchVerifiedManifestBytes(ctx context.Context, manifestURL, appID, target, publicKey string) ([]byte, error) {
	manifestURL = strings.TrimSpace(manifestURL)
	if manifestURL == "" {
		return nil, errors.New("manifest URL is required")
	}

	var pub ed25519.PublicKey
	if pk := strings.TrimSpace(publicKey); pk != "" {
		var err error
		pub, err = ParsePublicKey(pk)
		if err != nil {
			return nil, err
		}
	}

	body, err := c.Open(ctx, manifestURL)
	if err != nil {
		return nil, err
	}
	raw, err := readBounded(body, MaxManifestSize, "manifest")
	body.Close()
	if err != nil {
		return nil, err
	}

	if pub != nil {
		sigURL, err := manifestSignatureURL(manifestURL)
		if err != nil {
			return nil, err
		}
		sigBody, err := c.Open(ctx, sigURL)
		if err != nil {
			return nil, fmt.Errorf("fetching manifest signature: %w", err)
		}
		sigRaw, err := readBounded(sigBody, maxManifestSignatureSize, "manifest signature")
		sigBody.Close()
		if err != nil {
			return nil, err
		}
		if err := VerifyManifestBytes(pub, appID, target, raw, string(sigRaw)); err != nil {
			return nil, err
		}
	}

	return raw, nil
}

// Check fetches the static update manifest and returns an AvailableUpdate when
// the published version is newer than opts.CurrentVersion, or (nil, nil) when
// already up to date.
func (c *Client) Check(ctx context.Context, opts CheckOptions) (*AvailableUpdate, error) {
	feedURL := strings.TrimSpace(opts.FeedURL)
	if feedURL == "" {
		return nil, errors.New("updater: feed URL is required")
	}
	publicKey := strings.TrimSpace(opts.PublicKey)
	if publicKey == "" && !opts.AllowUnsignedDevCheck {
		return nil, ErrUpdateKeyRequired
	}
	target := strings.TrimSpace(opts.Target)
	if target != "" && !strings.HasSuffix(feedURL, ".json") {
		feedURL = strings.TrimRight(feedURL, "/") + "/" + ManifestName(target)
	}

	raw, err := c.FetchVerifiedManifestBytes(ctx, feedURL, strings.TrimSpace(opts.AppID), target, publicKey)
	if err != nil {
		return nil, fmt.Errorf("updater: checking for updates: %w", err)
	}

	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("updater: checking for updates: %w", err)
	}
	if strings.TrimSpace(m.Version) == "" || strings.TrimSpace(m.URL) == "" {
		return nil, errors.New("updater: checking for updates: incomplete manifest")
	}
	if err := c.validateUpdateURL(m.URL); err != nil {
		return nil, fmt.Errorf("updater: checking for updates: %w", err)
	}

	if publicKey != "" {
		sigRaw := strings.TrimSpace(m.Signature2)
		if sigRaw == "" {
			return nil, errors.New("updater: checking for updates: manifest missing signature2")
		}
		sig, err := base64.StdEncoding.DecodeString(sigRaw)
		if err != nil || len(sig) != ed25519.SignatureSize {
			return nil, errors.New("updater: checking for updates: invalid signature2 format")
		}
	}

	if CompareSemver(m.Version, opts.CurrentVersion) <= 0 {
		return nil, nil
	}

	releasePage := strings.TrimSpace(opts.ReleasePageURL)
	if releasePage == "" {
		if prefix, _, ok := strings.Cut(feedURL, "/releases/latest/download"); ok && prefix != "" {
			releasePage = prefix + "/releases/latest"
		}
	}

	date, _ := time.Parse(time.RFC3339, m.Date)
	return &AvailableUpdate{
		Version:        m.Version,
		Notes:          m.NotesSince(opts.CurrentVersion),
		Date:           date,
		URL:            m.URL,
		Size:           m.Size,
		Signature2:     m.Signature2,
		ReleasePageURL: releasePage,
		Manifest:       m,
	}, nil
}

// DownloadVerified streams the update archive to a temporary file beside
// destPath, checks its exact byte size and SHA-256 Ed25519 Signature2 against
// File{App: appID, Kind: "archive", Target: target, Version: up.Version}, and
// atomically renames the file to destPath only after verification succeeds.
// On any error the temporary file is removed.
func (c *Client) DownloadVerified(
	ctx context.Context,
	up *AvailableUpdate,
	appID, target, publicKey, destPath string,
	progress func(downloaded, total int64),
) error {
	if up == nil {
		return errors.New("updater: update is nil")
	}
	if strings.TrimSpace(up.URL) == "" || strings.TrimSpace(up.Version) == "" {
		return errors.New("updater: update missing url or version")
	}
	if strings.TrimSpace(target) == "" {
		return errors.New("updater: target is required")
	}
	if strings.TrimSpace(destPath) == "" {
		return errors.New("updater: destination path is required")
	}
	pub, err := ParsePublicKey(publicKey)
	if err != nil {
		return fmt.Errorf("updater: downloading update: %w", err)
	}
	if strings.TrimSpace(up.Signature2) == "" {
		return errors.New("updater: downloading update: missing signature2")
	}
	if up.Size <= 0 || up.Size > MaxArchiveSize {
		return fmt.Errorf("updater: downloading update: invalid size %d", up.Size)
	}
	if err := c.validateUpdateURL(up.URL); err != nil {
		return fmt.Errorf("updater: downloading update: %w", err)
	}

	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("updater: downloading update: %w", err)
	}

	body, err := c.Open(ctx, up.URL)
	if err != nil {
		return fmt.Errorf("updater: downloading update: %w", err)
	}
	defer body.Close()

	tmp, err := os.CreateTemp(dir, ".grove-update-*")
	if err != nil {
		return fmt.Errorf("updater: downloading update: %w", err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	sum := sha256.New()
	pr := &progressReader{
		r:     io.LimitReader(body, up.Size+1),
		total: up.Size,
		fn:    progress,
	}
	n, copyErr := io.Copy(io.MultiWriter(tmp, sum), pr)
	closeErr := tmp.Close()
	if copyErr != nil {
		return fmt.Errorf("updater: downloading update: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("updater: downloading update: %w", closeErr)
	}
	if n != up.Size {
		return fmt.Errorf("updater: downloading update: downloaded %d bytes, want %d", n, up.Size)
	}

	file := File{
		App:     appID,
		Kind:    "archive",
		Target:  target,
		Version: up.Version,
	}
	if err := VerifyFile(pub, file, sum.Sum(nil), up.Signature2); err != nil {
		return fmt.Errorf("updater: downloading update: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("updater: staging update: %w", err)
	}
	committed = true
	return nil
}

// Open fetches rawURL under the client's HTTPS-only policy, header and stall
// timeouts, and transient-error retry rules.
func (c *Client) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if err := c.validateUpdateURL(rawURL); err != nil {
		return nil, err
	}
	client := c.httpClient()
	backoffs := c.retryBackoffs()
	headerTimeout := c.headerTimeout()
	stallTimeout := c.stallTimeout()
	ua := c.userAgent()

	for try := 0; ; try++ {
		reqCtx, cancel := context.WithCancel(ctx)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		req.Header.Set("User-Agent", ua)

		headers := time.AfterFunc(headerTimeout, cancel)
		resp, err := client.Do(req)
		if !headers.Stop() && ctx.Err() == nil {
			if err == nil {
				resp.Body.Close()
			}
			err = fmt.Errorf("GET %s: no response within %v", rawURL, headerTimeout)
		}

		var wait time.Duration
		switch {
		case err != nil:
			cancel()
			if ctx.Err() != nil || try >= len(backoffs) || errors.Is(err, errRedirect) {
				return nil, err
			}
		case resp.StatusCode == http.StatusOK:
			return newStalledBody(resp.Body, cancel, stallTimeout), nil
		default:
			resp.Body.Close()
			cancel()
			if !transientStatus(resp.StatusCode) || try >= len(backoffs) {
				return nil, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
			}
			wait = retryAfter(resp.Header.Get("Retry-After"))
		}

		wait = max(wait, backoffs[try])
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

func readBounded(r io.Reader, maxBytes int64, label string) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", label, maxBytes)
	}
	return raw, nil
}

func manifestSignatureURL(manifestURL string) (string, error) {
	u, err := url.Parse(manifestURL)
	if err != nil {
		return "", err
	}
	u.Path += ".sig"
	if u.RawPath != "" {
		u.RawPath += ".sig"
	}
	return u.String(), nil
}

func (c *Client) validateUpdateURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	if u.Host == "" {
		return fmt.Errorf("invalid update URL %q: missing host", rawURL)
	}
	if !schemeAllowed(u, c.allowInsecureLoopback()) {
		return fmt.Errorf("refusing to download %s: updates need HTTPS", u.Redacted())
	}
	return nil
}

func checkRedirectPolicy(req *http.Request, via []*http.Request, allowLoopback bool) error {
	if len(via) >= 10 {
		return fmt.Errorf("%w: stopped after 10", errRedirect)
	}
	if req.URL == nil || req.URL.Host == "" || !schemeAllowed(req.URL, allowLoopback) {
		var target string
		if req.URL != nil {
			target = req.URL.Redacted()
		}
		return fmt.Errorf("%w to %s: updates need HTTPS", errRedirect, target)
	}
	return nil
}

func schemeAllowed(u *url.URL, allowLoopback bool) bool {
	if u == nil {
		return false
	}
	if strings.EqualFold(u.Scheme, "https") {
		return true
	}
	return allowLoopback && strings.EqualFold(u.Scheme, "http") && isLoopback(u.Hostname())
}

func transientStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	}
	return false
}

func retryAfter(h string) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h))
	if err != nil || n <= 0 {
		return 0
	}
	return min(time.Duration(n)*time.Second, 30*time.Second)
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type stalledBody struct {
	body    io.ReadCloser
	cancel  context.CancelFunc
	d       time.Duration
	last    atomic.Int64
	stalled atomic.Bool

	mu    sync.Mutex
	done  bool
	timer *time.Timer
}

func newStalledBody(body io.ReadCloser, cancel context.CancelFunc, timeout time.Duration) *stalledBody {
	b := &stalledBody{body: body, cancel: cancel, d: timeout}
	b.last.Store(time.Now().UnixNano())
	interval := max(timeout/4, time.Millisecond)
	b.mu.Lock()
	b.timer = time.AfterFunc(interval, b.check)
	b.mu.Unlock()
	return b
}

func (b *stalledBody) check() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done {
		return
	}
	if time.Since(time.Unix(0, b.last.Load())) >= b.d {
		b.stalled.Store(true)
		b.cancel()
		return
	}
	b.timer.Reset(max(b.d/4, time.Millisecond))
}

func (b *stalledBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		b.last.Store(time.Now().UnixNano())
	}
	if err != nil && b.stalled.Load() {
		return n, errors.New("the download stalled: the connection sent nothing")
	}
	return n, err
}

func (b *stalledBody) Close() error {
	b.mu.Lock()
	b.done = true
	if b.timer != nil {
		b.timer.Stop()
	}
	b.mu.Unlock()
	b.cancel()
	return b.body.Close()
}

type progressReader struct {
	r     io.Reader
	n     int64
	total int64
	fn    func(downloaded, total int64)
	last  time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	if p.fn != nil && (err != nil || p.n >= p.total || time.Since(p.last) > 100*time.Millisecond) {
		p.last = time.Now()
		p.fn(min(p.n, p.total), p.total)
	}
	return n, err
}
