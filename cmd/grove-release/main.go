package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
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
	"time"

	"grove/internal/buildinfo"
	"grove/internal/updater"
)

const (
	defaultChangelog   = "CHANGELOG.md"
	defaultDeltas      = 3
	maxChangelogBytes  = 64 << 10
	manifestHTTPExpiry = 30 * time.Second
	archiveHTTPExpiry  = 10 * time.Minute
)

var errNotPublished = errors.New("not published")

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "grove-release: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return usageError()
	}
	switch args[0] {
	case "keygen":
		return runKeygen(args[1:], stdout, stderr)
	case "pubkey":
		return runPubkey(args[1:], stdout, stderr)
	case "package":
		return runPackage(args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown subcommand %q (expected keygen, pubkey, or package)", args[0])
	}
}

func usageError() error {
	return errors.New("usage: grove-release <keygen|pubkey|package> [flags]")
}

func runKeygen(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	privB64 := base64.StdEncoding.EncodeToString(priv)
	fmt.Fprintf(stdout, "PUBLIC KEY  (safe to embed in builds via UPDATE_PUBLIC_KEY):\n%s\n\n", pubB64)
	fmt.Fprintf(stdout, "PRIVATE KEY (KEEP SECRET — never commit to Git!):\n%s\n\n", privB64)
	fmt.Fprintf(stdout, "Store the private key in your secret manager / CI secret as GROVE_UPDATE_PRIVATE_KEY\n")
	fmt.Fprintf(stdout, "or in a chmod 600 file referenced by GROVE_UPDATE_PRIVATE_KEY_FILE.\n")
	return nil
}

func runPubkey(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("pubkey", flag.ContinueOnError)
	fs.SetOutput(stderr)
	privFlag := fs.String("private-key", "", "base64 Ed25519 private key (falls back to GROVE_UPDATE_PRIVATE_KEY)")
	privFileFlag := fs.String("private-key-file", "", "path to file containing base64 Ed25519 private key (falls back to GROVE_UPDATE_PRIVATE_KEY_FILE)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	priv, err := loadPrivateKey(*privFlag, *privFileFlag)
	if err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)
	fmt.Fprintln(stdout, base64.StdEncoding.EncodeToString(pub))
	return nil
}

type packageOptions struct {
	Target         string
	Version        string
	AppID          string
	Input          string
	OutDir         string
	BaseURL        string
	PrevManifest   string
	Changelog      string
	ChangelogSet   bool
	PrivateKey     string
	PrivateKeyFile string
	Deltas         int
}

func runPackage(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("package", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var opts packageOptions
	fs.StringVar(&opts.Target, "target", "", "release target (e.g. darwin-arm64, darwin-amd64, windows-amd64, windows-arm64, android-arm64)")
	fs.StringVar(&opts.Version, "version", "", "semantic release version (e.g. 0.8.0)")
	fs.StringVar(&opts.AppID, "app-id", "", "application identifier (defaults to com.grove.gitcontrol or dev.grove.mobile for android-*)")
	fs.StringVar(&opts.Input, "input", "", "path to Grove.app (macOS), app directory (Windows), or signed .apk (Android)")
	fs.StringVar(&opts.OutDir, "out-dir", "", "output directory for packaged archive, deltas, and manifest")
	fs.StringVar(&opts.BaseURL, "base-url", "", "base download URL for release assets")
	fs.StringVar(&opts.PrevManifest, "prev-manifest", "", "optional URL or local path to previous update-<target>.json for delta generation")
	fs.StringVar(&opts.Changelog, "changelog", defaultChangelog, "path to CHANGELOG.md (empty to skip)")
	fs.StringVar(&opts.PrivateKey, "private-key", "", "base64 Ed25519 private key")
	fs.StringVar(&opts.PrivateKeyFile, "private-key-file", "", "path to file containing base64 Ed25519 private key")
	fs.IntVar(&opts.Deltas, "deltas", defaultDeltas, "number of previous versions to generate binary deltas from (0 to disable)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "changelog" {
			opts.ChangelogSet = true
		}
	})
	return executePackage(opts, stdout, stderr)
}

func executePackage(opts packageOptions, stdout, stderr io.Writer) error {
	opts.Target = strings.TrimSpace(opts.Target)
	opts.Version = strings.TrimPrefix(strings.TrimSpace(opts.Version), "v")
	opts.BaseURL = strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	opts.Input = strings.TrimSpace(opts.Input)
	opts.OutDir = strings.TrimSpace(opts.OutDir)
	opts.PrevManifest = strings.TrimSpace(opts.PrevManifest)

	if opts.Target == "" {
		return errors.New("--target is required")
	}
	if versionBad(opts.Version) {
		return fmt.Errorf("invalid --version %q", opts.Version)
	}
	if opts.Input == "" {
		return errors.New("--input is required")
	}
	if opts.OutDir == "" {
		return errors.New("--out-dir is required")
	}
	if opts.BaseURL == "" {
		return errors.New("--base-url is required")
	}
	if opts.Deltas < 0 {
		return fmt.Errorf("--deltas must be >= 0, got %d", opts.Deltas)
	}

	isAndroid := strings.HasPrefix(opts.Target, "android-")
	isDarwin := strings.HasPrefix(opts.Target, "darwin-")
	isWindows := strings.HasPrefix(opts.Target, "windows-")
	if !isAndroid && !isDarwin && !isWindows {
		return fmt.Errorf("unsupported target %q (expected darwin-*, windows-*, or android-*)", opts.Target)
	}

	if opts.AppID == "" {
		if isAndroid {
			opts.AppID = buildinfo.AndroidIdentifier
		} else {
			opts.AppID = buildinfo.AppIdentifier
		}
	}

	priv, err := loadPrivateKey(opts.PrivateKey, opts.PrivateKeyFile)
	if err != nil {
		return err
	}

	notes, history, err := loadReleaseNotes(opts.Changelog, opts.ChangelogSet, opts.Version, stderr)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return err
	}

	var manifest updater.Manifest
	manifest.Version = opts.Version
	manifest.Notes = notes
	manifest.Changelog = history
	manifest.Date = time.Now().UTC().Format(time.RFC3339)

	if isAndroid {
		if err := packageAndroid(opts, priv, &manifest); err != nil {
			return err
		}
	} else {
		if err := packageDesktop(opts, priv, isDarwin, &manifest, stderr); err != nil {
			return err
		}
	}

	data, err := marshalUpdateManifest(manifest)
	if err != nil {
		return err
	}
	manifestPath := filepath.Join(opts.OutDir, updater.ManifestName(opts.Target))
	if err := os.WriteFile(manifestPath, append(data, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "packaged %s v%s -> %s\n", opts.Target, opts.Version, manifestPath)
	return nil
}

func packageAndroid(opts packageOptions, priv ed25519.PrivateKey, m *updater.Manifest) error {
	info, err := os.Stat(opts.Input)
	if err != nil {
		return fmt.Errorf("stat android apk: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("android --input %q must be a regular .apk file", opts.Input)
	}

	apkName := filepath.Base(opts.Input)
	destPath := filepath.Join(opts.OutDir, apkName)

	inAbs, err := filepath.Abs(opts.Input)
	if err != nil {
		return err
	}
	outAbs, err := filepath.Abs(destPath)
	if err != nil {
		return err
	}

	var size int64
	var digest []byte
	if inAbs == outAbs {
		size, digest, err = hashFile(destPath)
	} else {
		size, digest, err = copyAndHashFile(opts.Input, destPath)
	}
	if err != nil {
		return err
	}

	file := updater.File{
		App:     opts.AppID,
		Kind:    "archive",
		Target:  opts.Target,
		Version: opts.Version,
	}
	m.URL = joinAssetURL(opts.BaseURL, apkName)
	m.Size = size
	m.Signature = updater.Sign(priv, digest)
	m.Signature2 = updater.SignFile(priv, file, digest)
	return nil
}

func packageDesktop(opts packageOptions, priv ed25519.PrivateKey, isDarwin bool, m *updater.Manifest, stderr io.Writer) error {
	info, err := os.Stat(opts.Input)
	if err != nil {
		return fmt.Errorf("stat input: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("desktop --input %q must be a directory", opts.Input)
	}

	cleanInput := filepath.Clean(opts.Input)
	var archiveDir string
	var archiveEntries []string
	if isDarwin {
		if !strings.HasSuffix(filepath.Base(cleanInput), ".app") {
			return fmt.Errorf("macOS --input %q must be an .app bundle", opts.Input)
		}
		archiveDir = filepath.Dir(cleanInput)
		archiveEntries = []string{filepath.Base(cleanInput)}
	} else {
		dirEntries, err := os.ReadDir(cleanInput)
		if err != nil {
			return err
		}
		if len(dirEntries) == 0 {
			return fmt.Errorf("windows --input directory %q is empty", opts.Input)
		}
		archiveDir = cleanInput
		for _, e := range dirEntries {
			archiveEntries = append(archiveEntries, e.Name())
		}
	}

	archiveName := fmt.Sprintf("grove-update-v%s-%s.tar.gz", opts.Version, opts.Target)
	archivePath := filepath.Join(opts.OutDir, archiveName)
	file := updater.File{
		App:     opts.AppID,
		Kind:    "archive",
		Target:  opts.Target,
		Version: opts.Version,
	}
	size, sig, sig2, err := writeSignedFile(archivePath, priv, file, func(w io.Writer) error {
		return writeArchive(w, archiveDir, archiveEntries)
	})
	if err != nil {
		return err
	}
	m.URL = joinAssetURL(opts.BaseURL, archiveName)
	m.Size = size
	m.Signature = sig
	m.Signature2 = sig2

	if opts.Deltas == 0 || opts.PrevManifest == "" {
		return nil
	}
	return generateDeltas(opts, priv, isDarwin, cleanInput, m, stderr)
}

func generateDeltas(opts packageOptions, priv ed25519.PrivateKey, isDarwin bool, newAppDir string, m *updater.Manifest, stderr io.Writer) error {
	published, err := loadPreviousManifest(opts.PrevManifest)
	if err != nil {
		if errors.Is(err, errNotPublished) {
			fmt.Fprintf(stderr, "skipping deltas for %s: no prior manifest published at %s\n", opts.Target, opts.PrevManifest)
		} else {
			fmt.Fprintf(stderr, "warning: skipping deltas for %s: %v\n", opts.Target, err)
		}
		return nil
	}

	candidates := append([]updater.Archive{{
		Version:    published.Version,
		URL:        published.URL,
		Size:       published.Size,
		Signature:  published.Signature,
		Signature2: published.Signature2,
	}}, published.Previous...)

	var bases []updater.Archive
	for _, a := range candidates {
		v := strings.TrimPrefix(strings.TrimSpace(a.Version), "v")
		if versionBad(v) {
			fmt.Fprintf(stderr, "warning: skipping invalid delta base version %q for %s\n", a.Version, opts.Target)
			continue
		}
		a.Version = v
		if updater.CompareSemver(a.Version, opts.Version) < 0 && !slices.ContainsFunc(bases, func(b updater.Archive) bool {
			return b.Version == a.Version
		}) {
			bases = append(bases, a)
		}
	}
	if len(bases) == 0 {
		fmt.Fprintf(stderr, "skipping deltas for %s: published version is %q\n", opts.Target, published.Version)
		return nil
	}

	bases = bases[:min(len(bases), opts.Deltas)]
	m.Previous = bases[:min(len(bases), opts.Deltas-1)]

	workDir, err := os.MkdirTemp(opts.OutDir, ".delta-work-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)

	pub := priv.Public().(ed25519.PublicKey)
	for i, base := range bases {
		deltaName := fmt.Sprintf("grove-update-v%s-to-v%s-%s.delta", base.Version, opts.Version, opts.Target)
		deltaOut, ok := safeJoin(opts.OutDir, deltaName)
		if !ok {
			fmt.Fprintf(stderr, "warning: skipping delta from %s for %s: unsafe path\n", base.Version, opts.Target)
			continue
		}
		d, err := buildOneDelta(opts, priv, pub, isDarwin, base, filepath.Join(workDir, strconv.Itoa(i)), deltaOut, newAppDir)
		if err != nil {
			fmt.Fprintf(stderr, "warning: skipping delta from %s for %s: %v\n", base.Version, opts.Target, err)
			continue
		}
		if d.Size >= m.Size {
			_ = os.Remove(deltaOut)
			fmt.Fprintf(stderr, "skipping delta from %s for %s: delta (%d bytes) >= full archive (%d bytes)\n", base.Version, opts.Target, d.Size, m.Size)
			continue
		}
		d.URL = joinAssetURL(opts.BaseURL, deltaName)
		m.Deltas = append(m.Deltas, d)
		fmt.Fprintf(stderr, "created delta %s -> %s for %s (%d bytes vs %d bytes full)\n", base.Version, opts.Version, opts.Target, d.Size, m.Size)
	}
	return nil
}

func buildOneDelta(opts packageOptions, priv ed25519.PrivateKey, pub ed25519.PublicKey, isDarwin bool, base updater.Archive, workDir, deltaPath, newAppDir string) (updater.Delta, error) {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return updater.Delta{}, err
	}
	archivePath := filepath.Join(workDir, "base.tar.gz")
	if err := fetchVerifiedBaseArchive(base, opts.AppID, opts.Target, pub, archivePath); err != nil {
		return updater.Delta{}, err
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return updater.Delta{}, err
	}
	oldDir := filepath.Join(workDir, "app")
	err = extractArchive(f, oldDir)
	f.Close()
	if err != nil {
		return updater.Delta{}, err
	}

	if isDarwin {
		all, err := os.ReadDir(oldDir)
		if err != nil {
			return updater.Delta{}, err
		}
		if len(all) != 1 || !strings.HasSuffix(all[0].Name(), ".app") {
			return updater.Delta{}, errors.New("base archive holds no app bundle")
		}
		oldDir = filepath.Join(oldDir, all[0].Name())
	}

	deltaFile := updater.File{
		App:     opts.AppID,
		Kind:    "delta",
		Target:  opts.Target,
		Version: opts.Version,
		From:    base.Version,
	}
	size, sig, sig2, err := writeSignedFile(deltaPath, priv, deltaFile, func(w io.Writer) error {
		return writeDelta(w, base.Version, opts.Version, oldDir, newAppDir, nil)
	})
	if err != nil {
		_ = os.Remove(deltaPath)
		return updater.Delta{}, err
	}
	return updater.Delta{
		From:       base.Version,
		Size:       size,
		Signature:  sig,
		Signature2: sig2,
	}, nil
}

func fetchVerifiedBaseArchive(base updater.Archive, appID, target string, pub ed25519.PublicKey, destPath string) error {
	if base.Size <= 0 || base.Size > updater.MaxArchiveSize {
		return fmt.Errorf("invalid base archive size %d", base.Size)
	}
	if strings.TrimSpace(base.Signature2) == "" && strings.TrimSpace(base.Signature) == "" {
		return errors.New("base archive has no signature")
	}

	rc, err := openResource(base.URL, archiveHTTPExpiry)
	if err != nil {
		return err
	}
	defer rc.Close()

	f, err := os.Create(destPath)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(rc, base.Size+1))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != base.Size {
		return fmt.Errorf("base archive has %d bytes, want %d", n, base.Size)
	}
	digest := h.Sum(nil)

	if strings.TrimSpace(base.Signature2) != "" {
		file := updater.File{
			App:     appID,
			Kind:    "archive",
			Target:  target,
			Version: base.Version,
		}
		if err := updater.VerifyFile(pub, file, digest, base.Signature2); err != nil {
			return err
		}
	}
	if strings.TrimSpace(base.Signature) != "" {
		if err := updater.Verify(pub, digest, base.Signature); err != nil {
			return err
		}
	}
	return nil
}

func loadPreviousManifest(src string) (*updater.Manifest, error) {
	rc, err := openResource(src, manifestHTTPExpiry)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, updater.MaxManifestSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > updater.MaxManifestSize {
		return nil, fmt.Errorf("previous manifest exceeds %d bytes", updater.MaxManifestSize)
	}
	var m updater.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if strings.TrimSpace(m.Version) == "" || strings.TrimSpace(m.URL) == "" {
		return nil, errors.New("incomplete previous manifest")
	}
	return &m, nil
}

func openResource(src string, timeout time.Duration) (io.ReadCloser, error) {
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		if err := validateHTTPURL(src); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		req.Header.Set("User-Agent", "grove-release")
		client := &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return errors.New("too many redirects")
				}
				return validateHTTPURL(req.URL.String())
			},
		}
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			return nil, err
		}
		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			cancel()
			return nil, errNotPublished
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			cancel()
			return nil, fmt.Errorf("GET %s: %s", src, resp.Status)
		}
		return &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}, nil
	}

	path := src
	if strings.HasPrefix(src, "file://") {
		u, err := url.Parse(src)
		if err != nil {
			return nil, err
		}
		path = u.Path
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errNotPublished
		}
		return nil, err
	}
	return f, nil
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Host == "" {
		return fmt.Errorf("invalid URL %q: missing host", raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && isLoopback(u.Hostname()) {
		return nil
	}
	return fmt.Errorf("refusing insecure URL %q: HTTPS required", u.Redacted())
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func loadPrivateKey(keyFlag, fileFlag string) (ed25519.PrivateKey, error) {
	raw := strings.TrimSpace(keyFlag)
	if raw == "" && strings.TrimSpace(fileFlag) != "" {
		b, err := os.ReadFile(strings.TrimSpace(fileFlag))
		if err != nil {
			return nil, fmt.Errorf("read private key file: %w", err)
		}
		raw = strings.TrimSpace(string(b))
	}
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("GROVE_UPDATE_PRIVATE_KEY"))
	}
	if raw == "" {
		if envFile := strings.TrimSpace(os.Getenv("GROVE_UPDATE_PRIVATE_KEY_FILE")); envFile != "" {
			b, err := os.ReadFile(envFile)
			if err != nil {
				return nil, fmt.Errorf("read GROVE_UPDATE_PRIVATE_KEY_FILE: %w", err)
			}
			raw = strings.TrimSpace(string(b))
		}
	}
	if raw == "" {
		return nil, errors.New("update signing private key required (--private-key, --private-key-file, GROVE_UPDATE_PRIVATE_KEY, or GROVE_UPDATE_PRIVATE_KEY_FILE)")
	}
	return updater.ParsePrivateKey(raw)
}

func loadReleaseNotes(path string, explicit bool, version string, stderr io.Writer) (string, []updater.ReleaseNote, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if !explicit && errors.Is(err, os.ErrNotExist) {
			return "", nil, nil
		}
		return "", nil, fmt.Errorf("read changelog %s: %w", path, err)
	}
	notes, history := parseChangelog(string(b), version)
	if notes == "" {
		fmt.Fprintf(stderr, "warning: %s has no \"## %s\" section\n", path, version)
	}
	return notes, history, nil
}

func writeSignedFile(path string, priv ed25519.PrivateKey, file updater.File, writeFn func(io.Writer) error) (int64, string, string, error) {
	f, err := os.Create(path)
	if err != nil {
		return 0, "", "", err
	}
	h := sha256.New()
	err = writeFn(io.MultiWriter(f, h))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return 0, "", "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, "", "", err
	}
	digest := h.Sum(nil)
	return info.Size(), updater.Sign(priv, digest), updater.SignFile(priv, file, digest), nil
}

func copyAndHashFile(src, dst string) (int64, []byte, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, nil, err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return 0, nil, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dst)
		return 0, nil, err
	}
	return n, h.Sum(nil), nil
}

func hashFile(path string) (int64, []byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, nil, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, nil, err
	}
	return n, h.Sum(nil), nil
}

func marshalUpdateManifest(m updater.Manifest) ([]byte, error) {
	history := m.Changelog
	m.Changelog = nil
	base, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	available := updater.MaxManifestSize - len(base) - 1
	if available < 0 {
		return nil, fmt.Errorf("update manifest exceeds %d bytes", updater.MaxManifestSize)
	}
	budget := min(available, maxChangelogBytes)
	left := budget
	for i, note := range history {
		left -= len(note.Version) + len(note.Notes)
		if left < 0 {
			history = history[:i]
			break
		}
	}
	limit := len(base) + budget
	for len(history) > 0 {
		m.Changelog = history
		data, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			return nil, err
		}
		if len(data) <= limit {
			return data, nil
		}
		history = history[:len(history)-1]
	}
	return base, nil
}

func joinAssetURL(baseURL, name string) string {
	return strings.TrimRight(baseURL, "/") + "/" + url.PathEscape(name)
}

func safeJoin(dir, name string) (string, bool) {
	p := filepath.Join(dir, name)
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return p, true
}

func versionBad(v string) bool {
	if v == "" || v[0] < '0' || v[0] > '9' || strings.Contains(v, "..") {
		return true
	}
	return strings.ContainsFunc(v, func(r rune) bool {
		return !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '.' || r == '-' || r == '+')
	})
}
