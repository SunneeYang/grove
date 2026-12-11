package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"grove/cmd/grove-gui/views"
	"grove/internal/config"
	"grove/internal/core/gitexec"
)

func TestHandleAskPassSubmitCancelAndUnblock(t *testing.T) {
	h := testController(t, config.Default())

	type result struct {
		resp gitexec.AskPassResponse
		err  error
	}

	// 1. Submit flow (secret prompt).
	resCh := make(chan result, 1)
	go func() {
		resp, err := h.HandleAskPass(context.Background(), gitexec.AskPassRequest{
			Prompt:   "Password for 'https://github.com':",
			Kind:     gitexec.AskPassHTTPSSecret,
			IsSecret: true,
		})
		resCh <- result{resp, err}
	}()
	vm := h.await(t, "askpass prompt published", func(vm views.ViewModel) bool {
		return vm.AskPassPrompt != nil
	})
	if !vm.AskPassPrompt.IsSecret || vm.AskPassPrompt.Kind != gitexec.AskPassHTTPSSecret {
		t.Fatalf("prompt = %+v, want secret HTTPS prompt", vm.AskPassPrompt)
	}
	h.act.SubmitAskPass(vm.AskPassPrompt.ID, "ghp_super_secret")
	select {
	case got := <-resCh:
		if got.err != nil || got.resp.Cancelled || got.resp.Value != "ghp_super_secret" {
			t.Fatalf("submit result = %+v, want value without error", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for AskPass submit")
	}
	h.await(t, "askpass prompt cleared after submit", func(vm views.ViewModel) bool {
		return vm.AskPassPrompt == nil
	})

	// 2. Cancel flow.
	go func() {
		resp, err := h.HandleAskPass(context.Background(), gitexec.AskPassRequest{
			Prompt:   "Username for 'https://github.com':",
			Kind:     gitexec.AskPassHTTPSUser,
			IsSecret: false,
		})
		resCh <- result{resp, err}
	}()
	vm = h.await(t, "second askpass prompt published", func(vm views.ViewModel) bool {
		return vm.AskPassPrompt != nil && vm.AskPassPrompt.ID == 2
	})
	h.act.CancelAskPass(vm.AskPassPrompt.ID)
	select {
	case got := <-resCh:
		if got.err != nil || !got.resp.Cancelled || got.resp.Value != "" {
			t.Fatalf("cancel result = %+v, want Cancelled=true", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for AskPass cancel")
	}

	// 3. Request context cancellation unblocks and clears prompt.
	reqCtx, cancelReq := context.WithCancel(context.Background())
	go func() {
		resp, err := h.HandleAskPass(reqCtx, gitexec.AskPassRequest{
			Prompt:   "Enter passphrase for key:",
			Kind:     gitexec.AskPassSSHPassphrase,
			IsSecret: true,
		})
		resCh <- result{resp, err}
	}()
	h.await(t, "third askpass prompt published", func(vm views.ViewModel) bool {
		return vm.AskPassPrompt != nil && vm.AskPassPrompt.ID == 3
	})
	cancelReq()
	select {
	case got := <-resCh:
		if !errors.Is(got.err, context.Canceled) || !got.resp.Cancelled {
			t.Fatalf("ctx cancel result = %+v, want Cancelled + context.Canceled", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for AskPass ctx cancel")
	}
	h.await(t, "askpass prompt cleared after ctx cancel", func(vm views.ViewModel) bool {
		return vm.AskPassPrompt == nil
	})

	// 4. Controller.Close unblocks pending AskPass without deadlock.
	hClose := testController(t, config.Default())
	closeCh := make(chan result, 1)
	go func() {
		resp, err := hClose.HandleAskPass(context.Background(), gitexec.AskPassRequest{
			Prompt:   "Password:",
			Kind:     gitexec.AskPassHTTPSSecret,
			IsSecret: true,
		})
		closeCh <- result{resp, err}
	}()
	hClose.await(t, "pending askpass before Close", func(vm views.ViewModel) bool {
		return vm.AskPassPrompt != nil
	})
	doneClose := make(chan struct{})
	go func() {
		hClose.Close()
		close(doneClose)
	}()
	select {
	case got := <-closeCh:
		if !got.resp.Cancelled {
			t.Fatalf("Close unblock result = %+v, want Cancelled=true", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("HandleAskPass did not unblock on Close")
	}
	select {
	case <-doneClose:
	case <-time.After(3 * time.Second):
		t.Fatal("Controller.Close deadlocked with pending AskPass")
	}
}

func TestSaveConfigGitChangeRebuildsServicesAndRefreshesToolchain(t *testing.T) {
	cfg := config.Default()
	cfg.Roots = []string{testRoot(t)}
	h := testController(t, cfg)

	h.act.OpenSettings(views.SettingsGitAuth)
	initial := h.await(t, "initial auth settings loaded", func(vm views.ViewModel) bool {
		return vm.SettingsOpen && vm.SettingsTab == views.SettingsGitAuth && vm.AuthSettings.Loaded
	})
	if initial.AuthSettings.Toolchain.GitPath == "" {
		t.Fatalf("initial toolchain missing GitPath: %+v", initial.AuthSettings.Toolchain)
	}

	oldServices := h.services.Load()
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	gitDraft := initial.Config.Clone()
	gitDraft.Git.Source = config.GitSourceSystem
	gitDraft.Git.SSHKeyPath = keyPath
	if err := h.act.SaveConfig(gitDraft, views.SettingsGitAuth, false); err != nil {
		t.Fatalf("SaveConfig GitAuth failed: %v", err)
	}
	saved := h.await(t, "git settings saved and toolchain refreshed", func(vm views.ViewModel) bool {
		return vm.SettingsSaved == 1 && !vm.AuthSettings.Loading && vm.AuthSettings.Loaded &&
			vm.Config.Git.Source == config.GitSourceSystem && vm.Config.Git.SSHKeyPath == keyPath
	})
	if h.services.Load() == oldServices {
		t.Fatal("GitConfig change did not rebuild services")
	}
	if saved.AuthSettings.Toolchain.Source != config.GitSourceSystem || saved.AuthSettings.Toolchain.GitVersion == "" {
		t.Fatalf("toolchain after save = %+v, want system source + version", saved.AuthSettings.Toolchain)
	}

	// Saving from another tab with a stale GitConfig snapshot must not clobber Git settings.
	staleTools := initial.Config.Clone()
	staleTools.External.Editor = "Zed"
	if err := h.act.SaveConfig(staleTools, views.SettingsToolsDiff, false); err != nil {
		t.Fatalf("SaveConfig ToolsDiff failed: %v", err)
	}
	afterTools := h.await(t, "tools settings saved", func(vm views.ViewModel) bool {
		return vm.SettingsSaved == 2
	})
	if afterTools.Config.Git.Source != config.GitSourceSystem || afterTools.Config.Git.SSHKeyPath != keyPath {
		t.Fatalf("ToolsDiff save clobbered GitConfig: %+v", afterTools.Config.Git)
	}
}
