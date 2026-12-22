package views

import (
	"fmt"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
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
	ui.Watch(st.autoSelectExpired.Get, func(expired, _ bool) {
		if expired {
			st.SyncAndRunPending(ui.Untrack(read), act)
		}
	})
	ui.Watch(st.resumeSeq.Get, func(seq, prev uint64) {
		if seq != prev {
			st.SyncAndRunPending(ui.Untrack(read), act)
		}
	})

	// Track width only via Memo so height-only inset changes (Android/iOS soft keyboard IME)
	// never trigger outer shell rebuilds or drop focus on inline inputs.
	winW := ui.NewMemo(func() float32 {
		w := size.Get().Width
		if w <= 0 {
			return 390
		}
		return w
	})
	winWidth := winW.Get

	// Memoized focus state so Unfolded root layout only rebuilds when focus actually flips,
	// never on incoming Commit/Diff snapshots while typing in left-pane inputs.
	unfoldedFocus := ui.NewMemo(func() bool {
		if !IsUnfolded(winWidth()) || !st.FocusDiff.Get() {
			return false
		}
		return tabShowsDiff(st.Tab.Get(), st.HasOpenFile.Get(), st.HasHistoryFile.Get())
	})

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

				// Structural shell: on Unfolded, NEVER subscribes to detail/commit/file signals
				// so delayed snapshots never rebuild left-pane search or commit inputs!
				ui.Dynamic(func() {
					p := st.Palette()
					winW := winWidth()
					unfolded := IsUnfolded(winW)
					tab := st.Tab.Get()

					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
						// Full-width 2dp Uplink Blue remote host guardrail
						ui.Box().Label("Remote host indicator").Style(
							s.Width(s.Fill), s.Height(GuardrailHeight), s.Background(p.HostRemote), s.NoShrink(true),
						)

						if unfolded {
							focus := unfoldedFocus.Get()
							masterWNow := func() float32 {
								if st.DraggingSplit.Get() {
									return ConstrainMasterWidth(st.MasterWidth.Get(), winW)
								}
								return ConstrainMasterWidth(st.PreferredMaster.Get(), winW)
							}
							renderUnfoldedShell(p, read, act, st, hooks, tab, focus, winW, masterWNow)
							return
						}

						var inDiff, inCommitDetail bool
						switch tab {
						case TabHistory:
							inDiff = st.HasHistoryFile.Get()
							if !inDiff {
								inCommitDetail = st.HasCommitDetail.Get() || st.HasLoadingCommit.Get()
							}
						case TabChanges:
							inDiff = st.HasOpenFile.Get() && !st.HasHistoryFile.Get()
						}
						renderCompactShell(p, read, act, st, hooks, tab, inDiff, inCommitDetail, winW)
					})
				})

				// Transient short-lived notice/local toast (mounted outside main Dynamic)
				renderStatusToastHost(st)

				// Workspace Drawer, modal sheets, invitation verification, and reverse AskPass overlays.
				// Mounted in independent scopes so snapshots & typing NEVER drop focus!
				renderAllOverlays(read, act, st, hooks)
			})
	})

	return root
}

// tabShowsDiff scopes working-copy diffs strictly to TabChanges and history diffs strictly
// to TabHistory so folding or switching tabs never lets a cached file hijack them.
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
	unfolded := IsUnfolded(winW)
	tab := st.Tab.Get()
	hasFile := st.HasOpenFile.Get()
	hasCommit := st.HasCommitDetail.Get()
	hasLoadingCommit := st.HasLoadingCommit.Get()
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
	if tab == TabHistory && (hasCommit || hasLoadingCommit) {
		return true
	}
	return false
}

func performSystemBack(read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, winW float32) {
	hooks.selection()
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
	if tab == TabHistory && (state.Commit != nil || state.LoadingCommitSHA != "") {
		if act.Detail != nil {
			act.Detail(state.Target, "")
		}
	}
}

func renderCompactShell(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, tab Tab, inDiff, hasCommit bool, winW float32) {
	inCommitDetail := !inDiff && tab == TabHistory && hasCommit

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		// Unified single-row 52dp top bar + global banners
		ui.Dynamic(func() {
			state := read()
			renderToolbar(p, st, state, act, hooks, tab, false, inDiff, inCommitDetail)
			renderGlobalBanners(p, st, state, act)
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
					commitDetailView(p, st, state, act, hooks, false)
				})
			case tab == TabHistory:
				// Mount history search bar outside read() Dynamic so typing never drops focus!
				renderHistoryPane(p, read, act, st, hooks, false)
			case tab == TabChanges:
				ui.Dynamic(func() {
					state := read()
					if renderTargetMismatchGuard(p, st, state, false) {
						return
					}
					changesView(p, st, state, act, hooks, false)
				})
			case tab == TabRefs:
				ui.Dynamic(func() {
					state := read()
					if renderTargetMismatchGuard(p, st, state, false) {
						return
					}
					refsView(p, st, state, act, hooks, false)
				})
			}
		})

		// Bottom 3-Tab single-repo navigation bar (hidden when pushed into Diff for full-height reading)
		if !inDiff {
			ui.Dynamic(func() {
				state := read()
				renderCompactTabBar(p, st, state, act, hooks, tab)
			})
		}
	})
}

func renderUnfoldedShell(p theme.Palette, read func() mobile.State, act mobile.Actions, st *UIState, hooks PlatformHooks, tab Tab, focus bool, winW float32, masterWNow func() float32) {
	ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		// Full-height 56dp left navigation rail below the 2dp blue guardrail
		ui.Dynamic(func() {
			state := read()
			renderUnfoldedRail(p, st, state, act, hooks, tab, focus)
		})

		// Master pane + 21dp axis-locked touch splitter (hidden in Focus Diff mode)
		if !focus {
			ui.Column().Label("List pane").Style(
				s.Width(func() s.Length { return s.Px(masterWNow()) }), s.Height(s.Fill), s.NoShrink(true),
				s.Background(p.BgPane), s.Overflow(s.Clip),
			).Children(func() {
				ui.Dynamic(func() {
					state := read()
					renderToolbar(p, st, state, act, hooks, tab, true, false, false)
					renderGlobalBanners(p, st, state, act)
				})
				// Right padding keeps trailing row action buttons clear of the 21dp splitter hit strip.
				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(0, 10, 0, 0), s.Overflow(s.Clip)).Children(func() {
					switch tab {
					case TabHistory:
						renderHistoryPane(p, read, act, st, hooks, true)
					case TabChanges:
						ui.Dynamic(func() {
							state := read()
							if renderTargetMismatchGuard(p, st, state, true) {
								return
							}
							changesView(p, st, state, act, hooks, true)
						})
					case TabRefs:
						ui.Dynamic(func() {
							state := read()
							if renderTargetMismatchGuard(p, st, state, true) {
								return
							}
							refsView(p, st, state, act, hooks, true)
						})
					}
				})
			})

			renderTouchSplitter(p, read, act, st, hooks, winW, masterWNow)
		}

		// Right detail pane
		ui.Column().Label("Detail pane").Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip),
		).Children(func() {
			switch {
			case focus || tab == TabChanges:
				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
					ui.Dynamic(func() {
						state := read()
						if renderTargetMismatchGuard(p, st, state, true) {
							return
						}
						canvasW := DiffCanvasWidth(winW, ConstrainMasterWidth(st.PreferredMaster.Get(), winW), true, focus)
						diffPaneView(p, st, state, act, hooks, true, focus, canvasW)
					})
				})
				// Collapsible inline Commit Dock mounted outside read() Dynamic so TextArea keeps focus!
				if !focus && tab == TabChanges {
					renderInlineCommitDock(p, read, act, st, hooks)
				}
			case tab == TabHistory:
				ui.Dynamic(func() {
					state := read()
					if renderTargetMismatchGuard(p, st, state, true) {
						return
					}
					canvasW := DiffCanvasWidth(winW, ConstrainMasterWidth(st.PreferredMaster.Get(), winW), true, false)
					if state.File.Commit != "" && state.File.Path != "" {
						diffPaneView(p, st, state, act, hooks, true, false, canvasW)
					} else {
						commitDetailView(p, st, state, act, hooks, true)
					}
				})
			case tab == TabRefs:
				ui.Dynamic(func() {
					state := read()
					if renderTargetMismatchGuard(p, st, state, true) {
						return
					}
					refsDetailPane(p, st, state, act, hooks)
				})
			}
		})
	})
}

// renderTargetMismatchGuard hides stale repo content while a Select transition is in flight.
func renderTargetMismatchGuard(p theme.Palette, st *UIState, state mobile.State, _ bool) bool {
	mismatched, switching, hostName := st.TargetMismatch(state)
	if !mismatched {
		return false
	}
	if switching {
		title := "Switching repositories…"
		if hostName != "" && hostName != "All Hosts" {
			title = fmt.Sprintf("Switching to %s…", hostName)
		}
		emptyState(p, icSync, title, "Waiting for the remote snapshot before showing content and enabling edits.")
		return true
	}
	return false
}

// renderNoRepoEmptyState renders a clear actionable empty screen when no repo is selected or no host is paired.
func renderNoRepoEmptyState(p theme.Palette, st *UIState, state mobile.State, ic vecIcon, title string) {
	if len(state.Hosts) == 0 {
		emptyState(p, icQRScan, "No paired computers", "Pair with Grove on your computer to see history, changes and branches.")
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 20, 20, 20), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			primaryBtn(p, "Pair a Computer", false, func() {
				st.OpenSheet(SheetPair, state.Target)
			})
		})
		return
	}
	emptyState(p, ic, title, "Choose a repository or worktree from any paired computer in the workspace.")
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 20, 20, 20), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		primaryBtn(p, "Open workspace", false, func() {
			st.DrawerOpen.Set(true)
		})
	})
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

	ui.Box().Style(s.Width(SplitterVisualWidth), s.Height(s.Fill), s.NoShrink(true), s.Background(lineCol)).Children(func() {
		hit := ui.Box().Label("Resize list").Role(ui.RoleSeparator).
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
						tab := st.Tab.Peek()
						hasFile := state.File.Path != ""
						hasHistFile := state.File.Commit != "" && hasFile
						// Only snap into FocusDiff when the detail pane is actually showing a Diff (never ghost FocusDiff on non-diff tabs!).
						if !mismatched && tabShowsDiff(tab, hasFile, hasHistFile) {
							st.FocusDiff.Set(true)
							return
						}
					}
					finalW := ConstrainMasterWidth(st.dragRawW, winW)
					st.PreferredMaster.Set(finalW)
					st.MasterWidth.Set(finalW)
				}
			})
		hit.Children(func() {
			ui.Box().Style(s.Width(3), s.Height(32), s.Radius(2), s.Background(pillCol), s.NoShrink(true))
		})
	})
}

func renderToolbar(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions, hooks PlatformHooks, tab Tab, unfolded, inDiff, inCommitDetail bool) {
	mismatched, _, _ := st.TargetMismatch(state)
	var shownHost *runtime.HostSnapshot
	if !mismatched {
		shownHost = ActiveHost(state)
	} else if pending := st.PendingTarget.Get(); pending.HostID != "" {
		shownHost = HostByID(state.Hosts, pending.HostID)
	}

	repoName := ""
	branch := ""
	if state.Target.Key.Path != "" && !mismatched {
		repoName = state.Repo.Name
		if repoName == "" {
			repoName, _ = FileBaseAndDir(state.Target.Key.Path)
		}
		branch = state.Target.Branch
		if branch == "" {
			branch = state.Repo.Branch
		}
		if branch == "" && state.Repo.Detached {
			branch = ShortSHA(state.Target.Head)
		}
	}

	ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(ToolbarMinHeight), s.Padding(0, 6, 0, 8), s.Gap(4),
		s.Align(s.Center), s.NoShrink(true), s.Background(p.BgPane),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		// Left side: Back chevron when drilled in on Compact, else unified Drawer context capsule
		if !unfolded && (inDiff || inCommitDetail) {
			backLabel := "Back to changes"
			if inDiff && state.File.Commit != "" {
				backLabel = "Back to commit"
			} else if inCommitDetail {
				backLabel = "Back to history"
			}
			iconBtn(p, icBackChevron, 20, p.TextPrimary, backLabel, false, func() {
				hooks.selection()
				if inDiff {
					if act.ShowFile != nil {
						act.ShowFile(state.Target, mobile.File{}, state.Options)
					}
				} else if inCommitDetail {
					if act.Detail != nil {
						act.Detail(state.Target, "")
					}
				}
			})
			ctxTitle := repoName
			if branch != "" {
				ctxTitle += " / " + branch
			}
			if shownHost != nil {
				hostColorDot(p, shownHost.Meta.ID, 8)
			}
			ui.Text(ctxTitle).Style(
				s.Grow(1), s.MinWidth(0), s.FontSize(13), s.FontWeight(s.Semibold),
				s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"),
			)
		} else {
			repoContextCapsule(p, shownHost, repoName, branch, len(state.Hosts) > 0, func() {
				hooks.selection()
				st.DrawerOpen.Set(true)
			})
			ui.Box().Style(s.Grow(1))
		}

		// Non-blocking update indicator when a newer Android release is actionable
		if hooks.UpdateEnabled && !inDiff && !inCommitDetail {
			if snap := st.UpdateState.Get(); ShouldShowUpdateBadge(snap) {
				ui.ButtonBase().Label("App update available").OnClick(func() {
					hooks.selection()
					st.OpenSheet(SheetUpdate, state.Target)
				}).Style(
					s.MinHeight(MinTouchTarget), s.MinWidth(MinTouchTarget), s.Padding(0, 8), s.Gap(4),
					s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Background(p.AccentSubtle), s.Hover(s.Background(p.BgHover)),
				).Children(func() {
					icFetch.at(16, p.Accent)
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(p.Accent), s.NoShrink(true))
				})
			}
		}

		// Right side: Pair a Computer when 0 hosts, else compact Sync capsule + Refresh
		if len(state.Hosts) == 0 {
			ui.ButtonBase().Label("Pair a Computer").OnClick(func() {
				hooks.light()
				st.OpenSheet(SheetPair, state.Target)
			}).Style(
				s.MinHeight(MinTouchTarget), s.Padding(0, 10), s.Gap(5), s.Radius(8),
				s.Align(s.Center), s.Justify(s.Center), s.Background(p.AccentSubtle), s.NoShrink(true),
			).Children(func() {
				icPlus.at(16, p.Accent)
				ui.Text("Pair a Computer").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.Accent), s.SingleLine(true))
			})
			return
		}

		if state.Target.Key.Path != "" && !mismatched && !inDiff && !inCommitDetail {
			ui.ButtonBase().Label("Sync Repository").OnClick(func() {
				hooks.selection()
				st.OpenSheet(SheetSync, state.Target)
			}).Style(
				s.MinHeight(MinTouchTarget), s.MinWidth(MinTouchTarget), s.Padding(0, 8), s.Gap(4),
				s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Hover(s.Background(p.BgHover)), s.Pressed(s.Background(p.BgPressed)),
			).Children(func() {
				if state.Repo.Ahead > 0 || state.Repo.Behind > 0 {
					if state.Repo.Ahead > 0 {
						ui.Text(fmt.Sprintf("↑%d", state.Repo.Ahead)).Style(
							s.Font(theme.FontMono), s.FontSize(11.5), s.FontWeight(s.Semibold),
							s.FontFeatures("tnum"), s.TextColor(p.Accent), s.SingleLine(true),
						)
					}
					if state.Repo.Behind > 0 {
						ui.Text(fmt.Sprintf("↓%d", state.Repo.Behind)).Style(
							s.Font(theme.FontMono), s.FontSize(11.5), s.FontWeight(s.Semibold),
							s.FontFeatures("tnum"), s.TextColor(p.Behind), s.SingleLine(true),
						)
					}
				} else {
					icSync.at(18, p.TextSecondary)
				}
			})
		}

		if !inDiff && !inCommitDetail && !unfolded {
			iconBtn(p, icRefresh, 17, p.TextSecondary, "Refresh", state.Loading, func() {
				hooks.light()
				if act.Refresh != nil {
					act.Refresh(state.Target.Key.HostID)
				}
			})
		}
	})
}

func renderGlobalBanners(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
	mismatched, _, _ := st.TargetMismatch(state)
	if !mismatched {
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
	renderBusyAndErrorBanners(p, st, state, act)
}

func renderBusyAndErrorBanners(p theme.Palette, st *UIState, state mobile.State, act mobile.Actions) {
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
		diag := state.ErrorDiagnosis
		ui.Row().Style(
			s.Width(s.Fill), s.MinHeight(40), s.Padding(6, 12), s.Gap(8),
			s.Align(s.Center), s.NoShrink(true), s.Background(p.DangerBg),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.Danger.Alpha(0.3)),
		).Children(func() {
			icWarn.at(14, p.Danger)
			ui.Text(state.Error).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(p.Danger), s.MaxLines(2), s.Ellipsis("…"))
			if diag != nil && state.Busy == "" && st != nil {
				btnLabel := "Details ›"
				if diag.Presentation == app.ErrorPresentationDialog || len(diag.Actions) > 0 {
					btnLabel = "Resolve ›"
				}
				ui.ButtonBase().Label(btnLabel).OnClick(func() {
					st.OpenRecoverySheet(state)
				}).Style(
					s.MinHeight(36), s.Padding(0, 10), s.Radius(6),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Background(p.BgControl), s.BorderWidth(1), s.BorderColor(p.BorderStrong),
				).Children(func() {
					ui.Text(btnLabel).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true))
				})
			}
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
		{TabHistory, "History", icTabHistory, 0},
		{TabChanges, "Changes", icTabChanges, changesBadge},
		{TabRefs, "Branches", icBranch, 0},
	}

	ui.Row().Role(ui.RoleTabList).Label("Bottom navigation").Style(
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
		{TabHistory, "History", icTabHistory, 0},
		{TabChanges, "Changes", icTabChanges, changesBadge},
		{TabRefs, "Branches", icBranch, 0},
	}

	ui.Column().Role(ui.RoleTabList).Label("Navigation rail").Style(
		s.Width(RailWidth), s.Height(s.Fill), s.NoShrink(true),
		s.Padding(8, 0), s.Gap(4), s.Align(s.Center),
		s.Background(p.BgSidebar), s.BorderWidth(0, 1, 0, 0), s.BorderColor(p.BorderHairline),
	).Children(func() {
		// Top ≡ button opens Workspace Drawer
		iconBtn(p, icMenu, 20, p.HostRemote, "Workspace button", false, func() {
			hooks.selection()
			st.DrawerOpen.Set(!st.DrawerOpen.Peek())
		})
		hairlineH(p)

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
				ui.Row().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
					item.ic.at(21, fg)
					if item.badge > 0 {
						pillBadge(p, fmt.Sprintf("%d", item.badge), p.Accent, p.AccentSubtle)
					}
				})
				ui.Text(item.label).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.SingleLine(true))
			})
		}

		ui.Box().Style(s.Grow(1))

		// Bottom: Update indicator (when active), Hosts, Settings, and Theme toggle
		if hooks.UpdateEnabled && ShouldShowUpdateBadge(st.UpdateState.Get()) {
			iconBtn(p, icFetch, 18, p.Accent, "App update available", false, func() {
				hooks.selection()
				st.OpenSheet(SheetUpdate, state.Target)
			})
		}
		iconBtn(p, icTabHosts, 18, p.TextMuted, "Manage Hosts", false, func() {
			hooks.selection()
			st.OpenSheet(SheetHosts, state.Target)
		})
		iconBtn(p, icSettings, 18, p.TextMuted, "Settings", false, func() {
			hooks.selection()
			st.OpenSheet(SheetSettings, state.Target)
		})
		dark := st.Dark.Get()
		ic := icSun
		lbl := "Light Mode"
		if !dark {
			ic = icMoon
			lbl = "Dark Mode"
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
	st.Tab.Set(next)
	if next != TabChanges && next != TabHistory {
		st.FocusDiff.Set(false)
	}
	mismatched, _, _ := st.TargetMismatch(state)
	if mismatched || state.Target.Key.Path == "" {
		return
	}

	if next == TabHistory {
		if len(state.Graph) == 0 && !state.LoadingHistory && act.History != nil {
			act.History(state.Target, false)
		}
		return
	}
	// Keep clearing history commit file active whenever entering TabChanges with File.Commit != "";
	// dispatch only when target host is online & idle so offline -> reconnect converges cleanly.
	if next == TabChanges && state.File.Commit != "" {
		st.pendingClearHistoryFile = true
		st.lastDispatchedClear = clearFileDispatchKey{}
		if targetHostOnline(state) && !state.Loading && state.Busy == "" && act.ShowFile != nil {
			st.lastDispatchedClear = clearFileDispatchKey{
				Key:     state.Target.Key,
				Version: state.Target.Version,
				Commit:  state.File.Commit,
				Online:  true,
			}
			act.ShowFile(state.Target, mobile.File{}, mobile.Options{})
		}
	}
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
