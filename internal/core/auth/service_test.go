package auth

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"grove/internal/core/gitexec"
)

func setupIsolatedGitEnv(t *testing.T) (*Service, string) {
	t.Helper()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", cfgPath)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	runner := gitexec.NewRunner(2)
	t.Cleanup(runner.Close)
	return NewService(runner), tmp
}

func TestGlobalIdentity(t *testing.T) {
	svc, _ := setupIsolatedGitEnv(t)
	ctx := context.Background()

	// Missing global config file should return empty identity without error.
	got, err := svc.GetGlobalIdentity(ctx)
	if err != nil {
		t.Fatalf("GetGlobalIdentity(empty) error = %v", err)
	}
	if got != (GitIdentity{}) {
		t.Fatalf("GetGlobalIdentity(empty) = %+v, want zero value", got)
	}

	// Unsetting already-absent keys should ignore exit code 5.
	if err := svc.SetGlobalIdentity(ctx, GitIdentity{}); err != nil {
		t.Fatalf("SetGlobalIdentity(unset missing) error = %v", err)
	}

	// Set and trim values.
	if err := svc.SetGlobalIdentity(ctx, GitIdentity{
		Name:  "  Alice Example  ",
		Email: " alice@example.com ",
	}); err != nil {
		t.Fatalf("SetGlobalIdentity(set) error = %v", err)
	}
	got, err = svc.GetGlobalIdentity(ctx)
	if err != nil {
		t.Fatalf("GetGlobalIdentity(after set) error = %v", err)
	}
	want := GitIdentity{Name: "Alice Example", Email: "alice@example.com"}
	if got != want {
		t.Fatalf("GetGlobalIdentity(after set) = %+v, want %+v", got, want)
	}

	// Unset one field while keeping the other.
	if err := svc.SetGlobalIdentity(ctx, GitIdentity{Name: "Alice Example", Email: ""}); err != nil {
		t.Fatalf("SetGlobalIdentity(unset email) error = %v", err)
	}
	got, err = svc.GetGlobalIdentity(ctx)
	if err != nil {
		t.Fatalf("GetGlobalIdentity(after unset email) error = %v", err)
	}
	if got != (GitIdentity{Name: "Alice Example", Email: ""}) {
		t.Fatalf("GetGlobalIdentity(after unset email) = %+v, want Name only", got)
	}

	// Reject control characters.
	if err := svc.SetGlobalIdentity(ctx, GitIdentity{Name: "Alice\nEvil"}); err == nil {
		t.Fatal("SetGlobalIdentity accepted newline in Name")
	}
	if err := svc.SetGlobalIdentity(ctx, GitIdentity{Email: "alice@example.com\x00"}); err == nil {
		t.Fatal("SetGlobalIdentity accepted NUL in Email")
	}
}

func TestDefaultOSCredentialHelper(t *testing.T) {
	tests := map[string]string{
		"darwin":  "osxkeychain",
		"windows": "manager",
		"linux":   "",
		"freebsd": "",
	}
	for goos, want := range tests {
		if got := DefaultOSCredentialHelper(goos); got != want {
			t.Errorf("DefaultOSCredentialHelper(%q) = %q, want %q", goos, got, want)
		}
	}
}

func TestNormalizeHTTPSHost(t *testing.T) {
	valid := []struct {
		raw      string
		protocol string
		host     string
		path     string
	}{
		{"github.com", "https", "github.com", ""},
		{"GitHub.COM", "https", "github.com", ""},
		{"gitlab.example.com:8443", "https", "gitlab.example.com:8443", ""},
		{"https://gitlab.company.com:8443/org", "https", "gitlab.company.com:8443", "org"},
		{"https://gitlab.company.com:8443/org/repo/", "https", "gitlab.company.com:8443", "org/repo"},
		{"http://git.local:3000", "http", "git.local:3000", ""},
		{"https://github.com/", "https", "github.com", ""},
		{"gitlab.example.com/team", "https", "gitlab.example.com", "team"},
		{"https://[::1]:8443/org", "https", "[::1]:8443", "org"},
	}
	for _, tc := range valid {
		proto, host, path, err := NormalizeHTTPSHost(tc.raw)
		if err != nil {
			t.Errorf("NormalizeHTTPSHost(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if proto != tc.protocol || host != tc.host || path != tc.path {
			t.Errorf("NormalizeHTTPSHost(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tc.raw, proto, host, path, tc.protocol, tc.host, tc.path)
		}
	}

	invalid := []string{
		"",
		"   ",
		" github.com",
		"github.com ",
		"git hub.com",
		"github.com\npassword=evil",
		"github.com\r\nhost=evil.com",
		"github.com\x00",
		"ssh://github.com",
		"ftp://github.com",
		"file:///etc/passwd",
		"https://",
		"https:///org",
		"https://:8443",
		"https://github.com:",
		"https://github.com:0",
		"https://github.com:99999",
		"https://github.com:abc",
		"https://user:pass@github.com",
		"git@github.com:org/repo",
		"https://github.com?token=1",
		"https://github.com#frag",
		"-github.com",
		"host=evil.com",
	}
	for _, raw := range invalid {
		if proto, host, path, err := NormalizeHTTPSHost(raw); err == nil {
			t.Errorf("NormalizeHTTPSHost(%q) = (%q, %q, %q), want error", raw, proto, host, path)
		}
	}
}

func TestEnsureCredentialHelper(t *testing.T) {
	svc, _ := setupIsolatedGitEnv(t)
	ctx := context.Background()

	info, err := svc.GetCredentialHelper(ctx)
	if err != nil {
		t.Fatalf("GetCredentialHelper(empty) error = %v", err)
	}
	if info.Helper != "" || info.OSStoreDetected {
		t.Fatalf("GetCredentialHelper(empty) = %+v, want empty", info)
	}

	ensured, err := svc.EnsureCredentialHelper(ctx)
	if err != nil {
		t.Fatalf("EnsureCredentialHelper error = %v", err)
	}
	wantDefault := DefaultOSCredentialHelper(runtime.GOOS)
	if ensured.DefaultHelper != wantDefault || ensured.Helper != wantDefault || ensured.OSStoreDetected != (wantDefault != "") {
		t.Fatalf("EnsureCredentialHelper = %+v, want default %q", ensured, wantDefault)
	}
}

func TestHTTPSCredentialLifecycle(t *testing.T) {
	svc, tmp := setupIsolatedGitEnv(t)
	ctx := context.Background()

	// Check without any helper configured: must return Found=false without prompting.
	res, err := svc.CheckHTTPSCredential(ctx, "github.com")
	if err != nil {
		t.Fatalf("CheckHTTPSCredential(no helper) error = %v", err)
	}
	if res.Found || res.Host != "github.com" || res.Helper != "" {
		t.Fatalf("CheckHTTPSCredential(no helper) = %+v", res)
	}

	// Configure an isolated file-backed store helper inside TempDir so we never touch OS keychain.
	storeFile := filepath.ToSlash(filepath.Join(tmp, "git-credentials"))
	helperValue := "store --file=" + storeFile
	if _, err := svc.runner.Run(ctx, "", "config", "--global", "credential.helper", helperValue); err != nil {
		t.Fatalf("configure test store helper: %v", err)
	}

	info, err := svc.GetCredentialHelper(ctx)
	if err != nil {
		t.Fatalf("GetCredentialHelper error = %v", err)
	}
	if !info.OSStoreDetected || info.Helper != helperValue {
		t.Fatalf("GetCredentialHelper = %+v, want helper %q", info, helperValue)
	}

	// Check before save: must return Found=false without error or prompt.
	res, err = svc.CheckHTTPSCredential(ctx, "https://gitlab.company.com:8443/org")
	if err != nil {
		t.Fatalf("CheckHTTPSCredential(before save) error = %v", err)
	}
	if res.Found || res.Host != "gitlab.company.com:8443" || res.Helper != helperValue {
		t.Fatalf("CheckHTTPSCredential(before save) = %+v", res)
	}

	// Reject protocol injection attempts.
	for _, bad := range []HTTPSCredential{
		{Host: "github.com", Username: "", Secret: "tok"},
		{Host: "github.com", Username: "alice", Secret: ""},
		{Host: "github.com", Username: "alice\npassword=evil", Secret: "tok"},
		{Host: "github.com", Username: "alice", Secret: "tok\r\nhost=evil.com"},
		{Host: "github.com", Username: "alice", Secret: "tok\x00"},
		{Host: "ssh://github.com", Username: "alice", Secret: "tok"},
	} {
		if err := svc.SaveHTTPSCredential(ctx, bad); err == nil {
			t.Errorf("SaveHTTPSCredential(%+v) succeeded, want error", bad)
		}
	}

	// Save credential.
	if err := svc.SaveHTTPSCredential(ctx, HTTPSCredential{
		Host:     "https://gitlab.company.com:8443/org",
		Username: "alice",
		Secret:   "glpat-super-secret-123",
	}); err != nil {
		t.Fatalf("SaveHTTPSCredential error = %v", err)
	}

	// Check after save: finds username, never exposes secret.
	res, err = svc.CheckHTTPSCredential(ctx, "gitlab.company.com:8443")
	if err != nil {
		t.Fatalf("CheckHTTPSCredential(after save) error = %v", err)
	}
	if !res.Found || res.Username != "alice" || res.Host != "gitlab.company.com:8443" || res.Helper != helperValue {
		t.Fatalf("CheckHTTPSCredential(after save) = %+v", res)
	}

	// Delete rejects control chars in username.
	if err := svc.DeleteHTTPSCredential(ctx, "gitlab.company.com:8443", "alice\n"); err == nil {
		t.Fatal("DeleteHTTPSCredential accepted newline in username")
	}

	// Delete credential and verify gone.
	if err := svc.DeleteHTTPSCredential(ctx, "https://gitlab.company.com:8443/org", "alice"); err != nil {
		t.Fatalf("DeleteHTTPSCredential error = %v", err)
	}
	res, err = svc.CheckHTTPSCredential(ctx, "gitlab.company.com:8443")
	if err != nil {
		t.Fatalf("CheckHTTPSCredential(after delete) error = %v", err)
	}
	if res.Found {
		t.Fatalf("CheckHTTPSCredential(after delete) = %+v, want Found=false", res)
	}
}

func TestListSSHKeysAndReadPublicKey(t *testing.T) {
	// Non-existent directory returns empty slice without error.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	keys, err := ListSSHKeys(missingDir)
	if err != nil {
		t.Fatalf("ListSSHKeys(missing) error = %v", err)
	}
	if len(keys) != 0 {
		t.Fatalf("ListSSHKeys(missing) len = %d, want 0", len(keys))
	}

	sshDir := t.TempDir()
	writeFile := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(sshDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("work_key.pub", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIWork work@corp.example\n")
	writeFile("id_rsa.pub", "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQRsa Alice Smith <alice@example.com>\n")
	writeFile("id_rsa", "PRIVATE KEY")
	writeFile("id_ed25519.pub", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMain\n")
	writeFile("id_ed25519", "PRIVATE KEY")
	writeFile("alpha.pub", "ecdsa-sha2-nistp256 AAAAE2VjZHNh alpha@example.com\n")
	writeFile("known_hosts", "github.com ssh-ed25519 AAAA...\n")
	if err := os.Mkdir(filepath.Join(sshDir, "subdir.pub"), 0o700); err != nil {
		t.Fatal(err)
	}

	keys, err = ListSSHKeys(sshDir)
	if err != nil {
		t.Fatalf("ListSSHKeys error = %v", err)
	}
	wantOrder := []string{"id_ed25519", "id_rsa", "alpha", "work_key"}
	if len(keys) != len(wantOrder) {
		t.Fatalf("ListSSHKeys len = %d, want %d (%+v)", len(keys), len(wantOrder), keys)
	}
	for i, wantName := range wantOrder {
		if keys[i].Name != wantName {
			t.Errorf("keys[%d].Name = %q, want %q", i, keys[i].Name, wantName)
		}
	}

	if keys[0].PrivateKeyPath != filepath.Join(sshDir, "id_ed25519") || keys[0].KeyType != "ssh-ed25519" || keys[0].Comment != "" {
		t.Errorf("keys[0] = %+v", keys[0])
	}
	if keys[1].Comment != "Alice Smith <alice@example.com>" || keys[1].KeyType != "ssh-rsa" {
		t.Errorf("keys[1] = %+v", keys[1])
	}
	if keys[3].PrivateKeyPath != "" || keys[3].Comment != "work@corp.example" {
		t.Errorf("keys[3] (missing private key) = %+v", keys[3])
	}

	// ReadSSHPublicKey enforces bounded size (16 KiB).
	hugePath := filepath.Join(t.TempDir(), "huge.pub")
	if err := os.WriteFile(hugePath, []byte(strings.Repeat("A", maxSSHPublicKeyBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSSHPublicKey(hugePath); err == nil {
		t.Fatal("ReadSSHPublicKey accepted oversized file")
	}
}

func TestGenerateSSHKey(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "ssh")

	// Validate unsafe key names before invoking ssh-keygen.
	for _, bad := range []string{"../evil", "a/b", `a\b`, "-flag", ".", "..", "bad\x00name", "bad\nname"} {
		if _, err := GenerateSSHKey(ctx, GenerateSSHKeyOptions{Name: bad, Dir: dir}); err == nil {
			t.Errorf("GenerateSSHKey(%q) succeeded, want error", bad)
		}
	}

	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed")
	}

	info, err := GenerateSSHKey(ctx, GenerateSSHKeyOptions{
		Comment: "dev@grove.test",
		Dir:     dir,
	})
	if err != nil {
		t.Fatalf("GenerateSSHKey error = %v", err)
	}
	if info.Name != "id_ed25519" || info.KeyType != "ssh-ed25519" || info.Comment != "dev@grove.test" {
		t.Fatalf("GenerateSSHKey info = %+v", info)
	}
	if info.PrivateKeyPath == "" || info.PublicKeyPath == "" || !strings.HasPrefix(info.PublicKey, "ssh-ed25519 ") {
		t.Fatalf("GenerateSSHKey paths/pubkey invalid: %+v", info)
	}

	// Refuse overwrite unless Overwrite=true.
	if _, err := GenerateSSHKey(ctx, GenerateSSHKeyOptions{Comment: "other@grove.test", Dir: dir}); err == nil {
		t.Fatal("GenerateSSHKey overwrote existing key without Overwrite=true")
	}

	// Overwrite=true replaces cleanly without blocking.
	replaced, err := GenerateSSHKey(ctx, GenerateSSHKeyOptions{
		Comment:   "replaced@grove.test",
		Overwrite: true,
		Dir:       dir,
	})
	if err != nil {
		t.Fatalf("GenerateSSHKey(Overwrite=true) error = %v", err)
	}
	if replaced.Comment != "replaced@grove.test" || replaced.PublicKey == info.PublicKey {
		t.Fatalf("GenerateSSHKey(Overwrite=true) did not regenerate key: %+v", replaced)
	}
}

func TestClassifySSHTestOutput(t *testing.T) {
	tests := []struct {
		name     string
		output   string
		exitCode int
		want     bool
	}{
		{
			name:     "exit zero",
			output:   "",
			exitCode: 0,
			want:     true,
		},
		{
			name:     "GitHub greeting exit 1",
			output:   "Hi alice! You've successfully authenticated, but GitHub does not provide shell access.",
			exitCode: 1,
			want:     true,
		},
		{
			name:     "GitLab greeting exit 0",
			output:   "Welcome to GitLab, @alice!",
			exitCode: 0,
			want:     true,
		},
		{
			name:     "GitLab greeting exit 1",
			output:   "Welcome to GitLab, @alice!",
			exitCode: 1,
			want:     true,
		},
		{
			name:     "Gitea greeting exit 1",
			output:   "Hi there, alice! You've successfully authenticated with the key named laptop, but Gitea does not provide shell access.",
			exitCode: 1,
			want:     true,
		},
		{
			name:     "Bitbucket authenticated via ssh key",
			output:   "authenticated via ssh key.\n\nYou can use git to connect to Bitbucket. Shell access is disabled",
			exitCode: 1,
			want:     true,
		},
		{
			name:     "Bitbucket logged in as",
			output:   "logged in as alice.\n\nYou can use git or hg to connect to Bitbucket.",
			exitCode: 1,
			want:     true,
		},
		{
			name:     "Permission denied",
			output:   "git@github.com: Permission denied (publickey).",
			exitCode: 255,
			want:     false,
		},
		{
			name:     "Connection refused",
			output:   "ssh: connect to host github.com port 22: Connection refused",
			exitCode: 255,
			want:     false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifySSHTestOutput(tc.output, tc.exitCode); got != tc.want {
				t.Errorf("ClassifySSHTestOutput(%q, %d) = %v, want %v", tc.output, tc.exitCode, got, tc.want)
			}
		})
	}
}

func TestNormalizeSSHTarget(t *testing.T) {
	valid := []struct {
		raw         string
		displayHost string
		target      string
	}{
		{"github.com", "github.com", "git@github.com"},
		{"git@github.com", "github.com", "git@github.com"},
		{"alice@gitlab.example.com", "alice@gitlab.example.com", "alice@gitlab.example.com"},
	}
	for _, tc := range valid {
		host, target, err := normalizeSSHTarget(tc.raw)
		if err != nil {
			t.Errorf("normalizeSSHTarget(%q) error = %v", tc.raw, err)
			continue
		}
		if host != tc.displayHost || target != tc.target {
			t.Errorf("normalizeSSHTarget(%q) = (%q, %q), want (%q, %q)", tc.raw, host, target, tc.displayHost, tc.target)
		}
	}

	for _, bad := range []string{"", "-oProxyCommand=id", "git@-evil", "git@", "@github.com", "a@b@c", "git hub.com", "github.com\n", "github.com\x00"} {
		if _, _, err := normalizeSSHTarget(bad); err == nil {
			t.Errorf("normalizeSSHTarget(%q) succeeded, want error", bad)
		}
	}
}
