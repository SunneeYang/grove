// Package buildinfo holds build-injected metadata shared across Grove binaries.
// Release builds override these variables with -ldflags -X.
package buildinfo

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const (
	// DefaultFeedBaseURL is the default static update feed base URL.
	DefaultFeedBaseURL = "https://github.com/SunneeYang/grove/releases/latest/download"
	// DefaultReleasePageURL is the default human-readable release page URL.
	DefaultReleasePageURL = "https://github.com/SunneeYang/grove/releases/latest"
)

// ErrInvalidUpdateKey is returned by ValidateUpdateKey when UpdatePublicKey is
// non-empty but not a valid base64-encoded 32-byte Ed25519 public key.
var ErrInvalidUpdateKey = errors.New("buildinfo: invalid update public key")

var (
	// Version is the semantic version of this Grove build.
	Version = "0.8.5"
	// BuildNumber is the monotonically increasing bundle/package build number.
	BuildNumber = "14"
	// BuildMode identifies the build profile ("dev" by default; release builds
	// override this to "release" via -ldflags -X grove/internal/buildinfo.BuildMode=release).
	BuildMode = "dev"
	// AppIdentifier is the desktop application bundle identifier.
	AppIdentifier = "com.grove.gitcontrol"
	// AndroidIdentifier is the Android application ID.
	AndroidIdentifier = "dev.grove.mobile"
	// UpdatePublicKey is the base64-encoded 32-byte Ed25519 public key used to verify updates.
	UpdatePublicKey = ""
	// UpdateFeedBaseURL is the base URL serving static update-<target>.json manifests.
	UpdateFeedBaseURL = DefaultFeedBaseURL
	// ReleasePageURL is the human-readable release page shown for manual downloads.
	ReleasePageURL = DefaultReleasePageURL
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

// HasConfiguredUpdateKey reports whether UpdatePublicKey was set to a non-empty value.
// Callers can pair this with ValidateUpdateKey or HasUpdateKey to distinguish
// keyless dev builds from misconfigured builds with a malformed key.
func HasConfiguredUpdateKey() bool {
	return strings.TrimSpace(UpdatePublicKey) != ""
}

// ValidateUpdateKey returns nil when UpdatePublicKey is empty (keyless dev build)
// or decodes as a valid 32-byte Ed25519 public key. A non-empty malformed key
// returns ErrInvalidUpdateKey so misconfigured builds fail closed.
func ValidateUpdateKey() error {
	raw := strings.TrimSpace(UpdatePublicKey)
	if raw == "" {
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return fmt.Errorf("%w: invalid base64: %v", ErrInvalidUpdateKey, err)
	}
	if len(b) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: got %d bytes, want %d", ErrInvalidUpdateKey, len(b), ed25519.PublicKeySize)
	}
	return nil
}

// HasUpdateKey reports whether UpdatePublicKey holds a valid base64-encoded 32-byte Ed25519 public key.
func HasUpdateKey() bool {
	return HasConfiguredUpdateKey() && ValidateUpdateKey() == nil
}

// IsDevBuild reports whether this binary was built in dev mode.
func IsDevBuild() bool {
	return strings.EqualFold(strings.TrimSpace(BuildMode), "dev")
}

// AllowUnsignedDevCheck reports whether unsigned update checks are allowed.
// Only explicit dev builds without a configured UpdatePublicKey opt in so
// release or unset BuildMode builds fail closed even when no key is embedded.
func AllowUnsignedDevCheck() bool {
	return IsDevBuild() && !HasConfiguredUpdateKey()
}

// EffectiveReleasePageURL returns the validated HTTPS release page URL for this
// build. An explicit non-default ReleasePageURL override wins when it is a valid
// HTTPS URL; otherwise the URL is derived from UpdateFeedBaseURL so staging
// feeds do not link back to production releases.
func EffectiveReleasePageURL() string {
	override := strings.TrimSpace(ReleasePageURL)
	if override != "" && override != DefaultReleasePageURL {
		if u, ok := parseStrictHTTPSURL(override); ok {
			return u.String()
		}
	}

	u, ok := parseStrictHTTPSURL(UpdateFeedBaseURL)
	if !ok {
		return ""
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.RawPath = ""

	p := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(p, "/releases/latest/download"):
		u.Path = strings.TrimSuffix(p, "/download")
	case strings.Contains(p, "/releases/download/"):
		prefix, rest, _ := strings.Cut(p, "/releases/download/")
		if tag, _, _ := strings.Cut(rest, "/"); tag != "" {
			u.Path = prefix + "/releases/tag/" + tag
		} else {
			u.Path = prefix + "/releases"
		}
	default:
		u.Path = p
	}
	return u.String()
}

func parseStrictHTTPSURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil {
		return nil, false
	}
	u.Scheme = "https"
	return u, true
}
