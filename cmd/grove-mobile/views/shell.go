package views

import (
	"fmt"

	"grove/cmd/grove-gui/theme"
	"grove/internal/mobile"
	"grove/internal/remote/runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Root mounts the adaptive Grove Mobile interface (Compact < 600dp vs Unfolded >= 600dp).
func Root(read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks) ui.Element {
	st.cancelBiometricFn = hooks.CancelBiometric
	ctx := ui.Current()
	st.scheduleAfter = ctx.After
	ui.OnCleanup(st.ClearToastTimer)

	root := ui.Column().Label("Grove Mobile").Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip),
		s.Background(func() s.Color { return st.Palette().BgPane }),
	)
	size := root.Size()

	// Synchronize per-worktree draft/file/prompt/pending-action state reactively outside render.
	st.SyncAndRunPending(ui.Untrack(read), act)
	ui.WatchFunc(read, func(next, _ mobile.State) {
		st.SyncAndRunPending(next, act)
	}, nil)
	if initialLocal := st.LocalToast.Peek(); initialLocal != "" {
		st.LocalToast.Set("")
		st.ShowToast(initialLocal)
	}
	ui.Watch(st.LocalToast.Get, func(next, _ string) {
		if next != "" {
			st.LocalToast.Set("")
			st.ShowToast(next)
		}
	})

	// Track width only via Memo so height-only inset changes (Android/iOS soft keyboard IME)
	// never trigger outer shell rebuilds or drop focus on inline inputs like RepoSearch.
	winW := ui.NewMemo(func() float32 {
		w := size.Get().Width
		if w <= 0 {
			return 390
		}
		return w
	})
	winWidth := winW.Get

	root.Children(func() {
		ui.Themed(func() *ui.Theme { return st.Palette().UITheme() }).
			Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0)).
			Children(func() {
				// System back button / edge-back handler (Android KeyBack & mobile surface.back).
				// Only mounted when there is an in-app screen/state to pop so root tabs let Android exit.
				ui.Show(func() bool {
					return canSystemGoBack(st, winWidth())
				}, func() {
					ui.Shortcut(0, ui.KeyBack, func() {
						performSystemBack(read, act, st, hooks, winWidth())
					})
				})

				// Structural shell: depends ONLY on layout mode, tab, focus, and navigation depth.
				// Never calls read() directly so background snapshots and DraftText edits never
				// destroy focused inputs or unmount overlays/splitters.
				ui.Dynamic(func() {
					p := st.Palette()
					winW := winWidth()
					unfolded := IsUnfolded(winW)
					tab := st.Tab.Get()
					hasFile := st.HasOpenFile.Get()
					hasCommit := st.HasCommitDetail.Get()
					hasHistFile := st.HasHistoryFile.Get()
					activeDiff := tabShowsDiff(tab, hasFile, hasHistFile)
					focus := unfolded && st.FocusDiff.Get() && activeDiff

					masterWNow := func() float32 {
						if !unfolded {
							return 0
						}
						if st.DraggingSplit.Get() {
							return ConstrainMasterWidth(st.MasterWidth.Get(), winW)
						}
						return ConstrainMasterWidth(st.PreferredMaster.Get(), winW)
					}

					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
						// Full-width 2dp Uplink Blue remote host guardrail (DESIGN_MOBILE.md §5.1)
						ui.Box().Label("远端主机护栏").Style(
							s.Width(s.Fill), s.Height(GuardrailHeight), s.Background(p.HostRemote), s.NoShrink(true),
						)

						if unfolded {
							renderUnfoldedShell(p, read, act, st, hooks, tab, focus, hasHistFile, winW, masterWNow)
						} else {
							renderCompactShell(p, read, act, st, hooks, tab, activeDiff, hasCommit, winW)
						}
					})
				})

				// Transient short-lived notice/local toast (mounted outside main Dynamic)
				renderStatusToastHost(st)

				// Modal sheets, invitation verification, and reverse AskPass overlays
				// Mounted in independent scopes so snapshots & typing NEVER drop focus!
				renderAllOverlays(read, act, st, hooks)
			})
	})

	return root
}

// tabShowsDiff scopes working-copy diffs strictly to TabChanges and history diffs strictly
// to TabHistory so folding or switching to TabHosts/TabRepos never lets a cached file hijack them.
func tabShowsDiff(tab Tab, hasFile, hasHistFile bool) bool {
	switch tab {
	case TabChanges:
		return hasFile && !hasHistFile
	case TabHistory:
		return hasHistFile
	default:
		return false
	}
}

func canSystemGoBack(st *UIState, winW float32) bool {
	if st.RepoSearchOpen.Get() {
		return true
	}
	unfolded := IsUnfolded(winW)
	tab := st.Tab.Get()
	hasFile := st.HasOpenFile.Get()
	hasCommit := st.HasCommitDetail.Get()
	hasHistFile := st.HasHistoryFile.Get()
	activeDiff := tabShowsDiff(tab, hasFile, hasHistFile)

	if unfolded {
		if st.FocusDiff.Get() && activeDiff {
			return true
		}
		if tab == TabHistory && hasHistFile {
			return true
		}
		return false
	}
	if activeDiff {
		return true
	}
	if tab == TabHistory && (hasCommit || st.historyDetailPending) {
		return true
	}
	return false
}

func performSystemBack(read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, winW float32) {
	hooks.selection()
	if st.RepoSearchOpen.Peek() {
		st.RepoSearch.Set("")
		st.RepoSearchOpen.Set(false)
		return
	}
	state := ui.Untrack(read)
	unfolded := IsUnfolded(winW)
	tab := st.Tab.Peek()
	hasFile := state.File.Path != ""
	hasHistFile := state.File.Commit != "" && hasFile
	activeDiff := tabShowsDiff(tab, hasFile, hasHistFile)

	if unfolded {
		if st.FocusDiff.Peek() && activeDiff {
			st.FocusDiff.Set(false)
			return
		}
		if tab == TabHistory && hasHistFile {
			if act.ShowFile != nil {
				act.ShowFile(state.Target, mobile.File{}, state.Options)
			}
			return
		}
		return
	}
	if activeDiff {
		if act.ShowFile != nil {
			act.ShowFile(state.Target, mobile.File{}, state.Options)
		}
		return
	}
	if tab == TabHistory && (state.Commit != nil || st.historyDetailPending) {
		st.historyDetailPending = false
		if act.Detail != nil {
			act.Detail(state.Target, "")
		}
	}
}

func renderCompactShell(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, tab Tab, inDiff, hasCommit bool, winW float32) {
	inCommitDetail := !inDiff && tab == TabHistory && hasCommit

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		// Top toolbar + global banners react to state snapshots
		ui.Dynamic(func() {
			state := read()
			renderToolbar(p, st, state, act, hooks, tab, false, inDiff, inCommitDetail)
			renderGlobalBanners(p, st, state, act, tab, false)
		})

		// Main content
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			switch {
			case inDiff:
				ui.Dynamic(func() {
					state := read()
					if renderTargetMismatchGuard(p, st, state, false) {
						return
					}
					diffPaneView(p, st, state, act, hooks, false, false, winW)
				})
			case inCommitDetail:
				ui.Dynamic(func() {
					state := read()
					if renderTargetMismatchGuard(p, st, state, false) {
						return
					}
					commitDetailView(p, st, state, act, hooks)
				})
			case tab == TabRepos:
				// Mount search bar outside read() Dynamic so typing & snapshots never blur it!
				renderReposPane(p, read, act, st, hooks, false)
			case tab == TabChanges:
				ui.Dynamic(func() {
					state := read()
					if renderTargetMismatchGuard(p, st, state, false) {
						return
					}
					changesView(p, st, state, act, hooks, false, false)
				})
			case tab == TabHistory:
				ui.Dynamic(func() {
					state := read()
					if renderTargetMismatchGuard(p, st, state, false) {
						return
					}
					historyListView(p, st, state, act, hooks, false)
				})
			case tab == TabHosts:
				ui.Dynamic(func() {
					state := read()
					hostsListView(p, st, state, act, hooks, false)
				})
			}
		})

		// Bottom 4-Tab navigation bar (hidden when pushed into Diff for full-height reading!)
		if !inDiff {
			ui.Dynamic(func() {
				state := read()
				renderCompactTabBar(p, st, state, act, hooks, tab)
			})
		}
	})
}

func renderUnfoldedShell(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, tab Tab, focus, hasHistFile bool, winW float32, masterWNow func() float32) {
	ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		// Full-height 52dp left navigation rail below the 2dp blue guardrail
		ui.Dynamic(func() {
			state := read()
			renderUnfoldedRail(p, st, state, act, hooks, tab, focus)
		})

		// Master pane + 21dp axis-locked touch splitter (hidden in Focus Diff mode)
		if !focus {
			ui.Column().Label("主列表栏").Style(
				s.Width(func() s.Length { return s.Px(masterWNow()) }), s.Height(s.Fill), s.NoShrink(true),
				s.Background(p.BgPane), s.Overflow(s.Clip),
			).Children(func() {
				ui.Dynamic(func() {
					state := read()
					renderToolbar(p, st, state, act, hooks, tab, true, false, false)
					renderGlobalBanners(p, st, state, act, tab, true)
				})
				switch tab {
				case TabRepos:
					renderReposPane(p, read, act, st, hooks, true)
				case TabChanges:
					ui.Dynamic(func() {
						state := read()
						if renderTargetMismatchGuard(p, st, state, false) {
							return
						}
						changesView(p, st, state, act, hooks, true, false)
					})
				case TabHistory:
					ui.Dynamic(func() {
						state := read()
						if renderTargetMismatchGuard(p, st, state, false) {
							return
						}
						historyListView(p, st, state, act, hooks, true)
					})
				case TabHosts:
					ui.Dynamic(func() {
						state := read()
						hostsListView(p, st, state, act, hooks, true)
					})
				}
			})

			// Touch splitter with 1dp hairline, 3x32dp pill grabber, and 21dp horizontal axis-locked hit strip
			renderTouchSplitter(p, read, act, st, hooks, winW, masterWNow)
		}

		// Right detail pane
		ui.Column().Label("详情画布").Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip),
		).Children(func() {
			ui.Dynamic(func() {
				state := read()
				canvasW := DiffCanvasWidth(winW, ConstrainMasterWidth(st.PreferredMaster.Get(), winW), true, focus)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
					switch {
					case focus || (tab == TabChanges):
						if renderTargetMismatchGuard(p, st, state, true) {
							return
						}
						diffPaneView(p, st, state, act, hooks, true, focus, canvasW)
					case tab == TabRepos:
						// Unfolded Repos keeps repo tree on left and shows Changes on right!
						if renderTargetMismatchGuard(p, st, state, true) {
							return
						}
						changesView(p, st, state, act, hooks, true, true)
					case tab == TabHistory:
						if renderTargetMismatchGuard(p, st, state, true) {
							return
						}
						if hasHistFile && state.File.Commit != "" && state.File.Path != "" {
							diffPaneView(p, st, state, act, hooks, true, false, canvasW)
						} else {
							commitDetailView(p, st, state, act, hooks)
						}
					case tab == TabHosts:
						hostDetailPane(p, st, state, act, hooks)
					}
				})
			})
		})
	})
}

// renderTargetMismatchGuard hides stale host/worktree content and disables writes whenever
// HostScope or an in-flight Select does not yet match state.Target.
func renderTargetMismatchGuard(p theme.Palette, st *UIState, state mobile.State, inDetailPane bool) bool {
	mismatched, switching, hostName := st.TargetMismatch(state)
	if !mismatched {
		return false
	}
	if switching {
		title := "正在切换目标仓库…"
		if hostName != "" && hostName != "全部主机" {
			title = fmt.Sprintf("正在切换到 %s…", hostName)
		}
		emptyState(p, icSync, title, "等待远端快照同步完成后再显示内容并开放写操作。")
		return true
	}
	// Host scope is set to host B, while state.Target still belongs to host A (e.g. B has 0 repos or is offline).
	scopeID := st.HostScope.Peek()
	h := HostByID(state.Hosts, scopeID)
	title := "当前主机暂无可选仓库"
	sub := "请从左侧仓库列表选择目标仓库，或切换到其他主机。"
	if h != nil {
		title = fmt.Sprintf("%s 暂无已打开仓库", HostDisplayName(h))
		if len(h.Repos) == 0 {
			sub = "该电脑当前未扫描到共享仓库，可在主机设置中检查共享目录或重新扫描。已隐藏其他主机的旧内容以防误写。"
		} else if !HostIsOnline(h) {
			sub = "该主机当前离线，已隐藏其他主机的旧内容以防误操作。"
		} else {
			sub = "请从左侧列表点选该主机上的仓库后再查看或操作。"
		}
	}
	if inDetailPane && h != nil {
		ui.Row().Style(
			s.Width(s.Fill), s.MinHeight(40), s.Padding(0, 14), s.Gap(8),
			s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			hostIcon(h.Meta.OS, h.Meta.Kind).at(15, p.HostRemote)
			ui.Text(HostDisplayName(h)).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(p.HostRemote), s.SingleLine(true))
			statusDot(p, h.Status)
			ui.Box().Style(s.Grow(1))
			ui.Text(HostStatusLabel(h)).Style(s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true))
		})
	}
	emptyState(p, icRepoFolder, title, sub)
	return true
}

func renderTouchSplitter(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, winW float32, masterWNow func() float32) {
	lineCol := func() s.Color {
		if st.DraggingSplit.Get() {
			return p.Accent
		}
		return p.BorderStrong
	}
	pillCol := func() s.Color {
		if st.DraggingSplit.Get() {
			return p.Accent
		}
		return p.TextMuted
	}

	// Visual 1dp divider container holding a centered 21dp transparent touch hit target.
	ui.Box().Style(s.Width(SplitterVisualWidth), s.Height(s.Fill), s.NoShrink(true), s.Background(lineCol)).Children(func() {
		hit := ui.Box().Label("调整列表宽度").Role(ui.RoleSeparator).
			DragAxis(s.Horizontal).
			Style(
				s.Position(s.Absolute), s.Top(0), s.Bottom(0),
				s.Left(-(SplitterHitWidth-SplitterVisualWidth)/2), s.Width(SplitterHitWidth),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorResizeColumn),
			).
			OnPointer(func(ev ui.PointerEvent) {
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Clicks == 2 {
						st.PreferredMaster.Set(DefaultMasterWidth)
						st.MasterWidth.Set(DefaultMasterWidth)
						st.DraggingSplit.Set(false)
						hooks.selection()
						return
					}
					cur := ui.Untrack(masterWNow)
					st.dragStartX = ev.Window.X
					st.dragStartW = cur
					st.dragRawW = cur
					st.dragCrossedCollapse = false
					st.MasterWidth.Set(cur)
					st.DraggingSplit.Set(true)
				case ui.PointerMove:
					if !st.DraggingSplit.Peek() {
						return
					}
					st.dragRawW = st.dragStartW + (ev.Window.X - st.dragStartX)
					if st.dragRawW < FocusCollapseSnap && !st.dragCrossedCollapse {
						st.dragCrossedCollapse = true
						hooks.light()
					} else if st.dragRawW >= FocusCollapseSnap {
						st.dragCrossedCollapse = false
					}
					st.MasterWidth.Set(ConstrainMasterWidth(st.dragRawW, winW))
				case ui.PointerRelease, ui.PointerCancel:
					if !st.DraggingSplit.Peek() {
						return
					}
					st.DraggingSplit.Set(false)
					if st.dragRawW < FocusCollapseSnap {
						state := ui.Untrack(read)
						mismatched, _, _ := st.TargetMismatch(state)
						if !mismatched {
							if state.File.Path != "" {
								st.FocusDiff.Set(true)
								return
							}
							if len(state.Changes) > 0 && act.ShowFile != nil {
								first := state.Changes[0]
								file := mobile.File{Path: first.Path, Staged: first.Unstaged == nil}
								act.ShowFile(state.Target, file, fileOptionsForTarget(st, state.File, file, state.Options))
								st.Tab.Set(TabChanges)
								st.FocusDiff.Set(true)
								return
							}
						}
					}
					finalW := ConstrainMasterWidth(st.dragRawW, winW)
					st.PreferredMaster.Set(finalW)
					st.MasterWidth.Set(finalW)
				}
			})
		hit.Children(func() {
			// Centered 3x32dp vertical pill grabber
			ui.Box().Style(s.Width(3), s.Height(32), s.Radius(2), s.Background(pillCol), s.NoShrink(true))
		})
	})
}

func renderToolbar(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, tab Tab, unfolded, inDiff, inCommitDetail bool) {
	// Never show scope host when rendering an active Diff or Commit Detail; always show the real target host.
	showScopeHost := !inDiff && !inCommitDetail && (tab == TabRepos || tab == TabHosts)
	mismatched, _, _ := st.TargetMismatch(state)
	var shownHost *runtime.HostSnapshot
	if showScopeHost {
		if scope := st.HostScope.Get(); scope != "" {
			shownHost = HostByID(state.Hosts, scope)
		}
	} else if !mismatched {
		shownHost = ActiveHost(state)
	} else if pending := st.PendingTarget.Get(); pending.HostID != "" {
		shownHost = HostByID(state.Hosts, pending.HostID)
	} else if scope := st.HostScope.Get(); scope != "" {
		shownHost = HostByID(state.Hosts, scope)
	}

	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(ToolbarMinHeight), s.Padding(0, 6, 0, 10), s.Gap(4),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgPane),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		// Compact back button when pushed into Diff or Commit Detail
		if !unfolded && (inDiff || inCommitDetail) {
			backLabel := "返回改动"
			if inDiff && state.File.Commit != "" {
				backLabel = "返回提交"
			} else if inCommitDetail {
				backLabel = "返回历史"
			}
			iconBtn(p, icBackChevron, 20, p.TextPrimary, backLabel, false, func() {
				hooks.selection()
				if inDiff {
					if act.ShowFile != nil {
						act.ShowFile(state.Target, mobile.File{}, state.Options)
					}
				} else if inCommitDetail {
					st.historyDetailPending = false
					if act.Detail != nil {
						act.Detail(state.Target, "")
					}
				}
			})
		}

		hostCapsule(p, shownHost, func() {
			st.OpenSheet(SheetHostSwitch, state.Target)
		})

		ui.Box().Style(s.Grow(1))

		if shownHost != nil {
			ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				statusDot(p, shownHost.Status)
				ui.Text(HostStatusLabel(shownHost)).Style(
					s.Font(theme.FontMono), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true),
				)
			})
		}

		switch {
		case tab == TabRepos && !inDiff:
			iconBtn(p, icSearch, 18, p.TextSecondary, "搜索仓库和分支", false, func() {
				open := !st.RepoSearchOpen.Peek()
				st.RepoSearchOpen.Set(open)
				if !open {
					st.RepoSearch.Set("")
				}
			})
			iconBtn(p, icRefresh, 18, p.TextSecondary, "刷新仓库", state.Loading, func() {
				hooks.light()
				if act.Refresh != nil {
					act.Refresh(st.HostScope.Peek())
				}
			})
		case tab == TabHosts && !inDiff:
			iconBtn(p, icPlus, 19, p.Accent, "配对新电脑", false, func() {
				hooks.light()
				st.OpenSheet(SheetPair, state.Target)
			})
		case state.File.Commit == "" && !inCommitDetail:
			iconBtn(p, icSync, 18, p.TextSecondary, "仓库同步操作", state.Target.Key.Path == "" || mismatched, func() {
				st.OpenSheet(SheetSync, state.Target)
			})
		}
	})
}

func renderGlobalBanners(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, tab Tab, unfolded bool) {
	mismatched, _, _ := st.TargetMismatch(state)
	if tab != TabRepos && tab != TabHosts && !mismatched {
		if h := ActiveHost(state); h != nil && !HostIsOnline(h) {
			updated := ""
			if !state.Updated.IsZero() {
				updated = state.Updated.Format("15:04")
			}
			offlineBanner(p, h, updated, func() {
				if act.Reconnect != nil {
					act.Reconnect(h.Meta.ID)
				}
			})
		}
	}
	if state.Busy != "" {
		ui.Row().Style(
			s.Width(s.Fill), s.MinHeight(34), s.Padding(0, 12), s.Gap(8),
			s.Align(s.Center), s.NoShrink(true), s.Background(p.AccentSubtle),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
		).Children(func() {
			ui.Text(state.Busy).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.Accent), s.SingleLine(true), s.Ellipsis("…"))
		})
	}
	if state.Error != "" {
		ui.Row().Style(
			s.Width(s.Fill), s.MinHeight(38), s.Padding(6, 12), s.Gap(8),
			s.Align(s.Center), s.NoShrink(true), s.Background(p.DangerBg),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.Danger.Alpha(0.3)),
		).Children(func() {
			icWarn.at(14, p.Danger)
			ui.Text(state.Error).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.Danger), s.SingleLine(true), s.Ellipsis("…"))
		})
	}
}

func renderCompactTabBar(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, active Tab) {
	mismatched, _, _ := st.TargetMismatch(state)
	changesBadge := len(state.Changes)
	if mismatched {
		changesBadge = 0
	}
	tabs := []struct {
		id    Tab
		label string
		ic    vecIcon
		badge int
	}{
		{TabRepos, "仓库", icTabRepos, 0},
		{TabChanges, "改动", icTabChanges, changesBadge},
		{TabHistory, "历史", icTabHistory, 0},
		{TabHosts, "主机", icTabHosts, 0},
	}

	ui.Row().Role(ui.RoleTabList).Label("底部导航栏").Style(
		s.Width(s.Fill), s.Height(BottomTabBarHeight), s.Padding(2, 6, 0, 6), s.Align(s.Center),
		s.NoShrink(true), s.Background(p.BgSidebar),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		for _, t := range tabs {
			item := t
			isSel := active == item.id
			fg := p.TextMuted
			if isSel {
				fg = p.Accent
			}
			ui.ButtonBase().Role(ui.RoleTab).Label(item.label).AccessSelected(isSel).OnClick(func() {
				selectTab(st, state, act, hooks, item.id)
			}).Style(
				s.Grow(1), s.Basis(0), s.Height(BottomTabBarHeight), s.Direction(s.Vertical),
				s.Align(s.Center), s.Justify(s.Center), s.Gap(3),
			).Children(func() {
				ui.Row().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
					item.ic.at(21, fg)
					if item.badge > 0 {
						pillBadge(p, fmt.Sprintf("%d", item.badge), p.Accent, p.AccentSubtle)
					}
				})
				ui.Text(item.label).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(fg), s.SingleLine(true))
			})
		}
	})
}

func renderUnfoldedRail(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, active Tab, focus bool) {
	mismatched, _, _ := st.TargetMismatch(state)
	changesBadge := len(state.Changes)
	if mismatched {
		changesBadge = 0
	}
	tabs := []struct {
		id    Tab
		label string
		ic    vecIcon
		badge int
	}{
		{TabRepos, "仓库", icTabRepos, 0},
		{TabChanges, "改动", icTabChanges, changesBadge},
		{TabHistory, "历史", icTabHistory, 0},
		{TabHosts, "主机", icTabHosts, 0},
	}

	ui.Column().Role(ui.RoleTabList).Label("导航轨").Style(
		s.Width(RailWidth), s.Height(s.Fill), s.NoShrink(true),
		s.Padding(10, 0), s.Gap(4), s.Align(s.Center),
		s.Background(p.BgSidebar), s.BorderWidth(0, 1, 0, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		for _, t := range tabs {
			item := t
			isSel := active == item.id && !focus
			fg := p.TextMuted
			if isSel {
				fg = p.Accent
			}
			ui.ButtonBase().Role(ui.RoleTab).Label(item.label).AccessSelected(isSel).OnClick(func() {
				st.FocusDiff.Set(false)
				selectTab(st, state, act, hooks, item.id)
			}).Style(
				s.Width(RailWidth), s.Height(58), s.Direction(s.Vertical),
				s.Align(s.Center), s.Justify(s.Center), s.Gap(3),
				s.Hover(s.Background(p.BgHover)),
			).Children(func() {
				item.ic.at(21, fg)
				lbl := item.label
				if item.badge > 0 && item.id == TabChanges {
					lbl = fmt.Sprintf("改动%d", item.badge)
				}
				ui.Text(lbl).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.SingleLine(true))
			})
		}

		ui.Box().Style(s.Grow(1))

		// Quick appearance toggle at bottom of rail
		dark := st.Dark.Get()
		ic := icSun
		lbl := "浅色模式"
		if !dark {
			ic = icMoon
			lbl = "深色模式"
		}
		iconBtn(p, ic, 18, p.TextMuted, lbl, false, func() {
			next := !dark
			st.Dark.Set(next)
			if hooks.OnThemeToggle != nil {
				hooks.OnThemeToggle(next)
			}
		})
	})
}

func selectTab(st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, next Tab) {
	hooks.selection()
	prev := st.Tab.Peek()
	st.Tab.Set(next)
	if next != TabChanges && next != TabHistory {
		st.FocusDiff.Set(false)
	}
	mismatched, _, _ := st.TargetMismatch(state)

	if next == TabHistory {
		st.CancelHistoryExit()
		if !mismatched && len(state.Graph) == 0 && !state.LoadingHistory && state.Target.Key.Path != "" && act.History != nil {
			act.History(state.Target, false)
		}
		return
	}

	// Leaving History (including fast exit before async Detail snapshot lands): record exit intent and clear Detail.
	st.LeaveHistory(prev, state, act)
}

func renderStatusToastHost(st *UIState) {
	ui.Dynamic(func() {
		p := st.Palette()
		msg := st.ActiveToast.Get()
		if msg == "" {
			return
		}
		ui.Box().IgnoreInput(true).Style(
			s.Position(s.Absolute), s.Left(16), s.Right(16), s.Bottom(74),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Box().Role(ui.RoleStatus).Style(
				s.Padding(9, 14), s.Radius(10), s.Background(p.ToastBg),
				s.BorderWidth(1), s.BorderColor(p.BorderStrong),
			).Children(func() {
				ui.Text(msg).Style(s.FontSize(12.5), s.TextColor(p.ToastText), s.SingleLine(true), s.Ellipsis("…"))
			})
		})
	})
}
