package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"grove/internal/updater"
)

const androidToolTimeout = 60 * time.Second

// androidAPKVerifier is injectable in unit tests for error-path coverage.
// Production always uses verifyAndroidAPK backed by apksigner and aapt2/aapt.
var androidAPKVerifier = verifyAndroidAPK

// defaultAndroidVersionCode matches MyGo's Android.versionCode formula
// (major*10000 + minor*100 + patch, minimum 1).
func defaultAndroidVersionCode(version string) int {
	base := strings.TrimPrefix(strings.TrimSpace(version), "v")
	base = strings.SplitN(base, "+", 2)[0]
	base = strings.SplitN(base, "-", 2)[0]
	parts := strings.SplitN(base, ".", 3)
	n := 0
	for i, mul := range []int{10000, 100, 1} {
		if i < len(parts) {
			v, _ := strconv.Atoi(parts[i])
			n += v * mul
		}
	}
	return max(n, 1)
}

// verifyAndroidAPK cryptographically verifies an Android APK with apksigner
// (requiring a single pinned SHA-256 signing certificate) and enforces its
// package ID, versionName, versionCode, and native ABI using aapt2/aapt badging.
func verifyAndroidAPK(apkPath, expectedAppID, expectedVersion string, expectedVersionCode int, expectedABI, expectedCertSHA256 string) error {
	info, err := os.Stat(apkPath)
	if err != nil {
		return fmt.Errorf("stat android apk: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("android --input %q must be a regular .apk file", apkPath)
	}
	if info.Size() <= 0 || info.Size() > updater.MaxArchiveSize {
		return fmt.Errorf("invalid android apk %q size %d", apkPath, info.Size())
	}

	if strings.TrimSpace(expectedCertSHA256) == "" {
		return errors.New("--expected-cert-sha256 (or GROVE_ANDROID_CERT_SHA256) is required for android-arm64")
	}
	wantCert, err := normalizeSHA256Hex(expectedCertSHA256)
	if err != nil {
		return fmt.Errorf("invalid expected Android certificate SHA-256: %w", err)
	}
	if expectedVersionCode <= 0 {
		return fmt.Errorf("invalid expected Android versionCode %d", expectedVersionCode)
	}

	apksignerPath, err := findAndroidBuildTool("apksigner")
	if err != nil {
		return fmt.Errorf("verify android apk %q: %w", apkPath, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), androidToolTimeout)
	defer cancel()

	sigOut, err := runAndroidTool(ctx, apksignerPath, "verify", "--print-certs", apkPath)
	if err != nil {
		return fmt.Errorf("apksigner verify failed for %q: %w", apkPath, err)
	}
	gotCert, err := parseAPKSignerCertSHA256(sigOut)
	if err != nil {
		return fmt.Errorf("apksigner output for %q: %w", apkPath, err)
	}
	if gotCert != wantCert {
		return fmt.Errorf("android apk %q certificate SHA-256 mismatch: got %s, want %s", apkPath, gotCert, wantCert)
	}

	aaptPath, err := findAndroidBuildTool("aapt2", "aapt")
	if err != nil {
		return fmt.Errorf("verify android apk %q: %w", apkPath, err)
	}
	badgingOut, err := runAndroidTool(ctx, aaptPath, "dump", "badging", apkPath)
	if err != nil {
		return fmt.Errorf("%s dump badging failed for %q: %w", filepath.Base(aaptPath), apkPath, err)
	}
	if err := verifyAPKBadging(badgingOut, expectedAppID, expectedVersion, expectedVersionCode, expectedABI); err != nil {
		return fmt.Errorf("android apk %q badging check failed: %w", apkPath, err)
	}
	return nil
}

func runAndroidTool(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return "", fmt.Errorf("%w: %s", err, detail)
		}
		return "", err
	}
	return stdout.String(), nil
}

func findAndroidBuildTool(names ...string) (string, error) {
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}

	var sdkRoots []string
	addRoot := func(r string) {
		r = strings.TrimSpace(r)
		if r != "" && !slices.Contains(sdkRoots, r) {
			sdkRoots = append(sdkRoots, r)
		}
	}
	addRoot(os.Getenv("ANDROID_SDK_ROOT"))
	addRoot(os.Getenv("ANDROID_HOME"))
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		addRoot(filepath.Join(home, "Library", "Android", "sdk"))
		addRoot(filepath.Join(home, "Android", "Sdk"))
	}
	addRoot("/usr/local/lib/android/sdk")

	for _, root := range sdkRoots {
		btRoot := filepath.Join(root, "build-tools")
		entries, err := os.ReadDir(btRoot)
		if err != nil {
			continue
		}
		var versions []string
		for _, e := range entries {
			if e.IsDir() {
				versions = append(versions, e.Name())
			}
		}
		slices.SortFunc(versions, func(a, b string) int {
			if c := updater.CompareSemver(b, a); c != 0 {
				return c
			}
			return strings.Compare(b, a)
		})
		for _, ver := range versions {
			dir := filepath.Join(btRoot, ver)
			for _, name := range names {
				for _, candidate := range androidToolCandidates(name) {
					p := filepath.Join(dir, candidate)
					if isExecutableFile(p) {
						return p, nil
					}
				}
			}
		}
	}
	return "", fmt.Errorf("Android SDK tool (%s) not found in PATH or Android SDK build-tools", strings.Join(names, "/"))
}

func androidToolCandidates(name string) []string {
	if runtime.GOOS == "windows" {
		return []string{name + ".exe", name + ".bat", name}
	}
	return []string{name}
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

func parseAPKSignerCertSHA256(output string) (string, error) {
	digests, err := parseAPKSignerCertSHA256s(output)
	if err != nil {
		return "", err
	}
	if len(digests) == 0 {
		return "", errors.New("missing signer certificate SHA-256 digest")
	}
	if len(digests) != 1 {
		return "", fmt.Errorf("expected exactly 1 APK signer certificate SHA-256 digest, found %d", len(digests))
	}
	return digests[0], nil
}

// apkSignerCertSHA256Re matches APK signer SHA-256 lines from both build-tools <=36
// ("Signer #1 ...", "Signer (minSdkVersion=...) ...") and build-tools 37+
// ("V1/V2/V3.0/V3.1/V3.2 ... Signer...:") while excluding Source Stamp and lineage lines.
var apkSignerCertSHA256Re = regexp.MustCompile(
	`(?i)^(Signer(?:\s+#[0-9]+|\s+\(minSdkVersion=[^:\r\n]+\))|V[0-9]+(?:\.[0-9]+)?(?:\s+Hybrid\s+(?:Classical|PQC))?\s+Signer(?:\s+#[0-9]+)?:(?:\s+\(minSdkVersion=[^:\r\n]+\))?)\s+certificate SHA-256 digest:(.*)$`,
)

func parseAPKSignerCertSHA256s(output string) ([]string, error) {
	var digests []string
	for line := range strings.SplitSeq(output, "\n") {
		m := apkSignerCertSHA256Re.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		digest, err := normalizeSHA256Hex(m[2])
		if err != nil {
			return nil, fmt.Errorf("malformed %s SHA-256 digest: %w", m[1], err)
		}
		digests = append(digests, digest)
	}
	return digests, nil
}

func normalizeSHA256Hex(raw string) (string, error) {
	var b strings.Builder
	b.Grow(64)
	for i := range len(raw) {
		c := raw[i]
		if c == ':' || c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			continue
		}
		if c >= 'A' && c <= 'F' {
			c += 'a' - 'A'
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", fmt.Errorf("unexpected character %q in SHA-256 hex digest", raw[i])
		}
		b.WriteByte(c)
	}
	s := b.String()
	if len(s) != 64 {
		return "", fmt.Errorf("got %d hex chars, want 64", len(s))
	}
	return s, nil
}

func verifyAPKBadging(output, expectedAppID, expectedVersion string, expectedVersionCode int, expectedABI string) error {
	var (
		gotPkg         string
		gotVersion     string
		gotVersionCode string
		hasVersionCode bool
		gotABIs        []string
	)
	for line := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "package:"):
			if v, ok := extractBadgingQuotedField(trimmed, "name"); ok {
				gotPkg = v
			}
			if v, ok := extractBadgingQuotedField(trimmed, "versionName"); ok {
				gotVersion = v
			}
			if v, ok := extractBadgingQuotedField(trimmed, "versionCode"); ok {
				gotVersionCode = v
				hasVersionCode = true
			}
		case strings.HasPrefix(trimmed, "native-code:") || strings.HasPrefix(trimmed, "alt-native-code:"):
			_, rest, _ := strings.Cut(trimmed, ":")
			gotABIs = append(gotABIs, extractSingleQuotedTokens(rest)...)
		}
	}
	if gotPkg != expectedAppID {
		return fmt.Errorf("package name mismatch: got %q, want %q", gotPkg, expectedAppID)
	}
	if gotVersion != expectedVersion {
		return fmt.Errorf("versionName mismatch: got %q, want %q", gotVersion, expectedVersion)
	}
	if !hasVersionCode {
		return errors.New("missing versionCode in APK badging")
	}
	gotCode, err := strconv.Atoi(gotVersionCode)
	if err != nil || gotCode <= 0 {
		return fmt.Errorf("invalid versionCode %q in APK badging", gotVersionCode)
	}
	if gotCode != expectedVersionCode {
		return fmt.Errorf("versionCode mismatch: got %d, want %d", gotCode, expectedVersionCode)
	}
	if expectedABI != "" && !slices.Contains(gotABIs, expectedABI) {
		return fmt.Errorf("missing required native ABI %q (found %v)", expectedABI, gotABIs)
	}
	return nil
}

func extractBadgingQuotedField(line, key string) (string, bool) {
	needle := key + "='"
	for i := 0; i < len(line); {
		idx := strings.Index(line[i:], needle)
		if idx < 0 {
			return "", false
		}
		pos := i + idx
		if pos == 0 || line[pos-1] == ' ' || line[pos-1] == '\t' || line[pos-1] == ':' {
			valStart := pos + len(needle)
			if end := strings.IndexByte(line[valStart:], '\''); end >= 0 {
				return line[valStart : valStart+end], true
			}
			return "", false
		}
		i = pos + 1
	}
	return "", false
}

func extractSingleQuotedTokens(s string) []string {
	var out []string
	for {
		start := strings.IndexByte(s, '\'')
		if start < 0 {
			break
		}
		s = s[start+1:]
		end := strings.IndexByte(s, '\'')
		if end < 0 {
			break
		}
		out = append(out, s[:end])
		s = s[end+1:]
	}
	return out
}
