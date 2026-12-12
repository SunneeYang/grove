package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/gitexec"
)

func TestAskPassOverlaySubmitMaskCancelAndQuit(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{t.TempDir()}
	svc := groveapp.NewServices(cfg, nil)
	t.Cleanup(svc.Close)

	m := newApp(t.Context(), cfg, svc, nil, "")
	m.width, m.height = 100, 32
	m.busy = "Fetching repositories…" // AskPass must remain interactive while Git is busy.

	msgs := make(chan tea.Msg, 4)
	handler := m.newAskPassHandler(t.Context(), func(msg tea.Msg) {
		msgs <- msg
	})

	// 1. Secret prompt renders masked bullets, submits raw secret, and clears buffer.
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
	if m.dialog == nil || m.dialog.kind != "askpass" {
		t.Fatalf("expected askpass dialog, got %+v", m.dialog)
	}
	askDialog := m.dialog

	const secret = "ghp_TopSecret99!"
	keys(t, m, secret)
	plain := ansi.Strip(m.View())
	if strings.Contains(plain, secret) {
		t.Fatalf("askpass view leaked plaintext secret:\n%s", plain)
	}
	if !strings.Contains(plain, strings.Repeat("•", len(secret))) {
		t.Fatalf("askpass view missing masked bullets:\n%s", plain)
	}
	if !strings.Contains(plain, "Password for 'https://github.com':") || !strings.Contains(plain, "OS keychain") {
		t.Fatalf("askpass view missing prompt or keychain hint:\n%s", plain)
	}

	keys(t, m, "enter")
	if m.dialog != nil {
		t.Fatalf("askpass dialog did not close on enter: %+v", m.dialog)
	}
	if askDialog.fields[0].value != "" {
		t.Fatalf("askpass secret buffer was not cleared after submit: %q", askDialog.fields[0].value)
	}
	select {
	case res := <-resCh:
		if res.err != nil || res.resp.Cancelled || res.resp.Value != secret {
			t.Fatalf("unexpected askpass submit result: %+v err=%v", res.resp, res.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not receive submitted secret")
	}

	// 2. Non-secret prompt renders plaintext and delivers trimmed username.
	go func() {
		resp, err := handler(t.Context(), gitexec.AskPassRequest{
			Prompt:   "Username for 'https://github.com':",
			Kind:     gitexec.AskPassHTTPSUser,
			IsSecret: false,
		})
		resCh <- askResult{resp, err}
	}()
	m.Update(<-msgs)
	keys(t, m, "octocat")
	plain = ansi.Strip(m.View())
	if !strings.Contains(plain, "octocat") {
		t.Fatalf("non-secret askpass prompt did not render plaintext:\n%s", plain)
	}
	keys(t, m, "enter")
	res := <-resCh
	if res.err != nil || res.resp.Cancelled || res.resp.Value != "octocat" {
		t.Fatalf("unexpected username result: %+v err=%v", res.resp, res.err)
	}

	// 3. Esc cancels cleanly and clears partial secret buffer.
	parent := &dialog{kind: "pull"}
	m.dialog = parent
	go func() {
		resp, err := handler(t.Context(), gitexec.AskPassRequest{
			Prompt:   "Enter passphrase for key '/home/u/.ssh/id_ed25519':",
			Kind:     gitexec.AskPassSSHPassphrase,
			IsSecret: true,
		})
		resCh <- askResult{resp, err}
	}()
	m.Update(<-msgs)
	cancelDialog := m.dialog
	keys(t, m, "partial-pass", "esc")
	if m.dialog != parent {
		t.Fatalf("askpass cancel did not restore parent dialog: %+v", m.dialog)
	}
	if cancelDialog.fields[0].value != "" {
		t.Fatalf("askpass buffer not cleared on Esc: %q", cancelDialog.fields[0].value)
	}
	res = <-resCh
	if res.err != nil || !res.resp.Cancelled || res.resp.Value != "" {
		t.Fatalf("expected cancelled response, got %+v err=%v", res.resp, res.err)
	}

	// 4. Queued prompts and quit() unblocking waiting handlers without race/deadlock.
	res1 := make(chan askResult, 1)
	res2 := make(chan askResult, 1)
	go func() {
		resp, err := handler(t.Context(), gitexec.AskPassRequest{
			Prompt:   "First prompt:",
			Kind:     gitexec.AskPassHTTPSSecret,
			IsSecret: true,
		})
		res1 <- askResult{resp, err}
	}()
	m.Update(<-msgs)
	go func() {
		resp, err := handler(t.Context(), gitexec.AskPassRequest{
			Prompt:   "Second prompt:",
			Kind:     gitexec.AskPassHTTPSSecret,
			IsSecret: true,
		})
		res2 <- askResult{resp, err}
	}()
	m.Update(<-msgs)
	if len(m.askPassQueue) != 1 {
		t.Fatalf("expected 1 queued askpass prompt, got %d", len(m.askPassQueue))
	}

	m.quit()
	for i, ch := range []chan askResult{res1, res2} {
		select {
		case r := <-ch:
			if r.err != nil || !r.resp.Cancelled {
				t.Fatalf("handler %d not cancelled on quit: %+v err=%v", i+1, r.resp, r.err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("handler %d deadlocked after quit()", i+1)
		}
	}

	// 5. Invoking handler after quit() returns cancelled immediately.
	afterResp, afterErr := handler(context.Background(), gitexec.AskPassRequest{Prompt: "Late:", IsSecret: true})
	if afterErr != nil || !afterResp.Cancelled {
		t.Fatalf("post-quit handler returned %+v err=%v", afterResp, afterErr)
	}
}

func TestSettingsGitAuthTabEditAndSave(t *testing.T) {
	w, m := appFixture(t, "alpha")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Cleanup(func() { m.svc.Close() })
	m.configPath = w.configPath
	m.sshDir = t.TempDir()
	m.width, m.height = 110, 36

	if settingsHosts != 0 || settingsGitAuth != 1 || settingsWorkflow != 2 ||
		settingsHealth != 3 || settingsAppearance != 4 || settingsShortcuts != 5 || len(settingsTabs) != 6 {
		t.Fatalf("unexpected 6-tab settings layout: hosts=%d gitAuth=%d workflow=%d health=%d appearance=%d shortcuts=%d len=%d",
			settingsHosts, settingsGitAuth, settingsWorkflow, settingsHealth, settingsAppearance, settingsShortcuts, len(settingsTabs))
	}

	// Open settings (starts on Hosts & Roots) and step right via ']' to reach Git & Auth.
	drain(t, m, m.openSettings(settingsHosts))
	keys(t, m, "]")
	if m.dialog == nil || m.dialog.kind != "settings" || m.dialog.settings.tab != settingsGitAuth {
		t.Fatalf("failed to navigate to Git & Auth tab: %+v", m.dialog)
	}
	if !m.gitAuth.loaded || m.gitAuth.toolchain.GitPath == "" {
		t.Fatalf("expected git/auth status loaded, got %+v", m.gitAuth)
	}

	// Leave the left rail to focus fields.
	m.dialog.settings.rail = false
	view := ansi.Strip(m.View())
	for _, want := range []string{"Git & Auth", "Local computer Git toolchain & auth", "Git source", "SSH key path", "TOOLCHAIN & AUTH STATUS"} {
		if !strings.Contains(view, want) {
			t.Fatalf("Git & Auth view missing %q:\n%s", want, view)
		}
	}
	// Progressive disclosure: Custom git path must be hidden while Git.Source is auto.
	if strings.Contains(view, "Custom git path") {
		t.Fatalf("Custom git path should be hidden unless Git.Source == custom:\n%s", view)
	}

	// Field 0: Git source (auto -> bundled -> system -> custom).
	keys(t, m, "space")
	if m.dialog.settings.next.Git.Source != config.GitSourceBundled {
		t.Fatalf("expected bundled source, got %q", m.dialog.settings.next.Git.Source)
	}
	if slices.ContainsFunc(m.settingsFields(m.dialog.settings), func(f settingField) bool { return f.label == "Custom git path" }) {
		t.Fatal("Custom git path should stay hidden when source is bundled")
	}
	keys(t, m, "space", "space")
	if m.dialog.settings.next.Git.Source != config.GitSourceCustom {
		t.Fatalf("expected custom source, got %q", m.dialog.settings.next.Git.Source)
	}
	if !slices.ContainsFunc(m.settingsFields(m.dialog.settings), func(f settingField) bool { return f.label == "Custom git path" }) {
		t.Fatal("Custom git path must appear when source is custom")
	}

	// Saving custom source without git_path must fail validation and keep modal open.
	drain(t, m, special(m, tea.KeyCtrlS))
	if m.dialog == nil || m.dialog.err == nil {
		t.Fatalf("expected validation error for empty custom git_path, dialog=%+v", m.dialog)
	}

	// While custom is selected, set Git.GitPath = /opt/custom/git, then switch back to system and set SSHKeyPath.
	keys(t, m, "j", "enter", "/opt/custom/git", "enter")
	if m.dialog.settings.next.Git.GitPath != "/opt/custom/git" {
		t.Fatalf("expected custom git path set, got %q", m.dialog.settings.next.Git.GitPath)
	}
	keys(t, m, "k", "left") // custom -> system (hides Custom git path again)
	if m.dialog.settings.next.Git.Source != config.GitSourceSystem {
		t.Fatalf("expected system source, got %q", m.dialog.settings.next.Git.Source)
	}
	if slices.ContainsFunc(m.settingsFields(m.dialog.settings), func(f settingField) bool { return f.label == "Custom git path" }) {
		t.Fatal("Custom git path should hide again when source returns to system")
	}
	keys(t, m, "j", "enter", "/tmp/id_test", "enter")
	if m.dialog.settings.next.Git.SSHKeyPath != "/tmp/id_test" {
		t.Fatalf("expected ssh key path set, got %q", m.dialog.settings.next.Git.SSHKeyPath)
	}

	oldSvc := m.svc
	oldHL := m.svc.Highlighter
	drain(t, m, special(m, tea.KeyCtrlS))
	if m.dialog != nil {
		t.Fatalf("settings dialog did not close on Ctrl+S: err=%v", m.dialog.err)
	}
	if m.svc == oldSvc {
		t.Fatal("saveConfig did not rebuild services on GitConfigChanged")
	}
	if m.svc.Highlighter != oldHL {
		t.Fatal("saveConfig did not reuse syntax highlighter")
	}

	saved, err := config.Load(m.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Git.Source != config.GitSourceSystem || saved.Git.GitPath != "/opt/custom/git" || saved.Git.SSHKeyPath != "/tmp/id_test" {
		t.Fatalf("saved Git config mismatch: %+v", saved.Git)
	}
	raw, err := os.ReadFile(m.configPath)
	if err != nil {
		t.Fatal(err)
	}
	lowerRaw := strings.ToLower(string(raw))
	for _, forbidden := range []string{"password", "secret", "token", "passphrase"} {
		if strings.Contains(lowerRaw, forbidden) {
			t.Fatalf("config.toml unexpectedly contains %q:\n%s", forbidden, string(raw))
		}
	}
}

func TestSettingsGitAuthIdentityHTTPSAndSSHActions(t *testing.T) {
	w, m := appFixture(t, "alpha")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Cleanup(func() { m.svc.Close() })
	m.configPath = w.configPath
	m.sshDir = t.TempDir()
	m.width, m.height = 110, 36
	var clipboard bytes.Buffer
	m.output = &clipboard

	drain(t, m, m.openSettings(settingsGitAuth))
	if m.dialog == nil || m.dialog.settings.tab != settingsGitAuth || m.dialog.settings.rail {
		t.Fatalf("openSettings(settingsGitAuth) state: %+v", m.dialog)
	}

	selectField := func(label string) {
		t.Helper()
		if m.dialog == nil || m.dialog.settings == nil {
			t.Fatalf("expected settings dialog, got %+v", m.dialog)
		}
		fields := m.settingsFields(m.dialog.settings)
		idx := slices.IndexFunc(fields, func(f settingField) bool { return f.label == label })
		if idx < 0 {
			t.Fatalf("field %q not found in %+v", label, fields)
		}
		m.dialog.settings.index = idx
	}

	// 1. Update global user.name & user.email via Auth service.
	selectField("Global user.name")
	keys(t, m, "enter", "ctrl+u", "Jane Doe", "enter")
	selectField("Global user.email")
	keys(t, m, "enter", "ctrl+u", "jane@example.com", "enter")
	if m.gitAuth.identity.Name != "Jane Doe" || m.gitAuth.identity.Email != "jane@example.com" {
		t.Fatalf("global identity not updated: %+v", m.gitAuth.identity)
	}

	// 2. Save HTTPS credential dialog masks secret and clears buffer on Esc without writing config.toml.
	selectField("Save HTTPS credential…")
	keys(t, m, "enter")
	if m.dialog == nil || m.dialog.title != "Save HTTPS Credential" {
		t.Fatalf("expected Save HTTPS Credential dialog, got %+v", m.dialog)
	}
	saveDialog := m.dialog
	keys(t, m, "example.com", "tab", "alice", "tab", "pat_never_persist")
	plain := ansi.Strip(m.View())
	if strings.Contains(plain, "pat_never_persist") {
		t.Fatalf("HTTPS credential dialog leaked secret in view:\n%s", plain)
	}
	if !strings.Contains(plain, strings.Repeat("•", len("pat_never_persist"))) {
		t.Fatalf("HTTPS credential dialog did not mask secret:\n%s", plain)
	}
	keys(t, m, "esc")
	if saveDialog.fields[2].value != "" {
		t.Fatalf("secret field not cleared on Esc: %q", saveDialog.fields[2].value)
	}

	// 3. Check HTTPS credential reports cleanly when no credential helper is configured.
	selectField("Check HTTPS credential…")
	keys(t, m, "enter", "example.com", "enter")
	if m.dialog == nil || m.dialog.kind != "settings" {
		t.Fatalf("expected return to settings after check, got %+v", m.dialog)
	}
	if !strings.Contains(m.gitAuth.statusMsg, "credential") {
		t.Fatalf("unexpected check status: %q", m.gitAuth.statusMsg)
	}

	// 4. Generate Ed25519 SSH key in temp dir, copy public key, and pick private key for SSHKeyPath.
	if _, err := exec.LookPath("ssh-keygen"); err == nil {
		selectField("Generate Ed25519 SSH key…")
		keys(t, m, "enter")
		if m.dialog == nil || m.dialog.title != "Generate Ed25519 SSH Key" {
			t.Fatalf("expected Generate SSH Key dialog, got %+v", m.dialog)
		}
		keys(t, m, "enter")
		if len(m.gitAuth.sshKeys) != 1 || m.gitAuth.sshKeys[0].Name != "id_ed25519" {
			t.Fatalf("expected generated id_ed25519 key in list, got %+v", m.gitAuth.sshKeys)
		}

		selectField("Copy SSH public key")
		keys(t, m, "enter")
		wantB64 := base64.StdEncoding.EncodeToString([]byte(m.gitAuth.sshKeys[0].PublicKey))
		if !strings.Contains(clipboard.String(), wantB64) {
			t.Fatalf("clipboard missing SSH public key payload: %q", clipboard.String())
		}

		// Pick discovered key via SSH key path picker.
		selectField("SSH key path")
		keys(t, m, "enter")
		if m.dialog == nil || m.dialog.kind != "settings-app" {
			t.Fatalf("expected SSH key picker, got %+v", m.dialog)
		}
		keys(t, m, "j", "j", "enter")
		if m.dialog.settings.next.Git.SSHKeyPath != m.gitAuth.sshKeys[0].PrivateKeyPath {
			t.Fatalf("SSH key path picker did not select key: got %q want %q",
				m.dialog.settings.next.Git.SSHKeyPath, m.gitAuth.sshKeys[0].PrivateKeyPath)
		}
	}
}
