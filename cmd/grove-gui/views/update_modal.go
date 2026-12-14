package views

import (
	"cmp"
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/buildinfo"
	"grove/internal/updater"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// UpdateModal renders the desktop software update dialog when vm.Update.ModalOpen is true.
func UpdateModal(p theme.Palette, vm ViewModel, act Actions) {
	updateModal(func() *ViewModel { return &vm }, func() theme.Palette { return p }, act)
}

func updateModal(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	windowSize := ui.Current().Size()
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(v, prev bool) {
		if prev && !v {
			safeCall(act.CloseUpdateModal)
		}
	})

	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(func() s.Color { return palette().Backdrop }), s.Padding(24))
		panel.Label("Software Update").Style(
			s.Width(520),
			s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(min(620, max(340, windowSize.Get().Height-48))) }),
			modalPanelChrome(palette),
		)

		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			type headerKey struct {
				p             theme.Palette
				status        updater.Status
				restartPrompt bool
				version       string
			}
			ui.DynamicOn(func() headerKey {
				vm := read()
				ver := ""
				if vm.Update.Snapshot.Available != nil {
					ver = strings.TrimPrefix(strings.TrimSpace(vm.Update.Snapshot.Available.Version), "v")
				}
				return headerKey{
					p:             palette(),
					status:        vm.Update.Snapshot.Status,
					restartPrompt: vm.Update.RestartConfirmOpen,
					version:       ver,
				}
			}, func(k headerKey) {
				p := k.p
				title := "Software Update"
				dotColor := p.Accent
				switch {
				case k.restartPrompt:
					title = "Active Tasks Running"
					dotColor = p.HealthWarn
				case k.status == updater.StatusReadyToRestart:
					title = "Update Ready to Install"
					dotColor = p.HealthOK
				case k.status == updater.StatusReadOnly:
					title = "Manual Update Required"
					dotColor = p.HealthWarn
				case k.status == updater.StatusError:
					dotColor = p.Danger
				case k.status == updater.StatusUpToDate:
					dotColor = p.HealthOK
				}
				ui.Row().Style(
					s.Width(s.Fill), s.Padding(14, 16), s.Gap(8),
					s.Align(s.Center), s.NoShrink(true),
				).Children(func() {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(dotColor), s.NoShrink(true))
					ui.Text(title).Style(
						s.Grow(1), s.MinWidth(0),
						s.FontSize(p.FontModalTitle), s.FontWeight(s.Semibold),
						s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"),
					)
					MiniAction(p, "", "Close update modal", false, act.CloseUpdateModal, vecClose)
				})
				HairlineH(p)
			})

			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(16, 18), s.Gap(12)).Children(func() {
					type bodyKey struct {
						p               theme.Palette
						status          updater.Status
						currentVer      string
						availVer        string
						availNotes      string
						availDate       string
						availSize       int64
						downloaded      int64
						total           int64
						meteredPaused   bool
						canceling       bool
						readOnlyReason  string
						lastError       string
						restartConfirm  bool
						blockersJoined  string
					}
					ui.DynamicOn(func() bodyKey {
						vm := read()
						snap := vm.Update.Snapshot
						k := bodyKey{
							p:              palette(),
							status:         snap.Status,
							currentVer:     strings.TrimPrefix(strings.TrimSpace(cmp.Or(snap.CurrentVersion, vm.AppVersion, buildinfo.NormalizedVersion())), "v"),
							downloaded:     snap.DownloadedBytes,
							total:          snap.TotalBytes,
							meteredPaused:  snap.MeteredPaused,
							canceling:      vm.Update.DownloadCanceling,
							readOnlyReason: snap.ReadOnlyReason,
							lastError:      snap.LastError,
							restartConfirm: vm.Update.RestartConfirmOpen,
							blockersJoined: strings.Join(vm.Update.RestartBlockers, "\n"),
						}
						if snap.Available != nil {
							k.availVer = strings.TrimPrefix(strings.TrimSpace(snap.Available.Version), "v")
							k.availNotes = strings.TrimSpace(snap.Available.Notes)
							k.availSize = snap.Available.Size
							if !snap.Available.Date.IsZero() {
								k.availDate = snap.Available.Date.Format("2006-01-02")
							}
						}
						return k
					}, func(k bodyKey) {
						p := k.p
						if k.restartConfirm {
							updateRestartConfirmBody(p, k.availVer, strings.Split(k.blockersJoined, "\n"))
							return
						}

						if k.status == updater.StatusChecking {
							ui.Row().Style(s.Width(s.Fill), s.Padding(20, 0), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
								ui.Spinner().Style(s.TextColor(p.Accent))
								ui.Text("Checking for updates…").Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextMuted))
							})
							return
						}

						if k.status == updater.StatusUpToDate || (k.availVer == "" && k.status != updater.StatusError) {
							ui.Row().Style(
								s.Width(s.Fill), s.Padding(12, 14), s.Gap(10), s.Align(s.Center),
								s.Radius(theme.RadiusMd), s.Background(p.BgPane),
								s.BorderWidth(1), s.BorderColor(p.BorderHairline),
							).Children(func() {
								vecCheck(p.HealthOK)
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									ui.Text(fmt.Sprintf("Grove v%s is up to date.", k.currentVer)).Style(
										s.FontSize(p.FontBody), s.FontWeight(s.Medium), s.TextColor(p.TextPrimary),
									)
									ui.Text("You are running the latest available release.").Style(
										s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
									)
								})
							})
							return
						}

						// Version comparison header card.
						if k.availVer != "" {
							ui.Row().Style(
								s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Align(s.Center),
								s.Radius(theme.RadiusMd), s.Background(p.BgPane),
								s.BorderWidth(1), s.BorderColor(p.BorderHairline),
							).Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
										Badge(p, "v"+k.currentVer, p.TextSecondary, p.BgControl)
										ui.Text("→").Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextMuted))
										Badge(p, "v"+k.availVer, p.Accent, p.AccentSubtle)
									})
									var meta []string
									if k.availDate != "" {
										meta = append(meta, "Released "+k.availDate)
									}
									if k.availSize > 0 {
										meta = append(meta, FormatBytes(k.availSize))
									}
									if len(meta) > 0 {
										ui.Text(strings.Join(meta, " · ")).Style(
											s.FontSize(p.FontCaption), s.TextColor(p.TextMuted),
										)
									}
								})
							})
						}

						// Status-specific callouts and download progress.
						switch k.status {
						case updater.StatusDownloading:
							pct := float64(-1)
							progressLabel := "Downloading update…"
							if k.canceling {
								progressLabel = "Canceling download…"
							} else if k.total > 0 {
								frac := min(1, max(0, float64(k.downloaded)/float64(k.total)))
								pct = frac
								progressLabel = fmt.Sprintf("Downloading update… %d%% (%s / %s)",
									int(frac*100), FormatBytes(k.downloaded), FormatBytes(k.total))
							} else if k.downloaded > 0 {
								progressLabel = fmt.Sprintf("Downloading update… %s", FormatBytes(k.downloaded))
							}
							ui.Column().Style(
								s.Width(s.Fill), s.Padding(10, 12), s.Gap(8),
								s.Radius(theme.RadiusMd), s.Background(p.BgPane),
								s.BorderWidth(1), s.BorderColor(p.BorderHairline),
							).Children(func() {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
									ui.Spinner().Style(s.Width(12), s.Height(12), s.TextColor(p.Accent), s.NoShrink(true))
									ui.Text(progressLabel).Style(
										s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm),
										s.FontWeight(s.Medium), s.TextColor(p.TextPrimary),
									)
								})
								ui.ProgressBar(func() float64 { return pct }).Label("Update download progress").Style(
									s.Width(s.Fill), s.Height(6), s.Radius(3),
									s.TextColor(p.Accent), s.Background(p.BgControl),
								)
							})

						case updater.StatusReadyToRestart:
							updateCallout(p, p.HealthOK, "Ready to Restart",
								fmt.Sprintf("Grove v%s has been downloaded and verified. Restart Grove to finish installing.", k.availVer))

						case updater.StatusReadOnly:
							reason := cmp.Or(k.readOnlyReason, "Grove cannot write to its install folder. Download the update manually from GitHub Releases.")
							updateCallout(p, p.HealthWarn, "Manual Download Required", reason)

						case updater.StatusAvailable:
							if k.meteredPaused {
								updateCallout(p, p.HealthWarn, "Metered Network Detected",
									"Automatic download is paused to avoid extra data charges. You can download now over this metered connection or wait for Wi-Fi.")
							}

						case updater.StatusError:
							msg := cmp.Or(k.lastError, "Unable to complete the update.")
							updateCallout(p, p.Danger, "Update Error", msg)
						}

						// Release Notes section.
						if k.availVer != "" {
							notes := cmp.Or(k.availNotes, "No release notes provided for this version.")
							ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
								ui.Text("RELEASE NOTES").Style(
									s.FontSize(p.FontCaption), s.FontWeight(s.Semibold),
									s.LetterSpacing(0.6), s.TextColor(p.TextMuted),
								)
								ui.ScrollView().Style(
									s.Width(s.Fill), s.MaxHeight(220), s.MinHeight(72),
									s.Radius(theme.RadiusMd), s.Background(p.BgPane),
									s.BorderWidth(1), s.BorderColor(p.BorderHairline),
								).Children(func() {
									ui.Text(notes).Style(
										s.Width(s.Fill), s.Padding(10, 12),
										s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary),
									)
								})
							})
						}
					})
				})
			})

			// Footer actions.
			type footerKey struct {
				p              theme.Palette
				status         updater.Status
				hasAvail       bool
				offerGen       uint64
				meteredPaused  bool
				canceling      bool
				restartConfirm bool
			}
			ui.DynamicOn(func() footerKey {
				vm := read()
				snap := vm.Update.Snapshot
				return footerKey{
					p:              palette(),
					status:         snap.Status,
					hasAvail:       snap.Available != nil,
					offerGen:       vm.Update.OfferGen,
					meteredPaused:  snap.MeteredPaused,
					canceling:      vm.Update.DownloadCanceling,
					restartConfirm: vm.Update.RestartConfirmOpen,
				}
			}, func(k footerKey) {
				p := k.p
				offerGen := k.offerGen
				onRemindLater := func() {
					if act.RemindUpdateLaterForOffer != nil {
						act.RemindUpdateLaterForOffer(offerGen)
					} else if act.RemindUpdateLater != nil {
						act.RemindUpdateLater()
					}
				}
				onSkipVersion := func() {
					if act.SkipAvailableUpdateForOffer != nil {
						act.SkipAvailableUpdateForOffer(offerGen)
					} else if act.SkipAvailableUpdate != nil {
						act.SkipAvailableUpdate()
					}
				}
				onStartDownload := func(allowMetered bool) func() {
					return func() {
						if act.StartUpdateDownloadForOffer != nil {
							act.StartUpdateDownloadForOffer(offerGen, allowMetered)
						} else if act.StartUpdateDownload != nil {
							act.StartUpdateDownload(allowMetered)
						}
					}
				}
				HairlineH(p)
				ui.Row().Style(
					s.Width(s.Fill), s.Padding(12, 18), s.Gap(8), s.Align(s.Center),
					s.Background(modalFooterBg(p)), s.NoShrink(true),
				).Children(func() {
					if k.restartConfirm {
						modalActionButton(p, "Cancel", BtnSecondary, false, act.CancelRestartConfirm)
						ui.Spacer()
						modalActionButton(p, "Restart Anyway", BtnDanger, false, act.ConfirmRestartToUpdate)
						modalActionButton(p, "Wait & Notify When Ready", BtnPrimary, false, act.WaitRestartToUpdate)
						return
					}

					switch k.status {
					case updater.StatusDownloading:
						ui.Spacer()
						if k.canceling {
							modalActionButton(p, "Canceling…", BtnSecondary, true, nil)
						} else {
							modalActionButton(p, "Cancel", BtnSecondary, false, act.CancelUpdateDownload)
						}

					case updater.StatusReadyToRestart:
						modalActionButton(p, "Remind Me Later", BtnSecondary, false, onRemindLater)
						ui.Spacer()
						modalActionButton(p, "Restart to Update", BtnPrimary, false, act.RequestRestartToUpdate)

					case updater.StatusReadOnly:
						if k.hasAvail {
							modalActionButton(p, "Skip This Version", BtnGhost, false, onSkipVersion)
							modalActionButton(p, "Remind Me Later", BtnSecondary, false, onRemindLater)
						}
						ui.Spacer()
						modalActionButton(p, "Open Release Page", BtnPrimary, false, act.OpenUpdateReleasePage)

					case updater.StatusAvailable:
						if k.hasAvail {
							modalActionButton(p, "Skip This Version", BtnGhost, false, onSkipVersion)
							modalActionButton(p, "Remind Me Later", BtnSecondary, false, onRemindLater)
						}
						ui.Spacer()
						if k.meteredPaused {
							modalActionButton(p, "Download on Metered Network", BtnPrimary, false, onStartDownload(true))
						} else {
							modalActionButton(p, "Download & Update", BtnPrimary, false, onStartDownload(false))
						}

					case updater.StatusError:
						modalActionButton(p, "Open Release Page", BtnSecondary, false, act.OpenUpdateReleasePage)
						ui.Spacer()
						modalActionButton(p, "Close", BtnSecondary, false, act.CloseUpdateModal)
						modalActionButton(p, "Try Again", BtnPrimary, false, act.CheckForUpdates)

					default:
						ui.Spacer()
						modalActionButton(p, "Close", BtnPrimary, false, act.CloseUpdateModal)
					}
				})
			})
		})
	})
}

func updateRestartConfirmBody(p theme.Palette, availVer string, blockers []string) {
	heading := "Restarting Grove now will interrupt active work:"
	if availVer != "" {
		heading = fmt.Sprintf("Grove v%s is ready, but restarting now will interrupt active work:", availVer)
	}
	updateCallout(p, p.HealthWarn, "Active Operations in Progress", heading)
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Gap(6),
		s.Radius(theme.RadiusMd), s.Background(p.BgPane),
		s.BorderWidth(1), s.BorderColor(p.BorderHairline),
	).Children(func() {
		for _, item := range blockers {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(p.HealthWarn), s.NoShrink(true))
				ui.Text(item).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
			})
		}
	})
	ui.Text("Choose \"Wait & Notify When Ready\" to keep working and get a notification as soon as Grove is idle.").Style(
		s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary),
	)
}

func updateCallout(p theme.Palette, accent s.Color, title, body string) {
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Gap(4),
		s.Radius(theme.RadiusMd), s.Background(accent.Alpha(0.10)),
		s.BorderWidth(1), s.BorderColor(accent.Alpha(0.28)),
	).Children(func() {
		ui.Text(title).Style(
			s.FontSize(p.FontCaption), s.FontWeight(s.Semibold), s.TextColor(accent),
		)
		ui.Text(body).Style(
			s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary),
		)
	})
}
