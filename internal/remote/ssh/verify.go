package ssh

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
)

var (
	ErrChecksumNotFound = errors.New("archive entry not found in SHA256SUMS.txt")
	ErrChecksumMismatch = errors.New("SHA-256 checksum mismatch")
)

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
