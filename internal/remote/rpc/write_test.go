package rpc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

type pacedReadConn struct {
	net.Conn
	bytesPerSecond int
	remaining      int
}

func (c *pacedReadConn) Read(p []byte) (int, error) {
	if c.remaining == 0 {
		time.Sleep(time.Second)
		c.remaining = c.bytesPerSecond
	}
	n, err := c.Conn.Read(p[:min(len(p), c.remaining)])
	c.remaining -= n
	return n, err
}

func TestWriteProgressChunkSize(t *testing.T) {
	for _, tc := range []struct{ size, want int }{{3000, 512}, {8100, 1012}, {1 << 20, 16 << 10}} {
		if got := writeProgressChunkSize(tc.size); got != tc.want {
			t.Errorf("writeProgressChunkSize(%d) = %d, want %d", tc.size, got, tc.want)
		}
	}
}

func TestWriteProgressStallTimer(t *testing.T) {
	for _, tc := range []struct{ size, rate, seconds int }{{3000, 128, 24}, {8100, 256, 32}} {
		t.Run(fmt.Sprintf("%d bytes at %d Bps", tc.size, tc.rate), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				local, peer := net.Pipe()
				server := NewConn(peer)
				defer server.Close()
				client := NewConn(&pacedReadConn{Conn: local, bytesPerSecond: tc.rate})
				defer client.Close()

				// Include the JSON envelope in the target response body length.
				empty, _, err := encodeFrame(Frame{Type: FrameResponse, ID: 1, Result: json.RawMessage(`""`)}, false)
				if err != nil {
					t.Fatal(err)
				}
				want := strings.Repeat("a", tc.size-len(empty))
				server.Handle("slow", func(context.Context, *Request) (any, error) { return want, nil })
				start := time.Now()
				var got string
				if err := client.Call(t.Context(), "slow", nil, &got); err != nil {
					t.Fatalf("Call after %s: %v (server: %v)", time.Since(start), err, server.Err())
				}
				elapsed := time.Since(start)
				if got != want || elapsed != time.Duration(tc.seconds)*time.Second {
					t.Fatalf("got %d bytes in %s, want %d in %ds", len(got), elapsed, len(want), tc.seconds)
				}
			})
		})
	}

	t.Run("slow trickling reader succeeds beyond stall timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			local, peer := net.Pipe()
			defer peer.Close()
			conn := NewConn(local, WithWriteStallTimeout(5*time.Second))
			defer conn.Close()

			payload := strings.Repeat("a", 10<<10)
			start := time.Now()
			notifyDone := make(chan error, 1)
			go func() { notifyDone <- conn.Notify(TopicEvent, payload) }()

			var wire bytes.Buffer
			var hdr [4]byte
			if _, err := io.ReadFull(peer, hdr[:]); err != nil {
				t.Fatalf("read header: %v", err)
			}
			wire.Write(hdr[:])
			remaining := int(binary.BigEndian.Uint32(hdr[:]) & frameLengthMask)

			buf := make([]byte, 256)
			for remaining > 0 {
				time.Sleep(250 * time.Millisecond)
				n := min(len(buf), remaining)
				if _, err := io.ReadFull(peer, buf[:n]); err != nil {
					t.Fatalf("read body chunk (remaining=%d): %v", remaining, err)
				}
				wire.Write(buf[:n])
				remaining -= n
			}

			if err := <-notifyDone; err != nil {
				t.Fatalf("Notify failed during active slow read: %v (conn err: %v)", err, conn.Err())
			}
			elapsed := time.Since(start)
			if elapsed <= 10*time.Second || elapsed >= 20*time.Second {
				t.Fatalf("elapsed = %s, want between 10s and 20s", elapsed)
			}
			if conn.Err() != nil {
				t.Fatalf("connection closed unexpectedly: %v", conn.Err())
			}
			got, err := ReadFrame(&wire)
			if err != nil {
				t.Fatalf("ReadFrame: %v", err)
			}
			var decoded string
			if err := json.Unmarshal(got.Payload, &decoded); err != nil || decoded != payload {
				t.Fatalf("decoded payload mismatch: err=%v len=%d", err, len(decoded))
			}
		})
	})

	t.Run("initial progress resets idle timer then stall closes connection", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			local, peer := net.Pipe()
			defer peer.Close()
			conn := NewConn(local, WithWriteStallTimeout(5*time.Second))
			defer conn.Close()

			payload := strings.Repeat("b", 10<<10)
			start := time.Now()
			notifyDone := make(chan error, 1)
			go func() { notifyDone <- conn.Notify(TopicEvent, payload) }()

			var hdr [4]byte
			if _, err := io.ReadFull(peer, hdr[:]); err != nil {
				t.Fatalf("read header: %v", err)
			}
			bodyLen := int(binary.BigEndian.Uint32(hdr[:]) & frameLengthMask)
			// Only a completed body write at t=3s can renew the header's deadline.
			time.Sleep(3 * time.Second)
			if _, err := io.ReadFull(peer, make([]byte, writeProgressChunkSize(bodyLen))); err != nil {
				t.Fatalf("read first body chunk: %v", err)
			}
			// Now stall completely. Connection must survive past the original 5s deadline (t=6s)...
			time.Sleep(3 * time.Second)
			select {
			case <-conn.Done():
				t.Fatalf("connection closed before idle timeout after progress: %v", conn.Err())
			default:
			}
			// ...and shut down once the 5s idle timer expires at t=8s.
			select {
			case <-conn.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("stalled connection did not close after idle timeout")
			}
			if elapsed := time.Since(start); elapsed != 8*time.Second {
				t.Fatalf("connection closed at %s, want 8s", elapsed)
			}
			if err := <-notifyDone; !errors.Is(err, ErrConnClosed) || conn.Err() == nil || !strings.Contains(conn.Err().Error(), "stalled") {
				t.Fatalf("Notify=%v, conn.Err=%v", err, conn.Err())
			}
		})
	})

	t.Run("trickle exceeding max frame duration closes connection", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			local, peer := net.Pipe()
			defer peer.Close()
			conn := NewConn(local, WithWriteStallTimeout(5*time.Second))
			defer conn.Close()

			payload := strings.Repeat("c", 32<<10)
			start := time.Now()
			notifyDone := make(chan error, 1)
			go func() { notifyDone <- conn.Notify(TopicEvent, payload) }()

			readerDone := make(chan struct{})
			go func() {
				defer close(readerDone)
				var hdr [4]byte
				if _, err := io.ReadFull(peer, hdr[:]); err != nil {
					return
				}
				bodyLen := int(binary.BigEndian.Uint32(hdr[:]) & frameLengthMask)
				buf := make([]byte, writeProgressChunkSize(bodyLen))
				for {
					select {
					case <-time.After(3 * time.Second):
					case <-conn.Done():
						return
					}
					if _, err := io.ReadFull(peer, buf); err != nil {
						return
					}
				}
			}()

			select {
			case <-conn.Done():
			case <-time.After(21 * time.Second):
				t.Fatal("pathological trickle did not hit max frame duration cap")
			}
			<-readerDone
			elapsed := time.Since(start)
			if elapsed < 19*time.Second || elapsed > 21*time.Second {
				t.Fatalf("cap elapsed = %s, want ~20s", elapsed)
			}
			if err := <-notifyDone; !errors.Is(err, ErrConnClosed) || conn.Err() == nil || !strings.Contains(conn.Err().Error(), "stalled") {
				t.Fatalf("Notify=%v, conn.Err=%v", err, conn.Err())
			}
		})
	})
}

func BenchmarkWriteFrameBodyWithProgressLarge(b *testing.B) {
	local, peer := net.Pipe()
	drained := make(chan error, 1)
	go func() {
		defer peer.Close()
		_, err := io.Copy(io.Discard, peer)
		drained <- err
	}()
	defer func() {
		local.Close()
		if err := <-drained; err != nil {
			b.Error(err)
		}
	}()

	body := make([]byte, 1<<20)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	writes := 0
	progress := func() { writes++ }
	for b.Loop() {
		if err := writeFrameBodyWithProgress(local, body, false, progress); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(writes)/float64(b.N), "writes/op")
}
