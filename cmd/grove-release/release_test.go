package main

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	keyFile := filepath.Join(t.TempDir(), "update.key")
	if err := os.WriteFile(keyFile, []byte(privStr+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"pubkey", "--private-key-file", keyFile}, &stdout, &stderr); err != nil {
		t.Fatalf("pubkey failed: %v", err)
	}
	if got := strings.TrimSpace(stdout.String()); got != pubStr {
		t.Fatalf("pubkey = %q, want %q", got, pubStr)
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

	// Also verify repo root CHANGELOG.md parses cleanly for current 0.7.0.
	rootMD, err := os.ReadFile(filepath.Join("..", "..", "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read repo CHANGELOG.md: %v", err)
	}
	v070Notes, v070Hist := parseChangelog(string(rootMD), "0.7.0")
	if v070Notes == "" {
		t.Fatal("repo CHANGELOG.md missing ## 0.7.0 section")
	}
	if len(v070Hist) == 0 {
		t.Fatal("repo CHANGELOG.md should have earlier versions before 0.7.0")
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

	// Serve release files over a loopback httptest server.
	releaseRoot := filepath.Join(tmp, "releases")
	srv := httptest.NewServer(http.FileServer(http.Dir(releaseRoot)))
	defer srv.Close()

	// Package v0.7.0 with non-existent prev-manifest -> skips deltas gracefully.
	outV7 := filepath.Join(releaseRoot, "v0.7.0")
	var stdout, stderr bytes.Buffer
	err := run([]string{
		"package",
		"--target", "darwin-arm64",
		"--version", "0.7.0",
		"--input", appV7,
		"--out-dir", outV7,
		"--base-url", srv.URL + "/v0.7.0",
		"--prev-manifest", srv.URL + "/latest/update-darwin-arm64.json",
		"--changelog", changelogPath,
		"--private-key", privB64,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("package v0.7.0 failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "skipping deltas") {
		t.Fatalf("expected graceful delta skip log, got: %s", stderr.String())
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
	err = run([]string{
		"package",
		"--target", "darwin-arm64",
		"--version", "0.8.0",
		"--input", appV8,
		"--out-dir", outV8,
		"--base-url", srv.URL + "/v0.8.0",
		"--prev-manifest", srv.URL + "/v0.7.0/update-darwin-arm64.json",
		"--changelog", changelogPath,
		"--private-key", privB64,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("package v0.8.0 failed: %v\nstderr: %s", err, stderr.String())
	}

	// Parse update-darwin-arm64.json and verify signatures & metadata.
	manifestRaw, err := os.ReadFile(filepath.Join(outV8, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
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
	tmp := t.TempDir()

	winV7 := filepath.Join(tmp, "win7")
	binV7 := makeFakeBinary(160<<10, 11)
	gitV7 := makeFakeBinary(96<<10, 22)
	writeTestFile(t, filepath.Join(winV7, "grove-gui.exe"), binV7, 0o755)
	writeTestFile(t, filepath.Join(winV7, "git", "cmd", "git.exe"), gitV7, 0o755)

	outV7 := filepath.Join(tmp, "out7")
	var stdout, stderr bytes.Buffer
	if err := run([]string{
		"package",
		"--target", "windows-amd64",
		"--version", "0.7.0",
		"--input", winV7,
		"--out-dir", outV7,
		"--base-url", "file://" + outV7,
		"--changelog", "",
		"--private-key", privB64,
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

	// Now package v0.8.0 against local previous manifest.
	winV8 := filepath.Join(tmp, "win8")
	binV8 := append([]byte(nil), binV7...)
	copy(binV8[1024:], []byte("WINDOWS-0.8.0"))
	writeTestFile(t, filepath.Join(winV8, "grove-gui.exe"), binV8, 0o755)
	writeTestFile(t, filepath.Join(winV8, "git", "cmd", "git.exe"), gitV7, 0o755)

	outV8 := filepath.Join(tmp, "out8")
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{
		"package",
		"--target", "windows-amd64",
		"--version", "0.8.0",
		"--input", winV8,
		"--out-dir", outV8,
		"--base-url", "https://example.com/v0.8.0",
		"--prev-manifest", filepath.Join(outV7, "update-windows-amd64.json"),
		"--changelog", "",
		"--private-key", privB64,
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

	// Tamper with v0.7.0 archive and verify delta generation refuses to use it!
	archPath := filepath.Join(outV7, "grove-update-v0.7.0-windows-amd64.tar.gz")
	archBytes, err := os.ReadFile(archPath)
	if err != nil {
		t.Fatal(err)
	}
	archBytes[len(archBytes)-1] ^= 0xff
	if err := os.WriteFile(archPath, archBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	outV8Tampered := filepath.Join(tmp, "out8-tampered")
	stderr.Reset()
	if err := run([]string{
		"package",
		"--target", "windows-amd64",
		"--version", "0.8.0",
		"--input", winV8,
		"--out-dir", outV8Tampered,
		"--base-url", "https://example.com/v0.8.0",
		"--prev-manifest", filepath.Join(outV7, "update-windows-amd64.json"),
		"--changelog", "",
		"--private-key", privB64,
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
}

func TestAndroidPackageAndUpdaterClientDownloadVerified(t *testing.T) {
	pubB64, privB64, _, _ := testKeypair(t)
	tmp := t.TempDir()

	apkSrc := filepath.Join(tmp, "Grove-v0.8.0-android-arm64.apk")
	apkData := makeFakeBinary(64<<10, 99)
	writeTestFile(t, apkSrc, apkData, 0o644)

	changelogPath := filepath.Join(tmp, "CHANGELOG.md")
	writeTestFile(t, changelogPath, []byte("## 0.8.0\n\n- Android auto-update check.\n\n## 0.7.0\n\n- Initial mobile release.\n"), 0o644)

	outDir := filepath.Join(tmp, "release")
	srv := httptest.NewServer(http.FileServer(http.Dir(outDir)))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	err := run([]string{
		"package",
		"--target", "android-arm64",
		"--version", "0.8.0",
		"--input", apkSrc,
		"--out-dir", outDir,
		"--base-url", srv.URL,
		"--changelog", changelogPath,
		"--private-key", privB64,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("package android failed: %v (stderr: %s)", err, stderr.String())
	}

	// Ensure no .tar.gz or .delta artifacts were generated for Android.
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tar.gz") || strings.HasSuffix(e.Name(), ".delta") {
			t.Fatalf("unexpected desktop artifact for Android: %s", e.Name())
		}
	}

	// End-to-end verification using internal/updater.Client!
	client := updater.NewClient()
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

func TestDeltaLimitAndDiscardOversized(t *testing.T) {
	_, privB64, _, _ := testKeypair(t)
	tmp := t.TempDir()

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

		outDir := filepath.Join(tmp, "rel-"+ver)
		var stdout, stderr bytes.Buffer
		args := []string{
			"package",
			"--target", "windows-amd64",
			"--version", ver,
			"--input", appDir,
			"--out-dir", outDir,
			"--base-url", "file://" + outDir,
			"--changelog", "",
			"--private-key", privB64,
			"--deltas", "3",
		}
		if prevManifest != "" {
			args = append(args, "--prev-manifest", prevManifest)
		}
		if err := run(args, &stdout, &stderr); err != nil {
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
	outTiny1 := filepath.Join(tmp, "out-tiny1")
	outTiny2 := filepath.Join(tmp, "out-tiny2")
	var stdout, stderr bytes.Buffer
	if err := run([]string{
		"package", "--target", "windows-amd64", "--version", "1.0.0",
		"--input", tinyV1, "--out-dir", outTiny1, "--base-url", "file://" + outTiny1,
		"--changelog", "", "--private-key", privB64,
	}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{
		"package", "--target", "windows-amd64", "--version", "1.1.0",
		"--input", tinyV2, "--out-dir", outTiny2, "--base-url", "file://" + outTiny2,
		"--prev-manifest", filepath.Join(outTiny1, "update-windows-amd64.json"),
		"--changelog", "", "--private-key", privB64,
	}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outTiny2, "grove-update-v1.0.0-to-v1.1.0-windows-amd64.delta")); !os.IsNotExist(err) {
		t.Fatalf("expected oversized delta file to be discarded, stat err=%v", err)
	}
}
