package views

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/config"
	"grove/internal/remote/peer"
	remoteruntime "grove/internal/remote/runtime"
	"grove/internal/remote/ssh"
)

const (
	peerRootsCaption = "Optional. Limit to one or more directories inside this computer's shared roots. Leave empty to include all shared roots."
	sshRootsCaption  = "Optional. Add one or more remote directories to scan. Leave empty to reuse the server's config.toml or running daemon roots."
)

func parseRemoteRoots(raw string) []string {
	normalized := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\n", ",")
	var out []string
	for part := range strings.SplitSeq(normalized, ",") {
		part = strings.Trim(part, " ")
		if part == "" || slices.Contains(out, part) {
			continue
		}
		out = append(out, part)
	}
	return out
}

func initialRemoteRoots(roots []string, legacy string) []string {
	if len(roots) > 0 {
		var out []string
		for _, r := range roots {
			r = strings.Trim(r, " ")
			if r == "" || slices.Contains(out, r) {
				continue
			}
			out = append(out, r)
		}
		return out
	}
	return parseRemoteRoots(legacy)
}

func appendRemoteRoots(roots *ui.Signal[[]string], raw string) {
	parsed := parseRemoteRoots(raw)
	if len(parsed) == 0 {
		return
	}
	next := slices.Clone(roots.Peek())
	changed := false
	for _, p := range parsed {
		if !slices.Contains(next, p) {
			next = append(next, p)
			changed = true
		}
	}
	if changed {
		roots.Set(next)
	}
}

func collectRemoteRoots(roots *ui.Signal[[]string], draft *ui.Signal[string]) []string {
	out := slices.Clone(roots.Peek())
	if draft == nil {
		return out
	}
	for _, p := range parseRemoteRoots(draft.Peek()) {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func validateRemoteRoots(roots []string) error {
	for _, dir := range roots {
		for _, r := range dir {
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("remote directories must not contain control characters")
			}
		}
	}
	return nil
}

func remoteRootsEditor(palette settingsPalette, roots *ui.Signal[[]string], draft, localErr *ui.Signal[string], busy func() bool, caption string) {
	addDraft := func() {
		if busy() {
			return
		}
		raw := draft.Peek()
		parsed := parseRemoteRoots(raw)
		if err := validateRemoteRoots(parsed); err != nil {
			localErr.Set(err.Error())
			return
		}
		if len(parsed) == 0 {
			return
		}
		localErr.Set("")
		appendRemoteRoots(roots, raw)
		draft.Set("")
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, "Remote Directories (optional)") })

		ui.Dynamic(func() {
			items := roots.Get()
			if len(items) == 0 {
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Radius(theme.RadiusMd), s.BorderWidth(1),
				s.BorderColor(func() s.Color { return palette().BorderHairline }),
				s.Background(func() s.Color { return palette().BgInset })).Children(func() {
				for i, dir := range items {
					if i > 0 {
						settingsHairline(palette)
					}
					idx, path := i, dir
					ui.Row().Style(s.Width(s.Fill), s.Padding(7, 10), s.Align(s.Center), s.Gap(10),
						palette.style(func(p theme.Palette) s.Attr {
							return s.Hover(s.Background(p.BgHover))
						})).Children(func() {
						ui.Box().Style(s.Width(24), s.Height(24), s.NoShrink(true), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
							s.Background(func() s.Color { return palette().HostRemoteSubtle })).Children(func() {
							ui.DynamicOn(func() s.Color { return palette().HostRemote }, func(color s.Color) { vecRepoFolder(color) })
						})
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							ui.Text(remotepath.Base(path)).Style(s.FontWeight(s.Semibold), s.SingleLine(true), s.Ellipsis("…"),
								s.FontSize(func() float32 { return palette().FontBodySm }), s.TextColor(func() s.Color { return palette().TextPrimary }))
							settingsCaption(palette, path).Tooltip(path).
								Style(s.Font(theme.FontMono), s.FontSize(11), s.SingleLine(true), s.Ellipsis("…"))
						})
						settingsCloseButton(palette, "Remove directory "+path, true, func() {
							if !busy() {
								roots.Set(slices.Delete(slices.Clone(roots.Peek()), idx, idx+1))
							}
						}).Disabled(busy).Style(s.Width(24), s.Height(24))
					})
				}
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.TextInput(draft).
				Placeholder(`/home/dev/work or D:\work`).
				OnSubmit(addDraft).
				Label("Remote Roots").Disabled(busy).
				Style(s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.Dynamic(func() s.Attr {
					return sheetInputStyle(palette())
				}))
			actionButton(palette, "+ Add", func() ButtonVariant { return BtnSecondary },
				func() bool { return busy() || strings.TrimSpace(draft.Get()) == "" }, addDraft).
				Style(s.Height(func() float32 { return max(30, palette().SearchHeight+6) }))
		})

		ui.DynamicOn(palette, func(p theme.Palette) {
			ui.Text(caption).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
		})
	})
}

type addComputerForm struct {
	modal            AddComputerModal
	mode             *ui.Signal[AddComputerMode]
	invite           *ui.Signal[string]
	displayName      *ui.Signal[string]
	sshTarget        *ui.Signal[string]
	rootsList        *ui.Signal[[]string]
	rootDraft        *ui.Signal[string]
	remoteBin        *ui.Signal[string]
	uploadSource     *ui.Signal[string]
	showAdvanced     *ui.Signal[bool]
	localErr         *ui.Signal[string]
	busy             func() bool
	editHostDisabled func() bool
	submitPeer       func()
	submitSSH        func()
}

func newAddComputerForm(read func() *ViewModel, modal AddComputerModal, act Actions) *addComputerForm {
	f := &addComputerForm{
		modal:        modal,
		mode:         ui.NewSignal(modal.Mode),
		invite:       ui.NewSignal(modal.InviteURI),
		displayName:  ui.NewSignal(modal.Name),
		sshTarget:    ui.NewSignal(modal.SSHTarget),
		rootsList:    ui.NewSignalFunc(initialRemoteRoots(modal.Roots, modal.RemoteRoots), slices.Equal),
		rootDraft:    ui.NewSignal(""),
		remoteBin:    ui.NewSignal(modal.RemoteBin),
		uploadSource: ui.NewSignal(modal.UploadSource),
		showAdvanced: ui.NewSignal(modal.RemoteBin != "" || modal.UploadSource != ""),
		localErr:     ui.NewSignal(""),
		busy: func() bool {
			m := read().AddComputer
			return m != nil && m.Busy
		},
		editHostDisabled: func() bool {
			if modal.EditHostID == "" {
				return false
			}
			for _, hc := range settingsConfig(read).Hosts {
				if hc.ID == modal.EditHostID {
					return !hc.Enabled
				}
			}
			return false
		},
	}

	ui.OnCleanup(func() {
		f.invite.Set("")
	})

	f.submitPeer = func() {
		roots := collectRemoteRoots(f.rootsList, f.rootDraft)
		name := strings.TrimSpace(f.displayName.Peek())
		if f.modal.EditHostID != "" {
			if err := validateRemoteRoots(roots); err != nil {
				f.localErr.Set(err.Error())
				return
			}
			f.localErr.Set("")
			if act.SavePeerHost != nil {
				act.SavePeerHost(f.modal.EditHostID, name, roots)
			}
			return
		}
		raw := strings.TrimSpace(f.invite.Peek())
		if _, err := remoteruntime.ParseInvite(raw); err != nil {
			f.localErr.Set(err.Error())
			return
		}
		if err := validateRemoteRoots(roots); err != nil {
			f.localErr.Set(err.Error())
			return
		}
		f.localErr.Set("")
		if act.PairPeerHostWithRoots != nil {
			act.PairPeerHostWithRoots(raw, name, roots)
		} else if act.PairPeerHost != nil {
			act.PairPeerHost(raw, name)
		}
	}

	f.submitSSH = func() {
		roots := collectRemoteRoots(f.rootsList, f.rootDraft)
		if err := validateRemoteRoots(roots); err != nil {
			f.localErr.Set(err.Error())
			return
		}
		target := strings.TrimSpace(f.sshTarget.Peek())
		bin := strings.TrimSpace(f.remoteBin.Peek())
		src := strings.TrimSpace(f.uploadSource.Peek())
		hc := config.HostConfig{
			ID:           f.modal.EditHostID,
			Name:         strings.TrimSpace(f.displayName.Peek()),
			Kind:         config.HostKindSSH,
			Enabled:      !f.editHostDisabled(),
			SSHTarget:    target,
			Roots:        roots,
			RemoteBin:    bin,
			UploadSource: src,
		}
		if err := remoteruntime.ValidateSSHHostConfig(hc); err != nil {
			f.localErr.Set(err.Error())
			return
		}
		f.localErr.Set("")
		if act.ProbeSSHHost != nil {
			act.ProbeSSHHost(hc)
		}
	}

	return f
}

func (f *addComputerForm) renderBody(read func() *ViewModel, palette settingsPalette, act Actions, showAutoStart bool) {
	if f.modal.EditHostID == "" {
		segmentedControl(palette, []string{"Grove Peer (macOS / Windows)", "Linux Server (SSH)"}, func() int {
			if f.mode.Get() == AddComputerSSH {
				return 1
			}
			return 0
		}, true, func(i int) {
			f.localErr.Set("")
			if i == 1 {
				f.mode.Set(AddComputerSSH)
			} else {
				f.mode.Set(AddComputerPeer)
			}
		})
	}

	ui.DynamicOn(f.mode.Get, func(activeMode AddComputerMode) {
		if activeMode == AddComputerPeer {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				if f.modal.EditHostID != "" {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Padding(8, 10),
						s.Radius(theme.RadiusMd), s.BorderWidth(1),
						s.BorderColor(func() s.Color { return palette().BorderHairline }),
						s.Background(func() s.Color { return palette().BgInset })).Children(func() {
						ui.Text("Peer Address").Style(s.FontSize(func() float32 { return palette().FontCaption }),
							s.FontWeight(s.Semibold), s.TextColor(func() s.Color { return palette().TextMuted }))
						ui.Spacer()
						ui.Dynamic(func() {
							p := palette()
							Badge(p, cmp.Or(f.modal.Address, f.modal.EditHostID), p.TextPrimary, p.BgControl)
						})
					})
				} else {
					ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
						ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, "Pairing Invite") })
						ui.TextInput(f.invite).
							Placeholder("Paste grove-pair://… invite string from the other computer").
							OnSubmit(f.submitPeer).
							Label("Pairing Invite").Disabled(f.busy).
							AutoFocus().
							Style(s.Width(s.Fill), s.Font(theme.FontMono), s.Dynamic(func() s.Attr {
								return sheetInputStyle(palette())
							}))
					})

					// Live parsed invite preview
					ui.Dynamic(func() {
						p := palette()
						raw := strings.TrimSpace(f.invite.Get())
						if raw == "" {
							return
						}
						parsed, err := remoteruntime.ParseInvite(raw)
						if err != nil {
							ui.Text(err.Error()).Style(s.FontSize(p.FontCaption), s.TextColor(p.Danger))
							return
						}
						ui.Column().Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(6), s.Radius(theme.RadiusMd),
							s.BorderWidth(1), s.BorderColor(p.BorderHairline), s.Background(p.BgInset)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
								vecShieldCheck(p.HealthOK)
								ui.Text("Verified Invite").Style(s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.TextColor(p.HealthOK))
								ui.Spacer()
								Badge(p, parsed.Address, p.TextPrimary, p.BgControl)
							})
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
								ui.Text("Server Fingerprint").Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
								ui.Text(peer.ShortFingerprint(parsed.Fingerprint)).Tooltip(parsed.Fingerprint).Style(
									s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
								)
							})
						})
					})
				}

				ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					nameLabel := "Display Name (optional)"
					if f.modal.EditHostID != "" {
						nameLabel = "Display Name"
					}
					ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, nameLabel) })
					nameInput := ui.TextInput(f.displayName).
						Placeholder("e.g. Windows Workstation").
						OnSubmit(f.submitPeer).
						Label("Display Name").Disabled(f.busy).
						Style(s.Width(s.Fill), s.Dynamic(func() s.Attr { return sheetInputStyle(palette()) }))
					if f.modal.EditHostID != "" {
						nameInput.AutoFocus()
					}
				})

				remoteRootsEditor(palette, f.rootsList, f.rootDraft, f.localErr, f.busy, peerRootsCaption)
			})
			return
		}

		// Linux Server (SSH)
		ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, "Display Name") })
				ui.TextInput(f.displayName).
					Placeholder("Linux Build Server").
					Label("SSH Display Name").Disabled(f.busy).
					Style(s.Width(s.Fill), s.Dynamic(func() s.Attr { return sheetInputStyle(palette()) }))
			})

			ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, "SSH Target") })
				ui.TextInput(f.sshTarget).
					Placeholder("dev@build-01 or ~/.ssh/config alias").
					OnSubmit(f.submitSSH).
					Label("SSH Target").Disabled(f.busy).
					Style(s.Width(s.Fill), s.Font(theme.FontMono), s.Dynamic(func() s.Attr { return sheetInputStyle(palette()) }))
				ui.Dynamic(func() {
					raw := strings.TrimSpace(f.sshTarget.Get())
					if raw == "" {
						return
					}
					if err := ssh.ValidateTarget(raw); err != nil {
						p := palette()
						ui.Text(err.Error()).Style(s.FontSize(p.FontCaption), s.TextColor(p.Danger))
					}
				})
			})

			remoteRootsEditor(palette, f.rootsList, f.rootDraft, f.localErr, f.busy, sshRootsCaption)

			if showAutoStart && f.modal.EditHostID != "" {
				hostID := f.modal.EditHostID
				autoStartOn := func() bool {
					for _, h := range settingsConfig(read).Hosts {
						if h.ID == hostID {
							return h.AllowAutoStart
						}
					}
					return false
				}
				settingsHairline(palette)
				settingsRow(palette, "Auto-start remote service", func() string {
					return "Skip routine start confirmation over SSH (uploads and upgrades still prompt)."
				}, func() {
					settingsToggleSwitch(palette, "Auto-start remote service", autoStartOn,
						func() bool { return f.busy() || read().SettingsSaving || act.SaveConfig == nil },
						func() {
							next := settingsConfig(read).Clone()
							for i := range next.Hosts {
								if next.Hosts[i].ID == hostID {
									next.Hosts[i].AllowAutoStart = !next.Hosts[i].AllowAutoStart
									_ = act.SaveConfig(next, SettingsHosts, false)
									return
								}
							}
						})
				})
			}

			// Collapsible Advanced section
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.ButtonBase().Label("Toggle Advanced SSH Options").
					Expanded(f.showAdvanced.Get).
					OnClick(func() { f.showAdvanced.Set(!f.showAdvanced.Get()) }).
					Style(s.Align(s.Center), s.Gap(5), s.Padding(2, 0), s.Cursor(s.CursorPointer)).
					Children(func() {
						ui.Dynamic(func() {
							p := palette()
							vecChevron(f.showAdvanced.Get(), p.TextMuted)
							ui.Text("Advanced").Style(s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
						})
					})
				ui.Show(f.showAdvanced.Get, func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(10, 12), s.Radius(theme.RadiusMd),
						s.BorderWidth(1), s.BorderColor(func() s.Color { return palette().BorderHairline }),
						s.Background(func() s.Color { return palette().BgInset })).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, "Remote Binary Path (optional)") })
							ui.TextInput(f.remoteBin).Placeholder("~/.grove/bin/grove").Label("Remote Binary Path").Disabled(f.busy).
								Style(s.Width(s.Fill), s.Font(theme.FontMono), s.Dynamic(func() s.Attr { return sheetInputStyle(palette()) }))
						})
						ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, "Upload Source Mirror / Local Archive (optional)") })
							ui.TextInput(f.uploadSource).Placeholder("https://mirror.internal/grove or /path/to/grove-linux.tar.gz").Label("Upload Source").Disabled(f.busy).
								Style(s.Width(s.Fill), s.Font(theme.FontMono), s.Dynamic(func() s.Attr { return sheetInputStyle(palette()) }))
							ui.Dynamic(func() {
								if src := strings.TrimSpace(f.uploadSource.Get()); src != "" {
									if err := ssh.ValidateUploadSource(src); err != nil {
										p := palette()
										ui.Text(err.Error()).Style(s.FontSize(p.FontCaption), s.TextColor(p.Danger))
									}
								}
							})
						})
					})
				})
			})
		})
	})

	// Live busy status or error feedback
	ui.Dynamic(func() {
		p := palette()
		m := read().AddComputer
		if m != nil && m.Busy && m.StatusText != "" {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Spinner().Style(s.Width(13), s.Height(13), s.TextColor(p.Accent))
				ui.Text(m.StatusText).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
			})
		}
		errMsg := f.localErr.Get()
		if errMsg == "" && m != nil {
			errMsg = m.Error
		}
		if errMsg != "" {
			settingsErrorStrip(palette, func() string { return errMsg })
		}
	})
}

func (f *addComputerForm) renderPrimaryButton(p theme.Palette) {
	if f.mode.Get() == AddComputerSSH {
		disabled := f.busy() || ssh.ValidateTarget(strings.TrimSpace(f.sshTarget.Get())) != nil ||
			ssh.ValidateUploadSource(strings.TrimSpace(f.uploadSource.Get())) != nil
		label := "Probe Server"
		if f.modal.EditHostID != "" {
			if f.editHostDisabled() {
				label = "Save Changes"
			} else {
				label = "Save & Probe"
			}
		}
		modalActionButton(p, label, BtnPrimary, disabled, f.submitSSH)
	} else if f.modal.EditHostID != "" {
		modalActionButton(p, "Save Changes", BtnPrimary, f.busy(), f.submitPeer)
	} else {
		_, parseErr := remoteruntime.ParseInvite(strings.TrimSpace(f.invite.Get()))
		modalActionButton(p, "Pair & Connect", BtnPrimary, f.busy() || parseErr != nil, f.submitPeer)
	}
}

func addComputerModal(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	initial := ui.Untrack(read).AddComputer
	if initial == nil || !initial.Open {
		return
	}
	modal := *initial
	open := ui.NewSignal(true)
	form := newAddComputerForm(read, modal, act)

	closeDialog := func() {
		open.Set(false)
	}
	ui.Watch(open.Get, func(active, _ bool) {
		if !active {
			safeCall(act.CloseAddComputer)
		}
	})

	title := "Add Computer"
	if modal.EditHostID != "" {
		title = "Edit Computer"
	}
	size := ui.Current().Size()

	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		panel.Label(title).Style(
			s.Width(540), s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(min(620, max(360, size.Get().Height-48))) }),
			modalPanelChrome(palette),
		)
		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(palette, func(p theme.Palette) {
				dialogHeader(p, title, "", toneAccent, vecLink, false, closeDialog)
			})
			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(16, 20), s.Gap(14)).Children(func() {
					form.renderBody(read, palette, act, false)
				})
			})
			ui.Dynamic(func() {
				p := palette()
				actionFooter(p, closeDialog, func() {
					form.renderPrimaryButton(p)
				})
			})
		})
	})
}

func settingsHostDetailPane(read func() *ViewModel, palette settingsPalette, act Actions, pad func() float32, closeSheet func()) {
	initial := ui.Untrack(read).AddComputer
	if initial == nil || !initial.Open {
		return
	}
	modal := *initial
	form := newAddComputerForm(read, modal, act)
	backToList := func() { safeCall(act.CloseAddComputer) }
	isEdit := modal.EditHostID != ""
	detailTitle := "Add computer"
	if isEdit {
		detailTitle = cmp.Or(modal.Name, modal.EditHostID)
	}

	// Breadcrumb header
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.NoShrink(true),
		palette.style(func(p theme.Palette) s.Attr {
			return s.Of(s.Height(max(60, min(p.FontModalTitle*2+30, 72))), s.Padding(0, pad()), s.Background(p.BgSettingsCanvas))
		})).Children(func() {
		ui.ButtonBase().Label("Back to Hosts & Roots").OnClick(backToList).
			Style(s.Align(s.Center), s.Gap(5), s.Padding(5, 8), s.Radius(theme.RadiusMd), s.Cursor(s.CursorPointer), s.NoShrink(true),
				palette.style(func(p theme.Palette) s.Attr {
					return s.Of(s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)))
				})).Children(func() {
			ui.Text("← Hosts & Roots").Style(s.FontWeight(s.Medium), s.SingleLine(true),
				palette.style(func(p theme.Palette) s.Attr {
					return s.Of(s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary))
				}))
		})
		settingsCaption(palette, "/").Style(s.NoShrink(true))
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(detailTitle).Style(s.SingleLine(true), s.Ellipsis("…"), s.FontWeight(s.Semibold),
				palette.style(func(p theme.Palette) s.Attr {
					return s.Of(s.FontSize(min(p.FontModalTitle+2, 18)), s.TextColor(p.TextPrimary))
				}))
			if isEdit {
				ui.Dynamic(func() {
					p := palette()
					modeBadge := "Peer"
					if modal.Mode == AddComputerSSH {
						modeBadge = "SSH"
					}
					Badge(p, modeBadge, p.HostRemote, p.HostRemoteSubtle)
				})
			}
		})
		settingsCloseButton(palette, "Close Settings (Esc)", false, closeSheet).Style(s.Width(28), s.Height(28), s.Radius(theme.RadiusMd))
	})
	settingsHairline(palette)

	// Scrollable detail body
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.AlignSelf(s.Center), s.MaxWidth(func() s.Length { return s.Px(720 + 2*pad()) }),
			s.Padding(20, pad(), 24, pad()), s.Gap(18)).Children(func() {
			if isEdit {
				hostID := modal.EditHostID
				// Live status & quick actions card
				ui.Column().Style(settingsCardStyle(palette), s.Padding(12, 16), s.Gap(10)).Children(func() {
					ui.Dynamic(func() {
						p := palette()
						vm := read()
						var (
							hs      HostSection
							hasLive bool
							hc      config.HostConfig
							hasCfg  bool
						)
						for _, h := range vm.Hosts {
							if h.Meta.ID == hostID {
								hs, hasLive = h, true
								break
							}
						}
						for _, c := range settingsConfig(read).Hosts {
							if c.ID == hostID {
								hc, hasCfg = c, true
								break
							}
						}
						status := app.HostOffline
						osName := ""
						versionBehind := false
						if hasLive {
							status = hs.Status
							osName = hs.Meta.OS
							versionBehind = hs.VersionBehind
						}
						kind := app.HostKindPeer
						if modal.Mode == AddComputerSSH {
							kind = app.HostKindSSH
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
							hostOSIcon(osName, kind)(p.HostRemote)
							ui.Box().Label(string(status)).Style(s.Width(7), s.Height(7), s.Radius(4),
								s.Background(hostStatusColor(p, status)), s.NoShrink(true))
							ui.Column().Style(s.Grow(1), s.MinWidth(140), s.Gap(1)).Children(func() {
								statusText := strings.ToUpper(string(status[:1])) + string(status[1:])
								if hasCfg && !hc.Enabled {
									statusText = "Disabled"
								} else if status == "" {
									statusText = "Offline"
								}
								ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
									ui.Text(statusText).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
									if versionBehind && hs.Meta.Version != "" {
										Badge(p, "v"+strings.TrimPrefix(hs.Meta.Version, "v")+" ↑", p.HealthWarn, p.HealthWarn.Alpha(.14))
									}
								})
								if hasLive && hs.LastError != "" {
									settingsCaption(palette, hs.LastError).Style(s.TextColor(p.Danger), s.SingleLine(true), s.Ellipsis("…"))
								}
							})
							if hasCfg {
								settingsToggleSwitch(palette, "Enable "+cmp.Or(hc.Name, hc.ID),
									func() bool { return hc.Enabled },
									func() bool { return act.ToggleRemoteHostEnabled == nil },
									func() { act.ToggleRemoteHostEnabled(hc.ID, !hc.Enabled) },
								)
							}
							actionButton(palette, "Reconnect", func() ButtonVariant { return BtnSecondary },
								func() bool { return form.busy() || (hasCfg && !hc.Enabled) || act.ReconnectHost == nil },
								func() { act.ReconnectHost(hostID) }).Style(s.Height(28))
							if kind == app.HostKindSSH && versionBehind {
								actionButton(palette, "Upgrade", func() ButtonVariant { return BtnSecondary },
									func() bool { return form.busy() || (hasCfg && !hc.Enabled) || act.UpgradeHost == nil },
									func() { act.UpgradeHost(hostID) }).Style(s.Height(28))
							}
						})
					})
				})
			}

			// Connection & directories card
			sectionLabel := "Connection"
			if isEdit {
				sectionLabel = "Configuration"
			}
			settingsSection(palette, sectionLabel, "", func() {
				ui.Column().Style(settingsCardStyle(palette), s.Padding(16, 18), s.Gap(14)).Children(func() {
					form.renderBody(read, palette, act, true)
				})
			})

			// Per-host visibility (Hidden on this host)
			if isEdit {
				hostID := modal.EditHostID
				settingsSection(palette, "Hidden on this host", "", func() {
					ui.Column().Style(settingsCardStyle(palette), s.Padding(0, 18)).Children(func() {
						ui.Dynamic(func() {
							p := palette()
							entries := app.HiddenEntriesForHost(hostID, settingsConfig(read))
							if len(entries) == 0 {
								ui.Box().Style(s.Padding(12, 0)).Children(func() {
									settingsCaption(palette, "No hidden repositories or directories on this host.")
								})
								return
							}
							for i, entry := range entries {
								if i > 0 {
									settingsHairline(palette)
								}
								item := entry
								kindLabel := "Repository"
								if item.IsDir {
									kindLabel = "Folder"
								}
								ui.Row().Style(s.Width(s.Fill), s.Padding(10, 0), s.Align(s.Center), s.Gap(8)).Children(func() {
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
											ui.Text(cmp.Or(item.Label, item.Value)).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Medium),
												s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
											Badge(p, kindLabel, p.TextSecondary, p.BgControl)
										})
										if item.Value != "" && item.Value != item.Label {
											settingsCaption(palette, item.Value).Style(s.Font(theme.FontMono), s.FontSize(11), s.SingleLine(true), s.Ellipsis("…"))
										}
									})
									actionButton(palette, "Unhide", func() ButtonVariant { return BtnSecondary },
										func() bool { return act.UnhideEntry == nil },
										func() { act.UnhideEntry(item) }).Label("Unhide " + cmp.Or(item.Label, item.Value)).Style(s.Height(26))
								})
							}
						})
					})
				})
			}
		})
	})

	// Detail footer
	settingsHairline(palette)
	ui.Dynamic(func() {
		p := palette()
		ui.Row().Style(s.Width(s.Fill), s.Padding(12, pad()), s.Gap(8), s.NoShrink(true), s.Align(s.Center),
			s.Background(p.BgSettingsCanvas)).Children(func() {
			if isEdit {
				hostID := modal.EditHostID
				actionButton(palette, "Remove", func() ButtonVariant { return BtnDanger },
					func() bool { return form.busy() || act.RemoveRemoteHost == nil },
					func() {
						act.RemoveRemoteHost(hostID)
						backToList()
					}).Label("Remove " + hostID).Style(s.Height(30))
			}
			ui.Spacer()
			modalActionButton(p, "Cancel", BtnGhost, false, backToList)
			form.renderPrimaryButton(p)
		})
	})
}

func sshConsentModal(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	initial := ui.Untrack(read).SSHConsent
	if initial == nil {
		return
	}
	modal := *initial
	open := ui.NewSignal(true)
	remember := ui.NewSignal(false)
	showManual := ui.NewSignal(false)
	settled := false
	ctx := ui.Current()

	respond := func(resp SSHConsentResponse) {
		if settled {
			return
		}
		settled = true
		open.Set(false)
		if act.SubmitSSHConsent != nil {
			act.SubmitSSHConsent(modal.ID, resp)
		}
	}
	cancel := func() {
		respond(SSHConsentResponse{Allowed: false, UpgradeDecision: ssh.UpgradeDecisionCancel})
	}
	ui.Watch(open.Get, func(active, _ bool) {
		if !active && !settled {
			cancel()
		}
	})

	var title, badge string
	tone := toneWarn
	icon := vecHostLinux
	switch modal.Kind {
	case SSHConsentUpload:
		title = "Upload Grove to Linux Server"
		badge = cmp.Or(modal.UploadReq.HostName, modal.UploadReq.SSHTarget)
	case SSHConsentUpgrade:
		title = "Upgrade Remote Grove Server"
		badge = cmp.Or(modal.UpgradeReq.HostName, modal.UpgradeReq.SSHTarget)
	case SSHConsentStart:
		title = "Start Remote Grove Service"
		badge = cmp.Or(modal.StartReq.HostName, modal.StartReq.SSHTarget)
		tone = toneAccent
	}

	size := ui.Current().Size()
	baseWidth := float32(540)
	if modal.Kind == SSHConsentUpgrade {
		baseWidth = 580
	}
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		panel.Label(title).Style(
			s.Width(func() s.Length {
				scale := max(float32(1), palette().FontBodySm/13)
				return s.Px(min(max(320, size.Get().Width-48), baseWidth*scale))
			}), s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(min(540, max(300, size.Get().Height-48))) }),
			modalPanelChrome(palette),
		)
		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			ui.Dynamic(func() {
				p := palette()
				dialogHeader(p, title, badge, tone, icon, false, cancel)
				dialogBody(p, nil, true, func() {
					switch modal.Kind {
					case SSHConsentUpload:
						req := modal.UploadReq
						arch := cmp.Or(req.Arch, "amd64")
						summary := fmt.Sprintf("Linux (%s) · No compatible Grove binary found", arch)
						if req.OldVersion != "" {
							summary = fmt.Sprintf("Linux (%s) · Incompatible version v%s detected", arch, strings.TrimPrefix(req.OldVersion, "v"))
						}
						settingsWarnStrip(palette, summary)
						dialogTargetCard(p, func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
								vecShieldCheck(p.HealthOK)
								ui.Text("SHA-256 checksum verified over HTTPS before atomic upload").Style(s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary))
							})
							ui.Text("Source: "+cmp.Or(req.Source, "GitHub Release HTTPS")).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
							ui.Text("Destination: "+cmp.Or(req.Destination, "~/.grove/bin/grove-v"+strings.TrimPrefix(req.NewVersion, "v"))).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary))
						})
						if req.ManualCommand != "" {
							ui.ButtonBase().Label("Show Manual Command").OnClick(func() {
								showManual.Set(!showManual.Get())
							}).Style(s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer)).Children(func() {
								vecChevron(showManual.Get(), p.TextMuted)
								ui.Text("Manual Install Command").Style(s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
							})
							if showManual.Get() {
								dialogTargetCard(p, func() {
									ui.Text(req.ManualCommand).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary))
									ui.Row().Style(s.Justify(s.End)).Children(func() {
										ActionButton(p, "Copy Command", BtnSecondary, false, func() {
											ctx.WriteClipboard(req.ManualCommand)
											if act.ShowCopied != nil {
												act.ShowCopied("manual install command")
											}
										})
									})
								})
							}
						}

					case SSHConsentUpgrade:
						req := modal.UpgradeReq
						oldVer := "v" + strings.TrimPrefix(req.OldVersion, "v")
						newVer := "v" + strings.TrimPrefix(req.NewVersion, "v")
						modeDesc := "disk binary"
						if req.DaemonRunning {
							if req.BypassSystemdDaemon {
								modeDesc = "running via systemd"
							} else {
								modeDesc = "running via self-managed daemon"
							}
						}
						dialogTargetCard(p, func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
								Badge(p, "Remote: "+oldVer+" ("+modeDesc+")", p.HealthWarn, p.HealthWarn.Alpha(.14)).Style(s.MaxWidth(s.Fill))
								vecRight(p.TextMuted)
								Badge(p, "Local: "+newVer, p.Accent, p.AccentSubtle).Style(s.MaxWidth(s.Fill))
							})
							if req.Destination != "" {
								ui.Text("Destination: "+req.Destination).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
							}
						})
						if req.BypassSystemdDaemon {
							settingsWarnStrip(palette, "This remote daemon is managed by systemd and cannot be restarted in-place. You can connect using an isolated v"+strings.TrimPrefix(req.NewVersion, "v")+" stdio session (bypassing the old daemon) or continue with "+oldVer+".")
						} else {
							dialogNote(p, "Uploading verifies SHA-256 checksum over HTTPS first; old daemon shuts down gracefully only after the new binary passes self-check.")
						}

					case SSHConsentStart:
						req := modal.StartReq
						dialogTargetCard(p, func() {
							ui.Text("Command to execute over SSH:").Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
							ui.Text(cmp.Or(req.Command, "grove remote-serve --stdio")).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary))
							if req.Lifecycle != "" {
								ui.Text(req.Lifecycle).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
							}
						})
						ui.ButtonBase().Label("Remember auto-start for this host").AccessSelected(remember.Get).
							OnClick(func() { remember.Set(!remember.Get()) }).
							Style(s.Align(s.Center), s.Gap(8), s.Padding(4, 0), s.Cursor(s.CursorPointer)).Children(func() {
							checked := remember.Get()
							bg, border := s.Transparent, p.BorderStrong
							if checked {
								bg, border = p.AccentFill, p.AccentFill
							}
							ui.Box().Style(s.Width(15), s.Height(15), s.Radius(4), s.BorderWidth(1),
								s.BorderColor(border), s.Background(bg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
								Children(func() {
									if checked {
										vecCheck(p.TextInverse)
									}
								})
							ui.Text("Remember and allow starting service automatically for this host").Style(
								s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary),
							)
						})
						dialogNote(p, "Binary uploads and version upgrades will still always require explicit confirmation.")
					}
				})

				actionFooter(p, cancel, func() {
					switch modal.Kind {
					case SSHConsentUpload:
						modalActionButton(p, "Upload & Start Service", BtnPrimary, false, func() {
							respond(SSHConsentResponse{Allowed: true})
						})
					case SSHConsentUpgrade:
						oldVer := "v" + strings.TrimPrefix(modal.UpgradeReq.OldVersion, "v")
						newVer := "v" + strings.TrimPrefix(modal.UpgradeReq.NewVersion, "v")
						modalActionButton(p, "Continue with "+oldVer, BtnSecondary, false, func() {
							respond(SSHConsentResponse{Allowed: true, UpgradeDecision: ssh.UpgradeDecisionContinueOld})
						})
						if modal.UpgradeReq.BypassSystemdDaemon {
							modalActionButton(p, "Upload "+newVer+" & Bypass systemd", BtnPrimary, false, func() {
								respond(SSHConsentResponse{Allowed: true, UpgradeDecision: ssh.UpgradeDecisionBypassSystemd})
							})
						} else {
							modalActionButton(p, "Upload "+newVer+" & Restart Service", BtnPrimary, false, func() {
								respond(SSHConsentResponse{Allowed: true, UpgradeDecision: ssh.UpgradeDecisionUpgradeRestart})
							})
						}
					case SSHConsentStart:
						modalActionButton(p, "Allow & Connect", BtnPrimary, false, func() {
							respond(SSHConsentResponse{Allowed: true, Remember: remember.Peek()})
						})
					}
				})
			})
		})
	})
}
