package main

import (
	"testing"

	"grove/internal/mobile"
)

type fakeMobileSession struct {
	state       mobile.State
	previewURLs []string
	pauseCalls  int
	resumeCalls int
	closeCalls  int
}

func (f *fakeMobileSession) Snapshot() mobile.State { return f.state }

func (f *fakeMobileSession) Actions() mobile.Actions {
	return mobile.Actions{
		Preview: func(u string) {
			f.previewURLs = append(f.previewURLs, u)
		},
	}
}

func (f *fakeMobileSession) Pause()     { f.pauseCalls++ }
func (f *fakeMobileSession) ResumeNow() { f.resumeCalls++ }
func (f *fakeMobileSession) Close()     { f.closeCalls++ }

func TestP2_7_HotLaunchDeepLinkBackgroundNetworkAndResumeCoalesce(t *testing.T) {
	var suspendUICalls, resumeUICalls int
	life := newAppLifecycle(
		func() { suspendUICalls++ },
		func() { resumeUICalls++ },
	)

	// 1. Cold-launch deep link arrives before controller attaches: queued and delivered once on Attach.
	coldURI := "grove-pair://127.0.0.1:9443?fp=AA11BB22&s=coldsecret"
	life.HandleOpenURL("  " + coldURI + "  ")
	life.HandleOpenURL("https://example.com/ignored")

	sess := &fakeMobileSession{}
	stopCalled := 0
	life.Attach(sess, func() { stopCalled++ })

	if len(sess.previewURLs) != 1 || sess.previewURLs[0] != coldURI {
		t.Fatalf("cold launch deep link not delivered once on attach: %+v", sess.previewURLs)
	}

	// 2. Android singleTask hot-launch sequence:
	// OnSuspend -> (in background) OnOpenURL -> NetworkChanged(online=true) -> OnResume -> OnActivate.
	life.HandleSuspend()
	if sess.pauseCalls != 1 || suspendUICalls != 1 {
		t.Fatalf("expected 1 Pause + 1 onSuspendUI, got pause=%d ui=%d", sess.pauseCalls, suspendUICalls)
	}

	hotURI := "grove-pair://10.0.0.8:7443?fp=CC33DD44&s=hotsecret"
	life.HandleOpenURL(hotURI)
	if len(sess.previewURLs) != 1 {
		t.Fatalf("deep link must NOT fire while paused in background, got %+v", sess.previewURLs)
	}

	// Background network change MUST NOT lift Pause()!
	life.HandleNetworkChanged(true)
	if sess.resumeCalls != 0 {
		t.Fatalf("background NetworkChanged(true) called ResumeNow %d times, want 0", sess.resumeCalls)
	}

	// OnResume restores foreground, resumes once, and delivers the queued hot-launch deep link once.
	life.HandleResume()
	if sess.resumeCalls != 1 || resumeUICalls != 1 {
		t.Fatalf("expected 1 ResumeNow + 1 onResumeUI, got resume=%d ui=%d", sess.resumeCalls, resumeUICalls)
	}
	if len(sess.previewURLs) != 2 || sess.previewURLs[1] != hotURI {
		t.Fatalf("hot launch deep link not delivered on resume: %+v", sess.previewURLs)
	}

	// Back-to-back OnActivate right after OnResume must coalesce (no duplicate ResumeNow).
	life.HandleResume()
	if sess.resumeCalls != 1 {
		t.Fatalf("back-to-back activate/resume should coalesce, got resumeCalls=%d", sess.resumeCalls)
	}

	// 3. Foreground network change reconnects immediately.
	life.HandleNetworkChanged(true)
	if sess.resumeCalls != 2 {
		t.Fatalf("foreground NetworkChanged(true) should trigger ResumeNow, got %d", sess.resumeCalls)
	}

	// 4. Deep link arriving while Busy != "" is queued in memory and flushed once idle.
	sess.state.Busy = "Committing…"
	busyURI := "grove-pair://10.0.0.9:7443?fp=EE55FF66&s=busysecret"
	life.HandleOpenURL(busyURI)
	if len(sess.previewURLs) != 2 {
		t.Fatalf("deep link must queue while Busy, got %+v", sess.previewURLs)
	}
	sess.state.Busy = ""
	life.HandleSnapshot(sess.state)
	if len(sess.previewURLs) != 3 || sess.previewURLs[2] != busyURI {
		t.Fatalf("queued busy deep link not delivered once idle: %+v", sess.previewURLs)
	}

	// 5. Quit cleans up sync, UI, and controller cleanly.
	life.HandleQuit()
	if stopCalled != 1 || sess.closeCalls != 1 || suspendUICalls != 2 {
		t.Fatalf("quit cleanup mismatch: stop=%d close=%d suspendUI=%d", stopCalled, sess.closeCalls, suspendUICalls)
	}
}
