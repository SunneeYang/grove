package views

import (
	"fmt"

	"grove/cmd/grove-gui/theme"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderHostsSheetContent(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	if len(state.Hosts) == 0 {
		emptyState(p, icQRScan, "No paired computers", "On your computer, open Settings → Hosts & Roots in Grove and generate a pairing invite. Scan the QR code or paste the link here.")
	} else {
		ui.Text(fmt.Sprintf("Paired Hosts (%d)", len(state.Hosts))).Style(
			s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary),
		)
		for i := range state.Hosts {
			h := &state.Hosts[i]
			hostID := h.Meta.ID
			addr := h.Meta.Address
			if addr == "" {
				addr = h.Config.Address
			}
			sub := fmt.Sprintf("%s · Repos: %d", HostStatusLabel(h), len(h.Repos))
			if h.Meta.RelayParentID != "" {
				parent := h.Meta.RelayParentName
				if parent == "" {
					parent = h.Meta.RelayParentID
				}
				sub = fmt.Sprintf("Via %s · %s · Repos: %d", parent, HostStatusLabel(h), len(h.Repos))
			} else if addr != "" {
				sub = fmt.Sprintf("%s · %s · Repos: %d", addr, HostStatusLabel(h), len(h.Repos))
			}
			sheetItemRow(p, hostIcon(h.Meta.OS, h.Meta.Kind), HostDisplayName(h), sub, false, false, false, func() {
				hostColorDot(p, hostID, 8)
				statusDot(p, h.Status)
				icRightChevron.at(13, p.TextMuted)
			}, func() {
				hooks.selection()
				st.SheetHostID = hostID
				st.PushSheet(SheetHostDetail, state.Target)
			})
		}
	}

	ui.Box().Style(s.Height(4))
	primaryBtn(p, "Pair a Computer", false, func() {
		hooks.light()
		st.PairURIInput.Set("")
		st.PushSheet(SheetPair, state.Target)
	}).Style(s.Width(s.Fill))

	ui.Text("Connect both devices to the same local or private network, such as Tailscale or WireGuard. Verify the SHA-256 fingerprints on both devices to establish an Ed25519 mTLS connection.").Style(
		s.FontSize(12), s.TextColor(p.TextMuted),
	)
}

func renderSettingsSheetContent(p theme.Palette, st *UIState, hooks PlatformHooks) {
	dark := st.Dark.Get()
	themeLabel := "Switch to Dark Mode"
	themeIC := icMoon
	if dark {
		themeLabel = "Switch to Light Mode"
		themeIC = icSun
	}
	sheetItemRow(p, themeIC, themeLabel, "Apply to navigation and code", false, false, false, func() {
		mode := "Light"
		if dark {
			mode = "Dark"
		}
		pillBadge(p, mode, p.TextSecondary, p.BgControl)
	}, func() {
		next := !dark
		st.Dark.Set(next)
		if hooks.OnThemeToggle != nil {
			hooks.OnThemeToggle(next)
		}
	})

	bioOn := st.BiometricForDanger.Get()
	sheetItemRow(p, icShieldCheck, "Biometric confirmation", "For discards and worktree removal", false, false, false, func() {
		label, fg, bg := "Off", p.TextMuted, p.BgControl
		if bioOn {
			label, fg, bg = "On", p.Accent, p.AccentSubtle
		}
		pillBadge(p, label, fg, bg)
	}, func() {
		st.BiometricForDanger.Set(!bioOn)
	})

	if hooks.UpdateEnabled {
		snap := st.UpdateState.Get()
		sub, badge := updateRowSummary(snap)
		showDot := ShouldShowUpdateBadge(snap)
		sheetItemRow(p, icFetch, "App Updates", sub, showDot, false, false, func() {
			if showDot && badge != "" {
				pillBadge(p, badge, p.Accent, p.AccentSubtle)
			}
			icRightChevron.at(13, p.TextMuted)
		}, func() {
			hooks.selection()
			st.PushSheet(SheetUpdate, st.CapturedTarget)
		})
	}

	sheetItemRow(p, icStar, "Star Grove on GitHub", "github.com/SunneeYang/grove", false, false, false, func() {
		icRightChevron.at(13, p.TextMuted)
	}, func() {
		hooks.selection()
		if hooks.OpenURL != nil {
			hooks.OpenURL("https://github.com/SunneeYang/grove")
		}
	})
}
