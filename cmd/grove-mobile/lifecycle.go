package main

import (
	"strings"
	"sync"

	"grove/internal/mobile"
)

type mobileSession interface {
	Snapshot() mobile.State
	Actions() mobile.Actions
	Pause()
	ResumeNow()
	Close()
}

// appLifecycle coordinates foreground/background transitions, hot/cold grove-pair://
// deep links, and network callbacks without waking paused sessions in the background
// or losing URLs delivered between Pause and Resume.
type appLifecycle struct {
	mu          sync.Mutex
	foreground  bool
	paused      bool
	pendingURL  string // in-memory only, never persisted
	ctrl        mobileSession
	stopSync    func()
	onSuspendUI func()
	onResumeUI  func()
}

func newAppLifecycle(onSuspendUI, onResumeUI func()) *appLifecycle {
	return &appLifecycle{
		foreground:  true,
		onSuspendUI: onSuspendUI,
		onResumeUI:  onResumeUI,
	}
}

func (l *appLifecycle) Attach(ctrl mobileSession, stopSync func()) {
	l.mu.Lock()
	oldStop := l.stopSync
	oldCtrl := l.ctrl
	l.ctrl = ctrl
	l.stopSync = stopSync
	shouldPause := !l.foreground
	if shouldPause {
		l.paused = true
	} else {
		l.paused = false
	}
	l.mu.Unlock()

	if oldStop != nil {
		oldStop()
	}
	if oldCtrl != nil {
		oldCtrl.Close()
	}
	if shouldPause {
		ctrl.Pause()
		return
	}
	l.flushPendingURL()
}

func (l *appLifecycle) Controller() mobileSession {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ctrl
}

func (l *appLifecycle) HandleOpenURL(raw string) {
	u := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(u), "grove-pair://") {
		return
	}
	l.mu.Lock()
	ctrl := l.ctrl
	canDeliverNow := ctrl != nil && l.foreground && !l.paused
	if !canDeliverNow {
		l.pendingURL = u
		l.mu.Unlock()
		return
	}
	l.mu.Unlock()

	if ctrl.Snapshot().Busy != "" {
		l.mu.Lock()
		l.pendingURL = u
		l.mu.Unlock()
		return
	}
	if act := ctrl.Actions(); act.Preview != nil {
		act.Preview(u)
	}
}

func (l *appLifecycle) HandleSuspend() {
	l.mu.Lock()
	l.foreground = false
	ctrl := l.ctrl
	needPause := ctrl != nil && !l.paused
	if needPause {
		l.paused = true
	}
	onSuspend := l.onSuspendUI
	l.mu.Unlock()

	if onSuspend != nil {
		onSuspend()
	}
	if needPause {
		ctrl.Pause()
	}
}

// HandleResume handles both Power.OnResume and App.OnActivate while coalescing
// back-to-back activations so ResumeNow is only issued once per pause cycle.
func (l *appLifecycle) HandleResume() {
	l.mu.Lock()
	wasForeground := l.foreground
	l.foreground = true
	ctrl := l.ctrl
	needResume := ctrl != nil && l.paused
	if needResume {
		l.paused = false
	}
	onResume := l.onResumeUI
	l.mu.Unlock()

	if !wasForeground && onResume != nil {
		onResume()
	}
	if needResume {
		ctrl.ResumeNow()
	}
	l.flushPendingURL()
}

// HandleNetworkChanged triggers immediate reconnect ONLY when the app is active
// in the foreground; background network events must NEVER lift Pause().
func (l *appLifecycle) HandleNetworkChanged(online bool) {
	if !online {
		return
	}
	l.mu.Lock()
	ctrl := l.ctrl
	active := ctrl != nil && l.foreground && !l.paused
	l.mu.Unlock()
	if active {
		ctrl.ResumeNow()
	}
}

// HandleSnapshot delivers any queued deep link once foreground and idle.
func (l *appLifecycle) HandleSnapshot(s mobile.State) {
	if s.Busy != "" {
		return
	}
	l.flushPendingURL()
}

func (l *appLifecycle) flushPendingURL() {
	l.mu.Lock()
	ctrl := l.ctrl
	if ctrl == nil || !l.foreground || l.paused || l.pendingURL == "" {
		l.mu.Unlock()
		return
	}
	l.mu.Unlock()

	if ctrl.Snapshot().Busy != "" {
		return
	}

	l.mu.Lock()
	if l.ctrl != ctrl || !l.foreground || l.paused || l.pendingURL == "" {
		l.mu.Unlock()
		return
	}
	u := l.pendingURL
	l.pendingURL = ""
	l.mu.Unlock()

	if act := ctrl.Actions(); act.Preview != nil {
		act.Preview(u)
	}
}

func (l *appLifecycle) HandleQuit() {
	l.mu.Lock()
	l.foreground = false
	l.pendingURL = ""
	stop := l.stopSync
	ctrl := l.ctrl
	l.stopSync = nil
	l.ctrl = nil
	onSuspend := l.onSuspendUI
	l.mu.Unlock()

	if onSuspend != nil {
		onSuspend()
	}
	if stop != nil {
		stop()
	}
	if ctrl != nil {
		ctrl.Close()
	}
}
