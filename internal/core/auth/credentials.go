package auth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	"grove/internal/core/gitexec"
)

type CredentialHelperInfo struct {
	Helper          string // current global credential.helper value
	DefaultHelper   string // recommended OS default ("osxkeychain" on darwin, "manager" on windows, "" on others)
	OSStoreDetected bool   // true if Helper is non-empty
}

type HTTPSCredential struct {
	Host     string // accepts "github.com", "https://gitlab.company.com:8443/org" -> normalized protocol/host/path
	Username string
	Secret   string // PAT or password; NEVER logged or persisted to config.toml
}

type CredentialCheckResult struct {
	Found    bool
	Host     string
	Username string
	Helper   string
}

func DefaultOSCredentialHelper(goos string) string {
	switch goos {
	case "darwin":
		return "osxkeychain"
	case "windows":
		return "manager"
	default:
		return ""
	}
}

// NormalizeHTTPSHost validates and normalizes an HTTPS credential host or URL.
func NormalizeHTTPSHost(raw string) (protocol, host, path string, err error) {
	if raw == "" {
		return "", "", "", errors.New("host is required")
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", "", "", errors.New("host must not contain whitespace or control characters")
	}

	target := raw
	if !strings.Contains(raw, "://") {
		target = "https://" + raw
	}
	u, err := url.Parse(target)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid host: %w", err)
	}

	protocol = strings.ToLower(u.Scheme)
	if protocol != "https" && protocol != "http" {
		return "", "", "", fmt.Errorf("unsupported scheme %q: only http and https are allowed", u.Scheme)
	}
	if u.User != nil {
		return "", "", "", errors.New("host must not include embedded credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", "", "", errors.New("host must not include query or fragment")
	}

	hostname := u.Hostname()
	if hostname == "" {
		return "", "", "", errors.New("host is missing hostname")
	}
	if strings.HasPrefix(hostname, "-") || strings.Contains(hostname, "=") {
		return "", "", "", errors.New("invalid hostname")
	}
	if strings.HasSuffix(u.Host, ":") {
		return "", "", "", errors.New("host has empty port")
	}
	if portStr := u.Port(); portStr != "" {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return "", "", "", fmt.Errorf("invalid port %q", portStr)
		}
	}

	host = strings.ToLower(u.Host)
	path = strings.Trim(u.Path, "/")
	return protocol, host, path, nil
}

func (s *Service) GetCredentialHelper(ctx context.Context) (CredentialHelperInfo, error) {
	if s == nil || s.runner == nil {
		return CredentialHelperInfo{}, errors.New("auth service runner is nil")
	}
	info := CredentialHelperInfo{
		DefaultHelper: DefaultOSCredentialHelper(runtime.GOOS),
	}
	out, err := s.runner.Run(ctx, "", "config", "--global", "--get-all", "credential.helper")
	if err != nil {
		if isGitExitCode(err, 1) {
			return info, nil
		}
		return CredentialHelperInfo{}, fmt.Errorf("read global credential.helper: %w", err)
	}

	// Git treats an empty helper value as resetting earlier entries, so the last line reflects active state.
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	for _, line := range lines {
		info.Helper = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	}
	info.OSStoreDetected = info.Helper != ""
	return info, nil
}

func (s *Service) EnsureCredentialHelper(ctx context.Context) (CredentialHelperInfo, error) {
	info, err := s.GetCredentialHelper(ctx)
	if err != nil {
		return CredentialHelperInfo{}, err
	}
	if info.Helper != "" || info.DefaultHelper == "" {
		return info, nil
	}
	helper := info.DefaultHelper
	if runtime.GOOS == "darwin" && helper == "osxkeychain" &&
		!s.runner.HasHelper("git-credential-osxkeychain") &&
		s.runner.HasHelper("git-credential-manager") {
		helper = "manager"
	}
	if _, err := s.runner.Run(ctx, "", "config", "--global", "--add", "--", "credential.helper", helper); err != nil {
		return CredentialHelperInfo{}, fmt.Errorf("configure global credential.helper: %w", err)
	}
	info.Helper = helper
	info.OSStoreDetected = true
	return info, nil
}

func (s *Service) SaveHTTPSCredential(ctx context.Context, cred HTTPSCredential) error {
	if s == nil || s.runner == nil {
		return errors.New("auth service runner is nil")
	}
	protocol, host, path, err := NormalizeHTTPSHost(cred.Host)
	if err != nil {
		return err
	}
	if strings.TrimSpace(cred.Username) == "" {
		return errors.New("username is required")
	}
	if hasCredentialInjection(cred.Username) {
		return errors.New("username contains invalid characters")
	}
	if cred.Secret == "" {
		return errors.New("secret is required")
	}
	if hasCredentialInjection(cred.Secret) {
		return errors.New("secret contains invalid characters")
	}
	if _, err := s.EnsureCredentialHelper(ctx); err != nil {
		return err
	}

	payload := formatCredentialPayload(protocol, host, path, cred.Username, cred.Secret)
	if _, err := s.runner.RunWithStdin(ctx, "", payload, "credential", "approve"); err != nil {
		return fmt.Errorf("store HTTPS credential: %w", err)
	}
	return nil
}

func (s *Service) DeleteHTTPSCredential(ctx context.Context, host, username string) error {
	if s == nil || s.runner == nil {
		return errors.New("auth service runner is nil")
	}
	protocol, normalizedHost, path, err := NormalizeHTTPSHost(host)
	if err != nil {
		return err
	}
	if hasControlChar(username) {
		return errors.New("username contains invalid control characters")
	}

	payload := formatCredentialPayload(protocol, normalizedHost, path, username, "")
	if _, err := s.runner.RunWithStdin(ctx, "", payload, "credential", "reject"); err != nil {
		return fmt.Errorf("delete HTTPS credential: %w", err)
	}
	return nil
}

func (s *Service) CheckHTTPSCredential(ctx context.Context, host string) (CredentialCheckResult, error) {
	if s == nil || s.runner == nil {
		return CredentialCheckResult{}, errors.New("auth service runner is nil")
	}
	protocol, normalizedHost, path, err := NormalizeHTTPSHost(host)
	if err != nil {
		return CredentialCheckResult{}, err
	}
	info, err := s.GetCredentialHelper(ctx)
	if err != nil {
		return CredentialCheckResult{}, err
	}
	res := CredentialCheckResult{
		Host:   normalizedHost,
		Helper: info.Helper,
	}
	if info.Helper == "" {
		return res, nil
	}

	payload := formatCredentialPayload(protocol, normalizedHost, path, "", "")
	out, err := s.runner.RunWithStdin(gitexec.WithNoAskPass(ctx), "", payload, "-c", "credential.interactive=never", "credential", "fill")
	if err != nil {
		if ctx.Err() != nil {
			return CredentialCheckResult{}, ctx.Err()
		}
		var gitErr *gitexec.GitError
		if !errors.As(err, &gitErr) || gitErr.ExitCode < 0 {
			return CredentialCheckResult{}, fmt.Errorf("check HTTPS credential: %w", err)
		}
		// git credential fill exits 128 when interactive prompts are disabled and no credential exists.
		return res, nil
	}

	var hasUser, hasSecret bool
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "username":
			res.Username = val
			hasUser = val != ""
		case "password":
			hasSecret = val != ""
		}
	}
	res.Found = hasSecret || hasUser
	return res, nil
}

func hasCredentialInjection(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func formatCredentialPayload(protocol, host, path, username, secret string) []byte {
	var b strings.Builder
	b.WriteString("protocol=")
	b.WriteString(protocol)
	b.WriteByte('\n')
	b.WriteString("host=")
	b.WriteString(host)
	b.WriteByte('\n')
	if path != "" {
		b.WriteString("path=")
		b.WriteString(path)
		b.WriteByte('\n')
	}
	if username != "" {
		b.WriteString("username=")
		b.WriteString(username)
		b.WriteByte('\n')
	}
	if secret != "" {
		b.WriteString("password=")
		b.WriteString(secret)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	return []byte(b.String())
}
