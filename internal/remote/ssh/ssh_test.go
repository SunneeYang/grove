package ssh

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"grove/internal/config"
	"grove/internal/remote/rpc"
)

type recordedCall struct {
	kind  string // "run" | "start"
	name  string
	args  []string
	stdin []byte
}

type fakeRunner struct {
	mu      sync.Mutex
	calls   []recordedCall
	onRun   func(ctx context.Context, name string, args []string, stdin []byte) (CommandResult, error)
	onStart func(ctx context.Context, name string, args []string) (*SessionPipe, error)
}

func (f *fakeRunner) Run(ctx context.Context, name string, args []string, stdin io.Reader) (CommandResult, error) {
	var in []byte
	if stdin != nil {
		var err error
		in, err = io.ReadAll(stdin)
		if err != nil {
			return CommandResult{}, err
		}
	}
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{kind: "run", name: name, args: slices.Clone(args), stdin: in})
	fn := f.onRun
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, name, args, in)
	}
	return CommandResult{}, nil
}

func (f *fakeRunner) Start(ctx context.Context, name string, args []string) (*SessionPipe, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{kind: "start", name: name, args: slices.Clone(args)})
	fn := f.onStart
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, name, args)
	}
	return newDummyPipe("dummy stderr\n"), nil
}

func (f *fakeRunner) snapshotCalls() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func newDummyPipe(stderrText string) *SessionPipe {
	c1, c2 := net.Pipe()
	return NewSessionPipe(c1, c1, strings.NewReader(stderrText), func() error { return c2.Close() }, func() error { return c2.Close() })
}

type fakePrompter struct {
	mu              sync.Mutex
	uploadCalls     []UploadConsentRequest
	startCalls      []StartConsentRequest
	upgradeCalls    []UpgradeConsentRequest
	uploadDecision  bool
	uploadErr       error
	startDecision   StartConsentDecision
	startErr        error
	upgradeDecision UpgradeDecision
	upgradeErr      error
}

func (p *fakePrompter) ConfirmUpload(_ context.Context, req UploadConsentRequest) (bool, error) {
	p.mu.Lock()
	p.uploadCalls = append(p.uploadCalls, req)
	dec, err := p.uploadDecision, p.uploadErr
	p.mu.Unlock()
	return dec, err
}

func (p *fakePrompter) ConfirmStart(_ context.Context, req StartConsentRequest) (StartConsentDecision, error) {
	p.mu.Lock()
	p.startCalls = append(p.startCalls, req)
	dec, err := p.startDecision, p.startErr
	p.mu.Unlock()
	return dec, err
}

func (p *fakePrompter) ConfirmUpgrade(_ context.Context, req UpgradeConsentRequest) (UpgradeDecision, error) {
	p.mu.Lock()
	p.upgradeCalls = append(p.upgradeCalls, req)
	dec, err := p.upgradeDecision, p.upgradeErr
	p.mu.Unlock()
	return dec, err
}

func assertDelimiterBeforeTarget(t *testing.T, args []string, target string) {
	t.Helper()
	idx := slices.Index(args, "--")
	if idx < 0 {
		t.Fatalf("missing '--' delimiter in ssh args: %v", args)
	}
	if idx+1 >= len(args) || args[idx+1] != target {
		t.Fatalf("expected target %q immediately after '--' in %v", target, args)
	}
	for _, a := range args {
		if strings.Contains(strings.ToLower(a), "stricthostkeychecking=no") {
			t.Fatalf("forbidden StrictHostKeyChecking=no in ssh args: %v", args)
		}
	}
}

func makeTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestValidateTargetAndDelimiterSafety(t *testing.T) {
	badTargets := []string{
		"",
		"-oProxyCommand=evil",
		"-Jjump",
		"dev@host withspace",
		"dev@host\tfoo",
		"dev@host\nfoo",
		"dev@host\x00foo",
		"dev@host\x7f",
	}
	for _, target := range badTargets {
		if err := ValidateTarget(target); !errors.Is(err, ErrInvalidTarget) {
			t.Errorf("ValidateTarget(%q) = %v, want ErrInvalidTarget", target, err)
		}
	}

	if err := ValidateTarget("dev@linux-build-01"); err != nil {
		t.Fatalf("ValidateTarget valid target failed: %v", err)
	}

	args, err := sshArgs([]string{"-o", "BatchMode=yes"}, "dev@linux-build-01", "uname -sm")
	if err != nil {
		t.Fatalf("sshArgs failed: %v", err)
	}
	assertDelimiterBeforeTarget(t, args, "dev@linux-build-01")

	if _, err := sshArgs([]string{"-o", "StrictHostKeyChecking=no"}, "dev@linux-build-01", "uname -sm"); !errors.Is(err, ErrUnsafeSSHOptions) {
		t.Fatalf("expected ErrUnsafeSSHOptions for StrictHostKeyChecking=no, got %v", err)
	}

	if err := ValidateRemoteBin("/usr/bin/grove\x00evil"); !errors.Is(err, ErrInvalidRemoteBin) {
		t.Fatalf("expected ErrInvalidRemoteBin, got %v", err)
	}
	if err := ValidateUploadSource("http://mirror.internal/grove.tar.gz"); !errors.Is(err, ErrInsecureUploadSource) {
		t.Fatalf("expected ErrInsecureUploadSource for http://, got %v", err)
	}
	if err := ValidateUploadSource("https://mirror.internal/grove/v0.5.0"); err != nil {
		t.Fatalf("expected valid https upload_source, got %v", err)
	}
	if err := ValidateUploadSource("/tmp/grove-cli-v0.5.0-linux-amd64.tar.gz"); err != nil {
		t.Fatalf("expected valid local upload_source, got %v", err)
	}
}

func TestProbeRejectsNonLinuxHosts(t *testing.T) {
	cases := []struct {
		name  string
		uname string
		want  string
	}{
		{name: "macOS Darwin", uname: "Darwin arm64\n", want: "Darwin"},
		{name: "Windows MINGW", uname: "MINGW64_NT-10.0-22631 x86_64\n", want: "MINGW64_NT-10.0-22631"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{
				onRun: func(_ context.Context, _ string, args []string, _ []byte) (CommandResult, error) {
					assertDelimiterBeforeTarget(t, args, "dev@peer-box")
					return CommandResult{Stdout: []byte(tc.uname)}, nil
				},
			}
			b := &Bootstrapper{ClientVersion: "0.5.0", Runner: runner}
			_, err := b.Probe(context.Background(), config.HostConfig{
				ID:        "peer-box",
				Kind:      config.HostKindSSH,
				SSHTarget: "dev@peer-box",
			})
			if !errors.Is(err, ErrNonLinuxHost) {
				t.Fatalf("Probe() error = %v, want ErrNonLinuxHost", err)
			}
			var nlErr *NonLinuxHostError
			if !errors.As(err, &nlErr) || nlErr.OS != tc.want {
				t.Fatalf("expected NonLinuxHostError OS=%q, got %#v", tc.want, err)
			}
			if !strings.Contains(err.Error(), "Peer mode") {
				t.Fatalf("expected Peer mode guidance in error: %v", err)
			}
			// Must stop immediately after uname -sm without issuing further commands.
			if got := len(runner.snapshotCalls()); got != 1 {
				t.Fatalf("expected 1 read-only command, got %d", got)
			}
		})
	}
}

func TestProbeHighestVersionResolutionWins(t *testing.T) {
	runner := &fakeRunner{
		onRun: func(_ context.Context, _ string, args []string, _ []byte) (CommandResult, error) {
			assertDelimiterBeforeTarget(t, args, "dev@build-01")
			cmd := args[len(args)-1]
			switch {
			case cmd == "uname -sm":
				return CommandResult{Stdout: []byte("Linux aarch64\n")}, nil
			case strings.Contains(cmd, "command -v grove"):
				// Intentionally return /usr/local/bin/grove BEFORE ~/.grove/bin/grove-v0.5.0
				// to verify highest semver always wins regardless of discovery order.
				out := strings.Join([]string{
					"BIN:/usr/local/bin/grove",
					"BIN:/home/dev/.grove/bin/grove-v0.5.0",
					"BIN:/home/dev/.grove/bin/grove-v0.3.1",
				}, "\n") + "\n"
				return CommandResult{Stdout: []byte(out)}, nil
			case strings.Contains(cmd, "/usr/local/bin/grove") && strings.Contains(cmd, "remote-serve --protocol-info"):
				return CommandResult{Stdout: []byte(`{"version":"0.4.0","protocol_version":1}`)}, nil
			case strings.Contains(cmd, "grove-v0.5.0") && strings.Contains(cmd, "remote-serve --protocol-info"):
				return CommandResult{Stdout: []byte(`{"version":"0.5.0","protocol_version":1}`)}, nil
			case strings.Contains(cmd, "grove-v0.3.1") && strings.Contains(cmd, "remote-serve --protocol-info"):
				return CommandResult{Stdout: []byte(`{"version":"0.3.1","protocol_version":1}`)}, nil
			default:
				t.Fatalf("unexpected remote command: %s", cmd)
				return CommandResult{}, nil
			}
		},
	}

	b := &Bootstrapper{ClientVersion: "0.5.0", ClientProtocol: 1, Runner: runner}
	res, err := b.Probe(context.Background(), config.HostConfig{
		ID:        "build-01",
		Kind:      config.HostKindSSH,
		SSHTarget: "dev@build-01",
	})
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if res.OS != "linux" || res.Arch != "arm64" {
		t.Fatalf("unexpected OS/Arch: %+v", res)
	}
	if res.ResolvedBin != "/home/dev/.grove/bin/grove-v0.5.0" {
		t.Fatalf("ResolvedBin = %q, want /home/dev/.grove/bin/grove-v0.5.0", res.ResolvedBin)
	}
	if res.DiskVersion != "0.5.0" || res.DiskProtocol != 1 {
		t.Fatalf("unexpected disk version/proto: %+v", res)
	}
}

func TestCompareSemver(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"0.5.0", "v0.5.0", 0},
		{"v0.5.0", "0.4.9", 1},
		{"0.4.0", "0.5.0", -1},
		{"0.5.0-rc.1", "0.5.0", -1},
		{"0.5.0-rc.2", "0.5.0-rc.1", 1},
		{"1.0.0", "0.99.99", 1},
	}
	for _, tc := range tests {
		if got := CompareSemver(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareSemver(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestConsentDeclinedExecutesZeroUploadAndStartCommands(t *testing.T) {
	t.Run("missing binary upload declined", func(t *testing.T) {
		runner := &fakeRunner{
			onRun: func(_ context.Context, _ string, args []string, _ []byte) (CommandResult, error) {
				cmd := args[len(args)-1]
				switch {
				case cmd == "uname -sm":
					return CommandResult{Stdout: []byte("Linux x86_64\n")}, nil
				case strings.Contains(cmd, "command -v grove"):
					return CommandResult{Stdout: nil}, nil
				default:
					t.Fatalf("forbidden write/upload command executed after consent declined: %s", cmd)
					return CommandResult{}, nil
				}
			},
			onStart: func(_ context.Context, _ string, args []string) (*SessionPipe, error) {
				t.Fatalf("forbidden start command executed after consent declined: %v", args)
				return nil, errors.New("should not start")
			},
		}

		prompter := &fakePrompter{uploadDecision: false}
		b := &Bootstrapper{ClientVersion: "0.5.0", ClientProtocol: 1, Runner: runner, Prompter: prompter}
		_, err := b.Connect(context.Background(), config.HostConfig{
			ID:        "clean-linux",
			Name:      "Clean Linux",
			Kind:      config.HostKindSSH,
			SSHTarget: "dev@clean-linux",
		})
		if !errors.Is(err, ErrConsentDeclined) {
			t.Fatalf("Connect() error = %v, want ErrConsentDeclined", err)
		}
		if len(prompter.uploadCalls) != 1 {
			t.Fatalf("expected 1 upload prompt, got %d", len(prompter.uploadCalls))
		}
		if prompter.uploadCalls[0].Destination != "~/.grove/bin/grove-v0.5.0" {
			t.Fatalf("unexpected destination in prompt: %+v", prompter.uploadCalls[0])
		}
		for _, c := range runner.snapshotCalls() {
			if c.kind == "start" || len(c.stdin) > 0 {
				t.Fatalf("unexpected non-readonly call: %+v", c)
			}
		}
	})

	t.Run("nil prompter fails closed with ErrConsentRequired", func(t *testing.T) {
		runner := &fakeRunner{
			onRun: func(_ context.Context, _ string, args []string, _ []byte) (CommandResult, error) {
				cmd := args[len(args)-1]
				switch {
				case cmd == "uname -sm":
					return CommandResult{Stdout: []byte("Linux x86_64\n")}, nil
				case strings.Contains(cmd, "command -v grove"):
					return CommandResult{Stdout: []byte("BIN:/usr/local/bin/grove\n")}, nil
				case strings.Contains(cmd, "remote-serve --protocol-info"):
					return CommandResult{Stdout: []byte(`{"version":"0.5.0","protocol_version":1}`)}, nil
				default:
					t.Fatalf("unexpected command: %s", cmd)
					return CommandResult{}, nil
				}
			},
			onStart: func(_ context.Context, _ string, args []string) (*SessionPipe, error) {
				t.Fatalf("must not start session when prompter is nil: %v", args)
				return nil, nil
			},
		}
		b := &Bootstrapper{ClientVersion: "0.5.0", ClientProtocol: 1, Runner: runner, Prompter: nil}
		_, err := b.Connect(context.Background(), config.HostConfig{
			ID:             "linux-1",
			Kind:           config.HostKindSSH,
			SSHTarget:      "dev@linux-1",
			AllowAutoStart: false,
		})
		if !errors.Is(err, ErrConsentRequired) {
			t.Fatalf("Connect() error = %v, want ErrConsentRequired", err)
		}
	})
}

func TestAllowAutoStartSkipsRoutineStartOnly(t *testing.T) {
	t.Run("skips ConfirmStart when binary is current", func(t *testing.T) {
		runner := &fakeRunner{
			onRun: func(_ context.Context, _ string, args []string, _ []byte) (CommandResult, error) {
				cmd := args[len(args)-1]
				switch {
				case cmd == "uname -sm":
					return CommandResult{Stdout: []byte("Linux x86_64\n")}, nil
				case strings.Contains(cmd, "command -v grove"):
					return CommandResult{Stdout: []byte("BIN:/home/dev/.grove/bin/grove-v0.5.0\n")}, nil
				case strings.Contains(cmd, "remote-serve --protocol-info"):
					return CommandResult{Stdout: []byte(`{"version":"0.5.0","protocol_version":1}`)}, nil
				default:
					t.Fatalf("unexpected command: %s", cmd)
					return CommandResult{}, nil
				}
			},
			onStart: func(_ context.Context, _ string, args []string) (*SessionPipe, error) {
				assertDelimiterBeforeTarget(t, args, "dev@linux-1")
				remoteCmd := args[len(args)-1]
				if !strings.Contains(remoteCmd, "remote-serve --stdio") {
					t.Fatalf("expected remote-serve --stdio, got %q", remoteCmd)
				}
				if strings.Contains(remoteCmd, "/home/dev/secret-root") {
					t.Fatalf("roots must NEVER be passed in shell args: %q", remoteCmd)
				}
				return newDummyPipe(""), nil
			},
		}
		prompter := &fakePrompter{}
		b := &Bootstrapper{ClientVersion: "0.5.0", ClientProtocol: 1, Runner: runner, Prompter: prompter}
		res, err := b.Connect(context.Background(), config.HostConfig{
			ID:             "linux-1",
			Kind:           config.HostKindSSH,
			SSHTarget:      "dev@linux-1",
			Roots:          []string{"/home/dev/secret-root"},
			AllowAutoStart: true,
		})
		if err != nil {
			t.Fatalf("Connect() failed: %v", err)
		}
		defer res.Pipe.Close()
		if len(prompter.startCalls) != 0 {
			t.Fatalf("expected ConfirmStart to be skipped when AllowAutoStart=true, got %d calls", len(prompter.startCalls))
		}
	})

	t.Run("still prompts on upload even with AllowAutoStart=true", func(t *testing.T) {
		runner := &fakeRunner{
			onRun: func(_ context.Context, _ string, args []string, _ []byte) (CommandResult, error) {
				cmd := args[len(args)-1]
				if cmd == "uname -sm" {
					return CommandResult{Stdout: []byte("Linux x86_64\n")}, nil
				}
				return CommandResult{}, nil
			},
		}
		prompter := &fakePrompter{uploadDecision: false}
		b := &Bootstrapper{ClientVersion: "0.5.0", ClientProtocol: 1, Runner: runner, Prompter: prompter}
		_, err := b.Connect(context.Background(), config.HostConfig{
			ID:             "linux-2",
			Kind:           config.HostKindSSH,
			SSHTarget:      "dev@linux-2",
			AllowAutoStart: true,
		})
		if !errors.Is(err, ErrConsentDeclined) {
			t.Fatalf("Connect() error = %v, want ErrConsentDeclined", err)
		}
		if len(prompter.uploadCalls) != 1 {
			t.Fatalf("AllowAutoStart=true must NOT skip ConfirmUpload; got %d calls", len(prompter.uploadCalls))
		}
	})

	t.Run("still prompts on upgrade even with AllowAutoStart=true", func(t *testing.T) {
		runner := &fakeRunner{
			onRun: func(_ context.Context, _ string, args []string, _ []byte) (CommandResult, error) {
				cmd := args[len(args)-1]
				switch {
				case cmd == "uname -sm":
					return CommandResult{Stdout: []byte("Linux x86_64\n")}, nil
				case strings.Contains(cmd, "command -v grove"):
					return CommandResult{Stdout: []byte("BIN:/usr/local/bin/grove\n")}, nil
				case strings.Contains(cmd, "remote-serve --protocol-info"):
					return CommandResult{Stdout: []byte(`{"version":"0.4.0","protocol_version":1}`)}, nil
				default:
					return CommandResult{}, nil
				}
			},
		}
		prompter := &fakePrompter{upgradeDecision: UpgradeDecisionCancel}
		b := &Bootstrapper{ClientVersion: "0.5.0", ClientProtocol: 1, Runner: runner, Prompter: prompter}
		_, err := b.Connect(context.Background(), config.HostConfig{
			ID:             "linux-3",
			Kind:           config.HostKindSSH,
			SSHTarget:      "dev@linux-3",
			AllowAutoStart: true,
		})
		if !errors.Is(err, ErrConsentDeclined) {
			t.Fatalf("Connect() error = %v, want ErrConsentDeclined", err)
		}
		if len(prompter.upgradeCalls) != 1 {
			t.Fatalf("AllowAutoStart=true must NOT skip ConfirmUpgrade; got %d calls", len(prompter.upgradeCalls))
		}
	})
}

func TestEd25519VerificationAndHTTPSArtifactResolution(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	fakeBin := []byte("#!/bin/sh\necho grove-linux-amd64\n")
	archiveName := "grove-cli-v0.5.0-linux-amd64.tar.gz"
	archiveBytes := makeTarGz(t, map[string][]byte{"grove": fakeBin})
	sum := sha256.Sum256(archiveBytes)
	sumsTxt := []byte(fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), archiveName))
	sig := ed25519.Sign(priv, sumsTxt)

	// Direct verification tests.
	if err := VerifyChecksumsSignature(sumsTxt, sig, pub); err != nil {
		t.Fatalf("VerifyChecksumsSignature valid failed: %v", err)
	}
	if err := VerifyFileSHA256(archiveBytes, hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("VerifyFileSHA256 valid failed: %v", err)
	}

	// Tampered checksums rejected.
	tamperedSums := bytes.ReplaceAll(sumsTxt, []byte("0.5.0"), []byte("0.5.1"))
	if err := VerifyChecksumsSignature(tamperedSums, sig, pub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature on tampered sums, got %v", err)
	}

	// Tampered binary rejected.
	tamperedArchive := append(slices.Clone(archiveBytes), 0x00)
	if err := VerifyFileSHA256(tamperedArchive, hex.EncodeToString(sum[:])); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch on tampered archive, got %v", err)
	}

	// End-to-end HTTPS TLS server test: valid, tampered binary, tampered signature, and http:// rejection.
	var serveArchive, serveSums, serveSig []byte
	serveArchive, serveSums, serveSig = archiveBytes, sumsTxt, sig

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "SHA256SUMS.txt":
			_, _ = w.Write(serveSums)
		case "SHA256SUMS.txt.sig":
			_, _ = w.Write(serveSig)
		case archiveName:
			_, _ = w.Write(serveArchive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	b := &Bootstrapper{
		ClientVersion:    "0.5.0",
		ClientProtocol:   1,
		HTTPClient:       srv.Client(),
		ReleasePublicKey: pub,
		ReleaseBaseURL:   srv.URL,
		CacheDir:         cacheDir,
	}

	// 1) Valid HTTPS download succeeds and populates cache.
	gotBin, err := b.resolveArtifact(context.Background(), config.HostConfig{SSHTarget: "dev@h"}, "amd64")
	if err != nil {
		t.Fatalf("resolveArtifact valid HTTPS failed: %v", err)
	}
	if !bytes.Equal(gotBin, fakeBin) {
		t.Fatalf("extracted binary mismatch: got %q, want %q", gotBin, fakeBin)
	}
	cachedPath := filepath.Join(cacheDir, "v0.5.0", "grove-linux-amd64")
	if _, err := os.Stat(cachedPath); err != nil {
		t.Fatalf("expected cached binary at %s: %v", cachedPath, err)
	}

	// 2) Tampered binary from custom HTTPS mirror is rejected by SHA-256 check.
	serveArchive = append(slices.Clone(archiveBytes), 'X')
	_, err = b.resolveArtifact(context.Background(), config.HostConfig{
		SSHTarget:    "dev@h",
		UploadSource: srv.URL + "/v0.5.0",
	}, "amd64")
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch for tampered HTTPS archive, got %v", err)
	}
	serveArchive = archiveBytes

	// 3) Bad Ed25519 signature is rejected before archive download.
	badSig := slices.Clone(sig)
	badSig[0] ^= 0xff
	serveSig = badSig
	_, err = b.resolveArtifact(context.Background(), config.HostConfig{
		SSHTarget:    "dev@h",
		UploadSource: srv.URL + "/v0.5.0",
	}, "amd64")
	if !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for bad signature, got %v", err)
	}
	serveSig = sig

	// 4) Plain http:// mirror is explicitly rejected.
	_, err = b.resolveArtifact(context.Background(), config.HostConfig{
		SSHTarget:    "dev@h",
		UploadSource: "http://insecure.mirror.local/v0.5.0",
	}, "amd64")
	if !errors.Is(err, ErrInsecureUploadSource) {
		t.Fatalf("expected ErrInsecureUploadSource for http:// mirror, got %v", err)
	}
}

func TestSelfVsSystemdDaemonUpgradePlansAndGracefulSequence(t *testing.T) {
	// Plan check: self vs systemd daemon.
	selfProbe := ProbeResult{
		OS:             "linux",
		Arch:           "amd64",
		ResolvedBin:    "/home/dev/.grove/bin/grove-v0.4.0",
		DiskVersion:    "0.4.0",
		DiskProtocol:   1,
		DaemonRunning:  true,
		DaemonVersion:  "0.4.0",
		DaemonProtocol: 1,
		DaemonManaged:  DaemonManagedSelf,
		DaemonRoots:    []string{"/home/dev/work"},
		SocketPath:     "/home/dev/.grove/run/grove.sock",
	}
	selfPlan := Plan(selfProbe, "0.5.0", 1, true, "/home/dev/work")
	if selfPlan.Action != PlanOfferUpgrade || !selfPlan.CanRestartDaemon || selfPlan.BypassSystemdDaemon {
		t.Fatalf("unexpected self daemon upgrade plan: %+v", selfPlan)
	}

	systemdProbe := selfProbe
	systemdProbe.DaemonManaged = DaemonManagedSystemd
	systemdPlan := Plan(systemdProbe, "0.5.0", 1, true, "/home/dev/work")
	if systemdPlan.Action != PlanOfferUpgrade || systemdPlan.CanRestartDaemon || !systemdPlan.BypassSystemdDaemon {
		t.Fatalf("unexpected systemd daemon upgrade plan: %+v", systemdPlan)
	}

	// End-to-end self-managed daemon upgrade: verify exact ordering:
	// 1) atomic upload -> 2) self-check new binary -> 3) rpc.MethodDaemonShutdown -> 4) start new daemon -> 5) verify new daemon -> 6) steady-state stdio.
	t.Run("self daemon graceful shutdown only after self-check passes", func(t *testing.T) {
		cacheDir := t.TempDir()
		binPayload := []byte("ELF-fake-v0.5.0-binary")
		if err := writeFileAtomic(filepath.Join(cacheDir, "v0.5.0", "grove-linux-amd64"), binPayload, 0o700); err != nil {
			t.Fatal(err)
		}

		var mu sync.Mutex
		var timeline []string
		record := func(step string) {
			mu.Lock()
			timeline = append(timeline, step)
			mu.Unlock()
		}

		daemonUpgraded := false
		runner := &fakeRunner{
			onRun: func(ctx context.Context, _ string, args []string, stdin []byte) (CommandResult, error) {
				if ctx.Done() == nil {
					t.Fatal("short SSH command lost cancellation")
				}
				assertDelimiterBeforeTarget(t, args, "dev@build-01")
				cmd := args[len(args)-1]
				switch {
				case cmd == "uname -sm":
					return CommandResult{Stdout: []byte("Linux x86_64\n")}, nil
				case strings.Contains(cmd, "command -v grove"):
					return CommandResult{Stdout: []byte("BIN:/home/dev/.grove/bin/grove-v0.4.0\nSOCK:/home/dev/.grove/run/grove.sock\n")}, nil
				case strings.Contains(cmd, "grove-v0.4.0") && strings.Contains(cmd, "--protocol-info") && strings.Contains(cmd, "--socket"):
					info, _ := json.Marshal(rpc.ProtocolInfo{
						Version:         "0.4.0",
						ProtocolVersion: 1,
						DaemonManaged:   DaemonManagedSelf,
						SocketPath:      "/home/dev/.grove/run/grove.sock",
						Roots:           []string{"/home/dev/work"},
					})
					return CommandResult{Stdout: info}, nil
				case strings.Contains(cmd, "grove-v0.4.0") && strings.Contains(cmd, "--protocol-info"):
					return CommandResult{Stdout: []byte(`{"version":"0.4.0","protocol_version":1}`)}, nil
				case strings.Contains(cmd, "mv -f ~/.grove/bin/.grove-v0.5.0.tmp.$$ ~/.grove/bin/grove-v0.5.0"):
					if !bytes.Equal(stdin, binPayload) {
						t.Fatalf("uploaded payload mismatch")
					}
					record("upload")
					return CommandResult{}, nil
				case strings.Contains(cmd, "grove-v0.5.0") && strings.Contains(cmd, "--daemon"):
					record("start_new_daemon")
					daemonUpgraded = true
					return CommandResult{}, nil
				case strings.Contains(cmd, "grove-v0.5.0") && strings.Contains(cmd, "--protocol-info") && strings.Contains(cmd, "--socket"):
					if !daemonUpgraded {
						return CommandResult{}, errors.New("not running yet")
					}
					record("verify_new_daemon")
					info, _ := json.Marshal(rpc.ProtocolInfo{
						Version:         "0.5.0",
						ProtocolVersion: 1,
						DaemonManaged:   DaemonManagedSelf,
						SocketPath:      "/home/dev/.grove/run/grove.sock",
						Roots:           []string{"/home/dev/work"},
					})
					return CommandResult{Stdout: info}, nil
				case strings.Contains(cmd, "grove-v0.5.0") && strings.Contains(cmd, "--protocol-info"):
					record("self_check")
					return CommandResult{Stdout: []byte(`{"version":"0.5.0","protocol_version":1}`)}, nil
				default:
					t.Fatalf("unexpected run cmd: %s", cmd)
					return CommandResult{}, nil
				}
			},
			onStart: func(ctx context.Context, _ string, args []string) (*SessionPipe, error) {
				assertDelimiterBeforeTarget(t, args, "dev@build-01")
				cmd := args[len(args)-1]
				if strings.Contains(cmd, "grove-v0.4.0") {
					if ctx.Done() == nil {
						t.Fatal("daemon shutdown lost cancellation")
					}
					// Temporary RPC channel to old daemon: spin up an in-memory rpc.Conn server handling daemon.Shutdown.
					clientEnd, serverEnd := net.Pipe()
					mux := rpc.NewMux()
					var srvConn *rpc.Conn
					mux.Handle(rpc.MethodDaemonShutdown, func(_ context.Context, _ *rpc.Request) (any, error) {
						record("daemon_shutdown_rpc")
						go func() {
							time.Sleep(10 * time.Millisecond)
							_ = srvConn.Close()
						}()
						return rpc.DaemonShutdownResponse{Accepted: true}, nil
					})
					srvConn = rpc.NewConn(serverEnd, rpc.WithMux(mux))
					return NewSessionPipe(clientEnd, clientEnd, nil, func() error { return srvConn.Close() }, func() error { return serverEnd.Close() }), nil
				}
				if strings.Contains(cmd, "grove-v0.5.0") && strings.Contains(cmd, "remote-serve --stdio") {
					if ctx.Done() != nil {
						t.Fatal("steady-state session still bound to dial context")
					}
					record("steady_state_stdio")
					if !slices.Contains(args, "ServerAliveInterval=15") || !slices.Contains(args, "ServerAliveCountMax=3") {
						t.Fatalf("missing ServerAlive keepalive options: %v", args)
					}
					return newDummyPipe("connected\n"), nil
				}
				t.Fatalf("unexpected start cmd: %s", cmd)
				return nil, nil
			},
		}

		prompter := &fakePrompter{upgradeDecision: UpgradeDecisionUpgradeRestart}
		b := &Bootstrapper{
			ClientVersion:   "0.5.0",
			ClientProtocol:  1,
			Runner:          runner,
			Prompter:        prompter,
			CacheDir:        cacheDir,
			ShutdownTimeout: 2 * time.Second,
		}
		res, err := b.Connect(t.Context(), config.HostConfig{
			ID:        "build-01",
			Kind:      config.HostKindSSH,
			SSHTarget: "dev@build-01",
			Roots:     []string{"/home/dev/work"},
		})
		if err != nil {
			t.Fatalf("Connect() failed: %v", err)
		}
		defer res.Pipe.Close()

		wantOrder := []string{
			"upload",
			"self_check",
			"daemon_shutdown_rpc",
			"start_new_daemon",
			"verify_new_daemon",
			"steady_state_stdio",
		}
		mu.Lock()
		gotOrder := slices.Clone(timeline)
		mu.Unlock()
		if !slices.Equal(gotOrder, wantOrder) {
			t.Fatalf("upgrade sequence mismatch:\ngot:  %v\nwant: %v", gotOrder, wantOrder)
		}
		if !res.Uploaded || !res.RestartedDaemon || !res.UsedDaemonBridge {
			t.Fatalf("unexpected ConnectResult flags: %+v", res)
		}
	})

	// If self-check fails after upload, old daemon MUST NOT be touched!
	t.Run("failed self-check never touches running daemon", func(t *testing.T) {
		cacheDir := t.TempDir()
		if err := writeFileAtomic(filepath.Join(cacheDir, "v0.5.0", "grove-linux-amd64"), []byte("corrupt-elf"), 0o700); err != nil {
			t.Fatal(err)
		}
		runner := &fakeRunner{
			onRun: func(_ context.Context, _ string, args []string, _ []byte) (CommandResult, error) {
				cmd := args[len(args)-1]
				switch {
				case cmd == "uname -sm":
					return CommandResult{Stdout: []byte("Linux x86_64\n")}, nil
				case strings.Contains(cmd, "command -v grove"):
					return CommandResult{Stdout: []byte("BIN:/home/dev/.grove/bin/grove-v0.4.0\nSOCK:/home/dev/.grove/run/grove.sock\n")}, nil
				case strings.Contains(cmd, "grove-v0.4.0") && strings.Contains(cmd, "--socket"):
					return CommandResult{Stdout: []byte(`{"version":"0.4.0","protocol_version":1,"daemon_managed":"self","socket_path":"/home/dev/.grove/run/grove.sock"}`)}, nil
				case strings.Contains(cmd, "grove-v0.4.0"):
					return CommandResult{Stdout: []byte(`{"version":"0.4.0","protocol_version":1}`)}, nil
				case strings.Contains(cmd, "mv -f"):
					return CommandResult{}, nil
				case strings.Contains(cmd, "grove-v0.5.0") && strings.Contains(cmd, "--protocol-info"):
					return CommandResult{Stderr: []byte("Exec format error")}, errors.New("exit status 126")
				default:
					t.Fatalf("must not touch daemon after self-check failure: %s", cmd)
					return CommandResult{}, nil
				}
			},
			onStart: func(_ context.Context, _ string, args []string) (*SessionPipe, error) {
				t.Fatalf("must not open shutdown or stdio session after self-check failure: %v", args)
				return nil, nil
			},
		}

		prompter := &fakePrompter{upgradeDecision: UpgradeDecisionUpgradeRestart}
		b := &Bootstrapper{ClientVersion: "0.5.0", ClientProtocol: 1, Runner: runner, Prompter: prompter, CacheDir: cacheDir}
		_, err := b.Connect(context.Background(), config.HostConfig{
			ID:        "build-01",
			Kind:      config.HostKindSSH,
			SSHTarget: "dev@build-01",
		})
		if !errors.Is(err, ErrSelfCheckFailed) {
			t.Fatalf("expected ErrSelfCheckFailed, got %v", err)
		}
	})

	// Systemd-managed daemon: UpgradeDecisionUpgradeRestart is refused; UpgradeDecisionBypassSystemd uploads & launches standalone --stdio without touching systemd daemon.
	t.Run("systemd daemon bypass launches standalone stdio without shutdown", func(t *testing.T) {
		cacheDir := t.TempDir()
		if err := writeFileAtomic(filepath.Join(cacheDir, "v0.5.0", "grove-linux-amd64"), []byte("valid-v0.5.0"), 0o700); err != nil {
			t.Fatal(err)
		}
		var startedCmd string
		runner := &fakeRunner{
			onRun: func(_ context.Context, _ string, args []string, _ []byte) (CommandResult, error) {
				cmd := args[len(args)-1]
				switch {
				case cmd == "uname -sm":
					return CommandResult{Stdout: []byte("Linux x86_64\n")}, nil
				case strings.Contains(cmd, "command -v grove"):
					return CommandResult{Stdout: []byte("BIN:/usr/local/bin/grove\nSOCK:/home/dev/.grove/run/grove.sock\n")}, nil
				case strings.Contains(cmd, "/usr/local/bin/grove") && strings.Contains(cmd, "--socket"):
					return CommandResult{Stdout: []byte(`{"version":"0.4.0","protocol_version":1,"daemon_managed":"systemd","socket_path":"/home/dev/.grove/run/grove.sock"}`)}, nil
				case strings.Contains(cmd, "/usr/local/bin/grove"):
					return CommandResult{Stdout: []byte(`{"version":"0.4.0","protocol_version":1}`)}, nil
				case strings.Contains(cmd, "mv -f"):
					return CommandResult{}, nil
				case strings.Contains(cmd, "grove-v0.5.0") && strings.Contains(cmd, "--protocol-info"):
					return CommandResult{Stdout: []byte(`{"version":"0.5.0","protocol_version":1}`)}, nil
				default:
					t.Fatalf("unexpected command during systemd bypass: %s", cmd)
					return CommandResult{}, nil
				}
			},
			onStart: func(_ context.Context, _ string, args []string) (*SessionPipe, error) {
				startedCmd = args[len(args)-1]
				if strings.Contains(startedCmd, "--socket") {
					t.Fatalf("bypass systemd must launch standalone stdio without --socket: %q", startedCmd)
				}
				return newDummyPipe(""), nil
			},
		}

		// Refuses restart on systemd.
		bRefuse := &Bootstrapper{
			ClientVersion:  "0.5.0",
			ClientProtocol: 1,
			Runner:         runner,
			Prompter:       &fakePrompter{upgradeDecision: UpgradeDecisionUpgradeRestart},
			CacheDir:       cacheDir,
		}
		if _, err := bRefuse.Connect(context.Background(), config.HostConfig{
			ID:        "sys-1",
			Kind:      config.HostKindSSH,
			SSHTarget: "dev@sys-1",
		}); !errors.Is(err, ErrSystemdManaged) {
			t.Fatalf("expected ErrSystemdManaged when trying to restart systemd daemon, got %v", err)
		}

		// Allows bypass with standalone remote-serve --stdio.
		bBypass := &Bootstrapper{
			ClientVersion:  "0.5.0",
			ClientProtocol: 1,
			Runner:         runner,
			Prompter:       &fakePrompter{upgradeDecision: UpgradeDecisionBypassSystemd},
			CacheDir:       cacheDir,
		}
		res, err := bBypass.Connect(context.Background(), config.HostConfig{
			ID:        "sys-1",
			Kind:      config.HostKindSSH,
			SSHTarget: "dev@sys-1",
		})
		if err != nil {
			t.Fatalf("systemd bypass Connect() failed: %v", err)
		}
		defer res.Pipe.Close()
		if !res.BypassedSystemd || res.RestartedDaemon || !res.Uploaded {
			t.Fatalf("unexpected ConnectResult for systemd bypass: %+v", res)
		}
		if !strings.Contains(startedCmd, "grove-v0.5.0") || !strings.Contains(startedCmd, "remote-serve --stdio") {
			t.Fatalf("unexpected started command: %q", startedCmd)
		}
	})
}

func TestPlanReuseRunningAndRootsCoverage(t *testing.T) {
	probe := ProbeResult{
		OS:             "linux",
		Arch:           "amd64",
		ResolvedBin:    "/home/dev/.grove/bin/grove-v0.5.0",
		DiskVersion:    "0.5.0",
		DiskProtocol:   1,
		DaemonRunning:  true,
		DaemonVersion:  "0.5.0",
		DaemonProtocol: 1,
		DaemonManaged:  DaemonManagedSelf,
		DaemonRoots:    []string{"/home/dev/work"},
		SocketPath:     "/home/dev/.grove/run/grove.sock",
	}

	// Covered root → PlanReuseRunning.
	p1 := Plan(probe, "0.5.0", 1, false, "/home/dev/work/sub")
	if p1.Action != PlanReuseRunning || !p1.NeedsStartConsent || !p1.UseDaemonBridge {
		t.Fatalf("expected PlanReuseRunning with consent, got %+v", p1)
	}

	// Uncovered custom root → falls back to standalone PlanStartStdio.
	p2 := Plan(probe, "0.5.0", 1, true, "/srv/other-repos")
	if p2.Action != PlanStartStdio || p2.NeedsStartConsent || p2.UseDaemonBridge {
		t.Fatalf("expected PlanStartStdio without consent for uncovered root, got %+v", p2)
	}
}

func TestDefaultReleaseBaseURL(t *testing.T) {
	want := "https://github.com/SunneeYang/grove/releases/download"
	if DefaultReleaseBaseURL != want {
		t.Fatalf("DefaultReleaseBaseURL = %q, want %q", DefaultReleaseBaseURL, want)
	}
}

func TestNoisyShellStdoutDuringProbeAndSelfCheck(t *testing.T) {
	localeNoise := "/etc/profile.d/lang.sh: line 29: warning: setlocale: LC_TIME: cannot change locale (en_US.UTF-8)\nmanpath: can't set the locale; make sure $LC_* and $LANG are correct\n"

	// 1) Leading and trailing shell warnings around uname -sm must still detect Linux/arch (and Darwin).
	osName, arch, err := parseUnameSM(localeNoise + "Linux x86_64\n" + localeNoise)
	if err != nil || osName != "linux" || arch != "amd64" {
		t.Fatalf("parseUnameSM with noise = (%q, %q, %v), want (linux, amd64, nil)", osName, arch, err)
	}
	if _, _, err := parseUnameSM(localeNoise + "Darwin arm64\n"); !errors.Is(err, ErrNonLinuxHost) {
		t.Fatalf("parseUnameSM Darwin with noise = %v, want ErrNonLinuxHost", err)
	}

	// 2) Probe with real remote-serve --protocol-info output + JumpServer trailing stdout warnings
	// must parse DiskVersion AND NOT falsely report DaemonRunning when no socket exists.
	cacheDir := t.TempDir()
	binPayload := []byte("ELF-fake-v0.5.0-binary")
	if err := writeFileAtomic(filepath.Join(cacheDir, "v0.5.0", "grove-linux-amd64"), binPayload, 0o700); err != nil {
		t.Fatal(err)
	}

	uploaded := false
	runner := &fakeRunner{
		onRun: func(_ context.Context, _ string, args []string, stdin []byte) (CommandResult, error) {
			cmd := args[len(args)-1]
			switch {
			case cmd == "uname -sm":
				return CommandResult{Stdout: []byte("Linux x86_64\n" + localeNoise)}, nil
			case strings.Contains(cmd, "command -v grove"):
				if !uploaded {
					return CommandResult{Stdout: []byte(localeNoise)}, nil
				}
				return CommandResult{Stdout: []byte("BIN:/home/dev/.grove/bin/grove-v0.5.0\n" + localeNoise)}, nil
			case strings.Contains(cmd, "mv -f ~/.grove/bin/.grove-v0.5.0.tmp.$$ ~/.grove/bin/grove-v0.5.0"):
				if !bytes.Equal(stdin, binPayload) {
					t.Fatalf("uploaded payload mismatch")
				}
				uploaded = true
				return CommandResult{Stdout: []byte(localeNoise)}, nil
			case strings.Contains(cmd, "remote-serve --protocol-info"):
				// Real `grove remote-serve --protocol-info` outputs daemon_managed and socket_path defaults even without a daemon.
				return CommandResult{Stdout: []byte(`{"version":"0.5.0","protocol_version":1,"daemon_managed":"self","socket_path":"/home/dev/.grove/run/grove.sock","roots":["/home/dev/work"]}` + "\n" + localeNoise)}, nil
			default:
				t.Fatalf("unexpected remote command: %s", cmd)
				return CommandResult{}, nil
			}
		},
	}

	b := &Bootstrapper{
		ClientVersion:  "0.5.0",
		ClientProtocol: 1,
		Runner:         runner,
		Prompter:       &fakePrompter{uploadDecision: true},
		CacheDir:       cacheDir,
	}
	cfg := config.HostConfig{ID: "dev", Name: "dev", Kind: config.HostKindSSH, SSHTarget: "dev", Roots: []string{"/home/dev"}}

	// Upload + self-check must succeed despite trailing locale warnings on stdout.
	res, err := b.Connect(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Connect with noisy stdout upload failed: %v", err)
	}
	_ = res.Pipe.Close()
	if !res.Uploaded {
		t.Fatalf("expected res.Uploaded = true")
	}

	// Subsequent Probe on the uploaded host (still no daemon socket) must recognize DiskVersion
	// and MUST report DaemonRunning=false even though --protocol-info emitted default socket_path.
	probe, err := b.Probe(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Probe after upload failed: %v", err)
	}
	if probe.ResolvedBin != "/home/dev/.grove/bin/grove-v0.5.0" || probe.DiskVersion != "0.5.0" || probe.DiskProtocol != 1 {
		t.Fatalf("unexpected probe after upload: %+v", probe)
	}
	if probe.DaemonRunning {
		t.Fatalf("probe falsely reported DaemonRunning=true when no socket existed: %+v", probe)
	}
}
