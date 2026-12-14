package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"grove/internal/updater"
)

var (
	desktopReleaseTargets = []string{"darwin-arm64", "darwin-amd64", "windows-amd64", "windows-arm64"}
	linuxReleaseTargets   = []string{"linux-amd64", "linux-arm64"}
)

type signReleaseOptions struct {
	OutDir              string
	Provenance          string
	ProvenanceSHA256    string
	PrivateKeyFile      string
	ExpectedPublicKey   string
	Version             string
	BaseURL             string
	Changelog           string
	Deltas              int
	PrevManifestBase    string
	AndroidAPK          string
	ExpectedCertSHA256  string
	ExpectedVersionCode int

	httpClient *updater.Client
}

func runSignRelease(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("sign-release", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var opts signReleaseOptions
	fs.StringVar(&opts.OutDir, "out-dir", "", "external release artifact directory containing unsigned archives")
	fs.StringVar(&opts.Provenance, "provenance", "", "path to BUILD_PROVENANCE.json (defaults to <out-dir>/BUILD_PROVENANCE.json)")
	fs.StringVar(&opts.ProvenanceSHA256, "provenance-sha256", "", "required 64-hex SHA-256 digest authenticating BUILD_PROVENANCE.json")
	fs.StringVar(&opts.PrivateKeyFile, "private-key-file", "", "required path to file containing base64 Ed25519 private key")
	fs.StringVar(&opts.ExpectedPublicKey, "expected-public-key", "", "optional expected base64 Ed25519 UPDATE_PUBLIC_KEY")
	fs.StringVar(&opts.Version, "version", "", "optional semantic release version (defaults to provenance version; fails if mismatched)")
	fs.StringVar(&opts.BaseURL, "base-url", "", "strict HTTPS base download URL (defaults to https://github.com/SunneeYang/grove/releases/download/v<version>)")
	fs.StringVar(&opts.Changelog, "changelog", "", "optional path to CHANGELOG.md (e.g. from trusted checkout)")
	fs.IntVar(&opts.Deltas, "deltas", defaultDeltas, "number of previous versions to generate binary deltas from (0 to disable)")
	fs.StringVar(&opts.PrevManifestBase, "prev-manifest-base", "", "optional strict HTTPS base URL for previous update-<target>.json manifests")
	fs.StringVar(&opts.AndroidAPK, "android-apk", "", "optional path to signed Android APK for android-arm64")
	fs.StringVar(&opts.ExpectedCertSHA256, "expected-cert-sha256", "", "required Android signing certificate SHA-256 hex digest when --android-apk is set")
	fs.IntVar(&opts.ExpectedVersionCode, "expected-version-code", 0, "optional expected Android versionCode (0 derives default from version)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	return executeSignRelease(opts, stdout, stderr)
}

func executeSignRelease(opts signReleaseOptions, stdout, stderr io.Writer) error {
	opts.OutDir = strings.TrimSpace(opts.OutDir)
	opts.Provenance = strings.TrimSpace(opts.Provenance)
	opts.ProvenanceSHA256 = strings.TrimSpace(opts.ProvenanceSHA256)
	opts.PrivateKeyFile = strings.TrimSpace(opts.PrivateKeyFile)
	opts.ExpectedPublicKey = strings.TrimSpace(opts.ExpectedPublicKey)
	opts.Version = strings.TrimPrefix(strings.TrimSpace(opts.Version), "v")
	opts.BaseURL = strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	opts.Changelog = strings.TrimSpace(opts.Changelog)
	opts.PrevManifestBase = strings.TrimRight(strings.TrimSpace(opts.PrevManifestBase), "/")
	opts.AndroidAPK = strings.TrimSpace(opts.AndroidAPK)
	opts.ExpectedCertSHA256 = strings.TrimSpace(opts.ExpectedCertSHA256)

	if opts.OutDir == "" {
		return errors.New("--out-dir is required")
	}
	outInfo, err := os.Stat(opts.OutDir)
	if err != nil {
		return fmt.Errorf("stat --out-dir: %w", err)
	}
	if !outInfo.IsDir() {
		return fmt.Errorf("--out-dir %q is not a directory", opts.OutDir)
	}
	if opts.ProvenanceSHA256 == "" {
		return errors.New("--provenance-sha256 is required to authenticate BUILD_PROVENANCE.json")
	}
	wantProvSHA256, err := normalizeSHA256Hex(opts.ProvenanceSHA256)
	if err != nil {
		return fmt.Errorf("invalid --provenance-sha256: %w", err)
	}
	if opts.PrivateKeyFile == "" {
		return errors.New("--private-key-file is required")
	}
	if opts.Deltas < 0 {
		return fmt.Errorf("--deltas must be >= 0, got %d", opts.Deltas)
	}
	if opts.ExpectedVersionCode < 0 {
		return fmt.Errorf("--expected-version-code must be >= 0, got %d", opts.ExpectedVersionCode)
	}
	if opts.Version != "" && versionBad(opts.Version) {
		return fmt.Errorf("invalid --version %q", opts.Version)
	}
	if opts.ExpectedPublicKey != "" {
		if _, err := updater.ParsePublicKey(opts.ExpectedPublicKey); err != nil {
			return fmt.Errorf("invalid --expected-public-key: %w", err)
		}
	}
	if opts.AndroidAPK != "" {
		if opts.ExpectedCertSHA256 == "" {
			return errors.New("--expected-cert-sha256 is required when --android-apk is set")
		}
		if _, err := normalizeSHA256Hex(opts.ExpectedCertSHA256); err != nil {
			return fmt.Errorf("invalid --expected-cert-sha256: %w", err)
		}
	}

	provPath := opts.Provenance
	if provPath == "" {
		provPath = filepath.Join(opts.OutDir, "BUILD_PROVENANCE.json")
	}

	// Read BUILD_PROVENANCE.json ONCE into memory, authenticate its SHA-256, and
	// verify every archive digest against this single snapshot BEFORE touching the private key.
	provRaw, err := readProvenanceBytes(provPath)
	if err != nil {
		return err
	}
	gotProvSum := sha256.Sum256(provRaw)
	if gotProvHex := hex.EncodeToString(gotProvSum[:]); gotProvHex != wantProvSHA256 {
		return fmt.Errorf("BUILD_PROVENANCE.json SHA-256 mismatch: got %s, want %s", gotProvHex, wantProvSHA256)
	}
	var prov buildProvenance
	if err := json.Unmarshal(provRaw, &prov); err != nil {
		return fmt.Errorf("parse build provenance %q: %w", provPath, err)
	}

	version := strings.TrimPrefix(strings.TrimSpace(prov.Version), "v")
	if versionBad(version) {
		return fmt.Errorf("build provenance has invalid version %q", prov.Version)
	}
	if opts.Version != "" && opts.Version != version {
		return fmt.Errorf("build provenance version mismatch: got %q, want %q", prov.Version, opts.Version)
	}

	provPub := strings.TrimSpace(prov.UpdatePublicKey)
	if provPub == "" {
		return errors.New("build provenance missing required update_public_key (cannot sign an unsigned build)")
	}
	if _, err := updater.ParsePublicKey(provPub); err != nil {
		return fmt.Errorf("build provenance has invalid update_public_key: %w", err)
	}
	if opts.ExpectedPublicKey != "" && provPub != opts.ExpectedPublicKey {
		return errors.New("UPDATE_PUBLIC_KEY does not match build provenance update_public_key")
	}

	baseURL := opts.BaseURL
	if baseURL == "" {
		baseURL = fmt.Sprintf("https://github.com/SunneeYang/grove/releases/download/v%s", version)
	}
	allowLoopback := opts.httpClient != nil && opts.httpClient.AllowInsecureLoopback
	if err := validateBaseURL(baseURL, allowLoopback); err != nil {
		return err
	}
	if opts.PrevManifestBase != "" {
		if err := validateBaseURL(opts.PrevManifestBase, allowLoopback); err != nil {
			return fmt.Errorf("invalid --prev-manifest-base: %w", err)
		}
	}

	requiredAssets := make([]string, 0, len(desktopReleaseTargets)+len(linuxReleaseTargets))
	for _, target := range desktopReleaseTargets {
		requiredAssets = append(requiredAssets, desktopArchiveName(version, target))
	}
	for _, target := range linuxReleaseTargets {
		requiredAssets = append(requiredAssets, fmt.Sprintf("grove-cli-v%s-%s.tar.gz", version, target))
	}
	for _, asset := range requiredAssets {
		if _, ok := prov.Artifacts[asset]; !ok {
			return fmt.Errorf("build provenance missing required artifact %q", asset)
		}
	}

	// Verify EVERY artifact listed in the authenticated provenance snapshot.
	assetNames := make([]string, 0, len(prov.Artifacts))
	for name := range prov.Artifacts {
		assetNames = append(assetNames, name)
	}
	slices.Sort(assetNames)

	verifiedDigests := make(map[string]string, len(assetNames))
	for _, name := range assetNames {
		if err := validateCleanArtifactName(name); err != nil {
			return err
		}
		wantHex, err := normalizeSHA256Hex(prov.Artifacts[name])
		if err != nil {
			return fmt.Errorf("build provenance invalid SHA-256 for %q: %w", name, err)
		}
		_, gotSum, err := hashFile(filepath.Join(opts.OutDir, name))
		if err != nil {
			return fmt.Errorf("hash release artifact %q: %w", name, err)
		}
		if gotHex := hex.EncodeToString(gotSum); gotHex != wantHex {
			return fmt.Errorf("artifact %q SHA-256 mismatch against build provenance: got %s, want %s", name, gotHex, wantHex)
		}
		verifiedDigests[name] = wantHex
	}

	// Only load the private key after provenance digest and every archive digest pass.
	rawKey, err := readPrivateKeyFile(opts.PrivateKeyFile, "private key file", stderr)
	if err != nil {
		return err
	}
	priv, err := updater.ParsePrivateKey(rawKey)
	if err != nil {
		return err
	}
	derivedPub := base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	if derivedPub != provPub {
		return errors.New("signing private key does not match BUILD_PROVENANCE.json update_public_key")
	}

	for _, target := range desktopReleaseTargets {
		asset := desktopArchiveName(version, target)
		prevManifest := ""
		if opts.PrevManifestBase != "" {
			prevManifest = opts.PrevManifestBase + "/" + updater.ManifestName(target)
		}
		if err := executePackage(packageOptions{
			Target:         target,
			Version:        version,
			Input:          filepath.Join(opts.OutDir, asset),
			OutDir:         opts.OutDir,
			BaseURL:        baseURL,
			PrevManifest:   prevManifest,
			Changelog:      opts.Changelog,
			ChangelogSet:   opts.Changelog != "",
			ExpectedSHA256: verifiedDigests[asset],
			Deltas:         opts.Deltas,
			privateKey:     priv,
			httpClient:     opts.httpClient,
		}, stdout, stderr); err != nil {
			return err
		}
	}

	for _, target := range linuxReleaseTargets {
		asset := fmt.Sprintf("grove-cli-v%s-%s.tar.gz", version, target)
		if err := executePackage(packageOptions{
			Target:         target,
			Version:        version,
			Input:          filepath.Join(opts.OutDir, asset),
			OutDir:         opts.OutDir,
			BaseURL:        baseURL,
			Changelog:      opts.Changelog,
			ChangelogSet:   opts.Changelog != "",
			ExpectedSHA256: verifiedDigests[asset],
			privateKey:     priv,
			httpClient:     opts.httpClient,
		}, stdout, stderr); err != nil {
			return err
		}
	}

	if opts.AndroidAPK != "" {
		if err := executePackage(packageOptions{
			Target:              "android-arm64",
			Version:             version,
			Input:               opts.AndroidAPK,
			OutDir:              opts.OutDir,
			BaseURL:             baseURL,
			Changelog:           opts.Changelog,
			ChangelogSet:        opts.Changelog != "",
			ExpectedCertSHA256:  opts.ExpectedCertSHA256,
			ExpectedVersionCode: opts.ExpectedVersionCode,
			privateKey:          priv,
			httpClient:          opts.httpClient,
		}, stdout, stderr); err != nil {
			return err
		}
	}

	return writeSHA256Sums(opts.OutDir)
}

func readProvenanceBytes(path string) ([]byte, error) {
	f, err := openLocalRegularFile(path)
	if err != nil {
		return nil, fmt.Errorf("open build provenance %q: %w", path, err)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxProvenanceBytes+1))
	_ = f.Close()
	if err != nil {
		return nil, fmt.Errorf("read build provenance %q: %w", path, err)
	}
	if len(raw) > maxProvenanceBytes {
		return nil, fmt.Errorf("build provenance %q exceeds %d bytes", path, maxProvenanceBytes)
	}
	return raw, nil
}

func writeSHA256Sums(outDir string) error {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return fmt.Errorf("read %s for SHA256SUMS.txt: %w", outDir, err)
	}
	var buf strings.Builder
	for _, e := range entries {
		name := e.Name()
		if name == "SHA256SUMS.txt" || strings.HasPrefix(name, ".") {
			continue
		}
		info, err := os.Stat(filepath.Join(outDir, name))
		if err != nil {
			return fmt.Errorf("stat %s for SHA256SUMS.txt: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		sum, err := sha256RegularFile(filepath.Join(outDir, name))
		if err != nil {
			return fmt.Errorf("hash %s for SHA256SUMS.txt: %w", name, err)
		}
		fmt.Fprintf(&buf, "%x  %s\n", sum, name)
	}
	tmp, err := writeStagedBytes(outDir, []byte(buf.String()))
	if err != nil {
		return err
	}
	if err := publishStagedFile(tmp, filepath.Join(outDir, "SHA256SUMS.txt"), 0o644); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func sha256RegularFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
