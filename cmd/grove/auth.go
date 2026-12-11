package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"grove/internal/config"
	"grove/internal/core/auth"
	"grove/internal/core/gitexec"
)

var gitSourceChoices = []string{
	config.GitSourceAuto,
	config.GitSourceBundled,
	config.GitSourceSystem,
	config.GitSourceCustom,
}

type askPassPromptMsg struct {
	ctx      context.Context
	req      gitexec.AskPassRequest
	reply    chan gitexec.AskPassResponse
	hostID   string
	hostName string
	action   string
}

type askPassState struct {
	req      gitexec.AskPassRequest
	reply    chan gitexec.AskPassResponse
	hostID   string
	hostName string
	action   string
}

type gitAuthState struct {
	loaded     bool
	loading    bool
	toolchain  gitexec.ToolchainInfo
	identity   auth.GitIdentity
	identErr   error
	credHelper auth.CredentialHelperInfo
	credErr    error
	sshKeys    []auth.SSHKeyInfo
	sshErr     error
	statusMsg  string
	statusErr  bool
}

type gitAuthMsg struct {
	gen        int
	toolchain  gitexec.ToolchainInfo
	identity   auth.GitIdentity
	identErr   error
	credHelper auth.CredentialHelperInfo
	credErr    error
	sshKeys    []auth.SSHKeyInfo
	sshErr     error
}

type authActionMsg struct {
	origin *dialog
	notice string
	status string
	err    error
	reload bool
}

func (m *app) newAskPassHandler(appCtx context.Context, send func(tea.Msg)) gitexec.AskPassHandler {
	if appCtx == nil {
		appCtx = context.Background()
	}
	done := m.askPassDone
	return func(reqCtx context.Context, req gitexec.AskPassRequest) (gitexec.AskPassResponse, error) {
		if send == nil {
			return gitexec.AskPassResponse{Cancelled: true}, nil
		}
		select {
		case <-reqCtx.Done():
			return gitexec.AskPassResponse{Cancelled: true}, nil
		case <-appCtx.Done():
			return gitexec.AskPassResponse{Cancelled: true}, nil
		case <-done:
			return gitexec.AskPassResponse{Cancelled: true}, nil
		default:
		}
		reply := make(chan gitexec.AskPassResponse, 1)
		send(askPassPromptMsg{ctx: reqCtx, req: req, reply: reply})
		select {
		case resp := <-reply:
			return resp, nil
		case <-reqCtx.Done():
			return gitexec.AskPassResponse{Cancelled: true}, nil
		case <-appCtx.Done():
			return gitexec.AskPassResponse{Cancelled: true}, nil
		case <-done:
			return gitexec.AskPassResponse{Cancelled: true}, nil
		}
	}
}

func (m *app) openAskPass(msg askPassPromptMsg) {
	if msg.reply == nil {
		return
	}
	if msg.ctx != nil && msg.ctx.Err() != nil {
		sendAskPassReply(msg.reply, gitexec.AskPassResponse{Cancelled: true})
		return
	}
	if m.dialog != nil && m.dialog.kind == "askpass" {
		m.askPassQueue = append(m.askPassQueue, msg)
		return
	}
	m.dialog = m.newAskPassDialog(msg, m.dialog)
}

func (m *app) newAskPassDialog(msg askPassPromptMsg, parent *dialog) *dialog {
	label := "Response"
	switch msg.req.Kind {
	case gitexec.AskPassHTTPSUser:
		label = "Username"
	case gitexec.AskPassHTTPSSecret:
		label = "Password / Token"
	case gitexec.AskPassSSHPassphrase:
		label = "Passphrase"
	case gitexec.AskPassSSHHostKey:
		label = "Answer (yes/no)"
	}
	return &dialog{
		kind:    "askpass",
		parent:  parent,
		warning: msg.hostName != "",
		fields:  []inputField{{label: label, secret: msg.req.IsSecret}},
		askPass: &askPassState{
			req:      msg.req,
			reply:    msg.reply,
			hostID:   msg.hostID,
			hostName: msg.hostName,
			action:   msg.action,
		},
	}
}

func sendAskPassReply(ch chan gitexec.AskPassResponse, resp gitexec.AskPassResponse) {
	if ch == nil {
		return
	}
	select {
	case ch <- resp:
	default:
	}
}

func (m *app) finishAskPass(d *dialog, resp gitexec.AskPassResponse) {
	clearDialogSecrets(d)
	var reply chan gitexec.AskPassResponse
	if d.askPass != nil {
		reply = d.askPass.reply
		d.askPass.reply = nil
	}
	parent := d.parent
	sendAskPassReply(reply, resp)

	for len(m.askPassQueue) > 0 {
		next := m.askPassQueue[0]
		m.askPassQueue = m.askPassQueue[1:]
		if next.ctx != nil && next.ctx.Err() != nil {
			sendAskPassReply(next.reply, gitexec.AskPassResponse{Cancelled: true})
			continue
		}
		m.dialog = m.newAskPassDialog(next, parent)
		return
	}
	m.dialog = parent
}

func (m *app) closeAskPass() {
	m.askPassOnce.Do(func() {
		if m.askPassDone != nil {
			close(m.askPassDone)
		}
	})
	for d := m.dialog; d != nil; d = d.parent {
		clearDialogSecrets(d)
		if d.askPass != nil && d.askPass.reply != nil {
			sendAskPassReply(d.askPass.reply, gitexec.AskPassResponse{Cancelled: true})
			d.askPass.reply = nil
		}
	}
	for _, queued := range m.askPassQueue {
		sendAskPassReply(queued.reply, gitexec.AskPassResponse{Cancelled: true})
	}
	m.askPassQueue = nil
}

func (m *app) askPassKey(d *dialog, key tea.KeyMsg) tea.Cmd {
	switch key.String() {
	case "esc":
		m.finishAskPass(d, gitexec.AskPassResponse{Cancelled: true})
		return nil
	case "enter":
		var val string
		if len(d.fields) > 0 {
			val = d.fields[0].value
			if !d.fields[0].secret {
				val = strings.TrimSpace(val)
			}
			d.fields[0].value = ""
		}
		m.finishAskPass(d, gitexec.AskPassResponse{Value: val})
		return nil
	}
	if len(d.fields) > 0 {
		d.fields[0].value = editInput(d.fields[0].value, key)
		d.err = nil
	}
	return nil
}

func (m *app) askPassContent(d *dialog, w int) (string, string, []string, int, string) {
	s := m.styles
	title, ctxLabel, tip := "Git Authentication", "", "Tip: Save HTTPS credentials or SSH keys in Settings → Git & Auth."
	prompt := "Enter credential:"
	if d.askPass != nil {
		if p := strings.TrimSpace(d.askPass.req.Prompt); p != "" {
			prompt = p
		}
		switch d.askPass.req.Kind {
		case gitexec.AskPassHTTPSUser:
			title, ctxLabel = "HTTPS Username", "Git Credential"
			tip = "Tip: Use Settings → Git & Auth for OS keychain storage."
		case gitexec.AskPassHTTPSSecret:
			title, ctxLabel = "HTTPS Password / Token", "Git Credential"
			tip = "Tip: Use Settings → Git & Auth for OS keychain storage."
		case gitexec.AskPassSSHPassphrase:
			title, ctxLabel = "SSH Key Passphrase", "SSH Authentication"
			tip = "Tip: Add your key to ssh-agent or OS keychain to avoid repeated prompts."
		case gitexec.AskPassSSHHostKey:
			title, ctxLabel = "SSH Host Verification", "SSH Authentication"
			tip = "Type yes to trust this host key or no to cancel."
		}
	}

	var lines []string
	if d.askPass != nil && d.askPass.hostName != "" {
		badgeText := terminalText(d.askPass.hostName)
		if d.askPass.action != "" {
			badgeText += " · " + terminalText(d.askPass.action)
		}
		badge := "[" + badgeText + "]"
		ctxLabel = badge
		tip = "Sent encrypted to remote host only — never stored locally."
		lines = append(lines, s.HealthWarn.Bold(true).Render(badge), "")
	}
	lines = append(lines, wrapText(terminalText(prompt), w)...)
	lines = append(lines, "")

	inputBg := lipgloss.NewStyle().Foreground(tuiTextPrimary).Background(tuiBgInput)
	cursorSt := lipgloss.NewStyle().Foreground(tuiAccent).Background(tuiBgInput).Bold(true)
	active := len(lines)
	if len(d.fields) > 0 {
		f := d.fields[0]
		labelW := min(18, max(10, w/3))
		inputW := max(1, w-labelW-1)
		value := terminalText(f.value)
		if f.secret {
			value = strings.Repeat("•", utf8.RuneCountInString(f.value))
		}
		if excess := lipgloss.Width(value) - inputW + 1; excess > 0 {
			value = ansi.TruncateLeft(value, excess, "")
		}
		pad := max(0, inputW-lipgloss.Width(value)-1)
		display := inputBg.Render(value) + cursorSt.Render("█") + inputBg.Render(strings.Repeat(" ", pad))
		lines = append(lines, fit(s.Muted.Render(f.label), labelW)+" "+display)
	}
	lines = append(lines, "")
	for _, line := range wrapText(tip, w) {
		lines = append(lines, s.Muted.Render(line))
	}
	return title, ctxLabel, lines, active, "Enter submit · Esc cancel"
}

func clearDialogSecrets(d *dialog) {
	if d == nil {
		return
	}
	for i := range d.fields {
		if d.fields[i].secret {
			d.fields[i].value = ""
		}
	}
}

func (m *app) loadGitAuth() tea.Cmd {
	if m.svc == nil {
		return nil
	}
	m.gitAuthGen++
	gen := m.gitAuthGen
	m.gitAuth.loading = true
	ctx, svc, cfg, sshDir := gitexec.WithBackground(m.ctx), m.svc, m.cfg.Clone(), m.sshDir
	return func() tea.Msg {
		msg := gitAuthMsg{
			gen:       gen,
			toolchain: svc.ResolveToolchain(ctx, &cfg),
		}
		if svc.Auth != nil {
			msg.identity, msg.identErr = svc.Auth.GetGlobalIdentity(ctx)
			msg.credHelper, msg.credErr = svc.Auth.GetCredentialHelper(ctx)
		}
		msg.sshKeys, msg.sshErr = auth.ListSSHKeys(sshDir)
		return msg
	}
}

func (m *app) applyGitAuth(msg gitAuthMsg) {
	if msg.gen != m.gitAuthGen {
		return
	}
	prevStatus, prevErr := m.gitAuth.statusMsg, m.gitAuth.statusErr
	m.gitAuth = gitAuthState{
		loaded:     true,
		loading:    false,
		toolchain:  msg.toolchain,
		identity:   msg.identity,
		identErr:   msg.identErr,
		credHelper: msg.credHelper,
		credErr:    msg.credErr,
		sshKeys:    msg.sshKeys,
		sshErr:     msg.sshErr,
		statusMsg:  prevStatus,
		statusErr:  prevErr,
	}
}

func (m *app) applyAuthAction(msg authActionMsg) tea.Cmd {
	m.busy = ""
	if msg.err != nil {
		m.gitAuth.statusMsg, m.gitAuth.statusErr = msg.err.Error(), true
		if msg.origin != nil && m.dialog == msg.origin {
			msg.origin.err = msg.err
		} else if m.dialog != nil {
			m.dialog.err = msg.err
		}
		m.setNotice("", msg.err)
		return nil
	}
	if msg.origin != nil && m.dialog == msg.origin {
		clearDialogSecrets(msg.origin)
		m.dialog = msg.origin.parent
	}
	if msg.status != "" {
		m.gitAuth.statusMsg, m.gitAuth.statusErr = msg.status, false
	} else if msg.notice != "" {
		m.gitAuth.statusMsg, m.gitAuth.statusErr = msg.notice, false
	}
	m.setNotice(msg.notice, nil)
	if msg.reload {
		return m.loadGitAuth()
	}
	return nil
}

func (m *app) gitAuthFields(d *dialog, s *settingsState) []settingField {
	c := &s.next
	source := defaultText(c.Git.Source, config.GitSourceAuto)

	var privateKeys []string
	for _, k := range m.gitAuth.sshKeys {
		if k.PrivateKeyPath != "" {
			privateKeys = append(privateKeys, k.PrivateKeyPath)
		}
	}

	sshField := settingField{
		label: "SSH key path",
		value: c.Git.SSHKeyPath,
		set:   func(v string) error { c.Git.SSHKeyPath = v; return nil },
	}
	if len(privateKeys) > 0 {
		sshField.app, sshField.apps = true, privateKeys
	}

	nameVal := m.gitAuth.identity.Name
	emailVal := m.gitAuth.identity.Email
	if !m.gitAuth.loaded && m.gitAuth.loading {
		nameVal, emailVal = "Loading…", "Loading…"
	}

	fields := []settingField{
		{
			label:   "Git source",
			value:   source,
			choices: gitSourceChoices,
			set:     func(v string) error { c.Git.Source = v; return nil },
		},
		{
			label: "Custom git path",
			value: c.Git.GitPath,
			set:   func(v string) error { c.Git.GitPath = v; return nil },
		},
		sshField,
		{
			label:  "Global user.name",
			value:  nameVal,
			action: func() tea.Cmd { return m.openGlobalIdentityField(d, true) },
		},
		{
			label:  "Global user.email",
			value:  emailVal,
			action: func() tea.Cmd { return m.openGlobalIdentityField(d, false) },
		},
	}

	if m.gitAuth.loaded && !m.gitAuth.credHelper.OSStoreDetected {
		helperHint := defaultText(m.gitAuth.credHelper.DefaultHelper, "manual")
		fields = append(fields, settingField{
			label:  "Enable OS credential helper",
			value:  helperHint,
			action: func() tea.Cmd { return m.enableCredentialHelper(d) },
		})
	}

	copyVal := "none"
	if !m.gitAuth.loaded && m.gitAuth.loading {
		copyVal = "Loading…"
	} else if len(m.gitAuth.sshKeys) == 1 {
		copyVal = m.gitAuth.sshKeys[0].Name
	} else if len(m.gitAuth.sshKeys) > 1 {
		copyVal = fmt.Sprintf("%s (+%d)", m.gitAuth.sshKeys[0].Name, len(m.gitAuth.sshKeys)-1)
	}

	fields = append(fields,
		settingField{
			label:  "Save HTTPS credential…",
			value:  "OS keychain",
			action: func() tea.Cmd { m.openSaveHTTPSCredential(d); return nil },
		},
		settingField{
			label:  "Check HTTPS credential…",
			value:  "",
			action: func() tea.Cmd { m.openCheckHTTPSCredential(d); return nil },
		},
		settingField{
			label:  "Delete HTTPS credential…",
			value:  "",
			action: func() tea.Cmd { m.openDeleteHTTPSCredential(d); return nil },
		},
		settingField{
			label:  "Generate Ed25519 SSH key…",
			value:  "",
			action: func() tea.Cmd { m.openGenerateSSHKey(d); return nil },
		},
		settingField{
			label:  "Copy SSH public key",
			value:  copyVal,
			action: func() tea.Cmd { return m.openCopySSHPublicKey(d) },
		},
		settingField{
			label:  "Test SSH connection…",
			value:  "",
			action: func() tea.Cmd { m.openTestSSHConnection(d, s); return nil },
		},
	)
	return fields
}

func (m *app) gitAuthSummaryLines(w int) []string {
	s := m.styles
	lines := []string{"", s.GroupHeader.Render("TOOLCHAIN & AUTH STATUS")}
	if !m.gitAuth.loaded {
		lines = append(lines, s.Muted.Render("Loading Git toolchain, identity, and SSH keys…"))
		return lines
	}

	tc := m.gitAuth.toolchain
	if tc.Err != nil {
		lines = append(lines, s.HealthErr.Render("Git: "+clip(terminalText(tc.Err.Error()), max(1, w-5))))
	} else {
		gitDesc := defaultText(tc.GitVersion, "git")
		if tc.Source != "" {
			gitDesc = tc.Source + " · " + gitDesc
		}
		if tc.GitPath != "" {
			gitDesc += " (" + tc.GitPath + ")"
		}
		lines = append(lines, s.Muted.Render(clip("Git     "+terminalText(gitDesc), w)))
	}

	lfsDesc := "not found"
	if tc.LFSVersion != "" {
		lfsDesc = tc.LFSVersion
	} else if tc.LFSPath != "" {
		lfsDesc = tc.LFSPath
	}
	lines = append(lines, s.Muted.Render(clip("LFS     "+terminalText(lfsDesc), w)))

	helperDesc := "none"
	if m.gitAuth.credErr != nil {
		helperDesc = "error: " + m.gitAuth.credErr.Error()
	} else if m.gitAuth.credHelper.Helper != "" {
		helperDesc = m.gitAuth.credHelper.Helper + " (OS store)"
	} else if m.gitAuth.credHelper.DefaultHelper != "" {
		helperDesc = "none (recommended: " + m.gitAuth.credHelper.DefaultHelper + ")"
	}
	lines = append(lines, s.Muted.Render(clip("Helper  "+terminalText(helperDesc), w)))

	if m.gitAuth.statusMsg != "" {
		st := s.HealthOK
		prefix := "✓ "
		if m.gitAuth.statusErr {
			st = s.HealthErr
			prefix = "✕ "
		}
		lines = append(lines, st.Render(clip(prefix+terminalText(m.gitAuth.statusMsg), w)))
	}
	return lines
}

func (m *app) openGlobalIdentityField(parent *dialog, editName bool) tea.Cmd {
	title, label, initial := "Global user.name", "user.name", m.gitAuth.identity.Name
	if !editName {
		title, label, initial = "Global user.email", "user.email", m.gitAuth.identity.Email
	}
	child := &dialog{
		kind:        "form",
		title:       title,
		description: "Updates your global Git config (~/.gitconfig). Leave blank to unset.",
		parent:      parent,
		fields:      []inputField{{label: label, value: initial}},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if m.svc == nil || m.svc.Auth == nil {
			c.err = errors.New("auth service unavailable")
			return nil
		}
		id := m.gitAuth.identity
		if editName {
			id.Name = c.value(0)
		} else {
			id.Email = c.value(0)
		}
		m.busy = "Saving Git identity…"
		ctx, authSvc := m.ctx, m.svc.Auth
		return func() tea.Msg {
			err := authSvc.SetGlobalIdentity(ctx, id)
			return authActionMsg{
				origin: c,
				notice: "Updated global Git identity",
				err:    err,
				reload: err == nil,
			}
		}
	}
	m.dialog = child
	return nil
}

func (m *app) enableCredentialHelper(parent *dialog) tea.Cmd {
	if m.svc == nil || m.svc.Auth == nil {
		parent.err = errors.New("auth service unavailable")
		return nil
	}
	m.busy = "Configuring credential helper…"
	ctx, authSvc := m.ctx, m.svc.Auth
	return func() tea.Msg {
		info, err := authSvc.EnsureCredentialHelper(ctx)
		if err != nil {
			return authActionMsg{origin: parent, err: err}
		}
		if info.Helper == "" {
			return authActionMsg{
				notice: "No default OS credential helper on this platform",
				reload: true,
			}
		}
		return authActionMsg{
			notice: "Credential helper enabled: " + info.Helper,
			reload: true,
		}
	}
}

func (m *app) openSaveHTTPSCredential(parent *dialog) {
	child := &dialog{
		kind:        "fields",
		title:       "Save HTTPS Credential",
		description: "Stored in your OS keychain — never written to config.toml.",
		parent:      parent,
		fields: []inputField{
			{label: "Host"},
			{label: "Username"},
			{label: "Token / Password", secret: true},
		},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if !c.require(0) || !c.require(1) {
			return nil
		}
		secret := c.fields[2].value
		if secret == "" {
			c.err = errors.New("Enter token / password")
			return nil
		}
		if m.svc == nil || m.svc.Auth == nil {
			c.fields[2].value = ""
			c.err = errors.New("auth service unavailable")
			return nil
		}
		host, user := c.value(0), c.value(1)
		c.fields[2].value = ""
		m.busy = "Saving HTTPS credential…"
		ctx, authSvc := m.ctx, m.svc.Auth
		return func() tea.Msg {
			err := authSvc.SaveHTTPSCredential(ctx, auth.HTTPSCredential{
				Host:     host,
				Username: user,
				Secret:   secret,
			})
			return authActionMsg{
				origin: c,
				notice: "Saved HTTPS credential for " + host,
				err:    err,
				reload: err == nil,
			}
		}
	}
	m.dialog = child
}

func (m *app) openCheckHTTPSCredential(parent *dialog) {
	child := &dialog{
		kind:        "form",
		title:       "Check HTTPS Credential",
		description: "Check whether credentials are stored in your OS keychain (e.g. github.com).",
		parent:      parent,
		fields:      []inputField{{label: "Host"}},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if !c.require(0) {
			return nil
		}
		if m.svc == nil || m.svc.Auth == nil {
			c.err = errors.New("auth service unavailable")
			return nil
		}
		host := c.value(0)
		m.busy = "Checking HTTPS credential…"
		ctx, authSvc := m.ctx, m.svc.Auth
		return func() tea.Msg {
			res, err := authSvc.CheckHTTPSCredential(ctx, host)
			if err != nil {
				return authActionMsg{origin: c, err: err}
			}
			var msg string
			switch {
			case res.Found && res.Username != "":
				msg = fmt.Sprintf("Stored credential for %s (user: %s, helper: %s)", res.Host, res.Username, defaultText(res.Helper, "default"))
			case res.Found:
				msg = fmt.Sprintf("Stored credential found for %s (helper: %s)", res.Host, defaultText(res.Helper, "default"))
			case res.Helper == "":
				msg = "No OS credential helper configured"
			default:
				msg = fmt.Sprintf("No stored credential for %s (helper: %s)", res.Host, res.Helper)
			}
			return authActionMsg{origin: c, notice: msg, status: msg}
		}
	}
	m.dialog = child
}

func (m *app) openDeleteHTTPSCredential(parent *dialog) {
	child := &dialog{
		kind:        "fields",
		title:       "Delete HTTPS Credential",
		description: "Removes the stored credential from your OS keychain.",
		parent:      parent,
		destructive: true,
		fields: []inputField{
			{label: "Host"},
			{label: "Username (optional)"},
		},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if !c.require(0) {
			return nil
		}
		if m.svc == nil || m.svc.Auth == nil {
			c.err = errors.New("auth service unavailable")
			return nil
		}
		host, user := c.value(0), c.value(1)
		m.busy = "Deleting HTTPS credential…"
		ctx, authSvc := m.ctx, m.svc.Auth
		return func() tea.Msg {
			err := authSvc.DeleteHTTPSCredential(ctx, host, user)
			return authActionMsg{
				origin: c,
				notice: "Deleted HTTPS credential for " + host,
				err:    err,
			}
		}
	}
	m.dialog = child
}

func (m *app) openGenerateSSHKey(parent *dialog) {
	defaultName := "id_ed25519"
	for _, k := range m.gitAuth.sshKeys {
		if k.Name == defaultName {
			defaultName = "id_ed25519_grove"
			break
		}
	}
	child := &dialog{
		kind:        "fields",
		title:       "Generate Ed25519 SSH Key",
		description: "Generates an Ed25519 SSH key pair in ~/.ssh.",
		parent:      parent,
		fields: []inputField{
			{label: "Key name", value: defaultName},
			{label: "Comment", value: m.gitAuth.identity.Email},
			{label: "Passphrase (opt.)", secret: true},
		},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if !c.require(0) {
			return nil
		}
		name, comment, pass := c.value(0), c.value(1), c.fields[2].value
		c.fields[2].value = ""
		m.busy = "Generating SSH key…"
		ctx, dir := m.ctx, m.sshDir
		return func() tea.Msg {
			info, err := auth.GenerateSSHKey(ctx, auth.GenerateSSHKeyOptions{
				Name:       name,
				Comment:    comment,
				Passphrase: pass,
				Dir:        dir,
			})
			if err != nil {
				return authActionMsg{origin: c, err: err}
			}
			return authActionMsg{
				origin: c,
				notice: "Generated SSH key " + info.Name,
				reload: true,
			}
		}
	}
	m.dialog = child
}

func (m *app) openCopySSHPublicKey(parent *dialog) tea.Cmd {
	keys := m.gitAuth.sshKeys
	if len(keys) == 0 {
		m.gitAuth.statusMsg, m.gitAuth.statusErr = "No SSH public keys found in ~/.ssh", true
		m.setNotice("No SSH public keys found in ~/.ssh", nil)
		return nil
	}
	if len(keys) == 1 {
		m.gitAuth.statusMsg, m.gitAuth.statusErr = "Copied "+keys[0].Name+".pub", false
		return m.copyText(keys[0].PublicKey, "SSH public key ("+keys[0].Name+")")
	}
	labels := make([]string, len(keys))
	for i, k := range keys {
		label := k.Name
		if k.KeyType != "" {
			label += " · " + k.KeyType
		}
		if k.Comment != "" {
			label += " · " + k.Comment
		}
		labels[i] = label
	}
	m.dialog = &dialog{
		kind:   "settings-app",
		title:  "Copy SSH Public Key",
		parent: parent,
		paths:  labels,
		submit: func(picker *dialog) tea.Cmd {
			m.dialog = parent
			if picker.index < 0 || picker.index >= len(keys) {
				return nil
			}
			k := keys[picker.index]
			m.gitAuth.statusMsg, m.gitAuth.statusErr = "Copied "+k.Name+".pub", false
			return m.copyText(k.PublicKey, "SSH public key ("+k.Name+")")
		},
	}
	return nil
}

func (m *app) openTestSSHConnection(parent *dialog, s *settingsState) {
	child := &dialog{
		kind:        "form",
		title:       "Test SSH Connection",
		description: "Runs ssh -T using the configured SSH key (e.g. github.com or git@gitlab.com).",
		parent:      parent,
		fields:      []inputField{{label: "Host"}},
	}
	child.submit = func(c *dialog) tea.Cmd {
		if !c.require(0) {
			return nil
		}
		host := c.value(0)
		keyPath := strings.TrimSpace(s.next.Git.SSHKeyPath)
		if keyPath != "" {
			if expanded, err := expandConfigPath(keyPath); err == nil {
				keyPath = expanded
			}
		}
		m.busy = "Testing SSH connection…"
		ctx := m.ctx
		return func() tea.Msg {
			res, err := auth.TestSSHConnection(ctx, host, keyPath)
			if err != nil {
				return authActionMsg{origin: c, err: err}
			}
			firstLine, _, _ := strings.Cut(strings.TrimSpace(res.Output), "\n")
			if res.Authenticated {
				msg := "SSH authenticated: " + res.Host
				if firstLine != "" {
					msg += " (" + firstLine + ")"
				}
				return authActionMsg{origin: c, notice: "SSH authenticated: " + res.Host, status: msg}
			}
			errMsg := "SSH authentication failed for " + res.Host
			if firstLine != "" {
				errMsg += ": " + firstLine
			}
			return authActionMsg{origin: c, err: errors.New(errMsg)}
		}
	}
	m.dialog = child
}
