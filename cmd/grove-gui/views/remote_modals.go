package views

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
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
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				for i, dir := range items {
					idx, path := i, dir
					ui.Row().Style(s.Width(s.Fill), s.Radius(theme.RadiusMd), s.BorderWidth(1), s.Padding(7, 10), s.Align(s.Center), s.Gap(10),
						palette.style(func(p theme.Palette) s.Attr {
							bg := s.Hex("#F5F7FA")
							if p.Dark {
								bg = s.Hex("#16181E")
							}
							return s.Of(s.Background(bg), s.BorderColor(p.BorderHairline), s.Shadow(insetShadowFor(p)))
						})).Children(func() {
						ui.Box().Style(s.Width(26), s.Height(26), s.NoShrink(true), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
							s.Background(func() s.Color { return palette().AccentSubtle })).Children(func() {
							ui.DynamicOn(func() s.Color { return palette().Accent }, func(color s.Color) { vecRepoFolder(color) })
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

func addComputerModal(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	initial := ui.Untrack(read).AddComputer
	if initial == nil || !initial.Open {
		return
	}
	modal := *initial
	open := ui.NewSignal(true)
	mode := ui.NewSignal(modal.Mode)
	invite := ui.NewSignal(modal.InviteURI)
	displayName := ui.NewSignal(modal.Name)
	sshTarget := ui.NewSignal(modal.SSHTarget)
	rootsList := ui.NewSignalFunc(initialRemoteRoots(modal.Roots, modal.RemoteRoots), slices.Equal)
	rootDraft := ui.NewSignal("")
	remoteBin := ui.NewSignal(modal.RemoteBin)
	uploadSource := ui.NewSignal(modal.UploadSource)
	showAdvanced := ui.NewSignal(modal.RemoteBin != "" || modal.UploadSource != "")
	localErr := ui.NewSignal("")

	ui.OnCleanup(func() {
		invite.Set("")
	})

	closeDialog := func() {
		open.Set(false)
	}
	ui.Watch(open.Get, func(active, _ bool) {
		if !active {
			safeCall(act.CloseAddComputer)
		}
	})

	busy := func() bool {
		m := read().AddComputer
		return m != nil && m.Busy
	}

	submitPeer := func() {
		roots := collectRemoteRoots(rootsList, rootDraft)
		name := strings.TrimSpace(displayName.Peek())
		if modal.EditHostID != "" {
			if err := validateRemoteRoots(roots); err != nil {
				localErr.Set(err.Error())
				return
			}
			localErr.Set("")
			if act.SavePeerHost != nil {
				act.SavePeerHost(modal.EditHostID, name, roots)
			}
			return
		}
		raw := strings.TrimSpace(invite.Peek())
		if _, err := remoteruntime.ParseInvite(raw); err != nil {
			localErr.Set(err.Error())
			return
		}
		if err := validateRemoteRoots(roots); err != nil {
			localErr.Set(err.Error())
			return
		}
		localErr.Set("")
		if act.PairPeerHostWithRoots != nil {
			act.PairPeerHostWithRoots(raw, name, roots)
		} else if act.PairPeerHost != nil {
			act.PairPeerHost(raw, name)
		}
	}

	submitSSH := func() {
		roots := collectRemoteRoots(rootsList, rootDraft)
		if err := validateRemoteRoots(roots); err != nil {
			localErr.Set(err.Error())
			return
		}
		target := strings.TrimSpace(sshTarget.Peek())
		bin := strings.TrimSpace(remoteBin.Peek())
		src := strings.TrimSpace(uploadSource.Peek())
		hc := config.HostConfig{
			ID:           modal.EditHostID,
			Name:         strings.TrimSpace(displayName.Peek()),
			Kind:         config.HostKindSSH,
			Enabled:      true,
			SSHTarget:    target,
			Roots:        roots,
			RemoteBin:    bin,
			UploadSource: src,
		}
		if err := remoteruntime.ValidateSSHHostConfig(hc); err != nil {
			localErr.Set(err.Error())
			return
		}
		localErr.Set("")
		if act.ProbeSSHHost != nil {
			act.ProbeSSHHost(hc)
		}
	}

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
					if modal.EditHostID == "" {
						segmentedControl(palette, []string{"Grove Peer (macOS / Windows)", "Linux Server (SSH)"}, func() int {
							if mode.Get() == AddComputerSSH {
								return 1
							}
							return 0
						}, true, func(i int) {
							localErr.Set("")
							if i == 1 {
								mode.Set(AddComputerSSH)
							} else {
								mode.Set(AddComputerPeer)
							}
						})
					}

					ui.DynamicOn(mode.Get, func(activeMode AddComputerMode) {
						if activeMode == AddComputerPeer {
							// Tab 1: Grove Peer (macOS / Windows)
							ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
								if modal.EditHostID != "" {
									ui.DynamicOn(palette, func(p theme.Palette) {
										dialogTargetCard(p, func() {
											ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
												ui.Text("Peer Address").Style(s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.TextColor(p.TextMuted))
												ui.Spacer()
												Badge(p, cmp.Or(modal.Address, modal.EditHostID), p.TextPrimary, p.BgControl)
											})
										})
									})
								} else {
									ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
										ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, "Pairing Invite") })
										ui.TextInput(invite).
											Placeholder("Paste grove-pair://… invite string from the other computer").
											OnSubmit(submitPeer).
											Label("Pairing Invite").Disabled(busy).
											AutoFocus().
											Style(s.Width(s.Fill), s.Font(theme.FontMono), s.Dynamic(func() s.Attr {
												return sheetInputStyle(palette())
											}))
									})

									// Live parsed invite preview
									ui.Dynamic(func() {
										p := palette()
										raw := strings.TrimSpace(invite.Get())
										if raw == "" {
											return
										}
										parsed, err := remoteruntime.ParseInvite(raw)
										if err != nil {
											ui.Text(err.Error()).Style(s.FontSize(p.FontCaption), s.TextColor(p.Danger))
											return
										}
										dialogTargetCard(p, func() {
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
									if modal.EditHostID != "" {
										nameLabel = "Display Name"
									}
									ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, nameLabel) })
									nameInput := ui.TextInput(displayName).
										Placeholder("e.g. Windows Workstation").
										OnSubmit(submitPeer).
										Label("Display Name").Disabled(busy).
										Style(s.Width(s.Fill), s.Dynamic(func() s.Attr { return sheetInputStyle(palette()) }))
									if modal.EditHostID != "" {
										nameInput.AutoFocus()
									}
								})

								remoteRootsEditor(palette, rootsList, rootDraft, localErr, busy, peerRootsCaption)
							})
							return
						}

						// Tab 2: Linux Server (SSH)
						ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
								ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, "Display Name") })
								ui.TextInput(displayName).
									Placeholder("Linux Build Server").
									Label("SSH Display Name").Disabled(busy).
									Style(s.Width(s.Fill), s.Dynamic(func() s.Attr { return sheetInputStyle(palette()) }))
							})

							ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
								ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, "SSH Target") })
								ui.TextInput(sshTarget).
									Placeholder("dev@build-01 or ~/.ssh/config alias").
									OnSubmit(submitSSH).
									Label("SSH Target").Disabled(busy).
									Style(s.Width(s.Fill), s.Font(theme.FontMono), s.Dynamic(func() s.Attr { return sheetInputStyle(palette()) }))
								ui.Dynamic(func() {
									raw := strings.TrimSpace(sshTarget.Get())
									if raw == "" {
										return
									}
									if err := ssh.ValidateTarget(raw); err != nil {
										p := palette()
										ui.Text(err.Error()).Style(s.FontSize(p.FontCaption), s.TextColor(p.Danger))
									}
								})
							})

							remoteRootsEditor(palette, rootsList, rootDraft, localErr, busy, sshRootsCaption)

							// Collapsible Advanced section
							ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
								ui.ButtonBase().Label("Toggle Advanced SSH Options").
									Expanded(showAdvanced.Get).
									OnClick(func() { showAdvanced.Set(!showAdvanced.Get()) }).
									Style(s.Align(s.Center), s.Gap(5), s.Padding(2, 0), s.Cursor(s.CursorPointer)).
									Children(func() {
										ui.Dynamic(func() {
											p := palette()
											vecChevron(showAdvanced.Get(), p.TextMuted)
											ui.Text("Advanced").Style(s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
										})
									})
								ui.Show(showAdvanced.Get, func() {
									ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(8, 10), s.Radius(theme.RadiusMd),
										s.BorderWidth(1), s.BorderColor(func() s.Color { return palette().BorderHairline }),
										s.Background(func() s.Color { return palette().BgPane })).Children(func() {
										ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
											ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, "Remote Binary Path (optional)") })
											ui.TextInput(remoteBin).Placeholder("~/.grove/bin/grove").Label("Remote Binary Path").Disabled(busy).
												Style(s.Width(s.Fill), s.Font(theme.FontMono), s.Dynamic(func() s.Attr { return sheetInputStyle(palette()) }))
										})
										ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
											ui.DynamicOn(palette, func(p theme.Palette) { sheetFieldLabel(p, "Upload Source Mirror / Local Archive (optional)") })
											ui.TextInput(uploadSource).Placeholder("https://mirror.internal/grove or /path/to/grove-linux.tar.gz").Label("Upload Source").Disabled(busy).
												Style(s.Width(s.Fill), s.Font(theme.FontMono), s.Dynamic(func() s.Attr { return sheetInputStyle(palette()) }))
											ui.Dynamic(func() {
												if src := strings.TrimSpace(uploadSource.Get()); src != "" {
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
						errMsg := localErr.Get()
						if errMsg == "" && m != nil {
							errMsg = m.Error
						}
						if errMsg != "" {
							settingsErrorStrip(palette, func() string { return errMsg })
						}
					})
				})
			})
			ui.Dynamic(func() {
				p := palette()
				isSSH := mode.Get() == AddComputerSSH
				actionFooter(p, closeDialog, func() {
					if isSSH {
						disabled := busy() || ssh.ValidateTarget(strings.TrimSpace(sshTarget.Get())) != nil ||
							ssh.ValidateUploadSource(strings.TrimSpace(uploadSource.Get())) != nil
						label := "Probe Server"
						if modal.EditHostID != "" {
							label = "Save & Probe"
						}
						modalActionButton(p, label, BtnPrimary, disabled, submitSSH)
					} else if modal.EditHostID != "" {
						modalActionButton(p, "Save Changes", BtnPrimary, busy(), submitPeer)
					} else {
						_, parseErr := remoteruntime.ParseInvite(strings.TrimSpace(invite.Get()))
						modalActionButton(p, "Pair & Connect", BtnPrimary, busy() || parseErr != nil, submitPeer)
					}
				})
			})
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
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		panel.Label(title).Style(
			s.Width(520), s.MaxWidth(s.Fill),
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
								ui.Text("Ed25519 signature verified before atomic upload").Style(s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary))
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
								Badge(p, "Remote: "+oldVer+" ("+modeDesc+")", p.HealthWarn, p.HealthWarn.Alpha(.14))
								vecRight(p.TextMuted)
								Badge(p, "Local: "+newVer, p.Accent, p.AccentSubtle)
							})
							if req.Destination != "" {
								ui.Text("Destination: "+req.Destination).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
							}
						})
						if req.BypassSystemdDaemon {
							settingsWarnStrip(palette, "This remote daemon is managed by systemd and cannot be restarted in-place. You can connect using an isolated v"+strings.TrimPrefix(req.NewVersion, "v")+" stdio session (bypassing the old daemon) or continue with "+oldVer+".")
						} else {
							dialogNote(p, "Uploading verifies Ed25519 signature first; old daemon shuts down gracefully only after the new binary passes self-check.")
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
