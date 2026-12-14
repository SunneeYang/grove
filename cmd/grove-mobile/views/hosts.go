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
		emptyState(p, icQRScan, "尚未配对任何电脑", "在电脑的 Grove 设置中打开「主机与共享」，生成配对邀请后扫码或粘贴链接。")
	} else {
		ui.Text(fmt.Sprintf("已配对主机 (%d)", len(state.Hosts))).Style(
			s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.TextSecondary),
		)
		for i := range state.Hosts {
			h := &state.Hosts[i]
			hostID := h.Meta.ID
			addr := h.Meta.Address
			if addr == "" {
				addr = h.Config.Address
			}
			sub := fmt.Sprintf("%s · %d 仓", HostStatusLabel(h), len(h.Repos))
			if h.Meta.RelayParentID != "" {
				parent := h.Meta.RelayParentName
				if parent == "" {
					parent = h.Meta.RelayParentID
				}
				sub = fmt.Sprintf("通过 %s 中继 · %s · %d 仓", parent, HostStatusLabel(h), len(h.Repos))
			} else if addr != "" {
				sub = fmt.Sprintf("%s · %s · %d 仓", addr, HostStatusLabel(h), len(h.Repos))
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
	primaryBtn(p, "扫码配对新电脑", false, func() {
		hooks.light()
		st.PairURIInput.Set("")
		st.PushSheet(SheetPair, state.Target)
	}).Style(s.Width(s.Fill))

	ui.Text("手机与电脑需在同一局域网或私有网络（如 Tailscale / WireGuard）中。扫码后核对两端 SHA-256 指纹建立 Ed25519 mTLS 连接。").Style(
		s.FontSize(12), s.TextColor(p.TextMuted),
	)
}

func renderSettingsSheetContent(p theme.Palette, st *UIState, hooks PlatformHooks) {
	dark := st.Dark.Get()
	themeLabel := "切换为深色外观"
	themeIC := icMoon
	if dark {
		themeLabel = "切换为浅色外观"
		themeIC = icSun
	}
	sheetItemRow(p, themeIC, themeLabel, "同步切换导航栏和代码配色主题", false, false, false, func() {
		mode := "浅色"
		if dark {
			mode = "深色"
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
	sheetItemRow(p, icShieldCheck, "高危操作生物识别确认", "丢弃改动、丢弃代码段与移除工作树前验证生物识别", false, false, false, func() {
		label, fg, bg := "关", p.TextMuted, p.BgControl
		if bioOn {
			label, fg, bg = "开", p.Accent, p.AccentSubtle
		}
		pillBadge(p, label, fg, bg)
	}, func() {
		st.BiometricForDanger.Set(!bioOn)
	})
}
