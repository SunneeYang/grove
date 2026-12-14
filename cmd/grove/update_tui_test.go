package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"grove/internal/buildinfo"
	"grove/internal/config"
	"grove/internal/updater"
)

type stubUpdateChecker struct {
	mu       sync.Mutex
	calls    int
	lastOpts updater.CheckOptions
	update   *updater.AvailableUpdate
	err      error
	checked  chan updater.CheckOptions
}

func (s *stubUpdateChecker) Check(_ context.Context, opts updater.CheckOptions) (*updater.AvailableUpdate, error) {
	s.mu.Lock()
	s.calls++
	s.lastOpts = opts
	up := s.update.Clone()
	err := s.err
	ch := s.checked
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- opts:
		default:
		}
	}
	return up, err
}

func (s *stubUpdateChecker) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func TestCLISubcommandsNeverCheckForUpdatesAndVersionWorks(t *testing.T) {
	var factoryCalls atomic.Int32
	origFactory := newDefaultUpdateChecker
	newDefaultUpdateChecker = func() updateChecker {
		factoryCalls.Add(1)
		return &stubUpdateChecker{err: errors.New("CLI must not trigger update checks")}
	}
	t.Cleanup(func() { newDefaultUpdateChecker = origFactory })

	w := newTestWorkspace(t)

	for _, args := range [][]string{
		{"status"},
		{"dirty"},
		{"health", "alpha"},
		{"clean", "--dry-run", "alpha"},
		{"--help"},
	} {
		var out bytes.Buffer
		cmdArgs := args
		if args[0] != "--help" {
			cmdArgs = append(slices.Clone(args), "--config", w.configPath)
		}
		if err := run(t.Context(), cmdArgs, &out); err != nil {
			t.Fatalf("grove %v: %v", args, err)
		}
		if strings.Contains(strings.ToLower(out.String()), "update available") {
			t.Fatalf("grove %v unexpectedly printed update banner:\n%s", args, out.String())
		}
	}

	wantVersion := "grove v" + buildinfo.NormalizedVersion() + "\n"
	for _, args := range [][]string{{"--version"}, {"version"}} {
		var out bytes.Buffer
		if err := run(t.Context(), args, &out); err != nil {
			t.Fatalf("grove %v: %v", args, err)
		}
		if out.String() != wantVersion {
			t.Fatalf("grove %v = %q, want %q", args, out.String(), wantVersion)
		}
	}
	if err := run(t.Context(), []string{"version", "extra"}, &bytes.Buffer{}); err == nil {
		t.Fatal("grove version extra succeeded unexpectedly")
	}

	if got := factoryCalls.Load(); got != 0 {
		t.Fatalf("CLI subcommands created update checker %d times, want 0", got)
	}
}

func TestTUIBackgroundUpdateNotifyAutoAndManualPolicies(t *testing.T) {
	t.Run("notify policy checks in background and shows badge", func(t *testing.T) {
		_, m := appFixture(t, "")
		t.Cleanup(func() {
			m.stopUpdateScheduler()
			m.stopAllRemote()
		})
		m.width, m.height = 120, 32
		m.cfg.Update.Policy = config.UpdatePolicyNotify

		checker := &stubUpdateChecker{
			update: &updater.AvailableUpdate{
				Version:        "0.8.0",
				Notes:          "- Faster diff engine\n- Signed releases",
				ReleasePageURL: "https://github.com/SunneeYang/grove/releases/tag/v0.8.0",
			},
			checked: make(chan updater.CheckOptions, 1),
		}
		m.updateChecker = checker
		m.updateStartupDelay = 5 * time.Millisecond
		m.updateCheckInterval = time.Hour

		msgs := make(chan tea.Msg, 4)
		m.setSendMsg(func(msg tea.Msg) { msgs <- msg })
		m.startUpdateScheduler()

		select {
		case opts := <-checker.checked:
			wantTarget := runtime.GOOS + "-" + runtime.GOARCH
			if opts.Target != wantTarget || opts.FeedURL != buildinfo.ManifestURL(wantTarget) {
				t.Fatalf("unexpected check options: %+v", opts)
			}
			if opts.CurrentVersion != buildinfo.NormalizedVersion() || opts.AppID != buildinfo.AppIdentifier {
				t.Fatalf("unexpected buildinfo options: %+v", opts)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for background update check")
		}

		select {
		case msg := <-msgs:
			m.Update(msg)
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for updateCheckMsg")
		}
		m.stopUpdateScheduler()

		bar := ansi.Strip(m.topBar())
		assertContains(t, bar, "↑ v0.8.0")
		if !slices.ContainsFunc(m.paletteActions(), func(a paletteAction) bool {
			return a.scope == "view-update" && strings.Contains(a.label, "View Update Details (v0.8.0)")
		}) {
			t.Fatal("command palette missing View Update Details (v0.8.0)")
		}
	})

	t.Run("auto policy in shared config stays notify-only in TUI", func(t *testing.T) {
		_, m := appFixture(t, "")
		t.Cleanup(func() {
			m.stopUpdateScheduler()
			m.stopAllRemote()
		})
		m.cfg.Update.Policy = config.UpdatePolicyAuto

		checker := &stubUpdateChecker{
			update:  &updater.AvailableUpdate{Version: "0.8.1", Notes: "Bug fixes"},
			checked: make(chan updater.CheckOptions, 1),
		}
		m.updateChecker = checker
		m.updateStartupDelay = 5 * time.Millisecond
		m.updateCheckInterval = time.Hour

		msgs := make(chan tea.Msg, 4)
		m.setSendMsg(func(msg tea.Msg) { msgs <- msg })
		m.startUpdateScheduler()

		select {
		case msg := <-msgs:
			m.Update(msg)
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for auto-policy notify check")
		}
		m.stopUpdateScheduler()

		if checker.callCount() == 0 {
			t.Fatal("expected check to run under policy=auto")
		}
		if m.notifiableUpdate() == nil || m.notifiableUpdate().Version != "0.8.1" {
			t.Fatalf("expected notify-only update v0.8.1, got %+v", m.notifiableUpdate())
		}
		if m.dialog != nil {
			t.Fatalf("background check should not interrupt with modal dialog, got %+v", m.dialog)
		}
	})

	t.Run("manual policy skips background check", func(t *testing.T) {
		_, m := appFixture(t, "")
		t.Cleanup(func() {
			m.stopUpdateScheduler()
			m.stopAllRemote()
		})
		m.cfg.Update.Policy = config.UpdatePolicyManual

		checker := &stubUpdateChecker{
			update: &updater.AvailableUpdate{Version: "0.8.2"},
		}
		m.updateChecker = checker
		m.updateStartupDelay = 5 * time.Millisecond
		m.updateCheckInterval = 10 * time.Millisecond
		m.startUpdateScheduler()

		time.Sleep(40 * time.Millisecond)
		m.stopUpdateScheduler()

		if got := checker.callCount(); got != 0 {
			t.Fatalf("manual policy invoked background check %d times, want 0", got)
		}
	})

	t.Run("background error is silent while manual error surfaces notice", func(t *testing.T) {
		_, m := appFixture(t, "")
		t.Cleanup(func() { m.stopAllRemote() })
		m.updateChecker = &stubUpdateChecker{err: errors.New("network unreachable")}

		m.Update(updateCheckMsg{manual: false, err: errors.New("offline")})
		if m.lastErr != nil || m.toast.text != "" {
			t.Fatalf("background failure should be silent, got lastErr=%+v toast=%+v", m.lastErr, m.toast)
		}

		drain(t, m, m.checkForUpdatesManual())
		if m.lastErr == nil || !strings.Contains(m.lastErr.summary, "Update check failed") {
			t.Fatalf("manual failure should surface error, got %+v", m.lastErr)
		}
	})
}

func TestTUIUpdateRemindLaterSkipAndManualCheck(t *testing.T) {
	w, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })
	m.configPath = w.configPath
	m.width, m.height = 120, 32

	checker := &stubUpdateChecker{
		update: &updater.AvailableUpdate{
			Version:        "0.8.0",
			Notes:          "New release notes",
			ReleasePageURL: "https://github.com/SunneeYang/grove/releases/tag/v0.8.0",
		},
	}
	m.updateChecker = checker

	// 1. Background check surfaces badge.
	m.Update(updateCheckMsg{manual: false, update: checker.update.Clone()})
	assertContains(t, ansi.Strip(m.topBar()), "↑ v0.8.0")

	// 2. Remind Me Later ('l') suppresses badge for this session only (not persisted).
	m.openUpdateDialog()
	keys(t, m, "l")
	if m.dialog != nil {
		t.Fatal("Remind Later did not close update dialog")
	}
	if m.updateDismissed != "0.8.0" {
		t.Fatalf("updateDismissed = %q, want 0.8.0", m.updateDismissed)
	}
	if strings.Contains(ansi.Strip(m.topBar()), "↑ v0.8.0") {
		t.Fatal("badge still visible after Remind Later")
	}
	reloaded, err := config.Load(w.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Update.SkippedVersion != "" {
		t.Fatalf("Remind Later unexpectedly persisted SkippedVersion=%q", reloaded.Update.SkippedVersion)
	}

	// Subsequent background check for same version stays suppressed; newer version notifies.
	m.Update(updateCheckMsg{manual: false, update: checker.update.Clone()})
	if m.notifiableUpdate() != nil {
		t.Fatal("same version should stay suppressed after Remind Later")
	}
	m.Update(updateCheckMsg{manual: false, update: &updater.AvailableUpdate{Version: "0.9.0", Notes: "Even newer"}})
	assertContains(t, ansi.Strip(m.topBar()), "↑ v0.9.0")

	// 3. Skip This Version ('s') persists to config.toml and hides badge.
	m.openUpdateDialog()
	keys(t, m, "s")
	if m.dialog != nil {
		t.Fatal("Skip This Version did not close update dialog")
	}
	if m.cfg.Update.SkippedVersion != "0.9.0" {
		t.Fatalf("cfg.Update.SkippedVersion = %q, want 0.9.0", m.cfg.Update.SkippedVersion)
	}
	if strings.Contains(ansi.Strip(m.topBar()), "↑ v0.9.0") {
		t.Fatal("badge still visible after Skip This Version")
	}
	reloaded, err = config.Load(w.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Update.SkippedVersion != "0.9.0" {
		t.Fatalf("persisted SkippedVersion = %q, want 0.9.0", reloaded.Update.SkippedVersion)
	}

	// Background check for skipped version stays suppressed.
	m.Update(updateCheckMsg{manual: false, update: &updater.AvailableUpdate{Version: "0.9.0"}})
	if m.notifiableUpdate() != nil {
		t.Fatal("skipped version should stay suppressed on background check")
	}

	// 4. Manual Check for Updates via Command Palette STILL opens skipped version.
	checker.update = &updater.AvailableUpdate{Version: "0.9.0", Notes: "Skipped version notes"}
	checkAction := paletteAction{}
	for _, a := range m.paletteActions() {
		if a.scope == "check-updates" {
			checkAction = a
			break
		}
	}
	if checkAction.scope != "check-updates" {
		t.Fatal("command palette missing Check for Updates action")
	}
	drain(t, m, m.runPaletteAction(checkAction))
	if m.dialog == nil || m.dialog.kind != "update-details" {
		t.Fatalf("manual Check for Updates should open update-details for skipped version, got %+v", m.dialog)
	}
	assertContains(t, ansi.Strip(m.View()), "Update Available", "v0.9.0", "Skipped version notes")

	// 5. Manual check when already up to date reports toast and clears available update.
	keys(t, m, "esc")
	checker.update = nil
	drain(t, m, m.checkForUpdatesManual())
	if m.dialog != nil {
		t.Fatalf("up-to-date manual check should not open modal, got %+v", m.dialog)
	}
	assertContains(t, m.toast.text, "up to date")
}

func TestTUIUpdateDialogRenderScrollActionsAndSettings(t *testing.T) {
	w, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })
	m.configPath = w.configPath
	var clipboard bytes.Buffer
	m.output = &clipboard

	var openedURL string
	m.openURLFn = func(_ context.Context, rawURL string) error {
		openedURL = rawURL
		return nil
	}

	var longNotes strings.Builder
	for i := range 30 {
		longNotes.WriteString("- Change line ")
		longNotes.WriteByte(byte('A' + i%26))
		longNotes.WriteString("\n")
	}
	// Include a control sequence to verify terminalText sanitization.
	longNotes.WriteString("\x1b[31mInjected\x1b[0m\n")

	m.availableUpdate = &updater.AvailableUpdate{
		Version:        "0.8.0",
		Date:           time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC),
		Notes:          longNotes.String(),
		ReleasePageURL: "https://github.com/SunneeYang/grove/releases/tag/v0.8.0",
	}

	// Render across tiny, narrow, and wide sizes without panics.
	m.openUpdateDialog()
	for _, sz := range []tea.WindowSizeMsg{{Width: 1, Height: 1}, {Width: 24, Height: 8}, {Width: 80, Height: 20}, {Width: 140, Height: 36}} {
		m.Update(sz)
		view := m.View()
		assertViewSize(t, view, sz.Width, sz.Height)
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	plain := ansi.Strip(m.View())
	assertContains(t, plain, "Update Available", "v"+buildinfo.NormalizedVersion(), "v0.8.0", "https://github.com/SunneeYang/grove/releases/tag/v0.8.0", "Release Notes")
	if strings.Contains(m.View(), "\x1b[31mInjected") {
		t.Fatal("update dialog failed to sanitize control sequences in release notes")
	}

	// Scroll down, open URL ('o'), copy URL ('y'), close ('esc').
	keys(t, m, "j", "j", "pgdown")
	if m.dialog.index <= 0 {
		t.Fatalf("expected update dialog scroll index > 0, got %d", m.dialog.index)
	}
	keys(t, m, "o")
	if openedURL != "https://github.com/SunneeYang/grove/releases/tag/v0.8.0" {
		t.Fatalf("opened URL = %q, want release URL", openedURL)
	}
	keys(t, m, "y")
	wantOSC52 := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(openedURL)) + "\x07"
	if !strings.Contains(clipboard.String(), wantOSC52) {
		t.Fatalf("clipboard missing release URL OSC 52 payload: %q", clipboard.String())
	}
	keys(t, m, "esc")
	if m.dialog != nil {
		t.Fatal("Esc did not close update dialog")
	}
	if m.updateDismissed != "" || m.cfg.Update.SkippedVersion != "" {
		t.Fatal("Esc should not dismiss or skip the update")
	}

	// Settings -> Appearance exposes Update policy and Skipped version reset.
	m.cfg.Update.SkippedVersion = "0.8.0"
	drain(t, m, m.openSettings(settingsAppearance))
	s := m.dialog.settings
	s.rail = false
	fields := m.settingsFields(s)
	policyIdx := slices.IndexFunc(fields, func(f settingField) bool { return f.label == "Update policy" })
	skipIdx := slices.IndexFunc(fields, func(f settingField) bool { return f.label == "Skipped version" })
	if policyIdx < 0 || skipIdx < 0 {
		t.Fatalf("expected Update policy and Skipped version fields in settingsAppearance, got %+v", fields)
	}
	s.index = policyIdx
	keys(t, m, "right") // notify -> auto
	if s.next.Update.Policy != config.UpdatePolicyAuto {
		t.Fatalf("policy after right = %q, want auto", s.next.Update.Policy)
	}
	keys(t, m, "right") // auto -> manual
	if s.next.Update.Policy != config.UpdatePolicyManual {
		t.Fatalf("policy after second right = %q, want manual", s.next.Update.Policy)
	}
	s.index = skipIdx
	keys(t, m, "enter") // reset skipped version
	if s.next.Update.SkippedVersion != "" {
		t.Fatalf("skipped version not cleared on Enter: %q", s.next.Update.SkippedVersion)
	}
	drain(t, m, special(m, tea.KeyCtrlS))
	reloaded, err := config.Load(w.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Update.Policy != config.UpdatePolicyManual || reloaded.Update.SkippedVersion != "" {
		t.Fatalf("saved update settings = %+v, want manual + empty skipped_version", reloaded.Update)
	}
}
