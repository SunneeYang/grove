// Package updater implements signed update manifest parsing, Ed25519 Signature2
// verification, verified archive downloads, and platform-agnostic update scheduling.
//
// It uses only the Go standard library so GUI, TUI, CLI, and mobile frontends can
// share one update core without coupling to UI frameworks.
package updater

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Download size limits enforced for manifests and update archives.
const (
	MaxManifestSize = 1 << 20 // 1 MiB
	MaxArchiveSize  = 1 << 30 // 1 GiB

	maxReleaseHistory = 20
)

// Manifest describes the latest update for one target (such as darwin-arm64),
// matching the update-<target>.json schema produced by mygo build.
type Manifest struct {
	Version    string         `json:"version"`
	Notes      string         `json:"notes,omitempty"`
	Changelog  ReleaseHistory `json:"changelog,omitempty"`
	Date       string         `json:"date,omitempty"`
	URL        string         `json:"url"`
	Size       int64          `json:"size"`
	Signature  string         `json:"signature"`
	Signature2 string         `json:"signature2,omitempty"`
	Signatures []Signature    `json:"signatures,omitempty"`
	Deltas     []Delta        `json:"deltas,omitempty"`
	Previous   []Archive      `json:"previous,omitempty"`
}

// Delta describes a delta update from version From to the manifest's Version.
type Delta struct {
	From       string      `json:"from"`
	URL        string      `json:"url"`
	Size       int64       `json:"size"`
	Signature  string      `json:"signature"`
	Signature2 string      `json:"signature2,omitempty"`
	Signatures []Signature `json:"signatures,omitempty"`
}

// Archive describes an earlier release archive listed in a manifest.
type Archive struct {
	Version    string `json:"version"`
	URL        string `json:"url"`
	Size       int64  `json:"size"`
	Signature  string `json:"signature"`
	Signature2 string `json:"signature2,omitempty"`
}

// Signature holds an additional algorithm-tagged signature of a file Statement.
type Signature struct {
	Algorithm string `json:"algorithm"`
	Signature string `json:"signature"`
}

// ReleaseNote holds the Markdown release notes for one earlier version.
type ReleaseNote struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
}

// ReleaseHistory is optional display metadata in a manifest.
// Non-matching JSON shapes are ignored so custom feeds still supply ordinary updates.
type ReleaseHistory []ReleaseNote

func (h *ReleaseHistory) UnmarshalJSON(data []byte) error {
	var notes []ReleaseNote
	if err := json.Unmarshal(data, &notes); err != nil {
		notes = nil
	}
	*h = notes
	return nil
}

// ManifestName returns the static manifest filename for target (e.g. "update-darwin-arm64.json").
func ManifestName(target string) string {
	return "update-" + target + ".json"
}

// ManifestSignatureName returns the detached signature filename for target
// (e.g. "update-darwin-arm64.json.sig").
func ManifestSignatureName(target string) string {
	return ManifestName(target) + ".sig"
}

// ManifestStatement formats the signed payload for a detached manifest signature,
// binding the manifest's SHA-256 digest to a specific app ID and target.
func ManifestStatement(appID, target string, digest []byte) []byte {
	return fmt.Appendf(nil, "grove-update-manifest-1\napp %s\ntarget %s\nsha256 %x\n", appID, target, digest)
}

// SignManifestBytes hashes manifestBytes with SHA-256 and returns the base64
// Ed25519 signature over ManifestStatement(appID, target, sha256).
func SignManifestBytes(key ed25519.PrivateKey, appID, target string, manifestBytes []byte) string {
	sum := sha256.Sum256(manifestBytes)
	return Sign(key, ManifestStatement(appID, target, sum[:]))
}

// VerifyManifestBytes verifies the detached base64 Ed25519 signature over
// manifestBytes for appID and target.
func VerifyManifestBytes(key ed25519.PublicKey, appID, target string, manifestBytes []byte, signature string) error {
	sum := sha256.Sum256(manifestBytes)
	if err := Verify(key, ManifestStatement(appID, target, sum[:]), signature); err != nil {
		what := target
		if appID != "" {
			what = appID + " (" + target + ")"
		}
		return fmt.Errorf("update manifest for %s: %w", what, err)
	}
	return nil
}

// ParsePublicKey decodes a base64-encoded 32-byte Ed25519 public key.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("invalid update public key")
	}
	return ed25519.PublicKey(b), nil
}

// ParsePrivateKey decodes a base64-encoded 64-byte Ed25519 private key.
func ParsePrivateKey(s string) (ed25519.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid update private key")
	}
	return ed25519.PrivateKey(b), nil
}

// Sign signs msg with key and returns the base64-encoded Ed25519 signature.
func Sign(key ed25519.PrivateKey, digest []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(key, digest))
}

// Verify checks the base64-encoded Ed25519 signature over digest.
func Verify(key ed25519.PublicKey, digest []byte, signature string) error {
	if len(key) != ed25519.PublicKeySize {
		return errors.New("invalid update public key")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(key, digest, sig) {
		return errors.New("the update is not signed with the app's key")
	}
	return nil
}

// File identifies the artifact bound into a Signature2 statement so a signed
// archive cannot be replayed across apps, targets, versions, or kinds.
type File struct {
	App     string
	Kind    string
	Target  string
	Version string
	From    string
}

// Statement formats the exact signed payload matching mygo's Signature2 format.
func (f File) Statement(digest []byte) []byte {
	return fmt.Appendf(nil, "mygo-update-file-2\napp %s\nkind %s\ntarget %s\nversion %s\nfrom %s\nsha256 %x\n",
		f.App, f.Kind, f.Target, f.Version, f.From, digest)
}

// SignFile signs the Statement for f and its SHA-256 digest.
func SignFile(key ed25519.PrivateKey, f File, digest []byte) string {
	return Sign(key, f.Statement(digest))
}

// VerifyFile verifies signature against the Statement for f and its SHA-256 digest.
func VerifyFile(key ed25519.PublicKey, f File, digest []byte, signature string) error {
	if Verify(key, f.Statement(digest), signature) != nil {
		what := f.Version
		if f.App != "" {
			what = f.App + " " + f.Version
		}
		return fmt.Errorf("the update is not signed with the app's key as the %s of %s for %s", f.Kind, what, f.Target)
	}
	return nil
}

// CompareSemver compares semantic version strings such as 1.2.3 and 1.3.0-beta.1:
// trims leading "v", ignores "+build" metadata, compares numeric fields numerically,
// and orders pre-releases before their corresponding release.
func CompareSemver(a, b string) int {
	a = strings.TrimPrefix(strings.TrimSpace(a), "v")
	b = strings.TrimPrefix(strings.TrimSpace(b), "v")
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	ar, apre, _ := strings.Cut(a, "-")
	br, bpre, _ := strings.Cut(b, "-")
	if c := compareFields(ar, br); c != 0 {
		return c
	}
	switch {
	case apre == bpre:
		return 0
	case apre == "":
		return 1
	case bpre == "":
		return -1
	}
	return compareFields(apre, bpre)
}

func compareFields(a, b string) int {
	af, bf := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(af) || i < len(bf); i++ {
		var x, y string
		if i < len(af) {
			x = af[i]
		}
		if i < len(bf) {
			y = bf[i]
		}
		switch {
		case x == y:
			continue
		case x == "":
			return -1
		case y == "":
			return 1
		}
		xnum, ynum := isDecimal(x), isDecimal(y)
		switch {
		case xnum && ynum:
			if c := compareDecimal(x, y); c != 0 {
				return c
			}
			continue
		case xnum:
			return -1
		case ynum:
			return 1
		}
		return strings.Compare(x, y)
	}
	return 0
}

func isDecimal(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func compareDecimal(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if a == "" {
		a = "0"
	}
	if b == "" {
		b = "0"
	}
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// NotesSince returns the combined Markdown release notes for upgrading from
// current to m.Version. A manifest without intermediate changelog entries keeps
// m.Notes as-is.
func (m *Manifest) NotesSince(current string) string {
	if m == nil {
		return ""
	}
	if len(m.Changelog) == 0 || !releaseVersion(m.Version) {
		return m.Notes
	}
	var history []ReleaseNote
	for _, r := range m.Changelog {
		if strings.TrimSpace(r.Notes) != "" && earlierRelease(r.Version, m.Version) && CompareSemver(r.Version, current) > 0 {
			history = append(history, r)
		}
	}
	if len(history) == 0 {
		return m.Notes
	}
	var b strings.Builder
	write := func(version, notes string) {
		if b.Len() != 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("## ")
		b.WriteString(version)
		b.WriteString("\n\n")
		b.WriteString(notes)
	}
	if m.Notes != "" {
		write(m.Version, m.Notes)
	}
	for _, r := range recentReleaseNotes(history) {
		write(r.Version, r.Notes)
	}
	return b.String()
}

func releaseVersion(v string) bool {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	base, build, hasBuild := strings.Cut(v, "+")
	core, pre, hasPre := strings.Cut(base, "-")
	if !strings.Contains(core, ".") || (hasPre && !versionIdentifiers(pre)) || (hasBuild && !versionIdentifiers(build)) {
		return false
	}
	for part := range strings.SplitSeq(core, ".") {
		if !isDecimal(part) {
			return false
		}
	}
	return true
}

func versionIdentifiers(v string) bool {
	for part := range strings.SplitSeq(v, ".") {
		if part == "" || strings.ContainsFunc(part, func(r rune) bool {
			return r != '-' && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
		}) {
			return false
		}
	}
	return true
}

func earlierRelease(v, target string) bool {
	base, _, _ := strings.Cut(v, "+")
	targetBase, _, _ := strings.Cut(target, "+")
	return releaseVersion(v) && CompareSemver(v, target) < 0 &&
		(!strings.Contains(base, "-") || strings.Contains(targetBase, "-"))
}

func recentReleaseNotes(notes []ReleaseNote) []ReleaseNote {
	slices.SortStableFunc(notes, func(a, b ReleaseNote) int { return CompareSemver(b.Version, a.Version) })
	notes = slices.CompactFunc(notes, func(a, b ReleaseNote) bool { return CompareSemver(a.Version, b.Version) == 0 })
	return notes[:min(len(notes), maxReleaseHistory)]
}
