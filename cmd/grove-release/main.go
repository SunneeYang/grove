package main

import (
	"archive/tar"
	"compress/gzip"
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
	"io/fs"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"grove/internal/buildinfo"
	"grove/internal/updater"
)

const (
	defaultChangelog    = "CHANGELOG.md"
	defaultDeltas       = 3
	maxChangelogBytes   = 64 << 10
	maxManifestSigBytes = 4 << 10
	manifestHTTPExpiry  = 30 * time.Second
	archiveHTTPExpiry   = 10 * time.Minute
	androidArm64ABI     = "arm64-v8a"
)

type targetKind uint8

const (
	targetDesktopDarwin targetKind = iota + 1
	targetDesktopWindows
	targetLinuxCLI
	targetAndroidAPK
)

// allowedTargets defines the exact set of supported release targets.
// Keep this aligned with scripts/package-release.sh (verified by unit tests).
var allowedTargets = map[string]targetKind{
	"darwin-arm64":  targetDesktopDarwin,
	"darwin-amd64":  targetDesktopDarwin,
	"windows-amd64": targetDesktopWindows,
	"windows-arm64": targetDesktopWindows,
	"linux-amd64":   targetLinuxCLI,
	"linux-arm64":   targetLinuxCLI,
	"android-arm64": targetAndroidAPK,
}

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
	case "archive":
		return runArchive(args[1:], stdout, stderr)
	case "package":
		return runPackage(args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown subcommand %q (expected keygen, pubkey, archive, or package)", args[0])
	}
}

func usageError() error {
	return errors.New("usage: grove-release <keygen|pubkey|archive|package> [flags]")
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
	privFileFlag := fs.String("private-key-file", "", "path to file containing base64 Ed25519 private key (falls back to GROVE_UPDATE_PRIVATE_KEY_FILE / GROVE_UPDATE_PRIVATE_KEY)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	priv, err := loadPrivateKey(*privFileFlag, stderr)
	if err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)
	fmt.Fprintln(stdout, base64.StdEncoding.EncodeToString(pub))
	return nil
}

type archiveOptions struct {
	Target  string
	Version string
	Input   string
	OutDir  string
}

func runArchive(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("archive", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var opts archiveOptions
	fs.StringVar(&opts.Target, "target", "", "desktop release target (darwin-arm64, darwin-amd64, windows-amd64, windows-arm64)")
	fs.StringVar(&opts.Version, "version", "", "semantic release version (e.g. 0.8.0)")
	fs.StringVar(&opts.Input, "input", "", "path to Grove.app (macOS) or app directory (Windows)")
	fs.StringVar(&opts.OutDir, "out-dir", "", "output directory for unsigned grove-update-v<version>-<target>.tar.gz")

	if err := fs.Parse(args); err != nil {
		return err
	}
	return executeArchive(opts, stdout)
}

func executeArchive(opts archiveOptions, stdout io.Writer) error {
	opts.Target = strings.TrimSpace(opts.Target)
	opts.Version = strings.TrimPrefix(strings.TrimSpace(opts.Version), "v")
	opts.Input = strings.TrimSpace(opts.Input)
	opts.OutDir = strings.TrimSpace(opts.OutDir)

	if opts.Target == "" {
		return errors.New("--target is required")
	}
	kind, ok := allowedTargets[opts.Target]
	if !ok || (kind != targetDesktopDarwin && kind != targetDesktopWindows) {
		return fmt.Errorf("unsupported archive target %q (expected darwin-arm64, darwin-amd64, windows-amd64, or windows-arm64)", opts.Target)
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

	archiveDir, archiveEntries, err := resolveDesktopDirectory(opts.Input, kind == targetDesktopDarwin)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return err
	}

	archiveName := desktopArchiveName(opts.Version, opts.Target)
	archivePath := filepath.Join(opts.OutDir, archiveName)
	f, err := os.Create(archivePath)
	if err != nil {
		return err
	}
	err = writeArchive(f, archiveDir, archiveEntries)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(archivePath)
		return err
	}
	fmt.Fprintf(stdout, "archived %s v%s -> %s\n", opts.Target, opts.Version, archivePath)
	return nil
}

type packageOptions struct {
	Target             string
	Version            string
	AppID              string
	Input              string
	OutDir             string
	BaseURL            string
	PrevManifest       string
	PrevManifestFile   string
	Changelog          string
	ChangelogSet       bool
	PrivateKeyFile     string
	ExpectedCertSHA256 string
	Deltas             int

	// httpClient is injectable by tests (e.g. TLS test server or loopback client).
	// Production always uses defaultReleaseClient() with AllowInsecureLoopback=false.
	httpClient *updater.Client
}

func defaultReleaseClient() *updater.Client {
	c := updater.NewClient()
	c.UserAgent = "grove-release"
	return c
}

func runPackage(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("package", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var opts packageOptions
	fs.StringVar(&opts.Target, "target", "", "release target (darwin-arm64, darwin-amd64, windows-amd64, windows-arm64, linux-amd64, linux-arm64, android-arm64)")
	fs.StringVar(&opts.Version, "version", "", "semantic release version (e.g. 0.8.0)")
	fs.StringVar(&opts.AppID, "app-id", "", "application identifier (defaults to com.grove.gitcontrol or dev.grove.mobile for android-arm64)")
	fs.StringVar(&opts.Input, "input", "", "path to Grove.app / prebuilt desktop .tar.gz, CLI .tar.gz (Linux), or signed .apk (Android)")
	fs.StringVar(&opts.OutDir, "out-dir", "", "output directory for packaged archive, deltas, manifest, and .sig")
	fs.StringVar(&opts.BaseURL, "base-url", "", "strict HTTPS base download URL for release assets")
	fs.StringVar(&opts.PrevManifest, "prev-manifest", "", "optional remote HTTPS URL to previous update-<target>.json for delta generation")
	fs.StringVar(&opts.PrevManifestFile, "prev-manifest-file", "", "optional local path to previous update-<target>.json for local/test delta generation")
	fs.StringVar(&opts.Changelog, "changelog", defaultChangelog, "path to CHANGELOG.md (empty to skip)")
	fs.StringVar(&opts.PrivateKeyFile, "private-key-file", "", "path to file containing base64 Ed25519 private key")
	fs.StringVar(&opts.ExpectedCertSHA256, "expected-cert-sha256", "", "optional expected Android signing certificate SHA-256 hex digest (falls back to GROVE_ANDROID_CERT_SHA256)")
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
	opts.PrevManifestFile = strings.TrimSpace(opts.PrevManifestFile)
	opts.ExpectedCertSHA256 = strings.TrimSpace(opts.ExpectedCertSHA256)
	if opts.ExpectedCertSHA256 == "" {
		opts.ExpectedCertSHA256 = strings.TrimSpace(os.Getenv("GROVE_ANDROID_CERT_SHA256"))
	}

	if opts.Target == "" {
		return errors.New("--target is required")
	}
	kind, ok := allowedTargets[opts.Target]
	if !ok {
		return fmt.Errorf("unsupported target %q (expected darwin-arm64, darwin-amd64, windows-amd64, windows-arm64, linux-amd64, linux-arm64, or android-arm64)", opts.Target)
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
	if opts.PrevManifest != "" && opts.PrevManifestFile != "" {
		return errors.New("--prev-manifest and --prev-manifest-file are mutually exclusive")
	}

	client := opts.httpClient
	if client == nil {
		client = defaultReleaseClient()
	}
	allowLoopback := client.AllowInsecureLoopback
	if err := validateBaseURL(opts.BaseURL, allowLoopback); err != nil {
		return err
	}
	if opts.PrevManifest != "" {
		if err := validateRemoteURL(opts.PrevManifest, allowLoopback); err != nil {
			return fmt.Errorf("invalid --prev-manifest: %w", err)
		}
	}

	if opts.AppID == "" {
		if kind == targetAndroidAPK {
			opts.AppID = buildinfo.AndroidIdentifier
		} else {
			opts.AppID = buildinfo.AppIdentifier
		}
	}

	priv, err := loadPrivateKey(opts.PrivateKeyFile, stderr)
	if err != nil {
		return err
	}

	notes, history, err := loadReleaseNotes(opts.Changelog, opts.ChangelogSet, opts.Version, stderr)
	if err != nil {
		return err
	}

	// Validate all inputs (names, suffixes, and contents) before creating output directories or files.
	var desktopSpec desktopInputSpec
	switch kind {
	case targetAndroidAPK:
		if err := validatePrebuiltInputName(opts.Input, kind, opts.Target); err != nil {
			return err
		}
		if err := androidAPKVerifier(opts.Input, opts.AppID, opts.Version, androidArm64ABI, opts.ExpectedCertSHA256); err != nil {
			return err
		}
	case targetLinuxCLI:
		if err := validatePrebuiltInputName(opts.Input, kind, opts.Target); err != nil {
			return err
		}
		if err := validateLinuxCLIArchive(opts.Input); err != nil {
			return err
		}
	case targetDesktopDarwin, targetDesktopWindows:
		desktopSpec, err = validateDesktopInput(opts.Input, kind, opts.Target)
		if err != nil {
			return err
		}
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return err
	}

	var manifest updater.Manifest
	manifest.Version = opts.Version
	manifest.Notes = notes
	manifest.Changelog = history
	manifest.Date = time.Now().UTC().Format(time.RFC3339)

	switch kind {
	case targetAndroidAPK:
		if err := packagePrebuiltFile(opts, priv, &manifest); err != nil {
			return err
		}
	case targetLinuxCLI:
		if err := packagePrebuiltFile(opts, priv, &manifest); err != nil {
			return err
		}
	case targetDesktopDarwin, targetDesktopWindows:
		if err := packageDesktop(opts, desktopSpec, client, priv, kind == targetDesktopDarwin, &manifest, stderr); err != nil {
			return err
		}
	}

	data, err := marshalUpdateManifest(manifest)
	if err != nil {
		return err
	}
	manifestBytes := append(data, '\n')
	manifestPath := filepath.Join(opts.OutDir, updater.ManifestName(opts.Target))
	if err := os.WriteFile(manifestPath, manifestBytes, 0o644); err != nil {
		return err
	}
	manifestSig := updater.SignManifestBytes(priv, opts.AppID, opts.Target, manifestBytes)
	sigPath := filepath.Join(opts.OutDir, updater.ManifestSignatureName(opts.Target))
	if err := os.WriteFile(sigPath, []byte(manifestSig+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "packaged %s v%s -> %s\n", opts.Target, opts.Version, manifestPath)
	return nil
}

func packagePrebuiltFile(opts packageOptions, priv ed25519.PrivateKey, m *updater.Manifest) error {
	assetName := filepath.Base(opts.Input)
	destPath := filepath.Join(opts.OutDir, assetName)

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
	m.URL = joinAssetURL(opts.BaseURL, assetName)
	m.Size = size
	m.Signature = updater.Sign(priv, digest)
	m.Signature2 = updater.SignFile(priv, file, digest)
	return nil
}

func desktopArchiveName(version, target string) string {
	return fmt.Sprintf("grove-update-v%s-%s.tar.gz", version, target)
}

func validatePrebuiltInputName(inputPath string, kind targetKind, target string) error {
	base := filepath.Base(filepath.Clean(inputPath))
	if base == "" || base == "." || base == ".." {
		return fmt.Errorf("invalid --input filename %q", inputPath)
	}
	lower := strings.ToLower(base)
	if lower == "sha256sums.txt" ||
		strings.EqualFold(base, updater.ManifestName(target)) ||
		strings.EqualFold(base, updater.ManifestSignatureName(target)) ||
		(strings.HasPrefix(lower, "update-") && strings.HasSuffix(lower, ".json")) ||
		strings.HasSuffix(lower, ".sig") {
		return fmt.Errorf("refusing --input %q: basename %q collides with reserved release metadata", inputPath, base)
	}
	switch kind {
	case targetAndroidAPK:
		if !strings.HasSuffix(lower, ".apk") {
			return fmt.Errorf("android --input %q must end with .apk", inputPath)
		}
	case targetLinuxCLI:
		if !strings.HasSuffix(lower, ".tar.gz") {
			return fmt.Errorf("linux --input %q must end with .tar.gz", inputPath)
		}
	case targetDesktopDarwin, targetDesktopWindows:
		if !strings.HasSuffix(lower, ".tar.gz") {
			return fmt.Errorf("desktop archive --input %q must end with .tar.gz", inputPath)
		}
	}
	return nil
}

type desktopInputSpec struct {
	isArchive      bool
	cleanInput     string
	archiveDir     string
	archiveEntries []string
}

func resolveDesktopDirectory(inputPath string, isDarwin bool) (string, []string, error) {
	info, err := os.Stat(inputPath)
	if err != nil {
		return "", nil, fmt.Errorf("stat input: %w", err)
	}
	if !info.IsDir() {
		return "", nil, fmt.Errorf("desktop --input %q must be a directory", inputPath)
	}
	cleanInput := filepath.Clean(inputPath)
	if isDarwin {
		if !strings.HasSuffix(filepath.Base(cleanInput), ".app") {
			return "", nil, fmt.Errorf("macOS --input %q must be an .app bundle", inputPath)
		}
		return filepath.Dir(cleanInput), []string{filepath.Base(cleanInput)}, nil
	}
	dirEntries, err := os.ReadDir(cleanInput)
	if err != nil {
		return "", nil, err
	}
	if len(dirEntries) == 0 {
		return "", nil, fmt.Errorf("windows --input directory %q is empty", inputPath)
	}
	entries := make([]string, 0, len(dirEntries))
	for _, e := range dirEntries {
		entries = append(entries, e.Name())
	}
	return cleanInput, entries, nil
}

func validateDesktopInput(inputPath string, kind targetKind, target string) (desktopInputSpec, error) {
	info, err := os.Stat(inputPath)
	if err != nil {
		return desktopInputSpec{}, fmt.Errorf("stat input: %w", err)
	}
	isDarwin := kind == targetDesktopDarwin
	if info.IsDir() {
		archiveDir, archiveEntries, err := resolveDesktopDirectory(inputPath, isDarwin)
		if err != nil {
			return desktopInputSpec{}, err
		}
		return desktopInputSpec{
			cleanInput:     filepath.Clean(inputPath),
			archiveDir:     archiveDir,
			archiveEntries: archiveEntries,
		}, nil
	}
	if !info.Mode().IsRegular() {
		return desktopInputSpec{}, fmt.Errorf("desktop --input %q must be a directory or .tar.gz archive", inputPath)
	}
	if err := validatePrebuiltInputName(inputPath, kind, target); err != nil {
		return desktopInputSpec{}, err
	}
	if err := validateDesktopArchive(inputPath, isDarwin); err != nil {
		return desktopInputSpec{}, err
	}
	return desktopInputSpec{
		isArchive:  true,
		cleanInput: filepath.Clean(inputPath),
	}, nil
}

func validateDesktopArchive(archivePath string, isDarwin bool) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open desktop archive: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat desktop archive: %w", err)
	}
	if info.Size() <= 0 || info.Size() > updater.MaxArchiveSize {
		return fmt.Errorf("invalid desktop archive %q size %d", archivePath, info.Size())
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("invalid desktop archive %q: not a valid gzip stream: %w", archivePath, err)
	}
	tr := tar.NewReader(gz)
	topLevel := map[string]struct{}{}
	entryCount := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = gz.Close()
			return fmt.Errorf("invalid desktop archive %q: corrupt tar stream: %w", archivePath, err)
		}
		name := path.Clean(hdr.Name)
		if !fs.ValidPath(name) || name == "." {
			_ = gz.Close()
			return fmt.Errorf("invalid desktop archive %q: unsafe entry path %q", archivePath, hdr.Name)
		}
		if hdr.Typeflag == tar.TypeSymlink {
			resolved := path.Join(path.Dir(name), hdr.Linkname)
			if path.IsAbs(hdr.Linkname) || !fs.ValidPath(resolved) {
				_ = gz.Close()
				return fmt.Errorf("invalid desktop archive %q: symlink %q escapes archive", archivePath, hdr.Name)
			}
		}
		top, _, _ := strings.Cut(name, "/")
		topLevel[top] = struct{}{}
		entryCount++
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("invalid desktop archive %q: %w", archivePath, err)
	}
	if entryCount == 0 {
		return fmt.Errorf("invalid desktop archive %q: archive is empty", archivePath)
	}
	if isDarwin {
		if len(topLevel) != 1 {
			return fmt.Errorf("invalid macOS desktop archive %q: expected a single top-level .app bundle", archivePath)
		}
		for top := range topLevel {
			if !strings.HasSuffix(top, ".app") {
				return fmt.Errorf("invalid macOS desktop archive %q: top-level entry %q must end with .app", archivePath, top)
			}
		}
	}
	return nil
}

func validateLinuxCLIArchive(archivePath string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open linux archive: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat linux archive: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("linux --input %q must be a regular .tar.gz file", archivePath)
	}
	if info.Size() <= 0 || info.Size() > updater.MaxArchiveSize {
		return fmt.Errorf("invalid linux archive %q size %d", archivePath, info.Size())
	}

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("invalid linux archive %q: not a valid gzip stream: %w", archivePath, err)
	}
	tr := tar.NewReader(gz)
	hasGrove := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = gz.Close()
			return fmt.Errorf("invalid linux archive %q: corrupt tar stream: %w", archivePath, err)
		}
		name := path.Clean(hdr.Name)
		if name != "." && !fs.ValidPath(name) {
			_ = gz.Close()
			return fmt.Errorf("invalid linux archive %q: unsafe entry path %q", archivePath, hdr.Name)
		}
		if hdr.Typeflag == tar.TypeReg && name == "grove" && hdr.Size > 0 {
			hasGrove = true
		}
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("invalid linux archive %q: %w", archivePath, err)
	}
	if !hasGrove {
		return fmt.Errorf("invalid linux archive %q: missing grove binary entry", archivePath)
	}
	return nil
}

func packageDesktop(opts packageOptions, spec desktopInputSpec, client *updater.Client, priv ed25519.PrivateKey, isDarwin bool, m *updater.Manifest, stderr io.Writer) error {
	archiveName := desktopArchiveName(opts.Version, opts.Target)
	archivePath := filepath.Join(opts.OutDir, archiveName)
	file := updater.File{
		App:     opts.AppID,
		Kind:    "archive",
		Target:  opts.Target,
		Version: opts.Version,
	}

	var (
		size int64
		sig  string
		sig2 string
		err  error
	)
	if spec.isArchive {
		inAbs, absErr := filepath.Abs(spec.cleanInput)
		if absErr != nil {
			return absErr
		}
		outAbs, absErr := filepath.Abs(archivePath)
		if absErr != nil {
			return absErr
		}
		var digest []byte
		if inAbs == outAbs {
			size, digest, err = hashFile(archivePath)
		} else {
			size, digest, err = copyAndHashFile(spec.cleanInput, archivePath)
		}
		if err != nil {
			return err
		}
		sig = updater.Sign(priv, digest)
		sig2 = updater.SignFile(priv, file, digest)
	} else {
		size, sig, sig2, err = writeSignedFile(archivePath, priv, file, func(w io.Writer) error {
			return writeArchive(w, spec.archiveDir, spec.archiveEntries)
		})
		if err != nil {
			return err
		}
	}
	m.URL = joinAssetURL(opts.BaseURL, archiveName)
	m.Size = size
	m.Signature = sig
	m.Signature2 = sig2

	if opts.Deltas == 0 || (opts.PrevManifest == "" && opts.PrevManifestFile == "") {
		return nil
	}

	newAppDir := spec.cleanInput
	if spec.isArchive {
		extractWorkDir, err := os.MkdirTemp(opts.OutDir, ".new-app-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(extractWorkDir)
		f, err := os.Open(archivePath)
		if err != nil {
			return err
		}
		err = extractArchive(f, extractWorkDir)
		f.Close()
		if err != nil {
			return err
		}
		newAppDir = extractWorkDir
		if isDarwin {
			all, err := os.ReadDir(extractWorkDir)
			if err != nil {
				return err
			}
			if len(all) != 1 || !strings.HasSuffix(all[0].Name(), ".app") {
				return errors.New("desktop archive holds no .app bundle")
			}
			newAppDir = filepath.Join(extractWorkDir, all[0].Name())
		}
	}
	return generateDeltas(opts, client, priv, isDarwin, newAppDir, m, stderr)
}

func generateDeltas(opts packageOptions, client *updater.Client, priv ed25519.PrivateKey, isDarwin bool, newAppDir string, m *updater.Manifest, stderr io.Writer) error {
	pub := priv.Public().(ed25519.PublicKey)
	localMode := opts.PrevManifestFile != ""

	var (
		published *updater.Manifest
		err       error
		srcLabel  string
	)
	if localMode {
		srcLabel = opts.PrevManifestFile
		published, err = loadLocalPreviousManifest(opts.PrevManifestFile, opts.AppID, opts.Target, pub)
	} else {
		srcLabel = opts.PrevManifest
		published, err = loadRemotePreviousManifest(client, opts.PrevManifest, opts.AppID, opts.Target, pub)
	}
	if err != nil {
		if errors.Is(err, errNotPublished) {
			fmt.Fprintf(stderr, "skipping deltas for %s: no prior manifest published at %s\n", opts.Target, srcLabel)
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

	workDir, err := os.MkdirTemp(opts.OutDir, ".delta-work-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)

	var verifiedBases []updater.Archive
	for i, base := range bases {
		if len(verifiedBases) >= opts.Deltas {
			break
		}
		deltaName := fmt.Sprintf("grove-update-v%s-to-v%s-%s.delta", base.Version, opts.Version, opts.Target)
		deltaOut, ok := safeJoin(opts.OutDir, deltaName)
		if !ok {
			fmt.Fprintf(stderr, "warning: skipping delta from %s for %s: unsafe path\n", base.Version, opts.Target)
			continue
		}
		baseWorkDir := filepath.Join(workDir, strconv.Itoa(i))
		if err := os.MkdirAll(baseWorkDir, 0o755); err != nil {
			return err
		}
		archivePath := filepath.Join(baseWorkDir, "base.tar.gz")
		if err := fetchVerifiedBaseArchive(client, localMode, base, opts.AppID, opts.Target, pub, archivePath); err != nil {
			fmt.Fprintf(stderr, "warning: skipping delta from %s for %s: %v\n", base.Version, opts.Target, err)
			continue
		}
		verifiedBases = append(verifiedBases, base)

		d, err := buildDeltaFromArchive(opts, priv, isDarwin, base.Version, archivePath, baseWorkDir, deltaOut, newAppDir)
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
	if opts.Deltas > 1 && len(verifiedBases) > 0 {
		m.Previous = verifiedBases[:min(len(verifiedBases), opts.Deltas-1)]
	}
	return nil
}

func buildDeltaFromArchive(opts packageOptions, priv ed25519.PrivateKey, isDarwin bool, baseVersion, archivePath, workDir, deltaPath, newAppDir string) (updater.Delta, error) {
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
		From:    baseVersion,
	}
	size, sig, sig2, err := writeSignedFile(deltaPath, priv, deltaFile, func(w io.Writer) error {
		return writeDelta(w, baseVersion, opts.Version, oldDir, newAppDir, nil)
	})
	if err != nil {
		_ = os.Remove(deltaPath)
		return updater.Delta{}, err
	}
	return updater.Delta{
		From:       baseVersion,
		Size:       size,
		Signature:  sig,
		Signature2: sig2,
	}, nil
}

func fetchVerifiedBaseArchive(client *updater.Client, localMode bool, base updater.Archive, appID, target string, pub ed25519.PublicKey, destPath string) error {
	if base.Size <= 0 || base.Size > updater.MaxArchiveSize {
		return fmt.Errorf("invalid base archive size %d", base.Size)
	}
	if strings.TrimSpace(base.Signature2) == "" {
		return errors.New("base archive missing required signature2")
	}

	ctx, cancel := context.WithTimeout(context.Background(), archiveHTTPExpiry)
	defer cancel()

	var (
		rc  io.ReadCloser
		err error
	)
	if !localMode {
		// Remote manifests may ONLY reference remote HTTPS archives, never local files.
		rc, err = client.Open(ctx, base.URL)
	} else if strings.HasPrefix(base.URL, "http://") || strings.HasPrefix(base.URL, "https://") {
		rc, err = client.Open(ctx, base.URL)
	} else {
		rc, err = openLocalRegularFile(base.URL)
	}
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
		_ = os.Remove(destPath)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(destPath)
		return closeErr
	}
	if n != base.Size {
		_ = os.Remove(destPath)
		return fmt.Errorf("base archive has %d bytes, want %d", n, base.Size)
	}
	digest := h.Sum(nil)

	file := updater.File{
		App:     appID,
		Kind:    "archive",
		Target:  target,
		Version: base.Version,
	}
	if err := updater.VerifyFile(pub, file, digest, base.Signature2); err != nil {
		_ = os.Remove(destPath)
		return err
	}
	if strings.TrimSpace(base.Signature) != "" {
		if err := updater.Verify(pub, digest, base.Signature); err != nil {
			_ = os.Remove(destPath)
			return err
		}
	}
	return nil
}

func loadRemotePreviousManifest(client *updater.Client, rawURL, appID, target string, pub ed25519.PublicKey) (*updater.Manifest, error) {
	ctx, cancel := context.WithTimeout(context.Background(), manifestHTTPExpiry)
	defer cancel()

	pubB64 := base64.StdEncoding.EncodeToString(pub)
	raw, err := client.FetchVerifiedManifestBytes(ctx, rawURL, appID, target, pubB64)
	if err != nil {
		// Treat a 404 on the manifest itself as "not published yet", but never mask a missing .sig.
		if !strings.Contains(err.Error(), "fetching manifest signature:") && strings.Contains(err.Error(), ": 404 ") {
			return nil, errNotPublished
		}
		return nil, err
	}
	return parsePreviousManifest(raw)
}

func loadLocalPreviousManifest(src, appID, target string, pub ed25519.PublicKey) (*updater.Manifest, error) {
	f, err := openLocalRegularFile(src)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errNotPublished
		}
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, updater.MaxManifestSize+1))
	f.Close()
	if err != nil {
		return nil, err
	}
	if len(raw) > updater.MaxManifestSize {
		return nil, fmt.Errorf("previous manifest exceeds %d bytes", updater.MaxManifestSize)
	}

	sigPath := src + ".sig"
	if sf, err := openLocalRegularFile(sigPath); err == nil {
		sigRaw, readErr := io.ReadAll(io.LimitReader(sf, maxManifestSigBytes+1))
		sf.Close()
		if readErr != nil {
			return nil, readErr
		}
		if len(sigRaw) > maxManifestSigBytes {
			return nil, fmt.Errorf("previous manifest signature exceeds %d bytes", maxManifestSigBytes)
		}
		if err := updater.VerifyManifestBytes(pub, appID, target, raw, string(sigRaw)); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read local manifest signature %s: %w", sigPath, err)
	}

	return parsePreviousManifest(raw)
}

func parsePreviousManifest(raw []byte) (*updater.Manifest, error) {
	var m updater.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if strings.TrimSpace(m.Version) == "" || strings.TrimSpace(m.URL) == "" {
		return nil, errors.New("incomplete previous manifest")
	}
	return &m, nil
}

func openLocalRegularFile(src string) (*os.File, error) {
	p := src
	if strings.HasPrefix(src, "file://") {
		u, err := url.Parse(src)
		if err != nil {
			return nil, err
		}
		p = u.Path
	}
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("local path %q is not a regular file", p)
	}
	return os.Open(p)
}

func validateBaseURL(raw string, allowLoopback bool) error {
	if strings.ContainsAny(raw, "?#") {
		return fmt.Errorf("invalid --base-url %q: must not include query or fragment", raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid --base-url %q: %w", raw, err)
	}
	if u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("invalid --base-url %q: missing host", raw)
	}
	if err := validateURLPort(u, "--base-url"); err != nil {
		return err
	}
	if u.User != nil {
		return fmt.Errorf("invalid --base-url %q: must not include userinfo", u.Redacted())
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fmt.Errorf("invalid --base-url %q: must not include query or fragment", u.Redacted())
	}
	if u.Scheme == "https" {
		return nil
	}
	if allowLoopback && u.Scheme == "http" && isLoopbackHost(u.Hostname()) {
		return nil
	}
	return fmt.Errorf("refusing insecure --base-url %q: HTTPS required", u.Redacted())
}

func validateRemoteURL(raw string, allowLoopback bool) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("invalid URL %q: missing host", raw)
	}
	if err := validateURLPort(u, "URL"); err != nil {
		return err
	}
	if u.User != nil {
		return fmt.Errorf("invalid URL %q: must not include userinfo", u.Redacted())
	}
	if u.Scheme == "https" {
		return nil
	}
	if allowLoopback && u.Scheme == "http" && isLoopbackHost(u.Hostname()) {
		return nil
	}
	return fmt.Errorf("refusing insecure URL %q: HTTPS required", u.Redacted())
}

func validateURLPort(u *url.URL, label string) error {
	if strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("invalid %s %q: empty port", label, u.Redacted())
	}
	portStr := u.Port()
	if portStr == "" {
		return nil
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid %s %q: port %q must be between 1 and 65535", label, u.Redacted(), portStr)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func loadPrivateKey(fileFlag string, stderr io.Writer) (ed25519.PrivateKey, error) {
	var raw string
	if path := strings.TrimSpace(fileFlag); path != "" {
		var err error
		raw, err = readPrivateKeyFile(path, "private key file", stderr)
		if err != nil {
			return nil, err
		}
	}
	if raw == "" {
		if envFile := strings.TrimSpace(os.Getenv("GROVE_UPDATE_PRIVATE_KEY_FILE")); envFile != "" {
			var err error
			raw, err = readPrivateKeyFile(envFile, "GROVE_UPDATE_PRIVATE_KEY_FILE", stderr)
			if err != nil {
				return nil, err
			}
		}
	}
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("GROVE_UPDATE_PRIVATE_KEY"))
	}
	if raw == "" {
		return nil, errors.New("update signing private key required (--private-key-file, GROVE_UPDATE_PRIVATE_KEY_FILE, or GROVE_UPDATE_PRIVATE_KEY)")
	}
	return updater.ParsePrivateKey(raw)
}

func readPrivateKeyFile(path, label string, stderr io.Writer) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", label, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s %q must be a regular file", label, path)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 && stderr != nil {
		fmt.Fprintf(stderr, "warning: %s %q has permissive mode %04o (recommend 0600)\n", label, path, info.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", label, err)
	}
	return strings.TrimSpace(string(b)), nil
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
