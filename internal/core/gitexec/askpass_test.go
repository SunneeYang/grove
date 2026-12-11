package gitexec

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClassifyAskPassPrompt(t *testing.T) {
	cases := []struct {
		prompt     string
		wantKind   AskPassKind
		wantSecret bool
	}{
		{"Username for 'https://github.com': ", AskPassHTTPSUser, false},
		{"Password for 'https://alice@github.com': ", AskPassHTTPSSecret, true},
		{"Personal access token for 'https://gitlab.example': ", AskPassHTTPSSecret, true},
		{"Enter passphrase for key '/Users/alice/.ssh/id_ed25519': ", AskPassSSHPassphrase, true},
		{"Enter PIN for ED25519-SK key /Users/alice/.ssh/id_sk: ", AskPassSSHPassphrase, true},
		{"Are you sure you want to continue connecting (yes/no/[fingerprint])? ", AskPassSSHHostKey, false},
		{"The authenticity of host 'github.com' can't be established.", AskPassSSHHostKey, false},
		{"Custom unknown prompt: ", AskPassGeneric, true},
	}
	for _, tc := range cases {
		kind, secret := ClassifyAskPassPrompt(tc.prompt)
		if kind != tc.wantKind || secret != tc.wantSecret {
			t.Errorf("ClassifyAskPassPrompt(%q) = (%q, %v), want (%q, %v)", tc.prompt, kind, secret, tc.wantKind, tc.wantSecret)
		}
	}
}

func TestAskPassServerAndHelperRoundTrip(t *testing.T) {
	if _, err := NewAskPassServer(nil); err == nil {
		t.Fatal("NewAskPassServer(nil) should fail")
	}

	var mu sync.Mutex
	var gotReqs []AskPassRequest
	var nextResp AskPassResponse
	var nextErr error

	srv, err := NewAskPassServer(func(ctx context.Context, req AskPassRequest) (AskPassResponse, error) {
		mu.Lock()
		gotReqs = append(gotReqs, req)
		resp, err := nextResp, nextErr
		mu.Unlock()
		return resp, err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	srv.SetExecutable("/fake/grove-bin")
	envMap := envSliceToMap(srv.Env())
	for _, key := range []string{
		"GIT_ASKPASS", "SSH_ASKPASS", "SSH_ASKPASS_REQUIRE",
		"GROVE_ASKPASS_MODE", "GROVE_ASKPASS_ADDR", "GROVE_ASKPASS_TOKEN",
		"GIT_TERMINAL_PROMPT",
	} {
		if envMap[key] == "" {
			t.Fatalf("Env() missing %s: %v", key, srv.Env())
		}
	}
	if envMap["GIT_ASKPASS"] != "/fake/grove-bin" || envMap["SSH_ASKPASS"] != "/fake/grove-bin" ||
		envMap["SSH_ASKPASS_REQUIRE"] != "force" || envMap["GROVE_ASKPASS_MODE"] != "1" ||
		envMap["GIT_TERMINAL_PROMPT"] != "1" {
		t.Fatalf("unexpected Env() values: %v", envMap)
	}

	// Helper does nothing when GROVE_ASKPASS_MODE is not "1".
	var out bytes.Buffer
	if handled, code := RunAskPassHelper([]string{"Password:"}, func(string) string { return "" }, &out); handled || code != 0 {
		t.Fatalf("inactive helper = (%v, %d), want (false, 0)", handled, code)
	}

	// Normal success, even when HTTP_PROXY points at an unreachable proxy.
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")
	nextResp = AskPassResponse{Value: "s3cr3t-token"}
	out.Reset()
	handled, code := RunAskPassHelper(
		[]string{"-p", "Password for 'https://github.com': "},
		func(k string) string { return envMap[k] },
		&out,
	)
	if !handled || code != 0 || out.String() != "s3cr3t-token\n" {
		t.Fatalf("success helper = (%v, %d, %q)", handled, code, out.String())
	}
	mu.Lock()
	if len(gotReqs) != 1 || gotReqs[0].Kind != AskPassHTTPSSecret || !gotReqs[0].IsSecret || gotReqs[0].Prompt != "Password for 'https://github.com': " {
		t.Fatalf("server received unexpected request: %+v", gotReqs)
	}
	mu.Unlock()

	// Cancelled response returns exit code 1 and writes nothing.
	nextResp = AskPassResponse{Value: "ignored", Cancelled: true}
	out.Reset()
	if handled, code := RunAskPassHelper([]string{"Enter passphrase for key '/k': "}, func(k string) string { return envMap[k] }, &out); !handled || code != 1 || out.Len() != 0 {
		t.Fatalf("cancelled helper = (%v, %d, %q)", handled, code, out.String())
	}

	// Invalid token rejected with 403 and helper exits 1.
	badEnv := map[string]string{
		"GROVE_ASKPASS_MODE":  "1",
		"GROVE_ASKPASS_ADDR":  envMap["GROVE_ASKPASS_ADDR"],
		"GROVE_ASKPASS_TOKEN": "wrong-token",
	}
	nextResp = AskPassResponse{Value: "nope"}
	if handled, code := RunAskPassHelper([]string{"Password:"}, func(k string) string { return badEnv[k] }, &out); !handled || code != 1 {
		t.Fatalf("bad token helper = (%v, %d), want (true, 1)", handled, code)
	}

	// Non-loopback address rejected before making any network call.
	remoteEnv := map[string]string{
		"GROVE_ASKPASS_MODE":  "1",
		"GROVE_ASKPASS_ADDR":  "http://example.com:8080",
		"GROVE_ASKPASS_TOKEN": envMap["GROVE_ASKPASS_TOKEN"],
	}
	if handled, code := RunAskPassHelper([]string{"Password:"}, func(k string) string { return remoteEnv[k] }, &out); !handled || code != 1 {
		t.Fatalf("non-loopback helper = (%v, %d), want (true, 1)", handled, code)
	}

	// Non-POST rejected with 405.
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	req, err := http.NewRequest(http.MethodGet, envMap["GROVE_ASKPASS_ADDR"]+askPassRoute, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(askPassHeaderToken, envMap["GROVE_ASKPASS_TOKEN"])
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", resp.StatusCode)
	}
}

func TestAskPassServerCloseCancelsInFlightHandler(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	srv, err := NewAskPassServer(func(ctx context.Context, req AskPassRequest) (AskPassResponse, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return AskPassResponse{Cancelled: true}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	envMap := envSliceToMap(srv.Env())

	done := make(chan int, 1)
	go func() {
		var out bytes.Buffer
		_, code := RunAskPassHelper([]string{"Password:"}, func(k string) string { return envMap[k] }, &out)
		done <- code
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not start")
	}

	if err := srv.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	// Close must be idempotent.
	if err := srv.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}

	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("Close() did not cancel in-flight handler context")
	}
	select {
	case code := <-done:
		if code != 1 {
			t.Fatalf("helper exit code after Close = %d, want 1", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("helper did not return after Close")
	}
}

func TestRunnerAskPassWiringSuppressionAndConcurrency(t *testing.T) {
	if IsNoAskPass(nil) || IsNoAskPass(t.Context()) || !IsNoAskPass(WithNoAskPass(t.Context())) || !IsNoAskPass(WithNoAskPass(nil)) {
		t.Fatal("WithNoAskPass / IsNoAskPass returned unexpected values")
	}

	srv, err := NewAskPassServer(func(ctx context.Context, req AskPassRequest) (AskPassResponse, error) {
		return AskPassResponse{Value: "from-askpass:" + string(req.Kind)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	runner := NewRunnerWithOptions(2, RunnerOptions{GitSource: "system"})
	defer runner.Close()

	// Concurrent SetAskPass / Options under -race.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if n%2 == 0 {
				runner.SetAskPass(srv)
			} else {
				runner.SetAskPass(nil)
			}
			_ = runner.Options()
		}(i)
	}
	wg.Wait()
	runner.SetAskPass(srv)
	if got := runner.Options().AskPass; got != srv {
		t.Fatalf("Options().AskPass = %v, want %v", got, srv)
	}

	if runtime.GOOS == "windows" {
		return
	}

	// Capture env seen by a real subprocess under foreground, WithNoAskPass, and WithBackground.
	dumpEnv := func(ctx context.Context) map[string]string {
		t.Helper()
		bin := t.TempDir()
		script := filepath.Join(bin, "git")
		body := "#!/bin/sh\nenv\n"
		if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
		r := NewRunnerWithOptions(1, RunnerOptions{
			GitSource:     "custom",
			CustomGitPath: script,
			AskPass:       srv,
		})
		out, err := r.Run(ctx, bin, "status")
		if err != nil {
			t.Fatal(err)
		}
		return envSliceToMap(strings.Split(out, "\n"))
	}

	fgEnv := dumpEnv(t.Context())
	if fgEnv["GROVE_ASKPASS_MODE"] != "1" || fgEnv["GIT_TERMINAL_PROMPT"] != "1" || fgEnv["SSH_ASKPASS_REQUIRE"] != "force" {
		t.Fatalf("foreground env missing AskPass vars: %v", fgEnv)
	}
	// Feed the captured subprocess env directly into RunAskPassHelper for end-to-end verification.
	var helperOut bytes.Buffer
	handled, code := RunAskPassHelper([]string{"Username for 'https://example.com': "}, func(k string) string { return fgEnv[k] }, &helperOut)
	if !handled || code != 0 || helperOut.String() != "from-askpass:https_user\n" {
		t.Fatalf("end-to-end helper = (%v, %d, %q)", handled, code, helperOut.String())
	}

	noAskEnv := dumpEnv(WithNoAskPass(t.Context()))
	if noAskEnv["GROVE_ASKPASS_MODE"] != "" || noAskEnv["GIT_TERMINAL_PROMPT"] != "0" {
		t.Fatalf("WithNoAskPass env unexpected: mode=%q prompt=%q", noAskEnv["GROVE_ASKPASS_MODE"], noAskEnv["GIT_TERMINAL_PROMPT"])
	}

	bgEnv := dumpEnv(WithBackground(t.Context()))
	if bgEnv["GROVE_ASKPASS_MODE"] != "" || bgEnv["GIT_TERMINAL_PROMPT"] != "0" {
		t.Fatalf("WithBackground env unexpected: mode=%q prompt=%q", bgEnv["GROVE_ASKPASS_MODE"], bgEnv["GIT_TERMINAL_PROMPT"])
	}

	// Cat-file batch workers must never receive AskPass env vars.
	sysGit, err := lookPath("git", augmentedPath(os.Getenv("PATH")))
	if err == nil {
		repo, git := newTestRepo(t)
		writeTestFile(t, repo, "a.txt", "hello\n")
		git("add", "--", "a.txt")
		git("commit", "-m", "init")

		wrapDir := t.TempDir()
		envDump := filepath.Join(wrapDir, "catfile.env")
		wrapGit := filepath.Join(wrapDir, "git")
		script := "#!/bin/sh\nenv > '" + envDump + "'\nexec '" + sysGit + "' \"$@\"\n"
		if err := os.WriteFile(wrapGit, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		cfRunner := NewRunnerWithOptions(2, RunnerOptions{
			GitSource:     "custom",
			CustomGitPath: wrapGit,
			AskPass:       srv,
		})
		defer cfRunner.Close()
		if metas, err := cfRunner.CatFileBatchCheck(t.Context(), repo, []string{"HEAD:a.txt"}); err != nil || len(metas) != 1 || metas[0].Missing {
			t.Fatalf("CatFileBatchCheck = %+v, %v", metas, err)
		}
		rawEnv, err := os.ReadFile(envDump)
		if err != nil {
			t.Fatal(err)
		}
		cfEnv := envSliceToMap(strings.Split(string(rawEnv), "\n"))
		if cfEnv["GROVE_ASKPASS_MODE"] != "" || cfEnv["GROVE_ASKPASS_TOKEN"] != "" {
			t.Fatalf("cat-file worker unexpectedly received AskPass env: mode=%q", cfEnv["GROVE_ASKPASS_MODE"])
		}
	}
}

func envSliceToMap(entries []string) map[string]string {
	m := make(map[string]string, len(entries))
	for _, entry := range entries {
		if k, v, ok := strings.Cut(entry, "="); ok {
			m[k] = v
		}
	}
	return m
}
