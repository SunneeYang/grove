package rpc

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestWriteTurnAndCancelOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local, peer := net.Pipe()
		defer peer.Close()
		conn := NewConn(local)
		defer conn.Close()
		read := func() Frame {
			t.Helper()
			frame, err := ReadFrame(peer)
			if err != nil {
				t.Fatal(err)
			}
			return frame
		}
		push := make(chan error, 1)
		go func() { push <- conn.Call(t.Context(), "Push", nil, nil) }()
		req := read()

		// Leave the next request blocked in Write, then time out behind it too.
		for _, method := range []string{"slow", MethodSessionPing} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			err := conn.Call(ctx, method, nil, nil)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) || conn.Err() != nil {
				t.Fatalf("%s: %v, connection: %v", method, err, conn.Err())
			}
		}
		if err := WriteFrame(peer, Frame{Type: FrameResponse, ID: req.ID}); err != nil {
			t.Fatal(err)
		}
		if err := <-push; err != nil {
			t.Fatalf("unrelated Push failed: %v", err)
		}
		slow, cancel := read(), read()
		if slow.Method != "slow" || cancel.Type != FrameCancel || cancel.ID != slow.ID {
			t.Fatalf("out-of-order cancellation: %+v %+v", slow, cancel)
		}
		go func() { push <- conn.Notify("after", nil) }()
		if next := read(); next.Topic != "after" {
			t.Fatalf("expired Ping reached peer: %+v", next)
		}
		if err := <-push; err != nil {
			t.Fatal(err)
		}
	})
}

func TestWriteStallShutdown(t *testing.T) {
	for _, blocked := range []FrameKind{FrameRequest, FrameCancel} {
		t.Run(string(blocked), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				local, peer := net.Pipe()
				defer peer.Close()
				conn := NewConn(local, WithWriteStallTimeout(5*time.Second))
				defer conn.Close()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- conn.Call(ctx, "slow", nil, nil) }()
				if blocked == FrameCancel {
					if _, err := ReadFrame(peer); err != nil {
						t.Fatal(err)
					}
				}
				synctest.Wait()
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel: %v", err)
				}
				synctest.Wait()
				pingCtx, stop := context.WithTimeout(t.Context(), time.Second)
				defer stop()
				if err := conn.Call(pingCtx, MethodSessionPing, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("Ping: %v", err)
				}
				if conn.Err() != nil {
					t.Fatalf("caller timeout killed connection: %v", conn.Err())
				}
				go func() { done <- conn.Call(t.Context(), "BatchFetch", nil, nil) }()
				select {
				case <-conn.Done():
				case <-time.After(5 * time.Second):
					t.Fatal("write stall did not close the transport")
				}
				if err := <-done; !errors.Is(err, ErrConnClosed) || !strings.Contains(conn.Err().Error(), "stalled") {
					t.Fatalf("BatchFetch: %v, connection: %v", err, conn.Err())
				}
			})
		})
	}
}

func TestCloseWithFullWriteQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local, peer := net.Pipe()
		defer peer.Close()
		conn := NewConn(local)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- conn.Call(ctx, "slow", nil, nil) }()
		synctest.Wait()
		for range cap(conn.writes) {
			go func() { _ = conn.Notify("event", nil) }()
		}
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel with full queue: %v", err)
		}
		pingCtx, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		if err := conn.Call(pingCtx, MethodSessionPing, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Ping with full queue: %v", err)
		}
		if err := conn.Close(); err != nil || !errors.Is(conn.Err(), ErrConnClosed) {
			t.Fatalf("Close: %v, connection: %v", err, conn.Err())
		}
	})
}
