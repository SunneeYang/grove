package views

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"grove/internal/config"
	"grove/internal/core/auth"
	"grove/internal/core/gitexec"
)

func TestSettingsGitAuthRendersAndDispatchesActions(t *testing.T) {
	vm := sampleViewModel()
	vm.SettingsOpen = true
	vm.SettingsTab = SettingsGitAuth
	vm.Config = config.Default()
	vm.Config.Roots = []string{"/work"}
	vm.AuthSettings = AuthSettingsState{
		Loaded: true,
		Toolchain: gitexec.ToolchainInfo{
			Source:           "system",
			GitPath:          "/usr/bin/git",
			GitVersion:       "git version 2.47.0",
			LFSPath:          "/usr/local/bin/git-lfs",
			LFSVersion:       "git-lfs/3.6.0",
			BundledAvailable: false,
		},
		GlobalIdentity: auth.GitIdentity{
			Name:  "Ada Lovelace",
			Email: "ada@example.com",
		},
		CredHelper: auth.CredentialHelperInfo{
			Helper:        "",
			DefaultHelper: "osxkeychain",
		},
		SSHKeys: []auth.SSHKeyInfo{
			{
				Name:           "id_ed25519",
				PrivateKeyPath: "/Users/ada/.ssh/id_ed25519",
				PublicKeyPath:  "/Users/ada/.ssh/id_ed25519.pub",
				KeyType:        "ssh-ed25519",
				Comment:        "ada@example.com",
				PublicKey:      "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest ada@example.com",
			},
		},
	}

	state := ui.NewSignal(&vm)
	update := func(fn func(*ViewModel)) {
		next := *state.Peek()
		fn(&next)
		state.Set(&next)
	}

	var (
		savedGit       config.GitConfig
		savedTab       SettingsTab
		savedIdentity  [2]string
		ensuredHelper  int
		savedCred      [3]string
		copiedLabels   []string
		testedHost     string
	)
	act := Actions{
		OpenSettings:   func(tab SettingsTab) { update(func(v *ViewModel) { v.SettingsOpen, v.SettingsTab = true, tab }) },
		CloseSettings:  func() { update(func(v *ViewModel) { v.SettingsOpen = false }) },
		SetSettingsTab: func(tab SettingsTab) { update(func(v *ViewModel) { v.SettingsTab = tab }) },
		ShowCopied:     func(label string) { copiedLabels = append(copiedLabels, label) },
		SaveConfig: func(cfg config.Config, tab SettingsTab, _ bool) error {
			savedGit = cfg.Git
			savedTab = tab
			update(func(v *ViewModel) {
				v.Config = &cfg
				v.SettingsSaved++
			})
			return nil
		},
		SetGlobalIdentity: func(name, email string) {
			savedIdentity = [2]string{name, email}
		},
		EnsureCredHelper: func() {
			ensuredHelper++
		},
		SaveHTTPSCred: func(host, user, secret string) {
			savedCred = [3]string{host, user, secret}
		},
		TestSSHConnection: func(host string) {
			testedHost = host
		},
	}

	tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1440, 840)
	panel, ok := tester.AccessByRole(ui.RoleDialog, "Settings")
	if !ok {
		t.Fatal("Settings dialog not rendered")
	}

	// Verify local-scope notice & Git toolchain section renders without Custom Git Path.
	for _, want := range []string{
		"Applies to Git commands on this computer",
		"Git toolchain",
		"git version 2.47.0",
		"git-lfs/3.6.0",
	} {
		if !tester.HasText(want) {
			t.Fatalf("missing toolchain text %q", want)
		}
	}
	if _, ok := tester.AccessByRole(ui.RoleTextField, "Custom Git Path"); ok {
		t.Fatal("Custom Git Path input should be hidden when Git Source is not Custom")
	}

	// Clicking System saves immediately without needing an Apply button.
	v6Click(t, tester, "System")
	if savedTab != SettingsGitAuth || savedGit.Source != config.GitSourceSystem {
		t.Fatalf("System source did not auto-save: tab=%v git=%+v", savedTab, savedGit)
	}
	// Clicking Custom reveals Custom Git Path + Apply without immediately saving.
	v6Click(t, tester, "Custom")
	if _, ok := tester.AccessByRole(ui.RoleTextField, "Custom Git Path"); !ok {
		t.Fatal("Custom Git Path input did not appear when Custom selected")
	}
	v6Click(t, tester, "Custom Git Path")
	tester.Type("/opt/homebrew/bin/git")
	v6Click(t, tester, "Apply")
	if savedTab != SettingsGitAuth || savedGit.Source != config.GitSourceCustom || savedGit.GitPath != "/opt/homebrew/bin/git" {
		t.Fatalf("Custom source Apply saved tab=%v git=%+v", savedTab, savedGit)
	}

	// Verify Global Identity section: Save Identity disabled when unchanged, enabled on edit.
	scrollSettings := func(dy float32) {
		tester.Scroll(ui.Point{X: panel.Bounds.X + panel.Bounds.W - 30, Y: panel.Bounds.Y + panel.Bounds.H/2}, 0, dy)
	}
	scrollSettings(180)
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Save Identity"); !ok || !btn.Disabled {
		t.Fatalf("Save Identity should be disabled when unchanged: ok=%v disabled=%v", ok, btn.Disabled)
	}
	v6Click(t, tester, "Global Git Name")
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("Grace Hopper")
	v6Click(t, tester, "Save Identity")
	if savedIdentity != ([2]string{"Grace Hopper", "ada@example.com"}) {
		t.Fatalf("savedIdentity = %v, want Grace Hopper / ada@example.com", savedIdentity)
	}

	// Verify HTTPS Credentials drawer is collapsed by default and clears secret on submit.
	scrollSettings(220)
	if _, ok := tester.AccessByRole(ui.RoleTextField, "Host / URL"); ok {
		t.Fatal("HTTPS credentials drawer should be collapsed by default")
	}
	v6Click(t, tester, "Enable OS Keychain")
	if ensuredHelper != 1 {
		t.Fatalf("ensuredHelper = %d, want 1", ensuredHelper)
	}
	v6Click(t, tester, "Manage HTTPS Credentials")
	v6Click(t, tester, "Host / URL")
	tester.Type("github.com")
	v6Click(t, tester, "HTTPS Username")
	tester.Type("octocat")
	v6Click(t, tester, "Token / Password")
	tester.Type("ghp_secret_value")
	v6Click(t, tester, "Save to Keychain")
	if savedCred != ([3]string{"github.com", "octocat", "ghp_secret_value"}) {
		t.Fatalf("savedCred = %v, want github.com / octocat / ghp_secret_value", savedCred)
	}
	// Secret signal must be cleared immediately, so Save to Keychain becomes disabled.
	if btn, ok := tester.AccessByRole(ui.RoleButton, "Save to Keychain"); !ok || !btn.Disabled {
		t.Fatalf("Save to Keychain should be disabled after clearing secret, ok=%v disabled=%v", ok, btn.Disabled)
	}

	// Verify SSH Keys section: copy public key, set default, and expandable Test Connection drawer.
	scrollSettings(420)
	if !tester.HasText("id_ed25519") || !tester.HasText("ssh-ed25519") {
		t.Fatal("SSH key entry not rendered")
	}
	if _, ok := tester.AccessByRole(ui.RoleTextField, "SSH Test Host"); ok {
		t.Fatal("Test Connection drawer should be collapsed by default")
	}
	tester.SetClipboard("")
	v6Click(t, tester, "Copy Public Key id_ed25519")
	if got := tester.Clipboard(); got != vm.AuthSettings.SSHKeys[0].PublicKey {
		t.Fatalf("clipboard = %q, want %q", got, vm.AuthSettings.SSHKeys[0].PublicKey)
	}
	if len(copiedLabels) != 1 || copiedLabels[0] != "SSH public key" {
		t.Fatalf("copiedLabels = %v, want [SSH public key]", copiedLabels)
	}
	v6Click(t, tester, "Use as Default id_ed25519")
	if savedTab != SettingsGitAuth || savedGit.SSHKeyPath != "/Users/ada/.ssh/id_ed25519" {
		t.Fatalf("Use as Default saved tab=%v git=%+v", savedTab, savedGit)
	}
	v6Click(t, tester, "Toggle Test SSH Connection")
	scrollSettings(180)
	v6Click(t, tester, "Test")
	if testedHost != "github.com" {
		t.Fatalf("testedHost = %q, want github.com", testedHost)
	}
}

func TestAskPassModalSubmitAndCancel(t *testing.T) {
	vm := sampleViewModel()
	vm.AskPassPrompt = &AskPassPrompt{
		ID:       7,
		Prompt:   "Password for 'https://github.com':",
		Kind:     gitexec.AskPassHTTPSSecret,
		IsSecret: true,
	}
	state := ui.NewSignal(&vm)
	var (
		submittedID  uint64
		submittedVal string
		submitCalls  int
		cancelledID  uint64
		cancelCalls  int
	)
	act := Actions{
		SubmitAskPass: func(id uint64, val string) {
			submitCalls++
			submittedID, submittedVal = id, val
			next := *state.Peek()
			next.AskPassPrompt = nil
			state.Set(&next)
		},
		CancelAskPass: func(id uint64) {
			cancelCalls++
			cancelledID = id
			next := *state.Peek()
			next.AskPassPrompt = nil
			state.Set(&next)
		},
	}

	tester := ui.NewTester(func() { LiveRoot(state, act, NewSplitState()) }, 1280, 800)
	if !tester.HasText("Password for 'https://github.com':") {
		t.Fatal("AskPass prompt text not rendered")
	}
	tester.Type("tok_12345")
	tester.Key(0, ui.KeyEnter)
	if submitCalls != 1 || submittedID != 7 || submittedVal != "tok_12345" || cancelCalls != 0 {
		t.Fatalf("submitCalls=%d id=%d val=%q cancelCalls=%d", submitCalls, submittedID, submittedVal, cancelCalls)
	}

	// Non-secret prompt cancelled via Escape.
	next := *state.Peek()
	next.AskPassPrompt = &AskPassPrompt{
		ID:       8,
		Prompt:   "Are you sure you want to continue connecting (yes/no)?",
		Kind:     gitexec.AskPassSSHHostKey,
		IsSecret: false,
	}
	state.Set(&next)
	tester.Frame()
	if !tester.HasText("Verify SSH Host Key") {
		t.Fatal("SSH host key AskPass modal not rendered")
	}
	tester.Key(0, ui.KeyEscape)
	if cancelCalls != 1 || cancelledID != 8 || submitCalls != 1 {
		t.Fatalf("cancelCalls=%d cancelledID=%d submitCalls=%d", cancelCalls, cancelledID, submitCalls)
	}
}
