package views

import (
	"cmp"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/gitexec"
)

func askPassModal(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	initial := ui.Untrack(read)
	if initial.AskPassPrompt == nil {
		return
	}
	prompt := *initial.AskPassPrompt
	open := ui.NewSignal(true)
	value := ui.NewSignal("")
	settled := false
	ui.OnCleanup(func() { value.Set("") })

	submit := func() {
		if settled {
			return
		}
		settled = true
		answer := value.Peek()
		value.Set("")
		open.Set(false)
		if act.SubmitAskPass != nil {
			act.SubmitAskPass(prompt.ID, answer)
		}
	}
	cancel := func() {
		if settled {
			return
		}
		settled = true
		value.Set("")
		open.Set(false)
		if act.CancelAskPass != nil {
			act.CancelAskPass(prompt.ID)
		}
	}
	ui.Watch(open.Get, func(active, _ bool) {
		if !active && !settled {
			cancel()
		}
	})

	title, contextBadge, fieldLabel, placeholder, submitLabel, note := askPassCopy(prompt)
	tone := toneAccent
	icon := vecKey
	if prompt.Kind == gitexec.AskPassSSHHostKey {
		tone = toneWarn
		icon = vecWarnTriangle
	}
	if prompt.RemoteHost != "" {
		tone = toneWarn
		if prompt.RemoteAction != "" {
			contextBadge = prompt.RemoteHost + " · " + prompt.RemoteAction
		} else {
			contextBadge = prompt.RemoteHost
		}
		note = "Sent encrypted to remote host only — never stored locally."
	}

	size := ui.Current().Size()
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		panel.Label(title).Style(
			s.Width(452), s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(min(420, max(260, size.Get().Height-48))) }),
			modalPanelChrome(palette),
		)
		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			ui.Dynamic(func() {
				p := palette()
				dialogHeader(p, title, contextBadge, tone, icon, false, cancel)
				dialogBody(p, nil, true, func() {
					if text := strings.TrimSpace(prompt.Prompt); text != "" {
						dialogTargetCard(p, func() {
							ui.Text(text).Style(
								s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary),
							)
						})
					}
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						sheetFieldLabel(p, fieldLabel)
						input := ui.TextInput(value).
							Placeholder(placeholder).
							Password(prompt.IsSecret).
							OnSubmit(submit)
						input.AutoFocus().
							Label(fieldLabel).
							Style(s.Width(s.Fill), sheetInputStyle(p))
					})
					if note != "" {
						dialogNote(p, note)
					}
				})
				actionFooter(p, cancel, func() {
					modalActionButton(p, submitLabel, BtnPrimary, false, submit)
				})
			})
		})
	})
}

func askPassCopy(prompt AskPassPrompt) (title, contextBadge, fieldLabel, placeholder, submitLabel, note string) {
	switch prompt.Kind {
	case gitexec.AskPassHTTPSUser:
		return "Git Authentication", "HTTPS", "Username", "Enter username", "Continue",
			"Sent directly to Git for this operation."
	case gitexec.AskPassHTTPSSecret:
		return "Git Authentication", "HTTPS", "Password or Token", "Enter password or access token", "Continue",
			"Masked and never written to Grove's config or logs."
	case gitexec.AskPassSSHPassphrase:
		return "SSH Key Passphrase", "SSH", "Passphrase", "Enter SSH key passphrase", "Unlock",
			"Masked and never written to Grove's config or logs."
	case gitexec.AskPassSSHHostKey:
		return "Verify SSH Host Key", "SSH", "Confirmation (yes / no)", "Type yes or no", "Continue",
			"Type yes to trust this host key and record it in known_hosts."
	default:
		note = "Sent directly to Git for this operation."
		if prompt.IsSecret {
			note = "Masked and never written to Grove's config or logs."
		}
		return cmp.Or("Git Prompt", ""), "Auth", "Response", "Enter response", "Continue", note
	}
}
