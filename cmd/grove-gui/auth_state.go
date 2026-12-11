package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"grove/cmd/grove-gui/views"
	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/auth"
	"grove/internal/core/gitexec"
)

type askPassWaiter struct {
	id uint64
	ch chan gitexec.AskPassResponse
}

type authSnapshotResult struct {
	toolchain  gitexec.ToolchainInfo
	identity   auth.GitIdentity
	credHelper auth.CredentialHelperInfo
	sshKeys    []auth.SSHKeyInfo
	errText    string
}

func (c *Controller) SetAskPass(ap *gitexec.AskPassServer) {
	c.mu.Lock()
	svcs := c.services.Load()
	c.mu.Unlock()
	if svcs != nil {
		svcs.SetAskPass(ap)
	}
}

// HandleAskPass bridges Git/OpenSSH askpass prompts into the GUI modal and waits
// for submission, cancellation, request context cancellation, or controller shutdown.
func (c *Controller) HandleAskPass(ctx context.Context, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
	return c.handleAskPassWithContext(ctx, "", "", req)
}

func (c *Controller) handleAskPassWithContext(ctx context.Context, remoteHost, remoteAction string, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case c.askPassSem <- struct{}{}:
		defer func() { <-c.askPassSem }()
	case <-ctx.Done():
		return gitexec.AskPassResponse{Cancelled: true}, ctx.Err()
	case <-c.ctx.Done():
		return gitexec.AskPassResponse{Cancelled: true}, c.ctx.Err()
	}

	c.mu.Lock()
	if c.ctx.Err() != nil {
		err := c.ctx.Err()
		c.mu.Unlock()
		return gitexec.AskPassResponse{Cancelled: true}, err
	}
	c.askPassID++
	id := c.askPassID
	ch := make(chan gitexec.AskPassResponse, 1)
	c.askPassWaiter = &askPassWaiter{id: id, ch: ch}
	c.vm.AskPassPrompt = &views.AskPassPrompt{
		ID:           id,
		Prompt:       req.Prompt,
		Kind:         req.Kind,
		IsSecret:     req.IsSecret,
		RemoteHost:   remoteHost,
		RemoteAction: remoteAction,
	}
	c.mu.Unlock()
	if c.onChange != nil {
		c.onChange()
	}

	select {
	case resp := <-ch:
		return resp, nil
	case <-ctx.Done():
		c.clearAskPassPrompt(id)
		return gitexec.AskPassResponse{Cancelled: true}, ctx.Err()
	case <-c.ctx.Done():
		c.clearAskPassPrompt(id)
		return gitexec.AskPassResponse{Cancelled: true}, c.ctx.Err()
	}
}

func (c *Controller) SubmitAskPass(id uint64, value string) {
	c.resolveAskPass(id, gitexec.AskPassResponse{Value: value})
}

func (c *Controller) CancelAskPass(id uint64) {
	c.resolveAskPass(id, gitexec.AskPassResponse{Cancelled: true})
}

func (c *Controller) resolveAskPass(id uint64, resp gitexec.AskPassResponse) {
	var (
		ch      chan gitexec.AskPassResponse
		changed bool
	)
	c.mu.Lock()
	if w := c.askPassWaiter; w != nil && (id == 0 || w.id == id) {
		ch = w.ch
		c.askPassWaiter = nil
		if c.vm.AskPassPrompt != nil && (id == 0 || c.vm.AskPassPrompt.ID == id) {
			c.vm.AskPassPrompt = nil
		}
		changed = true
	}
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- resp:
		default:
		}
	}
	if changed && c.onChange != nil {
		c.onChange()
	}
}

func (c *Controller) clearAskPassPrompt(id uint64) {
	var changed bool
	c.mu.Lock()
	if c.askPassWaiter != nil && c.askPassWaiter.id == id {
		c.askPassWaiter = nil
	}
	if c.vm.AskPassPrompt != nil && c.vm.AskPassPrompt.ID == id {
		c.vm.AskPassPrompt = nil
		changed = true
	}
	c.mu.Unlock()
	if changed && c.onChange != nil {
		c.onChange()
	}
}

func (c *Controller) closeAskPassLocked() {
	if w := c.askPassWaiter; w != nil {
		select {
		case w.ch <- gitexec.AskPassResponse{Cancelled: true}:
		default:
		}
		c.askPassWaiter = nil
	}
	c.vm.AskPassPrompt = nil
}

func (c *Controller) refreshAuthSettings() {
	c.change(c.loadAuthSettingsLocked)
}

func (c *Controller) loadAuthSettingsLocked() {
	cfg := c.vm.Config.Clone()
	svcs := c.services.Load()
	c.vm.AuthSettings.Loading = true
	c.vm.AuthSettings.Error = ""
	loadLocked(c, &c.authRequest, func(ctx context.Context) (authSnapshotResult, error) {
		var out authSnapshotResult
		var errs []string
		if svcs != nil {
			out.toolchain = svcs.ResolveToolchain(ctx, &cfg)
			if svcs.Auth != nil {
				if id, err := svcs.Auth.GetGlobalIdentity(ctx); err != nil {
					errs = append(errs, err.Error())
				} else {
					out.identity = id
				}
				if helper, err := svcs.Auth.GetCredentialHelper(ctx); err != nil {
					errs = append(errs, err.Error())
				} else {
					out.credHelper = helper
				}
			}
		} else {
			out.toolchain = gitexec.ResolveToolchain(ctx, app.RunnerOptionsFor(&cfg, nil))
		}
		if keys, err := auth.ListSSHKeys(""); err != nil {
			errs = append(errs, err.Error())
		} else {
			out.sshKeys = keys
		}
		out.errText = strings.Join(errs, "; ")
		return out, nil
	}, func(res authSnapshotResult, _ error) {
		c.vm.AuthSettings.Loaded = true
		c.vm.AuthSettings.Loading = false
		c.vm.AuthSettings.Toolchain = res.toolchain
		c.vm.AuthSettings.GlobalIdentity = res.identity
		c.vm.AuthSettings.CredHelper = res.credHelper
		c.vm.AuthSettings.SSHKeys = res.sshKeys
		c.vm.AuthSettings.Error = res.errText
	})
}

func (c *Controller) runAuthAction(work func(ctx context.Context, svcs *app.Services, cfg config.Config) func()) {
	var (
		svcs *app.Services
		cfg  config.Config
	)
	started := c.update(func() bool {
		if c.vm.AuthSettings.Busy {
			return false
		}
		c.vm.AuthSettings.Busy = true
		svcs = c.services.Load()
		cfg = c.vm.Config.Clone()
		return true
	})
	if !started {
		return
	}
	c.startLocked(func() {
		apply := work(c.ctx, svcs, cfg)
		c.update(func() bool {
			c.vm.AuthSettings.Busy = false
			if apply != nil {
				apply()
			}
			return true
		})
	})
}

func (c *Controller) setGlobalIdentity(name, email string) {
	c.runAuthAction(func(ctx context.Context, svcs *app.Services, _ config.Config) func() {
		if svcs == nil || svcs.Auth == nil {
			return func() {
				c.vm.AuthSettings.IdentityOK = false
				c.vm.AuthSettings.IdentityStatus = "Auth service is unavailable."
			}
		}
		id := auth.GitIdentity{Name: strings.TrimSpace(name), Email: strings.TrimSpace(email)}
		err := svcs.Auth.SetGlobalIdentity(ctx, id)
		return func() {
			if err != nil {
				c.vm.AuthSettings.IdentityOK = false
				c.vm.AuthSettings.IdentityStatus = err.Error()
				c.showErrorLocked(err)
				return
			}
			c.vm.AuthSettings.GlobalIdentity = id
			c.vm.AuthSettings.IdentityOK = true
			c.vm.AuthSettings.IdentityStatus = "Global Git identity saved."
			c.toastLocked(views.ToastSuccess, "Saved global Git identity")
		}
	})
}

func (c *Controller) ensureCredHelper() {
	c.runAuthAction(func(ctx context.Context, svcs *app.Services, _ config.Config) func() {
		if svcs == nil || svcs.Auth == nil {
			return func() {
				c.vm.AuthSettings.CredStatusOK = false
				c.vm.AuthSettings.CredStatus = "Auth service is unavailable."
			}
		}
		info, err := svcs.Auth.EnsureCredentialHelper(ctx)
		return func() {
			if err != nil {
				c.vm.AuthSettings.CredStatusOK = false
				c.vm.AuthSettings.CredStatus = err.Error()
				c.showErrorLocked(err)
				return
			}
			c.vm.AuthSettings.CredHelper = info
			if info.Helper != "" {
				c.vm.AuthSettings.CredStatusOK = true
				c.vm.AuthSettings.CredStatus = fmt.Sprintf("Enabled credential.helper (%s).", info.Helper)
				c.toastLocked(views.ToastSuccess, "Enabled OS keychain helper")
			} else {
				c.vm.AuthSettings.CredStatusOK = false
				c.vm.AuthSettings.CredStatus = "No default OS credential helper is available on this platform."
			}
		}
	})
}

func (c *Controller) checkHTTPSCred(host string) {
	c.runAuthAction(func(ctx context.Context, svcs *app.Services, _ config.Config) func() {
		if svcs == nil || svcs.Auth == nil {
			return func() {
				c.vm.AuthSettings.CredCheck = nil
				c.vm.AuthSettings.CredStatusOK = false
				c.vm.AuthSettings.CredStatus = "Auth service is unavailable."
			}
		}
		res, err := svcs.Auth.CheckHTTPSCredential(ctx, strings.TrimSpace(host))
		return func() {
			if err != nil {
				c.vm.AuthSettings.CredCheck = nil
				c.vm.AuthSettings.CredStatusOK = false
				c.vm.AuthSettings.CredStatus = err.Error()
				return
			}
			c.vm.AuthSettings.CredCheck = &res
			c.vm.AuthSettings.CredStatusOK = res.Found
			if res.Found {
				if res.Username != "" {
					c.vm.AuthSettings.CredStatus = fmt.Sprintf("Found stored credential for %s (%s).", res.Host, res.Username)
				} else {
					c.vm.AuthSettings.CredStatus = fmt.Sprintf("Found stored credential for %s.", res.Host)
				}
			} else if res.Helper == "" {
				c.vm.AuthSettings.CredStatus = "No credential.helper configured — enable OS keychain first."
			} else {
				c.vm.AuthSettings.CredStatus = fmt.Sprintf("No stored credential found for %s.", res.Host)
			}
		}
	})
}

func (c *Controller) saveHTTPSCred(host, username, secret string) {
	c.runAuthAction(func(ctx context.Context, svcs *app.Services, _ config.Config) func() {
		if svcs == nil || svcs.Auth == nil {
			return func() {
				c.vm.AuthSettings.CredStatusOK = false
				c.vm.AuthSettings.CredStatus = "Auth service is unavailable."
			}
		}
		err := svcs.Auth.SaveHTTPSCredential(ctx, auth.HTTPSCredential{
			Host:     strings.TrimSpace(host),
			Username: strings.TrimSpace(username),
			Secret:   secret,
		})
		var helper auth.CredentialHelperInfo
		var helperErr error
		if err == nil {
			helper, helperErr = svcs.Auth.GetCredentialHelper(ctx)
		}
		return func() {
			if err != nil {
				c.vm.AuthSettings.CredStatusOK = false
				c.vm.AuthSettings.CredStatus = err.Error()
				c.showErrorLocked(err)
				return
			}
			if helperErr == nil {
				c.vm.AuthSettings.CredHelper = helper
			}
			c.vm.AuthSettings.CredCheck = nil
			c.vm.AuthSettings.CredStatusOK = true
			c.vm.AuthSettings.CredStatus = "Saved HTTPS credential to OS keychain."
			c.toastLocked(views.ToastSuccess, "Saved HTTPS credential to keychain")
		}
	})
}

func (c *Controller) deleteHTTPSCred(host, username string) {
	c.runAuthAction(func(ctx context.Context, svcs *app.Services, _ config.Config) func() {
		if svcs == nil || svcs.Auth == nil {
			return func() {
				c.vm.AuthSettings.CredStatusOK = false
				c.vm.AuthSettings.CredStatus = "Auth service is unavailable."
			}
		}
		err := svcs.Auth.DeleteHTTPSCredential(ctx, strings.TrimSpace(host), strings.TrimSpace(username))
		return func() {
			if err != nil {
				c.vm.AuthSettings.CredStatusOK = false
				c.vm.AuthSettings.CredStatus = err.Error()
				c.showErrorLocked(err)
				return
			}
			c.vm.AuthSettings.CredCheck = nil
			c.vm.AuthSettings.CredStatusOK = true
			c.vm.AuthSettings.CredStatus = "Removed HTTPS credential from OS keychain."
			c.toastLocked(views.ToastSuccess, "Removed HTTPS credential")
		}
	})
}

func (c *Controller) generateSSHKey(name, comment, passphrase string) {
	c.runAuthAction(func(ctx context.Context, _ *app.Services, _ config.Config) func() {
		key, err := auth.GenerateSSHKey(ctx, auth.GenerateSSHKeyOptions{
			Name:       strings.TrimSpace(name),
			Comment:    strings.TrimSpace(comment),
			Passphrase: passphrase,
		})
		var keys []auth.SSHKeyInfo
		var listErr error
		if err == nil {
			keys, listErr = auth.ListSSHKeys("")
		}
		return func() {
			if err != nil {
				c.vm.AuthSettings.SSHStatusOK = false
				c.vm.AuthSettings.SSHStatus = err.Error()
				c.showErrorLocked(err)
				return
			}
			if listErr == nil {
				c.vm.AuthSettings.SSHKeys = keys
			}
			c.vm.AuthSettings.SSHStatusOK = true
			c.vm.AuthSettings.SSHStatus = fmt.Sprintf("Generated SSH key %s.", key.Name)
			c.toastLocked(views.ToastSuccess, "Generated SSH key "+key.Name)
		}
	})
}

func (c *Controller) testSSHConnection(host string) {
	c.runAuthAction(func(ctx context.Context, _ *app.Services, cfg config.Config) func() {
		res, err := auth.TestSSHConnection(ctx, strings.TrimSpace(host), cfg.Git.SSHKeyPath)
		return func() {
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				c.vm.AuthSettings.SSHTestResult = nil
				c.vm.AuthSettings.SSHStatusOK = false
				c.vm.AuthSettings.SSHStatus = err.Error()
				return
			}
			c.vm.AuthSettings.SSHTestResult = &res
			c.vm.AuthSettings.SSHStatusOK = res.Authenticated
			fallback := fmt.Sprintf("Authentication failed for %s.", res.Host)
			if res.Authenticated {
				fallback = fmt.Sprintf("Authenticated to %s.", res.Host)
			}
			c.vm.AuthSettings.SSHStatus = cmp.Or(res.Output, fallback)
		}
	})
}
