package views

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/config"
	"grove/internal/remote/netscan"
	"grove/internal/remote/peer"
	remoteruntime "grove/internal/remote/runtime"
)

var settingsRemoteSearch = [][]string{
	{"This computer", "Workspace folders roots directories scan repositories choose"},
	{"Share this computer", "Allow remote connections mTLS TLS port bind listen relay SSH hosts mobile", "Local Network Interfaces Tailscale LAN Loopback Rescan", "Manual Bind Address 0.0.0.0", "Pairing Invite QR Fingerprint Copy Invite", "Paired Devices Revoke"},
	{"Remote computers", "Add Computer Peer SSH macOS Windows Linux Reconnect Upgrade"},
}

func remoteSettingMatches(query string, group int, terms ...string) bool {
	all := append([]string{"Hosts & Roots", "Workspace", "Remote", settingsRemoteSearch[group][0]}, terms...)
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
				return s.Of(s.Justify(s.Start), s.Background(p.BgControl), s.BorderColor(p.BorderStrong),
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

func settingsDisclosureRow(palette settingsPalette, label, summary string, expanded func() bool, toggle func()) {
	ui.ButtonBase().Label(label).Expanded(expanded).OnClick(toggle).
		Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(8), s.Align(s.Center), s.Cursor(s.CursorPointer),
			palette.style(func(p theme.Palette) s.Attr {
				return s.Hover(s.Background(p.BgHover))
			})).Children(func() {
		ui.Dynamic(func() { vecChevron(expanded(), palette().TextMuted) })
		ui.Text(label).Style(s.Grow(1), s.MinWidth(0), s.FontWeight(s.Medium),
			palette.style(func(p theme.Palette) s.Attr {
				return s.Of(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
			}))
		if summary != "" {
			settingsCaption(palette, summary).Style(s.NoShrink(true), s.SingleLine(true))
		}
	})
}

func settingsRemote(read func() *ViewModel, palette settingsPalette, act Actions, d *settingsDrafts, query string) {
	initialCfg := settingsConfig(read)
	initialPort := cmp.Or(initialCfg.RemoteServer.Port, config.DefaultRemoteServerPort)
	portDraft := ui.NewSignal(strconv.Itoa(initialPort))
	manualAddr := ui.NewSignal("")
	manualErr := ui.NewSignal("")
	selectedInviteAddr := ui.NewSignal("")
	newRootPath := ui.NewSignal("")
	rootsErr := ui.NewSignal("")

	showNetwork := ui.NewSignal(false)
	showPaired := ui.NewSignal(false)
	showVisibility := ui.NewSignal(false)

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
	rootsBusy := func() bool { return read().SettingsSaving }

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

	saveLocalRoots := func(nextRoots []string) {
		curCfg := settingsConfig(read)
		if len(nextRoots) == 0 && len(curCfg.Hosts) == 0 {
			rootsErr.Set("Add at least one workspace root or remote computer before removing the last folder.")
			return
		}
		rootsErr.Set("")
		if act.SaveConfig == nil || rootsBusy() {
			return
		}
		next := curCfg.Clone()
		next.Roots = slices.Clone(nextRoots)
		if err := act.SaveConfig(next, SettingsHosts, true); err != nil {
			rootsErr.Set(err.Error())
		}
	}

	addLocalRoots := func(paths []string) {
		cur := slices.Clone(settingsConfig(read).Roots)
		seen := make(map[string]bool, len(cur)+len(paths))
		for _, path := range cur {
			seen[workspacePathKey(path)] = true
		}
		changed := false
		for _, raw := range paths {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			key := workspacePathKey(raw)
			if !seen[key] {
				cur = append(cur, settingsDisplayPath(key))
				seen[key] = true
				changed = true
			}
		}
		if changed {
			saveLocalRoots(cur)
		}
	}

	activePick := true
	ui.OnCleanup(func() { activePick = false })
	pickFolders := func() {
		if act.PickWorkspaceFolders == nil || rootsBusy() {
			return
		}
		act.PickWorkspaceFolders(func(paths []string) {
			if activePick && !rootsBusy() {
				addLocalRoots(paths)
			}
		})
	}

	qTrim := strings.TrimSpace(query)
	matchRoots := remoteSettingMatches(query, 0, settingsRemoteSearch[0][1])
	matchSharing := remoteSettingMatches(query, 1, settingsRemoteSearch[1][1], settingsRemoteSearch[1][2], settingsRemoteSearch[1][3], settingsRemoteSearch[1][4], settingsRemoteSearch[1][5])
	matchNetworkQuery := qTrim != "" && remoteSettingMatches(query, 1, settingsRemoteSearch[1][1], settingsRemoteSearch[1][2], settingsRemoteSearch[1][3]) &&
		!settingMatches(query, "Share this computer")
	matchPairedQuery := qTrim != "" && remoteSettingMatches(query, 1, settingsRemoteSearch[1][5]) &&
		!settingMatches(query, "Share this computer")

	var visibilityFields []settingField
	for _, group := range settingsFieldGroups[SettingsHosts] {
		for _, field := range group.fields {
			if settingsFieldMatches(query, SettingsHosts, group.title, field) {
				visibilityFields = append(visibilityFields, field)
			}
		}
	}
	matchVisibility := len(visibilityFields) > 0 || settingMatches(query, "Hidden items & group order unhide visibility")

	// Section 1: This computer
	if matchRoots || matchSharing || matchVisibility {
		settingsSection(palette, "This computer", "", func() {
			ui.Column().Style(settingsCardStyle(palette), s.Padding(0, 18)).Children(func() {
				renderedAny := false
				addDivider := func() {
					if renderedAny {
						settingsHairline(palette)
					}
					renderedAny = true
				}

				// 1A. Local workspace roots (flush hairline rows)
				if matchRoots {
					addDivider()
					ui.Column().Style(s.Width(s.Fill), s.Padding(14, 0), s.Gap(10)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text("Workspace folders").Style(s.FontWeight(s.Medium), palette.style(func(p theme.Palette) s.Attr {
									return s.Of(s.FontSize(p.FontBody), s.TextColor(p.TextPrimary))
								}))
								settingsCaption(palette, "Directories scanned recursively for Git repositories and worktrees.")
							})
							ui.Dynamic(func() {
								vm := read()
								if vm.SettingsSaving || vm.Scanning {
									p := palette()
									Badge(p, "Rescanning…", p.Modified, p.Modified.Alpha(.12))
								}
							})
						})

						ui.Dynamic(func() {
							roots := settingsConfig(read).Roots
							if len(roots) == 0 {
								settingsCaption(palette, "No workspace folders configured — choose a folder below.").Style(
									s.Padding(9, 10), s.Radius(theme.RadiusMd),
									s.Background(func() s.Color { return palette().BgInset }))
								return
							}
							ui.Column().Style(s.Width(s.Fill)).Children(func() {
								for i, root := range roots {
									if i > 0 {
										settingsHairline(palette)
									}
									idx, path := i, root
									ui.Row().Style(s.Width(s.Fill), s.Padding(8, 2), s.Align(s.Center), s.Gap(10),
										s.Radius(theme.RadiusSm), palette.style(func(p theme.Palette) s.Attr {
											return s.Hover(s.Background(p.BgHover))
										})).Children(func() {
										workspaceFolderTile(palette, 26)
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
											ui.Text(filepath.Base(workspacePathKey(path))).Style(s.FontWeight(s.Semibold), s.SingleLine(true), s.Ellipsis("…"),
												s.FontSize(func() float32 { return palette().FontBodySm }), s.TextColor(func() s.Color { return palette().TextPrimary }))
											settingsCaption(palette, settingsDisplayPath(path)).Tooltip(path).
												Style(s.Font(theme.FontMono), s.FontSize(11), s.SingleLine(true), s.Ellipsis("…"))
										})
										settingsCloseButton(palette, "Remove root", true, func() {
											curCfg := settingsConfig(read)
											if len(curCfg.Roots) <= 1 && len(curCfg.Hosts) == 0 {
												rootsErr.Set("Add at least one workspace root or remote computer before removing the last folder.")
												return
											}
											saveLocalRoots(slices.Delete(slices.Clone(curCfg.Roots), idx, idx+1))
										}).Disabled(rootsBusy).Style(s.Width(24), s.Height(24))
									})
								}
							})
						})

						addManualRoot := func() {
							if rootsBusy() {
								return
							}
							raw := strings.TrimSpace(newRootPath.Peek())
							if raw == "" {
								return
							}
							newRootPath.Set("")
							addLocalRoots([]string{raw})
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
							workspacePickerButton(palette, "Choose Folder…", BtnSecondary,
								func() bool { return rootsBusy() || act.PickWorkspaceFolders == nil }, pickFolders)
							ui.Row().Style(s.Grow(1), s.Basis(180), s.MinWidth(180), s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.TextInput(newRootPath).Placeholder("Or type a path (e.g. ~/Projects)…").
									OnSubmit(addManualRoot).Label("Add workspace root").Disabled(rootsBusy).
									Style(s.Grow(1), s.MinWidth(0), settingsInputStyle(palette, true))
								actionButton(palette, "Add", func() ButtonVariant { return BtnSecondary },
									func() bool { return strings.TrimSpace(newRootPath.Get()) == "" || rootsBusy() }, addManualRoot).
									Style(s.Height(func() s.Length { return s.Px(settingsControlHeight(palette())) }))
							})
						})
						ui.Show(func() bool { return rootsErr.Get() != "" }, func() {
							settingsErrorStrip(palette, rootsErr.Get)
						})
					})
				}

				// 1B. Share this computer (Peer mTLS) — collapsed to 1 compact row when OFF!
				if matchSharing {
					ui.DynamicOn(func() bool {
						rs := read().RemoteServer
						return rs.Supported || rs.Running || len(rs.Interfaces) > 0 || len(rs.TrustedClients) > 0
					}, func(showServer bool) {
						if !showServer {
							return
						}
						addDivider()
						sharingOn := func() bool {
							vm := read()
							return vm.RemoteServer.Running || (vm.Config != nil && vm.Config.RemoteServer.Enabled)
						}
						ui.Column().Style(s.Width(s.Fill), s.Padding(13, 0), s.Gap(10)).Children(func() {
							settingsRow(palette, "Share this computer", func() string {
								return "Allow paired Grove peers on your trusted network to access repositories under your local roots."
							}, func() {
								ui.Dynamic(func() {
									p := palette()
									rs := read().RemoteServer
									if rs.Running {
										Badge(p, "Listening", p.HealthOK, p.HealthOK.Alpha(.12))
										if rs.ActiveClientCount > 0 {
											Badge(p, fmt.Sprintf("%d active", rs.ActiveClientCount), p.Accent, p.AccentSubtle)
										}
									} else if sharingOn() {
										Badge(p, "Starting…", p.Modified, p.Modified.Alpha(.12))
									} else {
										Badge(p, "Off", p.TextMuted, p.BgControl)
									}
								})
								settingsToggleSwitch(palette, "Allow remote connections",
									sharingOn,
									func() bool { return busy() || act.ToggleRemoteServer == nil },
									func() { act.ToggleRemoteServer(!sharingOn()) },
								)
							})

							// Expanded active summary + progressive disclosures ONLY when sharing is ON
							ui.Show(sharingOn, func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
									// One decoded image per active invitation. The timer also hides
									// the secret between the final countdown tick and the next poll.
									var qr pairingImage
									expired := ui.NewSignal(time.Time{})
									ui.OnCleanup(qr.clear)
									ui.Dynamic(func() {
										p := palette()
										rs := read().RemoteServer
										if rs.Pairing.ExpiresAt == expired.Get() || !time.Now().Before(rs.Pairing.ExpiresAt) {
											rs.Pairing = peer.PairingWindowState{}
										}
										qr.update(rs.Pairing, time.Now(), ctx.After, expired.Set)
										var activeBinds []string
										for _, bs := range rs.BindStatuses {
											if bs.Active && bs.Address != "" {
												activeBinds = append(activeBinds, bs.Address)
											}
										}
										summaryText := fmt.Sprintf("Port %d", currentPort())
										if len(activeBinds) > 0 {
											summaryText = activeBinds[0]
											if len(activeBinds) > 1 {
												summaryText += fmt.Sprintf(" +%d", len(activeBinds)-1)
											}
										}
										ui.Row().Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(8), s.Align(s.Center), s.Wrap(true),
											s.Radius(theme.RadiusMd), s.BorderWidth(1), s.BorderColor(p.BorderHairline), s.Background(p.BgInset)).Children(func() {
											vecShieldCheck(p.HealthOK)
											ui.Text(summaryText).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary))
											if rs.ServerFP != "" {
												ui.Text(peer.ShortFingerprint(rs.ServerFP)).Tooltip(rs.ServerFP).Style(
													s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
													s.Padding(2, 6), s.Radius(theme.RadiusSm), s.Background(p.BgControl),
												)
											}
											ui.Spacer()
											if !rs.Pairing.Active {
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
													func() { act.GeneratePairingInvite(chosen) }).Style(s.Height(28), s.Padding(0, 11))
											}
										})

										if rs.Pairing.Active && time.Now().Before(rs.Pairing.ExpiresAt) {
											ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(theme.RadiusMd),
												s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(0.35)), s.Background(p.AccentSubtle)).Children(func() {
												ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
													vecLink(p.Accent)
													ui.Text("Single-use Pairing Invite").Style(s.Grow(1), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
													Badge(p, formatCountdown(rs.PairingRemaining), p.Accent, p.BgCard)
												})
												if qr.source != nil {
													staticImage(qr.source).Label("Scan to pair Grove Mobile").Style(s.Width(212), s.Height(212), s.NoShrink(true))
												}
												ui.Text(rs.Pairing.InviteURI).Tooltip(rs.Pairing.InviteURI).Style(
													s.Width(s.Fill), s.Padding(7, 9), s.Radius(theme.RadiusSm),
													s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary),
													s.Background(p.BgCard), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
													s.SingleLine(true), s.Ellipsis("…"),
												)
												ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
													styledActionButton(palette, func() ButtonVariant { return BtnPrimary }, func() bool { return false }, func() {
														if !time.Now().Before(rs.Pairing.ExpiresAt) || qr.window != rs.Pairing {
															return
														}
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
														func() { qr.clear(); expired.Set(rs.Pairing.ExpiresAt); act.CancelPairingInvite() }).Style(s.Height(28))
												})
											})
										}

										// Security warning for wildcard bind is always visible when active
										hasWildcard := false
										port := currentPort()
										for _, a := range currentAddrs() {
											if _, wc, err := netscan.ParseBindAddress(a, port); err == nil && wc {
												hasWildcard = true
												break
											}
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

									// Single-hop SSH relay opt-in for paired mobile devices
									relayOn := func() bool {
										vm := read()
										if vm.Config != nil {
											return vm.Config.RemoteServer.RelaySSHHosts
										}
										return vm.RemoteServer.RelaySSHHosts
									}
									settingsHairline(palette)
									settingsRow(palette, "Relay connected SSH hosts", func() string {
										return "Let paired devices access Linux SSH hosts connected from this computer (single-hop)."
									}, func() {
										settingsToggleSwitch(palette, "Relay connected SSH hosts",
											relayOn,
											func() bool { return busy() || act.TogglePeerRelay == nil },
											func() { act.TogglePeerRelay(!relayOn()) },
										)
									})

									// Collapsible: Network & port
									networkOpen := func() bool { return showNetwork.Get() || matchNetworkQuery }
									ui.Column().Style(s.Width(s.Fill)).Children(func() {
										settingsHairline(palette)
										ui.Dynamic(func() {
											rs := read().RemoteServer
											summary := fmt.Sprintf("Port %d · %d interfaces", currentPort(), len(rs.Interfaces))
											settingsDisclosureRow(palette, "Network & port", summary, networkOpen, func() {
												showNetwork.Set(!showNetwork.Get())
											})
										})
										ui.Show(networkOpen, func() {
											ui.Column().Style(s.Width(s.Fill), s.Padding(6, 0, 10, 0), s.Gap(12)).Children(func() {
												// Listening Port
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

												// Local Network Interfaces (flush hairline rows)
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

														ui.Column().Style(s.Width(s.Fill)).Children(func() {
															for i, iface := range rs.Interfaces {
																if i > 0 {
																	settingsHairline(palette)
																}
																ifc := iface
																checked := slices.ContainsFunc(addrs, func(a string) bool {
																	return remoteruntime.ListenAddrMatchesIP(a, ifc.IP, port)
																})
																hp, _, _ := netscan.ParseBindAddress(ifc.IP, port)
																bs, hasBind := bindByAddr[hp]

																ui.ButtonBase().Label("Bind " + ifc.IP).AccessSelected(checked).Disabled(busy() || act.SaveRemoteServer == nil).
																	OnClick(func() {
																		next := currentAddrs()
																		if checked {
																			next = slices.DeleteFunc(next, func(a string) bool {
																				return remoteruntime.ListenAddrMatchesIP(a, ifc.IP, port)
																			})
																		} else {
																			next = append(next, ifc.IP)
																		}
																		saveServer(port, next)
																	}).
																	Style(
																		s.Width(s.Fill), s.Padding(8, 4), s.Gap(8), s.Align(s.Center),
																		s.Radius(theme.RadiusSm), s.Hover(s.Background(p.BgHover)), s.Cursor(s.CursorPointer),
																	).Children(func() {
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

												// Manual Bind Address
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
														draftWildcard := false
														if raw := strings.TrimSpace(manualAddr.Get()); raw != "" {
															if _, wc, err := netscan.ParseBindAddress(raw, port); err == nil && wc {
																draftWildcard = true
															}
														}
														for _, a := range addrs {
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
														if draftWildcard {
															settingsWarnStrip(palette, "Binding 0.0.0.0 exposes the TLS port on all interfaces, including public Wi-Fi.")
														}
													})
												})
											})
										})
									})

									// Collapsible: Paired devices
									pairedOpen := func() bool { return showPaired.Get() || matchPairedQuery }
									ui.Column().Style(s.Width(s.Fill)).Children(func() {
										settingsHairline(palette)
										ui.Dynamic(func() {
											count := len(read().RemoteServer.TrustedClients)
											summary := "None"
											if count > 0 {
												summary = fmt.Sprintf("%d paired", count)
											}
											settingsDisclosureRow(palette, "Paired devices", summary, pairedOpen, func() {
												showPaired.Set(!showPaired.Get())
											})
										})
										ui.Show(pairedOpen, func() {
											ui.Dynamic(func() {
												p := palette()
												rs := read().RemoteServer
												if len(rs.TrustedClients) == 0 {
													ui.Box().Style(s.Padding(4, 0, 8, 0)).Children(func() {
														settingsCaption(palette, "No paired devices yet. Generate a pairing invite above to pair another computer.")
													})
													return
												}
												activeSet := make(map[string]peer.ActiveClient, len(rs.ActiveClients))
												for _, ac := range rs.ActiveClients {
													activeSet[ac.Fingerprint] = ac
												}
												ui.Column().Style(s.Width(s.Fill), s.Padding(2, 0, 6, 0)).Children(func() {
													for i, tc := range rs.TrustedClients {
														if i > 0 {
															settingsHairline(palette)
														}
														client := tc
														_, online := activeSet[client.Fingerprint]
														ui.Row().Style(s.Width(s.Fill), s.Padding(8, 2), s.Gap(8), s.Align(s.Center),
															s.Radius(theme.RadiusSm), s.Hover(s.Background(p.BgHover))).Children(func() {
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
																	meta += "  " + client.LastRemoteIP
																}
																if !client.LastSeenAt.IsZero() {
																	meta += "  " + formatRelativeTime(client.LastSeenAt)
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
									})
								})
							})
						})
					})
				}

				// 1C. Collapsible Hidden items & group order (local visibility)
				if matchVisibility {
					addDivider()
					visQueryMatch := qTrim != "" && (len(visibilityFields) > 0 || settingMatches(query, "hidden unhide group order"))
					visOpen := func() bool { return showVisibility.Get() || visQueryMatch || d.dirty(settingsConfig(read), SettingsHosts) }
					ui.Column().Style(s.Width(s.Fill), s.Padding(3, 0)).Children(func() {
						ui.Dynamic(func() {
							cfg := settingsConfig(read)
							hiddenCount := len(cfg.Groups.HiddenRepos) + len(cfg.Groups.HiddenDirs)
							summary := ""
							if hiddenCount > 0 {
								summary = fmt.Sprintf("%d hidden", hiddenCount)
							}
							settingsDisclosureRow(palette, "Hidden items & group order", summary, visOpen, func() {
								showVisibility.Set(!showVisibility.Get())
							})
						})
						ui.Show(visOpen, func() {
							ui.Column().Style(s.Width(s.Fill), s.Padding(6, 0, 12, 0), s.Gap(12)).Children(func() {
								// Visual local hidden entries with quick Unhide
								ui.Dynamic(func() {
									p := palette()
									var localHidden []app.HiddenEntry
									for _, e := range read().HiddenEntries {
										if e.HostID == "" || e.HostID == app.LocalHostID {
											localHidden = append(localHidden, e)
										}
									}
									if len(localHidden) == 0 {
										return
									}
									ui.Column().Style(s.Width(s.Fill), s.Radius(theme.RadiusMd), s.BorderWidth(1),
										s.BorderColor(p.BorderHairline), s.Background(p.BgInset)).Children(func() {
										for i, e := range localHidden {
											if i > 0 {
												settingsHairline(palette)
											}
											entry := e
											kindLabel := "Repository"
											if entry.IsDir {
												kindLabel = "Folder"
											}
											ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Align(s.Center), s.Gap(8)).Children(func() {
												ui.Text(cmp.Or(entry.Label, entry.Value)).Style(s.Grow(1), s.MinWidth(0),
													s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
												Badge(p, kindLabel, p.TextSecondary, p.BgControl)
												actionButton(palette, "Unhide", func() ButtonVariant { return BtnSecondary },
													func() bool { return act.UnhideEntry == nil },
													func() { act.UnhideEntry(entry) }).Label("Unhide " + cmp.Or(entry.Label, entry.Value)).Style(s.Height(24))
											})
										}
									})
								})
								for _, field := range visibilityFields {
									f := field
									settingsFieldRow(palette, f, d.values[f.label], rootsBusy)
								}
							})
						})
					})
				}
			})
		})
	}

	// Section 2: Remote computers
	if remoteSettingMatches(query, 2, settingsRemoteSearch[2][1]) {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
				settingsSectionTitle(palette, "Remote computers")
				ui.Spacer()
				actionButton(palette, "+ Add Computer", func() ButtonVariant { return BtnPrimary },
					func() bool { return act.OpenAddComputer == nil },
					func() { act.OpenAddComputer(AddComputerPeer) }).Style(s.Height(28), s.Padding(0, 11))
			})
			ui.Column().Style(settingsCardStyle(palette), s.Padding(0, 18)).Children(func() {
				ui.Dynamic(func() {
					p := palette()
					vm := read()
					cfg := settingsConfig(read)
					if len(cfg.Hosts) == 0 {
						ui.Box().Style(s.Padding(14, 0)).Children(func() {
							settingsCaption(palette, "No remote computers configured. Click + Add Computer to pair a macOS/Windows peer or connect a Linux SSH server.")
						})
						return
					}
					hostStateByID := make(map[string]HostSection, len(vm.Hosts))
					for _, hs := range vm.Hosts {
						hostStateByID[hs.Meta.ID] = hs
					}
					ui.Column().Style(s.Width(s.Fill)).Children(func() {
						for i, hcfg := range cfg.Hosts {
							if i > 0 {
								settingsHairline(palette)
							}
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
							rootsSummary := "All shared roots"
							if kind == app.HostKindSSH {
								modeBadge = "SSH"
								addrText = hc.SSHTarget
								rootsSummary = "Server defaults"
							}
							if len(hc.Roots) == 1 {
								rootsSummary = "1 root"
							} else if len(hc.Roots) > 1 {
								rootsSummary = fmt.Sprintf("%d roots", len(hc.Roots))
							}
							openDetail := func() {
								if act.OpenEditComputer != nil {
									act.OpenEditComputer(hc.ID)
								}
							}
							ui.Row().Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(8), s.Align(s.Center)).Children(func() {
								ui.ButtonBase().Label("Edit " + hc.ID).Disabled(act.OpenEditComputer == nil).OnClick(openDetail).
									Style(s.Grow(1), s.MinWidth(0), s.Padding(4, 6), s.Gap(10), s.Align(s.Center), s.Justify(s.Start),
										s.Radius(theme.RadiusMd), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.BgHover))).Children(func() {
									hostOSIcon(osName, kind)(p.HostRemote)
									ui.Box().Label(string(status)).Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(hostStatusColor(p, status)), s.NoShrink(true))
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
											ui.Text(cmp.Or(hc.Name, hc.ID)).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
											Badge(p, modeBadge, p.HostRemote, p.HostRemoteSubtle)
											if !hc.Enabled {
												Badge(p, "Disabled", p.TextMuted, p.BgControl)
											}
											if versionBehind && hs.Meta.Version != "" {
												Badge(p, "v"+strings.TrimPrefix(hs.Meta.Version, "v")+" ↑", p.HealthWarn, p.HealthWarn.Alpha(.14))
											}
										})
										ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
											ui.Text(addrText).Style(s.Font(theme.FontMono), s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
											ui.Text(rootsSummary).Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true))
										})
									})
								})
								if kind == app.HostKindSSH && versionBehind {
									actionButton(palette, "Upgrade", func() ButtonVariant { return BtnSecondary },
										func() bool { return act.UpgradeHost == nil },
										func() { act.UpgradeHost(hc.ID) }).Label("Upgrade " + hc.ID).Style(s.Height(26))
								}
								settingsToggleSwitch(palette, "Enable "+cmp.Or(hc.Name, hc.ID),
									func() bool { return hc.Enabled },
									func() bool { return act.ToggleRemoteHostEnabled == nil },
									func() { act.ToggleRemoteHostEnabled(hc.ID, !hc.Enabled) },
								)
								ui.ButtonBase().Label("Open details " + hc.ID).Disabled(act.OpenEditComputer == nil).OnClick(openDetail).
									Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center), s.Radius(theme.RadiusSm),
										s.Cursor(s.CursorPointer), s.NoShrink(true), s.Hover(s.Background(p.BgHover))).Children(func() {
									vecRight(p.TextMuted)
								})
							})
						}
					})
				})
			})
		})
	}
}

func pairingQR(w peer.PairingWindowState, now time.Time) ([]byte, error) {
	if !w.Active || !now.Before(w.ExpiresAt) {
		return nil, peer.ErrInvalidInvite
	}
	if _, err := peer.ParseInvite(w.InviteURI); err != nil {
		return nil, peer.ErrInvalidInvite
	}
	return qrcode.Encode(w.InviteURI, qrcode.Medium, -8)
}

type pairingImage struct {
	window peer.PairingWindowState
	source ui.ImageSource
	cancel func()
}

func (q *pairingImage) clear() {
	if q.cancel != nil {
		q.cancel()
	}
	*q = pairingImage{}
}

func (q *pairingImage) update(w peer.PairingWindowState, now time.Time, after func(time.Duration, func()) func(), expire func(time.Time)) {
	if !w.Active || !now.Before(w.ExpiresAt) {
		q.clear()
		return
	}
	if q.window == w {
		return
	}
	q.clear()
	q.window = w
	if b, err := pairingQR(w, now); err == nil {
		q.source, _ = ui.DecodeImage(b)
	}
	until := w.ExpiresAt
	q.cancel = after(until.Sub(now), func() {
		if q.window.ExpiresAt == until {
			*q = pairingImage{}
			expire(until)
		}
	})
}
