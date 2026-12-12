package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/remote/client"
	"grove/internal/remote/rpc"
	"grove/internal/remote/server"
)

type batchWorkspace struct {
	app.WorkspaceService
	repos []model.RepoSummary
}

func (w batchWorkspace) ScanAll(context.Context) ([]model.RepoSummary, error) {
	return w.repos, nil
}

type batchBranch struct{ app.BranchService }

func (batchBranch) InProgressOperation(_ context.Context, path string) (model.RepoOperationState, error) {
	switch filepath.Base(path) {
	case "0":
		return model.RepoOperationState{InProgress: true, Kind: model.OpMerge}, nil
	case "1":
		return model.RepoOperationState{}, errors.New("unreadable marker")
	case "23":
		return model.RepoOperationState{InProgress: true, Kind: model.OpRebase}, nil
	}
	return model.RepoOperationState{}, nil
}

func batchManager(t *testing.T, conn io.ReadWriteCloser) *Manager {
	t.Helper()
	sess, svc, err := client.NewServices(rpc.NewConn(conn), client.ClientOptions{HostID: "remote"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(Options{})
	m.hosts.Register(&app.HostSession{Meta: sess.Meta(), Services: svc, Status: app.HostOnline})
	t.Cleanup(m.Close)
	return m
}

func TestRemoteBatchRefresh(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{t.TempDir()}
	repos := make([]model.RepoSummary, 24)
	for i := range repos {
		repos[i].Path = filepath.Join(cfg.Roots[0], fmt.Sprint(i))
		if err := os.Mkdir(repos[i].Path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	repos[2].Path = t.TempDir() // Must be denied independently of the branch service error.
	handler, err := server.NewHandler(server.Config{AppConfig: cfg, Services: &app.Services{
		Workspace: batchWorkspace{repos: repos}, Branch: batchBranch{}, ScanConcurrency: 3,
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.Close() })
	local, remote := net.Pipe()
	go handler.ServeConn(t.Context(), remote)
	var requests, responses bytes.Buffer
	m := batchManager(t, struct {
		io.Reader
		io.Writer
		io.Closer
	}{io.TeeReader(local, &responses), io.MultiWriter(&requests, local), local})
	if _, err := m.RefreshHost(t.Context(), "remote"); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := m.Snapshot("remote")
	m.Close()
	ops := snapshot.RepoOperations
	if len(snapshot.Repos) != 24 || len(ops) != 2 || ops[repos[0].Path] != model.OpMerge || ops[repos[23].Path] != model.OpRebase {
		t.Fatalf("repos=%d operations=%v", len(snapshot.Repos), ops)
	}

	var methods []string
	var results []app.RepoOperationResult
	for requests.Len() > 0 {
		req, err := rpc.ReadFrame(&requests)
		if err != nil {
			t.Fatal(err)
		}
		res, err := rpc.ReadFrame(&responses)
		if err != nil || res.ID != req.ID {
			t.Fatalf("unexpected response for %s: id=%d err=%v", req.Method, res.ID, err)
		}
		if req.Method != rpc.MethodSessionHello {
			methods = append(methods, req.Method)
		}
		if req.Method == rpc.MethodBranchInProgressOperations {
			if err := json.Unmarshal(res.Result, &results); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Logf("24 repos: %d business RPCs %v", len(methods), methods)
	if !slices.Equal(methods, []string{server.MethodWorkspaceScanAll, rpc.MethodBranchInProgressOperations}) {
		t.Fatalf("unexpected methods %v", methods)
	}
	if len(results) != 24 || results[1].Error != "unreadable marker" || !strings.Contains(results[2].Error, "permission denied") || results[3] != (app.RepoOperationResult{}) {
		t.Fatalf("partial results: %+v", results)
	}
}

func TestRemoteLegacyRefresh(t *testing.T) {
	for _, tc := range []struct {
		name              string
		advertise, cancel bool
	}{
		{"no-capability", false, false},
		{"method-not-found", true, false},
		{"cancel", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				local, remote := net.Pipe()
				peer := rpc.NewConn(remote)
				defer peer.Close()
				var scans, batches, singles atomic.Int32
				peer.Handle(rpc.MethodSessionHello, func(context.Context, *rpc.Request) (any, error) {
					hello := rpc.HelloResponse{ProtocolVersion: 1}
					if tc.advertise {
						hello.Capabilities = []string{rpc.CapabilityBatchOps}
					}
					return hello, nil
				})
				peer.Handle(server.MethodWorkspaceScanAll, func(context.Context, *rpc.Request) (any, error) {
					scans.Add(1)
					repos := make([]model.RepoSummary, 24)
					for i := range repos {
						repos[i].Path = fmt.Sprintf("/repo/%d", i)
					}
					return repos, nil
				})
				peer.Handle(rpc.MethodBranchInProgressOperations, func(context.Context, *rpc.Request) (any, error) {
					batches.Add(1)
					return nil, rpc.ErrMethodNotFound
				})
				release := make(chan struct{})
				peer.Handle(server.MethodBranchInProgressOperation, func(context.Context, *rpc.Request) (any, error) {
					singles.Add(1)
					<-release
					return model.RepoOperationState{InProgress: true, Kind: model.OpMerge}, nil
				})

				m := batchManager(t, local)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() {
					_, err := m.RefreshHost(ctx, "remote")
					done <- err
				}()
				synctest.Wait()
				concurrent := singles.Load()
				if tc.cancel {
					cancel()
					synctest.Wait()
				}
				close(release)
				if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				t.Logf("24 repos: %d business RPCs (scan=%d batch=%d single=%d), blocked concurrently=%d",
					scans.Load()+batches.Load()+singles.Load(), scans.Load(), batches.Load(), singles.Load(), concurrent)
				if scans.Load() != 1 || batches.Load() > 1 || (batches.Load() == 1) != tc.advertise ||
					concurrent <= 1 || int(concurrent) != m.ServicesForHost("remote").ScanConcurrency {
					t.Fatal("unexpected RPC counts or concurrency")
				}
				if tc.cancel {
					if singles.Load() != concurrent {
						t.Fatal("queued requests started after cancellation")
					}
				} else if snap, _ := m.Snapshot("remote"); singles.Load() != 24 || len(snap.RepoOperations) != 24 {
					t.Fatalf("incomplete fallback: %v", snap.RepoOperations)
				}
			})
		})
	}
}
