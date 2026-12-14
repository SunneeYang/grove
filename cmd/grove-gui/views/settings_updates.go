package views

import (
	"cmp"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/buildinfo"
	"grove/internal/config"
	"grove/internal/updater"
)

var settingsUpdatesSearch = []string{
	"Updates current version check for updates status",
	"Update policy notify default auto download manual only metered",
	"Skipped version clear ignored release",
	"Read-only manual download github releases rollback",
}

func settingsUpdatesSearchCount(query string) int {
	count := 0
	for _, terms := range settingsUpdatesSearch {
		if settingMatches(query, terms, "Updates") {
			count++
		}
	}
	return count
}

func settingsUpdates(read func() *ViewModel, palette settingsPalette, act Actions, query string) {
	if settingMatches(query, settingsUpdatesSearch[0], "Updates") {
		settingsGroup(palette, "Version & Status", "", func() {
			ui.Dynamic(func() {
				p, vm := palette(), read()
				snap := vm.Update.Snapshot
				cur := strings.TrimPrefix(strings.TrimSpace(cmp.Or(snap.CurrentVersion, vm.AppVersion, buildinfo.NormalizedVersion())), "v")
				statusText := updateStatusSummary(snap)
				settingsRow(palette, "Current Version", func() string { return statusText }, func() {
					Badge(p, "v"+cur, p.TextPrimary, p.BgControl)
					if snap.Status == updater.StatusReadyToRestart {
						ActionButton(p, "Restart to Update", BtnPrimary, act.RequestRestartToUpdate == nil, act.RequestRestartToUpdate)
					} else {
						checking := snap.Status == updater.StatusChecking || vm.Update.ManualChecking
						label := "Check for Updates"
						if checking {
							label = "Checking…"
						}
						ActionButton(p, label, BtnSecondary, checking || act.CheckForUpdates == nil, act.CheckForUpdates)
					}
				})
				if snap.LastError != "" {
					ui.Text("Last check error: "+snap.LastError).Style(
						s.Margin(6, 0, 0, 0), s.FontSize(p.FontCaption), s.TextColor(p.Danger),
					)
				}
				if snap.ReadOnlyReason != "" {
					ui.Row().Style(
						s.Width(s.Fill), s.Margin(8, 0, 0, 0), s.Padding(8, 10), s.Gap(8), s.Align(s.Center),
						s.Radius(theme.RadiusMd), s.Background(p.HealthWarn.Alpha(0.10)),
						s.BorderWidth(1), s.BorderColor(p.HealthWarn.Alpha(0.28)),
					).Children(func() {
						ui.Text(snap.ReadOnlyReason).Style(
							s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary),
						)
						ActionButton(p, "Open Release Page", BtnSecondary, act.OpenUpdateReleasePage == nil, act.OpenUpdateReleasePage)
					})
				}
				if snap.RolledBackVersion != "" {
					ui.Text(fmt.Sprintf("Rolled back from v%s after startup failure; that version will not be offered automatically.", snap.RolledBackVersion)).Style(
						s.Margin(6, 0, 0, 0), s.FontSize(p.FontCaption), s.TextColor(p.HealthWarn),
					)
				}
			})
		})
	}

	if settingMatches(query, settingsUpdatesSearch[1], "Updates") {
		settingsGroup(palette, "Update Policy", "", func() {
			policies := []struct {
				value, label, caption string
			}{
				{config.UpdatePolicyNotify, "Notify (Default)", "Check automatically and notify in the toolbar before downloading."},
				{config.UpdatePolicyAuto, "Auto Download", "Download updates automatically on unmetered networks and prompt to restart."},
				{config.UpdatePolicyManual, "Manual Only", "Disable background checks; only check when you click Check for Updates."},
			}
			activeIndex := func() int {
				vm := read()
				pol := vm.Update.Snapshot.Policy
				if pol == "" && vm.Config != nil {
					pol = vm.Config.Update.Policy
				}
				switch strings.ToLower(strings.TrimSpace(pol)) {
				case config.UpdatePolicyAuto:
					return 1
				case config.UpdatePolicyManual:
					return 2
				default:
					return 0
				}
			}
			caption := func() string {
				return policies[activeIndex()].caption
			}
			labels := []string{policies[0].label, policies[1].label, policies[2].label}
			settingsRow(palette, "Automatic Updates", caption, func() {
				segmentedControl(palette, labels, activeIndex, false, func(idx int) {
					if idx >= 0 && idx < len(policies) && act.SetUpdatePolicy != nil {
						act.SetUpdatePolicy(policies[idx].value)
					}
				})
			})
		})
	}

	if settingMatches(query, settingsUpdatesSearch[2], "Updates") {
		settingsGroup(palette, "Skipped Version", "", func() {
			ui.Dynamic(func() {
				p, vm := palette(), read()
				skipped := vm.Update.Snapshot.SkippedVersion
				if skipped == "" && vm.Config != nil {
					skipped = vm.Config.Update.SkippedVersion
				}
				skipped = strings.TrimPrefix(strings.TrimSpace(skipped), "v")
				caption := "No update version is currently skipped."
				if skipped != "" {
					caption = fmt.Sprintf("Background reminders are suppressed for v%s.", skipped)
				}
				settingsRow(palette, "Ignored Release", func() string { return caption }, func() {
					if skipped != "" {
						Badge(p, "v"+skipped, p.TextPrimary, p.BgControl)
						ActionButton(p, "Clear", BtnSecondary, act.ClearSkippedUpdate == nil, act.ClearSkippedUpdate)
					} else {
						settingsCaption(palette, "None")
					}
				})
			})
		})
	}
}

func updateStatusSummary(snap updater.Snapshot) string {
	var parts []string
	switch snap.Status {
	case updater.StatusChecking:
		parts = append(parts, "Checking for updates…")
	case updater.StatusAvailable:
		if snap.Available != nil {
			ver := strings.TrimPrefix(strings.TrimSpace(snap.Available.Version), "v")
			if snap.MeteredPaused {
				parts = append(parts, fmt.Sprintf("Update v%s available (paused on metered network)", ver))
			} else {
				parts = append(parts, fmt.Sprintf("Update v%s available", ver))
			}
		}
	case updater.StatusDownloading:
		if snap.TotalBytes > 0 {
			pct := int(min(100, max(0, snap.DownloadedBytes*100/snap.TotalBytes)))
			parts = append(parts, fmt.Sprintf("Downloading update (%d%%)", pct))
		} else {
			parts = append(parts, "Downloading update…")
		}
	case updater.StatusReadyToRestart:
		if snap.Available != nil {
			ver := strings.TrimPrefix(strings.TrimSpace(snap.Available.Version), "v")
			parts = append(parts, fmt.Sprintf("v%s ready — restart to apply", ver))
		} else {
			parts = append(parts, "Update ready — restart to apply")
		}
	case updater.StatusReadOnly:
		if snap.Available != nil {
			ver := strings.TrimPrefix(strings.TrimSpace(snap.Available.Version), "v")
			parts = append(parts, fmt.Sprintf("Update v%s available (manual download)", ver))
		} else {
			parts = append(parts, "Manual updates only")
		}
	case updater.StatusUpToDate:
		parts = append(parts, "Up to date")
	case updater.StatusError:
		parts = append(parts, "Last check failed")
	default:
		parts = append(parts, "Not checked yet")
	}
	if !snap.LastChecked.IsZero() {
		parts = append(parts, "Checked "+formatRelativeTime(snap.LastChecked))
	}
	return strings.Join(parts, " · ")
}
