package views

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/remote/netscan"
	"grove/internal/remote/peer"
)

var settingsRemoteSearch = [][]string{
	{"THIS COMPUTER · REMOTE ACCESS", "Allow remote connections mTLS TLS port bind listen", "Local Network Interfaces Tailscale LAN Loopback Rescan", "Manual Bind Address 0.0.0.0", "Pairing Invite Fingerprint Copy Invite", "Paired Devices Revoke"},
	{"REMOTE COMPUTERS", "Add Computer Peer SSH macOS Windows Linux Reconnect Upgrade"},
}

func remoteSettingMatches(query string, group int, terms ...string) bool {
	all := append([]string{"Remote", settingsRemoteSearch[group][0]}, terms...)
	return settingMatches(query, all...)
}

func settingsRemoteSearchCount(query string) int {
	count := 0
	for i, group := range settingsRemoteSearch {
		for _, item := range group[1:] {
			if remoteSettingMatches(query, i, item) {
				count++
			}
		}
	}
	return count
}

func formatCountdown(sec int) string {
	if sec < 0 {
		sec = 0
	}
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

func settingsToggleSwitch(palette settingsPalette, label string, on func() bool, disabled func() bool, toggle func()) ui.Element {
	toggleMotion := &ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Position: true}
	return ui.ButtonBase().Label(label).AccessSelected(on).Disabled(disabled).
		OnClick(toggle).
		Style(s.Width(38), s.Height(22), s.Padding(1), s.Align(s.Center), s.Radius(11), s.BorderWidth(1),
			s.Cursor(s.CursorPointer), ui.Animate(toggleMotion), palette.style(func(p theme.Palette) s.Attr {
				if on() {
					return s.Of(s.Justify(s.End), s.Background(p.AccentFill), s.BorderColor(p.AccentFill),
						s.Hover(s.Background(p.AccentHover), s.BorderColor(p.AccentHover)))
				}
				offBg, offBorder := s.Hex("#D5D9E0"), s.RGBA(15, 23, 42, 0.12)
				if p.Dark {
					offBg, offBorder = s.Hex("#2B303B"), s.RGBA(255, 255, 255, 0.12)
				}
				return s.Of(s.Justify(s.Start), s.Background(offBg), s.BorderColor(offBorder),
					s.Shadow(insetShadowFor(p)), s.Hover(s.BorderColor(p.Accent.Alpha(.55))))
			})).Children(func() {
		ui.Box().Style(s.Width(18), s.Height(18), s.Radius(9),
			s.Background(func() s.Color { return palette().TextInverse }), s.Shadow(cardShadow), ui.Animate(toggleMotion))
	})
}

func settingsWarnStrip(palette settingsPalette, message string) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Align(s.Center), s.Radius(theme.RadiusMd),
		s.BorderWidth(1), palette.style(func(p theme.Palette) s.Attr {
			return s.Of(s.Background(p.BannerWarnBg), s.BorderColor(p.BannerWarnBorder))
		})).Children(func() {
		ui.Dynamic(func() { vecWarnTriangle(palette().HealthWarn) })
		ui.Text(message).Style(s.Grow(1), s.MinWidth(0), palette.style(func(p theme.Palette) s.Attr {
			return s.Of(s.FontSize(p.FontCaption), s.TextColor(p.BannerWarnText))
		}))
	})
}

func settingsRemote(read func() *ViewModel, palette settingsPalette, act Actions, query string) {
	initialCfg := settingsConfig(read)
	initialPort := cmp.Or(initialCfg.RemoteServer.Port, config.DefaultRemoteServerPort)
	portDraft := ui.NewSignal(strconv.Itoa(initialPort))
	manualAddr := ui.NewSignal("")
	manualErr := ui.NewSignal("")
	selectedInviteAddr := ui.NewSignal("")

	lastPort := initialPort
	ui.Watch(func() int {
		cfg := settingsConfig(read)
		return cmp.Or(cfg.RemoteServer.Port, config.DefaultRemoteServerPort)
	}, func(next, _ int) {
		if portDraft.Peek() == strconv.Itoa(lastPort) {
			portDraft.Set(strconv.Itoa(next))
		}
		lastPort = next
	})

	ctx := ui.Current()
	busy := func() bool { return read().RemoteServer.Busy }

	currentPort := func() int {
		if p, err := strconv.Atoi(strings.TrimSpace(portDraft.Peek())); err == nil && p >= 1 && p <= 65535 {
			return p
		}
		return cmp.Or(settingsConfig(read).RemoteServer.Port, config.DefaultRemoteServerPort)
	}

	currentAddrs := func() []string {
		vm := read()
		if len(vm.RemoteServer.ListenAddrs) > 0 {
			return slices.Clone(vm.RemoteServer.ListenAddrs)
		}
		if vm.Config != nil {
			return slices.Clone(vm.Config.RemoteServer.ListenAddrs)
		}
		return nil
	}

	saveServer := func(port int, addrs []string) {
		if act.SaveRemoteServer != nil {
			act.SaveRemoteServer(port, addrs)
		}
	}

	// Section 1: THIS COMPUTER · REMOTE ACCESS
	if remoteSettingMatches(query, 0, settingsRemoteSearch[0][1], settingsRemoteSearch[0][2], settingsRemoteSearch[0][3], settingsRemoteSearch[0][4], settingsRemoteSearch[0][5]) {
		ui.DynamicOn(func() bool {
			rs := read().RemoteServer
			return rs.Supported || rs.Running || len(rs.Interfaces) > 0 || len(rs.TrustedClients) > 0
		}, func(showServer bool) {
			if !showServer {
				return
			}
			settingsGroup(palette, "THIS COMPUTER · REMOTE ACCESS", "",
				// Row 1: Master Toggle + live status pill
				func() {
					settingsRow(palette, "Allow remote connections", func() string {
						return "Other Grove instances on your trusted network can manage repositories under your configured roots using this computer's Git credentials."
					}, func() {
						ui.Dynamic(func() {
							p := palette()
							rs := read().RemoteServer
							if rs.Running {
								label := "Listening"
								if rs.ActiveClientCount > 0 {
									label = fmt.Sprintf("Listening · %d connected", rs.ActiveClientCount)
								}
								Badge(p, label, p.HealthOK, p.HealthOK.Alpha(.12))
							} else {
								Badge(p, "Off", p.TextMuted, p.BgControl)
							}
						})
						settingsToggleSwitch(palette, "Allow remote connections",
							func() bool {
								vm := read()
								return vm.RemoteServer.Running || (vm.Config != nil && vm.Config.RemoteServer.Enabled)
							},
							func() bool { return busy() || act.ToggleRemoteServer == nil },
							func() {
								vm := read()
								on := vm.RemoteServer.Running || (vm.Config != nil && vm.Config.RemoteServer.Enabled)
								act.ToggleRemoteServer(!on)
							},
						)
					})
				},
				// Row 2: Port + Local Network Interfaces + Manual Bind Address
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
						// Port row
						settingsRow(palette, "Listening Port", func() string {
							return "Default TLS 1.3 mTLS port for addresses without an explicit port (default 29418)."
						}, func() {
							ui.TextInput(portDraft).Placeholder("29418").Label("Remote Server Port").Disabled(busy).
								Style(settingsInputStyle(palette, true), s.Width(92), s.NoShrink(true))
							actionButton(palette, "Apply Port", func() ButtonVariant { return BtnSecondary },
								func() bool { return busy() || act.SaveRemoteServer == nil }, func() {
									p, err := strconv.Atoi(strings.TrimSpace(portDraft.Peek()))
									if err != nil || p < 1 || p > 65535 {
										manualErr.Set("Port must be between 1 and 65535.")
										return
									}
									manualErr.Set("")
									saveServer(p, currentAddrs())
								}).Style(s.Height(30))
						})

						// Scanned Local Network Interfaces
						ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
								ui.Text("Local Network Interfaces").Style(s.Grow(1), s.FontWeight(s.Medium), palette.style(func(p theme.Palette) s.Attr {
									return s.Of(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
								}))
								actionButton(palette, "Rescan", func() ButtonVariant { return BtnSecondary },
									func() bool { return busy() || act.RescanRemoteInterfaces == nil },
									func() { act.RescanRemoteInterfaces() }).Style(s.Height(26))
							})
							ui.Dynamic(func() {
								p := palette()
								rs := read().RemoteServer
								addrs := currentAddrs()
								port := currentPort()

								bindByAddr := make(map[string]peer.BindStatus, len(rs.BindStatuses))
								for _, bs := range rs.BindStatuses {
									bindByAddr[bs.Address] = bs
								}

								if len(rs.Interfaces) == 0 {
									settingsCaption(palette, "No local network interfaces scanned yet — click Rescan or add a bind address below.")
									return
								}

								ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
									for _, iface := range rs.Interfaces {
										ifc := iface
										checked := slices.ContainsFunc(addrs, func(a string) bool {
											if a == ifc.IP {
												return true
											}
											hp, _, err := netscan.ParseBindAddress(a, port)
											if err != nil {
												return false
											}
											want, _, _ := netscan.ParseBindAddress(ifc.IP, port)
											return hp == want
										})
										hp, _, _ := netscan.ParseBindAddress(ifc.IP, port)
										bs, hasBind := bindByAddr[hp]

										ui.ButtonBase().Label("Bind " + ifc.IP).AccessSelected(checked).Disabled(busy() || act.SaveRemoteServer == nil).
											OnClick(func() {
												next := currentAddrs()
												if checked {
													next = slices.DeleteFunc(next, func(a string) bool {
														if a == ifc.IP {
															return true
														}
														ahp, _, err := netscan.ParseBindAddress(a, port)
														return err == nil && ahp == hp
													})
												} else {
													next = append(next, ifc.IP)
												}
												saveServer(port, next)
											}).
											Style(
												s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Align(s.Center),
												s.Radius(theme.RadiusMd), s.BorderWidth(1),
												s.BorderColor(p.BorderHairline), s.Background(p.BgCanvas),
												s.Hover(s.Background(p.BgHover)), s.Cursor(s.CursorPointer),
											).Children(func() {
											// Checkbox indicator
											boxBg, boxBorder := s.Transparent, p.BorderStrong
											if checked {
												boxBg, boxBorder = p.AccentFill, p.AccentFill
											}
											ui.Box().Style(s.Width(15), s.Height(15), s.Radius(4), s.BorderWidth(1),
												s.BorderColor(boxBorder), s.Background(boxBg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
												Children(func() {
													if checked {
														vecCheck(p.TextInverse)
													}
												})
											ui.Text(ifc.IP).Style(s.Font(theme.FontMono), s.FontSize(p.FontMono), s.FontWeight(s.Medium),
												s.TextColor(p.TextPrimary), s.NoShrink(true))
											Badge(p, ifc.Label, p.TextSecondary, p.BgControl)
											ui.Spacer()
											if hasBind {
												if bs.Active {
													ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
														ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(p.HealthOK), s.NoShrink(true))
														ui.Text("Active").Style(s.FontSize(p.FontCaption), s.TextColor(p.HealthOK), s.SingleLine(true))
													})
												} else if bs.Error != "" {
													ui.Text(bs.Error).Tooltip(bs.Error).Style(
														s.MaxWidth(220), s.FontSize(p.FontCaption), s.TextColor(p.HealthWarn),
														s.SingleLine(true), s.Ellipsis("…"),
													)
												}
											}
										})
									}
								})
							})
						})

						// Manual Bind Address input + pills + wildcard warning
						ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
							settingsLabel(palette, "Manual Bind Address", func() string {
								return "Add any custom local IP or ip:port override."
							})
							addManual := func() {
								raw := strings.TrimSpace(manualAddr.Peek())
								if raw == "" {
									return
								}
								port := currentPort()
								if _, _, err := netscan.ParseBindAddress(raw, port); err != nil {
									manualErr.Set(err.Error())
									return
								}
								manualErr.Set("")
								next := currentAddrs()
								if !slices.Contains(next, raw) {
									next = append(next, raw)
									saveServer(port, next)
								}
								manualAddr.Set("")
							}
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
								ui.TextInput(manualAddr).Placeholder("192.168.1.5 or 192.168.1.5:29418").
									OnSubmit(addManual).Label("Manual Bind Address").Disabled(busy).
									Style(settingsInputStyle(palette, true), s.Grow(1), s.MinWidth(160))
								actionButton(palette, "+ Add", func() ButtonVariant { return BtnSecondary },
									func() bool { return busy() || strings.TrimSpace(manualAddr.Get()) == "" || act.SaveRemoteServer == nil },
									addManual).Style(s.Height(30))
							})
							// Manual addresses not present in scanned interfaces
							ui.Dynamic(func() {
								p := palette()
								rs := read().RemoteServer
								addrs := currentAddrs()
								port := currentPort()
								scannedSet := make(map[string]bool, len(rs.Interfaces))
								for _, ifc := range rs.Interfaces {
									scannedSet[ifc.IP] = true
								}
								var custom []string
								hasWildcard := false
								if raw := strings.TrimSpace(manualAddr.Get()); raw != "" {
									if _, wc, err := netscan.ParseBindAddress(raw, port); err == nil && wc {
										hasWildcard = true
									}
								}
								for _, a := range addrs {
									if _, wc, err := netscan.ParseBindAddress(a, port); err == nil && wc {
										hasWildcard = true
									}
									if !scannedSet[a] {
										custom = append(custom, a)
									}
								}
								if len(custom) > 0 {
									ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
										for _, addr := range custom {
											a := addr
											ui.Row().Style(s.Padding(3, 6, 3, 8), s.Gap(6), s.Align(s.Center),
												s.Radius(theme.RadiusSm), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
												s.Background(p.BgControl)).Children(func() {
												ui.Text(a).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary))
												settingsCloseButton(palette, "Remove "+a, false, func() {
													next := slices.DeleteFunc(currentAddrs(), func(v string) bool { return v == a })
													saveServer(port, next)
												})
											})
										}
									})
								}
								if hasWildcard {
									settingsWarnStrip(palette, "Binding 0.0.0.0 exposes the TLS port on all interfaces, including public Wi-Fi.")
								}
							})
							ui.Show(func() bool { return manualErr.Get() != "" }, func() {
								settingsErrorStrip(palette, manualErr.Get)
							})
							ui.Show(func() bool { return read().RemoteServer.LastError != "" }, func() {
								settingsErrorStrip(palette, func() string { return read().RemoteServer.LastError })
							})
						})
					})
				},
				// Row 3: mTLS Fingerprint & Pairing Invite
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
						ui.Dynamic(func() {
							p := palette()
							rs := read().RemoteServer
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
								vecShieldCheck(p.HealthOK)
								ui.Text("mTLS Fingerprint").Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary))
								fpDisplay := "Not generated yet"
								if rs.ServerFP != "" {
									fpDisplay = peer.ShortFingerprint(rs.ServerFP)
								}
								ui.Text(fpDisplay).Tooltip(rs.ServerFP).Style(
									s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
									s.Padding(2, 6), s.Radius(theme.RadiusSm), s.Background(p.BgControl),
								)
								ui.Spacer()
								if !rs.Pairing.Active {
									// Pick default invite address from active binds
									var activeBinds []string
									for _, bs := range rs.BindStatuses {
										if bs.Active && bs.Address != "" {
											activeBinds = append(activeBinds, bs.Address)
										}
									}
									chosen := selectedInviteAddr.Get()
									if chosen == "" || !slices.Contains(activeBinds, chosen) {
										if len(activeBinds) > 0 {
											chosen = activeBinds[0]
										}
									}
									if len(activeBinds) > 1 {
										ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
											for _, b := range activeBinds {
												addr := b
												isSel := addr == chosen
												bg, fg := p.BgControl, p.TextSecondary
												if isSel {
													bg, fg = p.AccentSubtle, p.Accent
												}
												ui.ButtonBase().Label("Invite addr "+addr).OnClick(func() {
													selectedInviteAddr.Set(addr)
												}).Style(s.Padding(2, 6), s.Radius(theme.RadiusSm), s.Background(bg), s.Cursor(s.CursorPointer)).
													Children(func() {
														ui.Text(addr).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(fg))
													})
											}
										})
									}
									actionButton(palette, "Generate Pairing Invite", func() ButtonVariant { return BtnPrimary },
										func() bool { return !rs.Running || busy() || act.GeneratePairingInvite == nil },
										func() { act.GeneratePairingInvite(chosen) }).Style(s.Height(30), s.Padding(0, 12))
								}
							})

							if rs.Pairing.Active {
								ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(theme.RadiusMd),
									s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(0.35)), s.Background(p.AccentSubtle)).Children(func() {
									ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
										vecLink(p.Accent)
										ui.Text("Single-use Pairing Invite").Style(s.Grow(1), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
										Badge(p, formatCountdown(rs.PairingRemaining), p.Accent, p.BgCanvas)
									})
									ui.Text(rs.Pairing.InviteURI).Tooltip(rs.Pairing.InviteURI).Style(
										s.Width(s.Fill), s.Padding(7, 9), s.Radius(theme.RadiusSm),
										s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary),
										s.Background(p.BgCanvas), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
										s.SingleLine(true), s.Ellipsis("…"),
									)
									ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
										styledActionButton(palette, func() ButtonVariant { return BtnPrimary }, func() bool { return false }, func() {
											ctx.WriteClipboard(rs.Pairing.InviteURI)
											if act.CopyText != nil {
												act.CopyText(rs.Pairing.InviteURI, "pairing invite")
											} else if act.ShowCopied != nil {
												act.ShowCopied("pairing invite")
											}
										}).Label("Copy Invite").Style(s.Height(28), s.Gap(6), s.Padding(0, 12)).Children(func() {
											vecCopy(p.TextInverse)
											ui.Text("Copy Invite").Style(s.SingleLine(true))
										})
										actionButton(palette, "Cancel", func() ButtonVariant { return BtnGhost },
											func() bool { return act.CancelPairingInvite == nil },
											func() { act.CancelPairingInvite() }).Style(s.Height(28))
									})
								})
							}
						})
					})
				},
				// Row 4: Paired Devices
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						ui.Text("Paired Devices").Style(s.FontWeight(s.Medium), palette.style(func(p theme.Palette) s.Attr {
							return s.Of(s.FontSize(p.FontBody), s.TextColor(p.TextPrimary))
						}))
						ui.Dynamic(func() {
							p := palette()
							rs := read().RemoteServer
							if len(rs.TrustedClients) == 0 {
								settingsCaption(palette, "No paired devices yet. Generate a pairing invite above to pair another computer.")
								return
							}
							activeSet := make(map[string]peer.ActiveClient, len(rs.ActiveClients))
							for _, ac := range rs.ActiveClients {
								activeSet[ac.Fingerprint] = ac
							}
							ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
								for _, tc := range rs.TrustedClients {
									client := tc
									_, online := activeSet[client.Fingerprint]
									ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Align(s.Center),
										s.Radius(theme.RadiusMd), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
										s.Background(p.BgCanvas)).Children(func() {
										dotCol := p.TextMuted
										if online {
											dotCol = p.HealthOK
										}
										ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dotCol), s.NoShrink(true))
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
											ui.Text(cmp.Or(client.Name, "Grove Client")).Style(
												s.FontSize(p.FontBodySm), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary),
												s.SingleLine(true), s.Ellipsis("…"),
											)
											meta := peer.ShortFingerprint(client.Fingerprint)
											if client.LastRemoteIP != "" {
												meta += " · " + client.LastRemoteIP
											}
											if !client.LastSeenAt.IsZero() {
												meta += " · " + formatRelativeTime(client.LastSeenAt)
											}
											ui.Text(meta).Tooltip(client.Fingerprint).Style(
												s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted),
												s.SingleLine(true), s.Ellipsis("…"),
											)
										})
										actionButton(palette, "Revoke", func() ButtonVariant { return BtnDanger },
											func() bool { return act.RevokePairedClient == nil },
											func() { act.RevokePairedClient(client.Fingerprint) }).Label("Revoke " + client.Name).Style(s.Height(26))
									})
								}
							})
						})
					})
				},
			)
		})
	}

	// Section 2: REMOTE COMPUTERS
	if remoteSettingMatches(query, 1, settingsRemoteSearch[1][1]) {
		settingsSection(palette, "REMOTE COMPUTERS", "", func() {
			ui.Column().Style(settingsCardStyle(palette), s.Padding(14, 18), s.Gap(10)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					settingsCaption(palette, "Manage macOS / Windows Grove peers and Linux SSH servers shown in your workspace tree.").Style(s.Grow(1), s.MinWidth(0))
					actionButton(palette, "+ Add Computer", func() ButtonVariant { return BtnPrimary },
						func() bool { return act.OpenAddComputer == nil },
						func() { act.OpenAddComputer(AddComputerPeer) }).Style(s.Height(30), s.Padding(0, 12))
				})
				ui.Dynamic(func() {
					p := palette()
					vm := read()
					cfg := settingsConfig(read)
					if len(cfg.Hosts) == 0 {
						settingsCaption(palette, "No remote computers configured. Click + Add Computer to pair a macOS/Windows peer or connect a Linux SSH server.")
						return
					}
					hostStateByID := make(map[string]HostSection, len(vm.Hosts))
					for _, hs := range vm.Hosts {
						hostStateByID[hs.Meta.ID] = hs
					}
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						for _, hcfg := range cfg.Hosts {
							hc := hcfg
							hs, hasLive := hostStateByID[hc.ID]
							status := app.HostOffline
							osName := ""
							versionBehind := false
							if hasLive {
								status = hs.Status
								osName = hs.Meta.OS
								versionBehind = hs.VersionBehind
							}
							kind := app.HostKind(hc.Kind)
							modeBadge := "Peer"
							addrText := hc.Address
							if kind == app.HostKindSSH {
								modeBadge = "SSH"
								addrText = hc.SSHTarget
							}
							ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Align(s.Center), s.Wrap(true),
								s.Radius(theme.RadiusMd), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
								s.Background(p.BgCanvas)).Children(func() {
								hostOSIcon(osName, kind)(p.TextSecondary)
								ui.Box().Label(string(status)).Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(hostStatusColor(p, status)), s.NoShrink(true))
								ui.Column().Style(s.Grow(1), s.Basis(180), s.MinWidth(130), s.Gap(2)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
										ui.Text(cmp.Or(hc.Name, hc.ID)).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
										Badge(p, modeBadge, p.TextSecondary, p.BgControl)
										if versionBehind && hs.Meta.Version != "" {
											Badge(p, "v"+strings.TrimPrefix(hs.Meta.Version, "v")+" ↑", p.HealthWarn, p.HealthWarn.Alpha(.14))
										}
									})
									ui.Text(addrText).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
								})
								settingsToggleSwitch(palette, "Enable "+cmp.Or(hc.Name, hc.ID),
									func() bool { return hc.Enabled },
									func() bool { return act.ToggleRemoteHostEnabled == nil },
									func() { act.ToggleRemoteHostEnabled(hc.ID, !hc.Enabled) },
								)
								if kind == app.HostKindSSH && versionBehind {
									actionButton(palette, "Upgrade", func() ButtonVariant { return BtnSecondary },
										func() bool { return act.UpgradeHost == nil },
										func() { act.UpgradeHost(hc.ID) }).Label("Upgrade " + hc.ID).Style(s.Height(26))
								}
								actionButton(palette, "Edit", func() ButtonVariant { return BtnSecondary },
									func() bool { return act.OpenEditComputer == nil },
									func() { act.OpenEditComputer(hc.ID) }).Label("Edit " + hc.ID).Style(s.Height(26))
								actionButton(palette, "Remove", func() ButtonVariant { return BtnDanger },
									func() bool { return act.RemoveRemoteHost == nil },
									func() { act.RemoveRemoteHost(hc.ID) }).Label("Remove " + hc.ID).Style(s.Height(26))
							})
						}
					})
				})
			})
		})
	}
}
