// Package buildinfo holds build-injected metadata shared across Grove binaries.
// Release builds override these variables with -ldflags -X.
package buildinfo

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
)

var (
	// Version is the semantic version of this Grove build.
	Version = "0.7.0"
	// BuildNumber is the monotonically increasing bundle/package build number.
	BuildNumber = "8"
	// AppIdentifier is the desktop application bundle identifier.
	AppIdentifier = "com.grove.gitcontrol"
	// AndroidIdentifier is the Android application ID.
	AndroidIdentifier = "dev.grove.mobile"
	// UpdatePublicKey is the base64-encoded 32-byte Ed25519 public key used to verify updates.
	UpdatePublicKey = ""
	// UpdateFeedBaseURL is the base URL serving static update-<target>.json manifests.
	UpdateFeedBaseURL = "https://github.com/SunneeYang/grove/releases/latest/download"
	// ReleasePageURL is the human-readable release page shown for manual downloads.
	ReleasePageURL = "https://github.com/SunneeYang/grove/releases/latest"
)

// NormalizedVersion returns Version with surrounding whitespace and any leading "v" removed.
func NormalizedVersion() string {
	v := strings.TrimSpace(Version)
	if strings.HasPrefix(v, "v") || strings.HasPrefix(v, "V") {
		v = v[1:]
	}
	return v
}

// ManifestURL returns the static manifest URL for target (e.g. "darwin-arm64"),
// or "" when either UpdateFeedBaseURL or target is empty.
func ManifestURL(target string) string {
	base := strings.TrimRight(strings.TrimSpace(UpdateFeedBaseURL), "/")
	target = strings.TrimSpace(target)
	if base == "" || target == "" {
		return ""
	}
	return base + "/update-" + target + ".json"
}

// HasUpdateKey reports whether UpdatePublicKey holds a valid base64-encoded 32-byte Ed25519 public key.
func HasUpdateKey() bool {
	raw := strings.TrimSpace(UpdatePublicKey)
	if raw == "" {
		return false
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	return err == nil && len(b) == ed25519.PublicKeySize
}
