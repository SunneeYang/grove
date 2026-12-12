package views

import (
	"fmt"

	"grove/cmd/grove-gui/theme"
	"grove/internal/mobile"
	"grove/internal/remote/runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func hostsListView(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, unfolded bool) {
	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(44), s.Padding(0, 14), s.Gap(8),
		s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
	).Children(func() {
		titleSize := float32(21)
		if unfolded {
			titleSize = 18
		}
		ui.Text("主机").Style(s.FontSize(titleSize), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
	})

	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		sectionBar(p, "已配对", len(state.Hosts), nil)
		for i := range state.Hosts {
			h := &state.Hosts[i]
			hostID := h.Meta.ID
			selected := unfolded && st.SelectedHostID.Get() == hostID
			bg := p.BgPane
			if selected {
				bg = p.AccentSubtle
			}
			ui.ButtonBase().Label("主机 "+HostDisplayName(h)).AccessSelected(selected).OnClick(func() {
				hooks.selection()
				st.SelectedHostID.Set(hostID)
				if !unfolded {
					st.SheetHostID = hostID
					st.OpenSheet(SheetHostDetail, state.Target)
				}
			}).Style(
				s.Width(s.Fill), s.MinHeight(62), s.Padding(8, 14), s.Gap(12),
				s.Align(s.Center), s.Background(bg),
				s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
			).Children(func() {
				if selected {
					ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(2), s.Background(p.Accent))
				}
				hostIcon(h.Meta.OS, h.Meta.Kind).at(22, p.TextSecondary)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(HostDisplayName(h)).Style(
						s.FontSize(14.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary),
						s.SingleLine(true), s.Ellipsis("…"),
					)
					addr := h.Meta.Address
					if addr == "" {
						addr = h.Config.Address
					}
					sub := fmt.Sprintf("%s · %d 仓", addr, len(h.Repos))
					if addr == "" {
						sub = fmt.Sprintf("%d 个仓库", len(h.Repos))
					}
					ui.Text(sub).Style(
						s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextMuted),
						s.SingleLine(true), s.Ellipsis("…"),
					)
					if h.LastError != "" && !HostIsOnline(h) {
						ui.Text(h.LastError).Style(
							s.FontSize(11), s.TextColor(p.Removed), s.SingleLine(true), s.Ellipsis("…"),
						)
					}
				})
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					statusDot(p, h.Status)
					ui.Text(HostStatusLabel(h)).Style(s.Font(theme.FontMono), s.FontSize(11.5), s.TextColor(p.TextSecondary), s.SingleLine(true))
					icRightChevron.at(13, p.TextMuted)
				})
			})
		}

		// Primary QR pairing entry
		ui.ButtonBase().Label("扫码配对新电脑").OnClick(func() {
			hooks.light()
			st.PairURIInput.Set("")
			st.OpenSheet(SheetPair, state.Target)
		}).Style(
			s.Width(s.Fill), s.MinHeight(56), s.Padding(0, 14), s.Gap(10),
			s.Align(s.Center), s.Background(p.BgPane),
			s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			icQRScan.at(20, p.Accent)
			ui.Text("扫码配对新电脑").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(p.Accent))
		})

		// Appearance & safety settings section
		sectionBar(p, "外观与安全", -1, nil)
		dark := st.Dark.Get()
		ui.ButtonBase().Label("切换明暗主题").OnClick(func() {
			next := !dark
			st.Dark.Set(next)
			if hooks.OnThemeToggle != nil {
				hooks.OnThemeToggle(next)
			}
		}).Style(
			s.Width(s.Fill), s.MinHeight(52), s.Padding(0, 14), s.Gap(10),
			s.Align(s.Center), s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			if dark {
				icSun.at(18, p.TextSecondary)
				ui.Text("切换为浅色外观").Style(s.Grow(1), s.FontSize(14), s.TextColor(p.TextPrimary))
			} else {
				icMoon.at(18, p.TextSecondary)
				ui.Text("切换为深色外观").Style(s.Grow(1), s.FontSize(14), s.TextColor(p.TextPrimary))
			}
		})

		bioOn := st.BiometricForDanger.Get()
		ui.ButtonBase().Label("高危操作生物识别确认").OnClick(func() {
			st.BiometricForDanger.Set(!bioOn)
		}).Style(
			s.Width(s.Fill), s.MinHeight(52), s.Padding(0, 14), s.Gap(10),
			s.Align(s.Center), s.Background(p.BgPane), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			icShieldCheck.at(18, p.TextSecondary)
			ui.Text("丢弃与删工作树前验证生物识别").Style(s.Grow(1), s.MinWidth(0), s.FontSize(13.5), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			label := "关"
			fg, bg := p.TextMuted, p.BgControl
			if bioOn {
				label, fg, bg = "开", p.Accent, p.AccentSubtle
			}
			pillBadge(p, label, fg, bg)
		})

		ui.Text("在电脑的 Grove 设置中打开「主机与共享」，选择要共享的目录，生成配对邀请。用手机扫码或粘贴 grove-pair:// 邀请串后，核对两端显示的指纹。").Style(
			s.Width(s.Fill), s.Padding(16, 16), s.FontSize(12.5), s.TextColor(p.TextMuted),
		)
	})
}

func hostDetailPane(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks) {
	var h *runtime.HostSnapshot
	if id := st.SelectedHostID.Get(); id != "" {
		h = HostByID(state.Hosts, id)
	}
	if h == nil && len(state.Hosts) > 0 {
		h = &state.Hosts[0]
	}

	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(p.BgCanvas)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(20, 20), s.Gap(14)).Children(func() {
			if h != nil {
				ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
					hostIcon(h.Meta.OS, h.Meta.Kind).at(24, p.HostRemote)
					ui.Text(HostDisplayName(h)).Style(s.FontSize(18), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
					statusDot(p, h.Status)
					ui.Text(HostStatusLabel(h)).Style(s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.TextSecondary))
				})
				addr := h.Meta.Address
				if addr == "" {
					addr = h.Config.Address
				}
				metaText := fmt.Sprintf("地址：%s\n系统：%s / %s · 仓库数：%d", addr, h.Meta.OS, h.Meta.Arch, len(h.Repos))
				if h.Meta.Version != "" {
					metaText += " · 版本 " + h.Meta.Version
				}
				if h.LastError != "" {
					metaText += "\n最近错误：" + h.LastError
				}
				ui.Text(metaText).Style(s.Font(theme.FontMono), s.FontSize(12), s.TextColor(p.TextSecondary))

				ui.Row().Style(s.Gap(10), s.Wrap(true)).Children(func() {
					primaryBtn(p, "查看此主机仓库", false, func() {
						st.SelectHostScope(h.Meta.ID, state, act)
					})
					secondaryBtn(p, "重新连接", false, func() {
						if act.Reconnect != nil {
							act.Reconnect(h.Meta.ID)
						}
					})
					secondaryBtn(p, "扫描仓库", false, func() {
						if act.Refresh != nil {
							act.Refresh(h.Meta.ID)
						}
					})
					dangerBtn(p, "移除主机", false, func() {
						st.SheetHostID = h.Meta.ID
						st.OpenSheet(SheetRemoveHostConfirm, state.Target)
					})
				})
				hairlineH(p)
			}

			ui.Text("连接另一台电脑").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(p.TextPrimary))
			ui.Text("在电脑的 Grove 设置中打开「主机与共享」，选择允许访问的目录，生成配对邀请。手机与电脑需在同一局域网或可互访的私有网络（如 Tailscale / WireGuard）中。").Style(
				s.FontSize(13), s.TextColor(p.TextSecondary),
			)
			ui.Row().Style(s.Gap(10)).Children(func() {
				primaryBtn(p, "扫码配对新电脑", false, func() {
					hooks.light()
					st.OpenSheet(SheetPair, state.Target)
				})
			})
		})
	})
}
