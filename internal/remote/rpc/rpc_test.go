package rpc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grove/internal/core/branch"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/worktree"
)

func newPipePair(t *testing.T, serverMux *Mux, clientOpts ...Option) (*Conn, *Conn) {
	t.Helper()
	cPipe, sPipe := net.Pipe()
	server := NewConn(sPipe, WithMux(serverMux))
	client := NewConn(cPipe, clientOpts...)
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	return client, server
}

func TestConcurrentCalls(t *testing.T) {
	mux := NewMux()
	mux.Handle("echo", func(ctx context.Context, req *Request) (any, error) {
		var in struct {
			N int `json:"n"`
		}
		if err := json.Unmarshal(req.Params, &in); err != nil {
			return nil, err
		}
		// Interleave responses to verify ID-based demultiplexing.
		if in.N%2 == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		return map[string]int{"n": in.N * 2}, nil
	})
	client, _ := newPipePair(t, mux)

	const total = 32
	var wg sync.WaitGroup
	errs := make(chan error, total)
	for i := range total {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			var out struct {
				N int `json:"n"`
			}
			err := client.Call(context.Background(), "echo", map[string]int{"n": n}, &out)
			if err != nil {
				errs <- fmt.Errorf("call %d: %w", n, err)
				return
			}
			if out.N != n*2 {
				errs <- fmt.Errorf("call %d: got %d, want %d", n, out.N, n*2)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestCallStreamPreviewBeforeFinalResult(t *testing.T) {
	mux := NewMux()
	mux.Handle("diff.FileDiff", func(ctx context.Context, req *Request) (any, error) {
		if err := req.EmitStream("preview", model.FileDiff{Path: "big.go", Truncated: true}); err != nil {
			return nil, err
		}
		if err := req.EmitStream("preview", model.FileDiff{Path: "big.go", TotalLines: 100}); err != nil {
			return nil, err
		}
		return model.FileDiff{Path: "big.go", TotalLines: 200, Raw: "final"}, nil
	})
	client, _ := newPipePair(t, mux)

	var (
		mu       sync.Mutex
		previews []model.FileDiff
		finalSet bool
	)
	var final model.FileDiff
	err := client.CallStream(context.Background(), "diff.FileDiff", nil, &final, func(kind string, payload json.RawMessage) {
		mu.Lock()
		defer mu.Unlock()
		if finalSet {
			t.Errorf("stream callback fired after CallStream returned")
		}
		if kind != "preview" {
			t.Errorf("kind = %q, want preview", kind)
		}
		var d model.FileDiff
		if err := json.Unmarshal(payload, &d); err != nil {
			t.Errorf("unmarshal preview: %v", err)
			return
		}
		previews = append(previews, d)
	})
	mu.Lock()
	finalSet = true
	gotPreviews := append([]model.FileDiff(nil), previews...)
	mu.Unlock()

	if err != nil {
		t.Fatalf("CallStream: %v", err)
	}
	if len(gotPreviews) != 2 || !gotPreviews[0].Truncated || gotPreviews[1].TotalLines != 100 {
		t.Fatalf("unexpected previews: %+v", gotPreviews)
	}
	if final.TotalLines != 200 || final.Raw != "final" {
		t.Fatalf("unexpected final diff: %+v", final)
	}
}

func TestContextCancellationPropagation(t *testing.T) {
	started := make(chan struct{})
	remoteCanceled := make(chan struct{})

	mux := NewMux()
	mux.Handle("slow.Op", func(ctx context.Context, req *Request) (any, error) {
		close(started)
		<-ctx.Done()
		close(remoteCanceled)
		return nil, ctx.Err()
	})
	client, _ := newPipePair(t, mux)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- client.Call(ctx, "slow.Op", nil, nil)
	}()

	<-started
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Call error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Call did not return after cancel")
	}

	select {
	case <-remoteCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("remote handler context was not canceled")
	}
}

func TestBidirectionalAskPassCallback(t *testing.T) {
	mux := NewMux()
	var clientConn atomic.Pointer[Conn]

	mux.Handle("branch.Push", func(ctx context.Context, req *Request) (any, error) {
		reqID, ok := RequestIDFromContext(ctx)
		if !ok || reqID != req.ID {
			return nil, fmt.Errorf("missing request ID in context")
		}
		var promptResp AskPassPromptResponse
		err := req.conn.Call(ctx, MethodAskPassPrompt, AskPassPromptRequest{
			ParentRequestID: reqID,
			HostAction:      "branch.Push",
			Prompt:          "Password for 'https://github.com':",
			Kind:            gitexec.AskPassHTTPSSecret,
			IsSecret:        true,
		}, &promptResp)
		if err != nil {
			return nil, err
		}
		if promptResp.Cancelled || promptResp.Value != "s3cr3t" {
			return nil, fmt.Errorf("unexpected askpass response: %+v", promptResp)
		}
		return map[string]bool{"pushed": true}, nil
	})

	clientMux := NewMux()
	clientMux.Handle(MethodAskPassPrompt, func(ctx context.Context, req *Request) (any, error) {
		var p AskPassPromptRequest
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		method, active := clientConn.Load().ActiveCallMethod(p.ParentRequestID)
		if !active || method != "branch.Push" {
			return nil, fmt.Errorf("%w: unsolicited askpass for parent=%d (active=%v method=%q)",
				ErrPermissionDenied, p.ParentRequestID, active, method)
		}
		return AskPassPromptResponse{Value: "s3cr3t"}, nil
	})

	client, server := newPipePair(t, mux, WithMux(clientMux))
	clientConn.Store(client)

	var out struct {
		Pushed bool `json:"pushed"`
	}
	if err := client.Call(context.Background(), "branch.Push", nil, &out); err != nil {
		t.Fatalf("branch.Push: %v", err)
	}
	if !out.Pushed {
		t.Fatal("expected pushed=true")
	}

	// Unsolicited askpass from server with non-existent parent_request_id must be rejected.
	var resp AskPassPromptResponse
	err := server.Call(context.Background(), MethodAskPassPrompt, AskPassPromptRequest{
		ParentRequestID: 999999,
		Prompt:          "Password:",
		Kind:            gitexec.AskPassHTTPSSecret,
		IsSecret:        true,
	}, &resp)
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("unsolicited askpass err = %v, want ErrPermissionDenied", err)
	}
}

func TestStructuredErrorRestoration(t *testing.T) {
	gitErrSample := &gitexec.GitError{
		Cmd:      []string{"git", "push", "--porcelain", "origin", "main"},
		Dir:      "/work/repo",
		ExitCode: 1,
		Stdout:   "!\trefs/heads/main:refs/heads/main\t[rejected] (fetch first)\n",
		Stderr:   "error: failed to push some refs to 'origin'",
	}

	cases := []struct {
		name  string
		err   error
		check func(t *testing.T, got error)
	}{
		{
			name: "branch.ErrBranchNotMerged",
			err:  fmt.Errorf("delete feature: %w", branch.ErrBranchNotMerged),
			check: func(t *testing.T, got error) {
				if !errors.Is(got, branch.ErrBranchNotMerged) {
					t.Fatalf("got %v, want errors.Is(ErrBranchNotMerged)", got)
				}
				if !strings.Contains(got.Error(), "delete feature") {
					t.Fatalf("lost context in message: %q", got.Error())
				}
			},
		},
		{
			name: "branch.ErrDirtyWorkingTree",
			err:  branch.ErrDirtyWorkingTree,
			check: func(t *testing.T, got error) {
				if !errors.Is(got, branch.ErrDirtyWorkingTree) {
					t.Fatalf("got %v, want errors.Is(ErrDirtyWorkingTree)", got)
				}
			},
		},
		{
			name: "worktree.ErrWorktreeDirty",
			err:  worktree.ErrWorktreeDirty,
			check: func(t *testing.T, got error) {
				if !errors.Is(got, worktree.ErrWorktreeDirty) {
					t.Fatalf("got %v, want errors.Is(ErrWorktreeDirty)", got)
				}
			},
		},
		{
			name: "context.Canceled",
			err:  context.Canceled,
			check: func(t *testing.T, got error) {
				if !errors.Is(got, context.Canceled) {
					t.Fatalf("got %v, want errors.Is(context.Canceled)", got)
				}
			},
		},
		{
			name: "*gitexec.GitError",
			err:  gitErrSample,
			check: func(t *testing.T, got error) {
				var ge *gitexec.GitError
				if !errors.As(got, &ge) {
					t.Fatalf("got %T (%v), want *gitexec.GitError", got, got)
				}
				if ge.Dir != gitErrSample.Dir || ge.ExitCode != gitErrSample.ExitCode ||
					ge.Stdout != gitErrSample.Stdout || ge.Stderr != gitErrSample.Stderr ||
					strings.Join(ge.Cmd, " ") != strings.Join(gitErrSample.Cmd, " ") {
					t.Fatalf("restored GitError = %+v, want %+v", ge, gitErrSample)
				}
			},
		},
		{
			name: "ErrPermissionDenied",
			err:  fmt.Errorf("%w: outside roots", ErrPermissionDenied),
			check: func(t *testing.T, got error) {
				if !errors.Is(got, ErrPermissionDenied) {
					t.Fatalf("got %v, want ErrPermissionDenied", got)
				}
			},
		},
		{
			name: "ErrProtocolMismatch",
			err:  fmt.Errorf("%w: client=2 server=1", ErrProtocolMismatch),
			check: func(t *testing.T, got error) {
				if !errors.Is(got, ErrProtocolMismatch) {
					t.Fatalf("got %v, want ErrProtocolMismatch", got)
				}
			},
		},
	}

	mux := NewMux()
	for _, tc := range cases {
		tc := tc
		mux.Handle("err."+tc.name, func(ctx context.Context, req *Request) (any, error) {
			return nil, tc.err
		})
	}
	client, _ := newPipePair(t, mux)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := client.Call(context.Background(), "err."+tc.name, nil, nil)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			tc.check(t, err)
		})
	}

	// Unknown method returns ErrMethodNotFound.
	if err := client.Call(context.Background(), "does.NotExist", nil, nil); !errors.Is(err, ErrMethodNotFound) {
		t.Fatalf("unknown method err = %v, want ErrMethodNotFound", err)
	}
}

func TestNotifyAndWireEventRoundTrip(t *testing.T) {
	gotCh := make(chan model.Event, 4)
	client, server := newPipePair(t, NewMux(), WithEventHandler(func(topic string, payload json.RawMessage) {
		if topic != TopicEvent {
			return
		}
		var we WireEvent
		if err := json.Unmarshal(payload, &we); err != nil {
			t.Errorf("unmarshal WireEvent: %v", err)
			return
		}
		gotCh <- we.Decode()
	}))
	_ = client

	now := time.Now().UTC().Truncate(time.Millisecond)
	sent := model.Event{
		Type:     model.EventRepoUpdated,
		At:       now,
		RepoPath: "/work/grove",
		Repo:     &model.RepoSummary{Name: "grove", Path: "/work/grove", Branch: "main"},
		Err:      branch.ErrDirtyWorkingTree,
	}
	if err := server.Notify(TopicEvent, EncodeEvent(sent)); err != nil {
		t.Fatalf("Notify: %v", err)
	}

	select {
	case got := <-gotCh:
		if got.Type != sent.Type || got.RepoPath != sent.RepoPath || got.Repo == nil || got.Repo.Branch != "main" {
			t.Fatalf("decoded event mismatch: %+v", got)
		}
		if !errors.Is(got.Err, branch.ErrDirtyWorkingTree) {
			t.Fatalf("decoded event err = %v, want ErrDirtyWorkingTree", got.Err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for event")
	}
}

func TestOversizedAndInvalidFrameRejection(t *testing.T) {
	// 1. Huge 4 GiB length prefix must fail immediately without allocating.
	var huge bytes.Buffer
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], 0xFFFFFFFF)
	huge.Write(hdr[:])
	if _, err := ReadFrame(&huge); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("huge header err = %v, want ErrFrameTooLarge", err)
	}

	// 2. Zero-length frame must fail with ErrInvalidFrame.
	var zero bytes.Buffer
	binary.BigEndian.PutUint32(hdr[:], 0)
	zero.Write(hdr[:])
	if _, err := ReadFrame(&zero); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("zero frame err = %v, want ErrInvalidFrame", err)
	}

	// 3. Control frame > MaxControlFrameBytes rejected on ReadFrame even if <= MaxPayloadFrameBytes.
	oversizedReq, err := json.Marshal(Frame{
		Type:   FrameRequest,
		ID:     1,
		Method: "test",
		Params: json.RawMessage(`"` + strings.Repeat("a", MaxControlFrameBytes) + `"`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var rawBuf bytes.Buffer
	binary.BigEndian.PutUint32(hdr[:], uint32(len(oversizedReq)))
	rawBuf.Write(hdr[:])
	rawBuf.Write(oversizedReq)
	if _, err := ReadFrame(&rawBuf); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversized req ReadFrame err = %v, want ErrFrameTooLarge", err)
	}

	// 4. WriteFrame rejects oversized control frame before writing.
	var out bytes.Buffer
	err = WriteFrame(&out, Frame{
		Type:   FrameRequest,
		ID:     1,
		Method: "test",
		Params: json.RawMessage(`"` + strings.Repeat("a", MaxControlFrameBytes) + `"`),
	})
	if !errors.Is(err, ErrFrameTooLarge) || out.Len() != 0 {
		t.Fatalf("WriteFrame oversized req = %v (wrote %d bytes), want ErrFrameTooLarge and 0 bytes", err, out.Len())
	}

	// 5. Payload frame > 1 MiB (e.g. 2 MiB diff response) IS allowed up to 32 MiB.
	largePayload := json.RawMessage(`"` + strings.Repeat("x", MaxControlFrameBytes+1024) + `"`)
	var okBuf bytes.Buffer
	if err := WriteFrame(&okBuf, Frame{Type: FrameResponse, ID: 7, Result: largePayload}); err != nil {
		t.Fatalf("WriteFrame 1MiB+ response: %v", err)
	}
	got, err := ReadFrame(&okBuf)
	if err != nil || got.Type != FrameResponse || got.ID != 7 {
		t.Fatalf("ReadFrame 1MiB+ response = %+v, %v", got, err)
	}
}

func TestCleanShutdownCancelsHandlersAndPendingCalls(t *testing.T) {
	started := make(chan struct{})
	handlerExited := make(chan struct{})

	mux := NewMux()
	mux.Handle("block", func(ctx context.Context, req *Request) (any, error) {
		close(started)
		<-ctx.Done()
		close(handlerExited)
		return nil, ctx.Err()
	})

	cPipe, sPipe := net.Pipe()
	server := NewConn(sPipe, WithMux(mux))
	client := NewConn(cPipe)

	callErr := make(chan error, 1)
	go func() {
		callErr <- client.Call(context.Background(), "block", nil, nil)
	}()
	<-started

	// Closing client fails pending call and causes server to cancel handler and exit cleanly.
	if err := client.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		t.Fatalf("client.Close: %v", err)
	}
	// Close must be idempotent.
	_ = client.Close()

	select {
	case err := <-callErr:
		if !errors.Is(err, ErrConnClosed) {
			t.Fatalf("pending call err = %v, want ErrConnClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending call hung after Close")
	}

	select {
	case <-handlerExited:
	case <-time.After(2 * time.Second):
		t.Fatal("server handler did not exit after peer closed")
	}

	select {
	case <-server.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("server.Done did not close after peer closed")
	}
	_ = server.Close()
}
