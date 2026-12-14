package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"grove/internal/buildinfo"
	"grove/internal/updater"
)

func testKeypair(t *testing.T) (pubB64, privB64 string, pub ed25519.PublicKey, priv ed25519.PrivateKey) {
	t.Helper()
	var err error
	pub, priv, err = ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(priv), pub, priv
}

func writeTestKeyFile(t *testing.T, privB64 string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "update.key")
	if err := os.WriteFile(p, []byte(privB64+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func tlsUpdaterClient(srv *httptest.Server) *updater.Client {
	return &updater.Client{
		HTTPClient:    srv.Client(),
		UserAgent:     "grove-release-test",
		RetryBackoffs: []time.Duration{},
	}
}

// makeFakeZIPAPK builds a bogus ZIP mimicking an Android APK (with fake PKCS#7
// entries or a fake APK Signing Block) used strictly as a NEGATIVE test fixture
// to prove real apksigner verification rejects structural fakes.
func makeFakeZIPAPK(t *testing.T, includeManifest, fakeV1, fakeV2 bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	addEntry := func(name string, content []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if includeManifest {
		addEntry("AndroidManifest.xml", []byte("<manifest package=\"dev.grove.mobile\"/>"))
	}
	addEntry("classes.dex", makeFakeBinary(4096, 33))
	if fakeV1 {
		addEntry("META-INF/MANIFEST.MF", []byte("Manifest-Version: 1.0\r\n"))
		addEntry("META-INF/CERT.RSA", []byte("fake-pkcs7-cert"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	if !fakeV2 {
		return raw
	}

	const (
		zipEOCDSig       = 0x06054b50
		apkSigBlockMagic = "APK Sig Block 42"
	)
	eocdPos := -1
	for i := len(raw) - 22; i >= 0; i-- {
		if binary.LittleEndian.Uint32(raw[i:i+4]) == zipEOCDSig {
			eocdPos = i
			break
		}
	}
	if eocdPos < 0 {
		t.Fatal("failed to locate ZIP EOCD")
	}
	cdOffset := int(binary.LittleEndian.Uint32(raw[eocdPos+16 : eocdPos+20]))
	payload := make([]byte, 16)
	blockSize := uint64(len(payload) + 8 + len(apkSigBlockMagic))
	var sigBlock bytes.Buffer
	_ = binary.Write(&sigBlock, binary.LittleEndian, blockSize)
	sigBlock.Write(payload)
	_ = binary.Write(&sigBlock, binary.LittleEndian, blockSize)
	sigBlock.WriteString(apkSigBlockMagic)

	out := make([]byte, 0, len(raw)+sigBlock.Len())
	out = append(out, raw[:cdOffset]...)
	out = append(out, sigBlock.Bytes()...)
	out = append(out, raw[cdOffset:]...)
	newEOCD := eocdPos + sigBlock.Len()
	binary.LittleEndian.PutUint32(out[newEOCD+16:newEOCD+20], uint32(cdOffset+sigBlock.Len()))
	return out
}

func findAndroidPlatformJar() string {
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
		entries, err := os.ReadDir(filepath.Join(root, "platforms"))
		if err != nil {
			continue
		}
		var names []string
		for _, e := range entries {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
		slices.Sort(names)
		for i := len(names) - 1; i >= 0; i-- {
			jar := filepath.Join(root, "platforms", names[i], "android.jar")
			if info, err := os.Stat(jar); err == nil && info.Mode().IsRegular() {
				return jar
			}
		}
	}
	return ""
}

// buildRealSignedAPK builds a genuine cryptographically signed Android APK on
// the fly using Android SDK aapt2, keytool, and apksigner. Returns the signed
// APK path and its Signer #1 certificate SHA-256 hex digest.
func buildRealSignedAPK(t *testing.T, destPath, pkgName, versionName, abi string) (string, string) {
	t.Helper()
	aapt2Path, err := findAndroidBuildTool("aapt2")
	if err != nil {
		t.Skipf("aapt2 not installed on host: %v", err)
	}
	apksignerPath, err := findAndroidBuildTool("apksigner")
	if err != nil {
		t.Skipf("apksigner not installed on host: %v", err)
	}
	keytoolPath, err := exec.LookPath("keytool")
	if err != nil {
		t.Skipf("keytool not installed on host: %v", err)
	}
	androidJar := findAndroidPlatformJar()
	if androidJar == "" {
		t.Skip("android.jar platform not installed on host")
	}

	work := t.TempDir()
	manifestXML := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<manifest xmlns:android="http://schemas.android.com/apk/res/android"
    package="%s"
    android:versionCode="8"
    android:versionName="%s">
  <uses-sdk android:minSdkVersion="24" android:targetSdkVersion="34" />
  <application android:label="Grove" />
</manifest>
`, pkgName, versionName)
	manifestPath := filepath.Join(work, "AndroidManifest.xml")
	writeTestFile(t, manifestPath, []byte(manifestXML), 0o644)

	linkedAPK := filepath.Join(work, "linked.apk")
	if out, err := exec.Command(aapt2Path, "link", "-o", linkedAPK, "-I", androidJar, "--manifest", manifestPath).CombinedOutput(); err != nil {
		t.Fatalf("aapt2 link failed: %v\n%s", err, string(out))
	}

	unsignedAPK := linkedAPK
	if abi != "" {
		unsignedAPK = filepath.Join(work, "unsigned-with-abi.apk")
		inZR, err := zip.OpenReader(linkedAPK)
		if err != nil {
			t.Fatal(err)
		}
		outF, err := os.Create(unsignedAPK)
		if err != nil {
			inZR.Close()
			t.Fatal(err)
		}
		zw := zip.NewWriter(outF)
		for _, f := range inZR.File {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			hdr := f.FileHeader
			w, err := zw.CreateHeader(&hdr)
			if err != nil {
				rc.Close()
				t.Fatal(err)
			}
			if _, err := io.Copy(w, rc); err != nil {
				rc.Close()
				t.Fatal(err)
			}
			rc.Close()
		}
		inZR.Close()

		libHdr := &zip.FileHeader{
			Name:   "lib/" + abi + "/libgrove.so",
			Method: zip.Store,
		}
		lw, err := zw.CreateHeader(libHdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := lw.Write([]byte("\x7fELF\x02\x01\x01\x00grove-test-so")); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := outF.Close(); err != nil {
			t.Fatal(err)
		}
	}

	ksPath := filepath.Join(work, "test.keystore")
	if out, err := exec.Command(keytoolPath,
		"-genkeypair",
		"-keystore", ksPath,
		"-storepass", "testpass",
		"-keypass", "testpass",
		"-alias", "testkey",
		"-keyalg", "RSA",
		"-keysize", "2048",
		"-validity", "10",
		"-dname", "CN=Grove Release Test",
	).CombinedOutput(); err != nil {
		t.Fatalf("keytool failed: %v\n%s", err, string(out))
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(apksignerPath,
		"sign",
		"--ks", ksPath,
		"--ks-pass", "pass:testpass",
		"--ks-key-alias", "testkey",
		"--key-pass", "pass:testpass",
		"--out", destPath,
		unsignedAPK,
	).CombinedOutput(); err != nil {
		t.Fatalf("apksigner sign failed: %v\n%s", err, string(out))
	}

	verifyOut, err := exec.Command(apksignerPath, "verify", "--print-certs", destPath).CombinedOutput()
	if err != nil {
		t.Fatalf("apksigner verify failed: %v\n%s", err, string(verifyOut))
	}
	certSHA256, err := parseAPKSignerCertSHA256(string(verifyOut))
	if err != nil {
		t.Fatalf("parse cert digest: %v\n%s", err, string(verifyOut))
	}
	return destPath, certSHA256
}

func makeLinuxCLIArchive(t *testing.T, destPath string, includeGrove bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(destPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	writeEntry := func(name string, body []byte, mode int64) {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     mode,
			Size:     int64(len(body)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if includeGrove {
		writeEntry("grove", makeFakeBinary(8192, 55), 0o755)
	} else {
		writeEntry("README.txt", []byte("not grove"), 0o644)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestKeygenAndPubkey(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run([]string{"keygen"}, &stdout, &stderr); err != nil {
		t.Fatalf("keygen failed: %v (stderr: %s)", err, stderr.String())
	}
	lines := strings.Split(stdout.String(), "\n")
	var pubStr, privStr string
	for i, line := range lines {
		if strings.HasPrefix(line, "PUBLIC KEY") && i+1 < len(lines) {
			pubStr = strings.TrimSpace(lines[i+1])
		}
		if strings.HasPrefix(line, "PRIVATE KEY") && i+1 < len(lines) {
			privStr = strings.TrimSpace(lines[i+1])
		}
	}
	pub, err := updater.ParsePublicKey(pubStr)
	if err != nil {
		t.Fatalf("ParsePublicKey(%q): %v", pubStr, err)
	}
	priv, err := updater.ParsePrivateKey(privStr)
	if err != nil {
		t.Fatalf("ParsePrivateKey: %v", err)
	}
	if !bytes.Equal(pub, priv.Public().(ed25519.PublicKey)) {
		t.Fatalf("keygen public key does not match private key")
	}

	// Verify pubkey subcommand derives identical public key from file.
	keyFile := writeTestKeyFile(t, privStr)
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"pubkey", "--private-key-file", keyFile}, &stdout, &stderr); err != nil {
		t.Fatalf("pubkey failed: %v", err)
	}
	if got := strings.TrimSpace(stdout.String()); got != pubStr {
		t.Fatalf("pubkey = %q, want %q", got, pubStr)
	}

	// Finding #9: plaintext --private-key CLI flag must be removed on both pubkey and package.
	for _, args := range [][]string{
		{"pubkey", "--private-key", privStr},
		{"package", "--private-key", privStr},
	} {
		stdout.Reset()
		stderr.Reset()
		if err := run(args, &stdout, &stderr); err == nil {
			t.Fatalf("expected --private-key flag to be rejected for %v", args[0])
		}
	}
}

func TestParseChangelogAndNotesSince(t *testing.T) {
	md := "# Changelog\n\n" +
		"## 0.8.0\n\n" +
		"- Added signed auto-updates.\n" +
		"```markdown\n## 9.9.9\n- Fake heading inside code fence.\n```\n\n" +
		"## [0.7.0] - 2026-12-13\n\n" +
		"- Added Grove Mobile.\n\n" +
		"## v0.6.1\n\n" +
		"- Redesigned Settings.\n\n" +
		"## 0.6.0\n\n" +
		"- Added multi-host remote control plane.\n"

	notes, history := parseChangelog(md, "0.8.0")
	if !strings.Contains(notes, "Added signed auto-updates.") {
		t.Fatalf("unexpected 0.8.0 notes: %q", notes)
	}
	if !strings.Contains(notes, "## 9.9.9") {
		t.Fatalf("fenced heading should remain inside 0.8.0 body: %q", notes)
	}
	if len(history) != 3 {
		t.Fatalf("history len = %d, want 3 (%+v)", len(history), history)
	}
	wantVersions := []string{"0.7.0", "0.6.1", "0.6.0"}
	for i, want := range wantVersions {
		if history[i].Version != want {
			t.Fatalf("history[%d].Version = %q, want %q", i, history[i].Version, want)
		}
	}

	// Verify compatibility with updater.Manifest.NotesSince when jumping 0.6.0 -> 0.8.0.
	m := updater.Manifest{
		Version:   "0.8.0",
		Notes:     notes,
		Changelog: history,
	}
	combined := m.NotesSince("0.6.0")
	for _, want := range []string{"## 0.8.0", "Added signed auto-updates.", "## 0.7.0", "Added Grove Mobile.", "## 0.6.1", "Redesigned Settings."} {
		if !strings.Contains(combined, want) {
			t.Fatalf("NotesSince(0.6.0) missing %q in:\n%s", want, combined)
		}
	}
	if strings.Contains(combined, "## 0.6.0") {
		t.Fatalf("NotesSince(0.6.0) should not include current version 0.6.0:\n%s", combined)
	}

	// Also verify repo root CHANGELOG.md parses cleanly for current buildinfo.Version.
	rootMD, err := os.ReadFile(filepath.Join("..", "..", "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read repo CHANGELOG.md: %v", err)
	}
	curNotes, curHist := parseChangelog(string(rootMD), buildinfo.NormalizedVersion())
	if curNotes == "" {
		t.Fatalf("repo CHANGELOG.md missing ## %s section", buildinfo.NormalizedVersion())
	}
	if len(curHist) == 0 {
		t.Fatalf("repo CHANGELOG.md should have earlier versions before %s", buildinfo.NormalizedVersion())
	}
}

func TestBsdiffRoundTrip(t *testing.T) {
	pseudoBin := make([]byte, 256<<10)
	for i := range pseudoBin {
		pseudoBin[i] = byte((i*31 + (i >> 8) ^ (i >> 3)) & 0xff)
	}
	editedBin := append([]byte(nil), pseudoBin...)
	for i := 4096; i < 4160; i++ {
		editedBin[i] ^= 0x5a
	}
	editedBin = append(editedBin[:120000], append([]byte("GROVE-PATCH-INSERTION"), editedBin[120000:]...)...)

	movedBin := append(append([]byte(nil), pseudoBin[128<<10:]...), pseudoBin[:128<<10]...)

	cases := []struct {
		name string
		old  []byte
		new  []byte
	}{
		{name: "both-empty", old: []byte{}, new: []byte{}},
		{name: "empty-to-nonempty", old: []byte{}, new: []byte("hello grove")},
		{name: "nonempty-to-empty", old: []byte("hello grove"), new: []byte{}},
		{name: "identical", old: pseudoBin[:32<<10], new: pseudoBin[:32<<10]},
		{name: "small-binary-edit", old: pseudoBin, new: editedBin},
		{name: "moved-blocks", old: pseudoBin, new: movedBin},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			patch := bsdiffDiff(tc.old, tc.new)
			var out bytes.Buffer
			err := bsdiffPatch(&out, int64(len(tc.new)), bytes.NewReader(tc.old), int64(len(tc.old)), bytes.NewReader(patch), int64(len(patch)))
			if err != nil {
				t.Fatalf("bsdiffPatch failed: %v", err)
			}
			if !bytes.Equal(out.Bytes(), tc.new) {
				t.Fatalf("reconstructed %d bytes != expected %d bytes", out.Len(), len(tc.new))
			}
			if tc.name == "small-binary-edit" {
				full := deflateBytes(tc.new)
				if len(patch) >= len(full)/2 {
					t.Fatalf("expected compact binary patch: patch=%d, full_deflate=%d", len(patch), len(full))
				}
			}
		})
	}
}

func makeFakeBinary(size int, seed byte) []byte {
	b := make([]byte, size)
	x := uint32(seed) + 1
	for i := range b {
		// Deterministic xorshift32 for incompressible binary-like payload.
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b[i] = byte(x)
	}
	return b
}

func writeTestFile(t *testing.T, path string, data []byte, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func assertDirsIdentical(t *testing.T, wantDir, gotDir string) {
	t.Helper()
	wantEntries := map[string]string{}
	err := filepath.WalkDir(wantDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(wantDir, p)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		gotPath := filepath.Join(gotDir, filepath.FromSlash(rel))
		gotInfo, err := os.Lstat(gotPath)
		if err != nil {
			t.Fatalf("missing %s in reconstructed dir: %v", rel, err)
		}
		wantEntries[rel] = "seen"
		switch {
		case d.IsDir():
			if !gotInfo.IsDir() {
				t.Fatalf("%s: expected dir", rel)
			}
		case d.Type()&fs.ModeSymlink != 0:
			wl, err := os.Readlink(p)
			if err != nil {
				return err
			}
			gl, err := os.Readlink(gotPath)
			if err != nil {
				return err
			}
			if wl != gl {
				t.Fatalf("symlink %s = %q, want %q", rel, gl, wl)
			}
		case d.Type().IsRegular():
			wb, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			gb, err := os.ReadFile(gotPath)
			if err != nil {
				return err
			}
			if !bytes.Equal(wb, gb) {
				t.Fatalf("file %s content mismatch (got %d bytes, want %d bytes)", rel, len(gb), len(wb))
			}
			wi, err := d.Info()
			if err != nil {
				return err
			}
			if wi.Mode().Perm() != gotInfo.Mode().Perm() {
				t.Fatalf("file %s mode = %o, want %o", rel, gotInfo.Mode().Perm(), wi.Mode().Perm())
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(gotDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(gotDir, p)
		if err != nil || rel == "." {
			return err
		}
		if _, ok := wantEntries[filepath.ToSlash(rel)]; !ok {
			t.Fatalf("unexpected extra entry %s in reconstructed dir", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEndToEndMacOSDeltaRoundTrip(t *testing.T) {
	_, privB64, pub, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	changelogPath := filepath.Join(tmp, "CHANGELOG.md")
	writeTestFile(t, changelogPath, []byte("## 0.8.0\n\n- Delta release.\n\n## 0.7.0\n\n- Base release.\n"), 0o644)

	// Build v0.7.0 Grove.app with a large binary, unchanged bundled git/, symlink, empty file, and CodeResources.
	appV7 := filepath.Join(tmp, "v7", "Grove.app")
	binV7 := makeFakeBinary(192<<10, 7)
	gitBin := makeFakeBinary(128<<10, 42)
	writeTestFile(t, filepath.Join(appV7, "Contents", "MacOS", "Grove"), binV7, 0o755)
	writeTestFile(t, filepath.Join(appV7, "Contents", "Info.plist"), []byte("<plist>0.7.0</plist>"), 0o644)
	writeTestFile(t, filepath.Join(appV7, "Contents", "CodeResources"), []byte("ticket-v7"), 0o644)
	writeTestFile(t, filepath.Join(appV7, "Contents", "Resources", "git", "bin", "git"), gitBin, 0o755)
	writeTestFile(t, filepath.Join(appV7, "Contents", "Resources", "empty.txt"), []byte{}, 0o644)
	if err := os.Symlink("git", filepath.Join(appV7, "Contents", "Resources", "git", "bin", "git-receive-pack")); err != nil {
		t.Fatal(err)
	}

	// Serve release files over strict HTTPS (TLS test server, AllowInsecureLoopback=false).
	releaseRoot := filepath.Join(tmp, "releases")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(releaseRoot)))
	defer srv.Close()
	client := tlsUpdaterClient(srv)

	// Package v0.7.0 with non-existent prev-manifest -> skips deltas gracefully.
	outV7 := filepath.Join(releaseRoot, "v0.7.0")
	var stdout, stderr bytes.Buffer
	err := executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.7.0",
		Input:          appV7,
		OutDir:         outV7,
		BaseURL:        srv.URL + "/v0.7.0",
		PrevManifest:   srv.URL + "/latest/update-darwin-arm64.json",
		Changelog:      changelogPath,
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("package v0.7.0 failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "skipping deltas") {
		t.Fatalf("expected graceful delta skip log, got: %s", stderr.String())
	}

	// Verify detached .sig emitted for v0.7.0.
	v7Raw, err := os.ReadFile(filepath.Join(outV7, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	v7Sig, err := os.ReadFile(filepath.Join(outV7, "update-darwin-arm64.json.sig"))
	if err != nil {
		t.Fatalf("missing detached .sig for v0.7.0: %v", err)
	}
	if err := updater.VerifyManifestBytes(pub, buildinfo.AppIdentifier, "darwin-arm64", v7Raw, string(v7Sig)); err != nil {
		t.Fatalf("v0.7.0 detached manifest signature failed: %v", err)
	}

	// Build v0.8.0 Grove.app: small edit to binary, unchanged bundled git/, updated plist & CodeResources, new file.
	appV8 := filepath.Join(tmp, "v8", "Grove.app")
	binV8 := append([]byte(nil), binV7...)
	copy(binV8[8192:], []byte("GROVE-0.8.0-PATCHED-SECTION"))
	writeTestFile(t, filepath.Join(appV8, "Contents", "MacOS", "Grove"), binV8, 0o755)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Info.plist"), []byte("<plist>0.8.0</plist>"), 0o644)
	writeTestFile(t, filepath.Join(appV8, "Contents", "CodeResources"), []byte("ticket-v8"), 0o644)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Resources", "git", "bin", "git"), gitBin, 0o755)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Resources", "empty.txt"), []byte{}, 0o644)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Resources", "new.txt"), []byte("added in 0.8.0"), 0o644)
	if err := os.Symlink("git", filepath.Join(appV8, "Contents", "Resources", "git", "bin", "git-receive-pack")); err != nil {
		t.Fatal(err)
	}

	outV8 := filepath.Join(releaseRoot, "v0.8.0")
	stdout.Reset()
	stderr.Reset()
	err = executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.8.0",
		Input:          appV8,
		OutDir:         outV8,
		BaseURL:        srv.URL + "/v0.8.0",
		PrevManifest:   srv.URL + "/v0.7.0/update-darwin-arm64.json",
		Changelog:      changelogPath,
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("package v0.8.0 failed: %v\nstderr: %s", err, stderr.String())
	}

	// Parse update-darwin-arm64.json and verify detached .sig + signatures & metadata.
	manifestRaw, err := os.ReadFile(filepath.Join(outV8, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	manifestSig, err := os.ReadFile(filepath.Join(outV8, "update-darwin-arm64.json.sig"))
	if err != nil {
		t.Fatalf("missing detached .sig for v0.8.0: %v", err)
	}
	if err := updater.VerifyManifestBytes(pub, buildinfo.AppIdentifier, "darwin-arm64", manifestRaw, string(manifestSig)); err != nil {
		t.Fatalf("v0.8.0 detached manifest signature failed: %v", err)
	}
	var m updater.Manifest
	if err := json.Unmarshal(manifestRaw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != "0.8.0" {
		t.Fatalf("manifest version = %q, want 0.8.0", m.Version)
	}
	if len(m.Deltas) != 1 || m.Deltas[0].From != "0.7.0" {
		t.Fatalf("expected 1 delta from 0.7.0, got %+v", m.Deltas)
	}
	if len(m.Previous) != 1 || m.Previous[0].Version != "0.7.0" {
		t.Fatalf("expected Previous=[0.7.0], got %+v", m.Previous)
	}
	if m.Deltas[0].Size >= m.Size {
		t.Fatalf("delta size %d should be smaller than archive size %d", m.Deltas[0].Size, m.Size)
	}

	// Verify archive Signature & Signature2.
	archiveBytes, err := os.ReadFile(filepath.Join(outV8, "grove-update-v0.8.0-darwin-arm64.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	archiveSum := sha256.Sum256(archiveBytes)
	if err := updater.Verify(pub, archiveSum[:], m.Signature); err != nil {
		t.Fatalf("archive legacy Signature failed: %v", err)
	}
	if err := updater.VerifyFile(pub, updater.File{App: buildinfo.AppIdentifier, Kind: "archive", Target: "darwin-arm64", Version: "0.8.0"}, archiveSum[:], m.Signature2); err != nil {
		t.Fatalf("archive Signature2 failed: %v", err)
	}

	// Verify delta Signature & Signature2.
	deltaPath := filepath.Join(outV8, "grove-update-v0.7.0-to-v0.8.0-darwin-arm64.delta")
	deltaBytes, err := os.ReadFile(deltaPath)
	if err != nil {
		t.Fatal(err)
	}
	deltaSum := sha256.Sum256(deltaBytes)
	if err := updater.Verify(pub, deltaSum[:], m.Deltas[0].Signature); err != nil {
		t.Fatalf("delta legacy Signature failed: %v", err)
	}
	if err := updater.VerifyFile(pub, updater.File{App: buildinfo.AppIdentifier, Kind: "delta", Target: "darwin-arm64", Version: "0.8.0", From: "0.7.0"}, deltaSum[:], m.Deltas[0].Signature2); err != nil {
		t.Fatalf("delta Signature2 failed: %v", err)
	}

	// Inspect raw "mygo delta 1\n" header, uvarint index length, and deflated JSON index.
	if !bytes.HasPrefix(deltaBytes, []byte("mygo delta 1\n")) {
		t.Fatalf("delta missing mygo delta 1 header")
	}
	indexLen, n := binary.Uvarint(deltaBytes[len(deltaMagic):])
	if n <= 0 {
		t.Fatal("delta missing valid uvarint index length")
	}
	start := len(deltaMagic) + n
	indexJSON, err := io.ReadAll(flate.NewReader(bytes.NewReader(deltaBytes[start : start+int(indexLen)])))
	if err != nil {
		t.Fatalf("inflate delta index: %v", err)
	}
	var parsedIdx deltaIndex
	if err := json.Unmarshal(indexJSON, &parsedIdx); err != nil {
		t.Fatalf("unmarshal delta index: %v", err)
	}

	byPath := map[string]deltaEntry{}
	for _, e := range parsedIdx.Entries {
		byPath[e.Path] = e
	}
	// Unchanged bundled git binary must be deduped (Data == 0, From != "").
	gitEntry := byPath["Contents/Resources/git/bin/git"]
	if gitEntry.From != "Contents/Resources/git/bin/git" || gitEntry.Data != 0 {
		t.Fatalf("expected unchanged git file to copy without data, got %+v", gitEntry)
	}
	// Modified Grove binary must use a bsdiff patch (From != "", Data > 0, smaller than binary).
	binEntry := byPath["Contents/MacOS/Grove"]
	if binEntry.From != "Contents/MacOS/Grove" || binEntry.Data <= 0 || binEntry.Data >= int64(len(binV8))/2 {
		t.Fatalf("expected compact bsdiff patch for Grove binary, got %+v", binEntry)
	}
	// Contents/CodeResources must NEVER reference old file (included whole).
	crEntry := byPath["Contents/CodeResources"]
	if crEntry.From != "" || crEntry.Data == 0 {
		t.Fatalf("expected Contents/CodeResources to be included whole, got %+v", crEntry)
	}

	// Apply delta to v0.7.0 app bundle and verify byte-for-byte identity with v0.8.0.
	reconstructed := filepath.Join(tmp, "reconstructed", "Grove.app")
	if err := os.MkdirAll(filepath.Dir(reconstructed), 0o755); err != nil {
		t.Fatal(err)
	}
	df, err := os.Open(deltaPath)
	if err != nil {
		t.Fatal(err)
	}
	defer df.Close()
	if _, err := applyDelta(df, int64(len(deltaBytes)), "0.7.0", "0.8.0", appV7, reconstructed); err != nil {
		t.Fatalf("applyDelta failed: %v", err)
	}
	assertDirsIdentical(t, appV8, reconstructed)
}

func TestWindowsDeltaAndTamperedBaseRejection(t *testing.T) {
	_, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	releaseRoot := filepath.Join(tmp, "releases")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(releaseRoot)))
	defer srv.Close()
	client := tlsUpdaterClient(srv)

	winV7 := filepath.Join(tmp, "win7")
	binV7 := makeFakeBinary(160<<10, 11)
	gitV7 := makeFakeBinary(96<<10, 22)
	writeTestFile(t, filepath.Join(winV7, "grove-gui.exe"), binV7, 0o755)
	writeTestFile(t, filepath.Join(winV7, "git", "cmd", "git.exe"), gitV7, 0o755)

	outV7 := filepath.Join(releaseRoot, "out7")
	var stdout, stderr bytes.Buffer
	if err := executePackage(packageOptions{
		Target:         "windows-amd64",
		Version:        "0.7.0",
		Input:          winV7,
		OutDir:         outV7,
		BaseURL:        srv.URL + "/out7",
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("package windows v0.7.0: %v", err)
	}

	// Verify archive top-level entries are contents of app dir (no outer wrapper folder).
	f, err := os.Open(filepath.Join(outV7, "grove-update-v0.7.0-windows-amd64.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	unpacked := filepath.Join(tmp, "unpacked7")
	if err := extractArchive(f, unpacked); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	if _, err := os.Stat(filepath.Join(unpacked, "grove-gui.exe")); err != nil {
		t.Fatalf("expected top-level grove-gui.exe in windows archive: %v", err)
	}

	// Now package v0.8.0 against local previous manifest (--prev-manifest-file).
	winV8 := filepath.Join(tmp, "win8")
	binV8 := append([]byte(nil), binV7...)
	copy(binV8[1024:], []byte("WINDOWS-0.8.0"))
	writeTestFile(t, filepath.Join(winV8, "grove-gui.exe"), binV8, 0o755)
	writeTestFile(t, filepath.Join(winV8, "git", "cmd", "git.exe"), gitV7, 0o755)

	outV8 := filepath.Join(releaseRoot, "out8")
	stdout.Reset()
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:           "windows-amd64",
		Version:          "0.8.0",
		Input:            winV8,
		OutDir:           outV8,
		BaseURL:          "https://example.com/v0.8.0",
		PrevManifestFile: filepath.Join(outV7, "update-windows-amd64.json"),
		Changelog:        "",
		ChangelogSet:     true,
		PrivateKeyFile:   keyFile,
		Deltas:           defaultDeltas,
		httpClient:       client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("package windows v0.8.0: %v", err)
	}

	deltaPath := filepath.Join(outV8, "grove-update-v0.7.0-to-v0.8.0-windows-amd64.delta")
	df, err := os.Open(deltaPath)
	if err != nil {
		t.Fatalf("expected windows delta: %v", err)
	}
	info, _ := df.Stat()
	recon := filepath.Join(tmp, "win-reconstructed")
	if _, err := applyDelta(df, info.Size(), "0.7.0", "0.8.0", winV7, recon); err != nil {
		df.Close()
		t.Fatalf("applyDelta windows failed: %v", err)
	}
	df.Close()
	assertDirsIdentical(t, winV8, recon)

	// Tamper with v0.7.0 archive and verify delta generation refuses to use it
	// AND does not copy it into m.Previous (Finding #11).
	archPath := filepath.Join(outV7, "grove-update-v0.7.0-windows-amd64.tar.gz")
	archBytes, err := os.ReadFile(archPath)
	if err != nil {
		t.Fatal(err)
	}
	archBytes[len(archBytes)-1] ^= 0xff
	if err := os.WriteFile(archPath, archBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	outV8Tampered := filepath.Join(releaseRoot, "out8-tampered")
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:           "windows-amd64",
		Version:          "0.8.0",
		Input:            winV8,
		OutDir:           outV8Tampered,
		BaseURL:          "https://example.com/v0.8.0",
		PrevManifestFile: filepath.Join(outV7, "update-windows-amd64.json"),
		Changelog:        "",
		ChangelogSet:     true,
		PrivateKeyFile:   keyFile,
		Deltas:           defaultDeltas,
		httpClient:       client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("package with tampered base should skip delta gracefully, got err: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(outV8Tampered, "update-windows-amd64.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tm updater.Manifest
	if err := json.Unmarshal(raw, &tm); err != nil {
		t.Fatal(err)
	}
	if len(tm.Deltas) != 0 {
		t.Fatalf("tampered base archive must not produce a delta, got %+v", tm.Deltas)
	}
	if len(tm.Previous) != 0 {
		t.Fatalf("tampered base archive must not be carried forward into Previous, got %+v", tm.Previous)
	}
}

func TestAndroidPackageAndUpdaterClientDownloadVerified(t *testing.T) {
	pubB64, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	apkSrc, certSHA256 := buildRealSignedAPK(t, filepath.Join(tmp, "Grove-v0.8.0-android-arm64.apk"), buildinfo.AndroidIdentifier, "0.8.0", "arm64-v8a")
	apkData, err := os.ReadFile(apkSrc)
	if err != nil {
		t.Fatal(err)
	}

	// Format expected cert with colons and uppercase to verify normalization.
	var colonCert strings.Builder
	for i := 0; i < len(certSHA256); i += 2 {
		if i > 0 {
			colonCert.WriteByte(':')
		}
		colonCert.WriteString(strings.ToUpper(certSHA256[i : i+2]))
	}

	changelogPath := filepath.Join(tmp, "CHANGELOG.md")
	writeTestFile(t, changelogPath, []byte("## 0.8.0\n\n- Android auto-update check.\n\n## 0.7.0\n\n- Initial mobile release.\n"), 0o644)

	outDir := filepath.Join(tmp, "release")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(outDir)))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	err = run([]string{
		"package",
		"--target", "android-arm64",
		"--version", "0.8.0",
		"--input", apkSrc,
		"--out-dir", outDir,
		"--base-url", srv.URL,
		"--expected-cert-sha256", colonCert.String(),
		"--changelog", changelogPath,
		"--private-key-file", keyFile,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("package android failed: %v (stderr: %s)", err, stderr.String())
	}

	// Ensure no .tar.gz or .delta artifacts were generated for Android, and .sig exists.
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	hasSig := false
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tar.gz") || strings.HasSuffix(e.Name(), ".delta") {
			t.Fatalf("unexpected desktop artifact for Android: %s", e.Name())
		}
		if e.Name() == updater.ManifestSignatureName("android-arm64") {
			hasSig = true
		}
	}
	if !hasSig {
		t.Fatal("missing detached manifest .sig for android-arm64")
	}

	// End-to-end strict HTTPS verification using internal/updater.Client!
	client := tlsUpdaterClient(srv)
	up, err := client.Check(context.Background(), updater.CheckOptions{
		FeedURL:        srv.URL,
		Target:         "android-arm64",
		CurrentVersion: "0.7.0",
		PublicKey:      pubB64,
		AppID:          buildinfo.AndroidIdentifier,
	})
	if err != nil {
		t.Fatalf("updater.Client.Check failed: %v", err)
	}
	if up == nil || up.Version != "0.8.0" {
		t.Fatalf("unexpected AvailableUpdate: %+v", up)
	}
	if !strings.Contains(up.Notes, "Android auto-update check.") {
		t.Fatalf("unexpected notes: %q", up.Notes)
	}

	destAPK := filepath.Join(tmp, "downloaded", "grove.apk")
	var lastDownloaded, lastTotal int64
	err = client.DownloadVerified(context.Background(), up, buildinfo.AndroidIdentifier, "android-arm64", pubB64, destAPK, func(d, total int64) {
		lastDownloaded, lastTotal = d, total
	})
	if err != nil {
		t.Fatalf("updater.Client.DownloadVerified failed: %v", err)
	}
	if lastDownloaded != int64(len(apkData)) || lastTotal != int64(len(apkData)) {
		t.Fatalf("progress = (%d, %d), want (%d, %d)", lastDownloaded, lastTotal, len(apkData), len(apkData))
	}
	gotAPK, err := os.ReadFile(destAPK)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotAPK, apkData) {
		t.Fatalf("downloaded APK bytes mismatch")
	}
}

func TestAndroidAPKValidationRealTools(t *testing.T) {
	_, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	// Build real signed APKs covering valid + wrong-package + wrong-version + wrong-ABI + no-ABI.
	validAPK, validCert := buildRealSignedAPK(t, filepath.Join(tmp, "valid.apk"), buildinfo.AndroidIdentifier, "0.8.0", "arm64-v8a")
	wrongPkgAPK, _ := buildRealSignedAPK(t, filepath.Join(tmp, "wrong-pkg.apk"), "com.evil.grove", "0.8.0", "arm64-v8a")
	wrongVerAPK, _ := buildRealSignedAPK(t, filepath.Join(tmp, "wrong-ver.apk"), buildinfo.AndroidIdentifier, "0.7.9", "arm64-v8a")
	wrongABIAPK, _ := buildRealSignedAPK(t, filepath.Join(tmp, "wrong-abi.apk"), buildinfo.AndroidIdentifier, "0.8.0", "armeabi-v7a")
	noABIAPK, _ := buildRealSignedAPK(t, filepath.Join(tmp, "no-abi.apk"), buildinfo.AndroidIdentifier, "0.8.0", "")

	fakeRandom := filepath.Join(tmp, "random.apk")
	writeTestFile(t, fakeRandom, makeFakeBinary(1024, 77), 0o644)
	fakeV1 := filepath.Join(tmp, "fake-v1.apk")
	writeTestFile(t, fakeV1, makeFakeZIPAPK(t, true, true, false), 0o644)
	fakeV2 := filepath.Join(tmp, "fake-v2.apk")
	writeTestFile(t, fakeV2, makeFakeZIPAPK(t, true, false, true), 0o644)

	wrongCert := strings.Repeat("0", 64)
	if wrongCert == validCert {
		wrongCert = strings.Repeat("1", 64)
	}

	cases := []struct {
		name     string
		apkPath  string
		certFlag string
		certEnv  string
		wantErr  string
	}{
		{name: "random-bytes", apkPath: fakeRandom, wantErr: "apksigner verify failed"},
		{name: "fake-v1-pkcs7-zip-rejected", apkPath: fakeV1, wantErr: "apksigner verify failed"},
		{name: "fake-v2-sig-block-rejected", apkPath: fakeV2, wantErr: "apksigner verify failed"},
		{name: "wrong-cert-flag", apkPath: validAPK, certFlag: wrongCert, wantErr: "certificate SHA-256 mismatch"},
		{name: "wrong-cert-env", apkPath: validAPK, certEnv: wrongCert, wantErr: "certificate SHA-256 mismatch"},
		{name: "malformed-cert-flag", apkPath: validAPK, certFlag: "not-hex", wantErr: "invalid expected Android certificate SHA-256"},
		{name: "wrong-package", apkPath: wrongPkgAPK, wantErr: "package name mismatch"},
		{name: "wrong-version", apkPath: wrongVerAPK, wantErr: "versionName mismatch"},
		{name: "wrong-abi", apkPath: wrongABIAPK, wantErr: "missing required native ABI"},
		{name: "missing-abi", apkPath: noABIAPK, wantErr: "missing required native ABI"},
		{name: "real-signed-valid-apk-with-cert-pin", apkPath: validAPK, certFlag: validCert},
		{name: "real-signed-valid-apk-with-cert-env", apkPath: validAPK, certEnv: validCert},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GROVE_ANDROID_CERT_SHA256", tc.certEnv)
			outDir := filepath.Join(tmp, "out-"+tc.name)
			args := []string{
				"package",
				"--target", "android-arm64",
				"--version", "0.8.0",
				"--input", tc.apkPath,
				"--out-dir", outDir,
				"--base-url", "https://example.com/v0.8.0",
				"--changelog", "",
				"--private-key-file", keyFile,
			}
			if tc.certFlag != "" {
				args = append(args, "--expected-cert-sha256", tc.certFlag)
			}
			var stdout, stderr bytes.Buffer
			err := run(args, &stdout, &stderr)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
					t.Fatalf("failed APK validation must not create output directory")
				}
				return
			}
			if err != nil {
				t.Fatalf("valid APK %s failed: %v", tc.name, err)
			}
			if _, err := os.Stat(filepath.Join(outDir, "update-android-arm64.json.sig")); err != nil {
				t.Fatalf("missing detached .sig: %v", err)
			}
		})
	}
}

func TestAndroidAPKVerifierParsersAndErrorPaths(t *testing.T) {
	// Parser unit tests run everywhere (even without Android SDK installed).
	sampleSigner := "Signer #1 certificate DN: CN=Grove\n" +
		"Signer #1 certificate SHA-256 digest: AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:aa:bb:cc:dd:ee:ff:00:11:22:33:44:55:66:77:88:99\n"
	got, err := parseAPKSignerCertSHA256(sampleSigner)
	if err != nil {
		t.Fatalf("parseAPKSignerCertSHA256: %v", err)
	}
	want := "aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899"
	if got != want {
		t.Fatalf("digest = %q, want %q", got, want)
	}
	if _, err := parseAPKSignerCertSHA256("no signer line"); err == nil {
		t.Fatal("expected error for missing signer digest")
	}

	goodBadging := "package: name='dev.grove.mobile' versionCode='8' versionName='0.8.0'\nnative-code: 'arm64-v8a'\n"
	if err := verifyAPKBadging(goodBadging, "dev.grove.mobile", "0.8.0", "arm64-v8a"); err != nil {
		t.Fatalf("verifyAPKBadging valid: %v", err)
	}
	for _, tc := range []struct {
		name    string
		badging string
		wantErr string
	}{
		{"prefix-spoofed-pkg", "package: name='dev.grove.mobile.evil' versionName='0.8.0'\nnative-code: 'arm64-v8a'\n", "package name mismatch"},
		{"wrong-version", "package: name='dev.grove.mobile' versionName='0.8.1'\nnative-code: 'arm64-v8a'\n", "versionName mismatch"},
		{"wrong-abi", "package: name='dev.grove.mobile' versionName='0.8.0'\nnative-code: 'x86_64'\n", "missing required native ABI"},
		{"missing-abi", "package: name='dev.grove.mobile' versionName='0.8.0'\n", "missing required native ABI"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyAPKBadging(tc.badging, "dev.grove.mobile", "0.8.0", "arm64-v8a")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}

	// Injectable verifier test verifying exact parameters passed and no-output on error.
	orig := androidAPKVerifier
	t.Cleanup(func() { androidAPKVerifier = orig })

	var captured [5]string
	androidAPKVerifier = func(apkPath, appID, version, abi, cert string) error {
		captured = [5]string{apkPath, appID, version, abi, cert}
		return fmt.Errorf("injected rejection: wrong cert")
	}

	_, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()
	apkPath := filepath.Join(tmp, "grove.apk")
	writeTestFile(t, apkPath, []byte("placeholder"), 0o644)
	outDir := filepath.Join(tmp, "out")
	var stdout, stderr bytes.Buffer
	err = run([]string{
		"package",
		"--target", "android-arm64",
		"--version", "0.8.0",
		"--input", apkPath,
		"--out-dir", outDir,
		"--base-url", "https://example.com/v0.8.0",
		"--expected-cert-sha256", want,
		"--changelog", "",
		"--private-key-file", keyFile,
	}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "injected rejection") {
		t.Fatalf("err = %v, want injected rejection", err)
	}
	if captured != ([5]string{apkPath, buildinfo.AndroidIdentifier, "0.8.0", "arm64-v8a", want}) {
		t.Fatalf("captured verifier args = %q", captured)
	}
	if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
		t.Fatalf("rejected APK must not create outDir")
	}
}

func TestLinuxCLIPackageAndClientCheck(t *testing.T) {
	pubB64, privB64, pub, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	outDir := filepath.Join(tmp, "release")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(outDir)))
	defer srv.Close()

	for _, arch := range []string{"amd64", "arm64"} {
		target := "linux-" + arch
		archivePath := filepath.Join(outDir, "grove-cli-v0.8.0-"+target+".tar.gz")
		makeLinuxCLIArchive(t, archivePath, true)

		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package",
			"--target", target,
			"--version", "0.8.0",
			"--input", archivePath,
			"--out-dir", outDir,
			"--base-url", srv.URL,
			"--changelog", "",
			"--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("package %s failed: %v (stderr: %s)", target, err, stderr.String())
		}

		manifestRaw, err := os.ReadFile(filepath.Join(outDir, updater.ManifestName(target)))
		if err != nil {
			t.Fatal(err)
		}
		sigRaw, err := os.ReadFile(filepath.Join(outDir, updater.ManifestSignatureName(target)))
		if err != nil {
			t.Fatal(err)
		}
		if err := updater.VerifyManifestBytes(pub, buildinfo.AppIdentifier, target, manifestRaw, string(sigRaw)); err != nil {
			t.Fatalf("manifest sig verify failed for %s: %v", target, err)
		}

		client := tlsUpdaterClient(srv)
		up, err := client.Check(context.Background(), updater.CheckOptions{
			FeedURL:        srv.URL,
			Target:         target,
			CurrentVersion: "0.7.0",
			PublicKey:      pubB64,
			AppID:          buildinfo.AppIdentifier,
		})
		if err != nil {
			t.Fatalf("updater.Client.Check(%s) failed: %v", target, err)
		}
		if up == nil || up.Version != "0.8.0" {
			t.Fatalf("unexpected update for %s: %+v", target, up)
		}
		if len(up.Manifest.Deltas) != 0 {
			t.Fatalf("linux CLI manifest must not include deltas, got %+v", up.Manifest.Deltas)
		}
		archiveBytes, err := os.ReadFile(archivePath)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(archiveBytes)
		if err := updater.VerifyFile(pub, updater.File{App: buildinfo.AppIdentifier, Kind: "archive", Target: target, Version: "0.8.0"}, sum[:], up.Signature2); err != nil {
			t.Fatalf("linux archive Signature2 failed: %v", err)
		}
	}

	// Invalid Linux inputs must fail cleanly before writing output.
	badGzip := filepath.Join(tmp, "bad.tar.gz")
	writeTestFile(t, badGzip, []byte("not-a-gzip"), 0o644)
	missingGrove := filepath.Join(tmp, "missing-grove.tar.gz")
	makeLinuxCLIArchive(t, missingGrove, false)

	for _, tc := range []struct {
		name    string
		input   string
		wantErr string
	}{
		{"not-gzip", badGzip, "not a valid gzip stream"},
		{"missing-grove", missingGrove, "missing grove binary entry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badOut := filepath.Join(tmp, "bad-"+tc.name)
			var stdout, stderr bytes.Buffer
			err := run([]string{
				"package",
				"--target", "linux-amd64",
				"--version", "0.8.0",
				"--input", tc.input,
				"--out-dir", badOut,
				"--base-url", "https://example.com/v0.8.0",
				"--changelog", "",
				"--private-key-file", keyFile,
			}, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
			}
			if _, statErr := os.Stat(badOut); !os.IsNotExist(statErr) {
				t.Fatalf("invalid linux input must not create outDir")
			}
		})
	}
}

func TestTargetAllowlistAndBaseURLValidation(t *testing.T) {
	_, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	validApp := filepath.Join(tmp, "Grove.app")
	writeTestFile(t, filepath.Join(validApp, "Contents", "Info.plist"), []byte("<plist/>"), 0o644)

	// Path traversal and unsupported targets must be rejected before writing anything.
	for _, badTarget := range []string{
		"darwin-arm64/../../evil",
		"darwin-../evil",
		"windows-amd64/../escape",
		"freebsd-amd64",
		"linux-386",
		"android-amd64",
	} {
		outDir := filepath.Join(tmp, "bad-target")
		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package",
			"--target", badTarget,
			"--version", "0.8.0",
			"--input", validApp,
			"--out-dir", outDir,
			"--base-url", "https://example.com/v0.8.0",
			"--changelog", "",
			"--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "unsupported target") {
			t.Fatalf("target %q: err = %v, want unsupported target", badTarget, err)
		}
		if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
			t.Fatalf("target %q created outDir", badTarget)
		}
	}

	// Non-HTTPS (including loopback HTTP in production!), invalid ports, query, fragment, missing host, userinfo must fail before writing.
	for _, badURL := range []string{
		"http://example.com/releases",
		"http://127.0.0.1:8080/releases",
		"http://localhost:8080/releases",
		"file:///tmp/releases",
		"https://example.com/releases?token=1",
		"https://example.com/releases?",
		"https://example.com/releases#frag",
		"https:///no-host",
		"https://user:pass@example.com/releases",
		"https://example.com:99999/releases",
		"https://example.com:65536/releases",
		"https://example.com:0/releases",
		"https://example.com:/releases",
		"https://[::1]:99999/releases",
	} {
		outDir := filepath.Join(tmp, "bad-url")
		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package",
			"--target", "darwin-arm64",
			"--version", "0.8.0",
			"--input", validApp,
			"--out-dir", outDir,
			"--base-url", badURL,
			"--changelog", "",
			"--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil {
			t.Fatalf("base-url %q unexpectedly succeeded", badURL)
		}
		if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
			t.Fatalf("base-url %q created outDir", badURL)
		}
	}

	// Finding K: colliding reserved basenames & wrong suffixes must fail with zero output.
	linuxFixture := filepath.Join(tmp, "valid-linux.tar.gz")
	makeLinuxCLIArchive(t, linuxFixture, true)
	linuxBytes, err := os.ReadFile(linuxFixture)
	if err != nil {
		t.Fatal(err)
	}

	collisionCases := []struct {
		name     string
		target   string
		filename string
		content  []byte
		wantErr  string
	}{
		{"android-manifest-collision", "android-arm64", "update-android-arm64.json", []byte("x"), "collides with reserved release metadata"},
		{"android-sig-collision", "android-arm64", "update-android-arm64.json.sig", []byte("x"), "collides with reserved release metadata"},
		{"android-other-manifest-collision", "android-arm64", "update-darwin-arm64.json", []byte("x"), "collides with reserved release metadata"},
		{"android-sha256sums-collision", "android-arm64", "SHA256SUMS.txt", []byte("x"), "collides with reserved release metadata"},
		{"android-wrong-suffix", "android-arm64", "grove-mobile.zip", []byte("x"), "must end with .apk"},
		{"linux-manifest-collision", "linux-amd64", "update-linux-amd64.json", linuxBytes, "collides with reserved release metadata"},
		{"linux-sig-collision", "linux-amd64", "update-linux-amd64.json.sig", linuxBytes, "collides with reserved release metadata"},
		{"linux-sha256sums-collision", "linux-amd64", "SHA256SUMS.txt", linuxBytes, "collides with reserved release metadata"},
		{"linux-wrong-suffix", "linux-amd64", "grove-cli.tgz", linuxBytes, "must end with .tar.gz"},
		{"desktop-file-manifest-collision", "darwin-arm64", "update-darwin-arm64.json", linuxBytes, "collides with reserved release metadata"},
		{"desktop-file-wrong-suffix", "darwin-arm64", "Grove.zip", linuxBytes, "must end with .tar.gz"},
	}

	for _, tc := range collisionCases {
		t.Run(tc.name, func(t *testing.T) {
			inPath := filepath.Join(tmp, "in-"+tc.name, tc.filename)
			writeTestFile(t, inPath, tc.content, 0o644)
			outDir := filepath.Join(tmp, "out-"+tc.name)
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			err := run([]string{
				"package",
				"--target", tc.target,
				"--version", "0.8.0",
				"--input", inPath,
				"--out-dir", outDir,
				"--base-url", "https://example.com/v0.8.0",
				"--changelog", "",
				"--private-key-file", keyFile,
			}, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("%s: err = %v, want substring %q", tc.name, err, tc.wantErr)
			}
			entries, err := os.ReadDir(outDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("%s: wrote unexpected files into outDir: %v", tc.name, entries)
			}
		})
	}
}

func TestRemotePrevManifestSecurityAndSignature2Enforcement(t *testing.T) {
	_, privB64, _, priv := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	appV8 := filepath.Join(tmp, "v8", "Grove.app")
	writeTestFile(t, filepath.Join(appV8, "Contents", "MacOS", "Grove"), makeFakeBinary(64<<10, 8), 0o755)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Info.plist"), []byte("<plist>0.8.0</plist>"), 0o644)

	// 1. Mutually exclusive --prev-manifest and --prev-manifest-file rejected before writing.
	{
		outDir := filepath.Join(tmp, "mutex-out")
		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package", "--target", "darwin-arm64", "--version", "0.8.0",
			"--input", appV8, "--out-dir", outDir, "--base-url", "https://example.com/v0.8.0",
			"--prev-manifest", "https://example.com/latest/update-darwin-arm64.json",
			"--prev-manifest-file", filepath.Join(tmp, "local.json"),
			"--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("expected mutually exclusive error, got %v", err)
		}
	}

	// 2. --prev-manifest rejects local paths, plain HTTP (including loopback in production), and invalid ports.
	for _, badPrev := range []string{
		"/etc/passwd",
		"file:///etc/passwd",
		"http://127.0.0.1:9999/update-darwin-arm64.json",
		"http://example.com/update-darwin-arm64.json",
		"https://example.com:99999/update-darwin-arm64.json",
		"https://example.com:0/update-darwin-arm64.json",
		"https://example.com:/update-darwin-arm64.json",
	} {
		outDir := filepath.Join(tmp, "bad-prev")
		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package", "--target", "darwin-arm64", "--version", "0.8.0",
			"--input", appV8, "--out-dir", outDir, "--base-url", "https://example.com/v0.8.0",
			"--prev-manifest", badPrev,
			"--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "invalid --prev-manifest") {
			t.Fatalf("--prev-manifest %q: err = %v, want invalid --prev-manifest", badPrev, err)
		}
		if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
			t.Fatalf("--prev-manifest %q created outDir", badPrev)
		}
	}

	// Build a real v0.7.0 archive to serve as a valid base alongside hostile entries.
	appV7 := filepath.Join(tmp, "v7", "Grove.app")
	writeTestFile(t, filepath.Join(appV7, "Contents", "MacOS", "Grove"), makeFakeBinary(64<<10, 7), 0o755)
	writeTestFile(t, filepath.Join(appV7, "Contents", "Info.plist"), []byte("<plist>0.7.0</plist>"), 0o644)

	releaseRoot := filepath.Join(tmp, "releases")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(releaseRoot)))
	defer srv.Close()
	client := tlsUpdaterClient(srv)

	// Package legitimate v0.7.0 so we have a real tar.gz + valid Signature & Signature2.
	outV7 := filepath.Join(releaseRoot, "v0.7.0")
	var stdout, stderr bytes.Buffer
	if err := executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.7.0",
		Input:          appV7,
		OutDir:         outV7,
		BaseURL:        srv.URL + "/v0.7.0",
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	v7Raw, err := os.ReadFile(filepath.Join(outV7, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v7Manifest updater.Manifest
	if err := json.Unmarshal(v7Raw, &v7Manifest); err != nil {
		t.Fatal(err)
	}

	// Helper to publish a signed manifest fixture at releaseRoot/<dir>/update-darwin-arm64.json[.sig].
	publishSigned := func(dir string, m updater.Manifest, emitSig, corruptSig bool) string {
		p := filepath.Join(releaseRoot, dir, "update-darwin-arm64.json")
		raw, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, '\n')
		writeTestFile(t, p, raw, 0o644)
		if emitSig {
			sig := updater.SignManifestBytes(priv, buildinfo.AppIdentifier, "darwin-arm64", raw)
			if corruptSig {
				sig = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
			}
			writeTestFile(t, p+".sig", []byte(sig+"\n"), 0o644)
		}
		return srv.URL + "/" + dir + "/update-darwin-arm64.json"
	}

	// 3. Remote manifest without .sig or with tampered .sig must be rejected (no deltas, no Previous).
	for _, tc := range []struct {
		name       string
		emitSig    bool
		corruptSig bool
	}{
		{"missing-sig", false, false},
		{"corrupt-sig", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := publishSigned("case-"+tc.name, v7Manifest, tc.emitSig, tc.corruptSig)
			outDir := filepath.Join(tmp, "out-"+tc.name)
			stdout.Reset()
			stderr.Reset()
			if err := executePackage(packageOptions{
				Target:         "darwin-arm64",
				Version:        "0.8.0",
				Input:          appV8,
				OutDir:         outDir,
				BaseURL:        srv.URL + "/v0.8.0",
				PrevManifest:   url,
				Changelog:      "",
				ChangelogSet:   true,
				PrivateKeyFile: keyFile,
				Deltas:         defaultDeltas,
				httpClient:     client,
			}, &stdout, &stderr); err != nil {
				t.Fatalf("package failed: %v", err)
			}
			raw, err := os.ReadFile(filepath.Join(outDir, "update-darwin-arm64.json"))
			if err != nil {
				t.Fatal(err)
			}
			var got updater.Manifest
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Deltas) != 0 || len(got.Previous) != 0 {
				t.Fatalf("%s: expected empty Deltas/Previous, got deltas=%+v prev=%+v", tc.name, got.Deltas, got.Previous)
			}
		})
	}

	// 4. Signed remote manifest containing local file paths (file:// and /etc/passwd)
	//    AND legacy-Signature-only entry (missing Signature2) must reject ALL hostile entries
	//    and NEVER copy them into m.Previous!
	localArchive := filepath.Join(outV7, "grove-update-v0.7.0-darwin-arm64.tar.gz")
	hostileManifest := updater.Manifest{
		Version:    "0.7.9",
		URL:        "file://" + localArchive,
		Size:       v7Manifest.Size,
		Signature:  v7Manifest.Signature,
		Signature2: v7Manifest.Signature2,
		Previous: []updater.Archive{
			{
				Version:    "0.7.8",
				URL:        localArchive, // raw local path
				Size:       v7Manifest.Size,
				Signature:  v7Manifest.Signature,
				Signature2: v7Manifest.Signature2,
			},
			{
				Version:   "0.7.7",
				URL:       v7Manifest.URL,
				Size:      v7Manifest.Size,
				Signature: v7Manifest.Signature, // legacy Signature ONLY, empty Signature2!
			},
		},
	}
	hostileURL := publishSigned("case-hostile", hostileManifest, true, false)
	outHostile := filepath.Join(tmp, "out-hostile")
	stdout.Reset()
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.8.0",
		Input:          appV8,
		OutDir:         outHostile,
		BaseURL:        srv.URL + "/v0.8.0",
		PrevManifest:   hostileURL,
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("package hostile failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(outHostile, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	var gotHostile updater.Manifest
	if err := json.Unmarshal(raw, &gotHostile); err != nil {
		t.Fatal(err)
	}
	if len(gotHostile.Deltas) != 0 {
		t.Fatalf("hostile remote manifest must produce 0 deltas, got %+v", gotHostile.Deltas)
	}
	if len(gotHostile.Previous) != 0 {
		t.Fatalf("hostile remote entries must NOT be copied into Previous, got %+v", gotHostile.Previous)
	}

	// 5. Mixed manifest: hostile top entry + valid HTTPS Signature2 entry in Previous ->
	//    ONLY the validated entry is carried forward into m.Previous!
	mixedManifest := updater.Manifest{
		Version:   "0.7.5",
		URL:       v7Manifest.URL,
		Size:      v7Manifest.Size,
		Signature: v7Manifest.Signature, // missing Signature2 -> must be rejected
		Previous: []updater.Archive{
			{
				Version:    v7Manifest.Version,
				URL:        v7Manifest.URL,
				Size:       v7Manifest.Size,
				Signature:  v7Manifest.Signature,
				Signature2: v7Manifest.Signature2,
			},
		},
	}
	mixedURL := publishSigned("case-mixed", mixedManifest, true, false)
	outMixed := filepath.Join(tmp, "out-mixed")
	stdout.Reset()
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.8.0",
		Input:          appV8,
		OutDir:         outMixed,
		BaseURL:        srv.URL + "/v0.8.0",
		PrevManifest:   mixedURL,
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("package mixed failed: %v", err)
	}
	raw, err = os.ReadFile(filepath.Join(outMixed, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	var gotMixed updater.Manifest
	if err := json.Unmarshal(raw, &gotMixed); err != nil {
		t.Fatal(err)
	}
	if len(gotMixed.Previous) != 1 || gotMixed.Previous[0].Version != "0.7.0" {
		t.Fatalf("expected only validated 0.7.0 in Previous, got %+v", gotMixed.Previous)
	}
}

func TestReleaseInventoryAndBuildScriptAlignment(t *testing.T) {
	root := filepath.Join("..", "..")
	releaseScriptBytes, err := os.ReadFile(filepath.Join(root, "scripts", "package-release.sh"))
	if err != nil {
		t.Fatal(err)
	}
	releaseScript := string(releaseScriptBytes)

	signScriptBytes, err := os.ReadFile(filepath.Join(root, "scripts", "sign-release.sh"))
	if err != nil {
		t.Fatal(err)
	}
	signScript := string(signScriptBytes)

	// Verify target inventory in cmd/grove-release matches build + sign scripts (all 7 targets).
	wantTargets := []string{
		"android-arm64",
		"darwin-amd64",
		"darwin-arm64",
		"linux-amd64",
		"linux-arm64",
		"windows-amd64",
		"windows-arm64",
	}
	var gotTargets []string
	for k := range allowedTargets {
		gotTargets = append(gotTargets, k)
	}
	slices.Sort(gotTargets)
	if !slices.Equal(gotTargets, wantTargets) {
		t.Fatalf("allowedTargets = %v, want %v", gotTargets, wantTargets)
	}
	for _, needle := range []string{
		`build_darwin arm64`,
		`build_darwin amd64`,
		`build_windows amd64`,
		`build_windows arm64`,
		`build_linux amd64`,
		`build_linux arm64`,
		`grove-release" archive`,
		`-X github.com/egoist/mygo.packageName=Grove`,
		`-X grove/internal/buildinfo.UpdateFeedBaseURL=${UPDATE_FEED_BASE_URL}`,
		`-X grove/internal/buildinfo.ReleasePageURL=${UPDATE_RELEASE_PAGE_URL}`,
	} {
		if !strings.Contains(releaseScript, needle) {
			t.Errorf("scripts/package-release.sh missing %q", needle)
		}
	}
	for _, forbidden := range []string{`--private-key`, `KEY_TMP_FILE`, `SIGN_UPDATES`} {
		if strings.Contains(releaseScript, forbidden) {
			t.Errorf("scripts/package-release.sh must not contain signing logic %q", forbidden)
		}
	}

	for _, needle := range []string{
		`for target in darwin-arm64 darwin-amd64 windows-amd64 windows-arm64`,
		`for target in linux-amd64 linux-arm64`,
		`--target "android-arm64"`,
		`--expected-cert-sha256 "$GROVE_ANDROID_CERT_SHA256"`,
		`unset GROVE_UPDATE_PRIVATE_KEY GROVE_UPDATE_PRIVATE_KEY_FILE`,
		`--private-key-file "$KEY_FILE"`,
	} {
		if !strings.Contains(signScript, needle) {
			t.Errorf("scripts/sign-release.sh missing %q", needle)
		}
	}
	for _, forbidden := range []string{`npm `, `npx `, `package-vscode`, `--private-key `} {
		if strings.Contains(signScript, forbidden) {
			t.Errorf("scripts/sign-release.sh must not contain %q", forbidden)
		}
	}

	// Verify Makefile ldflags, version defaults, ReleasePageURL, and Linux host GUI restriction (Findings J, L).
	makefileBytes, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	makefile := string(makefileBytes)
	for _, needle := range []string{
		"VERSION ?= " + buildinfo.Version,
		"BUILD_NUMBER ?= " + buildinfo.BuildNumber,
		`-X github.com/egoist/mygo.packageName=Grove`,
		`-X grove/internal/buildinfo.UpdateFeedBaseURL=`,
		`-X grove/internal/buildinfo.ReleasePageURL=`,
		`sign-release:`,
	} {
		if !strings.Contains(makefile, needle) {
			t.Errorf("Makefile missing %q", needle)
		}
	}

	// Exercise real `make -n` to verify Finding J (ReleasePageURL) & Finding L (no mygo_updates on Linux host GUI).
	if makeBin, err := exec.LookPath("make"); err == nil {
		runMakeDry := func(args ...string) string {
			cmd := exec.Command(makeBin, append([]string{"-C", root, "-n"}, args...)...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("make -n %v failed: %v\n%s", args, err, string(out))
			}
			return string(out)
		}
		linuxBuild := runMakeDry("build", "HOST_OS=linux", "HOST_ARCH=amd64", "UPDATE_PUBLIC_KEY=testpub", "UPDATE_RELEASE_PAGE_URL=https://staging.example.com/releases/")
		if strings.Contains(linuxBuild, "mygo_updates") || strings.Contains(linuxBuild, "packageUpdateFeed") || strings.Contains(linuxBuild, "packageUpdateKey") {
			t.Fatalf("Linux host GUI build must NOT inject mygo_updates or packageUpdate* ldflags:\n%s", linuxBuild)
		}
		if !strings.Contains(linuxBuild, "-X grove/internal/buildinfo.ReleasePageURL=https://staging.example.com/releases") {
			t.Fatalf("build missing injected ReleasePageURL:\n%s", linuxBuild)
		}

		darwinBuild := runMakeDry("build", "HOST_OS=darwin", "HOST_ARCH=arm64", "UPDATE_PUBLIC_KEY=testpub")
		if !strings.Contains(darwinBuild, "mygo_updates") || !strings.Contains(darwinBuild, "packageUpdateTarget=darwin-arm64") {
			t.Fatalf("Darwin host GUI build missing mygo_updates injection:\n%s", darwinBuild)
		}

		winCrossFromLinux := runMakeDry("build-windows", "HOST_OS=linux", "HOST_ARCH=amd64", "UPDATE_PUBLIC_KEY=testpub")
		if !strings.Contains(winCrossFromLinux, "mygo_updates") || !strings.Contains(winCrossFromLinux, "packageUpdateTarget=windows-amd64") {
			t.Fatalf("Windows cross-build from Linux missing mygo_updates injection:\n%s", winCrossFromLinux)
		}
	}

	// Verify package-vscode.sh injects Version & BuildNumber into bundled grove sidecar.
	vscodeBytes, err := os.ReadFile(filepath.Join(root, "scripts", "package-vscode.sh"))
	if err != nil {
		t.Fatal(err)
	}
	vscode := string(vscodeBytes)
	for _, needle := range []string{
		`-X grove/internal/buildinfo.Version=${VERSION}`,
		`-X grove/internal/buildinfo.BuildNumber=${BUILD_NUMBER}`,
	} {
		if !strings.Contains(vscode, needle) {
			t.Errorf("scripts/package-vscode.sh missing %q", needle)
		}
	}
}

func TestDeltaLimitAndDiscardOversized(t *testing.T) {
	_, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	releaseRoot := filepath.Join(tmp, "releases")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(releaseRoot)))
	defer srv.Close()
	client := tlsUpdaterClient(srv)

	// Chain 4 prior versions (0.5.0..0.8.0) -> 0.9.0 with --deltas=3 must cap at 3 deltas & 2 Previous.
	sharedGit := makeFakeBinary(96<<10, 5)
	baseBin := makeFakeBinary(96<<10, 6)
	versions := []string{"0.5.0", "0.6.0", "0.7.0", "0.8.0", "0.9.0"}
	var prevManifest string
	for idx, ver := range versions {
		appDir := filepath.Join(tmp, "app-"+ver)
		bin := append([]byte(nil), baseBin...)
		copy(bin[512+idx*32:], []byte("version-"+ver))
		writeTestFile(t, filepath.Join(appDir, "grove-gui.exe"), bin, 0o755)
		writeTestFile(t, filepath.Join(appDir, "git", "git.exe"), sharedGit, 0o755)

		outDir := filepath.Join(releaseRoot, "rel-"+ver)
		var stdout, stderr bytes.Buffer
		opts := packageOptions{
			Target:           "windows-amd64",
			Version:          ver,
			Input:            appDir,
			OutDir:           outDir,
			BaseURL:          srv.URL + "/rel-" + ver,
			PrevManifestFile: prevManifest,
			Changelog:        "",
			ChangelogSet:     true,
			PrivateKeyFile:   keyFile,
			Deltas:           3,
			httpClient:       client,
		}
		if err := executePackage(opts, &stdout, &stderr); err != nil {
			t.Fatalf("package %s: %v (stderr: %s)", ver, err, stderr.String())
		}
		prevManifest = filepath.Join(outDir, "update-windows-amd64.json")
	}

	raw, err := os.ReadFile(prevManifest)
	if err != nil {
		t.Fatal(err)
	}
	var m updater.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Deltas) != 3 {
		t.Fatalf("0.9.0 deltas len = %d, want 3 (%+v)", len(m.Deltas), m.Deltas)
	}
	if m.Deltas[0].From != "0.8.0" || m.Deltas[1].From != "0.7.0" || m.Deltas[2].From != "0.6.0" {
		t.Fatalf("unexpected delta bases: %+v", m.Deltas)
	}
	if len(m.Previous) != 2 || m.Previous[0].Version != "0.8.0" || m.Previous[1].Version != "0.7.0" {
		t.Fatalf("unexpected Previous: %+v", m.Previous)
	}

	// Oversized delta test: tiny completely different file where delta overhead >= full tar.gz size.
	tinyV1 := filepath.Join(tmp, "tiny1")
	tinyV2 := filepath.Join(tmp, "tiny2")
	writeTestFile(t, filepath.Join(tinyV1, "a.bin"), makeFakeBinary(256, 1), 0o644)
	writeTestFile(t, filepath.Join(tinyV2, "b.bin"), makeFakeBinary(256, 2), 0o644)
	outTiny1 := filepath.Join(releaseRoot, "out-tiny1")
	outTiny2 := filepath.Join(releaseRoot, "out-tiny2")
	var stdout, stderr bytes.Buffer
	if err := executePackage(packageOptions{
		Target:         "windows-amd64",
		Version:        "1.0.0",
		Input:          tinyV1,
		OutDir:         outTiny1,
		BaseURL:        srv.URL + "/out-tiny1",
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if err := executePackage(packageOptions{
		Target:           "windows-amd64",
		Version:          "1.1.0",
		Input:            tinyV2,
		OutDir:           outTiny2,
		BaseURL:          srv.URL + "/out-tiny2",
		PrevManifestFile: filepath.Join(outTiny1, "update-windows-amd64.json"),
		Changelog:        "",
		ChangelogSet:     true,
		PrivateKeyFile:   keyFile,
		Deltas:           defaultDeltas,
		httpClient:       client,
	}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outTiny2, "grove-update-v1.0.0-to-v1.1.0-windows-amd64.delta")); !os.IsNotExist(err) {
		t.Fatalf("expected oversized delta file to be discarded, stat err=%v", err)
	}
}

func TestArchiveSubcommandAndPrebuiltDesktopSigning(t *testing.T) {
	// Ensure `archive` works with zero signing secrets in environment.
	t.Setenv("GROVE_UPDATE_PRIVATE_KEY", "")
	t.Setenv("GROVE_UPDATE_PRIVATE_KEY_FILE", "")

	_, privB64, pub, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	// Build v0.7.0 and v0.8.0 macOS app fixtures.
	appV7 := filepath.Join(tmp, "v7", "Grove.app")
	binV7 := makeFakeBinary(128<<10, 71)
	gitBin := makeFakeBinary(64<<10, 72)
	writeTestFile(t, filepath.Join(appV7, "Contents", "MacOS", "Grove"), binV7, 0o755)
	writeTestFile(t, filepath.Join(appV7, "Contents", "Resources", "git"), gitBin, 0o755)

	appV8 := filepath.Join(tmp, "v8", "Grove.app")
	binV8 := append([]byte(nil), binV7...)
	copy(binV8[2048:], []byte("PREBUILT-ARCHIVE-DELTA-V8"))
	writeTestFile(t, filepath.Join(appV8, "Contents", "MacOS", "Grove"), binV8, 0o755)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Resources", "git"), gitBin, 0o755)

	releaseRoot := filepath.Join(tmp, "releases")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(releaseRoot)))
	defer srv.Close()
	client := tlsUpdaterClient(srv)

	// Step 1 (build phase): create unsigned v0.7.0 and v0.8.0 archives without any private key.
	outV7 := filepath.Join(releaseRoot, "v0.7.0")
	outV8 := filepath.Join(releaseRoot, "v0.8.0")
	var stdout, stderr bytes.Buffer
	for _, item := range []struct {
		ver, in, out string
	}{
		{"0.7.0", appV7, outV7},
		{"0.8.0", appV8, outV8},
	} {
		stdout.Reset()
		stderr.Reset()
		if err := run([]string{
			"archive",
			"--target", "darwin-arm64",
			"--version", item.ver,
			"--input", item.in,
			"--out-dir", item.out,
		}, &stdout, &stderr); err != nil {
			t.Fatalf("archive v%s failed: %v (stderr: %s)", item.ver, err, stderr.String())
		}
	}

	archV7 := filepath.Join(outV7, "grove-update-v0.7.0-darwin-arm64.tar.gz")
	archV8 := filepath.Join(outV8, "grove-update-v0.8.0-darwin-arm64.tar.gz")
	v8Before, err := os.ReadFile(archV8)
	if err != nil {
		t.Fatal(err)
	}

	// Step 2 (isolated signing phase): sign prebuilt archives in-place and generate deltas.
	stdout.Reset()
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.7.0",
		Input:          archV7,
		OutDir:         outV7,
		BaseURL:        srv.URL + "/v0.7.0",
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("sign prebuilt v0.7.0 failed: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:           "darwin-arm64",
		Version:          "0.8.0",
		Input:            archV8,
		OutDir:           outV8,
		BaseURL:          srv.URL + "/v0.8.0",
		PrevManifestFile: filepath.Join(outV7, "update-darwin-arm64.json"),
		Changelog:        "",
		ChangelogSet:     true,
		PrivateKeyFile:   keyFile,
		Deltas:           defaultDeltas,
		httpClient:       client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("sign prebuilt v0.8.0 failed: %v (stderr: %s)", err, stderr.String())
	}

	// Archive bytes must remain untouched when signed in-place.
	v8After, err := os.ReadFile(archV8)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v8Before, v8After) {
		t.Fatal("in-place prebuilt archive bytes changed during signing")
	}

	manifestRaw, err := os.ReadFile(filepath.Join(outV8, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	sigRaw, err := os.ReadFile(filepath.Join(outV8, "update-darwin-arm64.json.sig"))
	if err != nil {
		t.Fatal(err)
	}
	if err := updater.VerifyManifestBytes(pub, buildinfo.AppIdentifier, "darwin-arm64", manifestRaw, string(sigRaw)); err != nil {
		t.Fatalf("manifest sig verify failed: %v", err)
	}
	var m updater.Manifest
	if err := json.Unmarshal(manifestRaw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Deltas) != 1 || m.Deltas[0].From != "0.7.0" {
		t.Fatalf("expected 1 delta from prebuilt archive, got %+v", m.Deltas)
	}
	deltaPath := filepath.Join(outV8, "grove-update-v0.7.0-to-v0.8.0-darwin-arm64.delta")
	df, err := os.Open(deltaPath)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := df.Stat()
	recon := filepath.Join(tmp, "reconstructed", "Grove.app")
	if err := os.MkdirAll(filepath.Dir(recon), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := applyDelta(df, info.Size(), "0.7.0", "0.8.0", appV7, recon); err != nil {
		df.Close()
		t.Fatalf("applyDelta from prebuilt archive failed: %v", err)
	}
	df.Close()
	assertDirsIdentical(t, appV8, recon)
}

func TestScriptPrivateKeyIsolationAndSignReleaseEndToEnd(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	pubB64, privB64, pub, _ := testKeypair(t)
	otherPubB64, _, _, _ := testKeypair(t)
	sentinelKeyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	// Helper to run a shell script with controlled environment (stripping any ambient key vars first).
	cleanEnv := func(extra ...string) []string {
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "GROVE_UPDATE_PRIVATE_KEY=") ||
				strings.HasPrefix(kv, "GROVE_UPDATE_PRIVATE_KEY_FILE=") ||
				strings.HasPrefix(kv, "GROVE_ANDROID_CERT_SHA256=") {
				continue
			}
			env = append(env, kv)
		}
		return append(env, extra...)
	}

	// 1. Finding D: scripts/package-release.sh MUST refuse immediately if either private key var is set.
	for _, tc := range []struct {
		name  string
		extra string
	}{
		{"raw-env-key", "GROVE_UPDATE_PRIVATE_KEY=SENTINEL-DO-NOT-READ"},
		{"key-file-env", "GROVE_UPDATE_PRIVATE_KEY_FILE=" + sentinelKeyFile},
	} {
		t.Run("package-release-refuses-"+tc.name, func(t *testing.T) {
			outDir := filepath.Join(tmp, "refused-release-"+tc.name)
			cmd := exec.Command("sh", filepath.Join(root, "scripts", "package-release.sh"))
			cmd.Dir = root
			cmd.Env = cleanEnv(tc.extra, "VERSION=9.9.9", "OUT_DIR="+outDir)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("package-release.sh unexpectedly succeeded with %s:\n%s", tc.name, string(out))
			}
			if !strings.Contains(string(out), "refuses to run") {
				t.Fatalf("expected clear refusal message, got:\n%s", string(out))
			}
			if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
				t.Fatalf("refused package-release.sh must not create OUT_DIR")
			}
		})
	}

	// 2. Finding D: direct scripts/package-vscode.sh entry point MUST refuse immediately with sentinel key.
	for _, tc := range []struct {
		name  string
		extra string
	}{
		{"raw-env-key", "GROVE_UPDATE_PRIVATE_KEY=SENTINEL-DO-NOT-READ"},
		{"key-file-env", "GROVE_UPDATE_PRIVATE_KEY_FILE=" + sentinelKeyFile},
	} {
		t.Run("package-vscode-refuses-"+tc.name, func(t *testing.T) {
			outDir := filepath.Join(tmp, "refused-vscode-"+tc.name)
			cmd := exec.Command("bash", filepath.Join(root, "scripts", "package-vscode.sh"), "darwin-arm64")
			cmd.Dir = root
			cmd.Env = cleanEnv(tc.extra, "VERSION=9.9.9", "OUT_DIR="+outDir)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("package-vscode.sh unexpectedly succeeded with %s:\n%s", tc.name, string(out))
			}
			if !strings.Contains(string(out), "refuses to run") {
				t.Fatalf("expected clear refusal message, got:\n%s", string(out))
			}
			if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
				t.Fatalf("refused package-vscode.sh must not create OUT_DIR")
			}
		})
	}

	// 3. Finding D: scripts/sign-release.sh end-to-end on a staged fixture with --private-key-file.
	releaseDir := filepath.Join(tmp, "release-v0.8.0")
	macApp := filepath.Join(tmp, "Grove.app")
	writeTestFile(t, filepath.Join(macApp, "Contents", "MacOS", "Grove"), makeFakeBinary(4096, 1), 0o755)
	writeTestFile(t, filepath.Join(macApp, "Contents", "Info.plist"), []byte("<plist>0.8.0</plist>"), 0o644)
	winDir := filepath.Join(tmp, "win-app")
	writeTestFile(t, filepath.Join(winDir, "grove-gui.exe"), makeFakeBinary(4096, 2), 0o755)

	var stdout, stderr bytes.Buffer
	for _, target := range []string{"darwin-arm64", "darwin-amd64"} {
		if err := run([]string{"archive", "--target", target, "--version", "0.8.0", "--input", macApp, "--out-dir", releaseDir}, &stdout, &stderr); err != nil {
			t.Fatalf("archive %s: %v", target, err)
		}
	}
	for _, target := range []string{"windows-amd64", "windows-arm64"} {
		if err := run([]string{"archive", "--target", target, "--version", "0.8.0", "--input", winDir, "--out-dir", releaseDir}, &stdout, &stderr); err != nil {
			t.Fatalf("archive %s: %v", target, err)
		}
	}
	for _, target := range []string{"linux-amd64", "linux-arm64"} {
		makeLinuxCLIArchive(t, filepath.Join(releaseDir, "grove-cli-v0.8.0-"+target+".tar.gz"), true)
	}

	// Include a real signed Android APK when SDK tools are available on host.
	var androidAPKPath, androidCert string
	hasAndroidTools := false
	if _, err1 := findAndroidBuildTool("aapt2"); err1 == nil {
		if _, err2 := findAndroidBuildTool("apksigner"); err2 == nil {
			if _, err3 := exec.LookPath("keytool"); err3 == nil && findAndroidPlatformJar() != "" {
				androidAPKPath, androidCert = buildRealSignedAPK(t, filepath.Join(tmp, "Grove-v0.8.0-android-arm64.apk"), buildinfo.AndroidIdentifier, "0.8.0", "arm64-v8a")
				hasAndroidTools = true
			}
		}
	}

	// Mismatched UPDATE_PUBLIC_KEY must fail closed before signing any manifests.
	isolatedTmp := filepath.Join(tmp, "sign-tmp")
	if err := os.MkdirAll(isolatedTmp, 0o700); err != nil {
		t.Fatal(err)
	}
	mismatchCmd := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
		"--private-key-file", sentinelKeyFile,
		"--out-dir", releaseDir,
		"--version", "0.8.0",
	)
	mismatchCmd.Dir = root
	mismatchCmd.Env = cleanEnv(
		"TMPDIR="+isolatedTmp,
		"UPDATE_PUBLIC_KEY="+otherPubB64,
		"UPDATE_PREV_FEED_BASE_URL=",
		"CHANGELOG_PATH=",
	)
	if out, err := mismatchCmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "does not match") {
		t.Fatalf("expected public key mismatch error, err=%v out:\n%s", err, string(out))
	}

	// Now run sign-release.sh with matching UPDATE_PUBLIC_KEY and --private-key-file.
	signArgs := []string{
		filepath.Join(root, "scripts", "sign-release.sh"),
		"--private-key-file", sentinelKeyFile,
		"--out-dir", releaseDir,
		"--version", "0.8.0",
	}
	if hasAndroidTools {
		signArgs = append(signArgs, "--android-apk", androidAPKPath, "--expected-cert-sha256", androidCert)
	}
	signCmd := exec.Command("sh", signArgs...)
	signCmd.Dir = root
	signCmd.Env = cleanEnv(
		"TMPDIR="+isolatedTmp,
		"UPDATE_PUBLIC_KEY="+pubB64,
		"UPDATE_RELEASE_BASE_URL=https://example.com/releases/download/v0.8.0",
		"UPDATE_PREV_FEED_BASE_URL=",
		"CHANGELOG_PATH=",
	)
	if out, err := signCmd.CombinedOutput(); err != nil {
		t.Fatalf("sign-release.sh failed: %v\n%s", err, string(out))
	}

	// Verify isolatedTmp is clean after exit (no lingering temp key or stage dir).
	tmpEntries, err := os.ReadDir(isolatedTmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(tmpEntries) != 0 {
		t.Fatalf("sign-release.sh left files in TMPDIR: %v", tmpEntries)
	}

	// Verify all signed manifests + detached .sig files + SHA256SUMS.txt.
	expectedTargets := []string{"darwin-arm64", "darwin-amd64", "windows-amd64", "windows-arm64", "linux-amd64", "linux-arm64"}
	if hasAndroidTools {
		expectedTargets = append(expectedTargets, "android-arm64")
	}
	for _, target := range expectedTargets {
		appID := buildinfo.AppIdentifier
		if target == "android-arm64" {
			appID = buildinfo.AndroidIdentifier
		}
		mRaw, err := os.ReadFile(filepath.Join(releaseDir, updater.ManifestName(target)))
		if err != nil {
			t.Fatalf("missing manifest for %s: %v", target, err)
		}
		sRaw, err := os.ReadFile(filepath.Join(releaseDir, updater.ManifestSignatureName(target)))
		if err != nil {
			t.Fatalf("missing .sig for %s: %v", target, err)
		}
		if err := updater.VerifyManifestBytes(pub, appID, target, mRaw, string(sRaw)); err != nil {
			t.Fatalf("manifest sig verify %s failed: %v", target, err)
		}
	}
	sumsBytes, err := os.ReadFile(filepath.Join(releaseDir, "SHA256SUMS.txt"))
	if err != nil {
		t.Fatalf("missing SHA256SUMS.txt: %v", err)
	}
	if !strings.Contains(string(sumsBytes), "update-darwin-arm64.json.sig") || !strings.Contains(string(sumsBytes), "update-linux-amd64.json.sig") {
		t.Fatalf("SHA256SUMS.txt missing signed manifest entries:\n%s", string(sumsBytes))
	}
}

// TestGoldenMyGoWireCompatibility is an independent, pinned wire-format test
// verifying exact byte statements, deterministic Ed25519 signatures, and raw
// "mygo delta 1\n" + DEFLATE-bsdiff wire layout WITHOUT using decoder_test.go.
func TestGoldenMyGoWireCompatibility(t *testing.T) {
	// 1. Fixed Ed25519 key from deterministic seed -> pinned public key & deterministic signatures.
	seed := bytes.Repeat([]byte{0x42}, ed25519.SeedSize)
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)

	const wantPubB64 = "IVL40Zt5HSRFMkLhXy6rbLfP+ntqXtMAl5YOBpiB2xI="
	if got := base64.StdEncoding.EncodeToString(pub); got != wantPubB64 {
		t.Fatalf("deterministic pubkey = %q, want %q", got, wantPubB64)
	}

	// 2. Fixed deterministic old & new app trees.
	tmp := t.TempDir()
	oldDir := filepath.Join(tmp, "old")
	newDir := filepath.Join(tmp, "new")

	oldBin := makeFakeBinary(32<<10, 9)
	newBin := append([]byte(nil), oldBin...)
	copy(newBin[4096:], []byte("MYGO-GOLDEN-WIRE-PATCH-0.8.0"))
	unchanged := makeFakeBinary(8<<10, 17)
	added := []byte("golden added file\n")

	writeTestFile(t, filepath.Join(oldDir, "Contents", "MacOS", "Grove"), oldBin, 0o755)
	writeTestFile(t, filepath.Join(oldDir, "Contents", "Resources", "unchanged.bin"), unchanged, 0o644)
	writeTestFile(t, filepath.Join(oldDir, "Contents", "CodeResources"), []byte("old-ticket"), 0o644)

	writeTestFile(t, filepath.Join(newDir, "Contents", "MacOS", "Grove"), newBin, 0o755)
	writeTestFile(t, filepath.Join(newDir, "Contents", "Resources", "unchanged.bin"), unchanged, 0o644)
	writeTestFile(t, filepath.Join(newDir, "Contents", "Resources", "added.txt"), added, 0o644)
	writeTestFile(t, filepath.Join(newDir, "Contents", "CodeResources"), []byte("new-ticket"), 0o644)
	if err := os.Symlink("added.txt", filepath.Join(newDir, "Contents", "Resources", "latest.txt")); err != nil {
		t.Fatal(err)
	}

	var deltaBuf bytes.Buffer
	if err := writeDelta(&deltaBuf, "0.7.0", "0.8.0", oldDir, newDir, nil); err != nil {
		t.Fatalf("writeDelta failed: %v", err)
	}
	deltaBytes := deltaBuf.Bytes()

	// 3. Independent raw wire parse of "mygo delta 1\n" (no decoder_test.go helpers!).
	const magic = "mygo delta 1\n"
	if !bytes.HasPrefix(deltaBytes, []byte(magic)) {
		t.Fatalf("delta missing exact magic %q", magic)
	}
	indexLen, varintLen := binary.Uvarint(deltaBytes[len(magic):])
	if varintLen <= 0 {
		t.Fatal("invalid index length uvarint")
	}
	indexStart := len(magic) + varintLen
	indexEnd := indexStart + int(indexLen)
	if indexEnd > len(deltaBytes) {
		t.Fatalf("index end %d exceeds delta length %d", indexEnd, len(deltaBytes))
	}

	indexJSON, err := io.ReadAll(flate.NewReader(bytes.NewReader(deltaBytes[indexStart:indexEnd])))
	if err != nil {
		t.Fatalf("inflate delta index: %v", err)
	}

	// Parse index into untyped map to verify exact MyGo JSON wire keys and omitzero behavior.
	var rawIndex map[string]any
	if err := json.Unmarshal(indexJSON, &rawIndex); err != nil {
		t.Fatalf("unmarshal raw index JSON: %v", err)
	}
	if rawIndex["from"] != "0.7.0" || rawIndex["version"] != "0.8.0" {
		t.Fatalf("unexpected header fields: from=%v version=%v", rawIndex["from"], rawIndex["version"])
	}
	rawEntries, ok := rawIndex["entries"].([]any)
	if !ok || len(rawEntries) == 0 {
		t.Fatalf("missing entries array in delta index: %s", string(indexJSON))
	}

	offset := indexEnd
	seen := map[string]map[string]any{}
	var patchStream, addedStream []byte
	for _, item := range rawEntries {
		entry := item.(map[string]any)
		p := entry["path"].(string)
		seen[p] = entry
		if dataVal, hasData := entry["data"]; hasData {
			n := int(dataVal.(float64))
			if offset+n > len(deltaBytes) {
				t.Fatalf("entry %s data overflows delta stream", p)
			}
			slice := deltaBytes[offset : offset+n]
			offset += n
			if p == "Contents/MacOS/Grove" {
				patchStream = slice
			}
			if p == "Contents/Resources/added.txt" {
				addedStream = slice
			}
		}
	}
	if offset != len(deltaBytes) {
		t.Fatalf("delta stream trailing bytes: consumed %d of %d", offset, len(deltaBytes))
	}

	// Verify zero-byte unchanged copy entry (must have `from`, must OMIT `data`).
	unchangedEntry := seen["Contents/Resources/unchanged.bin"]
	if unchangedEntry["from"] != "Contents/Resources/unchanged.bin" {
		t.Fatalf("unchanged entry missing from: %v", unchangedEntry)
	}
	if _, hasData := unchangedEntry["data"]; hasData {
		t.Fatalf("unchanged entry must omit zero data field: %v", unchangedEntry)
	}

	// Verify CodeResources never sets `from` (must be whole-file deflated).
	crEntry := seen["Contents/CodeResources"]
	if _, hasFrom := crEntry["from"]; hasFrom {
		t.Fatalf("Contents/CodeResources must omit from: %v", crEntry)
	}
	if _, hasData := crEntry["data"]; !hasData {
		t.Fatalf("Contents/CodeResources must include data: %v", crEntry)
	}

	// Verify symlink entry uses `link` and omits `dir`/`size`/`data`/`from`.
	linkEntry := seen["Contents/Resources/latest.txt"]
	if linkEntry["link"] != "added.txt" {
		t.Fatalf("symlink entry = %v, want link=added.txt", linkEntry)
	}
	for _, forbidden := range []string{"dir", "size", "data", "from"} {
		if _, exists := linkEntry[forbidden]; exists {
			t.Fatalf("symlink entry must omit %q: %v", forbidden, linkEntry)
		}
	}

	// Independently decode raw-flate whole-file entry for added.txt.
	gotAdded, err := io.ReadAll(flate.NewReader(bytes.NewReader(addedStream)))
	if err != nil {
		t.Fatalf("inflate added.txt: %v", err)
	}
	if !bytes.Equal(gotAdded, added) {
		t.Fatalf("added.txt = %q, want %q", gotAdded, added)
	}

	// Independently decode 3-stream DEFLATE-bsdiff wire format (blocks, ctrlLen, diffLen)
	// and reconstruct newBin directly without decoder_test.go!
	if len(patchStream) == 0 {
		t.Fatal("missing bsdiff patch stream for Contents/MacOS/Grove")
	}
	pos := 0
	readUV := func(b []byte) uint64 {
		v, n := binary.Uvarint(b[pos:])
		if n <= 0 {
			t.Fatalf("invalid uvarint at offset %d", pos)
		}
		pos += n
		return v
	}
	blocks := readUV(patchStream)
	ctrlLen := int(readUV(patchStream))
	diffLen := int(readUV(patchStream))
	if blocks == 0 || pos+ctrlLen+diffLen > len(patchStream) {
		t.Fatalf("invalid bsdiff 3-stream header: blocks=%d ctrlLen=%d diffLen=%d total=%d", blocks, ctrlLen, diffLen, len(patchStream))
	}
	ctrlReader := bufio.NewReader(flate.NewReader(bytes.NewReader(patchStream[pos : pos+ctrlLen])))
	diffReader := flate.NewReader(bytes.NewReader(patchStream[pos+ctrlLen : pos+ctrlLen+diffLen]))
	extraReader := flate.NewReader(bytes.NewReader(patchStream[pos+ctrlLen+diffLen:]))

	var rebuilt bytes.Buffer
	oldPos := 0
	for range blocks {
		dLen, err := binary.ReadUvarint(ctrlReader)
		if err != nil {
			t.Fatalf("read ctrl diffLen: %v", err)
		}
		eLen, err := binary.ReadUvarint(ctrlReader)
		if err != nil {
			t.Fatalf("read ctrl extraLen: %v", err)
		}
		seek, err := binary.ReadVarint(ctrlReader)
		if err != nil {
			t.Fatalf("read ctrl seek: %v", err)
		}
		if dLen > 0 {
			diffChunk := make([]byte, dLen)
			if _, err := io.ReadFull(diffReader, diffChunk); err != nil {
				t.Fatalf("read diff chunk: %v", err)
			}
			for i := range int(dLen) {
				var ob byte
				if oldPos+i >= 0 && oldPos+i < len(oldBin) {
					ob = oldBin[oldPos+i]
				}
				rebuilt.WriteByte(diffChunk[i] + ob)
			}
			oldPos += int(dLen)
		}
		if eLen > 0 {
			if _, err := io.CopyN(&rebuilt, extraReader, int64(eLen)); err != nil {
				t.Fatalf("read extra chunk: %v", err)
			}
		}
		oldPos += int(seek)
	}
	if !bytes.Equal(rebuilt.Bytes(), newBin) {
		t.Fatalf("independent bsdiff reconstruction mismatch: got %d bytes, want %d", rebuilt.Len(), len(newBin))
	}

	// 4. Verify exact MyGo File Statement & Grove Manifest Statement bytes + Ed25519 verification.
	deltaSum := sha256.Sum256(deltaBytes)
	deltaFile := updater.File{
		App:     "com.grove.gitcontrol",
		Kind:    "delta",
		Target:  "darwin-arm64",
		Version: "0.8.0",
		From:    "0.7.0",
	}
	wantDeltaStmt := fmt.Sprintf("mygo-update-file-2\napp com.grove.gitcontrol\nkind delta\ntarget darwin-arm64\nversion 0.8.0\nfrom 0.7.0\nsha256 %x\n", deltaSum)
	if gotStmt := string(deltaFile.Statement(deltaSum[:])); gotStmt != wantDeltaStmt {
		t.Fatalf("delta statement mismatch:\ngot:  %q\nwant: %q", gotStmt, wantDeltaStmt)
	}
	deltaSig2 := updater.SignFile(priv, deltaFile, deltaSum[:])
	rawSig2, err := base64.StdEncoding.DecodeString(deltaSig2)
	if err != nil || !ed25519.Verify(pub, []byte(wantDeltaStmt), rawSig2) {
		t.Fatalf("independent ed25519.Verify failed for mygo-update-file-2 statement")
	}

	fixedManifest := updater.Manifest{
		Version:    "0.8.0",
		Date:       "2026-01-02T03:04:05Z",
		URL:        "https://example.com/releases/download/v0.8.0/grove-update-v0.8.0-darwin-arm64.tar.gz",
		Size:       12345,
		Signature:  updater.Sign(priv, deltaSum[:]),
		Signature2: deltaSig2,
	}
	manifestBytes, err := marshalUpdateManifest(fixedManifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestBytes = append(manifestBytes, '\n')
	manifestSum := sha256.Sum256(manifestBytes)
	wantManifestStmt := fmt.Sprintf("grove-update-manifest-1\napp com.grove.gitcontrol\ntarget darwin-arm64\nsha256 %x\n", manifestSum)
	if gotStmt := string(updater.ManifestStatement("com.grove.gitcontrol", "darwin-arm64", manifestSum[:])); gotStmt != wantManifestStmt {
		t.Fatalf("manifest statement mismatch:\ngot:  %q\nwant: %q", gotStmt, wantManifestStmt)
	}
	manifestSig := updater.SignManifestBytes(priv, "com.grove.gitcontrol", "darwin-arm64", manifestBytes)
	rawManifestSig, err := base64.StdEncoding.DecodeString(manifestSig)
	if err != nil || !ed25519.Verify(pub, []byte(wantManifestStmt), rawManifestSig) {
		t.Fatalf("independent ed25519.Verify failed for grove-update-manifest-1 statement")
	}

	// 5. Pinned golden digests & deterministic signatures (catches any accidental wire drift).
	const (
		wantIndexSHA256 = "309780602c2cf001eb1775dbf4d7c16b719ca3c8525ccb95414dc4a88a84d233"
		wantPatchSHA256 = "8ba7c8230ab99a6c23fd952d317c21c089dd93dcf4b45c09473eaf82d22898ed"
		wantDeltaSHA256 = "a4cf7f6d786adfe38c0480d8b2bb3245ba013461c4b2f141a4df52119d5813bb"
		wantDeltaSig2   = "ZqrQQif/wPNIGWXNNiwfbHfQTAs5T0bF2ydkYYgz1cLaRRH5M8kInpqJi1oA381hMLJM5uxo29eCH+nndaOkBA=="
		wantManifestSig = "L+sMaYKQBXBOuYC246KgElLmJr00B0VfowpyXsyKknIIXjU1lFQ191lRBx3n86trSJKL4f7//fwflQiK8uJoAA=="
	)
	indexSum := sha256.Sum256(indexJSON)
	patchSum := sha256.Sum256(patchStream)
	if got := hex.EncodeToString(indexSum[:]); got != wantIndexSHA256 {
		t.Fatalf("delta index JSON SHA-256 = %s, want %s\nindexJSON: %s", got, wantIndexSHA256, string(indexJSON))
	}
	if got := hex.EncodeToString(patchSum[:]); got != wantPatchSHA256 {
		t.Fatalf("bsdiff patch SHA-256 = %s, want %s", got, wantPatchSHA256)
	}
	if got := hex.EncodeToString(deltaSum[:]); got != wantDeltaSHA256 {
		t.Fatalf("full delta stream SHA-256 = %s, want %s", got, wantDeltaSHA256)
	}
	if deltaSig2 != wantDeltaSig2 {
		t.Fatalf("delta Signature2 = %q, want %q", deltaSig2, wantDeltaSig2)
	}
	if manifestSig != wantManifestSig {
		t.Fatalf("manifest detached .sig = %q, want %q", manifestSig, wantManifestSig)
	}
}
