package main

import (
	"context"
	"net"
	"testing"
	"testing/synctest"

	"grove/internal/core/model"
	"grove/internal/remote/client"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

func TestServeRemoteScanOperationsConcurrency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local, remote := net.Pipe()
		peer := rpc.NewConn(remote)
		defer peer.Close()
		peer.Handle(rpc.MethodSessionHello, func(context.Context, *rpc.Request) (any, error) {
			return rpc.HelloResponse{ProtocolVersion: rpc.ProtocolVersion}, nil
		})
		started := make(chan struct{}, 2)
		release := make(chan struct{})
		peer.Handle(server.MethodBranchOperationState, func(context.Context, *rpc.Request) (any, error) {
			started <- struct{}{}
			<-release
			return model.RepoOperationState{}, nil
		})
		_, svc, err := client.NewServices(rpc.NewConn(local), client.ClientOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()
		if svc.ScanConcurrency <= 1 {
			t.Fatalf("remote ScanConcurrency = %d", svc.ScanConcurrency)
		}
		s := &serveServer{svc: svc}
		done := make(chan error, 1)
		go func() {
			_, err := s.handleRepoScanOperations(t.Context(), []byte(`{"paths":["/a","/b"]}`))
			done <- err
		}()
		synctest.Wait()
		concurrent := len(started)
		close(release)
		if err := <-done; err != nil || concurrent != 2 {
			t.Fatalf("concurrent remote operations = %d, err = %v", concurrent, err)
		}
	})
}
