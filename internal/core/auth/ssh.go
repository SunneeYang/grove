package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

const maxSSHPublicKeyBytes = 16 * 1024

type SSHKeyInfo struct {
	Name           string // e.g. "id_ed25519"
	PrivateKeyPath string // empty if private key file missing
	PublicKeyPath  string
	KeyType        string // e.g. "ssh-ed25519", "ssh-rsa"
	Comment        string // e.g. "user@example.com"
	PublicKey      string // trimmed single-line .pub content
}

type GenerateSSHKeyOptions struct {
	Name       string // default "id_ed25519" if empty; must be simple filename (no path separators or "..")
	Comment    string // e.g. user email
	Passphrase string // optional; passed via ssh-keygen -N
	Overwrite  bool
	Dir        string // optional override for tests; defaults to ~/.ssh
}

type SSHTestResult struct {
	Authenticated bool
	Host          string
	Output        string
}

func DefaultSSHDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".ssh"), nil
}

func ListSSHKeys(dir string) ([]SSHKeyInfo, error) {
	if dir == "" {
		var err error
		dir, err = DefaultSSHDir()
		if err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []SSHKeyInfo{}, nil
		}
		return nil, fmt.Errorf("read SSH directory: %w", err)
	}

	keys := make([]SSHKeyInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".pub") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".pub")
		if name == "" {
			continue
		}
		pubPath := filepath.Join(dir, entry.Name())
		if st, err := os.Stat(pubPath); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("stat SSH public key %q: %w", pubPath, err)
		} else if st.IsDir() {
			continue
		}
		info, err := readSSHKeyInfo(dir, name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		keys = append(keys, info)
	}

	slices.SortFunc(keys, func(a, b SSHKeyInfo) int {
		if pa, pb := sshKeyPriority(a.Name), sshKeyPriority(b.Name); pa != pb {
			return pa - pb
		}
		return strings.Compare(a.Name, b.Name)
	})
	return keys, nil
}

func ReadSSHPublicKey(pubPath string) (string, error) {
	f, err := os.Open(pubPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxSSHPublicKeyBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxSSHPublicKeyBytes {
		return "", fmt.Errorf("SSH public key %q exceeds %d bytes", pubPath, maxSSHPublicKeyBytes)
	}
	return strings.TrimSpace(string(data)), nil
}

func GenerateSSHKey(ctx context.Context, opts GenerateSSHKeyOptions) (SSHKeyInfo, error) {
	name := opts.Name
	if name == "" {
		name = "id_ed25519"
	}
	if err := validateSSHKeyName(name); err != nil {
		return SSHKeyInfo{}, err
	}
	if hasControlChar(opts.Comment) {
		return SSHKeyInfo{}, errors.New("SSH key comment contains invalid control characters")
	}
	if strings.ContainsRune(opts.Passphrase, '\x00') {
		return SSHKeyInfo{}, errors.New("SSH key passphrase contains invalid NUL byte")
	}

	dir := opts.Dir
	if dir == "" {
		var err error
		dir, err = DefaultSSHDir()
		if err != nil {
			return SSHKeyInfo{}, err
		}
	}

	privPath := filepath.Join(dir, name)
	pubPath := privPath + ".pub"
	if !opts.Overwrite {
		for _, p := range []string{privPath, pubPath} {
			if _, err := os.Lstat(p); err == nil {
				return SSHKeyInfo{}, fmt.Errorf("SSH key %q already exists", name)
			} else if !errors.Is(err, os.ErrNotExist) {
				return SSHKeyInfo{}, fmt.Errorf("check existing SSH key: %w", err)
			}
		}
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return SSHKeyInfo{}, fmt.Errorf("create SSH directory: %w", err)
	}
	if opts.Overwrite {
		// Remove existing files first so ssh-keygen does not block on an overwrite prompt.
		for _, p := range []string{privPath, pubPath} {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return SSHKeyInfo{}, fmt.Errorf("remove existing SSH key file: %w", err)
			}
		}
	}

	cmd := exec.CommandContext(ctx, "ssh-keygen",
		"-t", "ed25519",
		"-C", opts.Comment,
		"-f", privPath,
		"-N", opts.Passphrase,
		"-q",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return SSHKeyInfo{}, ctx.Err()
		}
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return SSHKeyInfo{}, fmt.Errorf("ssh-keygen failed: %w: %s", err, msg)
		}
		return SSHKeyInfo{}, fmt.Errorf("ssh-keygen failed: %w", err)
	}
	return readSSHKeyInfo(dir, name)
}

func TestSSHConnection(ctx context.Context, host, keyPath string) (SSHTestResult, error) {
	displayHost, target, err := normalizeSSHTarget(host)
	if err != nil {
		return SSHTestResult{}, err
	}
	if hasControlChar(keyPath) {
		return SSHTestResult{}, errors.New("SSH key path contains invalid control characters")
	}

	args := []string{
		"-T",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=8",
		"-o", "StrictHostKeyChecking=accept-new",
	}
	if keyPath != "" {
		args = append(args, "-i", keyPath, "-o", "IdentitiesOnly=yes")
	}
	args = append(args, "--", target)

	cmd := exec.CommandContext(ctx, "ssh", args...)
	outBytes, err := cmd.CombinedOutput()
	out := strings.TrimSpace(string(outBytes))
	res := SSHTestResult{
		Host:   displayHost,
		Output: out,
	}

	exitCode := 0
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return res, fmt.Errorf("run ssh: %w", err)
		}
		exitCode = exitErr.ExitCode()
	}

	res.Authenticated = ClassifySSHTestOutput(out, exitCode)
	return res, nil
}

// ClassifySSHTestOutput reports whether an ssh -T probe succeeded.
// Git hosts commonly exit 1 after greeting an authenticated user because shell access is disabled.
func ClassifySSHTestOutput(output string, exitCode int) bool {
	if exitCode == 0 {
		return true
	}
	lower := strings.ToLower(output)
	if strings.Contains(lower, "permission denied") {
		return false
	}
	return strings.Contains(lower, "successfully authenticated") ||
		strings.Contains(lower, "welcome to gitlab") ||
		strings.Contains(lower, "logged in as") ||
		strings.Contains(lower, "authenticated via ssh key")
}

func readSSHKeyInfo(dir, name string) (SSHKeyInfo, error) {
	pubPath := filepath.Join(dir, name+".pub")
	pubKey, err := ReadSSHPublicKey(pubPath)
	if err != nil {
		return SSHKeyInfo{}, err
	}
	keyType, comment := parsePublicKeyLine(pubKey)
	info := SSHKeyInfo{
		Name:          name,
		PublicKeyPath: pubPath,
		KeyType:       keyType,
		Comment:       comment,
		PublicKey:     pubKey,
	}
	privPath := filepath.Join(dir, name)
	if st, err := os.Stat(privPath); err == nil && !st.IsDir() {
		info.PrivateKeyPath = privPath
	}
	return info, nil
}

func parsePublicKeyLine(line string) (keyType, comment string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return "", ""
	}
	i := strings.IndexAny(line, " \t")
	if i < 0 {
		return line, ""
	}
	keyType = line[:i]
	rest := strings.TrimLeft(line[i:], " \t")
	j := strings.IndexAny(rest, " \t")
	if j < 0 {
		return keyType, ""
	}
	return keyType, strings.TrimSpace(rest[j:])
}

func sshKeyPriority(name string) int {
	switch name {
	case "id_ed25519":
		return 0
	case "id_rsa":
		return 1
	default:
		return 2
	}
}

func validateSSHKeyName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("SSH key name is required")
	}
	if name == "." || strings.Contains(name, "..") || strings.ContainsAny(name, "/\\\x00") ||
		strings.HasPrefix(name, "-") || hasControlChar(name) {
		return fmt.Errorf("invalid SSH key name %q", name)
	}
	return nil
}

func normalizeSSHTarget(raw string) (displayHost, target string, err error) {
	if raw == "" {
		return "", "", errors.New("SSH host is required")
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", "", errors.New("SSH host must not contain whitespace or control characters")
	}
	if strings.HasPrefix(raw, "-") {
		return "", "", errors.New("SSH host must not start with '-'")
	}

	if user, hostname, ok := strings.Cut(raw, "@"); ok {
		if user == "" || hostname == "" || strings.HasPrefix(hostname, "-") || strings.Contains(hostname, "@") {
			return "", "", fmt.Errorf("invalid SSH target %q", raw)
		}
		if user == "git" {
			return hostname, raw, nil
		}
		return raw, raw, nil
	}
	return raw, "git@" + raw, nil
}
