package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

func runGitEnv(t *testing.T, dir string, extraEnv []string, args ...string) string {
	t.Helper()
	for _, kv := range extraEnv {
		if k, v, ok := strings.Cut(kv, "="); ok {
			t.Setenv(k, v)
		}
	}
	r := gitexec.NewRunner(2)
	defer r.Close()
	out, err := r.Run(t.Context(), dir, args...)
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return out
}

func TestP1_HistoryGetCommitDetailAndAmendNoEdit(t *testing.T) {
	repo := t.TempDir()
	runGitEnv(t, repo, nil, "init", "-b", "main")
	runGitEnv(t, repo, nil, "config", "user.name", "Test User")
	runGitEnv(t, repo, nil, "config", "user.email", "test@example.com")

	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitEnv(t, repo, nil, "add", "base.txt")
	runGitEnv(t, repo, []string{
		"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z",
		"GIT_COMMITTER_DATE=2026-01-01T00:00:00Z",
	}, "commit", "-m", "initial commit")

	// Create another branch with a newer commit so `--all` date ordering puts it ahead of main HEAD.
	runGitEnv(t, repo, nil, "checkout", "-b", "other")
	if err := os.WriteFile(filepath.Join(repo, "other.txt"), []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitEnv(t, repo, nil, "add", "other.txt")
	runGitEnv(t, repo, []string{
		"GIT_AUTHOR_DATE=2026-06-01T00:00:00Z",
		"GIT_COMMITTER_DATE=2026-06-01T00:00:00Z",
	}, "commit", "-m", "newer commit on other branch")

	// Switch back to main and create HEAD with an older timestamp, multi-paragraph body, and trailer.
	runGitEnv(t, repo, nil, "checkout", "main")
	if err := os.WriteFile(filepath.Join(repo, "main.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitEnv(t, repo, nil, "add", "main.txt")
	wantSubject := "feat: preserve full amend message"
	wantBody := "First paragraph explaining motivation.\n\nSecond paragraph with extra context.\n\nReviewed-by: Alice <alice@example.com>"
	fullMessage := wantSubject + "\n\n" + wantBody
	runGitEnv(t, repo, []string{
		"GIT_AUTHOR_DATE=2026-03-01T00:00:00Z",
		"GIT_COMMITTER_DATE=2026-03-01T00:00:00Z",
	}, "commit", "-m", fullMessage)

	headBefore := strings.TrimSpace(runGitEnv(t, repo, nil, "rev-parse", "HEAD"))
	wantRawMsg := runGitEnv(t, repo, nil, "log", "-1", "--format=%B", "HEAD")

	cfgPath := filepath.Join(t.TempDir(), "grove.toml")
	client := startTestServe(t, cfgPath, nil)

	// Explicit hash: "HEAD" returns main's HEAD commit (not other branch's newer commit).
	var detail model.CommitItem
	client.call("history.getCommitDetail", map[string]any{
		"hostId":   "local",
		"repoPath": repo,
		"hash":     "HEAD",
	}, &detail)
	if detail.Hash != headBefore {
		t.Fatalf("expected HEAD %s, got %s (subject=%q)", headBefore, detail.Hash, detail.Subject)
	}
	if detail.Subject != wantSubject {
		t.Fatalf("unexpected subject: got %q, want %q", detail.Subject, wantSubject)
	}
	if strings.TrimSpace(detail.Body) != wantBody {
		t.Fatalf("unexpected body:\ngot:  %q\nwant: %q", detail.Body, wantBody)
	}

	// Omitted hash defaults to "HEAD".
	var defaultDetail model.CommitItem
	client.call("history.getCommitDetail", map[string]any{
		"repoPath": repo,
	}, &defaultDetail)
	if defaultDetail.Hash != headBefore || defaultDetail.Subject != wantSubject {
		t.Fatalf("omitted hash did not default to HEAD: %+v", defaultDetail)
	}

	// Stage a change and amend with empty message -> --no-edit preserves exact verbatim message.
	if err := os.WriteFile(filepath.Join(repo, "main.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitEnv(t, repo, nil, "add", "main.txt")

	var commitRes struct {
		Hash string `json:"hash"`
	}
	client.call("diff.commit", map[string]any{
		"repoPath": repo,
		"message":  "",
		"amend":    true,
	}, &commitRes)
	if commitRes.Hash == "" || commitRes.Hash == headBefore {
		t.Fatalf("expected new amended commit hash, before=%s after=%s", headBefore, commitRes.Hash)
	}

	gotRawMsg := runGitEnv(t, repo, nil, "log", "-1", "--format=%B", "HEAD")
	if gotRawMsg != wantRawMsg {
		t.Fatalf("amended message mismatch:\ngot:  %q\nwant: %q", gotRawMsg, wantRawMsg)
	}
}

func TestP1_InFlightCancelHandleNotDeletedByLateOldRequest(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "grove.toml")

	req1Started := make(chan struct{})
	req1CtxDone := make(chan struct{})
	releaseReq1 := make(chan struct{})
	req2Started := make(chan struct{})
	req2CtxDone := make(chan struct{})
	var callNum atomic.Int32

	client := startTestServe(t, cfgPath, func(s *serveServer) {
		s.beforeDispatch = func(ctx context.Context, method string) error {
			if method != "workspace.scan" {
				return nil
			}
			n := callNum.Add(1)
			if n == 1 {
				close(req1Started)
				<-ctx.Done()
				close(req1CtxDone)
				<-releaseReq1
				return ctx.Err()
			}
			close(req2Started)
			<-ctx.Done()
			close(req2CtxDone)
			return ctx.Err()
		}
	})

	ch1, key := client.sendRequestAsync("dup-1", "workspace.scan", map[string]any{})
	select {
	case <-req1Started:
	case <-time.After(3 * time.Second):
		t.Fatal("req1 did not enter handler")
	}

	// Send req2 with the same ID directly so req1's response still lands on ch1.
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "dup-1",
		"method":  "workspace.scan",
		"params":  map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	client.writeRawFrame(payload)

	select {
	case <-req1CtxDone:
	case <-time.After(3 * time.Second):
		t.Fatal("req1 was not cancelled when req2 arrived")
	}
	select {
	case <-req2Started:
	case <-time.After(3 * time.Second):
		t.Fatal("req2 did not enter handler")
	}

	// Let req1 exit late and execute its defer cleanup.
	close(releaseReq1)
	select {
	case resp := <-ch1:
		if resp.Error == nil || resp.Error.Code != rpcCodeCancelled {
			t.Fatalf("expected req1 cancelled (-32800), got %+v", resp)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("req1 did not reply after release")
	}

	// Give req1's defer a moment to run, then verify req2's inFlight handle is still registered.
	time.Sleep(30 * time.Millisecond)
	client.srv.inFlightMu.Lock()
	_, stillRegistered := client.srv.inFlight[key]
	client.srv.inFlightMu.Unlock()
	if !stillRegistered {
		t.Fatal("req1 late defer deleted req2's inFlight cancel handle")
	}

	// Register response channel for req2 and cancel it via $/cancelRequest.
	ch2 := make(chan rpcMessage, 1)
	client.pendingMu.Lock()
	client.pending[key] = ch2
	client.pendingMu.Unlock()

	client.sendNotification("$/cancelRequest", map[string]any{"id": "dup-1"})
	select {
	case <-req2CtxDone:
	case <-time.After(3 * time.Second):
		t.Fatal("req2 was not cancelled by $/cancelRequest")
	}
	select {
	case resp := <-ch2:
		if resp.Error == nil || resp.Error.Code != rpcCodeCancelled {
			t.Fatalf("expected req2 cancelled (-32800), got %+v", resp)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("req2 did not reply after cancel")
	}

	// Verify inFlight map drains to empty once req2 finishes.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		client.srv.inFlightMu.Lock()
		n := len(client.srv.inFlight)
		client.srv.inFlightMu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected inFlight map to be empty after all requests finished")
}
