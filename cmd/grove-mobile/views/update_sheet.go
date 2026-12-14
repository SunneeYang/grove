package views

import (
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
	"grove/internal/updater"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ShouldShowUpdateBadge reports whether a non-blocking update indicator should
// appear in the top bar, rail, drawer, or settings row.
func ShouldShowUpdateBadge(snap updater.Snapshot) bool {
	switch snap.Status {
	case updater.StatusAvailable, updater.StatusDownloading, updater.StatusReadyToInstall, updater.StatusReadOnly:
	default:
		return false
	}
	if snap.Available == nil {
		return snap.Status == updater.StatusDownloading
	}
	return updater.ShouldNotify(snap.Available.Version, snap.SkippedVersion, snap.DismissedVersion, false)
}

func updateRowSummary(snap updater.Snapshot) (subtitle string, badge string) {
	cur := strings.TrimPrefix(strings.TrimSpace(snap.CurrentVersion), "v")
	if cur != "" {
		subtitle = "v" + cur
	}
	neutral := subtitle
	if neutral == "" {
		neutral = "Check for updates"
	}
	suppressed := snap.Available != nil && !updater.ShouldNotify(snap.Available.Version, snap.SkippedVersion, snap.DismissedVersion, false)
	switch snap.Status {
	case updater.StatusChecking:
		return "Checking for updates…", ""
	case updater.StatusDownloading:
		if snap.TotalBytes > 0 {
			pct := min(int(snap.DownloadedBytes*100/snap.TotalBytes), 100)
			return fmt.Sprintf("Downloading… %d%%", pct), fmt.Sprintf("%d%%", pct)
		}
		return "Downloading update…", "…"
	case updater.StatusReadyToInstall:
		if suppressed {
			return neutral, ""
		}
		if snap.Available != nil {
			return fmt.Sprintf("v%s ready to install", trimV(snap.Available.Version)), "Install"
		}
		return "Ready to install", "Install"
	case updater.StatusAvailable:
		if suppressed {
			return neutral, ""
		}
		if snap.Available != nil {
			ver := "v" + trimV(snap.Available.Version)
			if snap.MeteredPaused {
				return ver + " paused (metered)", "Paused"
			}
			return ver + " available", "New"
		}
	case updater.StatusReadOnly:
		if suppressed {
			return neutral, ""
		}
		if snap.Available != nil {
			return fmt.Sprintf("v%s available (manual)", trimV(snap.Available.Version)), "New"
		}
	case updater.StatusUpToDate:
		if subtitle != "" {
			return subtitle + " · Up to date", ""
		}
		return "Up to date", ""
	}
	return subtitle, ""
}

func renderUpdateSheet(p theme.Palette, st *UIState, hooks PlatformHooks) {
	snap := st.UpdateState.Get()
	curVer := trimV(snap.CurrentVersion)
	if curVer == "" {
		curVer = "dev"
	}

	// 1. Version & status card
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(12), s.Gap(8), s.Radius(10),
		s.Background(p.BgControl), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			title := "Version v" + curVer
			if snap.Available != nil {
				title = fmt.Sprintf("v%s → v%s", curVer, trimV(snap.Available.Version))
			}
			ui.Text(title).Style(
				s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(13.5),
				s.FontWeight(s.Bold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"),
			)
			if snap.Available != nil && snap.Available.Size > 0 {
				pillBadge(p, formatUpdateBytes(snap.Available.Size), p.TextSecondary, p.BgElevated)
			}
		})

		statusText, statusCol := updateStatusLine(p, snap)
		ui.Text(statusText).Style(s.FontSize(12.5), s.TextColor(statusCol))

		if !snap.LastChecked.IsZero() {
			ui.Text("Last checked "+snap.LastChecked.Format("15:04")).Style(
				s.FontSize(11.5), s.TextColor(p.TextMuted),
			)
		}

		// Download progress bar
		if snap.Status == updater.StatusDownloading {
			var pct float32
			progressLabel := "Downloading verified APK…"
			if snap.TotalBytes > 0 {
				ratio := float32(snap.DownloadedBytes) / float32(snap.TotalBytes)
				if ratio < 0 {
					ratio = 0
				}
				if ratio > 1 {
					ratio = 1
				}
				pct = ratio * 100
				progressLabel = fmt.Sprintf("%s / %s (%.0f%%)", formatUpdateBytes(snap.DownloadedBytes), formatUpdateBytes(snap.TotalBytes), pct)
			}
			ui.Box().Style(
				s.Width(s.Fill), s.Height(6), s.Radius(3), s.Background(p.BorderHairline), s.Overflow(s.Clip),
			).Children(func() {
				ui.Box().Style(s.Width(s.Percent(pct)), s.Height(s.Fill), s.Background(p.Accent))
			})
			ui.Text(progressLabel).Style(
				s.Font(theme.FontMono), s.FontSize(11.5), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary),
			)
		}
	})

	// 2. Read-only / dev-build notice
	if snap.Status == updater.StatusReadOnly && strings.TrimSpace(snap.ReadOnlyReason) != "" {
		ui.Text(snap.ReadOnlyReason).Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Radius(8),
			s.Background(p.BannerWarnBg), s.FontSize(12), s.TextColor(p.BannerWarnText),
		)
	}

	// 3. Metered-network pause warning
	if snap.MeteredPaused && snap.Status == updater.StatusAvailable && snap.Available != nil {
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(8),
			s.Background(p.BannerWarnBg), s.BorderWidth(1), s.BorderColor(p.BannerWarnBorder),
		).Children(func() {
			ui.Text("Auto-download is paused on a metered or cellular connection.").Style(
				s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(p.BannerWarnText),
			)
			primaryBtn(p, "Download on Cellular", false, func() {
				hooks.light()
				if hooks.DownloadUpdate != nil {
					hooks.DownloadUpdate(true)
				}
			}).Style(s.Width(s.Fill))
		})
	}

	// 4. Error or install permission guidance
	if strings.TrimSpace(snap.LastError) != "" {
		bg, fg := p.DangerBg, p.Danger
		if snap.Status == updater.StatusReadyToInstall {
			bg, fg = p.BannerWarnBg, p.BannerWarnText
		}
		ui.Text(snap.LastError).Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Radius(8),
			s.Background(bg), s.FontSize(12), s.TextColor(fg),
		)
	}

	// 5. Release notes
	if snap.Available != nil && strings.TrimSpace(snap.Available.Notes) != "" {
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(10, 12), s.Gap(6), s.Radius(8),
			s.Background(p.BgSidebar), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
		).Children(func() {
			ui.Text("Release Notes").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
			ui.Text(strings.TrimSpace(snap.Available.Notes)).Style(s.FontSize(12.5), s.TextColor(p.TextPrimary))
		})
	}

	// 6. Primary action buttons
	switch snap.Status {
	case updater.StatusReadyToInstall:
		primaryBtn(p, "Install Update", false, func() {
			hooks.light()
			if hooks.InstallUpdate != nil {
				hooks.InstallUpdate()
			}
		}).Style(s.Width(s.Fill))
	case updater.StatusAvailable:
		if !snap.MeteredPaused {
			primaryBtn(p, "Download Update", false, func() {
				hooks.light()
				if hooks.DownloadUpdate != nil {
					hooks.DownloadUpdate(true)
				}
			}).Style(s.Width(s.Fill))
		}
	case updater.StatusReadOnly:
		primaryBtn(p, "Open Releases Page", false, func() {
			hooks.light()
			if hooks.OpenUpdateRelease != nil {
				hooks.OpenUpdateRelease()
			}
		}).Style(s.Width(s.Fill))
	}

	if snap.Available != nil && snap.Status != updater.StatusDownloading {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			secondaryBtn(p, "Remind Me Later", false, func() {
				hooks.selection()
				if hooks.RemindUpdateLater != nil {
					hooks.RemindUpdateLater()
				}
				st.PopSheet()
			}).Style(s.Grow(1), s.Basis(0))
			secondaryBtn(p, "Skip This Version", false, func() {
				hooks.selection()
				if hooks.SkipUpdateVersion != nil {
					hooks.SkipUpdateVersion()
				}
				st.PopSheet()
			}).Style(s.Grow(1), s.Basis(0))
		})
	}

	busyCheck := snap.Status == updater.StatusChecking || snap.Status == updater.StatusDownloading
	checkLabel := "Check for Updates"
	if snap.Status == updater.StatusChecking {
		checkLabel = "Checking…"
	}
	secondaryBtn(p, checkLabel, busyCheck, func() {
		hooks.light()
		if hooks.CheckUpdate != nil {
			hooks.CheckUpdate()
		}
	}).Style(s.Width(s.Fill))

	// 7. Update policy selector
	hairlineH(p)
	ui.Text("Update Policy").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary))
	curPolicy := snap.Policy
	if curPolicy == "" {
		curPolicy = config.UpdatePolicyNotify
	}
	policies := []struct {
		id    string
		label string
	}{
		{config.UpdatePolicyNotify, "Notify"},
		{config.UpdatePolicyAuto, "Auto (Wi-Fi)"},
		{config.UpdatePolicyManual, "Manual"},
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		for _, item := range policies {
			pol := item
			active := curPolicy == pol.id
			bg, fg := p.BgControl, p.TextSecondary
			if active {
				bg, fg = p.AccentSubtle, p.Accent
			}
			ui.ButtonBase().Label("Policy: "+pol.label).AccessSelected(active).OnClick(func() {
				hooks.selection()
				if hooks.SetUpdatePolicy != nil {
					hooks.SetUpdatePolicy(pol.id)
				}
			}).Style(
				s.Grow(1), s.Basis(0), s.MinHeight(MinTouchTarget), s.Padding(0, 8), s.Radius(8),
				s.Align(s.Center), s.Justify(s.Center), s.Background(bg),
			).Children(func() {
				ui.Text(pol.label).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.SingleLine(true))
			})
		}
	})

	// 8. Skipped version reset
	if strings.TrimSpace(snap.SkippedVersion) != "" {
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(8),
			s.Align(s.Center), s.Background(p.BgControl),
		).Children(func() {
			ui.Text("Skipped v"+trimV(snap.SkippedVersion)).Style(
				s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.TextSecondary),
			)
			ui.ButtonBase().Label("Clear Skipped Version").OnClick(func() {
				hooks.selection()
				if hooks.ClearSkippedUpdate != nil {
					hooks.ClearSkippedUpdate()
				}
			}).Style(
				s.MinHeight(36), s.Padding(0, 10), s.Radius(6),
				s.Align(s.Center), s.Justify(s.Center), s.Background(p.BgElevated),
			).Children(func() {
				ui.Text("Clear Skipped Version").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(p.Accent))
			})
		})
	}
}

func updateStatusLine(p theme.Palette, snap updater.Snapshot) (string, s.Color) {
	switch snap.Status {
	case updater.StatusChecking:
		return "Checking for updates…", p.TextSecondary
	case updater.StatusUpToDate:
		return "Grove is up to date.", p.Added
	case updater.StatusAvailable:
		if snap.MeteredPaused {
			return "Update available · Paused on metered network.", p.Modified
		}
		return "A signed update is available to download.", p.Accent
	case updater.StatusDownloading:
		return "Downloading and verifying update signature…", p.Accent
	case updater.StatusReadyToInstall:
		return "APK verified with Grove's release key and ready to install.", p.Added
	case updater.StatusReadOnly:
		return "A newer release is available on GitHub Releases.", p.Modified
	case updater.StatusError:
		return "Update check or download failed.", p.Danger
	default:
		return "Check for newer signed Android releases.", p.TextMuted
	}
}

func trimV(v string) string {
	v = strings.TrimSpace(v)
	return strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
}

func formatUpdateBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
