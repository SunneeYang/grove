package mobile

import (
	"context"
	"sync"
	"testing"
	"time"

	"grove/internal/app"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
)

type intentCaptureWorkspace struct {
	app.WorkspaceService
	mu    sync.Mutex
	calls []refreshIntentCall
}

type refreshIntentCall struct {
	bg     bool
	shared bool
}

func (w *intentCaptureWorkspace) RefreshRepo(ctx context.Context, repoPath string) (model.RepoSummary, error) {
	w.mu.Lock()
	w.calls = append(w.calls, refreshIntentCall{
		bg:     gitexec.IsBackground(ctx),
		shared: workspace.UsesSharedScanCache(ctx),
	})
	w.mu.Unlock()
	return w.WorkspaceService.RefreshRepo(ctx, repoPath)
}

func (w *intentCaptureWorkspace) snapshot() []refreshIntentCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]refreshIntentCall, len(w.calls))
	copy(out, w.calls)
	return out
}

func TestReadReviewIntentBackgroundWatchVsForeground(t *testing.T) {
	f := newPeerFixture(t)

	f.mu.Lock()
	origSvc := f.service
	capture := &intentCaptureWorkspace{WorkspaceService: origSvc.Workspace}
	wrapped := *origSvc
	wrapped.Workspace = capture
	f.service = &wrapped
	f.watchID = f.next()
	f.readReview(true)
	f.mu.Unlock()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(capture.snapshot()) >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	calls := capture.snapshot()
	if len(calls) != 1 || !calls[0].bg || !calls[0].shared {
		t.Fatalf("readReview(true) RefreshRepo intent = %+v, want [{bg:true shared:true}]", calls)
	}

	// Foreground readReview(false) stays foreground (not background / not shared cache).
	// Re-bind f.service under f.mu in case an asynchronous hostsChanged snapshot
	// restored the unwrapped manager service pointer after readReview(true).
	f.mu.Lock()
	f.service = &wrapped
	f.readReview(false)
	f.mu.Unlock()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(capture.snapshot()) >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	calls = capture.snapshot()
	if len(calls) < 2 || calls[1].bg || calls[1].shared {
		t.Fatalf("readReview(false) RefreshRepo intent = %+v, want 2nd call {bg:false shared:false}", calls)
	}
}
