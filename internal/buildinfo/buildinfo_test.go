package buildinfo

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"testing"
)

func TestDefaults(t *testing.T) {
	if Version != "0.8.5" {
		t.Fatalf("Version = %q, want %q", Version, "0.8.5")
	}
	if BuildNumber != "14" {
		t.Fatalf("BuildNumber = %q, want %q", BuildNumber, "14")
	}
	if BuildMode != "dev" {
		t.Fatalf("BuildMode = %q, want %q", BuildMode, "dev")
	}
	if !IsDevBuild() {
		t.Fatal("IsDevBuild() = false for default dev build")
	}
	if !AllowUnsignedDevCheck() {
		t.Fatal("AllowUnsignedDevCheck() = false for default keyless dev build")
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
		name           string
		key            string
		wantValid      bool
		wantConfigured bool
		wantErr        bool
	}{
		{"empty", "", false, false, false},
		{"whitespace", "   ", false, false, false},
		{"not_base64", "!!!not-base64!!!", false, true, true},
		{"short", base64.StdEncoding.EncodeToString([]byte("short")), false, true, true},
		{"valid", valid, true, true, false},
		{"valid_padded_whitespace", "  " + valid + "\n", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			UpdatePublicKey = tc.key
			if got := HasUpdateKey(); got != tc.wantValid {
				t.Fatalf("HasUpdateKey() = %v, want %v", got, tc.wantValid)
			}
			if got := HasConfiguredUpdateKey(); got != tc.wantConfigured {
				t.Fatalf("HasConfiguredUpdateKey() = %v, want %v", got, tc.wantConfigured)
			}
			err := ValidateUpdateKey()
			if tc.wantErr {
				if err == nil || !errors.Is(err, ErrInvalidUpdateKey) {
					t.Fatalf("ValidateUpdateKey() = %v, want ErrInvalidUpdateKey", err)
				}
			} else if err != nil {
				t.Fatalf("ValidateUpdateKey() = %v, want nil", err)
			}
		})
	}
}

func TestEffectiveReleasePageURL(t *testing.T) {
	origFeed := UpdateFeedBaseURL
	origPage := ReleasePageURL
	t.Cleanup(func() {
		UpdateFeedBaseURL = origFeed
		ReleasePageURL = origPage
	})

	cases := []struct {
		name string
		feed string
		page string
		want string
	}{
		{
			name: "default_feed_and_page",
			feed: DefaultFeedBaseURL,
			page: DefaultReleasePageURL,
			want: DefaultReleasePageURL,
		},
		{
			name: "custom_github_staging_latest",
			feed: "https://github.com/acme/grove-staging/releases/latest/download",
			page: DefaultReleasePageURL,
			want: "https://github.com/acme/grove-staging/releases/latest",
		},
		{
			name: "custom_github_staging_latest_trailing_slash",
			feed: "https://github.com/acme/grove-staging/releases/latest/download/",
			page: DefaultReleasePageURL,
			want: "https://github.com/acme/grove-staging/releases/latest",
		},
		{
			name: "custom_github_tagged_feed",
			feed: "https://github.com/acme/grove-staging/releases/download/v0.9.0",
			page: DefaultReleasePageURL,
			want: "https://github.com/acme/grove-staging/releases/tag/v0.9.0",
		},
		{
			name: "custom_github_tagged_feed_trailing_slash",
			feed: "https://github.com/acme/grove-staging/releases/download/v0.9.0/",
			page: "",
			want: "https://github.com/acme/grove-staging/releases/tag/v0.9.0",
		},
		{
			name: "non_github_https_staging_feed",
			feed: "https://updates.staging.example.com/grove/",
			page: DefaultReleasePageURL,
			want: "https://updates.staging.example.com/grove",
		},
		{
			name: "non_github_strips_query_and_fragment",
			feed: "https://updates.staging.example.com/grove/?token=secret#frag",
			page: DefaultReleasePageURL,
			want: "https://updates.staging.example.com/grove",
		},
		{
			name: "explicit_valid_https_override_wins",
			feed: "https://github.com/acme/grove-staging/releases/latest/download",
			page: "https://releases.staging.example.com/grove",
			want: "https://releases.staging.example.com/grove",
		},
		{
			name: "invalid_http_override_rejected_falls_back_to_derived",
			feed: "https://github.com/acme/grove-staging/releases/latest/download",
			page: "http://releases.staging.example.com/grove",
			want: "https://github.com/acme/grove-staging/releases/latest",
		},
		{
			name: "invalid_scheme_and_userinfo_override_rejected",
			feed: DefaultFeedBaseURL,
			page: "https://user:pass@evil.example.com/releases",
			want: DefaultReleasePageURL,
		},
		{
			name: "invalid_feed_returns_empty",
			feed: "http://insecure.example.com/grove",
			page: DefaultReleasePageURL,
			want: "",
		},
		{
			name: "empty_feed_returns_empty",
			feed: "",
			page: DefaultReleasePageURL,
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			UpdateFeedBaseURL = tc.feed
			ReleasePageURL = tc.page
			if got := EffectiveReleasePageURL(); got != tc.want {
				t.Fatalf("EffectiveReleasePageURL() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildModeAndAllowUnsignedDevCheck(t *testing.T) {
	origMode := BuildMode
	origKey := UpdatePublicKey
	t.Cleanup(func() {
		BuildMode = origMode
		UpdatePublicKey = origKey
	})

	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	validKey := base64.StdEncoding.EncodeToString(pub)
	malformedKey := "!!!not-base64!!!"

	modes := []struct {
		name    string
		mode    string
		wantDev bool
	}{
		{"dev", "dev", true},
		{"DEV", "DEV", true},
		{"dev_whitespace", "  dev  ", true},
		{"release", "release", false},
		{"empty", "", false},
	}

	keys := []struct {
		name           string
		key            string
		wantConfigured bool
	}{
		{"empty", "", false},
		{"whitespace", "   ", false},
		{"valid", validKey, true},
		{"malformed", malformedKey, true},
	}

	for _, m := range modes {
		for _, k := range keys {
			t.Run(m.name+"_"+k.name, func(t *testing.T) {
				BuildMode = m.mode
				UpdatePublicKey = k.key

				if got := IsDevBuild(); got != m.wantDev {
					t.Fatalf("IsDevBuild() = %v, want %v (BuildMode=%q)", got, m.wantDev, m.mode)
				}
				wantAllow := m.wantDev && !k.wantConfigured
				if got := AllowUnsignedDevCheck(); got != wantAllow {
					t.Fatalf("AllowUnsignedDevCheck() = %v, want %v (BuildMode=%q, key=%s)", got, wantAllow, m.mode, k.name)
				}
			})
		}
	}
}
