package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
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
	case "provenance":
		return runProvenance(args[1:], stdout, stderr)
	case "sign-release":
		return runSignRelease(args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown subcommand %q (expected keygen, pubkey, archive, package, provenance, or sign-release)", args[0])
	}
}

func usageError() error {
	return errors.New("usage: grove-release <keygen|pubkey|archive|package|provenance|sign-release> [flags]")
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
	undoDirs, err := mkdirAllUndo(opts.OutDir)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			undoDirs()
		}
	}()

	stagedPath, _, _, err := stageFromWriter(opts.OutDir, func(w io.Writer) error {
		return writeArchive(w, archiveDir, archiveEntries)
	})
	if err != nil {
		return err
	}
	defer func() {
		if !committed {
			_ = os.Remove(stagedPath)
		}
	}()

	if err := validateTargetArchive(stagedPath, opts.Target); err != nil {
		return err
	}

	archiveName := desktopArchiveName(opts.Version, opts.Target)
	archivePath := filepath.Join(opts.OutDir, archiveName)
	if err := publishStagedFile(stagedPath, archivePath, 0o644); err != nil {
		return err
	}
	committed = true
	fmt.Fprintf(stdout, "archived %s v%s -> %s\n", opts.Target, opts.Version, archivePath)
	return nil
}

type packageOptions struct {
	Target              string
	Version             string
	AppID               string
	Input               string
	OutDir              string
	BaseURL             string
	PrevManifest        string
	PrevManifestFile    string
	Changelog           string
	ChangelogSet        bool
	PrivateKeyFile      string
	ExpectedCertSHA256  string
	ExpectedVersionCode int
	ExpectedSHA256      string
	Deltas              int

	// privateKey allows in-process callers (sign-release) to pass an already
	// authenticated key without re-reading disk or falling back to env vars.
	privateKey ed25519.PrivateKey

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
	fs.StringVar(&opts.ExpectedCertSHA256, "expected-cert-sha256", "", "required expected Android signing certificate SHA-256 hex digest for android-arm64 (falls back to GROVE_ANDROID_CERT_SHA256)")
	fs.IntVar(&opts.ExpectedVersionCode, "expected-version-code", 0, "optional expected Android versionCode (0 derives MyGo default from --version)")
	fs.StringVar(&opts.ExpectedSHA256, "expected-sha256", "", "optional expected SHA-256 hex digest for staged prebuilt input archive")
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
	opts.ExpectedSHA256 = strings.TrimSpace(opts.ExpectedSHA256)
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
	if opts.ExpectedVersionCode < 0 {
		return fmt.Errorf("--expected-version-code must be >= 0, got %d", opts.ExpectedVersionCode)
	}
	if opts.PrevManifest != "" && opts.PrevManifestFile != "" {
		return errors.New("--prev-manifest and --prev-manifest-file are mutually exclusive")
	}

	var wantSHA256 string
	if opts.ExpectedSHA256 != "" {
		var err error
		wantSHA256, err = normalizeSHA256Hex(opts.ExpectedSHA256)
		if err != nil {
			return fmt.Errorf("invalid --expected-sha256: %w", err)
		}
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

	expectedVersionCode := opts.ExpectedVersionCode
	if kind == targetAndroidAPK {
		if opts.ExpectedCertSHA256 == "" {
			return errors.New("--expected-cert-sha256 (or GROVE_ANDROID_CERT_SHA256) is required for android-arm64")
		}
		if _, err := normalizeSHA256Hex(opts.ExpectedCertSHA256); err != nil {
			return fmt.Errorf("invalid expected Android certificate SHA-256: %w", err)
		}
		if expectedVersionCode == 0 {
			expectedVersionCode = defaultAndroidVersionCode(opts.Version)
		}
	}

	priv := opts.privateKey
	if len(priv) == 0 {
		var err error
		priv, err = loadPrivateKey(opts.PrivateKeyFile, stderr)
		if err != nil {
			return err
		}
	}

	notes, history, err := loadReleaseNotes(opts.Changelog, opts.ChangelogSet, opts.Version, stderr)
	if err != nil {
		return err
	}

	// Pre-validate input paths/names and open prebuilt input handles once before
	// creating any output directory so rejected requests leave the filesystem untouched.
	var (
		inFile      *os.File
		desktopSpec desktopInputSpec
		assetName   string
	)
	switch kind {
	case targetAndroidAPK, targetLinuxCLI:
		if err := validatePrebuiltInputName(opts.Input, kind, opts.Target); err != nil {
			return err
		}
		inFile, err = openPrebuiltInputFile(opts.Input, kind)
		if err != nil {
			return err
		}
		defer func() {
			if inFile != nil {
				_ = inFile.Close()
			}
		}()
		assetName = filepath.Base(filepath.Clean(opts.Input))
	case targetDesktopDarwin, targetDesktopWindows:
		desktopSpec, inFile, err = prepareDesktopInput(opts.Input, kind, opts.Target)
		if err != nil {
			return err
		}
		defer func() {
			if inFile != nil {
				_ = inFile.Close()
			}
		}()
		assetName = desktopArchiveName(opts.Version, opts.Target)
	}

	undoDirs, err := mkdirAllUndo(opts.OutDir)
	if err != nil {
		return err
	}
	committed := false
	var pendingTemps []string
	defer func() {
		if !committed {
			for _, p := range pendingTemps {
				_ = os.Remove(p)
			}
			undoDirs()
		}
	}()

	// Copy/build the artifact ONCE into a private 0600 staging file inside outDir.
	// Every verification, delta extraction, hash, and signature operates solely on
	// this exact staged file to eliminate TOCTOU and hard-link truncation hazards.
	var (
		stagedAssetPath string
		assetSize       int64
		assetDigest     []byte
	)
	if inFile != nil {
		stagedAssetPath, assetSize, assetDigest, err = stageFromOpenFile(opts.OutDir, inFile)
		_ = inFile.Close()
		inFile = nil
		if err != nil {
			return err
		}
	} else {
		stagedAssetPath, assetSize, assetDigest, err = stageFromWriter(opts.OutDir, func(w io.Writer) error {
			return writeArchive(w, desktopSpec.archiveDir, desktopSpec.archiveEntries)
		})
		if err != nil {
			return err
		}
	}
	pendingTemps = append(pendingTemps, stagedAssetPath)

	if wantSHA256 != "" && hex.EncodeToString(assetDigest) != wantSHA256 {
		return fmt.Errorf("staged artifact SHA-256 mismatch: got %x, want %s", assetDigest, wantSHA256)
	}

	switch kind {
	case targetAndroidAPK:
		if err := androidAPKVerifier(stagedAssetPath, opts.AppID, opts.Version, expectedVersionCode, androidArm64ABI, opts.ExpectedCertSHA256); err != nil {
			return err
		}
	case targetLinuxCLI, targetDesktopDarwin, targetDesktopWindows:
		if err := validateTargetArchive(stagedAssetPath, opts.Target); err != nil {
			return err
		}
	}

	var manifest updater.Manifest
	manifest.Version = opts.Version
	manifest.Notes = notes
	manifest.Changelog = history
	manifest.Date = time.Now().UTC().Format(time.RFC3339)

	var stagedOutputs []stagedOutput
	if kind == targetDesktopDarwin || kind == targetDesktopWindows {
		if opts.Deltas > 0 && (opts.PrevManifest != "" || opts.PrevManifestFile != "") {
			extractWorkDir, err := os.MkdirTemp(opts.OutDir, ".new-app-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(extractWorkDir)
			sf, err := os.Open(stagedAssetPath)
			if err != nil {
				return err
			}
			err = extractArchive(sf, extractWorkDir)
			_ = sf.Close()
			if err != nil {
				return err
			}
			newAppDir := extractWorkDir
			if kind == targetDesktopDarwin {
				newAppDir = filepath.Join(extractWorkDir, "Grove.app")
			}
			manifest.Size = assetSize
			deltaStages, err := generateDeltas(opts, client, priv, kind == targetDesktopDarwin, newAppDir, &manifest, stderr)
			if err != nil {
				return err
			}
			for _, st := range deltaStages {
				pendingTemps = append(pendingTemps, st.tmpPath)
			}
			stagedOutputs = append(stagedOutputs, deltaStages...)
		}
	}

	// Re-verify staged artifact bytes have not changed between verification and signing.
	if err := verifyStagedFileDigest(stagedAssetPath, assetSize, assetDigest); err != nil {
		return err
	}

	file := updater.File{
		App:     opts.AppID,
		Kind:    "archive",
		Target:  opts.Target,
		Version: opts.Version,
	}
	manifest.URL = joinAssetURL(opts.BaseURL, assetName)
	manifest.Size = assetSize
	manifest.Signature = updater.Sign(priv, assetDigest)
	manifest.Signature2 = updater.SignFile(priv, file, assetDigest)

	data, err := marshalUpdateManifest(manifest)
	if err != nil {
		return err
	}
	manifestBytes := append(data, '\n')
	manifestSig := updater.SignManifestBytes(priv, opts.AppID, opts.Target, manifestBytes)

	manifestTmp, err := writeStagedBytes(opts.OutDir, manifestBytes)
	if err != nil {
		return err
	}
	pendingTemps = append(pendingTemps, manifestTmp)
	sigTmp, err := writeStagedBytes(opts.OutDir, []byte(manifestSig+"\n"))
	if err != nil {
		return err
	}
	pendingTemps = append(pendingTemps, sigTmp)

	destAssetPath := filepath.Join(opts.OutDir, assetName)
	manifestPath := filepath.Join(opts.OutDir, updater.ManifestName(opts.Target))
	sigPath := filepath.Join(opts.OutDir, updater.ManifestSignatureName(opts.Target))

	publishPairs := make([]stagedPublish, 0, len(stagedOutputs)+3)
	publishPairs = append(publishPairs, stagedPublish{tmpPath: stagedAssetPath, dstPath: destAssetPath, mode: 0o644})
	for _, st := range stagedOutputs {
		publishPairs = append(publishPairs, stagedPublish{tmpPath: st.tmpPath, dstPath: st.dstPath, mode: 0o644})
	}
	publishPairs = append(publishPairs,
		stagedPublish{tmpPath: manifestTmp, dstPath: manifestPath, mode: 0o644},
		stagedPublish{tmpPath: sigTmp, dstPath: sigPath, mode: 0o644},
	)
	if err := publishStagedFiles(opts.OutDir, publishPairs); err != nil {
		return err
	}
	committed = true
	fmt.Fprintf(stdout, "packaged %s v%s -> %s\n", opts.Target, opts.Version, manifestPath)
	return nil
}

type stagedOutput struct {
	tmpPath string
	dstPath string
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

func openPrebuiltInputFile(inputPath string, kind targetKind) (*os.File, error) {
	f, err := os.Open(inputPath)
	if err != nil {
		return nil, fmt.Errorf("open input: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat input: %w", err)
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		switch kind {
		case targetAndroidAPK:
			return nil, fmt.Errorf("android --input %q must be a regular .apk file", inputPath)
		case targetLinuxCLI:
			return nil, fmt.Errorf("linux --input %q must be a regular .tar.gz file", inputPath)
		default:
			return nil, fmt.Errorf("desktop --input %q must be a directory or .tar.gz archive", inputPath)
		}
	}
	if info.Size() <= 0 || info.Size() > updater.MaxArchiveSize {
		_ = f.Close()
		return nil, fmt.Errorf("invalid input %q size %d", inputPath, info.Size())
	}
	return f, nil
}

func prepareDesktopInput(inputPath string, kind targetKind, target string) (desktopInputSpec, *os.File, error) {
	info, err := os.Stat(inputPath)
	if err != nil {
		return desktopInputSpec{}, nil, fmt.Errorf("stat input: %w", err)
	}
	isDarwin := kind == targetDesktopDarwin
	if info.IsDir() {
		archiveDir, archiveEntries, err := resolveDesktopDirectory(inputPath, isDarwin)
		if err != nil {
			return desktopInputSpec{}, nil, err
		}
		return desktopInputSpec{
			cleanInput:     filepath.Clean(inputPath),
			archiveDir:     archiveDir,
			archiveEntries: archiveEntries,
		}, nil, nil
	}
	if !info.Mode().IsRegular() {
		return desktopInputSpec{}, nil, fmt.Errorf("desktop --input %q must be a directory or .tar.gz archive", inputPath)
	}
	if err := validatePrebuiltInputName(inputPath, kind, target); err != nil {
		return desktopInputSpec{}, nil, err
	}
	f, err := openPrebuiltInputFile(inputPath, kind)
	if err != nil {
		return desktopInputSpec{}, nil, err
	}
	return desktopInputSpec{
		isArchive:  true,
		cleanInput: filepath.Clean(inputPath),
	}, f, nil
}

func generateDeltas(opts packageOptions, client *updater.Client, priv ed25519.PrivateKey, isDarwin bool, newAppDir string, m *updater.Manifest, stderr io.Writer) ([]stagedOutput, error) {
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
		return nil, nil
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
		return nil, nil
	}

	workDir, err := os.MkdirTemp(opts.OutDir, ".delta-work-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	var (
		verifiedBases []updater.Archive
		staged        []stagedOutput
	)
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
			return staged, err
		}
		archivePath := filepath.Join(baseWorkDir, "base.tar.gz")
		if err := fetchVerifiedBaseArchive(client, localMode, base, opts.AppID, opts.Target, pub, archivePath); err != nil {
			fmt.Fprintf(stderr, "warning: skipping delta from %s for %s: %v\n", base.Version, opts.Target, err)
			continue
		}
		verifiedBases = append(verifiedBases, base)

		d, deltaTmp, err := buildDeltaFromArchive(opts, priv, isDarwin, base.Version, archivePath, baseWorkDir, newAppDir)
		if err != nil {
			fmt.Fprintf(stderr, "warning: skipping delta from %s for %s: %v\n", base.Version, opts.Target, err)
			continue
		}
		if d.Size >= m.Size {
			_ = os.Remove(deltaTmp)
			fmt.Fprintf(stderr, "skipping delta from %s for %s: delta (%d bytes) >= full archive (%d bytes)\n", base.Version, opts.Target, d.Size, m.Size)
			continue
		}
		d.URL = joinAssetURL(opts.BaseURL, deltaName)
		m.Deltas = append(m.Deltas, d)
		staged = append(staged, stagedOutput{tmpPath: deltaTmp, dstPath: deltaOut})
		fmt.Fprintf(stderr, "created delta %s -> %s for %s (%d bytes vs %d bytes full)\n", base.Version, opts.Version, opts.Target, d.Size, m.Size)
	}
	if opts.Deltas > 1 && len(verifiedBases) > 0 {
		m.Previous = verifiedBases[:min(len(verifiedBases), opts.Deltas-1)]
	}
	return staged, nil
}

func buildDeltaFromArchive(opts packageOptions, priv ed25519.PrivateKey, isDarwin bool, baseVersion, archivePath, workDir, newAppDir string) (updater.Delta, string, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return updater.Delta{}, "", err
	}
	oldDir := filepath.Join(workDir, "app")
	err = extractArchive(f, oldDir)
	f.Close()
	if err != nil {
		return updater.Delta{}, "", err
	}

	if isDarwin {
		all, err := os.ReadDir(oldDir)
		if err != nil {
			return updater.Delta{}, "", err
		}
		if len(all) != 1 || !strings.HasSuffix(all[0].Name(), ".app") {
			return updater.Delta{}, "", errors.New("base archive holds no app bundle")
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
	tmpPath, size, digest, err := stageFromWriter(opts.OutDir, func(w io.Writer) error {
		return writeDelta(w, baseVersion, opts.Version, oldDir, newAppDir, nil)
	})
	if err != nil {
		return updater.Delta{}, "", err
	}
	return updater.Delta{
		From:       baseVersion,
		Size:       size,
		Signature:  updater.Sign(priv, digest),
		Signature2: updater.SignFile(priv, deltaFile, digest),
	}, tmpPath, nil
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

func mkdirAllUndo(dir string) (func(), error) {
	clean := filepath.Clean(dir)
	var missing []string
	cur := clean
	for {
		info, err := os.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return nil, fmt.Errorf("output path %q exists and is not a directory", cur)
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		missing = append(missing, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	var created []string
	for i := len(missing) - 1; i >= 0; i-- {
		if err := os.Mkdir(missing[i], 0o755); err != nil {
			for j := len(created) - 1; j >= 0; j-- {
				_ = os.Remove(created[j])
			}
			return nil, err
		}
		created = append(created, missing[i])
	}
	return func() {
		for i := len(created) - 1; i >= 0; i-- {
			_ = os.Remove(created[i])
		}
	}, nil
}

func stageFromOpenFile(outDir string, in *os.File) (string, int64, []byte, error) {
	tmp, err := os.CreateTemp(outDir, ".grove-stage-*")
	if err != nil {
		return "", 0, nil, err
	}
	tmpPath := tmp.Name()
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(in, updater.MaxArchiveSize+1))
	closeErr := tmp.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return "", 0, nil, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", 0, nil, closeErr
	}
	if n <= 0 || n > updater.MaxArchiveSize {
		_ = os.Remove(tmpPath)
		return "", 0, nil, fmt.Errorf("invalid staged artifact size %d", n)
	}
	return tmpPath, n, h.Sum(nil), nil
}

func stageFromWriter(outDir string, writeFn func(io.Writer) error) (string, int64, []byte, error) {
	tmp, err := os.CreateTemp(outDir, ".grove-stage-*")
	if err != nil {
		return "", 0, nil, err
	}
	tmpPath := tmp.Name()
	h := sha256.New()
	var n int64
	cw := &countingWriter{w: io.MultiWriter(tmp, h), n: &n, max: updater.MaxArchiveSize}
	err = writeFn(cw)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, nil, err
	}
	if n <= 0 || n > updater.MaxArchiveSize {
		_ = os.Remove(tmpPath)
		return "", 0, nil, fmt.Errorf("invalid staged artifact size %d", n)
	}
	return tmpPath, n, h.Sum(nil), nil
}

type countingWriter struct {
	w   io.Writer
	n   *int64
	max int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if *c.n+int64(len(p)) > c.max {
		return 0, fmt.Errorf("staged artifact exceeds maximum size %d", c.max)
	}
	k, err := c.w.Write(p)
	*c.n += int64(k)
	return k, err
}

func writeStagedBytes(outDir string, data []byte) (string, error) {
	tmp, err := os.CreateTemp(outDir, ".grove-stage-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return tmpPath, nil
}

// renameFile is injectable in unit tests to simulate late publication failures.
var renameFile = os.Rename

type stagedPublish struct {
	tmpPath string
	dstPath string
	mode    os.FileMode
}

func publishStagedFile(tmpPath, dstPath string, mode os.FileMode) error {
	if err := os.Chmod(tmpPath, mode); err != nil {
		return err
	}
	return renameFile(tmpPath, dstPath)
}

// publishStagedFiles performs best-effort transactional replacement of a
// multi-file release generation with destination preflight and rollback on
// failure. Each existing destination stays in place until its own rename
// succeeds; concurrent readers are not guaranteed atomic multi-file visibility.
func publishStagedFiles(outDir string, pairs []stagedPublish) error {
	if len(pairs) == 0 {
		return nil
	}

	seenDst := make(map[string]struct{}, len(pairs))
	existing := make([]bool, len(pairs))
	origModes := make([]os.FileMode, len(pairs))
	for i, p := range pairs {
		cleanDst := filepath.Clean(p.dstPath)
		if _, dup := seenDst[cleanDst]; dup {
			return fmt.Errorf("duplicate publish destination %q", p.dstPath)
		}
		seenDst[cleanDst] = struct{}{}

		info, err := os.Lstat(p.dstPath)
		if err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("refusing to publish %q: destination exists and is not a regular file", p.dstPath)
			}
			existing[i] = true
			origModes[i] = info.Mode().Perm()
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("preflight %q: %w", p.dstPath, err)
		}
		if err := os.Chmod(p.tmpPath, p.mode); err != nil {
			return fmt.Errorf("chmod staged %q: %w", p.dstPath, err)
		}
	}

	type backupEntry struct {
		path   string
		copied bool
	}
	backups := make([]backupEntry, len(pairs))
	cleanupAllBackups := func() {
		for _, b := range backups {
			if b.path != "" {
				_ = os.Remove(b.path)
			}
		}
	}

	// Keep every existing regular destination in place until its own replacement
	// succeeds by creating same-directory backups via hard link (or 0600 copy).
	for i, p := range pairs {
		if !existing[i] {
			continue
		}
		bakPath, copied, err := backupRegularFile(outDir, i, p.dstPath)
		if err != nil {
			cleanupAllBackups()
			return fmt.Errorf("backup %q: %w", p.dstPath, err)
		}
		backups[i] = backupEntry{path: bakPath, copied: copied}
	}

	for i, p := range pairs {
		if err := renameFile(p.tmpPath, p.dstPath); err != nil {
			pubErr := fmt.Errorf("publish %q: %w", p.dstPath, err)
			retained := make([]bool, len(pairs))
			var restoreErrs []error

			// Item i was never moved aside, so its original destination stays intact.
			// Roll back only previously replaced items (0..i-1).
			for j := i - 1; j >= 0; j-- {
				dst := pairs[j].dstPath
				bak := backups[j]
				if bak.path != "" {
					if bak.copied {
						_ = os.Chmod(bak.path, origModes[j])
					}
					if rerr := renameFile(bak.path, dst); rerr != nil {
						retained[j] = true
						restoreErrs = append(restoreErrs, fmt.Errorf("restore %s from backup %s: %w", dst, bak.path, rerr))
					}
				} else {
					if rerr := os.Remove(dst); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
						restoreErrs = append(restoreErrs, fmt.Errorf("remove newly published %s during rollback: %w", dst, rerr))
					}
				}
			}

			for k := i; k < len(pairs); k++ {
				_ = os.Remove(pairs[k].tmpPath)
			}
			for k, b := range backups {
				if b.path != "" && !retained[k] {
					_ = os.Remove(b.path)
				}
			}
			if len(restoreErrs) > 0 {
				return errors.Join(append([]error{pubErr}, restoreErrs...)...)
			}
			return pubErr
		}
	}

	cleanupAllBackups()
	return nil
}

func backupRegularFile(outDir string, idx int, dstPath string) (string, bool, error) {
	pattern := fmt.Sprintf(".grove-bak-%d-*", idx)
	tmp, err := os.CreateTemp(outDir, pattern)
	if err != nil {
		return "", false, err
	}
	bakPath := tmp.Name()
	_ = tmp.Close()
	if err := os.Remove(bakPath); err != nil {
		return "", false, err
	}
	if err := os.Link(dstPath, bakPath); err == nil {
		return bakPath, false, nil
	}

	// Hard-link unavailable: fall back to streaming copy into a 0600 temp file.
	src, err := os.Open(dstPath)
	if err != nil {
		return "", false, err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("destination %q is no longer a regular file", dstPath)
	}
	bakFile, err := os.CreateTemp(outDir, pattern)
	if err != nil {
		return "", false, err
	}
	bakPath = bakFile.Name()
	_, copyErr := io.Copy(bakFile, src)
	closeErr := bakFile.Close()
	if copyErr != nil {
		_ = os.Remove(bakPath)
		return "", false, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(bakPath)
		return "", false, closeErr
	}
	return bakPath, true, nil
}

func verifyStagedFileDigest(path string, wantSize int64, wantDigest []byte) error {
	size, digest, err := hashFile(path)
	if err != nil {
		return fmt.Errorf("re-verify staged artifact: %w", err)
	}
	if size != wantSize || !bytes.Equal(digest, wantDigest) {
		return fmt.Errorf("staged artifact modified before publication (size %d vs %d)", size, wantSize)
	}
	return nil
}

func hashFile(path string) (int64, []byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, nil, err
	}
	if !info.Mode().IsRegular() {
		return 0, nil, fmt.Errorf("path %q is not a regular file", path)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, updater.MaxArchiveSize+1))
	if err != nil {
		return 0, nil, err
	}
	if n <= 0 || n > updater.MaxArchiveSize {
		return 0, nil, fmt.Errorf("invalid file %q size %d", path, n)
	}
	return n, h.Sum(nil), nil
}

type buildProvenance struct {
	Version         string            `json:"version"`
	UpdatePublicKey string            `json:"update_public_key"`
	Artifacts       map[string]string `json:"artifacts"`
}

const maxProvenanceBytes = 1 << 20

func runProvenance(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("provenance", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		writePath   string
		verifyPath  string
		hashPath    string
		artifact    string
		version     string
		publicKey   string
		expectedPub string
		dir         string
	)
	fs.StringVar(&writePath, "write", "", "write BUILD_PROVENANCE.json to this path")
	fs.StringVar(&verifyPath, "verify", "", "verify BUILD_PROVENANCE.json at this path and print verified update_public_key")
	fs.StringVar(&hashPath, "hash", "", "read artifact SHA-256 from BUILD_PROVENANCE.json at this path")
	fs.StringVar(&artifact, "artifact", "", "artifact filename for --hash")
	fs.StringVar(&version, "version", "", "semantic release version")
	fs.StringVar(&publicKey, "public-key", "", "embedded base64 Ed25519 UPDATE_PUBLIC_KEY (for --write)")
	fs.StringVar(&expectedPub, "expected-public-key", "", "optional expected UPDATE_PUBLIC_KEY (for --verify)")
	fs.StringVar(&dir, "dir", "", "directory containing release artifacts")

	if err := fs.Parse(args); err != nil {
		return err
	}

	modes := 0
	if strings.TrimSpace(writePath) != "" {
		modes++
	}
	if strings.TrimSpace(verifyPath) != "" {
		modes++
	}
	if strings.TrimSpace(hashPath) != "" {
		modes++
	}
	if modes != 1 {
		return errors.New("provenance requires exactly one of --write, --verify, or --hash")
	}

	switch {
	case strings.TrimSpace(writePath) != "":
		return writeBuildProvenance(writePath, version, publicKey, dir, fs.Args())
	case strings.TrimSpace(verifyPath) != "":
		pub, err := verifyBuildProvenance(verifyPath, version, expectedPub, dir, fs.Args())
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, pub)
		return nil
	default:
		sum, err := readProvenanceArtifactHash(hashPath, artifact)
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, sum)
		return nil
	}
}

func validateCleanArtifactName(name string) error {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("invalid provenance artifact name %q", name)
	}
	return nil
}

func writeBuildProvenance(outPath, version, publicKey, dir string, artifacts []string) error {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	if versionBad(version) {
		return fmt.Errorf("invalid --version %q", version)
	}
	publicKey = strings.TrimSpace(publicKey)
	if publicKey != "" {
		if _, err := updater.ParsePublicKey(publicKey); err != nil {
			return fmt.Errorf("invalid --public-key: %w", err)
		}
	}
	if strings.TrimSpace(dir) == "" {
		return errors.New("--dir is required")
	}
	if len(artifacts) == 0 {
		return errors.New("at least one artifact filename is required")
	}

	digests := make(map[string]string, len(artifacts))
	for _, name := range artifacts {
		if err := validateCleanArtifactName(name); err != nil {
			return err
		}
		_, sum, err := hashFile(filepath.Join(dir, name))
		if err != nil {
			return fmt.Errorf("hash provenance artifact %q: %w", name, err)
		}
		digests[name] = hex.EncodeToString(sum)
	}

	raw, err := json.MarshalIndent(buildProvenance{
		Version:         version,
		UpdatePublicKey: publicKey,
		Artifacts:       digests,
	}, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	outDir := filepath.Dir(outPath)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	tmp, err := writeStagedBytes(outDir, raw)
	if err != nil {
		return err
	}
	if err := publishStagedFile(tmp, outPath, 0o644); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func loadBuildProvenance(path string) (buildProvenance, error) {
	raw, err := readProvenanceBytes(path)
	if err != nil {
		return buildProvenance{}, err
	}
	var p buildProvenance
	if err := json.Unmarshal(raw, &p); err != nil {
		return buildProvenance{}, fmt.Errorf("parse build provenance %q: %w", path, err)
	}
	return p, nil
}

func verifyBuildProvenance(provPath, version, expectedPub, dir string, artifacts []string) (string, error) {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	if versionBad(version) {
		return "", fmt.Errorf("invalid --version %q", version)
	}
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("--dir is required")
	}
	if len(artifacts) == 0 {
		return "", errors.New("at least one artifact filename is required")
	}

	p, err := loadBuildProvenance(provPath)
	if err != nil {
		return "", err
	}
	provVersion := strings.TrimPrefix(strings.TrimSpace(p.Version), "v")
	if provVersion != version {
		return "", fmt.Errorf("build provenance version mismatch: got %q, want %q", p.Version, version)
	}
	provPub := strings.TrimSpace(p.UpdatePublicKey)
	if provPub == "" {
		return "", errors.New("build provenance missing required update_public_key (cannot sign an unsigned build)")
	}
	if _, err := updater.ParsePublicKey(provPub); err != nil {
		return "", fmt.Errorf("build provenance has invalid update_public_key: %w", err)
	}
	if want := strings.TrimSpace(expectedPub); want != "" && provPub != want {
		return "", fmt.Errorf("UPDATE_PUBLIC_KEY does not match build provenance update_public_key")
	}

	for _, name := range artifacts {
		if err := validateCleanArtifactName(name); err != nil {
			return "", err
		}
		wantRaw, ok := p.Artifacts[name]
		if !ok {
			return "", fmt.Errorf("build provenance missing required artifact %q", name)
		}
		wantHex, err := normalizeSHA256Hex(wantRaw)
		if err != nil {
			return "", fmt.Errorf("build provenance invalid SHA-256 for %q: %w", name, err)
		}
		_, gotSum, err := hashFile(filepath.Join(dir, name))
		if err != nil {
			return "", fmt.Errorf("hash release artifact %q: %w", name, err)
		}
		if gotHex := hex.EncodeToString(gotSum); gotHex != wantHex {
			return "", fmt.Errorf("artifact %q SHA-256 mismatch against build provenance: got %s, want %s", name, gotHex, wantHex)
		}
	}
	return provPub, nil
}

func readProvenanceArtifactHash(provPath, artifact string) (string, error) {
	if err := validateCleanArtifactName(artifact); err != nil {
		return "", err
	}
	p, err := loadBuildProvenance(provPath)
	if err != nil {
		return "", err
	}
	wantRaw, ok := p.Artifacts[artifact]
	if !ok {
		return "", fmt.Errorf("build provenance missing artifact %q", artifact)
	}
	return normalizeSHA256Hex(wantRaw)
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
