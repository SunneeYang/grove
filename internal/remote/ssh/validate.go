// Package ssh implements Linux-only SSH probing, consent-gated bootstrapping,
// Ed25519-verified binary upload, graceful daemon upgrades, and stdio RPC transport.
package ssh

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"grove/internal/config"
)

var (
	ErrInvalidTarget        = errors.New("invalid ssh_target")
	ErrInvalidRemoteBin     = errors.New("invalid remote_bin")
	ErrInvalidUploadSource  = errors.New("invalid upload_source")
	ErrInsecureUploadSource = errors.New("upload_source URL must use https://")
	ErrInvalidVersion       = errors.New("invalid version string")
	ErrUnsafeSSHOptions     = errors.New("unsafe ssh options")
)

// ValidateTarget enforces strict OpenSSH target safety to prevent argument or control injection.
func ValidateTarget(target string) error {
	if target == "" {
		return fmt.Errorf("%w: must not be empty", ErrInvalidTarget)
	}
	if strings.HasPrefix(target, "-") {
		return fmt.Errorf("%w: must not start with '-'", ErrInvalidTarget)
	}
	for _, r := range target {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: must not contain control characters", ErrInvalidTarget)
		}
		if unicode.IsSpace(r) {
			return fmt.Errorf("%w: must not contain whitespace", ErrInvalidTarget)
		}
	}
	return nil
}

// ValidateRemoteBin checks an optional pinned remote binary path for NUL/control characters.
func ValidateRemoteBin(path string) error {
	if hasControlChar(path) {
		return fmt.Errorf("%w: must not contain control characters", ErrInvalidRemoteBin)
	}
	return nil
}

// ValidateUploadSource validates an optional local archive/binary path or HTTPS mirror URL.
// Plain http:// and non-HTTPS URL schemes are explicitly rejected.
func ValidateUploadSource(source string) error {
	if hasControlChar(source) {
		return fmt.Errorf("%w: must not contain control characters", ErrInvalidUploadSource)
	}
	trimmed := strings.TrimSpace(source)
	if trimmed == "" {
		return nil
	}
	if isURLSource(trimmed) {
		u, err := url.Parse(trimmed)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidUploadSource, err)
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme == "http" {
			return fmt.Errorf("%w: plain http:// is not allowed", ErrInsecureUploadSource)
		}
		if scheme != "https" {
			return fmt.Errorf("%w: unsupported scheme %q", ErrInsecureUploadSource, u.Scheme)
		}
		if u.Host == "" {
			return fmt.Errorf("%w: missing host", ErrInvalidUploadSource)
		}
	}
	return nil
}

// ValidateHostConfig validates all SSH-relevant fields on a HostConfig.
func ValidateHostConfig(cfg config.HostConfig) error {
	if err := ValidateTarget(cfg.SSHTarget); err != nil {
		return err
	}
	if err := ValidateRemoteBin(cfg.RemoteBin); err != nil {
		return err
	}
	if err := ValidateUploadSource(cfg.UploadSource); err != nil {
		return err
	}
	return nil
}

func validateVersionToken(v string) (string, error) {
	v = normalizeVersion(v)
	if v == "" {
		return "", fmt.Errorf("%w: empty version", ErrInvalidVersion)
	}
	if strings.Contains(v, "..") {
		return "", fmt.Errorf("%w: %q", ErrInvalidVersion, v)
	}
	for _, r := range v {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			r == '.' || r == '-' || r == '_' || r == '+' {
			continue
		}
		return "", fmt.Errorf("%w: unsafe character in %q", ErrInvalidVersion, v)
	}
	return v, nil
}

func isURLSource(s string) bool {
	lower := strings.ToLower(s)
	return strings.Contains(s, "://") || strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:")
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// sshArgs constructs OpenSSH CLI arguments, ALWAYS placing "--" before target
// and refusing options that disable OpenSSH default Host Key checking.
func sshArgs(opts []string, target string, remoteCmd ...string) ([]string, error) {
	if err := ValidateTarget(target); err != nil {
		return nil, err
	}
	for _, opt := range opts {
		norm := strings.ToLower(strings.ReplaceAll(opt, " ", ""))
		if strings.Contains(norm, "stricthostkeychecking=no") ||
			strings.Contains(norm, "stricthostkeychecking=off") {
			return nil, fmt.Errorf("%w: StrictHostKeyChecking must not be disabled", ErrUnsafeSSHOptions)
		}
	}
	args := make([]string, 0, len(opts)+2+len(remoteCmd))
	args = append(args, opts...)
	args = append(args, "--", target)
	args = append(args, remoteCmd...)
	return args, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shellQuotePath quotes a remote POSIX path while preserving leading "~/" expansion.
func shellQuotePath(p string) string {
	if p == "~" {
		return `"$HOME"`
	}
	if strings.HasPrefix(p, "~/") {
		return `"$HOME/"` + shellQuote(p[2:])
	}
	return shellQuote(p)
}
