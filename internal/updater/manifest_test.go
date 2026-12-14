package updater

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestManifestName(t *testing.T) {
	if got := ManifestName("darwin-arm64"); got != "update-darwin-arm64.json" {
		t.Fatalf("ManifestName() = %q", got)
	}
	if got := ManifestSignatureName("darwin-arm64"); got != "update-darwin-arm64.json.sig" {
		t.Fatalf("ManifestSignatureName() = %q", got)
	}
}

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.7.0", "0.7.1", -1},
		{"0.7.1", "0.7.0", 1},
		{"0.7.0", "0.7.0", 0},
		{"0.10.0", "0.9.0", 1},
		{"0.9.0", "0.10.0", -1},
		{"v0.7.0", "0.7.0", 0},
		{"v0.8.0", "v0.7.9", 1},
		{"1.0.0+build.1", "1.0.0+build.2", 0},
		{"1.0.0-alpha.1", "1.0.0", -1},
		{"1.0.0", "1.0.0-alpha.1", 1},
		{"1.0.0-alpha.1", "1.0.0-alpha.2", -1},
		{"1.0.0-alpha.2", "1.0.0-alpha.10", -1},
		{"1.0.0-alpha.1", "1.0.0-beta.1", -1},
		{"1.0.0-1", "1.0.0-alpha", -1},
		{"1.0.0-alpha", "1.0.0-1", 1},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"0.01.0", "0.1.0", 0},
		{"1.0.999999999999999999999999", "1.0.999999999999999999999998", 1},
	}
	for _, tc := range cases {
		if got := CompareSemver(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareSemver(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestEd25519SignVerifyAndTamperDetection(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	privB64 := base64.StdEncoding.EncodeToString(priv)

	parsedPub, err := ParsePublicKey("  " + pubB64 + "\n")
	if err != nil || !parsedPub.Equal(pub) {
		t.Fatalf("ParsePublicKey failed: %v", err)
	}
	parsedPriv, err := ParsePrivateKey("  " + privB64 + "\n")
	if err != nil || !parsedPriv.Equal(priv) {
		t.Fatalf("ParsePrivateKey failed: %v", err)
	}
	if _, err := ParsePublicKey("invalid"); err == nil {
		t.Fatal("ParsePublicKey accepted invalid key")
	}
	if _, err := ParsePrivateKey("invalid"); err == nil {
		t.Fatal("ParsePrivateKey accepted invalid key")
	}

	digest := sha256.Sum256([]byte("grove-release-archive"))
	file := File{
		App:     "com.grove.gitcontrol",
		Kind:    "archive",
		Target:  "darwin-arm64",
		Version: "0.8.0",
	}

	// Verify Statement matches mygo's exact Signature2 wire format.
	wantStmt := fmt.Sprintf("mygo-update-file-2\napp %s\nkind %s\ntarget %s\nversion %s\nfrom %s\nsha256 %x\n",
		file.App, file.Kind, file.Target, file.Version, "", digest[:])
	if got := string(file.Statement(digest[:])); got != wantStmt {
		t.Fatalf("Statement =\n%q\nwant:\n%q", got, wantStmt)
	}

	sig := SignFile(parsedPriv, file, digest[:])
	if err := VerifyFile(parsedPub, file, digest[:], sig); err != nil {
		t.Fatalf("VerifyFile valid signature failed: %v", err)
	}

	// Tamper checks.
	otherPub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	badDigest := sha256.Sum256([]byte("tampered-archive"))

	tamperCases := []struct {
		name   string
		key    ed25519.PublicKey
		f      File
		digest []byte
		sig    string
	}{
		{"wrong_version", parsedPub, File{App: file.App, Kind: file.Kind, Target: file.Target, Version: "0.8.1"}, digest[:], sig},
		{"wrong_target", parsedPub, File{App: file.App, Kind: file.Kind, Target: "windows-amd64", Version: file.Version}, digest[:], sig},
		{"wrong_app_id", parsedPub, File{App: "dev.grove.mobile", Kind: file.Kind, Target: file.Target, Version: file.Version}, digest[:], sig},
		{"wrong_kind", parsedPub, File{App: file.App, Kind: "delta", Target: file.Target, Version: file.Version}, digest[:], sig},
		{"wrong_from", parsedPub, File{App: file.App, Kind: file.Kind, Target: file.Target, Version: file.Version, From: "0.7.0"}, digest[:], sig},
		{"wrong_digest", parsedPub, file, badDigest[:], sig},
		{"wrong_key", otherPub, file, digest[:], sig},
		{"short_key", ed25519.PublicKey("short"), file, digest[:], sig},
		{"bad_sig_base64", parsedPub, file, digest[:], "!!!"},
	}
	for _, tc := range tamperCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := VerifyFile(tc.key, tc.f, tc.digest, tc.sig); err == nil {
				t.Fatalf("VerifyFile accepted tampered case %s", tc.name)
			}
		})
	}
}

func TestManifestDetachedSignVerifyAndTamperDetection(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	appID := "com.grove.gitcontrol"
	target := "darwin-arm64"
	manifestBytes := []byte(`{"version":"0.8.0","notes":"Signed manifest","url":"https://example.com/grove.tar.gz","size":123}`)
	sum := sha256.Sum256(manifestBytes)

	wantStmt := fmt.Sprintf("grove-update-manifest-1\napp %s\ntarget %s\nsha256 %x\n", appID, target, sum[:])
	if got := string(ManifestStatement(appID, target, sum[:])); got != wantStmt {
		t.Fatalf("ManifestStatement =\n%q\nwant:\n%q", got, wantStmt)
	}

	sig := SignManifestBytes(priv, appID, target, manifestBytes)
	if err := VerifyManifestBytes(pub, appID, target, manifestBytes, "  "+sig+"\n"); err != nil {
		t.Fatalf("VerifyManifestBytes valid signature failed: %v", err)
	}

	tamperedBytes := []byte(`{"version":"0.8.0","notes":"Tampered notes","url":"https://example.com/grove.tar.gz","size":123}`)
	tamperCases := []struct {
		name   string
		key    ed25519.PublicKey
		appID  string
		target string
		bytes  []byte
		sig    string
	}{
		{"tampered_bytes", pub, appID, target, tamperedBytes, sig},
		{"wrong_app_id", pub, "dev.grove.mobile", target, manifestBytes, sig},
		{"wrong_target", pub, appID, "windows-amd64", manifestBytes, sig},
		{"wrong_key", otherPub, appID, target, manifestBytes, sig},
		{"short_key", ed25519.PublicKey("short"), appID, target, manifestBytes, sig},
		{"empty_sig", pub, appID, target, manifestBytes, ""},
		{"bad_sig_base64", pub, appID, target, manifestBytes, "!!!"},
	}
	for _, tc := range tamperCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := VerifyManifestBytes(tc.key, tc.appID, tc.target, tc.bytes, tc.sig); err == nil {
				t.Fatalf("VerifyManifestBytes accepted tampered case %s", tc.name)
			}
		})
	}
}

func TestManifestNotesSinceAndTolerantChangelog(t *testing.T) {
	m := &Manifest{
		Version: "0.9.0",
		Notes:   "Signed auto-updates.",
		Changelog: ReleaseHistory{
			{Version: "0.7.0", Notes: "Already installed."},
			{Version: "0.8.0", Notes: "Remote relay support."},
			{Version: "0.8.1-beta.1", Notes: "Prerelease skipped for stable target."},
			{Version: "0.8.1", Notes: "Bug fixes."},
			{Version: "0.8.1", Notes: "Duplicate version ignored."},
			{Version: "0.9.0", Notes: "Target itself ignored in history."},
		},
	}

	got := m.NotesSince("0.7.0")
	want := "## 0.9.0\n\nSigned auto-updates.\n\n## 0.8.1\n\nBug fixes.\n\n## 0.8.0\n\nRemote relay support."
	if got != want {
		t.Fatalf("NotesSince(0.7.0) =\n%q\nwant:\n%q", got, want)
	}

	// Single-step upgrade keeps target notes verbatim without extra headings.
	if single := m.NotesSince("0.8.1"); single != m.Notes {
		t.Fatalf("NotesSince(0.8.1) = %q, want %q", single, m.Notes)
	}

	// Prerelease target includes intermediate prereleases.
	pre := &Manifest{
		Version: "0.9.0-beta.2",
		Notes:   "Beta 2.",
		Changelog: ReleaseHistory{
			{Version: "0.9.0-beta.1", Notes: "Beta 1."},
		},
	}
	if preNotes := pre.NotesSince("0.8.0"); !strings.Contains(preNotes, "## 0.9.0-beta.1") {
		t.Fatalf("prerelease NotesSince omitted beta.1: %q", preNotes)
	}

	// Non-array changelog JSON is ignored safely instead of failing manifest parse.
	var decoded Manifest
	if err := json.Unmarshal([]byte(`{"version":"0.8.0","url":"https://example.com/a.tar.gz","changelog":"legacy text"}`), &decoded); err != nil {
		t.Fatalf("Unmarshal with string changelog failed: %v", err)
	}
	if len(decoded.Changelog) != 0 {
		t.Fatalf("decoded.Changelog = %+v, want empty", decoded.Changelog)
	}
}
