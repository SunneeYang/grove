package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
	"grove/internal/core/gitexec"
	remotessh "grove/internal/remote/ssh"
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

type funcUpdateChecker struct {
	fn func(ctx context.Context, opts updater.CheckOptions) (*updater.AvailableUpdate, error)
}

func (f funcUpdateChecker) Check(ctx context.Context, opts updater.CheckOptions) (*updater.AvailableUpdate, error) {
	return f.fn(ctx, opts)
}

func TestTUIManualUpdateDoesNotOverwriteActiveDialogs(t *testing.T) {
	t.Run("preserves active AskPass prompt and reply channel", func(t *testing.T) {
		_, m := appFixture(t, "")
		t.Cleanup(func() { m.stopAllRemote() })
		m.width, m.height = 120, 32
		m.updateChecker = &stubUpdateChecker{
			update: &updater.AvailableUpdate{Version: "0.9.0", Notes: "Security fix"},
		}

		// Start manual check before AskPass opens; deliver result after AskPass is active.
		checkCmd := m.checkForUpdatesManual()
		if checkCmd == nil {
			t.Fatal("expected non-nil manual update check cmd")
		}

		msgs := make(chan tea.Msg, 4)
		handler := m.newAskPassHandler(t.Context(), func(msg tea.Msg) { msgs <- msg })
		type askResult struct {
			resp gitexec.AskPassResponse
			err  error
		}
		resCh := make(chan askResult, 1)
		go func() {
			resp, err := handler(t.Context(), gitexec.AskPassRequest{
				Prompt:   "Password for 'https://github.com':",
				Kind:     gitexec.AskPassHTTPSSecret,
				IsSecret: true,
			})
			resCh <- askResult{resp, err}
		}()

		select {
		case msg := <-msgs:
			m.Update(msg)
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for askPassPromptMsg")
		}
		askDialog := m.dialog
		if askDialog == nil || askDialog.kind != "askpass" {
			t.Fatalf("expected askpass dialog, got %+v", askDialog)
		}

		// Deliver async manual check result while AskPass is open.
		m.Update(checkCmd())

		if m.dialog != askDialog || m.dialog.kind != "askpass" {
			t.Fatalf("manual update check overwrote active AskPass dialog: got %+v", m.dialog)
		}
		if m.availableUpdate == nil || m.availableUpdate.Version != "0.9.0" {
			t.Fatalf("availableUpdate = %+v, want v0.9.0", m.availableUpdate)
		}
		assertContains(t, ansi.Strip(m.topBar()), "↑ v0.9.0")
		assertContains(t, m.toast.text, "Update v0.9.0 available")

		// AskPass must still answer cleanly without hanging.
		keys(t, m, "ghp_SecretToken123")
		keys(t, m, "enter")
		select {
		case res := <-resCh:
			if res.err != nil || res.resp.Cancelled || res.resp.Value != "ghp_SecretToken123" {
				t.Fatalf("unexpected askpass reply after update arrival: %+v err=%v", res.resp, res.err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("AskPass reply channel hung after manual update arrival")
		}
	})

	t.Run("preserves active SSH consent prompt and reply channel", func(t *testing.T) {
		_, m := appFixture(t, "")
		t.Cleanup(func() { m.stopAllRemote() })
		m.width, m.height = 120, 32
		m.updateChecker = &stubUpdateChecker{
			update: &updater.AvailableUpdate{Version: "0.9.1", Notes: "SSH fix"},
		}

		checkCmd := m.checkForUpdatesManual()
		msgs := make(chan tea.Msg, 4)
		prompter := &tuiSSHConsentPrompter{
			appCtx: t.Context(),
			done:   m.sshConsentDone,
			send:   func(msg tea.Msg) { msgs <- msg },
		}
		uploadCh := make(chan bool, 1)
		go func() {
			ok, _ := prompter.ConfirmUpload(t.Context(), remotessh.UploadConsentRequest{
				HostID:      "build-01",
				HostName:    "Build Host",
				SSHTarget:   "dev@build-01",
				Arch:        "amd64",
				NewVersion:  "0.9.1",
				Destination: "~/.grove/bin/grove",
			})
			uploadCh <- ok
		}()

		select {
		case msg := <-msgs:
			m.Update(msg)
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for sshConsentPromptMsg")
		}
		consentDialog := m.dialog
		if !isSSHConsentDialog(consentDialog) {
			t.Fatalf("expected SSH consent dialog, got %+v", consentDialog)
		}

		m.Update(checkCmd())

		if m.dialog != consentDialog || !isSSHConsentDialog(m.dialog) {
			t.Fatalf("manual update check overwrote active SSH consent dialog: got %+v", m.dialog)
		}
		if m.availableUpdate == nil || m.availableUpdate.Version != "0.9.1" {
			t.Fatalf("availableUpdate = %+v, want v0.9.1", m.availableUpdate)
		}
		assertContains(t, ansi.Strip(m.topBar()), "↑ v0.9.1")
		assertContains(t, m.toast.text, "Update v0.9.1 available")

		keys(t, m, "enter")
		select {
		case ok := <-uploadCh:
			if !ok {
				t.Fatal("expected SSH consent confirmation == true")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("SSH consent reply channel hung after manual update arrival")
		}
	})

	t.Run("preserves active Commit dialog and unsaved draft", func(t *testing.T) {
		_, m := appFixture(t, "")
		t.Cleanup(func() { m.stopAllRemote() })
		m.width, m.height = 120, 32
		m.updateChecker = &stubUpdateChecker{
			update: &updater.AvailableUpdate{Version: "0.9.2", Notes: "Draft safe"},
		}

		checkCmd := m.checkForUpdatesManual()
		m.openCommit(false)
		commitDialog := m.dialog
		if commitDialog == nil || commitDialog.kind != "commit" {
			t.Fatalf("expected commit dialog, got %+v", commitDialog)
		}
		keys(t, m, "feat: keep unsaved draft")
		if got := m.dialog.fields[0].value; got != "feat: keep unsaved draft" {
			t.Fatalf("commit subject before update arrival = %q", got)
		}

		m.Update(checkCmd())

		if m.dialog != commitDialog || m.dialog.kind != "commit" {
			t.Fatalf("manual update check overwrote active Commit dialog: got %+v", m.dialog)
		}
		if got := m.dialog.fields[0].value; got != "feat: keep unsaved draft" {
			t.Fatalf("commit draft lost after update arrival: got %q", got)
		}
		if m.availableUpdate == nil || m.availableUpdate.Version != "0.9.2" {
			t.Fatalf("availableUpdate = %+v, want v0.9.2", m.availableUpdate)
		}
		assertContains(t, ansi.Strip(m.topBar()), "↑ v0.9.2")
		assertContains(t, m.toast.text, "Update v0.9.2 available")
	})
}

func TestTUIUpdateCheckSharedSeqAndBackgroundSerialization(t *testing.T) {
	t.Run("stale delayed background nil never clears newer manual offer or dialog", func(t *testing.T) {
		_, m := appFixture(t, "")
		t.Cleanup(func() {
			m.stopUpdateScheduler()
			m.stopAllRemote()
		})
		m.width, m.height = 120, 32
		m.cfg.Update.Policy = config.UpdatePolicyNotify
		m.cfg.Update.SkippedVersion = "0.9.0"

		bgStarted := make(chan struct{}, 1)
		releaseBG := make(chan struct{})
		var calls atomic.Int32
		m.updateChecker = funcUpdateChecker{
			fn: func(ctx context.Context, _ updater.CheckOptions) (*updater.AvailableUpdate, error) {
				if calls.Add(1) == 1 {
					// First call is the background check; hold it open until manual check completes.
					bgStarted <- struct{}{}
					select {
					case <-releaseBG:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
					return nil, nil
				}
				return &updater.AvailableUpdate{Version: "0.9.0", Notes: "Skipped manual offer"}, nil
			},
		}
		m.updateStartupDelay = 5 * time.Millisecond
		m.updateCheckInterval = time.Hour

		msgs := make(chan tea.Msg, 4)
		m.setSendMsg(func(msg tea.Msg) { msgs <- msg })
		m.startUpdateScheduler()

		select {
		case <-bgStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for background check to start")
		}

		// Manual check supersedes in-flight background check with a newer shared seq.
		drain(t, m, m.checkForUpdatesManual())
		if m.dialog == nil || m.dialog.kind != dialogUpdateDetails {
			t.Fatalf("expected update-details dialog from manual check, got %+v", m.dialog)
		}
		if m.availableUpdate == nil || m.availableUpdate.Version != "0.9.0" {
			t.Fatalf("availableUpdate = %+v, want v0.9.0", m.availableUpdate)
		}

		// Unblock stale background check returning nil and deliver its message.
		close(releaseBG)
		select {
		case msg := <-msgs:
			m.Update(msg)
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for delayed background updateCheckMsg")
		}
		m.stopUpdateScheduler()

		if m.availableUpdate == nil || m.availableUpdate.Version != "0.9.0" {
			t.Fatalf("stale background nil cleared manual offer: got %+v", m.availableUpdate)
		}
		if m.dialog == nil || m.dialog.kind != dialogUpdateDetails {
			t.Fatalf("stale background nil closed manual update dialog: got %+v", m.dialog)
		}
		assertContains(t, ansi.Strip(m.View()), "v0.9.0", "Skipped manual offer")
	})

	t.Run("background timer skips during active manual check and open update dialog", func(t *testing.T) {
		_, m := appFixture(t, "")
		t.Cleanup(func() {
			m.stopUpdateScheduler()
			m.stopAllRemote()
		})
		m.width, m.height = 120, 32
		m.cfg.Update.Policy = config.UpdatePolicyNotify

		checker := &stubUpdateChecker{
			update:  &updater.AvailableUpdate{Version: "0.9.5", Notes: "Manual check result"},
			checked: make(chan updater.CheckOptions, 4),
		}
		m.updateChecker = checker
		m.updateStartupDelay = 5 * time.Millisecond
		m.updateCheckInterval = 10 * time.Millisecond

		msgs := make(chan tea.Msg, 8)
		m.setSendMsg(func(msg tea.Msg) { msgs <- msg })

		// 1. Manual check in flight blocks background timer ticks.
		manualCmd := m.checkForUpdatesManual()
		if manualCmd == nil {
			t.Fatal("expected non-nil manual check cmd")
		}
		m.startUpdateScheduler()
		time.Sleep(45 * time.Millisecond)
		if got := checker.callCount(); got != 0 {
			t.Fatalf("background scheduler ran %d checks while manual check was in flight, want 0", got)
		}

		// 2. Completing manual check opens update-details dialog, which also blocks background ticks.
		m.Update(manualCmd())
		if m.dialog == nil || m.dialog.kind != dialogUpdateDetails {
			t.Fatalf("expected update-details dialog after manual check, got %+v", m.dialog)
		}
		if got := checker.callCount(); got != 1 {
			t.Fatalf("checker calls = %d after manual check, want 1", got)
		}
		time.Sleep(45 * time.Millisecond)
		if got := checker.callCount(); got != 1 {
			t.Fatalf("background scheduler ran while update-details dialog was open: calls=%d, want 1", got)
		}

		// Even a same-seq background nil or error must not wipe the open manual dialog.
		m.updateMu.Lock()
		curSeq := m.updateReqSeq
		m.updateMu.Unlock()
		m.Update(updateCheckMsg{seq: curSeq, manual: false, update: nil})
		m.Update(updateCheckMsg{seq: curSeq, manual: false, err: errors.New("transient")})
		if m.availableUpdate == nil || m.availableUpdate.Version != "0.9.5" || m.dialog == nil || m.dialog.kind != dialogUpdateDetails {
			t.Fatalf("background message disrupted open update-details dialog: avail=%+v dialog=%+v", m.availableUpdate, m.dialog)
		}

		// 3. Closing update-details allows background checks to resume.
		keys(t, m, "esc")
		if m.dialog != nil {
			t.Fatalf("Esc did not close update-details dialog: %+v", m.dialog)
		}
		select {
		case msg := <-msgs:
			m.Update(msg)
		case <-time.After(2 * time.Second):
			t.Fatal("expected background check to resume after closing update-details dialog")
		}
		m.stopUpdateScheduler()
		if got := checker.callCount(); got < 2 {
			t.Fatalf("checker calls = %d after closing dialog, want >= 2", got)
		}
	})
}

func TestTUIDeferredManualUpdateVisibleInPaletteEvenIfSkippedOrDismissed(t *testing.T) {
	t.Run("skipped version deferred behind Commit dialog remains viewable in Command Palette", func(t *testing.T) {
		_, m := appFixture(t, "")
		t.Cleanup(func() { m.stopAllRemote() })
		m.width, m.height = 120, 32
		m.cfg.Update.SkippedVersion = "1.0.0"
		m.updateChecker = &stubUpdateChecker{
			update: &updater.AvailableUpdate{
				Version: "1.0.0",
				Notes:   "Deferred skipped release notes",
			},
		}

		// Start manual check for skipped 1.0.0, then open Commit dialog before result arrives.
		checkCmd := m.checkForUpdatesManual()
		if checkCmd == nil {
			t.Fatal("expected non-nil manual check cmd")
		}
		m.openCommit(false)
		commitDialog := m.dialog
		if commitDialog == nil || commitDialog.kind != "commit" {
			t.Fatalf("expected commit dialog, got %+v", commitDialog)
		}
		keys(t, m, "wip: keep commit draft")

		// Deliver manual check result while Commit dialog is open.
		m.Update(checkCmd())

		if m.dialog != commitDialog || m.dialog.kind != "commit" {
			t.Fatalf("manual check overwrote Commit dialog: got %+v", m.dialog)
		}
		if got := m.dialog.fields[0].value; got != "wip: keep commit draft" {
			t.Fatalf("commit draft lost: got %q", got)
		}
		assertContains(t, m.toast.text, "Update v1.0.0 available", "Command Palette")
		if strings.Contains(ansi.Strip(m.topBar()), "↑ v1.0.0") {
			t.Fatal("top bar badge should stay suppressed for skipped version")
		}

		// Close Commit dialog and open Command Palette.
		keys(t, m, "esc")
		if m.dialog != nil {
			t.Fatalf("Esc did not close Commit dialog: %+v", m.dialog)
		}
		keys(t, m, ":")
		keys(t, m, "view update")
		actions := filterActions(m.paletteActions(), m.dialog.query)
		if !slices.ContainsFunc(actions, func(a paletteAction) bool {
			return a.scope == "view-update" && strings.Contains(a.label, "View Update Details (v1.0.0)")
		}) {
			t.Fatalf("Command Palette missing deferred View Update Details (v1.0.0): %+v", actions)
		}

		// Selecting the palette action opens the 1.0.0 details dialog and clears pending state.
		keys(t, m, "enter")
		if m.dialog == nil || m.dialog.kind != dialogUpdateDetails {
			t.Fatalf("expected update-details dialog, got %+v", m.dialog)
		}
		assertContains(t, ansi.Strip(m.View()), "Update Available", "v1.0.0", "Deferred skipped release notes")

		// Closing the details dialog does not leave the skipped version in Command Palette.
		keys(t, m, "esc")
		if slices.ContainsFunc(m.paletteActions(), func(a paletteAction) bool { return a.scope == "view-update" }) {
			t.Fatal("skipped version should not remain in Command Palette after viewing details")
		}
	})

	t.Run("dismissed version cleared when newer check reports up to date", func(t *testing.T) {
		_, m := appFixture(t, "")
		t.Cleanup(func() { m.stopAllRemote() })
		m.width, m.height = 120, 32
		m.updateDismissed = "1.0.0"
		m.updateChecker = &stubUpdateChecker{
			update: &updater.AvailableUpdate{Version: "1.0.0", Notes: "Dismissed release"},
		}

		checkCmd := m.checkForUpdatesManual()
		m.openCommit(false)
		m.Update(checkCmd())
		keys(t, m, "esc")

		if !slices.ContainsFunc(m.paletteActions(), func(a paletteAction) bool {
			return a.scope == "view-update" && strings.Contains(a.label, "View Update Details (v1.0.0)")
		}) {
			t.Fatal("expected deferred dismissed update in Command Palette")
		}

		// Newer up-to-date check clears pending manual state.
		m.updateChecker = &stubUpdateChecker{update: nil}
		drain(t, m, m.checkForUpdatesManual())
		if m.updateManualPending {
			t.Fatal("expected updateManualPending to be cleared on up-to-date check")
		}
		if slices.ContainsFunc(m.paletteActions(), func(a paletteAction) bool { return a.scope == "view-update" }) {
			t.Fatal("expected View Update Details to be removed after up-to-date check")
		}
	})
}

func TestTUIDefaultUpdateCheckerMalformedKeyFailsClosed(t *testing.T) {
	origKey := buildinfo.UpdatePublicKey
	origMode := buildinfo.BuildMode
	origFeed := buildinfo.UpdateFeedBaseURL
	t.Cleanup(func() {
		buildinfo.UpdatePublicKey = origKey
		buildinfo.BuildMode = origMode
		buildinfo.UpdateFeedBaseURL = origFeed
	})

	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	// Keyless dev build explicitly opts into AllowUnsignedDevCheck.
	buildinfo.BuildMode = "dev"
	buildinfo.UpdatePublicKey = ""
	if opts := defaultUpdateCheckOptions(); !opts.AllowUnsignedDevCheck {
		t.Fatal("expected AllowUnsignedDevCheck=true for keyless dev build")
	}

	// Valid key disables AllowUnsignedDevCheck.
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	buildinfo.UpdatePublicKey = base64.StdEncoding.EncodeToString(pub)
	if opts := defaultUpdateCheckOptions(); opts.AllowUnsignedDevCheck {
		t.Fatal("expected AllowUnsignedDevCheck=false when a valid key is configured")
	}

	// Malformed non-empty key must fail closed with zero network requests.
	buildinfo.UpdatePublicKey = "not-a-valid-ed25519-key!!!"
	buildinfo.UpdateFeedBaseURL = srv.URL

	opts := defaultUpdateCheckOptions()
	if opts.AllowUnsignedDevCheck {
		t.Fatal("expected AllowUnsignedDevCheck=false for malformed non-empty key")
	}
	up, err := newDefaultUpdateChecker().Check(t.Context(), opts)
	if !errors.Is(err, buildinfo.ErrInvalidUpdateKey) {
		t.Fatalf("Check error = %v, want %v", err, buildinfo.ErrInvalidUpdateKey)
	}
	if up != nil {
		t.Fatalf("expected nil update on malformed key, got %+v", up)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("malformed key made %d network requests, want 0", got)
	}

	// Verify TUI manual check path using default checker also fails closed.
	_, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })
	drain(t, m, m.checkForUpdatesManual())
	if m.lastErr == nil || !strings.Contains(m.lastErr.summary, buildinfo.ErrInvalidUpdateKey.Error()) {
		t.Fatalf("manual check lastErr = %+v, want %q", m.lastErr, buildinfo.ErrInvalidUpdateKey.Error())
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("manual check with malformed key made %d network requests, want 0", got)
	}
}

// Regression test for Astra Round 3 Finding E:
// Keyless release builds MUST NOT opt into AllowUnsignedDevCheck and must fail closed
// with updater.ErrUpdateKeyRequired with zero network requests.
func TestTUIKeylessReleaseBuildFailsClosed(t *testing.T) {
	origKey := buildinfo.UpdatePublicKey
	origMode := buildinfo.BuildMode
	origFeed := buildinfo.UpdateFeedBaseURL
	origVer := buildinfo.Version
	t.Cleanup(func() {
		buildinfo.UpdatePublicKey = origKey
		buildinfo.BuildMode = origMode
		buildinfo.UpdateFeedBaseURL = origFeed
		buildinfo.Version = origVer
	})

	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{"version":"9.9.9","url":"https://example.invalid/grove.tar.gz","size":123,"changelog":[{"version":"9.9.9","notes":"unsigned"}]}`)
	}))
	t.Cleanup(srv.Close)

	buildinfo.Version = "0.7.0"
	buildinfo.UpdatePublicKey = ""
	buildinfo.UpdateFeedBaseURL = srv.URL

	for _, mode := range []string{"release", ""} {
		t.Run("mode_"+mode, func(t *testing.T) {
			buildinfo.BuildMode = mode
			opts := defaultUpdateCheckOptions()
			if opts.AllowUnsignedDevCheck {
				t.Fatalf("mode %q: expected AllowUnsignedDevCheck=false", mode)
			}

			checker := defaultUpdateChecker{
				client: &updater.Client{
					HTTPClient:    srv.Client(),
					RetryBackoffs: []time.Duration{},
				},
			}
			up, err := checker.Check(t.Context(), opts)
			if !errors.Is(err, updater.ErrUpdateKeyRequired) {
				t.Fatalf("mode %q: Check error = %v, want %v", mode, err, updater.ErrUpdateKeyRequired)
			}
			if up != nil {
				t.Fatalf("mode %q: expected nil update, got %+v", mode, up)
			}

			_, m := appFixture(t, "")
			t.Cleanup(func() { m.stopAllRemote() })
			m.updateChecker = checker
			drain(t, m, m.checkForUpdatesManual())
			if m.availableUpdate != nil {
				t.Fatalf("mode %q: manual check surfaced unsigned update %+v", mode, m.availableUpdate)
			}
			if m.lastErr == nil || !strings.Contains(m.lastErr.summary, updater.ErrUpdateKeyRequired.Error()) {
				t.Fatalf("mode %q: manual check lastErr = %+v, want %q", mode, m.lastErr, updater.ErrUpdateKeyRequired.Error())
			}
			if got := requests.Load(); got != 0 {
				t.Fatalf("mode %q: keyless release check made %d network requests, want 0", mode, got)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestTUIStagingFeedUsesDerivedReleasePageURL(t *testing.T) {
	origFeed := buildinfo.UpdateFeedBaseURL
	origReleasePage := buildinfo.ReleasePageURL
	origKey := buildinfo.UpdatePublicKey
	origVersion := buildinfo.Version
	t.Cleanup(func() {
		buildinfo.UpdateFeedBaseURL = origFeed
		buildinfo.ReleasePageURL = origReleasePage
		buildinfo.UpdatePublicKey = origKey
		buildinfo.Version = origVersion
	})

	const (
		stagingFeed    = "https://github.com/example/grove-staging/releases/latest/download"
		wantStagingURL = "https://github.com/example/grove-staging/releases/latest"
	)
	buildinfo.UpdateFeedBaseURL = stagingFeed
	buildinfo.ReleasePageURL = buildinfo.DefaultReleasePageURL
	buildinfo.UpdatePublicKey = ""
	buildinfo.Version = "0.7.0"

	if got := defaultUpdateCheckOptions().ReleasePageURL; got != wantStagingURL {
		t.Fatalf("defaultUpdateCheckOptions().ReleasePageURL = %q, want %q", got, wantStagingURL)
	}

	target := runtime.GOOS + "-" + runtime.GOARCH
	wantManifestURL := stagingFeed + "/update-" + target + ".json"
	manifestJSON := `{"version":"0.9.0","date":"2026-12-14T00:00:00Z","url":"https://github.com/example/grove-staging/releases/download/v0.9.0/grove.tar.gz","size":123,"changelog":[{"version":"0.9.0","notes":"Staging notes"}]}`
	checker := defaultUpdateChecker{
		client: &updater.Client{
			HTTPClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.URL.String() != wantManifestURL {
						t.Errorf("unexpected manifest URL %q, want %q", req.URL.String(), wantManifestURL)
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Status:     "200 OK",
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(manifestJSON)),
						Request:    req,
					}, nil
				}),
			},
		},
	}

	_, m := appFixture(t, "")
	t.Cleanup(func() { m.stopAllRemote() })
	m.width, m.height = 120, 32
	m.updateChecker = checker

	var openedURL string
	m.openURLFn = func(_ context.Context, rawURL string) error {
		openedURL = rawURL
		return nil
	}

	drain(t, m, m.checkForUpdatesManual())
	if m.availableUpdate == nil {
		t.Fatal("expected availableUpdate from staging check")
	}
	if m.availableUpdate.ReleasePageURL != wantStagingURL {
		t.Fatalf("availableUpdate.ReleasePageURL = %q, want %q", m.availableUpdate.ReleasePageURL, wantStagingURL)
	}
	if m.dialog == nil || m.dialog.kind != dialogUpdateDetails {
		t.Fatalf("expected update-details dialog, got %+v", m.dialog)
	}
	assertContains(t, ansi.Strip(m.View()), wantStagingURL)

	keys(t, m, "o")
	if openedURL != wantStagingURL {
		t.Fatalf("opened URL = %q, want %q", openedURL, wantStagingURL)
	}

	// Fallback when ReleasePageURL is empty on AvailableUpdate also uses staging URL.
	m.availableUpdate.ReleasePageURL = ""
	if got := m.updateReleaseURL(); got != wantStagingURL {
		t.Fatalf("fallback updateReleaseURL() = %q, want %q", got, wantStagingURL)
	}
}
