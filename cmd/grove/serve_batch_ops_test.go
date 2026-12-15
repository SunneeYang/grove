package main

import (
	"context"
	"net"
	"testing"
	"testing/synctest"
	"time"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/core/eventbus"
	"grove/internal/remote/client"
	"grove/internal/remote/peer"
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

func TestServeBatchFetchIncludesHostID(t *testing.T) {
	localWS := newTestWorkspace(t)
	remoteWS := newTestWorkspace(t)
	remoteCfg, err := config.Load(remoteWS.configPath)
	if err != nil {
		t.Fatalf("load remote config: %v", err)
	}
	remoteBus := eventbus.New()
	remoteSvc := groveapp.NewServices(remoteCfg, remoteBus)
	t.Cleanup(remoteSvc.Close)

	remoteStore, err := peer.OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("open remote peer store: %v", err)
	}
	ph, err := server.NewPeerHost(server.PeerHostConfig{
		Config:     remoteCfg,
		Store:      remoteStore,
		Services:   remoteSvc,
		Bus:        remoteBus,
		ServerName: "Batch Peer",
		Version:    groveSidecarVersion,
	})
	if err != nil {
		t.Fatalf("NewPeerHost: %v", err)
	}
	t.Cleanup(func() { _ = ph.Close() })

	statuses, err := ph.Start([]string{"127.0.0.1:0"}, 0)
	if err != nil || len(statuses) == 0 || !statuses[0].Active {
		t.Fatalf("PeerHost.Start: statuses=%+v err=%v", statuses, err)
	}
	pw, err := ph.OpenPairingWindow(statuses[0].Address, 2*time.Minute)
	if err != nil {
		t.Fatalf("OpenPairingWindow: %v", err)
	}

	c := startTestServe(t, localWS.configPath, func(s *serveServer) {
		if s.watchCoord != nil {
			s.watchCoord.Close()
			s.watchCoord = nil
		}
	})
	var pairRes struct {
		Host HostConfigDTO `json:"host"`
	}
	c.call("remote.pairPeer", map[string]any{
		"inviteUri":   pw.InviteURI,
		"displayName": "Batch Peer",
		"roots":       []string{remoteWS.clean},
	}, &pairRes)
	peerID := pairRes.Host.ID

	deadline := time.Now().Add(8 * time.Second)
	online := false
	for time.Now().Before(deadline) {
		var listRes struct {
			Hosts []HostSnapshotDTO `json:"hosts"`
		}
		c.call("remote.listHosts", map[string]any{}, &listRes)
		for _, h := range listRes.Hosts {
			if h.Meta.ID == peerID && h.Status == string(groveapp.HostOnline) {
				online = true
				break
			}
		}
		if online {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !online {
		t.Fatalf("timed out waiting for peer %q online", peerID)
	}

	var batchRes struct {
		Result struct {
			Items []struct {
				model.BatchItemResult
				HostID string `json:"hostId"`
			} `json:"Items"`
		} `json:"result"`
	}
	c.call("workspace.batchFetch", map[string]any{"hostScope": ""}, &batchRes)
	seen := map[string]bool{}
	for _, item := range batchRes.Result.Items {
		seen[item.HostID] = true
	}
	if !seen[groveapp.LocalHostID] || !seen[peerID] {
		t.Fatalf("expected batch items for local and %q, got seen=%v items=%+v", peerID, seen, batchRes.Result.Items)
	}
}
