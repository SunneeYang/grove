package ssh

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
)

var (
	ErrInvalidPublicKey = errors.New("invalid Ed25519 release public key")
	ErrInvalidSignature = errors.New("invalid Ed25519 signature on SHA256SUMS.txt")
	ErrChecksumNotFound = errors.New("archive entry not found in SHA256SUMS.txt")
	ErrChecksumMismatch = errors.New("SHA-256 checksum mismatch")
)

// DefaultReleasePublicKey is the embedded Ed25519 public key used to verify SHA256SUMS.txt.sig.
// shortcut: placeholder key bytes; replace with the official Grove release signing public key before cutting signed releases.
var DefaultReleasePublicKey = mustDecodeHexKey("47726f766552656c656173655075626c69634b6579506c616365686f6c646572")

func mustDecodeHexKey(h string) ed25519.PublicKey {
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != ed25519.PublicKeySize {
		panic("invalid embedded release public key")
	}
	return ed25519.PublicKey(b)
}

// VerifyChecksumsSignature verifies the Ed25519 signature (raw 64 bytes or base64-encoded)
// over SHA256SUMS.txt bytes using pubKey.
func VerifyChecksumsSignature(sumsBytes, sigBytes []byte, pubKey ed25519.PublicKey) error {
	if len(pubKey) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: got %d bytes", ErrInvalidPublicKey, len(pubKey))
	}
	if len(sumsBytes) == 0 {
		return fmt.Errorf("%w: empty checksums payload", ErrInvalidSignature)
	}
	sig, ok := decodeSignature(sigBytes)
	if !ok {
		return fmt.Errorf("%w: unexpected signature length %d", ErrInvalidSignature, len(sigBytes))
	}
	if !ed25519.Verify(pubKey, sumsBytes, sig) {
		return ErrInvalidSignature
	}
	return nil
}

func decodeSignature(sigBytes []byte) ([]byte, bool) {
	if len(sigBytes) == ed25519.SignatureSize {
		return sigBytes, true
	}
	trimmed := bytes.TrimSpace(sigBytes)
	if len(trimmed) == ed25519.SignatureSize {
		return trimmed, true
	}
	decoded, err := base64.StdEncoding.DecodeString(string(trimmed))
	if err == nil && len(decoded) == ed25519.SignatureSize {
		return decoded, true
	}
	return nil, false
}

// LookupChecksum extracts the expected SHA-256 hex digest for filename from a SHA256SUMS.txt document.
func LookupChecksum(sumsBytes []byte, filename string) (string, error) {
	want := strings.TrimPrefix(strings.TrimSpace(filename), "./")
	if want == "" {
		return "", fmt.Errorf("%w: empty filename", ErrChecksumNotFound)
	}
	for line := range strings.SplitSeq(string(sumsBytes), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(fields[0])
		name := strings.TrimPrefix(strings.TrimPrefix(fields[1], "*"), "./")
		if name == want || path.Base(name) == want {
			return digest, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrChecksumNotFound, want)
}

// VerifyFileSHA256 verifies that fileBytes match expectedHex (64 hex chars) in constant time.
func VerifyFileSHA256(fileBytes []byte, expectedHex string) error {
	norm := strings.ToLower(strings.TrimSpace(expectedHex))
	expected, err := hex.DecodeString(norm)
	if err != nil || len(expected) != sha256.Size {
		return fmt.Errorf("%w: malformed expected digest %q", ErrChecksumMismatch, expectedHex)
	}
	actual := sha256.Sum256(fileBytes)
	if subtle.ConstantTimeCompare(actual[:], expected) != 1 {
		return fmt.Errorf("%w: expected %s, got %x", ErrChecksumMismatch, norm, actual)
	}
	return nil
}
