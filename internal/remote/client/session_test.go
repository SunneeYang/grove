package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"grove/internal/app"
	"grove/internal/remote/client"
	"grove/internal/remote/rpc"
)

func TestReconnectAfterWriteStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		attempt := 0
		err := client.ReconnectLoop(ctx, client.ReconnectConfig{
			Connect: func(context.Context) (*client.Session, *app.Services, error) {
				attempt++
				local, peer := net.Pipe()
				t.Cleanup(func() { _ = peer.Close() })
				go func(first bool) {
					req, err := rpc.ReadFrame(peer)
					if err != nil || req.Method != rpc.MethodSessionHello {
						t.Errorf("Hello: %v %v", req, err)
						return
					}
					hello, _ := json.Marshal(rpc.HelloResponse{ProtocolVersion: rpc.ProtocolVersion})
					if err := rpc.WriteFrame(peer, rpc.Frame{Type: rpc.FrameResponse, ID: req.ID, Result: hello}); err != nil {
						t.Error(err)
						return
					}
					if first {
						return // Stop reading, leaving both BatchFetch and the next heartbeat blocked.
					}
					req, err = rpc.ReadFrame(peer)
					if err != nil || req.Method != rpc.MethodSessionPing {
						t.Errorf("unexpected replay after reconnect: %+v, %v", req, err)
						return
					}
					_ = rpc.WriteFrame(peer, rpc.Frame{Type: rpc.FrameResponse, ID: req.ID})
				}(attempt == 1)
				conn := rpc.NewConn(local, rpc.WithWriteStallTimeout(2*time.Second))
				return client.NewServices(conn, client.ClientOptions{HeartbeatInterval: time.Second})
			},
			OnConnected: func(sess *client.Session, svc *app.Services) {
				if attempt == 1 {
					if _, err := svc.Workspace.BatchFetch(ctx, []string{"/repo"}); !errors.Is(err, rpc.ErrConnClosed) {
						t.Fatalf("stalled BatchFetch: %v", err)
					}
					return
				}
				if err := sess.Conn().Call(ctx, rpc.MethodSessionPing, nil, nil); err != nil {
					t.Fatalf("Ping after reconnect: %v", err)
				}
				cancel()
			},
			OnDisconnected: func(err error, _ time.Duration) {
				if err == nil || attempt > 1 {
					t.Fatalf("disconnect %d: %v", attempt, err)
				}
			},
		})
		if !errors.Is(err, context.Canceled) || attempt != 2 {
			t.Fatalf("reconnect attempts=%d err=%v", attempt, err)
		}
	})
}
