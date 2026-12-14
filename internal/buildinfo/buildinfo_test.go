package buildinfo

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
)

func TestDefaults(t *testing.T) {
	if Version != "0.7.0" {
		t.Fatalf("Version = %q, want %q", Version, "0.7.0")
	}
	if BuildNumber != "8" {
		t.Fatalf("BuildNumber = %q, want %q", BuildNumber, "8")
	}
	if AppIdentifier != "com.grove.gitcontrol" {
		t.Fatalf("AppIdentifier = %q, want %q", AppIdentifier, "com.grove.gitcontrol")
	}
	if AndroidIdentifier != "dev.grove.mobile" {
		t.Fatalf("AndroidIdentifier = %q, want %q", AndroidIdentifier, "dev.grove.mobile")
	}
	if UpdateFeedBaseURL != "https://github.com/SunneeYang/grove/releases/latest/download" {
		t.Fatalf("UpdateFeedBaseURL = %q", UpdateFeedBaseURL)
	}
	if ReleasePageURL != "https://github.com/SunneeYang/grove/releases/latest" {
		t.Fatalf("ReleasePageURL = %q", ReleasePageURL)
	}
	if HasUpdateKey() {
		t.Fatal("HasUpdateKey() = true for empty default key")
	}
}

func TestNormalizedVersion(t *testing.T) {
	orig := Version
	t.Cleanup(func() { Version = orig })

	for _, tc := range []struct {
		raw, want string
	}{
		{"0.7.0", "0.7.0"},
		{"v0.7.0", "0.7.0"},
		{"V1.2.3-beta.1", "1.2.3-beta.1"},
		{"  v0.8.1  ", "0.8.1"},
		{"", ""},
	} {
		Version = tc.raw
		if got := NormalizedVersion(); got != tc.want {
			t.Errorf("NormalizedVersion(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestManifestURL(t *testing.T) {
	orig := UpdateFeedBaseURL
	t.Cleanup(func() { UpdateFeedBaseURL = orig })

	if got, want := ManifestURL("darwin-arm64"), "https://github.com/SunneeYang/grove/releases/latest/download/update-darwin-arm64.json"; got != want {
		t.Fatalf("ManifestURL() = %q, want %q", got, want)
	}
	UpdateFeedBaseURL = "https://example.com/releases/"
	if got, want := ManifestURL(" linux-amd64 "), "https://example.com/releases/update-linux-amd64.json"; got != want {
		t.Fatalf("ManifestURL() = %q, want %q", got, want)
	}
	if got := ManifestURL("   "); got != "" {
		t.Fatalf("ManifestURL(empty) = %q, want empty", got)
	}
	UpdateFeedBaseURL = ""
	if got := ManifestURL("darwin-arm64"); got != "" {
		t.Fatalf("ManifestURL(empty base) = %q, want empty", got)
	}
}

func TestHasUpdateKey(t *testing.T) {
	orig := UpdatePublicKey
	t.Cleanup(func() { UpdatePublicKey = orig })

	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	valid := base64.StdEncoding.EncodeToString(pub)

	for _, tc := range []struct {
		name string
		key  string
		want bool
	}{
		{"empty", "", false},
		{"whitespace", "   ", false},
		{"not_base64", "!!!not-base64!!!", false},
		{"short", base64.StdEncoding.EncodeToString([]byte("short")), false},
		{"valid", valid, true},
		{"valid_padded_whitespace", "  " + valid + "\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			UpdatePublicKey = tc.key
			if got := HasUpdateKey(); got != tc.want {
				t.Fatalf("HasUpdateKey() = %v, want %v", got, tc.want)
			}
		})
	}
}
